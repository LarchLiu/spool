package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func claudeTestTaskHook(t *testing.T, hook, agentID, id, name string, toolInput map[string]any) map[string]any {
	t.Helper()
	p := &agentProcess{stdin: &approvalWriter{}}
	value, err := p.receiveClaudeTaskHook(map[string]any{"type": "control_request", "request_id": hook, "request": map[string]any{
		"subtype": "hook_callback", "callback_id": claudeTaskHookPrefix + hook, "tool_use_id": nil,
		"input": map[string]any{"hook_event_name": hook, "agent_id": agentID, "tool_use_id": id, "tool_name": name,
			"tool_input": toolInput, "tool_response": "PRIVATE FILE RESULT"},
	}})
	if err != nil || value["type"] != claudeTaskStepEvent {
		t.Fatalf("hook did not yield a task step: %+v (%v)", value, err)
	}
	return value
}

func TestClaudeAcknowledgesToolHookBetweenTurns(t *testing.T) {
	request := newAgentFixture(t, chatmodel.BackendClaude)
	request.Prompt = "idle-tool-hook"
	runner := newTestRunner(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result, err := runner.Run(ctx, request, nil)
	if err != nil || result.Text != "Hello world" {
		t.Fatalf("initial turn: %+v (%v)", result, err)
	}
	// 不启动下一轮，确认 CLI 确实收到了响应，而不只是把请求写进 stdout。
	for {
		if _, err := os.Stat(filepath.Join(request.WorkingDirectory, "fixture-idle-hook-ack")); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatal("CLI did not receive its hook acknowledgement while idle")
		case <-time.After(10 * time.Millisecond):
		}
	}
	request = nextFixtureTurn(request, result.SessionID)
	request.Prompt = "next turn"
	if result, err = runner.Run(ctx, request, nil); err != nil || result.Text != "Hello world" || fixtureCount(t, request, "spawn") != 1 {
		t.Fatalf("hook changed the following turn or replaced the process: %+v (%v)", result, err)
	}
}

func TestClaudeSiblingTaskProgressDuringApproval(t *testing.T) {
	for _, outcome := range []string{"deny", "cancel", "withdraw"} {
		t.Run(outcome, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			writer := &approvalWriter{}
			p := &agentProcess{initialized: true, ctx: ctx, stdin: writer, messages: make(chan map[string]any, 16), permissionMode: chatmodel.DefaultPermissionMode("claude")}
			begun, siblingDone := make(chan struct{}), make(chan struct{})
			p.queued = []map[string]any{
				{"type": "system", "subtype": "task_started", "task_id": "waiting", "task_type": "local_agent"},
				claudeTestTaskHook(t, "PreToolUse", "waiting", "shell", "Bash", map[string]any{"command": "go test ./..."}),
				{"type": "control_request", "request_id": "permission", "request": map[string]any{"subtype": "can_use_tool", "tool_name": "Bash", "tool_use_id": "shell"}},
			}
			readInput := map[string]any{"file_path": "parser.go"}
			start := claudeTestTaskHook(t, "PreToolUse", "sibling", "read", "Read", readInput)
			finish := claudeTestTaskHook(t, "PostToolUse", "sibling", "read", "Read", readInput)
			go func() {
				select {
				case <-begun:
				case <-ctx.Done():
					return
				}
				p.messages <- map[string]any{"type": "system", "subtype": "task_started", "task_id": "sibling", "task_type": "local_agent"}
				p.messages <- start
				p.messages <- finish
				p.messages <- map[string]any{"type": "system", "subtype": "task_notification", "task_id": "sibling", "status": "completed", "ambient": true}
				select {
				case <-siblingDone:
				case <-ctx.Done():
					return
				}
				if outcome == "withdraw" {
					p.messages <- map[string]any{"type": "control_cancel_request", "request_id": "permission"}
				}
			}()
			seenDenied := false
			finishWaiting := func() {
				p.messages <- map[string]any{"type": "system", "subtype": "task_notification", "task_id": "waiting", "status": "completed", "ambient": true}
				p.messages <- claudeReplyResult("", "Done")
			}
			result, err, reusable := p.runClaude(ctx, AgentRequest{Prompt: "Check", Approve: func(ctx context.Context, _ chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
				close(begun)
				if outcome != "withdraw" {
					select {
					case <-siblingDone:
						return chatmodel.ApprovalResponse{Decision: outcome}, nil
					case <-ctx.Done():
					}
				} else {
					<-ctx.Done()
				}
				return chatmodel.ApprovalResponse{}, ctx.Err()
			}}, func(event AgentEvent) error {
				if event.Part == nil || event.Part.Native == nil || event.Part.Native.Task == nil {
					return nil
				}
				native := event.Part.Native
				steps := native.Task.Steps
				if native.Task.ID == "sibling" && native.Status == chatmodel.ToolCompleted {
					if len(steps) != 1 || steps[0].Status != chatmodel.ToolCompleted {
						t.Fatalf("sibling was not settled in event order: %+v", native)
					}
					close(siblingDone)
				}
				if !seenDenied && native.Task.ID == "waiting" && native.Status == chatmodel.ToolRunning && len(steps) == 1 && steps[0].Status == chatmodel.ToolDeclined {
					seenDenied = true
					finishWaiting()
				}
				return nil
			})
			if err != nil || !reusable || result.Text != "Done" || !seenDenied {
				t.Fatalf("approval failed to settle while its sibling ran: result=%+v reusable=%v denied=%v err=%v", result, reusable, seenDenied, err)
			}
			if replied := strings.Contains(writer.String(), `"request_id":"permission"`); replied != (outcome != "withdraw") {
				t.Fatalf("unexpected approval response: %s", writer.String())
			}
		})
	}
}

func TestClaudeTaskHookMerge(t *testing.T) {
	var tasks claudeTasks
	var last *chatmodel.ToolNative
	emit := func(e AgentEvent) error { last = e.Part.Native; return nil }
	apply := func(hook, id, name string, input map[string]any) {
		t.Helper()
		value := claudeTestTaskHook(t, hook, "child", id, name, input)
		if err := tasks.stepEvent(value["event"].(claudeStepEvent), emit); err != nil {
			t.Fatal(err)
		}
	}
	forward := func(id, name string, input map[string]any) {
		t.Helper()
		if err := tasks.nested(map[string]any{"type": "assistant", "agent_id": "child", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_use", "id": id, "name": name, "input": input},
		}}}, "spawn", emit); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tasks.call(map[string]any{"name": "Agent", "id": "spawn"}, "", emit); err != nil {
		t.Fatal(err)
	}
	apply("PreToolUse", "bash", "Bash", map[string]any{"command": "go test ./..."})
	apply("PostToolUse", "bash", "Bash", map[string]any{"command": "go test ./internal/agent"})
	apply("PostToolUseFailure", "write", "Write", map[string]any{"file_path": "out.go", "content": "PRIVATE FILE BODY"})
	if len(last.Task.Steps) != 0 {
		t.Fatal("unbound hook was attached to a provisional card")
	}
	if _, err := tasks.system(map[string]any{"subtype": "task_started", "task_id": "child", "tool_use_id": "spawn", "task_type": "local_agent"}, emit); err != nil {
		t.Fatal(err)
	}
	apply("PreToolUse", "write", "Write", map[string]any{"file_path": "different.go", "content": "PRIVATE FILE BODY"})
	forward("bash", "Bash", map[string]any{"command": "go test ./..."})
	forward("write", "Write", map[string]any{"file_path": "out.go", "content": "PRIVATE FILE BODY"})
	steps := last.Task.Steps
	if last.Task.ToolUses != 2 || len(steps) != 2 || steps[0].Status != chatmodel.ToolCompleted || steps[0].Input != `{"command":"go test ./internal/agent"}` ||
		steps[1].Status != chatmodel.ToolFailed || steps[1].Input != `{"file_path":"out.go"}` {
		t.Fatalf("wrong hook inputs or outcomes after binding and replay: %+v", last.Task)
	}
}

func TestClaudeTaskHookUsageAfterNativeProgress(t *testing.T) {
	var tasks claudeTasks
	var last *chatmodel.ToolNative
	emit := func(e AgentEvent) error { last = e.Part.Native; return nil }
	system := func(subtype string, fields map[string]any) {
		t.Helper()
		fields["subtype"], fields["task_id"] = subtype, "child"
		if _, err := tasks.system(fields, emit); err != nil {
			t.Fatal(err)
		}
	}
	system("task_started", map[string]any{"task_type": "local_agent"})
	progress := func(n int) {
		system("task_progress", map[string]any{"last_tool_name": "Read", "usage": map[string]any{"tool_uses": n}})
	}
	step := func(id string) {
		value := claudeTestTaskHook(t, "PreToolUse", "child", id, "Read", map[string]any{"file_path": id + ".go"})
		if err := tasks.stepEvent(value["event"].(claudeStepEvent), emit); err != nil {
			t.Fatal(err)
		}
	}
	progress(3)
	step("fourth")
	step("fourth")
	progress(3) // 重复的累计快照还未覆盖第 4 次调用。
	if last.Task.ToolUses != 4 || len(last.Task.Steps) != 2 {
		t.Fatalf("a fresh call was lost or counted twice: %+v", last.Task)
	}
	progress(4)
	step("fifth")
	system("task_notification", map[string]any{"status": "completed"})
	if last.Status != chatmodel.ToolCompleted || last.Task.ToolUses != 5 {
		t.Fatalf("final card lost calls after the native snapshot: %+v", last.Task)
	}
}
