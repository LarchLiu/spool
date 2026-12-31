package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func submitCandidateForTest(t *testing.T, m federationCodeModeFixture, candidate agentWorkCandidate, report agentWorkReport, request string) agentWorkSubmission {
	t.Helper()
	var submission agentWorkSubmission
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "submit_candidate", agentWorkSubmissionInput{candidate.ID, request, report.ID}).data(t), &submission); err != nil {
		t.Fatal(err)
	}
	return submission
}

func reviewCandidateForTest(t *testing.T, m federationCodeModeFixture, id string) agentWorkReview {
	t.Helper()
	var review agentWorkReview
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "review_candidate", map[string]any{"submission_id": id}).data(t), &review); err != nil {
		t.Fatal(err)
	}
	if review.SubmissionID != id || len(review.Version) != 64 || review.Verification != "unverified" || review.OrdinaryEligible ||
		!slices.Contains(review.Reasons, "required_check_contract_unavailable") || !slices.Contains(review.Reasons, "same_candidate_checks_unverified") {
		t.Fatalf("review invented acceptance or lost exact scope: %+v", review)
	}
	return review
}

func rejectCandidateForTest(t *testing.T, m federationCodeModeFixture, review agentWorkReview) agentWorkAcceptance {
	t.Helper()
	var decision agentWorkAcceptance
	in := agentWorkDecisionInput{SubmissionID: review.SubmissionID, RequestID: chatmodel.NewID(), ReviewVersion: review.Version, Decision: "reject", Reason: "Recheck the exact candidate"}
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "decide_candidate", in).data(t), &decision); err != nil {
		t.Fatal(err)
	}
	if decision.Request != in || decision.Source != "parent_agent" || decision.DecidedBy != m.identity.User.ID || decision.DecidedTurn != m.turn || decision.DecidedAgent != chatmodel.BackendCodex {
		t.Fatalf("decision lost its real actor or exact reviewed facts: %+v", decision)
	}
	return decision
}

func readyCandidateReport(t *testing.T, m federationCodeModeFixture, candidate agentWorkCandidate) agentWorkReport {
	t.Helper()
	return parentCandidateReport(t, m, candidate.Request.Execution, agentWorkReportContent{Status: "ready", Completed: "Artifact ready", Candidate: "Private candidate claim", Checks: "Private passing check claim", Evidence: "Private evidence claim"})
}

func TestWorkAcceptanceMCPKeepsUnverifiedAndReworkResponsibility(t *testing.T) {
	t.Parallel()
	m, candidate, readInput := workCheckFixture(t)
	report := readyCandidateReport(t, m, candidate)
	evidence := recordEvidenceForTest(t, m, agentWorkEvidenceInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), ReportID: report.ID, CheckName: "smoke"})
	var read agentWorkCheckRead
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "read_check", readInput).data(t), &read); err != nil {
		t.Fatal(err)
	}
	input, _ := json.Marshal(agentWorkSubmissionInput{candidate.ID, chatmodel.NewID(), report.ID})
	response := workCheckRPC(t, m, fmt.Sprintf(`const submission = await api.call("work.submit_candidate", %s); const review = await api.call("work.review_candidate", {submission_id: submission.submission_id}); const decision = await api.call("work.decide_candidate", {submission_id: submission.submission_id, request_id: %q, review_version: review.review_version, decision: "reject", reason: "Recheck candidate"}); return {submission, review, decision, page: await api.call("work.acceptances", {submission_id: submission.submission_id})};`, input, chatmodel.NewID()))
	var returned struct {
		Submission agentWorkSubmission
		Review     agentWorkReview
		Decision   agentWorkAcceptance
		Page       struct {
			Items []struct {
				agentWorkAcceptance
				Current bool
			}
		}
	}
	if err := json.Unmarshal(response.data(t), &returned); err != nil {
		t.Fatal(err)
	}
	submission, review, decision := returned.Submission, returned.Review, returned.Decision
	if submission.Execution != candidate.Request.Execution || submission.ItemID != candidate.ItemID || len(submission.EvidenceIDs) != 1 || submission.EvidenceIDs[0] != evidence.ID || len(submission.CheckReadIDs) != 1 || submission.CheckReadIDs[0] != read.ID ||
		!review.Current || !review.ReportCurrent || review.OrdinaryEligible || review.ExecutionStatus != "parent_execution_available" || review.EvidenceCount != 1 || review.CheckReadCount != 1 || len(returned.Page.Items) != 1 || !returned.Page.Items[0].Current || returned.Page.Items[0].ID != decision.ID {
		t.Fatalf("MCP submission/review/decision contract: %+v", returned)
	}
	if retry := submitCandidateForTest(t, m, candidate, report, submission.Request.RequestID); retry.ID != submission.ID || retry.CreatedAt != submission.CreatedAt {
		t.Fatal("submission retry replaced the original fact")
	}
	var retry agentWorkAcceptance
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "decide_candidate", decision.Request).data(t), &retry); err != nil || retry.ID != decision.ID || retry.CreatedAt != decision.CreatedAt {
		t.Fatalf("decision retry: %+v (%v)", retry, err)
	}
	accept := decision.Request
	accept.RequestID, accept.Decision = chatmodel.NewID(), "accept"
	if !remoteWorkCall(t, m.a, m.config, "decide_candidate", accept).Result.IsError {
		t.Fatal("successful native read or a passing claim accepted unverified checks")
	}
	duplicate := decision.Request
	duplicate.RequestID = chatmodel.NewID()
	if !remoteWorkCall(t, m.a, m.config, "decide_candidate", duplicate).Result.IsError {
		t.Fatal("duplicate review manufactured decision progress")
	}
	var count int
	if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_acceptances`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("failed acceptance left a partial decision: %d (%v)", count, err)
	}
	turn, ok := m.a.store.runtimeTurn(m.origin)
	if !ok || turn.Status != chatmodel.StatusRunning {
		t.Fatal("reject closed or stopped the parent turn")
	}
	var item agentWorkItem
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "read_item", candidate.agentWorkAssignmentRef).data(t), &item); err != nil || !item.Required {
		t.Fatalf("rejection erased the required work item: %+v (%v)", item, err)
	}
	var stored string
	if err := m.a.store.db.QueryRow(`SELECT body FROM agent_work_acceptances WHERE acceptance_id=?`, decision.ID).Scan(&stored); err != nil || strings.Contains(stored, "Private native output") || strings.Contains(stored, "Private passing check claim") || strings.Contains(stored, "Private evidence claim") {
		t.Fatalf("decision copied private report/native output: %s (%v)", stored, err)
	}
}

func TestWorkAcceptanceReviewCASAndExplicitSubmission(t *testing.T) {
	t.Parallel()
	m, candidate, _ := workCheckFixture(t)
	report := readyCandidateReport(t, m, candidate)
	submission := submitCandidateForTest(t, m, candidate, report, chatmodel.NewID())
	first := reviewCandidateForTest(t, m, submission.ID)
	if repeat := reviewCandidateForTest(t, m, submission.ID); repeat.Version != first.Version {
		t.Fatal("unchanged facts changed review version")
	}
	failed := parentCandidateReport(t, m, candidate.Request.Execution, agentWorkReportContent{Status: "failed", Reason: "Check failed"})
	review := reviewCandidateForTest(t, m, submission.ID)
	if review.Version == first.Version || review.ReportCurrent || review.UnresolvedReports != 1 || !slices.Contains(review.UnresolvedReportIDs, failed.ID) {
		t.Fatalf("ready hid a later failure: %+v", review)
	}
	stale := agentWorkDecisionInput{submission.ID, chatmodel.NewID(), first.Version, "reject", "Recheck"}
	if !remoteWorkCall(t, m.a, m.config, "decide_candidate", stale).Result.IsError {
		t.Fatal("stale review wrote a decision")
	}
	newReady := readyCandidateReport(t, m, candidate)
	review = reviewCandidateForTest(t, m, submission.ID)
	if review.UnresolvedReports != 1 {
		t.Fatal("new ready erased an unresolved failed report")
	}
	// 另一身份采集不提交，也不让旧审阅版本变化。
	captured := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: candidate.Request.Execution, RequestID: chatmodel.NewID(), Kind: "files", Paths: []string{"artifact.txt"}})
	if current := reviewCandidateForTest(t, m, submission.ID); !current.Current || current.Version != review.Version {
		t.Fatal("identity capture implicitly selected another active candidate")
	}
	decision := rejectCandidateForTest(t, m, review)
	newSubmission := submitCandidateForTest(t, m, captured, newReady, chatmodel.NewID())
	if current := reviewCandidateForTest(t, m, newSubmission.ID); !current.Current || current.UnresolvedReports != 1 {
		t.Fatal("new submission inherited acceptance or hid item failure")
	}
	old := reviewCandidateForTest(t, m, submission.ID)
	if old.Current || !slices.Contains(old.Reasons, "submission_superseded") {
		t.Fatal("old submission remained current")
	}
	var history struct {
		Items []struct {
			agentWorkAcceptance
			Current bool
		}
	}
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "acceptances", map[string]any{"submission_id": submission.ID}).data(t), &history); err != nil || len(history.Items) != 1 || history.Items[0].Current || history.Items[0].ID != decision.ID {
		t.Fatalf("expired decision lost immutable history: %+v (%v)", history, err)
	}
	// 旧请求重试只恢复历史，不重新激活原提交。
	submitCandidateForTest(t, m, candidate, report, submission.Request.RequestID)
	if reviewCandidateForTest(t, m, submission.ID).Current {
		t.Fatal("retry reactivated a superseded submission")
	}
	remoteWorkCall(t, m.a, m.config, "save_spec", map[string]any{"work_id": candidate.WorkID, "revision": candidate.SpecRevision, "goal": "Changed goal", "scope": "Artifacts", "acceptance": "Different checks"}).data(t)
	changed := reviewCandidateForTest(t, m, newSubmission.ID)
	if changed.Current || !slices.Contains(changed.Reasons, "requirements_changed") {
		t.Fatal("requirement revision did not expire qualification")
	}
	stale.SubmissionID, stale.ReviewVersion = newSubmission.ID, changed.Version
	if !remoteWorkCall(t, m.a, m.config, "decide_candidate", stale).Result.IsError {
		t.Fatal("old requirement revision wrote a new decision")
	}
}

func TestWorkAcceptanceRejectsForgedAuthorityAndWrongScope(t *testing.T) {
	t.Parallel()
	m, candidate, _ := workCheckFixture(t)
	progress := parentCandidateReport(t, m, candidate.Request.Execution, agentWorkReportContent{Status: "progress", Completed: "Working"})
	if !remoteWorkCall(t, m.a, m.config, "submit_candidate", agentWorkSubmissionInput{candidate.ID, chatmodel.NewID(), progress.ID}).Result.IsError {
		t.Fatal("progress was submitted as ready")
	}
	report := readyCandidateReport(t, m, candidate)
	submission := submitCandidateForTest(t, m, candidate, report, chatmodel.NewID())
	review := reviewCandidateForTest(t, m, submission.ID)
	for _, field := range []string{"source", "verification", "decided_by", "current", "evidence_ids", "human_confirmed"} {
		args := map[string]any{"submission_id": submission.ID, "request_id": chatmodel.NewID(), "review_version": review.Version, "decision": "reject", "reason": "Recheck", field: "human_confirmed"}
		if !remoteWorkCall(t, m.a, m.config, "decide_candidate", args).Result.IsError {
			t.Fatalf("forged decision authority: %s", field)
		}
	}
	decision := rejectCandidateForTest(t, m, review)
	in := decision.Request
	in.Reason = "Different reason"
	if !remoteWorkCall(t, m.a, m.config, "decide_candidate", in).Result.IsError {
		t.Fatal("request ID reused for different decision inputs")
	}
	in = decision.Request
	in.RequestID, in.Decision = chatmodel.NewID(), "human_exception"
	if !remoteWorkCall(t, m.a, m.config, "decide_candidate", in).Result.IsError {
		t.Fatal("Agent accepted risk as a human")
	}
	otherChat, err := m.a.store.CreateChat(m.identity.User.ID, m.project, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	other := newFederationCodeModeFixture(t, remoteFixture{a: m.a, identity: m.identity, project: m.project, origin: otherChat.ID})
	if !remoteWorkCall(t, m.a, other.config, "review_candidate", map[string]any{"submission_id": submission.ID}).Result.IsError || !remoteWorkCall(t, m.a, other.config, "decide_candidate", decision.Request).Result.IsError {
		t.Fatal("another parent acquired acceptance scope")
	}
	if _, err := m.a.store.db.Exec(`UPDATE projects SET archived=1 WHERE id=?`, m.project); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"review_candidate", "acceptances"} {
		if !remoteWorkCall(t, m.a, m.config, op, map[string]any{"submission_id": submission.ID}).Result.IsError {
			t.Fatalf("archived project exposed %s", op)
		}
	}
	if !remoteWorkCall(t, m.a, m.config, "decide_candidate", decision.Request).Result.IsError {
		t.Fatal("idempotency bypassed current target permission")
	}
}

func TestWorkAcceptanceWorkerReadyAndUnresolvedParentFailure(t *testing.T) {
	t.Parallel()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	m := newLocalDelegationCapabilityFixture(t, runner)
	var spec agentWorkSpec
	json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_spec", map[string]any{"goal": "Review", "scope": "Artifacts", "acceptance": "Check result", "input_excerpt": "Review the remote project"}).data(t), &spec)
	var item agentWorkItem
	json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_item", map[string]any{"work_id": spec.WorkID, "spec_revision": spec.Revision, "deliverable": "Artifact", "required": true, "agent": "codex"}).data(t), &item)
	var parentRef agentWorkExecutionRef
	json.Unmarshal(remoteWorkCall(t, m.a, m.config, "bind_parent", item.agentWorkAssignmentRef).data(t), &parentRef)
	parentRef.Conversation = ""
	failed := parentCandidateReport(t, m, parentRef, agentWorkReportContent{Status: "failed", Reason: "Unresolved parent check"})
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{"server": "local", "project": m.project, "agent": "codex", "message": "Review artifact", "request_id": chatmodel.NewID(), "work": item.agentWorkAssignmentRef}, allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	var request agent.AgentRequest
	select {
	case request = <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("Worker did not start")
	}
	writeSessionFile(t, request.WorkingDirectory, "artifact.txt", "Worker artifact")
	candidate := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: agentWorkExecutionRef{Server: "local", TaskID: task.ID, TurnID: task.TurnID}, RequestID: chatmodel.NewID(), Kind: "files", Paths: []string{"artifact.txt"}})
	report := readyCandidateReport(t, m, candidate)
	submission := submitCandidateForTest(t, m, candidate, report, chatmodel.NewID())
	running := reviewCandidateForTest(t, m, submission.ID)
	if running.ExecutionStatus != "running" || !slices.Contains(running.Reasons, "execution_not_verified_completed") || !slices.Contains(running.UnresolvedReportIDs, failed.ID) {
		t.Fatalf("running ready hid execution/item failure: %+v", running)
	}
	if !remoteWorkCall(t, m.a, request.MCP, "review_candidate", map[string]any{"submission_id": submission.ID}).Result.IsError {
		t.Fatal("Worker gained parent acceptance authority")
	}
	runner.advance <- struct{}{}
	var completed remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "task", map[string]any{"server": "local", "task_id": task.ID, "wait_seconds": 3}, nil).data(t), &completed); err != nil || completed.Status != "completed" {
		t.Fatalf("Worker completion: %+v (%v)", completed, err)
	}
	terminal := reviewCandidateForTest(t, m, submission.ID)
	if terminal.ExecutionStatus != "completed" || terminal.Version == running.Version || terminal.UnresolvedReports != 1 || terminal.OrdinaryEligible {
		t.Fatalf("completed execution auto-accepted or hid old failure: %+v", terminal)
	}
	var original remoteAgentTask
	var body string
	if err := m.a.store.db.QueryRow(`SELECT body FROM federation_agent_tasks WHERE id=?`, task.ID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(body), &original); err != nil {
		t.Fatal(err)
	}
	// 生产能力分发器的终态边界矩阵，不将其当作真实连接器验收。
	for _, status := range []string{"failed", "stopped", "interrupted", ""} {
		changed := original
		changed.Status = status
		if err := m.a.updateLocalTask(t.Context(), m.a.store.db, changed); err != nil {
			t.Fatal(err)
		}
		observed := reviewCandidateForTest(t, m, submission.ID)
		expected := status
		if expected == "" {
			expected = "unknown"
		}
		if observed.ExecutionStatus != expected || observed.Version == terminal.Version || !slices.Contains(observed.Reasons, "execution_not_verified_completed") {
			t.Fatalf("ready hid terminal change %q: %+v", status, observed)
		}
		stale := agentWorkDecisionInput{submission.ID, chatmodel.NewID(), terminal.Version, "reject", "Recheck"}
		if !remoteWorkCall(t, m.a, m.config, "decide_candidate", stale).Result.IsError {
			t.Fatal("terminal change retained stale decision authority")
		}
	}
	changed := original
	changed.TurnID = chatmodel.NewID()
	if err := m.a.updateLocalTask(t.Context(), m.a.store.db, changed); err != nil {
		t.Fatal(err)
	}
	if observed := reviewCandidateForTest(t, m, submission.ID); observed.ExecutionStatus != "unknown" {
		t.Fatal("another application turn supplied completion")
	}
	if err := m.a.updateLocalTask(t.Context(), m.a.store.db, original); err != nil {
		t.Fatal(err)
	}
	if _, err := m.a.store.db.Exec(`UPDATE agent_delegation_executions SET stop_state='requested',query_issue='unreachable' WHERE task_id=?`, task.ID); err != nil {
		t.Fatal(err)
	}
	uncertain := reviewCandidateForTest(t, m, submission.ID)
	if uncertain.ExecutionStatus != "unknown" || !slices.Contains(uncertain.Reasons, "stop_obligation_unconfirmed") || !slices.Contains(uncertain.Reasons, "work_execution_query_uncertain") {
		t.Fatalf("query/stop uncertainty became completion: %+v", uncertain)
	}
}

func TestWorkAcceptanceNativeFailureAndDecisionPaging(t *testing.T) {
	t.Parallel()
	m, candidate, _ := workCheckFixture(t)
	report := readyCandidateReport(t, m, candidate)
	submission := submitCandidateForTest(t, m, candidate, report, chatmodel.NewID())
	first := reviewCandidateForTest(t, m, submission.ID)
	decision := rejectCandidateForTest(t, m, first)
	for i := range 2 {
		recordEvidenceForTest(t, m, agentWorkEvidenceInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), ReportID: report.ID, CheckName: fmt.Sprintf("review-%d", i)})
		rejectCandidateForTest(t, m, reviewCandidateForTest(t, m, submission.ID))
	}
	var page struct {
		Items []struct {
			agentWorkAcceptance
			Current bool
		}
		Next int64
	}
	args := map[string]any{"submission_id": submission.ID}
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "acceptances", args).data(t), &page); err != nil || len(page.Items) != 2 || page.Next == 0 || page.Items[0].ID != decision.ID || page.Items[0].Current {
		t.Fatalf("decision paging: %+v (%v)", page, err)
	}
	args["after"] = page.Next
	page.Items, page.Next = nil, 0
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "acceptances", args).data(t), &page); err != nil || len(page.Items) != 1 || !page.Items[0].Current || page.Next != 0 {
		t.Fatalf("decision cursor: %+v (%v)", page, err)
	}
	code := 7
	setWorkCheckParts(t, m, []chatmodel.Part{{ID: "failed-check", Kind: "tool_result", Role: "tool", Text: "Private failure output", Native: &chatmodel.ToolNative{Status: "failed", ExitCode: &code}}})
	var tools struct{ Items []workCheckTool }
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "check_tools", map[string]any{"candidate_id": candidate.ID}).data(t), &tools); err != nil || len(tools.Items) != 1 {
		t.Fatalf("native failure tools: %+v (%v)", tools, err)
	}
	remoteWorkCall(t, m.a, m.config, "read_check", agentWorkCheckInput{candidate.ID, chatmodel.NewID(), tools.Items[0].Ref, tools.Items[0].Version}).data(t)
	failed := reviewCandidateForTest(t, m, submission.ID)
	if !slices.Contains(failed.Reasons, "failed_native_observation") || failed.CheckReadCount != 1 {
		t.Fatalf("new native failure hidden by frozen submission refs: %+v", failed)
	}
}

func TestWorkAcceptanceImmutableIdentityAndNoWorkDoNotBypassChecks(t *testing.T) {
	t.Parallel()
	m, _, ref, directory := workCandidateFixture(t)
	writeSessionFile(t, directory, "artifact.txt", "Artifact")
	sessionFileGit(t, directory, "init", "-b", "acceptance-fixture")
	sessionFileGit(t, directory, "add", "artifact.txt")
	sessionFileGit(t, directory, "commit", "-m", "acceptance fixture")
	candidate := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "git_commit", Commit: sessionFileGit(t, directory, "rev-parse", "HEAD")})
	report := parentCandidateReport(t, m, ref, agentWorkReportContent{Status: "no_work", Reason: "Already covered", Evidence: "Private no-work evidence"})
	submission := submitCandidateForTest(t, m, candidate, report, chatmodel.NewID())
	review := reviewCandidateForTest(t, m, submission.ID)
	if !candidate.Immutable || !candidate.IdentityVerified || review.ReportStatus != "no_work" || slices.Contains(review.Reasons, "candidate_write_coordination_unverified") {
		t.Fatalf("immutable/no_work scope: %+v", review)
	}
	in := agentWorkDecisionInput{submission.ID, chatmodel.NewID(), review.Version, "accept", "No work needed"}
	if !remoteWorkCall(t, m.a, m.config, "decide_candidate", in).Result.IsError {
		t.Fatal("immutable identity or no_work bypassed required checks")
	}
	// 同说明另一工作项的报告也不是这条候选的精确执行报告。
	var otherItem agentWorkItem
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_item", map[string]any{"work_id": candidate.WorkID, "spec_revision": candidate.SpecRevision, "deliverable": "Another item", "required": true, "agent": "codex"}).data(t), &otherItem); err != nil {
		t.Fatal(err)
	}
	remoteWorkCall(t, m.a, m.config, "bind_parent", otherItem.agentWorkAssignmentRef).data(t)
	otherReport := parentCandidateReport(t, m, agentWorkExecutionRef{Server: "local", TurnID: ref.TurnID, ItemID: otherItem.ItemID}, agentWorkReportContent{Status: "no_work", Reason: "Another item", Evidence: "Other evidence"})
	if !remoteWorkCall(t, m.a, m.config, "submit_candidate", agentWorkSubmissionInput{candidate.ID, chatmodel.NewID(), otherReport.ID}).Result.IsError {
		t.Fatal("another work item supplied a submission report")
	}
}

func TestWorkAcceptanceLimitsAndCleanRestart(t *testing.T) {
	t.Parallel()
	m, candidate, _ := workCheckFixture(t)
	report := readyCandidateReport(t, m, candidate)
	first := submitCandidateForTest(t, m, candidate, report, chatmodel.NewID())
	for range 31 {
		submitCandidateForTest(t, m, candidate, report, chatmodel.NewID())
	}
	if !remoteWorkCall(t, m.a, m.config, "submit_candidate", agentWorkSubmissionInput{candidate.ID, chatmodel.NewID(), report.ID}).Result.IsError {
		t.Fatal("submission quota was not enforced")
	}
	if retry := submitCandidateForTest(t, m, candidate, report, first.Request.RequestID); retry.ID != first.ID {
		t.Fatal("quota rejected original request retry")
	}
	var latest string
	seen := map[string]bool{}
	var after int64
	for {
		var page struct {
			Items []agentWorkSubmission
			Next  int64
		}
		args := map[string]any{"item_id": candidate.ItemID, "item_revision": candidate.ItemRevision}
		if after > 0 {
			args["after"] = after
		}
		if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "submissions", args).data(t), &page); err != nil {
			t.Fatal(err)
		}
		for _, submission := range page.Items {
			if seen[submission.ID] {
				t.Fatal("submission cursor repeated a record")
			}
			seen[submission.ID], latest = true, submission.ID
		}
		if page.Next == 0 {
			break
		}
		after = page.Next
	}
	if len(seen) != 32 || !seen[first.ID] {
		t.Fatal("submission pages omitted durable records")
	}
	decision := rejectCandidateForTest(t, m, reviewCandidateForTest(t, m, latest))
	root := m.a.store.Root()
	if err := m.a.store.FinishTurn(m.origin, m.turn, agent.AgentResult{}, context.Canceled, chatmodel.StatusStopped); err != nil {
		t.Fatal(err)
	}
	m.release()
	if err := m.a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := m.a.store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	app := NewApp(store, nil, "", "")
	t.Cleanup(func() { _ = app.Close() })
	if !remoteWorkCall(t, app, m.config, "acceptances", map[string]any{"submission_id": latest}).Result.IsError {
		t.Fatal("restart restored an old grant")
	}
	fresh := newFederationCodeModeFixture(t, remoteFixture{a: app, identity: m.identity, project: m.project, origin: m.origin})
	var page struct {
		Items []struct {
			agentWorkAcceptance
			Current bool
		}
	}
	if err := json.Unmarshal(remoteWorkCall(t, app, fresh.config, "acceptances", map[string]any{"submission_id": latest}).data(t), &page); err != nil || len(page.Items) != 1 || page.Items[0].ID != decision.ID || page.Items[0].Current {
		t.Fatalf("clean restart lost historical decision or faked old parent state: %+v (%v)", page, err)
	}
	var tasks int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_tasks`).Scan(&tasks); err != nil || tasks != 0 {
		t.Fatalf("history read fabricated Worker execution: %d (%v)", tasks, err)
	}
}
