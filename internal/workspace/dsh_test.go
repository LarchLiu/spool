package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"spool/internal/agent"
	"spool/internal/library"
	chatmodel "spool/internal/model"
)

type workspaceDSHRunner struct {
	fakeRunner
	dshMu                       sync.Mutex
	state                       *chatmodel.AgentState
	history                     agent.DSHHistory
	historyErr                  error
	prepareErr                  error
	snapshotOnly                bool
	events                      []agent.AgentEvent
	prepares, configures, reads int
}

func (r *workspaceDSHRunner) DSHPrepare(ctx context.Context, request agent.AgentRequest) (*chatmodel.AgentState, error) {
	r.dshMu.Lock()
	defer r.dshMu.Unlock()
	r.prepares++
	return r.prepareDSHLocked(ctx, request)
}
func (r *workspaceDSHRunner) DSHConfigure(ctx context.Context, request agent.AgentRequest) (*chatmodel.AgentState, error) {
	r.dshMu.Lock()
	defer r.dshMu.Unlock()
	r.configures++
	return r.prepareDSHLocked(ctx, request)
}
func (r *workspaceDSHRunner) prepareDSHLocked(ctx context.Context, request agent.AgentRequest) (*chatmodel.AgentState, error) {
	if r.prepareErr == nil && request.ReconcileConfig != nil {
		if err := request.ReconcileConfig(ctx, nil); err != nil {
			return nil, err
		}
	}
	r.state = &chatmodel.AgentState{NativeSessionID: "session:opaque/one", Status: "ready", Connected: true, Capabilities: chatmodel.AgentCapabilities{Config: true, ConfigCatalog: true, Resume: true}, ConfigOptions: []chatmodel.AgentConfigOption{{ID: "permission", Name: "Permission", Category: "permission", Type: "select", CurrentValue: "workspace-write", Options: []chatmodel.AgentConfigChoice{{Value: "workspace-write", Name: "Workspace write"}}}}}
	r.history = agent.DSHHistory{SessionID: r.state.NativeSessionID, WorkingDirectory: request.WorkingDirectory, Version: "header:1", Status: "available", Turns: []chatmodel.Turn{}, Parts: []chatmodel.Part{}}
	if r.snapshotOnly {
		return nil, r.prepareErr
	}
	return r.state, r.prepareErr
}
func (r *workspaceDSHRunner) DSHSnapshot(string) *chatmodel.AgentState {
	r.dshMu.Lock()
	defer r.dshMu.Unlock()
	return r.state
}
func (r *workspaceDSHRunner) DSHActiveConfig(context.Context, string, string) (*chatmodel.AgentState, error) {
	r.dshMu.Lock()
	defer r.dshMu.Unlock()
	return r.state, nil
}
func (r *workspaceDSHRunner) DSHHistory(context.Context, string) (agent.DSHHistory, error) {
	r.dshMu.Lock()
	defer r.dshMu.Unlock()
	r.reads++
	return r.history, r.historyErr
}
func (r *workspaceDSHRunner) DSHConfigCatalog(context.Context, string, ...chatmodel.AgentConfigSettings) ([]chatmodel.AgentConfigOption, error) {
	return []chatmodel.AgentConfigOption{{ID: "model", Name: "Model", Category: "model", Type: "select", CurrentValue: "private-current", Options: []chatmodel.AgentConfigChoice{{Value: "provider/model", Name: "Model"}}}, {ID: "effort", Name: "Thinking", Category: "thought_level", Type: "select", CurrentValue: "native-effort", Options: []chatmodel.AgentConfigChoice{{Value: "native-effort", Name: "Native"}}}}, nil
}
func (r *workspaceDSHRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	if request.MCP != nil || request.SystemPrompt != "" {
		return agent.AgentResult{}, errors.New("unexpected injected runtime configuration")
	}
	if _, err := r.DSHPrepare(ctx, request); err != nil {
		return agent.AgentResult{}, err
	}
	if request.BeforeTranscript != nil {
		if err := request.BeforeTranscript(ctx); err != nil {
			return agent.AgentResult{}, err
		}
	}
	if err := emit(agent.AgentEvent{Type: "session", SessionID: "session:opaque/one", WorkingDirectory: request.WorkingDirectory}); err != nil {
		return agent.AgentResult{}, err
	}
	if err := emit(agent.AgentEvent{Type: "turn", TurnID: "dsh:turn/one"}); err != nil {
		return agent.AgentResult{}, err
	}
	for _, event := range r.events {
		if err := emit(event); err != nil {
			return agent.AgentResult{}, err
		}
	}
	if err := emit(agent.AgentEvent{Type: "delta", Text: "native reply"}); err != nil {
		return agent.AgentResult{}, err
	}
	r.dshMu.Lock()
	r.history.Parts = []chatmodel.Part{{ID: "native-user", Role: "user", Kind: "text", Text: request.Prompt}, {ID: "native-assistant", Role: "assistant", Kind: "text", Text: "native reply"}}
	r.history.Turns = []chatmodel.Turn{{ID: "dsh:turn/one", NativeTurnID: "dsh:turn/one", Backend: chatmodel.BackendDSH, PartStart: 0, InputEnd: 1, PartEnd: 2, Status: chatmodel.StatusCompleted}}
	r.dshMu.Unlock()
	return agent.AgentResult{SessionID: "session:opaque/one", TurnID: "dsh:turn/one", Text: "native reply"}, nil
}

func dshWorkspaceChat(t *testing.T, s *Store) chatmodel.Session {
	t.Helper()
	u := testUser(t, s, "dsh-owner")
	p := testProject(t, s, u)
	if err := s.saveAgent(AgentInfo{Backend: chatmodel.BackendDSH, Enabled: true, Installed: true}); err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateChat(u.ID, p.ID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}
	return chat
}

func TestDSHCapabilityNegotiation(t *testing.T) {
	agents := []AgentInfo{{Backend: chatmodel.BackendCodex}, {Backend: chatmodel.BackendAntigravity}, {Backend: chatmodel.BackendDSH}}
	for _, tc := range []struct {
		header, query string
		want          int
	}{{"", "", 1}, {"agent-profiles-v1", "", 2}, {"dsh-native-v1", "", 1}, {"agent-profiles-v1, dsh-native-v1", "", 3}, {"", "?agent_profiles=1&dsh_native=1", 3}, {"", "?agent_profiles=1", 2}} {
		r := httptest.NewRequest("GET", "/api/agents"+tc.query, nil)
		r.Header.Set("X-Spool-Client-Capabilities", tc.header)
		if got := agentsForClient(r, agents); len(got) != tc.want {
			t.Fatalf("header=%q query=%q agents=%+v", tc.header, tc.query, got)
		}
	}
}

func TestDSHPublicConfigAndNativeHistory(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	runner := &workspaceDSHRunner{}
	app := NewApp(s, runner, "", "")
	t.Cleanup(func() { app.Close() })
	cookie, csrf := loginRequest(t, app, "dsh-owner")
	request := func(method, path, body, capabilities string) *httptest.ResponseRecorder {
		r := localRequest(method, path, strings.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Spool-Client-Capabilities", capabilities)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	const caps = "agent-profiles-v1, dsh-native-v1"
	if w := request("GET", "/api/chats/"+chat.ID, "", "agent-profiles-v1"); w.Code != 409 || !strings.Contains(w.Body.String(), "dsh_native_required") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request("GET", "/api/chats/"+chat.ID+"/agent", "", caps); w.Code != 200 || runner.prepares != 0 || runner.reads != 0 {
		t.Fatal("GET activated DSH", w.Code, w.Body.String())
	}
	catalogPath := "/api/agents/config?project_id=" + chat.ProjectID + "&backend=" + string(chat.Backend)
	if w := request("GET", catalogPath, "", caps); w.Code != 200 || strings.Contains(w.Body.String(), "private-current") || !strings.Contains(w.Body.String(), "provider/model") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request("POST", "/api/chats/"+chat.ID+"/agent/config", `{"unknown":true}`, caps); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request("POST", "/api/chats/"+chat.ID+"/agent/config", `{"config_options":{"permission":"workspace-write"}}`, caps); w.Code != 200 || strings.Contains(w.Body.String(), "session:opaque/one") {
		t.Fatal(w.Code, w.Body.String())
	}
	if runner.configures != 1 || runner.prepares != 0 || runner.reads != 0 {
		t.Fatalf("configuration used preparation or history: configures=%d prepares=%d reads=%d", runner.configures, runner.prepares, runner.reads)
	}
	if w := request("POST", "/api/chats/"+chat.ID+"/agent", `{}`, caps); w.Code != 200 || runner.prepares != 1 || runner.configures != 1 || runner.reads != 0 {
		t.Fatal("explicit preparation did not use its own entry point", w.Code, w.Body.String())
	}
	meta, _ := s.getSession(chat.ID)
	if meta.NativeSessionID != "session:opaque/one" {
		t.Fatal("opaque session binding missing", meta)
	}
	result, err := app.runTurn(t.Context(), chat.ID, "native prompt", nil, chatmodel.CodexOptions{ReasoningEffort: "native-effort"})
	if err != nil || result.Text != "native reply" {
		t.Fatal(result, err)
	}
	loaded, ok := s.Get(chat.ID)
	if !ok || loaded.History != nil && loaded.History.Error != "" || len(loaded.Transcript.Parts) != 2 || loaded.Transcript.Parts[1].ID != "native-assistant" || loaded.NativeHistory == nil || loaded.NativeHistory.Status != "available" {
		t.Fatalf("native history=%+v", loaded)
	}
	assertNoStoredHistoryBodyTables(t, s)
	var voiceRows int
	if err := s.db.QueryRow(`SELECT count(*) FROM voice_messages`).Scan(&voiceRows); err != nil || voiceRows != 0 {
		t.Fatal(voiceRows, err)
	}
	runner.dshMu.Lock()
	runner.historyErr = errors.New("source unavailable")
	runner.dshMu.Unlock()
	if w := request("GET", "/api/chats/"+chat.ID+"/history", "", caps); w.Code != http.StatusServiceUnavailable {
		t.Fatal("missing source returned empty history", w.Code, w.Body.String())
	}
	runner.dshMu.Lock()
	runner.historyErr = nil
	runner.history.WorkingDirectory = t.TempDir()
	runner.dshMu.Unlock()
	loaded, _ = s.Get(chat.ID)
	if loaded.History == nil || loaded.History.Error == "" {
		t.Fatal("wrong workspace source accepted", loaded)
	}
}

func TestDSHLiveToolResultsStayPairedWithCalls(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	runner := &workspaceDSHRunner{}
	for _, id := range []string{"a", "b"} {
		runner.events = append(runner.events, agent.AgentEvent{Type: "part", Part: &chatmodel.Part{ID: id, Role: "assistant", Kind: "tool_use", Name: "read_file", Text: `{"path":"` + id + `"}`, Replace: true, Native: &chatmodel.ToolNative{Status: chatmodel.ToolRunning}}})
	}
	// 重复快照及交错结果都必须按调用 ID 更新，不能覆盖调用或累积结果行。
	for range 3 {
		for _, id := range []string{"a", "b"} {
			runner.events = append(runner.events, agent.AgentEvent{Type: "tool", Part: &chatmodel.Part{ID: id, Role: "tool", Kind: "tool_result", Text: id + " output", Replace: true, Native: &chatmodel.ToolNative{Status: chatmodel.ToolCompleted}}})
		}
	}
	runner.events = append(runner.events, agent.AgentEvent{Type: "tool", Part: &chatmodel.Part{ID: "b", Role: "tool", Kind: "tool_result", Replace: true, Native: &chatmodel.ToolNative{Status: chatmodel.ToolFailed}}})
	app := NewApp(s, runner, "", "")
	t.Cleanup(func() { app.Close() })
	results := map[string]chatmodel.Part{}
	_, err := app.runTurn(t.Context(), chat.ID, "read both files", func(event agent.AgentEvent) error {
		if event.Type != "tool" {
			return nil
		}
		results[event.Part.ID] = *event.Part
		live, ok := s.runtimeTurn(chat.ID)
		if !ok {
			t.Fatal("running turn missing")
		}
		calls := map[string]chatmodel.Part{}
		outputs := map[string]chatmodel.Part{}
		for _, part := range live.Parts {
			switch part.Kind {
			case "tool_use":
				if _, exists := calls[part.ID]; exists {
					t.Fatalf("duplicate tool call: %+v", live.Parts)
				}
				calls[part.ID] = part
			case "tool_result":
				if _, exists := outputs[part.ID]; exists {
					t.Fatalf("duplicate tool result: %+v", live.Parts)
				}
				outputs[part.ID] = part
			}
		}
		if len(calls) != 2 || len(outputs) != len(results) {
			t.Fatalf("live calls/results lost pairing: %+v", live.Parts)
		}
		for id, expected := range results {
			if calls[id].Name != "read_file" || calls[id].Text != `{"path":"`+id+`"}` || outputs[id].Text != expected.Text || outputs[id].Tool == nil || outputs[id].Tool.Status != expected.Native.Status {
				t.Fatalf("call/result metadata lost: %+v", live.Parts)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDSHPreparationFailurePreservesNativeBinding(t *testing.T) {
	for _, snapshotOnly := range []bool{false, true} {
		name := "returned state"
		if snapshotOnly {
			name = "snapshot fallback"
		}
		t.Run(name, func(t *testing.T) {
			s := testStore(t)
			chat := dshWorkspaceChat(t, s)
			runner := &workspaceDSHRunner{prepareErr: errors.New("configuration failed after creation"), snapshotOnly: snapshotOnly}
			app := NewApp(s, runner, "", "")
			t.Cleanup(func() { app.Close() })
			cookie, csrf := loginRequest(t, app, "dsh-owner")
			r := localRequest("POST", "/api/chats/"+chat.ID+"/agent", strings.NewReader(`{}`))
			r.AddCookie(cookie)
			r.Header.Set("X-CSRF-Token", csrf)
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1")
			w := httptest.NewRecorder()
			app.ServeHTTP(w, r)
			if w.Code != http.StatusConflict {
				t.Fatal(w.Code, w.Body.String())
			}
			meta, _ := s.getSession(chat.ID)
			if meta.NativeSessionID != "session:opaque/one" {
				t.Fatal("created native session lost after preparation failure", meta)
			}
			if err := s.checkDSHBinding(meta); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDSHNativeHistorySurvivesStoreReopen(t *testing.T) {
	root := t.TempDir()
	s, err := openTestStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	chat := dshWorkspaceChat(t, s)
	if err := s.SetNativeSession(chat.ID, "session:opaque/one"); err != nil {
		t.Fatal(err)
	}
	directory, err := s.sessionDirectory(chat)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	runner := &workspaceDSHRunner{history: agent.DSHHistory{
		SessionID: "session:opaque/one", WorkingDirectory: directory, Version: "header:2", Status: "available",
		Parts: []chatmodel.Part{{ID: "native-only", Role: "assistant", Kind: "text", Text: "loaded from DSH after restart"}},
		Turns: []chatmodel.Turn{{ID: "native-turn", PartStart: 0, InputEnd: 0, PartEnd: 1, Status: chatmodel.StatusCompleted}},
	}}
	app := NewApp(s, runner, "", "")
	defer app.Close()
	loaded, ok := s.Get(chat.ID)
	if !ok || loaded.History != nil && loaded.History.Error != "" || len(loaded.Turns) != 1 || loaded.Turns[0].Reply != "loaded from DSH after restart" || loaded.Transcript.Parts[0].ID != "native-only" {
		t.Fatalf("native history after reopen=%+v", loaded)
	}
	assertNoStoredHistoryBodyTables(t, s)
}

func TestDSHStopWaitsForNativeConfirmation(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	app := NewApp(s, &workspaceDSHRunner{}, "", "")
	t.Cleanup(func() { app.Close() })
	turn, err := s.BeginTurn(chat.ID, "native request")
	if err != nil {
		t.Fatal(err)
	}
	app.turnMu.Lock()
	ctx, control := app.registerTurn(t.Context(), chat.ID, turn.ID)
	app.turnMu.Unlock()
	defer app.releaseTurn(chat.ID, control)
	r := localRequest("POST", "/api/chats/"+chat.ID+"/stop", strings.NewReader(`{"turn_id":"`+turn.ID+`"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	app.stopTurnResponse(w, r, chat, chat.UserID)
	if w.Code != http.StatusAccepted || ctx.Err() != context.Canceled {
		t.Fatal(w.Code, w.Body.String(), ctx.Err())
	}
	meta, _ := s.getSession(chat.ID)
	if meta.Status != chatmodel.StatusRunning {
		t.Fatal("stop request fabricated a terminal state", meta.Status)
	}
	select {
	case <-control.done:
		t.Fatal("admission released before native confirmation")
	default:
	}
	result := agent.AgentResult{AgentState: &chatmodel.AgentState{NativeSessionID: "session:partial/failure", Cleanup: "cleanup_unverified"}}
	if err := s.finishTurn(chat.ID, turn.ID, result, context.Canceled, chatmodel.StatusStopped, ""); err != nil {
		t.Fatal(err)
	}
	meta, _ = s.getSession(chat.ID)
	if meta.NativeSessionID != "session:partial/failure" || meta.Status != chatmodel.StatusInterrupted {
		t.Fatal("unverified cleanup or partial binding lost", meta)
	}
	if err := s.checkDSHBinding(meta); err != nil {
		t.Fatal(err)
	}
}

func TestDSHRejectsSelectedResourcesAndSharesNativeLease(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	app := NewApp(s, &workspaceDSHRunner{}, "", "")
	// 本例验证关闭 bridge 时的资源拒绝与原生租约，不依赖产品默认值。
	app.settings.DSHMCPBridgeEnabled = false
	t.Cleanup(func() { app.Close() })
	if err := app.validateDSHInput(chat, messageInput{Message: "ordinary text"}, chatmodel.CodexOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := app.validateDSHInput(chat, messageInput{Message: "ordinary text", MCPServers: []string{"spool_federation"}}, chatmodel.CodexOptions{}); err == nil {
		t.Fatal("explicit unsupported MCP silently dropped")
	}
	if _, err := s.db.Exec(`INSERT INTO chat_mcp_overrides(session_id,ids_json) VALUES(?,?)`, chat.ID, `["missing-resource"]`); err != nil {
		t.Fatal(err)
	}
	if err := app.validateDSHInput(chat, messageInput{Message: "ordinary text"}, chatmodel.CodexOptions{}); err == nil {
		t.Fatal("missing selected resource silently dropped")
	}
	if _, err := s.db.Exec(`DELETE FROM chat_mcp_overrides WHERE session_id=?`, chat.ID); err != nil {
		t.Fatal(err)
	}
	skill := saveLibrarySkill(t, s)
	skill.Enabled = false
	if _, err := s.SaveLibraryItem(skill); err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := saveProjectLibraryBindings(tx, chat.ProjectID, &library.Bindings{Skills: []string{skill.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := app.validateDSHInput(chat, messageInput{Message: "ordinary text"}, chatmodel.CodexOptions{}); err == nil {
		t.Fatal("disabled selected Skill silently dropped")
	}
	chat.NativeSessionID = "shared-native-session"
	release, err := app.acquireNativeSessionLease(chat)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	other := chat
	other.ID = chatmodel.NewID()
	if second, err := app.acquireNativeSessionLease(other); err == nil {
		second()
		t.Fatal("concurrent native owner admitted")
	}
	release()
	second, err := app.acquireNativeSessionLease(other)
	if err != nil {
		t.Fatal("released native lease stayed busy", err)
	}
	second()
}

func TestDSHDefaultsAndSourceBinding(t *testing.T) {
	s := testStore(t)
	infos, err := s.Agents()
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range infos {
		if info.Backend == chatmodel.BackendDSH {
			if info.Enabled || info.Transport != "dsh-native" || info.Capabilities == nil || *info.Capabilities != (chatmodel.AgentCapabilities{}) {
				t.Fatal(info)
			}
		}
	}
	chat := dshWorkspaceChat(t, s)
	if err := s.SetNativeSession(chat.ID, "opaque:/native-session"); err != nil {
		t.Fatal(err)
	}
	chat, _ = s.getSession(chat.ID)
	if err := s.checkDSHBinding(chat); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DSH_HOME", t.TempDir())
	if err := s.checkDSHBinding(chat); err == nil {
		t.Fatal("changed home accepted")
	}
	state, err := json.Marshal(chatmodel.AgentState{NativeSessionID: "private"})
	if err != nil || strings.Contains(string(state), "private") {
		t.Fatal(string(state), err)
	}
}

func TestDSHInputErrorsLeaseConflictDelegationGuardAndPreValidation(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	runner := &workspaceDSHRunner{}
	app := NewApp(s, runner, "", "")
	t.Cleanup(func() { app.Close() })
	cookie, csrf := loginRequest(t, app, "dsh-owner")
	const caps = "agent-profiles-v1, dsh-native-v1"
	postJSON := func(path, body string) *httptest.ResponseRecorder {
		r := localRequest("POST", path, strings.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Spool-Client-Capabilities", caps)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}

	// 1. validateDSHInput 返回 agentInputError，队列排空与在线入队均识别为需编辑/400。
	if err := app.validateDSHInput(chat, messageInput{Message: "/help"}, chatmodel.CodexOptions{}); err == nil || !queuedMessageNeedsEdit(err) {
		t.Fatalf("expected queuedMessageNeedsEdit=true for DSH input error, got %v", err)
	}
	if _, err := s.BeginTurn(chat.ID, "active turn"); err != nil {
		t.Fatal(err)
	}
	if w := postJSON("/api/chats/"+chat.ID+"/messages", `{"message":"/help","delivery":"queue"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid queued DSH input, got %d: %s", w.Code, w.Body.String())
	}

	// 2. multipart 畸形 config_options 返回中性错误信息。
	var multipartBody bytes.Buffer
	mw := multipart.NewWriter(&multipartBody)
	_ = mw.WriteField("message", "hello")
	_ = mw.WriteField("backend", string(chatmodel.BackendDSH))
	_ = mw.WriteField("config_options", "{broken")
	_ = mw.Close()
	mr := localRequest("POST", "/api/chats/"+chat.ID+"/messages", &multipartBody)
	mr.AddCookie(cookie)
	mr.Header.Set("X-CSRF-Token", csrf)
	mr.Header.Set("Content-Type", mw.FormDataContentType())
	mr.Header.Set("X-Spool-Client-Capabilities", caps)
	mwRec := httptest.NewRecorder()
	app.ServeHTTP(mwRec, mr)
	if mwRec.Code != http.StatusBadRequest || !strings.Contains(mwRec.Body.String(), "Invalid Agent configuration") {
		t.Fatalf("expected neutral Invalid Agent configuration error, got %d: %s", mwRec.Code, mwRec.Body.String())
	}

	// 3. runTurn 在 BeginTurn 之前按传入 options 校验 DSH 配置，不落库非法 turn。
	idleChat, err := s.CreateChat(chat.UserID, chat.ProjectID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}
	invalidOptions := chatmodel.CodexOptions{ConfigOptions: chatmodel.AgentConfigSettings{"model": json.RawMessage(`{"nested":true}`)}}
	if _, err := app.runTurn(t.Context(), idleChat.ID, "hello", nil, invalidOptions); err == nil {
		t.Fatal("expected runTurn to reject invalid DSH ConfigOptions")
	}
	if loaded, ok := s.Get(idleChat.ID); !ok || len(loaded.Turns) != 0 {
		t.Fatalf("invalid runTurn persisted turn: %+v", loaded.Turns)
	}

	// 4. DSH 原生会话租约冲突在提交消息时返回 409，且旧快照（NativeSessionID 为空）也能在加锁后感知最新绑定。
	if err := s.SetNativeSession(idleChat.ID, "dsh:shared-lease"); err != nil {
		t.Fatal(err)
	}
	bound, _ := s.getSession(idleChat.ID)
	release, err := app.acquireNativeSessionLease(bound)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if w := postJSON("/api/chats/"+idleChat.ID+"/messages", `{"message":"hello"}`); w.Code != http.StatusConflict {
		t.Fatalf("expected 409 for busy DSH native lease, got %d: %s", w.Code, w.Body.String())
	}
	staleSnapshot := bound
	staleSnapshot.NativeSessionID = ""
	if err := app.startTurnWithContext(t.Context(), staleSnapshot, messageInput{Message: "hello"}, chatmodel.CodexOptions{}, nil); !errors.Is(err, errNativeSessionBusy) {
		t.Fatalf("expected stale DSH snapshot to observe active lease via errNativeSessionBusy, got %v", err)
	}
	release()

	// 5. executeTurn 在 DSH 分支保留已注册的 federationDelegationGuard 回调。
	delegatedChat, err := s.CreateChat(chat.UserID, chat.ProjectID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	guard := federationDelegationGuard(func(context.Context, string) error {
		calls++
		if calls > 1 {
			return errors.New("delegation revoked during prepare")
		}
		return nil
	})
	ctx := context.WithValue(t.Context(), federationDelegationGuardKey{}, guard)
	if _, err := app.runTurn(ctx, delegatedChat.ID, "delegated prompt", nil); err == nil || !strings.Contains(err.Error(), "delegation revoked during prepare") {
		t.Fatalf("expected chained delegation guard to reject DSH turn, calls=%d err=%v", calls, err)
	}
	if calls < 2 {
		t.Fatalf("expected delegation guard to run before and inside DSH BeforeTranscript, got %d calls", calls)
	}
}
