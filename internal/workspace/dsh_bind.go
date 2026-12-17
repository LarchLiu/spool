package workspace

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

var errDSHSourceChanged = errors.New("DeepSeek Harness source changed; refresh the source")

func (s *Store) bindDSHHistory(ctx context.Context, user, project, sourceID, version string, admission func(context.Context) error) (chatmodel.Session, error) {
	if !chatmodel.ValidID(project) || !chatmodel.ValidID(sourceID) || version == "" || len(version) > 4096 {
		return chatmodel.Session{}, errDSHSourceChanged
	}
	if err := admission(ctx); err != nil {
		return chatmodel.Session{}, err
	}
	original, ok := s.getSession(sourceID)
	if !ok || !original.LocalSession || original.Backend != chatmodel.BackendDSH || original.ProjectID != project || s.checkDSHBinding(original) != nil || !s.CanCreateChat(user, project) {
		return chatmodel.Session{}, os.ErrPermission
	}
	// 重试读取 canonical 元信息，不依赖已被绑定隐藏的 Local 条目可见性。
	// 原生 hydration 由 handler 在 Store 全局锁外完成。
	existing := func() (chatmodel.Session, bool, error) {
		var id string
		err := s.db.QueryRowContext(ctx, `SELECT chat_id FROM dsh_history_bindings WHERE source_id=? AND project_id=?`, sourceID, project).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return chatmodel.Session{}, false, nil
		}
		if err != nil {
			return chatmodel.Session{}, false, err
		}
		if !s.CanAccessChat(user, id) {
			return chatmodel.Session{}, false, os.ErrPermission
		}
		chat, ok := s.getSession(id)
		if !ok {
			return chatmodel.Session{}, false, os.ErrNotExist
		}
		if chat.Backend != original.Backend || chat.ProjectID != project || chat.NativeSessionID != original.NativeSessionID || s.checkDSHBinding(chat) != nil {
			return chatmodel.Session{}, false, errDSHSourceChanged
		}
		return chat, true, nil
	}
	if chat, found, err := existing(); found || err != nil {
		return chat, err
	}
	if !s.CanAccessChat(user, sourceID) {
		return chatmodel.Session{}, os.ErrPermission
	}
	source := s.dshSourceEnvironment()
	native, err := s.readDSHHistory(ctx, original)
	if err != nil || native.NativeHistory == nil || native.NativeHistory.Version != version || native.NativeHistory.Status != "available" {
		return chatmodel.Session{}, errDSHSourceChanged
	}
	directory, err := s.sessionDirectory(original)
	if err != nil {
		return chatmodel.Session{}, err
	}
	// 原生 RPC 可能等待进程或磁盘；不得占用全局写入锁或 Local 扫描锁。
	validator, ok := s.dshRunner().(interface {
		DSHValidateSession(context.Context, agent.AgentRequest) error
	})
	if !ok {
		return chatmodel.Session{}, errors.New("DeepSeek Harness source validation is unavailable")
	}
	if err = validator.DSHValidateSession(ctx, agent.AgentRequest{ChatID: sourceID, Backend: original.Backend, NativeSessionID: original.NativeSessionID, WorkingDirectory: directory, BeforeTranscript: admission}); err != nil {
		return chatmodel.Session{}, errDSHSourceChanged
	}
	current, err := s.readDSHHistory(ctx, original)
	if err != nil || current.NativeHistory == nil || current.NativeHistory.Version != version || current.NativeHistory.Status != "available" {
		return chatmodel.Session{}, errDSHSourceChanged
	}
	s.localScanMu.Lock()
	defer s.localScanMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = admission(ctx); err != nil {
		return chatmodel.Session{}, err
	}
	latest, ok := s.getSession(sourceID)
	currentDirectory, e := s.sessionDirectory(latest)
	if !ok || latest.Backend != original.Backend || latest.NativeSessionID != original.NativeSessionID || latest.NativeSessionPath != original.NativeSessionPath || latest.ProjectID != project || !latest.LocalSession || latest.Status == chatmodel.StatusRunning || e != nil || !sameCleanPath(directory, currentDirectory) || source != s.dshSourceEnvironment() || s.checkDSHBinding(latest) != nil {
		return chatmodel.Session{}, errDSHSourceChanged
	}
	if !s.CanCreateChat(user, project) {
		return chatmodel.Session{}, os.ErrPermission
	}
	if chat, found, err := existing(); found || err != nil {
		return chat, err
	}
	if !s.CanAccessChat(user, sourceID) {
		return chatmodel.Session{}, os.ErrPermission
	}
	now := time.Now().UnixMilli()
	chat := chatmodel.Session{ID: chatmodel.NewID(), UserID: user, ProjectID: project, Title: localSessionTitle(current.Title), Backend: chatmodel.BackendDSH, NativeSessionID: original.NativeSessionID, Status: chatmodel.StatusCompleted, CreatedAt: now, UpdatedAt: now, OriginKind: "user"}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return chat, err
	}
	defer tx.Rollback()
	// 共享设置和创建权限在同一事务里重新校验，不能只依赖之前的能力快照。
	var permitted bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sessions s JOIN projects p ON p.id=s.project_id JOIN project_members m ON m.project_id=p.id JOIN users u ON u.id=m.user_id WHERE s.id=? AND p.id=? AND u.id=? AND u.disabled=0 AND p.archived=0 AND COALESCE((SELECT access FROM project_member_own_access WHERE project_id=p.id AND user_id=u.id),'create')='create' AND `+visibleSessionSQL+`)`, sourceID, project, user).Scan(&permitted)
	if err != nil || !permitted {
		return chatmodel.Session{}, os.ErrPermission
	}
	if err = insertSession(tx, chat); err != nil {
		return chat, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, chat.ID, directory); err != nil {
		return chat, err
	}
	if err = s.recordDSHBinding(tx, chat); err != nil {
		return chat, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO dsh_history_bindings(source_id,project_id,chat_id,source_version) VALUES(?,?,?,?)`, sourceID, project, chat.ID, version); err != nil {
		return chat, err
	}
	if err = registerSpoolNative(tx, chat.ID); err != nil {
		return chat, err
	}
	if err = s.notify(tx.Commit(), changeNavigation); err != nil {
		return chat, err
	}
	return chat, nil
}

func (a *App) dshBindResponse(w http.ResponseWriter, r *http.Request, identity authIdentity, project, sourceID, version string) {
	if !requireClientBackend(w, r, chatmodel.BackendDSH) {
		return
	}
	source, ok := a.store.getSession(sourceID)
	if !ok || !source.LocalSession || source.ProjectID != project {
		apiError(w, 403, "Native history access denied")
		return
	}
	a.turnMu.Lock()
	if a.closing || a.updating || a.activeTurns[sourceID] != nil || source.Status == chatmodel.StatusRunning || len(a.queuedMessages(sourceID)) > 0 {
		a.turnMu.Unlock()
		apiError(w, 409, "Wait for the running response")
		return
	}
	release, err := a.acquireNativeSessionLease(source)
	if err != nil {
		a.turnMu.Unlock()
		apiError(w, 409, "DeepSeek Harness native session is busy")
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	ctx, control := a.registerTurn(ctx, sourceID, "bind:"+chatmodel.NewID())
	a.turns.Add(1)
	a.turnMu.Unlock()
	defer a.turns.Done()
	defer a.releaseTurn(sourceID, control)
	admission := func(ctx context.Context) error {
		current, err := a.store.authenticateHash(identity.TokenHash)
		if err != nil || current.User.ID != identity.User.ID || !a.enabled(chatmodel.BackendDSH) {
			return os.ErrPermission
		}
		return ctx.Err()
	}
	chat, err := a.store.bindDSHHistory(ctx, identity.User.ID, project, sourceID, version, admission)
	if err != nil {
		switch {
		case errors.Is(err, os.ErrPermission):
			apiError(w, 403, "Native history access denied")
		case errors.Is(err, errDSHSourceChanged):
			apiError(w, 409, "Native history changed; refresh and retry")
		default:
			apiError(w, 400, "Native history binding is unavailable")
		}
		return
	}
	if err = admission(ctx); err != nil || !a.store.CanAccessChat(identity.User.ID, chat.ID) {
		apiError(w, 403, "Native history access denied")
		return
	}
	if loaded, found := a.store.getContext(ctx, chat.ID); found {
		chat = loaded
	}
	if err = admission(ctx); err != nil || !a.store.CanAccessChat(identity.User.ID, chat.ID) {
		apiError(w, 403, "Native history access denied")
		return
	}
	a.store.setChatCapabilities(&chat, identity.User.ID)
	chat.NativeSessionID = ""
	varyAgentProfiles(w)
	apiJSON(w, 200, map[string]any{"chat": chat, "binding": map[string]any{"status": "complete", "skipped_steps": 0}})
}

// 旧版空 turn_id 录音只通过同一会话的 receipt/actor 身份修复，不按正文猜测。
func repairDSHVoiceBindings(tx *sql.Tx, chatID string) error {
	if _, err := tx.Exec(`UPDATE voice_messages SET turn_id=(SELECT r.turn_id FROM voice_submission_receipts r JOIN turn_actors t ON t.session_id=r.target_chat_id AND t.turn_id=r.turn_id JOIN sessions s ON s.id=t.session_id AND s.native_session_id=t.native_session_id WHERE r.voice_id=voice_messages.id AND r.target_chat_id=voice_messages.session_id AND r.user_id=voice_messages.user_id AND t.user_id=r.user_id AND r.turn_id<>'' AND t.native_turn_id<>'') WHERE session_id=? AND turn_id='' AND EXISTS(SELECT 1 FROM voice_submission_receipts r JOIN turn_actors t ON t.session_id=r.target_chat_id AND t.turn_id=r.turn_id JOIN sessions s ON s.id=t.session_id AND s.native_session_id=t.native_session_id WHERE r.voice_id=voice_messages.id AND r.target_chat_id=voice_messages.session_id AND r.user_id=voice_messages.user_id AND t.user_id=r.user_id AND r.turn_id<>'' AND t.native_turn_id<>'')`, chatID); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE voice_messages SET transcript='' WHERE session_id=?`, chatID)
	return err
}
