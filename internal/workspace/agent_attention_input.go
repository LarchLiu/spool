package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	chatmodel "spool/internal/model"
)

var errAttentionInputPending = errors.New("Resolve the current question before opening another user-input channel")

// 同一确切执行只保留一个提问通道；不按文本相似度合并问题，更不把权限/凭据审批转成 Attention。
func (a *App) reserveNativeAttentionInput(ctx context.Context, child, turn string, request chatmodel.ApprovalRequest) (func(), error) {
	noop := func() {}
	if request.Kind != "input" {
		return noop, nil
	}
	grant, err := a.attentionWorkerGrant(child, turn)
	if err != nil || grant.messageTask == nil || grant.messageTask.peer != localAgentServer && !grant.messageTask.attentionBridge {
		return noop, nil
	}
	release := a.attentionInputLocks.lock(child + "\n" + turn)
	var allowed bool
	if grant.messageTask.peer == localAgentServer {
		var value any
		value, err = a.childWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
			if _, err := a.checkAttentionChildTx(ctx, tx, grant); err != nil {
				return nil, err
			}
			return attentionNativeInputAllowed(ctx, tx, grant.identity.User.ID, grant.messageTask.parent, localAgentServer, grant.messageTask.task, turn)
		})
		allowed, _ = value.(bool)
	} else {
		var body json.RawMessage
		body, err = a.childRemoteAttention(ctx, grant, remoteAttentionRequest{Operation: "native-input"}, 0)
		if err == nil {
			err = json.Unmarshal(body, &allowed)
		}
	}
	if err != nil || !allowed {
		release()
		if err == nil {
			err = errAttentionInputPending
		}
		return noop, err
	}
	return release, nil
}

func attentionNativeInputAllowed(ctx context.Context, tx *sql.Tx, user, parent, server, task, turn string) (bool, error) {
	var allowed bool
	err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM agent_attentions WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=? AND json_extract(body,'$.state') IN ('awaiting_answer','awaiting_worker'))`, user, parent, server, task, turn).Scan(&allowed)
	return allowed, err
}

func (a *App) checkNativeAttentionInput(grant agentMCPGrant) error {
	a.liveMu.Lock()
	defer a.liveMu.Unlock()
	turn := a.live[grant.chat]
	if turn.ID == grant.turn && turn.PendingApproval != nil && turn.PendingApproval.Kind == "input" {
		return errAttentionInputPending
	}
	return nil
}
