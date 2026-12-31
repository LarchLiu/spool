package workspace

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type workHumanFixture struct {
	m          federationCodeModeFixture
	token      string
	candidate  agentWorkCandidate
	submission agentWorkSubmission
	directory  string
}

func newWorkHumanFixture(t *testing.T, immutable bool, sources ...string) workHumanFixture {
	t.Helper()
	if len(sources) == 0 {
		sources = []string{"human_confirmed"}
	}
	m, _, ref, directory := workCandidateFixtureWithChecks(t, []agentWorkCheckRequirement{{ID: "smoke", Description: "Verify the exact artifact", Sources: sources}})
	token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	m.identity = identity
	writeSessionFile(t, directory, "artifact.txt", "Artifact")
	input := agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "files", Paths: []string{"artifact.txt"}}
	if immutable {
		sessionFileGit(t, directory, "init", "-b", "acceptance-fixture")
		sessionFileGit(t, directory, "add", "artifact.txt")
		sessionFileGit(t, directory, "commit", "-m", "acceptance fixture")
		input.Kind, input.Paths, input.Commit = "git_commit", nil, sessionFileGit(t, directory, "rev-parse", "HEAD")
	}
	candidate := captureCandidateForTest(t, m, input)
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	return workHumanFixture{m, token, candidate, submission, directory}
}

func (f workHumanFixture) request(input any, csrf bool) *httptest.ResponseRecorder {
	body, _ := json.Marshal(input)
	r := httptest.NewRequest(http.MethodPost, "https://localhost/api/work/acceptance", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(&http.Cookie{Name: authCookie, Value: f.token})
	if csrf {
		r.Header.Set("X-CSRF-Token", f.m.identity.CSRF)
	}
	w := httptest.NewRecorder()
	f.m.a.ServeHTTP(w, r)
	return w
}

func humanWorkResult[T any](t *testing.T, f workHumanFixture, in agentWorkHumanRequest) T {
	t.Helper()
	w := f.request(in, true)
	var value T
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &value) != nil {
		t.Fatalf("human work %s: %d %s", in.Operation, w.Code, w.Body.String())
	}
	return value
}
func (f workHumanFixture) review(t *testing.T) agentWorkHumanReview {
	t.Helper()
	return humanWorkResult[agentWorkHumanReview](t, f, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "review", SubmissionID: f.submission.ID})
}
func (f workHumanFixture) confirmation(version, status string) agentWorkHumanRequest {
	return agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "confirm_checks", SubmissionID: f.submission.ID, RequestID: chatmodel.NewID(), ReviewVersion: version, Checks: []agentWorkHumanCheckInput{{CheckID: "smoke", Status: status, Basis: "Compared this exact candidate with the requirement"}}}
}
func (f workHumanFixture) decision(review agentWorkReview, decision string) agentWorkHumanRequest {
	return agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "decide", SubmissionID: f.submission.ID, RequestID: chatmodel.NewID(), ReviewVersion: review.Version, Decision: decision, Reason: "Reviewed the exact candidate", AcceptRisk: decision == "accept_unverified"}
}
func requireHumanWorkDenied(t *testing.T, f workHumanFixture, input any) {
	t.Helper()
	w := f.request(input, true)
	if w.Code == http.StatusOK {
		t.Fatalf("unauthorized/invalid human request succeeded: %s", w.Body.String())
	}
}

func TestWorkHumanAcceptanceRequiresExplicitChecksAndRisk(t *testing.T) {
	t.Parallel()
	for _, immutable := range []bool{false, true} {
		t.Run(map[bool]string{false: "mutable", true: "immutable"}[immutable], func(t *testing.T) {
			f := newWorkHumanFixture(t, immutable)
			first := f.review(t).Review
			if first.HumanEligible || first.OrdinaryEligible || len(first.Checks) != 1 || first.Checks[0].Status != "missing" {
				t.Fatalf("missing check was satisfied: %+v", first)
			}
			requireHumanWorkDenied(t, f, f.decision(first, "accept_unverified"))
			requireHumanWorkDenied(t, f, f.decision(first, "accept"))
			confirm := f.confirmation(first.Version, "passed")
			stored := humanWorkResult[agentWorkHumanChecks](t, f, confirm)
			if stored.Source != "human_confirmed" || stored.ConfirmedBy != f.m.identity.User.ID || stored.CandidateID != f.candidate.ID || stored.SpecRevision != f.candidate.SpecRevision {
				t.Fatalf("confirmation lost real actor/scope: %+v", stored)
			}
			if retry := humanWorkResult[agentWorkHumanChecks](t, f, confirm); retry.ID != stored.ID || retry.CreatedAt != stored.CreatedAt {
				t.Fatal("retry rewrote human fact")
			}
			current := f.review(t).Review
			if current.Version == first.Version || !current.HumanEligible || current.OrdinaryEligible != immutable || current.Checks[0].Status != "passed" {
				t.Fatalf("incorrect qualification: %+v", current)
			}
			requireHumanWorkDenied(t, f, f.decision(first, "accept_unverified"))
			decision := "accept"
			if !immutable {
				decision = "accept_unverified"
				ordinary := f.decision(current, "accept")
				requireHumanWorkDenied(t, f, ordinary)
				missingRisk := f.decision(current, decision)
				missingRisk.AcceptRisk = false
				requireHumanWorkDenied(t, f, missingRisk)
			}
			input := f.decision(current, decision)
			accepted := humanWorkResult[agentWorkAcceptance](t, f, input)
			if accepted.Source != "human_confirmed" || accepted.DecidedBy != f.m.identity.User.ID || accepted.DecidedTurn != "" || accepted.DecidedAgent != "" || accepted.Review.OrdinaryEligible != immutable || accepted.Review.Verification != map[bool]string{true: "human_confirmed", false: "unverified"}[immutable] {
				t.Fatalf("acceptance invented authority: %+v", accepted)
			}
			if retry := humanWorkResult[agentWorkAcceptance](t, f, input); retry.ID != accepted.ID {
				t.Fatal("decision retry duplicated fact")
			}
			input.Reason = "Different inputs"
			requireHumanWorkDenied(t, f, input)
			turn, _ := f.m.a.store.runtimeTurn(f.m.origin)
			if turn.Status != chatmodel.StatusRunning {
				t.Fatal("acceptance implicitly finished execution")
			}
		})
	}
}

func TestWorkHumanChecksKeepFailuresAndContentChanges(t *testing.T) {
	t.Parallel()
	t.Run("failure-sticky", func(t *testing.T) {
		f := newWorkHumanFixture(t, false)
		humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "failed"))
		humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
		r := f.review(t).Review
		if r.HumanEligible || r.Checks[0].Status != "failed" || !slices.Contains(r.Reasons, "required_check_failed") {
			t.Fatalf("passed erased failure: %+v", r)
		}
		requireHumanWorkDenied(t, f, f.decision(r, "accept_unverified"))
	})
	t.Run("contract-source", func(t *testing.T) {
		f := newWorkHumanFixture(t, true, "host_verified")
		requireHumanWorkDenied(t, f, f.confirmation(f.review(t).Review.Version, "passed"))
		if f.review(t).Review.HumanEligible {
			t.Fatal("human satisfied host-only contract")
		}
	})
	t.Run("changed-and-idempotent", func(t *testing.T) {
		f := newWorkHumanFixture(t, false)
		in := f.confirmation(f.review(t).Review.Version, "passed")
		stored := humanWorkResult[agentWorkHumanChecks](t, f, in)
		writeSessionFile(t, f.directory, "artifact.txt", "Changed")
		requireHumanWorkDenied(t, f, f.confirmation(f.review(t).Review.Version, "passed"))
		requireHumanWorkDenied(t, f, f.decision(f.review(t).Review, "accept_unverified"))
		if err := os.Remove(f.directory + "/artifact.txt"); err != nil {
			t.Fatal(err)
		}
		if retry := humanWorkResult[agentWorkHumanChecks](t, f, in); retry.ID != stored.ID {
			t.Fatal("deleted artifact prevented recovery of prior fact")
		}
		in.Checks[0].Basis = "Different inputs"
		requireHumanWorkDenied(t, f, in)
	})
	t.Run("report-failure", func(t *testing.T) {
		f := newWorkHumanFixture(t, true)
		humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
		parentCandidateReport(t, f.m, f.candidate.Request.Execution, agentWorkReportContent{Status: "failed", Reason: "Known failure"})
		report := readyCandidateReport(t, f.m, f.candidate)
		f.submission = submitCandidateForTest(t, f.m, f.candidate, report, chatmodel.NewID())
		r := f.review(t).Review
		if r.HumanEligible || r.UnresolvedReports != 1 {
			t.Fatalf("ready hid known failure: %+v", r)
		}
		requireHumanWorkDenied(t, f, f.decision(r, "accept_unverified"))
	})
}

func TestWorkHumanHTTPRejectsForgeryAndRevokedScope(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, false)
	read := agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "review", SubmissionID: f.submission.ID}
	if w := f.request(read, false); w.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF: %d %s", w.Code, w.Body.String())
	}
	for _, field := range []string{"source", "confirmed_by", "verification", "decided_by"} {
		in := f.confirmation(f.review(t).Review.Version, "passed")
		body, _ := json.Marshal(in)
		var forged map[string]any
		json.Unmarshal(body, &forged)
		forged[field] = "human_confirmed"
		requireHumanWorkDenied(t, f, forged)
	}
	in := f.confirmation(f.review(t).Review.Version, "passed")
	in.Checks[0].CheckID = "undeclared"
	requireHumanWorkDenied(t, f, in)
	in = f.confirmation(f.review(t).Review.Version, "passed")
	in.Checks = append(in.Checks, in.Checks[0])
	requireHumanWorkDenied(t, f, in)
	other, err := f.m.a.store.CreateChat(f.m.identity.User.ID, f.m.project, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	read.OriginChat = other.ID
	requireHumanWorkDenied(t, f, read)
	read.OriginChat = f.m.origin
	if !remoteWorkCall(t, f.m.a, f.m.config, "confirm_checks", in).Result.IsError {
		t.Fatal("model acquired human mutation capability")
	}
	for _, tc := range []struct {
		name, sql string
		args      []any
	}{
		{"archived", "UPDATE projects SET archived=1 WHERE id=?", []any{f.m.project}},
		{"membership", "DELETE FROM project_members WHERE project_id=? AND user_id=?", []any{f.m.project, f.m.identity.User.ID}},
		{"disabled", "UPDATE users SET disabled=1 WHERE id=?", []any{f.m.identity.User.ID}},
		{"expired", "UPDATE auth_sessions SET expires_at=0 WHERE token_hash=?", []any{f.m.identity.TokenHash}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := f.m.a.store.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(tc.sql, tc.args...); err != nil {
				tx.Rollback()
				t.Fatal(err)
			}
			if err = tx.Commit(); err != nil {
				t.Fatal(err)
			}
			requireHumanWorkDenied(t, f, read)
			switch tc.name {
			case "archived":
				f.m.a.store.db.Exec("UPDATE projects SET archived=0 WHERE id=?", f.m.project)
			case "membership":
				f.m.a.store.db.Exec("INSERT INTO project_members(project_id,user_id) VALUES(?,?)", f.m.project, f.m.identity.User.ID)
			case "disabled":
				f.m.a.store.db.Exec("UPDATE users SET disabled=0 WHERE id=?", f.m.identity.User.ID)
			}
		})
	}
}

func TestWorkHumanParentTerminalUsesExactSuccessfulFinish(t *testing.T) {
	t.Parallel()
	for _, status := range []chatmodel.SessionStatus{chatmodel.StatusCompleted, chatmodel.StatusFailed, chatmodel.StatusStopped, chatmodel.StatusInterrupted} {
		t.Run(string(status), func(t *testing.T) {
			f := newWorkHumanFixture(t, true)
			humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
			before := f.review(t).Review
			if err := f.m.a.store.FinishTurn(f.m.origin, f.m.turn, agent.AgentResult{}, nil, status); err != nil {
				t.Fatal(err)
			}
			after := f.review(t).Review
			if status == chatmodel.StatusCompleted {
				if after.Version != before.Version || !after.OrdinaryEligible {
					t.Fatalf("successful exact finish expired qualification: %+v -> %+v", before, after)
				}
				humanWorkResult[agentWorkAcceptance](t, f, f.decision(after, "accept"))
			} else {
				if after.HumanEligible || after.ExecutionStatus != string(status) {
					t.Fatalf("non-success execution qualified: %+v", after)
				}
				requireHumanWorkDenied(t, f, f.decision(after, "accept_unverified"))
			}
			if !remoteWorkCall(t, f.m.a, f.m.config, "review_candidate", map[string]any{"submission_id": f.submission.ID}).Result.IsError {
				t.Fatal("human history restored old model grant")
			}
		})
	}
}

func TestWorkRequiredChecksValidateAndPreserveContract(t *testing.T) {
	t.Parallel()
	m, item, _, _ := workCandidateFixtureWithChecks(t, []agentWorkCheckRequirement{{ID: "smoke", Description: "Check", Sources: []string{"human_confirmed"}}})
	input := map[string]any{"work_id": item.WorkID, "revision": item.SpecRevision, "goal": "New goal", "scope": "Artifacts", "acceptance": "Check result"}
	var next agentWorkSpec
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_spec", input).data(t), &next); err != nil {
		t.Fatal(err)
	}
	if len(next.RequiredChecks) != 1 {
		t.Fatal("omission erased frozen contract")
	}
	input["revision"] = next.Revision
	for _, checks := range [][]agentWorkCheckRequirement{
		{{ID: "bad id", Description: "Check", Sources: []string{"human_confirmed"}}},
		{{ID: "smoke", Description: "Check", Sources: []string{"worker_claim"}}},
		{{ID: "smoke", Description: "Check", Sources: []string{"human_confirmed", "human_confirmed"}}},
		{{ID: "smoke", Description: "Check", Sources: []string{"human_confirmed"}}, {ID: "smoke", Description: "Other", Sources: []string{"human_confirmed"}}},
	} {
		input["required_checks"] = checks
		if !remoteWorkCall(t, m.a, m.config, "save_spec", input).Result.IsError {
			t.Fatal("invalid required contract succeeded")
		}
	}
	input["required_checks"] = next.RequiredChecks
	input["constraints"] = strings.Repeat("x", 4030)
	if !remoteWorkCall(t, m.a, m.config, "save_spec", input).Result.IsError {
		t.Fatal("contract escaped total text budget")
	}
	input["constraints"] = ""
	input["required_checks"] = []agentWorkCheckRequirement{}
	remoteWorkCall(t, m.a, m.config, "save_spec", input).data(t)
	// 取消合同时仍保持缺失门禁，不能把空矩阵当作全部通过。
	if err := validateWorkChecks(nil); err != nil {
		t.Fatal(err)
	}
}

func TestWorkHumanHistoryPagesAndNativeFailureRemainBinding(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, true)
	for i := 0; i < 3; i++ {
		humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	}
	type confirmationPage struct {
		Items []agentWorkHumanChecks `json:"items"`
		Next  int64                  `json:"next"`
	}
	page := humanWorkResult[confirmationPage](t, f, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "confirmations", SubmissionID: f.submission.ID})
	if len(page.Items) != 2 || page.Next == 0 || page.Items[0].Request.Checks[0].Basis == "" || page.Items[0].Source != "human_confirmed" {
		t.Fatalf("confirmation history lost basis or bounds: %+v", page)
	}
	last := humanWorkResult[confirmationPage](t, f, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "confirmations", SubmissionID: f.submission.ID, After: page.Next})
	if len(last.Items) != 1 || last.Next != 0 || last.Items[0].ID == page.Items[1].ID {
		t.Fatalf("history cursor repeated or lost facts: %+v", last)
	}
	for i := 0; i < 2; i++ {
		submitCandidateForTest(t, f.m, f.candidate, readyCandidateReport(t, f.m, f.candidate), chatmodel.NewID())
	}
	type submissionPage struct {
		Items []agentWorkSubmission `json:"items"`
		Next  int64                 `json:"next"`
	}
	submissions := humanWorkResult[submissionPage](t, f, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "list"})
	remaining := humanWorkResult[submissionPage](t, f, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "list", After: submissions.Next})
	if len(submissions.Items) != 2 || submissions.Next == 0 || len(remaining.Items) != 1 || remaining.Next != 0 {
		t.Fatal("human submissions lost bounded paging")
	}
	f.submission = remaining.Items[0]
	if !f.review(t).Review.OrdinaryEligible {
		t.Fatal("same-candidate history lost completed human checks")
	}
	// 结构化原生事实夹具用于资格边界，不冒充真实连接器验收。
	read := agentWorkCheckRead{ID: chatmodel.NewID(), WorkID: f.candidate.WorkID, SpecRevision: f.candidate.SpecRevision, Execution: f.candidate.Request.Execution, Status: "failed", Source: "agent_observed", Verification: "unverified"}
	body, _ := json.Marshal(read)
	if _, err := f.m.a.store.db.Exec(`INSERT INTO agent_work_check_reads(check_read_id,user_id,origin_chat,candidate_id,request_id,body) VALUES(?,?,?,?,?,?)`, read.ID, f.m.identity.User.ID, f.m.origin, f.candidate.ID, chatmodel.NewID(), string(body)); err != nil {
		t.Fatal(err)
	}
	r := f.review(t).Review
	if r.HumanEligible || !slices.Contains(r.Reasons, "failed_native_observation") {
		t.Fatalf("human checks hid native failure: %+v", r)
	}
	requireHumanWorkDenied(t, f, f.decision(r, "accept_unverified"))
	requireHumanWorkDenied(t, f, f.decision(r, "accept"))
}

func TestWorkHumanRiskDoesNotSkipWorkStopObligations(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, true)
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	var task remoteAgentMCPTask
	if err := json.Unmarshal(f.m.execute(t, "delegate", map[string]any{"server": "local", "project": f.m.project, "agent": "codex", "message": "Review artifact", "request_id": chatmodel.NewID(), "work": f.candidate.agentWorkAssignmentRef}, allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	f.m.execute(t, "task", map[string]any{"server": "local", "task_id": task.ID, "wait_seconds": 3}, nil).data(t)
	if _, err := f.m.a.store.db.Exec(`UPDATE agent_delegation_executions SET stop_state='requested',query_issue='unreachable' WHERE task_id=?`, task.ID); err != nil {
		t.Fatal(err)
	}
	r := f.review(t).Review
	if r.HumanEligible || !slices.Contains(r.Reasons, "stop_obligation_unconfirmed") || !slices.Contains(r.Reasons, "work_execution_query_uncertain") {
		t.Fatalf("parent candidate hid another work execution's stop obligation: %+v", r)
	}
	requireHumanWorkDenied(t, f, f.decision(r, "accept_unverified"))
}

func TestWorkHumanConfirmationAllowsOnlyOrdinaryParentDecision(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, true)
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	r := f.review(t).Review
	var decision agentWorkAcceptance
	if err := json.Unmarshal(remoteWorkCall(t, f.m.a, f.m.config, "decide_candidate", agentWorkDecisionInput{f.submission.ID, chatmodel.NewID(), r.Version, "accept", "Confirmed exact candidate checks"}).data(t), &decision); err != nil {
		t.Fatal(err)
	}
	if decision.Source != "parent_agent" || decision.DecidedTurn != f.m.turn || !decision.Review.OrdinaryEligible {
		t.Fatalf("ordinary parent decision forged human actor: %+v", decision)
	}
	if !remoteWorkCall(t, f.m.a, f.m.config, "decide_candidate", agentWorkDecisionInput{f.submission.ID, chatmodel.NewID(), r.Version, "accept_unverified", "Accept risk"}).Result.IsError {
		t.Fatal("model gained human exception")
	}
}

func TestWorkHumanCleanRestartKeepsFactsWithoutGrantOrRunner(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, true)
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	accepted := humanWorkResult[agentWorkAcceptance](t, f, f.decision(f.review(t).Review, "accept"))
	if err := f.m.a.store.FinishTurn(f.m.origin, f.m.turn, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	root := f.m.a.store.Root()
	oldConfig := f.m.config
	f.m.release()
	if err := f.m.a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.m.a.store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	app := NewApp(store, nil, "", "")
	t.Cleanup(func() { _ = app.Close() })
	f.m.a = app
	current := f.review(t)
	if current.Review.Version != accepted.Review.Version || !current.Review.OrdinaryEligible {
		t.Fatalf("clean restart lost qualification: %+v", current.Review)
	}
	body, _ := json.Marshal(current)
	if !strings.Contains(string(body), accepted.ID) || !strings.Contains(string(body), "Compared this exact candidate") {
		t.Fatal("clean restart lost decision or human basis")
	}
	if !remoteWorkCall(t, app, oldConfig, "review_candidate", map[string]any{"submission_id": f.submission.ID}).Result.IsError {
		t.Fatal("history recovered old model grant")
	}
	var count int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_tasks`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("history started execution: %d (%v)", count, err)
	}
}
