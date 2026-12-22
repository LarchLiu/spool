package workspace

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func (a *App) deleteChatResponse(w http.ResponseWriter, r *http.Request, user string, chat chatmodel.Session) {
	a.metadataMu.Lock()
	defer a.metadataMu.Unlock()
	parent := chat.ID
	localChild := chat.OriginKind == localAgentOrigin
	if localChild {
		if chat.UserID != user || a.store.db.QueryRow(`SELECT origin_chat FROM local_delegation_chats WHERE chat_id=? AND user_id=?`, chat.ID, user).Scan(&parent) != nil {
			apiError(w, 404, "聊天不存在")
			return
		}
	}
	// 续接也持有同一把父会话锁，直到完成回合准入。
	defer a.federationAgentLocks.lock(localDelegationParentLock(parent))()
	deleter, ok := a.runner.(agent.SessionDeleter)
	if !ok {
		apiError(w, 503, "Could not delete chat")
		return
	}
	a.turnMu.Lock()
	chat, ok = a.store.getSession(chat.ID)
	if !ok || !sessionCapabilities(chat, user, a.store.CanControlChat(user, chat.ID)).delete {
		a.turnMu.Unlock()
		apiError(w, 404, "聊天不存在")
		return
	}
	active := a.activeTurns[chat.ID]
	if a.closing || a.updating || !localChild && (chat.Status == chatmodel.StatusRunning || active != nil) {
		a.turnMu.Unlock()
		apiError(w, 409, "Wait for the running response before deleting this chat")
		return
	}
	if len(a.queuedMessages(chat.ID)) > 0 {
		a.turnMu.Unlock()
		apiError(w, 409, "Remove queued messages before deleting this chat")
		return
	}
	children, err := a.store.localDelegationChildren(chat.ID)
	if err != nil {
		a.turnMu.Unlock()
		apiError(w, 500, "Could not inspect delegated conversations")
		return
	}
	// Control of a shared parent does not confer deletion rights over another
	// member's private children or project artifacts.
	for _, child := range children {
		if child.UserID != user {
			a.turnMu.Unlock()
			apiError(w, http.StatusForbidden, "This chat has local delegations owned by another user")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if localChild && active != nil {
		// 即使请求超时，也要保留原控制记录直到进程退出；父会话锁阻止此间续接。
		active.cancel()
		a.turnMu.Unlock()
		select {
		case <-active.done:
		case <-ctx.Done():
			apiError(w, 409, "Local delegated tasks have not finished stopping")
			return
		}
		a.turnMu.Lock()
		if a.closing || a.updating || ctx.Err() != nil {
			a.turnMu.Unlock()
			apiError(w, 409, "Could not delete chat")
			return
		}
	}
	ctx, control := a.registerTurn(ctx, chat.ID, "delete:"+chatmodel.NewID())
	var running []<-chan struct{}
	for _, child := range children {
		if pending := a.activeTurns[child.ID]; pending != nil {
			pending.cancel()
			running = append(running, pending.done)
		}
	}
	a.turns.Add(1)
	a.turnMu.Unlock()
	defer a.turns.Done()
	defer a.releaseTurn(chat.ID, control)
	for _, done := range running {
		select {
		case <-done:
		case <-ctx.Done():
			apiError(w, 409, "Local delegated tasks have not finished stopping")
			return
		}
	}
	// Re-read the child's native ID after the runner has fully exited.
	for i, child := range children {
		if latest, ok := a.store.getSession(child.ID); ok {
			children[i] = latest
		} else {
			apiError(w, 500, "Could not inspect the delegated conversation")
			return
		}
		if err := a.deleteNativeChat(ctx, deleter, &children[i]); err != nil && !errors.Is(err, os.ErrNotExist) {
			apiError(w, 502, "Could not delete a delegated conversation")
			return
		}
		// Persist each successful deletion so repeating the parent operation
		// after a later failure does not depend on an already removed transcript.
		if err := a.store.removeDeletedSession(children[i]); err != nil {
			apiError(w, 500, "Could not remove the delegated conversation records")
			return
		}
		a.clearDeletedChatResult(child.ID)
	}
	if localChild {
		chat, ok = a.store.getSession(chat.ID)
		if !ok || !sessionCapabilities(chat, user, a.store.CanControlChat(user, chat.ID)).delete {
			apiError(w, 404, "聊天不存在")
			return
		}
	}
	if err := a.deleteNativeChat(ctx, deleter, &chat); err != nil && !(localChild && errors.Is(err, os.ErrNotExist)) {
		apiError(w, 502, "Could not delete chat")
		return
	}
	refreshErr := a.store.syncLocalSessionsContext(ctx, true)
	a.store.localScanMu.Lock()
	listed := chat.NativeSessionID == "" || a.store.localIndex.ListingSucceeded(chat.Backend)
	a.store.localScanMu.Unlock()
	if err := a.store.removeDeletedSession(chat); err != nil {
		apiError(w, 500, "Chat was deleted, but Spool could not remove its local records")
		return
	}
	a.clearDeletedChatResult(chat.ID)
	if refreshErr != nil || !listed {
		apiError(w, 502, "Chat was deleted, but the native session list could not be refreshed")
		return
	}
	navigation, err := a.store.UserNavigation(user)
	if err != nil {
		apiError(w, 502, "Chat was deleted, but the native session list could not be refreshed")
		return
	}
	apiJSON(w, 200, navigation)
}

func (a *App) deleteNativeChat(ctx context.Context, deleter agent.SessionDeleter, chat *chatmodel.Session) error {
	if chat.NativeSessionID == "" {
		return nil
	}
	if chat.Backend == chatmodel.BackendClaude {
		path, err := a.store.nativeTranscriptPath(*chat)
		if err != nil {
			return err
		}
		chat.NativeSessionPath = path
	}
	return deleter.DeleteSession(ctx, agent.AgentRequest{
		ChatID: chat.ID, Backend: chat.Backend,
		NativeSessionID: chat.NativeSessionID, NativeSessionPath: chat.NativeSessionPath,
	})
}

func (a *App) clearDeletedChatResult(id string) {
	a.liveMu.Lock()
	defer a.liveMu.Unlock()
	delete(a.completed, id)
	a.queueMu.Lock()
	delete(a.commandResults, id)
	a.queueMu.Unlock()
}

func (s *Store) localDelegationChildren(parent string) ([]chatmodel.Session, error) {
	rows, err := s.db.Query(`SELECT `+sessionColumns+` FROM sessions WHERE id IN
		(SELECT chat_id FROM local_delegation_chats WHERE origin_chat=?) ORDER BY id`, parent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var children []chatmodel.Session
	for rows.Next() {
		child, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		children = append(children, child)
	}
	return children, rows.Err()
}

func (s *Store) removeDeletedSession(chat chatmodel.Session) error {
	s.localScanMu.Lock()
	defer s.localScanMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range []string{"local_session_files", "local_sessions", "session_workspaces", "chat_collaborators", "chat_artifacts", "automation_chats", "voice_messages"} {
		if _, err = tx.Exec(`DELETE FROM `+table+` WHERE session_id=?`, chat.ID); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`UPDATE project_automations SET last_chat_id='' WHERE last_chat_id=?`, chat.ID); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE automation_runs SET chat_id='' WHERE chat_id=?`, chat.ID); err != nil {
		return err
	}
	if chat.OriginKind == localAgentOrigin {
		if _, err = tx.Exec(`DELETE FROM federation_agent_collaborators WHERE server_id=? AND task_id IN
			(SELECT id FROM federation_agent_tasks WHERE peer_id=? AND chat_id=?)`, localAgentServer, localAgentServer, chat.ID); err != nil {
			return err
		}
		if _, err = tx.Exec(`DELETE FROM federation_agent_calls WHERE peer_id=? AND json_extract(body,'$.task.conversation_id')=?`, localAgentServer, chat.ID); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`DELETE FROM federation_agent_calls WHERE origin_chat=?`, chat.ID); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM sessions WHERE id=?`, chat.ID); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM spool_native_sessions WHERE backend=? AND native_session_id=?`, chat.Backend, chat.NativeSessionID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	delete(s.acpMemory, chat.ID)
	s.localIndex.Forget(chat.Backend, chat.NativeSessionID)
	s.nativeMu.Lock()
	delete(s.nativeSessions, string(chat.Backend)+":"+chat.NativeSessionID)
	s.nativeMu.Unlock()
	s.runtimeMu.Lock()
	delete(s.runtimeTurns, chat.ID)
	s.runtimeMu.Unlock()
	s.historyCache.forget(chat.Backend, chat.NativeSessionPath)
	if chat.Backend == chatmodel.BackendCodex {
		s.codexHistory.forget(chat.NativeSessionID)
	}
	if chat.Backend == chatmodel.BackendAntigravity {
		s.antigravityCache.forget(chat.NativeSessionPath)
	}
	s.deleteSessionVoiceFiles(chat.ID)
	s.changes.publish(changeNavigation)
	return nil
}
