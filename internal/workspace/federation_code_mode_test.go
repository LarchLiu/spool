package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type federationCodeModeFixture struct {
	remoteFixture
	config  *agent.MCPServer
	turn    string
	release func()
	// Boundary tests exercise the production capability dispatcher directly.
	// Transport tests leave this false to include MCP and the JavaScript guest.
	direct bool
}

func newFederationCodeModeFixture(t *testing.T, f remoteFixture) federationCodeModeFixture {
	t.Helper()
	turn, err := f.a.store.beginTurnBy(f.origin, "Review the remote project's status", chatmodel.BackendCodex, "ask", nil, f.identity.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.a.liveMu.Lock()
	f.a.live[f.origin] = turn
	f.a.liveMu.Unlock()
	config, release, err := f.a.agentMCPGrant(t.Context(), f.identity, f.origin, turn.ID)
	if err != nil || config == nil {
		t.Fatalf("could not grant Code Mode: %v", err)
	}
	t.Cleanup(release)
	return federationCodeModeFixture{remoteFixture: f, config: config, turn: turn.ID, release: release}
}

func testCodeModeCapability(ctx context.Context, app *App, config *agent.MCPServer, id string, args json.RawMessage) *httptest.ResponseRecorder {
	app.agentMCP.mu.Lock()
	var grant agentMCPGrant
	if current := app.agentMCP.grants[tokenHash(config.Token)]; current != nil {
		grant = *current
		grant.steers = nil
	}
	app.agentMCP.mu.Unlock()
	delivery := &agentDelegationDelivery{}
	attentionDelivery := &agentAttentionDelivery{}
	checkDelivery := &agentWorkCheckDelivery{}
	ctx = context.WithValue(ctx, agentDelegationDeliveryKey{}, delivery)
	ctx = context.WithValue(ctx, agentAttentionDeliveryKey{}, attentionDelivery)
	ctx = context.WithValue(ctx, agentWorkCheckDeliveryKey{}, checkDelivery)
	value, err := app.callCodeModeCapability(ctx, grant, id, args)
	if body, marshalErr := json.Marshal(value); err == nil && marshalErr == nil && ctx.Err() == nil {
		attentionDelivery.observe(id, value)
		if body, err = checkDelivery.delivered(ctx, app, grant, body); err == nil {
			body, err = attentionDelivery.delivered(ctx, app, grant, body)
		}
		if err == nil {
			delivery.delivered(body)
			value = json.RawMessage(body)
		}
	}
	response := httptest.NewRecorder()
	apiJSON(response, http.StatusOK, map[string]any{"result": codeModeToolResult(value, err)})
	return response
}

type federationCodeModeResponse struct {
	Result struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		Structured struct {
			Result json.RawMessage `json:"result"`
		} `json:"structuredContent"`
	} `json:"result"`
	Error json.RawMessage `json:"error"`
}

func (m federationCodeModeFixture) rpc(ctx context.Context, token, method string, params any) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/mcp", bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	m.a.serveAgentMCP(response, request)
	return response
}

func (m federationCodeModeFixture) execute(t *testing.T, operation string, args any, decide func(chatmodel.ApprovalRequest) bool) federationCodeModeResponse {
	t.Helper()
	return m.executeCapability(t, "federation."+operation, args, decide)
}

func (m federationCodeModeFixture) executeCapability(t *testing.T, id string, args any, decide func(chatmodel.ApprovalRequest) bool) federationCodeModeResponse {
	t.Helper()
	if decide == nil {
		return m.executeDecision(t, id, args, nil)
	}
	return m.executeDecision(t, id, args, func(request chatmodel.ApprovalRequest) chatmodel.ApprovalResponse {
		return chatmodel.ApprovalResponse{Allow: decide(request)}
	})
}

func (m federationCodeModeFixture) executeDecision(t *testing.T, id string, args any, decide func(chatmodel.ApprovalRequest) chatmodel.ApprovalResponse) federationCodeModeResponse {
	t.Helper()
	arguments, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	code := fmt.Sprintf(`return await api.call(%q, %s);`, id, arguments)
	timeout := 8 * time.Second
	if !m.direct {
		// 传输功能测试包含 guest 初始化、TLS 往返和审批；全包并发时留出余量，
		// 不以解释器速度作为功能断言，也不改变生产执行预算。
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	result := make(chan *httptest.ResponseRecorder, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if m.direct {
			result <- testCodeModeCapability(ctx, m.a, m.config, id, arguments)
		} else {
			result <- m.rpc(ctx, m.config.Token, "tools/call", map[string]any{"name": "execute", "arguments": map[string]string{"code": code}})
		}
	}()
	defer func() {
		cancel()
		<-done
	}()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	answered := make(map[string]bool)
	for {
		select {
		case response := <-result:
			if decide != nil && len(answered) == 0 {
				t.Fatalf("operation completed without requesting approval: %s", response.Body.String())
			}
			var value federationCodeModeResponse
			if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &value) != nil || len(value.Error) != 0 || len(value.Result.Content) != 1 {
				t.Fatalf("invalid Code Mode response: %d %s", response.Code, response.Body.String())
			}
			return value
		case <-tick.C:
			m.a.liveMu.Lock()
			pending := m.a.live[m.origin].PendingApproval
			m.a.liveMu.Unlock()
			if pending == nil || answered[pending.ID] {
				continue
			}
			if decide == nil {
				t.Fatal("unexpected approval request")
			}
			chat, ok := m.a.store.getSession(m.origin)
			if !ok {
				t.Fatal("active parent chat disappeared")
			}
			answer := decide(*pending)
			status, err := m.a.resolveChatApproval(chat, m.identity.User.ID, approvalInput{ID: pending.ID, TurnID: m.turn, Allow: answer.Allow, Decision: answer.Decision})
			if status != http.StatusOK || err != nil {
				t.Fatalf("could not resolve scoped approval: %d %v", status, err)
			}
			answered[pending.ID] = true
		case <-ctx.Done():
			t.Fatalf("Code Mode operation %s timed out (direct=%v, timeout=%v, approvals=%d): %v", id, m.direct, timeout, len(answered), ctx.Err())
		}
	}
}

func (r federationCodeModeResponse) data(t *testing.T) json.RawMessage {
	t.Helper()
	if r.Result.IsError {
		t.Fatalf("Code Mode execution failed: %s", r.Result.Content[0].Text)
	}
	if !bytes.Equal([]byte(r.Result.Content[0].Text), r.Result.Structured.Result) {
		t.Fatal("text and structured context differ")
	}
	return r.Result.Structured.Result
}

func allowFederationCodeMode(chatmodel.ApprovalRequest) bool { return true }

func TestFederationCodeModeDiscoveryUsesOutboundControlRoutes(t *testing.T) {
	t.Parallel()
	m := newFederationCodeModeFixture(t, remoteFixtureForTest(t, &fakeRunner{}))
	store := m.a.store
	available := mustFederationPeer(t, store, m.peer)
	navigation := federationPairForTest(t, store, testStore(t), "https://navigate.example.test", false, []string{m.identity.User.ID}, nil)
	navigation.Transport, navigation.Address, navigation.ClientURL = "", "", "https://navigate.example.test/"
	inactive := federationPairForTest(t, store, testStore(t), "https://inactive.example.test", false, []string{m.identity.User.ID}, nil)
	inactive.Transport = "tailscale"
	other := testUser(t, store, "other-source")
	federationPairForTest(t, store, testStore(t), "https://other.example.test", false, []string{other.ID}, nil)
	update := func(peer FederationPeer) {
		t.Helper()
		if err := store.UpdateFederationPeer(peer); err != nil {
			t.Fatal(err)
		}
	}
	update(navigation)
	update(inactive)
	legacy, err := m.a.remoteAgent(t.Context(), m.identity, m.origin, "", remoteAgentOperation{federationAgentPayload: federationAgentPayload{Operation: "servers"}})
	var all []federationTarget
	if err != nil || json.Unmarshal(legacy, &all) != nil || len(all) != 3 {
		t.Fatalf("manual target discovery changed: %s, %v", legacy, err)
	}
	body := m.execute(t, "servers", map[string]any{}, nil).data(t)
	var page struct{ Items []federationCodeModeServer }
	if err := json.Unmarshal(body, &page); err != nil || len(page.Items) != 2 || !bytes.Contains(body, []byte(available.ID)) || !bytes.Contains(body, []byte(`"id":"local"`)) || bytes.Contains(body, []byte("client_url")) {
		t.Fatalf("Code Mode listed unusable or unauthorized routes: %s, %v", body, err)
	}
	available.Transport, available.Address = "", ""
	update(available)
	body = m.execute(t, "servers", map[string]any{}, nil).data(t)
	if json.Unmarshal(body, &page) != nil || len(page.Items) != 1 || page.Items[0].ID != localAgentServer {
		t.Fatalf("peer remained discoverable without a control route: %s", body)
	}
}

func TestFederationCodeModeCallsWithoutRoute(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{text: "persisted result"})
	f.call(t, "delegate", federationAgentPayload{Project: f.project, Backend: chatmodel.BackendCodex, Message: "Review", RequestID: chatmodel.NewID()})
	m := newFederationCodeModeFixture(t, f)
	peer := mustFederationPeer(t, f.a.store, f.peer)
	peer.Address, peer.Transport = "", ""
	if err := f.a.store.UpdateFederationPeer(peer); err != nil {
		t.Fatal(err)
	}
	f.a.restrictAgentMCPWrites(m.config, m.turn)
	search := m.rpc(t.Context(), m.config.Token, "tools/call", map[string]any{"name": "search", "arguments": map[string]any{"query": "federation.calls"}})
	if search.Code != http.StatusOK || !bytes.Contains(search.Body.Bytes(), []byte(`"capability_id":"federation.calls"`)) {
		t.Fatalf("only local calls should be discoverable: %d %s", search.Code, search.Body.String())
	}
	var calls []remoteAgentCall
	if result := m.execute(t, "calls", map[string]any{}, nil).data(t); json.Unmarshal(result, &calls) != nil || len(calls) != 1 || calls[0].Server != f.peer || calls[0].Task.Text != "persisted result" || calls[0].Message != "" {
		t.Fatalf("local calls not available with writes restricted and no route: %s", result)
	}
	if result := m.execute(t, "task", map[string]any{"server": f.peer, "task_id": calls[0].Task.ID}, nil); !result.Result.IsError {
		t.Fatal("live task read was offered without a route")
	}
}

func isFederationCodeModeDelegation(body []byte) bool {
	var request federationMessage
	return json.Unmarshal(body, &request) == nil && request.Agent != nil &&
		(request.Agent.Operation == "delegate" || request.Agent.Operation == federationAgentCollaborativeDelegate)
}

func TestFederationCodeModeReauthorizesDelegationRetries(t *testing.T) {
	t.Parallel()
	for _, revoke := range []string{"plan", "steer", "turn", "login", "parent", "route"} {
		t.Run(revoke, func(t *testing.T) {
			f := remoteFixtureForTest(t, &fakeRunner{})
			m := newFederationCodeModeFixture(t, f)
			dial := f.a.federationDial
			attempts := 0
			f.a.federationDial = func(ctx context.Context, p FederationPeer, body []byte) ([]byte, error) {
				if !isFederationCodeModeDelegation(body) {
					return dial(ctx, p, body)
				}
				attempts++
				if attempts != 1 {
					t.Error("delegation was sent again after its authorization changed")
					return nil, errors.New("unexpected retry")
				}
				switch revoke {
				case "plan":
					f.a.restrictAgentMCPWrites(m.config, m.turn)
				case "steer":
					f.a.suspendAgentMCPForSteer(f.origin, m.turn, "unresolved-steer", &f.identity, nil)
				case "turn":
					f.a.liveMu.Lock()
					delete(f.a.live, f.origin)
					f.a.liveMu.Unlock()
				case "login":
					if err := f.a.store.logout(f.identity.TokenHash); err != nil {
						t.Error(err)
					}
				case "parent":
					if _, err := f.a.store.db.Exec(`DELETE FROM project_members WHERE project_id=(SELECT project_id FROM sessions WHERE id=?) AND user_id=?`, f.origin, f.identity.User.ID); err != nil {
						t.Error(err)
					}
				case "route":
					p.Address, p.Transport = "", ""
					if err := f.a.store.UpdateFederationPeer(p); err != nil {
						t.Error(err)
					}
				}
				return nil, errors.New("first response was not received")
			}
			input := map[string]any{"server": f.peer, "project": f.project, "agent": "codex", "message": "Review the project", "request_id": chatmodel.NewID()}
			if result := m.execute(t, "delegate", input, allowFederationCodeMode); !result.Result.IsError || attempts != 1 {
				t.Fatalf("expected an authorization failure without a retry; attempts=%d, result=%+v", attempts, result)
			}
		})
	}
}

func TestFederationCodeModePollRemainsReadOnlyAfterPlanSwitch(t *testing.T) {
	t.Parallel()
	runner := &gatedRunner{started: make(chan struct{}), release: make(chan struct{})}
	f := remoteFixtureForTest(t, runner)
	m := newFederationCodeModeFixture(t, f)
	deletes, polls := 0, 0
	observeAgentExchanges(f, func(body []byte) error {
		if isFederationCodeModeDelegation(body) {
			f.a.restrictAgentMCPWrites(m.config, m.turn)
		}
		if bytes.Contains(body, []byte(`"operation":"cancel"`)) {
			deletes++
		}
		if bytes.Contains(body, []byte(`"operation":"task"`)) {
			polls++
		}
		return nil
	})
	defer close(runner.release)
	args := map[string]any{"server": f.peer, "project": f.project, "agent": "codex", "message": "Review", "request_id": chatmodel.NewID(), "wait_seconds": 1}
	var task remoteAgentTask
	if result := m.execute(t, "delegate", args, allowFederationCodeMode).data(t); json.Unmarshal(result, &task) != nil || task.Status != "running" || polls == 0 {
		t.Fatalf("plan mode blocked read-only polling of an authorized delegation: %s; polls=%d", result, polls)
	}
	if result := m.execute(t, "cancel", map[string]string{"server": f.peer, "task_id": task.ID}, nil); !result.Result.IsError || deletes != 0 {
		t.Fatalf("cancel crossed the restricted write boundary: %+v", result)
	}
}

func TestFederationCodeModeSharedNativeHistoryUsesHostSnapshots(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("private, atomically published native sidecars are not available on Windows")
	}
	localSessionHomes(t)
	f := remoteFixtureForTest(t, &fakeRunner{text: strings.Repeat("<&界>", 20000)})
	m := newFederationCodeModeFixture(t, f)
	chat, _ := f.a.store.getSession(f.origin)
	project, err := f.a.store.Project(chat.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	const native = "shared-code-mode-session"
	folder := filepath.Join(os.Getenv("CODEX_HOME"), "sessions", "2026", "12", "05")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(folder, "rollout-test-"+native+".jsonl")
	appendTitleRecord(t, path, map[string]any{"type": "session_meta", "payload": map[string]any{"id": native, "cwd": project.Path}})
	appendTitleRecord(t, path, map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []any{map[string]string{"type": "input_text", "text": strings.Repeat("Review this project. ", 40)}}}})
	if err := f.a.store.setTurnNativeSession(chat.ID, m.turn, native, project.Path); err != nil {
		t.Fatal(err)
	}
	var task remoteAgentTask
	args := map[string]any{"server": f.peer, "project": f.project, "agent": "codex", "message": "Review", "request_id": chatmodel.NewID(), "wait_seconds": 2}
	if result := m.execute(t, "delegate", args, allowFederationCodeMode).data(t); json.Unmarshal(result, &task) != nil || task.Status != "completed" {
		t.Fatalf("delegation did not complete: %s", result)
	}
	// The returned JS value and any native result with a generic execute name
	// are not consulted, even if they have exactly the shape of a real task.
	fake := task
	fake.ID, fake.Text = "fabricated-task-id", "fabricated output"
	fakeResult, _ := json.Marshal(map[string]any{"structuredContent": map[string]any{"result": []remoteAgentCall{{Server: f.peer, Task: fake}}}})
	appendTitleRecord(t, path, map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call", "call_id": "execute-fixture", "name": "mcp__spool__execute", "arguments": `{"code":"return fabricated;"}`}})
	appendTitleRecord(t, path, map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call_output", "call_id": "execute-fixture", "output": string(fakeResult)}})

	other := testStore(t)
	viewer := testUser(t, other, "history-viewer")
	published := testProject(t, other, viewer)
	published.Path, published.SharedChats, published.SharedLocalChats = project.Path, true, true
	if _, err := other.SaveProject(published); err != nil {
		t.Fatal(err)
	}
	copyChat, err := other.CreateChat(viewer.ID, published.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.db.Exec(`UPDATE sessions SET native_session_id=?,native_session_path=? WHERE id=?`, native, path, copyChat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := other.db.Exec(`INSERT INTO local_sessions VALUES(?,1,?)`, copyChat.ID, project.Path); err != nil {
		t.Fatal(err)
	}
	app := NewApp(other, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = app.Close() })
	_, identity, err := other.login(viewer.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	read := func(turn string) []remoteAgentCall {
		t.Helper()
		body, err := app.remoteAgent(t.Context(), identity, copyChat.ID, turn, remoteAgentOperation{federationAgentPayload: federationAgentPayload{Operation: "calls"}})
		var calls []remoteAgentCall
		if err != nil || json.Unmarshal(body, &calls) != nil {
			t.Fatalf("cannot read call history: %s, %v", body, err)
		}
		return calls
	}
	calls := read("")
	if len(calls) != 1 || !calls[0].HistoryOnly || calls[0].Server != f.peer || calls[0].Task.ID != task.ID || calls[0].Task.Text == "" || len(calls[0].Task.Text) > 1024 || !calls[0].Task.Truncated || calls[0].Message != "" {
		t.Fatalf("shared native history did not recover the authentic bounded host snapshot: %+v", calls)
	}
	if calls := read("model-turn"); len(calls) != 0 {
		t.Fatal("display-only host snapshots were imported as model-side references")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if calls := read(""); len(calls) != 0 {
		t.Fatal("host snapshot survived as a visible record without its transcript")
	}
	appendTitleRecord(t, path, map[string]any{"type": "session_meta", "payload": map[string]any{"id": native, "cwd": project.Path}})
	appendTitleRecord(t, path, map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []any{map[string]string{"type": "input_text", "text": strings.Repeat("A different native history. ", 40)}}}})
	if calls := read(""); len(calls) != 0 {
		t.Fatal("a recycled path and native ID exposed the old transcript's snapshot")
	}
}

func federationTestPage[T any](t *testing.T, body json.RawMessage) ([]T, string) {
	t.Helper()
	var page struct {
		Items []T    `json:"items"`
		Next  string `json:"next"`
	}
	if err := json.Unmarshal(body, &page); err != nil || len(body) > 64<<10 || len(page.Items) == 0 {
		t.Fatalf("invalid page: %d encoded bytes, %d items, %v", len(body), len(page.Items), err)
	}
	return page.Items, page.Next
}

func TestFederationCodeModeDirectoryPages(t *testing.T) {
	t.Parallel()
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%v", legacy), func(t *testing.T) {
			f := remoteFixtureForTest(t, &fakeRunner{})
			if legacy {
				// Model a version 1 target that understands the signed envelope but
				// only implements the array operations. Keep real signed exchanges
				// for those operations, as well as unchanged browser calls.
				dial := f.a.federationDial
				key, err := f.b.store.federationKey()
				if err != nil {
					t.Fatal(err)
				}
				f.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
					var request federationMessage
					if err := json.Unmarshal(body, &request); err != nil {
						return nil, err
					}
					if request.Agent != nil && strings.HasSuffix(request.Agent.Operation, "-page") {
						return (federationMessage{Version: request.Version, From: request.To, To: request.From, Action: request.Action,
							Nonce: request.Nonce, SentAt: time.Now().UnixMilli(), Active: true, Response: true,
							Agent: &federationAgentPayload{Operation: request.Agent.Operation, Error: "Unknown remote agent operation"}}).encode(key)
					}
					return dial(ctx, peer, body)
				}
			}
			m := newFederationCodeModeFixture(t, f)
			peer := mustFederationPeer(t, f.b.store, mustFederationServerID(t, f.a.store))
			wantProjects := []string{f.project}
			for i := range 4 {
				project := testProject(t, f.b.store)
				wantProjects = append(wantProjects, project.ID)
				access := FederationProject{ID: project.ID, Access: "control", OwnAccess: "create"}
				if i == 0 {
					access.OwnAccess = "read-only"
				}
				peer.Projects = append(peer.Projects, access)
			}
			if err := f.b.store.UpdateFederationPeer(peer); err != nil {
				t.Fatal(err)
			}
			description := strings.Repeat("留言<>&", 650)
			for _, project := range wantProjects {
				if err := f.b.store.SaveDescriptions(DescriptionUpdate{DescriptionTarget: DescriptionTarget{"project", project}, Items: []DescriptionEdit{{ID: "project", Text: description}}}); err != nil {
					t.Fatal(err)
				}
			}
			// Below the old wire limit, above the 64 KiB guest bridge limit.
			entry := chatmodel.CodexModel{DisplayName: "Fixture model", Description: description, Efforts: []chatmodel.ReasoningOption{{Effort: "high", Description: "More reasoning"}}}
			catalog := chatmodel.CodexCatalog{DefaultModel: "fixture-00", DefaultEffort: "high", Commands: []chatmodel.SlashCommand{{Name: "local-command"}}}
			wantModels := []string{}
			for i := range 8 {
				entry.Model = fmt.Sprintf("fixture-%02d", i)
				wantModels = append(wantModels, entry.Model)
				catalog.Models = append(catalog.Models, entry)
			}
			// Duplicate catalog entries refer to the same selectable model and
			// must not make a keyset page repeat or lose other models.
			catalog.Models = append(catalog.Models, catalog.Models[0])
			if err := f.b.store.saveAgent(AgentInfo{Backend: chatmodel.BackendCodex, Enabled: true, Installed: true, Catalog: catalog}); err != nil {
				t.Fatal(err)
			}
			for _, op := range []string{"projects", "agents"} {
				body := f.call(t, op, federationAgentPayload{Project: f.project})
				if len(body) <= 64<<10 || body[0] != '[' {
					t.Fatalf("regular %s API no longer returns the original oversized array: %d bytes", op, len(body))
				}
			}
			var projects []string
			before, readOnly := "", 0
			for range len(wantProjects) {
				page, next := federationTestPage[Project](t, m.execute(t, "projects", map[string]any{"server": f.peer, "before": before, "limit": 50}, nil).data(t))
				for _, item := range page {
					if item.Summary == nil || item.Summary.Text != description || item.CanCreate == nil {
						t.Fatalf("project metadata missing for %s", item.ID)
					}
					if !*item.CanCreate {
						readOnly++
					}
					projects = append(projects, item.ID)
				}
				before = next
				if next == "" {
					break
				}
			}
			slices.Sort(wantProjects)
			if before != "" || !reflect.DeepEqual(projects, wantProjects) || readOnly != 1 {
				t.Fatalf("projects missing or repeated: %v, cursor %q, read-only %d", projects, before, readOnly)
			}
			var models []string
			emptyAgents := 0
			for range len(wantModels) + 1 {
				page, next := federationTestPage[federationCodeModeAgent](t, m.execute(t, "agents", map[string]any{"server": f.peer, "project": f.project, "before": before, "limit": 50}, nil).data(t))
				for _, item := range page {
					if item.Model == nil {
						emptyAgents++
						continue
					}
					if item.Backend != chatmodel.BackendCodex || !item.Installed || item.DefaultModel != "fixture-00" || item.Model.Description != description || len(item.Model.Efforts) != 1 || item.Model.Efforts[0].Effort != "high" {
						t.Fatalf("model metadata missing for %s", item.Model.Model)
					}
					models = append(models, item.Model.Model)
				}
				before = next
				if next == "" {
					break
				}
			}
			if before != "" || !reflect.DeepEqual(models, wantModels) || emptyAgents != 1 {
				t.Fatalf("models missing or repeated: %v, cursor %q, empty agents %d", models, before, emptyAgents)
			}
			if !legacy {
				for i := range 48 {
					entry.Model = fmt.Sprintf("more-models-%02d", i)
					catalog.Models = append(catalog.Models, entry)
				}
				if err := f.b.store.saveAgent(AgentInfo{Backend: chatmodel.BackendCodex, Enabled: true, Catalog: catalog}); err != nil {
					t.Fatal(err)
				}
				body, _ := json.Marshal(catalog)
				if len(body) <= 640<<10 {
					t.Fatalf("fixture did not exceed the old remote result limit: %d", len(body))
				}
				_, next := federationTestPage[federationCodeModeAgent](t, m.execute(t, "agents", map[string]any{"server": f.peer, "project": f.project}, nil).data(t))
				if next == "" {
					t.Fatal("missing continuation for a directory above the legacy wire limit")
				}
			}
		})
	}
}

func mustFederationServerID(t *testing.T, store *Store) string {
	t.Helper()
	key, err := store.federationKey()
	if err != nil {
		t.Fatal(err)
	}
	return key.ID()
}

func TestFederationCodeModeHistoryFitsSingleLargeTurn(t *testing.T) {
	t.Parallel()
	const conversation, next = "conversation-reference", "native-opaque-continuation"
	messages := make([]map[string]string, 1600)
	for i := range messages {
		messages[i] = map[string]string{"role": "assistant", "text": "留言<&"}
	}
	body, err := json.Marshal(map[string]any{"conversation_id": conversation, "next": next, "turns": []any{
		map[string]any{"id": "old-turn", "messages": []map[string]string{{"role": "user", "text": "keep"}}},
		map[string]any{"id": "new-turn", "messages": messages},
	}})
	if err != nil || len(body) <= 64<<10 {
		t.Fatalf("history fixture did not exceed the guest limit: %d, %v", len(body), err)
	}
	body, err = fitFederationCodeModeHistory(body)
	if err != nil || len(body) > 64<<10 {
		t.Fatalf("history does not fit: %d bytes, %v", len(body), err)
	}
	var page struct {
		Conversation string `json:"conversation_id"`
		Next         string `json:"next"`
		Turns        []struct {
			ID        string
			Messages  []map[string]string
			Truncated bool
		}
	}
	if err := json.Unmarshal(body, &page); err != nil || page.Conversation != conversation || page.Next != next || len(page.Turns) != 2 {
		t.Fatalf("history changed its page or cursor: %v", err)
	}
	if prior, large := page.Turns[0], page.Turns[1]; prior.ID != "old-turn" || prior.Truncated || !reflect.DeepEqual(prior.Messages, []map[string]string{{"role": "user", "text": "keep"}}) || large.ID != "new-turn" || !large.Truncated || len(large.Messages) == 0 || len(large.Messages) >= len(messages) {
		t.Fatal("history truncation did not preserve both turns or accurately mark trimmed text")
	}
}

func TestFederationCodeModeHistoryKeepsNativeContinuation(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{text: "done"})
	body := f.call(t, "delegate", federationAgentPayload{Project: f.project, Backend: chatmodel.BackendCodex, Message: "Review", RequestID: chatmodel.NewID()})
	var task remoteAgentTask
	if err := json.Unmarshal(body, &task); err != nil {
		t.Fatal(err)
	}
	f.b.turns.Wait()
	f.b.liveMu.Lock()
	delete(f.b.completed, task.Conversation)
	f.b.liveMu.Unlock()
	f.b.store.runtimeMu.Lock()
	delete(f.b.store.runtimeTurns, task.Conversation)
	f.b.store.runtimeMu.Unlock()
	const thread = "code-mode-native-history"
	const count = 7
	path := filepath.Join(t.TempDir(), "native.jsonl")
	appendNativeTurns(t, path, 0, count, 0)
	if err := f.b.store.SetNativeSessionPath(task.Conversation, thread, path); err != nil {
		t.Fatal(err)
	}
	reader := &fakeCodexHistory{count: count, note: strings.Repeat("<&>", 3000)}
	f.b.store.codexHistory.reader = reader
	manual := f.call(t, "history", federationAgentPayload{Conversation: task.Conversation, Limit: 3})
	if len(manual) <= 64<<10 {
		t.Fatalf("history fixture did not exceed the guest limit: %d", len(manual))
	}
	m := newFederationCodeModeFixture(t, f)
	f.a.agentMCP.mu.Lock()
	grant := *f.a.agentMCP.grants[tokenHash(m.config.Token)]
	f.a.agentMCP.mu.Unlock()
	before, remaining := "", count
	for i := range count {
		body, err := f.a.callFederationCodeMode(t.Context(), grant, remoteAgentOperation{Server: f.peer, federationAgentPayload: federationAgentPayload{Operation: "history", Conversation: task.Conversation, Before: before, Limit: 3}})
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Turns []struct {
				Messages []struct{ Role, Text string }
			} `json:"turns"`
			Next string `json:"next"`
		}
		if err := json.Unmarshal(body, &page); err != nil || len(body) > 64<<10 || len(page.Turns) == 0 || len(page.Turns) > remaining {
			t.Fatalf("invalid history page: %d bytes, %d turns, %v", len(body), len(page.Turns), err)
		}
		for j, turn := range page.Turns {
			want := fmt.Sprintf("answer-turn-%03d", remaining-len(page.Turns)+j)
			if len(turn.Messages) != 2 || !strings.HasPrefix(turn.Messages[1].Text, want) {
				t.Fatalf("history skipped or repeated %s", want)
			}
		}
		remaining -= len(page.Turns)
		before = page.Next
		if before == "" {
			break
		}
		if !strings.HasPrefix(before, "native-") {
			t.Fatalf("changed the native cursor: %q", before)
		}
		if i == 0 {
			// Continue from a stable provider anchor even as new turns arrive.
			appendNativeTurns(t, path, count, 12, 0)
			reader.count += 12
			f.b.store.codexHistory.forget(thread)
		}
	}
	if remaining != 0 || before != "" {
		t.Fatalf("history lost %d turns; next=%q", remaining, before)
	}
}
