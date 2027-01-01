package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	chatmodel "spool/internal/model"
)

type workDelegationHistory struct {
	workDelegationScope
	ID          string `json:"approval_id"`
	Turn        string `json:"origin_turn"`
	Request     string `json:"request_id"`
	Created     int64  `json:"created_at"`
	Revoked     int64  `json:"revoked_at,omitempty"`
	Uses        int    `json:"uses"`
	Active      bool   `json:"active"`
	Deliverable string `json:"deliverable"`
	ProjectName string `json:"project_name"`
	ServerName  string `json:"server_name,omitempty"`
	generation  string
	key         string
}

type workDelegationPage struct {
	Turn         string                  `json:"origin_turn,omitempty"`
	Mode         string                  `json:"mode,omitempty"`
	AutoDelegate bool                    `json:"auto_delegate"`
	Items        []workDelegationHistory `json:"items"`
	Next         int64                   `json:"next,omitempty"`
}

// 只读快照：同一账号的另一设备可以撤销，但不能领用或恢复原登录的 grant。
func (a *App) liveWorkDelegationGrant(scope agentMCPGrant, entry workDelegationHistory, authority int64) (agentMCPGrant, bool) {
	a.agentMCP.mu.Lock()
	defer a.agentMCP.mu.Unlock()
	for _, current := range a.agentMCP.grants {
		if current.chat != scope.chat || current.identity.User.ID != scope.identity.User.ID || current.turn != entry.Turn || current.plan || current.messageTask != nil {
			continue
		}
		live, ok := current.workDelegations[entry.key]
		if ok && live.id == entry.ID && live.epoch == current.writeEpoch && live.authority == authority && live.serverGeneration == entry.generation && current.ctx != nil && current.ctx.Err() == nil && len(current.steers) == 0 {
			return *current, true
		}
	}
	return agentMCPGrant{}, false
}

func (a *App) workDelegationPage(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, after int64) (workDelegationPage, error) {
	page := workDelegationPage{Items: []workDelegationHistory{}}
	user := scope.identity.User.ID
	preferences, err := readDelegationPreferences(tx.QueryRow, user)
	if err != nil {
		return page, err
	}
	page.AutoDelegate = preferences.AutoDelegate
	err = tx.QueryRowContext(ctx, `SELECT t.turn_id FROM sessions s JOIN turn_actors t ON t.session_id=s.id
		WHERE s.id=? AND s.status='running' AND t.user_id=? AND t.actor_kind IN ('user','work_recovery')
		AND t.turn_id=(SELECT turn_id FROM turn_actors WHERE session_id=s.id ORDER BY started_at DESC,turn_id DESC LIMIT 1)`, scope.chat, user).Scan(&scope.turn)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return page, err
	}
	if scope.turn != "" {
		page.Turn = scope.turn
		page.Mode, err = delegationLimit(tx.QueryRow, scope)
		if err != nil {
			return page, err
		}
	}
	// 先按目标权限过滤；历史不向已失权的项目成员披露目标和输入引用。
	rows, err := tx.QueryContext(ctx, `SELECT d.sequence,d.approval_id,d.origin_turn,d.request_id,d.body,d.created_at,d.revoked_at,d.scope_key,COALESCE(p.name,''),
		(SELECT COUNT(*) FROM agent_work_delegation_uses u WHERE u.approval_id=d.approval_id)
		FROM agent_work_delegations d LEFT JOIN projects p ON p.id=json_extract(d.body,'$.project_id') AND p.archived=0
		LEFT JOIN project_members m ON m.project_id=p.id AND m.user_id=d.user_id
		WHERE d.user_id=? AND d.origin_chat=? AND (?=0 OR d.sequence<?)
		AND (COALESCE(json_extract(d.body,'$.server'),'local')<>'local' OR m.user_id IS NOT NULL) ORDER BY d.sequence DESC LIMIT 9`, user, scope.chat, after, after)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	var last int64
	scanned := 0
	for rows.Next() {
		if scanned == 8 {
			page.Next = last
			break
		}
		scanned++
		var entry workDelegationHistory
		var body string
		if err := rows.Scan(&last, &entry.ID, &entry.Turn, &entry.Request, &body, &entry.Created, &entry.Revoked, &entry.key, &entry.ProjectName, &entry.Uses); err != nil {
			return page, err
		}
		if err := json.Unmarshal([]byte(body), &entry.workDelegationScope); err != nil {
			return page, err
		}
		if entry.Server != "" && entry.Server != localAgentServer {
			peer, err := federationPeer(tx, entry.Server)
			if err != nil || !a.federationCodeModeRoute(peer, user) {
				continue
			}
			entry.ServerName, entry.generation = peer.Name, peer.generation
			entry.ProjectName = entry.Project
		}
		page.Items = append(page.Items, entry)
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	if err := rows.Close(); err != nil {
		return page, err
	}
	for i := range page.Items {
		entry := &page.Items[i]
		item, err := readWorkItem(ctx, tx, scope, entry.agentWorkAssignmentRef)
		if err != nil {
			return page, err
		}
		entry.Deliverable = item.Deliverable
		if entry.Revoked != 0 || page.Mode != "" || page.Turn != entry.Turn {
			continue
		}
		authority, err := entry.authorityRevision(ctx, tx.QueryRowContext, scope)
		if err != nil {
			continue
		}
		current, ok := a.liveWorkDelegationGrant(scope, *entry, authority)
		if !ok || (&approvedAgentWork{item: item}).checkCurrent(ctx, tx) != nil {
			continue
		}
		if entry.Server != "" && entry.Server != localAgentServer {
			entry.Active = item.Server == entry.Server && item.Project == entry.Project && a.checkRemoteWorkSourceTx(ctx, tx, current, entry.Server) == nil
			continue
		}
		project := Project{ID: item.Project, Name: entry.ProjectName}
		if err := tx.QueryRowContext(ctx, `SELECT path FROM projects WHERE id=?`, project.ID).Scan(&project.Path); err != nil {
			return page, err
		}
		entry.Active = a.checkLocalDelegationTx(ctx, tx, current, project) == nil
	}
	return page, nil
}

// 两种写入都只收紧权限，分别按确切审批和父回合幂等；不能通过此 API 授予权限。
func (a *App) humanWorkDelegations(ctx context.Context, identity authIdentity, in agentWorkHumanRequest) (any, error) {
	if in.SubmissionID != "" || in.RequestID != "" || in.ReviewVersion != "" || len(in.Checks) != 0 || in.Reason != "" || in.AcceptRisk || in.After < 0 || in.Operation != "delegations" && in.After != 0 {
		return nil, errAgentWorkAccess
	}
	return a.humanWorkOperation(ctx, identity, in.OriginChat, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		switch in.Operation {
		case "delegations":
			if in.ApprovalID != "" || in.OriginTurn != "" || in.Decision != "" {
				return nil, errAgentWorkAccess
			}
		case "revoke_delegation":
			if !chatmodel.ValidID(in.ApprovalID) || in.OriginTurn != "" || in.Decision != "" {
				return nil, errAgentWorkAccess
			}
			result, err := tx.ExecContext(ctx, `UPDATE agent_work_delegations SET revoked_at=CASE WHEN revoked_at=0 THEN ? ELSE revoked_at END
				WHERE user_id=? AND origin_chat=? AND approval_id=?`, time.Now().UnixMilli(), identity.User.ID, scope.chat, in.ApprovalID)
			if err != nil {
				return nil, err
			}
			if n, _ := result.RowsAffected(); n != 1 {
				return nil, errAgentWorkAccess
			}
		case "limit_delegation":
			if !chatmodel.ValidID(in.OriginTurn) || in.ApprovalID != "" || (in.Decision != "confirm_each" && in.Decision != "paused") {
				return nil, errAgentWorkAccess
			}
			scope.turn = in.OriginTurn
			record, _, err := readWorkRecoveryForTurn(ctx, tx, scope)
			if err != nil {
				return nil, err
			}
			// 登录身份已由 humanWorkOperation 核验，自动回合还须匹配精确的来源和尝试。
			parent := scope
			parent.mandate = record.Mandate
			if err := a.checkDelegationParentTx(ctx, tx, parent); err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO agent_work_delegation_limits VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING`, identity.User.ID, scope.chat, scope.turn, in.Decision, time.Now().UnixMilli()); err != nil {
				return nil, err
			}
		default:
			return nil, errAgentWorkAccess
		}
		return a.workDelegationPage(ctx, tx, scope, in.After)
	})
}
