package workspace

import (
	"fmt"
	"strings"
	"time"
)

// 删除顺序遵循旧表的外键依赖，不包括仍在使用的项目、聊天或新版看板表。
var retiredTaskTables = [...]string{
	"project_task_decisions",
	"project_task_reviews",
	"project_task_runs",
	"project_task_specs",
	"project_task_actions",
	"project_task_sources",
	"project_task_requests",
	"project_tasks",
	"taskflow_objects",
	"kanban_migrations",
}

var retiredTaskTablesExist = `EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name IN ('` + strings.Join(retiredTaskTables[:], "','") + `'))`

func (s *Store) lockRetiredTaskCleanup() (bool, error) {
	var needed bool
	if err := s.db.QueryRow(`SELECT ` + retiredTaskTablesExist).Scan(&needed); err != nil || !needed {
		return false, err
	}

	// Store 只使用一个 SQLite 连接。保持独占模式直到启动清理完成，防止
	// 尚未关闭数据库的旧进程在其租约过期后与新版并行使用数据库。
	if _, err := s.db.Exec(`PRAGMA locking_mode=EXCLUSIVE; BEGIN EXCLUSIVE; COMMIT;`); err != nil {
		return false, fmt.Errorf("lock workspace database for retired task cleanup (exit all Desktop and Server instances first): %w", err)
	}
	return true, nil
}

func (s *Store) cleanupRetiredTasks(lease string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 重新检查退役表，以防另一实例在本次启动取得独占锁前已经清理过。
	// OpenStore 已建好新版看板和会议表；保留指向当前项目现有卡片的保存记录。
	if _, err := tx.Exec(`DELETE FROM project_meeting_drafts WHERE ` + retiredTaskTablesExist + ` AND NOT EXISTS (
		SELECT 1 FROM project_meetings m JOIN kanban_objects k ON k.project_id=m.project_id
		WHERE m.id=project_meeting_drafts.meeting_id AND k.kind='item' AND k.id=project_meeting_drafts.item_id
	)`); err != nil {
		return fmt.Errorf("remove retired meeting draft references: %w", err)
	}
	for _, name := range retiredTaskTables {
		if _, err := tx.Exec(`DROP TABLE IF EXISTS ` + name); err != nil {
			return fmt.Errorf("remove retired task table %s: %w", name, err)
		}
	}
	// 从清理结束时开始续租；此时仍持有 SQLite 独占锁。
	res, err := tx.Exec(`UPDATE runtime_lease SET expires_at=? WHERE token=?`, time.Now().Add(runtimeLeaseDuration).UnixMilli(), lease)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return fmt.Errorf("database lease lost during retired task cleanup")
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit retired task cleanup: %w", err)
	}
	// SQLite 在切回 NORMAL 后的下一次数据库访问时释放独占锁。
	_, err = s.db.Exec(`PRAGMA locking_mode=NORMAL; SELECT name FROM sqlite_schema LIMIT 1;`)
	return err
}
