package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"spool/internal/agent"
	"spool/internal/library"
	chatmodel "spool/internal/model"
)

// 原生接入仅保存来源关联；正文和索引不属于 Spool 的历史存储。
const antigravityWorkspaceSchema = `
CREATE TABLE IF NOT EXISTS antigravity_history_bindings(source_id TEXT PRIMARY KEY,project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,chat_id TEXT NOT NULL UNIQUE REFERENCES sessions(id) ON DELETE CASCADE,source_version TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS antigravity_native_bindings(chat_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,native_id TEXT NOT NULL,path TEXT NOT NULL,directory TEXT NOT NULL,instance TEXT NOT NULL,identity TEXT NOT NULL,format TEXT NOT NULL,profile_revision TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS antigravity_history_state(chat_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,version TEXT NOT NULL,status TEXT NOT NULL,skipped_steps INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS acp_native_turns(chat_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,turn_id TEXT NOT NULL,native_id TEXT NOT NULL,identity TEXT NOT NULL,before_step INTEGER NOT NULL,turn_step INTEGER NOT NULL DEFAULT -1,PRIMARY KEY(chat_id,turn_id));
CREATE TABLE IF NOT EXISTS acp_native_messages(chat_id TEXT NOT NULL,turn_id TEXT NOT NULL,native_id TEXT NOT NULL,generation TEXT NOT NULL,step INTEGER NOT NULL CHECK(step>=0),PRIMARY KEY(chat_id,turn_id,step),FOREIGN KEY(chat_id,turn_id) REFERENCES acp_native_turns(chat_id,turn_id) ON DELETE CASCADE);
INSERT OR REPLACE INTO meta(key,value) VALUES('acp_history_storage','native');
`

func validHistoryVersion(version string) bool {
	if version == "" || len(version) > 512 || !utf8.ValidString(version) {
		return false
	}
	for _, c := range version {
		if c == 0 || c == '\r' || c == '\n' {
			return false
		}
	}
	return true
}

type historyMetadataReader interface{ QueryRow(string, ...any) *sql.Row }

func populateAntigravityHistory(reader historyMetadataReader, chat *chatmodel.Session) error {
	if !chat.Backend.IsACP() {
		return nil
	}
	var body string
	err := reader.QueryRow(`SELECT body FROM acp_chat_state WHERE chat_id=?`, chat.ID).Scan(&body)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var state *chatmodel.AgentState
	if body != "" {
		state = &chatmodel.AgentState{}
		if err = json.Unmarshal([]byte(body), state); err != nil {
			return err
		}
	}
	chat.AgentState = acpMetadataState(state, chat.Backend)
	if chat.Backend != chatmodel.BackendAntigravity {
		return nil
	}
	origin := &chatmodel.NativeHistorySource{SourceID: chat.ID, Status: "pending"}
	if chat.LocalSession {
		if state == nil {
			chat.AgentState.Status = "native_history"
		}
		_ = reader.QueryRow(`SELECT generation FROM local_session_files WHERE session_id=?`, chat.ID).Scan(&origin.Version)
	}
	var source string
	if err = reader.QueryRow(`SELECT source_id FROM antigravity_history_bindings WHERE chat_id=?`, chat.ID).Scan(&source); err == nil {
		origin.SourceID = source
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	err = reader.QueryRow(`SELECT version,status,skipped_steps FROM antigravity_history_state WHERE chat_id=?`, chat.ID).Scan(&origin.Version, &origin.Status, &origin.SkippedSteps)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	chat.NativeHistory = origin
	return nil
}

type antigravityHistorySnapshot struct {
	agent.AntigravityHistory
	resourcesRevision string
	liveRevision      uint64
	liveGeneration    string
}

func antigravityProfileFromReader(reader historyMetadataReader) (agent.ACPProfile, error) {
	var body string
	if err := reader.QueryRow(`SELECT body FROM agents WHERE backend=?`, chatmodel.BackendAntigravity).Scan(&body); err != nil {
		return agent.ACPProfile{}, os.ErrPermission
	}
	var value agentRecord
	if err := json.Unmarshal([]byte(body), &value); err != nil {
		return agent.ACPProfile{}, err
	}
	if !value.Enabled {
		return agent.ACPProfile{}, os.ErrPermission
	}
	value.AgentInfo.Executable, value.AgentInfo.ResolvedPath = value.Executable, value.ResolvedPath
	return agent.AntigravityProfile(acpExecutable(value.AgentInfo)), nil
}

func antigravityProfileFingerprint(profile agent.ACPProfile, directory string) (string, error) {
	root, err := agent.AntigravityHistoryRoot(profile, directory)
	if err != nil {
		return "", err
	}
	// 只保存来源配置，不把 runner 能力或会话选项作为来源身份。
	// 新增 ACP 策略字段不能使已有原生绑定失效。
	body, err := json.Marshal(struct {
		Backend    chatmodel.Backend
		Executable string
		Args       []string
		Env        []string
		RemoveEnv  []string
		Root       string
		Directory  string
	}{profile.Backend, profile.Executable, profile.Args, profile.Env, profile.RemoveEnv, root, canonicalDirectory(directory)})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return fmt.Sprintf("antigravity-source-v1:%x", sum[:]), nil
}

func antigravityProfileRevisionMatches(profile agent.ACPProfile, directory, revision string) (bool, error) {
	current, err := antigravityProfileFingerprint(profile, directory)
	if err != nil {
		return false, err
	}
	if current == revision {
		return true, nil
	}
	if len(revision) != sha256.Size*2 {
		return false, nil
	}
	root, err := agent.AntigravityHistoryRoot(profile, directory)
	if err != nil {
		return false, err
	}
	// 固定历史格式，不直接序列化当前 ACPProfile。只兼容已知的旧策略差异，
	// executable、参数、环境和 provider 根目录仍必须一致；读取不改写旧绑定。
	legacy := struct {
		Backend       chatmodel.Backend
		Executable    string
		Args          []string
		Env           []string
		RemoveEnv     []string
		Revision      string
		AllowResume   bool
		AllowLoad     bool
		AllowCommands *bool `json:",omitempty"`
		SessionConfig any
	}{profile.Backend, profile.Executable, profile.Args, profile.Env, profile.RemoveEnv, "antigravity-acp-v1", true, true, nil, nil}
	allowCommandsTrue := true
	for _, commands := range []*bool{nil, new(bool), &allowCommandsTrue} {
		legacy.AllowCommands = commands
		body, marshalErr := json.Marshal(struct {
			Profile any
			Root    string
		}{legacy, root})
		if marshalErr != nil {
			return false, marshalErr
		}
		sum := sha256.Sum256(body)
		if fmt.Sprintf("%x", sum[:]) == revision {
			return true, nil
		}
	}
	return false, nil
}

func (s *Store) locateAntigravityHistory(ctx context.Context, native, directory string) (string, agent.AntigravityHistorySource, error) {
	profile, err := antigravityProfileFromReader(s.db)
	if err != nil {
		return "", agent.AntigravityHistorySource{}, err
	}
	return agent.LocateAntigravityHistory(ctx, profile, native, directory)
}

// 调用方已经在事务外定位；提交时重新验证文件身份及事务内 profile，而非读取正文。
func (s *Store) saveAntigravityBinding(tx *sql.Tx, chat chatmodel.Session, source agent.AntigravityHistorySource, directory string) error {
	profile, err := antigravityProfileFromReader(tx)
	if err != nil {
		return err
	}
	root, err := agent.AntigravityHistoryRoot(profile, directory)
	if err != nil {
		return err
	}
	path := filepath.Clean(chat.NativeSessionPath)
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return os.ErrPermission
	}
	current, err := agent.StatAntigravityHistory(context.Background(), path)
	if err != nil || current.SessionID != chat.NativeSessionID || current.Identity != source.Identity || current.Instance != source.Instance || current.Format != source.Format || canonicalDirectory(current.Directory) != canonicalDirectory(directory) {
		return errAntigravitySourceChanged
	}
	revision, err := antigravityProfileFingerprint(profile, directory)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO antigravity_native_bindings VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(chat_id) DO UPDATE SET native_id=excluded.native_id,path=excluded.path,directory=excluded.directory,instance=excluded.instance,identity=excluded.identity,format=excluded.format,profile_revision=excluded.profile_revision`, chat.ID, chat.NativeSessionID, path, canonicalDirectory(directory), source.Instance, source.Identity, source.Format, revision)
	return err
}

func (s *Store) resolveAntigravitySession(ctx context.Context, chat chatmodel.Session) (chatmodel.Session, error) {
	resolved, _, err := s.resolveAntigravitySessionWithSource(ctx, chat)
	return resolved, err
}

func (s *Store) resolveAntigravitySessionWithSource(ctx context.Context, chat chatmodel.Session) (chatmodel.Session, *agent.AntigravityHistorySource, error) {
	if chat.Backend != chatmodel.BackendAntigravity {
		return chat, nil, os.ErrPermission
	}
	if chat.NativeSessionID == "" {
		if chat.LocalSession {
			return chat, nil, os.ErrPermission
		}
		return chat, nil, nil
	}
	directory, err := s.sessionDirectory(chat)
	if err != nil {
		return chat, nil, err
	}
	profile, err := antigravityProfileFromReader(s.db)
	if err != nil {
		return chat, nil, err
	}
	path, source, err := agent.LocateAntigravityHistory(ctx, profile, chat.NativeSessionID, directory)
	if err != nil {
		return chat, nil, err
	}
	cleanPath := filepath.Clean(path)
	if chat.NativeSessionPath != "" && filepath.Clean(chat.NativeSessionPath) != cleanPath {
		return chat, nil, errAntigravitySourceChanged
	}
	var native, storedPath, storedDir, instance, identity, format, revision string
	boundErr := s.db.QueryRowContext(ctx, `SELECT native_id,path,directory,instance,identity,format,profile_revision FROM antigravity_native_bindings WHERE chat_id=?`, chat.ID).Scan(&native, &storedPath, &storedDir, &instance, &identity, &format, &revision)
	if boundErr != nil && !errors.Is(boundErr, sql.ErrNoRows) {
		return chat, nil, boundErr
	}
	if boundErr == nil && (native != chat.NativeSessionID || filepath.Clean(storedPath) != cleanPath || canonicalDirectory(storedDir) != canonicalDirectory(directory) || instance != source.Instance || !source.MatchesIdentity(identity) || format != source.Format) {
		return chat, nil, errAntigravitySourceChanged
	}
	if revision != "" {
		matches, matchErr := antigravityProfileRevisionMatches(profile, directory, revision)
		if matchErr != nil {
			return chat, nil, matchErr
		}
		if !matches {
			return chat, nil, errAntigravitySourceChanged
		}
	}
	if err = s.checkAntigravitySource(ctx, chat, source.Directory); err != nil {
		return chat, nil, err
	}
	// 路径和绑定记录都已一致时保持只读，不开启写事务。
	if boundErr == nil && chat.NativeSessionPath == path {
		return chat, &source, nil
	}
	oldPath := chat.NativeSessionPath
	chat.NativeSessionPath = path
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return chat, nil, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE sessions SET native_session_path=? WHERE id=? AND backend=? AND native_session_id=? AND native_session_path=?`, path, chat.ID, chat.Backend, chat.NativeSessionID, oldPath)
	if err != nil {
		return chat, nil, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return chat, nil, err
	}
	if count != 1 {
		return chat, nil, errAntigravitySourceChanged
	}
	if err = s.saveAntigravityBinding(tx, chat, source, directory); err != nil {
		return chat, nil, err
	}
	if err = tx.Commit(); err != nil {
		return chat, nil, err
	}
	if oldPath != path {
		s.changes.publish(changeNavigation)
	}
	return chat, &source, nil
}

func (s *Store) readAntigravityLocal(ctx context.Context, chat chatmodel.Session) (antigravityHistorySnapshot, error) {
	return s.readAntigravityLocalWithSource(ctx, chat, nil)
}

func (s *Store) readAntigravityLocalWithSource(ctx context.Context, chat chatmodel.Session, source *agent.AntigravityHistorySource) (antigravityHistorySnapshot, error) {
	if chat.Backend != chatmodel.BackendAntigravity || chat.NativeSessionPath == "" {
		return antigravityHistorySnapshot{}, os.ErrPermission
	}
	resources, err := s.ChatLibrary(chat.ProjectID, chat.ID, "")
	if err != nil {
		return antigravityHistorySnapshot{}, err
	}
	profile, err := antigravityProfileFromReader(s.db)
	if err != nil {
		return antigravityHistorySnapshot{}, err
	}
	cleanPath := filepath.Clean(chat.NativeSessionPath)
	if chat.LocalSession {
		var directory string
		if err = s.db.QueryRowContext(ctx, `SELECT directory FROM local_sessions WHERE session_id=?`, chat.ID).Scan(&directory); err != nil {
			return antigravityHistorySnapshot{}, os.ErrPermission
		}
		root, e := agent.AntigravityHistoryRoot(profile, directory)
		if e != nil {
			return antigravityHistorySnapshot{}, e
		}
		rel, e := filepath.Rel(root, cleanPath)
		if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return antigravityHistorySnapshot{}, errAntigravitySourceChanged
		}
	}
	protection := agent.AntigravityProtectionFingerprint(profile, resources)
	unlock, err := s.antigravityCache.lock(ctx, cleanPath)
	if err != nil {
		return antigravityHistorySnapshot{}, err
	}
	defer unlock()
	// 调用方的来源快照早于文件 gate；查缓存前在 gate 内复核 DB/WAL 代次。
	// stat 失败时不能复用调用方的旧键，reader 仍保留快照与重试围栏。
	expected := source
	if statted, statErr := agent.StatAntigravityHistory(ctx, chat.NativeSessionPath); statErr == nil {
		if expected != nil && !sameAntigravityHistorySource(*expected, statted) {
			return antigravityHistorySnapshot{}, errAntigravitySourceChanged
		}
		source = &statted
	} else {
		source = nil
	}
	var native agent.AntigravityHistory
	hit := false
	if source != nil && source.Generation != "" && source.Identity != "" {
		key := antigravityHistoryCacheKey{
			path:       cleanPath,
			generation: source.Generation,
			identity:   source.Identity,
			instance:   source.Instance,
			protection: protection,
		}
		native, hit = s.antigravityCache.get(key)
	}
	if !hit {
		reader := s.antigravityCache.read
		if reader == nil {
			reader = agent.ReadAntigravityHistoryForProfile
		}
		native, err = reader(ctx, chat.NativeSessionPath, profile, resources)
		if err != nil {
			return antigravityHistorySnapshot{AntigravityHistory: native}, err
		}
		if expected != nil && !sameAntigravityHistorySource(*expected, native.AntigravityHistorySource) {
			return antigravityHistorySnapshot{}, errAntigravitySourceChanged
		}
		if native.Generation != "" && native.Identity != "" {
			s.antigravityCache.put(antigravityHistoryCacheKey{
				path:       cleanPath,
				generation: native.Generation,
				identity:   native.Identity,
				instance:   native.Instance,
				protection: protection,
			}, native)
		}
	}
	history := antigravityHistorySnapshot{AntigravityHistory: native}
	if history.SessionID != chat.NativeSessionID {
		return history, os.ErrPermission
	}
	if err = s.checkAntigravitySource(ctx, chat, history.Directory); err != nil {
		return history, err
	}
	history.resourcesRevision, err = antigravityHistoryResourceFingerprint(resources)
	if err != nil {
		return history, err
	}
	return history, nil
}

func sameAntigravityHistorySource(a, b agent.AntigravityHistorySource) bool {
	return a.SessionID == b.SessionID && a.Instance == b.Instance && a.Identity == b.Identity && a.Format == b.Format && canonicalDirectory(a.Directory) == canonicalDirectory(b.Directory)
}

func (s *Store) checkAntigravitySource(ctx context.Context, chat chatmodel.Session, directory string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	actual := canonicalDirectory(directory)
	if actual == "" {
		return os.ErrPermission
	}
	if chat.LocalSession {
		var shared, local, visible bool
		var recorded string
		if err := s.db.QueryRowContext(ctx, `SELECT p.shared_chats,COALESCE((SELECT enabled FROM project_local_sharing WHERE project_id=p.id),0),l.visible,l.directory FROM sessions s JOIN projects p ON p.id=s.project_id JOIN local_sessions l ON l.session_id=s.id WHERE s.id=? AND p.archived=0 AND s.native_session_id=? AND s.native_session_path=?`, chat.ID, chat.NativeSessionID, chat.NativeSessionPath).Scan(&shared, &local, &visible, &recorded); err != nil {
			return os.ErrPermission
		}
		if !shared || !local || !visible || actual != canonicalDirectory(recorded) {
			return os.ErrPermission
		}
	} else {
		latest, ok := s.getSession(chat.ID)
		if !ok || latest.NativeSessionID != chat.NativeSessionID || latest.NativeSessionPath != chat.NativeSessionPath || latest.ProjectID != chat.ProjectID {
			return os.ErrPermission
		}
		working, err := s.sessionDirectory(chat)
		if err != nil || actual != canonicalDirectory(working) {
			return os.ErrPermission
		}
	}
	projects, err := s.Projects()
	if err != nil {
		return err
	}
	if match := matchLocalSessionProject(actual, localSessionProjects(projects)); match.ID != chat.ProjectID {
		return os.ErrPermission
	}
	return nil
}

func indexChatTranscript(chat *chatmodel.Session, summarize bool) {
	chat.Transcript.Parts = make([]chatmodel.Part, 0, len(chat.Turns)*2)
	for i := range chat.Turns {
		turn := &chat.Turns[i]
		turn.PartStart = len(chat.Transcript.Parts)
		turn.InputEnd = turn.PartStart
		for j, part := range turn.Parts {
			if summarize && toolPart(part) {
				part.Tool = summarizeTool(part)
				turn.Parts[j] = part
			}
			chat.Transcript.Parts = append(chat.Transcript.Parts, part)
			if part.Role == "user" {
				turn.InputEnd = len(chat.Transcript.Parts)
			}
		}
		turn.PartEnd = len(chat.Transcript.Parts)
	}
	chat.Transcript.Captured = len(chat.Transcript.Parts)
}

func (s *Store) attachTurnActions(ctx context.Context, chat *chatmodel.Session) error {
	rows, err := s.db.QueryContext(ctx, `SELECT turn_id,id,user_id,kind,approval_id,summary,created_at FROM turn_actions WHERE session_id=? ORDER BY created_at,id`, chat.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	actions := map[string][]chatmodel.TurnAction{}
	for rows.Next() {
		var id string
		var action chatmodel.TurnAction
		if err = rows.Scan(&id, &action.ID, &action.UserID, &action.Kind, &action.ApprovalID, &action.Summary, &action.CreatedAt); err != nil {
			return err
		}
		actions[id] = append(actions[id], action)
	}
	for i := range chat.Turns {
		chat.Turns[i].Actions = actions[chat.Turns[i].ID]
	}
	return rows.Err()
}

func antigravitySourceID(chat chatmodel.Session) string {
	if chat.NativeHistory != nil && chat.NativeHistory.SourceID != "" {
		return chat.NativeHistory.SourceID
	}
	return chat.ID
}

func (s *Store) antigravityPendingFirstTurn(ctx context.Context, chatID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var boundOrDone, hasRunning bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM antigravity_native_bindings WHERE chat_id=?) OR EXISTS(SELECT 1 FROM acp_turn_metadata WHERE chat_id=? AND status<>?), EXISTS(SELECT 1 FROM acp_turn_metadata WHERE chat_id=? AND status=?)`, chatID, chatID, chatmodel.StatusRunning, chatID, chatmodel.StatusRunning).Scan(&boundOrDone, &hasRunning); err != nil {
		return false, err
	}
	live, ok := s.runtimeTurn(chatID)
	liveRunning := ok && live.Status == chatmodel.StatusRunning
	return !boundOrDone && (!hasRunning || liveRunning), nil
}

func (s *Store) readAntigravityHistory(ctx context.Context, chat chatmodel.Session) (chatmodel.Session, error) {
	sourceID := antigravitySourceID(chat)
	chat.Turns = []chatmodel.Turn{}
	chat.Transcript = chatmodel.Transcript{Parts: []chatmodel.Part{}, Source: "antigravity-native", SourceID: chat.ID}
	resolved, source, err := s.resolveAntigravitySessionWithSource(ctx, chat)
	if err != nil {
		// Prepare 或首轮配置可以先返回 ACP 身份并在摘要落盘前创建原生库；仅在尚未绑定且从未完成过回合时视为 pending。
		if !chat.LocalSession && chat.NativeSessionPath == "" && errors.Is(err, agent.ErrAntigravityHistoryUnavailable) {
			pending, checkErr := s.antigravityPendingFirstTurn(ctx, chat.ID)
			if checkErr != nil {
				chat.NativeHistory = &chatmodel.NativeHistorySource{SourceID: sourceID, Status: "unavailable"}
				return chat, checkErr
			}
			if pending {
				chat.NativeHistory = &chatmodel.NativeHistorySource{SourceID: sourceID, Status: "pending"}
				return s.withACPTransient(ctx, chat)
			}
		}
		chat.NativeHistory = &chatmodel.NativeHistorySource{SourceID: sourceID, Status: "unavailable"}
		return chat, err
	}
	chat = resolved
	sourceID = antigravitySourceID(chat)
	chat.Turns = []chatmodel.Turn{}
	chat.Transcript = chatmodel.Transcript{Parts: []chatmodel.Part{}, Source: "antigravity-native", SourceID: chat.ID}
	if chat.NativeSessionID == "" {
		chat.NativeHistory = &chatmodel.NativeHistorySource{SourceID: sourceID, Status: "pending"}
		return s.withACPTransient(ctx, chat)
	}
	revision, generation, err := s.antigravityReadStamp(chat.ID)
	if err != nil {
		return chat, err
	}
	history, err := s.readAntigravityLocalWithSource(ctx, chat, source)
	if err != nil {
		chat.NativeHistory = &chatmodel.NativeHistorySource{SourceID: sourceID, Status: "unavailable"}
		return chat, err
	}
	history.liveRevision, history.liveGeneration = revision, generation
	setAntigravityForkModes(&history.AntigravityHistory, s.effectiveACPCapabilities(chat))
	chat.Turns = history.Turns
	sum := sha256.Sum256([]byte(chat.ID + "\x00" + history.Instance + "\x00" + history.Generation))
	chat.Transcript.SourceID = fmt.Sprintf("%x", sum[:16])
	for i := range chat.Turns {
		chat.Turns[i].Backend = chat.Backend
		chat.Turns[i].PendingApproval = nil
	}
	indexChatTranscript(&chat, true)
	origin := &chatmodel.NativeHistorySource{SourceID: chat.ID, Version: history.Generation, Status: history.Status, SkippedSteps: history.SkippedSteps}
	if chat.NativeHistory != nil {
		origin.SourceID = chat.NativeHistory.SourceID
	}
	chat.NativeHistory = origin
	if title := localSessionTitle(history.Title); title != "" && (chat.LocalSession || chat.Title == "" || chat.Title == "New chat") {
		chat.Title = title
	}
	if err = s.cacheAntigravityHistory(ctx, chat, history); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return chat, err
	}
	chat, nativeView, err := s.reconcileAntigravityTransient(ctx, chat, history)
	if err != nil {
		return chat, err
	}
	if nativeView {
		return chat, nil
	}
	return s.withACPTransient(ctx, chat)
}

var (
	errAntigravityForkUnavailable = errors.New("Cannot fork the selected reply; refresh native history")
	errAntigravityForkSubagents   = errors.New("Antigravity conversations that invoked subagents support only a complete fork")
)

// Match the reply footer: final-answer text, or unphased text after the last
// non-task activity once the turn is no longer running. Progress text folded
// into the process has no reply footer.
func acpForkReplyVisible(turn chatmodel.Turn) bool {
	running := turn.Status == chatmodel.StatusRunning
	if len(turn.Parts) == 0 {
		return !running && strings.TrimSpace(turn.Reply) != ""
	}
	lastUser, lastActivity := -1, -1
	for i, part := range turn.Parts {
		if part.Role == "user" {
			lastUser = i
		}
		if part.Role != "user" && (part.Kind == "tool_use" || part.Kind == "tool_result" || part.Kind == "thinking") &&
			!(part.Tool != nil && part.Tool.Kind == "task" || part.Native != nil && (part.Native.Kind == "task" || part.Native.Task != nil)) {
			lastActivity = i
		}
	}
	if lastActivity < lastUser {
		lastActivity = lastUser
	}
	for i, part := range turn.Parts {
		if i > lastUser && part.Role == "assistant" && part.Kind == "text" && strings.TrimSpace(part.Text) != "" &&
			(part.Phase == "final_answer" || !running && part.Phase == "" && i > lastActivity) {
			return true
		}
	}
	return false
}

// Modes are assigned before pagination and retain their meaning after live/native
// turn IDs are reconciled. A page's last row is not necessarily the session tail,
// and only a turn with no later native turn (ForkMessageID != "") may omit turn_id.
func setAntigravityForkModes(history *agent.AntigravityHistory, caps chatmodel.AgentCapabilities) {
	lastNative := -1
	for i := range history.Turns {
		history.Turns[i].ForkMode = ""
		if history.Turns[i].ForkMessageID != "" {
			lastNative = i
		}
	}
	if !caps.Fork || history.Status != "complete" {
		return
	}
	for i := range history.Turns {
		turn := &history.Turns[i]
		if turn.ForkMessageID == "" || turn.Status == chatmodel.StatusRunning || !acpForkReplyVisible(*turn) {
			continue
		}
		if i == lastNative {
			turn.ForkMode = "session"
		} else if caps.ForkFromReply && !history.InvokedSubagents {
			turn.ForkMode = "reply"
		}
	}
}

func isAntigravityForkStateError(err error) bool {
	return errors.Is(err, agent.ErrAntigravityHistoryUnavailable) ||
		errors.Is(err, agent.ErrAntigravityDirectoryMismatch) ||
		errors.Is(err, errAntigravitySourceChanged) ||
		errors.Is(err, os.ErrPermission) ||
		errors.Is(err, os.ErrNotExist)
}

// Resolve only against the source's native history, including older pages and
// verified app/native ID mappings. Never accept a client-provided step index.
func (s *Store) antigravityForkPoint(ctx context.Context, source chatmodel.Session, id string) (string, string, error) {
	source, resolvedSource, err := s.resolveAntigravitySessionWithSource(ctx, source)
	if err != nil {
		if isAntigravityForkStateError(err) {
			return "", "", fmt.Errorf("%w: %v", errAntigravityForkUnavailable, err)
		}
		return "", "", err
	}
	history, err := s.readAntigravityLocalWithSource(ctx, source, resolvedSource)
	if err != nil {
		if isAntigravityForkStateError(err) {
			return "", "", fmt.Errorf("%w: %v", errAntigravityForkUnavailable, err)
		}
		return "", "", err
	}
	if history.Status != "complete" {
		return "", "", fmt.Errorf("%w: Cannot locate the selected reply in complete native history", errAntigravityForkUnavailable)
	}
	// Resolve proven app/native aliases without changing the live history view.
	s.mu.Lock()
	records, err := s.antigravityTurnRecords(ctx, source.ID)
	s.mu.Unlock()
	if err != nil {
		return "", "", err
	}
	claims := map[int64]int{}
	for _, record := range records {
		if record.native == history.SessionID && (history.MatchesIdentity(record.identity) || record.identity == "" && record.before == -1) {
			for _, step := range record.steps {
				claims[step]++
			}
		}
	}
	aliases, counts := map[string]string{}, map[string]int{}
	for _, record := range records {
		if native, ok := antigravityBindingTurn(record, history, claims); ok {
			aliases[record.id] = native
			counts[native]++
		}
	}
	if native := aliases[id]; native != "" && counts[native] == 1 {
		id = native
	}
	history.Turns = groupAntigravityPromptTurns(history, records, claims)
	last := ""
	for _, turn := range history.Turns {
		if turn.ForkMessageID != "" {
			last = turn.ID
		}
	}
	for _, turn := range history.Turns {
		if turn.ID == id && turn.ForkMessageID != "" && turn.Status != chatmodel.StatusRunning && acpForkReplyVisible(turn) {
			if id == last {
				return "", history.Generation, nil // bare tail fork also supports subagents
			}
			if history.InvokedSubagents {
				return "", "", errAntigravityForkSubagents
			}
			return turn.ForkMessageID, history.Generation, nil
		}
	}
	return "", "", fmt.Errorf("%w: Cannot locate the selected reply in native history", errAntigravityForkUnavailable)
}

// 只保存来源版本和读取状态；没有正文索引、定时解析 worker 或数据库 transcript cache。
func (s *Store) cacheAntigravityHistory(ctx context.Context, chat chatmodel.Session, history antigravityHistorySnapshot) error {
	latest, err := agent.StatAntigravityHistory(ctx, chat.NativeSessionPath)
	if err != nil {
		return err
	}
	if latest.Generation != history.Generation || latest.Identity != history.Identity {
		return errAntigravitySourceChanged
	}
	if err = s.checkAntigravitySource(ctx, chat, history.Directory); err != nil {
		return err
	}
	var prevVersion, prevStatus string
	var prevSkipped int
	if scanErr := s.db.QueryRowContext(ctx, `SELECT version,status,skipped_steps FROM antigravity_history_state WHERE chat_id=?`, chat.ID).Scan(&prevVersion, &prevStatus, &prevSkipped); scanErr == nil && prevVersion == history.Generation && prevStatus == history.Status && prevSkipped == history.SkippedSteps {
		return nil
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO antigravity_history_state VALUES(?,?,?,?) ON CONFLICT(chat_id) DO UPDATE SET version=excluded.version,status=excluded.status,skipped_steps=excluded.skipped_steps`, chat.ID, history.Generation, history.Status, history.SkippedSteps)
	return err
}

func (s *Store) antigravityHistoryResourceRevision(project, chat string) (string, error) {
	resources, err := s.ChatLibrary(project, chat, "")
	if err != nil {
		return "", err
	}
	return antigravityHistoryResourceFingerprint(resources)
}

func antigravityHistoryResourceFingerprint(resources library.Runtime) (string, error) {
	body, err := json.Marshal(resources)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return fmt.Sprintf("%x", sum[:]), nil
}

func antigravitySourceKey(id, path string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(path)))
	return string(chatmodel.BackendAntigravity) + ":" + id + ":" + fmt.Sprintf("%x", sum[:16])
}
