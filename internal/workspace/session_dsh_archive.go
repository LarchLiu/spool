package workspace

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// 归档仅开放元信息权限，不改变普通聊天读取和写入的授权入口。
func (s *Store) dshMetadataPermission(user string, chat chatmodel.Session) (bool, bool) {
	if chat.Backend != chatmodel.BackendDSH || s.checkDSHBinding(chat) != nil {
		return false, false
	}
	var access, control bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sessions s JOIN projects p ON p.id=s.project_id JOIN project_members m ON m.project_id=p.id JOIN users u ON u.id=m.user_id LEFT JOIN users owner ON owner.id=s.user_id WHERE s.id=? AND u.id=? AND u.disabled=0 AND p.archived=0 AND `+mainSessionSQL+` AND `+visibleSessionSQL+` AND (owner.disabled=0 OR EXISTS(SELECT 1 FROM local_sessions WHERE session_id=s.id)) AND (s.user_id=u.id OR p.shared_chats=1 OR EXISTS(SELECT 1 FROM chat_collaborators WHERE session_id=s.id AND user_id=u.id))), EXISTS(SELECT 1 FROM sessions s JOIN projects p ON p.id=s.project_id JOIN users u ON u.id=? WHERE s.id=? AND u.disabled=0 AND `+controllableSessionSQL+`)`, chat.ID, user, user, chat.ID).Scan(&access, &control)
	return err == nil && access, err == nil && access && control
}

func (s *Store) refreshDSHDirectory(ctx context.Context) error {
	if err := s.syncLocalSessionsContext(ctx, true); err != nil {
		return err
	}
	s.localScanMu.Lock()
	defer s.localScanMu.Unlock()
	for _, backend := range s.localIndex.Failing() {
		if backend == chatmodel.BackendDSH {
			return errors.New("DeepSeek Harness directory is unavailable")
		}
	}
	if !s.agentEnabled(chatmodel.BackendDSH) {
		return errors.New("DeepSeek Harness is unavailable")
	}
	return nil
}

func (a *App) dshArchivedChatsResponse(w http.ResponseWriter, r *http.Request, identity authIdentity, path string) {
	project := strings.TrimSuffix(strings.TrimPrefix(path, "/api/projects/"), "/archived-chats")
	if !chatmodel.ValidID(project) || !a.store.CanAccessProject(identity.User.ID, project) {
		apiError(w, 404, "项目不存在")
		return
	}
	if r.Method != http.MethodGet {
		apiError(w, 405, "Method not allowed")
		return
	}
	if !requireClientBackend(w, r, chatmodel.BackendDSH) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := a.store.refreshDSHDirectory(ctx); err != nil {
		apiError(w, 503, "DeepSeek Harness directory is unavailable")
		return
	}
	rows, err := a.store.db.QueryContext(ctx, `SELECT id FROM sessions WHERE project_id=? AND backend=? ORDER BY updated_at DESC,id`, project, chatmodel.BackendDSH)
	if err != nil {
		apiError(w, 500, "读取会话失败")
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			break
		}
		ids = append(ids, id)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		apiError(w, 500, "读取会话失败")
		return
	}
	result := []chatMetadata{}
	for _, id := range ids {
		chat, ok := a.store.getSession(id)
		if !ok || !a.store.nativeSessionArchived(chat.Backend, chat.NativeSessionID) {
			continue
		}
		access, control := a.store.dshMetadataPermission(identity.User.ID, chat)
		if !access {
			continue
		}
		archived := true
		chat.Archived = &archived
		chat.AgentState = &chatmodel.AgentState{Status: "not_prepared", Capabilities: dshSessionCapabilities(), ConfigOptions: []chatmodel.AgentConfigOption{}}
		a.store.setChatCapabilities(&chat, identity.User.ID)
		chat.CanControl = &control
		result = append(result, sessionMetadata(chat))
	}
	varyAgentProfiles(w)
	apiJSON(w, 200, result)
}

func (a *App) dshArchiveResponse(w http.ResponseWriter, r *http.Request, identity authIdentity, chat chatmodel.Session, restore bool) {
	if r.Method != http.MethodPost {
		apiError(w, 405, "Method not allowed")
		return
	}
	if !requireClientBackend(w, r, chatmodel.BackendDSH) {
		return
	}
	hasBody := r.ContentLength != 0
	if r.ContentLength == -1 {
		body := bufio.NewReader(r.Body)
		_, err := body.Peek(1)
		hasBody = err != io.EOF
		r.Body = struct {
			io.Reader
			io.Closer
		}{Reader: body, Closer: r.Body}
	}
	if hasBody {
		var input struct{}
		if !decodeJSON(w, r, &input) {
			return
		}
	}
	a.metadataMu.Lock()
	defer a.metadataMu.Unlock()
	admission := func(ctx context.Context) error {
		current, err := a.store.authenticateHash(identity.TokenHash)
		latest, ok := a.store.getSession(chat.ID)
		if err != nil || current.User.ID != identity.User.ID || !ok || latest.Backend != chat.Backend || latest.NativeSessionID != chat.NativeSessionID || !a.enabled(chat.Backend) {
			return errors.New("Conversation access denied")
		}
		access, control := a.store.dshMetadataPermission(identity.User.ID, latest)
		if !access || !control || (!restore && latest.LocalSession) {
			return errors.New("Conversation access denied")
		}
		if err = a.store.checkDSHBinding(latest); err != nil {
			return err
		}
		return ctx.Err()
	}
	if err := admission(r.Context()); err != nil {
		apiError(w, 404, "聊天不存在")
		return
	}
	a.turnMu.Lock()
	latest, ok := a.store.getSession(chat.ID)
	if !ok || a.closing || a.updating || latest.Status == chatmodel.StatusRunning || a.activeTurns[chat.ID] != nil || len(a.queuedMessages(chat.ID)) > 0 || chat.NativeSessionID == "" {
		a.turnMu.Unlock()
		apiError(w, 409, "Wait for the running response and remove queued messages")
		return
	}
	release, err := a.acquireNativeSessionLease(chat)
	if err != nil {
		a.turnMu.Unlock()
		apiError(w, 409, "DeepSeek Harness native session is busy")
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	ctx, control := a.registerTurn(ctx, chat.ID, "archive:"+chatmodel.NewID())
	a.turns.Add(1)
	a.turnMu.Unlock()
	defer a.turns.Done()
	defer a.releaseTurn(chat.ID, control)
	directory, err := a.store.sessionDirectory(chat)
	if err != nil {
		apiError(w, 409, "Project directory is unavailable")
		return
	}
	request := agent.AgentRequest{ChatID: chat.ID, Backend: chat.Backend, NativeSessionID: chat.NativeSessionID, WorkingDirectory: directory, BeforeTranscript: admission}
	if restore {
		provider, ok := a.runner.(interface {
			UnarchiveSession(context.Context, agent.AgentRequest) error
		})
		if !ok {
			apiError(w, 503, "Could not restore chat")
			return
		}
		err = provider.UnarchiveSession(ctx, request)
	} else {
		provider, ok := a.runner.(agent.SessionArchiver)
		if !ok {
			apiError(w, 503, "Could not archive chat")
			return
		}
		err = provider.ArchiveSession(ctx, request)
	}
	if err != nil {
		apiError(w, 502, "DeepSeek Harness archive operation failed")
		return
	}
	if err = admission(ctx); err != nil {
		apiError(w, 403, "Archive operation completed; conversation access changed")
		return
	}
	err = a.store.refreshDSHDirectory(ctx)
	a.store.nativeMu.RLock()
	confirmed, known := a.store.nativeSessions[string(chat.Backend)+":"+chat.NativeSessionID]
	a.store.nativeMu.RUnlock()
	if err != nil || !known || confirmed.Archived == restore {
		apiError(w, 502, "Archive operation completed, but the native directory could not be verified")
		return
	}
	navigation, err := a.store.UserNavigation(identity.User.ID)
	if err != nil {
		apiError(w, 502, "Archive operation completed, but navigation could not be refreshed")
		return
	}
	apiJSON(w, 200, navigation)
}
