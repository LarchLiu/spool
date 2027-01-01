package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"

	chatmodel "spool/internal/model"
)

// 供来源门禁使用的纯事务内核；当前账号/控制权由判别式来源外壳另外核验。
func (s *Store) checkWorkMandateAuthorityTx(ctx context.Context, tx *sql.Tx, authority workMandateAuthority) error {
	scope := agentMCPGrant{chat: authority.OriginChat}
	scope.identity.User.ID = authority.UserID
	m, err := readWorkMandate(ctx, tx, scope, authority.MandateID)
	if err != nil {
		return err
	}
	if m.Version != authority.Version || m.WorkID != authority.WorkID || m.SpecRevision != authority.SpecRevision || !workMandateUsable(m, workRecoveryNow()) {
		return errWorkMandateChanged
	}
	attempt, err := readWorkJSON[agentWorkMandateAttempt](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_mandate_attempts WHERE attempt_id=? AND mandate_id=? AND mandate_version=?`, authority.AttemptID, m.ID, m.Version))
	if err != nil {
		return err
	}
	if !slices.Contains([]string{"preparing", "reserved", "running"}, attempt.State) {
		return errWorkMandateChanged
	}
	if attempt.State != "running" && m.AttemptsUsed >= m.MaxAttempts {
		return errWorkMandateChanged
	}
	if attempt.State == "running" && (attempt.TurnID == "" || attempt.TurnID != m.TurnID) {
		return errWorkMandateChanged
	}
	spec, err := readWorkSpec(ctx, tx, scope, m.WorkID, 0)
	if err != nil {
		return err
	}
	if m.Scope.DSHSource != "" {
		if _, ok := ctx.Value(workRecoveryDSHSourceKey{}).(string); !ok {
			ctx = context.WithValue(ctx, workRecoveryDSHSourceKey{}, m.Scope.DSHSource)
		}
	}
	current, err := workMandateScopeTx(ctx, tx, scope, spec)
	if err != nil {
		return err
	}
	if workTestDigest(current) != m.ScopeDigest {
		return errWorkMandateChanged
	}
	life, err := readWorkLifecycle(ctx, tx, scope, m.WorkID)
	if err != nil {
		return err
	}
	if life.State != "active" {
		return errWorkMandateChanged
	}
	return nil
}

func writeWorkMandateEvent(ctx context.Context, tx *sql.Tx, event agentWorkMandateEvent) error {
	body, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_mandate_events VALUES(?,?,?,?,?,?) ON CONFLICT(mandate_id,mandate_version,source_turn) DO NOTHING`, event.ID, event.MandateID, event.Version, event.SourceTurn, event.State, string(body))
	return err
}
func updateWorkMandateEvent(ctx context.Context, tx *sql.Tx, event agentWorkMandateEvent) error {
	body, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE agent_work_mandate_events SET state=?,body=? WHERE event_id=?`, event.State, string(body), event.ID)
	return err
}
func writeWorkMandateAttempt(ctx context.Context, tx *sql.Tx, attempt agentWorkMandateAttempt) error {
	body, err := json.Marshal(attempt)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_mandate_attempts VALUES(?,?,?,?,?,?,?) ON CONFLICT(attempt_id) DO UPDATE SET turn_id=excluded.turn_id,state=excluded.state,body=excluded.body`, attempt.ID, attempt.EventID, attempt.MandateID, attempt.Version, attempt.TurnID, attempt.State, string(body))
	return err
}

func workMandateHumanStop(cause string) bool {
	return slices.Contains([]string{"user_stop", "user_takeover", "work_paused", "work_ended", "revoked"}, cause)
}
func workMandateRecoverable(cause string) bool {
	return slices.Contains([]string{"backend_interrupted", "host_shutdown", "host_restart"}, cause)
}

// 中断原因独立持久；人工决策优先，启动扫描不得把它覆盖成可恢复的宿主退出。
func (s *Store) recordWorkMandateTurnEndTx(ctx context.Context, tx *sql.Tx, chat, turn, status, cause string) error {
	if !chatmodel.ValidID(chat) || !chatmodel.ValidID(turn) {
		return nil
	}
	if !workMandateRecoverable(cause) && !workMandateHumanStop(cause) && !slices.Contains([]string{"budget_stop", "parent_cleanup", "agent_stop"}, cause) {
		cause = "unknown"
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO agent_work_mandate_interruptions VALUES(?,?,?,?) ON CONFLICT(origin_chat,turn_id) DO UPDATE SET cause=CASE WHEN agent_work_mandate_interruptions.cause IN ('user_stop','user_takeover','work_paused','work_ended','revoked','budget_stop') THEN agent_work_mandate_interruptions.cause WHEN excluded.cause IN ('user_stop','user_takeover','work_paused','work_ended','revoked','budget_stop') THEN excluded.cause WHEN agent_work_mandate_interruptions.cause<>'unknown' THEN agent_work_mandate_interruptions.cause ELSE excluded.cause END,status=excluded.status`, chat, turn, cause, status)
	if err != nil {
		return err
	}
	if err = tx.QueryRowContext(ctx, `SELECT cause FROM agent_work_mandate_interruptions WHERE origin_chat=? AND turn_id=?`, chat, turn).Scan(&cause); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT body FROM agent_work_mandates WHERE origin_chat=? AND state='active' AND (json_extract(body,'$.source_turn')=? OR json_extract(body,'$.turn_id')=?) ORDER BY mandate_id LIMIT 65`, chat, turn, turn)
	if err != nil {
		return err
	}
	values := []agentWorkMandate{}
	for rows.Next() {
		var m agentWorkMandate
		var b []byte
		if err = rows.Scan(&b); err == nil {
			err = json.Unmarshal(b, &m)
		}
		if err != nil {
			break
		}
		values = append(values, m)
	}
	rowsErr := rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if rowsErr != nil {
		return rowsErr
	}
	for _, m := range values {
		if workMandateHumanStop(cause) {
			m.State = "revoked"
			m.Version++
			m.Reason = cause
			if err = writeWorkMandate(ctx, tx, m); err != nil {
				return err
			}
			continue
		}
		if status == "running" {
			continue
		}
		if m.TurnID == turn {
			attempt, e := readWorkJSON[agentWorkMandateAttempt](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_mandate_attempts WHERE mandate_id=? AND turn_id=?`, m.ID, turn))
			if e != nil {
				return e
			}
			if attempt.State == "running" {
				if status == "completed" {
					attempt.State = "finished"
				} else {
					attempt.State = "interrupted"
					attempt.Reason = cause
				}
				if e = writeWorkMandateAttempt(ctx, tx, attempt); e != nil {
					return e
				}
			}
		}
		if status == "completed" {
			continue
		}
		if !workMandateUsable(m, workRecoveryNow()) || cause == "budget_stop" {
			continue
		}
		if !workMandateRecoverable(cause) {
			m.State = "needs_attention"
			m.Reason = "interruption_unknown"
			if err = writeWorkMandate(ctx, tx, m); err != nil {
				return err
			}
			continue
		}
		// SourceTurn 只由准确工作绑定或本 Mandate 准入更新，不能使用最新聊天 turn。
		if m.SourceTurn != turn && m.TurnID != turn {
			continue
		}
		event := agentWorkMandateEvent{ID: chatmodel.NewID(), MandateID: m.ID, Version: m.Version, SourceTurn: turn, Cause: cause, State: "pending"}
		if err = writeWorkMandateEvent(ctx, tx, event); err != nil {
			return err
		}
	}
	return nil
}

// 退出阶段在 releaseTurn 之前计账；不使用模型终态或停止请求冒充真实退出。
func (a *App) settleWorkMandateAttempt(ctx context.Context, authority workMandateAuthority, turn string) error {
	defer a.releaseWorkMandateExecution(authority.AttemptID)
	// Wake only after the transaction and store lock have been released.
	defer a.wakeWorkMandates()
	a.store.mu.Lock()
	defer a.store.mu.Unlock()
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	scope := agentMCPGrant{chat: authority.OriginChat}
	scope.identity.User.ID = authority.UserID
	m, err := readWorkMandate(ctx, tx, scope, authority.MandateID)
	if err != nil {
		return err
	}
	attempt, err := readWorkJSON[agentWorkMandateAttempt](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_mandate_attempts WHERE attempt_id=? AND mandate_id=? AND mandate_version=? AND turn_id=?`, authority.AttemptID, m.ID, authority.Version, turn))
	if err != nil {
		return err
	}
	if attempt.FinishedAt == 0 {
		now := workRecoveryNow()
		if now < attempt.StartedAt {
			return errWorkMandateChanged
		}
		attempt.FinishedAt = now
		if attempt.State == "running" {
			attempt.State = "interrupted"
			attempt.Reason = "exit_unsettled"
		}
		m.SpentActiveSeconds += (now - attempt.StartedAt + 999) / 1000
		if m.TurnID == turn {
			m.TurnID = ""
		}
		if err = writeWorkMandateAttempt(ctx, tx, attempt); err != nil {
			return err
		}
		if err = writeWorkMandate(ctx, tx, m); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return nil
}

func (a *App) prepareMandateRecovery(ctx context.Context, authority workMandateAuthority) (context.Context, agentWorkSpec, error) {
	value, err := a.withWorkMandateOperation(ctx, authority, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		spec, e := readWorkSpec(ctx, tx, scope, authority.WorkID, 0)
		if e != nil {
			return nil, e
		}
		return struct {
			Spec  agentWorkSpec
			Scope agentMCPGrant
		}{spec, scope}, nil
	})
	if err != nil {
		return ctx, agentWorkSpec{}, err
	}
	v := value.(struct {
		Spec  agentWorkSpec
		Scope agentMCPGrant
	})
	spec, scope := v.Spec, v.Scope
	if scope.identity.User.ID != authority.UserID || spec.Revision != authority.SpecRevision {
		return ctx, spec, errWorkMandateChanged
	}
	if mBackend, err := a.store.db.QueryContext(ctx, `SELECT backend FROM sessions WHERE id=?`, scope.chat); err == nil {
		var backend string
		if mBackend.Next() {
			_ = mBackend.Scan(&backend)
		}
		mBackend.Close()
		if backend == string(chatmodel.BackendDSH) {
			ctx = context.WithValue(ctx, workRecoveryDSHSourceKey{}, a.store.dshSourceEnvironment())
		}
	} else {
		return ctx, spec, err
	}
	ctx, err = a.prepareWorkOverview(ctx, scope, spec)
	if err != nil {
		return ctx, spec, err
	}
	ctx, err = a.prepareWorkRecoveryInputsForScope(ctx, scope, agentWorkHumanRequest{OriginChat: scope.chat, WorkID: spec.WorkID, SpecRevision: spec.Revision}, spec, func(ctx context.Context, call func(*sql.Tx, agentMCPGrant) (any, error)) (any, error) {
		return a.withWorkMandateOperation(ctx, authority, call)
	})
	if err != nil {
		return ctx, spec, err
	}
	controls := map[string]string{}
	a.turnMu.Lock()
	for chat, control := range a.activeTurns {
		if control != nil {
			controls[chat] = control.id
		}
	}
	for chat, retiring := range a.retiringTurns {
		for control := range retiring {
			if controls[chat] == "" || control.id < controls[chat] {
				controls[chat] = control.id
			}
		}
	}
	a.turnMu.Unlock()
	ctx = context.WithValue(ctx, workRecoveryControlsKey{}, controls)
	ctx = context.WithValue(ctx, workRecoveryQueuesKey{}, a.workRecoveryQueuedChats())
	return ctx, spec, nil
}

// 调用者已经取得数据库运行租约；只登记精确最新工作回合的重启事实，不证明退出。
func (s *Store) recordWorkMandateRestartTx(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT m.origin_chat,json_extract(m.body,'$.source_turn') FROM agent_work_mandates m JOIN sessions s ON s.id=m.origin_chat WHERE m.state='active' AND s.status='running' AND EXISTS(SELECT 1 FROM turn_actors a WHERE a.session_id=s.id AND a.turn_id=json_extract(m.body,'$.source_turn') AND a.user_id=m.user_id AND NOT EXISTS(SELECT 1 FROM turn_actors n WHERE n.session_id=a.session_id AND n.rowid>a.rowid)) ORDER BY m.mandate_id LIMIT 65`)
	if err != nil {
		return err
	}
	type original struct{ chat, turn string }
	var values []original
	for rows.Next() {
		var value original
		if err = rows.Scan(&value.chat, &value.turn); err != nil {
			break
		}
		values = append(values, value)
	}
	rowsErr := rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if rowsErr != nil {
		return rowsErr
	}
	for _, value := range values {
		if err = s.recordWorkMandateTurnEndTx(ctx, tx, value.chat, value.turn, "interrupted", "host_restart"); err != nil {
			return err
		}
	}
	return nil
}
