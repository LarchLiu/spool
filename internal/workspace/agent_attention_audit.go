package workspace

import (
	"context"
	"database/sql"
	"time"
)

// 与问题状态同事务保存真实来源，不把主 Agent 代答或系统续接记作用户点击。
// 仅记录修订和来源，不复制自由文本、凭据或原生审批内容。
func recordAttentionDecision(ctx context.Context, tx *sql.Tx, item *agentAttention, in agentAttentionRespond, identity authIdentity, grant *agentMCPGrant) error {
	decision := agentAttentionDecision{Operation: "answer", Source: "user", UserID: identity.User.ID, CreatedAt: time.Now().UnixMilli()}
	if in.Escalate {
		decision.Operation = "escalate"
	} else if in.Return {
		decision.Operation = "return"
	}
	if item.Answer != nil {
		decision.AnswerRevision = item.Answer.Revision
	}
	if grant != nil {
		decision.Source, decision.UserID = "agent", grant.identity.User.ID
		if err := tx.QueryRowContext(ctx, `SELECT backend FROM sessions WHERE id=?`, grant.chat).Scan(&decision.Backend); err != nil {
			return err
		}
	}
	item.Decisions = append(item.Decisions, decision)
	return nil
}
