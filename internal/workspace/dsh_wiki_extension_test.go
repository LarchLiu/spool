package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestDSHWikiBuiltinFreshAndQueuedAdmission(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	chat.NativeSessionID = ""
	a := NewApp(s, &workspaceDSHRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	for _, prompt := range []string{"/wiki create", "/wiki update", "/wiki revise use concise labels", "/wiki regenerate", "/wiki ask explain", "/wiki assess proposed change"} {
		if err := a.validateDSHInput(chat, messageInput{Message: prompt}, chatmodel.CodexOptions{}, t.Context()); err != nil {
			t.Fatalf("fresh builtin %q: %v", prompt, err)
		}
		command, err := a.queuedSlashCommand(t.Context(), chat, prompt)
		if err != nil || !command.Builtin || command.Kind != "prompt" {
			t.Fatalf("queued builtin %q: %+v %v", prompt, command, err)
		}
	}
	for _, prompt := range []string{"/wiki unknown", "/wiki revise", "/wiki ask", "/wiki assess"} {
		if err := a.validateDSHInput(chat, messageInput{Message: prompt}, chatmodel.CodexOptions{}, t.Context()); err == nil {
			t.Fatalf("invalid builtin accepted: %q", prompt)
		}
	}
	chat.ProjectPlugin = "wiki"
	if err := a.validateDSHInput(chat, messageInput{Message: "/wiki update"}, chatmodel.CodexOptions{}, t.Context()); err == nil {
		t.Fatal("private no-tools conversation accepted maintenance")
	}
}

func TestDSHWikiSteerPreservesActiveConfiguration(t *testing.T) {
	s := testStore(t)
	ordinary := dshWorkspaceChat(t, s)
	chat, err := s.createProjectPluginChat(ordinary.UserID, ordinary.ProjectID, chatmodel.BackendDSH, "wiki")
	if err != nil {
		t.Fatal(err)
	}
	const native = "wiki:active-config/test"
	if err := s.SetNativeSession(chat.ID, native); err != nil {
		t.Fatal(err)
	}
	chat.NativeSessionID = native
	chat.Model, chat.ReasoningEffort, chat.PermissionMode = "saved-model", "low", "saved-permission"
	defaults := chatmodel.AgentConfigSettings{"thinking": json.RawMessage(`"off"`)}
	if err := s.saveAgentConfigChoices(chat.ID, defaults); err != nil {
		t.Fatal(err)
	}
	runner := &workspaceDSHRunner{state: &chatmodel.AgentState{NativeSessionID: chat.NativeSessionID, Connected: true, Status: "ready", ConfigOptions: []chatmodel.AgentConfigOption{
		{ID: "native-model", Category: "model", CurrentValue: "model"},
		{ID: "native-effort", Category: "thought_level", CurrentValue: "high"},
		{ID: "native-permission", Category: "permission", CurrentValue: "read-only"},
		{ID: "thinking", CurrentValue: "on"},
	}}}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	scope := &dshWikiQuestionScope{project: chat.ProjectID}
	parent := context.WithValue(t.Context(), dshWikiQuestionKey{}, scope)
	a.turnMu.Lock()
	ctx, control := a.registerTurn(parent, chat.ID, "actual-turn")
	a.turnMu.Unlock()
	t.Cleanup(func() { a.releaseTurn(chat.ID, control) })
	a.liveMu.Lock()
	a.live[chat.ID] = chatmodel.Turn{ID: control.id, Status: chatmodel.StatusRunning, RequestedModel: "requested-model", ReasoningEffort: "low", PermissionMode: "requested-permission"}
	a.liveMu.Unlock()
	request := agent.AgentRequest{TurnID: control.id, ConfigDefaults: defaults, ConfigOptions: chatmodel.AgentConfigSettings{"thinking": json.RawMessage(`"on"`)}}
	if err := a.bindDSHWikiTurnConfig(ctx, chat, scope, &request); err != nil {
		t.Fatal(err)
	}
	for _, input := range []messageInput{
		{}, {Model: "model", Effort: "high", PermissionMode: "read-only"},
		{ConfigOptions: chatmodel.AgentConfigSettings{"thinking": json.RawMessage(`"on"`)}},
	} {
		if err := a.validateDSHWikiSteerConfig(t.Context(), chat, input); err != nil {
			t.Fatalf("unchanged configuration rejected: %v", err)
		}
	}
	for _, input := range []messageInput{
		{Model: "different"}, {Effort: "low"}, {PermissionMode: "full-access"},
		{ConfigOptions: chatmodel.AgentConfigSettings{"thinking": json.RawMessage(`"off"`)}},
		{ConfigOptions: chatmodel.AgentConfigSettings{"new": json.RawMessage(`true`)}},
	} {
		if err := a.validateDSHWikiSteerConfig(t.Context(), chat, input); err == nil {
			t.Fatalf("active configuration change accepted: %+v", input)
		}
	}
	// 展示快照会隐藏原生 ID；有效身份必须从存储读取，而非信任展示字段。
	view := chat
	view.NativeSessionID = ""
	if err := a.validateDSHWikiSteerConfig(t.Context(), view, messageInput{}); err != nil {
		t.Fatalf("public snapshot hid an otherwise valid native binding: %v", err)
	}
	// 请求省略配置字段时，仍须发现另一原生客户端改变了实际配置。
	for _, id := range []string{"native-model", "native-effort", "native-permission", "thinking"} {
		runner.dshMu.Lock()
		var previous any
		for i := range runner.state.ConfigOptions {
			if runner.state.ConfigOptions[i].ID == id {
				previous = runner.state.ConfigOptions[i].CurrentValue
				runner.state.ConfigOptions[i].CurrentValue = "externally-changed"
			}
		}
		runner.dshMu.Unlock()
		if err := a.validateDSHWikiSteerConfig(t.Context(), chat, messageInput{}); err == nil {
			t.Fatalf("omitted fields bypassed native %s change", id)
		}
		runner.dshMu.Lock()
		for i := range runner.state.ConfigOptions {
			if runner.state.ConfigOptions[i].ID == id {
				runner.state.ConfigOptions[i].CurrentValue = previous
			}
		}
		runner.dshMu.Unlock()
	}
	a.turnMu.Lock()
	fingerprint := control.wikiConfig.fingerprint
	a.turnMu.Unlock()
	a.liveMu.Lock()
	turn := a.live[chat.ID]
	turn.NativeTurnID = "accepted-native-turn"
	a.live[chat.ID] = turn
	a.liveMu.Unlock()
	runner.dshMu.Lock()
	runner.state = &chatmodel.AgentState{Status: "recovering", Connected: false}
	runner.dshMu.Unlock()
	if err := a.bindDSHWikiTurnConfig(ctx, chat, scope, &request); err != nil {
		t.Fatalf("recovery changed the accepted Wiki configuration: %v", err)
	}
	a.turnMu.Lock()
	unchanged := control.wikiConfig.fingerprint == fingerprint
	a.turnMu.Unlock()
	if !unchanged {
		t.Fatal("recovery replaced the active configuration fingerprint")
	}
}

type dshWikiSteeringRunner struct {
	*dshWorkflowTestRunner
	started    chan agent.AgentRequest
	steers     chan agent.SteerRequest
	beforeSend func()
}

func (r *dshWikiSteeringRunner) Run(ctx context.Context, q agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	r.dshMu.Lock()
	options := []chatmodel.AgentConfigOption{}
	for id, raw := range mergeAgentConfigChoices(q.ConfigDefaults, q.ConfigOptions) {
		var value any
		_ = json.Unmarshal(raw, &value)
		options = append(options, chatmodel.AgentConfigOption{ID: id, CurrentValue: value})
	}
	r.state = &chatmodel.AgentState{Connected: true, Status: "ready", NativeSessionID: "workflow:wiki/active", ConfigOptions: options}
	r.dshMu.Unlock()
	if err := q.BeforeTranscript(ctx); err != nil {
		return agent.AgentResult{}, err
	}
	if emit != nil {
		if err := emit(agent.AgentEvent{Type: "session", SessionID: "workflow:wiki/active", WorkingDirectory: q.WorkingDirectory}); err != nil {
			return agent.AgentResult{}, err
		}
		if err := emit(agent.AgentEvent{Type: "turn", TurnID: "wiki-native-turn"}); err != nil {
			return agent.AgentResult{}, err
		}
	}
	r.started <- q
	<-ctx.Done()
	return agent.AgentResult{SessionID: "workflow:wiki/active"}, ctx.Err()
}

func (r *dshWikiSteeringRunner) Steer(ctx context.Context, q agent.SteerRequest) error {
	if r.beforeSend != nil {
		r.beforeSend()
	}
	if q.BeforeSend == nil {
		return context.Canceled
	}
	if err := q.BeforeSend(ctx); err != nil {
		return err
	}
	r.steers <- q
	return agent.ErrSteerPending
}

func TestDSHWikiSteerUsesActiveSnapshotAndDeliveryGuard(t *testing.T) {
	for _, scenario := range []string{"same", "different-document", "queue-different-document", "changed-before-rpc", "logout-before-rpc", "stop-before-rpc", "config-before-rpc", "recovering", "temporary-config", "unsteered", "unknown"} {
		t.Run(scenario, func(t *testing.T) {
			s := testStore(t)
			ordinary := dshWorkspaceChat(t, s)
			project, _ := s.Project(ordinary.ProjectID)
			root := filepath.Join(project.Path, "docs", "business-wiki")
			if err := os.MkdirAll(root, 0700); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"index.md", "other.md"} {
				if err := os.WriteFile(filepath.Join(root, name), []byte("# Facts\n\nPinned snapshot."), 0600); err != nil {
					t.Fatal(err)
				}
			}
			r := &dshWikiSteeringRunner{dshWorkflowTestRunner: newDSHWorkflowTestRunner(""), started: make(chan agent.AgentRequest, 1), steers: make(chan agent.SteerRequest, 1)}
			a := NewApp(s, r, "", "")
			t.Cleanup(func() { _ = a.Close() })
			var username string
			if err := s.db.QueryRow(`SELECT username FROM users WHERE id=?`, ordinary.UserID).Scan(&username); err != nil {
				t.Fatal(err)
			}
			cookie, csrf := loginRequest(t, a, username)
			base := "/api/project-plugins/" + project.ID + "/wiki/conversations"
			created := dshWorkflowAPIRequest(a, http.MethodPost, base, `{"backend":"deepseek-harness"}`, cookie, csrf)
			var chat chatmodel.Session
			if created.Code != 201 || json.Unmarshal(created.Body.Bytes(), &chat) != nil {
				t.Fatalf("create: %d %s", created.Code, created.Body)
			}
			endpoint := base + "/" + chat.ID + "/messages"
			firstBody := `{"question":"Explain","document":"index.md"}`
			if scenario == "temporary-config" {
				if err := s.saveAgentConfigChoices(chat.ID, chatmodel.AgentConfigSettings{"thinking": json.RawMessage(`"off"`)}); err != nil {
					t.Fatal(err)
				}
				firstBody = `{"question":"Explain","document":"index.md","config_options":{"thinking":"on"}}`
			}
			first := dshWorkflowAPIRequest(a, http.MethodPost, endpoint, firstBody, cookie, csrf)
			if first.Code != 202 {
				t.Fatalf("first: %d %s", first.Code, first.Body)
			}
			timer := time.NewTimer(5 * time.Second)
			defer timer.Stop()
			select {
			case <-r.started:
			case <-timer.C:
				t.Fatal("Wiki turn did not start")
			case <-t.Context().Done():
				t.Fatal(t.Context().Err())
			}
			document, delivery := "index.md", "steer"
			if scenario == "different-document" || scenario == "queue-different-document" {
				document = "other.md"
			}
			if scenario == "queue-different-document" {
				delivery = "queue"
			}
			if scenario == "changed-before-rpc" {
				r.beforeSend = func() {
					if err := os.WriteFile(filepath.Join(root, "index.md"), []byte("# Changed"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			if scenario == "logout-before-rpc" {
				r.beforeSend = func() {
					if _, err := s.db.Exec(`DELETE FROM auth_sessions`); err != nil {
						t.Fatal(err)
					}
				}
			}
			if scenario == "stop-before-rpc" {
				r.beforeSend = func() {
					a.turnMu.Lock()
					control := a.activeTurns[chat.ID]
					if control != nil {
						control.cancel()
					}
					a.turnMu.Unlock()
				}
			}
			if scenario == "config-before-rpc" {
				r.beforeSend = func() {
					r.dshMu.Lock()
					r.state.ConfigOptions = append(r.state.ConfigOptions, chatmodel.AgentConfigOption{ID: "permission", Category: "permission", CurrentValue: "full-access"})
					r.dshMu.Unlock()
				}
			}
			if scenario == "recovering" {
				r.dshMu.Lock()
				r.state = &chatmodel.AgentState{Status: "recovering", NativeSessionID: "workflow:wiki/active"}
				r.dshMu.Unlock()
			}
			input := map[string]any{"question": "/wiki update is untrusted question data", "document": document, "delivery": delivery}
			if scenario == "temporary-config" {
				input["config_options"] = map[string]string{"thinking": "on"}
			}
			body, _ := json.Marshal(input)
			posted := dshWorkflowAPIRequest(a, http.MethodPost, endpoint, string(body), cookie, csrf)
			if scenario == "queue-different-document" {
				if posted.Code != http.StatusAccepted {
					t.Fatalf("queue changed scope: %d %s", posted.Code, posted.Body)
				}
				a.queueMu.Lock()
				entries := a.queues[chat.ID]
				valid := len(entries) == 1 && entries[0].input.dshWiki != nil && entries[0].input.dshWiki.document == document
				a.queueMu.Unlock()
				if !valid || len(r.steers) != 0 {
					t.Fatal("queued question lost its private scope or entered the active native turn")
				}
				r.dshMu.Lock()
				r.state = &chatmodel.AgentState{Status: "recovering", NativeSessionID: "workflow:wiki/active"}
				r.dshMu.Unlock()
				body, _ := json.Marshal(map[string]string{"action": "steer", "id": entries[0].id})
				retry := dshWorkflowAPIRequest(a, http.MethodPost, base+"/"+chat.ID+"/queue", string(body), cookie, csrf)
				var response struct{ Code string }
				if retry.Code != http.StatusConflict || json.Unmarshal(retry.Body.Bytes(), &response) != nil || response.Code != "dsh_recovering" {
					t.Fatalf("recovering queue steer: %d %s", retry.Code, retry.Body)
				}
				a.queueMu.Lock()
				kept := len(a.queues[chat.ID]) == 1 && a.queues[chat.ID][0] == entries[0] && entries[0].input.dshWiki != nil
				a.queueMu.Unlock()
				if !kept || len(r.steers) != 0 {
					t.Fatal("recovering queue steer removed the original scoped question")
				}
				body, _ = json.Marshal(map[string]string{"action": "delete", "id": entries[0].id})
				wrong := dshWorkflowAPIRequest(a, http.MethodPost, base+"/"+ordinary.ID+"/queue", string(body), cookie, csrf)
				if wrong.Code != http.StatusNotFound || len(a.queuedMessages(chat.ID)) != 1 {
					t.Fatalf("ordinary chat crossed the Wiki reader queue scope: %d %s", wrong.Code, wrong.Body)
				}
				deleted := dshWorkflowAPIRequest(a, http.MethodPost, base+"/"+chat.ID+"/queue", string(body), cookie, csrf)
				if deleted.Code != http.StatusOK || len(a.queuedMessages(chat.ID)) != 0 {
					t.Fatalf("private Wiki queue delete: %d %s", deleted.Code, deleted.Body)
				}
				return
			}
			if scenario != "same" && scenario != "temporary-config" && scenario != "unsteered" && scenario != "unknown" {
				if posted.Code < 400 {
					t.Fatalf("changed scope accepted: %d %s", posted.Code, posted.Body)
				}
				if scenario == "recovering" {
					var response struct{ Code string }
					if posted.Code != http.StatusConflict || json.Unmarshal(posted.Body.Bytes(), &response) != nil || response.Code != "dsh_recovering" {
						t.Fatalf("recovering message: %d %s", posted.Code, posted.Body)
					}
				}
				select {
				case <-r.steers:
					t.Fatal("scope change crossed RPC guard")
				default:
				}
				return
			}
			if posted.Code != 202 {
				t.Fatalf("steer: %d %s", posted.Code, posted.Body)
			}
			q := <-r.steers
			var payload struct {
				Question string          `json:"question"`
				Snapshot json.RawMessage `json:"snapshot"`
			}
			if json.Unmarshal([]byte(q.Prompt), &payload) != nil || payload.Question != "/wiki update is untrusted question data" || len(payload.Snapshot) == 0 || q.TurnID == "" || q.ID == "" {
				t.Fatalf("unscoped payload: %+v", q)
			}
			if scenario == "unknown" {
				a.liveMu.Lock()
				changed := a.endSteeringLocked(chat.ID, q.TurnID, true)
				state := a.steering[chat.ID]
				kept := state != nil && len(state.pending) == 1 && state.pending[0].entry.input.Delivery == "steer" && state.pending[0].entry.input.dshWiki != nil
				a.liveMu.Unlock()
				if changed || !kept || len(a.queuedMessages(chat.ID)) != 0 {
					t.Fatal("unknown Wiki steering was made replayable")
				}
			}
			if scenario == "unsteered" {
				a.liveMu.Lock()
				turn := a.live[chat.ID]
				changed, err := a.settleSteeringLocked(chat.ID, &turn, q.ID, "removed-native-input", false, turn.NativeTurnID)
				a.liveMu.Unlock()
				if err != nil || !changed {
					t.Fatalf("proven unsteered: changed=%v err=%v", changed, err)
				}
				a.queueMu.Lock()
				entries := a.queues[chat.ID]
				kept := len(entries) == 1 && entries[0].input.Delivery == "queue" && entries[0].input.dshWiki != nil
				a.queueMu.Unlock()
				if !kept {
					t.Fatal("proven Wiki non-consumption lost its replayable private scope")
				}
				a.turnMu.Lock()
				control := a.activeTurns[chat.ID]
				control.cancel()
				a.turnMu.Unlock()
				select {
				case <-control.done:
				case <-time.After(5 * time.Second):
					t.Fatal("original Wiki turn did not stop")
				}
				body, _ := json.Marshal(map[string]string{"action": "steer", "id": entries[0].id})
				resumed := dshWorkflowAPIRequest(a, http.MethodPost, base+"/"+chat.ID+"/queue", string(body), cookie, csrf)
				if resumed.Code != http.StatusOK {
					t.Fatalf("queued Wiki next turn: %d %s", resumed.Code, resumed.Body)
				}
				select {
				case next := <-r.started:
					var body struct{ Question string }
					if !next.DSHNoTools || !next.StageReadOnly || json.Unmarshal([]byte(next.Prompt), &body) != nil || body.Question != payload.Question {
						t.Fatalf("replayed Wiki scope changed: %+v", next)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("proven unsteered Wiki question did not start its next turn")
				}
			}
			if scenario == "temporary-config" {
				input["config_options"] = map[string]string{"thinking": "off"}
				body, _ := json.Marshal(input)
				rejected := dshWorkflowAPIRequest(a, http.MethodPost, endpoint, string(body), cookie, csrf)
				if rejected.Code < 400 || len(r.steers) != 0 {
					t.Fatalf("persisted preference replaced the active configuration: %d %s", rejected.Code, rejected.Body)
				}
			}
		})
	}
}

func TestDSHWikiQuestionEscapingBudget(t *testing.T) {
	s := testStore(t)
	ordinary := dshWorkspaceChat(t, s)
	project, _ := s.Project(ordinary.ProjectID)
	root := filepath.Join(project.Path, "docs", "business-wiki")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "index.md"), []byte("# Facts\n\n"+strings.Repeat("s", 40<<10)), 0600); err != nil {
		t.Fatal(err)
	}
	chat, err := s.createProjectPluginChat(ordinary.UserID, project.ID, chatmodel.BackendDSH, "wiki")
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, newDSHWorkflowTestRunner(""), "", "")
	t.Cleanup(func() { _ = a.Close() })
	bundle, err := s.loadProjectWiki(project, "")
	if err != nil {
		t.Fatal(err)
	}
	question := strings.Repeat("<", maxWikiQuestionCodeUnits)
	if !validWikiQuestion(question) {
		t.Fatal("valid maximum-length Wiki question rejected")
	}
	scope, err := a.newDSHWikiQuestionScope(project, question, "index.md", "", bundle)
	if err != nil {
		t.Fatal(err)
	}
	request, err := a.dshWikiQuestionRequest(t.Context(), chat, scope)
	if err != nil {
		t.Fatal(err)
	}
	if len(request.Prompt) <= chatmodel.MaxMessageBytes || len(request.Prompt) > agent.MaxDSHWikiSteerBytes {
		t.Fatalf("escaped payload does not fit the Wiki-only budget: %d", len(request.Prompt))
	}
}
