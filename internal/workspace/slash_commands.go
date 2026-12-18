package workspace

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// Native local commands have no conversation turn. Reserve the same session
// slot as messages, but return their output directly instead of inventing a
// model response or a native-history entry.
func (a *App) agentCommandResponse(w http.ResponseWriter, r *http.Request, chat chatmodel.Session, identity authIdentity) {
	var input struct {
		Command        string  `json:"command"`
		Model          *string `json:"model"`
		Effort         *string `json:"reasoning_effort"`
		PermissionMode *string `json:"permission_mode"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	command := chatmodel.ParseSlashCommand(input.Command)
	if command == nil || len(input.Command) > chatmodel.MaxMessageBytes || !agent.IsControlCommand(chat.Backend, command.Name) {
		apiError(w, 400, "Invalid native control command")
		return
	}
	if command.Name == "plan" && command.Arguments != "" || command.Name == "goal" {
		apiError(w, 400, "Use the goal or message endpoint for this command")
		return
	}
	a.turnMu.Lock()
	latest, ok := a.store.Get(chat.ID)
	if !ok || a.closing || a.updating || latest.Status == chatmodel.StatusRunning || a.activeTurns[chat.ID] != nil || a.store.nativeSessionArchived(latest.Backend, latest.NativeSessionID) {
		a.turnMu.Unlock()
		apiError(w, 409, "Wait for the running response before using agent commands")
		return
	}
	chat = latest
	if input.Model != nil {
		chat.Model = *input.Model
	}
	if input.Effort != nil {
		chat.ReasoningEffort = *input.Effort
	}
	if input.PermissionMode != nil {
		chat.PermissionMode = *input.PermissionMode
	}
	if chatmodel.ValidateCodexOptions(chatmodel.CodexOptions{Model: chat.Model, ReasoningEffort: chat.ReasoningEffort}) != nil || chatmodel.ValidatePermissionMode(chat.Backend, chat.PermissionMode) != nil {
		a.turnMu.Unlock()
		apiError(w, 400, "Invalid agent settings")
		return
	}
	if !a.enabled(chat.Backend) {
		a.turnMu.Unlock()
		apiError(w, 409, "agent 未启用或尚未安装")
		return
	}
	ctx, control := a.registerTurn(r.Context(), chat.ID, "command:"+chatmodel.NewID())
	a.turns.Add(1)
	a.turnMu.Unlock()
	defer a.turns.Done()
	defer a.releaseTurn(chat.ID, control)
	if err := a.validateSelection(ctx, chat, chatmodel.CodexOptions{Model: chat.Model, ReasoningEffort: chat.ReasoningEffort}); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	if input.PermissionMode != nil && *input.PermissionMode != "" {
		catalog, err := a.permissionCatalog(ctx, chat)
		if err != nil {
			permissionDiscoveryUnavailable(w)
			return
		}
		if err := catalog.Validate(*input.PermissionMode); err != nil {
			apiError(w, 400, err.Error())
			return
		}
	}
	directory, err := a.store.sessionDirectory(chat)
	if err != nil {
		apiError(w, 500, "project directory is unavailable")
		return
	}
	binary, err := a.runner.Binary(chat.Backend)
	if err != nil {
		apiError(w, 409, err.Error())
		return
	}
	mcp, err := a.prepareInactiveAgentMCP(identity, chat.ID)
	if err != nil {
		apiError(w, 500, "Could not prepare agent tools")
		return
	}
	resources, err := a.store.ChatLibrary(chat.ProjectID, chat.ID, input.Command)
	if err != nil {
		apiError(w, 500, "Could not prepare project Library")
		return
	}
	result, err := a.runner.Run(ctx, agent.AgentRequest{
		ChatID: chat.ID, Backend: chat.Backend, Binary: binary, WorkingDirectory: directory,
		NativeSessionID: chat.NativeSessionID, NativeSessionPath: chat.NativeSessionPath,
		Prompt: strings.TrimSpace(input.Command), Model: chat.Model, ReasoningEffort: chat.ReasoningEffort, PermissionMode: chat.PermissionMode,
		MCP: mcp, Library: resources,
	}, nil)
	if err != nil {
		apiError(w, 409, err.Error())
		return
	}
	if result.SessionID != "" && result.SessionID != chat.NativeSessionID {
		if err := a.store.SetNativeSession(chat.ID, result.SessionID); err != nil {
			apiError(w, 500, err.Error())
			return
		}
	}
	result, err = a.saveNativeCommandResult(ctx, latest, chat, result)
	if err != nil {
		apiError(w, 500, err.Error())
		return
	}
	apiJSON(w, 200, map[string]any{"message": result.Text, "model": result.Model, "reasoning_effort": result.ReasoningEffort, "permission_mode": result.PermissionMode})
}

// 原生控制与延迟控制共用设置落库，不能依赖普通回合事件更新模型和权限。
func (a *App) saveNativeCommandResult(ctx context.Context, latest, chat chatmodel.Session, result agent.AgentResult) (agent.AgentResult, error) {
	if result.Model == "" {
		result.Model = chat.Model
	}
	// Claude can select custom model IDs that its discovery catalog does not
	// describe. Keep their native effort at its default rather than persisting
	// an explicit level the model picker cannot subsequently submit.
	if chat.Backend == chatmodel.BackendClaude && result.ReasoningEffort != "" {
		if err := a.validateSelection(ctx, chat, chatmodel.CodexOptions{Model: result.Model, ReasoningEffort: result.ReasoningEffort}); err != nil {
			result.ReasoningEffort = ""
		}
	}
	if result.PermissionMode == "" {
		result.PermissionMode = chat.PermissionMode
	}
	if result.PermissionMode != "" && result.PermissionMode != latest.PermissionMode {
		if err := a.store.saveProjectPermissionMode(chat.ProjectID, chat.Backend, result.PermissionMode); err != nil {
			return result, err
		}
	}
	if err := a.store.saveCommandSettings(chat.ID, result); err != nil {
		return result, err
	}
	return result, nil
}

// 延迟控制占用同一个会话执行槽，但不创建模型回合或历史输入。
// 成功后继续发送；失败保留原队列项及错误，后续条目仍可安全发送。
const queuedNativeCommandTimeout = 30 * time.Second

func (a *App) startQueuedNativeCommand(chat chatmodel.Session, input messageInput, options chatmodel.CodexOptions, entry *queuedMessage) error {
	return a.startQueuedNativeCommandContext(context.Background(), chat, input, options, entry)
}

func (a *App) startQueuedNativeCommandContext(parent context.Context, chat chatmodel.Session, input messageInput, options chatmodel.CodexOptions, entry *queuedMessage) error {
	ctx, cancel := context.WithTimeout(parent, queuedNativeCommandTimeout)
	started := false
	defer func() {
		if !started {
			cancel()
		}
	}()
	if isMeetingNotesChat(chat) {
		return queuedCommandAdmissionError(fmt.Errorf("Meeting notes are read-only"))
	}
	if err := validateMCPSelection(input.MCPServers); err != nil {
		return queuedCommandAdmissionError(err)
	}
	if input.kanbanReferences {
		if err := a.store.validateKanbanReferences(ctx, chat.ProjectID, chat.ID, input.KanbanThreadIDs); err != nil {
			return err
		}
	}
	if err := a.validateSelection(ctx, chat, options); err != nil {
		return queuedCommandAdmissionError(err)
	}
	if err := chatmodel.ValidatePermissionMode(chat.Backend, input.PermissionMode); err != nil {
		return queuedCommandAdmissionError(err)
	}
	if input.PermissionMode != "" {
		catalog, err := a.permissionCatalog(ctx, chat)
		if err != nil {
			return errQueuedCommandUnavailable
		}
		if err := catalog.Validate(input.PermissionMode); err != nil {
			return queuedCommandAdmissionError(err)
		}
	}
	a.turnMu.Lock()
	latest, ok := a.store.Get(chat.ID)
	if !ok || a.activeTurns[chat.ID] != nil || latest.Status == chatmodel.StatusRunning {
		a.turnMu.Unlock()
		return fmt.Errorf("this chat already has a running turn")
	}
	if a.closing {
		a.turnMu.Unlock()
		return fmt.Errorf("agent service is stopping")
	}
	if a.updating {
		a.turnMu.Unlock()
		return ErrUpdateInProgress
	}
	if latest.Backend != chat.Backend || a.store.nativeSessionArchived(latest.Backend, latest.NativeSessionID) || !a.enabled(latest.Backend) {
		a.turnMu.Unlock()
		return errQueuedCommandUnavailable
	}
	if input.userID != "" && !a.store.CanControlChat(input.userID, chat.ID) {
		a.turnMu.Unlock()
		return queuedCommandAdmissionError(fmt.Errorf("Chat is read-only"))
	}
	chat = latest
	// 与普通消息一致，空值也是明确的 CLI 默认设置，不能重新继承旧选项。
	chat.Model, chat.ReasoningEffort = options.Model, options.ReasoningEffort
	if input.PermissionMode != "" {
		chat.PermissionMode = input.PermissionMode
	}
	ctx, control := a.registerTurn(ctx, chat.ID, "command:"+chatmodel.NewID())
	a.turns.Add(1)
	a.turnMu.Unlock()
	started = true
	go func() {
		defer a.turns.Done()
		defer cancel()
		result, err := a.executeQueuedNativeCommand(ctx, latest, chat, input)
		if err == nil {
			err = ctx.Err()
		}
		// 超时只终止当前条目；关闭或显式取消才停止自动发送。
		cancelled := errors.Is(ctx.Err(), context.Canceled)
		a.releaseTurn(chat.ID, control)
		if err != nil {
			entry.sendError = err.Error()
			a.restoreQueued(chat.ID, entry)
		} else {
			a.publishCommandResult(chat.ID, entry, result.Text)
		}
		a.queueChanged(chat.ID)
		if !cancelled {
			if err := a.startQueued(chat.ID); err != nil {
				log.Printf("chat %s: queued message: %v", chat.ID, err)
			}
		}
	}()
	return nil
}

func (a *App) executeQueuedNativeCommand(ctx context.Context, latest, chat chatmodel.Session, input messageInput) (agent.AgentResult, error) {
	goal, _ := chatmodel.ParseGoalCommand(input.Message)
	if goal != nil && chat.NativeSessionID == "" {
		return agent.AgentResult{Text: "No goal set."}, nil
	}
	directory, err := a.store.sessionDirectory(chat)
	if err != nil {
		return agent.AgentResult{}, fmt.Errorf("project directory is unavailable")
	}
	binary, err := a.runner.Binary(chat.Backend)
	if err != nil {
		return agent.AgentResult{}, err
	}
	var identity authIdentity
	if input.agentIdentity != nil {
		identity = *input.agentIdentity
	}
	mcp, err := a.prepareInactiveAgentMCP(identity, chat.ID)
	if err != nil {
		return agent.AgentResult{}, fmt.Errorf("Could not prepare agent tools")
	}
	resources, err := a.store.ChatLibrary(chat.ProjectID, chat.ID, input.Message)
	if err != nil {
		return agent.AgentResult{}, err
	}
	result, err := a.runner.Run(ctx, agent.AgentRequest{
		ChatID: chat.ID, Backend: chat.Backend, Binary: binary, WorkingDirectory: directory,
		NativeSessionID: chat.NativeSessionID, NativeSessionPath: chat.NativeSessionPath,
		Prompt: strings.TrimSpace(input.Message), Model: chat.Model, ReasoningEffort: chat.ReasoningEffort, PermissionMode: chat.PermissionMode,
		MCP: mcp, Library: resources,
	}, nil)
	if err != nil {
		return result, err
	}
	// goal get/clear 保持专用控制接口语义，只返回反馈，不更新会话设置或历史。
	if goal != nil {
		return result, nil
	}
	if result.SessionID != "" && result.SessionID != chat.NativeSessionID {
		if err := a.store.SetNativeSession(chat.ID, result.SessionID); err != nil {
			return result, err
		}
	}
	return a.saveNativeCommandResult(ctx, latest, chat, result)
}

// 控制结果与进程内消息队列具有相同生命周期；保留有限窗口供快照和重连读取。
func (a *App) publishCommandResult(chatID string, entry *queuedMessage, message string) {
	a.queueMu.Lock()
	defer a.queueMu.Unlock()
	a.appendCommandResultLocked(chatID, chatmodel.CommandResult{
		ID: entry.id, ClientMessageID: entry.input.ClientMessageID, Command: entry.input.Message, Message: message, CreatedAt: time.Now().UnixMilli(),
	})
}

func (a *App) appendCommandResultLocked(chatID string, result chatmodel.CommandResult) {
	if a.commandResults == nil {
		a.commandResults = make(map[string][]chatmodel.CommandResult)
	}
	results := append(a.commandResults[chatID], result)
	if len(results) > maxQueuedMessages {
		results = slices.Clone(results[len(results)-maxQueuedMessages:])
	}
	a.commandResults[chatID] = results
}

func (a *App) chatCommandResults(chatID string) []chatmodel.CommandResult {
	a.queueMu.Lock()
	defer a.queueMu.Unlock()
	return append([]chatmodel.CommandResult{}, a.commandResults[chatID]...)
}

func (s *Store) saveCommandSettings(id string, result agent.AgentResult) error {
	if result.Model != "" {
		if err := chatmodel.ValidateCodexOptions(chatmodel.CodexOptions{Model: result.Model, ReasoningEffort: result.ReasoningEffort}); err != nil {
			return fmt.Errorf("invalid native settings: %w", err)
		}
	}
	_, err := s.db.Exec(`UPDATE sessions SET model=?,reasoning_effort=?,permission_mode=? WHERE id=?`, result.Model, result.ReasoningEffort, result.PermissionMode, id)
	return s.notify(err, changeNavigation)
}
