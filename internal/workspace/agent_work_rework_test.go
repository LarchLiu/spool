package workspace

import (
	"encoding/json"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func rejectedReworkFixture(t *testing.T) (workDelegationFixture, agentWorkAcceptance) {
	t.Helper()
	f := newWorkDelegationFixture(t)
	project, err := f.m.a.store.Project(f.m.project)
	if err != nil {
		t.Fatal(err)
	}
	sessionFileGit(t, project.Path, "init", "-b", "rework-fixture")
	_, task := f.authorize(t)
	worker := f.worker(t)
	writeSessionFile(t, worker.WorkingDirectory, "artifact.txt", "original")
	sessionFileGit(t, worker.WorkingDirectory, "add", ".")
	sessionFileGit(t, worker.WorkingDirectory, "commit", "-m", "original")
	f.runner.advance <- struct{}{}
	f.m.execute(t, "task", map[string]any{"server": "local", "task_id": task.ID, "wait_seconds": 3}, nil).data(t)
	ref := agentWorkExecutionRef{Server: "local", TaskID: task.ID, TurnID: task.TurnID}
	f.candidate = captureCandidateForTest(t, f.m, agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "git_commit", Commit: sessionFileGit(t, worker.WorkingDirectory, "rev-parse", "HEAD")})
	f.submission = submitCandidateForTest(t, f.m, f.candidate, readyCandidateReport(t, f.m, f.candidate), chatmodel.NewID())
	humanWorkResult[agentWorkHumanChecks](t, f.workHumanFixture, f.confirmation(f.review(t).Review.Version, "failed"))
	parentCandidateReport(t, f.m, ref, agentWorkReportContent{Status: "failed", Reason: "Missing correction"})
	in := f.decision(f.review(t).Review, "reject")
	in.Reason = "Correct the missing line; keep the original scope"
	return f, humanWorkResult[agentWorkAcceptance](t, f.workHumanFixture, in)
}

func reworkArgs(rejection agentWorkAcceptance) agentWorkReworkInput {
	return agentWorkReworkInput{AcceptanceID: rejection.ID, RequestID: chatmodel.NewID(), Message: "Correct the rejected candidate within the original work scope"}
}

func reworkTask(t *testing.T, f workDelegationFixture, in agentWorkReworkInput, approve func(chatmodel.ApprovalRequest) bool) remoteAgentMCPTask {
	t.Helper()
	var task remoteAgentMCPTask
	if err := json.Unmarshal(f.m.executeCapability(t, "work.delegate_rework", in, approve).data(t), &task); err != nil {
		t.Fatal(err)
	}
	return task
}

func reworkPage(t *testing.T, f workDelegationFixture) agentWorkReworkPage {
	t.Helper()
	var page agentWorkReworkPage
	if err := json.Unmarshal(f.m.executeCapability(t, "work.reworks", map[string]any{"submission_id": f.submission.ID}, nil).data(t), &page); err != nil {
		t.Fatal(err)
	}
	return page
}

func TestWorkReworkExactHandoffAndAcceptance(t *testing.T) {
	t.Parallel()
	f, rejection := rejectedReworkFixture(t)
	original := f.candidate
	in := reworkArgs(rejection)
	f.m.direct = false // 代表路径使用真实 HTTP MCP/JavaScript；边界矩阵复用 dispatcher。
	task := reworkTask(t, f, in, func(request chatmodel.ApprovalRequest) bool {
		for _, text := range []string{rejection.ID, rejection.Request.Reason, original.ID, original.Head, rejection.Review.UnresolvedReportIDs[0], rejection.Review.Checks[0].EvidenceID, "smoke", "failed", "Rework handoff"} {
			if !strings.Contains(request.Detail, text) {
				t.Fatal("审批缺少返修范围", text, request.Detail)
			}
		}
		return true
	})
	worker := f.worker(t)
	if worker.TurnID != task.TurnID || !strings.Contains(worker.Prompt, "work.get_rework") {
		t.Fatal("返修未绑定新 Worker", worker.Prompt)
	}
	status, body := childTaskMessageRPC(t, worker.MCP, "execute", map[string]string{"code": `return await api.call("work.get_rework", {});`})
	var response federationCodeModeResponse
	if status != 200 || json.Unmarshal(body, &response) != nil {
		t.Fatal("Worker 返修读取失败", status, string(body))
	}
	var handoff agentWorkRework
	if err := json.Unmarshal(response.data(t), &handoff); err != nil || handoff.Cause.AcceptanceID != rejection.ID || handoff.Cause.Execution.key() != original.Request.Execution.key() || handoff.Target.TaskID != task.ID || handoff.Target.TurnID != task.TurnID || handoff.Cause.DecisionVersion != rejection.Request.ReviewVersion || handoff.Cause.Checks[0].Status != "failed" || handoff.Cause.Checks[0].EvidenceID == "" {
		t.Fatalf("未交付确切拒绝与证据: %+v %v", handoff, err)
	}
	f.m.direct = true
	if page := reworkPage(t, f); len(page.Items) != 1 || page.Items[0].Resolved || page.Items[0].ReplacementRecorded {
		t.Fatal("启动即清除了返修", page)
	}
	if retry := reworkTask(t, f, in, nil); retry.ID != task.ID {
		t.Fatal("重试重新启动")
	}
	changed := in
	changed.Message += " with expanded scope"
	if !f.m.executeCapability(t, "work.delegate_rework", changed, nil).Result.IsError {
		t.Fatal("同请求允许变更返修输入")
	}
	if f.page(t).Items[0].Uses != 1 {
		t.Fatal("返修借用了普通委派授权")
	}
	for _, field := range []string{"acceptance_id", "task_id", "turn_id"} {
		call := callWorkTest(t, f.m, worker.MCP, "get_rework", map[string]any{field: rejection.ID})
		if !call.Result.IsError {
			t.Fatal("Worker 选择了其他返修", field)
		}
	}
	writeSessionFile(t, worker.WorkingDirectory, "artifact.txt", "corrected")
	sessionFileGit(t, worker.WorkingDirectory, "add", ".")
	sessionFileGit(t, worker.WorkingDirectory, "commit", "-m", "corrected")
	f.runner.advance <- struct{}{}
	f.m.execute(t, "task", map[string]any{"server": "local", "task_id": task.ID, "wait_seconds": 3}, nil).data(t)
	fresh := agentWorkExecutionRef{Server: "local", TaskID: task.ID, TurnID: task.TurnID}
	f.candidate = captureCandidateForTest(t, f.m, agentWorkCandidateInput{Execution: fresh, RequestID: chatmodel.NewID(), Kind: "git_commit", Commit: sessionFileGit(t, worker.WorkingDirectory, "rev-parse", "HEAD")})
	f.submission = submitCandidateForTest(t, f.m, f.candidate, readyCandidateReport(t, f.m, f.candidate), chatmodel.NewID())
	if current := f.review(t); current.Review.Checks[0].Status != "missing" || current.Reworks.Items[0].Resolved {
		t.Fatal("新候选继承了旧检查或接受", current)
	}
	humanWorkResult[agentWorkHumanChecks](t, f.workHumanFixture, f.confirmation(f.review(t).Review.Version, "passed"))
	blocked := f.review(t).Review
	if blocked.OrdinaryEligible || blocked.UnresolvedReports != 1 {
		t.Fatal("返修隐藏旧失败", blocked)
	}
	requireHumanWorkDenied(t, f.workHumanFixture, f.decision(blocked, "accept"))
	callWorkTest(t, f.m, f.m.config, "replace_execution", agentWorkReplaceInput{Source: original.Request.Execution, Target: fresh, Reason: "Corrected the recorded rejection"}).data(t)
	if _, err := f.m.a.store.db.Exec(`UPDATE agent_delegation_executions SET stop_state='unconfirmed',stop_reason='Needs verification' WHERE task_id=? AND turn_id=?`, original.Request.Execution.TaskID, original.Request.Execution.TurnID); err != nil {
		t.Fatal(err)
	}
	if current := f.review(t); current.Review.HumanEligible || current.Reworks.Items[0].Resolved {
		t.Fatal("替代清除了旧停止责任", current)
	}
	requireHumanWorkDenied(t, f.workHumanFixture, f.decision(f.review(t).Review, "accept"))
	if _, err := f.m.a.store.db.Exec(`UPDATE agent_delegation_executions SET stop_state='confirmed',stop_reason='' WHERE task_id=? AND turn_id=?`, original.Request.Execution.TaskID, original.Request.Execution.TurnID); err != nil {
		t.Fatal(err)
	}
	if reworkPage(t, f).Items[0].Resolved {
		t.Fatal("替代即当成验收完成")
	}
	accepted := humanWorkResult[agentWorkAcceptance](t, f.workHumanFixture, f.decision(f.review(t).Review, "accept"))
	if !f.m.executeCapability(t, "work.delegate_rework", reworkArgs(accepted), nil).Result.IsError {
		t.Fatal("接受记录被用作返修理由")
	}
	if !f.m.executeCapability(t, "work.delegate_rework", reworkArgs(rejection), nil).Result.IsError {
		t.Fatal("已被新提交替代的拒绝复活")
	}
	current := f.review(t)
	if len(current.Reworks.Items) != 1 || !current.Reworks.Items[0].Resolved || !current.Reworks.Items[0].ReplacementRecorded || current.Reworks.Items[0].State != "accepted" || current.Reworks.Items[0].Cause.AcceptanceID != rejection.ID {
		t.Fatal("未按新候选的当前验收收尾", current.Reworks)
	}
	if retry := reworkTask(t, f, in, nil); retry.ID != task.ID || len(reworkPage(t, f).Items) != 1 {
		t.Fatal("旧拒绝过期后重试重放执行")
	}
	parentCandidateReport(t, f.m, fresh, agentWorkReportContent{Status: "failed", Reason: "Late verification failure"})
	if f.review(t).Reworks.Items[0].Resolved {
		t.Fatal("旧接受掩盖迟到失败")
	}
}

func TestWorkReworkAuthorizationAndBounds(t *testing.T) {
	t.Parallel()
	f, rejection := rejectedReworkFixture(t)
	in := reworkArgs(rejection)
	if !f.m.executeCapability(t, "work.delegate_rework", in, func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
		t.Fatal("普通临时授权豁免了新增返修范围")
	}
	if len(reworkPage(t, f).Items) != 0 {
		t.Fatal("拒绝审批仍记录实际返修")
	}
	for _, field := range []string{"server", "project", "work", "approval_id", "source", "candidate_id", "reason", "permission_mode"} {
		if !f.m.executeCapability(t, "work.delegate_rework", map[string]any{"acceptance_id": rejection.ID, "request_id": chatmodel.NewID(), "message": "Rework", "" + field: "forged"}, nil).Result.IsError {
			t.Fatal("允许伪造返修范围", field)
		}
	}
	other := newWorkDelegationFixture(t)
	if !other.m.executeCapability(t, "work.delegate_rework", in, nil).Result.IsError {
		t.Fatal("读取了另一个父聊天的拒绝")
	}
	large := in
	large.Context = strings.Repeat("x", 3500)
	if !f.m.executeCapability(t, "work.delegate_rework", large, nil).Result.IsError {
		t.Fatal("超出完整分享预算")
	}
	if !f.m.executeCapability(t, "work.delegate_rework", in, func(chatmodel.ApprovalRequest) bool {
		parentCandidateReport(t, f.m, f.candidate.Request.Execution, agentWorkReportContent{Status: "failed", Reason: "New fact during approval"})
		return true
	}).Result.IsError {
		t.Fatal("迟到批准接受了变化的返修依据")
	}
	if len(reworkPage(t, f).Items) != 0 {
		t.Fatal("失效准入保留了返修记录")
	}
	if !f.m.execute(t, "delegate", map[string]any{"server": "local", "project": f.m.project, "agent": "codex", "message": "Rework", "request_id": chatmodel.NewID(), "work": f.item.agentWorkAssignmentRef, "rework_acceptance_id": rejection.ID}, nil).Result.IsError {
		t.Fatal("普通旧委派接口静默接受新字段")
	}
}

func TestWorkReworkPaginationAndWorkerIsolation(t *testing.T) {
	t.Parallel()
	f, rejection := rejectedReworkFixture(t)
	var workers []agent.AgentRequest
	for i := 0; i < 3; i++ {
		reworkTask(t, f, reworkArgs(rejection), func(chatmodel.ApprovalRequest) bool { return true })
		workers = append(workers, f.worker(t))
	}
	page := reworkPage(t, f)
	if len(page.Items) != 2 || page.Next == 0 {
		t.Fatal("未保留分页返修", page)
	}
	var next agentWorkReworkPage
	if err := json.Unmarshal(f.m.executeCapability(t, "work.reworks", map[string]any{"submission_id": f.submission.ID, "after": page.Next}, nil).data(t), &next); err != nil || len(next.Items) != 1 || next.Next != 0 || next.Items[0].ID == page.Items[1].ID {
		t.Fatal("返修分页错误", next, err)
	}
	human := humanWorkResult[agentWorkReworkPage](t, f.workHumanFixture, agentWorkHumanRequest{Operation: "reworks", OriginChat: f.m.origin, SubmissionID: f.submission.ID, After: page.Next})
	if len(human.Items) != 1 || human.Items[0].ID != next.Items[0].ID {
		t.Fatal("人工与 MCP 分页不同", human)
	}
	for _, worker := range workers {
		var record agentWorkRework
		if err := json.Unmarshal(callWorkTest(t, f.m, worker.MCP, "get_rework", map[string]any{}).data(t), &record); err != nil || record.Target.TurnID != worker.TurnID {
			t.Fatal("Worker 读取了兄弟执行的返修", record, err)
		}
	}
}
