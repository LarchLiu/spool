package workspace

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type acpOperationsRunner interface {
	RenameACP(context.Context, agent.AgentRequest, string) (*agent.ACPStateSnapshot, error)
	ForkACP(context.Context, agent.AgentRequest) (agent.ForkedSession, error)
	StopAndWait(context.Context, string) error
}

// 高级操作使用同一聊天准入，修改必须显式提交。
func (a *App) acpOperationResponse(w http.ResponseWriter, r *http.Request, identity authIdentity, chat chatmodel.Session, action string) {
	if action != "fork" && chat.LocalSession || chat.AutomationChat || chat.ProjectPlugin != "" || chat.OriginKind == localAgentOrigin || !a.store.CanControlChat(identity.User.ID, chat.ID) {
		apiError(w, 403, "Chat is read-only")
		return
	}
	if action == "fork" && chat.Backend != chatmodel.BackendAntigravity {
		apiJSON(w, 409, map[string]string{"code": "acp_native_history_unavailable", "error": "A persisted ACP fork requires a native history reader for this Agent"})
		return
	}
	host, ok := a.runner.(acpOperationsRunner)
	if !ok {
		apiError(w, 409, "ACP operations are unavailable")
		return
	}
	if r.Method != http.MethodPost {
		apiError(w, 405, "Method not allowed")
		return
	}
	var title, turnID string
	switch action {
	case "rename":
		var input struct {
			Title string `json:"title"`
		}
		if !decodeJSON(w, r, &input) {
			return
		}
		title = strings.Join(strings.Fields(input.Title), " ")
		if title == "" || !utf8.ValidString(title) || utf8.RuneCountInString(title) > 200 || len(title) > 240 || strings.ContainsFunc(title, unicode.IsControl) {
			apiError(w, 400, "Enter a chat title of 1–200 characters (at most 240 bytes)")
			return
		}
	case "fork":
		var input struct {
			Backend chatmodel.Backend `json:"backend,omitempty"`
			Model   string            `json:"model,omitempty"`
			Effort  string            `json:"reasoning_effort,omitempty"`
			TurnID  string            `json:"turn_id,omitempty"`
		}
		if !decodeJSON(w, r, &input) {
			return
		}
		if input.Backend != "" && input.Backend != chat.Backend || input.Model != "" || input.Effort != "" {
			apiError(w, 409, "ACP supports same-Agent forks without model conversion")
			return
		}
		turnID = input.TurnID
		if !a.store.CanCreateChat(identity.User.ID, chat.ProjectID) {
			apiError(w, 403, "Cannot create a chat in this project")
			return
		}
	default:
		apiError(w, 404, "Unknown ACP operation")
		return
	}
	a.metadataMu.Lock()
	defer a.metadataMu.Unlock()
	a.turnMu.Lock()
	current, exists := a.store.getSession(chat.ID)
	if !exists || action != "fork" && current.LocalSession || current.NativeSessionID == "" || !a.enabled(current.Backend) || action == "fork" && current.Backend != chatmodel.BackendAntigravity || current.Status == chatmodel.StatusRunning || a.closing || a.updating || a.activeTurns[chat.ID] != nil || len(a.queuedMessages(chat.ID)) != 0 {
		a.turnMu.Unlock()
		apiError(w, 409, "Prepare this chat and finish its response; remove queued messages before this operation")
		return
	}
	a.liveMu.Lock()
	pending := false
	for _, approval := range a.approvals {
		if approval.chatID == chat.ID && !approval.decided {
			pending = true
			break
		}
	}
	a.liveMu.Unlock()
	if pending {
		a.turnMu.Unlock()
		apiError(w, 409, "Resolve pending approvals before this operation")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	ctx, control := a.registerTurn(ctx, chat.ID, "command:"+chatmodel.NewID())
	a.turns.Add(1)
	a.turnMu.Unlock()
	defer a.turns.Done()
	defer a.releaseTurn(chat.ID, control)
	if err := a.checkACPSource(ctx, identity, chat.ID); err != nil {
		apiError(w, 403, "Conversation access denied")
		return
	}
	current, _ = a.store.getSession(chat.ID)
	acquiredPath := current.NativeSessionPath
	releaseSource, err := a.acquireNativeSessionLease(current)
	if err != nil {
		apiError(w, 409, err.Error())
		return
	}
	defer releaseSource()
	if err := a.installACPChat(chat.ID, identity); err != nil {
		apiError(w, 409, "ACP operation cannot attach to this chat")
		return
	}
	directory, err := a.store.sessionDirectory(current)
	if err != nil {
		apiError(w, 409, "Project directory is unavailable")
		return
	}
	settings, err := a.store.agentConfigChoices(chat.ID)
	if err != nil {
		apiError(w, 500, "Could not read Agent configuration")
		return
	}
	var forkMessage, forkGeneration string
	if turnID != "" {
		forkMessage, forkGeneration, err = a.store.antigravityForkPoint(ctx, current, turnID)
		if err != nil {
			if errors.Is(err, errAntigravityForkSubagents) {
				apiJSON(w, 409, map[string]string{"code": "acp_reply_fork_unavailable", "error": errAntigravityForkSubagents.Error()})
				return
			}
			if errors.Is(err, errAntigravityForkUnavailable) {
				apiJSON(w, 409, map[string]string{"code": "acp_reply_fork_unavailable", "error": errAntigravityForkUnavailable.Error()})
				return
			}
			apiError(w, 500, "Could not resolve the selected reply")
			return
		}
		current, _ = a.store.getSession(chat.ID)
		if current.NativeSessionPath != "" && current.NativeSessionPath != acquiredPath {
			releaseResolved, lockErr := a.acquireNativeSessionLease(current)
			if lockErr != nil {
				apiError(w, 409, lockErr.Error())
				return
			}
			defer releaseResolved()
			acquiredPath = current.NativeSessionPath
		}
	}
	request := agent.AgentRequest{ChatID: chat.ID, Backend: current.Backend, NativeSessionID: current.NativeSessionID, WorkingDirectory: directory, ConfigOptions: settings,
		ForkThroughTurn: forkMessage,
		BeforeTranscript: func(ctx context.Context) error {
			if !a.enabled(current.Backend) {
				return errors.New("ACP profile is unavailable")
			}
			if err := a.checkACPSource(ctx, identity, chat.ID); err != nil {
				return err
			}
			if forkGeneration != "" {
				latest, err := agent.StatAntigravityHistory(ctx, current.NativeSessionPath)
				if err != nil || latest.Generation != forkGeneration {
					return errAntigravitySourceChanged
				}
			}
			return nil
		}}
	var state *agent.ACPStateSnapshot
	switch action {
	case "rename":
		state, err = host.RenameACP(ctx, request, title)
		if err == nil {
			if err = a.checkACPSource(ctx, identity, chat.ID); err == nil {
				confirmed := title
				if state != nil && state.Title != nil {
					confirmed = *state.Title
				}
				a.store.mu.Lock()
				var resultRows int64
				result, updateErr := a.store.db.ExecContext(ctx, `UPDATE sessions SET title=?,updated_at=MAX(updated_at+1,?) WHERE id=? AND native_session_id=?`, confirmed, time.Now().UnixMilli(), chat.ID, current.NativeSessionID)
				if updateErr == nil {
					resultRows, updateErr = result.RowsAffected()
				}
				a.store.mu.Unlock()
				err = updateErr
				if err == nil && resultRows != 1 {
					err = errors.New("ACP session changed during rename")
				}
			}
		}
	case "fork":
		if preflightErr := a.store.preflightACPFullFork(ctx, chat.ID, identity.User.ID, directory, identity); preflightErr != nil {
			if errors.Is(preflightErr, os.ErrPermission) {
				apiError(w, 403, "Chat is read-only")
				return
			}
			apiError(w, 409, "Prepare this chat and finish its response; remove queued messages before this operation")
			return
		}
		if err = host.StopAndWait(ctx, chat.ID); err != nil {
			break
		}
		var forked agent.ForkedSession
		forked, err = host.ForkACP(ctx, request)
		if err == nil {
			fork, saveErr := a.copyACPAdmittedFork(ctx, identity, current, control, forked.ID, directory)
			err = saveErr
			if err != nil {
				apiJSON(w, 409, map[string]string{"code": "remote_created_local_unsaved", "error": "Agent created a fork, but Spool could not save it; do not retry blindly"})
				return
			}
			fork, found := a.store.Get(fork.ID)
			if !found {
				apiError(w, 404, "Chat no longer exists")
				return
			}
			fork = a.snapshotForViewer(fork, identity.User.ID)
			a.store.setChatCapabilities(&fork, identity.User.ID)
			apiJSON(w, 201, transportWindow(r, fork))
			return
		}
	}
	if err != nil {
		if errors.Is(err, agent.ErrACPReplyForkUnavailable) {
			apiJSON(w, 409, map[string]string{"code": "acp_reply_fork_unavailable", "error": agent.ErrACPReplyForkUnavailable.Error()})
			return
		}
		apiJSON(w, 409, map[string]string{"code": "acp_operation_failed", "error": "ACP operation could not be confirmed; refresh history and current controls before retrying"})
		return
	}
	if state != nil {
		if err = a.store.setACPState(chat.ID, "", agent.PublicAgentState(state)); err != nil {
			apiError(w, 500, "Could not save Agent state")
			return
		}
	}
	a.store.changes.publish(changeNavigation)
	latest, found := a.store.Get(chat.ID)
	if !found {
		apiError(w, 404, "Chat no longer exists")
		return
	}
	a.store.setChatCapabilities(&latest, identity.User.ID)
	apiJSON(w, 200, sessionMetadata(latest))
}

func (a *App) copyACPAdmittedFork(ctx context.Context, identity authIdentity, source chatmodel.Session, control *turnControl, nativeID, directory string) (chatmodel.Session, error) {
	unsaved := chatmodel.Session{NativeSessionID: nativeID}
	// Serialize final local admission with shutdown, command replacement and
	// queued input. Remote success does not authorize a local metadata commit.
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	if ctx.Err() != nil || a.closing || a.updating || a.activeTurns[source.ID] != control || control == nil || !strings.HasPrefix(control.id, "command:") || len(a.queuedMessages(source.ID)) != 0 {
		return unsaved, agent.ErrACPOperationConflict
	}
	a.liveMu.Lock()
	pending := false
	for _, approval := range a.approvals {
		if approval.chatID == source.ID && !approval.decided {
			pending = true
			break
		}
	}
	a.liveMu.Unlock()
	if pending {
		return unsaved, agent.ErrACPOperationConflict
	}
	if err := a.checkACPSource(ctx, identity, source.ID); err != nil {
		return unsaved, err
	}
	current, exists := a.store.getSession(source.ID)
	if !exists || current.NativeSessionID != source.NativeSessionID || current.Backend != source.Backend || current.ProjectID != source.ProjectID || source.NativeSessionPath != "" && current.NativeSessionPath != source.NativeSessionPath {
		return unsaved, agent.ErrACPOperationConflict
	}
	return a.store.copyACPFullFork(ctx, source.ID, nativeID, identity.User.ID, directory, identity)
}
