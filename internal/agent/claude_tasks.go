package agent

import (
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

const (
	// Without a live background snapshot, a child of a finished turn that
	// reports nothing for this long has an unknown outcome.
	claudeTaskSilence = 15 * time.Minute
	// How long the turn answering a task notification has to show itself.
	claudeFollowupGrace = 15 * time.Second
)

// Tool calls and task lifecycle notifications alias the same live task. No
// command names are involved, and nested transcripts never become chat text.
type claudeTasks struct {
	tasks        map[string]*liveTask
	tools        map[string]*liveTask
	order        []*liveTask
	background   claudeBackground
	runs         map[*liveTask]string // 每张卡片当前的 run_id
	patched      map[*liveTask]bool   // 补丁已结算，但仍可接收该轮的通知报告
	pendingSteps []claudeStepEvent    // 身份尚未绑定的有限步骤
	// When any task last reported; see abandon.
	heard time.Time
}

func (tasks *claudeTasks) create(id, title string) *liveTask {
	if tasks.tasks == nil {
		tasks.tasks, tasks.tools = map[string]*liveTask{}, map[string]*liveTask{}
	}
	task := newLiveTask("claude-task:"+id, title)
	task.progress.ID = id
	tasks.tasks[id] = task
	tasks.order = append(tasks.order, task)
	return task
}

func (tasks *claudeTasks) running() bool {
	if len(tasks.background.live) > 0 {
		return true
	}
	for _, task := range tasks.order {
		if task.running() && (!tasks.background.snapshot || !task.progress.Background) {
			return true
		}
	}
	return false
}

// Without an authoritative live snapshot, a lifecycle that stopped reporting
// cannot hold its request open forever. Nothing said the work went wrong:
// its outcome is unknown, not failed.
func (tasks *claudeTasks) abandon(emit func(AgentEvent) error) error {
	if !tasks.background.snapshot {
		clear(tasks.background.live)
	}
	for _, task := range tasks.order {
		if task.running() {
			task.status, task.progress.Summary = "unknown", "Subagent stopped reporting its progress."
			if err := emitTask(task, emit); err != nil {
				return err
			}
		}
	}
	return nil
}

// bindRun 保留卡片标识和更新版本，但新运行不继承旧运行的终态或步骤。
func (tasks *claudeTasks) bindRun(task *liveTask, id, runID string) {
	if runID == "" {
		return
	}
	if previous := tasks.runs[task]; previous != "" && runID > previous {
		fresh := newLiveTask(task.part.ID, task.part.Name)
		fresh.description, fresh.last, fresh.revision = task.description, task.last, task.revision
		fresh.progress.ID, fresh.progress.ParentID = id, task.progress.ParentID
		fresh.progress.AgentType, fresh.progress.Background = task.progress.AgentType, task.progress.Background
		fresh.retiredTools = task.retiredTools
		if fresh.retiredTools == nil {
			fresh.retiredTools = map[string]bool{}
		}
		for toolID := range task.seenTools {
			fresh.retiredTools[toolID] = true
		}
		for toolID := range task.claudeResults {
			fresh.retiredTools[toolID] = true
		}
		*task = *fresh
		delete(tasks.patched, task)
	}
	if tasks.runs == nil {
		tasks.runs = map[*liveTask]string{}
	}
	tasks.runs[task] = runID
}

func (tasks *claudeTasks) matchesRun(task *liveTask, runID string) bool {
	return runID == "" || tasks.runs[task] == "" || runID == tasks.runs[task]
}

func claudeTaskStatus(task *liveTask, status string) bool {
	switch status {
	case "completed":
		task.status = chatmodel.ToolCompleted
	case "failed":
		task.status = chatmodel.ToolFailed
	case "killed", "stopped":
		task.status, task.progress.Summary = "stopped", "Task stopped."
	default:
		return false
	}
	return true
}

func (tasks *claudeTasks) system(value map[string]any, emit func(AgentEvent) error) (bool, error) {
	subtype, id, runID := stringValue(value["subtype"]), stringValue(value["task_id"]), stringValue(value["run_id"])
	tasks.background.system(value)
	if tasks.background.heard.After(tasks.heard) {
		tasks.heard = tasks.background.heard
	}
	if subtype == "background_tasks_changed" {
		tasks.heard = time.Now()
		for id, runID := range tasks.background.live {
			if task := tasks.tasks[id]; task != nil && (runID == "" || runID >= tasks.runs[task]) {
				tasks.bindRun(task, id, runID)
				task.progress.Background = true
				if err := emitTask(task, emit); err != nil {
					return true, err
				}
			}
		}
		return true, nil
	}
	if id == "" || (subtype != "task_started" && subtype != "task_progress" && subtype != "task_notification" && subtype != "task_updated") {
		return false, nil
	}
	parent := stringValue(value["tool_use_id"])
	task := tasks.tasks[id]
	if task == nil {
		task = tasks.tools[parent]
	}
	if runID != "" && runID < tasks.runs[task] {
		return true, nil
	}
	if task == nil {
		// 非子代理后台任务只参与进程生命周期，不生成卡片。
		kind := stringValue(value["task_type"])
		if subtype != "task_started" || kind != "" && kind != "local_agent" && kind != "agent" || !claudeBlocksLocally(value) {
			return true, nil
		}
		task = tasks.create(id, stringValue(value["description"]))
	}
	tasks.bindRun(task, id, runID)
	tasks.heard = time.Now()
	tasks.tasks[id] = task
	if parent != "" {
		tasks.tools[parent] = task
	}
	task.progress.ID = id
	tasks.replaySteps(task, id, parent)
	if subtype == "task_updated" {
		patch, _ := value["patch"].(map[string]any)
		if background, ok := patch["is_backgrounded"].(bool); ok {
			_, listed := tasks.background.live[id]
			task.progress.Background = listed || background
		}
		if task.running() && claudeTaskStatus(task, stringValue(patch["status"])) {
			if tasks.patched == nil {
				tasks.patched = map[*liveTask]bool{}
			}
			tasks.patched[task] = true
		}
		return true, emitTask(task, emit)
	}
	if !task.running() && !(subtype == "task_notification" && tasks.patched[task]) {
		return true, emitTask(task, emit)
	}
	if title := strings.TrimSpace(stringValue(value["description"])); title != "" {
		task.part.Name = chatmodel.Clip(title, 240)
	}
	if parent := stringValue(value["parent_task_id"]); parent != "" {
		task.progress.ParentID = parent
	}
	if background, ok := value["is_backgrounded"].(bool); ok {
		task.progress.Background = background
	}
	if _, listed := tasks.background.live[id]; listed {
		task.progress.Background = true
	}
	if subtype == "task_notification" {
		if !claudeTaskStatus(task, stringValue(value["status"])) {
			return true, nil
		}
		delete(tasks.patched, task)
	}
	// Claude Code may report a child only through these events, without
	// forwarding what it did. Its steps are then what the events tell: each
	// progress summary, and the tool of each newly counted call.
	told := len(task.stepIDs) == 0 && subtype == "task_progress"
	if summary := strings.TrimSpace(stringValue(value["summary"])); summary != "" && summary != task.part.Name && value["status"] != "stopped" {
		task.progress.Summary = chatmodel.Clip(summary, 4000)
		if told {
			task.step(chatmodel.TaskStep{Kind: chatmodel.TaskStepMessage, Text: summary})
		}
	}
	tool, calls := stringValue(value["last_tool_name"]), task.progress.ToolUses
	if tool != "" {
		task.progress.LastTool = chatmodel.Clip(tool, 200)
	}
	if usage, ok := value["usage"].(map[string]any); ok {
		if n, ok := numberValue(usage["tool_uses"]); ok && n >= 0 {
			task.claudeSyncToolCount(n)
		}
		if n, ok := numberValue(usage["total_tokens"]); ok && n >= 0 {
			task.progress.Tokens = n
		}
		if n, ok := numberValue(usage["duration_ms"]); ok && n >= 0 {
			task.duration = int64(n)
		}
	}
	if told && tool != "" && task.progress.ToolUses > calls {
		task.step(chatmodel.TaskStep{Name: tool})
	}
	return true, emitTask(task, emit)
}

func (tasks *claudeTasks) call(item map[string]any, parent string, emit func(AgentEvent) error) (bool, error) {
	id, name := stringValue(item["id"]), strings.ToLower(stringValue(item["name"]))
	if id == "" || (name != "agent" && name != "task") {
		return false, nil
	}
	task := tasks.tools[id]
	if task != nil {
		return true, nil
	}
	tasks.heard = time.Now()
	input, _ := item["input"].(map[string]any)
	task = tasks.create(id, stringValue(input["description"]))
	tasks.tools[id] = task
	task.description = chatmodel.Clip(strings.TrimSpace(stringValue(input["prompt"])), 2000)
	task.progress.AgentType = chatmodel.Clip(stringValue(input["subagent_type"]), 200)
	task.progress.Background = input["run_in_background"] == true
	if p := tasks.tools[parent]; p != nil {
		task.progress.ParentID = p.progress.ID
	} else {
		task.progress.ParentID = parent
	}
	return true, emitTask(task, emit)
}

func (tasks *claudeTasks) result(item, record map[string]any, emit func(AgentEvent) error) (bool, error) {
	task := tasks.tools[stringValue(item["tool_use_id"])]
	if task == nil {
		return false, nil
	}
	tasks.heard = time.Now()
	body, _ := record["toolUseResult"].(map[string]any)
	if !tasks.matchesRun(task, stringValue(body["run_id"])) || !tasks.matchesRun(task, stringValue(record["run_id"])) {
		return true, nil
	}
	if id := stringValue(itemField(body, "agentId", "task_id")); id != "" {
		tasks.tasks[id] = task
		task.progress.ID = id
		tasks.replaySteps(task, id, stringValue(item["tool_use_id"]))
	}
	if !task.running() {
		return true, emitTask(task, emit)
	}
	if body["isAsync"] == true || body["status"] == "async_launched" {
		task.progress.Background = true
	}
	if item["is_error"] == true {
		task.status = chatmodel.ToolFailed
	} else if !task.progress.Background {
		task.status = chatmodel.ToolCompleted
	}
	if !task.running() {
		task.progress.Summary = chatmodel.Clip(strings.TrimSpace(claudeToolResultPart(item).Text), 4000)
	}
	if n, ok := numberValue(body["totalDurationMs"]); ok {
		task.duration = int64(n)
	}
	return true, emitTask(task, emit)
}

func (tasks *claudeTasks) nested(value map[string]any, parent string, emit func(AgentEvent) error) error {
	// Foreground slash-command forks have no spawning tool call. Their
	// lifecycle uses task_id, while forwarded messages carry that ID as
	// agent_id beside a synthetic parent_tool_use_id.
	agentID, runID := stringValue(value["agent_id"]), stringValue(value["run_id"])
	task := tasks.tasks[agentID]
	if task == nil {
		task = tasks.tools[parent]
	}
	if task != nil {
		if !tasks.matchesRun(task, runID) {
			return nil
		}
		tasks.tools[parent] = task
		tasks.replaySteps(task, agentID, parent)
		if task.running() {
			tasks.heard = time.Now()
		}
	}
	message, _ := value["message"].(map[string]any)
	blocks, _ := message["content"].([]any)
	for _, block := range blocks {
		item, _ := block.(map[string]any)
		switch {
		case value["type"] == "assistant" && item["type"] == "tool_use":
			id, name := stringValue(item["id"]), stringValue(item["name"])
			if task != nil && task.retiredTools[id] {
				continue
			}
			if handled, err := tasks.call(item, parent, emit); handled || err != nil {
				if err != nil {
					return err
				}
				continue
			}
			if task != nil {
				input, _ := item["input"].(map[string]any)
				step := chatmodel.TaskStep{ID: id, Name: name, Input: claudeTaskStepInput(name, input)}
				if id != "" {
					step.Status = chatmodel.ToolRunning
				}
				task.claudeToolStep(step, claudeForwarded)
			}
		case value["type"] == "user" && item["type"] == "tool_result":
			if _, err := tasks.result(item, value, emit); err != nil {
				return err
			}
			if id := stringValue(item["tool_use_id"]); task != nil && id != "" && !task.retiredTools[id] {
				status := chatmodel.ToolCompleted
				if item["is_error"] == true {
					status = chatmodel.ToolFailed
				}
				task.claudeToolStep(chatmodel.TaskStep{ID: id, Status: status}, claudeForwarded)
			}
		case task != nil && value["type"] == "assistant" && item["type"] == "text":
			if text := strings.TrimSpace(stringValue(item["text"])); text != "" {
				// 补报步骤不改变该轮已经确定的终态和最终摘要。
				if task.running() {
					task.progress.Summary = chatmodel.Clip(text, 4000)
				}
				task.step(chatmodel.TaskStep{Kind: chatmodel.TaskStepMessage, Text: text})
			}
		}
	}
	if task != nil {
		return emitTask(task, emit)
	}
	return nil
}
