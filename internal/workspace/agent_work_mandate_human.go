package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	chatmodel "spool/internal/model"
)

func hasWorkMandateFields(in agentWorkHumanRequest) bool {
	return in.MandateID != "" || in.MandateVersion != 0 || in.MaxAttempts != 0 || in.MaxActiveSeconds != 0 || in.ExpiresInSeconds != 0
}

func validWorkMandateRequest(in agentWorkHumanRequest) bool {
	if in.Operation == "authorize_auto_recovery" {
		if in.MandateID != "" || in.MandateVersion != 0 || in.MaxAttempts < workMandateLimits.MinAttempts || in.MaxAttempts > workMandateLimits.MaxAttempts || in.MaxActiveSeconds < workMandateLimits.MinActiveSeconds || in.MaxActiveSeconds > workMandateLimits.MaxActiveSeconds || in.ExpiresInSeconds < workMandateLimits.MinExpiresSeconds || in.ExpiresInSeconds > workMandateLimits.MaxExpiresSeconds {
			return false
		}
		in.Operation = "continue"
		in.MaxAttempts = 0
		in.MaxActiveSeconds = 0
		in.ExpiresInSeconds = 0
		return validWorkRecoveryRequest(in)
	}
	expected := agentWorkHumanRequest{Operation: "revoke_auto_recovery", OriginChat: in.OriginChat, WorkID: in.WorkID, RequestID: in.RequestID, MandateID: in.MandateID, MandateVersion: in.MandateVersion}
	return chatmodel.ValidID(in.OriginChat) && chatmodel.ValidID(in.WorkID) && chatmodel.ValidID(in.RequestID) && chatmodel.ValidID(in.MandateID) && in.MandateVersion > 0 && recoveryRequestMatches(in, expected)
}

func (a *App) workAutoRecoveryTx(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, d *agentWorkRecoveryDetails) error {
	auto := &agentWorkAutoRecovery{Limits: workMandateLimits, Attempts: []agentWorkMandateAttempt{}, Complete: true}
	d.AutoRecovery = auto
	m, err := readWorkJSON[agentWorkMandate](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_mandates WHERE user_id=? AND origin_chat=? AND work_id=? ORDER BY created_at DESC,rowid DESC LIMIT 1`, scope.identity.User.ID, scope.chat, d.Spec.WorkID))
	if err == nil {
		summary := m.summary()
		auto.Mandate = &summary
		auto.CanRevoke = m.State == "active" || m.State == "needs_attention" || m.TurnID != ""
		rows, err := tx.QueryContext(ctx, `SELECT body FROM agent_work_mandate_attempts WHERE mandate_id=? ORDER BY rowid DESC LIMIT 11`, m.ID)
		if err != nil {
			return err
		}
		for rows.Next() {
			if len(auto.Attempts) == 10 {
				auto.Complete = false
				break
			}
			var b []byte
			var attempt agentWorkMandateAttempt
			if err = rows.Scan(&b); err == nil {
				err = json.Unmarshal(b, &attempt)
			}
			if err != nil {
				break
			}
			auto.Attempts = append(auto.Attempts, attempt)
		}
		rowsErr := rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if rowsErr != nil {
			return rowsErr
		}
	} else if !errors.Is(err, errAgentWorkAccess) {
		return err
	}
	switch {
	case !d.Complete:
		auto.ReadOnlyReason = "facts_incomplete"
	case d.Lifecycle.State != "active":
		auto.ReadOnlyReason = "work_" + d.Lifecycle.State
	case len(d.Remaining) == 0:
		auto.ReadOnlyReason = "nothing_remaining"
	case err == nil && (m.State == "active" || m.State == "needs_attention" || m.TurnID != ""):
		auto.ReadOnlyReason = "authorization_exists"
	default:
		s, e := workMandateScopeTx(ctx, tx, scope, d.Spec)
		if e != nil || s.Permission == "plan" || !chatmodel.ValidID(d.Spec.InputTurn) {
			auto.ReadOnlyReason = "work_scope_changed"
		} else {
			auto.CanAuthorize = true
		}
	}
	return nil
}

func (a *App) humanWorkMandate(ctx context.Context, identity authIdentity, in agentWorkHumanRequest) (any, error) {
	if !validWorkMandateRequest(in) {
		return nil, errAgentWorkAccess
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if in.Operation == "revoke_auto_recovery" {
		return a.revokeHumanWorkMandate(ctx, identity, in)
	}
	// 重试只读取原收据，不再次授予或启动；仍重新核验当前用户来源。
	prior, err := a.humanWorkOperation(ctx, identity, in.OriginChat, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		r, e := readWorkJSON[agentWorkMandateReceipt](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_mandate_requests WHERE user_id=? AND origin_chat=? AND request_id=?`, identity.User.ID, in.OriginChat, in.RequestID))
		if errors.Is(e, errAgentWorkAccess) {
			return nil, nil
		}
		if e != nil {
			return nil, e
		}
		if !recoveryRequestMatches(r.Request, in) {
			return nil, errWorkMandateChanged
		}
		return r, nil
	})
	if err != nil {
		return nil, err
	}
	if prior != nil {
		return a.workMandateHumanResponse(ctx, identity, in, prior.(agentWorkMandateReceipt))
	}
	ctx, spec, err := a.prepareWorkRecovery(ctx, identity, in)
	if err != nil {
		return nil, err
	}
	live := a.workOverviewLiveSnapshot(in.OriginChat)
	value, err := a.humanWorkOperation(ctx, identity, in.OriginChat, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		r, e := readWorkJSON[agentWorkMandateReceipt](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_mandate_requests WHERE user_id=? AND origin_chat=? AND (request_id=? OR (work_id=? AND expected_version=?)) ORDER BY request_id=? DESC LIMIT 1`, identity.User.ID, in.OriginChat, in.RequestID, in.WorkID, in.RecoveryVersion, in.RequestID))
		if e == nil {
			if !recoveryRequestMatches(r.Request, in) {
				return nil, errWorkMandateChanged
			}
			return r, nil
		}
		if !errors.Is(e, errAgentWorkAccess) {
			return nil, e
		}
		d, e := a.workRecoveryDetailsTx(ctx, tx, scope, spec, live)
		if e != nil {
			return nil, e
		}
		if d.RecoveryVersion != in.RecoveryVersion || d.AutoRecovery == nil || !d.AutoRecovery.CanAuthorize {
			return nil, errWorkMandateChanged
		}
		frozen, e := workMandateScopeTx(ctx, tx, scope, spec)
		if e != nil {
			return nil, e
		}
		now := workRecoveryNow()
		m := agentWorkMandate{ID: chatmodel.NewID(), UserID: identity.User.ID, OriginChat: in.OriginChat, WorkID: spec.WorkID, Version: 1, SpecRevision: spec.Revision, State: "active", ScopeDigest: workTestDigest(frozen), SourceTurn: spec.InputTurn, ExpiresAt: now + in.ExpiresInSeconds*1000, MaxAttempts: in.MaxAttempts, MaxActiveSeconds: in.MaxActiveSeconds, CreatedAt: now, Scope: frozen}
		// 更晚的本工作精确执行可作为前驱，不能取同聊天的任意最新回合。
		var parent string
		e = tx.QueryRowContext(ctx, `SELECT a.turn_id FROM turn_actors a WHERE a.session_id=? AND a.user_id=? AND (
		 a.turn_id=? OR EXISTS(SELECT 1 FROM agent_work_recovery_requests r
		 WHERE r.user_id=a.user_id AND r.origin_chat=a.session_id AND r.turn_id=a.turn_id AND r.work_id=?)
		 OR EXISTS(SELECT 1 FROM agent_work_parent_executions p JOIN agent_work_items i ON i.item_id=p.item_id AND i.revision=p.item_revision
		 WHERE p.user_id=a.user_id AND p.origin_chat=a.session_id AND p.turn_id=a.turn_id AND i.work_id=?)
		 OR EXISTS(SELECT 1 FROM agent_work_assignments w JOIN agent_work_items i ON i.item_id=w.item_id AND i.revision=w.item_revision
		 JOIN agent_delegation_executions e ON e.user_id=w.user_id AND e.origin_chat=w.origin_chat AND e.peer_id=w.server AND e.task_id=w.task_id AND e.turn_id=w.turn_id
		 WHERE w.user_id=a.user_id AND w.origin_chat=a.session_id AND e.origin_turn=a.turn_id AND i.work_id=?))
		 ORDER BY a.started_at DESC,a.rowid DESC LIMIT 1`, in.OriginChat, identity.User.ID, spec.InputTurn, spec.WorkID, spec.WorkID, spec.WorkID).Scan(&parent)
		if e == nil {
			m.SourceTurn = parent
		} else if !errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
		if e = writeWorkMandate(ctx, tx, m); e != nil {
			return nil, e
		}
		r = agentWorkMandateReceipt{Request: in, MandateID: m.ID, State: "authorized"}
		body, _ := json.Marshal(r)
		_, e = tx.ExecContext(ctx, `INSERT INTO agent_work_mandate_requests VALUES(?,?,?,?,?,?)`, identity.User.ID, in.OriginChat, in.RequestID, spec.WorkID, in.RecoveryVersion, string(body))
		if e != nil {
			return nil, e
		}
		// 授权仅登记已有的明确中断，不把正常完成或未知原因当作恢复事件。
		var status, cause string
		e = tx.QueryRowContext(ctx, `SELECT status,cause FROM agent_work_mandate_interruptions WHERE origin_chat=? AND turn_id=?`, in.OriginChat, m.SourceTurn).Scan(&status, &cause)
		if e == nil {
			if e = a.store.recordWorkMandateTurnEndTx(ctx, tx, in.OriginChat, m.SourceTurn, status, cause); e != nil {
				return nil, e
			}
		} else if !errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
		return r, nil
	})
	if err != nil {
		return nil, err
	}
	a.wakeWorkMandates()
	return a.workMandateHumanResponse(ctx, identity, in, value.(agentWorkMandateReceipt))
}

func (a *App) workMandateHumanResponse(ctx context.Context, identity authIdentity, in agentWorkHumanRequest, r agentWorkMandateReceipt) (any, error) {
	value, err := a.humanWorkOperation(ctx, identity, in.OriginChat, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		return readWorkMandate(ctx, tx, scope, r.MandateID)
	})
	if err != nil {
		return nil, err
	}
	m := value.(agentWorkMandate)
	response := agentWorkMandateResponse{State: r.State, Mandate: m.summary()}
	latest := agentWorkHumanRequest{Operation: "details", OriginChat: in.OriginChat, WorkID: m.WorkID, SpecRevision: m.SpecRevision}
	if d, e := a.readWorkRecoveryDetails(ctx, identity, latest); e == nil {
		response.Details = &d
	}
	return response, nil
}

// 自撤销是保护性操作；不要求已失去的项目读取权限，不返回其工作数据。
func (a *App) revokeHumanWorkMandate(ctx context.Context, identity authIdentity, in agentWorkHumanRequest) (any, error) {
	a.store.mu.Lock()
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		a.store.mu.Unlock()
		return nil, err
	}
	defer tx.Rollback()
	var user string
	err = tx.QueryRowContext(ctx, `SELECT user_id FROM auth_sessions WHERE token_hash=? AND expires_at>?`, identity.TokenHash, time.Now().UnixMilli()).Scan(&user)
	if err != nil || user != identity.User.ID {
		a.store.mu.Unlock()
		return nil, errAgentWorkAccess
	}
	scope := agentMCPGrant{identity: identity, chat: in.OriginChat}
	r, e := readWorkJSON[agentWorkMandateReceipt](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_mandate_requests WHERE user_id=? AND origin_chat=? AND request_id=?`, user, in.OriginChat, in.RequestID))
	m, err := readWorkMandate(ctx, tx, scope, in.MandateID)
	if err != nil || m.WorkID != in.WorkID {
		a.store.mu.Unlock()
		return nil, errAgentWorkAccess
	}
	if e == nil {
		if !recoveryRequestMatches(r.Request, in) {
			a.store.mu.Unlock()
			return nil, errWorkMandateChanged
		}
	} else if errors.Is(e, errAgentWorkAccess) {
		if m.Version != in.MandateVersion {
			a.store.mu.Unlock()
			return nil, errWorkMandateChanged
		}
		m.State = "revoked"
		m.Reason = "user_revoked"
		m.Version++
		if err = writeWorkMandate(ctx, tx, m); err != nil {
			a.store.mu.Unlock()
			return nil, err
		}
		r = agentWorkMandateReceipt{Request: in, MandateID: m.ID, State: "revoked"}
		body, _ := json.Marshal(r)
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_mandate_requests VALUES(?,?,?,?,?,?)`, user, in.OriginChat, in.RequestID, in.WorkID, "", string(body))
		if err != nil {
			a.store.mu.Unlock()
			return nil, err
		}
	} else {
		a.store.mu.Unlock()
		return nil, e
	}
	err = tx.Commit()
	a.store.mu.Unlock()
	if err != nil {
		return nil, err
	}
	a.cancelWorkMandate(m.ID)
	return agentWorkMandateResponse{State: "revoked", Mandate: m.summary()}, nil
}

func (a *App) invalidateWorkMandatesTx(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, workID, reason string) error {
	rows, err := tx.QueryContext(ctx, `SELECT body FROM agent_work_mandates WHERE user_id=? AND origin_chat=? AND work_id=? AND state IN ('active','needs_attention')`, scope.identity.User.ID, scope.chat, workID)
	if err != nil {
		return err
	}
	var values []agentWorkMandate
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
		m.State = "revoked"
		m.Version++
		m.Reason = reason
		if err = writeWorkMandate(ctx, tx, m); err != nil {
			return err
		}
	}
	return nil
}
