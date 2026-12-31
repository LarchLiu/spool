package workspace

import (
	"encoding/json"
	"slices"
	"testing"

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
