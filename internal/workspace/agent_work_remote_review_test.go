package workspace

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	chatmodel "spool/internal/model"
)

func TestRemoteWorkReworkFinalPreflightWriteFence(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"read_only", "plan_roundtrip"} {
		t.Run(mode, func(t *testing.T) {
			m, _, rejection := rejectedRemoteReworkFixture(t)
			dial := m.a.federationDial
			revoked := false
			m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				var wire federationMessage
				if json.Unmarshal(body, &wire) != nil {
					t.Fatal("无效请求")
				}
				if !revoked && wire.Agent != nil && wire.Agent.Operation == federationWorkCandidate {
					var approved int
					if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_remote_rework_shares`).Scan(&approved); err != nil {
						t.Fatal(err)
					}
					if approved == 1 {
						revoked = true
						if mode == "read_only" {
							m.a.restrictAgentMCPWrites(m.config, m.turn)
						} else {
							planning := m.a.agentMCPPlanningCallback(m.config, m.turn)
							planning(true)
							planning(false)
						}
					}
				}
				if revoked && wire.Agent != nil && wire.Agent.WorkRework != nil {
					t.Fatal("最终预检期间撤权后仍发送返修")
				}
				return dial(ctx, peer, body)
			}
			if !m.executeCapability(t, "work.delegate_rework", reworkArgs(rejection), allowFederationCodeMode).Result.IsError || !revoked {
				t.Fatal("最终预检未复验原写许可", mode, revoked)
			}
			var count int
			if err := m.b.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_remote_rework_copies`).Scan(&count); err != nil || count != 0 {
				t.Fatal("撤权后创建了目标返修", count, err)
			}
		})
	}
}

func finishRemoteReworkCandidate(t *testing.T, m federationCodeModeFixture, f workHumanFixture, rejection agentWorkAcceptance) workHumanFixture {
	t.Helper()
	task := remoteReworkTask(t, m, reworkArgs(rejection), allowFederationCodeMode)
	worker := remoteReworkWorker(t, m)
	remoteWorkCall(t, m.b, worker.MCP, "submit_report", agentWorkReportContent{Status: "ready", Completed: "Rechecked the exact artifact", Candidate: f.candidate.Head, Checks: "Compared the frozen candidate", Evidence: "Exact commit claim"}).data(t)
	m.b.runner.(*agentTaskMessageTestRunner).advance <- struct{}{}
	m.b.turns.Wait()
	f.candidate = captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: agentWorkExecutionRef{Server: m.peer, TaskID: task.ID, TurnID: task.TurnID}, RequestID: chatmodel.NewID(), Kind: "git_commit", Commit: f.candidate.Head})
	f.submission = submitCandidateForTest(t, m, f.candidate, readyCandidateReport(t, m, f.candidate), chatmodel.NewID())
	return f
}

func conflictRemoteReviewTask(t *testing.T, m federationCodeModeFixture, id string) {
	t.Helper()
	dial := m.a.federationDial
	key, err := m.b.store.federationKey()
	if err != nil {
		t.Fatal(err)
	}
	m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		answer, err := dial(ctx, peer, body)
		var wire, response federationMessage
		if err == nil && json.Unmarshal(body, &wire) == nil && wire.Agent != nil && wire.Agent.Operation == "task" && wire.Agent.TaskID == id {
			if json.Unmarshal(answer, &response) != nil {
				t.Fatal("无效任务回执")
			}
			var task remoteAgentTask
			if json.Unmarshal(response.Agent.Result, &task) != nil {
				t.Fatal("无效任务")
			}
			task.Status = "failed"
			response.Agent.Result, _ = json.Marshal(task)
			return response.encode(key)
		}
		return answer, err
	}
}

func TestRemoteWorkReviewReworkAncestorClosure(t *testing.T) {
	t.Parallel()
	m, f, rejection := rejectedRemoteReworkFixture(t)
	original := f.candidate.Request.Execution
	f = finishRemoteReworkCandidate(t, m, f, rejection)
	middle := f.candidate.Request.Execution
	rejection = humanWorkResult[agentWorkAcceptance](t, f, f.decision(f.review(t).Review, "reject"))
	f = finishRemoteReworkCandidate(t, m, f, rejection)
	grant := delegationTestGrant(m.a, m.config)
	raw, _ := json.Marshal(map[string]any{"submission_id": f.submission.ID})
	ctx, err := m.a.preflightWorkRemoteRecords(t.Context(), grant, raw, "work.review_candidate")
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []agentWorkExecutionRef{original, middle, f.candidate.Request.Execution} {
		if _, err := workRemoteProof(ctx, grant, ref); err != nil {
			t.Fatal("多层返修遗漏祖先读取权限", ref, err)
		}
	}
	conflictRemoteReviewTask(t, m, original.TaskID)
	if !remoteWorkCall(t, m.a, m.config, "review_candidate", map[string]any{"submission_id": f.submission.ID}).Result.IsError {
		t.Fatal("多层返修使用了祖先执行的旧成功缓存")
	}
}

func TestRemoteWorkReviewRefreshesOtherItemExecution(t *testing.T) {
	t.Parallel()
	m, in, _, directory := remoteCandidateFixture(t)
	candidate := captureCandidateForTest(t, m, in)
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	human := m
	human.identity = identity
	f := workHumanFixture{human, token, candidate, submission, directory}
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	var item agentWorkItem
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_item", map[string]any{
		"work_id": candidate.WorkID, "spec_revision": candidate.SpecRevision, "deliverable": "Inspect another item", "required": true,
		"server": m.peer, "project_id": m.project, "agent": "codex",
	}).data(t), &item); err != nil {
		t.Fatal(err)
	}
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", remoteWorkArgs(m, item), allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	worker := remoteReworkWorker(t, m)
	m.b.runner.(*agentTaskMessageTestRunner).advance <- struct{}{}
	m.b.turns.Wait()
	m.execute(t, "task", map[string]any{"server": m.peer, "task_id": task.ID}, nil).data(t)
	if worker.TurnID != task.TurnID || !f.review(t).Review.HumanEligible {
		t.Fatal("工作级冲突前的候选不可验收")
	}
	conflictRemoteReviewTask(t, m, task.ID)
	review := f.review(t).Review
	if review.HumanEligible || !slices.Contains(review.Reasons, "work_execution_query_uncertain") {
		t.Fatal("其他工作项的新冲突未阻断工作级验收", review)
	}
	requireHumanWorkDenied(t, f, f.decision(review, "accept_unverified"))
}
