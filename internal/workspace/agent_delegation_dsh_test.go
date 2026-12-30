package workspace

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// 保留生产等待夹具、授权、分发器与审批，仅替换原生 DSH 进程。
// Codex 子任务继续使用原有 delegationWaitRunner。
type delegationDSHWaitRunner struct {
	*delegationWaitRunner
	dsh    workspaceDSHRunner
	inputs chan agent.AgentRequest
}

func (r *delegationDSHWaitRunner) DSHPrepare(ctx context.Context, request agent.AgentRequest) (*chatmodel.AgentState, error) {
	state, err := r.dsh.DSHPrepare(ctx, request)
	if err != nil {
		return nil, err
	}
	r.dsh.dshMu.Lock()
	state.NativeSessionID = "parent-native"
	r.dsh.history.SessionID = state.NativeSessionID
	r.dsh.dshMu.Unlock()
	return state, nil
}

func (r *delegationDSHWaitRunner) DSHConfigure(ctx context.Context, request agent.AgentRequest) (*chatmodel.AgentState, error) {
	return r.DSHPrepare(ctx, request)
}

func (r *delegationDSHWaitRunner) DSHSnapshot(chat string) *chatmodel.AgentState {
	return r.dsh.DSHSnapshot(chat)
}

func (r *delegationDSHWaitRunner) DSHHistory(ctx context.Context, session string) (agent.DSHHistory, error) {
	return r.dsh.DSHHistory(ctx, session)
}

func (r *delegationDSHWaitRunner) DSHConfigCatalog(ctx context.Context, directory string, settings ...chatmodel.AgentConfigSettings) ([]chatmodel.AgentConfigOption, error) {
	return r.dsh.DSHConfigCatalog(ctx, directory, settings...)
}

func (r *delegationDSHWaitRunner) DSHPreflight(ctx context.Context, request agent.AgentRequest) error {
	if request.Backend != chatmodel.BackendDSH || request.WorkingDirectory == "" {
		return fmt.Errorf("missing DSH execution scope")
	}
	return ctx.Err()
}

func (r *delegationDSHWaitRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	if request.Backend != chatmodel.BackendDSH {
		return r.delegationWaitRunner.Run(ctx, request, emit)
	}
	if _, err := r.DSHPrepare(ctx, request); err != nil {
		return agent.AgentResult{}, err
	}
	if request.BeforeTranscript != nil {
		if err := request.BeforeTranscript(ctx); err != nil {
			return agent.AgentResult{}, err
		}
	}
	input := request.InputID
	if input == "" {
		input = request.TurnID // 首次原生输入使用应用根回合身份。
	}
	for _, event := range []agent.AgentEvent{
		{Type: "session", SessionID: "parent-native", WorkingDirectory: request.WorkingDirectory},
		{Type: "turn", TurnID: "dsh:" + input},
	} {
		if err := emit(event); err != nil {
			return agent.AgentResult{}, err
		}
	}
	r.inputs <- request
	return r.delegationWaitRunner.Run(ctx, request, emit)
}

func newDSHDelegationWaitFixture(t *testing.T) (delegationWaitFixture, *delegationDSHWaitRunner) {
	t.Helper()
	f := newDelegationWaitFixture(t, chatmodel.BackendDSH, false)
	r := &delegationDSHWaitRunner{delegationWaitRunner: f.runner, inputs: make(chan agent.AgentRequest, 3)}
	f.a.runner = r
	f.a.store.dshMu.Lock()
	f.a.store.dshHost = r
	f.a.store.dshMu.Unlock()
	f.a.configMu.Lock()
	f.a.settings.DSHMCPBridgeEnabled = true
	f.a.configMu.Unlock()
	return f, r
}

func TestAgentDelegationDSHParentContinuesWithDistinctInputs(t *testing.T) {
	t.Parallel()
	f, r := newDSHDelegationWaitFixture(t)
	f.runner.children = 2
	f.runner.childReleases = []chan struct{}{make(chan struct{}), make(chan struct{})}
	var rounds int
	f.runner.parentResult = func(request agent.AgentRequest, result *agent.AgentResult) {
		rounds++
		input := request.InputID
		if input == "" {
			input = request.TurnID
		}
		owner := "dsh:" + input
		result.TurnID, result.NativeTurnIDs = owner, []string{owner}
		result.Text = fmt.Sprintf("snapshot %d;", rounds)
		result.Parts = []chatmodel.Part{{ID: "answer:" + input, NativeTurnID: owner, Role: "assistant", Kind: "text", Text: result.Text}}
		result.PartsFinal = true
		result.SteeringEvents = []agent.AgentEvent{{Type: "steered", SteerID: input, TurnID: owner}}
		result.DSHHistoryState = &chatmodel.DSHHistoryState{SessionID: "parent-native", Cursor: int64(rounds * 100), ReplacedTurns: map[string]int64{owner: int64(rounds * 100)}}
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.start(t, ctx)
	first := waitDelegationSignal(t, r.inputs)
	waitDelegationSignal(t, f.runner.childStarted)
	waitDelegationSignal(t, f.runner.childStarted)
	waitDelegationSignal(t, f.runner.parentReturned)
	root, ok := f.a.store.runtimeTurn(f.chat.ID)
	if !ok || root.ID != first.TurnID || root.Status != chatmodel.StatusRunning {
		t.Fatalf("parent root was not retained: %+v", root)
	}
	var continued []agent.AgentRequest
	for _, release := range f.runner.childReleases {
		close(release)
		next := waitDelegationSignal(t, f.runner.continued)
		observed := waitDelegationSignal(t, r.inputs)
		if next.TurnID != root.ID || observed.TurnID != root.ID || next.InputID == "" || next.InputID == root.ID || next.InputID != observed.InputID {
			t.Fatalf("continuation changed the application turn or reused its input: %+v", next)
		}
		if next.NativeSessionID != "parent-native" || next.NativeSessionPath != "" || next.MCP == nil || !strings.Contains(next.Prompt, "child completed") || !strings.Contains(next.Prompt, "input="+next.InputID+"]") {
			t.Fatalf("continuation lost native session, grant or result receipt: %+v", next)
		}
		continued = append(continued, next)
	}
	if continued[0].InputID == continued[1].InputID {
		t.Fatal("distinct system continuations reused a native input identity")
	}
	if err := waitDelegationSignal(t, done); err != nil {
		t.Fatal(err)
	}

	f.a.liveMu.Lock()
	finished, ok := f.a.completed[f.chat.ID]
	f.a.liveMu.Unlock()
	wantOwners := []string{"dsh:" + first.TurnID, "dsh:" + continued[0].InputID, "dsh:" + continued[1].InputID}
	if !ok || finished.turn.ID != root.ID || finished.turn.Status != chatmodel.StatusCompleted || !slices.Equal(finished.turn.NativeTurnIDs, wantOwners) {
		t.Fatalf("completion lost parent/native ownership: %+v", finished.turn)
	}
	if finished.turn.Reply != "snapshot 1;snapshot 2;snapshot 3;" {
		t.Fatalf("complete DSH parts were replaced by live deltas: %q", finished.turn.Reply)
	}
	var answers []string
	for _, part := range finished.turn.Parts {
		if part.Role == "assistant" && part.Kind == "text" {
			answers = append(answers, part.Text)
		}
	}
	if !slices.Equal(answers, []string{"snapshot 1;", "snapshot 2;", "snapshot 3;"}) {
		t.Fatalf("terminal snapshots were duplicated or lost: %v", answers)
	}
	if finished.nativeHistory == nil || finished.nativeHistory.DSHState == nil || finished.nativeHistory.DSHState.SessionID != "parent-native" || finished.nativeHistory.DSHState.Cursor != 300 || finished.nativeHistory.DSHState.ReplacedTurns[wantOwners[2]] != 300 {
		t.Fatalf("completion retained stale DSH journal evidence: %+v", finished.nativeHistory)
	}
	prompts, err := nativePrompts(t.Context(), f.a.store.db, f.chat.ID)
	if err != nil || len(prompts) != 2 {
		t.Fatalf("continuations lost their durable receipts: %+v %v", prompts, err)
	}
	for _, next := range continued {
		at := slices.IndexFunc(prompts, func(p nativePrompt) bool { return p.input == next.InputID })
		if at < 0 || prompts[at].turn != root.ID || !continuationInputMatches([]chatmodel.Part{{Kind: "text", Text: next.Prompt}}, prompts[at]) {
			t.Fatalf("native input is not bound to the original turn/digest: %+v", next)
		}
	}
}

func TestAgentDelegationDSHParentMessagesAndReviews(t *testing.T) {
	t.Parallel()
	f, r := newDSHDelegationWaitFixture(t)
	f.runner.childApproval, f.runner.nativeReview, f.runner.parentReviewDecision = true, true, "allow"
	f.runner.continuationGate = make(chan struct{})
	if err := f.a.store.SaveDelegationPreferences(f.identity.User.ID, DelegationPreferences{ParentReview: true}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.start(t, ctx)
	child := waitDelegationSignal(t, f.runner.childStarted)
	first := waitDelegationSignal(t, r.inputs)
	review := waitDelegationSignal(t, f.runner.continued)
	if review.TurnID != first.TurnID || !strings.Contains(review.Prompt, `"review_approval_id":`) {
		t.Fatalf("DSH did not receive a same-turn approval notification: %s", review.Prompt)
	}
	m := federationCodeModeFixture{
		remoteFixture: remoteFixture{a: f.a, identity: f.identity, origin: f.chat.ID},
		config:        first.MCP, turn: first.TurnID, direct: true,
	}
	childM := federationCodeModeFixture{remoteFixture: remoteFixture{a: f.a}, config: child.MCP, direct: true}
	send := map[string]string{"server": localAgentServer, "task_id": f.runner.tasks[0].ID, "message": "Stay within the assigned scope"}
	if result := m.execute(t, "send", send, func(chatmodel.ApprovalRequest) bool { return false }); !result.Result.IsError {
		t.Fatal("DSH parent sent without user confirmation")
	}
	assertTaskMessageTexts(t, childM.execute(t, "inbox", map[string]string{}, nil).data(t))
	m.execute(t, "send", send, allowFederationCodeMode).data(t)
	assertTaskMessageTexts(t, childM.execute(t, "inbox", map[string]string{}, nil).data(t), send["message"])
	childM.execute(t, "send", map[string]string{"message": "Scope confirmed"}, nil).data(t)
	delete(send, "message")
	assertTaskMessageTexts(t, m.execute(t, "inbox", send, nil).data(t), "Scope confirmed")

	close(f.runner.childRelease)
	close(f.runner.continuationGate)
	finished := waitDelegationSignal(t, f.runner.continued)
	if finished.TurnID != first.TurnID || !strings.Contains(finished.Prompt, "child completed") || strings.Contains(finished.Prompt, `"review_approval_id":`) {
		t.Fatalf("DSH approval did not produce a separate same-turn terminal result: %s", finished.Prompt)
	}
	if err := waitDelegationSignal(t, done); err != nil {
		t.Fatal(err)
	}
	var reviewer chatmodel.Backend
	if err := f.a.store.db.QueryRow(`SELECT agent FROM turn_actions WHERE session_id=? AND source='agent' AND kind='approve'`, child.ChatID).Scan(&reviewer); err != nil || reviewer != chatmodel.BackendDSH {
		t.Fatalf("DSH approval was not audited with the actual reviewer backend: %s (%v)", reviewer, err)
	}
}

func TestAgentDelegationDSHMergeFullSnapshots(t *testing.T) {
	task := chatmodel.Part{ID: "dsh-subagent:child", Role: "assistant", Kind: "tool_use", Name: "worker", Text: "child summary", Native: &chatmodel.ToolNative{Kind: "task", Status: chatmodel.ToolCompleted, Task: &chatmodel.TaskProgress{ID: "child", Summary: "child summary"}}}
	combined := agent.AgentResult{
		TurnID: "root", SessionID: "native", PartsFinal: true, Text: "old root;other;",
		NativeTurnIDs: []string{"root", "other"},
		Parts: []chatmodel.Part{
			{ID: "root-answer", NativeTurnID: "root", Role: "assistant", Kind: "text", Text: "old root;"},
			{ID: "removed", NativeTurnID: "root", Role: "assistant", Kind: "reasoning", Text: "stale"},
			task,
			{ID: "other-answer", NativeTurnID: "other", Role: "assistant", Kind: "text", Text: "other;"},
		},
		SteeringEvents:  []agent.AgentEvent{{Type: "unsteered", SteerID: "input-one", TurnID: "root"}, {Type: "steered", TurnID: "other", Text: "old settlement"}},
		DSHHistoryState: &chatmodel.DSHHistoryState{SessionID: "native", Cursor: 10},
	}
	latest := &chatmodel.DSHHistoryState{SessionID: "native", Cursor: 30, ReplacedTurns: map[string]int64{"root": 20, "next": 30}}
	next := agent.AgentResult{
		TurnID: "next", SessionID: "native", PartsFinal: true, Text: "new root;next;",
		NativeTurnIDs: []string{"root", "next"},
		Parts: []chatmodel.Part{
			{ID: "root-answer", NativeTurnID: "root", Role: "assistant", Kind: "text", Text: "new root;"},
			{ID: "next-answer", NativeTurnID: "next", Role: "assistant", Kind: "text", Text: "next;"},
		},
		SteeringEvents:  []agent.AgentEvent{{Type: "steered", SteerID: "input-one", TurnID: "root"}, {Type: "steered", SteerID: "input-two", TurnID: "next"}, {Type: "steered", TurnID: "other", Text: "final settlement"}},
		DSHHistoryState: latest,
	}
	// 完整快照可以覆盖先前原生回合的输出，重放必须保持幂等。
	mergeDSHDelegationResult(&combined, next)
	mergeDSHDelegationResult(&combined, next)
	wantParts := append([]chatmodel.Part{task, {ID: "other-answer", NativeTurnID: "other", Role: "assistant", Kind: "text", Text: "other;"}}, next.Parts...)
	if !reflect.DeepEqual(combined.Parts, wantParts) {
		t.Fatalf("owner replacement lost a 5A card/other owner or duplicated output: %+v", combined.Parts)
	}
	if combined.TurnID != "root" || !combined.PartsFinal || combined.Text != "other;new root;next;" || !slices.Equal(combined.NativeTurnIDs, []string{"root", "other", "next"}) {
		t.Fatalf("DSH merge lost final snapshot/native identities: %+v", combined)
	}
	wantEvents := []agent.AgentEvent{next.SteeringEvents[0], next.SteeringEvents[2], next.SteeringEvents[1]}
	if !reflect.DeepEqual(combined.SteeringEvents, wantEvents) || combined.DSHHistoryState != latest {
		t.Fatalf("DSH merge lost final input settlements or latest history: %+v %+v", combined.SteeringEvents, combined.DSHHistoryState)
	}
}

func TestAgentDelegationDSHMergePartialResultKeepsDeltaContract(t *testing.T) {
	for _, final := range []bool{false, true} {
		t.Run(fmt.Sprintf("first-final-%t", final), func(t *testing.T) {
			combined := agent.AgentResult{Text: "first", PartsFinal: final, Parts: []chatmodel.Part{{ID: "first", NativeTurnID: "root", Role: "assistant", Kind: "text", Text: "first"}}}
			next := agent.AgentResult{Text: "next", PartsFinal: !final, Parts: []chatmodel.Part{{ID: "next", NativeTurnID: "next", Role: "assistant", Kind: "text", Text: "next"}}, NativeTurnIDs: []string{"next"}}
			mergeDSHDelegationResult(&combined, next)
			if combined.PartsFinal || combined.Text != "firstnext" || len(combined.Parts) != 2 {
				t.Fatalf("partial result was promoted to a complete snapshot: %+v", combined)
			}
		})
	}
}
