package agent

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

type codexRPCError struct {
	method, message string
	code            float64
}

func (e *codexRPCError) Error() string { return "Codex " + e.method + ": " + e.message }

var errCodexNotesTool = errors.New("Codex attempted to use a tool during meeting notes generation")

// 纪要仅接受已知的纯文本及推理事件，不把未来的工具类型当作普通活动。
func codexNotesEventAllowed(value map[string]any) bool {
	if value["method"] == nil {
		return true // RPC 响应
	}
	method := stringValue(value["method"])
	if value["id"] != nil {
		return false // 不响应审批、客户端工具和交互请求
	}
	params, _ := value["params"].(map[string]any)
	allowedItem := func(item map[string]any) bool {
		switch codexItemKind(item) {
		case "usermessage", "agentmessage", "reasoning":
			return true
		default:
			return codexCompactionItem(item)
		}
	}
	switch method {
	case "item/started", "item/completed":
		item, _ := params["item"].(map[string]any)
		return allowedItem(item)
	case "item/agentMessage/delta", "item/reasoning/summaryTextDelta", "item/reasoning/summaryPartAdded", "item/reasoning/textDelta":
		return true
	case "turn/started", "turn/completed":
		turn, _ := params["turn"].(map[string]any)
		items, _ := turn["items"].([]any)
		for _, value := range items {
			item, _ := value.(map[string]any)
			if !allowedItem(item) {
				return false
			}
		}
		return true
	default:
		return !strings.HasPrefix(method, "item/")
	}
}

func (p *agentProcess) codexRPC(ctx context.Context, method string, params map[string]any) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	p.nextID++
	id := p.nextID
	startsWork := method == "turn/start" || method == "review/start" || method == "thread/compact/start"
	if method == "thread/resume" && p.codexResumePlanning != nil {
		// 重试的响应快照不应被前一次失败握手的通知覆盖。
		p.codexResumePlanning.mode = ""
	}
	if err := p.write(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	for {
		value, err := p.read(ctx)
		if err != nil {
			return nil, err
		}
		p.observeCodexPlanning(value)
		if p.codexNotesOnly && !codexNotesEventAllowed(value) {
			return nil, errCodexNotesTool
		}
		if value["id"] == float64(id) && value["method"] == nil {
			if rpcError, ok := value["error"].(map[string]any); ok {
				code, _ := rpcError["code"].(float64)
				return nil, &codexRPCError{method: method, message: chatmodel.Clip(stringValue(rpcError["message"]), maxStderrBytes), code: code}
			}
			result, ok := value["result"].(map[string]any)
			if !ok {
				return nil, fmt.Errorf("Codex %s returned no result", method)
			}
			return result, nil
		}
		if value["id"] != nil && value["method"] != nil {
			if startsWork {
				if len(p.queued) >= 1024 {
					return nil, fmt.Errorf("too many Codex requests before turn acknowledgement")
				}
				p.queued = append(p.queued, value)
			} else if err := p.denyCodexRequest(value); err != nil {
				return nil, err
			}
		} else if startsWork && value["method"] != nil {
			if len(p.queued) >= 1024 {
				return nil, fmt.Errorf("too many Codex events before turn acknowledgement")
			}
			p.queued = append(p.queued, value)
		}
	}
}

type codexPlanningState struct {
	threadID, mode string
}

// A settings notification may arrive during RPC or while an approval is open.
// 只同步当前原生 thread 的规划状态；固定只读约束由独立回调保持。
func (p *agentProcess) observeCodexPlanning(value map[string]any) {
	threadID := p.sessionID
	if threadID == "" && p.codexResumePlanning != nil {
		threadID = p.codexResumePlanning.threadID
	}
	if value["method"] != "thread/settings/updated" || threadID == "" || nestedString(value, "params", "threadId") != threadID {
		return
	}
	mode := nestedString(value, "params", "threadSettings", "collaborationMode", "mode")
	if mode != "plan" && mode != "default" {
		return
	}
	if p.sessionID == "" {
		// 身份验证前仅保留最新状态，不重放过时的退出通知来暂时开放写权限。
		p.codexResumePlanning.mode = mode
		return
	}
	p.codexPlanningEpoch++
	p.codexPlanning = mode == "plan"
	if p.codexHostPlanning != nil {
		p.codexHostPlanning(p.codexPlanning)
	} else if p.codexPlanning && p.codexRestrictWrites != nil {
		p.codexRestrictWrites()
	}
}

func (p *agentProcess) resumeCodex(ctx context.Context, params map[string]any) (map[string]any, error) {
	response, err := p.codexRPC(ctx, "thread/resume", params)
	var failure *codexRPCError
	if !errors.As(err, &failure) || failure.message != "This chat uses model provider “”, which is no longer configured. Restore this provider’s configuration to continue." {
		return response, err
	}
	if _, explicit := params["modelProvider"]; explicit {
		return nil, err
	}
	// Older converted rollouts omitted the provider. Codex can index that as an
	// empty binding and reject resume before applying the project's default.
	// Recover that missing binding without replacing a named, removed provider.
	provider, configErr := p.codexModelProvider(ctx, stringValue(params["cwd"]))
	if configErr != nil {
		return nil, fmt.Errorf("%w; read current provider: %v", err, configErr)
	}
	retry := maps.Clone(params)
	retry["modelProvider"] = provider
	return p.codexRPC(ctx, "thread/resume", retry)
}

func (p *agentProcess) codexModelProvider(ctx context.Context, directory string) (string, error) {
	config, err := p.codexRPC(ctx, "config/read", map[string]any{"includeLayers": false, "cwd": directory})
	if err != nil {
		return "", err
	}
	current, ok := config["config"].(map[string]any)
	if !ok {
		return "", errors.New("Codex config/read returned no configuration")
	}
	provider := stringValue(current["model_provider"])
	// config/read leaves this null when using Codex's built-in OpenAI default.
	if current["model_provider"] == nil {
		provider = "openai"
	}
	if strings.TrimSpace(provider) == "" {
		return "", errors.New("Codex config/read returned an empty model provider")
	}
	return provider, nil
}

// A request is answered for the thread and turn it was raised in: the chat's
// own, or one of its descendants'.
func (p *agentProcess) handleCodexApproval(ctx context.Context, value map[string]any, threadID, turnID string) error {
	params, _ := value["params"].(map[string]any)
	method := stringValue(value["method"])
	requestTurn := stringValue(params["turnId"])
	requestThread := stringValue(params["threadId"])
	legacy := method == "execCommandApproval" || method == "applyPatchApproval"
	if legacy {
		requestThread = stringValue(params["conversationId"])
	}
	if requestThread != threadID || (requestTurn != turnID && !((method == "mcpServer/elicitation/request" || legacy) && requestTurn == "")) {
		return p.denyCodexRequest(value)
	}
	protocol, ok := codexApproval(method, params)
	if !ok {
		return p.denyCodexRequest(value)
	}
	request := protocol.request
	decision, err := p.awaitApproval(ctx, p.approve, request, func(event map[string]any) bool {
		params, _ := event["params"].(map[string]any)
		return event["method"] == "serverRequest/resolved" && stringValue(params["threadId"]) == threadID && fmt.Sprint(params["requestId"]) == fmt.Sprint(value["id"])
	}, func(event map[string]any) bool {
		params, _ := event["params"].(map[string]any)
		return event["method"] == "turn/completed" && stringValue(params["threadId"]) == threadID && nestedString(params, "turn", "id") == turnID
	}, func(value map[string]any) (bool, error) {
		p.observeCodexPlanning(value)
		return false, nil // keep the settings event for model/effort updates
	})
	if errors.Is(err, errApprovalResolved) {
		return nil
	}
	if err != nil {
		return err
	}
	decision, err = request.NormalizeResponse(decision)
	if err != nil {
		return err
	}
	return p.write(map[string]any{"id": value["id"], "result": protocol.result(decision)})
}

func (p *agentProcess) denyCodexRequest(value map[string]any) error {
	response := map[string]any{"id": value["id"]}
	switch stringValue(value["method"]) {
	case "execCommandApproval", "applyPatchApproval":
		response["result"] = map[string]any{"decision": "abort"}
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		response["result"] = map[string]any{"decision": "decline"}
	case "item/permissions/requestApproval":
		response["result"] = map[string]any{"permissions": map[string]any{}, "scope": "turn"}
	case "item/tool/requestUserInput":
		response["result"] = map[string]any{"answers": map[string]any{}}
	case "mcpServer/elicitation/request":
		response["result"] = map[string]any{"action": "decline", "content": nil}
	default:
		response["error"] = map[string]any{"code": -32601, "message": "This web chat does not grant interactive permissions or provide client tools."}
	}
	return p.write(response)
}

func codexMeetingNotesSchema() map[string]any {
	text := map[string]string{"type": "string"}
	item := map[string]any{"type": "object", "additionalProperties": false, "required": []string{"title", "description"},
		"properties": map[string]any{"title": text, "description": text}}
	return map[string]any{"type": "object", "additionalProperties": false, "required": []string{"notes", "task_suggestions"},
		"properties": map[string]any{"notes": text, "task_suggestions": map[string]any{"type": "array", "items": item}}}
}

func codexMeetingDialogueReviewSchema() map[string]any {
	integer := map[string]string{"type": "integer"}
	item := map[string]any{"type": "object", "additionalProperties": false, "required": []string{"id", "speaker"},
		"properties": map[string]any{"id": integer, "speaker": integer}}
	return map[string]any{"type": "object", "additionalProperties": false, "required": []string{"corrections"},
		"properties": map[string]any{"corrections": map[string]any{"type": "array", "items": item}}}
}

func validNotesMCPName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// CodexWorkReviewReceiver 是一次性审核审批展示并固定的唯一接收端。
const CodexWorkReviewReceiver = codexOpenAIReceiver

// 部分版本不在 turn/completed 重发 items；若附带原生终稿，不允许它与已交付的终稿冲突。
func codexWorkReviewTerminalMatches(params map[string]any, messageID, text string) bool {
	turn, _ := params["turn"].(map[string]any)
	if messageID == "" || turn["error"] != nil {
		return false
	}
	raw, present := turn["items"]
	if !present {
		return true
	}
	items, ok := raw.([]any)
	if !ok {
		return false
	}
	seen := false
	for _, value := range items {
		item, _ := value.(map[string]any)
		switch codexItemKind(item) {
		case "reasoning", "usermessage":
		case "agentmessage":
			if seen || item["id"] != messageID || item["text"] != text || (item["phase"] != nil && item["phase"] != "final_answer") {
				return false
			}
			seen = true
		default:
			return false
		}
	}
	return len(items) == 0 || seen
}

func (p *agentProcess) runCodex(ctx context.Context, request AgentRequest, emit func(AgentEvent) error) (AgentResult, error, bool) {
	if request.NotesOnly && p.sessionID != "" {
		return AgentResult{}, fmt.Errorf("meeting notes cannot reuse a native thread; no message was sent"), false
	}
	emit = compactionEvents(emit)
	p.approve, p.codexNotesOnly, p.codexRestrictWrites = request.Approve, request.NotesOnly, request.RestrictHostWrites
	p.codexHostPlanning = request.setHostPlanning
	defer func() { p.approve, p.codexNotesOnly, p.codexRestrictWrites, p.codexHostPlanning = nil, false, nil, nil }()
	permissions := codexPermissionMode(request.PermissionMode)
	if request.SummaryOnly || request.StageReadOnly {
		permissions.policy, permissions.sandbox = "never", "read-only"
	}
	result := AgentResult{SessionID: p.sessionID, Model: p.model, ReasoningEffort: p.effort}
	if err := p.initializeCodex(ctx); err != nil {
		return result, p.libraryMCPStartupError(chatmodel.BackendCodex, err), false
	}
	if p.sessionID == "" {
		var sourceReceiver string
		receiver := request.MeetingReceiver
		params := map[string]any{
			"cwd": request.WorkingDirectory, "approvalPolicy": permissions.policy, "approvalsReviewer": permissions.reviewer,
			"sandbox": permissions.sandbox,
		}
		if request.SystemPrompt != "" && !request.SummaryOnly && !request.NotesOnly {
			params["developerInstructions"] = request.SystemPrompt
		}
		if request.SummaryOnly || request.NotesOnly {
			config, err := p.codexRPC(ctx, "config/read", map[string]any{"includeLayers": false, "cwd": request.WorkingDirectory})
			if err != nil {
				return result, err, false
			}
			settings, ok := config["config"].(map[string]any)
			if request.NotesOnly && !ok {
				return result, fmt.Errorf("could not inspect Codex tool configuration; no message was sent"), false
			}
			if request.WorkReview {
				// 不替用户切换 provider。只接受已显式配置、可在新线程再次核对的接收端。
				if settings["model_provider"] != codexOpenAIProvider || settings["openai_base_url"] != CodexWorkReviewReceiver {
					return result, errors.New("cannot verify the approved Codex work review receiver; no message was sent"), false
				}
				receiver = CodexWorkReviewReceiver
			}
			rawServers := settings["mcp_servers"]
			servers, ok := rawServers.(map[string]any)
			if request.NotesOnly && rawServers != nil && !ok {
				return result, fmt.Errorf("could not inspect Codex MCP configuration; no message was sent"), false
			}
			overrides := map[string]any{"web_search": "disabled", "features.multi_agent": false}
			for name := range servers {
				// Codex applies dotted override keys as TOML paths. Fail closed
				// rather than letting an unexpected ID address another config key.
				if request.NotesOnly && !validNotesMCPName(name) {
					return result, fmt.Errorf("could not safely disable configured Codex MCP server; no message was sent"), false
				}
				overrides["mcp_servers."+name+".enabled"] = false
			}
			if request.NotesOnly {
				params["allowProviderModelFallback"] = false
				for _, feature := range []string{"apps", "browser_use", "computer_use", "default_mode_request_user_input", "goals", "image_generation", "hooks", "memories", "multi_agent_v2", "plugins", "request_permissions_tool", "shell_tool", "skill_mcp_dependency_install", "skill_search", "unified_exec", "view_image"} {
					overrides["features."+feature] = false
				}
			}
			if request.ephemeralMeetingSession() {
				for _, feature := range []string{"apply_patch_freeform", "code_mode", "standalone_web_search"} {
					overrides["features."+feature] = false
				}
				overrides["project_doc_max_bytes"] = 0
				overrides["skills.include_instructions"] = false
				overrides["tools.experimental_request_user_input.enabled"] = false
				overrides["tools.update_plan.enabled"] = false
				params["dynamicTools"] = []any{}
			}
			params["config"] = overrides
			params["sandbox"], params["approvalPolicy"], params["ephemeral"] = "read-only", "never", request.SummaryOnly || request.ephemeralMeetingSession()
			params["baseInstructions"] = request.SystemPrompt
		}
		libraryOverrides, libraryErr := p.codexLibraryOverrides(ctx, request.WorkingDirectory)
		if libraryErr != nil {
			return result, libraryErr, false
		}
		if len(libraryOverrides) != 0 {
			overrides, _ := params["config"].(map[string]any)
			if overrides == nil {
				overrides = map[string]any{}
			}
			for key, value := range libraryOverrides {
				overrides[key] = value
			}
			params["config"] = overrides
		}
		if mcp := requestMCP(request); mcp != (MCPServer{}) {
			name, err := p.codexApplicationMCPName(ctx, request.WorkingDirectory)
			if err != nil {
				return result, err, false
			}
			prefix := "mcp_servers." + name + "."
			overrides, _ := params["config"].(map[string]any)
			if overrides == nil {
				overrides = map[string]any{}
			}
			overrides[prefix+"url"] = mcp.URL
			overrides[prefix+"env_http_headers"] = map[string]string{"Authorization": "SPOOL_AGENT_MCP_AUTHORIZATION"}
			overrides[prefix+"enabled"] = true
			overrides[prefix+"tool_timeout_sec"] = 250
			// Preserve the source's already explicit URL while opening the thread,
			// not a URL inferred after it opens or from the model name. Binding is
			// kept only if the opened thread also acknowledges built-in OpenAI.
			sourceReceiver = p.codexMeetingReceiver(ctx, request.WorkingDirectory, codexOpenAIProvider)
			if sourceReceiver != "" {
				overrides["openai_base_url"] = sourceReceiver
			}
			params["config"] = overrides
		}
		if request.Model != "" {
			params["model"] = request.Model
		}
		if receiver != "" {
			params["modelProvider"] = codexOpenAIProvider
			// Pin the confirmed endpoint into the new thread's effective config,
			// independent of account changes or the empty workspace's defaults.
			params["config"].(map[string]any)["openai_base_url"] = receiver
		}
		method := "thread/start"
		if request.NativeSessionID != "" {
			method = "thread/resume"
			params["threadId"] = request.NativeSessionID
			if request.NativeSessionPath != "" {
				params["path"] = request.NativeSessionPath
			}
			params["excludeTurns"] = true
		}
		var response map[string]any
		var err error
		resumePlanning := codexPlanningState{threadID: request.NativeSessionID}
		if method == "thread/resume" {
			p.codexResumePlanning = &resumePlanning
			response, err = p.resumeCodex(ctx, params)
			p.codexResumePlanning = nil
		} else {
			response, err = p.codexRPC(ctx, method, params)
		}
		if err != nil {
			return result, p.libraryMCPStartupError(chatmodel.BackendCodex, err), false
		}
		if err := permissions.validateApplied(response); err != nil {
			return result, err, false
		}
		if request.StageReadOnly && (stringValue(response["approvalPolicy"]) != "never" || nestedString(response, "sandbox", "type") != "readOnly") {
			return result, fmt.Errorf("Provider did not acknowledge read-only stage restrictions; no message was sent"), false
		}
		id := nestedString(response, "thread", "id")
		if !chatmodel.ValidID(id) || (request.NativeSessionID != "" && id != request.NativeSessionID) {
			return result, fmt.Errorf("Codex returned an invalid or different thread ID; no message was sent"), false
		}
		if request.WorkReview {
			thread, _ := response["thread"].(map[string]any)
			turns, ok := thread["turns"].([]any)
			if thread["ephemeral"] != true || !ok || len(turns) != 0 || stringValue(response["model"]) == "" {
				return result, errors.New("cannot verify a fresh ephemeral Codex work review thread; no message was sent"), false
			}
		}
		provider := codexThreadModelProvider(response)
		if receiver != "" && (provider != codexOpenAIProvider || p.codexMeetingReceiver(ctx, request.WorkingDirectory, provider) != receiver) {
			if request.WorkReview {
				return result, errors.New("cannot verify the approved Codex work review receiver; no message was sent"), false
			}
			return result, errCodexMeetingReceiver, false
		}
		if provider == codexOpenAIProvider {
			p.codexModelReceiver = sourceReceiver
		}
		p.sessionID = id
		p.codexPlanning = nestedString(response, "collaborationMode", "mode") == "plan" || nestedString(response, "thread", "collaborationMode", "mode") == "plan"
		if resumePlanning.mode != "" {
			p.codexPlanning = resumePlanning.mode == "plan"
		}
		p.model = stringValue(response["model"])
		p.effort = stringValue(response["reasoningEffort"])
	} else if request.NativeSessionID != "" && request.NativeSessionID != p.sessionID {
		return result, fmt.Errorf("Codex session ID changed unexpectedly; no message was sent"), false
	}
	if err := p.validateCodexLibraryMCPs(ctx); err != nil {
		return result, err, false
	}
	result.SessionID, result.Model = p.sessionID, p.model
	if err := emit(AgentEvent{Type: "session", SessionID: p.sessionID, MeetingReceiver: p.codexModelReceiver}); err != nil {
		return result, err, false
	}
	p.queued = nil
	command, err := chatmodel.ParseGoalCommand(request.Prompt)
	if err != nil {
		return result, err, true
	}
	if command != nil {
		text, err := p.codexGoal(ctx, command)
		if err != nil {
			return result, err, false
		}
		if command.Action != "set" {
			result.Text = text
			part := chatmodel.Part{Role: "assistant", Kind: "text", TextOrigin: chatmodel.TextOriginLocalCommand, Text: text}
			if err := emit(AgentEvent{Type: "delta", Text: text, Part: &part}); err != nil {
				return result, err, false
			}
			return result, nil, true
		}
		// The native goal owns continuation and persistence. This is only its
		// initial user turn, not an application-maintained execution loop.
		request.Prompt = command.Objective
	}
	var reviewTarget map[string]any
	var selectedSkill *codexSkill
	if slash := chatmodel.ParseSlashCommand(request.Prompt); command == nil && slash != nil {
		command, supported := chatmodel.FindSlashCommand(codexCommands(), slash.Name)
		if !supported {
			skills, err := p.codexSkills(ctx, request.WorkingDirectory)
			if err != nil {
				return result, err, false
			}
			for _, skill := range skills {
				if skill.command.Name == slash.Name {
					selectedSkill = &skill
					break
				}
			}
			if selectedSkill == nil {
				return result, fmt.Errorf("Codex /%s is not available in this project (no prompt fallback)", slash.Name), true
			}
		}
		settings := map[string]any{"threadId": p.sessionID}
		if command.Name == "review" {
			settings["approvalPolicy"], settings["approvalsReviewer"] = permissions.policy, permissions.reviewer
			settings["sandboxPolicy"] = permissions.sandboxPolicy(request)
		}
		if request.Model != "" && request.Model != p.model {
			settings["model"] = request.Model
		}
		if request.ReasoningEffort != "" && request.ReasoningEffort != p.effort {
			settings["effort"] = request.ReasoningEffort
		}
		if len(settings) > 1 {
			if _, err := p.codexRPC(ctx, "thread/settings/update", settings); err != nil {
				return result, err, false
			}
			if request.Model != "" {
				p.model = request.Model
			}
			if request.ReasoningEffort != "" {
				p.effort = request.ReasoningEffort
			}
		}
		p.permissionMode = request.PermissionMode
		if p.permissionMode == "" {
			p.permissionMode = chatmodel.DefaultPermissionMode(request.Backend)
		}
		if selectedSkill != nil {
			request.Prompt = slash.Arguments
			if request.Prompt == "" {
				request.Prompt = "$" + selectedSkill.name
			}
		} else if command.Name == "review" {
			reviewTarget = map[string]any{"type": "uncommittedChanges"}
			if slash.Arguments != "" {
				reviewTarget = map[string]any{"type": "baseBranch", "branch": slash.Arguments}
			}
		} else {
			if err := p.codexPlan(ctx, request); err != nil {
				return result, fmt.Errorf("Native Codex /%s failed (no prompt fallback): %w", slash.Name, err), false
			}
			result.Model, result.ReasoningEffort, result.PermissionMode = p.model, p.effort, p.permissionMode
			if slash.Arguments == "" {
				result.Text = "Plan mode enabled."
				part := chatmodel.Part{Role: "assistant", Kind: "text", TextOrigin: chatmodel.TextOriginLocalCommand, Text: result.Text}
				if err := emit(AgentEvent{Type: "delta", Text: result.Text, Part: &part}); err != nil {
					return result, err, false
				}
				return result, nil, true
			}
			request.Prompt = slash.Arguments
		}
	}
	request.setHostPlanning(p.codexPlanning)
	if reviewTarget != nil {
		request.restrictHostWrites()
	}
	input := codexUserInput(request)
	if selectedSkill != nil {
		input = append(input, map[string]any{"type": "skill", "name": selectedSkill.name, "path": selectedSkill.path})
	}
	params := map[string]any{
		"threadId": p.sessionID, "cwd": request.WorkingDirectory,
		"approvalPolicy": permissions.policy, "approvalsReviewer": permissions.reviewer,
		"sandboxPolicy": permissions.sandboxPolicy(request),
		"input":         input,
	}
	if request.SummaryOnly || request.StageReadOnly {
		params["approvalPolicy"] = "never"
		params["sandboxPolicy"] = map[string]any{"type": "readOnly"}
	}
	if request.WorkReview {
		params["outputSchema"] = map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
			"status": map[string]any{"type": "string", "enum": []string{"passed", "failed", "unverified"}},
			"basis":  map[string]any{"type": "string"},
			"paths":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		}, "required": []string{"status", "basis", "paths"}}
	} else if request.DialogueReview {
		params["outputSchema"] = codexMeetingDialogueReviewSchema()
	} else if request.NotesOnly {
		params["outputSchema"] = codexMeetingNotesSchema()
	}
	if request.Model != "" {
		params["model"] = request.Model
	}
	if request.ReasoningEffort != "" {
		params["effort"] = request.ReasoningEffort
	}
	method := "turn/start"
	if reviewTarget != nil {
		method = "review/start"
		params = map[string]any{"threadId": p.sessionID, "target": reviewTarget, "delivery": "inline"}
	}
	if request.ephemeralMeetingSession() {
		mcp, err := p.codexRPC(ctx, "mcpServerStatus/list", map[string]any{"threadId": p.sessionID})
		servers, ok := mcp["data"].([]any)
		if err != nil || !ok || len(servers) != 0 || mcp["nextCursor"] != nil {
			return result, errors.New("could not verify that Codex MCP is disabled; no message was sent"), false
		}
	}
	if err := request.checkBeforeTranscript(ctx); err != nil {
		return result, err, false
	}
	response, err := p.codexRPC(ctx, method, params)
	if err != nil {
		return result, err, false
	}
	turnID := nestedString(response, "turn", "id")
	if !chatmodel.ValidID(turnID) {
		return result, fmt.Errorf("Codex returned an invalid turn ID"), false
	}
	result.TurnID = turnID
	p.beginSteering(request.TurnID, turnID)
	defer p.endSteering()
	if err := emit(AgentEvent{Type: "turn", TurnID: turnID}); err != nil {
		return result, err, false
	}
	if request.Model != "" {
		p.model = request.Model
	}
	if request.Model != "" || request.ReasoningEffort != "" {
		p.effort = request.ReasoningEffort
	}
	result.Model, result.ReasoningEffort = p.model, p.effort
	if p.model != "" {
		if err := emit(AgentEvent{Type: "model", Model: p.model, ReasoningEffort: p.effort}); err != nil {
			return result, err, false
		}
	}
	items := make(map[string]string)
	// 审核不能仅凭流式片段给出通过结论。只认可与流一致的单条原生终稿。
	var reviewMessage string
	messagePhases := make(map[string]string)
	emitMessage := func(id, delta string) error {
		part := chatmodel.Part{ID: id, Phase: messagePhases[id], Role: "assistant", Kind: "text", TextOrigin: chatmodel.TextOriginModel, Model: result.Model, Text: delta}
		return emit(AgentEvent{Type: "delta", Text: delta, Part: &part})
	}
	startedItems := make(map[string]bool)
	steerItems := make(map[string]bool)
	streamedThinking := make(map[string]string)
	streamedToolOutput := make(map[string]string)
	tasks := codexTasks{root: p.sessionID}
	completed := false
	for {
		// Only children are read on a timer; a turn without any waits for events.
		polling := tasks.running() || len(tasks.reads) > 0
		if completed && !polling {
			return result, nil, true
		}
		// Answers to earlier reads may still be queued behind an approval. Read
		// them before judging any of those reads lost.
		if polling && len(p.queued) == 0 {
			if err := tasks.poll(p, time.Now(), emit); err != nil {
				return result, err, false
			}
		}
		for _, id := range p.rejectedSteers() {
			if err := emit(AgentEvent{Type: "unsteered", SteerID: id}); err != nil {
				return result, err, false
			}
		}
		var value map[string]any
		if len(p.queued) > 0 {
			value, p.queued = p.queued[0], p.queued[1:]
		} else if !polling {
			if value, err = p.read(ctx); err != nil {
				return result, err, false
			}
			p.observeCodexPlanning(value)
		} else {
			readCtx, cancel := context.WithTimeout(ctx, time.Second)
			value, err = p.read(readCtx)
			cancel()
			if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil && p.ctx.Err() == nil {
				continue
			}
			if err != nil {
				return result, err, false
			}
			p.observeCodexPlanning(value)
		}
		if request.NotesOnly && !codexNotesEventAllowed(value) {
			return result, errCodexNotesTool, false
		}
		if handled, taskErr := tasks.response(p, value, emit); handled || taskErr != nil {
			if taskErr != nil {
				return result, taskErr, false
			}
			continue
		}
		if p.steerResponse(value) {
			continue
		}
		method := stringValue(value["method"])
		params, _ := value["params"].(map[string]any)
		if value["id"] != nil && method != "" {
			if request.StageReadOnly {
				if err := p.denyCodexRequest(value); err != nil {
					return result, err, false
				}
				continue
			}
			thread, turn, err := tasks.requester(method, params, emit)
			if err != nil {
				return result, err, false
			}
			if thread == "" {
				thread, turn = p.sessionID, turnID
			}
			if err := p.handleCodexApproval(ctx, value, thread, turn); err != nil {
				return result, err, false
			}
			continue
		}
		if handled, taskErr := tasks.event(method, params, emit); handled || taskErr != nil {
			if taskErr != nil {
				return result, taskErr, false
			}
			continue
		}
		if stringValue(params["threadId"]) != p.sessionID {
			continue
		}
		if method == "thread/settings/updated" {
			settings, _ := params["threadSettings"].(map[string]any)
			if model := stringValue(settings["model"]); model != "" {
				p.model = model
			}
			p.effort = stringValue(settings["effort"])
			result.Model, result.ReasoningEffort = p.model, p.effort
			if err := emit(AgentEvent{Type: "model", Model: p.model, ReasoningEffort: p.effort}); err != nil {
				return result, err, false
			}
			continue
		}
		// Legacy thread/compacted has no turnId. Thread identity was checked
		// above; modern contextCompaction items additionally match this turn.
		if method == "thread/compacted" {
			if request.WorkReview {
				return result, errors.New("Codex work review context was compacted"), false
			}
			if err := emit(AgentEvent{Type: "compaction"}); err != nil {
				return result, err, false
			}
			continue
		}
		eventTurn := stringValue(params["turnId"])
		if method == "turn/completed" || method == "turn/started" {
			eventTurn = nestedString(params, "turn", "id")
		}
		if eventTurn != turnID {
			continue
		}
		switch method {
		case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
			delta := stringValue(params["delta"])
			if delta == "" {
				continue
			}
			itemID := stringValue(params["itemId"])
			if itemID != "" {
				streamedThinking[itemID] += delta
			}
			part := chatmodel.Part{ID: itemID, Role: "assistant", Kind: "thinking", Model: result.Model, Text: delta}
			if err := emit(AgentEvent{Type: "part", Part: &part}); err != nil {
				return result, err, false
			}
		case "item/commandExecution/outputDelta":
			delta := stringValue(params["delta"])
			itemID := stringValue(params["itemId"])
			if delta == "" || itemID == "" {
				continue
			}
			streamedToolOutput[itemID] += delta
			part := chatmodel.Part{ID: itemID, Role: "tool", Kind: "tool_result", Text: delta}
			if err := emit(AgentEvent{Type: "part", Part: &part}); err != nil {
				return result, err, false
			}
		case "item/fileChange/outputDelta":
			// Older Codex versions streamed apply_patch output through this
			// notification. Keep it in the same normalized result part as the
			// newer patchUpdated notification below.
			delta := stringValue(params["delta"])
			itemID := stringValue(params["itemId"])
			if delta == "" || itemID == "" {
				continue
			}
			streamedToolOutput[itemID] += delta
			part := chatmodel.Part{ID: itemID, Role: "tool", Kind: "tool_result", Text: delta}
			if err := emit(AgentEvent{Type: "part", Part: &part}); err != nil {
				return result, err, false
			}
		case "item/fileChange/patchUpdated":
			// A patch is a complete replacement; successive updates may change
			// earlier hunks, not just append to them.
			itemID := stringValue(params["itemId"])
			changes := params["changes"]
			if itemID == "" || changes == nil {
				continue
			}
			full := codexFileChangeDiff(map[string]any{"changes": changes})
			if full == "" {
				continue
			}
			if full == streamedToolOutput[itemID] {
				continue
			}
			streamedToolOutput[itemID] = full
			part := chatmodel.Part{ID: itemID, Role: "tool", Kind: "tool_result", Text: full, Replace: true}
			if err := emit(AgentEvent{Type: "part", Part: &part}); err != nil {
				return result, err, false
			}
		case "item/agentMessage/delta":
			id, delta := stringValue(params["itemId"]), stringValue(params["delta"])
			if request.WorkReview && (id == "" || reviewMessage != "" || len(result.Text)+len(delta) > 4096) {
				return result, errors.New("invalid Codex work review stream"), false
			}
			items[id] += delta
			result.Text += delta
			if delta != "" {
				if err := emitMessage(id, delta); err != nil {
					return result, err, false
				}
			}
		case "item/started", "item/completed":
			item, _ := params["item"].(map[string]any)
			if err := tasks.item(item, p.sessionID, emit); err != nil {
				return result, err, false
			}
			if codexCompactionItem(item) {
				if request.WorkReview {
					return result, errors.New("Codex work review context was compacted"), false
				}
				if err := emit(AgentEvent{Type: "compaction", Compacting: method == "item/started"}); err != nil {
					return result, err, false
				}
				continue
			}
			if item["type"] == "userMessage" {
				// A steering message joins the turn as a user message of its own,
				// announced when it starts and again when it completes.
				itemID := stringValue(item["id"])
				if itemID != "" && steerItems[itemID] {
					continue
				}
				taken, nativeID := p.codexSteerTaken(item)
				if len(taken) > 0 && itemID != "" {
					steerItems[itemID] = true
				}
				for _, id := range taken {
					result.Steered++
					if err := emit(AgentEvent{Type: "steered", SteerID: id, Part: &chatmodel.Part{InputID: nativeID}}); err != nil {
						return result, err, false
					}
				}
				continue
			}
			if isCodexAgentMessage(item["type"]) {
				id := stringValue(item["id"])
				if phase := stringValue(item["phase"]); phase != "" {
					messagePhases[id] = phase
					part := chatmodel.Part{ID: id, Phase: phase, Role: "assistant", Kind: "text"}
					if err := emit(AgentEvent{Type: "message", Part: &part}); err != nil {
						return result, err, false
					}
				}
				if method != "item/completed" {
					continue
				}
				full := stringValue(item["text"])
				previous := items[id]
				if request.WorkReview {
					if id == "" || reviewMessage != "" || full == "" || len(full) > 4096 || !strings.HasPrefix(full, previous) || result.Text != previous || (messagePhases[id] != "" && messagePhases[id] != "final_answer") {
						return result, errors.New("ambiguous Codex work review output"), false
					}
					reviewMessage = id
				}
				if strings.HasPrefix(full, previous) && len(full) > len(previous) {
					delta := full[len(previous):]
					result.Text += delta
					items[id] = full
					if err := emitMessage(id, delta); err != nil {
						return result, err, false
					}
				}
			} else if !isCodexAgentMessage(item["type"]) && item["type"] != "userMessage" {
				id := stringValue(item["id"])
				started := method == "item/started"
				if started && id != "" {
					startedItems[id] = true
				}
				for _, part := range codexTranscriptParts(item, result.Model) {
					if part.Kind == "tool_result" {
						if started {
							continue
						}
						full := part.Text
						if id != "" {
							if previous := streamedToolOutput[id]; previous != "" {
								switch {
								case strings.HasPrefix(full, previous):
									part.Text = full[len(previous):]
								case full != "":
									part.Replace = true
								}
								// A completion without a body of its own keeps what was
								// streamed and only adds the outcome.
							}
							if full != "" {
								streamedToolOutput[id] = full
							}
						}
						if part.Text == "" && part.Native == nil && !part.Replace && len(part.Images) == 0 {
							continue
						}
						activity := "Tool result"
						result.Activities = append(result.Activities, activity)
						if err := emit(AgentEvent{Type: "activity", Text: activity, Part: &part}); err != nil {
							return result, err, false
						}
						continue
					}
					if part.Kind == "thinking" {
						if id != "" {
							full := part.Text
							previous := streamedThinking[id]
							if previous != "" {
								if strings.HasPrefix(full, previous) {
									part.Text = full[len(previous):]
								} else {
									// The completed text is the record. It need not continue
									// the deltas: summary sections are joined differently.
									part.Replace = true
								}
							}
							streamedThinking[id] = full
						}
						if part.Text == "" {
							continue
						}
						if err := emit(AgentEvent{Type: "part", Part: &part}); err != nil {
							return result, err, false
						}
						continue
					}
					if part.Kind != "tool_use" {
						continue
					}
					if !started && id != "" && startedItems[id] {
						// The call is already shown; completion adds its outcome.
						if err := emit(AgentEvent{Type: "tool", Part: &part}); err != nil {
							return result, err, false
						}
						continue
					}
					activity := codexActivity(item)
					if activity == "" {
						activity = "Using " + part.Name
					}
					result.Activities = append(result.Activities, activity)
					if err := emit(AgentEvent{Type: "activity", Text: activity, Part: &part}); err != nil {
						return result, err, false
					}
				}
			}
		case "turn/completed":
			if err := emit(AgentEvent{Type: "compaction"}); err != nil {
				return result, err, false
			}
			switch nestedString(params, "turn", "status") {
			case "completed":
				if request.WorkReview && (len(items) != 1 || items[reviewMessage] != result.Text || !codexWorkReviewTerminalMatches(params, reviewMessage, result.Text)) {
					return result, errors.New("missing or conflicting Codex work review message"), false
				}
				if strings.TrimSpace(result.Text) == "" {
					return result, fmt.Errorf("Codex finished without an assistant message"), true
				}
				completed = true
				for _, task := range tasks.order {
					if task.running() {
						task.progress.Background = true
						if err := emitTask(task, emit); err != nil {
							return result, err, false
						}
					}
				}
			case "interrupted":
				return result, fmt.Errorf("Codex turn interrupted: %w", context.Canceled), true
			default:
				message := nestedString(params, "turn", "error", "message")
				if message == "" {
					message = "turn failed without an error message"
				}
				return result, fmt.Errorf("Codex turn failed: %s", chatmodel.Clip(message, maxStderrBytes)), true
			}
		}
	}
}

func isCodexAgentMessage(value any) bool {
	kind := strings.ToLower(strings.ReplaceAll(stringValue(value), "_", ""))
	return kind == "agentmessage"
}
