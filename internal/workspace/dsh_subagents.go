package workspace

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// Bound discovery as well as control: an unresponsive native host must not keep
// an HTTP request open indefinitely. Allow time for the runner's stop polling.
const dshSubagentRequestTimeout = 15 * time.Second

var (
	errDSHSubagentAccessDenied = errors.New("Conversation access denied")
	errDSHSubagentChatChanged  = errors.New("DeepSeek Harness conversation changed")
)

type dshSubagentRunner interface {
	DSHSubagents(context.Context, agent.AgentRequest) (agent.DSHSubagentTree, error)
	DSHInterruptSubagent(context.Context, agent.AgentRequest, string) (agent.DSHSubagentInterruptResult, error)
	DSHSelectSubagentModel(context.Context, agent.AgentRequest, string, string, string, string) (agent.DSHSubagentSelectModelResult, error)
}

func (a *App) dshSubagentRequest(chat chatmodel.Session, identity authIdentity, requireControl bool) (agent.AgentRequest, error) {
	if !a.dshCommandChat(chat) || !a.enabled(chat.Backend) || a.store.nativeSessionArchived(chat.Backend, chat.NativeSessionID) {
		return agent.AgentRequest{}, errDSHSubagentChatChanged
	}
	if err := a.store.checkDSHBinding(chat); err != nil {
		return agent.AgentRequest{}, errDSHSubagentChatChanged
	}
	directory, err := a.store.sessionDirectory(chat)
	if err != nil {
		return agent.AgentRequest{}, errDSHSubagentChatChanged
	}
	source := a.store.dshSourceEnvironment()
	req := agent.AgentRequest{
		ChatID:           chat.ID,
		Backend:          chat.Backend,
		NativeSessionID:  chat.NativeSessionID,
		WorkingDirectory: directory,
	}
	req.BeforeTranscript = func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		latest, exists := a.store.getSession(chat.ID)
		if !exists || !a.dshCommandChat(latest) || latest.ProjectID != chat.ProjectID || latest.NativeSessionID != chat.NativeSessionID || !a.enabled(latest.Backend) || a.store.dshSourceEnvironment() != source || a.store.nativeSessionArchived(latest.Backend, latest.NativeSessionID) {
			return errDSHSubagentChatChanged
		}
		current, err := a.store.authenticateHash(identity.TokenHash)
		if err != nil || current.User.ID != identity.User.ID {
			return errDSHSubagentAccessDenied
		}
		if requireControl {
			if !a.store.CanControlChat(current.User.ID, latest.ID) {
				return errDSHSubagentAccessDenied
			}
		} else if !a.store.CanAccessChat(current.User.ID, latest.ID) {
			return errDSHSubagentAccessDenied
		}
		if err := a.store.checkDSHBinding(latest); err != nil {
			return errDSHSubagentChatChanged
		}
		currentDirectory, err := a.store.sessionDirectory(latest)
		if err != nil || !sameCleanPath(directory, currentDirectory) {
			return errDSHSubagentChatChanged
		}
		return nil
	}
	return req, nil
}

// Native errors can carry provider credentials, paths, or remote diagnostics.
// Expose only stable public messages, including when a sentinel is wrapped.
func dshSubagentError(w http.ResponseWriter, err error, interrupt *agent.DSHSubagentInterruptResult) {
	switch {
	case errors.Is(err, errDSHSubagentAccessDenied):
		apiError(w, http.StatusForbidden, errDSHSubagentAccessDenied.Error())
	case errors.Is(err, errDSHSubagentChatChanged):
		apiError(w, http.StatusConflict, errDSHSubagentChatChanged.Error())
	case errors.Is(err, agent.ErrDSHSubagentNotFound):
		apiError(w, http.StatusNotFound, "DeepSeek Harness subagent was not found")
	case errors.Is(err, agent.ErrDSHSubagentUnauthorized):
		apiError(w, http.StatusForbidden, "DeepSeek Harness subagent does not belong to this conversation")
	case errors.Is(err, agent.ErrDSHSubagentUnsupported):
		apiError(w, http.StatusConflict, "DeepSeek Harness subagent does not support this operation")
	case errors.Is(err, agent.ErrDSHSubagentStopUnconfirmed):
		result := agent.DSHSubagentInterruptResult{}
		if interrupt != nil {
			result = *interrupt
		}
		apiJSON(w, http.StatusGatewayTimeout, map[string]any{
			"error":            "DeepSeek Harness subagent stop is unconfirmed",
			"code":             "subagent_stop_unconfirmed",
			"child_session_id": result.ChildSessionID,
			"accepted":         result.Accepted,
			"stopped":          false,
		})
	case errors.Is(err, agent.ErrDSHSubagentModelUnconfirmed):
		apiJSON(w, http.StatusBadGateway, map[string]any{
			"error": "DeepSeek Harness subagent model selection is unconfirmed",
			"code":  "subagent_model_unconfirmed",
		})
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		apiError(w, http.StatusGatewayTimeout, "DeepSeek Harness subagent request did not complete")
	default:
		apiError(w, http.StatusBadGateway, "DeepSeek Harness subagent request failed")
	}
}

func (a *App) dshSubagentResponse(w http.ResponseWriter, r *http.Request, id authIdentity, chat chatmodel.Session, action string) {
	var childID, verb string
	requireControl := action != "subagents"
	path := "/api/chats/" + chat.ID + "/subagents"
	if !requireControl {
		if r.URL.EscapedPath() != path {
			apiError(w, http.StatusNotFound, "not found")
			return
		}
		if r.Method != http.MethodGet {
			apiError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
	} else {
		// action 来自已解码的 URL.Path；先在转义路径切出操作，避免把 opaque ID 的 %2F 当成路由分隔符。
		rest, ok := strings.CutPrefix(r.URL.EscapedPath(), path+"/")
		separator := strings.LastIndex(rest, "/")
		if !ok || separator <= 0 {
			apiError(w, http.StatusNotFound, "not found")
			return
		}
		escapedChild := rest[:separator]
		verb = rest[separator+1:]
		// ID 必须是单一转义段，操作必须是字面量；额外路径、转义操作与尾随斜杠仍然无效。
		if strings.Contains(escapedChild, "/") || (verb != "interrupt" && verb != "model") {
			apiError(w, http.StatusNotFound, "not found")
			return
		}
		var err error
		childID, err = url.PathUnescape(escapedChild)
		if err != nil || strings.TrimSpace(childID) == "" {
			apiError(w, http.StatusNotFound, "not found")
			return
		}
		if r.Method != http.MethodPost {
			apiError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
	}
	if !a.dshCommandChat(chat) {
		apiError(w, http.StatusConflict, "DeepSeek Harness subagents are unavailable for this conversation")
		return
	}
	if requireControl && !a.store.CanControlChat(id.User.ID, chat.ID) {
		apiError(w, http.StatusForbidden, "Chat is read-only")
		return
	}
	if strings.TrimSpace(chat.NativeSessionID) == "" {
		if requireControl {
			apiError(w, http.StatusNotFound, "DeepSeek Harness subagent was not found")
		} else {
			apiJSON(w, http.StatusOK, agent.DSHSubagentTree{Subagents: []agent.DSHSubagent{}})
		}
		return
	}
	runner, ok := a.runner.(dshSubagentRunner)
	if !ok {
		apiError(w, http.StatusServiceUnavailable, "DeepSeek Harness subagent control is unavailable")
		return
	}
	req, err := a.dshSubagentRequest(chat, id, requireControl)
	if err != nil {
		dshSubagentError(w, err, nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), dshSubagentRequestTimeout)
	defer cancel()
	if err := req.BeforeTranscript(ctx); err != nil {
		dshSubagentError(w, err, nil)
		return
	}

	if !requireControl {
		tree, err := runner.DSHSubagents(ctx, req)
		if accessErr := req.BeforeTranscript(ctx); accessErr != nil {
			dshSubagentError(w, accessErr, nil)
			return
		}
		if err != nil {
			dshSubagentError(w, err, nil)
			return
		}
		if !a.store.CanControlChat(id.User.ID, chat.ID) {
			// Do not mutate a runner's shared/cached tree when redacting controls.
			tree.Subagents = append([]agent.DSHSubagent{}, tree.Subagents...)
			for i := range tree.Subagents {
				tree.Subagents[i].CanInterrupt = false
				tree.Subagents[i].CanSelectModel = false
			}
			tree.Models = nil
		}
		if tree.Subagents == nil {
			tree.Subagents = []agent.DSHSubagent{}
		}
		apiJSON(w, http.StatusOK, tree)
		return
	}

	switch verb {
	case "interrupt":
		result, err := runner.DSHInterruptSubagent(ctx, req, childID)
		if accessErr := req.BeforeTranscript(ctx); accessErr != nil {
			// Preserve a receipt if cancellation follows an accepted interrupt.
			if result.Accepted && (errors.Is(accessErr, context.DeadlineExceeded) || errors.Is(accessErr, context.Canceled)) {
				err = agent.ErrDSHSubagentStopUnconfirmed
			} else {
				dshSubagentError(w, accessErr, nil)
				return
			}
		}
		if result.Accepted && !result.Stopped || err == nil && (!result.Accepted || !result.Stopped) {
			err = agent.ErrDSHSubagentStopUnconfirmed
		}
		if err != nil {
			dshSubagentError(w, err, &result)
			return
		}
		apiJSON(w, http.StatusOK, result)
	case "model":
		var input struct {
			Provider        string `json:"provider"`
			Model           string `json:"model"`
			ReasoningEffort string `json:"reasoning_effort,omitempty"`
		}
		if !decodeJSON(w, r, &input) {
			return
		}
		input.Provider = strings.TrimSpace(input.Provider)
		input.Model = strings.TrimSpace(input.Model)
		input.ReasoningEffort = strings.TrimSpace(input.ReasoningEffort)
		if input.Provider == "" || input.Model == "" {
			apiError(w, http.StatusBadRequest, "provider and model are required")
			return
		}
		result, err := runner.DSHSelectSubagentModel(ctx, req, childID, input.Provider, input.Model, input.ReasoningEffort)
		if accessErr := req.BeforeTranscript(ctx); accessErr != nil {
			dshSubagentError(w, accessErr, nil)
			return
		}
		if err == nil && (result.Selected.Provider == "" || result.Selected.Model == "") {
			err = agent.ErrDSHSubagentModelUnconfirmed
		}
		if err != nil {
			dshSubagentError(w, err, nil)
			return
		}
		apiJSON(w, http.StatusOK, result)
	}
}
