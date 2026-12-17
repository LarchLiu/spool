package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type dshForkPartialError struct{ RecoveryID string }

func (e dshForkPartialError) Error() string {
	return "DeepSeek Harness fork was created, but local binding failed; refresh external sessions to import it"
}

func (a *App) forkDSHChat(ctx context.Context, source chatmodel.Session, options chatmodel.CodexOptions, identity authIdentity, through string) (chatmodel.Session, error) {
	provider, ok := a.runner.(interface {
		ForkNativeSession(context.Context, agent.AgentRequest) (agent.ForkedSession, error)
	})
	if !ok {
		return chatmodel.Session{}, errors.New("DeepSeek Harness fork is unavailable")
	}
	a.turnMu.Lock()
	latest, ok := a.store.getSession(source.ID)
	if !ok || latest.Backend != chatmodel.BackendDSH || latest.LocalSession || latest.AutomationChat || latest.ProjectPlugin != "" || latest.NativeSessionID == "" || latest.Status == chatmodel.StatusRunning || a.closing || a.updating || a.activeTurns[source.ID] != nil || len(a.queuedMessages(source.ID)) > 0 {
		a.turnMu.Unlock()
		return chatmodel.Session{}, errors.New("This DeepSeek Harness session cannot be forked")
	}
	source = latest
	release, err := a.acquireNativeSessionLease(source)
	if err != nil {
		a.turnMu.Unlock()
		return chatmodel.Session{}, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ctx, control := a.registerTurn(ctx, source.ID, "fork:"+chatmodel.NewID())
	a.turns.Add(1)
	a.turnMu.Unlock()
	defer a.turns.Done()
	defer a.releaseTurn(source.ID, control)
	directory, err := a.store.sessionDirectory(source)
	if err != nil {
		return chatmodel.Session{}, err
	}
	sourceIdentity := a.store.dshSourceEnvironment()
	admission := func(ctx context.Context) error {
		current, err := a.store.authenticateHash(identity.TokenHash)
		latest, ok := a.store.getSession(source.ID)
		if err != nil || current.User.ID != identity.User.ID || !ok || latest.Backend != source.Backend || latest.NativeSessionID != source.NativeSessionID || latest.LocalSession || latest.Status == chatmodel.StatusRunning || !a.store.CanControlChat(identity.User.ID, source.ID) || !a.store.CanCreateChat(identity.User.ID, source.ProjectID) || !a.enabled(source.Backend) || a.store.dshSourceEnvironment() != sourceIdentity {
			return errors.New("Conversation access denied")
		}
		if err = a.store.checkDSHBinding(latest); err != nil {
			return err
		}
		currentDirectory, err := a.store.sessionDirectory(latest)
		if err != nil || !sameCleanPath(directory, currentDirectory) || len(a.queuedMessages(source.ID)) > 0 {
			return errors.New("Conversation changed")
		}
		return ctx.Err()
	}
	if err = admission(ctx); err != nil {
		return chatmodel.Session{}, err
	}
	if err = chatmodel.ValidateAgentConfigOptions(options); err != nil {
		return chatmodel.Session{}, err
	}
	original, err := a.store.readDSHHistory(ctx, source)
	if err != nil {
		return chatmodel.Session{}, err
	}
	request := agent.AgentRequest{ChatID: source.ID, Backend: source.Backend, NativeSessionID: source.NativeSessionID, WorkingDirectory: directory, BeforeTranscript: admission}
	if through != "" {
		nativeIdentity := ""
		// 展示 ID 或已持久化操作者 ID 都只能在完整原生日志中确认后使用。
		_ = a.store.db.QueryRowContext(ctx, `SELECT native_turn_id FROM turn_actors WHERE session_id=? AND turn_id=? AND native_session_id=?`, source.ID, through, source.NativeSessionID).Scan(&nativeIdentity)
		for _, turn := range original.Turns {
			if (turn.ID == through || nativeIdentity != "" && turn.NativeTurnID == nativeIdentity) && turn.Status == chatmodel.StatusCompleted && turn.ForkMode == "reply" {
				request.ForkThroughTurn = turn.NativeTurnID
				break
			}
		}
		if request.ForkThroughTurn == "" {
			return chatmodel.Session{}, errors.New("Native fork reply is unavailable; refresh the conversation")
		}
	}
	native, err := provider.ForkNativeSession(ctx, request)
	if native.ID == "" {
		if err == nil {
			err = errors.New("DeepSeek Harness fork returned no session")
		}
		return chatmodel.Session{}, err
	}
	recovery := func() error {
		id := chatmodel.NewID()
		recoveryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, saveErr := a.store.db.ExecContext(recoveryCtx, `INSERT INTO dsh_fork_recovery(id,user_id,source_chat_id,source,native_session_id,created_at) VALUES(?,?,?,?,?,?)`, id, identity.User.ID, source.ID, sourceIdentity, native.ID, time.Now().UnixMilli())
		if saveErr != nil {
			id = ""
		}
		return dshForkPartialError{RecoveryID: id}
	}
	if err != nil || !dshNativeID(native.ID) || native.ID == source.NativeSessionID {
		return chatmodel.Session{}, recovery()
	}
	if err = admission(ctx); err != nil {
		return chatmodel.Session{}, recovery()
	}
	host := a.store.dshRunner()
	if host == nil {
		return chatmodel.Session{}, recovery()
	}
	target, err := host.DSHHistory(ctx, native.ID)
	if err != nil || target.SessionID != native.ID || target.Status != "available" || target.Version == "" || target.Turns == nil || target.Parts == nil || !sameCleanPath(target.WorkingDirectory, directory) {
		return chatmodel.Session{}, recovery()
	}
	now := time.Now().UnixMilli()
	chat := chatmodel.Session{ID: chatmodel.NewID(), UserID: identity.User.ID, ProjectID: source.ProjectID, Title: source.Title, Backend: source.Backend, NativeSessionID: native.ID, PermissionMode: source.PermissionMode, Status: chatmodel.StatusReady, CreatedAt: now, UpdatedAt: now}
	committed := false
	defer func() {
		if !committed {
			a.store.deleteSessionVoiceFiles(chat.ID)
		}
	}()
	voices, err := a.store.prepareDSHForkVoices(original, target, chat, native.InputIDs)
	if err != nil {
		return chatmodel.Session{}, recovery()
	}
	saved, err := a.store.agentConfigChoices(source.ID)
	if err != nil {
		return chatmodel.Session{}, recovery()
	}
	settings := mergeAgentConfigChoices(saved, options.ConfigOptions)
	encoded, err := json.Marshal(settings)
	if err != nil {
		return chatmodel.Session{}, recovery()
	}
	a.store.mu.Lock()
	// 在写事务之前复核，避免持有单连接事务时再次查询 Store。
	if err = admission(ctx); err != nil {
		a.store.mu.Unlock()
		return chatmodel.Session{}, recovery()
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err == nil {
		var permitted bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sessions s JOIN projects p ON p.id=s.project_id JOIN project_members m ON m.project_id=p.id JOIN users u ON u.id=m.user_id JOIN dsh_chat_bindings b ON b.chat_id=s.id LEFT JOIN users owner ON owner.id=s.user_id WHERE s.id=? AND s.backend=? AND s.native_session_id=? AND b.source=? AND u.id=? AND u.disabled=0 AND owner.disabled=0 AND p.archived=0 AND s.status<>'running' AND NOT EXISTS(SELECT 1 FROM local_sessions WHERE session_id=s.id) AND (s.user_id=u.id OR p.shared_chats=1 OR EXISTS(SELECT 1 FROM chat_collaborators WHERE session_id=s.id AND user_id=u.id)) AND COALESCE((SELECT access FROM project_member_own_access WHERE project_id=p.id AND user_id=u.id),'create')='create' AND `+mainSessionSQL+` AND `+controllableSessionSQL+`)`, source.ID, source.Backend, source.NativeSessionID, sourceIdentity, identity.User.ID).Scan(&permitted)
		if err == nil && !permitted {
			err = errors.New("Conversation access denied")
		}
		if err == nil {
			err = insertSession(tx, chat)
		}
		if err == nil {
			_, err = tx.ExecContext(ctx, `INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, chat.ID, directory)
		}
		if err == nil {
			err = a.store.recordDSHBinding(tx, chat)
		}
		if err == nil {
			_, err = tx.ExecContext(ctx, `INSERT INTO agent_chat_config(chat_id,body) VALUES(?,?)`, chat.ID, string(encoded))
		}
		if err == nil {
			err = a.store.copyForkVoices(ctx, tx, source.ID, chat, voices)
		}
		if err == nil {
			err = registerSpoolNative(tx, chat.ID)
		}
		if err == nil {
			err = tx.Commit()
		} else {
			_ = tx.Rollback()
		}
	}
	a.store.mu.Unlock()
	if err != nil {
		return chatmodel.Session{}, recovery()
	}
	committed = true
	a.store.changes.publish(changeNavigation)
	if loaded, ok := a.store.getContext(ctx, chat.ID); ok {
		chat = loaded
	}
	return chat, nil
}

// DSH fork 只使用适配器已按事件 seq 确认的原生身份映射，不使用重复正文回退。
func (s *Store) prepareDSHForkVoices(original chatmodel.Session, target agent.DSHHistory, fork chatmodel.Session, ids map[string]string) ([]storedVoiceRecord, error) {
	records, err := s.readVoiceRecords(original)
	if err != nil || len(records) == 0 {
		return nil, err
	}
	copied := fork
	copied.Transcript.Parts = ownedParts(target.Parts)
	copied.Turns = append([]chatmodel.Turn{}, target.Turns...)
	for i := range copied.Turns {
		turn := &copied.Turns[i]
		native := turn.NativeTurnID
		if native == "" {
			native = turn.ID
		}
		if native == "" || turn.PartStart < 0 || turn.PartEnd < turn.PartStart || turn.PartEnd > len(copied.Transcript.Parts) {
			return nil, fmt.Errorf("Invalid fork history")
		}
		turn.NativeTurnID = native
		turn.ID = historyTurnID(fork.ID, native)
		turn.Parts = copied.Transcript.Parts[turn.PartStart:turn.PartEnd]
	}
	inputs := voiceInputs(&original)
	targets := voiceInputs(&copied)
	var out []storedVoiceRecord
	for _, rec := range records {
		var from *voiceInput
		for i := range inputs {
			input := &inputs[i]
			if !rec.belongsTo(input.turn) {
				continue
			}
			exact := rec.nativeID != "" && rec.nativeID == input.nativeID || rec.inputID != "" && rec.inputID == input.id
			opener := rec.inputID == "" && rec.nativeID == "" && input.opener && rec.occurrence == 1 && rec.digest == input.digest
			if exact || opener {
				if from != nil {
					from = nil
					break
				}
				from = input
			}
		}
		if from == nil || from.nativeID == "" {
			continue
		}
		turnID, inputID := ids[from.turn.NativeTurnID], ids[from.nativeID]
		if turnID == "" || inputID == "" {
			continue
		}
		var to *voiceInput
		for i := range targets {
			input := &targets[i]
			if input.turn.NativeTurnID == turnID && input.nativeID == inputID {
				if to != nil {
					to = nil
					break
				}
				to = input
			}
		}
		if to == nil || to.textIndex < 0 {
			continue
		}
		record := storedVoiceRecord{voice: rec.voice, turnID: to.turn.ID, nativeID: inputID, digest: to.digest, occurrence: to.occurrence}
		if !to.opener {
			record.inputID = chatmodel.NewID()
		}
		out = append(out, record)
	}
	return out, nil
}
