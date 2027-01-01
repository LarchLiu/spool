package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func workOverviewForTest(t *testing.T, f workHumanFixture) agentWorkOverview {
	t.Helper()
	page := humanWorkResult[agentWorkOverviewPage](t, f, agentWorkHumanRequest{Operation: "overview", OriginChat: f.m.origin})
	if len(page.Items) != 1 || page.Next != 0 {
		t.Fatalf("工作总览分页不匹配：%+v", page)
	}
	return page.Items[0]
}

func requireOverviewAction(t *testing.T, o agentWorkOverview, kind, item string) agentWorkRequiredAction {
	t.Helper()
	for _, action := range o.RequiredActions {
		if action.Kind == kind && action.ItemID == item {
			return action
		}
	}
	t.Fatalf("总览遗漏 %s/%s 待办：%+v", kind, item, o)
	return agentWorkRequiredAction{}
}

func addOverviewItem(t *testing.T, m federationCodeModeFixture, work string, revision int, required bool, deliverable string) agentWorkItem {
	t.Helper()
	var item agentWorkItem
	if err := json.Unmarshal(callWorkTest(t, m, m.config, "save_item", map[string]any{"work_id": work, "spec_revision": revision, "agent": "codex", "required": required, "deliverable": deliverable}).data(t), &item); err != nil {
		t.Fatal(err)
	}
	return item
}

func TestWorkOverviewRuntimeContentionReturnsIncomplete(t *testing.T) {
	t.Parallel()
	for _, lock := range []string{"turn", "live"} {
		t.Run(lock, func(t *testing.T) {
			f := newWorkHumanFixture(t, true)
			snapshot := f.m.a.workOverviewLiveSnapshot(f.m.origin)
			mutex := &f.m.a.turnMu
			if lock == "live" {
				mutex = &f.m.a.liveMu
			}
			mutex.Lock()
			locked := true
			defer func() {
				if locked {
					mutex.Unlock()
				}
			}()
			type result struct {
				value any
				err   error
			}
			done := make(chan result, 1)
			go func() {
				value, err := f.m.a.humanWorkOperation(t.Context(), f.m.identity, f.m.origin, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
					spec, err := readWorkSpec(t.Context(), tx, scope, f.candidate.WorkID, 0)
					if err != nil {
						return nil, err
					}
					return f.m.a.projectWorkOverview(t.Context(), tx, scope, spec, snapshot)
				})
				done <- result{value, err}
			}()
			select {
			case got := <-done:
				if got.err != nil {
					t.Fatal(got.err)
				}
				o := got.value.(agentWorkOverview)
				if o.Complete || !slices.ContainsFunc(o.RequiredActions, func(a agentWorkRequiredAction) bool { return a.Kind == "unknown" }) {
					t.Fatalf("runtime contention claimed a complete overview: %+v", o)
				}
			case <-time.After(3 * time.Second):
				mutex.Unlock()
				locked = false
				<-done // 先结束 owned 查询，再清理 fixture。
				t.Fatal("overview waited for a runtime lock while holding the sole database connection")
			}
		})
	}
}

func TestWorkOverviewReplacedSubmissionIsNotAwaitingReview(t *testing.T) {
	t.Parallel()
	f := newWorkDelegationFixture(t)
	_, first := f.authorize(t)
	worker := f.worker(t)
	sessionFileGit(t, worker.WorkingDirectory, "init", "-b", "overview-replacement")
	writeSessionFile(t, worker.WorkingDirectory, "artifact.txt", "original candidate")
	sessionFileGit(t, worker.WorkingDirectory, "add", ".")
	sessionFileGit(t, worker.WorkingDirectory, "commit", "-m", "original candidate")
	f.runner.advance <- struct{}{}
	f.m.execute(t, "task", map[string]any{"server": "local", "task_id": first.ID, "wait_seconds": 3}, nil).data(t)
	ref := agentWorkExecutionRef{Server: "local", TaskID: first.ID, TurnID: first.TurnID}
	f.candidate = captureCandidateForTest(t, f.m, agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "git_commit", Commit: sessionFileGit(t, worker.WorkingDirectory, "rev-parse", "HEAD")})
	f.submission = submitCandidateForTest(t, f.m, f.candidate, readyCandidateReport(t, f.m, f.candidate), chatmodel.NewID())
	requireOverviewAction(t, workOverviewForTest(t, f.workHumanFixture), "awaiting_review", f.item.ItemID)
	var second remoteAgentMCPTask
	if err := json.Unmarshal(f.m.execute(t, "delegate", f.args(), nil).data(t), &second); err != nil {
		t.Fatal(err)
	}
	f.worker(t)
	f.runner.advance <- struct{}{}
	f.m.execute(t, "task", map[string]any{"server": "local", "task_id": second.ID, "wait_seconds": 3}, nil).data(t)
	callWorkTest(t, f.m, f.m.config, "replace_execution", agentWorkReplaceInput{Source: ref, Target: agentWorkExecutionRef{Server: "local", TaskID: second.ID, TurnID: second.TurnID}, Reason: "Review the later execution instead"}).data(t)
	if current := f.review(t).Review; current.Current || !current.ReportCurrent || current.ExecutionStatus != "completed" {
		t.Fatalf("fixture did not retain a ready but replaced submission: %+v", current)
	}
	o := workOverviewForTest(t, f.workHumanFixture)
	if o.Counters["awaiting_review"] != 0 || slices.ContainsFunc(o.RequiredActions, func(a agentWorkRequiredAction) bool { return a.Kind == "awaiting_review" }) {
		t.Fatalf("expired submission still invites acceptance: %+v", o)
	}
}

func TestWorkOverviewReplacedQuestionAfterAcceptance(t *testing.T) {
	f := newWorkDelegationFixture(t)
	_, first := f.authorize(t)
	worker := f.worker(t)
	var question agentAttention
	ask := agentAttentionAsk{RequestID: chatmodel.NewID(), Question: "Which input?", Recipient: attentionUser}
	if err := json.Unmarshal(codeModeResultData(t, testCodeModeCapability(t.Context(), f.m.a, worker.MCP, "attention.ask", mustJSON(t, ask))), &question); err != nil {
		t.Fatal(err)
	}
	target := agentAttentionTarget{ID: question.ID, TaskID: question.TaskID, TurnID: question.TurnID}
	if _, err := f.m.a.respondAgentAttention(t.Context(), f.m.identity, f.m.origin, nil, agentAttentionRespond{Server: "local", agentAttentionTarget: target, Return: true}); err != nil {
		t.Fatal(err)
	}
	f.runner.advance <- struct{}{}
	f.m.execute(t, "task", map[string]any{"server": "local", "task_id": first.ID, "wait_seconds": 3}, nil).data(t)
	requireOverviewAction(t, workOverviewForTest(t, f.workHumanFixture), "blocked", f.item.ItemID)
	var second remoteAgentMCPTask
	if err := json.Unmarshal(f.m.execute(t, "delegate", f.args(), nil).data(t), &second); err != nil {
		t.Fatal(err)
	}
	worker = f.worker(t)
	sessionFileGit(t, worker.WorkingDirectory, "init", "-b", "overview-replacement")
	writeSessionFile(t, worker.WorkingDirectory, "artifact.txt", "new candidate")
	sessionFileGit(t, worker.WorkingDirectory, "add", ".")
	sessionFileGit(t, worker.WorkingDirectory, "commit", "-m", "new candidate")
	f.runner.advance <- struct{}{}
	f.m.execute(t, "task", map[string]any{"server": "local", "task_id": second.ID, "wait_seconds": 3}, nil).data(t)
	old := agentWorkExecutionRef{Server: "local", TaskID: first.ID, TurnID: first.TurnID}
	ref := agentWorkExecutionRef{Server: "local", TaskID: second.ID, TurnID: second.TurnID}
	callWorkTest(t, f.m, f.m.config, "replace_execution", agentWorkReplaceInput{Source: old, Target: ref, Reason: "Review the later execution instead"}).data(t)
	f.candidate = captureCandidateForTest(t, f.m, agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "git_commit", Commit: sessionFileGit(t, worker.WorkingDirectory, "rev-parse", "HEAD")})
	f.submission = submitCandidateForTest(t, f.m, f.candidate, readyCandidateReport(t, f.m, f.candidate), chatmodel.NewID())
	recoveryAcceptanceForTest(t, f.workHumanFixture, false)
	d := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
	if d.Overview.PrimaryStage != "done" || len(d.Overview.RequiredActions) != 0 || len(d.Questions) != 0 || len(d.Retained) != 1 {
		t.Fatal("replaced question still blocks accepted work", d.Overview, d.Questions)
	}
}

func TestWorkOverviewHistoricalReworkDoesNotHideNewRejection(t *testing.T) {
	t.Parallel()
	f, rejection := rejectedReworkFixture(t)
	task := reworkTask(t, f, reworkArgs(rejection), allowFederationCodeMode)
	f.worker(t)
	f.runner.advance <- struct{}{}
	f.m.execute(t, "task", map[string]any{"server": "local", "task_id": task.ID, "wait_seconds": 3}, nil).data(t)
	if o := workOverviewForTest(t, f.workHumanFixture); slices.ContainsFunc(o.RequiredActions, func(a agentWorkRequiredAction) bool { return a.Kind == "rework_required" }) {
		t.Fatalf("current rework did not replace the launch obligation: %+v", o)
	}
	in := f.decision(f.review(t).Review, "reject")
	in.Reason = "The completed rework did not correct the missing line"
	newRejection := humanWorkResult[agentWorkAcceptance](t, f.workHumanFixture, in)
	if newRejection.ID == rejection.ID {
		t.Fatal("fixture reused the old rejection")
	}
	requireOverviewAction(t, workOverviewForTest(t, f.workHumanFixture), "rework_required", f.item.ItemID)
}

func TestWorkOverviewAcceptanceAndLateFailure(t *testing.T) {
	t.Parallel()
	for _, immutable := range []bool{false, true} {
		t.Run(map[bool]string{false: "风险接受", true: "普通接受"}[immutable], func(t *testing.T) {
			f := newWorkHumanFixture(t, immutable)
			before := workOverviewForTest(t, f)
			if !before.Complete || before.PrimaryStage != "awaiting_review" || before.Counters["working"] != 0 || len(before.Items) != 1 || before.Items[0].SubmissionID != f.submission.ID {
				t.Fatalf("稳定自身候选被误投影为仍在实施：%+v", before)
			}
			if again := workOverviewForTest(t, f); again.FactsVersion != before.FactsVersion {
				t.Fatal("只读刷新改变同一事实版本")
			}
			humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
			decision := "accept"
			if !immutable {
				decision = "accept_unverified"
			}
			humanWorkResult[agentWorkAcceptance](t, f, f.decision(f.review(t).Review, decision))
			accepted := workOverviewForTest(t, f)
			if accepted.PrimaryStage != "done" || accepted.Items[0].Stage != "done" || len(accepted.RequiredActions) != 0 || accepted.Counters["done"] != 1 || accepted.Counters["unverified"] != map[bool]int{false: 1, true: 0}[immutable] {
				t.Fatalf("接受投影或风险标记错误：%+v", accepted)
			}
			parentCandidateReport(t, f.m, f.candidate.Request.Execution, agentWorkReportContent{Status: "failed", Reason: "Late failure"})
			failed := workOverviewForTest(t, f)
			if failed.PrimaryStage == "done" || failed.PrimaryStage == "no_work" || failed.Counters["failed"] == 0 || failed.Counters["awaiting_review"] != 0 {
				t.Fatalf("迟到失败被旧接受或 ready 掩盖：%+v", failed)
			}
			requireOverviewAction(t, failed, "failed", f.candidate.ItemID)
		})
	}
}

func TestWorkOverviewAcceptedParentDoesNotHideHealthyWorker(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, true)
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	f.m.a.runner = runner
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancel()
		f.m.a.turnMu.Lock()
		delete(f.m.a.activeTurns, f.m.origin)
		f.m.a.turnMu.Unlock()
	})
	f.m.a.turnMu.Lock()
	if f.m.a.activeTurns == nil {
		f.m.a.activeTurns = map[string]*turnControl{}
	}
	f.m.a.activeTurns[f.m.origin] = &turnControl{id: f.m.turn, ctx: ctx, cancel: cancel}
	f.m.a.turnMu.Unlock()
	args := map[string]any{"server": "local", "project": f.m.project, "agent": "codex", "message": "Inspect remaining work", "request_id": chatmodel.NewID(), "work": f.candidate.agentWorkAssignmentRef}
	f.m.execute(t, "delegate", args, allowFederationCodeMode).data(t)
	select {
	case <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("健康 Worker 未开始")
	}
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	humanWorkResult[agentWorkAcceptance](t, f, f.decision(f.review(t).Review, "accept"))
	o := workOverviewForTest(t, f)
	if o.PrimaryStage != "working" || o.Items[0].Stage != "working" || o.Counters["working"] != 1 {
		t.Fatalf("自身接受隐藏了另一实际活动执行：%+v", o)
	}
}

func TestWorkOverviewPartialAcceptanceCannotHideUnknownItem(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, true)
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	f.m.a.runner = runner
	other := addOverviewItem(t, f.m, f.candidate.WorkID, f.candidate.SpecRevision, true, "Another required item")
	var task remoteAgentMCPTask
	args := map[string]any{"server": "local", "project": f.m.project, "agent": "codex", "message": "Inspect required item", "request_id": chatmodel.NewID(), "work": other.agentWorkAssignmentRef}
	if err := json.Unmarshal(f.m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	select {
	case <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("Worker 未开始")
	}
	runner.advance <- struct{}{}
	f.m.execute(t, "task", map[string]any{"server": "local", "task_id": task.ID, "wait_seconds": 3}, nil).data(t)
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	humanWorkResult[agentWorkAcceptance](t, f, f.decision(f.review(t).Review, "accept"))
	o := workOverviewForTest(t, f)
	if o.PrimaryStage != "unknown" || o.Counters["done"] != 1 || o.Counters["unknown"] == 0 || o.Counters["required_items"] != 2 {
		t.Fatalf("部分接受掩盖另一必需项缺失候选/报告的未知状态：%+v", o)
	}
	requireOverviewAction(t, o, "unknown", other.ItemID)
}

func TestWorkOverviewNoWorkRequiresAcceptance(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, true)
	report := parentCandidateReport(t, f.m, f.candidate.Request.Execution, agentWorkReportContent{Status: "no_work", Reason: "Already covered", Evidence: "Pinned evidence"})
	f.submission = submitCandidateForTest(t, f.m, f.candidate, report, chatmodel.NewID())
	if o := workOverviewForTest(t, f); o.PrimaryStage != "awaiting_review" {
		t.Fatalf("no_work 声明提前收尾：%+v", o)
	}
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	humanWorkResult[agentWorkAcceptance](t, f, f.decision(f.review(t).Review, "accept"))
	if o := workOverviewForTest(t, f); o.PrimaryStage != "no_work" || o.Counters["no_work"] != 1 || len(o.RequiredActions) != 0 {
		t.Fatalf("已核实无工作投影错误：%+v", o)
	}
}

func TestWorkOverviewCurrentRevisionAndCompleteAccounting(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, true)
	ids := []string{f.candidate.ItemID}
	for i := 0; i < 33; i++ {
		item := addOverviewItem(t, f.m, f.candidate.WorkID, f.candidate.SpecRevision, true, "Independent required item")
		ids = append(ids, item.ItemID)
	}
	addOverviewItem(t, f.m, f.candidate.WorkID, f.candidate.SpecRevision, false, "Optional item")
	o := workOverviewForTest(t, f)
	if !o.Complete || o.Counters["required_items"] != 34 || o.Counters["total_items"] != 35 || o.Counters["unassigned"] != 33 || len(o.Items) != 35 || o.PrimaryStage != "awaiting_review" {
		t.Fatalf("总览把第一页或可选项目误作完整工作：%+v", o)
	}
	for _, id := range ids[1:] {
		requireOverviewAction(t, o, "unassigned", id)
	}
	var spec agentWorkSpec
	if err := json.Unmarshal(callWorkTest(t, f.m, f.m.config, "save_spec", map[string]any{"work_id": f.candidate.WorkID, "revision": f.candidate.SpecRevision, "goal": "Revised goal", "scope": "Same project", "acceptance": "New acceptance"}).data(t), &spec); err != nil {
		t.Fatal(err)
	}
	updated := workOverviewForTest(t, f)
	if updated.SpecRevision != spec.Revision || updated.PrimaryStage != "unassigned" || updated.Counters["total_items"] != 0 || len(updated.Items) != 0 {
		t.Fatalf("新说明继承了旧候选/项目阶段：%+v", updated)
	}
}

func TestWorkOverviewBudgetsKeepKnownResponsibilities(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"正文预算", "项目预算"} {
		t.Run(scenario, func(t *testing.T) {
			f := newWorkHumanFixture(t, true)
			parentCandidateReport(t, f.m, f.candidate.Request.Execution, agentWorkReportContent{Status: "failed", Reason: "Known failure"})
			count, deliverable := 40, strings.Repeat("x", 1000)
			if scenario == "项目预算" {
				count, deliverable = 260, "Bounded item"
			}
			for i := 0; i < count; i++ {
				addOverviewItem(t, f.m, f.candidate.WorkID, f.candidate.SpecRevision, true, deliverable)
			}
			o := workOverviewForTest(t, f)
			body, _ := json.Marshal(o)
			if o.Complete || len(body) > workOverviewByteLimit || o.Counters["total_items"] != count+1 || o.Counters["required_items"] != count+1 || o.PrimaryStage == "done" || o.PrimaryStage == "no_work" {
				t.Fatalf("超预算伪造完整计数/收尾：%d %+v", len(body), o)
			}
			// 正文预算不能删除已读取的失败责任；项目预算明确不声称已读全部候选。
			if scenario == "正文预算" {
				requireOverviewAction(t, o, "failed", f.candidate.ItemID)
				if o.PrimaryStage != "failed" {
					t.Fatalf("缩减正文隐藏已知优先级：%+v", o)
				}
			}
		})
	}
}

func TestWorkOverviewHTTPAndMCPReadContracts(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, false)
	list := humanWorkResult[struct {
		Overview bool `json:"work_overview"`
	}](t, f, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "list"})
	if !list.Overview {
		t.Fatal("首页未协商总览支持")
	}
	var mcp agentWorkOverviewPage
	if err := json.Unmarshal(callWorkTest(t, f.m, f.m.config, "overview", map[string]any{}).data(t), &mcp); err != nil || len(mcp.Items) != 1 {
		t.Fatalf("MCP 总览读取失败：%+v %v", mcp, err)
	}
	httpOverview := workOverviewForTest(t, f)
	if mcp.Items[0].FactsVersion != httpOverview.FactsVersion || mcp.Items[0].PrimaryStage != httpOverview.PrimaryStage {
		t.Fatal("HTTP 和 MCP 使用了不同事实投影")
	}
	for _, input := range []any{
		map[string]any{"origin_chat": f.m.origin, "operation": "overview", "unknown": true},
		agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "overview", AcceptRisk: true},
		agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "overview", SubmissionID: f.submission.ID},
	} {
		requireHumanWorkDenied(t, f, input)
	}
	if w := f.request(agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "overview"}, false); w.Code != http.StatusForbidden {
		t.Fatal("只读总览绕过 CSRF")
	}
	if !callWorkTest(t, f.m, f.m.config, "overview", map[string]any{"after": -1}).Result.IsError {
		t.Fatal("MCP 接受了错误分页游标")
	}
	var other agentWorkSpec
	if err := json.Unmarshal(callWorkTest(t, f.m, f.m.config, "save_spec", map[string]any{"goal": "Another work", "scope": "Same project", "acceptance": "Review", "input_excerpt": "Review the remote project"}).data(t), &other); err != nil {
		t.Fatal(err)
	}
	first := humanWorkResult[agentWorkOverviewPage](t, f, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "overview"})
	second := humanWorkResult[agentWorkOverviewPage](t, f, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "overview", After: first.Next})
	if first.Next == 0 || len(second.Items) != 1 || second.Items[0].WorkID != other.WorkID || second.Next != 0 {
		t.Fatalf("工作分页丢失或重复：%+v %+v", first, second)
	}
	if _, err := f.m.a.store.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, f.m.project, f.m.identity.User.ID); err != nil {
		t.Fatal(err)
	}
	requireHumanWorkDenied(t, f, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "overview"})
}

func TestWorkOverviewActualWaitingAndOldStopResponsibility(t *testing.T) {
	t.Parallel()
	f := newWorkDelegationFixture(t)
	// 受控父回合用于真实委派准入；清理先移除控制记录，再由 fixture 关闭所有 Worker。
	ctx, cancel := context.WithCancel(t.Context())
	f.m.a.turnMu.Lock()
	if f.m.a.activeTurns == nil {
		f.m.a.activeTurns = map[string]*turnControl{}
	}
	f.m.a.activeTurns[f.m.origin] = &turnControl{id: f.m.turn, ctx: ctx, cancel: cancel}
	f.m.a.turnMu.Unlock()
	t.Cleanup(func() {
		cancel()
		f.m.a.turnMu.Lock()
		delete(f.m.a.activeTurns, f.m.origin)
		f.m.a.turnMu.Unlock()
	})
	_, task := f.authorize(t)
	worker := f.worker(t)
	remoteWorkCall(t, f.m.a, worker.MCP, "submit_report", agentWorkReportContent{Status: "waiting", Reason: "Await exact question"}).data(t)
	var question agentAttention
	if err := json.Unmarshal(codeModeResultData(t, testCodeModeCapability(t.Context(), f.m.a, worker.MCP, "attention.ask", mustJSON(t, map[string]any{"request_id": chatmodel.NewID(), "question": "Which input should I use?", "recipient": attentionUser, "wait": true}))), &question); err != nil {
		t.Fatal(err)
	}
	declared := workOverviewForTest(t, f.workHumanFixture)
	if declared.Counters["waiting"] != 0 || declared.Counters["working"] != 1 || requireOverviewAction(t, declared, "awaiting_answer", f.item.ItemID).Owner != "user" {
		t.Fatalf("模型 Wait 声明冒充实际让出：%+v", declared)
	}
	f.runner.advance <- struct{}{}
	deadline := time.Now().Add(3 * time.Second)
	for {
		f.m.a.liveMu.Lock()
		waiting := f.m.a.workWaiting[worker.ChatID] == worker.TurnID
		f.m.a.liveMu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("宿主没有进入真实等待")
		}
		time.Sleep(5 * time.Millisecond)
	}
	observed := workOverviewForTest(t, f.workHumanFixture)
	if observed.Counters["waiting"] != 1 || observed.Counters["working"] != 0 || observed.PrimaryStage != "awaiting_answer" {
		t.Fatalf("实际等待被笼统 running 掩盖：%+v", observed)
	}
	f.m.a.agentMCP.mu.Lock()
	grant := *f.m.a.agentMCP.grants[tokenHash(f.m.config.Token)]
	f.m.a.agentMCP.mu.Unlock()
	ref := agentTaskPeerRef{Server: localAgentServer, TaskID: task.ID}
	owner := agentDelegationOwnedTask{grant: grant, turn: task.TurnID}
	if _, err := f.m.a.store.requestDelegationStop(ref, owner, "owned-stop"); err != nil {
		t.Fatal(err)
	}
	if err := f.m.a.store.recordDelegationStop(ref, owner, "owned-stop", "unconfirmed", "Unconfirmed cleanup"); err != nil {
		t.Fatal(err)
	}
	stopping := workOverviewForTest(t, f.workHumanFixture)
	action := requireOverviewAction(t, stopping, "cleanup_unconfirmed", f.item.ItemID)
	if stopping.PrimaryStage != "cleanup_unconfirmed" || action.TaskID != task.ID || action.TurnID != task.TurnID || stopping.Counters["awaiting_answer"] != 1 {
		t.Fatalf("停止责任或并存待答被隐藏：%+v", stopping)
	}
	// 新修订不承接旧项实施阶段，但仍承接确切旧执行的停止/未知责任。
	var spec agentWorkSpec
	if err := json.Unmarshal(callWorkTest(t, f.m, f.m.config, "save_spec", map[string]any{"work_id": f.item.WorkID, "revision": f.item.SpecRevision, "goal": "New plan", "scope": "Same project", "acceptance": "New criteria"}).data(t), &spec); err != nil {
		t.Fatal(err)
	}
	f.m.a.turnMu.Lock()
	delete(f.m.a.activeTurns, f.m.origin)
	f.m.a.turnMu.Unlock()
	old := workOverviewForTest(t, f.workHumanFixture)
	if old.PrimaryStage != "cleanup_unconfirmed" || old.SpecRevision != spec.Revision || old.Counters["working"] != 0 || !slices.ContainsFunc(old.RequiredActions, func(a agentWorkRequiredAction) bool {
		return a.Kind == "unreachable" && a.TaskID == task.ID && a.TurnID == task.TurnID
	}) {
		t.Fatalf("旧执行责任随计划/父回合消失：%+v", old)
	}
}

func TestWorkOverviewRemoteWaitingRequiresConfirmedCondition(t *testing.T) {
	m, worker, request, runner := startAttentionExecution(t, true)
	grant := delegationTestGrant(worker, request.MCP)
	value, err := worker.callCodeModeCapability(t.Context(), grant, "attention.ask", mustJSON(t, agentAttentionAsk{RequestID: chatmodel.NewID(), Question: "Which input should I use?", Recipient: attentionUser, Wait: true}))
	if err != nil {
		t.Fatal(err)
	}
	question := value.(agentAttention)
	nextCalls := make(chan int, 2)
	release := make(chan struct{}, 2)
	t.Cleanup(func() { close(release) })
	dial := worker.federationDial
	worker.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		var message federationMessage
		if json.Unmarshal(body, &message) == nil && message.Agent != nil && message.Agent.Attention != nil && message.Agent.Attention.Operation == "next" {
			select {
			case nextCalls <- message.Agent.Wait:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return dial(ctx, peer, body)
	}
	readWaiting := func() bool {
		t.Helper()
		body, err := m.a.remoteAgentAuthorized(t.Context(), m.identity, m.origin, "", remoteAgentOperation{Server: m.peer, singleTaskRead: true, federationAgentPayload: federationAgentPayload{Operation: "task", TaskID: grant.messageTask.task}}, nil)
		var task remoteAgentTask
		if err != nil || json.Unmarshal(body, &task) != nil || task.ID != grant.messageTask.task || task.TurnID != request.TurnID {
			t.Fatalf("读取精确远端执行失败：%s %v", body, err)
		}
		return task.ExecutionWaiting
	}
	runner.advance <- struct{}{}
	if wait := waitDelegationSignal(t, nextCalls); wait != 0 || readWaiting() {
		t.Fatalf("初次核查等待条件冒充了实际等待：wait=%d", wait)
	}
	release <- struct{}{}
	if wait := waitDelegationSignal(t, nextCalls); wait <= 0 || !readWaiting() {
		t.Fatalf("已核实的真实等待没有输出宿主事实：wait=%d", wait)
	}
	if _, err := m.a.respondAgentAttention(t.Context(), m.identity, m.origin, nil, agentAttentionRespond{Server: m.peer, agentAttentionTarget: agentAttentionTarget{ID: question.ID, TaskID: question.TaskID, TurnID: question.TurnID}, Text: "Use the existing input"}); err != nil {
		t.Fatal(err)
	}
	release <- struct{}{}
	deadline := time.Now().Add(3 * time.Second)
	for readWaiting() {
		if time.Now().After(deadline) {
			t.Fatal("离开真实等待后仍保留旧运行时事实")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestWorkOverviewNewReworkAndParallelApprovals(t *testing.T) {
	t.Parallel()
	f, rejection := rejectedReworkFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancel()
		f.m.a.turnMu.Lock()
		delete(f.m.a.activeTurns, f.m.origin)
		f.m.a.turnMu.Unlock()
	})
	f.m.a.turnMu.Lock()
	if f.m.a.activeTurns == nil {
		f.m.a.activeTurns = map[string]*turnControl{}
	}
	f.m.a.activeTurns[f.m.origin] = &turnControl{id: f.m.turn, ctx: ctx, cancel: cancel}
	f.m.a.turnMu.Unlock()
	before := workOverviewForTest(t, f.workHumanFixture)
	requireOverviewAction(t, before, "rework_required", f.item.ItemID)
	task := reworkTask(t, f, reworkArgs(rejection), allowFederationCodeMode)
	worker := f.worker(t)
	after := workOverviewForTest(t, f.workHumanFixture)
	if slices.ContainsFunc(after.RequiredActions, func(a agentWorkRequiredAction) bool { return a.Kind == "rework_required" && a.ItemID == f.item.ItemID }) || after.Counters["working"] != 1 || after.Counters["failed"] == 0 {
		t.Fatalf("新返修执行仍提示重新发起返修，或清除了旧失败：%+v", after)
	}
	// 模拟原生桥已提供的待审快照，不批准操作或改写任务终态。
	for _, owner := range []string{"human", "parent"} {
		f.m.a.liveMu.Lock()
		turn := f.m.a.live[worker.ChatID]
		turn.PendingApproval = &chatmodel.ApprovalRequest{ID: chatmodel.NewID(), ReviewState: owner}
		f.m.a.live[worker.ChatID] = turn
		f.m.a.liveMu.Unlock()
		o := workOverviewForTest(t, f.workHumanFixture)
		stage := "awaiting_approval"
		if owner == "parent" {
			stage = "parent_reviewing"
		}
		action := requireOverviewAction(t, o, stage, f.item.ItemID)
		if o.PrimaryStage != stage || o.Counters["failed"] == 0 || action.TaskID != task.ID || action.TurnID != task.TurnID {
			t.Fatalf("审批隐藏并存失败/精确引用：%+v", o)
		}
	}
	f.m.a.liveMu.Lock()
	turn := f.m.a.live[worker.ChatID]
	turn.PendingApproval = nil
	f.m.a.live[worker.ChatID] = turn
	f.m.a.liveMu.Unlock()
}

func TestWorkOverviewRemoteReadFailureKeepsOwnership(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"失联", "目标撤权"} {
		t.Run(scenario, func(t *testing.T) {
			m, in, _, directory := remoteCandidateFixture(t)
			candidate := captureCandidateForTest(t, m, in)
			var reports struct {
				Items []agentWorkReport `json:"items"`
			}
			if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "reports", map[string]any{"server": m.peer, "task_id": in.Execution.TaskID, "turn_id": in.Execution.TurnID}).data(t), &reports); err != nil || len(reports.Items) != 1 {
				t.Fatalf("缺少真实远端报告：%+v %v", reports, err)
			}
			submission := submitCandidateForTest(t, m, candidate, reports.Items[0], chatmodel.NewID())
			token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
			if err != nil {
				t.Fatal(err)
			}
			m.identity = identity
			f := workHumanFixture{m: m, token: token, candidate: candidate, submission: submission, directory: directory}
			if o := workOverviewForTest(t, f); o.PrimaryStage != "awaiting_review" {
				t.Fatalf("可读取远端候选未投影待验收：%+v", o)
			}
			if scenario == "目标撤权" {
				if _, err := m.b.store.db.Exec(`DELETE FROM project_members WHERE project_id=?`, m.project); err != nil {
					t.Fatal(err)
				}
			} else {
				m.a.federationDial = func(context.Context, FederationPeer, []byte) ([]byte, error) { return nil, context.DeadlineExceeded }
			}
			o := workOverviewForTest(t, f)
			if o.PrimaryStage != "unreachable" || o.Counters["done"] != 0 || o.Counters["awaiting_review"] != 0 {
				t.Fatalf("旧 completed 掩盖远端失权/失联：%+v", o)
			}
			action := requireOverviewAction(t, o, "unreachable", candidate.ItemID)
			if action.Owner != "user" || !slices.ContainsFunc(o.RequiredActions, func(a agentWorkRequiredAction) bool {
				return a.Server == m.peer && a.TaskID == in.Execution.TaskID && a.TurnID == in.Execution.TurnID
			}) {
				t.Fatalf("失权后丢失原执行核查责任：%+v", o)
			}
			body, _ := json.Marshal(o)
			if strings.Contains(string(body), directory) || strings.Contains(string(body), "original remote artifact") || o.Items[0].CandidateID != "" {
				t.Fatal("失权后暴露远端候选正文或路径")
			}
		})
	}
}

func TestWorkOverviewStagePrecedenceDoesNotHideActions(t *testing.T) {
	o := agentWorkOverview{Counters: map[string]int{}}
	for _, stage := range workOverviewStages[:15] {
		o.action(agentWorkRequiredAction{Kind: stage, Owner: "user", ItemID: stage})
	}
	if workOverviewStage(o.Counters) != "cleanup_unconfirmed" || len(o.RequiredActions) != 15 {
		t.Fatalf("顶部阶段删除了低优先级待办：%+v", o)
	}
	for i, stage := range workOverviewStages {
		facts := map[string]int{}
		for _, other := range workOverviewStages[i:] {
			facts[other] = 1
		}
		if got := workOverviewStage(facts); got != stage {
			t.Fatalf("阶段优先级 %s 错误：%s", stage, got)
		}
	}
}
