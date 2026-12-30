package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// ACP delegation tests use the same real host hooks as ordinary ACP chats, but
// never start agy or call a provider. The fake only records the admitted turn.
type federationACPRunner struct {
	publicACPRunner
	mu       sync.Mutex
	requests []agent.AgentRequest
	err      error
	started  chan agent.AgentRequest
	release  chan struct{}
}

func (r *federationACPRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	if r.err != nil {
		return agent.AgentResult{}, r.err
	}
	if request.BeforeTranscript != nil {
		if err := request.BeforeTranscript(ctx); err != nil {
			return agent.AgentResult{}, err
		}
	}
	r.mu.Lock()
	r.requests = append(r.requests, request)
	r.mu.Unlock()
	if r.started != nil {
		r.started <- request
		select {
		case <-r.release:
		case <-ctx.Done():
			return agent.AgentResult{}, ctx.Err()
		}
	}
	part := chatmodel.Part{ID: "acp-delegation-reply", Role: "assistant", Kind: "text", Phase: "final_answer", Text: "ACP delegated reply"}
	r.muACP.Lock()
	hooks := r.hooks[request.ChatID]
	r.muACP.Unlock()
	if hooks.OnEvent != nil {
		if err := hooks.OnEvent(ctx, agent.ACPChatEvent{ChatID: request.ChatID, RootSessionID: "opaque:/delegated", SessionID: "opaque:/delegated", Generation: "generation", TurnID: request.TurnID, EntityID: "native-message", Event: agent.AgentEvent{Type: "delta", Part: &part}}); err != nil {
			return agent.AgentResult{}, err
		}
	}
	if err := emit(agent.AgentEvent{Type: "session", SessionID: "opaque:/delegated"}); err != nil {
		return agent.AgentResult{}, err
	}
	if err := emit(agent.AgentEvent{Type: "delta", Part: &part}); err != nil {
		return agent.AgentResult{}, err
	}
	return agent.AgentResult{SessionID: "opaque:/delegated", Text: part.Text, Parts: []chatmodel.Part{part}, PartsFinal: true}, nil
}

func (r *federationACPRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

func enableFederationACP(t *testing.T, s *Store) {
	t.Helper()
	if err := s.saveAgent(AgentInfo{Backend: chatmodel.BackendAntigravity, Enabled: true, Installed: true, Version: "1.5.29"}); err != nil {
		t.Fatal(err)
	}
}

func federationACPConfigState() *chatmodel.AgentState {
	return &chatmodel.AgentState{Status: "ready", Connected: true, Capabilities: chatmodel.AgentCapabilities{Config: true}, ConfigOptions: []chatmodel.AgentConfigOption{
		{ID: "model", Name: "Model", Category: "model", Type: "select", CurrentValue: "acp-model-a", Options: []chatmodel.AgentConfigChoice{{Value: "acp-model-a", Name: "Model A"}, {Value: "acp-model-b", Name: "Model B"}}},
		{ID: "thought_level", Name: "Thinking", Category: "thought_level", Type: "select", CurrentValue: "low", Options: []chatmodel.AgentConfigChoice{{Value: "low", Name: "Low"}, {Value: "high", Name: "High"}}},
		{ID: "speed", Name: "Speed", Category: "speed", Type: "boolean", CurrentValue: false},
		{ID: "permission", Name: "Permission", Category: "permission", Type: "select", CurrentValue: "allow", Options: []chatmodel.AgentConfigChoice{{Value: "allow", Name: "Allow"}}},
		{ID: "mode", Name: "Mode", Category: "mode", Type: "select", CurrentValue: "execute", Options: []chatmodel.AgentConfigChoice{{Value: "execute", Name: "Execute"}, {Value: "plan", Name: "Plan"}}},
	}}
}

// seedACPDelegationCatalog seeds a confirmed catalog for an existing ACP chat
// in the target project. It does not start an Agent.
func seedACPDelegationCatalog(t *testing.T, s *Store, userID, projectID string) chatmodel.Session {
	t.Helper()
	project, err := s.Project(projectID)
	if err != nil {
		t.Fatal(err)
	}
	member := false
	for _, id := range project.Members {
		if id == userID {
			member = true
		}
	}
	if !member {
		project.Members = append(project.Members, userID)
		if _, err := s.SaveProject(project); err != nil {
			t.Fatal(err)
		}
	}
	chat, err := s.CreateChat(userID, projectID, chatmodel.BackendAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.setACPState(chat.ID, "opaque:/catalog", federationACPConfigState()); err != nil {
		t.Fatal(err)
	}
	return chat
}

func TestFederationACPLocalCatalogAndDelegation(t *testing.T) {
	runner := &federationACPRunner{}
	m := newLocalDelegationCapabilityFixture(t, runner)
	enableFederationACP(t, m.a.store)
	seedACPDelegationCatalog(t, m.a.store, m.identity.User.ID, m.project)

	// Legacy discovery methods only advertise native agents. ACP is reached
	// strictly after its dedicated capability probe.
	legacy := m.execute(t, "agents", map[string]string{"server": localAgentServer, "project": m.project}, nil).data(t)
	if strings.Contains(string(legacy), "acp:antigravity") {
		t.Fatalf("legacy agents leaked ACP: %s", legacy)
	}
	var support federationDelegationSupport
	if err := json.Unmarshal(m.execute(t, federationACPCapability, map[string]string{"server": localAgentServer}, nil).data(t), &support); err != nil || !validFederationDelegationSupport(chatmodel.BackendAntigravity, support) || support.PeerGeneration != localAgentServer {
		t.Fatalf("ACP capability: %+v %v", support, err)
	}
	agents := m.execute(t, federationACPAgents, map[string]string{"server": localAgentServer, "project": m.project}, nil).data(t)
	if !strings.Contains(string(agents), "acp:antigravity") {
		t.Fatalf("ACP agent is not advertised after negotiation: %s", agents)
	}
	catalogBody := m.execute(t, "config", map[string]string{"server": localAgentServer, "project": m.project, "agent": string(chatmodel.BackendAntigravity)}, nil).data(t)
	var catalog federationDelegationCatalog
	if err := json.Unmarshal(catalogBody, &catalog); err != nil {
		t.Fatal(err)
	}
	if catalog.Source != "candidate" || catalog.Scope == "" || catalog.PeerGeneration != localAgentServer {
		t.Fatalf("ACP catalog identity: %s", catalogBody)
	}
	ids := map[string]chatmodel.AgentConfigOption{}
	for _, option := range catalog.ConfigOptions {
		ids[option.ID] = option
		if option.CurrentValue != nil {
			t.Fatalf("candidate exposed a current value: %+v", option)
		}
	}
	if ids["model"].Category != "model" || ids["thought_level"].Category != "thought_level" || ids["speed"].Category != "speed" {
		t.Fatalf("ACP model choices missing: %+v", catalog.ConfigOptions)
	}
	if _, ok := ids["permission"]; ok {
		t.Fatalf("permission surfaced as a delegation choice: %+v", catalog.ConfigOptions)
	}
	if _, ok := ids["mode"]; ok {
		t.Fatalf("execution mode surfaced as a delegation choice: %+v", catalog.ConfigOptions)
	}

	// A caller cannot escape the catalog by naming a permission or model in
	// the legacy fields, nor by passing a permission config option.
	for _, args := range []map[string]any{
		{"server": "local", "project": m.project, "agent": string(chatmodel.BackendAntigravity), "message": "Inspect", "request_id": "acp-bad-mode", "config_options": map[string]string{"permission": "allow"}},
		{"server": "local", "project": m.project, "agent": string(chatmodel.BackendAntigravity), "message": "Inspect", "request_id": "acp-bad-model", "model": "acp-model-a"},
		{"server": "local", "project": m.project, "agent": string(chatmodel.BackendAntigravity), "message": "Inspect", "request_id": "acp-bad-option", "config_options": map[string]string{"unknown": "x"}},
	} {
		response := m.execute(t, "delegate", args, nil)
		if !response.Result.IsError {
			t.Fatalf("invalid ACP delegation accepted: %+v", args)
		}
	}

	body := m.execute(t, "delegate", map[string]any{
		"server": localAgentServer, "project": m.project, "agent": string(chatmodel.BackendAntigravity), "message": "Inspect project",
		"request_id": "acp-local-one", "wait_seconds": 5, "config_options": map[string]any{"model": "acp-model-b", "thought_level": "high", "speed": true},
	}, allowFederationCodeMode).data(t)
	var task remoteAgentMCPTask
	if err := json.Unmarshal(body, &task); err != nil || task.Status != "completed" || task.Text != "ACP delegated reply" || task.Backend != string(chatmodel.BackendAntigravity) {
		t.Fatalf("local ACP task: %s %v", body, err)
	}
	if runner.count() != 1 {
		t.Fatalf("runner calls = %d", runner.count())
	}
	runner.mu.Lock()
	request := runner.requests[0]
	runner.mu.Unlock()
	if request.Backend != chatmodel.BackendAntigravity || request.PermissionMode != "" || request.Model != "" || request.ReasoningEffort != "" {
		t.Fatalf("ACP delegation request leaked native fields: %+v", request)
	}
	if string(request.ConfigOptions["model"]) != `"acp-model-b"` || string(request.ConfigOptions["thought_level"]) != `"high"` || string(request.ConfigOptions["speed"]) != `true` {
		t.Fatalf("ACP delegation options not applied: %+v", request.ConfigOptions)
	}
	if request.SystemPrompt != "" || len(request.WritableDirectories) != 0 {
		t.Fatalf("ACP delegation added unsupported context: %+v", request)
	}
	// A replay keeps the task and does not run the child twice.
	replay := m.execute(t, "delegate", map[string]any{
		"server": localAgentServer, "project": m.project, "agent": string(chatmodel.BackendAntigravity), "message": "Inspect project",
		"request_id": "acp-local-one", "wait_seconds": 1, "config_options": map[string]any{"model": "acp-model-b", "thought_level": "high", "speed": true},
	}, nil).data(t)
	var again remoteAgentMCPTask
	if err := json.Unmarshal(replay, &again); err != nil || again.ID != task.ID || runner.count() != 1 {
		t.Fatalf("ACP idempotent retry: %s %v calls=%d", replay, err, runner.count())
	}
}

func TestFederationACPDefaultOnlyWithoutCatalogRuns(t *testing.T) {
	runner := &federationACPRunner{}
	m := newLocalDelegationCapabilityFixture(t, runner)
	enableFederationACP(t, m.a.store)
	// No confirmed catalog exists. The target can still run with native
	// defaults; any explicit config_options must fail closed.
	body := m.execute(t, "delegate", map[string]any{
		"server": localAgentServer, "project": m.project, "agent": string(chatmodel.BackendAntigravity),
		"message": "Default configuration", "request_id": "acp-default-only", "wait_seconds": 5,
	}, allowFederationCodeMode).data(t)
	var task remoteAgentMCPTask
	if err := json.Unmarshal(body, &task); err != nil || task.Status != "completed" {
		t.Fatalf("default-only local ACP delegation: %s %v", body, err)
	}
	if runner.count() != 1 {
		t.Fatal("default-only ACP child did not run")
	}
	runner.mu.Lock()
	request := runner.requests[0]
	runner.mu.Unlock()
	if len(request.ConfigOptions) != 0 {
		t.Fatalf("default-only delegation supplied config: %+v", request.ConfigOptions)
	}
	config := m.execute(t, "config", map[string]string{"server": localAgentServer, "project": m.project, "agent": string(chatmodel.BackendAntigravity)}, nil).data(t)
	var catalog federationDelegationCatalog
	if err := json.Unmarshal(config, &catalog); err != nil || catalog.Source != "candidate" || catalog.ConfigOptions == nil || len(catalog.ConfigOptions) != 0 {
		t.Fatalf("missing catalog must be an empty candidate schema: %s %v", config, err)
	}
	bad := m.execute(t, "delegate", map[string]any{
		"server": localAgentServer, "project": m.project, "agent": string(chatmodel.BackendAntigravity),
		"message": "Invent configuration", "request_id": "acp-default-only-bad", "config_options": map[string]string{"model": "acp-model-a"},
	}, nil)
	if !bad.Result.IsError {
		t.Fatalf("config option accepted without a verified catalog: %s", bad.Result.Content[0].Text)
	}
}

func TestFederationACPRemoteCapabilityAndDelegation(t *testing.T) {
	runner := &federationACPRunner{}
	f := remoteFixtureForTest(t, runner)
	enableFederationACP(t, f.b.store)
	// B has no pre-existing project member from the fixture; make one and
	// seed a confirmed ACP catalog for the target project/directory.
	seedACPDelegationCatalog(t, f.b.store, testUser(t, f.b.store, "acp-target-owner").ID, f.project)

	legacy := f.call(t, "agents", federationAgentPayload{Project: f.project})
	if strings.Contains(string(legacy), "acp:antigravity") {
		t.Fatalf("legacy remote directory leaked ACP before negotiation: %s", legacy)
	}
	var support federationDelegationSupport
	if err := json.Unmarshal(f.call(t, federationACPCapability, federationAgentPayload{}), &support); err != nil || !validFederationDelegationSupport(chatmodel.BackendAntigravity, support) || support.PeerGeneration == "" {
		t.Fatalf("remote ACP capability: %+v %v", support, err)
	}
	agents := f.call(t, federationACPAgents, federationAgentPayload{Project: f.project})
	if !strings.Contains(string(agents), "acp:antigravity") || strings.Contains(string(agents), `"path"`) {
		t.Fatalf("remote ACP directory: %s", agents)
	}
	catalogBody := f.call(t, "config", federationAgentPayload{Project: f.project, Backend: chatmodel.BackendAntigravity})
	var catalog federationDelegationCatalog
	if err := json.Unmarshal(catalogBody, &catalog); err != nil {
		t.Fatal(err)
	}
	if catalog.Source != "candidate" || catalog.Scope == "" || catalog.PeerGeneration != support.PeerGeneration || catalog.Capabilities != federationDelegationSupportFor(chatmodel.BackendAntigravity, "").Capabilities {
		t.Fatalf("remote catalog: %s", catalogBody)
	}
	for _, option := range catalog.ConfigOptions {
		if option.Category == "permission" || option.Category == "mode" || option.CurrentValue != nil {
			t.Fatalf("remote catalog leaked restricted option: %+v", option)
		}
	}
	// The config call must bind its newly returned scope to the target's
	// generation; the source must accept only its own catalog shape.
	request := federationAgentPayload{Project: f.project, Backend: chatmodel.BackendAntigravity, Message: "Inspect remote project", RequestID: "acp-remote-one", ConfigOptions: chatmodel.AgentConfigSettings{"model": json.RawMessage(`"acp-model-b"`), "thought_level": json.RawMessage(`"high"`), "speed": json.RawMessage(`true`)}}
	var task remoteAgentTask
	if err := json.Unmarshal(f.call(t, "delegate", request), &task); err != nil || task.Status != "completed" || task.Text != "ACP delegated reply" || task.Backend != chatmodel.BackendAntigravity {
		t.Fatalf("remote ACP task: %+v %v", task, err)
	}
	if runner.count() != 1 {
		t.Fatalf("remote ACP child calls = %d", runner.count())
	}
	runner.mu.Lock()
	got := runner.requests[0]
	runner.mu.Unlock()
	if got.Backend != chatmodel.BackendAntigravity || string(got.ConfigOptions["model"]) != `"acp-model-b"` || len(got.ConfigOptions) != 3 {
		t.Fatalf("remote ACP request: %+v", got)
	}
	// A second request continues the delegated child conversation with the
	// previously confirmed ACP session identity and the same config contract.
	cont := request
	cont.RequestID, cont.Message, cont.Conversation = "acp-remote-two", "Continue remote project", task.Conversation
	var continued remoteAgentTask
	if err := json.Unmarshal(f.call(t, "delegate", cont), &continued); err != nil || continued.Status != "completed" || continued.Conversation != task.Conversation {
		t.Fatalf("remote ACP continuation: %+v %v", continued, err)
	}
	if runner.count() != 2 {
		t.Fatalf("remote ACP continuation calls = %d", runner.count())
	}
	runner.mu.Lock()
	next := runner.requests[1]
	runner.mu.Unlock()
	if next.NativeSessionID != "opaque:/delegated" || next.Backend != chatmodel.BackendAntigravity {
		t.Fatalf("remote ACP continuation did not reuse its session: %+v", next)
	}
	// Permissions and modes are never writable by delegation on the remote
	// path either.
	bad := federationAgentPayload{Project: f.project, Backend: chatmodel.BackendAntigravity, Message: "Escalate", RequestID: "acp-remote-bad", ConfigOptions: chatmodel.AgentConfigSettings{"mode": json.RawMessage(`"execute"`)}}
	if _, err := f.a.remoteAgent(t.Context(), f.identity, f.origin, "parent-turn", remoteAgentOperation{federationAgentPayload: bad, Server: f.peer}); err == nil {
		t.Fatal("remote ACP accepted a mode override")
	}
}

// Compile-time guard: the fake must satisfy the real hook interface used by
// installACPChat, and an error field lets tests model a refused child turn.
var _ acpHostRunner = (*federationACPRunner)(nil)

func TestFederationACPHookErrorIsReported(t *testing.T) {
	runner := &federationACPRunner{err: errors.New("fixture child failed")}
	m := newLocalDelegationCapabilityFixture(t, runner)
	enableFederationACP(t, m.a.store)
	body := m.execute(t, "delegate", map[string]any{
		"server": localAgentServer, "project": m.project, "agent": string(chatmodel.BackendAntigravity),
		"message": "Will fail", "request_id": "acp-local-fails", "wait_seconds": 5,
	}, allowFederationCodeMode).data(t)
	var task remoteAgentMCPTask
	if err := json.Unmarshal(body, &task); err != nil || task.Status == "completed" || task.Error == "" {
		t.Fatalf("child failure not reported: %s %v", body, err)
	}
	if !strings.Contains(task.Error, "fixture child failed") {
		t.Fatalf("child failure lost detail: %+v", task)
	}
}

func TestFederationACPChildMessageScopeAndReap(t *testing.T) {
	runner := &federationACPRunner{started: make(chan agent.AgentRequest, 1), release: make(chan struct{})}
	m := newLocalDelegationCapabilityFixture(t, runner)
	enableFederationACP(t, m.a.store)
	seedACPDelegationCatalog(t, m.a.store, m.identity.User.ID, m.project)
	var once sync.Once
	release := func() { once.Do(func() { close(runner.release) }) }
	t.Cleanup(release)
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{
		"server": localAgentServer, "project": m.project, "agent": string(chatmodel.BackendAntigravity),
		"message": "Work under the parent task scope", "request_id": "acp-message-child",
	}, allowFederationCodeMode).data(t), &task); err != nil || task.Status != "running" {
		t.Fatalf("ACP child did not start: %+v %v", task, err)
	}
	request := waitDelegationSignal(t, runner.started)
	if request.MCP == nil || !request.ReapAfterTurn || request.ChatID != task.Conversation || request.TurnID != task.TurnID {
		t.Fatalf("ACP child lost its message grant or cleanup policy: %+v", request)
	}
	grant := delegationTestGrant(m.a, request.MCP)
	capabilities, err := m.a.codeModeCapabilities(grant)
	if err != nil || len(capabilities) != 7 {
		t.Fatalf("ACP child capabilities: %+v %v", capabilities, err)
	}
	for _, capability := range capabilities {
		switch capability.ID {
		case "federation.send", "federation.inbox", "federation.peers", "work.submit_report", "attention.ask", "attention.wait", "attention.ack":
		default:
			t.Fatalf("ACP child received an unrelated capability: %+v", capability)
		}
	}
	if _, err := m.a.callCodeModeCapability(t.Context(), grant, "work.submit_report", json.RawMessage(`{"status":"progress","completed":"Inspected scope"}`)); err != nil {
		t.Fatalf("ACP local Worker report: %v", err)
	}
	args, _ := json.Marshal(map[string]string{
		"server": localAgentServer, "project": m.project, "agent": string(chatmodel.BackendAntigravity),
		"message": "Escape the assigned scope", "request_id": "acp-transitive-delegate",
	})
	if _, err := m.a.callCodeModeCapability(t.Context(), grant, "federation.delegate", json.RawMessage(args)); err == nil {
		t.Fatal("ACP child was allowed to delegate onward")
	}
	release()
	poll := m.execute(t, "task", map[string]any{"server": localAgentServer, "task_id": task.ID, "wait_seconds": 2}, nil).data(t)
	var finished remoteAgentMCPTask
	if err := json.Unmarshal(poll, &finished); err != nil || finished.Status != "completed" {
		t.Fatalf("ACP child completion: %s %v", poll, err)
	}
}

func TestFederationACPLocalDelegationSkipsParentKanbanAndShowsApprovalConfig(t *testing.T) {
	runner := &federationACPRunner{}
	m := newLocalDelegationCapabilityFixture(t, runner)
	enableFederationACP(t, m.a.store)
	seedACPDelegationCatalog(t, m.a.store, m.identity.User.ID, m.project)
	// Attach a Kanban thread to the parent chat; local ACP delegation must not
	// copy Kanban links onto the ACP child, and approval detail must show config.
	if _, err := m.a.store.db.Exec(`INSERT INTO kanban_item_chats(project_id,item_id,session_id) VALUES(?,?,?)`, m.project, "kanban-item-1", m.origin); err != nil {
		t.Fatal(err)
	}
	var seenDetail string
	approve := func(req chatmodel.ApprovalRequest) bool {
		seenDetail = req.Detail
		return true
	}
	body := m.execute(t, "delegate", map[string]any{
		"server": localAgentServer, "project": m.project, "agent": string(chatmodel.BackendAntigravity),
		"message": "Run with kanban parent", "request_id": "acp-kanban-parent", "wait_seconds": 5,
		"config_options": map[string]any{"model": "acp-model-b", "thought_level": "high", "speed": true},
	}, approve).data(t)
	var task remoteAgentMCPTask
	if err := json.Unmarshal(body, &task); err != nil || task.Status != "completed" {
		t.Fatalf("ACP local delegation from kanban parent failed: %s %v", body, err)
	}
	if !strings.Contains(seenDetail, `Config options: {"model":"acp-model-b","speed":true,"thought_level":"high"}`) {
		t.Fatalf("approval detail omitted config_options: %q", seenDetail)
	}
	child, ok := m.a.store.getSession(task.Conversation)
	if !ok || len(child.KanbanThreadIDs) != 0 {
		t.Fatalf("ACP child inherited kanban links: %+v ok=%v", child.KanbanThreadIDs, ok)
	}
}

func TestFederationACPCatalogToleranceAndAuthorityGuards(t *testing.T) {
	runner := &federationACPRunner{started: make(chan agent.AgentRequest, 1), release: make(chan struct{})}
	m := newLocalDelegationCapabilityFixture(t, runner)
	enableFederationACP(t, m.a.store)
	seedACPDelegationCatalog(t, m.a.store, m.identity.User.ID, m.project)
	var once sync.Once
	release := func() { once.Do(func() { close(runner.release) }) }
	t.Cleanup(release)

	// Wrong type for thought_level must be rejected by catalog discovery.
	badType := m.execute(t, "config", map[string]any{
		"server": localAgentServer, "project": m.project, "agent": string(chatmodel.BackendAntigravity),
		"config_options": map[string]any{"thought_level": true},
	}, nil)
	if !badType.Result.IsError {
		t.Fatalf("boolean thought_level accepted: %s", badType.Result.Content[0].Text)
	}
	// Unknown thought_level when catalog has no thought_level option must be rejected.
	if err := validateACPCatalogConfig([]chatmodel.AgentConfigOption{
		{ID: "model", Category: "model", Type: "select", Options: []chatmodel.AgentConfigChoice{{Value: "m1"}}},
	}, chatmodel.AgentConfigSettings{"thought_level": json.RawMessage(`"bogus"`)}); err == nil {
		t.Fatal("thought_level accepted when option does not exist in catalog")
	}

	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{
		"server": localAgentServer, "project": m.project, "agent": string(chatmodel.BackendAntigravity),
		"message": "Check runtime guards", "request_id": "acp-guard-child",
	}, allowFederationCodeMode).data(t), &task); err != nil || task.Status != "running" {
		t.Fatalf("ACP child did not start: %+v %v", task, err)
	}
	request := waitDelegationSignal(t, runner.started)
	// Revoke project membership while the child turn is running; both
	// ReconcileConfig and Approve must fail closed.
	if _, err := m.a.store.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, m.project, m.identity.User.ID); err != nil {
		t.Fatal(err)
	}
	if err := request.ReconcileConfig(t.Context(), []string{"model"}); err == nil {
		t.Fatal("ReconcileConfig succeeded after project access was revoked")
	}
	if _, err := request.Approve(t.Context(), chatmodel.ApprovalRequest{ID: "a1", Kind: "permission", Title: "Tool"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Approve did not cancel after access revocation: %v", err)
	}
	release()
}
