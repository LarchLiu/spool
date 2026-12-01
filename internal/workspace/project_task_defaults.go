package workspace

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"spool/internal/taskflow"
)

type desktopTaskProject struct{ id, path string }

// 仅从符合会话创建权限且尚未配置任务的项目读取 ID 和路径。
const desktopTaskProjectsSQL = `SELECT p.id,p.path FROM project_members m
	JOIN projects p ON p.id=m.project_id JOIN users u ON u.id=m.user_id
	LEFT JOIN project_member_own_access own ON own.project_id=p.id AND own.user_id=u.id
	WHERE m.user_id=? AND p.archived=0 AND u.disabled=0 AND COALESCE(own.access,'create')='create'
	AND NOT EXISTS(SELECT 1 FROM taskflow_objects WHERE kind='project_config' AND id=p.id)`

// InitializeDesktopTaskProjects 只用于本机 Desktop 的登录会话。projectID 为空时扫描候选；
// 保存单个项目时只检查该项目。
func (s *Service) InitializeDesktopTaskProjects(ctx context.Context, token, projectID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	account := s.DesktopNotificationAccount(token)
	if account == "" {
		return nil
	}
	store := s.Store
	projects, err := store.desktopTaskProjects(ctx, account, projectID)
	if err != nil {
		return err
	}
	var failures error
	for _, project := range projects {
		if err := ctx.Err(); err != nil {
			return errors.Join(failures, err)
		}
		info, _, err := readLocalTaskRepository(ctx, project.path)
		if err == nil {
			err = store.initializeDesktopTaskProject(ctx, project, account, tokenHash(token), info.Defaults)
		}
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("project %s: %w", project.id, err))
		}
	}
	return failures
}

func (s *Store) desktopTaskProjects(ctx context.Context, account, projectID string) ([]desktopTaskProject, error) {
	query, args := desktopTaskProjectsSQL, []any{account}
	if projectID != "" {
		query += ` AND p.id=?`
		args = append(args, projectID)
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY p.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var projects []desktopTaskProject
	for rows.Next() {
		var project desktopTaskProject
		if err := rows.Scan(&project.id, &project.path); err != nil {
			return nil, err
		}
		projects = append(projects, project)
	}
	return projects, rows.Err()
}

var errDesktopTaskProjectChanged = errors.New("desktop task initialization snapshot no longer applies")

func (s *Store) initializeDesktopTaskProject(ctx context.Context, project desktopTaskProject, account, sessionHash string, defaults TaskRepositoryDefaults) error {
	flow := &taskflow.Store{DB: s.db, Access: s, Changed: func() { s.changes.publish(changeNavigation) }}
	err := flow.InitializeConfig(ctx, project.id, account, defaults.Remote, defaults.Upstream, defaults.Target, func(tx *sql.Tx) ([]taskflow.Grant, error) {
		var eligible bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(`+desktopTaskProjectsSQL+` AND p.id=? AND p.path=?)`, account, project.id, project.path).Scan(&eligible); err != nil {
			return nil, err
		}
		if !eligible {
			return nil, errDesktopTaskProjectChanged
		}
		now := time.Now()
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM auth_sessions a JOIN users u ON u.id=a.user_id`+
			authSessionFederationJoins+`WHERE `+validAuthSessionSQL+` AND u.id=?)`, sessionHash, now.UnixMilli(), now.Add(-federationOffline).UnixMilli(), account).Scan(&eligible); err != nil {
			return nil, err
		}
		if !eligible {
			return nil, errDesktopTaskProjectChanged
		}
		rows, err := tx.QueryContext(ctx, `SELECT m.user_id FROM project_members m JOIN users u ON u.id=m.user_id
			LEFT JOIN project_member_own_access own ON own.project_id=m.project_id AND own.user_id=m.user_id
			WHERE m.project_id=? AND m.user_id<>? AND u.disabled=0 AND COALESCE(own.access,'create')='create' ORDER BY m.user_id`, project.id, account)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var grants []taskflow.Grant
		for rows.Next() {
			var user string
			if err := rows.Scan(&user); err != nil {
				return nil, err
			}
			grants = append(grants, taskflow.Grant{User: user, Edit: true})
		}
		return grants, rows.Err()
	})
	if errors.Is(err, errDesktopTaskProjectChanged) || errors.Is(err, taskflow.ErrConflict) {
		return nil
	}
	return err
}
