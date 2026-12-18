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

// 这里只合并 Agent 已从完整原生归档集合回读确认的目标，不写本地归档 flag。
// 扫描与单条观察使用同一把锁，避免旧快照在成功响应后恢复已归档的聊天。
func (s *Store) observeDSHArchive(ctx context.Context, chat chatmodel.Session, directory string, archived bool) error {
	s.localScanMu.Lock()
	defer s.localScanMu.Unlock()
	if _, err := s.syncDSHDiscoverySource(ctx); err != nil {
		return err
	}
	if err := s.checkDSHBinding(chat); err != nil {
		return err
	}
	row := agent.LocalSession{ID: chat.NativeSessionID, Backend: chat.Backend, Directory: directory,
		Title: chat.Title, UpdatedAt: chat.UpdatedAt, Archived: archived, FormatKnown: true}
	s.localIndex.ObserveArchive(row)
	s.nativeMu.Lock()
	if s.nativeSessions == nil {
		s.nativeSessions = make(map[string]agent.LocalSession)
	}
	key := string(chat.Backend) + ":" + chat.NativeSessionID
	if previous, ok := s.nativeSessions[key]; ok {
		row = previous
		row.Archived, row.RequiresMigration, row.FormatKnown = archived, false, true
		row.Directory = directory
	}
	s.nativeSessions[key] = row
	s.nativeMu.Unlock()
	s.changes.publish(changeNavigation)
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
	// 完整集合读取与缓存合并和扫描串行，不能让旧快照覆盖本次确认。
	a.store.localScanMu.Lock()
	defer a.store.localScanMu.Unlock()
	source, err := a.store.syncDSHDiscoverySource(ctx)
	provider, available := a.store.dshRunner().(interface {
		DSHArchivedSessionIDs(context.Context) ([]string, error)
	})
	if err != nil || !available || !a.store.agentEnabled(chatmodel.BackendDSH) {
		apiError(w, 503, "DeepSeek Harness directory is unavailable")
		return
	}
	nativeIDs, err := provider.DSHArchivedSessionIDs(ctx)
	if err != nil || nativeIDs == nil || source != a.store.dshSourceEnvironment() {
		apiError(w, 503, "DeepSeek Harness directory is unavailable")
		return
	}
	archivedIDs := make(map[string]bool, len(nativeIDs))
	for _, id := range nativeIDs {
		if !dshNativeID(id) || archivedIDs[id] {
			apiError(w, 503, "DeepSeek Harness directory is unavailable")
			return
		}
		archivedIDs[id] = true
	}
	a.store.localIndex.ObserveArchiveSet(chatmodel.BackendDSH, archivedIDs)
	a.store.nativeMu.Lock()
	if a.store.nativeSessions == nil {
		a.store.nativeSessions = make(map[string]agent.LocalSession)
	}
	for key, native := range a.store.nativeSessions {
		if native.Backend == chatmodel.BackendDSH {
			native.Archived = archivedIDs[native.ID]
			a.store.nativeSessions[key] = native
		}
	}
	for _, native := range a.store.localIndex.Snapshot() {
		if native.Backend == chatmodel.BackendDSH {
			key := string(native.Backend) + ":" + native.ID
			if _, known := a.store.nativeSessions[key]; !known {
				a.store.nativeSessions[key] = native
			}
		}
	}
	a.store.nativeMu.Unlock()
	a.store.changes.publish(changeNavigation)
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
		a.store.nativeMu.RLock()
		native := a.store.nativeSessions[string(chat.Backend)+":"+chat.NativeSessionID]
		a.store.nativeMu.RUnlock()
		if !ok || !archivedIDs[chat.NativeSessionID] || !native.FormatKnown || native.RequiresMigration {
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
	if source != a.store.dshSourceEnvironment() {
		apiError(w, 503, "DeepSeek Harness directory is unavailable")
		return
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
	if err := a.store.observeDSHArchive(ctx, chat, directory, !restore); err != nil {
		apiError(w, 409, "Archive operation completed; conversation access changed")
		return
	}
	if err := admission(ctx); err != nil {
		apiError(w, 403, "Archive operation completed; conversation access changed")
		return
	}
	navigation, err := a.store.userNavigationProjection(identity.User.ID)
	if err != nil {
		apiError(w, 502, "Archive operation completed, but navigation could not be refreshed")
		return
	}
	apiJSON(w, 200, navigation)
}
