package workspace

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"spool/internal/agent"
	"spool/internal/builtinskills"
	chatmodel "spool/internal/model"
)

type acpHostRunner interface {
	SetChatHooks(string, agent.ACPChatHooks) error
	Prepare(context.Context, agent.AgentRequest) (*agent.ACPStateSnapshot, error)
}

func (a *App) installACPChat(chat string, identity authIdentity) error {
	host, ok := a.runner.(acpHostRunner)
	if !ok {
		return errors.New("ACP host is unavailable")
	}
	a.agentMu.Lock()
	defer a.agentMu.Unlock()
	if a.acpHooked == nil {
		a.acpHooked = map[string]bool{}
		a.acpAdmissions = map[string]authIdentity{}
		a.acpSources = map[string]map[string]authIdentity{}
	}
	a.acpAdmissions[chat] = identity
	if a.acpHooked[chat] {
		return nil
	}
	if err := host.SetChatHooks(chat, agent.ACPChatHooks{
		OnEvent: func(ctx context.Context, event agent.ACPChatEvent) error {
			a.agentMu.Lock()
			if a.acpSources[chat] == nil {
				a.acpSources[chat] = map[string]authIdentity{}
			}
			if _, known := a.acpSources[chat][event.Generation]; !known {
				if len(a.acpSources[chat]) >= 4 {
					for generation := range a.acpSources[chat] {
						delete(a.acpSources[chat], generation)
					}
				}
				a.acpSources[chat][event.Generation] = a.acpAdmissions[chat]
			}
			a.agentMu.Unlock()
			if err := a.store.saveACPEvent(event); err != nil {
				return err
			}
			// 实时回调只同步内存前台，不为每个 delta 重新解码整份原生历史。
			if turn, found := a.store.acpRuntimeTurn(chat); found {
				a.liveMu.Lock()
				if current, active := a.live[chat]; active && turn.ID == current.ID {
					turn.PendingApproval = current.PendingApproval
					turn.ConfigOptions = current.ConfigOptions
					a.live[chat] = turn
				}
				a.liveMu.Unlock()
			}
			return nil
		},
		Approve: func(ctx context.Context, permission agent.ACPPermissionRequest) (chatmodel.ApprovalResponse, error) {
			return a.requestACPBackgroundApproval(ctx, permission)
		},
	}); err != nil {
		return err
	}
	a.acpHooked[chat] = true
	return nil
}

func (a *App) acpSnapshotLocked(chat chatmodel.Session, viewer string) chatmodel.Session {
	for i := range chat.Turns {
		if live, ok := a.live[chat.ID]; ok && live.ID == chat.Turns[i].ID {
			chat.Turns[i].PendingApproval = live.PendingApproval
		}
		chat.Turns[i] = a.projectApprovalLocked(chat.ID, viewer, chat.Turns[i])
	}
	if chat.AgentState != nil {
		chat.AgentState.PendingApproval = nil
		for _, pending := range a.approvals {
			if pending.acpGeneration != "" && pending.chatID == chat.ID && !pending.decided && pending.ctx.Err() == nil && pending.actor == viewer {
				request := pending.request
				chat.AgentState.PendingApproval = &request
				break
			}
		}
	}
	return chat
}

func (a *App) acpAgentResponse(w http.ResponseWriter, r *http.Request, identity authIdentity, chat chatmodel.Session, action string) {
	if r.Method == http.MethodGet && action == "agent" {
		state := chat.AgentState
		if state == nil {
			state = &chatmodel.AgentState{Status: "not_prepared", ConfigOptions: []chatmodel.AgentConfigOption{}}
		}
		apiJSON(w, 200, state)
		return
	}
	if r.Method != http.MethodPost {
		apiError(w, 405, "Method not allowed")
		return
	}
	var input struct {
		ConfigOptions chatmodel.AgentConfigSettings `json:"config_options,omitempty"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if !a.store.CanControlChat(identity.User.ID, chat.ID) {
		apiError(w, 403, "Chat is read-only")
		return
	}
	if !a.enabled(chat.Backend) {
		apiError(w, 409, "ACP profile is unavailable")
		return
	}
	if err := chatmodel.ValidateAgentConfigOptions(chatmodel.CodexOptions{ConfigOptions: input.ConfigOptions}); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	host, ok := a.runner.(acpHostRunner)
	if !ok {
		apiError(w, 503, "ACP host is unavailable")
		return
	}
	if err := a.checkACPSource(r.Context(), identity, chat.ID); err != nil {
		apiError(w, 403, "Conversation source or access is unavailable")
		return
	}
	chat, _ = a.store.getSession(chat.ID)
	a.turnMu.Lock()
	if a.closing || a.updating || a.activeTurns[chat.ID] != nil || chat.Status == chatmodel.StatusRunning {
		a.turnMu.Unlock()
		apiError(w, 409, "Wait for the running response")
		return
	}
	releaseSource, err := a.acquireNativeSessionLease(chat)
	if err != nil {
		a.turnMu.Unlock()
		apiError(w, 409, err.Error())
		return
	}
	defer releaseSource()
	ctx, control := a.registerTurn(r.Context(), chat.ID, "command:"+chatmodel.NewID())
	a.turns.Add(1)
	a.turnMu.Unlock()
	defer a.turns.Done()
	defer a.releaseTurn(chat.ID, control)
	if err := a.installACPChat(chat.ID, identity); err != nil {
		apiError(w, 503, err.Error())
		return
	}
	directory, err := a.store.sessionDirectory(chat)
	if err != nil {
		apiError(w, 403, "Project is unavailable")
		return
	}
	saved, err := a.store.agentConfigChoices(chat.ID)
	if err != nil {
		apiError(w, 500, "Could not read Agent configuration")
		return
	}
	if err = chatmodel.ValidateAgentConfigOptions(chatmodel.CodexOptions{ConfigOptions: mergeAgentConfigChoices(saved, input.ConfigOptions)}); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	request := agent.AgentRequest{ChatID: chat.ID, Backend: chat.Backend, WorkingDirectory: directory, NativeSessionID: chat.NativeSessionID,
		ConfigOptions: input.ConfigOptions, ConfigDefaults: saved, ReuseIdleProcess: action == "agent/config",
		ReconcileConfig:  a.acpConfigReconciler(identity, chat, saved, input.ConfigOptions),
		BeforeTranscript: func(ctx context.Context) error { return a.checkACPSource(ctx, identity, chat.ID) }}
	state, err := host.Prepare(ctx, request)
	if err != nil {
		failure := &chatmodel.AgentState{ConfigOptions: []chatmodel.AgentConfigOption{}}
		if chat.AgentState != nil {
			*failure = *chat.AgentState
		}
		failure.Status, failure.Error, failure.Connected = "unavailable", "ACP preparation failed", false
		failure.PendingApproval = nil
		if a.acpAuthenticationError(err) {
			failure.Status = "auth_required"
			failure.Error = "Sign in to Antigravity on the service host"
		}
		_ = a.store.setACPState(chat.ID, "", failure)
		apiJSON(w, 409, map[string]any{"code": failure.Status, "error": failure.Error, "agent_state": failure})
		return
	}
	public := agent.PublicAgentState(state)
	root := ""
	if state != nil {
		root = state.SessionID
	}
	if err = a.store.setACPState(chat.ID, root, public); err != nil {
		apiError(w, 500, "Could not save Agent state")
		return
	}
	// 返回受目录 revision 围栏保护的已存状态，不把 Prepare 的旧修订号发回客户端。
	if current, ok := a.store.getSession(chat.ID); ok && current.AgentState != nil {
		public = current.AgentState
	}
	// A new provider session may not have a native file yet. Locate metadata
	// when available, without making preparation depend on its first write.
	if chat.Backend == chatmodel.BackendAntigravity && chat.NativeSessionPath == "" {
		if current, ok := a.store.getSession(chat.ID); ok && current.NativeSessionID != "" {
			if _, locateErr := a.store.resolveAntigravitySession(ctx, current); locateErr == nil {
				_ = a.rememberAntigravityNativeConnection(chat.ID)
			}
		}
	}
	apiJSON(w, 200, public)
}

func (a *App) checkACPSource(ctx context.Context, identity authIdentity, chat string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !a.store.CanControlChat(identity.User.ID, chat) {
		return errors.New("Conversation access denied")
	}
	current, err := a.store.authenticateHash(identity.TokenHash)
	if err != nil || current.User.ID != identity.User.ID {
		return errors.New("Source login is no longer active")
	}
	session, ok := a.store.getSession(chat)
	if !ok || !a.enabled(session.Backend) {
		return errors.New("ACP profile is unavailable")
	}
	return a.store.checkAntigravityBinding(ctx, chat)
}

// 协调回调属于同一次 reservation；落库前再次确认登录、目标和原生绑定。
func (a *App) acpConfigReconciler(identity authIdentity, chat chatmodel.Session, saved, requested chatmodel.AgentConfigSettings) func(context.Context, []string) error {
	return a.acpConfigReconcilerWithGuard(identity, chat, saved, requested, nil)
}

func (a *App) acpConfigReconcilerWithGuard(identity authIdentity, chat chatmodel.Session, saved, requested chatmodel.AgentConfigSettings, check func(context.Context) error) func(context.Context, []string) error {
	return func(ctx context.Context, invalid []string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		current, ok := a.store.getSession(chat.ID)
		if !ok || current.Backend != chat.Backend || !a.enabled(current.Backend) {
			return errors.New("ACP conversation changed during preparation; no message was sent")
		}
		if check != nil {
			if err := check(ctx); err != nil {
				return err
			}
		} else if identity.TokenHash != "" {
			if err := a.checkACPSource(ctx, identity, chat.ID); err != nil {
				return err
			}
		}
		return a.store.reconcileAgentConfigChoices(ctx, chat.ID, saved, requested, invalid)
	}
}

func (a *App) acpAuthenticationError(err error) bool {
	// SDK 结构化原因由 runtime 保留；只映射认证错误，不把私人诊断发布到客户端。
	return agent.IsACPAuthenticationError(err)
}

func hasNegotiatedACPCapabilities(c chatmodel.AgentCapabilities) bool {
	c.HistoryBind = false
	c.ConfigCatalog = false
	c.Commands = false
	return c != (chatmodel.AgentCapabilities{})
}

func (a *App) acpEffectiveCapabilities(chat chatmodel.Session) chatmodel.AgentCapabilities {
	return a.store.effectiveACPCapabilities(chat)
}

func (s *Store) effectiveACPCapabilities(chat chatmodel.Session) chatmodel.AgentCapabilities {
	if chat.AgentState != nil {
		status := chat.AgentState.Status
		if status != "" && status != "not_prepared" && status != "native_history" {
			if (status != "auth_required" && status != "unavailable") || hasNegotiatedACPCapabilities(chat.AgentState.Capabilities) {
				capabilities := chat.AgentState.Capabilities
				if !chat.AgentState.Connected {
					// 媒体是初始化能力，不属于保存的配置。断线快照可能早于宿主媒体支持或 CLI 升级。
					// 只更新下次发送的准入；runner 仍按真实连接的 promptCapabilities 再验证。
					if infos, err := s.Agents(); err == nil {
						for _, info := range infos {
							if info.Backend == chat.Backend && info.Capabilities != nil {
								capabilities.Media = info.Capabilities.Media
								capabilities.Commands = info.Capabilities.Commands
								// AIR 回复分叉同样随 CLI 版本更新，不沿用断线旧快照。
								if chat.Backend == chatmodel.BackendAntigravity {
									capabilities.ForkFromReply = capabilities.Fork && info.Capabilities.ForkFromReply
								}
								break
							}
						}
					}
				}
				return capabilities
			}
		}
	}
	if infos, err := s.Agents(); err == nil {
		for _, info := range infos {
			if info.Backend == chat.Backend && info.Capabilities != nil {
				return *info.Capabilities
			}
		}
	}
	if chat.AgentState != nil {
		return chat.AgentState.Capabilities
	}
	return chatmodel.AgentCapabilities{}
}

func (a *App) acpNativeCommand(chat chatmodel.Session, name string) (chatmodel.SlashCommand, bool) {
	if chat.Backend != chatmodel.BackendAntigravity || chat.ID == "" || agent.IsReservedACPSlashCommand(name) {
		return chatmodel.SlashCommand{}, false
	}
	commands, known, err := a.store.acpCommands(chat.ID)
	if err != nil || !known || len(commands) == 0 {
		return chatmodel.SlashCommand{}, false
	}
	command, ok := chatmodel.FindSlashCommand(commands, name)
	if !ok || agent.IsReservedACPSlashCommand(command.Name) {
		return chatmodel.SlashCommand{}, false
	}
	return command, true
}

func (a *App) validateACPInput(chat chatmodel.Session, input messageInput, options chatmodel.CodexOptions) error {
	if !chat.Backend.IsACP() {
		return nil
	}
	if err := chatmodel.ValidateAgentConfigOptions(options); err != nil {
		return agentInputError{err: err}
	}
	if chat.ProjectPlugin != "" || chat.AutomationChat || chat.OriginKind == localAgentOrigin && (!chat.LocalSession || chat.Delegated) &&
		(input.agentTaskMessages == nil || input.agentTaskMessages.peer != localAgentServer) ||
		len(input.writableDirectories) > 0 || input.PermissionMode != "" || len(input.KanbanThreadIDs) > 0 || len(chat.KanbanThreadIDs) > 0 || input.Delivery == "steer" {
		return agentInputError{err: errors.New("ACP does not support this input or workflow; no message was sent")}
	}
	if len(input.files) > 0 {
		if !a.acpEffectiveCapabilities(chat).Media {
			return agentInputError{err: errors.New("This Agent does not support attachments.")}
		}
		if len(input.files) > maxAttachments {
			return agentInputError{err: fmt.Errorf("At most %d attachments per message", maxAttachments)}
		}
		total := 0
		for _, file := range input.files {
			if len(file.Data) == 0 || len(file.Data) > maxAttachmentBytes {
				return agentInputError{err: errors.New("Each attachment must be nonempty and at most 4 MB")}
			}
			total += len(file.Data)
		}
		if total > maxUploadBytes {
			return agentInputError{err: errors.New("Attachments must total at most 16 MB")}
		}
	}
	if command := chatmodel.ParseSlashCommand(input.Message); command != nil {
		if len(input.files) > 0 {
			return agentInputError{err: errors.New("Agent commands do not accept attachments")}
		}
		id, err := chatmodel.ParseLibrarySkillCommand(input.Message)
		if err != nil {
			return agentInputError{err: errors.New("ACP agent command is unavailable; no message was sent")}
		}
		if id == "" {
			if strings.EqualFold(command.Name, "wiki") {
				if _, err := builtinskills.Expand(input.Message); err != nil {
					return agentInputError{err: err}
				}
			} else if _, ok := a.acpNativeCommand(chat, command.Name); !ok {
				return agentInputError{err: errors.New("ACP agent command is unavailable; no message was sent")}
			}
		}
	}
	resources, err := a.store.ChatLibrary(chat.ProjectID, chat.ID, input.Message)
	if err != nil {
		return agentInputError{err: err}
	}
	if err := agent.ValidateACPHTTPMCP(resources); err != nil {
		return agentInputError{err: err}
	}
	return nil
}

func (a *App) executeACPTurn(ctx context.Context, chat chatmodel.Session, turn chatmodel.Turn, emit func(agent.AgentEvent) error, files []uploadedAttachment, writable []string) (agent.AgentResult, error) {
	finish := func(result agent.AgentResult, runErr error) (agent.AgentResult, error) {
		runErr = errors.Join(runErr, a.workMandateExecutionStop(ctx, chat.ID, turn.ID))
		if err := a.store.FinishTurn(chat.ID, turn.ID, result, runErr, statusForAgentError(runErr)); err != nil {
			return result, err
		}
		if latest, ok := a.store.Get(chat.ID); ok {
			for _, saved := range latest.Turns {
				if saved.ID == turn.ID {
					result.Text, result.Parts, result.PartsFinal = saved.Reply, saved.Parts, true
					break
				}
			}
		}
		a.liveMu.Lock()
		if current, ok := a.live[chat.ID]; ok && current.ID == turn.ID {
			delete(a.live, chat.ID)
			delete(a.liveBase, chat.ID)
			delete(a.liveBasePath, chat.ID)
			delete(a.liveHistory, chat.ID)
			delete(a.liveTurns, chat.ID)
		}
		a.liveMu.Unlock()
		if runErr == nil && !isWorkMandateRootTurn(ctx, chat.ID, turn.ID) {
			a.enqueuePush(pushJob{chatID: chat.ID, turnID: turn.ID, kind: "completed"})
		}
		return result, runErr
	}
	scope, hasMessageScope := ctx.Value(agentTaskMessagesKey{}).(agentTaskMessageScope)
	input := messageInput{Message: turn.Prompt, files: files, writableDirectories: writable}
	if hasMessageScope {
		input.agentTaskMessages = &scope
	}
	if err := a.validateACPInput(chat, input, chatmodel.CodexOptions{Model: turn.RequestedModel, ReasoningEffort: turn.ReasoningEffort, ConfigOptions: turn.ConfigOptions}); err != nil {
		return finish(agent.AgentResult{}, err)
	}
	identity, _ := ctx.Value(agentIdentityKey{}).(authIdentity)
	mandateSource, hasMandateSource := ctx.Value(workMandateSourceKey{}).(workMandateSource)
	if hasMandateSource {
		identity = authIdentity{User: User{ID: mandateSource.authority.UserID}}
	}
	if err := a.installACPChat(chat.ID, identity); err != nil {
		return finish(agent.AgentResult{}, err)
	}
	directory, err := a.store.sessionDirectory(chat)
	if err != nil {
		return finish(agent.AgentResult{}, err)
	}
	localChild := chat.OriginKind == localAgentOrigin
	var localExecution localDelegationExecution
	if localChild {
		if !hasMessageScope || scope.peer != localAgentServer {
			return finish(agent.AgentResult{}, errors.New("The local child turn is not authorized"))
		}
		var ok bool
		localExecution, ok = ctx.Value(localDelegationExecutionKey{}).(localDelegationExecution)
		if !ok || !sameCleanPath(localExecution.directory, directory) {
			return finish(agent.AgentResult{}, errDelegationWorkspaceUnavailable)
		}
	}
	saved, err := a.store.agentConfigChoices(chat.ID)
	if err != nil {
		return finish(agent.AgentResult{}, err)
	}
	if err = chatmodel.ValidateAgentConfigOptions(chatmodel.CodexOptions{ConfigOptions: mergeAgentConfigChoices(saved, turn.ConfigOptions)}); err != nil {
		return finish(agent.AgentResult{}, err)
	}
	resources, err := a.store.ChatLibrary(chat.ProjectID, chat.ID, turn.Prompt)
	if err != nil {
		return finish(agent.AgentResult{}, err)
	}
	if err = agent.ValidateACPHTTPMCP(resources); err != nil {
		return finish(agent.AgentResult{}, err)
	}
	checkResources := func() error {
		current, err := a.store.ChatLibrary(chat.ProjectID, chat.ID, turn.Prompt)
		if err != nil {
			return errors.New("ACP Library resources are unavailable; no message was sent")
		}
		if current.Revision != resources.Revision {
			return errors.New("ACP Library resources changed during preparation; no message was sent")
		}
		return agent.ValidateACPHTTPMCP(current)
	}
	federationGuard, hasFederationGuard := ctx.Value(federationDelegationGuardKey{}).(federationDelegationGuard)
	checkAuthority := func(callCtx context.Context) error {
		if err := callCtx.Err(); err != nil {
			return err
		}
		if !a.enabled(chat.Backend) {
			return errors.New("ACP profile is unavailable")
		}
		if hasMandateSource {
			if mandateSource.authority.OriginChat != chat.ID || mandateSource.turn != turn.ID {
				return os.ErrPermission
			}
			tx, err := a.store.db.BeginTx(callCtx, nil)
			if err != nil {
				return err
			}
			defer tx.Rollback()
			if err := a.checkWorkMandateSourceTx(callCtx, tx, mandateSource.authority, turn.ID, false); err != nil {
				return err
			}
			if err := tx.Commit(); err != nil {
				return err
			}
		} else if identity.TokenHash != "" {
			if err := a.checkACPSource(callCtx, identity, chat.ID); err != nil {
				return err
			}
		}
		if hasFederationGuard {
			if err := federationGuard(callCtx, directory); err != nil {
				return err
			}
		}
		if localChild || hasMessageScope {
			// One transaction, one connection: local and message authority must
			// be checked together without leaving a second open transaction.
			if localChild {
				if err := localExecution.check(callCtx); err != nil {
					return err
				}
				if err := localExecution.checkMode(callCtx); err != nil {
					return err
				}
			}
			tx, err := a.store.db.BeginTx(callCtx, nil)
			if err != nil {
				return err
			}
			defer tx.Rollback()
			if localChild {
				var allowed bool
				if err := tx.QueryRowContext(callCtx, `SELECT EXISTS(SELECT 1 FROM session_workspaces w JOIN projects p ON p.id=?
					WHERE w.session_id=? AND w.directory=? AND p.archived=0 AND EXISTS(SELECT 1 FROM project_members m
					WHERE m.project_id=p.id AND m.user_id=? AND COALESCE((SELECT access FROM project_member_own_access
					WHERE project_id=p.id AND user_id=m.user_id),'create')='create'))`, chat.ProjectID, chat.ID, directory, chat.UserID).Scan(&allowed); err != nil {
					return err
				}
				if !allowed {
					return os.ErrPermission
				}
			}
			if hasMessageScope {
				grant := agentMCPGrant{chat: chat.ID, turn: turn.ID, messageTask: &scope}
				grant.identity.User.ID = scope.user
				if err := a.checkChildAgentMessageScope(callCtx, tx, grant); err != nil {
					return err
				}
			}
		}
		return nil
	}
	request := agent.AgentRequest{ChatID: chat.ID, TurnID: turn.ID, Backend: chat.Backend, WorkingDirectory: directory, NativeSessionID: chat.NativeSessionID, Prompt: turn.Prompt, Model: turn.RequestedModel, ReasoningEffort: turn.ReasoningEffort,
		ConfigOptions: turn.ConfigOptions, ConfigDefaults: saved, PersistConfig: turn.ConfigOptions != nil,
		ReconcileConfig: a.acpConfigReconcilerWithGuard(identity, chat, saved, turn.ConfigOptions, checkAuthority), Library: resources}
	if command := chatmodel.ParseSlashCommand(turn.Prompt); command != nil {
		if id, err := chatmodel.ParseLibrarySkillCommand(turn.Prompt); err == nil && id == "" {
			if native, ok := a.acpNativeCommand(chat, command.Name); ok {
				request.ACPNativeCommand = native.Name
			}
		}
	}
	// Delegated ACP children are bounded to their delegated conversation and any
	// turn-scoped message grant. Mirror the DSH child lifecycle so the runner
	// releases its process after success instead of retaining an idle child.
	request.FreshSession, _ = ctx.Value(workRecoveryUserTurnKey{}).(bool)
	request.ReapAfterTurn = hasMessageScope || chat.Delegated || hasMandateSource
	if hasMandateSource {
		request.FreshSession = true
	}
	request.Files, err = a.materializeAttachments(chat.ID, files)
	if err != nil {
		return finish(agent.AgentResult{}, err)
	}
	for _, file := range request.Files {
		for _, current := range turn.Attachments {
			if current.ID == file.ID {
				request.Attachments = append(request.Attachments, file)
				break
			}
		}
	}
	var lease *acpMCPLease
	messageRelease := func() {}
	if hasMessageScope {
		request.MCP, messageRelease, err = a.agentTaskMessageMCPGrant(ctx, scope, chat.ID, turn.ID)
		if err != nil {
			return finish(agent.AgentResult{}, err)
		}
		defer messageRelease()
	} else if hasMandateSource {
		request.MCP, messageRelease, err = a.agentMCPGrant(ctx, identity, chat.ID, turn.ID)
		if err != nil {
			return finish(agent.AgentResult{}, err)
		}
		defer messageRelease()
		if request.MCP != nil {
			request.RestrictHostWrites = func() { a.restrictAgentMCPWrites(request.MCP, turn.ID) }
			request.SetHostPlanning = a.agentMCPPlanningCallback(request.MCP, turn.ID)
		}
	} else {
		lease, err = a.prepareACPMCP(ctx, identity, chat.ID, turn.ID)
		if err != nil {
			return finish(agent.AgentResult{}, err)
		}
		defer lease.close()
		if lease != nil {
			request.MCP = lease.config
			request.RestrictHostWrites = lease.restrict
		}
	}
	request.BeforeTranscript = func(ctx context.Context) error {
		if err := checkAuthority(ctx); err != nil {
			return err
		}
		if err := checkResources(); err != nil {
			return err
		}
		if err := a.store.captureAntigravityTurn(ctx, chat.ID, turn.ID); err != nil {
			return err
		}
		if lease != nil {
			return lease.activate()
		}
		return nil
	}
	request.Approve = func(ctx context.Context, approval chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		if err := checkAuthority(ctx); err != nil {
			return chatmodel.ApprovalResponse{}, context.Canceled
		}
		if err := checkResources(); err != nil {
			return chatmodel.ApprovalResponse{}, context.Canceled
		}
		return a.requestScopedApproval(ctx, chat.ID, turn.ID, turn.UserID, approval)
	}
	result, runErr := a.runAgentWithDelegations(ctx, request, func(event agent.AgentEvent) error {
		// OnEvent 已保存 canonical 流；这里只传递给显式的前台 Go 消费方。
		if event.Type == "session" && event.SessionID == "" {
			return errors.New("ACP session identity is missing")
		}
		if emit != nil {
			return emit(event)
		}
		return nil
	})
	lease.close()
	if runErr != nil && a.acpAuthenticationError(runErr) {
		failure := &chatmodel.AgentState{ConfigOptions: []chatmodel.AgentConfigOption{}}
		if latest, ok := a.store.getSession(chat.ID); ok && latest.AgentState != nil {
			*failure = *latest.AgentState
		} else if chat.AgentState != nil {
			*failure = *chat.AgentState
		}
		failure.Status = "auth_required"
		failure.Error = "Sign in to Antigravity on the service host"
		failure.Connected = false
		failure.PendingApproval = nil
		_ = a.store.setACPState(chat.ID, "", failure)
	}
	return finish(result, runErr)
}

func (a *App) acpManageResponse(w http.ResponseWriter, r *http.Request, identity authIdentity, chat chatmodel.Session, action string) {
	if action == "rename" || action == "fork" {
		a.acpOperationResponse(w, r, identity, chat, action)
		return
	}
	if !a.store.CanControlChat(identity.User.ID, chat.ID) || chat.UserID != identity.User.ID {
		apiError(w, 403, "Chat is read-only")
		return
	}
	if action != "delete" {
		apiError(w, 409, "This Agent operation is unavailable")
		return
	}
	if r.Method != http.MethodPost {
		apiError(w, 405, "Method not allowed")
		return
	}
	var input struct{}
	if !decodeJSON(w, r, &input) {
		return
	}
	a.metadataMu.Lock()
	defer a.metadataMu.Unlock()
	a.turnMu.Lock()
	if a.activeTurns[chat.ID] != nil || a.closing || a.updating || len(a.queuedMessages(chat.ID)) > 0 {
		a.turnMu.Unlock()
		apiError(w, 409, "Wait for the running response")
		return
	}
	ctx, control := a.registerTurn(r.Context(), chat.ID, "command:"+chatmodel.NewID())
	a.turns.Add(1)
	a.turnMu.Unlock()
	defer a.turns.Done()
	defer a.releaseTurn(chat.ID, control)
	stopper, ok := a.runner.(interface {
		StopAndWait(context.Context, string) error
	})
	if !ok {
		apiError(w, 503, "ACP cleanup is unavailable")
		return
	}
	stopCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := stopper.StopAndWait(stopCtx, chat.ID); err != nil {
		apiError(w, 409, "Could not confirm Agent cleanup; chat was not deleted")
		return
	}
	if err := a.store.removeDeletedSession(chat); err != nil && !errors.Is(err, os.ErrNotExist) {
		apiError(w, 500, "Could not delete chat")
		return
	}
	a.agentMu.Lock()
	delete(a.acpHooked, chat.ID)
	delete(a.acpAdmissions, chat.ID)
	delete(a.acpSources, chat.ID)
	if key, ok := a.nativeSessionByChat[chat.ID]; ok {
		delete(a.nativeSessionByChat, chat.ID)
		if owner := a.nativeSessionOwners[key]; owner != nil && owner.chat == chat.ID && !owner.busy {
			delete(a.nativeSessionOwners, key)
		}
	}
	a.agentMu.Unlock()
	a.clearDeletedChatResult(chat.ID)
	navigation, err := a.store.UserNavigation(identity.User.ID)
	if err != nil {
		apiError(w, 502, "Chat was deleted, but navigation could not be refreshed")
		return
	}
	apiJSON(w, 200, navigation)
}

// 后台审批不使用旧 turn 的 grant、callbacks 或模型执行上下文。
func (a *App) requestACPBackgroundApproval(ctx context.Context, permission agent.ACPPermissionRequest) (chatmodel.ApprovalResponse, error) {
	sub := a.store.changes.subscribe()
	defer sub.close()
	a.agentMu.Lock()
	identity, ok := a.acpSources[permission.ChatID][permission.Generation]
	a.agentMu.Unlock()
	chat, exists := a.store.getSession(permission.ChatID)
	valid := func() bool {
		if !ok || !exists || !a.enabled(chat.Backend) || a.checkACPSource(ctx, identity, chat.ID) != nil {
			return false
		}
		var generation string
		return a.store.db.QueryRow(`SELECT generation FROM acp_chat_state WHERE chat_id=?`, chat.ID).Scan(&generation) == nil && generation == permission.Generation
	}
	// 先订阅再复核，关闭撤权与审批准入之间的窗口。
	if !valid() {
		return chatmodel.ApprovalResponse{}, context.Canceled
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	request := permission.Request
	request.ID = chatmodel.NewID()
	pending := &pendingApproval{chatID: chat.ID, actor: identity.User.ID, source: identity, acpGeneration: permission.Generation, ctx: ctx, request: request, decision: make(chan chatmodel.ApprovalResponse, 1), finished: make(chan struct{})}
	for {
		if !valid() {
			return chatmodel.ApprovalResponse{}, context.Canceled
		}
		a.liveMu.Lock()
		var previous *pendingApproval
		for _, held := range a.approvals {
			if held.chatID == chat.ID && held.acpGeneration != "" {
				previous = held
				break
			}
		}
		if previous == nil {
			a.approvals[request.ID] = pending
			a.liveMu.Unlock()
			break
		}
		a.liveMu.Unlock()
		select {
		case <-previous.finished:
		case <-sub.wake:
			sub.take()
		case <-ticker.C:
		case <-ctx.Done():
			return chatmodel.ApprovalResponse{}, ctx.Err()
		case <-a.shutdown:
			return chatmodel.ApprovalResponse{}, context.Canceled
		}
	}
	_ = a.store.touchSession(chat.ID)
	defer func() {
		a.liveMu.Lock()
		delete(a.approvals, request.ID)
		close(pending.finished)
		a.liveMu.Unlock()
		_ = a.store.touchSession(chat.ID)
	}()
	for {
		select {
		case response := <-pending.decision:
			if !valid() {
				return chatmodel.ApprovalResponse{}, context.Canceled
			}
			return response, nil
		case <-sub.wake:
			sub.take()
			if !valid() {
				return chatmodel.ApprovalResponse{}, context.Canceled
			}
		case <-ticker.C:
			if !valid() {
				return chatmodel.ApprovalResponse{}, context.Canceled
			}
		case <-ctx.Done():
			return chatmodel.ApprovalResponse{}, ctx.Err()
		case <-a.shutdown:
			return chatmodel.ApprovalResponse{}, context.Canceled
		}
	}
}
func (a *App) resolveACPBackgroundLocked(chat chatmodel.Session, user string, input approvalInput, pending *pendingApproval) (int, error) {
	if input.TurnID != "" || pending.decided || pending.ctx.Err() != nil || pending.actor != user || !a.enabled(chat.Backend) {
		return 409, fmt.Errorf("This approval request is no longer pending")
	}
	if a.checkACPSource(pending.ctx, pending.source, chat.ID) != nil {
		return 403, errors.New("Source login is no longer active")
	}
	var generation string
	if a.store.db.QueryRow(`SELECT generation FROM acp_chat_state WHERE chat_id=?`, chat.ID).Scan(&generation) != nil || generation != pending.acpGeneration {
		return 409, errors.New("This approval request is no longer pending")
	}
	response, err := pending.request.NormalizeResponse(chatmodel.ApprovalResponse{Allow: input.Allow, Decision: input.Decision, Content: input.Content, Feedback: input.Feedback})
	if err != nil {
		return 400, err
	}
	// 审计只保存批准类型和标题，不保存凭据／表单内容，不伪造模型 turn。
	kind, _ := pending.request.ResponseAudit(response)
	summary := chatmodel.ApprovalRequest{Title: pending.request.Title}.AuditSummary()
	if err := a.store.recordACPApproval(chat.ID, pending.acpGeneration, input.ID, user, kind, summary); err != nil {
		if errors.Is(err, errACPGeneration) {
			return 409, err
		}
		return 500, errors.New("Could not record this operation")
	}
	pending.decided = true
	pending.decision <- response
	return 200, nil
}
