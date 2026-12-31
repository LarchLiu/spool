package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func rejectedRemoteReworkFixture(t *testing.T) (federationCodeModeFixture, workHumanFixture, agentWorkAcceptance) {
	t.Helper()
	m, in, _, directory := remoteCandidateFixture(t)
	var candidate agentWorkCandidate
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "capture_candidate", in).data(t), &candidate); err != nil {
		t.Fatal(err)
	}
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	human := m
	human.identity = identity
	f := workHumanFixture{human, token, candidate, submission, directory}
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "failed"))
	parentCandidateReport(t, m, candidate.Request.Execution, agentWorkReportContent{Status: "failed", Reason: "Missing remote correction"})
	input := f.decision(f.review(t).Review, "reject")
	input.Reason = "Correct the remote artifact within the original scope"
	return m, f, humanWorkResult[agentWorkAcceptance](t, f, input)
}

func remoteReworkTask(t *testing.T, m federationCodeModeFixture, in agentWorkReworkInput, approve func(chatmodel.ApprovalRequest) bool) remoteAgentMCPTask {
	t.Helper()
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.executeCapability(t, "work.delegate_rework", in, approve).data(t), &task); err != nil {
		t.Fatal(err)
	}
	return task
}

func remoteReworkWorker(t *testing.T, m federationCodeModeFixture) agent.AgentRequest {
	t.Helper()
	select {
	case worker := <-m.b.runner.(*agentTaskMessageTestRunner).started:
		return worker
	case <-time.After(3 * time.Second):
		t.Fatal("远端返修 Worker 未启动")
		return agent.AgentRequest{}
	}
}

func remoteReworkPage(t *testing.T, m federationCodeModeFixture, id string, after int64) agentWorkReworkPage {
	t.Helper()
	var page agentWorkReworkPage
	args := map[string]any{"submission_id": id}
	if after != 0 {
		args["after"] = after
	}
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "reworks", args).data(t), &page); err != nil {
		t.Fatal(err)
	}
	return page
}

func TestRemoteWorkReworkExactHandoffAndRiskAcceptance(t *testing.T) {
	t.Parallel()
	m, f, rejection := rejectedRemoteReworkFixture(t)
	original := f.candidate
	in := reworkArgs(rejection)
	m.direct = false // 代表路径经过真实 HTTP MCP/JS，矩阵复用生产 dispatcher。
	task := remoteReworkTask(t, m, in, func(request chatmodel.ApprovalRequest) bool {
		for _, text := range []string{"Rework handoff", rejection.ID, original.ID, original.Head, rejection.Request.Reason, "failed", rejection.Review.Checks[0].EvidenceID, rejection.Review.UnresolvedReportIDs[0], in.Message} {
			if !strings.Contains(request.Detail, text) {
				t.Fatal("远端批准遗漏冻结依据", text, request.Detail)
			}
		}
		return true
	})
	m.direct = true
	worker := remoteReworkWorker(t, m)
	if worker.TurnID != task.TurnID || !strings.Contains(worker.Prompt, "work.get_rework") {
		t.Fatal("返修未绑定真实新执行", task, worker.Prompt)
	}
	var handoff agentWorkRework
	if err := json.Unmarshal(remoteWorkCall(t, m.b, worker.MCP, "get_rework", map[string]any{}).data(t), &handoff); err != nil || handoff.Target.TaskID != task.ID || handoff.Target.TurnID != task.TurnID || handoff.Target.Server != m.peer || handoff.Cause.AcceptanceID != rejection.ID || handoff.Cause.Execution.key() != original.Request.Execution.key() || handoff.Cause.Checks[0].Status != "failed" {
		t.Fatal("Worker 读取错误的冻结交接", handoff, err)
	}
	for _, field := range []string{"acceptance_id", "task_id", "turn_id"} {
		if !remoteWorkCall(t, m.b, worker.MCP, "get_rework", map[string]any{field: rejection.ID}).Result.IsError {
			t.Fatal("Worker 扩大返修读取范围", field)
		}
	}
	if page := remoteReworkPage(t, m, f.submission.ID, 0); len(page.Items) != 1 || page.Items[0].Resolved || page.Items[0].ReplacementRecorded || page.Items[0].ID != handoff.ID {
		t.Fatal("启动即解决返修", page)
	}
	if retry := remoteReworkTask(t, m, in, nil); retry.ID != task.ID {
		t.Fatal("重试启动了新 Worker")
	}
	changed := in
	changed.Context = "Expand the rejected scope"
	if !m.executeCapability(t, "work.delegate_rework", changed, nil).Result.IsError {
		t.Fatal("同请求改变了返修输入")
	}
	writeSessionFile(t, worker.WorkingDirectory, "artifact.txt", "corrected remote artifact")
	sessionFileGit(t, worker.WorkingDirectory, "add", ".")
	sessionFileGit(t, worker.WorkingDirectory, "commit", "-m", "remote correction")
	commit := sessionFileGit(t, worker.WorkingDirectory, "rev-parse", "HEAD")
	remoteWorkCall(t, m.b, worker.MCP, "submit_report", agentWorkReportContent{Status: "ready", Completed: "Corrected remote artifact", Candidate: commit, Checks: "Compared new candidate", Evidence: "New commit claim"}).data(t)
	m.b.runner.(*agentTaskMessageTestRunner).advance <- struct{}{}
	fresh := agentWorkExecutionRef{Server: m.peer, TaskID: task.ID, TurnID: task.TurnID}
	f.candidate = captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: fresh, RequestID: chatmodel.NewID(), Kind: "git_commit", Commit: commit})
	f.submission = submitCandidateForTest(t, m, f.candidate, readyCandidateReport(t, m, f.candidate), chatmodel.NewID())
	if current := f.review(t); current.Review.Checks[0].Status != "missing" || current.Reworks.Items[0].Resolved {
		t.Fatal("新候选继承旧检查或返修结论", current)
	}
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	blocked := f.review(t).Review
	if blocked.HumanEligible || blocked.UnresolvedReports != 1 {
		t.Fatal("返修隐藏了原失败", blocked)
	}
	requireHumanWorkDenied(t, f, f.decision(blocked, "accept_unverified"))
	remoteWorkCall(t, m.a, m.config, "replace_execution", agentWorkReplaceInput{Source: original.Request.Execution, Target: fresh, Reason: "Corrected the recorded rejection"}).data(t)
	current := f.review(t)
	if current.Reworks.Items[0].Resolved || current.Review.OrdinaryEligible || !current.Review.HumanEligible {
		t.Fatal("显式替代冒充普通验收", current)
	}
	requireHumanWorkDenied(t, f, f.decision(current.Review, "accept"))
	if _, err := m.a.store.db.Exec(`UPDATE agent_delegation_executions SET stop_state='unconfirmed',stop_reason='Needs verification' WHERE task_id=? AND turn_id=?`, original.Request.Execution.TaskID, original.Request.Execution.TurnID); err != nil {
		t.Fatal(err)
	}
	if blocked := f.review(t); blocked.Review.HumanEligible || blocked.Reworks.Items[0].Resolved {
		t.Fatal("远端返修替代清除了旧停止责任", blocked)
	}
	requireHumanWorkDenied(t, f, f.decision(f.review(t).Review, "accept_unverified"))
	if _, err := m.a.store.db.Exec(`UPDATE agent_delegation_executions SET stop_state='confirmed',stop_reason='' WHERE task_id=? AND turn_id=?`, original.Request.Execution.TaskID, original.Request.Execution.TurnID); err != nil {
		t.Fatal(err)
	}
	current = f.review(t)
	humanWorkResult[agentWorkAcceptance](t, f, f.decision(current.Review, "accept_unverified"))
	current = f.review(t)
	if !current.Reworks.Items[0].Resolved || current.Reworks.Items[0].State != "accepted_unverified" || !current.Reworks.Items[0].ReplacementRecorded || current.Reworks.Items[0].Cause.AcceptanceID != rejection.ID {
		t.Fatal("返修未按当前风险接受收尾", current.Reworks)
	}
	if retry := remoteReworkTask(t, m, in, nil); retry.ID != task.ID || len(remoteReworkPage(t, m, f.submission.ID, 0).Items) != 1 {
		t.Fatal("旧拒绝失效后重试重放了执行")
	}
	dial := m.a.federationDial
	key, err := m.b.store.federationKey()
	if err != nil {
		t.Fatal(err)
	}
	m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		answer, err := dial(ctx, peer, body)
		var wire, response federationMessage
		if err == nil && json.Unmarshal(body, &wire) == nil && wire.Agent != nil && wire.Agent.Operation == "task" && wire.Agent.TaskID == original.Request.Execution.TaskID {
			if json.Unmarshal(answer, &response) != nil {
				t.Fatal("无效原执行回执")
			}
			var task remoteAgentTask
			if json.Unmarshal(response.Agent.Result, &task) != nil {
				t.Fatal("无效原任务")
			}
			task.Status = "failed"
			response.Agent.Result, _ = json.Marshal(task)
			return response.encode(key)
		}
		return answer, err
	}
	// 接受历史也必须重验原拒绝，不能继续把旧风险接受投影为 current。
	if !remoteWorkCall(t, m.a, m.config, "acceptances", map[string]any{"submission_id": f.submission.ID}).Result.IsError {
		t.Fatal("接受历史使用了原拒绝执行的旧缓存")
	}
	requireHumanWorkDenied(t, f, agentWorkHumanRequest{Operation: "decisions", OriginChat: m.origin, SubmissionID: f.submission.ID})
	// 接受入口自身必须重验原拒绝执行，不能只靠上一轮 review 或新目标的成功。
	requireHumanWorkDenied(t, f, f.decision(current.Review, "accept_unverified"))
	var issue string
	if err := m.a.store.db.QueryRow(`SELECT query_issue FROM agent_delegation_executions WHERE task_id=? AND turn_id=?`, original.Request.Execution.TaskID, original.Request.Execution.TurnID).Scan(&issue); err != nil || issue != "remote_execution_status_conflict" {
		t.Fatal("原拒绝执行冲突未持久化", issue, err)
	}
	m.a.federationDial = dial
	parentCandidateReport(t, m, fresh, agentWorkReportContent{Status: "failed", Reason: "Late remote correction failure"})
	if f.review(t).Reworks.Items[0].Resolved {
		t.Fatal("风险接受掩盖迟到失败")
	}
}

func revokeRemoteReworkApproval(t *testing.T, m federationCodeModeFixture, in agentWorkReworkInput) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })
	arguments, _ := json.Marshal(in)
	go func() {
		defer close(done)
		testCodeModeCapability(ctx, m.a, m.config, "work.delegate_rework", arguments)
	}()
	grant := delegationTestGrant(m.a, m.config)
	approval := waitAdminApproval(t, adminCodeModeFixture{app: m.a, grant: grant, user: m.identity.User})
	m.a.restrictAgentMCPWrites(m.config, m.turn)
	chat, ok := m.a.store.getSession(m.origin)
	if !ok {
		t.Fatal("缺少父聊天")
	}
	status, err := m.a.resolveChatApproval(chat, m.identity.User.ID, approvalInput{ID: approval.ID, TurnID: m.turn, Allow: true})
	if status != 409 || err == nil {
		t.Fatal("迟到批准绕过返修撤权", status, err)
	}
	cancel()
	<-done
}

func TestRemoteWorkReworkProtocolAndAdmissionFences(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"unsupported", "denied", "budget", "config_budget", "new_fact", "target_membership", "peer_generation", "source_steering", "source_logout"} {
		t.Run(scenario, func(t *testing.T) {
			m, f, rejection := rejectedRemoteReworkFixture(t)
			in := reworkArgs(rejection)
			var approve func(chatmodel.ApprovalRequest) bool
			switch scenario {
			case "unsupported":
				dial := m.a.federationDial
				key, err := m.b.store.federationKey()
				if err != nil {
					t.Fatal(err)
				}
				m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
					var wire federationMessage
					if json.Unmarshal(body, &wire) != nil {
						t.Fatal("无效签名请求")
					}
					if wire.Agent != nil && wire.Agent.Operation == federationWorkReworks {
						if wire.Agent.WorkRework != nil || wire.Agent.WorkShare != nil || wire.Agent.Context != "" {
							t.Fatal("能力探测泄露返修依据")
						}
						return (federationMessage{Version: wire.Version, From: wire.To, To: wire.From, Action: wire.Action, Nonce: wire.Nonce, SentAt: time.Now().UnixMilli(), Active: true, Response: true, Agent: &federationAgentPayload{Operation: wire.Agent.Operation, Error: federationUnknownOperation}}).encode(key)
					}
					if wire.Agent != nil && wire.Agent.WorkRework != nil {
						t.Fatal("未协商就发送返修新字段")
					}
					return dial(ctx, peer, body)
				}
			case "source_steering":
				revokeRemoteReworkApproval(t, m, in)
			case "source_logout":
				if err := m.a.store.logout(m.identity.TokenHash); err != nil {
					t.Fatal(err)
				}
			case "budget":
				in.Context = strings.Repeat("x", 3500)
			case "config_budget":
				value, _ := json.Marshal(strings.Repeat("x", 3500))
				in.ConfigOptions = chatmodel.AgentConfigSettings{"value": value}
			case "denied":
				approve = func(chatmodel.ApprovalRequest) bool { return false }
			case "new_fact":
				approve = func(chatmodel.ApprovalRequest) bool {
					parentCandidateReport(t, m, f.candidate.Request.Execution, agentWorkReportContent{Status: "failed", Reason: "Changed during remote approval"})
					return true
				}
			case "target_membership":
				approve = func(chatmodel.ApprovalRequest) bool {
					if _, err := m.b.store.db.Exec(`DELETE FROM project_members WHERE project_id=?`, m.project); err != nil {
						t.Fatal(err)
					}
					return true
				}
			case "peer_generation":
				approve = func(chatmodel.ApprovalRequest) bool {
					peer, err := federationPeer(m.a.store.db, m.peer)
					if err != nil {
						t.Fatal(err)
					}
					if err := m.a.store.UpdateFederationPeer(peer); err != nil {
						t.Fatal(err)
					}
					return true
				}
			}
			if scenario != "source_steering" && !m.executeCapability(t, "work.delegate_rework", in, approve).Result.IsError {
				t.Fatal("远端返修准入未拒绝", scenario)
			}
			for _, table := range []string{"agent_work_reworks", "agent_work_remote_rework_shares"} {
				var count int
				if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil || count != 0 {
					t.Fatal("拒绝留下部分返修", table, count, err)
				}
			}
			var count int
			if err := m.b.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_remote_rework_copies`).Scan(&count); err != nil || count != 0 {
				t.Fatal("拒绝仍创建目标返修", count, err)
			}
		})
	}
}

func TestRemoteWorkReworkTargetRejectsForgedReference(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"candidate", "task", "head", "work"} {
		t.Run(field, func(t *testing.T) {
			m, _, rejection := rejectedRemoteReworkFixture(t)
			dial := m.a.federationDial
			key, err := m.a.store.federationKey()
			if err != nil {
				t.Fatal(err)
			}
			m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				var wire federationMessage
				if json.Unmarshal(body, &wire) != nil {
					t.Fatal("无效请求")
				}
				if wire.Agent != nil && wire.Agent.WorkRework != nil {
					c := &wire.Agent.WorkRework.Cause
					switch field {
					case "candidate":
						c.CandidateID = chatmodel.NewID()
					case "task":
						c.Execution.TaskID = chatmodel.NewID()
					case "head":
						c.Head = strings.Repeat("a", 40)
					case "work":
						c.WorkID = chatmodel.NewID()
					}
					var err error
					body, err = wire.encode(key)
					if err != nil {
						t.Fatal(err)
					}
				}
				return dial(ctx, peer, body)
			}
			if !m.executeCapability(t, "work.delegate_rework", reworkArgs(rejection), allowFederationCodeMode).Result.IsError {
				t.Fatal("目标接受伪造引用", field)
			}
			var count int
			if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_reworks`).Scan(&count); err != nil || count != 0 {
				t.Fatal("签名拒绝被当作准入", count, err)
			}
			if err := m.b.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_remote_rework_copies`).Scan(&count); err != nil || count != 0 {
				t.Fatal("目标保存伪造交接", count, err)
			}
		})
	}
}

func TestRemoteWorkReworkStrictInputs(t *testing.T) {
	t.Parallel()
	m, _, rejection := rejectedRemoteReworkFixture(t)
	for _, field := range []string{"server", "project", "work", "approval_id", "source", "candidate_id", "reason", "permission_mode", "work_rework"} {
		if !m.executeCapability(t, "work.delegate_rework", map[string]any{"acceptance_id": rejection.ID, "request_id": chatmodel.NewID(), "message": "Rework", field: "forged"}, nil).Result.IsError {
			t.Fatal("调用者伪造返修范围", field)
		}
	}
	other := newWorkDelegationFixture(t)
	if !other.m.executeCapability(t, "work.delegate_rework", reworkArgs(rejection), nil).Result.IsError {
		t.Fatal("跨父聊天读取拒绝")
	}
	if !m.execute(t, "delegate", map[string]any{"server": m.peer, "project": m.project, "agent": "codex", "message": "Rework", "request_id": chatmodel.NewID(), "rework_acceptance_id": rejection.ID}, nil).Result.IsError {
		t.Fatal("普通旧委派静默接受返修扩展")
	}
}

func TestRemoteWorkReworkLostReceiptAndWorkerIsolation(t *testing.T) {
	t.Parallel()
	m, f, rejection := rejectedRemoteReworkFixture(t)
	in := reworkArgs(rejection)
	dial := m.a.federationDial
	lost := true
	m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		answer, err := dial(ctx, peer, body)
		var wire federationMessage
		json.Unmarshal(body, &wire)
		if err == nil && lost && wire.Agent != nil && wire.Agent.WorkRework != nil {
			return nil, errors.New("Lost remote rework receipt")
		}
		return answer, err
	}
	if !m.executeCapability(t, "work.delegate_rework", in, allowFederationCodeMode).Result.IsError {
		t.Fatal("未模拟丢失回执")
	}
	first := remoteReworkWorker(t, m)
	lost = false
	task := remoteReworkTask(t, m, in, nil)
	if task.TurnID != first.TurnID {
		t.Fatal("恢复启动了另一个执行")
	}
	var firstHandoff agentWorkRework
	if err := json.Unmarshal(remoteWorkCall(t, m.b, first.MCP, "get_rework", map[string]any{}).data(t), &firstHandoff); err != nil || firstHandoff.Target.TaskID != task.ID {
		t.Fatal("恢复后丢失原交接", firstHandoff, err)
	}
	// 三个同项交接分页；每个 Worker 只能读自己的副本。
	var last remoteAgentMCPTask
	for range 2 {
		fresh := remoteReworkTask(t, m, reworkArgs(rejection), allowFederationCodeMode)
		last = fresh
		worker := remoteReworkWorker(t, m)
		var handoff agentWorkRework
		if err := json.Unmarshal(remoteWorkCall(t, m.b, worker.MCP, "get_rework", map[string]any{}).data(t), &handoff); err != nil || handoff.Target.TaskID != fresh.ID || handoff.ID == firstHandoff.ID {
			t.Fatal("读到兄弟交接", handoff, err)
		}
	}
	destination, err := m.b.store.SaveProject(Project{Name: "Unreadable sentinel", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.b.store.db.Exec(`UPDATE sessions SET project_id=? WHERE id=?`, destination.ID, last.Conversation); err != nil {
		t.Fatal(err)
	}
	page := remoteReworkPage(t, m, f.submission.ID, 0)
	if len(page.Items) != 2 || page.Next == 0 {
		t.Fatal("不可读 sentinel 阻断返修第一页", page)
	}
	if human := f.review(t); len(human.Reworks.Items) != 2 || human.Reworks.Next != page.Next {
		t.Fatal("不可读 sentinel 阻断人工审阅", human.Reworks)
	}
	if !remoteWorkCall(t, m.a, m.config, "reworks", map[string]any{"submission_id": f.submission.ID, "after": page.Next}).Result.IsError {
		t.Fatal("实际投影仍必须拒绝不可读交接")
	}
	if _, err := m.b.store.db.Exec(`UPDATE sessions SET project_id=? WHERE id=?`, m.project, last.Conversation); err != nil {
		t.Fatal(err)
	}
	next := remoteReworkPage(t, m, f.submission.ID, page.Next)
	if len(next.Items) != 1 || next.Next != 0 || next.Items[0].ID == page.Items[1].ID {
		t.Fatal("返修下一页错误", next)
	}
	human := humanWorkResult[agentWorkReworkPage](t, f, agentWorkHumanRequest{Operation: "reworks", OriginChat: m.origin, SubmissionID: f.submission.ID, After: page.Next})
	if len(human.Items) != 1 || human.Items[0].ID != next.Items[0].ID {
		t.Fatal("人工与 MCP 返修分页不一致", human)
	}
	// 当前原登录撤销后，旧副本与旧来源票据都不能继续读取。
	if err := m.a.store.logout(m.identity.TokenHash); err != nil {
		t.Fatal(err)
	}
	if !remoteWorkCall(t, m.b, first.MCP, "get_rework", map[string]any{}).Result.IsError {
		t.Fatal("旧登录恢复了 Worker 返修权限")
	}
}
