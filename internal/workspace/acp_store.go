package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

const acpSchema = `
CREATE TABLE IF NOT EXISTS acp_chat_state(chat_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,root_id TEXT NOT NULL DEFAULT '',generation TEXT NOT NULL DEFAULT '',body TEXT NOT NULL DEFAULT '{}');
CREATE TABLE IF NOT EXISTS acp_generations(chat_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,generation TEXT NOT NULL,PRIMARY KEY(chat_id,generation));
CREATE TABLE IF NOT EXISTS acp_turn_metadata(chat_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,id TEXT NOT NULL,started_at INTEGER NOT NULL,status TEXT NOT NULL,finished_at INTEGER NOT NULL DEFAULT 0,model TEXT NOT NULL DEFAULT '',reasoning_effort TEXT NOT NULL DEFAULT '',PRIMARY KEY(chat_id,id));
CREATE TABLE IF NOT EXISTS acp_approval_actions(chat_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,generation TEXT NOT NULL,approval_id TEXT NOT NULL,user_id TEXT NOT NULL REFERENCES users(id),kind TEXT NOT NULL,summary TEXT NOT NULL,created_at INTEGER NOT NULL,PRIMARY KEY(chat_id,approval_id));
CREATE TABLE IF NOT EXISTS acp_config_scope(chat_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,fingerprint TEXT NOT NULL,generation TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS acp_chat_commands(chat_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,known INTEGER NOT NULL DEFAULT 0,commands TEXT NOT NULL DEFAULT '[]',updated_at INTEGER NOT NULL DEFAULT 0,root_id TEXT NOT NULL DEFAULT '',generation TEXT NOT NULL DEFAULT '',revision INTEGER NOT NULL DEFAULT 0);
DROP TABLE IF EXISTS acp_entities;
DROP TABLE IF EXISTS acp_turns;
INSERT OR REPLACE INTO meta(key,value) VALUES('acp_schema_version','2');
`

func cloneTaskProgress(task *chatmodel.TaskProgress) *chatmodel.TaskProgress {
	if task == nil {
		return nil
	}
	copy := *task
	copy.Steps = slices.Clone(task.Steps)
	return &copy
}

func cloneToolNative(native *chatmodel.ToolNative) *chatmodel.ToolNative {
	if native == nil {
		return nil
	}
	copy := *native
	if native.ExitCode != nil {
		code := *native.ExitCode
		copy.ExitCode = &code
	}
	copy.Operations = slices.Clone(native.Operations)
	copy.Files = slices.Clone(native.Files)
	copy.Task = cloneTaskProgress(native.Task)
	return &copy
}

func cloneToolSummary(tool *chatmodel.ToolSummary) *chatmodel.ToolSummary {
	if tool == nil {
		return nil
	}
	copy := *tool
	copy.ImagePaths = slices.Clone(tool.ImagePaths)
	copy.ImageURLs = slices.Clone(tool.ImageURLs)
	if tool.Changes != nil {
		changes := *tool.Changes
		copy.Changes = &changes
	}
	copy.Operations = slices.Clone(tool.Operations)
	if tool.ExitCode != nil {
		code := *tool.ExitCode
		copy.ExitCode = &code
	}
	copy.Files = slices.Clone(tool.Files)
	copy.Task = cloneTaskProgress(tool.Task)
	copy.SourceNative = cloneToolNative(tool.SourceNative)
	return &copy
}

func cloneACPPart(part chatmodel.Part) chatmodel.Part {
	part.Images = slices.Clone(part.Images)
	if part.Voice != nil {
		voice := *part.Voice
		part.Voice = &voice
	}
	part.Tool = cloneToolSummary(part.Tool)
	part.Native = cloneToolNative(part.Native)
	return part
}

func cloneACPTurn(turn chatmodel.Turn) chatmodel.Turn {
	turn.PendingApproval = nil
	turn.Actions = slices.Clone(turn.Actions)
	turn.NativeTurnIDs = slices.Clone(turn.NativeTurnIDs)
	turn.Attachments = slices.Clone(turn.Attachments)
	turn.Activities = slices.Clone(turn.Activities)
	if len(turn.ConfigOptions) > 0 {
		copied := make(chatmodel.AgentConfigSettings, len(turn.ConfigOptions))
		for k, v := range turn.ConfigOptions {
			copied[k] = slices.Clone(v)
		}
		turn.ConfigOptions = copied
	}
	if turn.Parts != nil {
		parts := make([]chatmodel.Part, len(turn.Parts))
		for i, part := range turn.Parts {
			parts[i] = cloneACPPart(part)
		}
		turn.Parts = parts
	}
	return turn
}

func acpPartBytes(part chatmodel.Part) int {
	n := 64 + len(part.ID) + len(part.Phase) + len(part.InputID) + len(part.UserID) + len(part.ClientMessageID) +
		len(part.Role) + len(part.Kind) + len(part.Name) + len(part.Text) + len(part.Model) + len(part.ImageURL) + len(part.FilePath)
	for _, img := range part.Images {
		n += len(img)
	}
	if part.Native != nil {
		n += 32 + len(part.Native.Kind) + len(part.Native.Path) + len(part.Native.Query) + len(part.Native.Status)
		for _, op := range part.Native.Operations {
			n += len(op.Kind) + len(op.Path) + len(op.Query) + len(op.Command)
		}
		for _, f := range part.Native.Files {
			n += len(f.Kind) + len(f.Path)
		}
		if task := part.Native.Task; task != nil {
			n += 32 + len(task.ID) + len(task.WorkState) + len(task.ParentID) + len(task.AgentType) + len(task.Prompt) + len(task.Summary) + len(task.LastTool)
			for _, step := range task.Steps {
				n += len(step.ID) + len(step.Kind) + len(step.Name) + len(step.Path) + len(step.Query) + len(step.Text) + len(step.Status) + len(step.Input)
			}
		}
	}
	return n
}

func acpTurnBytes(turn chatmodel.Turn) int {
	n := 128 + len(turn.ID) + len(turn.UserID) + len(turn.NativeTurnID) + len(turn.NativePromptID) +
		len(turn.Model) + len(turn.RequestedModel) + len(turn.ReasoningEffort) + len(turn.Error) +
		len(turn.Prompt) + len(turn.Reply)
	for _, a := range turn.Activities {
		n += len(a)
	}
	for _, p := range turn.Parts {
		n += acpPartBytes(p)
	}
	return n
}

func saveACPTurnMetadata(tx *sql.Tx, chat string, turn chatmodel.Turn) error {
	_, err := tx.Exec(`INSERT INTO acp_turn_metadata VALUES(?,?,?,?,?,?,?) ON CONFLICT(chat_id,id) DO UPDATE SET status=excluded.status,finished_at=excluded.finished_at,model=excluded.model,reasoning_effort=excluded.reasoning_effort`, chat, turn.ID, turn.StartedAt, turn.Status, turn.FinishedAt, turn.Model, turn.ReasoningEffort)
	return err
}

type acpMemoryEntity struct {
	part  chatmodel.Part
	owner string
	bytes int
}
type acpMemoryHistory struct {
	root        string
	turns       map[string]chatmodel.Turn
	turnBytes   map[string]int
	entities    map[string]acpMemoryEntity
	entityBytes int
	totalTurn   int
	revision    uint64
	// 显式空闲原生重载已替换的视图；正文仍留在有界内存，等待可靠接管。
	nativeViewed map[string]bool
	// 只提升已替换视图的快照版本，不改动持久会话的活动时间。
	viewUpdatedAt int64
}

func (m *acpMemoryHistory) advanceView(updated int64) {
	if m.viewUpdatedAt != 0 {
		m.viewUpdatedAt = nextSessionTime(max(updated, m.viewUpdatedAt))
	}
}

func (m *acpMemoryHistory) setTurn(turn chatmodel.Turn, bytes int) {
	if m.turnBytes == nil {
		m.turnBytes = map[string]int{}
	}
	m.totalTurn += bytes - m.turnBytes[turn.ID]
	m.turnBytes[turn.ID] = bytes
	m.turns[turn.ID] = turn
}

func (m *acpMemoryHistory) forgetTurn(id string) {
	m.revision++
	delete(m.turns, id)
	if b, ok := m.turnBytes[id]; ok {
		m.totalTurn -= b
		delete(m.turnBytes, id)
	}
	delete(m.nativeViewed, id)
	for key, entity := range m.entities {
		if entity.owner == id {
			m.entityBytes -= entity.bytes
			delete(m.entities, key)
		}
	}
}

const acpMemoryBytes = 8 << 20
const acpMemoryEntities = 2048
const acpMemoryTurns = 8

func (m *acpMemoryHistory) trimTurns(owner string) {
	for len(m.turns) > acpMemoryTurns {
		var oldest string
		var stamp int64
		for id, turn := range m.turns {
			if turn.Status != chatmodel.StatusRunning && id != owner && (oldest == "" || turn.StartedAt < stamp || turn.StartedAt == stamp && id < oldest) {
				oldest, stamp = id, turn.StartedAt
			}
		}
		if oldest == "" {
			return
		}
		m.forgetTurn(oldest)
	}
}

func (s *Store) acpMemoryLocked(chat string, root string) *acpMemoryHistory {
	if s.acpMemory == nil {
		s.acpMemory = map[string]*acpMemoryHistory{}
	}
	value := s.acpMemory[chat]
	if value == nil || root != "" && value.root != "" && value.root != root {
		value = &acpMemoryHistory{root: root, turns: map[string]chatmodel.Turn{}, turnBytes: map[string]int{}, entities: map[string]acpMemoryEntity{}, nativeViewed: map[string]bool{}}
		s.acpMemory[chat] = value
	}
	if root != "" {
		value.root = root
	}
	return value
}

func (s *Store) saveACPPartLocked(chat chatmodel.Session, observed agent.ACPChatEvent) error {
	if observed.Event.Part == nil || observed.Replay {
		return nil
	} // 恢复回放不是历史存储来源。
	memory := s.acpMemoryLocked(chat.ID, observed.RootSessionID)
	part := cloneACPPart(*observed.Event.Part)
	entity := observed.EntityID
	if entity == "" {
		entity = observed.Generation + ":" + part.ID
	}
	key := observed.SessionID + "\x00" + entity + "\x00" + part.Kind + "\x00" + part.Role
	old, exists := memory.entities[key]
	if !exists && len(memory.entities) >= acpMemoryEntities {
		return errors.New("ACP live entity limit exceeded")
	}
	owner := old.owner
	if exists {
		part.ID = old.part.ID
	} else {
		owner = observed.TurnID
	}
	if exists && !part.Replace && (part.Kind == "text" || part.Kind == "thinking" || part.Kind == "tool_result") {
		part.Text = old.part.Text + part.Text
	}
	part.Replace = false
	if owner == "" && (observed.SessionID == observed.RootSessionID || part.Native != nil && part.Native.Task != nil) {
		sum := sha256.Sum256([]byte(observed.Generation))
		owner = fmt.Sprintf("background-%x", sum[:16])
	}
	partSize := acpPartBytes(part)
	entityBytes := memory.entityBytes - old.bytes + partSize
	if entityBytes > acpMemoryBytes {
		return errors.New("ACP live entity bytes limit exceeded")
	}
	var proposed *chatmodel.Turn
	proposedBytes := 0
	if observed.SessionID == observed.RootSessionID || part.Native != nil && part.Native.Task != nil {
		turn, found := memory.turns[owner]
		if !found {
			if current, ok := s.runtimeTurn(chat.ID); ok && current.ID == owner {
				turn = current
			} else {
				turn = chatmodel.Turn{ID: owner, Backend: chat.Backend, StartedAt: time.Now().UnixMilli(), Status: chatmodel.StatusReady}
			}
		}
		// 创建独立副本，不能改动已发布的快照。
		turn = cloneACPTurn(turn)
		found = false
		for i := range turn.Parts {
			if turn.Parts[i].ID == part.ID && turn.Parts[i].Kind == part.Kind && turn.Parts[i].Role == part.Role {
				turn.Parts[i] = part
				found = true
				break
			}
		}
		if !found {
			turn.Parts = append(turn.Parts, part)
		}
		var reply strings.Builder
		for _, p := range turn.Parts {
			if p.Kind == "text" && p.Role == "assistant" {
				reply.WriteString(p.Text)
			}
		}
		turn.Reply = reply.String()
		proposedBytes = acpTurnBytes(turn)
		proposed = &turn
	}
	total := entityBytes + memory.totalTurn
	if proposed != nil {
		total += proposedBytes - memory.turnBytes[proposed.ID]
	}
	if current, ok := s.runtimeTurn(chat.ID); ok {
		if _, inMemory := memory.turns[current.ID]; !inMemory && (proposed == nil || current.ID != proposed.ID) {
			total += acpTurnBytes(current)
		}
	}
	if total > acpMemoryBytes {
		return errors.New("ACP live history limit exceeded")
	}
	if proposed != nil {
		memory.setTurn(*proposed, proposedBytes)
		if current, ok := s.runtimeTurn(chat.ID); ok && current.ID == owner {
			s.setRuntimeTurn(chat.ID, *proposed)
		}
	}
	memory.entities[key] = acpMemoryEntity{part: part, owner: owner, bytes: partSize}
	memory.entityBytes = entityBytes
	memory.revision++
	memory.advanceView(chat.UpdatedAt)
	memory.trimTurns(owner)
	return nil
}

func (s *Store) readACPHistory(ctx context.Context, chat chatmodel.Session) (chatmodel.Session, error) {
	chat.Turns = []chatmodel.Turn{}
	chat.Transcript = chatmodel.Transcript{Parts: []chatmodel.Part{}, Source: "acp-native-unavailable", SourceID: chat.ID}
	chat.NativeHistory = &chatmodel.NativeHistorySource{SourceID: chat.ID, Status: "unavailable"}
	chat.History = &chatmodel.HistoryState{Error: "Native history is unavailable for this ACP profile"}
	return s.withACPTransient(ctx, chat)
}

func (s *Store) acpRuntimeTurn(chat string) (chatmodel.Turn, bool) {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	turn, ok := s.runtimeTurns[chat]
	if !ok {
		return chatmodel.Turn{}, false
	}
	return cloneACPTurn(turn), true
}

func (s *Store) withACPTransient(ctx context.Context, chat chatmodel.Session) (chatmodel.Session, error) {
	if err := ctx.Err(); err != nil {
		return chat, err
	}
	s.mu.Lock()
	var transient []chatmodel.Turn
	if memory := s.acpMemory[chat.ID]; memory != nil {
		chat.SnapshotUpdatedAt = memory.viewUpdatedAt
		for _, turn := range memory.turns {
			if memory.nativeViewed[turn.ID] && turn.Status != chatmodel.StatusRunning {
				continue
			}
			transient = append(transient, cloneACPTurn(turn))
		}
	}
	current, running := s.acpRuntimeTurn(chat.ID)
	if memory := s.acpMemory[chat.ID]; memory != nil && memory.nativeViewed[current.ID] && current.Status != chatmodel.StatusRunning {
		running = false
	}
	s.mu.Unlock()
	if running {
		found := false
		for i := range transient {
			if transient[i].ID == current.ID {
				transient[i] = current
				found = true
			}
		}
		if !found {
			transient = append(transient, current)
		}
	}
	sort.Slice(transient, func(i, j int) bool {
		if transient[i].StartedAt == transient[j].StartedAt {
			return transient[i].ID < transient[j].ID
		}
		return transient[i].StartedAt < transient[j].StartedAt
	})
	known := map[string]bool{}
	for _, turn := range chat.Turns {
		known[turn.ID] = true
	}
	for _, turn := range transient {
		if known[turn.ID] {
			continue
		}
		turn.PartStart = len(chat.Transcript.Parts)
		turn.InputEnd = turn.PartStart
		for i, part := range turn.Parts {
			if toolPart(part) {
				part.Tool = summarizeTool(part)
				turn.Parts[i] = part
			}
			chat.Transcript.Parts = append(chat.Transcript.Parts, part)
			if part.Role == "user" {
				turn.InputEnd = len(chat.Transcript.Parts)
			}
		}
		turn.ForkMode = ""
		turn.PartEnd = len(chat.Transcript.Parts)
		chat.Turns = append(chat.Turns, turn)
	}
	chat.Transcript.Captured = len(chat.Transcript.Parts)
	if err := s.attachTurnActions(ctx, &chat); err != nil {
		return chat, err
	}
	return s.projectNativePrompts(ctx, chat)
}

func acpMetadataState(state *chatmodel.AgentState, backend chatmodel.Backend) *chatmodel.AgentState {
	if state == nil {
		state = &chatmodel.AgentState{Status: "not_prepared", ConfigOptions: []chatmodel.AgentConfigOption{}}
	}
	copy := *state
	copy.PendingApproval = nil
	copy.Capabilities.HistoryBind = backend == chatmodel.BackendAntigravity
	copy.Capabilities.Commands = backend == chatmodel.BackendAntigravity
	if backend != chatmodel.BackendAntigravity {
		copy.Capabilities.Fork = false
		copy.Capabilities.ForkFromReply = false
	}
	return &copy
}

func migrateACPCommandsSchema(db *sql.DB) error {
	return execInTransaction(db, func(tx *sql.Tx) error {
		for _, column := range []struct{ name, definition string }{
			{"root_id", "TEXT NOT NULL DEFAULT ''"},
			{"generation", "TEXT NOT NULL DEFAULT ''"},
			{"revision", "INTEGER NOT NULL DEFAULT 0"},
		} {
			var exists bool
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('acp_chat_commands') WHERE name=?)`, column.name).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				if _, err := tx.Exec(`ALTER TABLE acp_chat_commands ADD COLUMN ` + column.name + ` ` + column.definition); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// 命令目录只接受 observer 的有序快照；同一来源的迟到版本不能覆盖新目录。
func saveACPCommandsTx(tx *sql.Tx, chatID, root, generation string, revision uint64, known bool, commands []chatmodel.SlashCommand) error {
	if commands == nil {
		commands = []chatmodel.SlashCommand{}
	}
	raw, err := json.Marshal(commands)
	if err != nil {
		return err
	}
	knownInt := 0
	if known {
		knownInt = 1
	}
	_, err = tx.Exec(`INSERT INTO acp_chat_commands(chat_id,known,commands,updated_at,root_id,generation,revision) VALUES(?,?,?,?,?,?,?) ON CONFLICT(chat_id) DO UPDATE SET known=excluded.known,commands=excluded.commands,updated_at=excluded.updated_at,root_id=excluded.root_id,generation=excluded.generation,revision=excluded.revision
		WHERE acp_chat_commands.generation<>excluded.generation OR acp_chat_commands.root_id<>excluded.root_id OR acp_chat_commands.revision<=excluded.revision`,
		chatID, knownInt, string(raw), time.Now().UnixMilli(), root, generation, revision)
	return err
}

// 公共修订号与受 revision 围栏保护的目录来自同一事务、同一来源。
// commands 是 saveACPCommandsTx 序列化的投影，与 ACPCommandsRevision 的哈希输入一致。
func acpCommandsRevisionTx(tx *sql.Tx, chatID, root, generation string) (string, error) {
	var known int
	var commands string
	err := tx.QueryRow(`SELECT known,commands FROM acp_chat_commands WHERE chat_id=? AND root_id=? AND generation=?`, chatID, root, generation).Scan(&known, &commands)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil || known == 0 {
		return "", err
	}
	sum := sha256.Sum256([]byte(commands))
	return fmt.Sprintf("%x", sum[:8]), nil
}

func (s *Store) acpCommands(chatID string) ([]chatmodel.SlashCommand, bool, error) {
	if chatID == "" {
		return nil, false, nil
	}
	var knownInt int
	var raw string
	err := s.db.QueryRow(`SELECT c.known,c.commands FROM acp_chat_commands c
		JOIN acp_chat_state a ON a.chat_id=c.chat_id AND a.root_id=c.root_id AND a.generation=c.generation
		JOIN sessions s ON s.id=c.chat_id AND s.native_session_id=c.root_id
		WHERE c.chat_id=?`, chatID).Scan(&knownInt, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var commands []chatmodel.SlashCommand
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &commands); err != nil {
			return nil, false, err
		}
	}
	if commands == nil {
		commands = []chatmodel.SlashCommand{}
	}
	return commands, knownInt != 0, nil
}

func mergeACPSlashCommands(native []chatmodel.SlashCommand, library []chatmodel.SlashCommand) []chatmodel.SlashCommand {
	if len(native) == 0 && len(library) == 0 {
		return []chatmodel.SlashCommand{}
	}
	out := make([]chatmodel.SlashCommand, 0, len(native)+len(library))
	seen := make(map[string]bool, len(native)+len(library))
	for _, cmd := range native {
		key := strings.ToLower(strings.TrimSpace(cmd.Name))
		if key == "" || seen[key] || agent.IsReservedACPSlashCommand(cmd.Name) {
			continue
		}
		seen[key] = true
		out = append(out, cmd)
	}
	for _, cmd := range library {
		key := strings.ToLower(strings.TrimSpace(cmd.Name))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, cmd)
	}
	return out
}

func (s *Store) setACPState(chatID, root string, state *chatmodel.AgentState) error {
	if root != "" && !acp.ValidSessionID(root) {
		return errors.New("invalid ACP session identity")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	chat, ok := s.getSession(chatID)
	if !ok || !chat.Backend.IsACP() {
		return os.ErrNotExist
	}
	state = acpMetadataState(state, chat.Backend)
	fingerprint := s.acpConfigFingerprint(chat)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var currentRoot, generation string
	if err = tx.QueryRow(`SELECT root_id,generation FROM acp_chat_state WHERE chat_id=?`, chatID).Scan(&currentRoot, &generation); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if root != "" {
		currentRoot = root
	}
	// Prepare／配置操作的旧快照不能回退 observer 已发布的公共命令修订号。
	state.CommandsRevision = ""
	if state.Capabilities.Commands {
		if state.CommandsRevision, err = acpCommandsRevisionTx(tx, chatID, currentRoot, generation); err != nil {
			return err
		}
	}
	body, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO acp_chat_state(chat_id,root_id,body) VALUES(?,?,?) ON CONFLICT(chat_id) DO UPDATE SET root_id=CASE WHEN excluded.root_id='' THEN root_id ELSE excluded.root_id END,body=excluded.body`, chatID, root, string(body)); err != nil {
		return err
	}
	if state.Connected && state.Status == "ready" {
		if err = recordACPConfigScope(tx, chatID, fingerprint, generation, state); err != nil {
			return err
		}
	}
	model, effort := acpLegacyChoices(chat.Backend, state)
	if _, err = tx.Exec(`UPDATE sessions SET native_session_path=CASE WHEN ?='' OR native_session_id=? THEN native_session_path ELSE '' END,native_session_id=CASE WHEN ?='' THEN native_session_id ELSE ? END,updated_at=?,model=?,reasoning_effort=? WHERE id=?`, root, root, root, root, nextSessionTime(chat.UpdatedAt), model, effort, chatID); err != nil {
		return err
	}
	return s.notify(tx.Commit(), changeNavigation)
}

var errACPGeneration = errors.New("ACP connection generation is obsolete")

func (s *Store) recordACPApproval(chat, generation, approval, user, kind, summary string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	created := time.Now().UnixMilli()
	result, err := tx.Exec(`INSERT INTO acp_approval_actions(chat_id,generation,approval_id,user_id,kind,summary,created_at) SELECT ?,?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM acp_chat_state WHERE chat_id=? AND generation=?)`, chat, generation, approval, user, kind, summary, created, chat, generation)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return errACPGeneration
	}
	if _, err = tx.Exec(`UPDATE sessions SET updated_at=MAX(updated_at+1,?) WHERE id=?`, created, chat); err != nil {
		return err
	}
	return s.notify(tx.Commit(), changeNavigation)
}
func (s *Store) saveACPEvent(observed agent.ACPChatEvent) error {
	if observed.Generation == "" || len(observed.Generation) > 256 || !acp.ValidSessionID(observed.RootSessionID) || !acp.ValidSessionID(observed.SessionID) {
		return errors.New("invalid ACP event identity")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	chat, ok := s.getSession(observed.ChatID)
	if !ok || !chat.Backend.IsACP() {
		return os.ErrNotExist
	}
	fingerprint := ""
	if observed.State != nil && observed.State.Connected && observed.State.Capabilities.Config && len(observed.State.ConfigOptions) > 0 {
		var scopedGeneration string
		if err := s.db.QueryRow(`SELECT generation FROM acp_config_scope WHERE chat_id=?`, chat.ID).Scan(&scopedGeneration); err != nil || scopedGeneration != observed.Generation {
			fingerprint = s.acpConfigFingerprint(chat)
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var generation, root, previous string
	err = tx.QueryRow(`SELECT generation,root_id,body FROM acp_chat_state WHERE chat_id=?`, chat.ID).Scan(&generation, &root, &previous)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if generation != observed.Generation {
		var seen bool
		if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM acp_generations WHERE chat_id=? AND generation=?)`, chat.ID, observed.Generation).Scan(&seen); err != nil {
			return err
		}
		if seen {
			return errACPGeneration
		}
		if _, err = tx.Exec(`INSERT INTO acp_generations VALUES(?,?)`, chat.ID, observed.Generation); err != nil {
			return err
		}
	} else if root != "" && root != observed.RootSessionID {
		// 同一连接的根身份固定，不能借更换 root 绕过旧代事件围栏。
		return errACPGeneration
	}
	if generation != observed.Generation || root != observed.RootSessionID {
		if err = saveACPCommandsTx(tx, chat.ID, observed.RootSessionID, observed.Generation, 0, false, nil); err != nil {
			return err
		}
	}
	var state *chatmodel.AgentState
	if observed.SessionID == observed.RootSessionID && observed.State != nil {
		state = agent.PublicAgentState(observed.State)
	}
	if state == nil && previous != "" {
		state = &chatmodel.AgentState{}
		if err = json.Unmarshal([]byte(previous), state); err != nil {
			return err
		}
	}
	state = acpMetadataState(state, chat.Backend)
	if observed.Event.Type == "acp_disconnected" {
		state.Connected = false
		state.Status = "disconnected"
	}
	if chat.Backend == chatmodel.BackendAntigravity && observed.SessionID == observed.RootSessionID && observed.State != nil {
		if err = saveACPCommandsTx(tx, chat.ID, observed.RootSessionID, observed.Generation, observed.State.Revision,
			observed.State.AvailableCommandsKnown, agent.ProjectACPAvailableCommands(observed.State.AvailableCommands)); err != nil {
			return err
		}
	}
	state.CommandsRevision = ""
	if state.Capabilities.Commands {
		if state.CommandsRevision, err = acpCommandsRevisionTx(tx, chat.ID, observed.RootSessionID, observed.Generation); err != nil {
			return err
		}
	}
	body, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO acp_chat_state(chat_id,root_id,generation,body) VALUES(?,?,?,?) ON CONFLICT(chat_id) DO UPDATE SET root_id=excluded.root_id,generation=excluded.generation,body=excluded.body`, chat.ID, observed.RootSessionID, observed.Generation, string(body)); err != nil {
		return err
	}
	if observed.SessionID == observed.RootSessionID && observed.State != nil {
		if err = recordACPConfigScope(tx, chat.ID, fingerprint, observed.Generation, state); err != nil {
			return err
		}
	}
	model, effort := acpLegacyChoices(chat.Backend, state)
	updatedAt := nextSessionTime(chat.UpdatedAt)
	if _, err = tx.Exec(`UPDATE sessions SET native_session_path=CASE WHEN native_session_id=? THEN native_session_path ELSE '' END,native_session_id=?,updated_at=?,model=?,reasoning_effort=? WHERE id=?`, observed.RootSessionID, observed.RootSessionID, updatedAt, model, effort, chat.ID); err != nil {
		return err
	}
	if err = recordAntigravityMessage(tx, chat, observed, s.acpMemory[chat.ID]); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if observed.Event.Type == "model" && observed.SessionID == observed.RootSessionID && observed.TurnID != "" && !observed.Replay {
		s.updateACPTurnModelLocked(chat.ID, observed.RootSessionID, observed.TurnID, observed.Event.Model, observed.Event.ReasoningEffort, updatedAt)
	}
	if err = s.saveACPPartLocked(chat, observed); err != nil {
		return err
	}
	s.changes.publish(changeNavigation)
	return nil
}

func (s *Store) updateACPTurnModelLocked(chatID, root, turnID, model, effort string, updatedAt int64) {
	changed := false
	if current, ok := s.runtimeTurn(chatID); ok && current.ID == turnID && (current.Model != model || current.ReasoningEffort != effort) {
		current = cloneACPTurn(current)
		current.Model, current.ReasoningEffort = model, effort
		s.setRuntimeTurn(chatID, current)
		changed = true
	}
	if memory := s.acpMemory[chatID]; memory != nil && (root == "" || memory.root == "" || memory.root == root) {
		if turn, ok := memory.turns[turnID]; ok && (turn.Model != model || turn.ReasoningEffort != effort) {
			turn = cloneACPTurn(turn)
			turn.Model, turn.ReasoningEffort = model, effort
			memory.setTurn(turn, acpTurnBytes(turn))
			changed = true
		}
		if changed {
			memory.revision++
			memory.advanceView(updatedAt)
		}
	}
}
func (s *Store) finishACPTurnLocked(chat chatmodel.Session, turnID string, result agent.AgentResult, runErr error, status chatmodel.SessionStatus, stoppedBy string) error {
	turn, ok := s.runtimeTurn(chat.ID)
	if !ok || turn.ID != turnID {
		return errTurnChanged
	}
	if turn.Status != chatmodel.StatusRunning {
		return nil
	}
	turn.Status, turn.FinishedAt = status, nextSessionTime(chat.UpdatedAt)
	turn.PendingApproval = nil
	turn.Model, turn.ReasoningEffort = result.Model, result.ReasoningEffort
	if runErr != nil {
		turn.Error = chatmodel.Clip(runErr.Error(), 8192)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if stoppedBy != "" {
		action, e := insertTurnAction(tx, chat.ID, turnID, stoppedBy, "stop", "", "")
		if e != nil {
			return e
		}
		turn.Actions = append(turn.Actions, action)
	}
	if err = saveACPTurnMetadata(tx, chat.ID, turn); err != nil {
		return err
	}
	root := chat.NativeSessionID
	if result.SessionID != "" {
		if !acp.ValidSessionID(result.SessionID) {
			return errors.New("invalid ACP session identity")
		}
		root = result.SessionID
	}
	if _, err = tx.Exec(`UPDATE sessions SET status=?,updated_at=?,native_session_path=CASE WHEN native_session_id=? THEN native_session_path ELSE '' END,native_session_id=?,model=?,reasoning_effort=? WHERE id=?`, status, turn.FinishedAt, root, root, turn.Model, turn.ReasoningEffort, chat.ID); err != nil {
		return err
	}
	if err = finishWorkRecoveryTurnTx(tx, chat.ID, turn.ID, turn.Status); err != nil {
		return err
	}
	if err = s.recordWorkMandateTurnEndTx(context.Background(), tx, chat.ID, turn.ID, string(turn.Status), workMandateTerminalCause(turn.Status, runErr, stoppedBy)); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.setRuntimeTurn(chat.ID, turn)
	memory := s.acpMemoryLocked(chat.ID, root)
	memory.setTurn(turn, acpTurnBytes(turn))
	memory.revision++
	memory.advanceView(turn.FinishedAt)
	memory.trimTurns(turn.ID)
	s.changes.publish(changeNavigation)
	return nil
}
