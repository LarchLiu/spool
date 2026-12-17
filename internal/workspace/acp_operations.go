package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

var errACPHistoryUnavailable = errors.New("persisted ACP forks require a native history reader")

// Reuse the production visibility/control predicates inside the same SQLite
// transaction that saves fork metadata. Calling CanControlChat on s.db here
// would deadlock the single connection and leave a permission race before commit.
func acpOperationSource(ctx context.Context, tx *sql.Tx, sourceID, user string, create bool) (chatmodel.Session, error) {
	chat, err := scanSession(tx.QueryRowContext(ctx, `SELECT `+qualifiedSessionColumns+` FROM sessions s JOIN projects p ON p.id=s.project_id JOIN project_members m ON m.project_id=p.id AND m.user_id=? JOIN users u ON u.id=m.user_id
		WHERE s.id=? AND p.archived=0 AND u.disabled=0 AND `+visibleSessionSQL+` AND `+controllableSessionSQL+`
		AND (s.user_id=u.id OR p.shared_chats=1 OR EXISTS(SELECT 1 FROM chat_collaborators WHERE session_id=s.id AND user_id=u.id))`, user, sourceID))
	if errors.Is(err, sql.ErrNoRows) {
		return chat, os.ErrPermission
	}
	if err != nil {
		return chat, err
	}
	if !chat.Backend.IsACP() || chat.ProjectPlugin != "" || chat.Delegated || chat.Status == chatmodel.StatusRunning || !acp.ValidSessionID(chat.NativeSessionID) {
		return chat, agent.ErrACPOperationConflict
	}
	if create {
		var allowed bool
		if err = tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT access FROM project_member_own_access WHERE project_id=? AND user_id=?),'create')='create'`, chat.ProjectID, user).Scan(&allowed); err != nil {
			return chat, err
		}
		if !allowed {
			return chat, os.ErrPermission
		}
	}
	return chat, nil
}

func acpOperationLogin(ctx context.Context, tx *sql.Tx, identity authIdentity) error {
	now := time.Now()
	var user string
	err := tx.QueryRowContext(ctx, `SELECT u.id FROM auth_sessions a JOIN users u ON u.id=a.user_id`+authSessionFederationJoins+` WHERE `+validAuthSessionSQL, identity.TokenHash, now.UnixMilli(), now.Add(-federationOffline).UnixMilli()).Scan(&user)
	if err != nil || user != identity.User.ID {
		return os.ErrPermission
	}
	return nil
}

func acpFullForkSource(ctx context.Context, tx *sql.Tx, sourceID, nativeID, user, directory string) (chatmodel.Session, string, string, error) {
	source, err := acpOperationSource(ctx, tx, sourceID, user, true)
	if err != nil {
		return source, "", "", err
	}
	if source.Backend != chatmodel.BackendAntigravity {
		return source, "", "", errACPHistoryUnavailable
	}
	if nativeID != "" && nativeID == source.NativeSessionID {
		return source, "", "", errors.New("ACP fork must have a new native identity")
	}
	var root, state, cwd string
	if err = tx.QueryRowContext(ctx, `SELECT root_id,body FROM acp_chat_state WHERE chat_id=?`, sourceID).Scan(&root, &state); errors.Is(err, sql.ErrNoRows) && source.LocalSession {
		root, state, err = source.NativeSessionID, "{}", nil
	} else if err == nil && source.LocalSession && root == "" {
		root = source.NativeSessionID
		if state == "" {
			state = "{}"
		}
	}
	if err != nil {
		return source, "", "", err
	}
	if root != source.NativeSessionID {
		return source, "", "", agent.ErrACPOperationConflict
	}
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT directory FROM local_sessions WHERE session_id=s.id),(SELECT directory FROM session_workspaces WHERE session_id=s.id),p.path) FROM sessions s JOIN projects p ON p.id=s.project_id WHERE s.id=?`, sourceID).Scan(&cwd); err != nil {
		return source, "", "", err
	}
	if directory != "" && directory != cwd {
		return source, "", "", agent.ErrACPOperationConflict
	}
	return source, cwd, state, nil
}

func (s *Store) preflightACPFullFork(ctx context.Context, sourceID, user, directory string, identity authIdentity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, _, _, err = acpFullForkSource(ctx, tx, sourceID, "", user, directory); err != nil {
		return err
	}
	return acpOperationLogin(ctx, tx, identity)
}

// Remote fork creation has already succeeded. Only metadata is saved here;
// the new native history must be independently located, never copied from the
// source. Errors retain the opaque remote ID and must not trigger a retry or
// deletion of provider-owned history. The optional identity preserves existing
// callers while allowing HTTP admission to recheck login in the commit tx.
func (s *Store) copyACPFullFork(ctx context.Context, sourceID, nativeID, user, directory string, identities ...authIdentity) (chat chatmodel.Session, err error) {
	chat.NativeSessionID = nativeID
	if !acp.ValidSessionID(nativeID) {
		return chat, errors.New("invalid ACP fork identity")
	}
	// Native location may read settings on the same DB connection. Release the
	// preflight transaction and mutex before invoking it, then recheck metadata.
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return chat, err
	}
	source, cwd, _, err := acpFullForkSource(ctx, tx, sourceID, nativeID, user, directory)
	_ = tx.Rollback()
	s.mu.Unlock()
	if err != nil {
		return chat, err
	}
	path, native, err := s.locateAntigravityHistory(ctx, nativeID, cwd)
	if err != nil {
		return chat, err
	}
	if path == "" || native.SessionID != nativeID || canonicalDirectory(native.Directory) != canonicalDirectory(cwd) {
		return chat, agent.ErrACPOperationConflict
	}
	fallbackCaps := s.effectiveACPCapabilities(source)

	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err = s.db.BeginTx(ctx, nil)
	if err != nil {
		return chat, err
	}
	defer tx.Rollback()
	current, currentCwd, body, err := acpFullForkSource(ctx, tx, sourceID, nativeID, user, directory)
	if err != nil {
		return chat, err
	}
	if current.ProjectID != source.ProjectID || current.Backend != source.Backend || current.NativeSessionID != source.NativeSessionID || current.NativeSessionPath != source.NativeSessionPath || current.UpdatedAt != source.UpdatedAt || currentCwd != cwd {
		return chat, agent.ErrACPOperationConflict
	}
	for _, identity := range identities {
		if identity.User.ID != user {
			return chat, os.ErrPermission
		}
		if err = acpOperationLogin(ctx, tx, identity); err != nil {
			return chat, err
		}
	}
	var previous chatmodel.AgentState
	if err = json.Unmarshal([]byte(body), &previous); err != nil {
		return chat, err
	}
	status := "disconnected"
	unnegotiated := body == "{}" || previous.Status == "" || previous.Status == "not_prepared" || previous.Status == "native_history" ||
		(previous.Status == "auth_required" || previous.Status == "unavailable") && !hasNegotiatedACPCapabilities(previous.Capabilities)
	if unnegotiated {
		previous.Capabilities = fallbackCaps
		if !hasNegotiatedACPCapabilities(previous.Capabilities) {
			status = "not_prepared"
		}
	}
	state := &chatmodel.AgentState{Status: status, ConfigOptions: previous.ConfigOptions, Capabilities: previous.Capabilities}
	state.Capabilities.HistoryBind = current.Backend == chatmodel.BackendAntigravity
	encoded, err := json.Marshal(state)
	if err != nil {
		return chat, err
	}
	now := time.Now().UnixMilli()
	chat = chatmodel.Session{ID: chatmodel.NewID(), UserID: user, ProjectID: current.ProjectID, Title: current.Title, Backend: current.Backend, NativeSessionID: nativeID, NativeSessionPath: path, Model: current.Model, ReasoningEffort: current.ReasoningEffort, Status: chatmodel.StatusReady, CreatedAt: now, UpdatedAt: now, OriginKind: "user"}
	if err = insertSession(tx, chat); err != nil {
		return chat, err
	}
	if err = s.saveAntigravityBinding(tx, chat, native, cwd); err != nil {
		return chat, err
	}
	if err = copyNativePrompts(tx, sourceID, chat.ID); err != nil {
		return chat, err
	}
	if err = copyChatMCPSelection(tx, sourceID, &chat); err != nil {
		return chat, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, chat.ID, cwd); err != nil {
		return chat, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO acp_chat_state(chat_id,root_id,body) VALUES(?,?,?)`, chat.ID, nativeID, string(encoded)); err != nil {
		return chat, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO agent_chat_config(chat_id,body) SELECT ?,body FROM agent_chat_config WHERE chat_id=?`, chat.ID, sourceID); err != nil {
		return chat, err
	}
	if err = tx.Commit(); err != nil {
		return chat, err
	}
	chat.AgentState = state
	s.changes.publish(changeNavigation)
	return chat, nil
}
