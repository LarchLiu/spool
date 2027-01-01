package workspace

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func delegateReviewWork(t *testing.T, m federationCodeModeFixture, ref agentWorkAssignmentRef, project string) remoteAgentMCPTask {
	t.Helper()
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{"server": "local", "project": project, "agent": "codex", "message": "Review artifact", "request_id": chatmodel.NewID(), "work": ref}, allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(m.execute(t, "task", map[string]any{"server": "local", "task_id": task.ID, "wait_seconds": 3}, nil).data(t), &task); err != nil || task.Status != "completed" {
		t.Fatalf("review worker did not complete: %+v (%v)", task, err)
	}
	return task
}

func requireReviewAcceptance(t *testing.T, f workHumanFixture, accepted agentWorkAcceptance, current bool) agentWorkReview {
	t.Helper()
	view := f.review(t)
	state := "pending_acceptance"
	if current {
		state = "accepted"
	}
	if view.AcceptanceState != state || !view.Review.Current || (view.Review.Version == accepted.Review.Version) != current {
		t.Fatalf("acceptance state/version: %+v", view)
	}
	var page struct {
		Items []struct {
			agentWorkAcceptance
			Current bool
		}
	}
	if err := json.Unmarshal(remoteWorkCall(t, f.m.a, f.m.config, "acceptances", map[string]any{"submission_id": f.submission.ID}).data(t), &page); err != nil || len(page.Items) != 1 || page.Items[0].ID != accepted.ID || page.Items[0].Current != current {
		t.Fatalf("durable acceptance history: %+v (%v)", page, err)
	}
	return view.Review
}

func TestWorkAcceptanceRetainsIndependentItemProgress(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, true)
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	accepted := humanWorkResult[agentWorkAcceptance](t, f, f.decision(f.review(t).Review, "accept"))
	m := f.m
	other := addOverviewItem(t, m, f.candidate.WorkID, f.candidate.SpecRevision, true, "Independent artifact")
	var parent agentWorkExecutionRef
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "bind_parent", other.agentWorkAssignmentRef).data(t), &parent); err != nil {
		t.Fatal(err)
	}
	parent.Conversation = ""
	requireReviewAcceptance(t, f, accepted, true)

	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	m.a.runner = runner
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{"server": "local", "project": m.project, "agent": "codex", "message": "Check independent artifact", "request_id": chatmodel.NewID(), "work": other.agentWorkAssignmentRef}, allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	select {
	case <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("independent worker did not start")
	}
	requireReviewAcceptance(t, f, accepted, true)
	second := f
	second.candidate = captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: agentWorkExecutionRef{Server: "local", TaskID: task.ID, TurnID: task.TurnID}, RequestID: chatmodel.NewID(), Kind: "git_commit", Commit: f.candidate.Head})
	second.submission = submitCandidateForTest(t, m, second.candidate, readyCandidateReport(t, m, second.candidate), chatmodel.NewID())
	humanWorkResult[agentWorkHumanChecks](t, second, second.confirmation(second.review(t).Review.Version, "passed"))
	running := second.review(t).Review
	if running.ExecutionStatus != "running" || running.OrdinaryEligible {
		t.Fatalf("independent candidate ignored its own running execution: %+v", running)
	}
	requireReviewAcceptance(t, f, accepted, true)
	runner.advance <- struct{}{}
	if err := json.Unmarshal(m.execute(t, "task", map[string]any{"server": "local", "task_id": task.ID, "wait_seconds": 3}, nil).data(t), &task); err != nil || task.Status != "completed" {
		t.Fatalf("independent worker completion: %+v (%v)", task, err)
	}
	completed := second.review(t).Review
	if completed.Version == running.Version || !completed.OrdinaryEligible {
		t.Fatalf("independent candidate lost its own completion: %+v", completed)
	}
	humanWorkResult[agentWorkAcceptance](t, second, second.decision(completed, "accept"))
	requireReviewAcceptance(t, f, accepted, true)
	remoteWorkCall(t, m.a, m.config, "replace_execution", agentWorkReplaceInput{Source: parent, Target: second.candidate.Request.Execution, Reason: "Worker replaces the bound parent attempt"}).data(t)
	changed := second.review(t)
	if changed.Review.Version == completed.Version || changed.AcceptanceState != "pending_acceptance" || !changed.Review.OrdinaryEligible {
		t.Fatalf("same-item relation stopped invalidating its acceptance: %+v", changed)
	}
	requireReviewAcceptance(t, f, accepted, true)
}

func TestWorkAcceptanceInvalidatesOnOtherItemBlockers(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, true)
	m := f.m
	other := addOverviewItem(t, m, f.candidate.WorkID, f.candidate.SpecRevision, true, "Independent artifact")
	task := delegateReviewWork(t, m, other.agentWorkAssignmentRef, m.project)
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	accepted := humanWorkResult[agentWorkAcceptance](t, f, f.decision(f.review(t).Review, "accept"))
	for _, tc := range []struct {
		name, status, issue, stop, origin, reason string
	}{
		{"stop", "completed", "", "requested", m.turn, "stop_obligation_unconfirmed"},
		{"query", "completed", "unreachable", "", m.turn, "work_execution_query_uncertain"},
		{"orphan-running", "running", "", "", chatmodel.NewID(), "work_execution_query_uncertain"},
		{"orphan-awaiting-approval", "awaiting_approval", "", "", chatmodel.NewID(), "work_execution_query_uncertain"},
		{"orphan-interrupted", "interrupted", "", "", chatmodel.NewID(), "work_execution_query_uncertain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 一次真实执行后复用账本做边界矩阵，不为每个状态另起 Worker。
			if _, err := m.a.store.db.Exec(`UPDATE federation_agent_tasks SET state=?,body=json_set(body,'$.status',?) WHERE id=?`, tc.status, tc.status, task.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := m.a.store.db.Exec(`UPDATE agent_delegation_executions SET last_status=?,query_issue=?,stop_state=?,origin_turn=?,orphan_verified_at=0 WHERE task_id=?`, tc.status, tc.issue, tc.stop, tc.origin, task.ID); err != nil {
				t.Fatal(err)
			}
			r := requireReviewAcceptance(t, f, accepted, false)
			if r.HumanEligible || r.OrdinaryEligible || !slices.Contains(r.Reasons, tc.reason) || r.Checks[0].EvidenceID != accepted.Review.Checks[0].EvidenceID {
				t.Fatalf("work blocker lost safety or changed candidate checks: %+v", r)
			}
			for _, version := range []string{accepted.Review.Version, r.Version} {
				if !remoteWorkCall(t, m.a, m.config, "decide_candidate", agentWorkDecisionInput{f.submission.ID, chatmodel.NewID(), version, "accept", "Cannot skip work blocker"}).Result.IsError {
					t.Fatal("work blocker allowed a new acceptance")
				}
			}
			if tc.origin != m.turn {
				if _, err := m.a.store.db.Exec(`UPDATE agent_delegation_executions SET orphan_verified_at=1 WHERE task_id=?`, task.ID); err != nil {
					t.Fatal(err)
				}
				requireReviewAcceptance(t, f, accepted, true)
			}
			if _, err := m.a.store.db.Exec(`UPDATE federation_agent_tasks SET state='completed',body=json_set(body,'$.status','completed') WHERE id=?`, task.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := m.a.store.db.Exec(`UPDATE agent_delegation_executions SET last_status='completed',query_issue='',stop_state='confirmed',origin_turn=?,orphan_verified_at=0 WHERE task_id=?`, m.turn, task.ID); err != nil {
				t.Fatal(err)
			}
			requireReviewAcceptance(t, f, accepted, true)
		})
	}
}

func TestWorkReviewRecapturePreservesArtifactFailures(t *testing.T) {
	t.Parallel()
	for _, immutable := range []bool{false, true} {
		for _, native := range []bool{false, true} {
			t.Run(map[bool]string{true: "commit", false: "files"}[immutable]+"/"+map[bool]string{true: "native", false: "human"}[native], func(t *testing.T) {
				f := newWorkHumanFixture(t, immutable)
				if native {
					read := agentWorkCheckRead{ID: chatmodel.NewID(), WorkID: f.candidate.WorkID, SpecRevision: f.candidate.SpecRevision, Execution: f.candidate.Request.Execution, Status: "failed", Source: "agent_observed", Verification: "unverified"}
					body, _ := json.Marshal(read)
					if _, err := f.m.a.store.db.Exec(`INSERT INTO agent_work_check_reads(check_read_id,user_id,origin_chat,candidate_id,request_id,body) VALUES(?,?,?,?,?,?)`, read.ID, f.m.identity.User.ID, f.m.origin, f.candidate.ID, chatmodel.NewID(), string(body)); err != nil {
						t.Fatal(err)
					}
				} else {
					humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "failed"))
				}
				input := f.candidate.Request
				input.RequestID = chatmodel.NewID()
				f.candidate = captureCandidateForTest(t, f.m, input)
				f.submission = submitCandidateForTest(t, f.m, f.candidate, readyCandidateReport(t, f.m, f.candidate), chatmodel.NewID())
				humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
				r := f.review(t).Review
				if r.HumanEligible || r.OrdinaryEligible || !slices.Contains(r.Reasons, map[bool]string{true: "failed_native_observation", false: "required_check_failed"}[native]) {
					t.Fatalf("identical recapture erased failure: %+v", r)
				}
				requireHumanWorkDenied(t, f, f.decision(r, "accept"))
				requireHumanWorkDenied(t, f, f.decision(r, "accept_unverified"))
				// 新产物不继承旧产物失败，也不能继承旧候选的通过确认。
				writeSessionFile(t, f.directory, "artifact.txt", "Changed artifact")
				if immutable {
					sessionFileGit(t, f.directory, "add", "artifact.txt")
					sessionFileGit(t, f.directory, "commit", "-m", "changed artifact")
					input.Commit = sessionFileGit(t, f.directory, "rev-parse", "HEAD")
				}
				input.RequestID = chatmodel.NewID()
				f.candidate = captureCandidateForTest(t, f.m, input)
				f.submission = submitCandidateForTest(t, f.m, f.candidate, readyCandidateReport(t, f.m, f.candidate), chatmodel.NewID())
				if r := f.review(t).Review; r.Checks[0].Status != "missing" || slices.Contains(r.Reasons, "failed_native_observation") {
					t.Fatalf("different artifact inherited observations: %+v", r)
				}
				humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
				if !f.review(t).Review.HumanEligible {
					t.Fatal("changed artifact retained unrelated failure")
				}
			})
		}
	}
}

func TestWorkReviewUnpolledWorkerFailure(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, true)
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	m := f.m
	m.a.runner = &fakeRunner{err: errors.New("执行失败，没有提交报告")}
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{"server": "local", "project": m.project, "agent": "codex", "message": "Review", "request_id": chatmodel.NewID(), "work": f.candidate.agentWorkAssignmentRef}, allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	m.a.turns.Wait() // 不通过 federation.task 刷新账本。
	var status string
	if err := m.a.store.db.QueryRow(`SELECT last_status FROM agent_delegation_executions WHERE task_id=? AND turn_id=?`, task.ID, task.TurnID).Scan(&status); err != nil || status != "failed" {
		t.Fatalf("回调未写入失败终态：%q %v", status, err)
	}
	// 覆盖正常回调、旧宿主未轮询的记录，以及账本和任务表终态冲突。
	var conflictingVersion string
	for _, journal := range []string{"failed", "running", "stopped", "interrupted"} {
		if journal != "failed" {
			if _, err := m.a.store.db.Exec(`UPDATE agent_delegation_executions SET last_status=? WHERE task_id=?`, journal, task.ID); err != nil {
				t.Fatal(err)
			}
		}
		r := f.review(t).Review
		if r.HumanEligible || !slices.Contains(r.Reasons, "unresolved_failed_executions") {
			t.Fatalf("漏掉未查询的失败执行：%+v", r)
		}
		if journal == "stopped" || journal == "interrupted" {
			if !slices.Contains(r.Reasons, "execution_facts_conflict") || r.Version == conflictingVersion {
				t.Fatalf("审阅未区分冲突的账本终态 %s：%+v", journal, r)
			}
			conflictingVersion = r.Version
		}
		requireHumanWorkDenied(t, f, f.decision(r, "accept"))
	}
}

func TestWorkReviewMissingHistoricalParentTerminal(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, true)
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	m, prior := f.m, chatmodel.NewID()
	if _, err := m.a.store.db.Exec(`INSERT INTO turn_actors(session_id,turn_id,user_id,started_at) VALUES(?,?,?,1)`, m.origin, prior, m.identity.User.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.a.store.db.Exec(`INSERT INTO agent_work_parent_executions SELECT user_id,origin_chat,?,item_id,item_revision,json_set(body,'$.turn_id',?) FROM agent_work_parent_executions WHERE origin_chat=? AND turn_id=?`, prior, prior, m.origin, m.turn); err != nil {
		t.Fatal(err)
	}
	r := f.review(t).Review
	if r.HumanEligible || !slices.Contains(r.Reasons, "work_execution_query_uncertain") {
		t.Fatalf("不能借当前回合证明历史执行成功：%+v", r)
	}
	requireHumanWorkDenied(t, f, f.decision(r, "accept"))
	requireHumanWorkDenied(t, f, f.decision(r, "accept_unverified"))
}

func TestWorkReviewRequiresDispositionOfUnreportedExecutionFailures(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"failed", "stopped", "interrupted"} {
		t.Run(status, func(t *testing.T) {
			f := newWorkHumanFixture(t, true)
			humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
			first := delegateReviewWork(t, f.m, f.candidate.agentWorkAssignmentRef, f.m.project)
			if _, err := f.m.a.store.db.Exec(`UPDATE agent_delegation_executions SET last_status=? WHERE task_id=? AND turn_id=?`, status, first.ID, first.TurnID); err != nil {
				t.Fatal(err)
			}
			r := f.review(t).Review
			if r.HumanEligible || r.UnresolvedReports != 0 || !slices.Contains(r.Reasons, "unresolved_failed_executions") {
				t.Fatalf("unreported execution failure was ignored: %+v", r)
			}
			requireHumanWorkDenied(t, f, f.decision(r, "accept"))
			second := delegateReviewWork(t, f.m, f.candidate.agentWorkAssignmentRef, f.m.project)
			remoteWorkCall(t, f.m.a, f.m.config, "replace_execution", agentWorkReplaceInput{
				Source: agentWorkExecutionRef{Server: "local", TaskID: first.ID, TurnID: first.TurnID},
				Target: agentWorkExecutionRef{Server: "local", TaskID: second.ID, TurnID: second.TurnID}, Reason: "Explicitly disposition the failed attempt",
			}).data(t)
			if !f.review(t).Review.OrdinaryEligible {
				t.Fatal("explicit replacement did not disposition old failure")
			}
			var saved string
			if err := f.m.a.store.db.QueryRow(`SELECT last_status FROM agent_delegation_executions WHERE task_id=?`, first.ID).Scan(&saved); err != nil || saved != status {
				t.Fatalf("replacement rewrote terminal fact: %q (%v)", saved, err)
			}
			if _, err := f.m.a.store.db.Exec(`UPDATE agent_delegation_executions SET stop_state='requested' WHERE task_id=?`, first.ID); err != nil {
				t.Fatal(err)
			}
			if r := f.review(t).Review; r.HumanEligible || !slices.Contains(r.Reasons, "stop_obligation_unconfirmed") {
				t.Fatalf("replacement erased stop responsibility: %+v", r)
			}
		})
	}
}

func TestWorkReviewStreamsLongItemHistory(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, false)
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	m, ctx := f.m, t.Context()
	grant := delegationTestGrant(m.a, m.config)
	// 复用真实工作项，批量写入旧回合而不启动数百个运行器。每次执行仅一条失败。
	var attempts []agentWorkExecutionRef
	var last agentWorkReport
	if err := execInTransaction(m.a.store.db, func(tx *sql.Tx) error {
		for range 257 {
			ref := agentWorkExecutionRef{Server: localAgentServer, TurnID: chatmodel.NewID(), ItemID: f.candidate.ItemID}
			if _, err := tx.Exec(`INSERT INTO turn_actors(session_id,turn_id,user_id,started_at) VALUES(?,?,?,1)`, m.origin, ref.TurnID, m.identity.User.ID); err != nil {
				return err
			}
			body, _ := json.Marshal(ref)
			if _, err := tx.Exec(`INSERT INTO agent_work_parent_executions VALUES(?,?,?,?,?,?)`, m.identity.User.ID, m.origin, ref.TurnID, ref.ItemID, f.candidate.ItemRevision, string(body)); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO agent_work_parent_terminals VALUES(?,?,'failed')`, m.origin, ref.TurnID); err != nil {
				return err
			}
			if err := recordWorkAdmission(ctx, tx, grant, ref); err != nil {
				return err
			}
			report, err := insertParentWorkReport(ctx, tx, grant, ref, agentWorkReportContent{Status: "failed", Reason: "Prior attempt"})
			if err != nil {
				return err
			}
			attempts, last = append(attempts, ref), report
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	target := delegateReviewWork(t, m, f.candidate.agentWorkAssignmentRef, m.project)
	before := f.review(t).Review
	if before.UnresolvedReports != len(attempts) || len(before.UnresolvedReportIDs) != 8 || before.HumanEligible {
		t.Fatalf("long history lost failures or exceeded its summary bound: %+v", before)
	}
	replace := func(ref agentWorkExecutionRef) {
		remoteWorkCall(t, m.a, m.config, "replace_execution", agentWorkReplaceInput{Source: ref,
			Target: agentWorkExecutionRef{Server: localAgentServer, TaskID: target.ID, TurnID: target.TurnID}, Reason: "Rechecked"}).data(t)
	}
	for _, ref := range attempts[:len(attempts)-1] {
		replace(ref)
	}
	remaining := f.review(t).Review
	if remaining.UnresolvedReports != 1 || !slices.Equal(remaining.UnresolvedReportIDs, []string{last.ID}) || !slices.Contains(remaining.Reasons, "unresolved_failed_executions") {
		t.Fatalf("failure beyond the first page was lost: %+v", remaining)
	}
	replace(attempts[len(attempts)-1])
	resolved := f.review(t).Review
	if !resolved.HumanEligible || resolved.UnresolvedReports != 0 || resolved.Version == remaining.Version || f.review(t).Review.Version != resolved.Version {
		t.Fatalf("replacement or stable review lost after paging: %+v", resolved)
	}
	if _, err := m.a.store.db.Exec(`UPDATE agent_delegation_executions SET stop_state='requested' WHERE task_id=?`, target.ID); err != nil {
		t.Fatal(err)
	}
	if r := f.review(t).Review; r.HumanEligible || r.Version == resolved.Version || !slices.Contains(r.Reasons, "stop_obligation_unconfirmed") {
		t.Fatalf("stop obligation beyond the old execution limit was lost: %+v", r)
	}
	replace(f.candidate.Request.Execution)
	if r := f.review(t).Review; r.Current || !slices.Contains(r.Reasons, "execution_replaced") {
		t.Fatalf("replacement beyond the first relation page was lost: %+v", r)
	}
}

func TestWorkReviewRemoteReplacementFreezesAllKnownFailures(t *testing.T) {
	t.Parallel()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	m, spec, item := remoteWorkSetup(t, runner)
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", remoteWorkArgs(m, item), allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	var req agent.AgentRequest
	select {
	case req = <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("remote worker did not start")
	}
	source := agentWorkExecutionRef{Server: m.peer, TaskID: task.ID, TurnID: task.TurnID}
	// 先写父转述，随后再同步直报；最后一条直报留到替代之后。
	for range 2 {
		parentCandidateReport(t, m, source, agentWorkReportContent{Status: "blocked", Reason: "Known blockage"})
	}
	report := func() agentWorkReport {
		var r agentWorkReport
		if err := json.Unmarshal(remoteWorkCall(t, m.b, req.MCP, "submit_report", agentWorkReportContent{Status: "failed", Reason: "Worker failure"}).data(t), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	for range 31 {
		report()
	}
	remoteWorkCall(t, m.a, m.config, "reports", source).data(t)
	var revised agentWorkItem
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_item", map[string]any{
		"work_id": spec.WorkID, "spec_revision": spec.Revision, "item_id": item.ItemID, "item_revision": item.ItemRevision,
		"deliverable": "Local retry", "required": true, "agent": "codex",
	}).data(t), &revised); err != nil {
		t.Fatal(err)
	}
	remoteWorkCall(t, m.a, m.config, "bind_parent", revised.agentWorkAssignmentRef).data(t)
	target := agentWorkExecutionRef{Server: localAgentServer, TurnID: m.turn, ItemID: item.ItemID}
	project, err := m.a.store.Project(spec.Project)
	if err != nil {
		t.Fatal(err)
	}
	writeSessionFile(t, project.Path, "artifact.txt", "Local retry")
	candidate := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: target, RequestID: chatmodel.NewID(), Kind: "files", Paths: []string{"artifact.txt"}})
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	if r := reviewCandidateForTest(t, m, submission.ID); r.UnresolvedReports != 33 {
		t.Fatalf("missing prior remote failures: %+v", r)
	}
	replace := agentWorkReplaceInput{Source: source, Target: target, Reason: "Rechecked locally"}
	var relation agentWorkRelation
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "replace_execution", replace).data(t), &relation); err != nil || len(relation.ResolvedReports) != 33 {
		t.Fatalf("incomplete replacement snapshot: %+v (%v)", relation, err)
	}
	resolved := reviewCandidateForTest(t, m, submission.ID)
	if resolved.UnresolvedReports != 0 {
		t.Fatalf("replacement left known failures unresolved: %+v", resolved)
	}
	late := report()
	var page struct{ Items []agentWorkReport }
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "reports", source).data(t), &page); err != nil || len(page.Items) != 2 || page.Items[0].ID != late.ID || page.Items[0].ResolvedBy != "" || page.Items[1].ResolvedBy != relation.ID {
		t.Fatalf("late report inherited a replacement: %+v (%v)", page, err)
	}
	remoteWorkCall(t, m.a, m.config, "replace_execution", replace).data(t)
	if r := reviewCandidateForTest(t, m, submission.ID); r.Version == resolved.Version || r.UnresolvedReports != 1 || !slices.Equal(r.UnresolvedReportIDs, []string{late.ID}) {
		t.Fatalf("replacement retry swallowed a late failure: %+v", r)
	}
}

func TestWorkReviewHistoricalSubmissionKeepsFrozenChecks(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, true)
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	before := f.review(t)
	remoteWorkCall(t, f.m.a, f.m.config, "save_spec", map[string]any{
		"work_id": f.candidate.WorkID, "revision": f.candidate.SpecRevision, "goal": "New goal", "scope": "Artifacts", "acceptance": "New acceptance",
		"required_checks": []agentWorkCheckRequirement{{ID: "smoke", Description: "Different check", Sources: []string{"host_verified"}}},
	}).data(t)
	after := f.review(t)
	if after.Review.Current || after.Review.HumanEligible || after.Review.Version == before.Review.Version || after.Spec.Revision != before.Spec.Revision ||
		len(after.Review.Checks) != 1 || after.Review.Checks[0].Status != "passed" || after.Review.Checks[0].Description != before.Review.Checks[0].Description || !slices.Equal(after.Review.Checks[0].Sources, before.Review.Checks[0].Sources) {
		t.Fatalf("historical review mixed contracts: %+v -> %+v", before, after)
	}
}

func TestWorkHumanListSkipsInaccessibleTargets(t *testing.T) {
	t.Parallel()
	for _, archived := range []bool{false, true} {
		t.Run(map[bool]string{true: "archived", false: "revoked"}[archived], func(t *testing.T) {
			f := newWorkHumanFixture(t, true)
			project, err := f.m.a.store.SaveProject(Project{Name: "Other work", Path: t.TempDir(), Members: []string{f.m.identity.User.ID}})
			if err != nil {
				t.Fatal(err)
			}
			writeSessionFile(t, project.Path, "artifact.txt", "Other artifact")
			var item agentWorkItem
			if err := json.Unmarshal(remoteWorkCall(t, f.m.a, f.m.config, "save_item", map[string]any{
				"work_id": f.candidate.WorkID, "spec_revision": f.candidate.SpecRevision, "deliverable": "Other artifact", "required": true, "agent": "codex", "project_id": project.ID,
			}).data(t), &item); err != nil {
				t.Fatal(err)
			}
			task := delegateReviewWork(t, f.m, item.agentWorkAssignmentRef, project.ID)
			candidate := captureCandidateForTest(t, f.m, agentWorkCandidateInput{Execution: agentWorkExecutionRef{Server: "local", TaskID: task.ID, TurnID: task.TurnID}, RequestID: chatmodel.NewID(), Kind: "files", Paths: []string{"artifact.txt"}})
			for range 32 {
				submitCandidateForTest(t, f.m, candidate, readyCandidateReport(t, f.m, candidate), chatmodel.NewID())
			}
			for range 2 {
				submitCandidateForTest(t, f.m, f.candidate, readyCandidateReport(t, f.m, f.candidate), chatmodel.NewID())
			}
			if archived {
				_, err = f.m.a.store.db.Exec(`UPDATE projects SET archived=1 WHERE id=?`, project.ID)
			} else {
				_, err = f.m.a.store.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, project.ID, f.m.identity.User.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			type page struct {
				Items []agentWorkSubmission
				Next  int64
			}
			var originalSequence int64
			if err := f.m.a.store.db.QueryRow(`SELECT sequence FROM agent_work_submissions WHERE submission_id=?`, f.submission.ID).Scan(&originalSequence); err != nil {
				t.Fatal(err)
			}
			blockedPage := humanWorkResult[page](t, f, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "list", After: originalSequence})
			if len(blockedPage.Items) != 0 || blockedPage.Next <= originalSequence {
				t.Fatalf("bounded inaccessible page cannot be advanced: %+v", blockedPage)
			}
			seen := map[string]bool{}
			var after int64
			for {
				p := humanWorkResult[page](t, f, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "list", After: after})
				for _, submission := range p.Items {
					if submission.ItemID != f.candidate.ItemID || seen[submission.ID] {
						t.Fatalf("list leaked restricted item or repeated submission: %+v", p)
					}
					seen[submission.ID] = true
				}
				if p.Next == 0 {
					break
				}
				if p.Next <= after {
					t.Fatal("list cursor did not advance")
				}
				after = p.Next
			}
			if len(seen) != 3 {
				t.Fatalf("list lost accessible submissions: %d", len(seen))
			}
		})
	}
}

func TestWorkHumanDSHStoresEffectiveInterruptedTerminal(t *testing.T) {
	t.Setenv("DSH_HOME", t.TempDir())
	f := newWorkHumanFixture(t, true)
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	if _, err := f.m.a.store.db.Exec(`UPDATE sessions SET backend=? WHERE id=?`, chatmodel.BackendDSH, f.m.origin); err != nil {
		t.Fatal(err)
	}
	result := agent.AgentResult{AgentState: &chatmodel.AgentState{Cleanup: "cleanup_unverified"}}
	if err := f.m.a.store.FinishTurn(f.m.origin, f.m.turn, result, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := f.m.a.store.db.QueryRow(`SELECT status FROM agent_work_parent_terminals WHERE origin_chat=? AND turn_id=?`, f.m.origin, f.m.turn).Scan(&status); err != nil || status != "interrupted" {
		t.Fatalf("stored caller status instead of connector terminal: %q (%v)", status, err)
	}
	if r := f.review(t).Review; r.HumanEligible || r.ExecutionStatus != "interrupted" {
		t.Fatalf("unverified DSH cleanup qualified: %+v", r)
	}
}
