package workspace

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spool/internal/kanban"
	chatmodel "spool/internal/model"
)

const retiredTaskTableCount = `SELECT count(*) FROM sqlite_schema WHERE type='table'
	AND (name GLOB 'project_task_*' OR name IN ('project_tasks', 'taskflow_objects', 'kanban_migrations'))`

func seedRetiredTaskCleanup(t *testing.T, store *Store) (User, Project, chatmodel.Session, kanban.Thread) {
	t.Helper()
	owner := testUser(t, store, "retired-task-owner")
	project := testProject(t, store, owner)
	chat, err := store.CreateChat(owner.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetNativeSession(chat.ID, "retained-native-chat"); err != nil {
		t.Fatal(err)
	}
	board := &kanban.Store{DB: store.db, Access: store}
	card, err := board.SaveThread(owner.ID, project.ID, kanban.Thread{Title: "Current Kanban thread"})
	if err != nil {
		t.Fatal(err)
	}
	// 旧任务执行记录引用了共用的项目和聊天。
	if _, err := store.db.Exec(`
CREATE TABLE taskflow_objects(id TEXT PRIMARY KEY);
CREATE TABLE kanban_migrations(version INTEGER PRIMARY KEY);
CREATE TABLE project_tasks(id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id));
CREATE TABLE project_task_actions(task_id TEXT REFERENCES project_tasks(id));
CREATE TABLE project_task_specs(task_id TEXT REFERENCES project_tasks(id));
CREATE TABLE project_task_sources(task_id TEXT REFERENCES project_tasks(id));
CREATE TABLE project_task_requests(id TEXT PRIMARY KEY);
CREATE TABLE project_task_runs(id TEXT PRIMARY KEY, task_id TEXT REFERENCES project_tasks(id), session_id TEXT REFERENCES sessions(id));
CREATE TABLE project_task_reviews(id TEXT PRIMARY KEY, task_id TEXT REFERENCES project_tasks(id), run_id TEXT REFERENCES project_task_runs(id));
CREATE TABLE project_task_decisions(review_id TEXT REFERENCES project_task_reviews(id), task_id TEXT REFERENCES project_tasks(id));
INSERT INTO taskflow_objects VALUES('old-card');
INSERT INTO kanban_migrations VALUES(1);
INSERT INTO project_tasks VALUES('old-task', (SELECT id FROM projects));
INSERT INTO project_task_actions VALUES('old-task');
INSERT INTO project_task_specs VALUES('old-task');
INSERT INTO project_task_sources VALUES('old-task');
INSERT INTO project_task_requests VALUES('old-request');
INSERT INTO project_task_runs VALUES('old-run', 'old-task', (SELECT id FROM sessions));
INSERT INTO project_task_reviews VALUES('old-review', 'old-task', 'old-run');
INSERT INTO project_task_decisions VALUES('old-review', 'old-task');`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO project_meetings
		(id,project_id,owner_id,client_id,title,device,created_at,activity_at,notes_chat_id)
		VALUES ('meeting', ?, ?, 'client', 'Meeting', 'device', 0, 0, ?)`, project.ID, owner.ID, chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO project_meeting_drafts VALUES
		('meeting', ?, 0, 'old-card'), ('meeting', ?, 1, ?)`, chat.ID, chat.ID, card.ID); err != nil {
		t.Fatal(err)
	}
	return owner, project, chat, card
}

func requireRetiredTaskTableCount(t *testing.T, db *sql.DB, want int) {
	t.Helper()
	var count int
	if err := db.QueryRow(retiredTaskTableCount).Scan(&count); err != nil || count != want {
		t.Fatalf("retired tables = %d, want %d, error %v", count, want, err)
	}
}

func TestRetiredTaskCleanupOnStartup(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	old, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	owner, project, chat, card := seedRetiredTaskCleanup(t, old)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	service, err := OpenService(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	store := service.Store
	requireRetiredTaskTableCount(t, store.db, 0)
	if saved, ok := store.Get(chat.ID); !ok || saved.ProjectID != project.ID || saved.NativeSessionID != "retained-native-chat" {
		t.Fatalf("cleanup lost the existing chat: %+v, found=%v", saved, ok)
	}
	board := &kanban.Store{DB: store.db, Access: store}
	items, err := board.Board(owner.ID, project.ID)
	if err != nil || len(items.Items) != 1 || items.Items[0].ID != card.ID {
		t.Fatalf("cleanup changed current Kanban threads: %+v, %v", items.Items, err)
	}
	drafts, err := store.savedMeetingDrafts(t.Context(), "meeting", chat.ID)
	if err != nil || len(drafts) != 1 || drafts[1] != card.ID {
		t.Fatalf("meeting draft records after cleanup: %+v, %v", drafts, err)
	}
	// 清理完成后 SQLite 必须允许其他连接读取；服务仍持有运行租约。
	observer, err := sql.Open("sqlite", store.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = observer.Close() })
	requireRetiredTaskTableCount(t, observer, 0)
	if err := observer.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO project_meeting_drafts VALUES ('meeting', ?, 2, 'missing-after-upgrade')`, chat.ID); err != nil {
		t.Fatal(err)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenService(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	requireRetiredTaskTableCount(t, reopened.Store.db, 0)
	drafts, err = reopened.Store.savedMeetingDrafts(t.Context(), "meeting", chat.ID)
	if err != nil || len(drafts) != 2 || drafts[1] != card.ID || drafts[2] != "missing-after-upgrade" {
		t.Fatalf("repeated startup changed meeting drafts: %+v, %v", drafts, err)
	}
}

func TestRetiredTaskCleanupRequiresExclusiveStartup(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	old, err := OpenAdministration(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	if _, err := old.Store.db.Exec(`CREATE TABLE taskflow_objects(id TEXT PRIMARY KEY); INSERT INTO taskflow_objects VALUES('old-card')`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Store.db.Exec(`UPDATE runtime_lease SET expires_at=0`); err != nil {
		t.Fatal(err)
	}
	if competing, err := OpenService(root); err == nil || !strings.Contains(err.Error(), "lock workspace database for retired task cleanup") {
		if competing != nil {
			_ = competing.Close()
		}
		t.Fatalf("expected an exclusive lock failure while the old instance is open, got %v", err)
	}
	requireRetiredTaskTableCount(t, old.Store.db, 1)

	// 模拟进程已经退出但仍留下未过期的租约。
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", databasePath(root))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`INSERT INTO runtime_lease VALUES (1, 'old', ?)`, time.Now().Add(time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if competing, err := OpenService(root); err == nil || !strings.Contains(err.Error(), "already managed") {
		if competing != nil {
			_ = competing.Close()
		}
		t.Fatalf("expected an active lease to block cleanup, got %v", err)
	}
	inspect, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inspect.Close() })
	requireRetiredTaskTableCount(t, inspect.db, 1)
}

func TestRetiredTaskCleanupRollsBackOnFailure(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	old, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	_, _, chat, _ := seedRetiredTaskCleanup(t, old)
	if _, err := old.db.Exec(`CREATE TABLE unrelated_task_reference(id TEXT PRIMARY KEY REFERENCES project_tasks(id));
		INSERT INTO unrelated_task_reference VALUES('old-task');`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	if service, err := OpenService(root); err == nil || !strings.Contains(err.Error(), "remove retired task table project_tasks") {
		if service != nil {
			_ = service.Close()
		}
		t.Fatalf("expected cleanup failure for a table still referenced by foreign keys, got %v", err)
	}
	inspect, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inspect.Close() })
	requireRetiredTaskTableCount(t, inspect.db, 10)
	drafts, err := inspect.savedMeetingDrafts(t.Context(), "meeting", chat.ID)
	if err != nil || len(drafts) != 2 || drafts[0] != "old-card" {
		t.Fatalf("failed cleanup changed draft references: %+v, %v", drafts, err)
	}
	var leases int
	if err := inspect.db.QueryRow(`SELECT count(*) FROM runtime_lease`).Scan(&leases); err != nil || leases != 0 {
		t.Fatalf("failed startup retained its lease: %d, %v", leases, err)
	}
}

func TestRetiredTaskCleanupWaitsForStartupChecks(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	old, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	if _, err := old.db.Exec(`DROP TABLE kanban_objects; CREATE TABLE taskflow_objects(id TEXT PRIMARY KEY); INSERT INTO taskflow_objects VALUES('old-card')`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	relayDir := filepath.Join(root, "relay")
	if err := os.MkdirAll(relayDir, 0o700); err != nil {
		t.Fatal(err)
	}
	credentials := filepath.Join(relayDir, "registrations.json")
	if err := os.WriteFile(credentials, []byte("invalid json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if service, err := OpenService(root); err == nil || !strings.Contains(err.Error(), "invalid saved relay credentials") {
		if service != nil {
			_ = service.Close()
		}
		t.Fatalf("expected startup to fail before cleanup, got %v", err)
	}
	inspect, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inspect.Close() })
	requireRetiredTaskTableCount(t, inspect.db, 1)
	if err := inspect.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(credentials, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	service, err := OpenService(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	requireRetiredTaskTableCount(t, service.Store.db, 0)
}
