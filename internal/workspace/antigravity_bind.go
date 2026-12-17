package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

var errAntigravitySourceChanged = errors.New("native history changed; refresh the source")

func (s *Store) antigravityProfileRevision(directory string) (string, error) {
	profile, err := antigravityProfileFromReader(s.db)
	if err != nil {
		return "", err
	}
	return antigravityProfileFingerprint(profile, directory)
}

// 已绑定会话的读取和继续都依赖原生来源。
func (s *Store) checkAntigravityBinding(ctx context.Context, chatID string) error {
	chat, ok := s.getSession(chatID)
	if !ok {
		return os.ErrNotExist
	}
	if chat.Backend != chatmodel.BackendAntigravity {
		return nil
	}
	var bound bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM antigravity_native_bindings WHERE chat_id=?)`, chatID).Scan(&bound); err != nil {
		return err
	}
	if !bound && !chat.LocalSession {
		return ctx.Err()
	}
	resolved, err := s.resolveAntigravitySession(ctx, chat)
	if err != nil {
		return err
	}
	current, err := agent.StatAntigravityHistory(ctx, resolved.NativeSessionPath)
	if err != nil {
		return errors.New("Antigravity native history is unavailable")
	}
	return s.checkAntigravitySource(ctx, resolved, current.Directory)
}

func (s *Store) bindAntigravityHistory(ctx context.Context, user, project, source, version string, admission func() error) (chatmodel.Session, error) {
	if !chatmodel.ValidID(project) || !chatmodel.ValidID(source) || !validHistoryVersion(version) {
		return chatmodel.Session{}, errors.New("invalid native binding")
	}
	if admission != nil {
		if err := admission(); err != nil {
			return chatmodel.Session{}, err
		}
	}
	if !s.CanAccessChat(user, source) || !s.CanCreateChat(user, project) {
		return chatmodel.Session{}, os.ErrPermission
	}
	original, ok := s.getSession(source)
	if !ok || !original.LocalSession || original.Backend != chatmodel.BackendAntigravity || original.ProjectID != project {
		return chatmodel.Session{}, os.ErrPermission
	}
	var existing string
	err := s.db.QueryRowContext(ctx, `SELECT chat_id FROM antigravity_history_bindings WHERE source_id=? AND project_id=?`, source, project).Scan(&existing)
	if err == nil {
		if !s.CanAccessChat(user, existing) {
			return chatmodel.Session{}, os.ErrPermission
		}
		chat, found := s.Get(existing)
		if !found {
			return chatmodel.Session{}, os.ErrNotExist
		}
		return chat, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return chatmodel.Session{}, err
	}
	// 元信息绑定只校验文件身份与版本，不解析整份 protobuf 正文（由返回前的 getContext 读取一次）。
	resolved, err := s.resolveAntigravitySession(ctx, original)
	if err != nil {
		return chatmodel.Session{}, err
	}
	native, err := agent.StatAntigravityHistory(ctx, resolved.NativeSessionPath)
	if err != nil {
		return chatmodel.Session{}, err
	}
	if native.SessionID != resolved.NativeSessionID {
		return chatmodel.Session{}, os.ErrPermission
	}
	if native.Generation != version {
		return chatmodel.Session{}, errAntigravitySourceChanged
	}
	if err = s.checkAntigravitySource(ctx, resolved, native.Directory); err != nil {
		return chatmodel.Session{}, err
	}
	resources, err := s.ChatLibrary(project, source, "")
	if err != nil {
		return chatmodel.Session{}, err
	}
	resourcesRevision, err := antigravityHistoryResourceFingerprint(resources)
	if err != nil {
		return chatmodel.Session{}, err
	}
	revision, err := s.antigravityProfileRevision(native.Directory)
	if err != nil {
		return chatmodel.Session{}, err
	}
	title := localSessionTitle(agent.RedactACPText(native.Title, resources))
	if title == "" {
		title = "Antigravity"
	}

	// 序列化发现/绑定；仅在写事务内持锁校验与提交。
	s.localScanMu.Lock()
	defer s.localScanMu.Unlock()
	s.mu.Lock()
	locked := true
	defer func() {
		if locked {
			s.mu.Unlock()
		}
	}()
	if admission != nil {
		if err = admission(); err != nil {
			return chatmodel.Session{}, err
		}
	}
	latest, ok := s.getSession(source)
	if !ok || latest.NativeSessionPath != resolved.NativeSessionPath || latest.NativeSessionID != native.SessionID || latest.ProjectID != project {
		return chatmodel.Session{}, errAntigravitySourceChanged
	}
	if err = s.checkAntigravitySource(ctx, latest, native.Directory); err != nil {
		return chatmodel.Session{}, err
	}
	currentResources, err := s.antigravityHistoryResourceRevision(project, source)
	if err != nil {
		return chatmodel.Session{}, err
	}
	if currentResources != resourcesRevision {
		return chatmodel.Session{}, errAntigravitySourceChanged
	}
	now := time.Now().UnixMilli()
	chat := chatmodel.Session{ID: chatmodel.NewID(), UserID: user, ProjectID: project, Title: title, Backend: chatmodel.BackendAntigravity, NativeSessionID: native.SessionID, NativeSessionPath: resolved.NativeSessionPath, CreatedAt: now, UpdatedAt: now, Status: chatmodel.StatusCompleted, OriginKind: "user"}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return chat, err
	}
	defer tx.Rollback()
	// 同一个源只能绑定一次；并发重试不能创建第二个 canonical chat。
	err = tx.QueryRowContext(ctx, `SELECT chat_id FROM antigravity_history_bindings WHERE source_id=?`, source).Scan(&existing)
	if err == nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		locked = false
		if !s.CanAccessChat(user, existing) {
			return chatmodel.Session{}, os.ErrPermission
		}
		result, found := s.getContext(ctx, existing)
		if !found {
			return chatmodel.Session{}, os.ErrNotExist
		}
		return result, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return chat, err
	}
	var permitted bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sessions s JOIN projects p ON p.id=s.project_id JOIN project_members m ON m.project_id=p.id JOIN users u ON u.id=m.user_id WHERE s.id=? AND p.id=? AND m.user_id=? AND u.disabled=0 AND p.archived=0 AND COALESCE((SELECT access FROM project_member_own_access WHERE project_id=p.id AND user_id=u.id),'create')='create' AND `+visibleSessionSQL+`)`, source, project, user).Scan(&permitted); err != nil || !permitted {
		return chat, os.ErrPermission
	}
	profile, err := antigravityProfileFromReader(tx)
	if err != nil {
		return chat, err
	}
	currentRevision, err := antigravityProfileFingerprint(profile, native.Directory)
	if err != nil || currentRevision != revision {
		return chat, errAntigravitySourceChanged
	}
	if current, e := agent.StatAntigravityHistory(ctx, resolved.NativeSessionPath); e != nil || current.Generation != version || current.Identity != native.Identity {
		return chat, errAntigravitySourceChanged
	}
	if err = insertSession(tx, chat); err != nil {
		return chat, err
	}
	if err = copyChatMCPSelection(tx, source, &chat); err != nil {
		return chat, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, chat.ID, canonicalDirectory(native.Directory)); err != nil {
		return chat, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO antigravity_history_bindings(source_id,project_id,chat_id,source_version) VALUES(?,?,?,?)`, source, project, chat.ID, version); err != nil {
		return chat, err
	}
	if err = s.saveAntigravityBinding(tx, chat, native, native.Directory); err != nil {
		return chat, err
	}
	state := &chatmodel.AgentState{Status: "not_prepared", ConfigOptions: []chatmodel.AgentConfigOption{}, Capabilities: chatmodel.AgentCapabilities{HistoryBind: true}}
	body, err := json.Marshal(state)
	if err != nil {
		return chat, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO acp_chat_state(chat_id,root_id,body) VALUES(?,?,?)`, chat.ID, native.SessionID, string(body)); err != nil {
		return chat, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO antigravity_history_state VALUES(?,?,?,?)`, chat.ID, version, "pending", 0); err != nil {
		return chat, err
	}
	if err = s.notify(tx.Commit(), changeNavigation); err != nil {
		return chat, err
	}
	s.mu.Unlock()
	locked = false
	result, ok := s.getContext(ctx, chat.ID)
	if !ok {
		return chat, os.ErrNotExist
	}
	return result, nil
}

func (a *App) antigravityBindResponse(w http.ResponseWriter, r *http.Request, identity authIdentity) {
	if !clientAgentProfiles(r) {
		agentProfilesRequired(w)
		return
	}
	if r.Method != http.MethodPost {
		apiError(w, 405, "Method not allowed")
		return
	}
	var input struct {
		ProjectID     string `json:"project_id"`
		SourceID      string `json:"source_id"`
		SourceVersion string `json:"source_version"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if source, ok := a.store.getSession(input.SourceID); ok && source.Backend == chatmodel.BackendDSH {
		a.dshBindResponse(w, r, identity, input.ProjectID, input.SourceID, input.SourceVersion)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	chat, err := a.store.bindAntigravityHistory(ctx, identity.User.ID, input.ProjectID, input.SourceID, input.SourceVersion, func() error {
		current, e := a.store.authenticateHash(identity.TokenHash)
		if e != nil || current.User.ID != identity.User.ID {
			return os.ErrPermission
		}
		return nil
	})
	if err != nil {
		switch {
		case errors.Is(err, os.ErrPermission):
			apiError(w, 403, "Native history access denied")
		case errors.Is(err, errAntigravitySourceChanged):
			apiError(w, 409, "Native history changed; refresh and retry")
		default:
			apiError(w, 400, "Native history binding is unavailable")
		}
		return
	}
	if !a.store.CanAccessChat(identity.User.ID, chat.ID) {
		apiError(w, 403, "Native history access denied")
		return
	}
	a.store.setChatCapabilities(&chat, identity.User.ID)
	status, skipped := "complete", 0
	if chat.NativeHistory != nil {
		status, skipped = chat.NativeHistory.Status, chat.NativeHistory.SkippedSteps
	}
	varyAgentProfiles(w)
	metadata := map[string]any{"status": status, "skipped_steps": skipped}
	response := map[string]any{"chat": chat, "binding": metadata}
	apiJSON(w, 200, response)
}
