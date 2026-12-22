package workspace

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func validateGoalInput(input messageInput) error {
	command, err := chatmodel.ParseGoalCommand(input.Message)
	if err != nil {
		return err
	}
	if command == nil {
		return nil
	}
	if len(input.files) > 0 {
		return fmt.Errorf("Goal commands do not accept attachments")
	}
	// 显式排队的查询和清除在空闲边界走原生控制路径，普通消息仍不可代替控制接口。
	if command.Action != "set" && !input.allowGoalControl && input.Delivery != "queue" && input.Delivery != "steer" {
		return fmt.Errorf("Use the native goal control endpoint to view or clear a goal")
	}
	return nil
}

func (a *App) goalCommandResponse(w http.ResponseWriter, r *http.Request, chat chatmodel.Session, identity authIdentity) {
	if chat.Backend == chatmodel.BackendDSH {
		apiError(w, http.StatusConflict, "Use the native DSH command endpoint for goal controls")
		return
	}
	if chat.Backend.IsACP() {
		apiError(w, http.StatusConflict, "ACP chats do not use the local goal control endpoint")
		return
	}
	var input struct {
		Action string `json:"action"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.Action != "get" && input.Action != "clear" {
		apiError(w, 400, "Invalid goal command")
		return
	}
	a.turnMu.Lock()
	latest, ok := a.store.Get(chat.ID)
	if !ok {
		a.turnMu.Unlock()
		apiError(w, 404, "聊天不存在")
		return
	}
	chat = latest
	if a.closing || a.updating || chat.Status == chatmodel.StatusRunning || a.activeTurns[chat.ID] != nil || a.store.nativeSessionArchived(chat.Backend, chat.NativeSessionID) {
		a.turnMu.Unlock()
		apiError(w, 409, "Wait for the running response before using goal commands")
		return
	}
	if !a.enabled(chat.Backend) {
		a.turnMu.Unlock()
		apiError(w, 409, "agent 未启用或尚未安装")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	ctx, control := a.registerTurn(ctx, chat.ID, "goal:"+chatmodel.NewID())
	a.turns.Add(1)
	a.turnMu.Unlock()
	defer a.turns.Done()
	defer a.releaseTurn(chat.ID, control)
	if chat.NativeSessionID == "" {
		apiJSON(w, 200, map[string]string{"message": "No goal set."})
		return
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
	prompt := "/goal"
	if input.Action == "clear" {
		prompt += " clear"
	}
	mcp, err := a.prepareInactiveAgentMCP(identity, chat.ID)
	if err != nil {
		apiError(w, 500, "Could not prepare agent tools")
		return
	}
	resources, err := a.store.ChatLibrary(chat.ProjectID, chat.ID, prompt)
	if err != nil {
		apiError(w, 500, "Could not prepare project Library")
		return
	}
	result, err := a.runner.Run(ctx, agent.AgentRequest{
		ChatID: chat.ID, Backend: chat.Backend, Binary: binary, WorkingDirectory: directory,
		NativeSessionID: chat.NativeSessionID, NativeSessionPath: chat.NativeSessionPath,
		Prompt: prompt, Model: chat.Model, ReasoningEffort: chat.ReasoningEffort, PermissionMode: chat.PermissionMode,
		MCP: mcp, Library: resources,
	}, nil)
	if err != nil {
		apiError(w, 409, err.Error())
		return
	}
	apiJSON(w, 200, map[string]string{"message": result.Text})
}

func (a *App) nativeCommandRunning(chatID string) bool {
	control := a.activeTurns[chatID]
	return control != nil && (strings.HasPrefix(control.id, "goal:") || strings.HasPrefix(control.id, "command:") || strings.HasPrefix(control.id, "archive:") || strings.HasPrefix(control.id, "delete:"))
}
