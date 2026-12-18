package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

type delegationWaitRunner struct {
	publicACPRunner
	app            *App
	parent         string
	server         string
	project        string
	tasks          []remoteAgentMCPTask
	parentReturned chan struct{}
	childStarted   chan agent.AgentRequest
	childRelease   chan struct{}
	continued      chan agent.AgentRequest
	childApproval  bool
	readResult     bool
	children       int
	failure        error
	prepareParent  func(context.Context, agent.AgentRequest) error
	parentResult   func(agent.AgentRequest, *agent.AgentResult)
}

func (r *delegationWaitRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	if request.ChatID != r.parent {
		r.childStarted <- request
		if r.childApproval {
			if _, err := request.Approve(ctx, chatmodel.ApprovalRequest{Kind: "permission", Title: "Child approval"}); err != nil {
				return agent.AgentResult{}, err
			}
		}
		select {
		case <-r.childRelease:
		case <-ctx.Done():
			return agent.AgentResult{}, ctx.Err()
		}
		return agent.AgentResult{SessionID: request.ChatID, Text: "child completed", Parts: []chatmodel.Part{{Role: "assistant", Kind: "text", Phase: "final_answer", Text: "child completed"}}}, r.failure
	}
	if r.prepareParent != nil {
		if err := r.prepareParent(ctx, request); err != nil {
			return agent.AgentResult{}, err
		}
	}
	root := "parent-native"
	if request.Backend.IsACP() {
		root = "opaque:/root"
		r.muACP.Lock()
		hooks := r.hooks[request.ChatID]
		r.muACP.Unlock()
		if err := hooks.OnEvent(ctx, agent.ACPChatEvent{ChatID: request.ChatID, RootSessionID: root, SessionID: root, Generation: "generation"}); err != nil {
			return agent.AgentResult{}, err
		}
	}
	if request.BeforeTranscript != nil {
		if err := request.BeforeTranscript(ctx); err != nil {
			return agent.AgentResult{}, err
		}
	}
	publish := func(text string) (agent.AgentResult, error) {
		part := chatmodel.Part{ID: "answer-" + text, Role: "assistant", Kind: "text", Phase: "final_answer", Text: text}
		if request.Backend.IsACP() {
			r.muACP.Lock()
			hooks := r.hooks[request.ChatID]
			r.muACP.Unlock()
			if err := hooks.OnEvent(ctx, agent.ACPChatEvent{ChatID: request.ChatID, RootSessionID: root, SessionID: root, Generation: "generation", TurnID: request.TurnID, EntityID: part.ID, Event: agent.AgentEvent{Type: "delta", Part: &part}}); err != nil {
				return agent.AgentResult{}, err
			}
		}
		if err := emit(agent.AgentEvent{Type: "delta", Text: text, Part: &part}); err != nil {
			return agent.AgentResult{}, err
		}
		result := agent.AgentResult{SessionID: root, Text: text}
		if r.parentResult != nil {
			r.parentResult(request, &result)
		}
		return result, nil
	}
	if request.Prompt != "delegate and report" {
		r.continued <- request
		return publish("parent checked the results")
	}
	for index := range max(1, r.children) {
		body, _ := json.Marshal(map[string]any{"server": r.server, "project": r.project, "agent": "codex", "message": "child task", "request_id": fmt.Sprintf("wait-child-%d", index)})
		response := testCodeModeCapability(ctx, r.app, request.MCP, "federation.delegate", body)
		var output federationCodeModeResponse
		if err := json.Unmarshal(response.Body.Bytes(), &output); err != nil {
			return agent.AgentResult{}, err
		}
		if output.Result.IsError || len(output.Result.Content) == 0 {
			return agent.AgentResult{}, fmt.Errorf("delegate: %s", response.Body.String())
		}
		var task remoteAgentMCPTask
		if err := json.Unmarshal(output.Result.Structured.Result, &task); err != nil {
			return agent.AgentResult{}, err
		}
		r.tasks = append(r.tasks, task)
		if r.readResult {
			body, _ = json.Marshal(map[string]any{"server": r.server, "task_id": task.ID, "wait_seconds": 25})
			response = testCodeModeCapability(ctx, r.app, request.MCP, "federation.task", body)
			if err := json.Unmarshal(response.Body.Bytes(), &output); err != nil || output.Result.IsError {
				return agent.AgentResult{}, fmt.Errorf("task: %s", response.Body.String())
			}
		}
	}
	result, err := publish("child is still working")
	close(r.parentReturned)
	return result, err
}

type delegationWaitFixture struct {
	a        *App
	runner   *delegationWaitRunner
	chat     chatmodel.Session
	identity authIdentity
}

func newDelegationWaitFixture(t *testing.T, backend chatmodel.Backend, remote bool) delegationWaitFixture {
	t.Helper()
	runner := &delegationWaitRunner{parentReturned: make(chan struct{}), childStarted: make(chan agent.AgentRequest, 4), childRelease: make(chan struct{}), continued: make(chan agent.AgentRequest, 4), server: localAgentServer}
	var a *App
	var chat chatmodel.Session
	var identity authIdentity
	if remote {
		f := remoteFixtureForTest(t, runner)
		a, identity = f.a, f.identity
		chat, _ = a.store.getSession(f.origin)
		a.runner = runner
		runner.server, runner.project = f.peer, f.project
	} else {
		s := testStore(t)
		user := testUser(t, s, "wait-owner")
		project := testProject(t, s, user)
		testAgent(t, s)
		if backend != chatmodel.BackendCodex {
			if err := s.saveAgent(AgentInfo{Backend: backend, Enabled: true, Installed: true}); err != nil {
				t.Fatal(err)
			}
		}
		var err error
		chat, err = s.CreateChat(user.ID, project.ID, backend)
		if err != nil {
			t.Fatal(err)
		}
		a = NewApp(s, runner, "", "")
		t.Cleanup(func() { _ = a.Close() })
		_, identity, err = s.login(user.Username, "test-password-2026")
		if err != nil {
			t.Fatal(err)
		}
		runner.project = project.ID
	}
	runner.app, runner.parent = a, chat.ID
	return delegationWaitFixture{a: a, runner: runner, chat: chat, identity: identity}
}

func (f delegationWaitFixture) start(t *testing.T, ctx context.Context) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	ctx = context.WithValue(ctx, agentIdentityKey{}, f.identity)
	go func() {
		_, err := f.a.runTurn(ctx, f.chat.ID, "delegate and report", nil)
		done <- err
	}()
	deadline := time.After(10 * time.Second)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	answered := make(map[string]bool)
	for {
		select {
		case <-ticker.C:
			f.a.liveMu.Lock()
			turn := f.a.live[f.chat.ID]
			f.a.liveMu.Unlock()
			if turn.PendingApproval != nil && !answered[turn.PendingApproval.ID] {
				chat, _ := f.a.store.getSession(f.chat.ID)
				status, err := f.a.resolveChatApproval(chat, f.identity.User.ID, approvalInput{ID: turn.PendingApproval.ID, TurnID: turn.ID, Allow: true})
				if status != 200 || err != nil {
					t.Fatalf("delegation approval: %d %v", status, err)
				}
				answered[turn.PendingApproval.ID] = true
				if len(answered) == max(1, f.runner.children) {
					return done
				}
			}
		case err := <-done:
			t.Fatalf("parent exited before delegation approval: %v", err)
		case <-deadline:
			t.Fatal("no delegation approval")
		}
	}
}

func waitDelegationSignal[T any](t *testing.T, channel <-chan T) T {
	t.Helper()
	select {
	case value := <-channel:
		return value
	case <-time.After(10 * time.Second):
		t.Fatal("delegation did not progress")
		var zero T
		return zero
	}
}

func TestAgentDelegationWaitKeepsParentRunningAndContinues(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		backend chatmodel.Backend
		remote  bool
	}{
		{"codex local", chatmodel.BackendCodex, false},
		{"claude local", chatmodel.BackendClaude, false},
		{"acp local", chatmodel.BackendAntigravity, false},
		{"codex remote", chatmodel.BackendCodex, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newDelegationWaitFixture(t, test.backend, test.remote)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := f.start(t, ctx)
			waitDelegationSignal(t, f.runner.childStarted)
			waitDelegationSignal(t, f.runner.parentReturned)
			chat, _ := f.a.store.getSession(f.chat.ID)
			turn, ok := f.a.store.runtimeTurn(f.chat.ID)
			if !ok || chat.Status != chatmodel.StatusRunning || turn.Status != chatmodel.StatusRunning || !f.a.turnRunning(chat.ID) {
				t.Fatalf("parent finished while child was running: %+v %+v", chat, turn)
			}
			select {
			case err := <-done:
				t.Fatalf("parent did not wait: %v", err)
			default:
			}
			close(f.runner.childRelease)
			next := waitDelegationSignal(t, f.runner.continued)
			if next.TurnID != turn.ID || !strings.Contains(next.Prompt, "child completed") || next.NativeSessionID == "" || next.MCP == nil {
				t.Fatalf("parent lost same-turn result or identity: %+v", next)
			}
			if err := waitDelegationSignal(t, done); err != nil {
				t.Fatal(err)
			}
			finished, _ := f.a.store.runtimeTurn(f.chat.ID)
			if finished.ID != turn.ID || finished.Status != chatmodel.StatusCompleted {
				t.Fatalf("parent did not finish its original turn: %+v", finished)
			}
			if test.backend.IsACP() {
				chat, _ = f.a.store.Get(f.chat.ID)
				if len(chat.Turns) != 1 || !strings.Contains(chat.Turns[0].Reply, "child is still working") || !strings.Contains(chat.Turns[0].Reply, "parent checked the results") {
					t.Fatalf("ACP continuation lost canonical output: %+v", chat.Turns)
				}
			}
			select {
			case extra := <-f.runner.continued:
				t.Fatalf("parent continued twice: %+v", extra)
			default:
			}
		})
	}
}

func TestAgentDelegationWaitACPRefreshesReconciledConfiguration(t *testing.T) {
	t.Parallel()
	f := newDelegationWaitFixture(t, chatmodel.BackendAntigravity, false)
	if err := f.a.store.saveAgentConfigChoices(f.chat.ID, chatmodel.AgentConfigSettings{
		"gone": json.RawMessage(`"old"`), "speed": json.RawMessage(`false`),
	}); err != nil {
		t.Fatal(err)
	}
	f.runner.prepareParent = func(ctx context.Context, request agent.AgentRequest) error {
		if request.ReconcileConfig == nil {
			return errors.New("missing configuration reconciler")
		}
		if request.Prompt == "delegate and report" {
			return request.ReconcileConfig(ctx, []string{"gone"})
		}
		if _, stale := request.ConfigDefaults["gone"]; stale || string(request.ConfigDefaults["speed"]) != "false" {
			return fmt.Errorf("continuation reused stale defaults: %v", request.ConfigDefaults)
		}
		return request.ReconcileConfig(ctx, nil)
	}
	f.runner.parentResult = func(request agent.AgentRequest, result *agent.AgentResult) {
		if request.Prompt == "delegate and report" {
			result.Model, result.ReasoningEffort = "first-model", "high"
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.start(t, ctx)
	waitDelegationSignal(t, f.runner.parentReturned)
	close(f.runner.childRelease)
	waitDelegationSignal(t, f.runner.continued)
	if err := waitDelegationSignal(t, done); err != nil {
		t.Fatal(err)
	}
	chat, _ := f.a.store.getSession(f.chat.ID)
	turn, _ := f.a.store.runtimeTurn(f.chat.ID)
	if chat.Model != "" || chat.ReasoningEffort != "" || turn.Model != "" || turn.ReasoningEffort != "" {
		t.Fatalf("ACP continuation did not clear removed configuration categories: chat=%+v turn=%+v", chat, turn)
	}
	settings, err := f.a.store.agentConfigChoices(chat.ID)
	if err != nil || len(settings) != 1 || string(settings["speed"]) != "false" {
		t.Fatalf("reconciled choices were lost: %v, %v", settings, err)
	}
}

type delegationACPProductionRunner struct {
	*agent.Runner
	app       *App
	parent    string
	project   string
	continued chan agent.AgentRequest
}

func (r *delegationACPProductionRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	if request.ChatID != r.parent {
		return agent.AgentResult{SessionID: request.ChatID, Text: "child completed"}, nil
	}
	if request.Prompt != "first" {
		r.continued <- request
	}
	result, err := r.Runner.Run(ctx, request, emit)
	if err != nil || request.Prompt != "first" {
		return result, err
	}
	body, _ := json.Marshal(map[string]any{"server": localAgentServer, "project": r.project, "agent": "codex", "message": "child task", "request_id": "acp-production-child"})
	response := testCodeModeCapability(ctx, r.app, request.MCP, "federation.delegate", body)
	var output federationCodeModeResponse
	if err := json.Unmarshal(response.Body.Bytes(), &output); err != nil {
		return result, err
	}
	if output.Result.IsError {
		return result, fmt.Errorf("delegate: %s", response.Body.String())
	}
	return result, nil
}

func TestAgentDelegationWaitACPProductionRunnerContinuesBoundSession(t *testing.T) {
	s, a, user, project, source, _, fixture := localAgyApp(t, 1)
	testAgent(t, s)
	if source.NativeSessionPath == "" {
		t.Fatal("fixture must have bound native history")
	}
	if err := s.saveAgentConfigChoices(source.ID, chatmodel.AgentConfigSettings{"gone": json.RawMessage(`false`)}); err != nil {
		t.Fatal(err)
	}
	runner := &delegationACPProductionRunner{Runner: a.runner.(*agent.Runner), app: a, parent: source.ID, project: project.ID, continued: make(chan agent.AgentRequest, 1)}
	runner.ConfigureBinaries(map[chatmodel.Backend]string{chatmodel.BackendCodex: fixture.Binary})
	a.runner = runner
	request := localAgyRequest(t, a, user.Username)
	response := request("POST", "/api/chats/"+source.ID+"/messages", `{"message":"first"}`)
	if response.Code != 200 && response.Code != 202 {
		t.Fatalf("could not start bound native conversation: %d %s", response.Code, response.Body.String())
	}
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.After(15 * time.Second)
	for {
		select {
		case <-ticker.C:
			a.liveMu.Lock()
			turn, ok := a.live[source.ID]
			// 与客户端读取保持一致，跳过已决定但尚未异步清理的审批。
			turn = a.projectApprovalLocked(source.ID, user.ID, turn)
			a.liveMu.Unlock()
			if !ok {
				turn, ok = s.runtimeTurn(source.ID)
			}
			if !ok {
				continue
			}
			if turn.PendingApproval != nil {
				chat, _ := s.getSession(source.ID)
				status, err := a.resolveChatApproval(chat, user.ID, approvalInput{ID: turn.PendingApproval.ID, TurnID: turn.ID, Allow: true})
				if status != 200 || err != nil {
					t.Fatalf("delegation approval: %d %v", status, err)
				}
			}
			if turn.Status == chatmodel.StatusRunning {
				continue
			}
			if turn.Status != chatmodel.StatusCompleted {
				t.Fatalf("ACP continuation failed: %s %s", turn.Status, turn.Error)
			}
			next := waitDelegationSignal(t, runner.continued)
			if next.NativeSessionPath != "" || len(next.ConfigDefaults) != 0 || next.NativeSessionID != source.NativeSessionID {
				t.Fatalf("invalid ACP continuation request: %+v", next)
			}
			if prompts := agentfixture.Count(t, fixture.Directory, "session/prompt"); prompts != 2 {
				t.Fatalf("continuation did not reach the real ACP runner: prompts=%d", prompts)
			}
			return
		case <-deadline:
			t.Fatal("ACP continuation did not finish")
		}
	}
}

func TestAgentDelegationWaitStopsWithParent(t *testing.T) {
	t.Parallel()
	f := newDelegationWaitFixture(t, chatmodel.BackendCodex, false)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.start(t, ctx)
	waitDelegationSignal(t, f.runner.childStarted)
	waitDelegationSignal(t, f.runner.parentReturned)
	cancel()
	if err := waitDelegationSignal(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("waiting did not cancel: %v", err)
	}
	close(f.runner.childRelease)
	select {
	case next := <-f.runner.continued:
		t.Fatalf("stopped parent restarted: %+v", next)
	default:
	}
}

func TestAgentDelegationWaitDoesNotRepeatObservedResult(t *testing.T) {
	t.Parallel()
	f := newDelegationWaitFixture(t, chatmodel.BackendCodex, false)
	f.runner.readResult = true
	close(f.runner.childRelease)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.start(t, ctx)
	if err := waitDelegationSignal(t, done); err != nil {
		t.Fatal(err)
	}
	select {
	case next := <-f.runner.continued:
		t.Fatalf("already observed result was replayed: %+v", next)
	default:
	}
}

func TestAgentDelegationWaitIncludesFailedResult(t *testing.T) {
	t.Parallel()
	f := newDelegationWaitFixture(t, chatmodel.BackendCodex, false)
	f.runner.failure = errors.New("child execution failed")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.start(t, ctx)
	waitDelegationSignal(t, f.runner.parentReturned)
	close(f.runner.childRelease)
	next := waitDelegationSignal(t, f.runner.continued)
	if !strings.Contains(next.Prompt, `"status":"failed"`) || !strings.Contains(next.Prompt, "child execution failed") || strings.Contains(next.Prompt, `"text":"child completed"`) {
		t.Fatalf("failure was not returned accurately: %s", next.Prompt)
	}
	if err := waitDelegationSignal(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestAgentDelegationWaitTreatsApprovalAsPending(t *testing.T) {
	t.Parallel()
	f := newDelegationWaitFixture(t, chatmodel.BackendCodex, false)
	f.runner.childApproval = true
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.start(t, ctx)
	child := waitDelegationSignal(t, f.runner.childStarted)
	waitDelegationSignal(t, f.runner.parentReturned)
	deadline := time.After(10 * time.Second)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			f.a.liveMu.Lock()
			turn := f.a.live[child.ChatID]
			f.a.liveMu.Unlock()
			if turn.PendingApproval == nil {
				continue
			}
			select {
			case err := <-done:
				t.Fatalf("parent ended during child approval: %v", err)
			case next := <-f.runner.continued:
				t.Fatalf("approval treated as completion: %+v", next)
			default:
			}
			chat, _ := f.a.store.getSession(child.ChatID)
			status, err := f.a.resolveChatApproval(chat, f.identity.User.ID, approvalInput{ID: turn.PendingApproval.ID, TurnID: turn.ID, Allow: true})
			if status != 200 || err != nil {
				t.Fatalf("child approval: %d %v", status, err)
			}
			close(f.runner.childRelease)
			waitDelegationSignal(t, f.runner.continued)
			if err := waitDelegationSignal(t, done); err != nil {
				t.Fatal(err)
			}
			return
		case <-deadline:
			t.Fatal("child approval missing")
		}
	}
}
