package agent

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

func (p *agentProcess) claudeControl(ctx context.Context, request map[string]any) (map[string]any, error) {
	return p.claudeControlWithProgress(ctx, request, nil)
}

func (p *agentProcess) claudeControlWithProgress(ctx context.Context, request map[string]any, consume func(map[string]any) (bool, error)) (map[string]any, error) {
	// Only configuration acknowledgements have a deadline, never agent work.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	p.nextID++
	id := fmt.Sprintf("spool-control-%d", p.nextID)
	if err := p.write(map[string]any{"type": "control_request", "request_id": id, "request": request}); err != nil {
		return nil, err
	}
	for {
		value, err := p.read(ctx)
		if err != nil {
			return nil, err
		}
		if value["type"] == "control_request" {
			if err = p.denyClaudeRequest(value); err != nil {
				return nil, err
			}
		}
		if value["type"] != "control_response" || nestedString(value, "response", "request_id") != id {
			if consume != nil {
				if handled, err := consume(value); handled || err != nil {
					if err != nil {
						return nil, err
					}
					continue
				}
			}
			switch value["type"] {
			case claudeTaskStepEvent:
				p.queued = append(p.queued, value)
			case "system":
				switch value["subtype"] {
				case "background_tasks_changed", "task_started", "task_progress", "task_updated", "task_notification":
					p.queued = append(p.queued, value)
				}
			}
			continue
		}
		if nestedString(value, "response", "subtype") != "success" {
			return nil, fmt.Errorf("Claude %s failed: %s", request["subtype"], chatmodel.Clip(nestedString(value, "response", "error"), maxStderrBytes))
		}
		response, _ := value["response"].(map[string]any)
		body, _ := response["response"].(map[string]any)
		return body, nil
	}
}

func (p *agentProcess) denyClaudeRequest(value map[string]any) error {
	if nestedString(value, "request", "subtype") == "request_user_dialog" {
		// Unknown/undeclared dialogs may belong to another attached client.
		// A cancelled response would falsely record a human dismissal.
		return nil
	}
	if nestedString(value, "request", "subtype") == "elicitation" {
		return p.write(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "success", "request_id": value["request_id"], "response": map[string]any{"action": "decline", "content": nil},
		}})
	}
	return p.write(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": value["request_id"],
		"response": map[string]any{"behavior": "deny", "message": "This web chat does not grant tool permissions."},
	}})
}

func (p *agentProcess) handleClaudeApproval(ctx context.Context, value map[string]any, consume func(map[string]any) (bool, error), settleDialog, denyTool func(map[string]any) error) error {
	body, _ := value["request"].(map[string]any)
	protocol, ok := claudeApproval(body)
	if !ok {
		return p.denyClaudeRequest(value)
	}
	request := protocol.request
	settle := func(denied bool) error {
		if body["subtype"] == "can_use_tool" && denied && denyTool != nil {
			return denyTool(value)
		}
		if settleDialog != nil {
			return settleDialog(body)
		}
		return nil
	}
	withdrawn := false
	decision, err := p.awaitApproval(ctx, p.approve, request, func(event map[string]any) bool {
		withdrawn = event["type"] == "control_cancel_request" && event["request_id"] == value["request_id"]
		return withdrawn
	}, func(event map[string]any) bool {
		agentID := stringValue(itemField(body, "agent_id", "agentId"))
		parentID := stringValue(value["parent_tool_use_id"])
		if agentID == "" && parentID == "" {
			return event["type"] == "result" && stringValue(event["parent_tool_use_id"]) == ""
		}
		if event["type"] != "system" || !(agentID != "" && event["task_id"] == agentID || parentID != "" && event["tool_use_id"] == parentID) {
			return false
		}
		if runID := stringValue(body["run_id"]); runID != "" && stringValue(event["run_id"]) != "" && event["run_id"] != runID {
			return false
		}
		return event["subtype"] == "task_notification" || event["subtype"] == "task_updated" && claudeTaskTerminal(nestedString(event, "patch", "status"))
	}, consume)
	if errors.Is(err, errApprovalResolved) {
		if withdrawn || body["subtype"] == "can_use_tool" {
			return settle(true)
		}
		return nil
	}
	if err != nil {
		return err
	}
	decision, err = request.NormalizeResponse(decision)
	if err != nil {
		return err
	}
	if err := p.write(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": value["request_id"], "response": protocol.result(decision)}}); err != nil {
		return err
	}
	return settle(!decision.Allow)
}

const claudeNotesPermissionMode = "dontAsk"

func claudePermissionMode(value any) string {
	mode := stringValue(value)
	if mode == "default" {
		return "manual"
	}
	if chatmodel.ValidatePermissionMode(chatmodel.BackendClaude, mode) != nil {
		return ""
	}
	return mode
}

func claudeNotesToolBlock(kind string) bool {
	return kind == "tool_use" || strings.HasSuffix(kind, "_tool_use")
}

// A notes session has no app hooks or tools. Check the effective CLI policy
// before sending the transcript, including overrides from managed settings.
func (p *agentProcess) initializeClaudeNotes(ctx context.Context) error {
	if p.initialized || p.sessionID != "" {
		return errors.New("meeting notes cannot reuse a Claude session; no message was sent")
	}
	init, err := p.claudeControl(ctx, map[string]any{"subtype": "initialize"})
	if err != nil || init["current_permission_mode"] != claudeNotesPermissionMode || init["remote_control_auto_connect_default"] == true || init["remote_control_auto_on_by_default"] == true {
		return errors.New("could not verify Claude meeting notes permissions; no message was sent")
	}
	settings, err := p.claudeControl(ctx, map[string]any{"subtype": "get_settings"})
	effective, _ := settings["effective"].(map[string]any)
	if err != nil || effective["disableAllHooks"] != true {
		return errors.New("could not verify that Claude hooks are disabled; no message was sent")
	}
	status, err := p.claudeControl(ctx, map[string]any{"subtype": "mcp_status"})
	servers, ok := status["mcpServers"].([]any)
	if err != nil || !ok || len(servers) != 0 {
		return errors.New("could not verify that Claude MCP is disabled; no message was sent")
	}
	p.permissionMode, p.initialized = claudeNotesPermissionMode, true
	return nil
}

func (p *agentProcess) runClaude(ctx context.Context, request AgentRequest, emit func(AgentEvent) error) (AgentResult, error, bool) {
	emit = compactionEvents(emit)
	p.approve = request.Approve
	defer func() { p.approve = nil }()
	result := AgentResult{SessionID: p.sessionID, Model: p.model}
	hostWritesRestricted := false
	restrictHostWrites := func() {
		if !hostWritesRestricted {
			request.restrictHostWrites()
			hostWritesRestricted = true
		}
	}
	started := false
	hostPlanning, hostPlanningKnown := false, false
	setPermissionMode := func(mode string) {
		if mode == "" {
			return
		}
		p.permissionMode = mode
		if started {
			result.PermissionMode = mode
			planning := mode == "plan"
			if !hostPlanningKnown || planning != hostPlanning {
				hostPlanning, hostPlanningKnown = planning, true
				if request.SetHostPlanning != nil {
					request.setHostPlanning(planning)
				} else if planning {
					restrictHostWrites()
				}
			}
		}
	}
	type permissionModeObserved struct{}
	observePermissionMode := func(value map[string]any) {
		if value["type"] != "system" || (value["subtype"] != "init" && value["subtype"] != "status") {
			return
		}
		// 审批等待时已观察的状态不能在队列重放时再次更新权限。
		// 私有类型标记不能由原生 JSON 伪造，其他事件语义仍正常处理。
		if _, observed := value["spoolPermissionModeObserved"].(permissionModeObserved); observed {
			return
		}
		value["spoolPermissionModeObserved"] = permissionModeObserved{}
		id := stringValue(value["session_id"])
		if stringValue(value["parent_tool_use_id"]) == "" && (p.sessionID == "" || id == "" || id == p.sessionID) {
			setPermissionMode(claudePermissionMode(value["permissionMode"]))
		}
	}
	control := func(body map[string]any) (map[string]any, error) {
		return p.claudeControlWithProgress(ctx, body, func(value map[string]any) (bool, error) {
			observePermissionMode(value)
			return false, nil
		})
	}
	resuming := !p.initialized && request.NativeSessionID != ""
	if request.NotesOnly {
		if err := p.initializeClaudeNotes(ctx); err != nil {
			return result, err, false
		}
		request.PermissionMode = claudeNotesPermissionMode
	} else if !p.initialized {
		response, err := control(claudeInitializeRequest())
		if err != nil {
			return result, p.libraryMCPStartupError(chatmodel.BackendClaude, err), false
		}
		if err := p.validateClaudeLibrary(ctx, response); err != nil {
			return result, err, false
		}
		setPermissionMode(claudePermissionMode(response["current_permission_mode"]))
		commands, _ := response["commands"].([]any)
		p.claudeCommands = claudeCommands(response)
		for _, entry := range commands {
			command, _ := entry.(map[string]any)
			if command["name"] == "goal" && command["builtin"] == true {
				p.claudeGoalSupported = true
			}
		}
		p.initialized = true
	}
	if err := p.validateClaudeLibraryMCPs(ctx); err != nil {
		return result, err, false
	}
	if command, _ := chatmodel.ParseGoalCommand(request.Prompt); command != nil && !p.claudeGoalSupported {
		return result, fmt.Errorf("Installed Claude Code does not advertise native /goal support; update the CLI or check its policy (no prompt fallback)"), true
	}
	slash := chatmodel.ParseSlashCommand(request.Prompt)
	if slash != nil && p.library != nil {
		if native, ok := p.library.claudeNames[slash.Name]; ok {
			request.Prompt = "/" + native
			if slash.Arguments != "" {
				request.Prompt += " " + slash.Arguments
			}
			slash = chatmodel.ParseSlashCommand(request.Prompt)
		}
	}
	localPlan := false
	if slash != nil {
		command, supported := chatmodel.FindSlashCommand(p.claudeCommands, slash.Name)
		if !supported {
			return result, fmt.Errorf("Claude Code does not advertise /%s in this session (no prompt fallback)", slash.Name), true
		}
		if command.Kind == "client" {
			return result, fmt.Errorf("Use the Spool session command endpoint for /%s", slash.Name), true
		}
		if command.NativeName != "" {
			request.Prompt = "/" + command.NativeName
			if slash.Arguments != "" {
				request.Prompt += " " + slash.Arguments
			}
		}
		if command.Name != "plan" && restrictHostWritesForCommandName(chatmodel.BackendClaude, command.Name) {
			restrictHostWrites()
		}
		if command.Name == "plan" {
			request.PermissionMode = "plan"
			localPlan = slash.Arguments == ""
			if !localPlan {
				request.Prompt, slash = slash.Arguments, nil
			}
		}
	}
	if p.sessionID == "" {
		p.sessionID = request.NativeSessionID
	} else if request.NativeSessionID != "" && request.NativeSessionID != p.sessionID {
		return result, fmt.Errorf("Claude session ID changed unexpectedly; no message was sent"), false
	}
	modelChanged := request.Model != p.selectedModel
	if modelChanged {
		var model any
		if request.Model != "" {
			model = request.Model
		}
		if _, err := control(map[string]any{"subtype": "set_model", "model": model}); err != nil {
			return result, fmt.Errorf("Claude model selection failed: %w", err), false
		}
		p.selectedModel, p.model = request.Model, request.Model
	}
	mode := request.PermissionMode
	if mode == "" {
		mode = chatmodel.DefaultPermissionMode(chatmodel.BackendClaude)
	}
	if mode != p.permissionMode || modelChanged {
		response, err := control(map[string]any{"subtype": "set_permission_mode", "mode": mode})
		if err != nil {
			return result, fmt.Errorf("Claude permission mode selection failed: %w", err), false
		}
		if applied := stringValue(response["mode"]); applied != "" && claudePermissionMode(applied) != mode {
			return result, fmt.Errorf("Claude did not apply the selected permission mode; no message was sent"), false
		}
		setPermissionMode(mode)
	}
	if request.ReasoningEffort != p.effort || (modelChanged && request.ReasoningEffort != "") {
		var effort any
		if request.ReasoningEffort != "" {
			effort = request.ReasoningEffort
		}
		// The flag layer is session-local; it never writes Claude settings files.
		if _, err := control(map[string]any{"subtype": "apply_flag_settings", "settings": map[string]any{"effortLevel": effort}}); err != nil {
			return result, fmt.Errorf("Claude reasoning level selection failed; update Claude Code if unsupported: %w", err), false
		}
		p.effort = request.ReasoningEffort
	}
	if request.ReasoningEffort != "" {
		settings, err := control(map[string]any{"subtype": "get_settings"})
		if err != nil {
			return result, fmt.Errorf("Claude reasoning level confirmation failed: %w", err), false
		}
		if applied := nestedString(settings, "applied", "effort"); applied != request.ReasoningEffort {
			return result, fmt.Errorf("Claude applied reasoning level %q instead of %q; check CLI settings or policy", applied, request.ReasoningEffort), false
		}
	}
	result.Model = p.model
	result.ReasoningEffort = p.effort
	started = true
	setPermissionMode(p.permissionMode)
	if localPlan {
		result.Text = "Plan mode enabled."
		return result, nil, true
	}
	content, err := claudeUserContent(request)
	if err != nil {
		return result, err, false
	}
	inputID := newUUID()
	if err := request.checkBeforeTranscript(ctx); err != nil {
		return result, err, false
	}
	if err := p.write(map[string]any{"type": "user", "session_id": p.sessionID, "uuid": inputID,
		"message": map[string]any{"role": "user", "content": content}, "parent_tool_use_id": nil}); err != nil {
		return result, err, false
	}
	result.SessionID = p.sessionID
	p.beginSteering(request.TurnID, "")
	defer p.endSteering()
	turns := claudeTurns{mainID: inputID, resumePreamble: resuming, steering: map[string]bool{}}
	if result.Model != "" {
		if err := emit(AgentEvent{Type: "model", Model: result.Model, ReasoningEffort: p.effort}); err != nil {
			return result, err, false
		}
	}
	messageTexts := make(map[string]string)
	messageOrder := []string{}
	wireMessages, retiredWireMessages := map[string]string{}, map[string]bool{}
	messagePhases := make(map[string]string)
	messageOrigins := make(map[string]string)
	turnTextMessages := []string{}
	currentMessage, lastTextMessage, lastAssistantMessage := "", "", ""
	messageStarted := false
	messageNumber := 0
	newMessage := func() string {
		messageNumber++
		return fmt.Sprintf("claude-message-%d", messageNumber)
	}
	emitText := func(id, text, origin string) error {
		if text == "" {
			return nil
		}
		if origin == "" {
			origin = messageOrigins[id]
		}
		if origin == "" {
			origin = chatmodel.TextOriginModel
		}
		messageOrigins[id] = origin
		if _, exists := messageTexts[id]; !exists {
			messageOrder = append(messageOrder, id)
		}
		if id != lastTextMessage {
			turnTextMessages = append(turnTextMessages, id)
		}
		messageTexts[id] += text
		lastTextMessage = id
		result.Text += text
		part := chatmodel.Part{ID: id, Phase: messagePhases[id], Role: "assistant", Kind: "text", TextOrigin: origin, Model: result.Model, Text: text}
		return emit(AgentEvent{Type: "delta", Text: text, Part: &part})
	}
	setPhase := func(id, phase string) error {
		if id == "" || phase == "" || messagePhases[id] == phase {
			return nil
		}
		messagePhases[id] = phase
		part := chatmodel.Part{ID: id, Phase: phase, Role: "assistant", Kind: "text"}
		return emit(AgentEvent{Type: "message", Part: &part})
	}
	seenActivity := make(map[string]string)
	settleDialog := func(body map[string]any) error {
		if body["subtype"] != "request_user_dialog" || body["dialog_kind"] != "refusal_fallback_prompt" {
			return nil
		}
		payload, _ := body["payload"].(map[string]any)
		uuids, _ := payload["retractedMessageUuids"].([]any)
		ids := []string{}
		for _, value := range uuids {
			uuid := stringValue(value)
			if uuid == "" {
				continue
			}
			retiredWireMessages[uuid] = true
			id := wireMessages[uuid]
			if id == "" {
				for _, queued := range p.queued {
					if queued["type"] == "assistant" && queued["uuid"] == uuid {
						id = nestedString(queued, "message", "id")
						break
					}
				}
			}
			if id != "" {
				ids = append(ids, id)
				delete(messageTexts, id)
			}
		}
		if len(ids) == 0 {
			return nil
		}
		result.Text, lastTextMessage = "", ""
		for _, id := range messageOrder {
			result.Text += messageTexts[id]
		}
		for i := len(turnTextMessages) - 1; i >= 0; i-- {
			if id := turnTextMessages[i]; messageTexts[id] != "" {
				lastTextMessage = id
				break
			}
		}
		return emit(AgentEvent{Type: "retract", RetractedIDs: ids})
	}
	var streamedThinking string
	var tasks claudeTasks
	var followups claudeFollowups
	taskEmit := func(event AgentEvent) error {
		if event.Type == "activity" {
			result.Activities = append(result.Activities, event.Text)
		}
		return emit(event)
	}
	var turnErr error
	startSteer := func(id string) error {
		turns.joinAutomatic([]string{id})
		followups.join([]string{id})
		turns.steering[id] = true
		turns.reply, turns.replyID = claudeUserReply, ""
		turns.replyInputs = []string{id}
		result.Steered++
		return emit(AgentEvent{Type: "steered", SteerID: id})
	}
	acknowledgeSteering := func(ids []string) error {
		for _, id := range ids {
			if p.takeClaudeSteer(id) != "" {
				if err := startSteer(id); err != nil {
					return err
				}
			}
		}
		return nil
	}
	trackTask := func(id string) {
		if task := tasks.tasks[id]; task != nil && task.progress.Background {
			followups.track(id, tasks.runs[task])
		} else if edge, known := tasks.background.legacy[id]; known && edge.background {
			followups.track(id, edge.runID)
		}
	}
	consumeTask := func(value map[string]any) (bool, error) {
		// This also runs while approvals or command-settings responses are pending.
		observePermissionMode(value)
		if value["type"] == "assistant" && stringValue(value["parent_tool_use_id"]) == "" && value["historical"] != true && !retiredWireMessages[stringValue(value["uuid"])] && !claudeCompactionRecord(value) {
			message, _ := value["message"].(map[string]any)
			content, _ := message["content"].([]any)
			for _, block := range content {
				item, _ := block.(map[string]any)
				if item["type"] == "tool_use" {
					followups.observeCall(item)
				}
			}
		}
		if value["type"] == "user" && stringValue(value["parent_tool_use_id"]) == "" && value["historical"] != true && !claudeCompactionRecord(value) {
			message, _ := value["message"].(map[string]any)
			content, _ := message["content"].([]any)
			for _, block := range content {
				item, _ := block.(map[string]any)
				if stringValue(item["type"]) == "tool_result" {
					followups.observeToolResult(item)
				}
			}
		}
		if value["type"] == "system" && value["subtype"] == "status" && value["status"] == "requesting" && stringValue(value["parent_tool_use_id"]) == "" {
			followups.observeRequest(value)
		}
		if value["type"] == claudeTaskStepEvent {
			event, ok := value["event"].(claudeStepEvent)
			if !ok {
				return true, nil
			}
			return true, tasks.stepEvent(event, taskEmit)
		}
		// 生命周期消息也可能有父工具 ID，先于子消息处理。
		if value["type"] == "system" {
			previousBackground := tasks.background.live
			for id, run := range previousBackground {
				followups.track(id, run)
			}
			if handled, err := tasks.system(value, taskEmit); handled || err != nil {
				if err != nil {
					return true, err
				}
				for id, run := range tasks.background.live {
					followups.track(id, run)
				}
				subtype, id, run := stringValue(value["subtype"]), stringValue(value["task_id"]), stringValue(value["run_id"])
				trackTask(id)
				followups.output(id, run, stringValue(value["output_file"]))
				notification := subtype == "task_notification" && claudeTaskTerminal(stringValue(value["status"]))
				terminalPatch := subtype == "task_updated" && claudeTaskTerminal(nestedString(value, "patch", "status"))
				skip := value["ambient"] == true || value["skip_transcript"] == true || !claudeBlocksLocally(value)
				if skip && id != "" && (subtype == "task_started" || notification || terminalPatch) {
					// 快照模式下非子代理任务不建卡，必须先登记再标记无跟进，避免退场后误等待。
					followups.track(id, run)
					followups.complete(id, run, true)
				}
				if subtype == "background_tasks_changed" {
					entries, _ := value["tasks"].([]any)
					for _, entry := range entries {
						task, _ := entry.(map[string]any)
						taskID, taskRun := stringValue(task["task_id"]), stringValue(task["run_id"])
						followups.output(taskID, taskRun, stringValue(task["output_file"]))
						if task["ambient"] == true || task["skip_transcript"] == true {
							followups.track(taskID, taskRun)
							followups.complete(taskID, taskRun, true)
						}
					}
				}
				for id, run := range previousBackground {
					if _, live := tasks.background.live[id]; !live {
						followups.complete(id, run, false)
					}
				}
				if notification || terminalPatch {
					followups.complete(id, run, skip)
				}
				return true, nil
			}
		}
		if parent := stringValue(value["parent_tool_use_id"]); parent != "" && value["type"] != "control_request" && value["type"] != "control_cancel_request" {
			return true, tasks.nested(value, parent, taskEmit)
		}
		return false, nil
	}
	denyTool := func(value map[string]any) error { return tasks.toolDenied(value, taskEmit) }
	for {
		waiting := turns.waiting()
		if !waiting && len(turns.automatic) == 0 && len(p.queued) == 0 && !tasks.runningAfterTurn() && !followups.waiting() && p.closeClaudeSteering() {
			// A snapshot can retire a task whose terminal edge was lost. Keep
			// its displayed outcome unknown instead of leaving it running.
			if err := tasks.abandon(taskEmit); err != nil {
				return result, err, false
			}
			if turnErr != nil {
				return result, turnErr, true
			}
			if strings.TrimSpace(result.Text) == "" && slash == nil {
				return result, fmt.Errorf("Claude Code finished without an assistant message"), true
			}
			if slash != nil {
				// Local commands may change native settings without a model event.
				// 设置响应之前仍可能收到该命令缓冲的任务步骤。
				settings, err := p.claudeControlWithProgress(ctx, map[string]any{"subtype": "get_settings"}, consumeTask)
				if err != nil {
					return result, fmt.Errorf("confirm Claude command settings: %w", err), false
				}
				applied, _ := settings["applied"].(map[string]any)
				if model, ok := applied["model"].(string); ok && model != "" {
					p.model, p.selectedModel, result.Model = model, model, model
				}
				if effort, ok := applied["effort"].(string); ok {
					p.effort, result.ReasoningEffort = effort, effort
				}
				setPermissionMode(claudePermissionMode(applied["permissionMode"]))
				if result.Text == "" {
					result.Text = "Command completed."
				}
			}
			// Keep stdin open: another user message starts the next turn in this CLI.
			return result, nil, true
		}
		var value map[string]any
		var err error
		if len(p.queued) > 0 {
			value, p.queued = p.queued[0], p.queued[1:]
		} else {
			// 后台任务静默或通知尚待处理时继续读取；只由终态、取消或进程退出结算。
			// 尚未确认的插话也复用相同读取路径，不设任务总期限或跟进宽限期。
			value, err = p.read(ctx)
		}
		if err != nil {
			return result, err, false
		}
		if handled, err := consumeTask(value); handled || err != nil {
			if err != nil {
				return result, err, false
			}
			continue
		}
		kind := stringValue(value["type"])
		if kind == "assistant" && (value["historical"] == true || retiredWireMessages[stringValue(value["uuid"])] || claudeCompactionRecord(value)) {
			continue
		}
		part, command := claudeCommandOutput(value)
		if command || kind == "assistant" || kind == "stream_event" && nestedString(value, "event", "type") != "ping" {
			ids := claudeInputIDs(value)
			if err := acknowledgeSteering(ids); err != nil {
				return result, err, false
			}
			previous := turns.reply
			if !turns.observeOutput(value, ids, followups.waiting() || len(tasks.background.live) > 0 || len(turns.automatic) > 0) {
				if previous == claudeAutomaticReply && turns.reply == claudeForeignReply {
					followups.abort()
				}
				continue
			}
			if previous != turns.reply && turns.reply == claudeAutomaticReply {
				followups.begin()
			} else if previous == claudeAutomaticReply && turns.reply == claudeUserReply {
				followups.join(turns.replyInputs)
			}
		}
		if command {
			if part.Text == "" || retiredWireMessages[stringValue(value["uuid"])] {
				continue
			}
			id := part.ID
			if id == "" {
				id = newMessage()
			}
			if uuid := stringValue(value["uuid"]); uuid != "" {
				wireMessages[uuid] = id
			}
			if err := setPhase(id, part.Phase); err != nil {
				return result, err, false
			}
			text := part.Text
			if previous := messageTexts[id]; strings.HasPrefix(text, previous) {
				text = text[len(previous):]
			} else if strings.HasPrefix(previous, text) {
				text = ""
			}
			if err := emitText(id, text, part.TextOrigin); err != nil {
				return result, err, false
			}
			continue
		}
		switch kind {
		case "command_lifecycle":
			commandID, state := stringValue(value["command_uuid"]), stringValue(value["state"])
			turns.automaticLifecycle(commandID, state, stringValue(value["wakeup_source"]))
			if commandID == inputID {
				if !turns.mainDone {
					switch state {
					case "queued":
						turns.mainQueued = true
					case "started", "completed":
						turns.startMain()
					case "cancelled", "discarded", "refused":
						if !turns.mainStarted || turns.mainQueued {
							return result, fmt.Errorf("Claude Code did not process the message: %s", state), false
						}
						// CLI 会在发出带错误详情的 result 前取消已开始的命令。
					}
				}
				continue
			}
			id, started := p.claudeSteerLifecycle(value)
			if started {
				if err := startSteer(id); err != nil {
					return result, err, false
				}
			} else if id != "" {
				if err := emit(AgentEvent{Type: "unsteered", SteerID: id}); err != nil {
					return result, err, false
				}
			} else if commandID != "" && !turns.known(commandID) {
				switch state {
				case "started":
					if stringValue(value["wakeup_source"]) != "" && (turns.reply == claudeNoReply || turns.reply == claudeAutomaticReply && turns.replyID == "") {
						turns.reply, turns.replyID = claudeAutomaticReply, commandID
						turns.replyInputs = []string{commandID}
						followups.begin()
					}
				case "cancelled", "discarded", "refused":
					if turns.reply == claudeAutomaticReply && turns.replyID == commandID {
						turns.reply, turns.replyID, turns.replyInputs = claudeNoReply, "", nil
						followups.abort()
					}
				}
			}
		case "control_request":
			if request.NotesOnly {
				return result, errors.New("Claude requested an action in a notes-only session"), false
			}
			if err := p.handleClaudeApproval(ctx, value, consumeTask, settleDialog, denyTool); err != nil {
				return result, err, false
			}
		case "system":
			if value["subtype"] == "session_state_changed" && value["state"] == "idle" {
				// idle 不证明已收到的任务通知已经被自动轮次消费。
				continue
			}
			if value["subtype"] == "status" || value["subtype"] == "compact_boundary" {
				// A status frame reporting only a permission change is not a
				// compaction status update.
				if value["subtype"] == "status" && value["status"] == nil && value["permissionMode"] != nil {
					continue
				}
				if value["subtype"] == "status" && value["status"] == "requesting" {
					seq := followups.takeRequest(value)
					if turns.reply != claudeForeignReply && turns.reply != claudeNoReply && turns.admitsResult(value, claudeInputIDs(value), false) {
						followups.absorbRequest(seq, turns.replyInputs)
					}
				}
				if err := emit(AgentEvent{Type: "compaction", Compacting: value["subtype"] == "status" && value["status"] == "compacting"}); err != nil {
					return result, err, false
				}
				continue
			}
			if stringValue(value["subtype"]) != "init" {
				continue
			}
			if id := stringValue(value["session_id"]); chatmodel.ValidID(id) {
				if p.sessionID != "" && id != p.sessionID {
					return result, fmt.Errorf("Claude returned a different session ID"), false
				}
				p.sessionID, result.SessionID = id, id
				directory := stringValue(value["cwd"])
				if !filepath.IsAbs(directory) || strings.ContainsAny(directory, "\x00\r\n") {
					directory = ""
				}
				if err := emit(AgentEvent{Type: "session", SessionID: id, WorkingDirectory: directory}); err != nil {
					return result, err, false
				}
			}
			if model := stringValue(value["model"]); model != "" {
				p.model, result.Model = model, model
				if err := emit(AgentEvent{Type: "model", Model: model, ReasoningEffort: p.effort}); err != nil {
					return result, err, false
				}
			}
		case "stream_event":
			switch nestedString(value, "event", "type") {
			case "message_start":
				messageStarted = true
				currentMessage = nestedString(value, "event", "message", "id")
				if currentMessage == "" {
					currentMessage = newMessage()
				}
				followups.absorb(currentMessage, turns.replyInputs)
				lastAssistantMessage = currentMessage
				streamedThinking = ""
			case "message_delta":
				delta, _ := value["event"].(map[string]any)["delta"].(map[string]any)
				if err := setPhase(currentMessage, claudeMessagePhase(delta)); err != nil {
					return result, err, false
				}
			case "message_stop":
				currentMessage, messageStarted = "", false
			case "content_block_start":
				if request.NotesOnly && claudeNotesToolBlock(nestedString(value, "event", "content_block", "type")) {
					return result, errors.New("Claude attempted to use a tool in a notes-only session"), false
				}
			case "content_block_delta":
				deltaType := nestedString(value, "event", "delta", "type")
				switch deltaType {
				case "text_delta":
					text := nestedString(value, "event", "delta", "text")
					if currentMessage == "" {
						currentMessage = newMessage()
					}
					if err := emitText(currentMessage, text, chatmodel.TextOriginModel); err != nil {
						return result, err, false
					}
				case "thinking_delta":
					text := nestedString(value, "event", "delta", "thinking")
					streamedThinking += text
					part := chatmodel.Part{Role: "assistant", Kind: "thinking", Model: result.Model, Text: text}
					if part.Text != "" {
						if err := emit(AgentEvent{Type: "part", Part: &part}); err != nil {
							return result, err, false
						}
					}
				}
			}
		case "assistant":
			message, _ := value["message"].(map[string]any)
			id := stringValue(message["id"])
			if id == "" || (!messageStarted && currentMessage != "") {
				id = currentMessage
			}
			if id == "" {
				id = newMessage()
			}
			followups.absorb(id, turns.replyInputs)
			lastAssistantMessage = id
			if uuid := stringValue(value["uuid"]); uuid != "" {
				wireMessages[uuid] = id
			}
			if err := setPhase(id, claudeMessagePhase(message)); err != nil {
				return result, err, false
			}
			if model := stringValue(message["model"]); model != "" && model != "<synthetic>" && model != result.Model {
				p.model, result.Model = model, model
				if err := emit(AgentEvent{Type: "model", Model: model, ReasoningEffort: p.effort}); err != nil {
					return result, err, false
				}
			}
			content, _ := message["content"].([]any)
			remaining := messageTexts[id]
			for _, part := range content {
				item, _ := part.(map[string]any)
				kind := stringValue(item["type"])
				if request.NotesOnly && claudeNotesToolBlock(kind) {
					return result, errors.New("Claude attempted to use a tool in a notes-only session"), false
				}
				switch kind {
				case "text":
					text := stringValue(item["text"])
					if strings.HasPrefix(remaining, text) {
						remaining = remaining[len(text):]
						continue
					}
					if strings.HasPrefix(text, remaining) {
						text = text[len(remaining):]
					} else if strings.HasSuffix(remaining, text) {
						text = ""
					}
					remaining = ""
					if err := emitText(id, text, chatmodel.TextOriginModel); err != nil {
						return result, err, false
					}
				case "thinking":
					// Depending on Claude CLI version, thinking can arrive either
					// as thinking_delta events or only in the completed assistant
					// message. Emit the missing suffix so both paths normalize to a
					// single Magpie thinking part.
					text := stringValue(item["thinking"])
					if text == "" {
						continue
					}
					delta := text
					if strings.HasPrefix(text, streamedThinking) {
						delta = text[len(streamedThinking):]
					}
					streamedThinking = text
					if delta == "" {
						continue
					}
					thinking := chatmodel.Part{Role: "assistant", Kind: "thinking", Model: result.Model, Text: delta}
					if err := emit(AgentEvent{Type: "part", Part: &thinking}); err != nil {
						return result, err, false
					}
				case "tool_use":
					followups.call(item, turns.replyInputs)
					if handled, taskErr := tasks.call(item, "", taskEmit); handled || taskErr != nil {
						if taskErr != nil {
							return result, taskErr, false
						}
						continue
					}
					id := stringValue(item["id"])
					if id == "" {
						id = stringValue(item["name"])
					}
					name := stringValue(item["name"])
					if id != "" && seenActivity[id] == "" {
						seenActivity[id] = name
						activity := "Using " + stringValue(item["name"])
						result.Activities = append(result.Activities, activity)
						part := claudeToolUsePart(item, result.Model)
						if err := emit(AgentEvent{Type: "activity", Text: activity, Part: &part}); err != nil {
							return result, err, false
						}
					}
				}
			}
			// Legacy streams can omit message_start; their next assistant event
			// must still get its own message boundary.
			if !messageStarted {
				currentMessage = ""
				streamedThinking = ""
			}
		case "user":
			if claudeCompactionRecord(value) {
				continue
			}
			if body := claudeToolUseResultMap(value); body != nil {
				taskID := stringValue(itemField(body, "backgroundTaskId", "agentId", "task_id"))
				outputPath := stringValue(itemField(body, "backgroundOutputPath", "outputFile", "output_file"))
				runID := stringValue(body["run_id"])
				if runID == "" {
					runID = stringValue(value["run_id"])
				}
				followups.output(taskID, runID, outputPath)
			}
			admitted := turns.reply != claudeForeignReply && turns.reply != claudeNoReply && turns.admitsResult(value, claudeInputIDs(value), false)
			message, _ := value["message"].(map[string]any)
			content, _ := message["content"].([]any)
			for _, block := range content {
				item, _ := block.(map[string]any)
				if stringValue(item["type"]) != "tool_result" {
					continue
				}
				if admitted {
					followups.result(item, value)
					followups.toolResult(item, lastAssistantMessage, turns.replyInputs)
				} else {
					followups.discardToolResult(item)
				}
				if handled, taskErr := tasks.result(item, value, taskEmit); handled || taskErr != nil {
					if taskErr != nil {
						return result, taskErr, false
					}
					continue
				}
				name := seenActivity[stringValue(item["tool_use_id"])]
				part := claudeToolResultPart(item)
				if diff := claudeToolResultDiff(claudeToolUseResultValue(value)); diff != "" {
					part.Text = strings.TrimSpace(strings.TrimSpace(part.Text) + "\n" + diff)
				}
				if part.Text == "" && part.Native == nil && len(part.Images) == 0 {
					continue
				}
				activity := "Tool result"
				if name != "" {
					activity += ": " + name
				}
				result.Activities = append(result.Activities, activity)
				if err := emit(AgentEvent{Type: "activity", Text: activity, Part: &part}); err != nil {
					return result, err, false
				}
			}
		case "result":
			ids := claudeInputIDs(value)
			if err := acknowledgeSteering(ids); err != nil {
				return result, err, false
			}
			// 兼容仅返回 result 的自动轮次，但不能把旧主输入或外部轮次当作通知确认。
			if turns.reply == claudeNoReply && !turns.waiting() && (followups.waiting() || len(tasks.background.live) > 0 || len(turns.automatic) > 0) {
				turns.observeOutput(value, ids, true)
			}
			if !turns.admitsResult(value, ids, slash != nil) {
				turns.discardResult(ids)
				continue
			}
			if turns.reply == claudeAutomaticReply {
				followups.begin()
			}
			if err := emit(AgentEvent{Type: "compaction"}); err != nil {
				return result, err, false
			}
			if id := stringValue(value["session_id"]); chatmodel.ValidID(id) {
				if p.sessionID != "" && id != p.sessionID {
					return result, fmt.Errorf("Claude returned a different session ID"), false
				}
				p.sessionID, result.SessionID = id, id
				if err := emit(AgentEvent{Type: "session", SessionID: id}); err != nil {
					return result, err, false
				}
			}
			full := stringValue(value["result"])
			if full != "" {
				id, text := lastTextMessage, full
				if id != "" && strings.HasPrefix(full, messageTexts[id]) {
					text = full[len(messageTexts[id]):]
				} else if id != "" && messagePhases[id] == "final_answer" && strings.HasSuffix(messageTexts[id], full) {
					text = ""
				} else {
					id = newMessage()
				}
				if id == "" {
					id = newMessage()
				}
				if value["subtype"] == "success" && value["is_error"] != true {
					if err := setPhase(id, "final_answer"); err != nil {
						return result, err, false
					}
				}
				if err := emitText(id, text, messageOrigins[id]); err != nil {
					return result, err, false
				}
			}
			if stringValue(value["subtype"]) != "success" || value["is_error"] == true {
				message := stringValue(value["error"])
				if message == "" {
					if errors, ok := value["errors"].([]any); ok {
						for _, item := range errors {
							message += stringValue(item) + "\n"
						}
					}
				}
				if strings.TrimSpace(message) == "" {
					message = "turn failed without an error message"
				}
				// 先记下失败，继续读取后台任务与已经提交的插话。
				if turnErr == nil {
					turnErr = fmt.Errorf("Claude Code turn failed: %s", chatmodel.Clip(message, maxStderrBytes))
				}
			}
			turns.settle(ids)
			// 主回复读取的任务结果和自动轮次覆盖的通知均由所属 result 结算，
			// 不能在此追认答复过程中到达但尚未被处理的其它通知。
			followups.settle(ids)
			currentMessage, lastTextMessage, lastAssistantMessage, messageStarted, streamedThinking = "", "", "", false, ""
			turnTextMessages = turnTextMessages[:0]
		}
	}
}
