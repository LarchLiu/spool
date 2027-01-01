package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// prompt 前只记录原生步骤边界及文件身份；不保存输入或原生正文。
func (s *Store) captureAntigravityTurn(ctx context.Context, chatID, turnID string) error {
	chat, ok := s.getSession(chatID)
	if !ok {
		return sql.ErrNoRows
	}
	if chat.Backend != chatmodel.BackendAntigravity {
		return nil
	}
	var bound, hasFinishedTurn bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM antigravity_native_bindings WHERE chat_id=?), EXISTS(SELECT 1 FROM acp_turn_metadata WHERE chat_id=? AND status<>?)`, chatID, chatID, chatmodel.StatusRunning).Scan(&bound, &hasFinishedTurn); err != nil {
		return err
	}
	before := int64(-1)
	identity := ""
	resolved, source, err := s.resolveAntigravitySessionWithSource(ctx, chat)
	if err == nil && resolved.NativeSessionPath != "" {
		history, e := s.readAntigravityLocalWithSource(ctx, resolved, source)
		if e != nil {
			return e
		}
		before, identity = history.LastIndex, history.Identity
	} else if err != nil {
		// Prepare 可以先返回 ACP 身份，再创建原生记录；首轮前允许 .db 尚未写入摘要，
		// 但若已有结束回合仍停留在未索引 .db，则必须 fail-closed 避免以 before_step=-1 破坏步骤归属。
		if bound || chat.NativeSessionPath != "" || !errors.Is(err, agent.ErrAntigravityHistoryUnavailable) || hasFinishedTurn && errors.Is(err, agent.ErrAntigravityHistoryUnindexed) {
			return err
		}
	}
	if chat.NativeSessionID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.runtimeTurn(chatID)
	if !ok || current.ID != turnID || current.Status != chatmodel.StatusRunning {
		return errTurnChanged
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO acp_native_turns(chat_id,turn_id,native_id,identity,before_step) VALUES(?,?,?,?,?) ON CONFLICT(chat_id,turn_id) DO NOTHING`, chatID, turnID, chat.NativeSessionID, identity, before)
	if err == nil {
		memory := s.acpMemoryLocked(chatID, chat.NativeSessionID)
		memory.revision++
		memory.advanceView(chat.UpdatedAt)
	}
	return err
}

func antigravityMessageStep(id string) (int64, bool) {
	if !strings.HasPrefix(id, "step-") {
		return 0, false
	}
	step, err := strconv.ParseInt(strings.TrimPrefix(id, "step-"), 10, 64)
	return step, err == nil && step >= 0 && id == "step-"+strconv.FormatInt(step, 10)
}

// 只记录经过 observer 固定归属的 wire 身份，不把 Part.ID 当作原生身份。
func recordAntigravityMessage(tx *sql.Tx, chat chatmodel.Session, observed agent.ACPChatEvent, memory *acpMemoryHistory) error {
	part := observed.Event.Part
	if chat.Backend != chatmodel.BackendAntigravity || observed.Replay || observed.TurnID == "" || observed.SessionID != observed.RootSessionID || part == nil || part.Role != "assistant" || (part.Kind != "text" && part.Kind != "thinking") {
		return nil
	}
	step, valid := antigravityMessageStep(observed.EntityID)
	if !valid {
		return nil
	}
	if memory != nil && memory.root == observed.RootSessionID {
		key := observed.SessionID + "\x00" + observed.EntityID + "\x00" + part.Kind + "\x00" + part.Role
		if old, ok := memory.entities[key]; ok && old.owner != observed.TurnID {
			return nil
		}
	}
	var count int
	var exists bool
	if err := tx.QueryRow(`SELECT count(*),COALESCE(MAX(step=?),0) FROM acp_native_messages WHERE chat_id=? AND turn_id=?`, step, chat.ID, observed.TurnID).Scan(&count, &exists); err != nil {
		return err
	}
	if !exists && count >= acpMemoryEntities {
		return errors.New("ACP native message identity limit exceeded")
	}
	_, err := tx.Exec(`INSERT INTO acp_native_messages(chat_id,turn_id,native_id,generation,step)
		SELECT n.chat_id,n.turn_id,n.native_id,?,? FROM acp_native_turns n
		JOIN acp_turn_metadata m ON m.chat_id=n.chat_id AND m.id=n.turn_id
		WHERE n.chat_id=? AND n.turn_id=? AND n.native_id=? AND n.before_step<? AND m.status=?
		ON CONFLICT(chat_id,turn_id,step) DO NOTHING`, observed.Generation, step, chat.ID, observed.TurnID, observed.RootSessionID, step, chatmodel.StatusRunning)
	return err
}

type acpNativeTurn struct {
	id, native, identity   string
	before, step           int64
	status                 chatmodel.SessionStatus
	model, reasoningEffort string
	user, kind             string
	steps                  []int64
}

type antigravityNativeViewKey struct{}

func (s *Store) antigravityReadStamp(chat string) (uint64, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var revision uint64
	if memory := s.acpMemory[chat]; memory != nil {
		revision = memory.revision
	}
	var generation string
	err := s.db.QueryRow(`SELECT generation FROM acp_chat_state WHERE chat_id=?`, chat).Scan(&generation)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return revision, generation, err
}

func (s *Store) antigravityTurnRecords(ctx context.Context, chat string) ([]acpNativeTurn, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT n.turn_id,n.native_id,n.identity,n.before_step,n.turn_step,m.status,m.model,m.reasoning_effort,COALESCE(a.user_id,''),COALESCE(a.actor_kind,''),e.step FROM acp_native_turns n JOIN acp_turn_metadata m ON m.chat_id=n.chat_id AND m.id=n.turn_id LEFT JOIN turn_actors a ON a.session_id=n.chat_id AND a.turn_id=n.turn_id LEFT JOIN acp_native_messages e ON e.chat_id=n.chat_id AND e.turn_id=n.turn_id AND e.native_id=n.native_id WHERE n.chat_id=? ORDER BY m.started_at,n.turn_id,e.step`, chat)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []acpNativeTurn
	for rows.Next() {
		var value acpNativeTurn
		var step sql.NullInt64
		if err = rows.Scan(&value.id, &value.native, &value.identity, &value.before, &value.step, &value.status, &value.model, &value.reasoningEffort, &value.user, &value.kind, &step); err != nil {
			return nil, err
		}
		if len(records) == 0 || records[len(records)-1].id != value.id {
			records = append(records, value)
		}
		if step.Valid {
			records[len(records)-1].steps = append(records[len(records)-1].steps, step.Int64)
		}
	}
	return records, rows.Err()
}

func antigravityBindingTurns(value acpNativeTurn, history antigravityHistorySnapshot, claims map[int64]int) ([]string, bool) {
	if value.native != history.SessionID || (!history.MatchesIdentity(value.identity) && !(value.identity == "" && value.before == -1)) || len(value.steps) == 0 {
		return nil, false
	}
	var ids []string
	for _, index := range value.steps {
		step, ok := history.Steps[index]
		user, hasUser := history.TurnSteps[step.TurnID]
		if !ok || step.TurnID == "" || index <= value.before || claims[index] != 1 || !hasUser || user <= value.before {
			return nil, false
		}
		if !slices.Contains(ids, step.TurnID) {
			ids = append(ids, step.TurnID)
		}
	}
	return ids, true
}

func antigravityBindingTurn(value acpNativeTurn, history antigravityHistorySnapshot, claims map[int64]int) (string, bool) {
	ids, ok := antigravityBindingTurns(value, history, claims)
	if !ok {
		return "", false
	}
	return ids[0], true
}

// 合并的每个原生回合都必须有 observer 验证的消息身份；不能仅按范围吞入外部 CLI 回合。
func groupAntigravityPromptTurns(history antigravityHistorySnapshot, records []acpNativeTurn, claims map[int64]int) []chatmodel.Turn {
	var groups [][]string
	counts := map[string]int{}
	for _, record := range records {
		if ids, ok := antigravityBindingTurns(record, history, claims); ok && len(ids) > 1 {
			groups = append(groups, ids)
			for _, id := range ids {
				counts[id]++
			}
		}
	}
	ownerByNative := map[string]string{}
	for _, ids := range groups {
		if slices.ContainsFunc(ids, func(id string) bool { return counts[id] != 1 }) {
			continue
		}
		for _, id := range ids {
			ownerByNative[id] = ids[0]
		}
	}
	if len(ownerByNative) == 0 {
		return history.Turns
	}
	var out []chatmodel.Turn
	for _, turn := range history.Turns {
		owner := ownerByNative[turn.ID]
		if owner == "" {
			out = append(out, turn)
			continue
		}
		if turn.NativeTurnID == "" {
			turn.NativeTurnID = turn.ID
		}
		if !slices.Contains(turn.NativeTurnIDs, turn.NativeTurnID) {
			turn.NativeTurnIDs = append(slices.Clone(turn.NativeTurnIDs), turn.NativeTurnID)
		}
		if len(out) > 0 && out[len(out)-1].ID == owner {
			last := &out[len(out)-1]
			last.Parts = append(slices.Clone(last.Parts), turn.Parts...)
			last.NativeTurnIDs = append(slices.Clone(last.NativeTurnIDs), turn.NativeTurnIDs...)
			last.Status, last.FinishedAt, last.Error = turn.Status, turn.FinishedAt, turn.Error
			last.ForkMode, last.ForkMessageID = turn.ForkMode, turn.ForkMessageID
			populateTurnContent(last)
		} else {
			turn.ID = owner
			out = append(out, turn)
		}
	}
	return out
}

// 内容只用于已绑定回合的落盘覆盖检查，不用于猜测归属。
func antigravityNativeCovers(native, live chatmodel.Turn, memory *acpMemoryHistory, history antigravityHistorySnapshot) bool {
	if !strings.HasPrefix(native.Reply, live.Reply) || !nativeOutputCovers(native.Parts, live.Parts) {
		return false
	}
	if memory == nil {
		return true
	}
	for key, entity := range memory.entities {
		if entity.owner != live.ID || !strings.HasPrefix(key, history.SessionID+"\x00") || entity.part.Role != "assistant" || (entity.part.Kind != "text" && entity.part.Kind != "thinking") {
			continue
		}
		fields := strings.SplitN(key, "\x00", 4)
		index, ok := antigravityMessageStep(fields[1])
		if !ok {
			continue
		}
		step, ok := history.Steps[index]
		if !ok || step.TurnID != native.ID && !slices.Contains(native.NativeTurnIDs, step.TurnID) {
			return false
		}
		var text strings.Builder
		for _, part := range step.Parts {
			if part.Kind == entity.part.Kind && part.Role == entity.part.Role {
				text.WriteString(part.Text)
			}
		}
		if !strings.HasPrefix(text.String(), entity.part.Text) {
			return false
		}
	}
	return true
}

func (s *Store) reconcileAntigravityTransient(ctx context.Context, chat chatmodel.Session, history antigravityHistorySnapshot) (chatmodel.Session, bool, error) {
	s.mu.Lock()
	latest, ok := s.getSession(chat.ID)
	if !ok || latest.Backend != chat.Backend || latest.NativeSessionID != chat.NativeSessionID || latest.NativeSessionPath != chat.NativeSessionPath || latest.ProjectID != chat.ProjectID {
		s.mu.Unlock()
		return chat, false, errAntigravitySourceChanged
	}
	records, err := s.antigravityTurnRecords(ctx, chat.ID)
	if err != nil {
		s.mu.Unlock()
		return chat, false, err
	}
	claims := map[int64]int{}
	for _, value := range records {
		if value.native == history.SessionID && (history.MatchesIdentity(value.identity) || value.identity == "" && value.before == -1) {
			for _, step := range value.steps {
				claims[step]++
			}
		}
	}
	candidates := map[string]acpNativeTurn{}
	counts := map[string]int{}
	for _, value := range records {
		if id, ok := antigravityBindingTurn(value, history, claims); ok {
			candidates[id] = value
			counts[id]++
		}
	}
	chat.Turns = groupAntigravityPromptTurns(history, records, claims)
	memory := s.acpMemory[chat.ID]
	current, hasCurrent := s.runtimeTurn(chat.ID)
	var generation string
	err = s.db.QueryRowContext(ctx, `SELECT generation FROM acp_chat_state WHERE chat_id=?`, chat.ID).Scan(&generation)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.mu.Unlock()
		return chat, false, err
	}
	stable := generation == history.liveGeneration && (memory == nil && history.liveRevision == 0 || memory != nil && memory.revision == history.liveRevision)
	nativeView, _ := ctx.Value(antigravityNativeViewKey{}).(bool)
	nativeView = nativeView && stable && history.Status == "complete" && chat.Status != chatmodel.StatusRunning && (!hasCurrent || current.Status != chatmodel.StatusRunning)
	if len(chat.Turns) > 0 && chat.Turns[len(chat.Turns)-1].Status == chatmodel.StatusInterrupted {
		nativeView = false
	}
	if nativeView && memory != nil {
		if memory.nativeViewed == nil {
			memory.nativeViewed = map[string]bool{}
		}
		changed := false
		for _, value := range records {
			if turn, ok := memory.turns[value.id]; ok && turn.Status != chatmodel.StatusRunning && !memory.nativeViewed[value.id] {
				memory.nativeViewed[value.id] = true
				changed = true
			}
		}
		if changed {
			memory.viewUpdatedAt = nextSessionTime(max(latest.UpdatedAt, memory.viewUpdatedAt))
		}
		// 视图选择也使并行的旧读取失效，但不销毁未经确认的正文。
		memory.revision++
	}
	viewed := func(id string) bool { return memory != nil && memory.nativeViewed[id] }
	bindings := map[string]acpNativeTurn{}
	pending := false
	for id, value := range candidates {
		if !stable || counts[id] != 1 {
			continue
		}
		step := history.TurnSteps[id]
		if value.step != step || value.identity == "" {
			nextIdentity := value.identity
			if nextIdentity == "" {
				nextIdentity = history.Identity
			}
			_, err = s.db.ExecContext(ctx, `UPDATE acp_native_turns SET turn_step=?,identity=? WHERE chat_id=? AND turn_id=? AND native_id=? AND identity=? AND before_step=?`, step, nextIdentity, chat.ID, value.id, history.SessionID, value.identity, value.before)
			if err != nil {
				s.mu.Unlock()
				return chat, false, err
			}
		}
		bindings[id] = value
	}
	liveTurn := func(id string) (chatmodel.Turn, bool) {
		if hasCurrent && current.ID == id {
			return current, true
		}
		if memory != nil {
			turn, ok := memory.turns[id]
			return turn, ok
		}
		return chatmodel.Turn{}, false
	}
	ready := map[string]bool{}
	for _, turn := range chat.Turns {
		if binding, ok := bindings[turn.ID]; ok {
			overlay, live := liveTurn(binding.id)
			terminal := turn.Status == chatmodel.StatusCompleted || turn.Status == chatmodel.StatusStopped || turn.Status == chatmodel.StatusFailed
			ready[binding.id] = live && history.Status == "complete" && terminal && overlay.Status != chatmodel.StatusRunning && antigravityNativeCovers(turn, overlay, memory, history)
		}
	}
	// 较早的未确认回合仍占据实时批次时，不能释放之后会被分界隐藏的正文。
	var blockedBefore int64
	blocked := false
	for _, value := range records {
		if _, live := liveTurn(value.id); live && !viewed(value.id) && !ready[value.id] && value.native == history.SessionID && (history.MatchesIdentity(value.identity) || value.identity == "" && value.before == -1) {
			if !blocked || value.before < blockedBefore {
				blockedBefore, blocked = value.before, true
			}
		}
	}
	kept := make([]chatmodel.Turn, 0, len(chat.Turns))
	for _, turn := range chat.Turns {
		binding, found := bindings[turn.ID]
		if !found {
			kept = append(kept, turn)
			continue
		}
		overlay, live := liveTurn(binding.id)
		committed := ready[binding.id] && (!blocked || history.TurnStarts[turn.ID] <= blockedBefore)
		if live && !committed && !viewed(binding.id) {
			pending = pending || !ready[binding.id]
			if !nativeView {
				continue
			}
		}
		turn.ID, turn.UserID = binding.id, binding.user
		if binding.kind == "bot" {
			turn.UserID = chatmodel.SpoolBotID
		}
		if turn.Model == "" {
			turn.Model = binding.model
		}
		if turn.ReasoningEffort == "" {
			turn.ReasoningEffort = binding.reasoningEffort
		}
		if live && committed {
			turn.Status, turn.FinishedAt = overlay.Status, overlay.FinishedAt
			if overlay.Model != "" {
				turn.Model = overlay.Model
			}
			if overlay.ReasoningEffort != "" {
				turn.ReasoningEffort = overlay.ReasoningEffort
			}
			if memory != nil {
				if !viewed(binding.id) {
					memory.viewUpdatedAt = nextSessionTime(max(latest.UpdatedAt, memory.viewUpdatedAt))
				}
				memory.forgetTurn(binding.id)
			}
			s.runtimeMu.Lock()
			if value, ok := s.runtimeTurns[chat.ID]; ok && value.ID == binding.id && value.Status != chatmodel.StatusRunning {
				delete(s.runtimeTurns, chat.ID)
			}
			s.runtimeMu.Unlock()
		}
		kept = append(kept, turn)
	}
	// baseline 只决定互斥展示。它不证明外部 CLI 记录属于某位操作者。
	var boundary acpNativeTurn
	hasBoundary := false
	for _, value := range records {
		live := false
		if memory != nil {
			_, live = memory.turns[value.id]
		}
		live = live || hasCurrent && current.ID == value.id && current.Status == chatmodel.StatusRunning
		if !live || viewed(value.id) || value.native != history.SessionID || !history.MatchesIdentity(value.identity) && !(value.identity == "" && value.before == -1) {
			continue
		}
		if len(value.steps) > 0 && !ready[value.id] {
			pending = true
		}
		if !hasBoundary || value.before < boundary.before {
			boundary, hasBoundary = value, true
		}
	}
	if hasBoundary && !nativeView {
		filtered := kept[:0]
		for _, turn := range kept {
			original := turn.ID
			for id, binding := range bindings {
				if binding.id == turn.ID {
					original = id
					break
				}
			}
			if start, ok := history.TurnStarts[original]; ok && start <= boundary.before {
				filtered = append(filtered, turn)
			}
		}
		kept = filtered
		sum := sha256.Sum256([]byte(chat.ID + "\x00" + history.SessionID + "\x00" + history.Identity + "\x00live\x00" + boundary.id + "\x00" + history.resourcesRevision))
		chat.Transcript.Source, chat.Transcript.SourceID = "acp-spool", fmt.Sprintf("%x", sum[:16])
	}
	if stable && memory != nil {
		chat.SnapshotUpdatedAt = memory.viewUpdatedAt
	}
	s.mu.Unlock()
	chat.Turns = kept
	prompts, projectErr := nativePrompts(ctx, s.db, chat.ID)
	if projectErr != nil {
		return chat, false, projectErr
	}
	if len(prompts) > 0 {
		matched := map[string]bool{}
		for i := range chat.Turns {
			projectContinuationInputs(&chat.Turns[i], prompts, matched)
		}
	}
	chat, err = s.projectWorkAcceptanceHandoffs(ctx, chat)
	if err != nil {
		return chat, false, err
	}
	chat, err = s.projectWorkProgressHandoffs(ctx, chat)
	if err != nil {
		return chat, false, err
	}
	indexChatTranscript(&chat, false)
	if pending && !nativeView && chat.NativeHistory != nil && chat.NativeHistory.Status == "complete" {
		chat.NativeHistory.Status = "pending"
	}
	if nativeView {
		if err = s.attachTurnActions(ctx, &chat); err != nil {
			return chat, false, err
		}
	}
	return chat, nativeView, nil
}
