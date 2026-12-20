package agentfixture

import (
	"encoding/json"
	"strings"
	"time"
)

func fixtureForkedReview(prompt, thread, turnID, model string, forward bool, hooks map[string]any, scan func() bool, line func() []byte, send func(any)) {
	const read = "review-read"
	const title = "/code-review"
	input := map[string]any{"file_path": "/repo/internal/parser/grammar.go"}
	send(map[string]any{"type": "system", "subtype": "task_started", "task_id": turnID, "description": title, "task_type": "local_agent", "spawn_depth": 1, "is_backgrounded": false, "ambient": true, "skip_transcript": true, "prompt": "PRIVATE REVIEW PROMPT"})
	// Claude Code 2.1.333 只实时发送前台 fork 的工具钩子，结束后才转发消息。
	if !strings.Contains(prompt, "without-hooks") {
		for _, hook := range []string{"PreToolUse", "PostToolUse"} {
			fixtureToolHook(hooks, hook, turnID, read, input, scan, line, send)
		}
	}
	if strings.Contains(prompt, "wait-progress") {
		time.Sleep(1500 * time.Millisecond)
	}
	send(map[string]any{"type": "system", "subtype": "task_notification", "task_id": turnID, "status": "completed", "summary": title, "ambient": true, "skip_transcript": true, "usage": map[string]any{"tool_uses": 1, "total_tokens": 1600, "duration_ms": 2000}})
	send(map[string]any{"type": "system", "subtype": "init", "session_id": thread, "model": model})
	report := func() {
		send(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "local_command_source": "<local-command-stdout>Hello world</local-command-stdout>", "message": map[string]any{"model": "<synthetic>", "content": []any{map[string]any{"type": "text", "text": "Hello world"}}}})
		send(map[string]any{"type": "result", "subtype": "success", "session_id": thread, "result": "Hello world", "local_command": "code-review"})
	}
	late := strings.Contains(prompt, "without-hooks")
	if late {
		report()
	}
	if forward {
		nested := func(kind string, block map[string]any) {
			send(map[string]any{"type": kind, "agent_id": turnID, "parent_tool_use_id": "forked-command-code-review", "message": map[string]any{"content": []any{block}}})
		}
		nested("user", map[string]any{"type": "text", "text": "PRIVATE REVIEW PROMPT"})
		if late {
			nested("assistant", map[string]any{"type": "text", "text": "Checking grammar"})
		}
		nested("assistant", map[string]any{"type": "tool_use", "id": read, "name": "Read", "input": input})
		nested("user", map[string]any{"type": "tool_result", "tool_use_id": read, "content": "PRIVATE FILE CONTENT"})
	}
	if !late {
		report()
	}
}

func fixtureToolHook(hooks map[string]any, hook, agentID, toolID string, input map[string]any, scan func() bool, line func() []byte, send func(any)) {
	matchers, _ := hooks[hook].([]any)
	if len(matchers) == 0 {
		panic("fixture: expected a registered " + hook + " hook")
	}
	for _, matcher := range matchers {
		item, _ := matcher.(map[string]any)
		ids, _ := item["hookCallbackIds"].([]any)
		if len(ids) == 0 {
			panic("fixture: expected a hook callback ID")
		}
		for _, callback := range ids {
			payload := map[string]any{"hook_event_name": hook, "agent_id": agentID, "tool_use_id": toolID, "tool_name": "Read", "tool_input": input}
			if hook == "PostToolUse" {
				payload["tool_response"] = "PRIVATE FILE CONTENT"
			}
			requestID := "hook-" + hook
			send(map[string]any{"type": "control_request", "request_id": requestID, "request": map[string]any{
				"subtype": "hook_callback", "callback_id": callback, "tool_use_id": nil, "input": payload,
			}})
			var response map[string]any
			if !scan() || json.Unmarshal(line(), &response) != nil || response["type"] != "control_response" ||
				NestedString(response, "response", "request_id") != requestID || NestedString(response, "response", "subtype") != "success" {
				panic("fixture: expected a hook acknowledgement")
			}
			body, ok := response["response"].(map[string]any)["response"].(map[string]any)
			if !ok || len(body) != 0 {
				panic("fixture: hook acknowledgement must not change tool behavior")
			}
		}
	}
}

// A normal prompt, not a slash command, starts two children. The main reply
// finishes first so the host must keep consuming their lifecycle events.
func fixtureLiveTasks(codex bool, prompt, thread, turn string, send func(any), polls map[string]int) {
	if codex {
		notify := func(method, id string, body map[string]any) {
			body["threadId"], body["turnId"] = id, turn
			send(map[string]any{"method": method, "params": body})
		}
		for _, id := range []string{"child-one", "child-two"} {
			notify("item/completed", thread, map[string]any{"item": map[string]any{"type": "collabAgentToolCall", "id": "spawn-" + id, "tool": "spawnAgent", "status": "completed", "prompt": "Inspect " + id, "receiverThreadIds": []any{id}, "agentsStates": map[string]any{id: map[string]any{"status": "running"}}}})
			if strings.Contains(prompt, "poll") {
				polls[id] = 0
			}
		}
		notify("item/agentMessage/delta", thread, map[string]any{"itemId": "reply", "delta": "Main report"})
		notify("turn/completed", thread, map[string]any{"turn": map[string]any{"id": turn, "status": "completed"}})
		if strings.Contains(prompt, "poll") {
			return
		}
		if strings.Contains(prompt, "block") {
			time.Sleep(time.Hour)
		}
		time.Sleep(150 * time.Millisecond)
		if strings.Contains(prompt, "wait-progress") {
			for _, id := range []string{"child-one", "child-two"} {
				notify("item/completed", id, map[string]any{"item": map[string]any{"type": "agentMessage", "id": "progress-" + id, "text": "Checking child files"}})
			}
			time.Sleep(1500 * time.Millisecond)
		}
		for _, id := range []string{"child-one", "child-two"} {
			notify("item/completed", id, map[string]any{"item": map[string]any{"type": "commandExecution", "id": "read-" + id, "command": "cat child.go", "status": "completed"}})
			notify("item/completed", id, map[string]any{"item": map[string]any{"type": "agentMessage", "id": "message-" + id, "text": "Child summary " + id}})
			notify("turn/completed", id, map[string]any{"turn": map[string]any{"id": turn, "status": "completed"}})
		}
		return
	}
	for _, id := range []string{"one", "two"} {
		send(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "call-" + id, "name": "Agent", "input": map[string]any{"description": "Inspect " + id, "subagent_type": "Explore", "prompt": "Check files", "run_in_background": true}}}}})
		send(map[string]any{"type": "system", "subtype": "task_started", "task_id": id, "tool_use_id": "call-" + id, "description": "Inspect " + id, "task_type": "local_agent", "is_backgrounded": true})
		send(map[string]any{"type": "user", "toolUseResult": map[string]any{"isAsync": true, "agentId": id}, "message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "call-" + id, "content": "Launched"}}}})
	}
	send(map[string]any{"type": "assistant", "message": map[string]any{"id": "reply", "content": []any{map[string]any{"type": "text", "text": "Main report"}}, "stop_reason": "end_turn"}})
	send(map[string]any{"type": "result", "subtype": "success", "session_id": thread, "result": "Main report"})
	if strings.Contains(prompt, "block") {
		time.Sleep(time.Hour)
	}
	time.Sleep(150 * time.Millisecond)
	if strings.Contains(prompt, "wait-progress") {
		for _, id := range []string{"one", "two"} {
			send(map[string]any{"type": "system", "subtype": "task_progress", "task_id": id, "summary": "Checking child files", "last_tool_name": "Read"})
		}
		time.Sleep(1500 * time.Millisecond)
	}
	for _, id := range []string{"one", "two"} {
		send(map[string]any{"type": "system", "subtype": "task_progress", "task_id": id, "summary": "Checking child files", "last_tool_name": "Read", "usage": map[string]any{"tool_uses": 3}})
		send(map[string]any{"type": "system", "subtype": "task_notification", "task_id": id, "status": "completed", "summary": "Child summary " + id})
	}
	// Claude Code answers a notification that reaches an idle session with a
	// turn of its own, after the reply the user has already been given.
	send(map[string]any{"type": "system", "subtype": "init", "session_id": thread})
	send(map[string]any{"type": "assistant", "message": map[string]any{"id": "followup", "content": []any{map[string]any{"type": "text", "text": " Children finished"}}, "stop_reason": "end_turn"}})
	send(map[string]any{"type": "result", "subtype": "success", "session_id": thread, "result": " Children finished"})
}

// 主回合主动读取两项后台检查结果，只产生一份 result；快照退场仍须独立确认。
func fixtureCompletedBackgroundTasks(thread string, send func(any)) {
	send(map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{
		map[string]any{"task_id": "first", "run_id": "1"}, map[string]any{"task_id": "second", "run_id": "1"},
	}})
	for _, id := range []string{"first", "second"} {
		path, tool := "/tasks/"+id+".output", "read-"+id
		send(map[string]any{"type": "system", "subtype": "task_started", "task_id": id, "run_id": "1", "task_type": "local_bash", "is_backgrounded": true})
		send(map[string]any{"type": "system", "subtype": "task_notification", "task_id": id, "run_id": "1", "status": "completed", "output_file": path})
		send(map[string]any{"type": "assistant", "message": map[string]any{"id": tool, "content": []any{
			map[string]any{"type": "tool_use", "id": tool, "name": "Read", "input": map[string]any{"file_path": path}},
		}}})
		send(map[string]any{"type": "user", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": tool, "content": "Tests passed"},
		}}})
	}
	const answer = "All tests passed"
	send(map[string]any{"type": "assistant", "message": map[string]any{"id": "reply", "content": []any{
		map[string]any{"type": "text", "text": answer},
	}, "stop_reason": "end_turn"}})
	send(map[string]any{"type": "result", "subtype": "success", "session_id": thread, "result": answer})
	send(map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}})
}

// Shells and monitors use native task lifecycles too, but have no Agent call
// or subagent card. A result can finish the main reply while they are live.
func fixtureBackgroundTasks(prompt, thread string, send func(any)) {
	if strings.Contains(prompt, "main-read") {
		fixtureCompletedBackgroundTasks(thread, send)
		return
	}
	id := "background-one"
	kind := "local_bash"
	for _, candidate := range []string{"local_agent", "monitor_mcp", "monitor_ws", "mcp_task", "local_workflow"} {
		if strings.Contains(prompt, candidate) {
			kind = candidate
		}
	}
	if !strings.Contains(prompt, "edges-only") {
		send(map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": id, "task_type": kind, "description": "Watch release"}}})
	}
	send(map[string]any{"type": "system", "subtype": "task_started", "task_id": id, "task_type": kind, "is_backgrounded": true, "description": "Watch release"})
	send(map[string]any{"type": "assistant", "message": map[string]any{"id": "reply", "content": []any{map[string]any{"type": "text", "text": "Watching release"}}}})
	send(map[string]any{"type": "result", "subtype": "success", "session_id": thread, "result": "Watching release"})
	if strings.Contains(prompt, "block") {
		time.Sleep(time.Hour)
	}
	time.Sleep(150 * time.Millisecond)
	send(map[string]any{"type": "system", "subtype": "task_notification", "task_id": id, "status": "completed", "summary": "Release passed"})
	if !strings.Contains(prompt, "edges-only") {
		send(map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}})
	}
	send(map[string]any{"type": "assistant", "message": map[string]any{"id": "followup", "content": []any{map[string]any{"type": "text", "text": " Release passed"}}}})
	send(map[string]any{"type": "result", "subtype": "success", "session_id": thread, "result": " Release passed"})
}
