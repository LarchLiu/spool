package workspace

import (
	"context"
	"encoding/json"
	"time"

	chatmodel "spool/internal/model"
)

// 收据只对既有通知线路去重，不保证外部投递，也不重放模型或创建新恢复事件。
func (a *App) publishWorkMandateNotifications(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, err := a.store.db.QueryContext(ctx, `SELECT mandate_body,attempt_body FROM (
		SELECT m.body AS mandate_body,t.body AS attempt_body,m.created_at AS created_at,t.rowid AS attempt_order
		FROM agent_work_mandates m JOIN agent_work_mandate_attempts t ON t.mandate_id=m.mandate_id AND t.mandate_version=m.version
		WHERE (t.state='needs_attention' OR COALESCE(json_extract(t.body,'$.finished_at'),0)>0)
		AND NOT EXISTS(SELECT 1 FROM agent_work_mandate_notifications n WHERE n.mandate_id=m.mandate_id AND n.mandate_version=m.version AND n.attempt_id=t.attempt_id)
		UNION ALL
		SELECT m.body,'',m.created_at,0 FROM agent_work_mandates m
		WHERE ((m.state='needs_attention' AND NOT EXISTS(SELECT 1 FROM agent_work_mandate_attempts t WHERE t.mandate_id=m.mandate_id AND t.mandate_version=m.version))
			OR m.state='expired' OR (m.state='active' AND json_extract(m.body,'$.expires_at')<=?))
		AND NOT EXISTS(SELECT 1 FROM agent_work_mandate_notifications n WHERE n.mandate_id=m.mandate_id AND n.mandate_version=m.version AND n.attempt_id='')
		) ORDER BY created_at,attempt_order LIMIT 16`, workRecoveryNow())
	if err != nil {
		return
	}
	type notification struct {
		mandate agentWorkMandate
		attempt agentWorkMandateAttempt
	}
	var pending []notification
	for rows.Next() {
		var value notification
		var mandateBody, attemptBody []byte
		if err = rows.Scan(&mandateBody, &attemptBody); err == nil {
			err = json.Unmarshal(mandateBody, &value.mandate)
		}
		if err == nil && len(attemptBody) != 0 {
			err = json.Unmarshal(attemptBody, &value.attempt)
		}
		if err != nil {
			break
		}
		pending = append(pending, value)
	}
	rowsErr := rows.Err()
	rows.Close()
	if err != nil || rowsErr != nil {
		return
	}
	for _, value := range pending {
		m, attempt := value.mandate, value.attempt
		id := chatmodel.NewID()
		// 当前授权代次在收据写入时仍须匹配；撤销后不补发过期通知。
		result, err := a.store.db.ExecContext(ctx, `INSERT OR IGNORE INTO agent_work_mandate_notifications
			SELECT ?,mandate_id,version,? FROM agent_work_mandates WHERE mandate_id=? AND version=?`, id, attempt.ID, m.ID, m.Version)
		if err != nil {
			return
		}
		changed, err := result.RowsAffected()
		if err != nil || changed != 1 {
			continue
		}
		turn := attempt.TurnID
		if turn == "" {
			turn = m.SourceTurn
		}
		a.enqueuePush(pushJob{eventID: id, chatID: m.OriginChat, turnID: turn, kind: "work_recovery", workMandateID: m.ID, workMandateVersion: m.Version, workMandateUser: m.UserID})
	}
}

// 通知不是授权，失权/换代后不能借旧收据读取工作或向其他参与人泄露信息。
func (a *App) workMandateNotificationCurrent(job pushJob) bool {
	if !chatmodel.ValidID(job.workMandateID) || job.workMandateVersion < 1 || job.workMandateUser == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var current bool
	err := a.store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_mandates m
		JOIN users u ON u.id=m.user_id AND u.disabled=0
		WHERE m.mandate_id=? AND m.version=? AND m.origin_chat=? AND m.user_id=?
		AND EXISTS(SELECT 1 FROM agent_work_specs w WHERE w.user_id=m.user_id AND w.origin_chat=m.origin_chat AND w.work_id=m.work_id)
		AND EXISTS(SELECT 1 FROM agent_work_mandate_notifications n WHERE n.notification_id=? AND n.mandate_id=m.mandate_id AND n.mandate_version=m.version))`, job.workMandateID, job.workMandateVersion, job.chatID, job.workMandateUser, job.eventID).Scan(&current)
	return err == nil && current
}
