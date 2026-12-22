package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"spool/internal/agent"
	"spool/internal/builtinskills"
	"spool/internal/i18n"
	chatmodel "spool/internal/model"
)

var (
	errDSHCommandAccessDenied = errors.New("Conversation access denied")
	errDSHCommandChatChanged  = errors.New("DeepSeek Harness conversation changed")
)

func dshCommandPrecheckError(w http.ResponseWriter, err error, readOnly bool) {
	switch {
	case errors.Is(err, errDSHCommandAccessDenied):
		apiError(w, http.StatusForbidden, "Conversation access denied")
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		if readOnly {
			permissionDiscoveryUnavailable(w)
		} else {
			apiError(w, http.StatusGatewayTimeout, "DeepSeek Harness command request did not complete")
		}
	default:
		apiError(w, http.StatusConflict, "DeepSeek Harness conversation changed")
	}
}

// 原生命令与 Skills 不使用 Library 资源，也不复用 CLI 的控制执行路径。
type dshCommandRunner interface {
	DSHCommands(context.Context, agent.AgentRequest) ([]chatmodel.SlashCommand, bool, error)
	DSHCommand(context.Context, agent.AgentRequest, string) (agent.DSHCommandResult, error)
	DSHValidateSkill(context.Context, agent.AgentRequest, string, ...bool) error
}

func (a *App) dshCommandChat(chat chatmodel.Session) bool {
	return chat.Backend == chatmodel.BackendDSH && !chat.LocalSession && chat.OriginKind != "local" && chat.OriginKind != localAgentOrigin && !chat.AutomationChat && chat.ProjectPlugin == "" && !a.store.isRemoteDelegatedChat(chat.ID)
}

// 同时钉住 Spool 授权、来源 home 与真实原生会话；目录缓存不能替代此检查。
func (a *App) dshCommandRequest(chat chatmodel.Session, identity *authIdentity, idle bool) (agent.AgentRequest, error) {
	if !a.dshCommandChat(chat) || !a.enabled(chat.Backend) || a.store.nativeSessionArchived(chat.Backend, chat.NativeSessionID) {
		return agent.AgentRequest{}, errors.New("DeepSeek Harness command or Skill is unavailable")
	}
	if err := a.store.checkDSHBinding(chat); err != nil {
		return agent.AgentRequest{}, err
	}
	directory, err := a.store.sessionDirectory(chat)
	if err != nil {
		return agent.AgentRequest{}, err
	}
	source := a.store.dshSourceEnvironment()
	request := agent.AgentRequest{ChatID: chat.ID, Backend: chat.Backend, NativeSessionID: chat.NativeSessionID, WorkingDirectory: directory}
	request.BeforeTranscript = func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		latest, exists := a.store.getSession(chat.ID)
		if !exists || !a.dshCommandChat(latest) || latest.ProjectID != chat.ProjectID || latest.NativeSessionID != chat.NativeSessionID || !a.enabled(latest.Backend) || a.store.dshSourceEnvironment() != source || a.store.nativeSessionArchived(latest.Backend, latest.NativeSessionID) {
			return errDSHCommandChatChanged
		}
		if identity != nil {
			current, err := a.store.authenticateHash(identity.TokenHash)
			if err != nil || current.User.ID != identity.User.ID || !a.store.CanControlChat(identity.User.ID, latest.ID) {
				return errDSHCommandAccessDenied
			}
		}
		if err := a.store.checkDSHBinding(latest); err != nil {
			return errDSHCommandChatChanged
		}
		currentDirectory, err := a.store.sessionDirectory(latest)
		if err != nil || !sameCleanPath(directory, currentDirectory) || idle && (latest.Status == chatmodel.StatusRunning || len(a.queuedMessages(chat.ID)) > 0) {
			return errDSHCommandChatChanged
		}
		return nil
	}
	return request, nil
}

// GET 只读原生 Skills 和已有命令快照，不准备、恢复或建立原生会话。
func (a *App) dshCommandsResponse(w http.ResponseWriter, r *http.Request, user, projectID, plugin string) {
	varyAgentProfiles(w)
	id := r.URL.Query().Get("chat_id")
	catalog := func(commands []chatmodel.SlashCommand, ready bool) {
		commands = dshCatalogForClient(r, commands)
		if commands == nil {
			commands = []chatmodel.SlashCommand{}
		}
		response := map[string]any{
			"backend":        chatmodel.BackendDSH,
			"modes":          []chatmodel.PermissionMode{},
			"commands":       commands,
			"commandSource":  "native",
			"commands_ready": ready,
		}
		if a.dshMCPBridgeEnabled() && clientDSHLibrary(r) {
			libCatalog, merged, err := a.dshLibraryCatalogAndCommands(projectID, id, commands)
			if err != nil {
				apiError(w, http.StatusInternalServerError, "Could not load Library resources")
				return
			}
			response["commands"] = merged
			response["library"] = libCatalog
		}
		apiJSON(w, http.StatusOK, response)
	}
	if plugin != "" {
		apiError(w, http.StatusForbidden, "Chat is read-only")
		return
	}
	if id == "" {
		if !a.store.CanCreateChat(user, projectID) {
			apiError(w, http.StatusNotFound, "聊天不存在")
			return
		}
		catalog(nil, false)
		return
	}
	chat, ok := a.store.getSession(id)
	if !ok || !a.store.CanAccessChat(user, id) || chat.ProjectID != projectID || !a.dshCommandChat(chat) || !a.store.CanControlChat(user, id) {
		apiError(w, http.StatusNotFound, "聊天不存在")
		return
	}
	identity, err := a.identity(r)
	if err != nil || identity.User.ID != user {
		apiError(w, http.StatusUnauthorized, "请先登录")
		return
	}
	request, err := a.dshCommandRequest(chat, &identity, false)
	if err != nil {
		apiError(w, http.StatusConflict, "DeepSeek Harness command or Skill is unavailable")
		return
	}
	if chat.NativeSessionID == "" {
		catalog(nil, false)
		return
	}
	runner, ok := a.store.dshRunner().(dshCommandRunner)
	if !ok {
		permissionDiscoveryUnavailable(w)
		return
	}
	a.turnMu.Lock()
	if a.closing || a.updating {
		a.turnMu.Unlock()
		apiError(w, http.StatusServiceUnavailable, "agent service is stopping")
		return
	}
	// 只读目录由 runner 前后核验来源，不与执行命令争抢原生会话租约。
	a.turns.Add(1)
	a.turnMu.Unlock()
	defer a.turns.Done()
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := request.BeforeTranscript(ctx); err != nil {
		dshCommandPrecheckError(w, err, true)
		return
	}
	commands, ready, err := runner.DSHCommands(ctx, request)
	if err != nil {
		if errors.Is(err, errDSHCommandAccessDenied) || errors.Is(err, errDSHCommandChatChanged) {
			dshCommandPrecheckError(w, err, true)
			return
		}
		// 确定性目录与来源拒绝保留错误码，客户端只能显式重读，不能按 5xx 自动恢复。
		status, code := http.StatusBadGateway, "invalid_permission_catalog"
		if errors.Is(err, agent.ErrDSHCommandSourceRejected) {
			status, code = http.StatusConflict, "dsh_source_rejected"
		} else if !errors.Is(err, agent.ErrDSHCommandCatalogInvalid) {
			permissionDiscoveryUnavailable(w)
			return
		}
		apiJSON(w, status, map[string]string{
			"error": i18n.Translate(w.Header().Get("Content-Language"), "Permission discovery is unavailable"),
			"code":  code,
		})
		return
	}
	if err := request.BeforeTranscript(ctx); err != nil {
		dshCommandPrecheckError(w, err, true)
		return
	}
	catalog(commands, ready)
}

func (a *App) dshCommandResponse(w http.ResponseWriter, r *http.Request, chat chatmodel.Session, identity authIdentity) {
	var input struct {
		Command       string `json:"command"`
		ExecutionMode string `json:"execution_mode,omitempty"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	slash := chatmodel.ParseSlashCommand(input.Command)
	if slash == nil || len(input.Command) > chatmodel.MaxMessageBytes || !utf8.ValidString(input.Command) || strings.ContainsRune(input.Command, '\x00') {
		apiError(w, http.StatusBadRequest, "Invalid native control command")
		return
	}
	if input.ExecutionMode != "" {
		if input.ExecutionMode != "operation" || !(clientDSHCompact(r) || clientDSHGoal(r)) {
			apiError(w, http.StatusBadRequest, "Unsupported native command execution mode")
			return
		}
		a.dshOperationResponse(w, r, chat, identity, strings.TrimSpace(input.Command))
		return
	}
	runner, ok := a.store.dshRunner().(dshCommandRunner)
	if !ok {
		apiError(w, http.StatusConflict, "DeepSeek Harness command or Skill is unavailable")
		return
	}
	a.turnMu.Lock()
	latest, exists := a.store.getSession(chat.ID)
	if !exists || !a.dshCommandChat(latest) || latest.NativeSessionID == "" || !a.store.CanControlChat(identity.User.ID, chat.ID) || a.closing || a.updating || latest.Status == chatmodel.StatusRunning || a.activeTurns[chat.ID] != nil || len(a.queuedMessages(chat.ID)) > 0 {
		a.turnMu.Unlock()
		apiError(w, http.StatusConflict, "Wait for the running response before using agent commands")
		return
	}
	chat = latest
	release, err := a.acquireNativeSessionLease(chat)
	if err != nil {
		a.turnMu.Unlock()
		apiError(w, http.StatusConflict, "DeepSeek Harness native session is busy")
		return
	}
	defer release()
	parent, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	ctx, control := a.registerTurn(parent, chat.ID, "command:"+chatmodel.NewID())
	a.turns.Add(1)
	a.turnMu.Unlock()
	defer a.turns.Done()
	defer a.releaseTurn(chat.ID, control)
	request, err := a.dshCommandRequest(chat, &identity, true)
	if err != nil {
		apiError(w, http.StatusConflict, "DeepSeek Harness command or Skill is unavailable")
		return
	}
	saved, err := a.store.agentConfigChoices(chat.ID)
	if err != nil {
		apiError(w, http.StatusInternalServerError, "Could not read Agent configuration")
		return
	}
	request.ConfigDefaults = saved
	permissionInvalidated := false
	request.ReconcileConfig = func(ctx context.Context, invalid []string) error {
		if err := request.BeforeTranscript(ctx); err != nil {
			return err
		}
		if err := a.store.reconcileAgentConfigChoices(ctx, chat.ID, saved, nil, invalid); err != nil {
			return err
		}
		// 只推进本次成功的 CAS 基线，不能把并发写入当作自己的快照。
		next := mergeAgentConfigChoices(saved, nil)
		for _, id := range invalid {
			delete(next, id)
			permissionInvalidated = permissionInvalidated || id == "permission"
		}
		saved = next
		return nil
	}
	if err := request.BeforeTranscript(ctx); err != nil {
		dshCommandPrecheckError(w, err, false)
		return
	}
	result, err := runner.DSHCommand(ctx, request, strings.TrimSpace(input.Command))
	if err != nil {
		if permissionInvalidated {
			if saveErr := a.store.touchSession(chat.ID); saveErr != nil {
				apiError(w, http.StatusInternalServerError, "Could not save Agent state")
				return
			}
		}
		if errors.Is(err, agent.ErrDSHCommandRejected) {
			apiError(w, http.StatusBadRequest, "Invalid native control command")
			return
		}
		// 原生写入可能已经发生，客户端不得把错误当作可自动重试的请求。
		apiError(w, http.StatusConflict, "DeepSeek Harness command failed; the native session may have changed")
		return
	}
	if err := request.BeforeTranscript(ctx); err != nil {
		dshCommandPrecheckError(w, err, false)
		return
	}
	if result.PermissionUpdated {
		var requested chatmodel.AgentConfigSettings
		var invalid []string
		if result.PermissionPersistable {
			encoded, marshalErr := json.Marshal(result.PermissionValue)
			if marshalErr != nil {
				apiError(w, http.StatusInternalServerError, "Could not save Agent state")
				return
			}
			requested = chatmodel.AgentConfigSettings{"permission": encoded}
		} else {
			invalid = []string{"permission"}
		}
		if err := a.store.reconcileAgentConfigChoices(ctx, chat.ID, saved, requested, invalid); err != nil {
			apiError(w, http.StatusInternalServerError, "Could not save Agent state")
			return
		}
	}
	if err := a.store.touchSession(chat.ID); err != nil {
		apiError(w, http.StatusInternalServerError, "Could not save Agent state")
		return
	}
	response := map[string]any{"message": result.Text, "command_id": result.CommandID}
	if result.AgentState != nil {
		response["agent_state"] = dshAgentStateForClient(r, result.AgentState)
	}
	apiJSON(w, http.StatusOK, response)
}

func (a *App) validateDSHSkill(ctx context.Context, chat chatmodel.Session, input messageInput) error {
	slash := chatmodel.ParseSlashCommand(input.Message)
	if slash == nil {
		return nil
	}
	// Wiki 是 Spool 自有任务，不依赖原生 Skills 目录或预先建立会话。
	if strings.EqualFold(slash.Name, "wiki") {
		if !a.dshCommandChat(chat) {
			return agentInputError{err: errors.New("Wiki maintenance requires an ordinary project conversation")}
		}
		_, err := builtinskills.Expand(input.Message)
		if err != nil {
			return agentInputError{err: err}
		}
		return nil
	}
	runner, ok := a.store.dshRunner().(dshCommandRunner)
	if !ok || chat.NativeSessionID == "" {
		return agentInputError{err: errors.New("Prepare DeepSeek Harness before using native Skills")}
	}
	request, err := a.dshCommandRequest(chat, input.agentIdentity, false)
	if err != nil {
		return agentInputError{err: errors.New("DeepSeek Harness command or Skill is unavailable")}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := request.BeforeTranscript(ctx); err != nil {
		if errors.Is(err, errDSHCommandAccessDenied) {
			return agentInputError{err: errDSHCommandAccessDenied}
		}
		return agentInputError{err: errDSHCommandChatChanged}
	}
	if err := runner.DSHValidateSkill(ctx, request, input.Message, len(input.files) != 0); err != nil {
		if errors.Is(err, agent.ErrDSHCommandRejected) {
			for _, message := range []string{
				agent.DSHGoalEditRequiresObjective,
				agent.DSHGoalControlUseEndpoint,
				agent.DSHPlanOffNoAttachments,
				agent.DSHPlanControlUseEndpoint,
				agent.DSHPlanAttachmentsUnsupported,
			} {
				if strings.Contains(err.Error(), message) {
					return agentInputError{err: errors.New(message)}
				}
			}
		}
		return agentInputError{err: errors.New("DeepSeek Harness command or Skill is unavailable")}
	}
	return nil
}
