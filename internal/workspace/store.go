package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	_ "modernc.org/sqlite"

	"spool/internal/agent"
	"spool/internal/kanban"
	chatmodel "spool/internal/model"
)

var errSessionConversion = errors.New("Could not convert this chat to another agent. Its native history must be available; the original chat is unchanged.")
var errTurnChanged = errors.New("turn changed while agent was running")

type Store struct {
	changes          changeHub
	notifications    notificationHub
	updateEvents     chan struct{}
	historyCache     nativeHistoryCache
	codexHistory     codexWindows
	antigravityCache antigravityHistoryCache
	settingsMu       sync.Mutex
	// libraryMu 覆盖文件快照读取、发布、数据库提交和版本清理；始终先于 SQL 事务。
	libraryMu                             sync.Mutex
	meetingAudioReads, meetingAudioWrites chan struct{}
	// pinMu guards short pin state/SQLite changes, never provider I/O.
	pinMu        sync.Mutex
	pinSection   chan struct{}
	pinEpoch     uint64
	pinWriting   bool
	pinComplete  bool
	pinOrder     []string
	pinPresent   map[string]bool
	pinMoved     map[string]bool
	pinConfirmed map[nativePinIntent]struct{}
	pinHistory   map[string]bool
	mu           sync.Mutex
	agentMu      sync.Mutex
	// localScanMu serializes provider discovery and owns localIndex,
	// localClaude and localFailing. localMu guards localScanAt and the
	// projection of discovered sessions; it is never held during discovery.
	localScanMu        sync.Mutex
	localMu            sync.Mutex
	localScanAt        time.Time
	localIndex         agent.LocalSessionIndex
	localClaude        agent.ClaudeSessionLister
	localFailing       string
	dshDiscoverySource string // 由 localScanMu 保护；home 变化时撤销旧 DSH 快照。
	localSources       map[chatmodel.Backend]agent.SessionLister
	localContext       context.Context
	localCancel        context.CancelFunc
	// ACP 正文仅属于当前进程的有界运行视图，重启后只读原生记录。
	acpMemory    map[string]*acpMemoryHistory
	dshMu        sync.RWMutex
	dshHost      dshHostRunner
	root         string
	db           *sql.DB
	runtimeMu    sync.Mutex
	runtimeTurns map[string]chatmodel.Turn
	// Serializes voice uploads with the sweep of an old App's queue.
	voiceMu          sync.Mutex
	voiceSubmissions keyedMutex
	// A replaceable snapshot of provider metadata, never independent archive state.
	nativeMu       sync.RWMutex
	nativeSessions map[string]agent.LocalSession
}

const schema = `
CREATE TABLE IF NOT EXISTS kanban_steer_contexts(session_id TEXT NOT NULL,input_id TEXT NOT NULL,prefix_hash TEXT NOT NULL,prefix_bytes INTEGER NOT NULL,inherited INTEGER NOT NULL DEFAULT 0,alias_input_id TEXT NOT NULL DEFAULT '',alias_turn_id TEXT NOT NULL DEFAULT '',PRIMARY KEY(session_id,input_id),FOREIGN KEY(session_id) REFERENCES sessions(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS kanban_item_chats(project_id TEXT NOT NULL,item_id TEXT NOT NULL,session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,PRIMARY KEY(project_id,item_id,session_id));
CREATE INDEX IF NOT EXISTS kanban_item_chats_session ON kanban_item_chats(session_id);
CREATE TABLE IF NOT EXISTS meta(key TEXT PRIMARY KEY,value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS users(id TEXT PRIMARY KEY,username TEXT NOT NULL UNIQUE COLLATE NOCASE,nickname TEXT NOT NULL,password_hash TEXT NOT NULL,disabled INTEGER NOT NULL DEFAULT 0,created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS deleted_users(user_id TEXT PRIMARY KEY REFERENCES users(id));
CREATE TABLE IF NOT EXISTS user_administrators(user_id TEXT PRIMARY KEY REFERENCES users(id),enabled INTEGER NOT NULL DEFAULT 0 CHECK(enabled IN (0,1)));
CREATE TABLE IF NOT EXISTS admin_operations(id TEXT PRIMARY KEY,user_id TEXT NOT NULL REFERENCES users(id),request_id TEXT NOT NULL,digest TEXT NOT NULL,kind TEXT NOT NULL,status TEXT NOT NULL,result TEXT NOT NULL DEFAULT '',created_at INTEGER NOT NULL,UNIQUE(user_id,request_id));
CREATE TABLE IF NOT EXISTS user_avatars(user_id TEXT PRIMARY KEY REFERENCES users(id),style TEXT NOT NULL,seed TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS user_remote_desktop(user_id TEXT PRIMARY KEY REFERENCES users(id),enabled INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS user_adb_bridge(user_id TEXT PRIMARY KEY REFERENCES users(id),enabled INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS user_adb_bridge_epochs(user_id TEXT PRIMARY KEY REFERENCES users(id),epoch INTEGER NOT NULL);
CREATE TRIGGER IF NOT EXISTS revoke_user_adb_bridge AFTER UPDATE OF enabled ON user_adb_bridge
WHEN OLD.enabled=1 AND NEW.enabled=0 BEGIN
  INSERT INTO user_adb_bridge_epochs(user_id,epoch) VALUES(OLD.user_id,1)
    ON CONFLICT(user_id) DO UPDATE SET epoch=epoch+1;
END;
CREATE TABLE IF NOT EXISTS projects(id TEXT PRIMARY KEY,name TEXT NOT NULL,path TEXT NOT NULL UNIQUE,archived INTEGER NOT NULL DEFAULT 0,shared_chats INTEGER NOT NULL DEFAULT 0,created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS project_members(project_id TEXT NOT NULL REFERENCES projects(id),user_id TEXT NOT NULL REFERENCES users(id),PRIMARY KEY(project_id,user_id));
CREATE INDEX IF NOT EXISTS project_members_user_project ON project_members(user_id,project_id);
CREATE TABLE IF NOT EXISTS project_member_access(project_id TEXT NOT NULL,user_id TEXT NOT NULL,access TEXT NOT NULL CHECK(access IN ('read-only','control')),PRIMARY KEY(project_id,user_id),FOREIGN KEY(project_id,user_id) REFERENCES project_members(project_id,user_id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS project_member_own_access(project_id TEXT NOT NULL,user_id TEXT NOT NULL,access TEXT NOT NULL CHECK(access IN ('read-only','create')),PRIMARY KEY(project_id,user_id),FOREIGN KEY(project_id,user_id) REFERENCES project_members(project_id,user_id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS project_member_upload(project_id TEXT NOT NULL,user_id TEXT NOT NULL,enabled INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(project_id,user_id),FOREIGN KEY(project_id,user_id) REFERENCES project_members(project_id,user_id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS project_local_sharing(project_id TEXT PRIMARY KEY REFERENCES projects(id),enabled INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS project_file_access(project_id TEXT PRIMARY KEY REFERENCES projects(id),allow_external_files INTEGER NOT NULL DEFAULT 1);
CREATE TABLE IF NOT EXISTS project_permission_preferences(project_id TEXT NOT NULL REFERENCES projects(id),backend TEXT NOT NULL,mode TEXT NOT NULL,PRIMARY KEY(project_id,backend));
CREATE TABLE IF NOT EXISTS library_items(id TEXT PRIMARY KEY,kind TEXT NOT NULL CHECK(kind IN ('mcp','skill')),name TEXT NOT NULL,description TEXT NOT NULL,enabled INTEGER NOT NULL,revision TEXT NOT NULL,body TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS project_library_bindings(project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,kind TEXT NOT NULL CHECK(kind IN ('mcp','skill')),item_id TEXT NOT NULL REFERENCES library_items(id),position INTEGER NOT NULL,PRIMARY KEY(project_id,item_id),UNIQUE(project_id,kind,position));
CREATE INDEX IF NOT EXISTS project_library_bindings_item ON project_library_bindings(item_id,project_id);
CREATE TABLE IF NOT EXISTS sessions(id TEXT PRIMARY KEY,user_id TEXT REFERENCES users(id),project_id TEXT REFERENCES projects(id),title TEXT NOT NULL,backend TEXT NOT NULL,native_session_id TEXT NOT NULL DEFAULT '',native_session_path TEXT NOT NULL DEFAULT '',model TEXT NOT NULL DEFAULT '',reasoning_effort TEXT NOT NULL DEFAULT '',permission_mode TEXT NOT NULL DEFAULT '',status TEXT NOT NULL,created_at INTEGER NOT NULL,updated_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS chat_mcp_overrides(session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,ids_json TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS sessions_owner ON sessions(user_id,project_id,updated_at DESC);
CREATE INDEX IF NOT EXISTS sessions_native ON sessions(backend,native_session_id);
CREATE TABLE IF NOT EXISTS sidebar_native_pins(user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,thread_id TEXT NOT NULL,PRIMARY KEY(user_id,session_id));
CREATE INDEX IF NOT EXISTS sidebar_native_pins_thread ON sidebar_native_pins(thread_id);
CREATE TABLE IF NOT EXISTS sidebar_native_pin_intents(id TEXT NOT NULL UNIQUE,user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,thread_id TEXT NOT NULL,migration INTEGER NOT NULL,confirmed INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(user_id,session_id));
CREATE INDEX IF NOT EXISTS sidebar_native_pin_intents_thread ON sidebar_native_pin_intents(thread_id);
CREATE TABLE IF NOT EXISTS session_transcript_hints(session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,backend TEXT NOT NULL,native_session_id TEXT NOT NULL,directory TEXT NOT NULL);
CREATE TRIGGER IF NOT EXISTS invalidate_session_transcript_hint AFTER UPDATE OF backend,native_session_id ON sessions
WHEN OLD.backend<>NEW.backend OR OLD.native_session_id<>NEW.native_session_id BEGIN
  DELETE FROM session_transcript_hints WHERE session_id=NEW.id;
END;
CREATE TABLE IF NOT EXISTS project_plugin_chats(session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,plugin_id TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS local_sessions(session_id TEXT PRIMARY KEY REFERENCES sessions(id),visible INTEGER NOT NULL DEFAULT 1,directory TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS local_session_files(session_id TEXT PRIMARY KEY REFERENCES local_sessions(session_id),generation TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS spool_native_sessions(backend TEXT NOT NULL,native_session_id TEXT NOT NULL,PRIMARY KEY(backend,native_session_id));
CREATE TABLE IF NOT EXISTS session_workspaces(session_id TEXT PRIMARY KEY REFERENCES sessions(id),directory TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS settings(key TEXT PRIMARY KEY,value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS agents(backend TEXT PRIMARY KEY,body TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS dsh_chat_bindings(chat_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,source TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS dsh_fork_recovery(id TEXT PRIMARY KEY,user_id TEXT NOT NULL,source_chat_id TEXT NOT NULL,source TEXT NOT NULL,native_session_id TEXT NOT NULL,created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS dsh_history_bindings(source_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,chat_id TEXT NOT NULL UNIQUE REFERENCES sessions(id) ON DELETE CASCADE,source_version TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS entity_summaries(kind TEXT NOT NULL,target TEXT NOT NULL,body TEXT NOT NULL,PRIMARY KEY(kind,target));
CREATE TABLE IF NOT EXISTS project_automations(project_id TEXT PRIMARY KEY REFERENCES projects(id),body TEXT NOT NULL,next_run_at INTEGER NOT NULL,last_run_at INTEGER NOT NULL DEFAULT 0,last_error TEXT NOT NULL DEFAULT '',last_chat_id TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS automation_runs(id TEXT PRIMARY KEY,project_id TEXT NOT NULL REFERENCES projects(id),instance TEXT NOT NULL,chat_id TEXT NOT NULL DEFAULT '',status TEXT NOT NULL,started_at INTEGER NOT NULL,finished_at INTEGER NOT NULL DEFAULT 0,error TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS automation_runs_chat ON automation_runs(chat_id,project_id);
CREATE TABLE IF NOT EXISTS chat_artifacts(session_id TEXT NOT NULL REFERENCES sessions(id),type TEXT NOT NULL,url TEXT NOT NULL,created_at INTEGER NOT NULL,PRIMARY KEY(session_id,type,url));
CREATE TABLE IF NOT EXISTS automation_chats(session_id TEXT PRIMARY KEY REFERENCES sessions(id),project_id TEXT NOT NULL REFERENCES projects(id));
CREATE TABLE IF NOT EXISTS chat_collaborators(session_id TEXT NOT NULL REFERENCES sessions(id),user_id TEXT NOT NULL REFERENCES users(id),PRIMARY KEY(session_id,user_id));
CREATE TABLE IF NOT EXISTS turn_actors(session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,turn_id TEXT NOT NULL,user_id TEXT REFERENCES users(id),actor_kind TEXT NOT NULL DEFAULT 'user',native_session_id TEXT NOT NULL DEFAULT '',native_turn_id TEXT NOT NULL DEFAULT '',source_offset INTEGER NOT NULL DEFAULT -1,started_at INTEGER NOT NULL,PRIMARY KEY(session_id,turn_id));
CREATE TABLE IF NOT EXISTS turn_actions(session_id TEXT NOT NULL,turn_id TEXT NOT NULL,id TEXT NOT NULL,kind TEXT NOT NULL,user_id TEXT NOT NULL REFERENCES users(id),approval_id TEXT NOT NULL DEFAULT '',summary TEXT NOT NULL DEFAULT '',created_at INTEGER NOT NULL,PRIMARY KEY(session_id,id),UNIQUE(session_id,turn_id,kind,approval_id),FOREIGN KEY(session_id,turn_id) REFERENCES turn_actors(session_id,turn_id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS turn_input_actors(session_id TEXT NOT NULL,turn_id TEXT NOT NULL,input_id TEXT NOT NULL,native_input_id TEXT NOT NULL DEFAULT '',user_id TEXT NOT NULL REFERENCES users(id),digest TEXT NOT NULL,occurrence INTEGER NOT NULL,consumed INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(session_id,input_id),FOREIGN KEY(session_id,turn_id) REFERENCES turn_actors(session_id,turn_id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS kanban_steer_items(session_id TEXT NOT NULL,input_id TEXT NOT NULL,project_id TEXT NOT NULL,item_id TEXT NOT NULL,PRIMARY KEY(session_id,input_id,project_id,item_id),FOREIGN KEY(session_id,input_id) REFERENCES turn_input_actors(session_id,input_id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS auth_sessions(token_hash TEXT PRIMARY KEY,user_id TEXT NOT NULL REFERENCES users(id),csrf TEXT NOT NULL,expires_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS web_push_keys(id INTEGER PRIMARY KEY CHECK(id=1),public_key TEXT NOT NULL,private_key TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS android_push_subscriptions(route TEXT PRIMARY KEY,user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,token_hash TEXT NOT NULL REFERENCES auth_sessions(token_hash) ON DELETE CASCADE,fcm_token TEXT NOT NULL,secret TEXT NOT NULL,language TEXT NOT NULL,updated_at INTEGER NOT NULL,project_id TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS android_push_session ON android_push_subscriptions(token_hash);
CREATE TABLE IF NOT EXISTS web_push_subscriptions(endpoint TEXT PRIMARY KEY,user_id TEXT NOT NULL REFERENCES users(id),token_hash TEXT REFERENCES auth_sessions(token_hash) ON DELETE SET NULL,p256dh TEXT NOT NULL,auth TEXT NOT NULL,language TEXT NOT NULL,updated_at INTEGER NOT NULL,last_test_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS web_push_session ON web_push_subscriptions(token_hash);
CREATE TABLE IF NOT EXISTS voice_messages(id TEXT PRIMARY KEY,session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,turn_id TEXT NOT NULL DEFAULT '',input_id TEXT NOT NULL DEFAULT '',native_input_id TEXT NOT NULL DEFAULT '',user_id TEXT NOT NULL DEFAULT '',media_type TEXT NOT NULL,size_bytes INTEGER NOT NULL,duration_ms INTEGER NOT NULL,waveform TEXT NOT NULL,transcript TEXT NOT NULL,language TEXT NOT NULL DEFAULT '',digest TEXT NOT NULL,occurrence INTEGER NOT NULL DEFAULT 0,created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS voice_messages_session ON voice_messages(session_id,turn_id);
CREATE INDEX IF NOT EXISTS voice_messages_input ON voice_messages(session_id,input_id);
CREATE TABLE IF NOT EXISTS voice_submission_receipts(
 source_chat_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
 user_id TEXT NOT NULL,
 client_message_id TEXT NOT NULL,
 target_chat_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
 voice_id TEXT REFERENCES voice_messages(id) ON DELETE CASCADE,
 turn_id TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(source_chat_id,user_id,client_message_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS voice_submission_receipts_voice ON voice_submission_receipts(voice_id);
CREATE INDEX IF NOT EXISTS voice_submission_receipts_target ON voice_submission_receipts(target_chat_id);
`

func OpenStore(root string) (*Store, error) {
	return openStore(root, false)
}

func openStore(root string, initialized bool) (*Store, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(abs, 0700); err != nil {
		return nil, err
	}
	if err = os.Chmod(abs, 0700); err != nil {
		return nil, err
	}
	root, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	path, err := prepareDatabase(root)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	f.Close()
	if err = os.Chmod(path, 0600); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	fail := func(e error) (*Store, error) { db.Close(); return nil, e }
	pragmas := `PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL;`
	if initialized {
		// 测试私有临时库在用例结束时即销毁，使用内存日志并跳过磁盘同步以消除 WAL SHM fcntl 锁开销，
		// 同时仍允许部分用例在打开期间以 OpenStore 二次重开验证持久化。
		pragmas = `PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000; PRAGMA journal_mode=MEMORY; PRAGMA synchronous=OFF;`
	}
	if _, err = db.Exec(pragmas); err != nil {
		return fail(err)
	}
	if !initialized {
		if err = initializeStoreSchema(db); err != nil {
			return fail(err)
		}
	}
	store := &Store{
		root: root, db: db, runtimeTurns: make(map[string]chatmodel.Turn), updateEvents: make(chan struct{}, 1), localClaude: agent.NewClaudeSessionLister(),
		meetingAudioReads: make(chan struct{}, 8), meetingAudioWrites: make(chan struct{}, 1),
		acpMemory: make(map[string]*acpMemoryHistory),
	}
	store.localContext, store.localCancel = context.WithCancel(context.Background())
	settings, err := store.Settings()
	if err != nil {
		return fail(err)
	}
	if err := validateHistoryCacheMiB(settings.HistoryCacheMiB); err != nil {
		return fail(err)
	}
	store.historyCache.setMaxBytes(settings.HistoryCacheMiB * 1024 * 1024)
	store.codexHistory.setMaxBytes(settings.HistoryCacheMiB * 1024 * 1024)
	store.antigravityCache.setMaxBytes(settings.HistoryCacheMiB * 1024 * 1024)
	return store, nil
}

func execInTransaction(db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func initializeStoreSchema(db *sql.DB) error {
	// 将建表 DDL 合并到单事务执行，避免每条语句各自触发 WAL 锁与磁盘同步。
	if err := execInTransaction(db, func(tx *sql.Tx) error {
		_, err := tx.Exec(schema + acpSchema + antigravityWorkspaceSchema + federationSchema + agentWorkSchema + workDelegationSchema + agentWorkRemoteSchema + agentWorkRemoteReworkSchema + agentWorkRemoteCandidateSchema + agentWorkCandidateSchema + agentWorkEvidenceSchema + agentWorkCheckSchema + agentWorkHostCheckSchema + agentWorkIndependentReviewSchema + agentWorkAcceptanceSchema + agentWorkReworkSchema + agentWorkCommandSchema + agentWorkHumanSchema + agentWorkPendingSchema + agentWorkProgressSchema + workRecoverySchema + workMandateSchema + workMandateSourceSchema + agentAttentionSchema + kanban.Schema + meetingSchema + meetingDraftSchema + meetingDialogueSchema + meetingDialogueReviewSchema)
		if err != nil {
			return err
		}
		return installWorkMandateCleanup(tx)
	}); err != nil {
		return err
	}
	if err := migrateDelegationExecutionSchema(db); err != nil {
		return fmt.Errorf("migrate delegated execution journal: %w", err)
	}
	if err := migrateRemoteWorkShareSchema(db); err != nil {
		return fmt.Errorf("migrate remote work sharing: %w", err)
	}
	if err := migrateWorkReworkSchema(db); err != nil {
		return fmt.Errorf("migrate work rework execution identities: %w", err)
	}
	if err := migrateACPCommandsSchema(db); err != nil {
		return fmt.Errorf("migrate ACP command catalog: %w", err)
	}
	if err := migrateAgentConfigSchema(db); err != nil {
		return fmt.Errorf("migrate Agent configuration: %w", err)
	}
	if err := kanban.InitializeNumbers(db); err != nil {
		return err
	}
	if err := migrateUserAdministrators(db); err != nil {
		return fmt.Errorf("migrate user administrators: %w", err)
	}
	if err := execInTransaction(db, func(tx *sql.Tx) error {
		_, err := tx.Exec(kanbanChatLinkSchema)
		return err
	}); err != nil {
		return err
	}
	if err := migrateHistorySchema(db); err != nil {
		return err
	}
	if err := migrateTurnActorSchema(db); err != nil {
		return fmt.Errorf("migrate turn actors: %w", err)
	}
	if err := migrateWebPushSchema(db); err != nil {
		return fmt.Errorf("migrate web push: %w", err)
	}
	if err := migrateAndroidPushSchema(db); err != nil {
		return fmt.Errorf("migrate Android push: %w", err)
	}
	if err := migrateMeetingNotesChatSelection(db); err != nil {
		return fmt.Errorf("migrate meeting notes selection: %w", err)
	}
	if err := migrateMeetingDialogueSchema(db); err != nil {
		return fmt.Errorf("migrate meeting dialogue: %w", err)
	}
	if err := migrateMeetingDialogueReviewLeases(db); err != nil {
		return fmt.Errorf("migrate meeting dialogue review leases: %w", err)
	}
	return execInTransaction(db, func(tx *sql.Tx) error {
		// Retain every known Spool origin, even after a chat adopts another ID.
		if _, err := tx.Exec(`INSERT OR IGNORE INTO spool_native_sessions SELECT backend,native_session_id FROM sessions WHERE native_session_id<>'' AND NOT EXISTS(SELECT 1 FROM local_sessions WHERE session_id=sessions.id);
			INSERT OR IGNORE INTO spool_native_sessions SELECT s.backend,t.native_session_id FROM turn_actors t JOIN sessions s ON s.id=t.session_id WHERE t.native_session_id<>'' AND NOT EXISTS(SELECT 1 FROM local_sessions WHERE session_id=s.id);`); err != nil {
			return err
		}
		// Retired avatar styles adopt Clay without losing automatic or picked seeds.
		_, err := tx.Exec(`UPDATE user_avatars SET style=? WHERE style IN ('bottts-neutral','shapes','initials')`, DefaultAvatar().Style)
		return err
	})
}
func (s *Store) Close() error {
	s.localCancel()
	s.localScanMu.Lock()
	defer s.localScanMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.localMu.Lock()
	defer s.localMu.Unlock()
	// WAL/SHM files are expected while SQLite is open. Checkpoint on a clean
	// shutdown so a stopped desktop process does not leave avoidable sidecars
	// behind; SQLite will recreate them automatically on the next write.
	_, checkpointErr := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	closeErr := s.db.Close()
	s.historyCache.clear()
	s.codexHistory.close()
	s.antigravityCache.clear()
	s.acpMemory = nil
	s.runtimeMu.Lock()
	clear(s.runtimeTurns)
	s.runtimeMu.Unlock()
	return errors.Join(checkpointErr, closeErr)
}
func (s *Store) Root() string         { return s.root }
func (s *Store) DatabasePath() string { return databasePath(s.root) }
func insertSession(tx *sql.Tx, s chatmodel.Session) error {
	var owner, project any
	if s.UserID != "" {
		owner = s.UserID
	}
	if s.ProjectID != "" {
		project = s.ProjectID
	}
	_, err := tx.Exec(`INSERT INTO sessions(id,user_id,project_id,title,backend,native_session_id,native_session_path,model,reasoning_effort,permission_mode,status,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, s.ID, owner, project, s.Title, s.Backend, s.NativeSessionID, s.NativeSessionPath, s.Model, s.ReasoningEffort, s.PermissionMode, s.Status, s.CreatedAt, s.UpdatedAt)
	if err == nil {
		err = registerSpoolNative(tx, s.ID)
	}
	if err == nil && s.ProjectPlugin != "" {
		_, err = tx.Exec(`INSERT INTO project_plugin_chats(session_id,plugin_id) VALUES(?,?)`, s.ID, s.ProjectPlugin)
	}
	if err == nil {
		err = saveChatMCPSelection(tx, s.ID, s.LibraryMCPSelection)
	}
	return err
}

func registerSpoolNative(tx *sql.Tx, id string) error {
	_, err := tx.Exec(`INSERT OR IGNORE INTO spool_native_sessions SELECT backend,native_session_id FROM sessions WHERE id=? AND native_session_id<>'' AND NOT EXISTS(SELECT 1 FROM local_sessions WHERE session_id=sessions.id)`, id)
	return err
}

const sessionColumns = `id,COALESCE(user_id,''),COALESCE(project_id,''),title,backend,native_session_id,native_session_path,model,reasoning_effort,permission_mode,status,created_at,updated_at,EXISTS(SELECT 1 FROM local_sessions WHERE session_id=sessions.id),COALESCE((SELECT plugin_id FROM project_plugin_chats WHERE session_id=sessions.id),''),COALESCE((SELECT json_group_array(item_id) FROM kanban_item_chats WHERE session_id=sessions.id),'[]'),EXISTS(SELECT 1 FROM local_delegation_chats WHERE chat_id=sessions.id),(SELECT ids_json FROM chat_mcp_overrides WHERE session_id=sessions.id)`

func scanSession(row interface{ Scan(...any) error }) (chatmodel.Session, error) {
	var s chatmodel.Session
	var itemIDs string
	var mcpIDs sql.NullString
	err := row.Scan(&s.ID, &s.UserID, &s.ProjectID, &s.Title, &s.Backend, &s.NativeSessionID, &s.NativeSessionPath, &s.Model, &s.ReasoningEffort, &s.PermissionMode, &s.Status, &s.CreatedAt, &s.UpdatedAt, &s.LocalSession, &s.ProjectPlugin, &itemIDs, &s.Delegated, &mcpIDs)
	if err == nil && mcpIDs.Valid {
		s.LibraryMCPSelection = &chatmodel.LibraryMCPSelection{IDs: []string{}}
		err = json.Unmarshal([]byte(mcpIDs.String), &s.LibraryMCPSelection.IDs)
	}
	_ = json.Unmarshal([]byte(itemIDs), &s.KanbanThreadIDs)
	s.OriginKind = "user"
	if s.LocalSession {
		s.OriginKind = "local"
	}
	if s.ProjectPlugin != "" {
		s.OriginKind = "project_plugin"
	}
	if s.Delegated {
		s.OriginKind = localAgentOrigin
	}
	s.Turns = []chatmodel.Turn{}
	s.Transcript.Parts = []chatmodel.Part{}
	return s, err
}
func (s *Store) Get(id string) (chatmodel.Session, bool) {
	return s.getContext(context.Background(), id)
}

func (s *Store) getContext(ctx context.Context, id string) (chatmodel.Session, bool) {
	v, ok := s.getSession(id)
	if !ok {
		return v, false
	}
	stored := v
	v = s.hydrateSession(ctx, v)
	if stored.LocalSession {
		// Discovery stores the same form, so the two never rewrite each other.
		if v.Title = localSessionTitle(v.Title); v.Title == "" {
			v.Title = stored.Title
		}
	}
	if stored.AutomationChat {
		// Issue chats deliberately retain their issue-number/title label.
		v.Title = stored.Title
	} else if v.Title != stored.Title {
		// A native title is metadata, not new conversation activity. Preserve
		// ordering and never overwrite a concurrently switched native session.
		result, err := s.db.Exec(`UPDATE sessions SET title=? WHERE id=? AND title=? AND backend=? AND native_session_id=? AND native_session_path=?`, v.Title, id, stored.Title, stored.Backend, stored.NativeSessionID, v.NativeSessionPath)
		if err != nil {
			v.Title = stored.Title
		} else if n, _ := result.RowsAffected(); n == 0 {
			if latest, found := s.getSession(id); found {
				v.Title = latest.Title
			}
		} else {
			s.changes.publish(changeNavigation)
		}
	}
	if v.Backend.IsACP() {
		return v, true
	}
	v = s.withRuntimeTurnContext(ctx, v)
	if err := s.attributeTurnsContext(ctx, &v); err != nil {
		v.History = &chatmodel.HistoryState{Error: "Turn attribution is unavailable"}
	}
	return v, true
}

func (s *Store) getSession(id string) (chatmodel.Session, bool) {
	// Read metadata and its SSE revision from one SQLite snapshot.
	tx, err := s.db.Begin()
	if err != nil {
		return chatmodel.Session{}, false
	}
	defer tx.Rollback()
	v, err := scanSession(tx.QueryRow(`SELECT `+sessionColumns+` FROM sessions WHERE id=?`, id))
	if err != nil {
		return chatmodel.Session{}, false
	}
	v.Artifacts, err = readChatArtifacts(tx, id)
	if err != nil {
		return chatmodel.Session{}, false
	}
	v.AutomationChat, v.CollaboratorIDs, err = readChatCollaborators(tx, id)
	if err != nil {
		return chatmodel.Session{}, false
	}
	chats := []chatmodel.Session{v}
	if err = populateParticipants(tx, chats); err != nil {
		return chatmodel.Session{}, false
	}
	v.Participants = chats[0].Participants
	if err = populateAntigravityHistory(tx, &v); err != nil {
		return chatmodel.Session{}, false
	}
	return v, true
}
func (s *Store) Sessions() []chatmodel.Session {
	rows, err := s.db.Query(`SELECT ` + sessionColumns + ` FROM sessions ORDER BY updated_at DESC`)
	if err != nil {
		return nil
	}
	var out []chatmodel.Session
	for rows.Next() {
		v, e := scanSession(rows)
		if e == nil {
			out = append(out, v)
		}
	}
	rows.Close()
	for i := range out {
		out[i], _ = s.Get(out[i].ID)
	}
	return out
}

func (s *Store) createSession(user, project string, backend chatmodel.Backend) (chatmodel.Session, error) {
	return s.createSessionWithPlugin(user, project, backend, "")
}

func (s *Store) createSessionWithPlugin(user, project string, backend chatmodel.Backend, plugin string, itemIDs ...string) (chatmodel.Session, error) {
	return s.createSessionWithLibrary(user, project, backend, plugin, nil, itemIDs...)
}

func (s *Store) createSessionWithLibrary(user, project string, backend chatmodel.Backend, plugin string, selection *chatmodel.LibraryMCPSelection, itemIDs ...string) (chatmodel.Session, error) {
	if !backend.Valid() {
		return chatmodel.Session{}, fmt.Errorf("unsupported agent backend")
	}
	if backend == chatmodel.BackendDSH && (!s.agentEnabled(backend) || plugin != "" && plugin != "wiki") {
		return chatmodel.Session{}, fmt.Errorf("DeepSeek Harness is unavailable for this workflow")
	}
	if backend.IsACP() {
		if !s.acpEnabled(backend) || plugin != "" {
			return chatmodel.Session{}, fmt.Errorf("ACP profile is unavailable")
		}
	}
	v := chatmodel.Session{ID: chatmodel.NewID(), UserID: user, ProjectID: project, Title: "New chat", Backend: backend, CreatedAt: time.Now().UnixMilli(), UpdatedAt: time.Now().UnixMilli(), Status: chatmodel.StatusReady, Transcript: chatmodel.Transcript{Parts: []chatmodel.Part{}}, Turns: []chatmodel.Turn{}}
	v.ProjectPlugin = plugin
	v.OriginKind = "user"
	if plugin != "" {
		v.OriginKind = "project_plugin"
	}
	tx, err := s.db.Begin()
	if err != nil {
		return v, err
	}
	defer tx.Rollback()
	if selection != nil {
		ids, err := validateNewChatMCPs(tx, selection.IDs)
		if err != nil {
			return v, err
		}
		v.LibraryMCPSelection = &chatmodel.LibraryMCPSelection{IDs: ids}
	}
	if err = insertSession(tx, v); err != nil {
		return v, err
	}
	if len(itemIDs) > 0 {
		if err := linkKanbanThreads(context.Background(), tx, v.ProjectID, v.ID, itemIDs); err != nil {
			return v, err
		}
		v.KanbanThreadIDs = itemIDs
	}
	return v, s.notify(tx.Commit(), changeNavigation)
}
func (s *Store) BeginTurn(id, prompt string, options ...chatmodel.CodexOptions) (chatmodel.Turn, error) {
	return s.beginTurn(id, prompt, "", options...)
}

func (s *Store) beginTurn(id, prompt string, backend chatmodel.Backend, options ...chatmodel.CodexOptions) (chatmodel.Turn, error) {
	return s.beginTurnWithInput(id, prompt, backend, "", nil, options...)
}

func (s *Store) beginTurnWithInput(id, prompt string, backend chatmodel.Backend, permission string, files []uploadedAttachment, options ...chatmodel.CodexOptions) (chatmodel.Turn, error) {
	return s.beginTurnBy(id, prompt, backend, permission, files, "", options...)
}

func (s *Store) beginTurnBy(id, prompt string, backend chatmodel.Backend, permission string, files []uploadedAttachment, user string, options ...chatmodel.CodexOptions) (chatmodel.Turn, error) {
	return s.beginSubmittedTurn(context.Background(), id, backend, messageInput{Message: prompt, PermissionMode: permission, files: files, userID: user}, options...)
}

func (s *Store) beginSubmittedTurn(ctx context.Context, id string, backend chatmodel.Backend, message messageInput, options ...chatmodel.CodexOptions) (chatmodel.Turn, error) {
	prompt, permission, files, user := message.Message, message.PermissionMode, message.files, message.userID
	var voice *chatmodel.VoiceMessage
	if message.voice != nil {
		voice = message.voice.Saved
	}
	// Reading native history can wait for the provider. Do it before taking the
	// store lock, which every other write and every new turn waits for.
	var v chatmodel.Session
	var offset int64
	var sourcePath, anchor string
	for attempt := 0; ; attempt++ {
		var history chatmodel.Session
		var ok bool
		if message.freshNativeSession {
			// 恢复摘要只来自调用者获准的持久事实，不读取旧原生正文。
			history, ok = s.getSession(id)
		} else {
			history, ok = s.getContext(ctx, id)
		}
		if !ok {
			return chatmodel.Turn{}, os.ErrNotExist
		}
		if history.Backend == chatmodel.BackendAntigravity && history.LocalSession {
			if err := s.checkAntigravityBinding(ctx, id); err != nil {
				return chatmodel.Turn{}, err
			}
		}
		// 冷会话的解压和边界定位可能耗时，在持有写锁之前完成。
		if message.freshNativeSession {
			offset = 0
		} else if history.Backend != chatmodel.BackendDSH {
			offset, sourcePath, anchor = s.captureTranscriptBoundary(ctx, history)
		} else {
			offset = -1
		}
		if err := ctx.Err(); err != nil {
			return chatmodel.Turn{}, err
		}
		s.mu.Lock()
		v, ok = s.getSession(id)
		if !ok {
			s.mu.Unlock()
			return chatmodel.Turn{}, os.ErrNotExist
		}
		if s.nativeSessionArchived(v.Backend, v.NativeSessionID) || v.Status == chatmodel.StatusRunning {
			s.mu.Unlock()
			if v.Status == chatmodel.StatusRunning {
				return chatmodel.Turn{}, fmt.Errorf("this chat already has a running turn")
			}
			return chatmodel.Turn{}, fmt.Errorf("This chat is archived")
		}
		if v.UpdatedAt == history.UpdatedAt && v.Backend == history.Backend && v.NativeSessionID == history.NativeSessionID && (v.NativeSessionPath == "" || history.NativeSessionPath == "" || v.NativeSessionPath == history.NativeSessionPath) {
			v.Turns, v.Transcript, v.History, v.NativeSessionPath = history.Turns, history.Transcript, history.History, history.NativeSessionPath
			break
		}
		s.mu.Unlock()
		if attempt >= 2 {
			return chatmodel.Turn{}, errTurnChanged
		}
	}
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return chatmodel.Turn{}, err
	}
	if message.freshNativeSession {
		v.NativeSessionID, v.NativeSessionPath = "", ""
	}
	if backend == "" {
		backend = v.Backend
	}
	if !backend.Valid() {
		return chatmodel.Turn{}, fmt.Errorf("unsupported agent backend")
	}
	if backend != v.Backend && (backend.HasAgentConfig() || v.Backend.HasAgentConfig() || v.NativeSessionID != "" || v.Status != chatmodel.StatusReady) {
		return chatmodel.Turn{}, errSessionConversion
	}
	if err := validateMessage(prompt, len(files)); err != nil {
		return chatmodel.Turn{}, err
	}
	choice := chatmodel.CodexOptions{Model: v.Model, ReasoningEffort: v.ReasoningEffort}
	if backend != v.Backend {
		choice = chatmodel.CodexOptions{}
	}
	if len(options) > 0 {
		choice = options[0]
	}
	validateOptions := chatmodel.ValidateCodexOptions
	if backend.HasAgentConfig() {
		validateOptions = chatmodel.ValidateAgentConfigOptions
	}
	if err := validateOptions(choice); err != nil {
		return chatmodel.Turn{}, err
	}
	if backend == chatmodel.BackendClaude {
		if err := chatmodel.ValidateClaudeEffort(choice.ReasoningEffort); err != nil {
			return chatmodel.Turn{}, err
		}
	}
	if permission == "" && backend == v.Backend {
		permission = v.PermissionMode
	}
	if permission == "" {
		permission = chatmodel.DefaultPermissionMode(backend)
	}
	if err := chatmodel.ValidatePermissionMode(backend, permission); err != nil {
		return chatmodel.Turn{}, err
	}
	t := chatmodel.Turn{ID: chatmodel.NewID(), Backend: backend, PartStart: len(v.Transcript.Parts), StartedAt: nextSessionTime(v.UpdatedAt), Status: chatmodel.StatusRunning, RequestedModel: choice.Model, ReasoningEffort: choice.ReasoningEffort}
	t.UserID = user
	if t.UserID == "" {
		t.UserID = v.UserID
	}
	t.ConfigOptions = choice.ConfigOptions
	t.Prompt = prompt
	// Where this request's records begin in the rollout, saved with its actor.
	// It is unknown (-1) for a session resumed before its rollout was located;
	// a new session's rollout holds nothing earlier.
	t.SourceOffset = -1
	if offset >= 0 {
		t.SourcePath, t.SourceOffset, t.SourceAnchor = sourcePath, offset, anchor
	} else if v.NativeSessionID == "" {
		t.SourceOffset = 0
	}
	if backend.HasAgentConfig() {
		t.SourceOffset = -1
		t.SourcePath = ""
		t.SourceAnchor = ""
	}
	t.PermissionMode = permission
	for _, file := range files {
		t.Attachments = append(t.Attachments, file.Attachment)
	}
	input := chatmodel.Transcript{}
	if strings.TrimSpace(prompt) != "" {
		part := chatmodel.Part{Role: "user", Kind: "text", Text: prompt}
		if backend.IsACP() {
			part.ClientMessageID = message.ClientMessageID
		}
		if voice != nil {
			cloned := voice.Clone()
			if cloned.URL == "" {
				cloned.URL = voiceURL(id, cloned.ID)
			}
			part.Voice = cloned
		}
		appendSessionPart(&input, &t, part)
	}
	for _, file := range files {
		part := chatmodel.Part{Role: "user", Kind: "context", Name: file.Name, Text: file.Name}
		if file.MediaType != "" && strings.HasPrefix(file.MediaType, "image/") {
			part.Kind, part.Text = "image", "[image]"
		}
		appendSessionPart(&input, &t, part)
	}
	t.InputEnd = t.PartStart + len(t.Parts)
	t.PartEnd = t.InputEnd
	if len(v.Turns) == 0 && (v.Title == "" || v.Title == "New chat") {
		v.Title = titleFor(prompt)
		if strings.TrimSpace(prompt) == "" && len(files) > 0 {
			v.Title = titleFor(files[0].Name)
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return chatmodel.Turn{}, err
	}
	defer tx.Rollback()
	// 原生来源切换与新回合、恢复范围绑定同事务提交；回调失败保留原来源。
	// 必须在 UPDATE 之前匹配恢复桥的原来源，不能先覆盖配置再让回调误认匹配。
	sourceCondition := ""
	args := []any{v.Title, chatmodel.StatusRunning, t.StartedAt, choice.Model, choice.ReasoningEffort, permission, backend,
		message.freshNativeSession, message.freshNativeSession, id, chatmodel.StatusRunning}
	if message.freshNativeSession {
		if message.freshNativeSource == nil {
			return chatmodel.Turn{}, errTurnChanged
		}
		source := message.freshNativeSource
		sourceCondition = ` AND project_id=? AND backend=? AND model=? AND reasoning_effort=? AND permission_mode=? AND native_session_id=? AND native_session_path=?`
		args = append(args, source.ProjectID, source.Backend, source.Model, source.ReasoningEffort, source.PermissionMode, source.NativeSessionID, source.NativeSessionPath)
	}
	res, err := tx.Exec(`UPDATE sessions SET title=?,status=?,updated_at=?,model=?,reasoning_effort=?,permission_mode=?,backend=?,
		native_session_id=CASE WHEN ? THEN '' ELSE native_session_id END,
		native_session_path=CASE WHEN ? THEN '' ELSE native_session_path END WHERE id=? AND status<>?`+sourceCondition, args...)
	if err != nil {
		return chatmodel.Turn{}, err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return chatmodel.Turn{}, fmt.Errorf("this chat already has a running turn")
	}
	if backend.IsACP() {
		if err = saveACPTurnMetadata(tx, id, t); err != nil {
			return chatmodel.Turn{}, err
		}
	}
	actorUser, actorKind := t.UserID, "user"
	if message.workMandate != nil {
		v := *message.workMandate
		if message.agentIdentity != nil || message.agentTaskMessages != nil || !message.freshNativeSession || message.checkTurnCommit == nil || v.UserID != t.UserID || v.OriginChat != id || !validWorkMandateAuthority(v) {
			return chatmodel.Turn{}, os.ErrPermission
		}
		actorKind = "work_recovery"
		t.ActorKind, t.MandateID, t.MandateVersion, t.MandateAttemptID = actorKind, v.MandateID, v.Version, v.AttemptID
	} else if t.UserID == chatmodel.SpoolBotID {
		actorUser, actorKind = "", "bot"
	} else if message.agentIdentity != nil && message.agentTaskMessages == nil {
		if err = s.invalidateWorkMandateUserInputTx(ctx, tx, id, *message.agentIdentity); err != nil {
			return chatmodel.Turn{}, err
		}
	}
	if _, err = tx.Exec(`INSERT INTO turn_actors(session_id,turn_id,user_id,actor_kind,native_session_id,source_offset,source_path,source_anchor,started_at) VALUES(?,?,NULLIF(?,''),?,?,?,?,?,?)`, id, t.ID, actorUser, actorKind, v.NativeSessionID, t.SourceOffset, t.SourcePath, t.SourceAnchor, t.StartedAt); err != nil {
		return chatmodel.Turn{}, err
	}
	if voice != nil && (!backend.HasAgentConfig() || backend == chatmodel.BackendDSH) {
		record := storedVoiceRecord{voice: *voice, turnID: t.ID, transcript: prompt, digest: inputDigest(t.Parts), occurrence: 1}
		if err = saveVoiceRecord(tx, id, actorUser, record); err != nil {
			return chatmodel.Turn{}, err
		}
	}
	if err = saveVoiceReceipt(tx, message, id, t.ID); err != nil {
		return chatmodel.Turn{}, err
	}
	if message.kanbanReferences && v.ProjectPlugin == "" && !v.AutomationChat {
		if err := linkKanbanReferences(ctx, tx, v.ProjectID, id, message.KanbanThreadIDs); err != nil {
			return chatmodel.Turn{}, err
		}
	}
	if message.checkTurnCommit != nil {
		if err = message.checkTurnCommit(tx, t); err != nil {
			return chatmodel.Turn{}, err
		}
	}
	commit := tx.Commit
	if message.commitTurn != nil {
		commit = func() error { return message.commitTurn(tx.Commit) }
	}
	if err = commit(); err != nil {
		return chatmodel.Turn{}, err
	}
	s.setRuntimeTurn(id, t)
	s.changes.publish(changeNavigation)
	return t, nil
}
func (s *Store) SetNativeSession(id, native string) error {
	return s.setNativeSession(id, native, "", false)
}

func (s *Store) setNativeSession(id, native, path string, withPath bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	chat, ok := s.getSession(id)
	if !ok || !validNativeID(chat.Backend, native) || chat.Backend == chatmodel.BackendDSH && path != "" {
		return fmt.Errorf("invalid provider session ID")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if withPath {
		_, err = tx.Exec(`UPDATE sessions SET native_session_id=?,native_session_path=? WHERE id=?`, native, path, id)
	} else {
		_, err = tx.Exec(`UPDATE sessions SET native_session_path=CASE WHEN native_session_id=? THEN native_session_path ELSE '' END,native_session_id=? WHERE id=?`, native, native, id)
	}
	if err == nil {
		err = s.recordDSHBinding(tx, chat)
	}
	if err == nil {
		err = registerSpoolNative(tx, id)
	}
	if err != nil {
		return err
	}
	return s.notify(tx.Commit(), changeNavigation)
}

func (s *Store) setTurnNativeSession(id, turnID, native, directory string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	chat, ok := s.getSession(id)
	t, active := s.runtimeTurn(id)
	if !ok || !active || chat.Status != chatmodel.StatusRunning || t.ID != turnID {
		return errTurnChanged
	}
	if !validNativeID(chat.Backend, native) {
		return fmt.Errorf("invalid provider session ID")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE sessions SET native_session_path=CASE WHEN native_session_id=? THEN native_session_path ELSE '' END,native_session_id=? WHERE id=?`, native, native, id); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE turn_actors SET native_session_id=? WHERE session_id=? AND turn_id=?`, native, id, turnID); err != nil {
		return err
	}
	// The provider event only records a hint; no filesystem traversal or
	// indexing waits on the provider's event loop.
	if chat.Backend == chatmodel.BackendClaude && filepath.IsAbs(directory) && !strings.ContainsAny(directory, "\x00\r\n") {
		if _, err := tx.Exec(`INSERT INTO session_transcript_hints(session_id,backend,native_session_id,directory) VALUES(?,?,?,?) ON CONFLICT(session_id) DO UPDATE SET backend=excluded.backend,native_session_id=excluded.native_session_id,directory=excluded.directory`, id, chat.Backend, native, directory); err != nil {
			return err
		}
	}
	if err = s.recordDSHBinding(tx, chat); err != nil {
		return err
	}
	if err = registerSpoolNative(tx, id); err != nil {
		return err
	}
	return s.notify(tx.Commit(), changeNavigation)
}

func (s *Store) SetNativeSessionPath(id, native, path string) error {
	return s.setNativeSession(id, native, path, true)
}
func (s *Store) FinishTurn(id, turnID string, result agent.AgentResult, runErr error, status chatmodel.SessionStatus) error {
	return s.finishTurn(id, turnID, result, runErr, status, "")
}

func (s *Store) finishTurn(id, turnID string, result agent.AgentResult, runErr error, status chatmodel.SessionStatus, stoppedBy string) (finishErr error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.getSession(id)
	if !ok {
		return os.ErrNotExist
	}
	t, ok := s.runtimeTurn(id)
	if !ok || t.ID != turnID {
		return errTurnChanged
	}
	if t.Status != chatmodel.StatusRunning {
		return nil
	}
	defer func() {
		if finishErr == nil {
			// 连接器可将传入终态降为中断；保存实际完成回合的状态，不借调用者的预期证明成功。
			finished, ok := s.runtimeTurn(id)
			if !ok || finished.ID != turnID {
				return
			}
			status = finished.Status
			_, finishErr = s.db.Exec(`INSERT OR IGNORE INTO agent_work_parent_terminals(origin_chat,turn_id,status)
				SELECT DISTINCT origin_chat,turn_id,? FROM agent_work_parent_executions WHERE origin_chat=? AND turn_id=?`, status, id, turnID)
		}
	}()
	if v.Backend == chatmodel.BackendDSH {
		return s.finishDSHTurnLocked(v, t, result, runErr, status, stoppedBy)
	}
	if v.Backend.IsACP() {
		return s.finishACPTurnLocked(v, turnID, result, runErr, status, stoppedBy)
	}
	t.Parts, t.Prompt, t.Reply, t.Activities = nil, "", "", nil
	t.PartStart, t.InputEnd, t.PartEnd = 0, 0, 0
	t.PendingApproval = nil
	t.Compacting = false
	if result.TurnID != "" {
		t.NativeTurnID = result.TurnID
	}
	t.Model = chatmodel.Clip(result.Model, 240)
	if result.ReasoningEffort != "" {
		t.ReasoningEffort = result.ReasoningEffort
	}
	if result.PermissionMode != "" && result.PermissionMode != v.PermissionMode {
		if err := chatmodel.ValidatePermissionMode(v.Backend, result.PermissionMode); err != nil {
			return err
		}
		// 原生权限切换只更新当前会话，不覆盖用户选择的项目默认权限。
		v.PermissionMode, t.PermissionMode = result.PermissionMode, result.PermissionMode
	}
	t.Status, t.FinishedAt = status, nextSessionTime(v.UpdatedAt)
	if runErr != nil {
		t.Error = chatmodel.Clip(runErr.Error(), 8192)
	}
	lookup := v
	if chatmodel.ValidID(result.SessionID) {
		lookup.NativeSessionID = result.SessionID
	}
	// Resolve and index outside the SQLite transaction. Commit the locator
	// and its associated turn binding together, retrying if a reader won the
	// race to update the locator (or its hint) while we were indexing.
	var tx *sql.Tx
	var err error
	announced := t.NativeTurnID
	for attempt := 0; ; attempt++ {
		loc, locatorErr := s.transcriptLocator(v)
		if locatorErr != nil {
			return locatorErr
		}
		candidate := loc
		if lookup.NativeSessionID != v.NativeSessionID {
			candidate = transcriptLocator{}
		}
		t.NativeTurnID = announced
		path, offset := candidate.path, int64(-1)
		if attempt < 3 {
			if found, err := s.resolveTranscript(lookup, candidate, true); err == nil {
				path = found
				offset = transcriptTurnOffset(context.Background(), t, lookup.Backend, path, lookup.NativeSessionID)
				t.NativeTurnID = s.finishedNativeTurn(lookup, t, path, offset, result.Steered)
			}
		}
		tx, err = s.db.Begin()
		if err != nil {
			return err
		}
		statement := `UPDATE sessions SET native_session_id=?,native_session_path=?,status=?,updated_at=?,permission_mode=? WHERE id=? AND backend=? AND native_session_id=? AND native_session_path=? AND ` + transcriptHintSQL + `=?`
		args := []any{lookup.NativeSessionID, path, status, t.FinishedAt, v.PermissionMode, id, v.Backend, v.NativeSessionID, loc.path, loc.hint}
		if attempt >= 3 {
			// Under sustained contention, keep the current locator and do not
			// bind to an inferred identity from an out-of-date observation.
			statement = `UPDATE sessions SET native_session_path=CASE WHEN native_session_id=? THEN native_session_path ELSE '' END,native_session_id=?,status=?,updated_at=?,permission_mode=? WHERE id=? AND backend=? AND native_session_id=?`
			args = []any{lookup.NativeSessionID, lookup.NativeSessionID, status, t.FinishedAt, v.PermissionMode, id, v.Backend, v.NativeSessionID}
		}
		res, err := tx.Exec(statement, args...)
		if err != nil {
			tx.Rollback()
			return err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			// Preserve the original creation marker (offset 0 without a
			// path), but never save an offset against a different transcript.
			if t.SourcePath != "" {
				t.SourceOffset = offset
			}
			break
		}
		tx.Rollback()
		if attempt >= 3 {
			return errTurnChanged
		}
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE turn_actors SET native_session_id=?,native_turn_id=?,source_offset=? WHERE session_id=? AND turn_id=?`, lookup.NativeSessionID, t.NativeTurnID, t.SourceOffset, id, turnID); err != nil {
		return err
	}
	if err = registerSpoolNative(tx, id); err != nil {
		return err
	}
	if stoppedBy != "" {
		action, err := insertTurnAction(tx, id, turnID, stoppedBy, "stop", "", "")
		if err != nil {
			return err
		}
		t.Actions = append(t.Actions, action)
	}
	if err = finishWorkRecoveryTurnTx(tx, id, turnID, t.Status); err != nil {
		return err
	}
	if err = s.recordWorkMandateTurnEndTx(context.Background(), tx, id, turnID, string(t.Status), workMandateTerminalCause(t.Status, runErr, stoppedBy)); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.setRuntimeTurn(id, t)
	s.changes.publish(changeNavigation)
	return nil
}

func (s *Store) captureTranscriptBoundary(ctx context.Context, chat chatmodel.Session) (int64, string, string) {
	if chat.NativeSessionPath == "" {
		return -1, "", ""
	}
	file, err := s.openNativeTranscript(ctx, chat, true)
	if err != nil {
		return -1, "", ""
	}
	defer file.Close()
	offset, anchor, err := file.Boundary(ctx)
	if err != nil {
		return -1, "", ""
	}
	if info, err := os.Stat(file.Path()); err != nil || !sameHistoryFile(file.Info(), info) {
		return -1, "", ""
	}
	return offset, file.Path(), anchor
}

func matchesTranscriptOffset(ctx context.Context, backend chatmodel.Backend, file *agent.SessionTranscript, path string, offset int64, anchor, nativeID string) bool {
	if path == "" {
		return true // A new rollout starts at byte zero.
	}
	if agent.LogicalSessionTranscriptPath(backend, path) != agent.LogicalSessionTranscriptPath(backend, file.Path()) {
		return false
	}
	if anchor == "" {
		// Older Spool versions saved decoded offsets only in plain rollouts.
		if !agent.CompressedSessionTranscript(backend, file.Path()) {
			return file.Path() == path && offset <= file.Info().Size()
		}
		// For an old plain offset to survive compression, require the cold
		// file's own identity and a reachable decoded boundary.
		if _, err := file.Inspect(ctx, nativeID); err != nil {
			return false
		}
		_, err := file.BoundaryAnchor(ctx, offset)
		return err == nil
	}
	got, err := file.BoundaryAnchor(ctx, offset)
	return err == nil && got == anchor
}

func transcriptTurnOffset(ctx context.Context, t chatmodel.Turn, backend chatmodel.Backend, path, nativeID string) int64 {
	if t.SourcePath == "" || t.SourceOffset < 0 {
		return t.SourceOffset
	}
	file, err := agent.OpenSessionTranscript(backend, path)
	if err != nil {
		return -1
	}
	defer file.Close()
	if matchesTranscriptOffset(ctx, backend, file, t.SourcePath, t.SourceOffset, t.SourceAnchor, nativeID) {
		return t.SourceOffset
	}
	return -1
}

func (s *Store) finishedNativeTurn(chat chatmodel.Session, t chatmodel.Turn, path string, offset int64, steered int) string {
	if chat.Backend == chatmodel.BackendCodex && offset >= 0 {
		// Codex announces its identity; checking it or finding the first new
		// turn normally only needs a seek, not a full history index.
		if identity, _ := agent.CodexTurnIdentity(path, offset, t.NativeTurnID); identity != "" {
			return identity
		}
		if index, err := agent.IndexSessionTurns(chat.Backend, path, offset); err == nil && len(index) > 0 {
			if last := index[len(index)-1]; last.HasUserInput() {
				return nativeIdentity(chat.NativeSessionID, last)
			}
		}
		return t.NativeTurnID
	}
	if t.NativeTurnID != "" {
		return t.NativeTurnID
	}
	var index []agent.NativeTurn
	source, err := agent.OpenSessionTranscript(chat.Backend, path)
	if err != nil {
		return ""
	}
	defer source.Close()
	err = s.historyCache.read(context.Background(), chat.Backend, source, false, func(file *nativeHistory) error {
		index = file.index
		return nil
	})
	if err != nil {
		return ""
	}
	if offset < 0 {
		// Offsets are meaningful only in the file they came from. A moved or
		// rewritten transcript must independently show a new user turn.
		for _, began := range index {
			if began.HasUserInput() && began.StartedAt >= t.StartedAt {
				return nativeIdentity(chat.NativeSessionID, began)
			}
		}
		return ""
	}
	// A steered message can open its own native turn after the main request.
	for i := max(0, len(index)-1-steered); i < len(index); i++ {
		began := index[i]
		if began.HasUserInput() && began.Start >= offset && (i == len(index)-1 || began.StartedAt >= t.StartedAt) {
			return nativeIdentity(chat.NativeSessionID, began)
		}
	}
	return ""
}

// Lifecycle/transcript state is process-local; only actor metadata is durable.
func (s *Store) SaveRunningTurn(id string, turn chatmodel.Turn) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.runtimeTurn(id)
	if !ok || current.ID != turn.ID || current.Status != chatmodel.StatusRunning {
		return errTurnChanged
	}
	if turn.NativeTurnID != current.NativeTurnID {
		if _, err := s.db.Exec(`UPDATE turn_actors SET native_turn_id=? WHERE session_id=? AND turn_id=?`, turn.NativeTurnID, id, turn.ID); err != nil {
			return err
		}
	}
	s.setRuntimeTurn(id, turn)
	return nil
}

func (s *Store) runtimeTurn(id string) (chatmodel.Turn, bool) {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	t, ok := s.runtimeTurns[id]
	return t, ok
}

func (s *Store) setRuntimeTurn(id string, turn chatmodel.Turn) {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	turn.Parts = append([]chatmodel.Part(nil), turn.Parts...)
	s.runtimeTurns[id] = turn
}

// updated_at also serves as the SSE cache revision, so every transition must
// advance even when multiple writes land in one millisecond or the clock moves.
func nextSessionTime(previous int64) int64 {
	return max(time.Now().UnixMilli(), previous+1)
}

func appendSessionPart(transcript *chatmodel.Transcript, turn *chatmodel.Turn, part chatmodel.Part) {
	before := len(transcript.Parts)
	chatmodel.AppendPart(transcript, part)
	if len(transcript.Parts) > before {
		turn.Parts = append(turn.Parts, transcript.Parts[len(transcript.Parts)-1])
		turn.PartEnd = turn.PartStart + len(turn.Parts)
	}
}

func appendTurnPart(turn *chatmodel.Turn, part chatmodel.Part) {
	// Command output may arrive as multiple deltas. Merge the chunks of one
	// result so the live transcript keeps the same shape as native history.
	// Calls that run at once interleave their output; a chunk naming its call
	// joins that call's result wherever it is.
	if part.Kind == "tool_result" && part.ID != "" && len(part.Images) == 0 {
		for i := len(turn.Parts) - 1; i >= 0; i-- {
			if existing := &turn.Parts[i]; existing.Kind == "tool_result" && existing.ID == part.ID && existing.Role == part.Role && len(existing.Images) == 0 {
				if part.Replace {
					part.Replace = false
					*existing = part
				} else {
					existing.Text += part.Text
					existing.Cut += part.Cut
					if part.Native != nil {
						existing.Native = part.Native
					}
				}
				existing.Tool = summarizeTool(*existing)
				return
			}
		}
	}
	transcript := chatmodel.Transcript{Parts: turn.Parts}
	if part.Kind == "tool_result" && len(part.Images) == 0 && (part.Text != "" || part.Native == nil) {
		chatmodel.AppendStreamText(&transcript, part)
	} else {
		chatmodel.AppendPart(&transcript, part)
	}
	turn.Parts = transcript.Parts
	if last := len(turn.Parts) - 1; last >= 0 && toolPart(turn.Parts[last]) {
		turn.Parts[last].Tool = summarizeTool(turn.Parts[last])
	}
	turn.PartEnd = turn.PartStart + len(turn.Parts)
}

// updateTurnTool updates one tool projection by role, kind and call ID. Calls
// and their paired results share an ID but remain distinct parts. Complete
// replacements are idempotent; ordinary result chunks still append as deltas.
func updateTurnTool(turn *chatmodel.Turn, update chatmodel.Part) bool {
	if (update.Kind != "tool_use" && update.Kind != "tool_result") || update.ID == "" || update.Kind == "tool_result" && !update.Replace {
		return false
	}
	if update.Role == "" {
		// Older providers omit role on partial call-completion updates.
		if update.Kind != "tool_use" || update.Replace {
			return false
		}
		update.Role = "assistant"
	}
	for i := len(turn.Parts) - 1; i >= 0; i-- {
		part := &turn.Parts[i]
		if part.Role != update.Role || part.Kind != update.Kind || part.ID != update.ID {
			continue
		}
		if update.Replace {
			update.Replace = false
			*part = update
			part.Tool = summarizeTool(*part)
			return true
		}
		if update.Text != "" {
			part.Text = update.Text
		}
		if update.Native != nil && update.Native.Kind == "task" && update.Name != "" {
			part.Name = update.Name
		}
		part.Native = update.Native
		part.Tool = summarizeTool(*part)
		return true
	}
	return false
}

func finishLiveTasks(turn *chatmodel.Turn, status string) {
	for i := range turn.Parts {
		part := &turn.Parts[i]
		if part.Native == nil || part.Native.Kind != "task" || part.Native.Status != chatmodel.ToolRunning {
			continue
		}
		native := *part.Native
		native.Status = status
		part.Native = &native
		part.Tool = summarizeTool(*part)
	}
}

// ownedParts copies a live turn's parts for use outside liveMu. Events rewrite
// earlier parts and grow the last one in place, so anything that reads a live
// turn after releasing the lock takes this copy while still holding it.
func ownedParts(parts []chatmodel.Part) []chatmodel.Part {
	return append([]chatmodel.Part(nil), parts...)
}

func appendTurnText(turn *chatmodel.Turn, part chatmodel.Part) {
	if part.Replace {
		// The provider's complete text for something it streamed differently.
		part.Replace = false
		for i := len(turn.Parts) - 1; i >= 0 && part.ID != ""; i-- {
			if existing := &turn.Parts[i]; existing.ID == part.ID && existing.Role == part.Role && existing.Kind == part.Kind {
				existing.Text, existing.Cut = part.Text, part.Cut
				return
			}
		}
	}
	transcript := chatmodel.Transcript{Parts: turn.Parts}
	chatmodel.AppendStreamText(&transcript, part)
	turn.Parts = transcript.Parts
	if last := len(turn.Parts) - 1; last >= 0 && toolPart(turn.Parts[last]) {
		turn.Parts[last].Tool = summarizeTool(turn.Parts[last])
	}
	turn.PartEnd = turn.PartStart + len(turn.Parts)
}

func runningTranscript(previous chatmodel.Transcript, turn chatmodel.Turn) chatmodel.Transcript {
	start := max(0, min(turn.PartStart, len(previous.Parts)))
	transcript := chatmodel.Transcript{
		Parts:    append([]chatmodel.Part(nil), previous.Parts[:start]...),
		Cut:      previous.Cut,
		SourceID: previous.SourceID,
	}
	transcript.Parts = append(transcript.Parts, turn.Parts...)
	return transcript
}

func cloneTranscript(transcript chatmodel.Transcript) chatmodel.Transcript {
	clone := transcript
	clone.Parts = append([]chatmodel.Part(nil), transcript.Parts...)
	for i := range clone.Parts {
		if summary := clone.Parts[i].Tool; summary != nil {
			copy := *summary
			if summary.Changes != nil {
				changes := *summary.Changes
				copy.Changes = &changes
			}
			clone.Parts[i].Tool = &copy
		}
		if clone.Parts[i].Voice != nil {
			clone.Parts[i].Voice = clone.Parts[i].Voice.Clone()
		}
	}
	return clone
}

func populateTurnContent(turn *chatmodel.Turn) {
	var prompt, reply strings.Builder
	activities := make([]string, 0)
	for _, part := range turn.Parts {
		switch {
		case part.Role == "user" && part.Kind == "text":
			prompt.WriteString(part.Text)
		case part.Role == "assistant" && part.Kind == "text":
			reply.WriteString(part.Text)
		case part.Kind == "tool_use" || part.Kind == "tool_result" || part.Kind == "context" || part.Role == "system" && (part.Kind == "work_acceptance" || part.Kind == "work_progress"):
			text := part.Text
			if part.Name != "" && text != "" {
				text = activityPreview(part.Name, text)
			} else if part.Name != "" {
				text = part.Name
			}
			if text != "" {
				activities = append(activities, text)
			}
		}
	}
	turn.Prompt = prompt.String()
	turn.Reply = reply.String()
	turn.Activities = boundedActivities(activities)
}

// Activities are legacy 240-byte metadata, not a second copy of tool output.
// Clip the virtual concatenation before allocating a multi-megabyte string.
func activityPreview(name, text string) string {
	prefix := strings.TrimLeftFunc(name+": ", unicode.IsSpace)
	text = strings.TrimRightFunc(text, unicode.IsSpace)
	if text == "" {
		return chatmodel.Clip(strings.TrimSpace(prefix), 240)
	}
	if len(prefix) > 240 {
		return chatmodel.Clip(prefix, 240)
	}
	clipped := len(prefix)+len(text) > 240
	value := prefix + toolBounded(text, 240-len(prefix))
	if clipped {
		value += "\n\u2026"
	}
	return value
}

func (s *Store) SetInterrupted() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = s.recordWorkMandateRestartTx(context.Background(), tx); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE acp_turn_metadata SET status=?,finished_at=? WHERE status=?`, chatmodel.StatusInterrupted, time.Now().UnixMilli(), chatmodel.StatusRunning); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE acp_chat_state SET body=json_set(body,'$.connected',json('false'),'$.status','disconnected')`); err != nil {
		return err
	}
	// 只结算已准入的新回合收据，不重放请求，也不改人工生命周期和绑定。
	if _, err = tx.Exec(`UPDATE agent_work_recovery_requests SET state='interrupted',body=json_set(body,'$.state','interrupted') WHERE state='running' AND turn_id<>''`); err != nil {
		return err
	}
	// 只有拿到运行租约才能结算旧审核；另一个进程只打开数据库不能中断当前执行。
	if _, err = tx.Exec(`UPDATE agent_work_independent_reviews SET state='interrupted',body=json_set(body,'$.state','interrupted','$.status','unverified','$.reason','host_restarted') WHERE state='running'`); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE agent_work_host_checks SET body=json_set(body,'$.state','interrupted','$.status','unverified','$.reason','host_restarted') WHERE json_extract(body,'$.state')='running'`); err != nil {
		return err
	}
	// The caller owns the runtime lease. Pending steering belonged to the old
	// process, even if its turn finished before the steering RPC returned.
	if _, err := tx.Exec(`UPDATE sessions SET status=CASE WHEN status=?1 THEN ?2 ELSE status END,updated_at=MAX(updated_at+1,?3)
		WHERE status=?1 OR id IN (SELECT session_id FROM turn_input_actors WHERE consumed=0)`,
		chatmodel.StatusRunning, chatmodel.StatusInterrupted, time.Now().UnixMilli()); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM kanban_steer_contexts WHERE EXISTS (
		SELECT 1 FROM turn_input_actors i WHERE i.session_id=kanban_steer_contexts.session_id AND i.input_id=kanban_steer_contexts.input_id AND i.consumed=0
	)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM turn_input_actors WHERE consumed=0`); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	for id, t := range s.runtimeTurns {
		if t.Status == chatmodel.StatusRunning {
			t.Status, t.FinishedAt, t.PendingApproval = chatmodel.StatusInterrupted, time.Now().UnixMilli(), nil
			t.Compacting = false
			t.Error = "Go agent server restarted before this turn finished"
			s.runtimeTurns[id] = t
		}
	}
	s.changes.publish(changeNavigation)
	return nil
}
func titleFor(prompt string) string {
	text := strings.Join(strings.Fields(prompt), " ")
	if text == "" {
		return "New chat"
	}
	return text
}

func boundedActivities(items []string) []string {
	if len(items) > 100 {
		items = items[len(items)-100:]
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if strings.TrimSpace(item) != "" {
			out = append(out, chatmodel.Clip(strings.TrimSpace(item), 240))
		}
	}
	return out
}
