package workspace

import (
	"context"
	"database/sql"
	"errors"
	"time"

	chatmodel "spool/internal/model"
)

// 只保存已核实事实，不保存登录、grant 或任何待重放操作。
func (s *Store) bindDelegationExecution(ref agentTaskPeerRef, grant agentMCPGrant, task remoteAgentTask) (bool, error) {
	if !chatmodel.ValidID(task.TurnID) || !chatmodel.ValidID(grant.turn) {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return bindDelegationExecution(ctx, s.db, ref, grant, task)
}

func bindDelegationExecution(ctx context.Context, db collaborationExecer, ref agentTaskPeerRef, grant agentMCPGrant, task remoteAgentTask) (bool, error) {
	result, err := db.ExecContext(ctx, `INSERT INTO agent_delegation_executions
		(user_id,origin_chat,origin_turn,peer_id,task_id,turn_id,last_status,verified_at) VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(user_id,origin_chat,peer_id,task_id,turn_id) DO UPDATE SET origin_turn=excluded.origin_turn
		WHERE origin_turn=excluded.origin_turn`, grant.identity.User.ID, grant.chat, grant.turn, ref.Server, ref.TaskID, task.TurnID, task.Status, time.Now().UnixMilli())
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s *Store) recordDelegationQueryIssue(ref agentTaskPeerRef, owner agentDelegationOwnedTask, issue string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := s.db.ExecContext(ctx, `UPDATE agent_delegation_executions SET query_issue=?,orphan_verified_at=0
		WHERE user_id=? AND origin_chat=? AND origin_turn=? AND peer_id=? AND task_id=? AND turn_id=?`,
		issue, owner.grant.identity.User.ID, owner.grant.chat, owner.grant.turn, ref.Server, ref.TaskID, owner.turn)
	return err
}

// 仅人工入口在当前权限下重新核实已失去父回合的精确执行，才解除 orphan 的查询告警。
// 这只是显示事实，不转移所有权或恢复原父回合的 grant。
func (a *App) recordManualDelegationObservation(ctx context.Context, user, origin, server string, task remoteAgentTask) error {
	var parentTurn string
	err := a.store.db.QueryRowContext(ctx, `SELECT origin_turn FROM agent_delegation_executions
		WHERE user_id=? AND origin_chat=? AND peer_id=? AND task_id=? AND turn_id=?`,
		user, origin, server, task.ID, task.TurnID).Scan(&parentTurn)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	a.turnMu.Lock()
	parent := a.activeTurns[origin]
	orphan := parent == nil || parent.id != parentTurn || parent.ctx != nil && parent.ctx.Err() != nil
	a.turnMu.Unlock()
	return a.store.recordDelegationObservation(ctx, user, origin, server, task, orphan)
}

// 人工使用现有合法查询入口也可核实旧执行；只有精确轮次的终态能解除停止未确认。
// 自动父回合查询不提供 verifiedOrphan，不能预先免除父回合结束后的核实义务。
func (s *Store) recordDelegationObservation(ctx context.Context, user, origin, server string, task remoteAgentTask, verifiedOrphan ...bool) error {
	if task.TurnID == "" || !delegationTaskPending(task.Status) && !delegationTaskTerminal(task.Status) {
		return nil
	}
	manualOrphan := len(verifiedOrphan) != 0 && verifiedOrphan[0]
	err := updateDelegationExecution(ctx, s.db, user, origin, server, task, manualOrphan)
	if err == nil && delegationTaskTerminal(task.Status) {
		// 仅已核实的精确终态使问题过期；失联或查询错误不改写答复事实。
		_, err = s.db.ExecContext(ctx, `UPDATE agent_attentions SET body=json_set(body,'$.state','expired','$.reason','execution_inactive')
			WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=?
			AND json_extract(body,'$.state') IN ('awaiting_answer','awaiting_worker')`, user, origin, server, task.ID, task.TurnID)
	}
	return err
}

func updateDelegationExecution(ctx context.Context, db collaborationExecer, user, origin, server string, task remoteAgentTask, manualOrphan bool) error {
	terminal := delegationTaskTerminal(task.Status) && task.Status != "interrupted"
	now := time.Now().UnixMilli()
	// 后台执行的终态标签早于 retiring/native 清理；普通观察不能冒充精确退出证明。
	// 以持久准入收据识别后台归属，人工查询或迟到状态也不能降低停止门禁。
	_, err := db.ExecContext(ctx, `WITH observation(stop_confirmed) AS (
		SELECT ? AND (? OR NOT EXISTS(SELECT 1 FROM agent_work_mandate_delegation_cleanup
		WHERE user_id=? AND origin_chat=? AND peer_id=? AND task_id=? AND turn_id=?)))
		UPDATE agent_delegation_executions SET
		last_status=CASE WHEN last_status IN ('completed','failed','stopped') OR (last_status='interrupted' AND NOT ?) THEN last_status ELSE ? END,
		verified_at=?, query_issue='',
		orphan_verified_at=CASE WHEN ? THEN ? ELSE orphan_verified_at END,
		stop_state=CASE WHEN (SELECT stop_confirmed FROM observation) AND stop_attempt<>'' THEN 'confirmed' ELSE stop_state END,
		stop_reason=CASE WHEN (SELECT stop_confirmed FROM observation) AND stop_attempt<>'' THEN '' ELSE stop_reason END,
		stop_at=CASE WHEN (SELECT stop_confirmed FROM observation) AND stop_state IN ('requested','unconfirmed') THEN ? ELSE stop_at END
		WHERE user_id=? AND origin_chat=? AND peer_id=? AND task_id=? AND turn_id=?`,
		terminal, task.ExecutionQuiescent, user, origin, server, task.ID, task.TurnID,
		terminal, task.Status, now, manualOrphan, now, now, user, origin, server, task.ID, task.TurnID)
	return err
}

// 停止意图与终态事实在同一次 UPDATE 中仲裁；旧 ownership snapshot 不能重开已解决义务。
func (s *Store) requestDelegationStop(ref agentTaskPeerRef, owner agentDelegationOwnedTask, attempt string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	terminalGate := " AND last_status NOT IN ('completed','failed','stopped')"
	if owner.grant.mandate != nil {
		terminalGate = "" // A background execution's terminal label is not physical-exit proof.
	}
	result, err := s.db.ExecContext(ctx, `UPDATE agent_delegation_executions
		SET stop_attempt=?,stop_state='requested',stop_reason='',stop_at=?
		WHERE user_id=? AND origin_chat=? AND origin_turn=? AND peer_id=? AND task_id=? AND turn_id=?
		AND stop_state<>'confirmed'`+terminalGate,
		attempt, time.Now().UnixMilli(), owner.grant.identity.User.ID, owner.grant.chat, owner.grant.turn, ref.Server, ref.TaskID, owner.turn)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 1 {
		return n == 1, err
	}
	// 零行既可能是已经解决，也可能从未准入；后者仍必须拒绝发送取消。
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_delegation_executions
		WHERE user_id=? AND origin_chat=? AND origin_turn=? AND peer_id=? AND task_id=? AND turn_id=?)`,
		owner.grant.identity.User.ID, owner.grant.chat, owner.grant.turn, ref.Server, ref.TaskID, owner.turn).Scan(&exists); err != nil {
		return false, err
	}
	if !exists {
		return false, errors.New("No durable ownership record for the admitted execution")
	}
	return false, nil
}

func (s *Store) recordDelegationStop(ref agentTaskPeerRef, owner agentDelegationOwnedTask, attempt, state, reason string) error {
	if state == "requested" {
		_, err := s.requestDelegationStop(ref, owner, attempt)
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	terminalGate := " AND last_status NOT IN ('completed','failed','stopped')"
	if owner.grant.mandate != nil {
		terminalGate = ""
	}
	_, err := s.db.ExecContext(ctx, `UPDATE agent_delegation_executions SET stop_attempt=?,stop_state=?,stop_reason=?,stop_at=?
		WHERE user_id=? AND origin_chat=? AND origin_turn=? AND peer_id=? AND task_id=? AND turn_id=?
		AND stop_attempt=? AND stop_state<>'confirmed'`+terminalGate,
		attempt, state, reason, time.Now().UnixMilli(), owner.grant.identity.User.ID, owner.grant.chat, owner.grant.turn, ref.Server, ref.TaskID, owner.turn, attempt)
	return err
}

func (s *Store) delegationExecutionSettled(ctx context.Context, ref agentTaskPeerRef, owner agentDelegationOwnedTask) (bool, error) {
	var settled bool
	terminalGate := " OR last_status IN ('completed','failed','stopped')"
	if owner.grant.mandate != nil {
		terminalGate = ""
	}
	err := s.db.QueryRowContext(ctx, `SELECT stop_state='confirmed'`+terminalGate+`
		FROM agent_delegation_executions WHERE user_id=? AND origin_chat=? AND origin_turn=? AND peer_id=? AND task_id=? AND turn_id=?`,
		owner.grant.identity.User.ID, owner.grant.chat, owner.grant.turn, ref.Server, ref.TaskID, owner.turn).Scan(&settled)
	return settled, err
}

func (a *App) projectDelegationExecutionIssues(ctx context.Context, user, origin string, calls *[]remoteAgentCall) error {
	a.turnMu.Lock()
	var active string
	if turn := a.activeTurns[origin]; turn != nil && (turn.ctx == nil || turn.ctx.Err() == nil) {
		active = turn.id
	}
	a.turnMu.Unlock()
	type executionKey struct{ server, task, turn string }
	type taskKey struct{ server, task string }
	byExecution := make(map[executionKey]int, len(*calls))
	metadata := make(map[taskKey]remoteAgentCall, len(*calls))
	for i, call := range *calls {
		if call.Task.TurnID != "" {
			byExecution[executionKey{call.Server, call.Task.ID, call.Task.TurnID}] = i
		}
		if !call.HistoryOnly {
			metadata[taskKey{call.Server, call.Task.ID}] = call
		}
	}
	rows, err := a.store.db.QueryContext(ctx, `SELECT peer_id,task_id,turn_id,origin_turn,last_status,verified_at,query_issue,stop_state,orphan_verified_at
		FROM agent_delegation_executions WHERE user_id=? AND origin_chat=?
		AND (query_issue<>'' OR stop_state IN ('requested','unconfirmed') OR last_status IN ('running','awaiting_approval','interrupted'))
		ORDER BY peer_id,task_id,turn_id`, user, origin)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key executionKey
		var parentTurn, lastStatus, queryIssue, stopState string
		var verifiedAt, orphanVerifiedAt int64
		if err := rows.Scan(&key.server, &key.task, &key.turn, &parentTurn, &lastStatus, &verifiedAt, &queryIssue, &stopState, &orphanVerifiedAt); err != nil {
			return err
		}
		i, exact := byExecution[key]
		orphan := parentTurn != active
		needsVerification := !exact || orphan && orphanVerifiedAt == 0
		var issue string
		switch {
		case stopState == "unconfirmed" || stopState == "requested" && (orphan || !exact):
			issue = "cleanup_unconfirmed"
		case queryIssue != "" || needsVerification && delegationTaskPending(lastStatus) || orphan && lastStatus == "interrupted":
			issue = "unreachable"
		}
		if exact {
			(*calls)[i].ExecutionIssue = issue
			continue
		}
		if issue == "" {
			continue
		}
		// task 查询可把回执改成同 task 的另一 turn。原执行仍是独立义务，
		// 只能追加精确身份与已核实状态；不能借新 turn 的输出、审批或 grant 填补。
		prior := metadata[taskKey{key.server, key.task}]
		snapshot := remoteAgentCall{
			Server: key.server, ServerName: prior.ServerName, OriginChat: origin, HistoryOnly: true,
			Message: prior.Message, Title: prior.Title, GroupTitle: prior.GroupTitle, HistoryTruncated: true,
			ExecutionIssue: issue,
			Task:           remoteAgentTask{ID: key.task, TurnID: key.turn, Status: lastStatus, UpdatedAt: verifiedAt},
		}
		byExecution[key] = len(*calls)
		*calls = append(*calls, snapshot)
	}
	return rows.Err()
}
