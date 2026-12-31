package workspace

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func pendingAcceptanceForTest(t *testing.T, f workHumanFixture) agentWorkPendingBatch {
	t.Helper()
	batch, err := f.m.a.pendingWorkAcceptance(t.Context(), delegationTestGrant(f.m.a, f.m.config), true)
	if err != nil {
		t.Fatal(err)
	}
	return batch
}

func TestWorkPendingAcceptanceIgnoresDuplicateClaimsAndSameIdentity(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, false)
	version := f.review(t).Review.Version
	first := pendingAcceptanceForTest(t, f)
	if !first.Remind || len(first.Items) != 1 || first.Items[0].SubmissionID != f.submission.ID || first.Items[0].Checks[0].Status != "missing" {
		t.Fatalf("missing pending work: %+v", first)
	}
	prompt, err := workAcceptanceContinuationPrompt(first)
	if err != nil || !strings.Contains(prompt, f.candidate.ID) || strings.Contains(prompt, "Private candidate claim") || strings.Contains(prompt, "Private passing check claim") || strings.Contains(prompt, "[Spool delegation results]") {
		t.Fatalf("reminder copied result or lost scope: %s (%v)", prompt, err)
	}
	if f.review(t).Review.Version != version {
		t.Fatal("reminder changed acceptance facts")
	}
	// 普通进度和重复 ready 不增加提醒预算；重新提交同身份也不增加。
	parentCandidateReport(t, f.m, f.candidate.Request.Execution, agentWorkReportContent{Status: "progress", Completed: "Ordinary commentary"})
	if repeated := pendingAcceptanceForTest(t, f); repeated.Remind {
		t.Fatal("ordinary report refreshed the reminder")
	}
	ready := readyCandidateReport(t, f.m, f.candidate)
	f.submission = submitCandidateForTest(t, f.m, f.candidate, ready, chatmodel.NewID())
	if repeated := pendingAcceptanceForTest(t, f); repeated.Remind || len(repeated.Items) != 1 {
		t.Fatalf("same identity resubmission manufactured progress: %+v", repeated)
	}
	input := f.candidate.Request
	input.RequestID = chatmodel.NewID()
	f.candidate = captureCandidateForTest(t, f.m, input)
	f.submission = submitCandidateForTest(t, f.m, f.candidate, ready, chatmodel.NewID())
	if repeated := pendingAcceptanceForTest(t, f); repeated.Remind {
		t.Fatal("recapturing identical content refreshed the reminder")
	}
	var count int
	if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_acceptance_handoffs WHERE origin_chat=?`, f.m.origin).Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate reminder records: %d (%v)", count, err)
	}
}

func TestWorkPendingAcceptanceStreamsAllItemsWithBoundedReminder(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, false)
	m := f.m
	for range 128 {
		var item agentWorkItem
		if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_item", map[string]any{
			"work_id": f.candidate.WorkID, "spec_revision": f.candidate.SpecRevision, "deliverable": "Review artifact", "required": true, "agent": "codex",
		}).data(t), &item); err != nil {
			t.Fatal(err)
		}
		remoteWorkCall(t, m.a, m.config, "bind_parent", item.agentWorkAssignmentRef).data(t)
		input := f.candidate.Request
		input.Execution.ItemID, input.RequestID = item.ItemID, chatmodel.NewID()
		candidate := captureCandidateForTest(t, m, input)
		submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	}
	first := pendingAcceptanceForTest(t, f)
	if !first.Remind || first.Count != 129 || len(first.Items) != 8 {
		t.Fatalf("pending count or reminder bound lost: %+v", first)
	}
	if again := pendingAcceptanceForTest(t, f); again.Remind || again.Count != first.Count {
		t.Fatalf("same set refreshed the reminder: %+v", again)
	}
	var count int
	if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_acceptance_handoff_candidates c
		JOIN agent_work_acceptance_handoffs h USING(user_id,origin_chat,origin_turn,fingerprint)
		WHERE h.origin_chat=? AND h.state='handed_back'`, m.origin).Scan(&count); err != nil || count != first.Count {
		t.Fatalf("handoff omitted candidates outside the reminder: %d (%v)", count, err)
	}
}

func TestWorkPendingAcceptanceKeepsRequirementChangesAndRejection(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, false)
	if !pendingAcceptanceForTest(t, f).Remind {
		t.Fatal("initial reminder missing")
	}
	remoteWorkCall(t, f.m.a, f.m.config, "save_spec", map[string]any{"work_id": f.candidate.WorkID, "revision": f.candidate.SpecRevision, "goal": "Revised goal", "scope": "Same project", "acceptance": "Recheck exact result"}).data(t)
	changed := pendingAcceptanceForTest(t, f)
	if !changed.Remind || len(changed.Items) != 1 || changed.Items[0].SpecRevision != f.candidate.SpecRevision+1 {
		t.Fatalf("requirements erased pending responsibility: %+v", changed)
	}
	if pendingAcceptanceForTest(t, f).Remind {
		t.Fatal("changed requirements prompted twice")
	}
	f = newWorkHumanFixture(t, false)
	current := f.review(t).Review
	humanWorkResult[agentWorkAcceptance](t, f, f.decision(current, "reject"))
	if state := f.review(t).AcceptanceState; state != "rework" {
		t.Fatalf("rejection lost responsibility: %s", state)
	}
	if pending := pendingAcceptanceForTest(t, f); len(pending.Items) != 0 {
		t.Fatalf("rejection prompted acceptance again: %+v", pending)
	}
	readyCandidateReport(t, f.m, f.candidate)
	if state := f.review(t).AcceptanceState; state != "rework" {
		t.Fatalf("duplicate ready erased rejection: %s", state)
	}
}

type workPendingRunner struct {
	*fakeRunner
	runs    int
	prompts []string
	action  func(agent.AgentRequest)
	native  *string
}

func (r *workPendingRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	if err := ctx.Err(); err != nil {
		return agent.AgentResult{}, err
	}
	r.runs++
	r.prompts = append(r.prompts, request.Prompt)
	if r.runs > 2 {
		return agent.AgentResult{}, context.Canceled
	}
	if r.runs == 2 && r.action != nil {
		r.action(request)
	}
	native := "native-parent"
	if r.native != nil {
		native = *r.native
	}
	return agent.AgentResult{SessionID: native, Text: "Parent finished"}, nil
}

func TestWorkPendingAcceptanceContinuationIsOnceThenHumanHandoff(t *testing.T) {
	t.Parallel()
	for _, reject := range []bool{false, true} {
		t.Run(map[bool]string{false: "hand_back", true: "explicit_rework"}[reject], func(t *testing.T) {
			f := newWorkHumanFixture(t, false)
			runner := &workPendingRunner{fakeRunner: &fakeRunner{}}
			if reject {
				runner.action = func(request agent.AgentRequest) {
					if request.TurnID != f.m.turn || request.MCP.Token != f.m.config.Token || request.NativeSessionID != "native-parent" {
						t.Fatal("reminder changed turn/grant/native session")
					}
					review := f.review(t).Review
					remoteWorkCall(t, f.m.a, request.MCP, "decide_candidate", agentWorkDecisionInput{SubmissionID: f.submission.ID, RequestID: chatmodel.NewID(), ReviewVersion: review.Version, Decision: "reject", Reason: "Rework required"}).data(t)
				}
			}
			f.m.a.runner = runner
			var events []agent.AgentEvent
			result, err := f.m.a.runAgentWithDelegations(t.Context(), agent.AgentRequest{ChatID: f.m.origin, TurnID: f.m.turn, Backend: chatmodel.BackendCodex, MCP: f.m.config, Prompt: "Original request"}, func(event agent.AgentEvent) error { events = append(events, event); return nil })
			if err != nil || runner.runs != 2 || len(runner.prompts) != 2 || !strings.Contains(runner.prompts[1], "[Spool pending acceptance]") || strings.Contains(runner.prompts[1], "[Spool delegation results]") {
				t.Fatalf("unbounded or missing continuation: %d %v %+v", runner.runs, err, runner.prompts)
			}
			review := f.review(t)
			if reject {
				if review.AcceptanceState != "rework" || review.HandedBack {
					t.Fatalf("rejection was treated as success/handoff: %+v", review)
				}
			} else {
				if review.AcceptanceState != "pending_acceptance" || !review.HandedBack || len(result.Activities) != 1 || result.Activities[0] != workAcceptanceHandbackText || len(events) != 2 || events[1].Part == nil || events[1].Part.Role != "system" {
					t.Fatalf("silent success or lost human handoff: %+v %+v %+v", review, result, events)
				}
			}
			var prompts, tasks int
			if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM turn_native_prompts WHERE session_id=?`, f.m.origin).Scan(&prompts); err != nil || prompts != 1 {
				t.Fatalf("duplicate continuation: %d (%v)", prompts, err)
			}
			if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_tasks`).Scan(&tasks); err != nil || tasks != 0 {
				t.Fatalf("handoff admitted new execution: %d (%v)", tasks, err)
			}
		})
	}
}

func TestWorkPendingAcceptanceContinuationRejectsNativeSessionReplacement(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, false)
	native := "native-parent"
	runner := &workPendingRunner{fakeRunner: &fakeRunner{}, native: &native, action: func(request agent.AgentRequest) {
		if request.NativeSessionID != native || request.TurnID != f.m.turn || request.MCP.Token != f.m.config.Token {
			t.Fatal("continuation changed native session, application turn or grant before admission")
		}
		native = "replacement-native"
	}}
	f.m.a.runner = runner
	result, err := f.m.a.runAgentWithDelegations(t.Context(), agent.AgentRequest{ChatID: f.m.origin, TurnID: f.m.turn, Backend: chatmodel.BackendCodex, MCP: f.m.config}, nil)
	if err == nil || !strings.Contains(err.Error(), "changed the native session") || result.SessionID != "native-parent" || runner.runs != 2 {
		t.Fatalf("native replacement was accepted or retried: result=%+v runs=%d (%v)", result, runner.runs, err)
	}
	if review := f.review(t); review.AcceptanceState != "pending_acceptance" {
		t.Fatalf("native replacement completed acceptance: %+v", review)
	}
	var decisions int
	if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_acceptances WHERE origin_chat=?`, f.m.origin).Scan(&decisions); err != nil || decisions != 0 {
		t.Fatalf("native replacement manufactured a decision: %d (%v)", decisions, err)
	}
}

func TestWorkPendingAcceptanceAcceptedCandidateDoesNotWakeParent(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, true)
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	humanWorkResult[agentWorkAcceptance](t, f, f.decision(f.review(t).Review, "accept"))
	if state := f.review(t).AcceptanceState; state != "accepted" {
		t.Fatalf("accepted candidate lost decision: %s", state)
	}
	runner := &workPendingRunner{fakeRunner: &fakeRunner{}}
	f.m.a.runner = runner
	_, err := f.m.a.runAgentWithDelegations(t.Context(), agent.AgentRequest{ChatID: f.m.origin, TurnID: f.m.turn, Backend: chatmodel.BackendCodex, MCP: f.m.config}, nil)
	if err != nil || runner.runs != 1 {
		t.Fatalf("accepted work woke parent: %d (%v)", runner.runs, err)
	}
}

func TestWorkPendingAcceptanceHistoryProjectsAfterRestartWithoutGrant(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, false)
	pendingAcceptanceForTest(t, f)
	pendingAcceptanceForTest(t, f)
	if err := f.m.a.store.FinishTurn(f.m.origin, f.m.turn, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(f.m.a.store.Root())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	page := chatmodel.Session{ID: f.m.origin, Backend: chatmodel.BackendCodex, Turns: []chatmodel.Turn{
		{ID: "unrelated", Parts: []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "Earlier answer"}}},
		{ID: f.m.turn, Parts: []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "Original answer"}}},
	}}
	projected, err := store.projectNativePrompts(t.Context(), page)
	if err != nil || len(projected.Turns[0].Parts) != 1 || len(projected.Turns[1].Parts) != 2 || projected.Turns[1].Parts[1].Kind != "work_acceptance" || projected.Turns[1].Reply != "Original answer" {
		t.Fatalf("restart lost or misattributed host handoff: %+v (%v)", projected, err)
	}
	second, err := store.projectNativePrompts(t.Context(), projected)
	if err != nil || len(second.Turns[1].Parts) != 2 {
		t.Fatalf("refresh duplicated handoff: %+v (%v)", second, err)
	}
}

func TestWorkPendingAcceptanceHistoryUsesExactNativeAndContinuationIdentity(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, false)
	request := agent.AgentRequest{ChatID: f.m.origin, TurnID: f.m.turn, Prompt: "Bounded pending acceptance reminder"}
	inputID, err := f.m.a.prepareDelegationContinuation(t.Context(), &request)
	if err != nil {
		t.Fatal(err)
	}
	pendingAcceptanceForTest(t, f)
	pendingAcceptanceForTest(t, f)
	if err := f.m.a.store.FinishTurn(f.m.origin, f.m.turn, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	// 提供方回合身份与应用身份不同；历史投影只使用已保存的精确绑定。
	if _, err := f.m.a.store.db.Exec(`UPDATE turn_actors SET native_session_id='native-parent',native_turn_id='native-original' WHERE session_id=? AND turn_id=?`, f.m.origin, f.m.turn); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, native string
		parts        []chatmodel.Part
		want         bool
	}{
		{"native", "native-parent", []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "Original answer"}}, true},
		{"other_session", "other-parent", []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "Original answer"}}, false},
		{"verified_continuation", "native-parent", []chatmodel.Part{{Role: "user", Kind: "text", InputID: inputID, Text: request.Prompt}, {Role: "assistant", Kind: "text", Text: "Continuation answer"}}, true},
		{"forged_continuation", "native-parent", []chatmodel.Part{{Role: "user", Kind: "text", InputID: inputID, Text: "Not the stored input"}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			nativeTurn := "unrelated-native"
			if test.name == "native" || test.name == "other_session" {
				nativeTurn = "native-original"
			}
			page := chatmodel.Session{ID: f.m.origin, Backend: chatmodel.BackendCodex, NativeSessionID: test.native, Turns: []chatmodel.Turn{{ID: historyTurnID(f.m.origin, nativeTurn), NativeTurnID: nativeTurn, Parts: test.parts}}}
			projected, err := f.m.a.store.projectNativePrompts(t.Context(), page)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, part := range projected.Turns[0].Parts {
				if part.Role == "system" && part.Kind == "work_acceptance" {
					count++
				}
			}
			if (count == 1) != test.want {
				t.Fatalf("native handoff attribution: count=%d want=%v", count, test.want)
			}
		})
	}
	page := chatmodel.Session{ID: f.m.origin, Backend: chatmodel.BackendCodex, NativeSessionID: "native-parent", Turns: []chatmodel.Turn{
		{ID: historyTurnID(f.m.origin, "native-original"), NativeTurnID: "native-original", Parts: []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "First answer"}}},
		{ID: historyTurnID(f.m.origin, "native-continuation"), NativeTurnID: "native-continuation", Parts: []chatmodel.Part{{Role: "user", Kind: "text", Text: request.Prompt}, {Role: "assistant", Kind: "text", Text: "Last answer"}}},
	}}
	projected, err := f.m.a.store.projectNativePrompts(t.Context(), page)
	if err != nil || len(projected.Turns[0].Parts) != 1 || len(projected.Turns[1].Parts) != 3 || projected.Turns[1].Parts[2].Kind != "work_acceptance" {
		t.Fatalf("handoff was duplicated or attached before the final continuation: %+v (%v)", projected, err)
	}
}

func TestWorkPendingAcceptanceMissingNativeSessionHandsBackWithoutNewRun(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, false)
	native := ""
	runner := &workPendingRunner{fakeRunner: &fakeRunner{}, native: &native}
	f.m.a.runner = runner
	result, err := f.m.a.runAgentWithDelegations(t.Context(), agent.AgentRequest{ChatID: f.m.origin, TurnID: f.m.turn, Backend: chatmodel.BackendCodex, MCP: f.m.config}, nil)
	if err != nil || runner.runs != 1 || len(result.Activities) != 1 || !f.review(t).HandedBack {
		t.Fatalf("missing native session silently started a replacement: %d %+v (%v)", runner.runs, result, err)
	}
	var count int
	if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM turn_native_prompts WHERE session_id=?`, f.m.origin).Scan(&count); err != nil || count != 0 {
		t.Fatalf("missing native session created a continuation: %d (%v)", count, err)
	}
}

func TestWorkPendingAcceptanceCandidateChangesHaveBoundedReminderBudget(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, false)
	for n := 0; n < 9; n++ {
		if n > 0 {
			writeSessionFile(t, f.directory, "artifact.txt", strings.Repeat("Changed artifact ", n))
			input := f.candidate.Request
			input.RequestID = chatmodel.NewID()
			f.candidate = captureCandidateForTest(t, f.m, input)
			f.submission = submitCandidateForTest(t, f.m, f.candidate, readyCandidateReport(t, f.m, f.candidate), chatmodel.NewID())
		}
		batch := pendingAcceptanceForTest(t, f)
		if len(batch.Items) != 1 || batch.Remind != (n < 8) {
			t.Fatalf("candidate reminder escaped budget at %d: %+v", n, batch)
		}
	}
	if !f.review(t).HandedBack {
		t.Fatal("budget exhaustion lost current candidate handoff")
	}
}

func TestWorkPendingAcceptanceDoesNotRestoreExpiredGrant(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, false)
	pendingAcceptanceForTest(t, f)
	pendingAcceptanceForTest(t, f)
	if err := f.m.a.store.FinishTurn(f.m.origin, f.m.turn, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	if _, err := f.m.a.pendingWorkAcceptance(t.Context(), delegationTestGrant(f.m.a, f.m.config), true); err == nil {
		t.Fatal("ended turn reused reminder as execution authority")
	}
	if review := f.review(t); !review.HandedBack || review.AcceptanceState != "pending_acceptance" {
		t.Fatalf("ended turn lost persistent handoff: %+v", review)
	}
	// 真实 HTTP 历史可读，但不暴露旧 token 或复制产物/原生正文。
	body, _ := json.Marshal(f.review(t))
	if strings.Contains(string(body), f.m.config.Token) || strings.Contains(string(body), "Private passing check claim") {
		t.Fatal("handoff copied token or private result")
	}
}
