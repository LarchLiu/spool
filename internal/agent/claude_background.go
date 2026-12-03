package agent

import "time"

// 快照是本地后台工作是否仍存活的权威来源；旧版 CLI 只提供生命周期事件。
type claudeBackground struct {
	live     map[string]string // task_id → run_id
	legacy   map[string]claudeBackgroundEdge
	snapshot bool
	heard    time.Time
}

type claudeBackgroundEdge struct {
	runID      string
	background bool
	terminal   bool
}

func (background *claudeBackground) authoritativeLive() bool {
	return background.snapshot && len(background.live) > 0
}

func claudeBlocksLocally(value map[string]any) bool {
	return value["off_host"] != true && !(value["task_type"] == "monitor_ws" && value["ambient"] == true)
}

func claudeTaskTerminal(status string) bool {
	switch status {
	case "completed", "failed", "killed", "stopped":
		return true
	}
	return false
}

func (background *claudeBackground) system(value map[string]any) {
	subtype := stringValue(value["subtype"])
	if subtype == "background_tasks_changed" {
		entries, ok := value["tasks"].([]any)
		if !ok {
			return
		}
		background.live, background.snapshot, background.legacy = map[string]string{}, true, nil
		for _, entry := range entries {
			task, _ := entry.(map[string]any)
			if id := stringValue(task["task_id"]); id != "" && claudeBlocksLocally(task) {
				background.live[id] = stringValue(task["run_id"])
			}
		}
		return
	}
	if background.snapshot {
		return
	}
	id, runID := stringValue(value["task_id"]), stringValue(value["run_id"])
	if id == "" {
		return
	}
	edge, known := background.legacy[id]
	if known && runID != "" && runID < edge.runID {
		return
	}
	switch subtype {
	case "task_started":
		switch value["task_type"] {
		case "local_bash", "monitor_mcp", "monitor_ws", "mcp_task", "local_workflow":
			if !claudeBlocksLocally(value) || edge.terminal && (runID == "" || runID == edge.runID) {
				return
			}
			edge = claudeBackgroundEdge{runID: runID, background: value["is_backgrounded"] != false}
		default:
			return
		}
	case "task_notification", "task_updated", "task_progress":
		if !known || runID != "" && edge.runID != "" && runID != edge.runID {
			return
		}
		patch, _ := value["patch"].(map[string]any)
		if next, ok := patch["is_backgrounded"].(bool); ok {
			edge.background = next
		}
		edge.terminal = edge.terminal || claudeTaskTerminal(stringValue(value["status"])) || claudeTaskTerminal(stringValue(patch["status"]))
	default:
		return
	}
	if background.legacy == nil {
		background.legacy, background.live = map[string]claudeBackgroundEdge{}, map[string]string{}
	}
	background.legacy[id] = edge
	if edge.background && !edge.terminal {
		background.heard = time.Now()
		background.live[id] = edge.runID
	} else {
		delete(background.live, id)
	}
}
