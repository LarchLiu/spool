package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// DSH 使用通用 AgentConfig 契约，协议、会话状态和历史由原生适配器管理。
type dshHostRunner interface {
	DSHPrepare(context.Context, agent.AgentRequest) (*chatmodel.AgentState, error)
	DSHConfigure(context.Context, agent.AgentRequest) (*chatmodel.AgentState, error)
	DSHSnapshot(string) *chatmodel.AgentState
	DSHHistory(context.Context, string) (agent.DSHHistory, error)
	DSHConfigCatalog(context.Context, string, ...chatmodel.AgentConfigSettings) ([]chatmodel.AgentConfigOption, error)
}

func (s *Store) dshRunner() dshHostRunner {
	s.dshMu.RLock()
	defer s.dshMu.RUnlock()
	return s.dshHost
}

func (s *Store) agentEnabled(backend chatmodel.Backend) bool {
	infos, err := s.Agents()
	if err != nil {
		return false
	}
	for _, info := range infos {
		if info.Backend == backend {
			return info.Enabled && info.Installed
		}
	}
	return false
}

func (r *Registry) refreshDSH(ctx context.Context, info AgentInfo) error {
	info.CheckedAt = time.Now().UnixMilli()
	info.Error, info.DiscoveryState = "", "not_installed"
	info.Capabilities = &chatmodel.AgentCapabilities{}
	runner := agent.NewDSHRunner()
	defer runner.Close()
	runner.ConfigureDSH(info.Executable, "")
	path, err := runner.Binary()
	info.Installed, info.ResolvedPath = err == nil, path
	if err == nil {
		info.DiscoveryState = "installed"
		info.Version, err = runner.Version(ctx)
	}
	// Catalog discovery may start the host; a disabled profile never does.
	if err == nil && info.Enabled {
		var catalog chatmodel.CodexCatalog
		shared, ok := r.store.dshRunner().(interface {
			DSHCatalog(context.Context) (chatmodel.CodexCatalog, error)
		})
		if !ok {
			return r.saveDSHDiscovery(info)
		}
		catalog, err = shared.DSHCatalog(ctx)
		if err == nil {
			info.Catalog = catalog
			info.DiscoveryState = "ready"
			info.LastSuccessAt = time.Now().UnixMilli()
			capabilities := dshSessionCapabilitiesFor(r.store.dshMCPBridgeEnabled())
			info.Capabilities = &capabilities
		}
	}
	if err != nil {
		info.Error = "DeepSeek Harness discovery is unavailable"
		if info.Installed {
			info.DiscoveryState = "unavailable"
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return r.saveDSHDiscovery(info)
}
func (r *Registry) saveDSHDiscovery(info AgentInfo) error {
	r.store.agentMu.Lock()
	defer r.store.agentMu.Unlock()
	latest, err := r.store.Agents()
	if err != nil {
		return err
	}
	for _, current := range latest {
		if current.Backend == info.Backend && current.Enabled == info.Enabled && current.Executable == info.Executable {
			return r.store.saveAgent(info)
		}
	}
	return nil
}

func dshSessionCapabilities() chatmodel.AgentCapabilities {
	return dshSessionCapabilitiesFor(false)
}

// An unknown native delivery remains visible after the Run stops. It is not
// placed in the editable Spool queue, and never becomes input to a later Run.
// Called from snapshotForViewer while liveMu is held, after the live overlay.
func (a *App) withDSHPendingSteeringLocked(chat chatmodel.Session) chatmodel.Session {
	state := a.steering[chat.ID]
	if chat.Backend != chatmodel.BackendDSH || chat.Status == chatmodel.StatusRunning || state == nil || !state.evidenceOnly || len(state.pending) == 0 {
		return chat
	}
	// A later authoritative history read can resolve a delivery whose original
	// follow/HTTP connection failed. Match the durable request/input identity.
	for _, part := range chat.Transcript.Parts {
		if part.Role != "user" || part.NativeInputID == "" {
			continue
		}
		pending := false
		for _, input := range state.pending {
			pending = pending || input.id == part.InputID
		}
		if !pending {
			continue
		}
		if part.ClientMessageID != "spool-steer-"+part.InputID {
			// Voice hydration restores the original client correlation. Its
			// consumed actor still carries the proven native item identity.
			var native string
			if err := a.store.db.QueryRow("SELECT native_input_id FROM turn_input_actors WHERE session_id=? AND input_id=? AND consumed=1", chat.ID, part.InputID).Scan(&native); err != nil || native != part.NativeInputID {
				continue
			}
		}
		turn := chatmodel.Turn{ID: state.turn, NativeTurnID: state.nativeTurn}
		if _, err := a.settleSteeringLocked(chat.ID, &turn, part.InputID, part.NativeInputID, true, part.NativeTurnID); err != nil {
			log.Printf("chat %s: reconcile DSH steering: %v", chat.ID, err)
		}
	}
	if len(state.pending) == 0 {
		delete(a.steering, chat.ID)
		return chat
	}
	turns := append([]chatmodel.Turn(nil), chat.Turns...)
	parts := []chatmodel.Part{}
	found := false
	for i := range turns {
		turn := &turns[i]
		inputCount := turn.InputEnd - turn.PartStart
		content := ownedParts(turn.Parts)
		if turn.ID == state.turn || state.nativeTurn != "" && turn.NativeTurnID == state.nativeTurn {
			at := len(content)
			for _, steer := range state.pending {
				content = appendSteering(content, steer.parts, turn.StartedAt)
			}
			for j := at; j < len(content); j++ {
				content[j].Pending = true
			}
			found = true
		}
		turn.PartStart = len(parts)
		turn.InputEnd = turn.PartStart + inputCount
		turn.Parts = content
		parts = append(parts, content...)
		turn.PartEnd = len(parts)
	}
	if !found {
		// A presentation anchor owns no native work and is never replayable.
		anchor := chatmodel.Turn{ID: state.turn, Backend: chatmodel.BackendDSH, Status: chatmodel.StatusInterrupted, PartStart: len(parts), InputEnd: len(parts)}
		for _, steer := range state.pending {
			anchor.Parts = appendSteering(anchor.Parts, steer.parts, 0)
		}
		for i := range anchor.Parts {
			anchor.Parts[i].Pending = true
		}
		parts = append(parts, anchor.Parts...)
		anchor.PartEnd = len(parts)
		turns = append(turns, anchor)
	}
	chat.Turns = turns
	chat.Transcript.Parts = parts
	chat.Transcript.Captured = len(parts)
	return chat
}

// Recover actor/voice acknowledgement after a disconnect or crash using the
// native request identity. No body comparison or unconsumed-input replay.
func (s *Store) reconcileDSHSteeringActors(chat chatmodel.Session) error {
	rows, err := s.db.Query(`SELECT i.input_id FROM turn_input_actors i
	 JOIN turn_actors t ON t.session_id=i.session_id AND t.turn_id=i.turn_id
	 WHERE i.session_id=? AND i.consumed=0 AND (t.native_session_id=? OR t.native_session_id='' AND i.dsh_wiki_digest='')`, chat.ID, chat.NativeSessionID)
	if err != nil {
		return err
	}
	pending := map[string]bool{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		pending[id] = true
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return err
	}
	for _, part := range chat.Transcript.Parts {
		if !pending[part.InputID] || part.Role != "user" || part.NativeInputID == "" || part.ClientMessageID != "spool-steer-"+part.InputID {
			continue
		}
		if err = s.settleInputActor(chat.ID, part.InputID, part.NativeInputID, true, 0); err != nil {
			return err
		}
		s.settleVoiceInput(chat.ID, part.InputID, part.NativeInputID, 0)
		delete(pending, part.InputID)
	}
	return nil
}

// A DSH completion has an exact set of native owners, rather than a guessed
// number of trailing turns. Native history wins as soon as those owners close.
func mergeDSHCompletedTurns(chat chatmodel.Session, finished completedTurn) (chatmodel.Session, bool) {
	if dshCompletionInvalidated(chat, finished) {
		return chat, false
	}
	owned := map[string]bool{}
	for _, id := range finished.turn.NativeTurnIDs {
		owned[id] = true
	}
	closed := 0
	var nativeParts []chatmodel.Part
	var nativeReply string
	first := -1
	for i, turn := range chat.Turns {
		if !owned[turn.NativeTurnID] {
			continue
		}
		if first < 0 {
			first = i
		}
		nativeParts = append(nativeParts, turn.Parts...)
		nativeReply += turn.Reply
		if turn.Status != chatmodel.StatusRunning && turn.FinishedAt > 0 {
			closed++
		}
	}
	if first < 0 {
		// Absence alone proves neither compaction nor consumption. Keep the
		// bounded bridge without inserting unanchored text into this snapshot.
		return chat, true
	}
	if closed == len(owned) && dshCompletedCovered(nativeParts, nativeReply, finished.turn) {
		return chat, false
	}
	turns := []chatmodel.Turn{}
	parts := []chatmodel.Part{}
	for i, native := range chat.Turns {
		if owned[native.NativeTurnID] && i != first {
			continue
		}
		turn := native
		if i == first {
			turn = finished.turn
		}
		inputs := max(0, min(turn.InputEnd-turn.PartStart, len(turn.Parts)))
		turn.PartStart, turn.InputEnd = len(parts), len(parts)+inputs
		turn.Parts = ownedParts(turn.Parts)
		parts = append(parts, turn.Parts...)
		turn.PartEnd = len(parts)
		turns = append(turns, turn)
	}
	chat.Turns, chat.Transcript.Parts = turns, parts
	chat.Transcript.Captured = len(parts)
	return chat, true
}

func (s *Store) setDSHArchivedMetadata(chat *chatmodel.Session) {
	if chat.Backend != chatmodel.BackendDSH {
		return
	}
	chat.Archived = nil
	if chat.NativeSessionID == "" {
		archived := false
		chat.Archived = &archived
		return
	}
	if s.checkDSHBinding(*chat) != nil {
		return
	}
	s.nativeMu.RLock()
	native, known := s.nativeSessions[string(chat.Backend)+":"+chat.NativeSessionID]
	s.nativeMu.RUnlock()
	if known {
		archived := native.Archived
		chat.Archived = &archived
	}
}

func dshNativeID(value string) bool {
	return value != "" && len(value) <= 4096 && utf8.ValidString(value) && !strings.ContainsAny(value, "\x00\r\n")
}
func validNativeID(backend chatmodel.Backend, value string) bool {
	if backend == chatmodel.BackendDSH {
		return dshNativeID(value)
	}
	return chatmodel.ValidID(value)
}

// Bind the effective default environment without changing it or exposing paths.
func (s *Store) recordDSHBinding(tx *sql.Tx, chat chatmodel.Session) error {
	if chat.Backend != chatmodel.BackendDSH {
		return nil
	}
	source := s.dshSourceEnvironment()
	_, err := tx.Exec(`INSERT INTO dsh_chat_bindings(chat_id,source) VALUES(?,?) ON CONFLICT(chat_id) DO NOTHING`, chat.ID, source)
	return err
}
func (s *Store) dshSourceEnvironment() string {
	// The stable home is the native storage identity; launcher upgrades preserve it.
	home := os.Getenv("DSH_HOME")
	if strings.TrimSpace(home) == "" {
		if user, err := os.UserHomeDir(); err == nil {
			home = filepath.Join(user, ".dsh")
		}
	}
	home, _ = filepath.Abs(home)
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	sum := sha256.Sum256([]byte(home))
	return fmt.Sprintf("%x", sum[:])
}
func (s *Store) checkDSHBinding(chat chatmodel.Session) error {
	if chat.Backend != chatmodel.BackendDSH || chat.NativeSessionID == "" {
		return nil
	}
	var source string
	if err := s.db.QueryRow(`SELECT source FROM dsh_chat_bindings WHERE chat_id=?`, chat.ID).Scan(&source); err != nil || source != s.dshSourceEnvironment() {
		return errors.New("DeepSeek Harness native source changed or is unavailable")
	}
	return nil
}

func dshWikiInputDigest(body string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
}

func dshWikiScopeInputDigest(scope *dshWikiQuestionScope) (string, error) {
	body, err := json.Marshal(struct {
		Question string          `json:"question"`
		Snapshot json.RawMessage `json:"snapshot"`
	}{scope.question, scope.evidence})
	if err != nil {
		return "", err
	}
	return dshWikiInputDigest(string(body)), nil
}

// Record only the trusted host request identity, never a copy of the snapshot.
// Ordinary/native-local input cannot create this marker from its JSON shape.
func (s *Store) recordDSHWikiTurnInput(ctx context.Context, chat chatmodel.Session, turnID, body string) error {
	scope, _ := ctx.Value(dshWikiQuestionKey{}).(*dshWikiQuestionScope)
	if chat.Backend != chatmodel.BackendDSH || chat.LocalSession || chat.ProjectPlugin != "wiki" || scope == nil || scope.project != chat.ProjectID || turnID == "" {
		return errors.New("DeepSeek Harness Wiki input identity is unavailable")
	}
	digest, err := dshWikiScopeInputDigest(scope)
	if err != nil {
		return err
	}
	if digest != dshWikiInputDigest(body) {
		return errors.New("DeepSeek Harness Wiki input changed")
	}
	current, exists := s.getSession(chat.ID)
	if !exists || current.Backend != chat.Backend || current.ProjectPlugin != chat.ProjectPlugin || current.ProjectID != scope.project || current.LocalSession || chat.NativeSessionID != "" && current.NativeSessionID != chat.NativeSessionID {
		return errors.New("DeepSeek Harness Wiki conversation changed")
	}
	result, err := s.db.ExecContext(ctx, `UPDATE turn_actors SET dsh_wiki_digest=? WHERE session_id=? AND turn_id=? AND native_session_id IN ('',?) AND dsh_wiki_digest IN ('',?)`, digest, chat.ID, turnID, current.NativeSessionID, digest)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count != 1 {
		err = errors.New("DeepSeek Harness Wiki turn identity changed")
	}
	return err
}

type dshWikiHistoryInput struct {
	id, native, turn, digest, user string
	root                           bool
}

// JSON is decoded only after matching a host-marked actor, native session,
// request/item identity and the full input digest. Keep the provider history
// unchanged; this is exclusively a per-chat presentation projection.
func (s *Store) restoreDSHWikiHistory(chat *chatmodel.Session) error {
	if chat.Backend != chatmodel.BackendDSH || chat.ProjectPlugin != "wiki" || chat.LocalSession || chat.NativeSessionID == "" {
		return nil
	}
	rows, err := s.db.Query(`SELECT turn_id,'',native_turn_id,dsh_wiki_digest,COALESCE(user_id,''),1,'' FROM turn_actors
	 WHERE session_id=?1 AND native_session_id=?2 AND dsh_wiki_digest<>''
	 UNION ALL SELECT i.input_id,i.native_input_id,'',i.dsh_wiki_digest,i.user_id,0,COALESCE(r.client_message_id,'')
	 FROM turn_input_actors i JOIN turn_actors t ON t.session_id=i.session_id AND t.turn_id=i.turn_id
	 LEFT JOIN voice_submission_receipts r ON r.target_chat_id=i.session_id AND r.user_id=i.user_id AND r.turn_id=?3||i.input_id
	 WHERE i.session_id=?1 AND t.native_session_id=?2 AND i.consumed=1 AND i.native_input_id<>'' AND i.dsh_wiki_digest<>''`, chat.ID, chat.NativeSessionID, dshSteerReceiptPrefix)
	if err != nil {
		return err
	}
	inputs := map[string]*dshWikiHistoryInput{}
	add := func(request string, value dshWikiHistoryInput) {
		if prior, exists := inputs[request]; exists && (prior == nil || *prior != value) {
			inputs[request] = nil
		} else {
			inputs[request] = &value
		}
	}
	for rows.Next() {
		var value dshWikiHistoryInput
		var client string
		if err = rows.Scan(&value.id, &value.native, &value.turn, &value.digest, &value.user, &value.root, &client); err != nil {
			break
		}
		request := "spool-steer-" + value.id
		if value.root {
			request = "spool-" + value.id
		}
		add(request, value)
		if client != "" && !value.root {
			add(client, value)
		}
	}
	if err == nil {
		err = rows.Err()
	}
	_ = rows.Close()
	if err != nil {
		return err
	}
	// A copied/spoofed request identity must not claim the genuine input. Even
	// exact duplicate bodies are ambiguous unless there is one native item.
	type candidate struct {
		at    int
		input dshWikiHistoryInput
	}
	var candidates []candidate
	counts := map[string]int{}
	for _, turn := range chat.Turns {
		for _, span := range inputRanges(chat.Transcript.Parts[turn.PartStart:turn.PartEnd]) {
			at := turn.PartStart + span[0]
			part := chat.Transcript.Parts[at]
			value := inputs[part.ClientMessageID]
			if value == nil || span[1]-span[0] != 1 || part.Kind != "text" || part.Cut != 0 || part.NativeInputID == "" || part.NativeTurnID != turn.NativeTurnID || dshWikiInputDigest(part.Text) != value.digest {
				continue
			}
			if value.root {
				if part.InputID != part.NativeInputID || turn.NativePromptID != part.NativeInputID || value.turn != "" && value.turn != part.NativeTurnID {
					continue
				}
			} else if part.InputID != value.id || part.NativeInputID != value.native {
				continue
			}
			candidates = append(candidates, candidate{at, *value})
			counts[value.id]++
		}
	}
	for _, candidate := range candidates {
		if counts[candidate.input.id] != 1 {
			continue
		}
		part := &chat.Transcript.Parts[candidate.at]
		var body struct {
			Question string `json:"question"`
		}
		if json.Unmarshal([]byte(part.Text), &body) == nil {
			part.Text, part.UserID = body.Question, candidate.input.user
		}
	}
	for i := range chat.Turns {
		turn := &chat.Turns[i]
		turn.Parts = chat.Transcript.Parts[turn.PartStart:turn.PartEnd]
		populateTurnContent(turn)
	}
	return nil
}

// 离线运行器快照不能覆盖已核验的历史配置，也不能令只读来源获得控制能力。
func dshSnapshotWithHistory(chat chatmodel.Session, state *chatmodel.AgentState, capabilities chatmodel.AgentCapabilities) *chatmodel.AgentState {
	if state == nil {
		state = &chatmodel.AgentState{Status: "not_prepared", Capabilities: capabilities, ConfigOptions: []chatmodel.AgentConfigOption{}}
	}
	if !state.Connected && chat.AgentState != nil && len(chat.AgentState.ConfigOptions) > 0 {
		retained := *state
		retained.ConfigOptions = chat.AgentState.ConfigOptions
		retained.Capabilities.Config = chat.AgentState.Capabilities.Config
		state = &retained
	}
	if chat.LocalSession {
		local := *state
		local.Status, local.Connected = "native_history", false
		local.Capabilities = chatmodel.AgentCapabilities{HistoryBind: true, Config: len(local.ConfigOptions) > 0}
		return &local
	}
	return state
}

func (s *Store) readDSHHistory(ctx context.Context, chat chatmodel.Session) (chatmodel.Session, error) {
	chat.Turns = []chatmodel.Turn{}
	chat.Transcript = chatmodel.Transcript{Parts: []chatmodel.Part{}, Source: "dsh-native"}
	chat.History = nil
	var state *chatmodel.AgentState
	if host := s.dshRunner(); host != nil {
		state = host.DSHSnapshot(chat.ID)
	}
	chat.AgentState = dshSnapshotWithHistory(chat, state, dshSessionCapabilitiesFor(s.dshMCPBridgeEnabled()))
	if chat.NativeSessionID == "" {
		return chat, nil
	}
	if err := s.checkDSHBinding(chat); err != nil {
		return chat, err
	}
	source := sha256.Sum256([]byte(chat.ID + "\x00" + s.dshSourceEnvironment() + "\x00" + chat.NativeSessionID))
	chat.Transcript.SourceID = fmt.Sprintf("%x", source[:16])
	host := s.dshRunner()
	if host == nil || !s.agentEnabled(chat.Backend) {
		return chat, errors.New("DSH history is unavailable")
	}
	native, err := host.DSHHistory(ctx, chat.NativeSessionID)
	if err != nil {
		return chat, err
	}
	return s.projectDSHHistory(chat, native)
}

// 原生读取与 runner 的完整历史替换共用绑定、身份及范围校验。
func (s *Store) projectDSHHistory(chat chatmodel.Session, native agent.DSHHistory) (chatmodel.Session, error) {
	if err := s.checkDSHBinding(chat); err != nil {
		return chat, err
	}
	chat.Transcript = chatmodel.Transcript{Parts: []chatmodel.Part{}, Source: "dsh-native", SourceID: s.dshHistorySourceID(chat.ID, chat.NativeSessionID)}
	chat.Turns, chat.History = []chatmodel.Turn{}, nil
	directory, err := s.sessionDirectory(chat)
	if err != nil || native.SessionID != chat.NativeSessionID || !sameCleanPath(native.WorkingDirectory, directory) {
		return chat, errors.New("DSH history source is unavailable")
	}
	if native.Status != "available" {
		return chat, errors.New("DSH history is incomplete")
	}
	if native.Turns == nil || native.Parts == nil || native.Version == "" {
		return chat, errors.New("DSH history source is incomplete")
	}
	native.Parts = ownedParts(native.Parts)
	for i := range native.Parts {
		decorateDSHAttachment(chat.ID, &native.Parts[i])
	}
	native.Turns = append([]chatmodel.Turn{}, native.Turns...)
	for i := range native.Turns {
		turn := &native.Turns[i]
		identity := turn.NativeTurnID
		if identity == "" {
			identity = turn.ID
		}
		if identity == "" {
			return chat, errors.New("DSH history turn identity is unavailable")
		}
		turn.NativeTurnID, turn.ID, turn.Backend = identity, historyTurnID(chat.ID, identity), chatmodel.BackendDSH
		if turn.PartStart < 0 || turn.PartEnd < turn.PartStart || turn.PartEnd > len(native.Parts) || turn.InputEnd < turn.PartStart || turn.InputEnd > turn.PartEnd {
			return chat, errors.New("DSH history turn bounds are invalid")
		}
		turn.Parts = native.Parts[turn.PartStart:turn.PartEnd]
		populateTurnContent(turn)
		if turn.Status == chatmodel.StatusCompleted && strings.TrimSpace(turn.Reply) != "" {
			turn.ForkMode = "reply"
		}
		if turn.Status == chatmodel.StatusRunning {
			turn.Status = chatmodel.StatusInterrupted
		}
	}
	chat.Transcript.Parts = native.Parts
	chat.Transcript.Captured = len(native.Parts)
	chat.Turns = native.Turns
	chat.NativeHistory = &chatmodel.NativeHistorySource{SourceID: chat.Transcript.SourceID, Version: native.Version, Status: "available", DSHState: native.State}
	if err := s.reconcileDSHSteeringActors(chat); err != nil {
		return chat, err
	}
	if err := s.hydrateDSHSteeringReceipts(chat.ID, chat.NativeSessionID, chat.Transcript.Parts); err != nil {
		return chat, err
	}
	if err := s.restoreDSHWikiHistory(&chat); err != nil {
		return chat, err
	}
	s.setDSHArchivedMetadata(&chat)
	if chat.AgentState == nil {
		chat.AgentState = &chatmodel.AgentState{Status: "not_prepared", Capabilities: dshSessionCapabilitiesFor(s.dshMCPBridgeEnabled()), ConfigOptions: []chatmodel.AgentConfigOption{}}
	}
	if !chat.AgentState.Connected && native.ConfigOptions != nil {
		state := *chat.AgentState
		state.ConfigOptions = append([]chatmodel.AgentConfigOption{}, native.ConfigOptions...)
		state.Capabilities.Config = len(state.ConfigOptions) > 0
		chat.AgentState = &state
	}
	chat.AgentState = dshSnapshotWithHistory(chat, chat.AgentState, dshSessionCapabilitiesFor(s.dshMCPBridgeEnabled()))
	if native.Title != "" {
		chat.Title = native.Title
	}
	return s.projectNativePrompts(context.Background(), chat)
}

// Only bindings, choices, status and attribution are persisted. DSH owns all bodies.
func (s *Store) finishDSHTurnLocked(chat chatmodel.Session, turn chatmodel.Turn, result agent.AgentResult, runErr error, status chatmodel.SessionStatus, stoppedBy string) error {
	if result.SessionID == "" && result.AgentState != nil {
		result.SessionID = result.AgentState.NativeSessionID
	}
	if result.SessionID != "" {
		if !dshNativeID(result.SessionID) {
			return errors.New("Invalid DSH session ID")
		}
		chat.NativeSessionID = result.SessionID
	}
	if result.TurnID != "" {
		turn.NativeTurnID = result.TurnID
	}
	turn.Parts, turn.Prompt, turn.Reply, turn.Activities = nil, "", "", nil
	turn.PartStart, turn.InputEnd, turn.PartEnd = 0, 0, 0
	turn.PendingApproval, turn.Compacting = nil, false
	turn.Model, turn.ReasoningEffort = result.Model, result.ReasoningEffort
	if result.AgentState != nil && result.AgentState.Cleanup == "cleanup_unverified" {
		status = chatmodel.StatusInterrupted
	}
	turn.Status, turn.FinishedAt = status, nextSessionTime(chat.UpdatedAt)
	if runErr != nil {
		turn.Error = "DeepSeek Harness response failed"
	}
	if result.PermissionMode != "" {
		chat.PermissionMode = result.PermissionMode
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE sessions SET native_session_id=?,native_session_path='',status=?,updated_at=?,permission_mode=? WHERE id=?`, chat.NativeSessionID, status, turn.FinishedAt, chat.PermissionMode, chat.ID); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE turn_actors SET native_session_id=?,native_turn_id=?,source_offset=-1,source_path='',source_anchor='' WHERE session_id=? AND turn_id=?`, chat.NativeSessionID, turn.NativeTurnID, chat.ID, turn.ID); err != nil {
		return err
	}
	if err = repairDSHVoiceBindings(tx, chat.ID); err != nil {
		return err
	}
	if err = s.recordDSHBinding(tx, chat); err != nil {
		return err
	}
	if err = registerSpoolNative(tx, chat.ID); err != nil {
		return err
	}
	if stoppedBy != "" {
		if _, err = insertTurnAction(tx, chat.ID, turn.ID, stoppedBy, "stop", "", ""); err != nil {
			return err
		}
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
	s.changes.publish(changeNavigation)
	return nil
}

func (a *App) validateDSHInput(chat chatmodel.Session, input messageInput, options chatmodel.CodexOptions, parents ...context.Context) error {
	if chat.Backend != chatmodel.BackendDSH {
		return nil
	}
	if chat.LocalSession {
		return agentInputError{err: errors.New("Import this DeepSeek Harness session before continuing")}
	}
	if err := a.store.checkDSHBinding(chat); err != nil {
		return agentInputError{err: err}
	}
	if host := a.store.dshRunner(); host != nil {
		if state := host.DSHSnapshot(chat.ID); state != nil {
			if state.Status == "recovering" {
				return agent.ErrDSHRecovering
			}
			if state.Cleanup == "cleanup_unverified" {
				return errors.New("DeepSeek Harness cleanup is unverified; native input is unavailable")
			}
		}
	}
	if err := chatmodel.ValidateAgentConfigOptions(options); err != nil {
		return agentInputError{err: err}
	}
	// 写文件的自动化仍独立门控，不受普通子代理回合
	// 或显式选择的 Kanban 引用数据准入影响。
	if chat.AutomationChat || len(input.writableDirectories) > 0 || len(input.MCPServers) > 0 {
		return agentInputError{err: errors.New("DeepSeek Harness does not support this input or workflow")}
	}
	if chat.ProjectPlugin != "" {
		if chat.ProjectPlugin != "wiki" || !input.wikiQuestion || input.dshWiki == nil || len(input.files) != 0 {
			return agentInputError{err: errors.New("DeepSeek Harness does not support this input or workflow")}
		}
		parent := context.Background()
		if len(parents) > 0 && parents[0] != nil {
			parent = parents[0]
		}
		return a.validateDSHWikiQuestion(parent, chat, input)
	}
	if len(input.KanbanThreadIDs) > 0 {
		parent := context.Background()
		if len(parents) > 0 && parents[0] != nil {
			parent = parents[0]
		}
		if err := a.store.validateKanbanReferences(parent, chat.ProjectID, chat.ID, input.KanbanThreadIDs); err != nil {
			return agentInputError{err: err}
		}
	}
	isLibrarySkill, err := a.validateDSHLibraryInput(chat, input)
	if err != nil {
		return err
	}
	if isLibrarySkill {
		return nil
	}
	parent := context.Background()
	if len(parents) > 0 && parents[0] != nil {
		parent = parents[0]
	}
	return a.validateDSHSkill(parent, chat, input)
}

// preflightDSHWorkflow 不以配置目录或启用标志替代 runner 已验证的执行策略。
// 执行策略在预留工作前检查；输入时仅带原生来源复验，不重入空闲租约检查。
func preflightDSHWorkflow(ctx context.Context, runner agent.AgentRunner, request agent.AgentRequest) error {
	if request.Backend != chatmodel.BackendDSH {
		return nil
	}
	preflight, ok := runner.(interface {
		DSHPreflight(context.Context, agent.AgentRequest) error
	})
	if !ok {
		return errors.New("DeepSeek Harness execution policy is unavailable for this workflow")
	}
	return preflight.DSHPreflight(ctx, request)
}

func (a *App) configureDSHRequest(ctx context.Context, request *agent.AgentRequest) error {
	if request.Model == "" && request.ReasoningEffort == "" && request.PermissionMode == "" {
		return nil
	}
	var host interface {
		DSHConfigCatalog(context.Context, string, ...chatmodel.AgentConfigSettings) ([]chatmodel.AgentConfigOption, error)
	}
	if a.runner != nil {
		host, _ = a.runner.(interface {
			DSHConfigCatalog(context.Context, string, ...chatmodel.AgentConfigSettings) ([]chatmodel.AgentConfigOption, error)
		})
	}
	if host == nil {
		host = a.store.dshRunner()
	}
	if host == nil {
		return errors.New("DeepSeek Harness is unavailable")
	}
	settings := mergeAgentConfigChoices(request.ConfigDefaults, request.ConfigOptions)
	if request.Model != "" {
		if _, chosen := request.ConfigOptions["model"]; !chosen {
			settings["model"], _ = json.Marshal(request.Model)
		}
	}
	options, err := host.DSHConfigCatalog(ctx, request.WorkingDirectory, settings)
	if err != nil {
		return err
	}
	if request.ConfigOptions == nil {
		request.ConfigOptions = chatmodel.AgentConfigSettings{}
	}
	for _, selection := range []struct{ category, value string }{{"model", request.Model}, {"thought_level", request.ReasoningEffort}, {"permission", request.PermissionMode}} {
		if selection.value == "" {
			continue
		}
		found := false
		for _, option := range options {
			if option.Category == selection.category && option.Type == "select" {
				// An explicit dynamic value takes precedence over a legacy saved preference.
				if _, chosen := request.ConfigOptions[option.ID]; !chosen {
					value, _ := json.Marshal(selection.value)
					request.ConfigOptions[option.ID] = value
				}
				found = true
				break
			}
		}
		if !found {
			return errors.New("DeepSeek Harness configuration choice is unavailable")
		}
	}
	request.Model, request.ReasoningEffort, request.PermissionMode = "", "", ""
	return nil
}

func (a *App) dshConfigurationCatalog(ctx context.Context, chat chatmodel.Session, settings chatmodel.AgentConfigSettings, request agent.AgentRequest) (agentConfigCatalog, error) {
	result := agentConfigCatalog{Source: "unavailable", ConfigOptions: []chatmodel.AgentConfigOption{}}
	host := a.store.dshRunner()
	if host == nil || !a.enabled(chat.Backend) {
		return result, errors.New("DSH is unavailable")
	}
	directory, err := a.store.sessionDirectory(chat)
	if err != nil {
		return result, err
	}
	saved, err := a.store.agentConfigChoices(chat.ID)
	if err != nil {
		return result, err
	}
	if err := request.BeforeTranscript(ctx); err != nil {
		return result, err
	}
	result.ConfigOptions, err = host.DSHConfigCatalog(ctx, directory, mergeAgentConfigChoices(saved, settings))
	if err != nil {
		if state := host.DSHSnapshot(chat.ID); chat.ID != "" && len(settings) == 0 && state != nil && state.Connected {
			result.Source, result.ConfigOptions = "confirmed", state.ConfigOptions
			return result, nil
		}
		return result, err
	}
	if result.ConfigOptions == nil {
		result.ConfigOptions = []chatmodel.AgentConfigOption{}
	}
	result.Source = "candidate"
	result.ConfigOptions = append([]chatmodel.AgentConfigOption{}, result.ConfigOptions...)
	for i := range result.ConfigOptions {
		result.ConfigOptions[i].CurrentValue = nil
	}
	// 模型相关的思考选项在同一来源内归一化，不能令触发刷新的模型草稿失效。
	identityOptions := []chatmodel.AgentConfigOption{}
	for _, option := range result.ConfigOptions {
		if option.Category != "thought_level" {
			identityOptions = append(identityOptions, option)
		}
	}
	scope, err := json.Marshal(struct {
		Project, Directory, Source string
		Options                    []chatmodel.AgentConfigOption
	}{chat.ProjectID, directory, a.store.dshSourceEnvironment(), identityOptions})
	if err != nil {
		return result, err
	}
	sum := sha256.Sum256(scope)
	result.Scope = fmt.Sprintf("%x", sum[:16])
	if chat.ID != "" && len(settings) == 0 {
		state := host.DSHSnapshot(chat.ID)
		if (state == nil || !state.Connected) && chat.NativeSessionID != "" {
			// 历史值只用于展示；部分配置不能替换完整候选 schema。
			result.HistoryConfigOptions, _ = a.dshReadHistoryConfig(ctx, request)
		}
		// 补读期间可能已完成准备或配置，迟到响应始终优先采用最新实时状态。
		if state := host.DSHSnapshot(chat.ID); state != nil && state.Connected {
			result.Source, result.ConfigOptions = "confirmed", state.ConfigOptions
			result.HistoryConfigOptions = nil
		}
	}
	return result, nil
}

func (a *App) dshAgentResponse(w http.ResponseWriter, r *http.Request, identity authIdentity, chat chatmodel.Session, action string) {
	varyAgentProfiles(w)
	host := a.store.dshRunner()
	if r.Method == http.MethodGet && action == "agent" {
		request, err := a.dshHistoryConfigRequest(chat, identity, false)
		if err != nil {
			dshConfigReadError(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), dshConfigReadTimeout)
		defer cancel()
		var state *chatmodel.AgentState
		if host != nil {
			state = host.DSHSnapshot(chat.ID)
		}
		if state == nil || !state.Connected {
			if options, _ := a.dshReadHistoryConfig(ctx, request); len(options) > 0 {
				retained := *dshSnapshotWithHistory(chat, state, a.dshSessionCapabilities())
				retained.ConfigOptions, retained.Capabilities.Config = options, true
				chat.AgentState = &retained
			}
		}
		if err := request.BeforeTranscript(r.Context()); err != nil {
			dshConfigReadError(w, err)
			return
		}
		if host != nil {
			state = host.DSHSnapshot(chat.ID)
		}
		state = dshSnapshotWithHistory(chat, state, a.dshSessionCapabilities())
		apiJSON(w, 200, dshAgentStateForClient(r, state))
		return
	}
	if r.Method != http.MethodPost {
		apiError(w, 405, "Method not allowed")
		return
	}
	var input struct {
		ConfigOptions chatmodel.AgentConfigSettings `json:"config_options,omitempty"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if chat.LocalSession || !a.store.CanControlChat(identity.User.ID, chat.ID) {
		apiError(w, 403, "Chat is read-only")
		return
	}
	if host == nil || !a.enabled(chat.Backend) {
		apiError(w, 409, "DeepSeek Harness is unavailable")
		return
	}
	if err := a.store.checkDSHBinding(chat); err != nil {
		apiError(w, 409, "DeepSeek Harness native source is unavailable")
		return
	}
	if err := chatmodel.ValidateAgentConfigOptions(chatmodel.CodexOptions{ConfigOptions: input.ConfigOptions}); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	a.turnMu.Lock()
	latest, exists := a.store.getSession(chat.ID)
	if !exists || latest.Backend != chatmodel.BackendDSH {
		a.turnMu.Unlock()
		apiError(w, 409, "DeepSeek Harness conversation changed")
		return
	}
	chat.NativeSessionID = latest.NativeSessionID
	chat.NativeSessionPath = latest.NativeSessionPath
	chat.Status = latest.Status
	if a.closing || a.updating || a.activeTurns[chat.ID] != nil || chat.Status == chatmodel.StatusRunning {
		a.turnMu.Unlock()
		apiError(w, 409, "Wait for the running response")
		return
	}
	if err := a.store.checkDSHBinding(chat); err != nil {
		a.turnMu.Unlock()
		apiError(w, 409, "DeepSeek Harness native source is unavailable")
		return
	}
	release, err := a.acquireNativeSessionLease(chat)
	if err != nil {
		a.turnMu.Unlock()
		apiError(w, 409, "DeepSeek Harness native session is busy")
		return
	}
	defer release()
	ctx, control := a.registerTurn(r.Context(), chat.ID, "command:"+chatmodel.NewID())
	a.turns.Add(1)
	a.turnMu.Unlock()
	defer a.turns.Done()
	defer a.releaseTurn(chat.ID, control)
	directory, err := a.store.sessionDirectory(chat)
	if err != nil {
		apiError(w, 403, "Project is unavailable")
		return
	}
	saved, err := a.store.agentConfigChoices(chat.ID)
	if err != nil {
		apiError(w, 500, "Could not read Agent configuration")
		return
	}
	request := agent.AgentRequest{ChatID: chat.ID, Backend: chat.Backend, NativeSessionID: chat.NativeSessionID, WorkingDirectory: directory,
		ConfigOptions: input.ConfigOptions, ConfigDefaults: saved}
	request.BeforeTranscript = func(ctx context.Context) error {
		current, err := a.store.authenticateHash(identity.TokenHash)
		if err != nil || current.User.ID != identity.User.ID || !a.store.CanControlChat(identity.User.ID, chat.ID) || !a.enabled(chat.Backend) {
			return errors.New("Conversation access denied")
		}
		latest, exists := a.store.getSession(chat.ID)
		if !exists || latest.Backend != chat.Backend || chat.NativeSessionID != "" && latest.NativeSessionID != chat.NativeSessionID {
			return errors.New("DeepSeek Harness conversation changed")
		}
		if err := a.store.checkDSHBinding(latest); err != nil {
			return err
		}
		return ctx.Err()
	}
	if err := request.BeforeTranscript(ctx); err != nil {
		apiError(w, 403, "Conversation access denied")
		return
	}
	request.ReconcileConfig = func(ctx context.Context, invalid []string) error {
		if err := request.BeforeTranscript(ctx); err != nil {
			return err
		}
		return a.store.reconcileAgentConfigChoices(ctx, chat.ID, saved, input.ConfigOptions, invalid)
	}
	prepare := host.DSHPrepare
	if action == "agent/config" {
		prepare = host.DSHConfigure
	}
	state, prepareErr := prepare(ctx, request)
	if state == nil {
		state = host.DSHSnapshot(chat.ID)
	}
	if state != nil && state.NativeSessionID != "" {
		if err := a.store.SetNativeSession(chat.ID, state.NativeSessionID); err != nil {
			apiError(w, 500, "Could not save Agent session binding")
			return
		}
	}
	if prepareErr != nil || state == nil {
		apiError(w, 409, "DeepSeek Harness preparation failed")
		return
	}
	if err := a.store.touchSession(chat.ID); err != nil {
		apiError(w, 500, "Could not save Agent state")
		return
	}
	apiJSON(w, 200, dshAgentStateForClient(r, state))
}
