package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	chatmodel "spool/internal/model"
)

// preparing 与 turn 共同使用 App.turnMu/running/WaitGroup；监督循环本身不是执行额度。
type workMandateRuntime struct {
	ctx              context.Context
	cancel           context.CancelFunc
	done             chan struct{}
	wake             chan struct{}
	preparing        map[string]*workMandatePreparation
	hostID           string
	executionCancels map[string]workMandateExecutionCancel
}
type workMandateExecutionCancel struct {
	authority workMandateAuthority
	cancel    context.CancelFunc
}
type workMandateExecutionContextKey struct{}

func (a *App) initWorkMandateRuntime() {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	if a.workMandates == nil {
		a.workMandates = &workMandateRuntime{wake: make(chan struct{}, 1), preparing: map[string]*workMandatePreparation{}, hostID: chatmodel.NewID(), executionCancels: map[string]workMandateExecutionCancel{}}
	}
}
func (a *App) startWorkMandateRuntime(ctx context.Context) {
	a.initWorkMandateRuntime()
	a.turnMu.Lock()
	r := a.workMandates
	if r.ctx != nil {
		a.turnMu.Unlock()
		return
	}
	r.ctx, r.cancel = context.WithCancel(ctx)
	r.done = make(chan struct{})
	a.turnMu.Unlock()
	go func() {
		defer close(r.done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		a.reconcileWorkMandateStartup(r.ctx)
		for {
			a.runWorkMandateRound(r.ctx)
			select {
			case <-r.ctx.Done():
				return
			case <-r.wake:
			case <-ticker.C:
			}
		}
	}()
}
func (a *App) closeWorkMandateRuntime() {
	a.turnMu.Lock()
	r := a.workMandates
	var done chan struct{}
	if r != nil && r.cancel != nil {
		r.cancel()
		done = r.done
	}
	a.turnMu.Unlock()
	if done != nil {
		<-done
	}
}
func (a *App) wakeWorkMandates() {
	a.turnMu.Lock()
	r := a.workMandates
	a.turnMu.Unlock()
	if r != nil {
		select {
		case r.wake <- struct{}{}:
		default:
		}
	}
}
func (a *App) cancelWorkMandate(id string) {
	a.turnMu.Lock()
	if a.workMandates != nil {
		for _, execution := range a.workMandates.executionCancels {
			if execution.authority.MandateID == id {
				execution.cancel()
			}
		}
	}
	a.turnMu.Unlock()
	a.cancelWorkMandateControls(id)
	a.wakeWorkMandates()
}
func (a *App) cancelWorkMandatesForWork(user, origin, work string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := a.store.db.QueryContext(ctx, `SELECT mandate_id FROM agent_work_mandates WHERE user_id=? AND origin_chat=? AND work_id=? ORDER BY created_at DESC LIMIT 65`, user, origin, work)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) != nil {
			break
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		a.cancelWorkMandate(id)
	}
}

func (a *App) runWorkMandateRound(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	// 当前租约失效只取消自动来源，不能继续后台准入。
	if a.adminService != nil {
		var owner string
		var expires int64
		if err := a.store.db.QueryRowContext(ctx, `SELECT token,expires_at FROM runtime_lease WHERE id=1`).Scan(&owner, &expires); err != nil || owner != a.adminService.lease || expires <= workRecoveryNow() {
			a.cancelAllWorkMandates()
			return
		}
	}
	a.checkActiveWorkMandates(ctx)
	a.publishWorkMandateNotifications(ctx)
	// 人工/既有执行优先，等待真实回收，不从 context 已取消猜退出。
	a.turnMu.Lock()
	busy := len(a.activeTurns) > 0
	for _, retiring := range a.retiringTurns {
		busy = busy || len(retiring) > 0
	}
	a.turnMu.Unlock()
	if busy {
		return
	}
	rows, err := a.store.db.QueryContext(ctx, `SELECT body FROM agent_work_mandate_events WHERE state='pending' ORDER BY rowid LIMIT 16`)
	if err != nil {
		return
	}
	events := []agentWorkMandateEvent{}
	for rows.Next() {
		var b []byte
		var event agentWorkMandateEvent
		if err = rows.Scan(&b); err == nil {
			err = json.Unmarshal(b, &event)
		}
		if err != nil {
			break
		}
		events = append(events, event)
	}
	rows.Close()
	if err != nil {
		return
	}
	for _, event := range events {
		if ctx.Err() != nil {
			return
		}
		a.turnMu.Lock()
		busy := len(a.activeTurns) > 0
		for _, retiring := range a.retiringTurns {
			busy = busy || len(retiring) > 0
		}
		a.turnMu.Unlock()
		if busy {
			return
		}
		_ = a.processWorkMandateEvent(ctx, event)
	}
}
func (a *App) cancelAllWorkMandates() {
	a.turnMu.Lock()
	var ids []string
	for _, p := range a.workMandates.preparing {
		ids = append(ids, p.authority.MandateID)
	}
	for _, control := range a.activeTurns {
		if control.mandate != nil {
			ids = append(ids, control.mandate.MandateID)
		}
	}
	for _, retiring := range a.retiringTurns {
		for control := range retiring {
			if control.mandate != nil {
				ids = append(ids, control.mandate.MandateID)
			}
		}
	}
	a.turnMu.Unlock()
	for _, id := range ids {
		a.cancelWorkMandate(id)
	}
}

func (a *App) checkActiveWorkMandates(ctx context.Context) {
	a.turnMu.Lock()
	authorities := map[string]workMandateAuthority{}
	for _, p := range a.workMandates.preparing {
		authorities[p.authority.AttemptID] = p.authority
	}
	for _, control := range a.activeTurns {
		if control.mandate != nil {
			authorities[control.mandate.AttemptID] = *control.mandate
		}
	}
	a.turnMu.Unlock()
	for _, authority := range authorities {
		if ctx.Err() != nil {
			return
		}
		checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		// 原生来源环境只在事务外读取。
		checkCtx = context.WithValue(checkCtx, workRecoveryDSHSourceKey{}, a.store.dshSourceEnvironment())
		_, err := a.withWorkMandateOperation(checkCtx, authority, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
			return nil, a.store.checkWorkMandateAuthorityTx(checkCtx, tx, authority)
		})
		cancel()
		if err != nil && a.invalidateActiveWorkMandate(authority) {
			a.cancelWorkMandate(authority.MandateID)
		}
	}
}

// 监测失效先保留明确的预算/失权事实，再请求停止；停止请求不结算实际退出时间。
func (a *App) invalidateActiveWorkMandate(authority workMandateAuthority) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a.store.mu.Lock()
	defer a.store.mu.Unlock()
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return true
	}
	defer tx.Rollback()
	m, err := readWorkJSON[agentWorkMandate](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_mandates WHERE mandate_id=?`, authority.MandateID))
	if err != nil || m.Version != authority.Version || m.State != "active" {
		return true
	}
	// FinishTurn 先记录逻辑终态，真实退出及控制释放稍后发生。旧快照不能使下一次尝试失权。
	var state string
	err = tx.QueryRowContext(ctx, `SELECT state FROM agent_work_mandate_attempts WHERE attempt_id=? AND mandate_id=? AND mandate_version=?`,
		authority.AttemptID, m.ID, m.Version).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) || state == "finished" || state == "interrupted" {
		return false
	}
	if err != nil {
		return true
	}
	switch m.summary().State {
	case "expired", "exhausted":
		if m.TurnID != "" {
			if err = a.store.recordWorkMandateTurnEndTx(ctx, tx, m.OriginChat, m.TurnID, "running", "budget_stop"); err != nil {
				return true
			}
		}
		m.State, m.Reason = m.summary().State, "budget_exhausted"
	default:
		m.State, m.Reason = "needs_attention", "authority_changed"
	}
	if writeWorkMandate(ctx, tx, m) == nil {
		_ = tx.Commit()
	}
	return true
}

// 崩溃后的已准入/未知预留不能重放，也不把未结算时间恢复成免费额度。
func (a *App) reconcileWorkMandateStartup(ctx context.Context) {
	a.store.mu.Lock()
	defer a.store.mu.Unlock()
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT body FROM agent_work_mandate_attempts WHERE state IN ('preparing','reserved','running','interrupted','finished') AND COALESCE(json_extract(body,'$.finished_at'),0)=0 ORDER BY rowid LIMIT 65`)
	if err != nil {
		return
	}
	var values []agentWorkMandateAttempt
	for rows.Next() {
		var b []byte
		var attempt agentWorkMandateAttempt
		if err = rows.Scan(&b); err == nil {
			err = json.Unmarshal(b, &attempt)
		}
		if err != nil {
			break
		}
		values = append(values, attempt)
	}
	rows.Close()
	if err != nil {
		return
	}
	for _, attempt := range values {
		m, e := readWorkJSON[agentWorkMandate](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_mandates WHERE mandate_id=?`, attempt.MandateID))
		if e != nil {
			return
		}
		attempt.State = "needs_attention"
		attempt.Reason = "restart_execution_unverified"
		if attempt.TurnID != "" {
			m.SpentActiveSeconds = max(m.SpentActiveSeconds, m.MaxActiveSeconds)
		}
		if m.State == "active" {
			m.State = "needs_attention"
			m.Reason = attempt.Reason
		}
		if writeWorkMandateAttempt(ctx, tx, attempt) != nil || writeWorkMandate(ctx, tx, m) != nil {
			return
		}
		event, e := readWorkJSON[agentWorkMandateEvent](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_mandate_events WHERE event_id=?`, attempt.EventID))
		if e == nil {
			event.State = "needs_attention"
			if updateWorkMandateEvent(ctx, tx, event) != nil {
				return
			}
		}
	}
	_ = tx.Commit()
}

func (a *App) processWorkMandateEvent(ctx context.Context, event agentWorkMandateEvent) error {
	m, err := readWorkJSON[agentWorkMandate](a.store.db.QueryRowContext(ctx, `SELECT body FROM agent_work_mandates WHERE mandate_id=?`, event.MandateID))
	if err != nil {
		return err
	}
	authority := workMandateAuthority{MandateID: m.ID, Version: event.Version, AttemptID: chatmodel.NewID(), UserID: m.UserID, OriginChat: m.OriginChat, WorkID: m.WorkID, SpecRevision: m.SpecRevision}
	ctx, prep, err := a.beginWorkMandatePreparation(ctx, authority)
	if err != nil {
		return err
	}
	defer prep.release()
	attempt := agentWorkMandateAttempt{ID: authority.AttemptID, EventID: event.ID, MandateID: m.ID, Version: event.Version, SourceTurn: event.SourceTurn, State: "preparing", StartedAt: workRecoveryNow()}
	remaining := workMandateDuration(m)
	if remaining <= 0 {
		return a.failWorkMandateEvent(context.WithoutCancel(ctx), event, attempt, "budget_exhausted", errWorkMandateChanged)
	}
	ctx, cancel := context.WithTimeout(ctx, min(45*time.Second, remaining))
	defer cancel()
	// claim 与事件的唯一收据在纯事务中竞争；第二个处理者不换 ID 再启动。
	a.store.mu.Lock()
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		a.store.mu.Unlock()
		return a.failWorkMandateEvent(context.WithoutCancel(ctx), event, attempt, "admission_unavailable", err)
	}
	current, e := readWorkJSON[agentWorkMandateEvent](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_mandate_events WHERE event_id=?`, event.ID))
	if e == nil {
		m, e = readWorkJSON[agentWorkMandate](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_mandates WHERE mandate_id=?`, event.MandateID))
	}
	if e == nil && (current.State != "pending" || m.Version != event.Version || m.SourceTurn != event.SourceTurn || m.TurnID != "" || !workMandateUsable(m, workRecoveryNow()) || m.AttemptsUsed >= m.MaxAttempts) {
		e = errWorkMandateChanged
	}
	// 独立实际退出证明；跨宿主还必须证明旧宿主 owned 原生连接完成收尾。
	if e == nil {
		var host string
		var closed bool
		e = tx.QueryRowContext(ctx, `SELECT host_id,host_closed FROM agent_work_mandate_parent_exits WHERE origin_chat=? AND turn_id=?`, m.OriginChat, event.SourceTurn).Scan(&host, &closed)
		if e == nil && host != a.workMandates.hostID && !closed {
			e = errWorkMandateChanged
		}
	}
	if e == nil {
		e = writeWorkMandateAttempt(ctx, tx, attempt)
	}
	if e == nil {
		current.State = "claimed"
		e = updateWorkMandateEvent(ctx, tx, current)
	}
	if e == nil {
		e = tx.Commit()
	} else {
		_ = tx.Rollback()
	}
	a.store.mu.Unlock()
	if e != nil {
		return a.failWorkMandateEvent(context.WithoutCancel(ctx), event, attempt, "parent_execution_unverified", e)
	}
	ctx, spec, err := a.prepareMandateRecovery(ctx, authority)
	if err != nil {
		return a.failWorkMandateEvent(context.WithoutCancel(ctx), event, attempt, "scope_changed", err)
	}
	live := a.workOverviewLiveSnapshot(m.OriginChat)
	var record agentWorkRecoveryRecord
	_, err = a.withWorkMandateOperation(ctx, authority, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		if e := a.store.checkWorkMandateAuthorityTx(ctx, tx, authority); e != nil {
			return nil, e
		}
		d, e := a.workRecoveryDetailsTx(ctx, tx, scope, spec, live)
		if e != nil {
			return nil, e
		}
		if !d.CanContinue || d.Lifecycle.State != "active" {
			return nil, errWorkRecoveryChanged
		}
		if e = a.workMandateWorkerStopsTx(ctx, tx, scope, spec, event.SourceTurn); e != nil {
			return nil, e
		}
		for _, q := range d.Questions {
			if q.SavedAnswer == nil && !slices.Contains([]string{"expired", "resolved", "answered", "completed"}, q.State) {
				return nil, errWorkRecoveryChanged
			}
		}
		life := d.Lifecycle
		life.Version++
		life.TurnVersion = life.Version
		life.TurnID = ""
		life.UpdatedAt = workRecoveryNow()
		record = agentWorkRecoveryRecord{ID: chatmodel.NewID(), WorkID: m.WorkID, SpecRevision: m.SpecRevision, Version: life.TurnVersion, State: "reserved", Remaining: d.Remaining, Retained: d.Retained, Questions: d.Questions, Mandate: &authority, Request: agentWorkHumanRequest{Operation: "continue", OriginChat: m.OriginChat, WorkID: m.WorkID, SpecRevision: m.SpecRevision, RequestID: event.ID, RecoveryVersion: d.RecoveryVersion}}
		record.FactsDigest, e = workRecoveryDatabaseFacts(ctx, tx, scope, m.WorkID)
		if e != nil {
			return nil, e
		}
		if e = writeWorkLifecycle(ctx, tx, scope, m.WorkID, life); e != nil {
			return nil, e
		}
		if e = writeWorkRecoveryRecord(ctx, tx, scope, record, true); e != nil {
			return nil, e
		}
		attempt.State = "reserved"
		attempt.RecoveryID = record.ID
		return nil, writeWorkMandateAttempt(ctx, tx, attempt)
	})
	if err != nil {
		return a.failWorkMandateEvent(context.WithoutCancel(ctx), event, attempt, "execution_unverified", err)
	}
	prompt, err := workRecoveryPrompt(spec, record)
	if err != nil {
		return a.failWorkMandateEvent(context.WithoutCancel(ctx), event, attempt, "context_incomplete", err)
	}
	// 准备的短 deadline 不成为模型执行期限；显式预算 context 独立持有并在实际退出时回收。
	executionCtx, executionCancel := context.WithTimeout(context.WithoutCancel(ctx), max(time.Millisecond, remaining-time.Duration(workRecoveryNow()-attempt.StartedAt)*time.Millisecond))
	a.turnMu.Lock()
	a.workMandates.executionCancels[authority.AttemptID] = workMandateExecutionCancel{authority, executionCancel}
	a.turnMu.Unlock()
	_, err = a.startWorkMandateTurn(context.WithValue(ctx, workMandateExecutionContextKey{}, executionCtx), authority, prompt, func(tx *sql.Tx, turn chatmodel.Turn) error {
		scope := agentMCPGrant{chat: m.OriginChat, mandate: &authority}
		scope.identity.User.ID = m.UserID
		if e := a.store.checkWorkMandateAuthorityTx(ctx, tx, authority); e != nil {
			return e
		}
		current, e := readWorkJSON[agentWorkRecoveryRecord](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_recovery_requests WHERE recovery_id=?`, record.ID))
		if e != nil {
			return e
		}
		life, e := readWorkLifecycle(ctx, tx, scope, m.WorkID)
		if e != nil {
			return e
		}
		latest, e := readWorkSpec(ctx, tx, scope, m.WorkID, 0)
		if e != nil {
			return e
		}
		if current.State != "reserved" || current.TurnID != "" || life.State != "active" || life.TurnID != "" || life.TurnVersion != record.Version || latest.Revision != m.SpecRevision {
			return errWorkRecoveryChanged
		}
		digest, e := workRecoveryDatabaseFacts(ctx, tx, scope, m.WorkID)
		if e != nil {
			return e
		}
		if digest != record.FactsDigest {
			return errWorkRecoveryChanged
		}
		if snapshots, ok := ctx.Value(workRecoveryInputsKey{}).([]workCandidateSnapshot); ok {
			for _, snapshot := range snapshots {
				if e = snapshot.checkCurrent(ctx, a, tx, scope); e != nil {
					return e
				}
			}
		}
		if len(a.activeTurns) != 0 {
			return errWorkRecoveryChanged
		}
		for _, retiring := range a.retiringTurns {
			if len(retiring) != 0 {
				return errWorkRecoveryChanged
			}
		}
		// Native cleanup refreshes this snapshot before opening the admission
		// transaction. Queued human input has priority on shared work targets.
		queued, _ := ctx.Value(workRecoveryQueuesKey{}).(map[string]bool)
		for chat := range queued {
			if chat == m.OriginChat {
				return errWorkRecoveryChanged
			}
			var project string
			if e = tx.QueryRowContext(ctx, `SELECT project_id FROM sessions WHERE id=?`, chat).Scan(&project); e != nil {
				return e
			}
			if project == spec.Project {
				return errWorkRecoveryChanged
			}
			for _, item := range current.Remaining {
				if item.Server == localAgentServer && item.Project == project {
					return errWorkRecoveryChanged
				}
			}
		}
		current.State = "running"
		current.TurnID = turn.ID
		life.TurnID = turn.ID
		if e = writeWorkLifecycle(ctx, tx, scope, m.WorkID, life); e != nil {
			return e
		}
		if e = writeWorkRecoveryRecord(ctx, tx, scope, current, false); e != nil {
			return e
		}
		if e = inheritWorkDelegationLimits(ctx, tx, scope, spec, turn.ID); e != nil {
			return e
		}
		fresh, e := readWorkMandate(ctx, tx, scope, m.ID)
		if e != nil {
			return e
		}
		if fresh.SourceTurn != event.SourceTurn || fresh.Version != authority.Version || fresh.AttemptsUsed >= fresh.MaxAttempts {
			return errWorkMandateChanged
		}
		fresh.AttemptsUsed++
		fresh.TurnID = turn.ID
		fresh.SourceTurn = turn.ID
		if e = writeWorkMandate(ctx, tx, fresh); e != nil {
			return e
		}
		attempt.State = "running"
		attempt.TurnID = turn.ID
		if e = writeWorkMandateAttempt(ctx, tx, attempt); e != nil {
			return e
		}
		currentEvent, e := readWorkJSON[agentWorkMandateEvent](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_mandate_events WHERE event_id=?`, event.ID))
		if e != nil {
			return e
		}
		if currentEvent.State != "claimed" {
			return errWorkMandateChanged
		}
		currentEvent.State = "admitted"
		return updateWorkMandateEvent(ctx, tx, currentEvent)
	})
	if err != nil {
		a.releaseWorkMandateExecution(authority.AttemptID)
		return a.failWorkMandateEvent(context.WithoutCancel(ctx), event, attempt, "admission_changed", err)
	}
	return nil
}

func (a *App) failWorkMandateEvent(ctx context.Context, event agentWorkMandateEvent, attempt agentWorkMandateAttempt, reason string, cause error) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	a.store.mu.Lock()
	defer a.store.mu.Unlock()
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return cause
	}
	defer tx.Rollback()
	current, err := readWorkJSON[agentWorkMandateEvent](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_mandate_events WHERE event_id=?`, event.ID))
	if err != nil {
		return cause
	}
	if current.State == "admitted" || current.State == "needs_attention" {
		return cause
	}
	old, oldErr := readWorkJSON[agentWorkMandateAttempt](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_mandate_attempts WHERE event_id=?`, event.ID))
	if oldErr == nil && old.ID != attempt.ID {
		return cause
	}
	if oldErr != nil && !errors.Is(oldErr, errAgentWorkAccess) {
		return cause
	}
	current.State = "needs_attention"
	if updateWorkMandateEvent(ctx, tx, current) != nil {
		return cause
	}
	m, err := readWorkJSON[agentWorkMandate](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_mandates WHERE mandate_id=?`, event.MandateID))
	if err != nil {
		return cause
	}
	if m.State == "active" && m.Version == event.Version {
		m.State = "needs_attention"
		m.Reason = reason
		if writeWorkMandate(ctx, tx, m) != nil {
			return cause
		}
	}
	if errors.Is(oldErr, errAgentWorkAccess) {
		old = attempt
		if old.StartedAt == 0 {
			old.StartedAt = workRecoveryNow()
		}
		oldErr = nil
	}
	if oldErr == nil && old.TurnID == "" {
		old.State = "needs_attention"
		old.Reason = reason
		old.FinishedAt = workRecoveryNow()
		if old.FinishedAt >= old.StartedAt {
			m.SpentActiveSeconds += (old.FinishedAt - old.StartedAt + 999) / 1000
		} else {
			m.SpentActiveSeconds = max(m.SpentActiveSeconds, m.MaxActiveSeconds)
		}
		if writeWorkMandate(ctx, tx, m) != nil {
			return cause
		}
		if writeWorkMandateAttempt(ctx, tx, old) != nil {
			return cause
		}
		if old.RecoveryID != "" {
			_, _ = tx.ExecContext(ctx, `UPDATE agent_work_recovery_requests SET state='interrupted',body=json_set(body,'$.state','interrupted') WHERE recovery_id=? AND turn_id=''`, old.RecoveryID)
		}
	} else if oldErr != nil && !errors.Is(oldErr, errAgentWorkAccess) {
		return cause
	}
	_ = tx.Commit()
	return cause
}

func (a *App) workMandateWorkerStopsTx(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, spec agentWorkSpec, source string) error {
	rows, err := tx.QueryContext(ctx, `SELECT a.server,a.task_id,a.turn_id,a.conversation_id,j.last_status FROM agent_work_assignments a JOIN agent_work_items i ON i.item_id=a.item_id AND i.revision=a.item_revision JOIN agent_delegation_executions j ON j.user_id=a.user_id AND j.origin_chat=a.origin_chat AND j.peer_id=a.server AND j.task_id=a.task_id AND j.turn_id=a.turn_id WHERE a.user_id=? AND a.origin_chat=? AND i.work_id=? AND j.origin_turn=? ORDER BY a.server,a.task_id LIMIT 257`, scope.identity.User.ID, scope.chat, spec.WorkID, source)
	if err != nil {
		return err
	}
	type oldWorker struct{ server, task, turn, chat, status string }
	var workers []oldWorker
	for rows.Next() {
		var w oldWorker
		if err = rows.Scan(&w.server, &w.task, &w.turn, &w.chat, &w.status); err != nil {
			break
		}
		workers = append(workers, w)
	}
	rowsErr := rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if rowsErr != nil {
		return rowsErr
	}
	if len(workers) > 256 {
		return errWorkRecoveryChanged
	}
	remote, _ := ctx.Value(workOverviewRemoteKey{}).(map[string]remoteAgentTask)
	for _, w := range workers {
		if w.status != "stopped" {
			continue
		}
		var cause string
		if w.server == localAgentServer {
			err = tx.QueryRowContext(ctx, `SELECT cause FROM agent_work_mandate_interruptions WHERE origin_chat=? AND turn_id=?`, w.chat, w.turn).Scan(&cause)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		} else {
			if task, ok := remote[(agentWorkExecutionRef{Server: w.server, TaskID: w.task, TurnID: w.turn}).key()]; ok && task.ID == w.task && task.TurnID == w.turn {
				cause = task.StopCause
			}
		}
		if !slices.Contains([]string{"parent_cleanup", "agent_stop", "host_shutdown", "backend_interrupted"}, cause) {
			return errWorkRecoveryChanged
		}
	}
	return nil
}

func (a *App) releaseWorkMandateExecution(attempt string) {
	a.turnMu.Lock()
	var cancel context.CancelFunc
	if a.workMandates != nil {
		if execution, ok := a.workMandates.executionCancels[attempt]; ok {
			cancel = execution.cancel
			delete(a.workMandates.executionCancels, attempt)
		}
	}
	a.turnMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// 只在真实 executeTurn/releaseSource 返回后调用；该接口不向模型或 HTTP 暴露。
func (a *App) recordWorkMandateParentExit(ctx context.Context, chat, turn string) error {
	if a.workMandates == nil || !chatmodel.ValidID(chat) || !chatmodel.ValidID(turn) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err := a.store.db.ExecContext(ctx, `INSERT OR IGNORE INTO agent_work_mandate_parent_exits(origin_chat,turn_id,host_id,exited_at)
		SELECT ?1,?2,?3,?4 WHERE EXISTS(SELECT 1 FROM agent_work_specs WHERE origin_chat=?1 AND json_extract(body,'$.input_turn_id')=?2)
		OR EXISTS(SELECT 1 FROM agent_work_parent_executions WHERE origin_chat=?1 AND turn_id=?2)
		OR EXISTS(SELECT 1 FROM agent_delegation_executions e JOIN agent_work_assignments w
		 ON w.user_id=e.user_id AND w.origin_chat=e.origin_chat AND w.server=e.peer_id AND w.task_id=e.task_id AND w.turn_id=e.turn_id
		 WHERE e.origin_chat=?1 AND e.origin_turn=?2)
		OR EXISTS(SELECT 1 FROM agent_work_recovery_requests WHERE origin_chat=?1 AND turn_id=?2)
		OR EXISTS(SELECT 1 FROM agent_work_mandates WHERE origin_chat=?1 AND (json_extract(body,'$.source_turn')=?2 OR json_extract(body,'$.turn_id')=?2))`,
		chat, turn, a.workMandates.hostID, workRecoveryNow())
	if err == nil {
		a.wakeWorkMandates()
	}
	return err
}

// App.Close 成功且 Runner 确实实现了同步 Close 后，宿主才登记已完成连接清理。
func (a *App) markWorkMandateHostClosed(ctx context.Context) error {
	if a.workMandates == nil {
		return nil
	}
	_, err := a.store.db.ExecContext(ctx, `UPDATE agent_work_mandate_parent_exits SET host_closed=1 WHERE host_id=?`, a.workMandates.hostID)
	return err
}
