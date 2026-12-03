package agent

import (
	"encoding/json"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

const (
	claudeTaskStepEvent  = "spool.claude.task_step"
	claudeTaskHookPrefix = "spool-task-"
	claudePendingSteps   = 128
)

var claudeTaskHookStatuses = map[string]string{
	"PreToolUse":         chatmodel.ToolRunning,
	"PostToolUse":        chatmodel.ToolCompleted,
	"PostToolUseFailure": chatmodel.ToolFailed,
}

func claudeTaskHooks() map[string]any {
	hooks := make(map[string]any, len(claudeTaskHookStatuses))
	for name := range claudeTaskHookStatuses {
		hooks[name] = []any{map[string]any{"hookCallbackIds": []string{claudeTaskHookPrefix + name}}}
	}
	return hooks
}

type claudeStepSource uint8

const (
	claudeForwarded claudeStepSource = iota
	claudeHookStart
	claudeHookEnd
	claudeApprovalDenied
)

type claudeStepEvent struct {
	step                   chatmodel.TaskStep
	agentID, parent, runID string
	source                 claudeStepSource
}

// 前台子代理可能到结束后才转发工具消息，但钩子会实时到达。
// 空响应只确认接收，不改变权限或工具行为。
func (p *agentProcess) receiveClaudeTaskHook(value map[string]any) (map[string]any, error) {
	if value["type"] != "control_request" {
		return value, nil
	}
	request, _ := value["request"].(map[string]any)
	input, _ := request["input"].(map[string]any)
	hook := stringValue(input["hook_event_name"])
	status := claudeTaskHookStatuses[hook]
	if request["subtype"] != "hook_callback" || status == "" || request["callback_id"] != claudeTaskHookPrefix+hook {
		return value, nil
	}
	if err := p.write(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": value["request_id"], "response": map[string]any{},
	}}); err != nil {
		return nil, err
	}
	agentID, id, name := stringValue(input["agent_id"]), stringValue(request["tool_use_id"]), stringValue(input["tool_name"])
	if id == "" {
		id = stringValue(input["tool_use_id"])
	}
	if agentID == "" || id == "" || name == "" {
		return nil, nil
	}
	toolInput, _ := input["tool_input"].(map[string]any)
	source := claudeHookEnd
	if hook == "PreToolUse" {
		source = claudeHookStart
	}
	return map[string]any{"type": claudeTaskStepEvent, "event": claudeStepEvent{
		agentID: agentID, runID: stringValue(input["run_id"]), source: source,
		step: chatmodel.TaskStep{ID: id, Name: name, Input: claudeTaskStepInput(name, toolInput), Status: status},
	}}, nil
}

// 只保留已知工具的标签字段。正文、补丁、提示词、工具输出和任意 MCP 参数均不进入步骤。
func claudeTaskStepInput(name string, input map[string]any) string {
	if input == nil {
		return ""
	}
	var keys []string
	switch strings.ToLower(name) {
	case "bash", "shell":
		keys = []string{"command", "cmd"}
	case "read", "write", "edit", "multiedit":
		keys = []string{"file_path", "path"}
	case "notebookedit":
		keys = []string{"notebook_path"}
	case "grep":
		keys = []string{"path", "pattern", "glob"}
	case "glob":
		keys = []string{"path", "pattern"}
	case "websearch":
		keys = []string{"query"}
	}
	kept := make(map[string]string, len(keys))
	for _, key := range keys {
		if value := stringValue(input[key]); value != "" {
			kept[key] = chatmodel.Clip(value, taskStepBytes)
		}
	}
	if len(kept) == 0 {
		return "{}" // 明确收到工具参数，但没有可展示字段。
	}
	encoded, _ := json.Marshal(kept)
	return string(encoded)
}

func (tasks *claudeTasks) stepEvent(event claudeStepEvent, emit func(AgentEvent) error) error {
	task := tasks.tasks[event.agentID]
	if task == nil {
		task = tasks.tools[event.parent]
	}
	if task == nil && event.source == claudeApprovalDenied {
		// 较早的 CLI 可能不在审批请求里带子代理身份。
		for _, candidate := range tasks.order {
			if candidate.seenTools[event.step.ID] {
				task = candidate
				break
			}
		}
		if task == nil {
			for _, pending := range tasks.pendingSteps {
				if pending.step.ID == event.step.ID {
					event.agentID, event.parent, event.runID = pending.agentID, pending.parent, pending.runID
					break
				}
			}
		}
	}
	if task == nil {
		if event.agentID != "" || event.parent != "" {
			if len(tasks.pendingSteps) == claudePendingSteps {
				copy(tasks.pendingSteps, tasks.pendingSteps[1:])
				tasks.pendingSteps = tasks.pendingSteps[:claudePendingSteps-1]
			}
			tasks.pendingSteps = append(tasks.pendingSteps, event)
		}
		return nil
	}
	if !tasks.applyStep(task, event) {
		return nil
	}
	return emitTask(task, emit)
}

func (tasks *claudeTasks) applyStep(task *liveTask, event claudeStepEvent) bool {
	if !tasks.matchesRun(task, event.runID) || task.retiredTools[event.step.ID] {
		return false
	}
	if task.running() {
		tasks.heard = time.Now()
	}
	task.claudeToolStep(event.step, event.source)
	return true
}

func (tasks *claudeTasks) replaySteps(task *liveTask, agentID, parent string) {
	kept := tasks.pendingSteps[:0]
	for _, event := range tasks.pendingSteps {
		if agentID != "" && event.agentID == agentID || parent != "" && event.parent == parent {
			tasks.applyStep(task, event)
		} else {
			kept = append(kept, event)
		}
	}
	clear(tasks.pendingSteps[len(kept):])
	tasks.pendingSteps = kept
}

func (tasks *claudeTasks) toolDenied(value map[string]any, emit func(AgentEvent) error) error {
	body, _ := value["request"].(map[string]any)
	id := stringValue(body["tool_use_id"])
	if id == "" {
		return nil
	}
	parent := stringValue(value["parent_tool_use_id"])
	if parent == "" {
		parent = stringValue(body["parent_tool_use_id"])
	}
	name := stringValue(body["tool_name"])
	input, _ := body["input"].(map[string]any)
	return tasks.stepEvent(claudeStepEvent{
		agentID: stringValue(itemField(body, "agent_id", "agentId")), parent: parent,
		runID: stringValue(body["run_id"]), source: claudeApprovalDenied,
		step: chatmodel.TaskStep{ID: id, Name: name, Input: claudeTaskStepInput(name, input), Status: chatmodel.ToolDeclined},
	}, emit)
}

func (task *liveTask) claudeToolStep(step chatmodel.TaskStep, source claudeStepSource) {
	if step.ID != "" && task.stepIDs[step.ID] {
		// 后置钩子提供实际执行的输入；转发的开始消息不能覆盖已知结果。
		for i := range task.steps {
			current := &task.steps[i]
			if current.ID != step.ID {
				continue
			}
			if source == claudeHookStart && task.running() && current.Status == chatmodel.ToolRunning {
				// 已转发 tool_use 不代表原生累计快照已经计入这次调用。
				task.claudeStart(step.ID)
			}
			if source == claudeHookEnd || (current.Status == chatmodel.ToolRunning && step.Status != "") {
				current.Status = step.Status
			}
			if step.Input != "" && (source == claudeHookEnd || current.Input == "") {
				current.Input = step.Input
			}
			return
		}
		return // 已滚出窗口的步骤不重新插入。
	}
	if step.Name == "" {
		if step.ID != "" && step.Status != "" && len(task.claudeResults) < claudePendingSteps {
			if task.claudeResults == nil {
				task.claudeResults = map[string]string{}
			}
			task.claudeResults[step.ID] = step.Status
		}
		return
	}
	if result := task.claudeResults[step.ID]; result != "" {
		if source != claudeHookEnd {
			step.Status = result
		}
		delete(task.claudeResults, step.ID)
	}
	if step.ID != "" {
		if task.seenTools == nil {
			task.seenTools = map[string]bool{}
		}
		task.seenTools[step.ID] = true
		if source == claudeHookStart && task.running() && step.Status == chatmodel.ToolRunning {
			task.claudeStart(step.ID)
		} else {
			task.claudeToolCount()
		}
		// 转发记录可能是在补报一个已由原生快照计数的调用，不另加一次。
		if last := len(task.steps) - 1; source != claudeHookStart && last >= 0 {
			if earlier := task.steps[last]; earlier.ID == "" && earlier.Kind != chatmodel.TaskStepMessage && earlier.Name == step.Name {
				task.steps = task.steps[:last]
			}
		}
	}
	if task.running() {
		task.progress.LastTool = chatmodel.Clip(step.Name, 200)
	}
	task.step(step)
}

func (task *liveTask) claudeStart(id string) {
	if task.claudeStarts[id] {
		return
	}
	if task.claudeStarts == nil {
		task.claudeStarts = map[string]bool{}
	}
	task.claudeStarts[id] = true
	task.claudeNewUses++
	task.claudeToolCount()
}

func (task *liveTask) claudeToolCount() {
	task.progress.ToolUses = max(len(task.seenTools), task.claudeNativeUses+task.claudeNewUses)
}

func (task *liveTask) claudeSyncToolCount(n int) {
	// 原生累计数增长时，吸收已实时看到的调用；重复快照不能吃掉新调用。
	if n > task.claudeNativeUses {
		task.claudeNewUses = max(0, task.claudeNewUses-(n-task.claudeNativeUses))
		task.claudeNativeUses = n
	}
	task.claudeToolCount()
}
