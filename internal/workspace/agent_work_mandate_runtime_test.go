package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func workMandateTxForTest(t *testing.T, f workHumanFixture, call func(*sql.Tx) error) {
	t.Helper()
	if err := execInTransaction(f.m.a.store.db, call); err != nil {
		t.Fatal(err)
	}
}

func workMandateEventForTest(t *testing.T, f workHumanFixture, mandate string) agentWorkMandateEvent {
	t.Helper()
	var count int
	if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_mandate_events WHERE mandate_id=?`, mandate).Scan(&count); err != nil || count != 1 {
		t.Fatal("expected one exact predecessor event", count, err)
	}
	event, err := readWorkJSON[agentWorkMandateEvent](f.m.a.store.db.QueryRow(`SELECT body FROM agent_work_mandate_events WHERE mandate_id=?`, mandate))
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func requireWorkMandateNoAttemptsForTest(t *testing.T, f workHumanFixture, mandate string, runner *recoveryTurnRunner) {
	t.Helper()
	var attempts int
	if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_mandate_attempts WHERE mandate_id=? AND turn_id<>''`, mandate).Scan(&attempts); err != nil || attempts != 0 || len(runner.started) != 0 {
		t.Fatal("blocked recovery admitted an automatic execution", attempts, err)
	}
	if m := readWorkMandateForTest(t, f, mandate); m.AttemptsUsed != 0 || m.TurnID != "" {
		t.Fatal("blocked recovery consumed an execution budget or fabricated a turn", m)
	}
}

func finishWorkMandatePredecessorForTest(t *testing.T, f workHumanFixture, proveExit bool) {
	t.Helper()
	if err := f.m.a.store.FinishTurn(f.m.origin, f.m.turn, agent.AgentResult{}, errors.New("controlled backend transport interruption"), chatmodel.StatusFailed); err != nil {
		t.Fatal(err)
	}
	f.m.a.liveMu.Lock()
	delete(f.m.a.live, f.m.origin)
	f.m.a.liveMu.Unlock()
	if proveExit {
		if err := f.m.a.recordWorkMandateParentExit(t.Context(), f.m.origin, f.m.turn); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorkMandateEventInterruptionAndStartupDeduplicateExactPredecessor(t *testing.T) {
	f, item := newWorkMandateHTTPFixture(t)
	runner := recoveryRunnerForTest(t, f)
	d := recoveryDetailsForTest(t, f, item.WorkID, 1)
	m := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, d)).Mandate
	if err := f.m.a.store.recordWorkMandateTurnCause(f.m.origin, f.m.turn, "backend_interrupted"); err != nil {
		t.Fatal(err)
	}
	workMandateTxForTest(t, f, func(tx *sql.Tx) error {
		return f.m.a.store.recordWorkMandateRestartTx(t.Context(), tx)
	})
	first := workMandateEventForTest(t, f, m.ID)
	finishWorkMandatePredecessorForTest(t, f, true)
	for _, cause := range []string{"host_shutdown", "backend_interrupted", "host_restart"} {
		workMandateTxForTest(t, f, func(tx *sql.Tx) error {
			return f.m.a.store.recordWorkMandateTurnEndTx(t.Context(), tx, f.m.origin, f.m.turn, "interrupted", cause)
		})
	}
	if final := workMandateEventForTest(t, f, m.ID); final != first || final.SourceTurn != f.m.turn || final.Version != m.Version || final.State != "pending" {
		t.Fatal("restart/interruption deliveries created a second receipt or changed the exact predecessor", first, final)
	}
	requireWorkMandateNoAttemptsForTest(t, f, m.ID, runner)
	f = reopenRecoveryFixtureForTest(t, f, runner)
	workMandateTxForTest(t, f, func(tx *sql.Tx) error { return f.m.a.store.recordWorkMandateRestartTx(t.Context(), tx) })
	if reopened := workMandateEventForTest(t, f, m.ID); reopened != first {
		t.Fatal("real OpenStore/restart scan replaced the persistent receipt", first, reopened)
	}
	requireWorkMandateNoAttemptsForTest(t, f, m.ID, runner)
}

func TestWorkMandateEventManualAndUnknownCausesNeverBecomeStartupAuthority(t *testing.T) {
	for _, cause := range []string{"unknown", "unrecognized-side-effect", "user_stop", "user_takeover", "work_paused", "work_ended", "revoked", "budget_stop", "completed"} {
		t.Run(cause, func(t *testing.T) {
			f, item := newWorkMandateHTTPFixture(t)
			runner := recoveryRunnerForTest(t, f)
			d := recoveryDetailsForTest(t, f, item.WorkID, 1)
			m := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, d)).Mandate
			explicit := cause
			if cause == "completed" {
				explicit = "backend_interrupted"
			}
			if err := f.m.a.store.recordWorkMandateTurnCause(f.m.origin, f.m.turn, explicit); err != nil {
				t.Fatal(err)
			}
			status := chatmodel.StatusStopped
			if cause == "completed" {
				status = chatmodel.StatusCompleted
			}
			if err := f.m.a.store.FinishTurn(f.m.origin, f.m.turn, agent.AgentResult{}, context.Canceled, status); err != nil {
				t.Fatal(err)
			}
			workMandateTxForTest(t, f, func(tx *sql.Tx) error { return f.m.a.store.recordWorkMandateRestartTx(t.Context(), tx) })
			var events int
			if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_mandate_events WHERE mandate_id=?`, m.ID).Scan(&events); err != nil || events != 0 {
				t.Fatal("manual/unknown/completed cause became a recovery event", events, err)
			}
			current := readWorkMandateForTest(t, f, m.ID)
			want := "revoked"
			switch cause {
			case "unknown", "unrecognized-side-effect":
				want = "needs_attention"
			case "budget_stop", "completed":
				want = "active"
			}
			if current.State != want || current.Version < m.Version {
				t.Fatal("terminal cause lost fail-closed/manual priority", current, want)
			}
			requireWorkMandateNoAttemptsForTest(t, f, m.ID, runner)
		})
	}
}

func TestWorkMandateEventUsesLaterItemDelegationParent(t *testing.T) {
	for _, bindFirst := range []bool{false, true} {
		for _, interruptedFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("bind_first=%t/interrupted_first=%t", bindFirst, interruptedFirst), func(t *testing.T) {
				f := newWorkDelegationFixture(t)
				inputTurn := f.m.turn
				if bindFirst {
					callWorkTest(t, f.m, f.m.config, "bind_parent", f.item.agentWorkAssignmentRef).data(t)
				}
				finishRecoveryParentForTest(t, f.workHumanFixture)
				f.m = newFederationCodeModeFixture(t, f.m.remoteFixture)
				f.m.direct = true
				var task remoteAgentMCPTask
				if err := json.Unmarshal(f.m.execute(t, "delegate", f.args(), allowFederationCodeMode).data(t), &task); err != nil {
					t.Fatal(err)
				}
				f.worker(t)
				f.runner.advance <- struct{}{}
				f.m.execute(t, "task", map[string]any{"server": "local", "task_id": task.ID, "wait_seconds": 3}, nil).data(t)
				f.m.a.turns.Wait()
				if interruptedFirst {
					finishWorkMandatePredecessorForTest(t, f.workHumanFixture, true)
					// 授权前已有更新的无关回合，也不能替代本工作的委派父回合。
					other, err := f.m.a.store.beginTurnBy(f.m.origin, "Unrelated manual input", chatmodel.BackendCodex, "", nil, f.m.identity.User.ID)
					if err != nil {
						t.Fatal(err)
					}
					if err = f.m.a.store.FinishTurn(f.m.origin, other.ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
						t.Fatal(err)
					}
				}
				d := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
				response := workMandateHTTPResultForTest(t, f.workHumanFixture, workMandateAuthorizeInputForTest(f.workHumanFixture, d))
				m := readWorkMandateForTest(t, f.workHumanFixture, response.Mandate.ID)
				if m.SourceTurn != f.m.turn || m.SourceTurn == inputTurn {
					t.Fatal("item delegation did not retain the later exact parent", m.SourceTurn, inputTurn, f.m.turn)
				}
				if !interruptedFirst {
					finishWorkMandatePredecessorForTest(t, f.workHumanFixture, true)
				}
				event := workMandateEventForTest(t, f.workHumanFixture, m.ID)
				if event.SourceTurn != f.m.turn || event.State != "pending" || event.Cause != "backend_interrupted" {
					t.Fatal("later item delegation parent interruption lost recovery event", event)
				}
				runner := recoveryRunnerForTest(t, f.workHumanFixture)
				if err := f.m.a.processWorkMandateEvent(t.Context(), event); err != nil {
					t.Fatal(err)
				}
				waitRecoveryRun(t, runner)
				runner.release <- struct{}{}
				f.m.a.turns.Wait()
				if done := readWorkMandateForTest(t, f.workHumanFixture, m.ID); done.AttemptsUsed != 1 || done.TurnID != "" || done.SpentActiveSeconds < 1 {
					t.Fatal("delegation parent did not lead to one settled attempt", done)
				}
			})
		}
	}
}

func TestWorkMandateLatestParentAfterManualRecovery(t *testing.T) {
	f, item := newWorkMandateHTTPFixture(t)
	finishRecoveryParentForTest(t, f)
	runner := recoveryRunnerForTest(t, f)
	d := recoveryDetailsForTest(t, f, item.WorkID, 1)
	humanWorkResult[agentWorkRecoveryResponse](t, f, recoveryInputForTest(f, d, "continue"))
	run := waitRecoveryRun(t, runner)
	remoteWorkCall(t, f.m.a, run.request.MCP, "bind_parent", item.agentWorkAssignmentRef).data(t)
	runner.release <- struct{}{}
	f.m.a.turns.Wait()
	f.m = newFederationCodeModeFixture(t, f.m.remoteFixture)
	remoteWorkCall(t, f.m.a, f.m.config, "bind_parent", item.agentWorkAssignmentRef).data(t)
	d = recoveryDetailsForTest(t, f, item.WorkID, 1)
	m := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, d)).Mandate
	finishWorkMandatePredecessorForTest(t, f, true)
	if event := workMandateEventForTest(t, f, m.ID); event.SourceTurn != f.m.turn {
		t.Fatal("old recovery superseded the newer parent", event)
	}
}

func TestWorkMandateMonitorBetweenFinishAndSettlement(t *testing.T) {
	f, item := newWorkMandateHTTPFixture(t)
	runner := recoveryRunnerForTest(t, f)
	in := workMandateAuthorizeInputForTest(f, recoveryDetailsForTest(t, f, item.WorkID, 1))
	in["max_attempts"] = 2
	m := workMandateHTTPResultForTest(t, f, in).Mandate
	finishWorkMandatePredecessorForTest(t, f, true)
	if err := f.m.a.processWorkMandateEvent(t.Context(), workMandateEventForTest(t, f, m.ID)); err != nil {
		t.Fatal(err)
	}
	run := waitRecoveryRun(t, runner)
	if err := f.m.a.store.FinishTurn(f.m.origin, run.request.TurnID, agent.AgentResult{}, errors.New("interrupted"), chatmodel.StatusFailed); err != nil {
		t.Fatal(err)
	}
	f.m.a.checkActiveWorkMandates(t.Context())
	if current := readWorkMandateForTest(t, f, m.ID); current.State != "active" || run.ctx.Err() != nil {
		t.Fatal("terminal attempt invalidated the remaining authorization", current.State, current.Reason)
	}
}

func TestWorkMandateSignedRemotePredecessor(t *testing.T) {
	for _, state := range []string{"pending", "acceptance_invalidated"} {
		t.Run(state, func(t *testing.T) { runSignedRemoteRecovery(t, state) })
	}
}

func runSignedRemoteRecovery(t *testing.T, state string) {
	m, input, _, _ := remoteCandidateFixture(t)
	testAgent(t, m.a.store)
	m.b.turns.Wait()
	candidate := captureCandidateForTest(t, m, input)
	var reports struct{ Items []agentWorkReport }
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "reports", input.Execution).data(t), &reports); err != nil || len(reports.Items) != 1 {
		t.Fatal("missing signed report", err)
	}
	submission := submitCandidateForTest(t, m, candidate, reports.Items[0], chatmodel.NewID())
	token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	m.identity = identity
	f := workHumanFixture{m: m, token: token, candidate: candidate, submission: submission}
	if state == "acceptance_invalidated" {
		recoveryAcceptanceForTest(t, f, true)
		remoteWorkCall(t, m.a, m.config, "parent_summary", map[string]any{"server": m.peer, "task_id": input.Execution.TaskID, "turn_id": input.Execution.TurnID, "status": "failed", "reason": "Late failed result"}).data(t)
	}
	runner := recoveryRunnerForTest(t, f)
	d := recoveryDetailsForTest(t, f, candidate.WorkID, 1)
	auth := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, d)).Mandate
	finishWorkMandatePredecessorForTest(t, f, true)
	if err := m.a.processWorkMandateEvent(t.Context(), workMandateEventForTest(t, f, auth.ID)); err != nil {
		t.Fatal("completed remote worker blocked recovery", err, readWorkMandateForTest(t, f, auth.ID).Reason)
	}
	run := waitRecoveryRun(t, runner)
	remoteWorkCall(t, m.a, run.request.MCP, "reports", input.Execution).data(t)
	m.config, m.turn = run.request.MCP, run.request.TurnID
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", remoteWorkArgs(m, d.Remaining[0]), allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	worker := m.b.runner.(*agentTaskMessageTestRunner)
	select {
	case <-worker.started:
	case <-time.After(3 * time.Second):
		t.Fatal("replacement worker did not start")
	}
	worker.advance <- struct{}{}
	m.b.turns.Wait()
	ref := agentWorkExecutionRef{Server: m.peer, TaskID: task.ID, TurnID: task.TurnID}
	remoteWorkCall(t, m.a, m.config, "replace_execution", agentWorkReplaceInput{Source: input.Execution, Target: ref, Reason: "Use the new result"}).data(t)
	input.Execution, input.RequestID = ref, chatmodel.NewID()
	fresh := captureCandidateForTest(t, m, input)
	f.candidate = fresh
	f.submission = submitCandidateForTest(t, m, fresh, readyCandidateReport(t, m, fresh), chatmodel.NewID())
	recoveryAcceptanceForTest(t, f, true)
	retry := f.submission.Request
	remoteWorkCall(t, m.a, m.config, "submit_candidate", retry).data(t)
	retry.RequestID = chatmodel.NewID()
	if !remoteWorkCall(t, m.a, m.config, "submit_candidate", retry).Result.IsError {
		t.Fatal("resubmitted a result accepted during the recovery turn")
	}
}

func TestWorkMandateEventDoesNotBorrowUnrelatedLatestTurn(t *testing.T) {
	f, item := newWorkMandateHTTPFixture(t)
	runner := recoveryRunnerForTest(t, f)
	d := recoveryDetailsForTest(t, f, item.WorkID, 1)
	m := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, d)).Mandate
	finishRecoveryParentForTest(t, f)
	other, err := f.m.a.store.beginTurnBy(f.m.origin, "Unrelated manual input, not this work's execution", chatmodel.BackendCodex, "", nil, f.m.identity.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.m.a.store.recordWorkMandateTurnCause(f.m.origin, other.ID, "backend_interrupted"); err != nil {
		t.Fatal(err)
	}
	workMandateTxForTest(t, f, func(tx *sql.Tx) error { return f.m.a.store.recordWorkMandateRestartTx(t.Context(), tx) })
	if err := f.m.a.store.FinishTurn(f.m.origin, other.ID, agent.AgentResult{}, errors.New("other turn transport failure"), chatmodel.StatusFailed); err != nil {
		t.Fatal(err)
	}
	workMandateTxForTest(t, f, func(tx *sql.Tx) error { return f.m.a.store.recordWorkMandateRestartTx(t.Context(), tx) })
	var events int
	if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_mandate_events WHERE mandate_id=?`, m.ID).Scan(&events); err != nil || events != 0 {
		t.Fatal("same-chat unrelated turn triggered another work's authorization", events, err)
	}
	if current := readWorkMandateForTest(t, f, m.ID); current.SourceTurn != f.m.turn || current.State != "active" {
		t.Fatal("latest unrelated input replaced the exact source", current)
	}
	requireWorkMandateNoAttemptsForTest(t, f, m.ID, runner)
}

func TestWorkMandateRuntimeProductionEventAdmitsOneBoundedTurnAndCurrentMCP(t *testing.T) {
	f, item := newWorkMandateHTTPFixture(t)
	runner := recoveryRunnerForTest(t, f)
	d := recoveryDetailsForTest(t, f, item.WorkID, 1)
	m := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, d)).Mandate
	finishWorkMandatePredecessorForTest(t, f, true)
	event := workMandateEventForTest(t, f, m.ID)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	start, results := make(chan struct{}), make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- f.m.a.processWorkMandateEvent(ctx, event)
		}()
	}
	close(start)
	winners := 0
	for range 2 {
		select {
		case err := <-results:
			if err == nil {
				winners++
			}
		case <-time.After(5 * time.Second):
			t.Fatal("concurrent production event admission did not finish")
		}
	}
	if winners != 1 {
		t.Fatal("concurrent predecessor delivery did not have one admission winner", winners)
	}
	run := waitRecoveryRun(t, runner)
	current := readWorkMandateForTest(t, f, m.ID)
	if current.AttemptsUsed != 1 || current.Version != m.Version || current.SourceTurn != run.request.TurnID || current.TurnID != run.request.TurnID || run.request.TurnID == f.m.turn || !run.request.FreshSession || run.request.MCP == nil {
		t.Fatal("event did not atomically bind one fresh automatic execution", current, run.request)
	}
	remoteWorkCall(t, f.m.a, run.request.MCP, "bind_parent", item.agentWorkAssignmentRef).data(t)
	if !remoteWorkCall(t, f.m.a, f.m.config, "bind_parent", item.agentWorkAssignmentRef).Result.IsError {
		t.Fatal("old temporary grant was inherited by automatic recovery")
	}
	if err := f.m.a.processWorkMandateEvent(ctx, event); err == nil {
		t.Fatal("admitted predecessor event was admitted twice")
	}
	if after := readWorkMandateForTest(t, f, m.ID); after.AttemptsUsed != 1 || after.TurnID != current.TurnID || after.State != "active" || len(runner.started) != 0 {
		t.Fatal("late duplicate replaced or canceled the winning automatic turn", after)
	}
	latest := recoveryDetailsForTest(t, f, item.WorkID, 1)
	if latest.Overview.Counters["done"] != 0 || latest.AutoRecovery == nil || len(latest.AutoRecovery.Attempts) != 1 || !latest.AutoRecovery.Complete {
		t.Fatal("runtime claimed acceptance or lost bounded exact attempt detail", latest)
	}
	f.m.a.turnMu.Lock()
	control := f.m.a.activeTurns[f.m.origin]
	f.m.a.turnMu.Unlock()
	if control == nil || control.id != run.request.TurnID {
		t.Fatal("automatic turn has no exact owned control")
	}
	select {
	case runner.release <- struct{}{}:
	case <-time.After(3 * time.Second):
		t.Fatal("controlled automatic execution did not accept release")
	}
	select {
	case <-control.done:
	case <-time.After(5 * time.Second):
		t.Fatal("automatic execution did not finish real cleanup")
	}
	finished := readWorkMandateForTest(t, f, m.ID)
	if finished.Version != m.Version || finished.AttemptsUsed != 1 || finished.TurnID != "" || finished.SpentActiveSeconds < 1 || finished.summary().State != "exhausted" {
		t.Fatal("real exit did not settle finite budget without advancing authorization generation", finished)
	}
	f.m.a.runWorkMandateRound(t.Context())
	if final := workMandateEventForTest(t, f, m.ID); final.State != "admitted" || len(runner.started) != 0 {
		t.Fatal("normal completion/reconciliation revived the old predecessor", final)
	}
}

func workMandateAuthorityRoundTripForTest(f workHumanFixture, change string) error {
	db, user := f.m.a.store.db, f.m.identity.User.ID
	switch change {
	case "user-roundtrip":
		if _, err := db.Exec(`UPDATE users SET disabled=1 WHERE id=?`, user); err != nil {
			return err
		}
		_, err := db.Exec(`UPDATE users SET disabled=0 WHERE id=?`, user)
		return err
	case "membership-roundtrip":
		if _, err := db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, f.m.project, user); err != nil {
			return err
		}
		_, err := db.Exec(`INSERT INTO project_members VALUES(?,?)`, f.m.project, user)
		return err
	case "permission-roundtrip":
		var mode string
		err := db.QueryRow(`SELECT mode FROM project_permission_preferences WHERE project_id=? AND backend='codex'`, f.m.project).Scan(&mode)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, e := db.Exec(`INSERT INTO project_permission_preferences(project_id,backend,mode) VALUES(?,'codex','plan') ON CONFLICT(project_id,backend) DO UPDATE SET mode=excluded.mode`, f.m.project); e != nil {
			return e
		}
		if errors.Is(err, sql.ErrNoRows) {
			_, err = db.Exec(`DELETE FROM project_permission_preferences WHERE project_id=? AND backend='codex'`, f.m.project)
		} else {
			_, err = db.Exec(`UPDATE project_permission_preferences SET mode=? WHERE project_id=? AND backend='codex'`, mode, f.m.project)
		}
		return err
	case "agent-roundtrip":
		var body string
		if err := db.QueryRow(`SELECT body FROM agents WHERE backend='codex'`).Scan(&body); err != nil {
			return err
		}
		if _, err := db.Exec(`UPDATE agents SET body=json_set(body,'$.enabled',json('false')) WHERE backend='codex'`); err != nil {
			return err
		}
		_, err := db.Exec(`UPDATE agents SET body=? WHERE backend='codex'`, body)
		return err
	}
	return errors.New("Unknown authority round trip")
}

func TestWorkMandateRuntimeUnknownExitScopeAndBudgetFailClosed(t *testing.T) {
	for _, change := range []string{"exit_unproven", "foreign_host_unclosed", "model", "config", "shared_queue", "shared_queue_during_cleanup", "expired", "attempts", "active-time", "unsettled", "user-roundtrip", "membership-roundtrip", "permission-roundtrip", "agent-roundtrip"} {
		t.Run(change, func(t *testing.T) {
			f, item := newWorkMandateHTTPFixture(t)
			runner := recoveryRunnerForTest(t, f)
			d := recoveryDetailsForTest(t, f, item.WorkID, 1)
			m := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, d)).Mandate
			finishWorkMandatePredecessorForTest(t, f, change != "exit_unproven")
			event := workMandateEventForTest(t, f, m.ID)
			frozen := readWorkMandateForTest(t, f, m.ID)
			switch change {
			case "user-roundtrip", "membership-roundtrip", "permission-roundtrip", "agent-roundtrip":
				// 在最终准入前的原生清理窗口撤销并恢复，当前值相同仍须拒绝。
				runner.cleanup = func() error { return workMandateAuthorityRoundTripForTest(f, change) }
			case "foreign_host_unclosed":
				if _, err := f.m.a.store.db.Exec(`UPDATE agent_work_mandate_parent_exits SET host_id=?,host_closed=0 WHERE origin_chat=? AND turn_id=?`, chatmodel.NewID(), f.m.origin, f.m.turn); err != nil {
					t.Fatal(err)
				}
			case "model":
				runner.cleanup = func() error {
					// Make the real preparation interval observable without a
					// fake clock or an unbounded synchronization gate.
					time.Sleep(2 * time.Millisecond)
					_, err := f.m.a.store.db.Exec(`UPDATE sessions SET model='other-model' WHERE id=?`, f.m.origin)
					return err
				}
			case "config":
				if err := f.m.a.store.saveAgentConfigChoices(f.m.origin, chatmodel.AgentConfigSettings{"model": json.RawMessage(`"changed-model"`)}); err != nil {
					t.Fatal(err)
				}
			case "shared_queue", "shared_queue_during_cleanup":
				shared, err := f.m.a.store.CreateChat(f.m.identity.User.ID, item.Project, chatmodel.BackendCodex)
				if err != nil {
					t.Fatal(err)
				}
				enqueue := func() error {
					f.m.a.queueMu.Lock()
					defer f.m.a.queueMu.Unlock()
					if f.m.a.queues == nil {
						f.m.a.queues = map[string][]*queuedMessage{}
					}
					f.m.a.queues[shared.ID] = []*queuedMessage{{id: chatmodel.NewID(), input: messageInput{Message: "Authorized human input"}}}
					return nil
				}
				t.Cleanup(func() {
					f.m.a.queueMu.Lock()
					delete(f.m.a.queues, shared.ID)
					f.m.a.queueMu.Unlock()
				})
				if change == "shared_queue" {
					_ = enqueue()
				} else {
					runner.cleanup = enqueue
				}
			case "unsettled":
				frozen.TurnID = event.SourceTurn
			case "expired":
				frozen.ExpiresAt = workRecoveryNow() - 1
			case "attempts":
				frozen.AttemptsUsed = frozen.MaxAttempts
			case "active-time":
				frozen.SpentActiveSeconds = frozen.MaxActiveSeconds
			}
			if change == "expired" || change == "attempts" || change == "active-time" || change == "unsettled" {
				workMandateTxForTest(t, f, func(tx *sql.Tx) error { return writeWorkMandate(t.Context(), tx, frozen) })
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := f.m.a.processWorkMandateEvent(ctx, event); err == nil {
				t.Fatal("unsafe/stale event started an automatic execution", change)
			}
			f.m.a.runWorkMandateRound(ctx)
			var actors int
			if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM turn_actors WHERE session_id=? AND actor_kind='work_recovery'`, f.m.origin).Scan(&actors); err != nil || actors != 0 || len(runner.started) != 0 {
				t.Fatal("fail-closed event still ran an automatic actor/provider", actors, err)
			}
			current := readWorkMandateForTest(t, f, m.ID)
			if current.Version != frozen.Version || current.AttemptsUsed != frozen.AttemptsUsed || current.SpentActiveSeconds < frozen.SpentActiveSeconds || current.TurnID != frozen.TurnID {
				t.Fatal("failure changed generation or reset/spent execution budget", current, frozen)
			}
			if blocked := workMandateEventForTest(t, f, m.ID); blocked.State == "pending" || blocked.State == "claimed" {
				t.Fatal("blocked event remained eligible for periodic retries", change, blocked)
			}
			if change == "model" && current.SpentActiveSeconds < 1 {
				t.Fatal("real claimed preparation failure was treated as free active time", current)
			}
		})
	}
}

func TestWorkMandateRuntimeActiveAuthorityMonitorStopsOnlyOwnedTurn(t *testing.T) {
	for _, change := range []string{"membership", "expired", "active-time", "user-roundtrip", "membership-roundtrip", "permission-roundtrip", "agent-roundtrip"} {
		t.Run(change, func(t *testing.T) {
			f, item := newWorkMandateHTTPFixture(t)
			runner := recoveryRunnerForTest(t, f)
			d := recoveryDetailsForTest(t, f, item.WorkID, 1)
			m := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, d)).Mandate
			finishWorkMandatePredecessorForTest(t, f, true)
			event := workMandateEventForTest(t, f, m.ID)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := f.m.a.processWorkMandateEvent(ctx, event); err != nil {
				t.Fatal(err)
			}
			run := waitRecoveryRun(t, runner)
			other, err := f.m.a.store.CreateChat(f.m.identity.User.ID, f.m.project, chatmodel.BackendCodex)
			if err != nil {
				t.Fatal(err)
			}
			f.m.a.turnMu.Lock()
			owned := f.m.a.activeTurns[f.m.origin]
			_, healthy := f.m.a.registerTurn(t.Context(), other.ID, chatmodel.NewID())
			f.m.a.turnMu.Unlock()
			t.Cleanup(func() {
				healthy.cancel()
				f.m.a.releaseTurn(other.ID, healthy)
			})
			if owned == nil || owned.id != run.request.TurnID {
				t.Fatal("automatic execution lost its exact owned control")
			}
			current := readWorkMandateForTest(t, f, m.ID)
			switch change {
			case "user-roundtrip", "membership-roundtrip", "permission-roundtrip", "agent-roundtrip":
				err = workMandateAuthorityRoundTripForTest(f, change)
			case "membership":
				_, err = f.m.a.store.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, f.m.project, f.m.identity.User.ID)
			case "expired":
				current.ExpiresAt = workRecoveryNow() - 1
			case "active-time":
				current.SpentActiveSeconds = current.MaxActiveSeconds
			}
			if err != nil {
				t.Fatal(err)
			}
			if change != "membership" {
				workMandateTxForTest(t, f, func(tx *sql.Tx) error { return writeWorkMandate(t.Context(), tx, current) })
			}
			// This is the bounded production supervision check, without asking
			// the model to call another MCP operation to discover lost authority.
			f.m.a.checkActiveWorkMandates(ctx)
			select {
			case <-run.ctx.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("active automatic turn did not discover expired/lost authority")
			}
			select {
			case <-owned.done:
			case <-time.After(5 * time.Second):
				t.Fatal("owned automatic turn did not finish actual cancellation cleanup")
			}
			if healthy.ctx.Err() != nil {
				t.Fatal("authority monitor canceled an unrelated healthy turn")
			}
			if final := readWorkMandateForTest(t, f, m.ID); final.AttemptsUsed != 1 || final.Version != m.Version || final.TurnID != "" || final.SpentActiveSeconds < current.SpentActiveSeconds {
				t.Fatal("monitor cancellation reset budget, generation, or exact owned cleanup", final)
			}
		})
	}
}

func TestWorkMandateRuntimeStartupCannotResetUnsettledAutomaticTime(t *testing.T) {
	for _, state := range []string{"reserved", "running", "finished"} {
		t.Run(state, func(t *testing.T) {
			f, item := newWorkMandateHTTPFixture(t)
			runner := recoveryRunnerForTest(t, f)
			d := recoveryDetailsForTest(t, f, item.WorkID, 1)
			m := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, d)).Mandate
			frozen := readWorkMandateForTest(t, f, m.ID)
			event := agentWorkMandateEvent{ID: chatmodel.NewID(), MandateID: m.ID, Version: m.Version, SourceTurn: frozen.SourceTurn, Cause: "backend_interrupted", State: "claimed"}
			attempt := agentWorkMandateAttempt{ID: chatmodel.NewID(), EventID: event.ID, MandateID: m.ID, Version: m.Version, SourceTurn: frozen.SourceTurn, State: state, StartedAt: workRecoveryNow() - 5000}
			frozen.SpentActiveSeconds = 7
			if state != "reserved" {
				// 通过生产逻辑完成钩子进入 finished，故意保留实际退出/计账前的崩溃窗口。
				attempt.State = "running"
				event.State = "admitted"
				attempt.TurnID = chatmodel.NewID()
				frozen.AttemptsUsed = 1
				frozen.TurnID, frozen.SourceTurn = attempt.TurnID, attempt.TurnID
			}
			// Persist the uncertain reservation/admission boundary, not an old
			// grant or history. Without an actor, startup must still hand back.
			workMandateTxForTest(t, f, func(tx *sql.Tx) error {
				if err := writeWorkMandate(t.Context(), tx, frozen); err != nil {
					return err
				}
				if err := writeWorkMandateEvent(t.Context(), tx, event); err != nil {
					return err
				}
				return writeWorkMandateAttempt(t.Context(), tx, attempt)
			})
			if state == "finished" {
				workMandateTxForTest(t, f, func(tx *sql.Tx) error {
					return f.m.a.store.recordWorkMandateTurnEndTx(t.Context(), tx, f.m.origin, attempt.TurnID, "completed", "unknown")
				})
				logical, err := readWorkJSON[agentWorkMandateAttempt](f.m.a.store.db.QueryRow(`SELECT body FROM agent_work_mandate_attempts WHERE attempt_id=?`, attempt.ID))
				if err != nil || logical.State != "finished" || logical.FinishedAt != 0 {
					t.Fatal("fixture did not reach production logical-finish before actual settlement", logical, err)
				}
			}
			f = reopenRecoveryFixtureForTest(t, f, runner)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			f.m.a.reconcileWorkMandateStartup(ctx)
			f.m.a.runWorkMandateRound(ctx)
			current := readWorkMandateForTest(t, f, m.ID)
			if current.State != "needs_attention" || current.Version != m.Version || current.AttemptsUsed != frozen.AttemptsUsed || current.SpentActiveSeconds < frozen.SpentActiveSeconds || current.TurnID != attempt.TurnID || len(runner.started) != 0 {
				t.Fatal("restart replayed an uncertain actor/reservation or reset automatic time", current)
			}
			if state != "reserved" && current.SpentActiveSeconds < current.MaxActiveSeconds {
				t.Fatal("unsettled admitted execution recovered free time", current)
			}
			if blocked := workMandateEventForTest(t, f, m.ID); blocked.State != "needs_attention" {
				t.Fatal("restart left the uncertain event replayable", blocked)
			}
			latest := recoveryDetailsForTest(t, f, item.WorkID, 1)
			if latest.Overview.Counters["done"] != 0 || latest.AutoRecovery == nil || len(latest.AutoRecovery.Attempts) != 1 || latest.AutoRecovery.Attempts[0].ID != attempt.ID {
				t.Fatal("restart lost exact attempt responsibility or invented acceptance", latest)
			}
		})
	}
}

func TestWorkMandateRuntimeManualPauseEndContinueAndRevokeWinLateEvent(t *testing.T) {
	for _, operation := range []string{"pause", "end", "continue", "revoke_auto_recovery"} {
		t.Run(operation, func(t *testing.T) {
			f, item := newWorkMandateHTTPFixture(t)
			runner := recoveryRunnerForTest(t, f)
			d := recoveryDetailsForTest(t, f, item.WorkID, 1)
			m := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, d)).Mandate
			finishWorkMandatePredecessorForTest(t, f, true)
			event := workMandateEventForTest(t, f, m.ID)
			var manual recoveryTurnRun
			if operation == "revoke_auto_recovery" {
				workMandateHTTPResultForTest(t, f, workMandateRevokeInputForTest(f, item.WorkID, m))
			} else {
				latest := recoveryDetailsForTest(t, f, item.WorkID, 1)
				in := recoveryInputForTest(f, latest, operation)
				if operation != "continue" {
					in.Reason = "Explicit human decision wins over the old recovery event"
				}
				humanWorkResult[agentWorkRecoveryResponse](t, f, in)
				if operation == "continue" {
					manual = waitRecoveryRun(t, runner)
				}
			}
			before := recoveryDetailsForTest(t, f, item.WorkID, 1)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := f.m.a.processWorkMandateEvent(ctx, event); err == nil {
				t.Fatal("late automatic event overrode the manual decision", operation)
			}
			after := recoveryDetailsForTest(t, f, item.WorkID, 1)
			if after.Lifecycle != before.Lifecycle || after.Overview.Counters["done"] != 0 || len(runner.started) != 0 || manual.ctx != nil && manual.ctx.Err() != nil {
				t.Fatal("late event changed human lifecycle or canceled the healthy manual turn", before, after)
			}
			requireWorkMandateNoAttemptsForTest(t, f, m.ID, runner)
		})
	}
}
