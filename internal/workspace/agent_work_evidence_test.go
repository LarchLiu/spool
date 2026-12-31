package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func parentCandidateReport(t *testing.T, m federationCodeModeFixture, ref agentWorkExecutionRef, content agentWorkReportContent) agentWorkReport {
	t.Helper()
	var report agentWorkReport
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "parent_summary", agentWorkParentSummaryInput{
		agentWorkReportContent: content, Server: ref.Server, TaskID: ref.TaskID, TurnID: ref.TurnID, ItemID: ref.ItemID,
	}).data(t), &report); err != nil {
		t.Fatal(err)
	}
	return report
}

func recordEvidenceForTest(t *testing.T, m federationCodeModeFixture, in agentWorkEvidenceInput) agentWorkEvidence {
	t.Helper()
	var evidence agentWorkEvidence
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "record_evidence", in).data(t), &evidence); err != nil {
		t.Fatal(err)
	}
	if !chatmodel.ValidID(evidence.ID) || evidence.Source != "worker_claim" || evidence.Verification != "unverified" ||
		evidence.Reason != "report_claim_only" || len(evidence.Fingerprint) != 64 || evidence.RecordedBy != m.identity.User.ID ||
		evidence.RecordedTurn != m.turn || evidence.RecordedAgent != chatmodel.BackendCodex {
		t.Fatalf("claim evidence invented verification or lost its real recorder: %+v", evidence)
	}
	return evidence
}

func TestWorkEvidenceBindsClaimsWithoutVerifyingChecks(t *testing.T) {
	t.Parallel()
	m, item, ref, directory := workCandidateFixture(t)
	writeSessionFile(t, directory, "artifact.txt", "Private artifact contents")
	candidate := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "files", Paths: []string{"artifact.txt"}})
	report := parentCandidateReport(t, m, ref, agentWorkReportContent{Status: "ready", Completed: "Done", Candidate: "Artifact claim", Checks: "Smoke passed", Evidence: "Private check output"})
	in := agentWorkEvidenceInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), ReportID: report.ID, CheckName: " smoke "}
	first := recordEvidenceForTest(t, m, in)
	if first.ItemID != item.ItemID || first.ItemRevision != item.ItemRevision || first.WorkID != item.WorkID || first.SpecRevision != item.SpecRevision ||
		first.Execution != ref || first.ReportSource != "parent_summary" || first.ReportedStatus != "ready" || first.Request.CheckName != "smoke" {
		t.Fatalf("evidence did not bind the exact frozen scope and actual report source: %+v", first)
	}
	if retry := recordEvidenceForTest(t, m, in); retry.ID != first.ID || retry.CreatedAt != first.CreatedAt || retry.Fingerprint != first.Fingerprint {
		t.Fatal("idempotent retry replaced an evidence observation")
	}
	duplicate := in
	duplicate.RequestID = chatmodel.NewID()
	if !remoteWorkCall(t, m.a, m.config, "record_evidence", duplicate).Result.IsError {
		t.Fatal("duplicate binding manufactured another progress record")
	}
	failed := parentCandidateReport(t, m, ref, agentWorkReportContent{Status: "failed", Reason: "Check failed", Evidence: "Failure output"})
	failedInput := agentWorkEvidenceInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), ReportID: failed.ID, CheckName: "smoke"}
	failure := recordEvidenceForTest(t, m, failedInput)
	if failure.ReportedStatus != "failed" || failure.Fingerprint == first.Fingerprint {
		t.Fatal("failure claim was hidden or its structured fingerprint was lost")
	}
	in.ReportID = failed.ID
	if !remoteWorkCall(t, m.a, m.config, "record_evidence", in).Result.IsError {
		t.Fatal("request ID was reused for different evidence inputs")
	}
	waiting := parentCandidateReport(t, m, ref, agentWorkReportContent{Status: "waiting", Reason: "Waiting for review"})
	third := recordEvidenceForTest(t, m, agentWorkEvidenceInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), ReportID: waiting.ID, CheckName: "review"})
	var page struct {
		Items []agentWorkEvidence
		Next  int64
	}
	args := map[string]any{"candidate_id": candidate.ID}
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "evidence", args).data(t), &page); err != nil || len(page.Items) != 2 || page.Next == 0 || page.Items[0].ID != first.ID || page.Items[1].ID != failure.ID {
		t.Fatalf("evidence page lost ordered facts: %+v (%v)", page, err)
	}
	args["after"] = page.Next
	page.Items, page.Next = nil, 0
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "evidence", args).data(t), &page); err != nil || len(page.Items) != 1 || page.Items[0].ID != third.ID || page.Next != 0 {
		t.Fatalf("evidence cursor skipped a record: %+v (%v)", page, err)
	}
	// 不可变对象的身份也不能把同一条报告变成已核验检查。
	sessionFileGit(t, directory, "init", "-b", "evidence-fixture")
	sessionFileGit(t, directory, "add", "artifact.txt")
	sessionFileGit(t, directory, "commit", "-m", "evidence fixture")
	fixed := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "git_commit", Commit: sessionFileGit(t, directory, "rev-parse", "HEAD")})
	if !fixed.IdentityVerified || !fixed.Immutable {
		t.Fatal("immutable candidate fixture did not pin a commit")
	}
	recordEvidenceForTest(t, m, agentWorkEvidenceInput{CandidateID: fixed.ID, RequestID: chatmodel.NewID(), ReportID: report.ID, CheckName: "smoke"})
	var stored string
	if err := m.a.store.db.QueryRow(`SELECT body FROM agent_work_evidence WHERE evidence_id=?`, first.ID).Scan(&stored); err != nil ||
		strings.Contains(stored, "Private check output") || strings.Contains(stored, "Private artifact contents") || strings.Contains(stored, "Smoke passed") {
		t.Fatalf("evidence copied report text or artifact contents: %s (%v)", stored, err)
	}
	// 修订后仍能查看历史，但不把旧候选上的新声明当作当前证据。
	remoteWorkCall(t, m.a, m.config, "save_spec", map[string]any{"work_id": item.WorkID, "revision": item.SpecRevision, "goal": "New goal", "scope": "New scope", "acceptance": "New checks"}).data(t)
	remoteWorkCall(t, m.a, m.config, "evidence", args).data(t)
	failedInput.RequestID, failedInput.CheckName = chatmodel.NewID(), "new check"
	if !remoteWorkCall(t, m.a, m.config, "record_evidence", failedInput).Result.IsError {
		t.Fatal("old work revision allowed a new evidence binding")
	}
}

func TestWorkEvidenceRejectsForgedSourcesAndWrongScope(t *testing.T) {
	t.Parallel()
	m, item, ref, directory := workCandidateFixture(t)
	writeSessionFile(t, directory, "artifact.txt", "Artifact")
	candidate := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "files", Paths: []string{"artifact.txt"}})
	report := parentCandidateReport(t, m, ref, agentWorkReportContent{Status: "progress", Completed: "Check claim"})
	valid := agentWorkEvidenceInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), ReportID: report.ID, CheckName: "smoke"}
	for _, field := range []string{"source", "verification", "recorded_by", "exit_code", "tool_ref"} {
		args := map[string]any{"candidate_id": valid.CandidateID, "request_id": valid.RequestID, "report_id": valid.ReportID, "check_name": valid.CheckName, field: "host_verified"}
		if !remoteWorkCall(t, m.a, m.config, "record_evidence", args).Result.IsError {
			t.Fatalf("model supplied an unsupported evidence authority field: %s", field)
		}
	}
	for _, alter := range []func(*agentWorkEvidenceInput){
		func(in *agentWorkEvidenceInput) { in.CandidateID = chatmodel.NewID() },
		func(in *agentWorkEvidenceInput) { in.ReportID = chatmodel.NewID() },
		func(in *agentWorkEvidenceInput) { in.RequestID = "short" },
		func(in *agentWorkEvidenceInput) { in.CheckName = " \n " },
		func(in *agentWorkEvidenceInput) { in.CheckName = strings.Repeat("a", 161) },
		func(in *agentWorkEvidenceInput) { in.CheckName = "check\nother" },
		func(in *agentWorkEvidenceInput) { in.CheckName = "check\x00" },
	} {
		in := valid
		alter(&in)
		if !remoteWorkCall(t, m.a, m.config, "record_evidence", in).Result.IsError {
			t.Fatalf("invalid evidence input was accepted: %+v", in)
		}
	}
	var otherItem agentWorkItem
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_item", map[string]any{"work_id": item.WorkID, "spec_revision": item.SpecRevision, "deliverable": "Other item", "required": true, "agent": "codex"}).data(t), &otherItem); err != nil {
		t.Fatal(err)
	}
	var otherRef agentWorkExecutionRef
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "bind_parent", otherItem.agentWorkAssignmentRef).data(t), &otherRef); err != nil {
		t.Fatal(err)
	}
	otherReport := parentCandidateReport(t, m, otherRef, agentWorkReportContent{Status: "progress", Completed: "Other item check"})
	wrong := valid
	wrong.ReportID = otherReport.ID
	if !remoteWorkCall(t, m.a, m.config, "record_evidence", wrong).Result.IsError {
		t.Fatal("another item's report was bound to this candidate")
	}
	var count int
	if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_evidence`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed inputs left partial evidence: %d (%v)", count, err)
	}
	recordEvidenceForTest(t, m, valid)
	other, err := m.a.store.CreateChat(m.identity.User.ID, m.project, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	otherFixture := newFederationCodeModeFixture(t, remoteFixture{a: m.a, identity: m.identity, project: m.project, origin: other.ID})
	if !remoteWorkCall(t, m.a, otherFixture.config, "evidence", map[string]any{"candidate_id": candidate.ID}).Result.IsError ||
		!remoteWorkCall(t, m.a, otherFixture.config, "record_evidence", valid).Result.IsError {
		t.Fatal("another parent chat accessed candidate evidence")
	}
	if _, err := m.a.store.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, m.project, m.identity.User.ID); err != nil {
		t.Fatal(err)
	}
	if !remoteWorkCall(t, m.a, m.config, "evidence", map[string]any{"candidate_id": candidate.ID}).Result.IsError ||
		!remoteWorkCall(t, m.a, m.config, "record_evidence", valid).Result.IsError {
		t.Fatal("revoked membership retained evidence access")
	}
	if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_evidence`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("permission changes destroyed historical evidence: %d (%v)", count, err)
	}
}

func TestWorkEvidenceWorkerReportUsesExactAdmittedExecution(t *testing.T) {
	t.Parallel()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	m := newLocalDelegationCapabilityFixture(t, runner)
	var spec agentWorkSpec
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_spec", map[string]any{"goal": "Review", "scope": "Project artifacts", "acceptance": "Explain result", "input_excerpt": "Review the remote project"}).data(t), &spec); err != nil {
		t.Fatal(err)
	}
	var item agentWorkItem
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_item", map[string]any{"work_id": spec.WorkID, "spec_revision": spec.Revision, "deliverable": "Review", "required": true, "agent": "codex"}).data(t), &item); err != nil {
		t.Fatal(err)
	}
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
	ref := agentWorkExecutionRef{Server: "local", TaskID: task.ID, TurnID: task.TurnID}
	candidate := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "files", Paths: []string{"artifact.txt"}})
	var report agentWorkReport
	if err := json.Unmarshal(remoteWorkCall(t, m.a, request.MCP, "submit_report", agentWorkReportContent{Status: "progress", Completed: "Native checks claimed"}).data(t), &report); err != nil {
		t.Fatal(err)
	}
	in := agentWorkEvidenceInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), ReportID: report.ID, CheckName: "smoke"}
	evidence := recordEvidenceForTest(t, m, in)
	if evidence.Execution != ref || evidence.ReportSource != "worker_report" || evidence.ItemID != item.ItemID {
		t.Fatalf("Worker source or exact execution was lost: %+v", evidence)
	}
	if !remoteWorkCall(t, m.a, request.MCP, "record_evidence", in).Result.IsError ||
		!remoteWorkCall(t, m.a, request.MCP, "evidence", map[string]any{"candidate_id": candidate.ID}).Result.IsError {
		t.Fatal("Worker gained parent evidence authority")
	}
	parentRef := agentWorkExecutionRef{Server: "local", TurnID: m.turn, ItemID: item.ItemID}
	remoteWorkCall(t, m.a, m.config, "bind_parent", item.agentWorkAssignmentRef).data(t)
	parentCandidate := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: parentRef, RequestID: chatmodel.NewID(), Kind: "files", Paths: []string{"artifact.txt"}})
	in.CandidateID, in.RequestID = parentCandidate.ID, chatmodel.NewID()
	if !remoteWorkCall(t, m.a, m.config, "record_evidence", in).Result.IsError {
		t.Fatal("same item's other execution report was attached to the wrong candidate")
	}
}

func TestWorkEvidenceLimitsAndMCPTransport(t *testing.T) {
	t.Parallel()
	m, _, ref, directory := workCandidateFixture(t)
	writeSessionFile(t, directory, "artifact.txt", "Artifact")
	candidate := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "files", Paths: []string{"artifact.txt"}})
	report := parentCandidateReport(t, m, ref, agentWorkReportContent{Status: "failed", Reason: "Check failed"})
	in := agentWorkEvidenceInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), ReportID: report.ID, CheckName: "transport"}
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	response := m.rpc(t.Context(), m.config.Token, "tools/call", map[string]any{"name": "execute", "arguments": map[string]string{
		"code": fmt.Sprintf(`const evidence = await api.call("work.record_evidence", %s); return {evidence, page: await api.call("work.evidence", {candidate_id: %q})};`, body, candidate.ID),
	}})
	var output federationCodeModeResponse
	if err := json.Unmarshal(response.Body.Bytes(), &output); err != nil {
		t.Fatal(err)
	}
	var returned struct {
		Evidence agentWorkEvidence
		Page     struct{ Items []agentWorkEvidence }
	}
	if err := json.Unmarshal(output.data(t), &returned); err != nil || len(returned.Page.Items) != 1 || returned.Page.Items[0] != returned.Evidence ||
		returned.Evidence.ReportedStatus != "failed" || returned.Evidence.Source != "worker_claim" || returned.Evidence.Verification != "unverified" {
		t.Fatalf("MCP/JavaScript transport lost exact unverified evidence: %+v (%v)", returned, err)
	}
	for i := 1; i < 32; i++ {
		in.RequestID, in.CheckName = chatmodel.NewID(), fmt.Sprintf("check-%d", i)
		recordEvidenceForTest(t, m, in)
	}
	in.RequestID, in.CheckName = chatmodel.NewID(), "overflow"
	if !remoteWorkCall(t, m.a, m.config, "record_evidence", in).Result.IsError {
		t.Fatal("candidate evidence limit was not enforced")
	}
	var count int
	if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_evidence WHERE candidate_id=?`, candidate.ID).Scan(&count); err != nil || count != 32 {
		t.Fatalf("evidence limit left partial data: %d (%v)", count, err)
	}
	in = returned.Evidence.Request
	if retry := recordEvidenceForTest(t, m, in); retry.ID != returned.Evidence.ID {
		t.Fatal("full candidate evidence budget rejected an existing request retry")
	}
	var reports struct{ Items []agentWorkReport }
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "reports", map[string]any{"turn_id": ref.TurnID, "item_id": ref.ItemID}).data(t), &reports); err != nil ||
		len(reports.Items) != 1 || reports.Items[0].ID != report.ID || reports.Items[0].Status != "failed" || reports.Items[0].ResolvedBy != "" {
		t.Fatalf("recording evidence hid the original failure: %+v (%v)", reports, err)
	}
	if _, err := m.a.store.db.Exec(`UPDATE projects SET archived=1 WHERE id=?`, m.project); err != nil {
		t.Fatal(err)
	}
	if !remoteWorkCall(t, m.a, m.config, "evidence", map[string]any{"candidate_id": candidate.ID}).Result.IsError ||
		!remoteWorkCall(t, m.a, m.config, "record_evidence", in).Result.IsError {
		t.Fatal("archived project retained evidence authority")
	}
}

func TestWorkEvidenceSurvivesRestartWithoutRestoringExecution(t *testing.T) {
	t.Parallel()
	m, _, ref, directory := workCandidateFixture(t)
	writeSessionFile(t, directory, "artifact.txt", "Artifact")
	candidate := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "files", Paths: []string{"artifact.txt"}})
	report := parentCandidateReport(t, m, ref, agentWorkReportContent{Status: "failed", Reason: "Check failed"})
	first := recordEvidenceForTest(t, m, agentWorkEvidenceInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), ReportID: report.ID, CheckName: "smoke"})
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
	reopened, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	app := NewApp(reopened, nil, "", "")
	t.Cleanup(func() { _ = app.Close() })
	if !remoteWorkCall(t, app, m.config, "evidence", map[string]any{"candidate_id": candidate.ID}).Result.IsError {
		t.Fatal("restart restored an old MCP grant")
	}
	fresh := newFederationCodeModeFixture(t, remoteFixture{a: app, identity: m.identity, project: m.project, origin: m.origin})
	var page struct{ Items []agentWorkEvidence }
	if err := json.Unmarshal(remoteWorkCall(t, app, fresh.config, "evidence", map[string]any{"candidate_id": candidate.ID}).data(t), &page); err != nil || len(page.Items) != 1 || page.Items[0] != first {
		t.Fatalf("restart lost historical evidence: %+v (%v)", page, err)
	}
	var tasks int
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_tasks WHERE origin_chat=?`, m.origin).Scan(&tasks); err != nil || tasks != 0 {
		t.Fatalf("reading parent evidence fabricated or resumed a Worker: %d (%v)", tasks, err)
	}
}
