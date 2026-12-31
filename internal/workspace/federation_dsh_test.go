package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type federationDSHTestRunner struct {
	workspaceDSHRunner
	mu                 sync.Mutex
	requests           []agent.AgentRequest
	catalogDirectories []string
	preflightErr       error
	continuationErr    error
	preflights         []agent.AgentRequest
	before             func()
	nativeDefault      string
	ownedNative        string
	ownedInspections   int
	sourceInspections  int
	sourceErr          error
	prompts            int
	afterBind          func(agent.AgentRequest) error
	finished           chan error
}

func (r *federationDSHTestRunner) DSHPreflight(ctx context.Context, request agent.AgentRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if request.Backend != chatmodel.BackendDSH || request.ChatID != "" || !request.ReapAfterTurn && request.NativeSessionID == "" {
		return errors.New("invalid delegation preflight")
	}
	if info, err := os.Stat(request.WorkingDirectory); err != nil || !info.IsDir() {
		return errDelegationWorkspaceUnavailable
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.preflights = append(r.preflights, request)
	if request.NativeSessionID != "" {
		if !request.ReapAfterTurn {
			r.sourceInspections++
			return r.sourceErr
		}
		if request.NativeSessionID == r.ownedNative {
			r.ownedInspections++
			return errors.New("DSH execution policy could not be confirmed (action=inspect, HTTP 409, reason=OwnershipUnavailable)")
		}
		return r.continuationErr
	}
	return r.preflightErr
}

func (r *federationDSHTestRunner) DSHConfigCatalog(_ context.Context, directory string, settings ...chatmodel.AgentConfigSettings) ([]chatmodel.AgentConfigOption, error) {
	r.mu.Lock()
	r.catalogDirectories = append(r.catalogDirectories, directory)
	r.mu.Unlock()
	model := "alpha"
	if len(settings) != 0 && len(settings[0]["model"]) != 0 {
		if err := json.Unmarshal(settings[0]["model"], &model); err != nil {
			return nil, err
		}
	}
	if model != "alpha" && model != "beta" && model != "plain" {
		return nil, errors.New("DSH model is unavailable")
	}
	options := []chatmodel.AgentConfigOption{
		{ID: "model", Name: "Model", Category: "model", Type: "select", Options: []chatmodel.AgentConfigChoice{{Value: "alpha", Name: "Alpha"}, {Value: "beta", Name: "Beta"}, {Value: "plain", Name: "Plain"}}},
	}
	if model != "plain" {
		options = append(options, chatmodel.AgentConfigOption{ID: "reasoning_effort", Name: "Reasoning", Category: "thought_level", Type: "select", Options: []chatmodel.AgentConfigChoice{{Value: "", Name: "Default"}, {Value: model + "-high", Name: "High"}}})
	}
	options = append(options, chatmodel.AgentConfigOption{ID: "permission", Name: "Permission", Category: "permission", Type: "select", Options: []chatmodel.AgentConfigChoice{{Value: "read", Name: "Read"}, {Value: "write", Name: "Write"}}})
	return options, nil
}

func (r *federationDSHTestRunner) DSHConfigCatalogWithDefaults(ctx context.Context, directory string, settings ...chatmodel.AgentConfigSettings) ([]chatmodel.AgentConfigOption, string, error) {
	options, err := r.DSHConfigCatalog(ctx, directory, settings...)
	r.mu.Lock()
	defer r.mu.Unlock()
	return options, r.nativeDefault, err
}

func (r *federationDSHTestRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (result agent.AgentResult, runErr error) {
	defer func() {
		r.mu.Lock()
		r.ownedNative = ""
		r.mu.Unlock()
		if r.finished != nil {
			r.finished <- runErr
		}
	}()
	if r.before != nil {
		r.before()
	}
	if request.BeforeTranscript == nil {
		return agent.AgentResult{}, errors.New("missing delegation guard")
	}
	if err := request.BeforeTranscript(ctx); err != nil {
		return agent.AgentResult{}, err
	}
	if _, err := r.DSHPrepare(ctx, request); err != nil {
		return agent.AgentResult{}, err
	}
	r.mu.Lock()
	r.ownedNative = "session:opaque/one"
	r.requests = append(r.requests, request)
	r.mu.Unlock()
	if err := emit(agent.AgentEvent{Type: "session", SessionID: "session:opaque/one", WorkingDirectory: request.WorkingDirectory}); err != nil {
		return agent.AgentResult{}, err
	}
	if r.afterBind != nil {
		if err := r.afterBind(request); err != nil {
			return agent.AgentResult{}, err
		}
	}
	// 复现真实 runner：绑定原生 ID 后、提交模型输入前再次核验生产授权。
	if err := request.BeforeTranscript(ctx); err != nil {
		return agent.AgentResult{}, err
	}
	r.mu.Lock()
	r.prompts++
	r.mu.Unlock()
	if err := emit(agent.AgentEvent{Type: "turn", TurnID: "dsh:" + request.TurnID}); err != nil {
		return agent.AgentResult{}, err
	}
	return agent.AgentResult{SessionID: "session:opaque/one", TurnID: "dsh:" + request.TurnID, Text: "DSH delegated result", Parts: []chatmodel.Part{{Role: "assistant", Kind: "text", Phase: "final_answer", Text: "DSH delegated result"}}}, nil
}

func (r *federationDSHTestRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}
func enableFederationDSH(t *testing.T, app *App) {
	t.Helper()
	if err := app.store.saveAgent(AgentInfo{Backend: chatmodel.BackendDSH, Enabled: true, Installed: true, Version: "0.3.0-rc.3"}); err != nil {
		t.Fatal(err)
	}
}

func federationDSHHTTP(t *testing.T, f remoteFixture, operation remoteAgentOperation) *httptest.ResponseRecorder {
	t.Helper()
	operation.OriginChat = f.origin
	body, err := json.Marshal(operation)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/federation/agents", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	f.a.federationAgentResponse(response, request, f.identity)
	return response
}

func TestFederationDSHStrictPeerFailsBeforeAdmission(t *testing.T) {
	f := remoteFixtureForTest(t, &fakeRunner{})
	key, err := f.b.store.federationKey()
	if err != nil {
		t.Fatal(err)
	}
	var sent []string
	legacy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wire, _ := io.ReadAll(r.Body)
		var request federationMessage
		var envelope struct {
			Agent json.RawMessage `json:"agent"`
		}
		if json.Unmarshal(wire, &request) != nil || json.Unmarshal(wire, &envelope) != nil {
			w.WriteHeader(403)
			return
		}
		var payload struct {
			Operation string `json:"operation"`
		}
		decoder := json.NewDecoder(bytes.NewReader(envelope.Agent))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&payload) != nil {
			w.WriteHeader(403)
			return
		}
		body, err := (federationMessage{Version: request.Version, From: request.To, To: request.From, Action: request.Action, Nonce: request.Nonce, SentAt: time.Now().UnixMilli(), Active: true, Response: true, Agent: &federationAgentPayload{Operation: payload.Operation, Error: federationUnknownOperation}}).encode(key)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(legacy.Close)
	f.a.federationDial = func(ctx context.Context, peer FederationPeer, wire []byte) ([]byte, error) {
		var request federationMessage
		if err := json.Unmarshal(wire, &request); err != nil {
			return nil, err
		}
		sent = append(sent, request.Agent.Operation)
		return federationHTTP(ctx, legacy.URL, wire, legacy.Client().Transport.(*http.Transport).Clone())
	}
	request := remoteAgentOperation{Server: f.peer, federationAgentPayload: federationAgentPayload{Operation: "delegate", Project: f.project, Backend: chatmodel.BackendDSH, RequestID: chatmodel.NewID(), Message: "Inspect project", ConfigOptions: chatmodel.AgentConfigSettings{"model": json.RawMessage(`"beta"`)}}}
	if _, err := f.a.remoteAgent(t.Context(), f.identity, f.origin, "", request); !errors.Is(err, errRemoteDSHUnsupported) {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0] != federationDSHCapability {
		t.Fatalf("legacy received non-probe operations: %v", sent)
	}
	var count int
	if err := f.a.store.db.QueryRow(`SELECT count(*) FROM federation_agent_admissions`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("premature admission: %d %v", count, err)
	}
}

func TestFederationDSHConfigCatalogAndDurableHTTPRecovery(t *testing.T) {
	runner := &federationDSHTestRunner{}
	f := remoteFixtureForTest(t, runner)
	enableFederationDSH(t, f.b)
	setDSHChildBridge(f.b, true)
	settings := chatmodel.AgentConfigSettings{"model": json.RawMessage(` "beta" `), "reasoning_effort": json.RawMessage(`"beta-high"`)}
	var support federationDelegationSupport
	if err := json.Unmarshal(f.call(t, federationDSHCapability, federationAgentPayload{}), &support); err != nil || !validFederationDelegationSupport(chatmodel.BackendDSH, support) || support.PeerGeneration == "" {
		t.Fatalf("support: %+v %v", support, err)
	}
	var agents []AgentInfo
	if err := json.Unmarshal(f.call(t, federationDynamicAgents, federationAgentPayload{Project: f.project}), &agents); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, info := range agents {
		if info.Backend == chatmodel.BackendDSH {
			found = true
			if len(info.Catalog.Models) != 0 {
				t.Fatal("DSH used legacy model menu")
			}
		}
	}
	if !found {
		t.Fatal("DSH missing from negotiated directory")
	}
	var first, second federationDelegationCatalog
	catalogRequest := federationAgentPayload{Project: f.project, Backend: chatmodel.BackendDSH, ConfigOptions: settings}
	if err := json.Unmarshal(f.call(t, "config", catalogRequest), &first); err != nil {
		t.Fatal(err)
	}
	catalogRequest.ConfigOptions = chatmodel.AgentConfigSettings{"model": json.RawMessage(`"alpha"`)}
	if err := json.Unmarshal(f.call(t, "config", catalogRequest), &second); err != nil {
		t.Fatal(err)
	}
	project, _ := f.b.store.Project(f.project)
	if first.Scope == "" || first.Scope != second.Scope || strings.Contains(first.Scope, project.Path) || !equalDelegationConfig(first.Dependencies, settings) || first.PeerGeneration != support.PeerGeneration {
		t.Fatalf("invalid catalog binding: %+v %+v", first, second)
	}
	if first.ConfigOptions[1].Options[1].Value != "beta-high" || second.ConfigOptions[1].Options[1].Value != "alpha-high" {
		t.Fatal("dynamic dependencies lost")
	}
	request := federationAgentPayload{Project: f.project, Backend: chatmodel.BackendDSH, RequestID: chatmodel.NewID(), Message: "Inspect project", ConfigOptions: settings}
	var task remoteAgentTask
	operation := remoteAgentOperation{Server: f.peer, WaitSeconds: 2, federationAgentPayload: request}
	operation.Operation = "delegate"
	response := federationDSHHTTP(t, f, operation)
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &task) != nil {
		t.Fatalf("HTTP delegation: %d %s", response.Code, response.Body.String())
	}
	if task.Status != "completed" || task.Text != "DSH delegated result" || !equalDelegationConfig(task.ConfigOptions, settings) {
		t.Fatalf("task: %+v", task)
	}
	var recovered remoteAgentTask
	response = federationDSHHTTP(t, f, operation)
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &recovered) != nil {
		t.Fatalf("HTTP recovery: %d %s", response.Code, response.Body.String())
	}
	if recovered.ID != task.ID || runner.count() != 1 {
		t.Fatalf("retry executed twice: %+v count=%d", recovered, runner.count())
	}
	runner.mu.Lock()
	q := runner.requests[0]
	runner.mu.Unlock()
	if q.Backend != chatmodel.BackendDSH || q.Model != "" || q.ReasoningEffort != "" || !q.ReapAfterTurn || !equalDelegationConfig(q.ConfigOptions, settings) {
		t.Fatalf("native request: %+v", q)
	}
	changed := request
	changed.ConfigOptions = chatmodel.AgentConfigSettings{"model": json.RawMessage(`"alpha"`)}
	_, err := f.a.remoteAgent(t.Context(), f.identity, f.origin, "", remoteAgentOperation{Server: f.peer, federationAgentPayload: federationAgentPayload{Operation: "delegate", Project: changed.Project, Backend: changed.Backend, RequestID: changed.RequestID, Message: changed.Message, ConfigOptions: changed.ConfigOptions}})
	if err == nil || !strings.Contains(err.Error(), "different input") || runner.count() != 1 {
		t.Fatalf("request identity was rebound: %v", err)
	}
}

func TestFederationDSHSelectedWorkspaceCatalogAndContinuation(t *testing.T) {
	runner := &federationDSHTestRunner{}
	f := remoteFixtureForTest(t, runner)
	enableFederationDSH(t, f.b)
	setDSHChildBridge(f.b, true)
	project, err := f.b.store.Project(f.project)
	if err != nil {
		t.Fatal(err)
	}
	sessionFileGit(t, project.Path, "init", "-b", "main")
	sessionFileGit(t, project.Path, "commit", "--allow-empty", "-m", "fixture")
	linked := filepath.Join(t.TempDir(), "dsh-linked")
	sessionFileGit(t, project.Path, "worktree", "add", "-b", "dsh-linked", linked)
	if err := f.b.store.saveProjectPermissionMode(f.project, chatmodel.BackendDSH, "read"); err != nil {
		t.Fatal(err)
	}
	var workspaces delegationWorkspacePage
	if err := json.Unmarshal(f.call(t, "workspaces", federationAgentPayload{Project: f.project}), &workspaces); err != nil || len(workspaces.Items) != 1 {
		t.Fatalf("workspaces: %+v %v", workspaces, err)
	}
	workspace := workspaces.Items[0].ID
	request := federationAgentPayload{Project: f.project, Backend: chatmodel.BackendDSH, WorkspaceID: workspace, ConfigOptions: chatmodel.AgentConfigSettings{"model": json.RawMessage(`"beta"`)}}
	runner.mu.Lock()
	runner.catalogDirectories = nil
	runner.mu.Unlock()
	var catalog federationDelegationCatalog
	if err := json.Unmarshal(f.call(t, "config", request), &catalog); err != nil || catalog.Scope == "" {
		t.Fatalf("catalog: %+v %v", catalog, err)
	}
	runner.mu.Lock()
	directories := append([]string{}, runner.catalogDirectories...)
	runner.mu.Unlock()
	if len(directories) == 0 {
		t.Fatal("catalog did not query target runner")
	}
	for _, directory := range directories {
		if !sameCleanPath(directory, linked) {
			t.Fatalf("catalog used project cwd instead of selected cwd: %q", directory)
		}
	}
	request.Operation, request.RequestID, request.Message = "delegate", chatmodel.NewID(), "Inspect selected checkout"
	operation := remoteAgentOperation{Server: f.peer, WaitSeconds: 2, federationAgentPayload: request}
	var task remoteAgentTask
	response := federationDSHHTTP(t, f, operation)
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &task) != nil || task.Status != "completed" || task.WorkspaceID != workspace {
		t.Fatalf("workspace task: %d %s", response.Code, response.Body.String())
	}
	operation.Conversation, operation.RequestID, operation.WorkspaceID = task.Conversation, chatmodel.NewID(), ""
	response = federationDSHHTTP(t, f, operation)
	var followup remoteAgentTask
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &followup) != nil || followup.Status != "completed" || followup.Conversation != task.Conversation || followup.WorkspaceID != workspace {
		t.Fatalf("workspace continuation: %d %s", response.Code, response.Body.String())
	}
	runner.mu.Lock()
	requests := append([]agent.AgentRequest{}, runner.requests...)
	runner.mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("unexpected native starts: %d", len(requests))
	}
	for _, request := range requests {
		if !sameCleanPath(request.WorkingDirectory, linked) || !request.ReapAfterTurn || string(request.ConfigOptions["permission"]) != `"read"` {
			t.Fatalf("workspace/permission drift: %+v", request)
		}
	}
	sessionFileGit(t, project.Path, "worktree", "remove", linked)
	operation.RequestID = chatmodel.NewID()
	if response := federationDSHHTTP(t, f, operation); response.Code != 400 || runner.count() != 2 {
		t.Fatalf("missing checkout fell back: %d %s", response.Code, response.Body.String())
	}
}

func TestFederationDSHLostReplyOnlyRecovers(t *testing.T) {
	runner := &federationDSHTestRunner{}
	f := remoteFixtureForTest(t, runner)
	enableFederationDSH(t, f.b)
	original := f.a.federationDial
	var sent []string
	lost := false
	f.a.federationDial = func(ctx context.Context, peer FederationPeer, wire []byte) ([]byte, error) {
		var request federationMessage
		_ = json.Unmarshal(wire, &request)
		sent = append(sent, request.Agent.Operation)
		body, err := original(ctx, peer, wire)
		if request.Agent.Operation == federationDSHDelegate && !lost && err == nil {
			lost = true
			return nil, errors.New("reply lost")
		}
		return body, err
	}
	request := remoteAgentOperation{Server: f.peer, WaitSeconds: 2, federationAgentPayload: federationAgentPayload{Operation: "delegate", Project: f.project, Backend: chatmodel.BackendDSH, RequestID: chatmodel.NewID(), Message: "Inspect project"}}
	if response := federationDSHHTTP(t, f, request); response.Code != 400 {
		t.Fatalf("lost reply reported as completed: %d %s", response.Code, response.Body.String())
	}
	creates := 0
	for _, op := range sent {
		if op == federationDSHDelegate {
			creates++
		}
	}
	if creates != 1 {
		t.Fatalf("unknown delivery was retransmitted: %v", sent)
	}
	response := federationDSHHTTP(t, f, request)
	if response.Code != 200 {
		t.Fatalf("HTTP recover: %d %s", response.Code, response.Body.String())
	}
	body := response.Body.Bytes()
	var task remoteAgentTask
	if json.Unmarshal(body, &task) != nil || task.ID == "" || runner.count() != 1 {
		t.Fatalf("recovery: %s count=%d", body, runner.count())
	}
	creates = 0
	recovers := 0
	for _, op := range sent {
		if op == federationDSHDelegate {
			creates++
		}
		if op == federationDSHRecover {
			recovers++
		}
	}
	if creates != 1 || recovers != 1 {
		t.Fatalf("lost reply did not use recovery-only: %v", sent)
	}
	before := len(sent)
	if err := f.a.store.SetFederationTrustUsers(f.peer, false, nil); err != nil {
		t.Fatal(err)
	}
	if response := federationDSHHTTP(t, f, request); response.Code != 400 || len(sent) != before || runner.count() != 1 {
		t.Fatal("revoked peer retained recovery/execution access")
	}
}

func TestFederationDSHFirstSignedRefusalAdmissionShapes(t *testing.T) {
	for _, test := range []struct {
		name, message string
		result        json.RawMessage
		createdTask   bool
		released      bool
	}{
		{name: "explicit_no_task", message: "Target temporarily unavailable", result: json.RawMessage(dshFederationNoTaskResult), released: true},
		{name: "omitted", message: "Target temporarily unavailable"},
		{name: "null", message: "Target temporarily unavailable", result: json.RawMessage(` null `)},
		{name: "unknown_operation", message: federationUnknownOperation, released: true},
		{name: "too_large", message: federationResultTooLarge},
		{name: "too_large_with_marker", message: federationResultTooLarge, result: json.RawMessage(dshFederationNoTaskResult)},
		{name: "task_created", message: "Target refused", result: json.RawMessage(`{"task_created":true}`)},
		{name: "extra_receipt_field", message: "Target refused", result: json.RawMessage(`{"task_created":false,"task_id":"opaque"}`)},
		{name: "non_receipt_shape", message: "Target refused", result: json.RawMessage(`{}`)},
		{name: "malformed_success", result: json.RawMessage(`{}`)},
		{name: "created_receipt_with_error", message: "Refresh unavailable", createdTask: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			runner := &federationDSHTestRunner{}
			f := remoteFixtureForTest(t, runner)
			enableFederationDSH(t, f.b)
			original := f.a.federationDial
			key, err := f.b.store.federationKey()
			if err != nil {
				t.Fatal(err)
			}
			var operations []string
			first := true
			f.a.federationDial = func(ctx context.Context, peer FederationPeer, wire []byte) ([]byte, error) {
				var request federationMessage
				if err := json.Unmarshal(wire, &request); err != nil {
					return nil, err
				}
				if isDSHFederationDelegation(request.Agent.Operation) {
					operations = append(operations, request.Agent.Operation)
				}
				if request.Agent.Operation != federationDSHDelegate || !first {
					return original(ctx, peer, wire)
				}
				first = false
				answer := federationMessage{Version: request.Version, From: request.To, To: request.From, Action: request.Action, Nonce: request.Nonce, SentAt: time.Now().UnixMilli(), Active: true, Response: true,
					Agent: &federationAgentPayload{Operation: request.Agent.Operation, Error: test.message, Result: test.result}}
				if test.createdTask {
					body, err := original(ctx, peer, wire)
					if err != nil {
						return nil, err
					}
					if err := json.Unmarshal(body, &answer); err != nil {
						return nil, err
					}
					answer.Agent.Error = test.message
				}
				return answer.encode(key)
			}
			operation := remoteAgentOperation{Server: f.peer, WaitSeconds: 2, federationAgentPayload: federationAgentPayload{Operation: "delegate", Project: f.project, Backend: chatmodel.BackendDSH, RequestID: chatmodel.NewID(), Message: "Inspect project"}}
			if response := federationDSHHTTP(t, f, operation); response.Code != http.StatusBadRequest {
				t.Fatalf("first rejection: %d %s", response.Code, response.Body.String())
			}
			var admissions int
			if err := f.a.store.db.QueryRow(`SELECT count(*) FROM federation_agent_admissions WHERE request_id=?`, operation.RequestID).Scan(&admissions); err != nil || (admissions == 0) != test.released {
				t.Fatalf("admission=%d released=%v err=%v", admissions, test.released, err)
			}
			response := federationDSHHTTP(t, f, operation)
			want := federationDSHRecover
			if test.released {
				want = federationDSHDelegate
			}
			if len(operations) != 2 || operations[0] != federationDSHDelegate || operations[1] != want {
				t.Fatalf("wrong retry operation: %v", operations)
			}
			if test.released || test.createdTask {
				if response.Code != http.StatusOK {
					t.Fatalf("same-ID retry: %d %s", response.Code, response.Body.String())
				}
				var task remoteAgentTask
				if err := json.Unmarshal(response.Body.Bytes(), &task); err != nil || task.Status != "completed" || runner.count() != 1 {
					t.Fatalf("retry duplicated or lost task: %+v runs=%d %v", task, runner.count(), err)
				}
			} else if response.Code != http.StatusBadRequest || runner.count() != 0 {
				t.Fatalf("unknown result was retransmitted: %d runs=%d", response.Code, runner.count())
			}
		})
	}
}

func TestFederationDSHCreatedTaskReadFailureKeepsAdmission(t *testing.T) {
	runner := &federationDSHTestRunner{}
	f := remoteFixtureForTest(t, runner)
	enableFederationDSH(t, f.b)
	operation := remoteAgentOperation{Server: f.peer, WaitSeconds: 2, federationAgentPayload: federationAgentPayload{Operation: "delegate", Project: f.project, Backend: chatmodel.BackendDSH, RequestID: chatmodel.NewID(), Message: "Inspect project"}}
	response := federationDSHHTTP(t, f, operation)
	var initial remoteAgentTask
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &initial) != nil || initial.Status != "completed" {
		t.Fatalf("initial task: %d %s", response.Code, response.Body.String())
	}
	var body string
	if err := f.b.store.db.QueryRow(`SELECT body FROM federation_agent_tasks WHERE id=?`, initial.ID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	// 模拟源端首次保存准入时，目标端已存在任务回执。
	if _, err := f.a.store.db.Exec(`DELETE FROM federation_agent_admissions WHERE request_id=?`, operation.RequestID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.b.store.db.Exec(`UPDATE federation_agent_tasks SET body='invalid-json' WHERE id=?`, initial.ID); err != nil {
		t.Fatal(err)
	}
	original := f.a.federationDial
	var operations []string
	f.a.federationDial = func(ctx context.Context, peer FederationPeer, wire []byte) ([]byte, error) {
		var request, answer federationMessage
		_ = json.Unmarshal(wire, &request)
		result, err := original(ctx, peer, wire)
		if isDSHFederationDelegation(request.Agent.Operation) {
			operations = append(operations, request.Agent.Operation)
			if err == nil && json.Unmarshal(result, &answer) == nil && answer.Agent.Error != "" && (len(answer.Agent.Result) != 0 || dshFederationRejectedWithoutReceipt(*answer.Agent)) {
				t.Error("existing receipt read failure published no-task evidence")
			}
		}
		return result, err
	}
	for range 2 {
		if response := federationDSHHTTP(t, f, operation); response.Code != http.StatusBadRequest {
			t.Fatalf("receipt read refusal: %d %s", response.Code, response.Body.String())
		}
		var admissions int
		if err := f.a.store.db.QueryRow(`SELECT count(*) FROM federation_agent_admissions WHERE request_id=?`, operation.RequestID).Scan(&admissions); err != nil || admissions != 1 || runner.count() != 1 {
			t.Fatalf("existing task lost recovery protection: %d runs=%d %v", admissions, runner.count(), err)
		}
	}
	if _, err := f.b.store.db.Exec(`UPDATE federation_agent_tasks SET body=? WHERE id=?`, body, initial.ID); err != nil {
		t.Fatal(err)
	}
	response = federationDSHHTTP(t, f, operation)
	var recovered remoteAgentTask
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &recovered) != nil || recovered.ID != initial.ID || runner.count() != 1 {
		t.Fatalf("receipt restoration duplicated task: %d %s", response.Code, response.Body.String())
	}
	if len(operations) != 3 || operations[0] != federationDSHDelegate || operations[1] != federationDSHRecover || operations[2] != federationDSHRecover {
		t.Fatalf("read failure retransmitted: %v", operations)
	}
}

func TestFederationDSHLaterSignedRefusalKeepsUnknownAdmission(t *testing.T) {
	runner := &federationDSHTestRunner{}
	f := remoteFixtureForTest(t, runner)
	enableFederationDSH(t, f.b)
	original := f.a.federationDial
	key, err := f.b.store.federationKey()
	if err != nil {
		t.Fatal(err)
	}
	var operations []string
	f.a.federationDial = func(ctx context.Context, peer FederationPeer, wire []byte) ([]byte, error) {
		var request federationMessage
		if err := json.Unmarshal(wire, &request); err != nil {
			return nil, err
		}
		if !isDSHFederationDelegation(request.Agent.Operation) {
			return original(ctx, peer, wire)
		}
		operations = append(operations, request.Agent.Operation)
		if request.Agent.Operation == federationDSHDelegate {
			return nil, errors.New("unknown delivery")
		}
		answer := federationMessage{Version: request.Version, From: request.To, To: request.From, Action: request.Action, Nonce: request.Nonce, SentAt: time.Now().UnixMilli(), Active: true, Response: true,
			Agent: &federationAgentPayload{Operation: request.Agent.Operation, Error: errRemoteAgentPriorNotFound.Error()}}
		return answer.encode(key)
	}
	operation := remoteAgentOperation{Server: f.peer, federationAgentPayload: federationAgentPayload{Operation: "delegate", Project: f.project, Backend: chatmodel.BackendDSH, RequestID: chatmodel.NewID(), Message: "Inspect project"}}
	for range 3 {
		if response := federationDSHHTTP(t, f, operation); response.Code != http.StatusBadRequest {
			t.Fatalf("unknown recovery: %d %s", response.Code, response.Body.String())
		}
	}
	var admissions int
	if err := f.a.store.db.QueryRow(`SELECT count(*) FROM federation_agent_admissions WHERE request_id=?`, operation.RequestID).Scan(&admissions); err != nil || admissions != 1 || runner.count() != 0 {
		t.Fatalf("later refusal released unknown admission: %d %v", admissions, err)
	}
	if len(operations) != 3 || operations[0] != federationDSHDelegate || operations[1] != federationDSHRecover || operations[2] != federationDSHRecover {
		t.Fatalf("unknown delivery was retransmitted: %v", operations)
	}
}

func TestLocalDSHProductionDispatcherConfigPermissionAndReplay(t *testing.T) {
	runner := &federationDSHTestRunner{}
	m := newLocalDelegationCapabilityFixture(t, runner)
	enableFederationDSH(t, m.a)
	m.a.settings.DSHMCPBridgeEnabled = true
	if err := m.a.store.saveProjectPermissionMode(m.project, chatmodel.BackendDSH, "read"); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"server": localAgentServer, "project": m.project, "agent": chatmodel.BackendDSH, "config_options": map[string]string{"model": "beta", "reasoning_effort": "beta-high"}}
	var catalog federationDelegationCatalog
	if json.Unmarshal(m.execute(t, "config", args, nil).data(t), &catalog) != nil || len(catalog.ConfigOptions[2].Options) != 1 || catalog.ConfigOptions[2].Options[0].Value != "read" {
		t.Fatalf("permission menu exceeds default: %+v", catalog)
	}
	request := chatmodel.NewID()
	args["request_id"] = request
	args["message"] = "Inspect project"
	args["wait_seconds"] = 2
	bad := map[string]any{"server": localAgentServer, "project": m.project, "agent": chatmodel.BackendDSH, "request_id": chatmodel.NewID(), "message": "Inspect project", "config_options": map[string]string{"permission": "write"}}
	if response := m.execute(t, "delegate", bad, nil); !response.Result.IsError {
		t.Fatal("dynamic permission escalated project default")
	}
	var count int
	if err := m.a.store.db.QueryRow(`SELECT count(*) FROM local_delegation_chats`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("invalid config reserved child: %d %v", count, err)
	}
	var task remoteAgentMCPTask
	if json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &task) != nil || task.Status != "completed" {
		t.Fatalf("local task: %+v", task)
	}
	if response := m.execute(t, "delegate", args, nil); response.Result.IsError {
		t.Fatal(response.Result.Content[0].Text)
	}
	if runner.count() != 1 {
		t.Fatalf("duplicate local request: %d", runner.count())
	}
	runner.mu.Lock()
	q := runner.requests[0]
	runner.mu.Unlock()
	if !q.ReapAfterTurn || string(q.ConfigOptions["permission"]) != `"read"` {
		t.Fatalf("project mode not pinned in native request: %+v", q)
	}
	other := testUser(t, m.a.store, "other-dsh-owner")
	project := testProject(t, m.a.store, other)
	args["project"] = project.ID
	args["request_id"] = chatmodel.NewID()
	if response := m.execute(t, "delegate", args, nil); !response.Result.IsError || runner.count() != 1 {
		t.Fatal("cross-project grant delegated")
	}
}

func TestFederationDSHDirectoryAndAdmissionUseSamePreflight(t *testing.T) {
	runner := &federationDSHTestRunner{preflightErr: errors.New("owned cleanup unavailable")}
	m := newLocalDelegationCapabilityFixture(t, runner)
	enableFederationDSH(t, m.a)
	var page struct {
		Items []federationCodeModeAgent `json:"items"`
	}
	if json.Unmarshal(m.execute(t, federationDynamicAgents, map[string]string{"server": localAgentServer, "project": m.project}, nil).data(t), &page) != nil {
		t.Fatal("bad directory")
	}
	for _, info := range page.Items {
		if info.Backend == chatmodel.BackendDSH {
			t.Fatal("directory advertises unlaunchable DSH")
		}
	}
	args := map[string]any{"server": localAgentServer, "project": m.project, "agent": chatmodel.BackendDSH, "request_id": chatmodel.NewID(), "message": "Inspect project"}
	if response := m.execute(t, "delegate", args, nil); !response.Result.IsError {
		t.Fatal("admission bypassed preflight")
	}
	var count int
	if err := m.a.store.db.QueryRow(`SELECT count(*) FROM local_delegation_chats`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("preflight reserved a child: %d %v", count, err)
	}
}

func TestLocalDSHRechecksProjectDefaultBeforeTranscript(t *testing.T) {
	runner := &federationDSHTestRunner{}
	m := newLocalDelegationCapabilityFixture(t, runner)
	enableFederationDSH(t, m.a)
	m.a.settings.DSHMCPBridgeEnabled = true
	if err := m.a.store.saveProjectPermissionMode(m.project, chatmodel.BackendDSH, "read"); err != nil {
		t.Fatal(err)
	}
	runner.before = func() {
		if err := m.a.store.saveProjectPermissionMode(m.project, chatmodel.BackendDSH, "write"); err != nil {
			t.Error(err)
		}
	}
	args := map[string]any{"server": localAgentServer, "project": m.project, "agent": chatmodel.BackendDSH, "request_id": chatmodel.NewID(), "message": "Inspect project", "wait_seconds": 2}
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	if task.Status != "failed" || task.Error == "" || runner.count() != 0 {
		t.Fatalf("changed permission reached native input: %+v count=%d", task, runner.count())
	}
	m.release()
	if response := m.execute(t, federationDSHCapability, map[string]string{"server": localAgentServer}, nil); !response.Result.IsError {
		t.Fatal("revoked grant retained federation capability")
	}
}

func TestFederationDSHDefaultOmissionAndCanonicalFingerprint(t *testing.T) {
	base := federationAgentPayload{Operation: "delegate", Backend: chatmodel.BackendCodex, RequestID: chatmodel.NewID(), Message: "Inspect"}
	wire, _ := json.Marshal(base)
	if bytes.Contains(wire, []byte("config_options")) {
		t.Fatal(string(wire))
	}
	base.ConfigOptions = chatmodel.AgentConfigSettings{}
	wire, _ = json.Marshal(base)
	if bytes.Contains(wire, []byte("config_options")) {
		t.Fatal(string(wire))
	}
	base.Backend = chatmodel.BackendDSH
	base.ConfigOptions = chatmodel.AgentConfigSettings{"model": json.RawMessage(`"beta"`)}
	other := base
	other.Operation = federationDSHRecover
	other.ConfigOptions = chatmodel.AgentConfigSettings{"model": json.RawMessage(` "beta" `)}
	if federationDelegationFingerprint(base) != federationDelegationFingerprint(other) {
		t.Fatal("equivalent config changed durable fingerprint")
	}
	other.ConfigOptions = chatmodel.AgentConfigSettings{"model": json.RawMessage(`"alpha"`)}
	if federationDelegationFingerprint(base) == federationDelegationFingerprint(other) {
		t.Fatal("config missing from fingerprint")
	}
	if !isParentReviewDelegation(federationDSHDelegate) || !isParentReviewDelegation(federationDSHRecover) {
		t.Fatal("explicit DSH operation lost parent review support")
	}
}

// 保持原生输入和生产守卫，仅控制子回合完成时机以检查真实消息授权。
type federationDSHMessageRunner struct {
	federationDSHTestRunner
	started chan agent.AgentRequest
	release chan struct{}
}

func (r *federationDSHMessageRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	result, err := r.federationDSHTestRunner.Run(ctx, request, emit)
	if err != nil {
		return result, err
	}
	select {
	case r.started <- request:
	case <-ctx.Done():
		return result, ctx.Err()
	}
	select {
	case <-r.release:
		return result, nil
	case <-ctx.Done():
		return result, ctx.Err()
	}
}

func newDSHChildCapabilityFixture(t *testing.T, location string, runner agent.AgentRunner) (federationCodeModeFixture, *App) {
	t.Helper()
	var m federationCodeModeFixture
	var target *App
	if location == "local" {
		m = newLocalDelegationCapabilityFixture(t, runner)
		m.peer = localAgentServer
		target = m.a
	} else {
		m = newFederationCodeModeFixture(t, remoteFixtureForTest(t, runner))
		m.direct = true
		target = m.b
	}
	enableFederationDSH(t, target)
	if err := target.store.saveProjectPermissionMode(m.project, chatmodel.BackendDSH, "read"); err != nil {
		t.Fatal(err)
	}
	return m, target
}

func setDSHChildBridge(app *App, enabled bool) {
	app.configMu.Lock()
	app.settings.DSHMCPBridgeEnabled = enabled
	app.configMu.Unlock()
}

type unverifiedDSHCleanupRunner struct{ federationDSHMessageRunner }

func (r *unverifiedDSHCleanupRunner) Run(ctx context.Context, req agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	result, err := r.federationDSHMessageRunner.Run(ctx, req, emit)
	result.AgentState = &chatmodel.AgentState{Cleanup: "cleanup_unverified"}
	return result, err
}

func TestDelegatedDSHUnverifiedCleanupKeepsStopObligation(t *testing.T) {
	t.Setenv("DSH_HOME", t.TempDir())
	for _, location := range []string{"local", "signed_remote"} {
		t.Run(location, func(t *testing.T) {
			runner := &unverifiedDSHCleanupRunner{}
			runner.started = make(chan agent.AgentRequest, 1)
			m, target := newDSHChildCapabilityFixture(t, location, runner)
			args := map[string]any{"server": m.peer, "project": m.project, "agent": chatmodel.BackendDSH, "message": "Inspect", "request_id": chatmodel.NewID()}
			var task remoteAgentTask
			if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &task); err != nil {
				t.Fatal(err)
			}
			waitDelegationSignal(t, runner.started)
			grant := delegationTestGrant(m.a, m.config)
			state := &agentDelegationWait{store: m.a.store}
			state.observe(grant, m.peer, task, true)
			if err := m.a.stopOwnedAgentDelegations(state); err == nil {
				t.Fatal("清理未核实却确认已停止")
			}
			target.turns.Wait()
			var status, stop string
			if err := m.a.store.db.QueryRow(`SELECT last_status,stop_state FROM agent_delegation_executions WHERE task_id=? AND turn_id=?`, task.ID, task.TurnID).Scan(&status, &stop); err != nil || status != "interrupted" || stop != "unconfirmed" {
				t.Fatalf("停止责任丢失：%s %s %v", status, stop, err)
			}
		})
	}
}

func TestFederationDSHChildMessagesProductionMatrix(t *testing.T) {
	for _, location := range []string{"local", "signed_remote"} {
		t.Run(location, func(t *testing.T) {
			runner := &federationDSHMessageRunner{started: make(chan agent.AgentRequest, 2), release: make(chan struct{})}
			m, target := newDSHChildCapabilityFixture(t, location, runner)
			directory := func(want bool) {
				t.Helper()
				var page struct {
					Items []federationCodeModeAgent `json:"items"`
				}
				body := m.execute(t, federationDynamicAgents, map[string]string{"server": m.peer, "project": m.project}, nil).data(t)
				if err := json.Unmarshal(body, &page); err != nil {
					t.Fatal(err)
				}
				found := false
				for _, item := range page.Items {
					found = found || item.Backend == chatmodel.BackendDSH
				}
				if found != want {
					t.Fatalf("message directory disagrees with bridge admission: %s", body)
				}
			}
			// 默认 bridge 可发现消息目标；显式关闭后目录和准入必须同时拒绝。
			directory(true)
			setDSHChildBridge(target, false)
			directory(false)
			if response := m.execute(t, "config", map[string]string{"server": m.peer, "project": m.project, "agent": string(chatmodel.BackendDSH)}, nil); !response.Result.IsError {
				t.Fatal("message catalog advertised a target whose bridge is disabled")
			}
			args := map[string]any{"server": m.peer, "project": m.project, "agent": chatmodel.BackendDSH, "message": "Inspect assigned work", "request_id": chatmodel.NewID()}
			var approve func(chatmodel.ApprovalRequest) bool
			if location != "local" {
				approve = allowFederationCodeMode
			}
			if response := m.execute(t, "delegate", args, approve); !response.Result.IsError {
				t.Fatal("disabled target bridge admitted a message-scoped child")
			}
			var count int
			if err := target.store.db.QueryRow(`SELECT count(*) FROM federation_agent_tasks`).Scan(&count); err != nil || count != 0 || runner.count() != 0 {
				t.Fatalf("bridge refusal claimed or ran a task: %d %v", count, err)
			}
			setDSHChildBridge(target, true)
			directory(true)
			args["request_id"] = chatmodel.NewID()
			if response := m.execute(t, "delegate", args, func(chatmodel.ApprovalRequest) bool {
				setDSHChildBridge(target, false)
				return true
			}); !response.Result.IsError {
				t.Fatal("bridge disabled during confirmation still claimed a task")
			}
			if err := target.store.db.QueryRow(`SELECT count(*) FROM federation_agent_tasks`).Scan(&count); err != nil || count != 0 || runner.count() != 0 {
				t.Fatalf("confirmation bypassed the bridge recheck: %d %v", count, err)
			}
			setDSHChildBridge(target, true)
			// 已确认准入前拒绝，必须允许用相同 request ID 重试。
			var task remoteAgentMCPTask
			if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &task); err != nil || task.Status != "running" {
				t.Fatalf("DSH child admission: %+v %v", task, err)
			}
			request := waitDelegationSignal(t, runner.started)
			if request.MCP == nil || request.ChatID != task.Conversation || request.TurnID != task.TurnID || !request.ReapAfterTurn {
				t.Fatalf("child lost exact message scope or cleanup policy: %+v", request)
			}
			grant := delegationTestGrant(target, request.MCP)
			capabilities, err := target.codeModeCapabilities(grant)
			wantCount := 6
			if location == "local" {
				wantCount++
			}
			if err != nil || len(capabilities) != wantCount {
				t.Fatalf("DSH child has unexpected capabilities: %+v %v", capabilities, err)
			}
			for _, capability := range capabilities {
				switch capability.ID {
				case "federation.send", "federation.inbox", "federation.peers":
					continue
				case "attention.ask", "attention.wait", "attention.ack":
					continue
				case "work.submit_report":
					if location == "local" {
						continue
					}
				}
				t.Fatalf("DSH child received an unrelated capability: %+v", capability)
			}
			call := func(id string, arguments any) federationCodeModeResponse {
				t.Helper()
				body, err := json.Marshal(arguments)
				if err != nil {
					t.Fatal(err)
				}
				response := testCodeModeCapability(t.Context(), target, request.MCP, id, body)
				var out federationCodeModeResponse
				if err := json.Unmarshal(response.Body.Bytes(), &out); err != nil {
					t.Fatal(err)
				}
				return out
			}
			if response := call("federation.delegate", args); !response.Result.IsError || runner.count() != 1 {
				t.Fatal("DSH child transitively delegated")
			}
			report := call("work.submit_report", map[string]string{"status": "progress", "completed": "Inspected scope"})
			if location == "local" {
				report.data(t)
			} else if !report.Result.IsError {
				t.Fatal("Remote Worker unexpectedly submitted a report")
			}
			call("federation.peers", map[string]any{}).data(t)
			call("federation.send", map[string]string{"message": "Scoped DSH progress"}).data(t)
			parent := map[string]string{"server": m.peer, "task_id": task.ID}
			assertTaskMessageTexts(t, m.execute(t, "inbox", parent, nil).data(t), "Scoped DSH progress")
			m.execute(t, "send", map[string]string{"server": m.peer, "task_id": task.ID, "message": "Continue assigned scope"}, allowFederationCodeMode).data(t)
			assertTaskMessageTexts(t, call("federation.inbox", map[string]any{}).data(t), "Continue assigned scope")
			setDSHChildBridge(target, false)
			if _, err := target.codeModeCapabilities(grant); err == nil {
				t.Fatal("disabled bridge retained the child's capability directory")
			}
			if response := call("federation.send", map[string]string{"message": "Must not send"}); !response.Result.IsError {
				t.Fatal("disabled bridge retained a live child message grant")
			}
			setDSHChildBridge(target, true)
			close(runner.release)
			var finished remoteAgentMCPTask
			if err := json.Unmarshal(m.execute(t, "task", map[string]any{"server": m.peer, "task_id": task.ID, "wait_seconds": 2}, nil).data(t), &finished); err != nil || finished.Status != "completed" {
				t.Fatalf("child completion: %+v %v", finished, err)
			}
			setDSHChildBridge(target, false)
			if response := m.execute(t, "delegate", args, approve); response.Result.IsError || runner.count() != 1 {
				t.Fatal("bridge gate prevented prior task recovery")
			}
			if location == "signed_remote" {
				response := federationDSHHTTP(t, m.remoteFixture, remoteAgentOperation{Server: m.peer, federationAgentPayload: federationAgentPayload{Operation: federationDynamicAgents, Project: m.project}})
				var agents []AgentInfo
				if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &agents) != nil {
					t.Fatalf("ordinary HTTP directory: %d %s", response.Code, response.Body.String())
				}
				found := false
				for _, info := range agents {
					found = found || info.Backend == chatmodel.BackendDSH
				}
				if !found {
					t.Fatal("bridge gate hid an ordinary HTTP DSH target")
				}
				operation := remoteAgentOperation{Server: m.peer, WaitSeconds: 2, federationAgentPayload: federationAgentPayload{Operation: "delegate", Project: m.project, Backend: chatmodel.BackendDSH, Message: "Ordinary HTTP task", RequestID: chatmodel.NewID()}}
				response = federationDSHHTTP(t, m.remoteFixture, operation)
				if response.Code != http.StatusOK {
					t.Fatalf("bridge gate blocked an ordinary HTTP task: %d %s", response.Code, response.Body.String())
				}
				plain := waitDelegationSignal(t, runner.started)
				if plain.MCP != nil {
					t.Fatal("ordinary HTTP delegation acquired a message grant")
				}
			}
		})
	}
}

func TestFederationDSHNativeDefaultContinuationWithoutPublicValues(t *testing.T) {
	for _, location := range []string{"local", "signed_remote"} {
		t.Run(location, func(t *testing.T) {
			runner := &federationDSHTestRunner{nativeDefault: "read"}
			m, target := newDSHChildCapabilityFixture(t, location, runner)
			setDSHChildBridge(target, true)
			if _, err := target.store.db.Exec(`DELETE FROM project_permission_preferences WHERE project_id=? AND backend=?`, m.project, chatmodel.BackendDSH); err != nil {
				t.Fatal(err)
			}
			args := map[string]any{"server": m.peer, "project": m.project, "agent": chatmodel.BackendDSH, "message": "Initial task", "request_id": chatmodel.NewID(), "wait_seconds": 2}
			var first remoteAgentMCPTask
			if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &first); err != nil || first.Status != "completed" {
				t.Fatalf("initial task: %+v %v", first, err)
			}
			// 既有聊天的更宽权限覆盖值不是目标的原生默认权限。
			if err := target.store.saveAgentConfigChoices(first.Conversation, chatmodel.AgentConfigSettings{"permission": json.RawMessage(`"write"`)}); err != nil {
				t.Fatal(err)
			}
			catalogArgs := map[string]any{"server": m.peer, "project": m.project, "agent": chatmodel.BackendDSH, "conversation_id": first.Conversation}
			body := m.execute(t, "config", catalogArgs, nil).data(t)
			var catalog federationDelegationCatalog
			if err := json.Unmarshal(body, &catalog); err != nil {
				t.Fatal(err)
			}
			project, _ := target.store.Project(m.project)
			if bytes.Contains(body, []byte(project.Path)) || bytes.Contains(body, []byte(target.store.dshSourceEnvironment())) {
				t.Fatalf("public catalog leaked source: %s", body)
			}
			for _, option := range catalog.ConfigOptions {
				if option.CurrentValue != nil || option.Category == "permission" && (len(option.Options) != 1 || option.Options[0].Value != "read") {
					t.Fatalf("public catalog published session state or broader permission: %+v", option)
				}
			}
			args["conversation_id"], args["request_id"], args["message"] = first.Conversation, chatmodel.NewID(), "Continue task"
			var next remoteAgentMCPTask
			if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &next); err != nil || next.Status != "completed" || next.Conversation != first.Conversation || runner.count() != 2 {
				t.Fatalf("native default continuation: %+v %v", next, err)
			}
			runner.mu.Lock()
			requests := append([]agent.AgentRequest{}, runner.requests...)
			runner.nativeDefault = ""
			runner.mu.Unlock()
			for _, request := range requests {
				if string(request.ConfigOptions["permission"]) != `"read"` {
					t.Fatalf("native default not pinned: %+v", request)
				}
			}
			args["request_id"] = chatmodel.NewID()
			var approve func(chatmodel.ApprovalRequest) bool
			if location == "signed_remote" {
				approve = allowFederationCodeMode
			}
			if response := m.execute(t, "delegate", args, approve); !response.Result.IsError || runner.count() != 2 {
				t.Fatal("unverified native default inherited a chat permission")
			}
		})
	}
}

func TestFederationDSHCatalogNormalizesStaleDependenciesButAdmissionIsStrict(t *testing.T) {
	for _, location := range []string{"local", "signed_remote"} {
		t.Run(location, func(t *testing.T) {
			runner := &federationDSHTestRunner{}
			m, target := newDSHChildCapabilityFixture(t, location, runner)
			setDSHChildBridge(target, true)
			var invalidApprove func(chatmodel.ApprovalRequest) bool
			if location == "signed_remote" {
				invalidApprove = allowFederationCodeMode
			}
			for _, model := range []string{"beta", "plain"} {
				settings := map[string]any{"model": model, "reasoning_effort": "alpha-high"}
				args := map[string]any{"server": m.peer, "project": m.project, "agent": chatmodel.BackendDSH, "config_options": settings}
				var catalog federationDelegationCatalog
				if err := json.Unmarshal(m.execute(t, "config", args, nil).data(t), &catalog); err != nil {
					t.Fatal(err)
				}
				if string(catalog.Dependencies["reasoning_effort"]) != `"alpha-high"` || string(catalog.Dependencies["model"]) != `"`+model+`"` {
					t.Fatalf("catalog rewrote dependency identity: %+v", catalog.Dependencies)
				}
				hasThought := false
				for _, option := range catalog.ConfigOptions {
					if option.Category == "thought_level" {
						hasThought = true
						if len(option.Options) != 2 || option.Options[1].Value != "beta-high" {
							t.Fatalf("catalog retained old model schema: %+v", option)
						}
					}
				}
				if hasThought != (model == "beta") {
					t.Fatalf("wrong selected model schema: %+v", catalog.ConfigOptions)
				}
				args["request_id"], args["message"], args["wait_seconds"] = chatmodel.NewID(), "Inspect project", 2
				if response := m.execute(t, "delegate", args, invalidApprove); !response.Result.IsError {
					t.Fatal("execution accepted stale explicit dependency")
				}
				delete(settings, "reasoning_effort") // 客户端按返回的 schema 归一化草稿。
				args["request_id"] = chatmodel.NewID()
				var task remoteAgentMCPTask
				if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &task); err != nil || task.Status != "completed" {
					t.Fatalf("normalized execution: %+v %v", task, err)
				}
			}
			for _, settings := range []map[string]any{
				{"model": "missing", "reasoning_effort": "alpha-high"},
				{"model": "beta", "unknown": "anything"},
				{"model": "beta", "permission": "write"},
				{"model": "beta", "reasoning_effort": true},
			} {
				args := map[string]any{"server": m.peer, "project": m.project, "agent": chatmodel.BackendDSH, "config_options": settings}
				if response := m.execute(t, "config", args, nil); !response.Result.IsError {
					t.Fatalf("catalog weakened a non-dependency boundary: %v", settings)
				}
				args["request_id"], args["message"] = chatmodel.NewID(), "Inspect project"
				if response := m.execute(t, "delegate", args, invalidApprove); !response.Result.IsError {
					t.Fatalf("admission weakened a safety boundary: %v", settings)
				}
			}
			var count int
			if err := target.store.db.QueryRow(`SELECT count(*) FROM federation_agent_tasks`).Scan(&count); err != nil || count != 2 || runner.count() != 2 {
				t.Fatalf("invalid config claimed or ran tasks: %d runs=%d %v", count, runner.count(), err)
			}
		})
	}
}

func TestFederationDSHGuardDoesNotInspectOwnedLeaseAfterBind(t *testing.T) {
	for _, location := range []string{"local", "signed_remote"} {
		t.Run(location, func(t *testing.T) {
			runner := &federationDSHTestRunner{}
			m, target := newDSHChildCapabilityFixture(t, location, runner)
			setDSHChildBridge(target, true)
			args := map[string]any{"server": m.peer, "project": m.project, "agent": chatmodel.BackendDSH, "message": "Inspect fixture documentation", "request_id": chatmodel.NewID(), "wait_seconds": 2}
			var task remoteAgentMCPTask
			if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &task); err != nil {
				t.Fatal(err)
			}
			current, ok := target.store.getSession(task.Conversation)
			if !ok || current.NativeSessionID != "session:opaque/one" || task.TurnID == "" {
				t.Fatalf("native binding or application turn missing: task=%+v chat=%+v", task, current)
			}
			runner.mu.Lock()
			prompts, ownedInspections, sourceInspections := runner.prompts, runner.ownedInspections, runner.sourceInspections
			runner.mu.Unlock()
			if task.Status != "completed" || prompts != 1 || ownedInspections != 0 || sourceInspections == 0 {
				t.Fatalf("production guard skipped source validation or re-entered idle ownership inspection: task=%+v prompts=%d owned_inspections=%d source_inspections=%d", task, prompts, ownedInspections, sourceInspections)
			}
		})
	}
}

func TestFederationDSHGuardRechecksAfterBind(t *testing.T) {
	for _, location := range []string{"local", "signed_remote"} {
		for _, changed := range []string{"permission", "directory", "login", "native_source"} {
			t.Run(location+"/"+changed, func(t *testing.T) {
				runner := &federationDSHTestRunner{finished: make(chan error, 1)}
				m, target := newDSHChildCapabilityFixture(t, location, runner)
				setDSHChildBridge(target, true)
				alternate := t.TempDir()
				runner.afterBind = func(q agent.AgentRequest) error {
					switch changed {
					case "permission":
						return target.store.saveProjectPermissionMode(m.project, chatmodel.BackendDSH, "write")
					case "directory":
						_, err := target.store.db.Exec(`UPDATE session_workspaces SET directory=? WHERE session_id=?`, alternate, q.ChatID)
						return err
					case "native_source":
						runner.mu.Lock()
						runner.sourceErr = errors.New("DSH projected working directory differs from the authorized source")
						runner.mu.Unlock()
						return nil
					default:
						if location == "local" {
							_, err := target.store.db.Exec(`UPDATE auth_sessions SET expires_at=0 WHERE token_hash=?`, m.identity.TokenHash)
							return err
						}
						child, ok := target.store.getSession(q.ChatID)
						if !ok {
							return errors.New("child missing")
						}
						_, err := target.store.db.Exec(`UPDATE users SET disabled=1 WHERE id=?`, child.UserID)
						return err
					}
				}
				args := map[string]any{"server": m.peer, "project": m.project, "agent": chatmodel.BackendDSH, "message": "Inspect fixture documentation", "request_id": chatmodel.NewID(), "wait_seconds": 2}
				_ = m.execute(t, "delegate", args, allowFederationCodeMode)
				var runErr error
				select {
				case runErr = <-runner.finished:
				case <-time.After(3 * time.Second):
					t.Fatal("guard did not settle")
				}
				runner.mu.Lock()
				prompts := runner.prompts
				runner.mu.Unlock()
				if runErr == nil || prompts != 0 || strings.Contains(runErr.Error(), "HTTP 409") {
					t.Fatalf("post-binding %s recheck was reduced or masked: prompts=%d err=%v", changed, prompts, runErr)
				}
			})
		}
	}
}

func TestFederationDSHContinuationPolicyPreflightBeforeClaim(t *testing.T) {
	for _, location := range []string{"local", "signed_remote"} {
		t.Run(location, func(t *testing.T) {
			runner := &federationDSHTestRunner{}
			m, target := newDSHChildCapabilityFixture(t, location, runner)
			setDSHChildBridge(target, true)
			args := map[string]any{"server": m.peer, "project": m.project, "agent": chatmodel.BackendDSH, "message": "Initial task", "request_id": chatmodel.NewID(), "wait_seconds": 2}
			var first remoteAgentMCPTask
			if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &first); err != nil || first.Status != "completed" {
				t.Fatalf("initial task: %+v %v", first, err)
			}
			runner.mu.Lock()
			initial := runner.requests[0]
			runner.continuationErr = errors.New("warm native root is not policy owned")
			runner.mu.Unlock()
			args["conversation_id"], args["request_id"], args["message"] = first.Conversation, chatmodel.NewID(), "Continue task"
			if response := m.execute(t, "delegate", args, allowFederationCodeMode); !response.Result.IsError {
				t.Fatal("warm unowned native root was admitted for cleanup")
			}
			var count int
			if err := target.store.db.QueryRow(`SELECT count(*) FROM federation_agent_tasks`).Scan(&count); err != nil || count != 1 || runner.count() != 1 {
				t.Fatalf("policy refusal claimed or ran a continuation: %d %v", count, err)
			}
			runner.mu.Lock()
			var precise []agent.AgentRequest
			for _, request := range runner.preflights {
				if request.NativeSessionID != "" && request.ReapAfterTurn {
					precise = append(precise, request)
				}
			}
			runner.continuationErr = nil
			runner.mu.Unlock()
			if len(precise) == 0 {
				t.Fatal("continuation only preflighted a directory, not its native root")
			}
			for _, request := range precise {
				if request.NativeSessionID != "session:opaque/one" || request.WorkingDirectory != initial.WorkingDirectory || !request.ReapAfterTurn || request.Prompt != "" || request.ChatID != "" {
					t.Fatalf("preflight created input or inspected the wrong native root: %+v", request)
				}
			}
			// 明确拒绝未创建任务；冷根允许用相同请求身份重试。
			var next remoteAgentMCPTask
			if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &next); err != nil || next.Status != "completed" || next.Conversation != first.Conversation || runner.count() != 2 {
				t.Fatalf("cold continuation lost its exact conversation: %+v %v", next, err)
			}
		})
	}
}
