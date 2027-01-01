package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func recoveryDetailsForTest(t *testing.T, f workHumanFixture, work string, revision int) agentWorkRecoveryDetails {
	t.Helper()
	return humanWorkResult[agentWorkRecoveryDetails](t, f, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "details", WorkID: work, SpecRevision: revision})
}

func recoveryInputForTest(f workHumanFixture, d agentWorkRecoveryDetails, operation string) agentWorkHumanRequest {
	return agentWorkHumanRequest{OriginChat: f.m.origin, Operation: operation, WorkID: d.Spec.WorkID, SpecRevision: d.Spec.Revision, RecoveryVersion: d.RecoveryVersion, RequestID: chatmodel.NewID()}
}

func finishRecoveryParentForTest(t *testing.T, f workHumanFixture) {
	t.Helper()
	if err := f.m.a.store.FinishTurn(f.m.origin, f.m.turn, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	// 既有夹具只创建父回合事实；模拟普通执行退出时移除其内存展示快照。
	f.m.a.liveMu.Lock()
	delete(f.m.a.live, f.m.origin)
	f.m.a.liveMu.Unlock()
}

func recoveryRunnerForTest(t *testing.T, f workHumanFixture) *recoveryTurnRunner {
	t.Helper()
	runner := &recoveryTurnRunner{started: make(chan recoveryTurnRun, 4), release: make(chan struct{})}
	f.m.a.runner = runner
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(runner.release) }) })
	return runner
}

func reopenRecoveryFixtureForTest(t *testing.T, f workHumanFixture, runner agent.AgentRunner) workHumanFixture {
	t.Helper()
	root, sources := f.m.a.store.Root(), f.m.a.store.localSources
	if err := f.m.a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.m.a.store.Close(); err != nil {
		t.Fatal(err)
	}
	// 真实打开路径，不借 schema 模板或内存状态恢复工作事实；继续使用夹具来源，绝不读真实 home。
	store, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	store.localSources = sources
	f.m.a = NewApp(store, runner, "", "")
	t.Cleanup(func() { _ = f.m.a.Close() })
	return f
}

func requireRecoveryBlocker(t *testing.T, d agentWorkRecoveryDetails, task, turn string) {
	t.Helper()
	if d.CanContinue || !slices.ContainsFunc(d.Blockers, func(b agentWorkRequiredAction) bool { return b.TaskID == task && b.TurnID == turn }) {
		t.Fatalf("未保留精确旧执行门禁：%+v", d)
	}
}

func recoveryAcceptanceForTest(t *testing.T, f workHumanFixture, risk bool) agentWorkAcceptance {
	t.Helper()
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	decision := "accept"
	if risk {
		decision = "accept_unverified"
	}
	return humanWorkResult[agentWorkAcceptance](t, f, f.decision(f.review(t).Review, decision))
}

func TestWorkRecoveryRetainedSubmissionAndReceipt(t *testing.T) {
	for _, mode := range []string{"manual", "automatic", "other_work"} {
		t.Run(mode, func(t *testing.T) {
			f := newWorkHumanFixture(t, true)
			recoveryAcceptanceForTest(t, f, false)
			work := f.candidate.WorkID
			if mode == "other_work" {
				var spec agentWorkSpec
				if err := json.Unmarshal(callWorkTest(t, f.m, f.m.config, "save_spec", map[string]any{"goal": "Separate work", "scope": "Same chat", "acceptance": "Review", "input_excerpt": "Review the remote project"}).data(t), &spec); err != nil {
					t.Fatal(err)
				}
				work = spec.WorkID
			}
			second := addOverviewItem(t, f.m, work, 1, true, "Unfinished item")
			finishRecoveryParentForTest(t, f)
			runner := recoveryRunnerForTest(t, f)
			if mode == "automatic" {
				f.m = newFederationCodeModeFixture(t, f.m.remoteFixture)
				remoteWorkCall(t, f.m.a, f.m.config, "bind_parent", second.agentWorkAssignmentRef).data(t)
				d := recoveryDetailsForTest(t, f, work, 1)
				m := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, d)).Mandate
				finishWorkMandatePredecessorForTest(t, f, true)
				if err := f.m.a.processWorkMandateEvent(t.Context(), workMandateEventForTest(t, f, m.ID)); err != nil {
					t.Fatal(err)
				}
			} else {
				d := recoveryDetailsForTest(t, f, work, 1)
				humanWorkResult[agentWorkRecoveryResponse](t, f, recoveryInputForTest(f, d, "continue"))
			}
			run := waitRecoveryRun(t, runner)
			remoteWorkCall(t, f.m.a, run.request.MCP, "bind_parent", second.agentWorkAssignmentRef).data(t)
			in := f.submission.Request
			var prior agentWorkSubmission
			if err := json.Unmarshal(remoteWorkCall(t, f.m.a, run.request.MCP, "submit_candidate", in).data(t), &prior); err != nil || prior.ID != f.submission.ID {
				t.Fatal("lost idempotent receipt", err)
			}
			in.RequestID = chatmodel.NewID()
			if !remoteWorkCall(t, f.m.a, run.request.MCP, "submit_candidate", in).Result.IsError {
				t.Fatal("resubmitted a candidate outside the remaining work")
			}
			if d := recoveryDetailsForTest(t, f, f.candidate.WorkID, 1); len(d.Retained) != 1 || d.Retained[0].SubmissionID != f.submission.ID {
				t.Fatal("changed retained acceptance", d.Retained)
			}
		})
	}
}

func TestWorkRecoveryStaleCheckBeforeReceipt(t *testing.T) {
	f, item := newWorkMandateHTTPFixture(t)
	d := recoveryDetailsForTest(t, f, item.WorkID, 1)
	check := recoveryInputForTest(f, d, "check")
	pause := recoveryInputForTest(f, d, "pause")
	pause.Reason = "Changed from a second device"
	humanWorkResult[agentWorkRecoveryResponse](t, f, pause)
	response := f.request(check, true)
	var failure struct{ Code string }
	if response.Code != http.StatusConflict || json.Unmarshal(response.Body.Bytes(), &failure) != nil || failure.Code != "stale_work_check" {
		t.Fatal(response.Code, response.Body.String())
	}
	d = recoveryDetailsForTest(t, f, item.WorkID, 1)
	current := recoveryInputForTest(f, d, "check")
	result := humanWorkResult[agentWorkRecoveryResponse](t, f, current)
	if again := humanWorkResult[agentWorkRecoveryResponse](t, f, current); again.RecoveryID != result.RecoveryID || result.State != "checked" {
		t.Fatal("lost admitted check", again)
	}
}

func TestWorkRecoveryDetailsPersistPartialFactsAndLifecycle(t *testing.T) {
	for _, risk := range []bool{false, true} {
		t.Run(map[bool]string{false: "接受沿用", true: "风险沿用"}[risk], func(t *testing.T) {
			f := newWorkHumanFixture(t, !risk)
			accepted := recoveryAcceptanceForTest(t, f, risk)
			remaining := addOverviewItem(t, f.m, f.candidate.WorkID, f.candidate.SpecRevision, true, "尚未派工的必需项")
			optional := addOverviewItem(t, f.m, f.candidate.WorkID, f.candidate.SpecRevision, false, "可选项不自动继续")
			finishRecoveryParentForTest(t, f)
			d := recoveryDetailsForTest(t, f, f.candidate.WorkID, f.candidate.SpecRevision)
			if !d.Complete || !d.CanContinue || d.Lifecycle.State != "active" || len(d.Remaining) != 1 || d.Remaining[0].ItemID != remaining.ItemID || len(d.Retained) != 1 || d.Retained[0].SubmissionID != f.submission.ID || d.Retained[0].State != map[bool]string{false: "accepted", true: "accepted_unverified"}[risk] {
				t.Fatalf("恢复详情丢失部分接受/必需项/风险：%+v", d)
			}
			if slices.ContainsFunc(d.Remaining, func(i agentWorkItem) bool { return i.ItemID == optional.ItemID }) || d.Overview.Counters["unverified"] != map[bool]int{false: 0, true: 1}[risk] {
				t.Fatal("可选项或风险计数被错误归类", d)
			}
			pause := recoveryInputForTest(f, d, "pause")
			pause.Reason = "人工等待进一步输入"
			paused := humanWorkResult[agentWorkRecoveryResponse](t, f, pause)
			if paused.Details.Lifecycle.State != "paused" || paused.TurnID != "" || paused.Details.CanPause || paused.Details.Lifecycle.Reason != pause.Reason {
				t.Fatal("暂停冒充执行或未保存理由", paused)
			}
			runner := &fakeRunner{}
			f = reopenRecoveryFixtureForTest(t, f, runner)
			reopened := recoveryDetailsForTest(t, f, f.candidate.WorkID, f.candidate.SpecRevision)
			if reopened.Lifecycle != paused.Details.Lifecycle || !reflect.DeepEqual(reopened.Retained, d.Retained) || !reflect.DeepEqual(reopened.Remaining, d.Remaining) || !reopened.CanContinue || len(runner.requests) != 0 {
				t.Fatal("重开丢失事实或读取隐式运行", reopened)
			}
			if current := f.review(t); current.AcceptanceState != d.Retained[0].State || !strings.Contains(string(mustJSON(t, current.Decisions)), accepted.ID) {
				t.Fatal("生命周期覆盖了原验收", current)
			}
		})
	}
}

func TestWorkRecoveryDetailsBoundLargeFrozenContracts(t *testing.T) {
	for _, escaped := range []bool{false, true} {
		t.Run(map[bool]string{false: "checks", true: "escaped text"}[escaped], func(t *testing.T) {
			spec := agentWorkSpec{WorkID: chatmodel.NewID(), Revision: 1, Goal: "Large contract", Scope: "Current work", Acceptance: "All checks pass"}
			for i := 0; i < 8; i++ {
				check := agentWorkCheckRequirement{ID: chatmodel.NewID(), Description: "Frozen test", Sources: []string{"host_verified"}, Verifier: workJSTestVerifier, Test: &workJSTestSpec{Path: "test.js"}}
				for j := 0; j < 8; j++ {
					check.Test.Cases = append(check.Test.Cases, workJSTestCase{Input: strings.Repeat(string(rune('a'+j)), 512), Expected: strings.Repeat("b", 512)})
				}
				if !check.Test.valid() {
					t.Fatal("fixture exceeds the permitted test contract")
				}
				spec.RequiredChecks = append(spec.RequiredChecks, check)
			}
			if escaped {
				spec.RequiredChecks = nil
				spec.Goal, spec.Scope, spec.Acceptance, spec.Input = strings.Repeat("<", 2048), strings.Repeat("<", 1024), strings.Repeat("<", 1024), strings.Repeat("<", 2048)
			}
			before := string(mustJSON(t, spec))
			d := agentWorkRecoveryDetails{Spec: spec, Overview: agentWorkOverview{Goal: spec.Goal, Complete: true}, Lifecycle: agentWorkLifecycle{State: "active", Version: 1}, RecoveryVersion: "untruncated-facts", Complete: true, CanContinue: true}
			if len(mustJSON(t, d)) <= workRecoveryDetailLimit {
				t.Fatal("fixture is not oversized")
			}
			boundWorkRecoveryDetails(&d)
			if len(mustJSON(t, d)) > workRecoveryDetailLimit || d.Complete || d.CanContinue || d.Overview.Complete || d.ReadOnlyReason != "facts_incomplete" || d.RecoveryVersion != "untruncated-facts" {
				t.Fatal("oversized contract did not become a bounded read-only projection")
			}
			if string(mustJSON(t, spec)) != before {
				t.Fatal("bounding modified the frozen source contract")
			}
		})
	}
}

func TestWorkRecoveryRecordsCascadeWithOrigin(t *testing.T) {
	f := newWorkHumanFixture(t, true)
	finishRecoveryParentForTest(t, f)
	d := recoveryDetailsForTest(t, f, f.candidate.WorkID, f.candidate.SpecRevision)
	pause := recoveryInputForTest(f, d, "pause")
	pause.Reason = "Private recovery context"
	humanWorkResult[agentWorkRecoveryResponse](t, f, pause)
	if _, err := f.m.a.store.db.Exec(`INSERT INTO agent_work_saved_answers VALUES(?,?,?,?,?,?,?,?)`, f.m.identity.User.ID, f.m.origin, d.Spec.WorkID, chatmodel.NewID(), f.candidate.ItemID, f.candidate.ItemRevision, 1, `{"text":"Private answer"}`); err != nil {
		t.Fatal(err)
	}
	tables := []string{"agent_work_lifecycle", "agent_work_recovery_requests", "agent_work_saved_answers", "agent_work_recovery_inputs"}
	for _, table := range tables {
		var count int
		if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE origin_chat=?`, f.m.origin).Scan(&count); err != nil || count == 0 {
			t.Fatal("missing recovery fixture", table, count, err)
		}
	}
	chat, _ := f.m.a.store.getSession(f.m.origin)
	if err := f.m.a.store.removeDeletedSession(chat); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		var count int
		if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE origin_chat=?`, f.m.origin).Scan(&count); err != nil || count != 0 {
			t.Fatal("deleted origin retained recovery data", table, count, err)
		}
	}
}

func TestWorkRecoveryHTTPNegotiationStrictFieldsAndCurrentAuth(t *testing.T) {
	f := newWorkDelegationFixture(t).workHumanFixture
	page := humanWorkResult[map[string]json.RawMessage](t, f, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "list"})
	if string(page["work_recovery"]) != "true" {
		t.Fatal("首页没有协商工作恢复", page)
	}
	more := humanWorkResult[map[string]json.RawMessage](t, f, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "list", After: 1})
	if _, exists := more["work_recovery"]; exists {
		t.Fatal("非首页重复发布协商字段", more)
	}
	legacy := mustJSON(t, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "list"})
	for _, key := range []string{"work_id", "spec_revision", "recovery_version", "attention_id", "answer_text", "answer_option"} {
		if strings.Contains(string(legacy), key) {
			t.Fatal("旧客户端默认没有省略新字段", key)
		}
	}
	var overview agentWorkOverviewPage
	if err := json.Unmarshal(callWorkTest(t, f.m, f.m.config, "overview", map[string]any{}).data(t), &overview); err != nil || len(overview.Items) != 1 {
		t.Fatal("缺少工作事实", err, overview)
	}
	work := overview.Items[0].WorkID
	read := agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "details", WorkID: work, SpecRevision: 1}
	d := recoveryDetailsForTest(t, f, work, 1)
	if d.Overview.FactsVersion != overview.Items[0].FactsVersion {
		t.Fatal("HTTP 与生产 MCP 工作facts不一致")
	}
	if w := f.request(read, false); w.Code != http.StatusForbidden {
		t.Fatal("详情绕过 CSRF", w.Code)
	}
	for _, field := range []string{"unknown", "state", "turn_id", "decided_by", "execution_quiescent", "source"} {
		var forged map[string]any
		json.Unmarshal(mustJSON(t, read), &forged)
		forged[field] = "forged"
		requireHumanWorkDenied(t, f, forged)
	}
	for _, bad := range []agentWorkHumanRequest{
		{OriginChat: f.m.origin, Operation: "details", WorkID: work, SpecRevision: 2},
		{OriginChat: f.m.origin, Operation: "details", WorkID: chatmodel.NewID(), SpecRevision: 1},
		{OriginChat: f.m.origin, Operation: "details", WorkID: work, SpecRevision: 1, RequestID: chatmodel.NewID()},
		{OriginChat: f.m.origin, Operation: "details", WorkID: work, SpecRevision: 1, AcceptRisk: true},
	} {
		requireHumanWorkDenied(t, f, bad)
	}
	for _, operation := range []string{"details", "continue", "pause", "end", "check", "save_answer"} {
		if !remoteWorkCall(t, f.m.a, f.m.config, operation, read).Result.IsError {
			t.Fatal("模型取得人工恢复接口", operation)
		}
	}
	other, err := f.m.a.store.CreateChat(f.m.identity.User.ID, f.m.project, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	cross := read
	cross.OriginChat = other.ID
	requireHumanWorkDenied(t, f, cross)
	outsider := testUser(t, f.m.a.store, "recovery-outsider")
	token, identity, err := f.m.a.store.login(outsider.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	foreign := f
	foreign.token, foreign.m.identity = token, identity
	requireHumanWorkDenied(t, foreign, read)
	for _, change := range []struct {
		name, revoke, restore string
		args                  []any
	}{
		{"归档", `UPDATE projects SET archived=1 WHERE id=?`, `UPDATE projects SET archived=0 WHERE id=?`, []any{f.m.project}},
		{"撤成员", `DELETE FROM project_members WHERE project_id=? AND user_id=?`, `INSERT INTO project_members(project_id,user_id) VALUES(?,?)`, []any{f.m.project, f.m.identity.User.ID}},
		{"停账号", `UPDATE users SET disabled=1 WHERE id=?`, `UPDATE users SET disabled=0 WHERE id=?`, []any{f.m.identity.User.ID}},
	} {
		t.Run(change.name, func(t *testing.T) {
			if _, err := f.m.a.store.db.Exec(change.revoke, change.args...); err != nil {
				t.Fatal(err)
			}
			requireHumanWorkDenied(t, f, read)
			in := recoveryInputForTest(f, d, "pause")
			in.Reason = "当前权限必须重验"
			requireHumanWorkDenied(t, f, in)
			if _, err := f.m.a.store.db.Exec(change.restore, change.args...); err != nil {
				t.Fatal(err)
			}
		})
	}
	if err := f.m.a.store.logout(f.m.identity.TokenHash); err != nil {
		t.Fatal(err)
	}
	requireHumanWorkDenied(t, f, read)
}

func TestWorkRecoveryExpiredAnswerIsSavedWithoutOldDelivery(t *testing.T) {
	f := newWorkDelegationFixture(t)
	var task remoteAgentMCPTask
	json.Unmarshal(f.m.execute(t, "delegate", f.args(), allowFederationCodeMode).data(t), &task)
	worker := f.worker(t)
	var question agentAttention
	json.Unmarshal(codeModeResultData(t, testCodeModeCapability(t.Context(), f.m.a, worker.MCP, "attention.ask", mustJSON(t, agentAttentionAsk{RequestID: chatmodel.NewID(), Question: "数日后请选择输入", Recipient: attentionUser, Options: []string{"原始输入", "用户补充输入"}}))), &question)
	f.runner.advance <- struct{}{}
	f.m.execute(t, "task", map[string]any{"server": "local", "task_id": task.ID, "wait_seconds": 3}, nil).data(t)
	f.m.a.turns.Wait()
	finishRecoveryParentForTest(t, f.workHumanFixture)
	old := storedAttention(t, f.m.a, question.ID)
	if old.State != attentionExpiry {
		t.Fatal("夹具没有形成旧过期问题", old)
	}
	runner := recoveryRunnerForTest(t, f.workHumanFixture)
	d := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, f.item.SpecRevision)
	if len(d.Questions) != 1 || d.Questions[0].AttentionID != question.ID || d.Questions[0].SavedAnswer != nil {
		t.Fatal("没有显示旧精确问题", d)
	}
	answer := recoveryInputForTest(f.workHumanFixture, d, "save_answer")
	answer.AttentionID, answer.AnswerOption = question.ID, 2
	saved := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, answer)
	if saved.State != "saved" || saved.TurnID != "" || len(saved.Details.Questions) != 1 || saved.Details.Questions[0].SavedAnswer == nil || saved.Details.Questions[0].SavedAnswer.Text != "用户补充输入" || saved.Details.Questions[0].SavedAnswer.AnsweredBy != f.m.identity.User.ID {
		t.Fatal("补答未保存真实来源或冒充执行", saved)
	}
	if !reflect.DeepEqual(old, storedAttention(t, f.m.a, question.ID)) || len(runner.started) != 0 {
		t.Fatal("补答改写旧问题/答案/投递或运行")
	}
	if retry := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, answer); retry.RecoveryID != saved.RecoveryID || retry.Details.Questions[0].SavedAnswer.Revision != 1 {
		t.Fatal("补答重试重复写事实", retry)
	}
	bad := answer
	bad.AnswerText = "不同输入"
	requireHumanWorkDenied(t, f.workHumanFixture, bad)
	for _, bad := range []agentWorkHumanRequest{
		{OriginChat: f.m.origin, Operation: "save_answer", WorkID: f.item.WorkID, SpecRevision: 1, RecoveryVersion: saved.Details.RecoveryVersion, RequestID: chatmodel.NewID(), AttentionID: question.ID, AnswerOption: 3},
		{OriginChat: f.m.origin, Operation: "save_answer", WorkID: f.item.WorkID, SpecRevision: 1, RecoveryVersion: saved.Details.RecoveryVersion, RequestID: chatmodel.NewID(), AttentionID: chatmodel.NewID(), AnswerText: "跨问题"},
	} {
		requireHumanWorkDenied(t, f.workHumanFixture, bad)
	}
	checked := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, recoveryInputForTest(f.workHumanFixture, saved.Details, "check"))
	if checked.State != "checked" || checked.TurnID != "" || len(runner.started) != 0 || !reflect.DeepEqual(old, storedAttention(t, f.m.a, question.ID)) {
		t.Fatal("核查恢复了旧执行", checked)
	}
	continued := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, recoveryInputForTest(f.workHumanFixture, checked.Details, "continue"))
	run := waitRecoveryRun(t, runner)
	if continued.State != "running" || continued.TurnID != run.request.TurnID || !strings.Contains(run.request.Prompt, "用户补充输入") || !strings.Contains(run.request.Prompt, question.ID) || !reflect.DeepEqual(old, storedAttention(t, f.m.a, question.ID)) {
		t.Fatal("明确继续没有获得获准补答或投给旧回合", continued, run.request.Prompt)
	}
	// 补答与核查只更新 metadataVersion，不能取消健康恢复回合。
	latest := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
	check := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, recoveryInputForTest(f.workHumanFixture, latest, "check"))
	second := recoveryInputForTest(f.workHumanFixture, check.Details, "save_answer")
	second.AttentionID, second.AnswerText = question.ID, "下一次明确继续使用"
	updated := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, second)
	if run.ctx.Err() != nil || updated.Details.Lifecycle.TurnID != continued.TurnID || updated.Details.Lifecycle.TurnVersion != continued.Details.Lifecycle.TurnVersion || updated.Details.Lifecycle.Version <= continued.Details.Lifecycle.Version {
		t.Fatal("补答/核查撤销健康新回合", updated)
	}
	if !reflect.DeepEqual(old, storedAttention(t, f.m.a, question.ID)) {
		t.Fatal("后续补答改变旧 Attention")
	}
	remoteWorkCall(t, f.m.a, run.request.MCP, "bind_parent", f.item.agentWorkAssignmentRef).data(t)
}

func TestWorkRecoveryContinueOnlyAuthorizesRemainingRequiredScope(t *testing.T) {
	f := newWorkHumanFixture(t, true)
	recoveryAcceptanceForTest(t, f, false)
	remaining := addOverviewItem(t, f.m, f.candidate.WorkID, 1, true, "明确继续此必需项")
	optional := addOverviewItem(t, f.m, f.candidate.WorkID, 1, false, "不得扩展到可选项")
	var other agentWorkSpec
	json.Unmarshal(callWorkTest(t, f.m, f.m.config, "save_spec", map[string]any{"goal": "另一工作", "scope": "同项目", "acceptance": "独立验收", "input_excerpt": "Review the remote project"}).data(t), &other)
	otherItem := addOverviewItem(t, f.m, other.WorkID, 1, true, "另一工作不能混入")
	finishRecoveryParentForTest(t, f)
	runner := recoveryRunnerForTest(t, f)
	d := recoveryDetailsForTest(t, f, f.candidate.WorkID, 1)
	input := recoveryInputForTest(f, d, "continue")
	response := humanWorkResult[agentWorkRecoveryResponse](t, f, input)
	run := waitRecoveryRun(t, runner)
	crossWork := input
	crossWork.WorkID = other.WorkID
	requireHumanWorkDenied(t, f, crossWork)
	crossOperation := input
	crossOperation.Operation, crossOperation.Reason = "pause", "不能复用另一操作的请求ID"
	requireHumanWorkDenied(t, f, crossOperation)
	if response.State != "running" || response.TurnID == f.m.turn || response.TurnID != run.request.TurnID || response.Details.Lifecycle.TurnID != response.TurnID || len(response.Details.Retained) != 1 || len(response.Details.Remaining) != 1 || !strings.Contains(run.request.Prompt, remaining.ItemID) || !strings.Contains(run.request.Prompt, f.submission.ID) || strings.Contains(run.request.Prompt, optional.ItemID) || strings.Contains(run.request.Prompt, otherItem.ItemID) {
		t.Fatal("恢复范围不是原结论和精确剩余必需项", response, run.request.Prompt)
	}
	for _, item := range []agentWorkAssignmentRef{f.candidate.agentWorkAssignmentRef, optional.agentWorkAssignmentRef, otherItem.agentWorkAssignmentRef} {
		if !remoteWorkCall(t, f.m.a, run.request.MCP, "bind_parent", item).Result.IsError {
			t.Fatal("新回合扩大工作范围", item)
		}
	}
	remoteWorkCall(t, f.m.a, run.request.MCP, "bind_parent", remaining.agentWorkAssignmentRef).data(t)
	if !remoteWorkCall(t, f.m.a, f.m.config, "bind_parent", remaining.agentWorkAssignmentRef).Result.IsError {
		t.Fatal("旧临时 grant 被恢复")
	}
	var receipts, actors int
	if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_recovery_requests WHERE work_id=? AND state='running' AND turn_id=?`, d.Spec.WorkID, run.request.TurnID).Scan(&receipts); err != nil {
		t.Fatal(err)
	}
	if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM turn_actors WHERE session_id=? AND turn_id=?`, f.m.origin, run.request.TurnID).Scan(&actors); err != nil || receipts != 1 || actors != 1 {
		t.Fatal("恢复收据没有绑定真实新用户回合", receipts, actors, err)
	}
}

func TestWorkRecoveryCleanupRechecksCandidatesAndSharedQueues(t *testing.T) {
	for _, change := range []string{"candidate", "queued_before_details", "queued_during_cleanup"} {
		t.Run(change, func(t *testing.T) {
			f := newWorkHumanFixture(t, false)
			recoveryAcceptanceForTest(t, f, true)
			addOverviewItem(t, f.m, f.candidate.WorkID, 1, true, "Remaining work")
			finishRecoveryParentForTest(t, f)
			runner := recoveryRunnerForTest(t, f)
			d := recoveryDetailsForTest(t, f, f.candidate.WorkID, 1)
			if !d.CanContinue || len(d.Retained) != 1 {
				t.Fatal("fixture is not eligible", d)
			}
			shared, err := f.m.a.store.CreateChat(f.m.identity.User.ID, d.Spec.Project, chatmodel.BackendCodex)
			if err != nil {
				t.Fatal(err)
			}
			enqueue := func() error {
				f.m.a.queueMu.Lock()
				defer f.m.a.queueMu.Unlock()
				if f.m.a.queues == nil {
					f.m.a.queues = map[string][]*queuedMessage{}
				}
				f.m.a.queues[shared.ID] = []*queuedMessage{{id: chatmodel.NewID(), input: messageInput{Message: "Already authorized input"}}}
				return nil
			}
			t.Cleanup(func() {
				f.m.a.queueMu.Lock()
				delete(f.m.a.queues, shared.ID)
				f.m.a.queueMu.Unlock()
			})
			switch change {
			case "candidate":
				runner.cleanup = func() error {
					writeSessionFile(t, f.directory, "artifact.txt", "Changed during connection cleanup")
					return nil
				}
			case "queued_before_details":
				_ = enqueue()
				current := recoveryDetailsForTest(t, f, f.candidate.WorkID, 1)
				if current.CanContinue || !slices.ContainsFunc(current.Blockers, func(b agentWorkRequiredAction) bool { return b.Kind == "queued" }) {
					t.Fatal("queued shared input was omitted", current)
				}
			case "queued_during_cleanup":
				runner.cleanup = enqueue
			}
			requireHumanWorkDenied(t, f, recoveryInputForTest(f, d, "continue"))
			if len(runner.started) != 0 {
				t.Fatal("recovery started despite changed inputs or queued shared execution")
			}
		})
	}
}

func TestWorkRecoveryCandidateAndLateFailureInvalidateRetainedFacts(t *testing.T) {
	for _, change := range []string{"内容变化", "迟到失败", "检查失败"} {
		t.Run(change, func(t *testing.T) {
			f := newWorkHumanFixture(t, false)
			recoveryAcceptanceForTest(t, f, true)
			addOverviewItem(t, f.m, f.candidate.WorkID, 1, true, "剩余工作")
			before := recoveryDetailsForTest(t, f, f.candidate.WorkID, 1)
			if len(before.Retained) != 1 {
				t.Fatal("夹具没有有效接受", before)
			}
			switch change {
			case "内容变化":
				writeSessionFile(t, f.directory, "artifact.txt", "已改变的物理候选")
			case "迟到失败":
				parentCandidateReport(t, f.m, f.candidate.Request.Execution, agentWorkReportContent{Status: "failed", Reason: "接受后的真实失败"})
			case "检查失败":
				humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "failed"))
			}
			finishRecoveryParentForTest(t, f)
			runner := recoveryRunnerForTest(t, f)
			after := recoveryDetailsForTest(t, f, f.candidate.WorkID, 1)
			checked := humanWorkResult[agentWorkRecoveryResponse](t, f, recoveryInputForTest(f, after, "check"))
			if len(checked.Details.Retained) != 0 || !slices.ContainsFunc(checked.Details.Remaining, func(i agentWorkItem) bool { return i.ItemID == f.candidate.ItemID }) || checked.Details.RecoveryVersion == before.RecoveryVersion || len(runner.started) != 0 {
				t.Fatal("候选/检查/迟到失败被旧结论跳过", checked)
			}
			requireHumanWorkDenied(t, f, recoveryInputForTest(f, before, "continue"))
			if change == "内容变化" {
				writeSessionFile(t, f.directory, "artifact.txt", "Artifact")
				if restored := recoveryDetailsForTest(t, f, f.candidate.WorkID, 1); len(restored.Retained) != 0 {
					t.Fatal("恢复物理内容自动复活失效验收", restored)
				}
			}
		})
	}
}

func TestWorkRecoveryRequestValidationAndStaleVersion(t *testing.T) {
	f := newWorkDelegationFixture(t)
	finishRecoveryParentForTest(t, f.workHumanFixture)
	runner := recoveryRunnerForTest(t, f.workHumanFixture)
	d := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
	for _, operation := range []string{"continue", "pause", "end", "check", "save_answer"} {
		base := recoveryInputForTest(f.workHumanFixture, d, operation)
		if operation == "pause" || operation == "end" {
			base.Reason = "明确人工决定"
		}
		if operation == "save_answer" {
			base.AttentionID, base.AnswerText = chatmodel.NewID(), "补答"
		}
		for _, mutate := range []func(*agentWorkHumanRequest){
			func(in *agentWorkHumanRequest) { in.RequestID = "" },
			func(in *agentWorkHumanRequest) { in.RecoveryVersion = "" },
			func(in *agentWorkHumanRequest) { in.RecoveryVersion = strings.Repeat("x", 129) },
			func(in *agentWorkHumanRequest) { in.SpecRevision = 0 },
			func(in *agentWorkHumanRequest) { in.OriginTurn = f.m.turn },
			func(in *agentWorkHumanRequest) { in.SubmissionID = chatmodel.NewID() },
			func(in *agentWorkHumanRequest) { in.After = 1 },
		} {
			bad := base
			mutate(&bad)
			requireHumanWorkDenied(t, f.workHumanFixture, bad)
		}
	}
	for _, operation := range []string{"pause", "end"} {
		for _, reason := range []string{"", "   ", strings.Repeat("x", 513)} {
			bad := recoveryInputForTest(f.workHumanFixture, d, operation)
			bad.Reason = reason
			requireHumanWorkDenied(t, f.workHumanFixture, bad)
		}
	}
	for _, badAnswer := range []struct {
		text   string
		option int
	}{{strings.Repeat("x", 1025), 0}, {"", 0}, {"互斥", 1}, {"", -1}, {"", 5}} {
		bad := recoveryInputForTest(f.workHumanFixture, d, "save_answer")
		bad.AttentionID, bad.AnswerText, bad.AnswerOption = chatmodel.NewID(), badAnswer.text, badAnswer.option
		requireHumanWorkDenied(t, f.workHumanFixture, bad)
	}
	pause := recoveryInputForTest(f.workHumanFixture, d, "pause")
	pause.Reason = strings.Repeat("x", 512)
	stored := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, pause)
	changed := pause
	changed.Reason = "同请求不同输入"
	requireHumanWorkDenied(t, f.workHumanFixture, changed)
	stale := recoveryInputForTest(f.workHumanFixture, d, "continue")
	requireHumanWorkDenied(t, f.workHumanFixture, stale)
	if retry := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, pause); retry.RecoveryID != stored.RecoveryID || len(runner.started) != 0 {
		t.Fatal("旧版本相同请求没有恢复原收据", retry)
	}
	if _, err := f.m.a.store.db.Exec(`UPDATE sessions SET permission_mode='plan' WHERE id=?`, f.m.origin); err != nil {
		t.Fatal(err)
	}
	plan := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
	if plan.CanContinue || plan.ReadOnlyReason != "read_only" {
		t.Fatal("当前规划模式仍可写执行", plan)
	}
	requireHumanWorkDenied(t, f.workHumanFixture, recoveryInputForTest(f.workHumanFixture, plan, "continue"))
}

func TestWorkRecoveryConcurrentRequestsAndPersistentEnd(t *testing.T) {
	for _, sameRequest := range []bool{true, false} {
		t.Run(map[bool]string{true: "同请求", false: "多端不同请求"}[sameRequest], func(t *testing.T) {
			f := newWorkDelegationFixture(t)
			finishRecoveryParentForTest(t, f.workHumanFixture)
			runner := recoveryRunnerForTest(t, f.workHumanFixture)
			d := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
			second := f.workHumanFixture
			var err error
			second.token, second.m.identity, err = f.m.a.store.login(f.m.identity.User.Username, "test-password-2026")
			if err != nil {
				t.Fatal(err)
			}
			input := recoveryInputForTest(f.workHumanFixture, d, "continue")
			other := input
			if !sameRequest {
				other.RequestID = chatmodel.NewID()
			}
			type outcome struct {
				code int
				body []byte
			}
			start, results := make(chan struct{}), make(chan outcome, 2)
			var wg sync.WaitGroup
			for _, request := range []struct {
				f  workHumanFixture
				in agentWorkHumanRequest
			}{{f.workHumanFixture, input}, {second, other}} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					w := request.f.request(request.in, true)
					results <- outcome{w.Code, append([]byte(nil), w.Body.Bytes()...)}
				}()
			}
			close(start)
			wg.Wait()
			close(results)
			var winner agentWorkRecoveryResponse
			for result := range results {
				if result.code == http.StatusOK {
					var value agentWorkRecoveryResponse
					if err := json.Unmarshal(result.body, &value); err != nil {
						t.Fatal(err)
					}
					if winner.RecoveryID != "" && winner.RecoveryID != value.RecoveryID {
						t.Fatal("同 expectedVersion 产生两个收据", winner, value)
					}
					winner = value
				} else if result.code != http.StatusConflict {
					t.Fatalf("并发不是原收据或冲突：%d %s", result.code, result.body)
				}
			}
			if winner.RecoveryID == "" {
				t.Fatal("并发没有准入胜者")
			}
			run := waitRecoveryRun(t, runner)
			var count int
			if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_recovery_requests WHERE work_id=? AND state='running'`, f.item.WorkID).Scan(&count); err != nil || count != 1 || len(runner.started) != 0 {
				t.Fatal("并发重复执行", count, err)
			}
			current := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
			pause := recoveryInputForTest(f.workHumanFixture, current, "pause")
			pause.Reason = "人工暂停当前工作"
			paused := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, pause)
			select {
			case <-run.ctx.Done():
			case <-time.After(3 * time.Second):
				t.Fatal("人工暂停没有取消此工作的恢复用户回合", paused)
			}
			f.m.a.turns.Wait()
			if run.ctx.Err() == nil || paused.Details.Lifecycle.State != "paused" || paused.Details.Overview.Counters["done"] != 0 {
				t.Fatal("暂停未收紧执行generation或假验收", paused)
			}
			latest := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
			end := recoveryInputForTest(f.workHumanFixture, latest, "end")
			end.Reason = "结束但不接受未完成产物"
			ended := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, end)
			if ended.Details.Lifecycle.State != "ended" || ended.Details.CanContinue || ended.Details.CanEnd || ended.Details.CanSaveAnswer || ended.Details.ReadOnlyReason != "work_ended" || ended.Details.Overview.Counters["done"] != 0 {
				t.Fatal("结束丢失人工语义或冒充完成", ended)
			}
			requireHumanWorkDenied(t, f.workHumanFixture, recoveryInputForTest(f.workHumanFixture, ended.Details, "continue"))
			if retry := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, end); retry.RecoveryID != ended.RecoveryID {
				t.Fatal("结束重试重复收据", retry)
			}
			if !remoteWorkCall(t, f.m.a, run.request.MCP, "submit_report", agentWorkReportContent{Status: "ready", Completed: "迟到旧声明", Candidate: "old", Checks: "old", Evidence: "old"}).Result.IsError {
				t.Fatal("旧generation迟到声明获准")
			}
			if final := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1); final.Lifecycle.State != "ended" || final.Lifecycle.Version != ended.Details.Lifecycle.Version {
				t.Fatal("迟到声明覆盖新生命周期", final)
			}
			if !sameRequest {
				f.workHumanFixture = reopenRecoveryFixtureForTest(t, f.workHumanFixture, &fakeRunner{})
				if reopened := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1); reopened.Lifecycle != ended.Details.Lifecycle || reopened.CanContinue || reopened.Overview.Counters["done"] != 0 {
					t.Fatal("重开丢失人工结束或伪造验收", reopened)
				}
			}
		})
	}
}

func TestWorkRecoveryReservedCrashRequiresExplicitCheck(t *testing.T) {
	f := newWorkDelegationFixture(t)
	finishRecoveryParentForTest(t, f.workHumanFixture)
	runner := recoveryRunnerForTest(t, f.workHumanFixture)
	d := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
	input := recoveryInputForTest(f.workHumanFixture, d, "continue")
	// 直接保存已提交准入但尚无 actor 的崩溃边界，不重复桥层 commit/fresh-native 矩阵。
	record := agentWorkRecoveryRecord{ID: chatmodel.NewID(), WorkID: f.item.WorkID, SpecRevision: 1, Version: d.Lifecycle.TurnVersion + 1, State: "reserved", Request: input, Remaining: d.Remaining, Retained: d.Retained}
	life := d.Lifecycle
	life.Version++
	life.TurnVersion = record.Version
	if _, err := f.m.a.store.db.Exec(`INSERT INTO agent_work_lifecycle(user_id,origin_chat,work_id,version,state,turn_id,body) VALUES(?,?,?,?,?,?,?)`, f.m.identity.User.ID, f.m.origin, f.item.WorkID, life.Version, life.State, "", string(mustJSON(t, life))); err != nil {
		t.Fatal(err)
	}
	if _, err := f.m.a.store.db.Exec(`INSERT INTO agent_work_recovery_requests(recovery_id,user_id,origin_chat,work_id,request_id,expected_version,turn_id,state,body) VALUES(?,?,?,?,?,?,?,?,?)`, record.ID, f.m.identity.User.ID, f.m.origin, f.item.WorkID, input.RequestID, input.RecoveryVersion, "", "reserved", string(mustJSON(t, record))); err != nil {
		t.Fatal(err)
	}
	pending := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
	if pending.CanContinue || !slices.ContainsFunc(pending.Blockers, func(b agentWorkRequiredAction) bool { return b.Kind == "admission_pending" }) {
		t.Fatal("reserved 被读取自动完成", pending)
	}
	if w := f.request(input, true); w.Code != http.StatusOK && w.Code != http.StatusConflict {
		t.Fatal("相同请求不能读取原 reserved 收据", w.Code, w.Body.String())
	} else if w.Code == http.StatusOK {
		var response agentWorkRecoveryResponse
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.State != "reserved" || response.TurnID != "" {
			t.Fatal("unstarted reservation was reported as admitted", response, err)
		}
	}
	if len(runner.started) != 0 {
		t.Fatal("重试自动补跑崩溃准入")
	}
	checked := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, recoveryInputForTest(f.workHumanFixture, pending, "check"))
	var state, turn string
	if err := f.m.a.store.db.QueryRow(`SELECT state,turn_id FROM agent_work_recovery_requests WHERE recovery_id=?`, record.ID).Scan(&state, &turn); err != nil || state == "reserved" || turn != "" || len(runner.started) != 0 || checked.Details.Lifecycle.TurnVersion <= record.Version {
		t.Fatal("显式核查没有使旧准入generation失效", state, turn, checked, err)
	}
	if w := f.request(input, true); w.Code != http.StatusOK && w.Code != http.StatusConflict {
		t.Fatal("核查后旧请求不能返回原收据或冲突", w.Code)
	}
	if len(runner.started) != 0 {
		t.Fatal("旧请求在核查后偷偷运行")
	}
	continued := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, recoveryInputForTest(f.workHumanFixture, checked.Details, "continue"))
	if run := waitRecoveryRun(t, runner); continued.TurnID != run.request.TurnID || continued.RecoveryID == record.ID {
		t.Fatal("显式新请求没有独立收据", continued)
	}
}

func TestWorkRecoveryOldLocalExecutionBlocksAcrossRevisionAndOptional(t *testing.T) {
	f := newWorkDelegationFixture(t)
	var task remoteAgentMCPTask
	json.Unmarshal(f.m.execute(t, "delegate", f.args(), allowFederationCodeMode).data(t), &task)
	f.worker(t)
	running := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
	requireRecoveryBlocker(t, running, task.ID, task.TurnID)
	var replacement remoteAgentMCPTask
	json.Unmarshal(f.m.execute(t, "delegate", f.args(), allowFederationCodeMode).data(t), &replacement)
	f.worker(t)
	callWorkTest(t, f.m, f.m.config, "replace_execution", agentWorkReplaceInput{Source: agentWorkExecutionRef{Server: "local", TaskID: task.ID, TurnID: task.TurnID}, Target: agentWorkExecutionRef{Server: "local", TaskID: replacement.ID, TurnID: replacement.TurnID}, Reason: "新执行不承接旧停止已确认的断言"}).data(t)
	optional := f.item
	optional.Required = false
	callWorkTest(t, f.m, f.m.config, "save_item", optional).data(t)
	var revision agentWorkSpec
	json.Unmarshal(callWorkTest(t, f.m, f.m.config, "save_spec", map[string]any{"work_id": f.item.WorkID, "revision": 1, "goal": "改订计划", "scope": "同项目", "acceptance": "新要求"}).data(t), &revision)
	addOverviewItem(t, f.m, f.item.WorkID, revision.Revision, true, "当前剩余项")
	f.runner.advance <- struct{}{}
	f.runner.advance <- struct{}{}
	f.m.execute(t, "task", map[string]any{"server": "local", "task_id": task.ID, "wait_seconds": 3}, nil).data(t)
	f.m.execute(t, "task", map[string]any{"server": "local", "task_id": replacement.ID, "wait_seconds": 3}, nil).data(t)
	f.m.a.turns.Wait()
	finishRecoveryParentForTest(t, f.workHumanFixture)
	// 模拟崩溃只遗留本精确执行的未知 journal；不用旧 grant 重开已经合法确认的停止。
	if _, err := f.m.a.store.db.Exec(`UPDATE agent_delegation_executions SET last_status='interrupted',query_issue='shutdown before confirmation',stop_state='unconfirmed',stop_attempt='recovery-owned-stop',stop_reason='旧停止未确认' WHERE user_id=? AND origin_chat=? AND peer_id='local' AND task_id=? AND turn_id=?`, f.m.identity.User.ID, f.m.origin, task.ID, task.TurnID); err != nil {
		t.Fatal(err)
	}
	d := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, revision.Revision)
	requireRecoveryBlocker(t, d, task.ID, task.TurnID)
	if !slices.ContainsFunc(d.Blockers, func(b agentWorkRequiredAction) bool { return b.Kind == "cleanup_unconfirmed" && b.TaskID == task.ID }) {
		t.Fatal("修订/可选项删除停止责任", d)
	}
	requireHumanWorkDenied(t, f.workHumanFixture, recoveryInputForTest(f.workHumanFixture, d, "continue"))
	checked := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, recoveryInputForTest(f.workHumanFixture, d, "check"))
	if checked.State != "checked" || checked.TurnID != "" || !checked.Details.CanContinue {
		t.Fatal("原精确已退出执行的合法核查未收尾", checked)
	}
	if checked.Details.Overview.Counters["done"] != 0 {
		t.Fatal("停止核查被当成验收")
	}
}

func TestWorkRecoveryDoesNotBorrowOtherWorkQuestionOrCancelWorker(t *testing.T) {
	f := newWorkDelegationFixture(t)
	var other agentWorkSpec
	if err := json.Unmarshal(callWorkTest(t, f.m, f.m.config, "save_spec", map[string]any{"goal": "独立健康工作", "scope": "同项目独立范围", "acceptance": "独立验收", "input_excerpt": "Review the remote project"}).data(t), &other); err != nil {
		t.Fatal(err)
	}
	otherItem := addOverviewItem(t, f.m, other.WorkID, 1, true, "不能被另一工作暂停")
	var ownTask, healthyTask remoteAgentMCPTask
	json.Unmarshal(f.m.execute(t, "delegate", f.args(), allowFederationCodeMode).data(t), &ownTask)
	f.worker(t)
	args := f.args()
	args["work"] = otherItem.agentWorkAssignmentRef
	json.Unmarshal(f.m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &healthyTask)
	healthy := f.worker(t)
	var question agentAttention
	json.Unmarshal(codeModeResultData(t, testCodeModeCapability(t.Context(), f.m.a, healthy.MCP, "attention.ask", mustJSON(t, agentAttentionAsk{RequestID: chatmodel.NewID(), Question: "另一工作的私有问题", Recipient: attentionUser}))), &question)
	f.m.a.turnMu.Lock()
	control := f.m.a.activeTurns[healthy.ChatID]
	f.m.a.turnMu.Unlock()
	if control == nil || control.id != healthy.TurnID {
		t.Fatal("没有实际健康 Worker 控制记录")
	}
	d := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
	if slices.ContainsFunc(d.Questions, func(q agentWorkRecoveryQuestion) bool { return q.AttentionID == question.ID }) {
		t.Fatal("详情混入其他工作的问题", d)
	}
	answer := recoveryInputForTest(f.workHumanFixture, d, "save_answer")
	answer.AttentionID, answer.AnswerText = question.ID, "不能跨工作补答"
	requireHumanWorkDenied(t, f.workHumanFixture, answer)
	var answers int
	if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_saved_answers`).Scan(&answers); err != nil || answers != 0 {
		t.Fatal("跨工作补答留下事实", answers, err)
	}
	// 其他 Worker 的首次宿主状态可能在前面的拒绝请求期间完成刷新，重新取乐观版本。
	d = recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
	for range 8 {
		again := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
		if again.RecoveryVersion != d.RecoveryVersion {
			t.Fatalf("两个健康 Worker 的不变事实刷新却改变恢复版本：%s -> %s；blockers=%+v -> %+v", d.RecoveryVersion, again.RecoveryVersion, d.Blockers, again.Blockers)
		}
	}
	pause := recoveryInputForTest(f.workHumanFixture, d, "pause")
	pause.Reason = "只暂停此工作"
	paused := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, pause)
	if paused.Details.Lifecycle.State != "paused" || control.ctx.Err() != nil {
		t.Fatal("暂停借工作引用取消了无关健康任务", paused, control.ctx.Err())
	}
	latest := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
	end := recoveryInputForTest(f.workHumanFixture, latest, "end")
	end.Reason = "只结束此工作"
	ended := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, end)
	if ended.Details.Lifecycle.State != "ended" || control.ctx.Err() != nil || ended.Details.Overview.Counters["done"] != 0 {
		t.Fatal("结束另一工作或伪造验收", ended, control.ctx.Err())
	}
	var stillRunning remoteAgentMCPTask
	json.Unmarshal(f.m.execute(t, "task", map[string]any{"server": "local", "task_id": healthyTask.ID}, nil).data(t), &stillRunning)
	if stillRunning.Status != "running" || stillRunning.TurnID != healthy.TurnID || storedAttention(t, f.m.a, question.ID).Answer != nil {
		t.Fatal("工作边界取消健康任务或投给旧问题", stillRunning)
	}
	f.runner.advance <- struct{}{}
	f.m.execute(t, "task", map[string]any{"server": "local", "task_id": healthyTask.ID, "wait_seconds": 3}, nil).data(t)
	// 若不支持停止核查，原工作仍可未知；清理由既有 fixture 负责，不能等所有任务而死锁。
}

func TestWorkRecoveryRemoteSubmissionAllowsNewDelegationAndMessages(t *testing.T) {
	m, input, _, directory := remoteCandidateFixture(t)
	testAgent(t, m.a.store)
	m.b.turns.Wait()
	candidate := captureCandidateForTest(t, m, input)
	var reports struct{ Items []agentWorkReport }
	json.Unmarshal(remoteWorkCall(t, m.a, m.config, "reports", map[string]any{"server": m.peer, "task_id": input.Execution.TaskID, "turn_id": input.Execution.TurnID}).data(t), &reports)
	if len(reports.Items) != 1 {
		t.Fatal("missing remote report")
	}
	submission := submitCandidateForTest(t, m, candidate, reports.Items[0], chatmodel.NewID())
	token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	m.identity = identity
	f := workHumanFixture{m: m, token: token, candidate: candidate, submission: submission, directory: directory}
	finishRecoveryParentForTest(t, f)
	runner := recoveryRunnerForTest(t, f)
	d := recoveryDetailsForTest(t, f, candidate.WorkID, candidate.SpecRevision)
	if !d.CanContinue || len(d.Remaining) != 1 {
		t.Fatal("pending remote item is not recoverable", d)
	}
	humanWorkResult[agentWorkRecoveryResponse](t, f, recoveryInputForTest(f, d, "continue"))
	run := waitRecoveryRun(t, runner)
	m.config, m.turn = run.request.MCP, run.request.TurnID
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", remoteWorkArgs(m, d.Remaining[0]), allowFederationCodeMode).data(t), &task); err != nil || task.ID == input.Execution.TaskID {
		t.Fatal("remaining remote submission prevented new delegation", task, err)
	}
	worker := m.b.runner.(*agentTaskMessageTestRunner)
	select {
	case <-worker.started:
	case <-time.After(3 * time.Second):
		t.Fatal("replacement worker did not start")
	}
	m.execute(t, "send", map[string]any{"server": m.peer, "task_id": task.ID, "message": "Explicit context for the new remaining execution"}, allowFederationCodeMode).data(t)
	if out := m.execute(t, "send", map[string]any{"server": m.peer, "task_id": input.Execution.TaskID, "message": "Do not reuse the old execution"}, nil); !out.Result.IsError {
		t.Fatal("recovery borrowed the old task's message authority")
	}
	worker.advance <- struct{}{}
}

func TestWorkRecoveryRemoteRequiresPositiveQuiescentAndExactOwnership(t *testing.T) {
	m, candidateInput, _, directory := remoteCandidateFixture(t)
	m.b.turns.Wait() // completed 展示不代替实际宿主退出，先等待夹具拥有的 Worker。
	candidate := captureCandidateForTest(t, m, candidateInput)
	var reports struct{ Items []agentWorkReport }
	json.Unmarshal(remoteWorkCall(t, m.a, m.config, "reports", map[string]any{"server": m.peer, "task_id": candidateInput.Execution.TaskID, "turn_id": candidateInput.Execution.TurnID}).data(t), &reports)
	if len(reports.Items) != 1 {
		t.Fatal("缺少真实远端报告")
	}
	submission := submitCandidateForTest(t, m, candidate, reports.Items[0], chatmodel.NewID())
	token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	m.identity = identity
	f := workHumanFixture{m: m, token: token, candidate: candidate, submission: submission, directory: directory}
	finishRecoveryParentForTest(t, f)
	observed, err := m.a.readWorkOverviewRemoteTask(t.Context(), agentMCPGrant{identity: m.identity, chat: m.origin}, candidateInput.Execution)
	if err != nil || !observed.ExecutionQuiescent {
		t.Fatalf("原精确远端宿主查询没有静止正事实：status=%s quiescent=%t err=%v", observed.Status, observed.ExecutionQuiescent, err)
	}
	positive := recoveryDetailsForTest(t, f, candidate.WorkID, candidate.SpecRevision)
	if !positive.CanContinue {
		t.Fatal("真实终态且宿主确认静止的远端不能继续", positive)
	}
	for range 3 {
		if again := recoveryDetailsForTest(t, f, candidate.WorkID, candidate.SpecRevision); again.RecoveryVersion != positive.RecoveryVersion {
			t.Fatalf("精确远端终态重复读取改变恢复版本：%s -> %s", positive.RecoveryVersion, again.RecoveryVersion)
		}
	}
	t.Run("temporary candidate timeout", func(t *testing.T) {
		dial := m.a.federationDial
		t.Cleanup(func() { m.a.federationDial = dial })
		m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
			var request federationMessage
			var candidateRequest workRemoteCandidateRequest
			if json.Unmarshal(body, &request) == nil && request.Agent != nil && request.Agent.Operation == federationWorkCandidate &&
				json.Unmarshal([]byte(request.Agent.Context), &candidateRequest) == nil && candidateRequest.Operation == "observe" {
				return nil, context.DeadlineExceeded
			}
			return dial(ctx, peer, body)
		}
		w := f.request(agentWorkHumanRequest{OriginChat: m.origin, Operation: "details", WorkID: candidate.WorkID, SpecRevision: candidate.SpecRevision}, true)
		if w.Code == http.StatusOK {
			t.Fatal("unavailable candidate observation was reported as complete")
		}
		var issue string
		if err := m.a.store.db.QueryRow(`SELECT reason FROM agent_work_recovery_inputs WHERE candidate_id=?`, candidate.ID).Scan(&issue); err != nil || issue != "" {
			t.Fatal("temporary timeout permanently invalidated candidate", issue, err)
		}
		m.a.federationDial = dial
		if current := recoveryDetailsForTest(t, f, candidate.WorkID, candidate.SpecRevision); !current.CanContinue {
			t.Fatal("candidate did not recover after transport returned", current)
		}
	})
	t.Run("queued target inputs", func(t *testing.T) {
		worker, ok := m.b.store.getSession(observed.Conversation)
		if !ok {
			t.Fatal("missing target conversation")
		}
		shared, err := m.b.store.CreateChat(worker.UserID, worker.ProjectID, worker.Backend)
		if err != nil {
			t.Fatal(err)
		}
		for _, chat := range []string{worker.ID, shared.ID} {
			m.b.queueMu.Lock()
			if m.b.queues == nil {
				m.b.queues = map[string][]*queuedMessage{}
			}
			m.b.queues[chat] = []*queuedMessage{{id: chatmodel.NewID(), input: messageInput{Message: "Queued target input"}}}
			m.b.queueMu.Unlock()
			t.Cleanup(func() {
				m.b.queueMu.Lock()
				delete(m.b.queues, chat)
				m.b.queueMu.Unlock()
			})
			task, err := m.a.readWorkOverviewRemoteTask(t.Context(), agentMCPGrant{identity: m.identity, chat: m.origin}, candidateInput.Execution)
			if err != nil || task.ExecutionQuiescent {
				t.Fatal("queued target input was reported as quiescent", task, err)
			}
			current := recoveryDetailsForTest(t, f, candidate.WorkID, candidate.SpecRevision)
			requireRecoveryBlocker(t, current, candidateInput.Execution.TaskID, candidateInput.Execution.TurnID)
			if entry := m.b.takeQueuedForStart(chat); entry == nil {
				t.Fatal("queued input could not enter admission")
			}
			t.Cleanup(func() { m.b.finishQueuedStart(chat) })
			task, err = m.a.readWorkOverviewRemoteTask(t.Context(), agentMCPGrant{identity: m.identity, chat: m.origin}, candidateInput.Execution)
			if err != nil || task.ExecutionQuiescent {
				t.Fatal("dequeued input awaiting admission was reported as quiescent", task, err)
			}
			m.b.finishQueuedStart(chat)
			task, err = m.a.readWorkOverviewRemoteTask(t.Context(), agentMCPGrant{identity: m.identity, chat: m.origin}, candidateInput.Execution)
			if err != nil || !task.ExecutionQuiescent {
				t.Fatal("settled queue admission remained blocked", task, err)
			}
		}
	})
	verified := humanWorkResult[agentWorkRecoveryResponse](t, f, recoveryInputForTest(f, positive, "check"))
	if verified.State != "checked" || verified.TurnID != "" || !verified.Details.CanContinue || verified.Details.Overview.Counters["done"] != 0 {
		t.Fatal("合法远端核查没有保留真实剩余项或冒充执行/验收", verified)
	}
	t.Run("已取消仍reaping", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		// 复用原精确执行，仅注入宿主仍持有的已取消 control 事实；不重启 native，也不改任务终态。
		control := &turnControl{id: candidateInput.Execution.TurnID, ctx: ctx, cancel: cancel}
		m.b.turnMu.Lock()
		if m.b.retiringTurns == nil {
			m.b.retiringTurns = map[string]map[*turnControl]struct{}{}
		}
		if m.b.retiringTurns[observed.Conversation] == nil {
			m.b.retiringTurns[observed.Conversation] = map[*turnControl]struct{}{}
		}
		m.b.retiringTurns[observed.Conversation][control] = struct{}{}
		m.b.turnMu.Unlock()
		t.Cleanup(func() {
			m.b.turnMu.Lock()
			delete(m.b.retiringTurns[observed.Conversation], control)
			if len(m.b.retiringTurns[observed.Conversation]) == 0 {
				delete(m.b.retiringTurns, observed.Conversation)
			}
			m.b.turnMu.Unlock()
		})
		task, err := m.a.readWorkOverviewRemoteTask(t.Context(), agentMCPGrant{identity: m.identity, chat: m.origin}, candidateInput.Execution)
		if err != nil || task.Status != "completed" || task.ExecutionQuiescent {
			t.Fatal("已取消 control 被终态文案误认作退出正事实", task.Status, task.ExecutionQuiescent, err)
		}
		d := recoveryDetailsForTest(t, f, candidate.WorkID, candidate.SpecRevision)
		requireRecoveryBlocker(t, d, candidateInput.Execution.TaskID, candidateInput.Execution.TurnID)
		requireHumanWorkDenied(t, f, recoveryInputForTest(f, d, "continue"))
	})
	dial := m.a.federationDial
	key, err := m.b.store.federationKey()
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"缺字段旧端", "false", "错回合", "running", "interrupted", "失联"} {
		t.Run(scenario, func(t *testing.T) {
			m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				var request federationMessage
				if json.Unmarshal(body, &request) != nil || request.Agent == nil || request.Agent.Operation != "task" {
					return dial(ctx, peer, body)
				}
				if scenario == "失联" {
					return nil, context.DeadlineExceeded
				}
				answer, err := dial(ctx, peer, body)
				if err != nil {
					return nil, err
				}
				var response federationMessage
				if json.Unmarshal(answer, &response) != nil || response.Agent == nil {
					return nil, errors.New("缺少远端任务响应")
				}
				var task map[string]any
				if err := json.Unmarshal(response.Agent.Result, &task); err != nil {
					return nil, err
				}
				switch scenario {
				case "缺字段旧端":
					delete(task, "execution_quiescent")
				case "false":
					task["execution_quiescent"] = false
				case "错回合":
					task["turn_id"] = chatmodel.NewID()
				default:
					task["status"] = scenario
				}
				response.Agent.Result, _ = json.Marshal(task)
				return response.encode(key)
			}
			d := recoveryDetailsForTest(t, f, candidate.WorkID, candidate.SpecRevision)
			requireRecoveryBlocker(t, d, candidateInput.Execution.TaskID, candidateInput.Execution.TurnID)
			checkInput := recoveryInputForTest(f, d, "check")
			w := f.request(checkInput, true)
			if w.Code != http.StatusOK {
				latest := recoveryDetailsForTest(t, f, candidate.WorkID, candidate.SpecRevision)
				var records int
				if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_recovery_requests WHERE request_id=?`, checkInput.RequestID).Scan(&records); err != nil {
					t.Fatal(err)
				}
				t.Fatalf("远端check %d %s；version=%s -> %s lifecycle=%+v -> %+v records=%d blockers=%+v -> %+v", w.Code, w.Body.String(), d.RecoveryVersion, latest.RecoveryVersion, d.Lifecycle, latest.Lifecycle, records, d.Blockers, latest.Blockers)
			}
			var checked agentWorkRecoveryResponse
			if err := json.Unmarshal(w.Body.Bytes(), &checked); err != nil {
				t.Fatal(err)
			}
			requireRecoveryBlocker(t, checked.Details, candidateInput.Execution.TaskID, candidateInput.Execution.TurnID)
			requireHumanWorkDenied(t, f, recoveryInputForTest(f, checked.Details, "continue"))
			m.a.federationDial = dial
			if scenario == "失联" || scenario == "错回合" {
				if checked.State != "partial" {
					t.Fatal("未取得精确观察的核查被报告为完整", checked)
				}
				retried := humanWorkResult[agentWorkRecoveryResponse](t, f, checkInput)
				if retried.State != "checked" || retried.RecoveryID != checked.RecoveryID || retried.TurnID != "" || !retried.Details.CanContinue {
					t.Fatal("恢复读取后相同请求没有续完核查", retried)
				}
			}
		})
	}
	if _, err := m.b.store.db.Exec(`DELETE FROM project_members WHERE project_id=?`, m.project); err != nil {
		t.Fatal(err)
	}
	revoked := recoveryDetailsForTest(t, f, candidate.WorkID, candidate.SpecRevision)
	requireRecoveryBlocker(t, revoked, candidateInput.Execution.TaskID, candidateInput.Execution.TurnID)
	body := string(mustJSON(t, revoked))
	if strings.Contains(body, directory) || strings.Contains(body, "original remote artifact") {
		t.Fatal("当前远端撤权暴露原文/私有路径")
	}
}
