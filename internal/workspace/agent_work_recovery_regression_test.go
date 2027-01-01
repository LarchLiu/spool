package workspace

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	chatmodel "spool/internal/model"
)

func TestWorkRecoveryCheckRetryFinishesIncompleteObservation(t *testing.T) {
	f := newWorkDelegationFixture(t)
	var task remoteAgentMCPTask
	if err := json.Unmarshal(f.m.execute(t, "delegate", f.args(), allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	f.worker(t)
	f.runner.advance <- struct{}{}
	f.m.execute(t, "task", map[string]any{"server": "local", "task_id": task.ID, "wait_seconds": 3}, nil).data(t)
	f.m.a.turns.Wait()
	finishRecoveryParentForTest(t, f.workHumanFixture)
	if _, err := f.m.a.store.db.Exec(`UPDATE agent_delegation_executions SET last_status='interrupted',query_issue='observation incomplete',stop_state='unconfirmed',stop_attempt='manual-check' WHERE task_id=? AND turn_id=?`, task.ID, task.TurnID); err != nil {
		t.Fatal(err)
	}
	d := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
	in := recoveryInputForTest(f.workHumanFixture, d, "check")
	// 只在收据已经提交后模拟观察落库失败，不阻断前置授权与详情核验。
	if _, err := f.m.a.store.db.Exec(`CREATE TRIGGER fail_recovery_check BEFORE UPDATE ON agent_delegation_executions WHEN EXISTS(SELECT 1 FROM agent_work_recovery_requests WHERE state='checking') BEGIN SELECT RAISE(ABORT,'injected observation failure'); END`); err != nil {
		t.Fatal(err)
	}
	if w := f.request(in, true); w.Code == http.StatusOK {
		var response agentWorkRecoveryResponse
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.State != "partial" {
			t.Fatal("未落库的核查被报告为完整成功", response, err)
		}
	}
	var record agentWorkRecoveryRecord
	var body string
	if err := f.m.a.store.db.QueryRow(`SELECT body FROM agent_work_recovery_requests WHERE request_id=?`, in.RequestID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(body), &record); err != nil || record.State != "partial" || record.TurnID != "" {
		t.Fatal("失败核查没有保留可重试的未完成收据", record, err)
	}
	if _, err := f.m.a.store.db.Exec(`DROP TRIGGER fail_recovery_check`); err != nil {
		t.Fatal(err)
	}
	retried := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, in)
	if retried.State != "checked" || retried.RecoveryID != record.ID || retried.TurnID != "" || !retried.Details.CanContinue {
		t.Fatal("相同请求没有完成原核查或启动了执行", retried)
	}
	again := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, in)
	var count int
	if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_recovery_requests WHERE request_id=?`, in.RequestID).Scan(&count); err != nil || count != 1 || again.RecoveryID != record.ID || again.State != "checked" || again.Details.Lifecycle.Version != retried.Details.Lifecycle.Version {
		t.Fatal("核查重试重复提交生命周期或收据", count, again, err)
	}
	// 旧版本提前落下的 checked 不含完成证明，升级后重试仍要补完原只读核查。
	if _, err := f.m.a.store.db.Exec(`UPDATE agent_work_recovery_requests SET body=json_remove(body,'$.check_complete') WHERE recovery_id=?`, record.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.m.a.store.db.Exec(`UPDATE agent_delegation_executions SET last_status='interrupted',query_issue='legacy incomplete check',stop_state='unconfirmed' WHERE task_id=? AND turn_id=?`, task.ID, task.TurnID); err != nil {
		t.Fatal(err)
	}
	legacy := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, in)
	if legacy.State != "checked" || legacy.RecoveryID != record.ID || !legacy.Details.CanContinue || legacy.Details.Lifecycle.Version != retried.Details.Lifecycle.Version {
		t.Fatal("旧 checked 收据被误认作核查完成证明", legacy)
	}
}

func TestWorkRecoveryQuestionsBudgetCountsRelevantContextOnly(t *testing.T) {
	f := newWorkDelegationFixture(t)
	var task remoteAgentMCPTask
	if err := json.Unmarshal(f.m.execute(t, "delegate", f.args(), allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	f.worker(t)
	f.runner.advance <- struct{}{}
	f.m.execute(t, "task", map[string]any{"server": "local", "task_id": task.ID, "wait_seconds": 3}, nil).data(t)
	f.m.a.turns.Wait()
	finishRecoveryParentForTest(t, f.workHumanFixture)
	// 历史问题由原精确执行拥有；只替换问题事实，不启动更多 Worker。
	insert := func(state string, answered bool, n int) agentAttention {
		t.Helper()
		q := agentAttention{ID: chatmodel.NewID(), Server: "local", TaskID: task.ID, TurnID: task.TurnID, ParentTurn: f.m.turn, Question: fmt.Sprintf("历史问题 %d", n), State: state, Recipient: attentionUser}
		if answered {
			q.Answer = &agentAttentionAnswer{Revision: 1, Text: "已经处理", By: f.m.identity.User.ID, ProcessedAt: 1}
		}
		if _, err := f.m.a.store.db.Exec(`INSERT INTO agent_attentions VALUES(?,?,?,?,?,?,?,?)`, q.ID, chatmodel.NewID(), f.m.identity.User.ID, f.m.origin, q.Server, q.TaskID, q.TurnID, string(mustJSON(t, q))); err != nil {
			t.Fatal(err)
		}
		return q
	}
	for n := 0; n < 40; n++ {
		insert(attentionAcked, true, n)
		insert(attentionExpiry, true, n)
	}
	savedQuestion := insert(attentionAcked, true, 80)
	saved := agentWorkSavedAnswer{Revision: 1, Text: "新回合必须沿用的人工补答", AnsweredBy: f.m.identity.User.ID}
	if _, err := f.m.a.store.db.Exec(`INSERT INTO agent_work_saved_answers VALUES(?,?,?,?,?,?,?,?)`, f.m.identity.User.ID, f.m.origin, f.item.WorkID, savedQuestion.ID, f.item.ItemID, f.item.ItemRevision, saved.Revision, string(mustJSON(t, saved))); err != nil {
		t.Fatal(err)
	}
	d := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
	if !d.Complete || !d.CanContinue || len(d.Questions) != 1 || d.Questions[0].AttentionID != savedQuestion.ID || d.Questions[0].SavedAnswer == nil || d.Questions[0].SavedAnswer.Text != saved.Text {
		t.Fatal("已处理历史占用恢复预算或丢失人工补答", d)
	}
	unanswered := []string{}
	for n := 0; n < 33; n++ {
		unanswered = append(unanswered, insert(attentionExpiry, false, 81+n).ID)
	}
	d = recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
	if !d.Complete || !d.CanContinue || len(d.Questions) != 34 {
		t.Fatal("短小的待补答问题仍被历史条数门禁截断", d)
	}
	for _, id := range unanswered {
		if !slices.ContainsFunc(d.Questions, func(q agentWorkRecoveryQuestion) bool { return q.AttentionID == id }) {
			t.Fatal("遗漏精确执行的待补答问题", id)
		}
	}
	last := insert(attentionExpiry, false, 114)
	answer := recoveryInputForTest(f.workHumanFixture, recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1), "save_answer")
	answer.AttentionID, answer.AnswerText = last.ID, "可以继续补答"
	response := humanWorkResult[agentWorkRecoveryResponse](t, f.workHumanFixture, answer)
	if !response.Details.Complete || !slices.ContainsFunc(response.Details.Questions, func(q agentWorkRecoveryQuestion) bool {
		return q.AttentionID == last.ID && q.SavedAnswer != nil && q.SavedAnswer.Text == answer.AnswerText
	}) {
		t.Fatal("累计问题阻止人工补答", response)
	}
	undelivered := insert(attentionExpiry, true, 115)
	if _, err := f.m.a.store.db.Exec(`UPDATE agent_attentions SET body=json_set(body,'$.answer.processed_at',0) WHERE id=?`, undelivered.ID); err != nil {
		t.Fatal(err)
	}
	pending := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
	if !pending.Complete || !slices.ContainsFunc(pending.Questions, func(q agentWorkRecoveryQuestion) bool { return q.AttentionID == undelivered.ID }) {
		t.Fatal("有答案但未经消费的过期问题被误当成已处理历史", pending)
	}
}
