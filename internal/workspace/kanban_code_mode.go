package workspace

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"spool/internal/kanban"
	chatmodel "spool/internal/model"
)

func (a *App) codeModeThreadWriteAuthorization(ctx context.Context, grant agentMCPGrant, project string) kanban.WriteAuthorization {
	return kanban.WriteAuthorization{
		Check: func(ctx context.Context, tx *sql.Tx) error {
			return a.checkCodeModeCardTransaction(ctx, tx, grant, project)
		},
		Commit: func(commit func() error) error {
			return a.agentMCP.commitWrite(ctx, grant, commit)
		},
	}
}

func (a *App) checkCodeModeCardTransaction(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, project string) error {
	select {
	case <-a.shutdown:
		return context.Canceled
	default:
	}
	var canCreate bool
	user := grant.identity.User.ID
	// Recheck the source login, local session visibility, and board access in
	// the same snapshot as the thread edit.
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(own.access,'create')='create' FROM auth_sessions auth
		JOIN users u ON u.id=auth.user_id JOIN project_members member ON member.user_id=u.id
		JOIN projects p ON p.id=member.project_id JOIN sessions s ON s.project_id=p.id
		LEFT JOIN project_member_own_access own ON own.project_id=p.id AND own.user_id=u.id
		LEFT JOIN users owner ON owner.id=s.user_id
		WHERE auth.token_hash=? AND auth.expires_at>? AND u.id=? AND u.disabled=0 AND p.id=? AND p.archived=0
		AND s.id=? AND s.status=? AND `+visibleSessionSQL+` AND `+controllableSessionSQL+`
		AND (owner.disabled=0 OR EXISTS(SELECT 1 FROM local_sessions WHERE session_id=s.id))
		AND `+mainSessionSQL+`
		AND NOT EXISTS(SELECT 1 FROM automation_chats WHERE session_id=s.id)
		AND NOT EXISTS(SELECT 1 FROM federation_users WHERE user_id=u.id)`, grant.identity.TokenHash, time.Now().UnixMilli(), user,
		project, grant.chat, chatmodel.StatusRunning).Scan(&canCreate)
	if errors.Is(err, sql.ErrNoRows) {
		return kanban.ErrPermission
	}
	if err != nil {
		return err
	}
	return kanban.CheckPlanningDraftAccess(ctx, tx, user, project, canCreate)
}
