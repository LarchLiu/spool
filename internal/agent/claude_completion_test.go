package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	chatmodel "spool/internal/model"
)

// 旧版期限只作为回归的虚拟时间标杆，生产代码不再用它们结束任务。
const (
	claudeTaskSilence   = 15 * time.Minute
	claudeFollowupGrace = 15 * time.Second
)

type claudeCompletionResult struct {
	result   AgentResult
	err      error
	reusable bool
}

func startClaudeCompletion(t *testing.T, frames []map[string]any) (*agentProcess, <-chan claudeCompletionResult, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	p := &agentProcess{initialized: true, sessionID: NewSteerID(), permissionMode: chatmodel.DefaultPermissionMode("claude"), ctx: ctx,
		stdin: &approvalWriter{}, messages: make(chan map[string]any, 16), done: make(chan struct{}), queued: frames}
	finished := make(chan claudeCompletionResult, 1)
	go func() {
		result, err, reusable := p.runClaude(ctx, AgentRequest{Backend: "claude", Prompt: "Run the tests"}, func(AgentEvent) error { return nil })
		finished <- claudeCompletionResult{result, err, reusable}
	}()
	synctest.Wait()
	return p, finished, cancel
}

func assertClaudeCompletionPending(t *testing.T, finished <-chan claudeCompletionResult) {
	t.Helper()
	select {
	case result := <-finished:
		t.Fatalf("native request ended before its work was confirmed: %+v", result)
	default:
	}
}

func claudeCompletionToolCall(id, name string, input map[string]any) map[string]any {
	return map[string]any{"type": "assistant", "message": map[string]any{
		"id": NewSteerID(), "content": []any{map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}},
	}}
}

func claudeCompletionToolResult(id string) map[string]any {
	return map[string]any{"type": "user", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": id, "content": "Tests passed"},
	}}}
}

func claudeCompletionTaskOutputResult(tool, task, run, status, retrieval string) map[string]any {
	value := claudeCompletionToolResult(tool)
	value["toolUseResult"] = map[string]any{
		"retrieval_status": retrieval,
		"task":             map[string]any{"task_id": task, "run_id": run, "status": status},
	}
	return value
}

func TestClaudeCompletionMainReadsCompletedTasks(t *testing.T) {
	for _, tool := range []string{"Read", "TaskOutput"} {
		for _, snapshot := range []bool{false, true} {
			t.Run(tool+map[bool]string{false: "/lifecycle", true: "/snapshot"}[snapshot], func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					frames := []map[string]any{}
					if snapshot {
						frames = append(frames, map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{
							map[string]any{"task_id": "first", "run_id": "1"}, map[string]any{"task_id": "second", "run_id": "1"},
						}})
					}
					for _, id := range []string{"first", "second"} {
						frames = append(frames,
							map[string]any{"type": "system", "subtype": "task_started", "task_id": id, "run_id": "1", "task_type": "local_bash", "is_backgrounded": true},
							map[string]any{"type": "system", "subtype": "task_notification", "task_id": id, "run_id": "1", "status": "completed", "output_file": "/tasks/" + id + ".output"})
						input := map[string]any{"file_path": "/tasks/" + id + ".output"}
						if tool == "TaskOutput" {
							input = map[string]any{"task_id": id}
						}
						read := claudeCompletionToolResult("read-" + id)
						if tool == "TaskOutput" {
							read = claudeCompletionTaskOutputResult("read-"+id, id, "1", "completed", "success")
						}
						frames = append(frames, claudeCompletionToolCall("read-"+id, tool, input), read)
					}
					if snapshot {
						frames = append(frames, map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}})
					}
					answer := claudeReplyText("", "All tests passed")
					answer["message"].(map[string]any)["stop_reason"] = "end_turn"
					frames = append(frames, answer)
					p, finished, _ := startClaudeCompletion(t, frames)
					// 读取结果和 end_turn 仍不是回合结算，必须接纳所属 SDK result。
					assertClaudeCompletionPending(t, finished)
					inputID := ""
					if tool == "Read" {
						var input map[string]any
						if err := json.Unmarshal(p.stdin.(*approvalWriter).Bytes(), &input); err != nil {
							t.Fatal(err)
						}
						inputID = stringValue(input["uuid"])
					}
					p.messages <- claudeReplyResult(inputID, "All tests passed")
					synctest.Wait()
					select {
					case result := <-finished:
						if result.err != nil || !result.reusable || result.result.Text != "All tests passed" {
							t.Fatalf("main reply did not include the completed tasks: %+v", result)
						}
					default:
						t.Fatal("main reply consumed both task results but still required an automatic reply")
					}
				})
			})
		}
	}
}

func TestClaudeCompletionTaskOutputNeedsTerminalRetrieval(t *testing.T) {
	for _, mode := range []string{"timeout", "not-ready", "missing-metadata", "running", "wrong-task", "wrong-run", "failed-tool", "completed", "failed", "killed", "stopped"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				read := claudeCompletionTaskOutputResult("poll", "shell", "1", "completed", "success")
				body := read["toolUseResult"].(map[string]any)
				task := body["task"].(map[string]any)
				terminal := claudeTaskTerminal(mode)
				switch mode {
				case "timeout", "not-ready":
					body["retrieval_status"], task["status"] = map[bool]string{true: "timeout", false: "not_ready"}[mode == "timeout"], "running"
				case "missing-metadata":
					delete(read, "toolUseResult")
				case "running":
					task["status"] = "running"
				case "wrong-task":
					task["task_id"] = "other"
				case "wrong-run":
					task["run_id"] = "2"
				case "failed-tool":
					read["message"].(map[string]any)["content"].([]any)[0].(map[string]any)["is_error"] = true
				default:
					task["status"] = mode
				}
				p, finished, _ := startClaudeCompletion(t, []map[string]any{
					{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": "shell", "run_id": "1"}}},
					{"type": "system", "subtype": "task_started", "task_id": "shell", "run_id": "1", "task_type": "local_bash", "is_backgrounded": true},
					{"type": "system", "subtype": "task_updated", "task_id": "shell", "run_id": "1", "patch": map[string]any{"is_backgrounded": false}},
					{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}},
					claudeCompletionToolCall("poll", "TaskOutput", map[string]any{"task_id": "shell", "block": false}),
					read, claudeReplyResult("", "Main"),
				})
				want := "Main"
				if !terminal {
					assertClaudeCompletionPending(t, finished)
					auto := NewSteerID()
					p.messages <- claudeReplyText(auto, " Finished")
					p.messages <- claudeReplyResult(auto, " Finished")
					want += " Finished"
				}
				result := <-finished
				if result.err != nil || !result.reusable || result.result.Text != want {
					t.Fatalf("retrieval did not preserve task completion ownership: %+v", result)
				}
			})
		})
	}
}

func TestClaudeCompletionQueuedAutomaticNeedsOwnResult(t *testing.T) {
	for _, ending := range []string{"result", "result-only", "completed-before-result", "cancelled", "discarded", "refused", "batched-result"} {
		t.Run(ending, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				auto := NewSteerID()
				p, finished, _ := startClaudeCompletion(t, []map[string]any{
					{"type": "system", "subtype": "task_started", "task_id": "shell", "task_type": "local_bash", "is_backgrounded": true},
					{"type": "system", "subtype": "task_notification", "task_id": "shell", "status": "completed", "output_file": "/tasks/shell.output"},
					claudeCompletionToolCall("read", "Read", map[string]any{"file_path": "/tasks/shell.output"}),
					claudeCompletionToolResult("read"),
					{"type": "command_lifecycle", "command_uuid": auto, "state": "queued", "wakeup_source": "task_notification"},
				})
				var input map[string]any
				if err := json.Unmarshal(p.stdin.(*approvalWriter).Bytes(), &input); err != nil {
					t.Fatal(err)
				}
				main := claudeReplyResult(stringValue(input["uuid"]), "Main")
				if ending == "batched-result" {
					main["user_message_uuids"] = []any{auto}
				}
				p.messages <- main
				synctest.Wait()
				want := "Main"
				if ending != "batched-result" {
					assertClaudeCompletionPending(t, finished)
					switch ending {
					case "cancelled", "discarded", "refused":
						p.messages <- claudeCommandState(auto, ending)
					default:
						if ending != "result-only" {
							start := claudeCommandState(auto, "started")
							start["wakeup_source"] = "task_notification"
							p.messages <- start
						}
						if ending == "completed-before-result" {
							p.messages <- claudeCommandState(auto, "completed")
							synctest.Wait()
							assertClaudeCompletionPending(t, finished)
						}
						p.messages <- claudeReplyResult(auto, " Follow-up")
						want += " Follow-up"
					}
				}
				result := <-finished
				if result.err != nil || !result.reusable || result.result.Text != want {
					t.Fatalf("queued automatic command lost its owning result: %+v", result)
				}
			})
		})
	}
}

func TestClaudeCompletionApprovalPreservesTaskReadOrder(t *testing.T) {
	for _, afterCompletion := range []bool{false, true} {
		t.Run(map[bool]string{false: "read-before-completion", true: "read-after-completion"}[afterCompletion], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				t.Cleanup(cancel)
				release := make(chan struct{})
				p := &agentProcess{initialized: true, sessionID: NewSteerID(), permissionMode: chatmodel.DefaultPermissionMode("claude"), ctx: ctx,
					stdin: &approvalWriter{}, messages: make(chan map[string]any, 16), done: make(chan struct{}), queued: []map[string]any{
						{"type": "system", "subtype": "task_started", "task_id": "shell", "run_id": "1", "task_type": "local_bash", "is_backgrounded": true, "output_file": "/tasks/shell.output"},
						claudeReplyText("", "Starting"),
						{"type": "control_request", "request_id": "permission", "parent_tool_use_id": "spawn-child", "request": map[string]any{
							"subtype": "can_use_tool", "tool_name": "Bash", "tool_use_id": "child-command", "agent_id": "child", "input": map[string]any{"command": "go version"},
						}},
					}}
				finished := make(chan claudeCompletionResult, 1)
				go func() {
					result, err, reusable := p.runClaude(ctx, AgentRequest{Backend: "claude", Prompt: "Run tests", Approve: func(ctx context.Context, _ chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
						select {
						case <-release:
							return chatmodel.ApprovalResponse{Decision: "deny"}, nil
						case <-ctx.Done():
							return chatmodel.ApprovalResponse{}, ctx.Err()
						}
					}}, func(AgentEvent) error { return nil })
					finished <- claudeCompletionResult{result, err, reusable}
				}()
				synctest.Wait()
				notification := map[string]any{"type": "system", "subtype": "task_notification", "task_id": "shell", "run_id": "1", "status": "failed", "output_file": "/tasks/shell.output"}
				if afterCompletion {
					p.messages <- notification
				}
				p.messages <- claudeCompletionToolCall("read", "Read", map[string]any{"file_path": "/tasks/shell.output"})
				p.messages <- claudeCompletionToolResult("read")
				if !afterCompletion {
					p.messages <- notification
				}
				p.messages <- claudeReplyResult("", " Main")
				synctest.Wait()
				close(release)
				synctest.Wait()
				want := "Starting Main"
				if !afterCompletion {
					assertClaudeCompletionPending(t, finished)
					auto := NewSteerID()
					p.messages <- claudeReplyText(auto, " Task failed")
					p.messages <- claudeReplyResult(auto, " Task failed")
					want += " Task failed"
				}
				result := <-finished
				if result.err != nil || !result.reusable || result.result.Text != want {
					t.Fatalf("approval replay changed task-read ordering: %+v", result)
				}
			})
		})
	}
}

func TestClaudeCompletionMainReadsOnlyCoveredTask(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, finished, _ := startClaudeCompletion(t, []map[string]any{
			{"type": "system", "subtype": "task_started", "task_id": "first", "task_type": "local_bash", "is_backgrounded": true},
			{"type": "system", "subtype": "task_started", "task_id": "second", "task_type": "local_bash", "is_backgrounded": true},
			{"type": "system", "subtype": "task_notification", "task_id": "first", "status": "completed", "output_file": "/tasks/first.output"},
			{"type": "system", "subtype": "task_notification", "task_id": "second", "status": "completed", "output_file": "/tasks/second.output"},
			claudeCompletionToolCall("read-first", "Read", map[string]any{"file_path": "/tasks/first.output"}),
			claudeCompletionToolResult("read-first"), claudeReplyResult("", "First passed"),
		})
		assertClaudeCompletionPending(t, finished)
		auto := NewSteerID()
		p.messages <- claudeReplyText(auto, " Second passed")
		p.messages <- claudeReplyResult(auto, " Second passed")
		result := <-finished
		if result.err != nil || !result.reusable || result.result.Text != "First passed Second passed" {
			t.Fatalf("reading one task consumed another task's notification: %+v", result)
		}
	})
}

func TestClaudeCompletionMainNeedsSuccessfulRootTaskRead(t *testing.T) {
	for _, mode := range []string{"notification-only", "unmatched-file", "failed-read", "nested-read", "foreign-read", "inflight-read"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				frames := []map[string]any{
					{"type": "system", "subtype": "task_started", "task_id": "shell", "task_type": "local_bash", "is_backgrounded": true},
					claudeCompletionToolCall("main-work", "Read", map[string]any{"file_path": "/repo/config.json"}),
					claudeCompletionToolResult("main-work"),
					{"type": "system", "subtype": "task_notification", "task_id": "shell", "status": "completed", "output_file": "/tasks/shell.output"},
				}
				call := claudeCompletionToolCall("read", "Read", map[string]any{"file_path": "/tasks/shell.output"})
				read := claudeCompletionToolResult("read")
				switch mode {
				case "unmatched-file":
					call = claudeCompletionToolCall("read", "Read", map[string]any{"file_path": "/tasks/other.output"})
				case "failed-read":
					read["message"].(map[string]any)["content"].([]any)[0].(map[string]any)["is_error"] = true
				case "nested-read":
					call["parent_tool_use_id"], read["parent_tool_use_id"] = "child", "child"
				case "foreign-read":
					id := NewSteerID()
					call["user_message_uuid"], read["user_message_uuid"] = id, id
				}
				if mode != "notification-only" {
					frames = append(frames, call)
					if mode != "inflight-read" {
						frames = append(frames, read)
					}
				}
				p, finished, _ := startClaudeCompletion(t, frames)
				var input map[string]any
				if err := json.Unmarshal(p.stdin.(*approvalWriter).Bytes(), &input); err != nil {
					t.Fatal(err)
				}
				p.messages <- claudeReplyResult(stringValue(input["uuid"]), "Main")
				synctest.Wait()
				assertClaudeCompletionPending(t, finished)
				auto := NewSteerID()
				p.messages <- claudeReplyText(auto, " Follow-up")
				p.messages <- claudeReplyResult(auto, " Follow-up")
				result := <-finished
				if result.err != nil || !result.reusable || result.result.Text != "Main Follow-up" {
					t.Fatalf("unconsumed notification lost its follow-up: %+v", result)
				}
			})
		})
	}
}

func TestClaudeCompletionWaitsForQuietNativeShell(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, finished, _ := startClaudeCompletion(t, []map[string]any{
			{"type": "system", "subtype": "task_started", "task_id": "shell", "task_type": "local_bash", "is_backgrounded": true, "run_id": "1"},
			claudeReplyResult("", "Tests are running"),
		})
		// 虚拟时间跨过旧静默期限，运行中的测试不能因此被当作成功结束。
		time.Sleep(16 * time.Minute)
		assertClaudeCompletionPending(t, finished)
		p.messages <- map[string]any{"type": "system", "subtype": "task_notification", "task_id": "shell", "run_id": "1", "status": "completed"}
		p.messages <- claudeReplyText("", " Tests passed")
		p.messages <- claudeReplyResult("", " Tests passed")
		result := <-finished
		if result.err != nil || !result.reusable || result.result.Text != "Tests are running Tests passed" {
			t.Fatalf("native shell result was not included: %+v", result)
		}
	})
}

func TestClaudeCompletionWaitsForDelayedNotificationAnswer(t *testing.T) {
	for _, idle := range []bool{false, true} {
		t.Run(map[bool]string{false: "no-idle", true: "idle-before-answer"}[idle], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, finished, _ := startClaudeCompletion(t, []map[string]any{
					{"type": "system", "subtype": "task_started", "task_id": "shell", "task_type": "local_bash", "is_backgrounded": true},
					claudeReplyResult("", "Tests are running"),
					{"type": "system", "subtype": "task_notification", "task_id": "shell", "status": "completed"},
				})
				if idle {
					p.messages <- map[string]any{"type": "system", "subtype": "session_state_changed", "state": "idle"}
					synctest.Wait()
				}
				// 完成通知已到，但主 Agent 的处理尚未开始；超过 15 秒也必须保留请求。
				time.Sleep(time.Minute)
				assertClaudeCompletionPending(t, finished)
				auto := NewSteerID()
				p.messages <- claudeReplyText(auto, " Tests passed")
				p.messages <- claudeReplyResult(auto, " Tests passed")
				result := <-finished
				if result.err != nil || !result.reusable || result.result.Text != "Tests are running Tests passed" {
					t.Fatalf("delayed final answer was lost: %+v", result)
				}
			})
		})
	}
}

func TestClaudeCompletionNewNotificationDuringAnswerRemainsPending(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, finished, _ := startClaudeCompletion(t, []map[string]any{
			{"type": "system", "subtype": "task_started", "task_id": "first", "task_type": "local_bash", "is_backgrounded": true},
			{"type": "system", "subtype": "task_started", "task_id": "second", "task_type": "local_bash", "is_backgrounded": true},
			claudeReplyResult("", "Tests are running"),
			{"type": "system", "subtype": "task_notification", "task_id": "first", "status": "completed"},
		})
		first := NewSteerID()
		p.messages <- claudeReplyText(first, " First passed")
		synctest.Wait()
		p.messages <- map[string]any{"type": "system", "subtype": "task_notification", "task_id": "second", "status": "completed"}
		p.messages <- claudeReplyResult(first, " First passed")
		synctest.Wait()
		time.Sleep(time.Minute)
		assertClaudeCompletionPending(t, finished)
		second := NewSteerID()
		p.messages <- claudeReplyText(second, " Second passed")
		p.messages <- claudeReplyResult(second, " Second passed")
		result := <-finished
		if result.err != nil || !result.reusable || result.result.Text != "Tests are running First passed Second passed" {
			t.Fatalf("later completion was consumed by an earlier reply: %+v", result)
		}
	})
}

func TestClaudeCompletionDeduplicatesNativeTaskEnd(t *testing.T) {
	for _, fillRun := range []bool{false, true} {
		t.Run(map[bool]string{false: "patch-notification-snapshot", true: "late-run-identity"}[fillRun], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				run := "1"
				if fillRun {
					run = ""
				}
				p, finished, _ := startClaudeCompletion(t, []map[string]any{
					{"type": "system", "subtype": "task_started", "task_id": "shell", "task_type": "local_bash", "is_backgrounded": true, "run_id": run},
					claudeReplyResult("", "Tests are running"),
					{"type": "system", "subtype": "task_updated", "task_id": "shell", "run_id": run, "patch": map[string]any{"status": "completed"}},
				})
				if fillRun {
					p.messages <- map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": "shell", "run_id": "1"}}}
				}
				auto := NewSteerID()
				p.messages <- claudeReplyText(auto, " Tests passed")
				synctest.Wait()
				// 同一终态的通知和快照退出晚于答复开始，不应制造第二份待处理工作。
				p.messages <- map[string]any{"type": "system", "subtype": "task_notification", "task_id": "shell", "run_id": "1", "status": "completed"}
				p.messages <- map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}}
				p.messages <- claudeReplyResult(auto, " Tests passed")
				result := <-finished
				if result.err != nil || !result.reusable || result.result.Text != "Tests are running Tests passed" {
					t.Fatalf("duplicate task end kept an already answered request open: %+v", result)
				}
			})
		})
	}
}

func TestClaudeCompletionOldRunCannotSettleNewRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, finished, _ := startClaudeCompletion(t, []map[string]any{
			{"type": "system", "subtype": "task_started", "task_id": "shell", "task_type": "local_bash", "is_backgrounded": true, "run_id": "1"},
			claudeReplyResult("", "Tests are running"),
			{"type": "system", "subtype": "task_notification", "task_id": "shell", "run_id": "1", "status": "completed", "skip_transcript": true},
			{"type": "system", "subtype": "task_started", "task_id": "shell", "task_type": "local_bash", "is_backgrounded": true, "run_id": "2"},
		})
		p.messages <- map[string]any{"type": "system", "subtype": "task_notification", "task_id": "shell", "run_id": "1", "status": "failed"}
		synctest.Wait()
		assertClaudeCompletionPending(t, finished)
		p.messages <- map[string]any{"type": "system", "subtype": "task_notification", "task_id": "shell", "run_id": "2", "status": "completed"}
		p.messages <- map[string]any{"type": "system", "subtype": "task_notification", "task_id": "shell", "run_id": "1", "status": "completed", "skip_transcript": true}
		synctest.Wait()
		time.Sleep(time.Minute)
		assertClaudeCompletionPending(t, finished)
		auto := NewSteerID()
		p.messages <- claudeReplyText(auto, " New run passed")
		p.messages <- claudeReplyResult(auto, " New run passed")
		result := <-finished
		if result.err != nil || !result.reusable || result.result.Text != "Tests are running New run passed" {
			t.Fatalf("old task run affected the current completion: %+v", result)
		}
	})
}

func TestClaudeCompletionForeignResultDoesNotAcknowledgeNotification(t *testing.T) {
	for _, previousMain := range []bool{false, true} {
		t.Run(map[bool]string{false: "resumed-result", true: "previous-main-result"}[previousMain], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, finished, _ := startClaudeCompletion(t, []map[string]any{
					{"type": "system", "subtype": "task_started", "task_id": "shell", "task_type": "local_bash", "is_backgrounded": true},
					claudeReplyResult("", "Tests are running"),
					{"type": "system", "subtype": "task_notification", "task_id": "shell", "status": "completed"},
				})
				foreign := claudeReplyResult(NewSteerID(), "Old answer")
				if previousMain {
					var input map[string]any
					if err := json.Unmarshal(p.stdin.(*approvalWriter).Bytes(), &input); err != nil || stringValue(input["uuid"]) == "" {
						t.Fatalf("missing native input identity: %v %+v", err, input)
					}
					foreign["user_message_uuid"] = input["uuid"]
				} else {
					foreign["resume_reason"] = "background-task"
				}
				p.messages <- foreign
				synctest.Wait()
				time.Sleep(time.Minute)
				assertClaudeCompletionPending(t, finished)
				auto := NewSteerID()
				p.messages <- claudeReplyText(auto, " Tests passed")
				p.messages <- claudeReplyResult(auto, " Tests passed")
				result := <-finished
				if result.err != nil || !result.reusable || result.result.Text != "Tests are running Tests passed" {
					t.Fatalf("foreign result consumed the native completion: %+v", result)
				}
			})
		})
	}
}

func TestClaudeCompletionExitAndCancelDoNotClaimSuccess(t *testing.T) {
	for _, stop := range []bool{false, true} {
		t.Run(map[bool]string{false: "closed-output", true: "cancel"}[stop], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, finished, cancel := startClaudeCompletion(t, []map[string]any{
					{"type": "system", "subtype": "task_started", "task_id": "shell", "task_type": "local_bash", "is_backgrounded": true},
					claudeReplyResult("", "Tests are running"),
				})
				assertClaudeCompletionPending(t, finished)
				if stop {
					cancel()
				} else {
					close(p.done)
					close(p.messages)
				}
				result := <-finished
				if result.err == nil || result.reusable || result.result.Text != "Tests are running" {
					t.Fatalf("unconfirmed work was reported as successful: %+v", result)
				}
				if stop && !errors.Is(result.err, context.Canceled) {
					t.Fatalf("stop lost cancellation: %v", result.err)
				}
				if !stop && !strings.Contains(result.err.Error(), "exited") {
					t.Fatalf("exit lost its cause: %v", result.err)
				}
			})
		})
	}
}

func TestClaudeCompletionDoesNotWaitForForegroundTaskEnd(t *testing.T) {
	for _, taskType := range []string{"local_agent", "local_bash"} {
		t.Run(taskType, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				_, finished, _ := startClaudeCompletion(t, []map[string]any{
					{"type": "system", "subtype": "task_started", "task_id": "fg", "task_type": taskType, "is_backgrounded": false, "run_id": "1"},
					{"type": "system", "subtype": "task_updated", "task_id": "fg", "run_id": "1", "patch": map[string]any{"status": "completed"}},
					{"type": "system", "subtype": "task_notification", "task_id": "fg", "run_id": "1", "status": "completed"},
					claudeReplyResult("", "Foreground work finished"),
				})
				result := <-finished
				if result.err != nil || !result.reusable || result.result.Text != "Foreground work finished" {
					t.Fatalf("foreground task blocked request completion: %+v", result)
				}
			})
		})
	}
}

func TestClaudeCompletionWakeupBeforeExitClaimsOnlyTriggerTask(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, finished, _ := startClaudeCompletion(t, []map[string]any{
			{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{
				map[string]any{"task_id": "first", "run_id": "1"},
				map[string]any{"task_id": "second", "run_id": "1"},
			}},
			claudeReplyResult("", "Started"),
		})
		auto1 := NewSteerID()
		start := claudeCommandState(auto1, "started")
		start["wakeup_source"] = "schedule_wakeup"
		p.messages <- start
		p.messages <- map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{
			map[string]any{"task_id": "second", "run_id": "1"},
		}}
		p.messages <- map[string]any{"type": "system", "subtype": "task_notification", "task_id": "second", "run_id": "1", "status": "completed"}
		p.messages <- map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}}
		p.messages <- claudeReplyResult(auto1, " First")
		synctest.Wait()
		time.Sleep(time.Minute)
		assertClaudeCompletionPending(t, finished)
		auto2 := NewSteerID()
		p.messages <- claudeReplyResult(auto2, " Second")
		result := <-finished
		if result.err != nil || !result.reusable || result.result.Text != "Started First Second" {
			t.Fatalf("wakeup before exit misattributed second task: %+v", result)
		}
	})
}

func TestClaudeCompletionSteerAndForeignDuringAutomaticReply(t *testing.T) {
	t.Run("steer-batches-into-automatic-reply", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			steerID := NewSteerID()
			p, finished, _ := startClaudeCompletion(t, []map[string]any{
				{"type": "system", "subtype": "task_started", "task_id": "shell", "task_type": "local_bash", "is_backgrounded": true, "run_id": "1"},
				claudeReplyResult("", "Running"),
				{"type": "system", "subtype": "task_notification", "task_id": "shell", "run_id": "1", "status": "completed"},
			})
			auto := NewSteerID()
			p.messages <- claudeReplyText(auto, " Auto")
			synctest.Wait()
			if err := p.steerClaude(steerID, AgentRequest{Prompt: "Add summary"}); err != nil {
				t.Fatal(err)
			}
			p.messages <- claudeCommandState(steerID, "started")
			p.messages <- claudeReplyResult(steerID, " Steered")
			result := <-finished
			if result.err != nil || !result.reusable || result.result.Steered != 1 || result.result.Text != "Running Auto Steered" {
				t.Fatalf("steered automatic reply left followup unsettled: %+v", result)
			}
		})
	})

	t.Run("foreign-interleaving-does-not-wedge-followups", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p, finished, _ := startClaudeCompletion(t, []map[string]any{
				{"type": "system", "subtype": "task_started", "task_id": "shell", "task_type": "local_bash", "is_backgrounded": true, "run_id": "1"},
				claudeReplyResult("", "Running"),
				{"type": "system", "subtype": "task_notification", "task_id": "shell", "run_id": "1", "status": "completed"},
			})
			auto1 := NewSteerID()
			p.messages <- claudeReplyText(auto1, " Partial")
			foreign := claudeReplyText(NewSteerID(), " Foreign")
			foreign["resume_reason"] = "background-task"
			p.messages <- foreign
			foreignResult := claudeReplyResult(stringValue(foreign["user_message_uuid"]), " Foreign")
			foreignResult["resume_reason"] = "background-task"
			p.messages <- foreignResult
			synctest.Wait()
			assertClaudeCompletionPending(t, finished)
			auto2 := NewSteerID()
			p.messages <- claudeReplyText(auto2, " Done")
			p.messages <- claudeReplyResult(auto2, " Done")
			result := <-finished
			if result.err != nil || !result.reusable || !strings.Contains(result.result.Text, "Done") {
				t.Fatalf("foreign interleaving wedged followups: %+v", result)
			}
		})
	})
}

func TestClaudeCompletionMultiDigitAndOpaqueRunIDs(t *testing.T) {
	for _, tc := range []struct {
		name     string
		oldRunID string
		newRunID string
	}{
		{name: "numeric-9-to-10", oldRunID: "9", newRunID: "10"},
		{name: "opaque-z-to-a", oldRunID: "run-z", newRunID: "run-a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, finished, _ := startClaudeCompletion(t, []map[string]any{
					{"type": "system", "subtype": "task_started", "task_id": "shell", "task_type": "local_bash", "is_backgrounded": true, "run_id": tc.oldRunID},
					claudeReplyResult("", "Running"),
					{"type": "system", "subtype": "task_notification", "task_id": "shell", "run_id": tc.oldRunID, "status": "completed", "skip_transcript": true},
					{"type": "system", "subtype": "task_started", "task_id": "shell", "task_type": "local_bash", "is_backgrounded": true, "run_id": tc.newRunID},
				})
				p.messages <- map[string]any{"type": "system", "subtype": "task_notification", "task_id": "shell", "run_id": tc.newRunID, "status": "completed"}
				synctest.Wait()
				time.Sleep(time.Minute)
				assertClaudeCompletionPending(t, finished)
				auto := NewSteerID()
				p.messages <- claudeReplyText(auto, " Final")
				p.messages <- claudeReplyResult(auto, " Final")
				result := <-finished
				if result.err != nil || !result.reusable || result.result.Text != "Running Final" {
					t.Fatalf("new run_id %q after %q was dropped: %+v", tc.newRunID, tc.oldRunID, result)
				}
			})
		})
	}
}

func TestClaudeCompletionResultOnlyReplyWhileBackgroundTaskLive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, finished, _ := startClaudeCompletion(t, []map[string]any{
			{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": "monitor", "run_id": "1"}}},
			claudeReplyResult("", "Watching"),
		})
		auto := NewSteerID()
		p.messages <- claudeReplyResult(auto, " Event matched")
		synctest.Wait()
		assertClaudeCompletionPending(t, finished)
		p.messages <- map[string]any{"type": "system", "subtype": "task_notification", "task_id": "monitor", "run_id": "1", "status": "completed", "skip_transcript": true}
		p.messages <- map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}}
		result := <-finished
		if result.err != nil || !result.reusable || result.result.Text != "Watching Event matched" {
			t.Fatalf("result-only wakeup while monitor remained live was dropped: %+v", result)
		}
	})
}

func TestClaudeCompletionSnapshotModeSkipTranscriptShell(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, finished, _ := startClaudeCompletion(t, []map[string]any{
			{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}},
			{"type": "system", "subtype": "task_started", "task_id": "shell", "task_type": "local_bash", "is_backgrounded": true, "skip_transcript": true},
			{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": "shell"}}},
			claudeReplyResult("", "Done"),
			{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}},
		})
		result := <-finished
		if result.err != nil || !result.reusable || result.result.Text != "Done" {
			t.Fatalf("skip_transcript shell in snapshot mode wedged completion: %+v", result)
		}
	})
}

func TestClaudeCompletionWakeupCancelledDoesNotDeadlock(t *testing.T) {
	t.Run("cancelled-without-pending", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			auto := NewSteerID()
			p, finished, _ := startClaudeCompletion(t, []map[string]any{
				claudeReplyResult("", "Main done"),
				{"type": "command_lifecycle", "command_uuid": auto, "state": "started", "wakeup_source": "task_notification"},
			})
			assertClaudeCompletionPending(t, finished)
			p.messages <- map[string]any{"type": "command_lifecycle", "command_uuid": auto, "state": "cancelled"}
			result := <-finished
			if result.err != nil || !result.reusable || result.result.Text != "Main done" {
				t.Fatalf("cancelled wakeup without result wedged completion: %+v", result)
			}
		})
	})

	t.Run("discarded-then-retried", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			auto1, auto2 := NewSteerID(), NewSteerID()
			p, finished, _ := startClaudeCompletion(t, []map[string]any{
				{"type": "system", "subtype": "task_started", "task_id": "shell", "task_type": "local_bash", "is_backgrounded": true},
				claudeReplyResult("", "Running"),
				{"type": "system", "subtype": "task_notification", "task_id": "shell", "status": "completed"},
				{"type": "command_lifecycle", "command_uuid": auto1, "state": "started", "wakeup_source": "task_notification"},
				{"type": "command_lifecycle", "command_uuid": auto1, "state": "discarded"},
			})
			assertClaudeCompletionPending(t, finished)
			p.messages <- map[string]any{"type": "command_lifecycle", "command_uuid": auto2, "state": "started", "wakeup_source": "task_notification"}
			p.messages <- claudeReplyText(auto2, " Passed")
			p.messages <- claudeReplyResult(auto2, " Passed")
			result := <-finished
			if result.err != nil || !result.reusable || result.result.Text != "Running Passed" {
				t.Fatalf("retried wakeup after discard failed: %+v", result)
			}
		})
	})
}

func TestClaudeCompletionWakeupDoesNotHijackActiveUserTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		auto := NewSteerID()
		_, finished, _ := startClaudeCompletion(t, []map[string]any{
			claudeReplyText("", "Working"),
			{"type": "command_lifecycle", "command_uuid": auto, "state": "started", "wakeup_source": "task_notification"},
			claudeReplyResult("", "Working"),
		})
		result := <-finished
		if result.err != nil || !result.reusable || result.result.Text != "Working" {
			t.Fatalf("wakeup lifecycle hijacked active user turn: %+v", result)
		}
	})
}

func TestClaudeCompletionForegroundSubagentMissingTerminalDoesNotDeadlock(t *testing.T) {
	for _, tc := range []struct {
		name    string
		frames  []map[string]any
		wantErr string
	}{
		{
			name: "tool-call-error-result",
			frames: []map[string]any{
				{"type": "assistant", "message": map[string]any{"content": []any{
					map[string]any{"type": "tool_use", "id": "call-1", "name": "Agent", "input": map[string]any{"description": "Inspect", "prompt": "check"}},
				}}},
				{"type": "system", "subtype": "task_started", "task_id": "child", "tool_use_id": "call-1", "task_type": "local_agent", "description": "Inspect"},
				{"type": "result", "subtype": "error_during_execution", "is_error": true, "error": "interrupted"},
			},
			wantErr: "interrupted",
		},
		{
			name: "explicit-foreground-task-started",
			frames: []map[string]any{
				{"type": "system", "subtype": "task_started", "task_id": "child", "task_type": "local_agent", "is_backgrounded": false, "description": "Inspect"},
				claudeReplyResult("", "Done"),
			},
		},
		{
			name: "snapshot-mode-empty-live",
			frames: []map[string]any{
				{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}},
				{"type": "system", "subtype": "task_started", "task_id": "child", "task_type": "local_agent", "description": "Inspect"},
				claudeReplyResult("", "Done"),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				t.Cleanup(cancel)
				p := &agentProcess{initialized: true, sessionID: NewSteerID(), permissionMode: chatmodel.DefaultPermissionMode("claude"), ctx: ctx,
					stdin: &approvalWriter{}, messages: make(chan map[string]any, 16), done: make(chan struct{}), queued: tc.frames}
				var lastStatus string
				result, err, reusable := p.runClaude(ctx, AgentRequest{Backend: "claude", Prompt: "Run"}, func(event AgentEvent) error {
					if event.Part != nil && event.Part.Native != nil && event.Part.Native.Task != nil {
						lastStatus = event.Part.Native.Status
					}
					return nil
				})
				if tc.wantErr != "" {
					if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
						t.Fatalf("expected error %q, got %v", tc.wantErr, err)
					}
				} else if err != nil || !reusable || result.Text != "Done" {
					t.Fatalf("unexpected completion result: %+v err=%v reusable=%v", result, err, reusable)
				}
				if lastStatus != "unknown" {
					t.Fatalf("missing-terminal foreground subagent status = %q, want unknown", lastStatus)
				}
			})
		})
	}
}

func TestClaudeCompletionMidTurnAbsorbedWithoutRead(t *testing.T) {
	for _, mode := range []string{
		"bg-bash-requesting",
		"bg-subagent-requesting",
		"between-tool-result-and-requesting",
		"legacy-next-assistant",
		"legacy-stream-message-start",
		"multiple-bg-absorbed",
	} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fgCall := claudeCompletionToolCall("fg-1", "Bash", map[string]any{"command": "echo ok"})
				fgCall["message"].(map[string]any)["id"] = "msg-fg"
				fgResult := claudeCompletionToolResult("fg-1")
				final := claudeReplyText("", "All done")
				final["message"].(map[string]any)["id"] = "msg-final"
				final["message"].(map[string]any)["stop_reason"] = "end_turn"

				frames := []map[string]any{}
				switch mode {
				case "bg-bash-requesting":
					frames = append(frames,
						map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": "bg1", "run_id": "1"}}},
						map[string]any{"type": "system", "subtype": "task_started", "task_id": "bg1", "run_id": "1", "task_type": "local_bash", "is_backgrounded": true},
						fgCall,
						map[string]any{"type": "system", "subtype": "task_notification", "task_id": "bg1", "run_id": "1", "status": "completed", "output_file": "/tasks/bg1.output"},
						map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}},
						fgResult,
						map[string]any{"type": "system", "subtype": "status", "status": "requesting"},
						final,
					)
				case "bg-subagent-requesting":
					spawn := claudeCompletionToolCall("spawn-1", "Agent", map[string]any{"description": "Inspect", "run_in_background": true})
					spawn["message"].(map[string]any)["id"] = "msg-spawn"
					spawnRes := claudeCompletionToolResult("spawn-1")
					spawnRes["tool_use_result"] = map[string]any{"isAsync": true, "status": "async_launched", "agentId": "sub1", "outputFile": "/tasks/sub1.output"}
					frames = append(frames,
						spawn,
						map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": "sub1", "run_id": "1"}}},
						map[string]any{"type": "system", "subtype": "task_started", "task_id": "sub1", "run_id": "1", "tool_use_id": "spawn-1", "task_type": "local_agent", "is_backgrounded": true},
						spawnRes,
						map[string]any{"type": "system", "subtype": "status", "status": "requesting"},
						fgCall,
						map[string]any{"type": "system", "subtype": "task_notification", "task_id": "sub1", "run_id": "1", "tool_use_id": "spawn-1", "status": "completed", "output_file": "/tasks/sub1.output"},
						map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}},
						fgResult,
						map[string]any{"type": "system", "subtype": "status", "status": "requesting"},
						final,
					)
				case "between-tool-result-and-requesting":
					frames = append(frames,
						map[string]any{"type": "system", "subtype": "task_started", "task_id": "bg1", "run_id": "1", "task_type": "local_bash", "is_backgrounded": true},
						fgCall,
						fgResult,
						map[string]any{"type": "system", "subtype": "task_notification", "task_id": "bg1", "run_id": "1", "status": "completed", "output_file": "/tasks/bg1.output"},
						map[string]any{"type": "system", "subtype": "status", "status": "requesting"},
						final,
					)
				case "legacy-next-assistant":
					frames = append(frames,
						map[string]any{"type": "system", "subtype": "task_started", "task_id": "bg1", "run_id": "1", "task_type": "local_bash", "is_backgrounded": true},
						fgCall,
						map[string]any{"type": "system", "subtype": "task_notification", "task_id": "bg1", "run_id": "1", "status": "completed", "output_file": "/tasks/bg1.output"},
						fgResult,
						final,
					)
				case "legacy-stream-message-start":
					frames = append(frames,
						map[string]any{"type": "system", "subtype": "task_started", "task_id": "bg1", "run_id": "1", "task_type": "local_bash", "is_backgrounded": true},
						fgCall,
						map[string]any{"type": "system", "subtype": "task_notification", "task_id": "bg1", "run_id": "1", "status": "completed", "output_file": "/tasks/bg1.output"},
						fgResult,
						map[string]any{"type": "stream_event", "event": map[string]any{"type": "message_start", "message": map[string]any{"id": "msg-final"}}},
						final,
					)
				case "multiple-bg-absorbed":
					frames = append(frames,
						map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{
							map[string]any{"task_id": "bg1", "run_id": "1"},
							map[string]any{"task_id": "bg2", "run_id": "1"},
						}},
						map[string]any{"type": "system", "subtype": "task_started", "task_id": "bg1", "run_id": "1", "task_type": "local_bash", "is_backgrounded": true},
						map[string]any{"type": "system", "subtype": "task_started", "task_id": "bg2", "run_id": "1", "task_type": "local_bash", "is_backgrounded": true},
						fgCall,
						map[string]any{"type": "system", "subtype": "task_notification", "task_id": "bg1", "run_id": "1", "status": "completed", "output_file": "/tasks/bg1.output"},
						map[string]any{"type": "system", "subtype": "task_notification", "task_id": "bg2", "run_id": "1", "status": "completed", "output_file": "/tasks/bg2.output"},
						map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}},
						fgResult,
						map[string]any{"type": "system", "subtype": "status", "status": "requesting"},
						final,
					)
				}
				p, finished, _ := startClaudeCompletion(t, frames)
				assertClaudeCompletionPending(t, finished)
				var input map[string]any
				if err := json.Unmarshal(p.stdin.(*approvalWriter).Bytes(), &input); err != nil {
					t.Fatal(err)
				}
				p.messages <- claudeReplyResult(stringValue(input["uuid"]), "All done")
				synctest.Wait()
				select {
				case res := <-finished:
					if res.err != nil || !res.reusable || res.result.Text != "All done" {
						t.Fatalf("mid-turn absorbed notification did not settle cleanly: %+v", res)
					}
				default:
					t.Fatal("mid-turn absorbed notification left session hanging waiting for an automatic follow-up")
				}
			})
		})
	}
}

func TestClaudeCompletionLateNotificationAfterRequestingWaitsForFollowup(t *testing.T) {
	t.Run("one-absorbed-one-late", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fgCall := claudeCompletionToolCall("fg-1", "Bash", map[string]any{"command": "echo ok"})
			fgCall["message"].(map[string]any)["id"] = "msg-fg"
			final := claudeReplyText("", "Main done")
			final["message"].(map[string]any)["id"] = "msg-final"
			final["message"].(map[string]any)["stop_reason"] = "end_turn"
			p, finished, _ := startClaudeCompletion(t, []map[string]any{
				map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{
					map[string]any{"task_id": "bg1", "run_id": "1"},
					map[string]any{"task_id": "bg2", "run_id": "1"},
				}},
				map[string]any{"type": "system", "subtype": "task_started", "task_id": "bg1", "run_id": "1", "task_type": "local_bash", "is_backgrounded": true},
				map[string]any{"type": "system", "subtype": "task_started", "task_id": "bg2", "run_id": "1", "task_type": "local_bash", "is_backgrounded": true},
				fgCall,
				map[string]any{"type": "system", "subtype": "task_notification", "task_id": "bg1", "run_id": "1", "status": "completed"},
				map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": "bg2", "run_id": "1"}}},
				claudeCompletionToolResult("fg-1"),
				map[string]any{"type": "system", "subtype": "status", "status": "requesting"},
				// bg2 finishes AFTER requesting (during final API call) so it must trigger a follow-up.
				map[string]any{"type": "system", "subtype": "task_notification", "task_id": "bg2", "run_id": "1", "status": "completed"},
				map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}},
				final,
			})
			var input map[string]any
			if err := json.Unmarshal(p.stdin.(*approvalWriter).Bytes(), &input); err != nil {
				t.Fatal(err)
			}
			p.messages <- claudeReplyResult(stringValue(input["uuid"]), "Main done")
			synctest.Wait()
			assertClaudeCompletionPending(t, finished)
			auto := NewSteerID()
			p.messages <- claudeReplyText(auto, " Second done")
			p.messages <- claudeReplyResult(auto, " Second done")
			res := <-finished
			if res.err != nil || !res.reusable || res.result.Text != "Main done Second done" {
				t.Fatalf("late notification after requesting lost its follow-up: %+v", res)
			}
		})
	})

	t.Run("same-message-chunk-does-not-absorb", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fgCall := claudeCompletionToolCall("fg-1", "Bash", map[string]any{"command": "echo ok"})
			fgCall["message"].(map[string]any)["id"] = "msg-same"
			sameChunk := claudeReplyText("", "Partial")
			sameChunk["message"].(map[string]any)["id"] = "msg-same"
			p, finished, _ := startClaudeCompletion(t, []map[string]any{
				map[string]any{"type": "system", "subtype": "task_started", "task_id": "bg1", "run_id": "1", "task_type": "local_bash", "is_backgrounded": true},
				fgCall,
				map[string]any{"type": "system", "subtype": "task_notification", "task_id": "bg1", "run_id": "1", "status": "completed"},
				claudeCompletionToolResult("fg-1"),
				sameChunk,
			})
			var input map[string]any
			if err := json.Unmarshal(p.stdin.(*approvalWriter).Bytes(), &input); err != nil {
				t.Fatal(err)
			}
			p.messages <- claudeReplyResult(stringValue(input["uuid"]), "Partial")
			synctest.Wait()
			assertClaudeCompletionPending(t, finished)
			auto := NewSteerID()
			p.messages <- claudeReplyText(auto, " Follow-up")
			p.messages <- claudeReplyResult(auto, " Follow-up")
			res := <-finished
			if res.err != nil || !res.reusable || res.result.Text != "Partial Follow-up" {
				t.Fatalf("same-message chunk prematurely absorbed notification: %+v", res)
			}
		})
	})

	t.Run("approval-replay-preserves-requesting-order", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			release := make(chan struct{})
			fgCall := claudeCompletionToolCall("fg-1", "Bash", map[string]any{"command": "echo ok"})
			fgCall["message"].(map[string]any)["id"] = "msg-fg"
			p := &agentProcess{initialized: true, sessionID: NewSteerID(), permissionMode: chatmodel.DefaultPermissionMode("claude"), ctx: ctx,
				stdin: &approvalWriter{}, messages: make(chan map[string]any, 16), done: make(chan struct{}), queued: []map[string]any{
					{"type": "system", "subtype": "task_started", "task_id": "shell", "run_id": "1", "task_type": "local_bash", "is_backgrounded": true},
					fgCall,
					{"type": "control_request", "request_id": "permission", "parent_tool_use_id": "spawn-child", "request": map[string]any{
						"subtype": "can_use_tool", "tool_name": "Bash", "tool_use_id": "child-command", "agent_id": "child", "input": map[string]any{"command": "go version"},
					}},
				}}
			finished := make(chan claudeCompletionResult, 1)
			go func() {
				res, err, reusable := p.runClaude(ctx, AgentRequest{Backend: "claude", Prompt: "Run", Approve: func(ctx context.Context, _ chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
					select {
					case <-release:
						return chatmodel.ApprovalResponse{Decision: "deny"}, nil
					case <-ctx.Done():
						return chatmodel.ApprovalResponse{}, ctx.Err()
					}
				}}, func(AgentEvent) error { return nil })
				finished <- claudeCompletionResult{res, err, reusable}
			}()
			synctest.Wait()
			// Tool result and requesting arrive BEFORE task_notification while approval blocks.
			p.messages <- claudeCompletionToolResult("fg-1")
			p.messages <- map[string]any{"type": "system", "subtype": "status", "status": "requesting"}
			p.messages <- map[string]any{"type": "system", "subtype": "task_notification", "task_id": "shell", "run_id": "1", "status": "completed"}
			final := claudeReplyText("", "Main")
			final["message"].(map[string]any)["id"] = "msg-final"
			p.messages <- final
			p.messages <- claudeReplyResult("", "Main")
			synctest.Wait()
			close(release)
			synctest.Wait()
			assertClaudeCompletionPending(t, finished)
			auto := NewSteerID()
			p.messages <- claudeReplyText(auto, " Follow-up")
			p.messages <- claudeReplyResult(auto, " Follow-up")
			res := <-finished
			if res.err != nil || !res.reusable || res.result.Text != "Main Follow-up" {
				t.Fatalf("approval replay misordered requesting vs task_notification: %+v", res)
			}
		})
	})
}

func TestClaudeCompletionMidTurnAbsorbedInSteerAndAutomaticTurns(t *testing.T) {
	t.Run("steer-turn-absorbs-mid-turn", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p, finished, _ := startClaudeCompletion(t, []map[string]any{
				map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": "bg1", "run_id": "1"}}},
				map[string]any{"type": "system", "subtype": "task_started", "task_id": "bg1", "run_id": "1", "task_type": "local_bash", "is_backgrounded": true},
			})
			var input map[string]any
			if err := json.Unmarshal(p.stdin.(*approvalWriter).Bytes(), &input); err != nil {
				t.Fatal(err)
			}
			mainID := stringValue(input["uuid"])
			p.messages <- claudeReplyText(mainID, "Started")
			p.messages <- claudeReplyResult(mainID, "Started")
			synctest.Wait()
			assertClaudeCompletionPending(t, finished)

			steerID := NewSteerID()
			if err := p.steerClaude(steerID, AgentRequest{Prompt: "Check something"}); err != nil {
				t.Fatal(err)
			}
			p.messages <- claudeCommandState(steerID, "started")
			fgCall := claudeCompletionToolCall("fg-steer", "Bash", map[string]any{"command": "echo hi"})
			fgCall["user_message_uuid"] = steerID
			fgCall["message"].(map[string]any)["id"] = "msg-steer-1"
			p.messages <- fgCall
			p.messages <- map[string]any{"type": "system", "subtype": "task_notification", "task_id": "bg1", "run_id": "1", "status": "completed"}
			p.messages <- map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}}
			p.messages <- claudeCompletionToolResult("fg-steer")
			p.messages <- map[string]any{"type": "system", "subtype": "status", "status": "requesting", "user_message_uuids": []any{steerID}}
			steerAnswer := claudeReplyText(steerID, " Steered done")
			steerAnswer["message"].(map[string]any)["id"] = "msg-steer-2"
			p.messages <- steerAnswer
			p.messages <- claudeReplyResult(steerID, " Steered done")
			synctest.Wait()
			select {
			case res := <-finished:
				if res.err != nil || !res.reusable || res.result.Text != "Started Steered done" {
					t.Fatalf("steer turn mid-turn absorption failed: %+v", res)
				}
			default:
				t.Fatal("steer turn mid-turn absorption left session hanging")
			}
		})
	})

	t.Run("automatic-turn-absorbs-second-task", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p, finished, _ := startClaudeCompletion(t, []map[string]any{
				map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{
					map[string]any{"task_id": "bg1", "run_id": "1"},
					map[string]any{"task_id": "bg2", "run_id": "1"},
				}},
				map[string]any{"type": "system", "subtype": "task_started", "task_id": "bg1", "run_id": "1", "task_type": "local_bash", "is_backgrounded": true},
				map[string]any{"type": "system", "subtype": "task_started", "task_id": "bg2", "run_id": "1", "task_type": "local_bash", "is_backgrounded": true},
			})
			var input map[string]any
			if err := json.Unmarshal(p.stdin.(*approvalWriter).Bytes(), &input); err != nil {
				t.Fatal(err)
			}
			mainID := stringValue(input["uuid"])
			p.messages <- claudeReplyText(mainID, "Started")
			p.messages <- claudeReplyResult(mainID, "Started")
			synctest.Wait()
			assertClaudeCompletionPending(t, finished)

			p.messages <- map[string]any{"type": "system", "subtype": "task_notification", "task_id": "bg1", "run_id": "1", "status": "completed"}
			p.messages <- map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": "bg2", "run_id": "1"}}}
			autoID := NewSteerID()
			fgCall := claudeCompletionToolCall("fg-auto", "Bash", map[string]any{"command": "echo check"})
			fgCall["user_message_uuid"] = autoID
			fgCall["message"].(map[string]any)["id"] = "msg-auto-1"
			p.messages <- fgCall
			// bg2 completes during the automatic turn's foreground tool.
			p.messages <- map[string]any{"type": "system", "subtype": "task_notification", "task_id": "bg2", "run_id": "1", "status": "completed"}
			p.messages <- map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}}
			p.messages <- claudeCompletionToolResult("fg-auto")
			p.messages <- map[string]any{"type": "system", "subtype": "status", "status": "requesting"}
			autoAnswer := claudeReplyText(autoID, " Both done")
			autoAnswer["message"].(map[string]any)["id"] = "msg-auto-2"
			p.messages <- autoAnswer
			p.messages <- claudeReplyResult(autoID, " Both done")
			synctest.Wait()
			select {
			case res := <-finished:
				if res.err != nil || !res.reusable || res.result.Text != "Started Both done" {
					t.Fatalf("automatic turn mid-turn absorption failed: %+v", res)
				}
			default:
				t.Fatal("automatic turn mid-turn absorption left session hanging")
			}
		})
	})
}

func TestClaudeCompletionSnakeCaseToolUseResult(t *testing.T) {
	t.Run("task-output", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			read := claudeCompletionToolResult("poll")
			read["tool_use_result"] = map[string]any{
				"retrieval_status": "success",
				"task":             map[string]any{"task_id": "shell", "run_id": "1", "status": "completed"},
			}
			p, finished, _ := startClaudeCompletion(t, []map[string]any{
				{"type": "system", "subtype": "task_started", "task_id": "shell", "run_id": "1", "task_type": "local_bash", "is_backgrounded": true},
				{"type": "system", "subtype": "task_notification", "task_id": "shell", "run_id": "1", "status": "completed"},
				claudeCompletionToolCall("poll", "TaskOutput", map[string]any{"task_id": "shell"}),
				read,
				claudeReplyResult("", "Done"),
			})
			_ = p
			select {
			case res := <-finished:
				if res.err != nil || !res.reusable || res.result.Text != "Done" {
					t.Fatalf("snake_case tool_use_result did not settle TaskOutput: %+v", res)
				}
			default:
				t.Fatal("snake_case tool_use_result left TaskOutput pending")
			}
		})
	})

	t.Run("background-output-path-fallback", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			launchRes := claudeCompletionToolResult("launch")
			launchRes["tool_use_result"] = map[string]any{
				"backgroundTaskId":     "shell",
				"backgroundOutputPath": "/tasks/shell.output",
			}
			p, finished, _ := startClaudeCompletion(t, []map[string]any{
				claudeCompletionToolCall("launch", "Bash", map[string]any{"command": "sleep 1", "run_in_background": true}),
				{"type": "system", "subtype": "task_started", "task_id": "shell", "run_id": "1", "task_type": "local_bash", "is_backgrounded": true},
				launchRes,
				// task_notification omits output_file; Read matches via backgroundOutputPath captured from tool_use_result.
				{"type": "system", "subtype": "task_notification", "task_id": "shell", "run_id": "1", "status": "completed"},
				claudeCompletionToolCall("read", "Read", map[string]any{"file_path": "/tasks/shell.output"}),
				claudeCompletionToolResult("read"),
				claudeReplyResult("", "Done"),
			})
			_ = p
			select {
			case res := <-finished:
				if res.err != nil || !res.reusable || res.result.Text != "Done" {
					t.Fatalf("backgroundOutputPath from tool_use_result did not settle Read: %+v", res)
				}
			default:
				t.Fatal("backgroundOutputPath from tool_use_result left Read pending")
			}
		})
	})

	t.Run("async-agent-metadata", func(t *testing.T) {
		var tasks claudeTasks
		var last *chatmodel.Part
		emit := func(event AgentEvent) error {
			if event.Part != nil && event.Part.Native != nil {
				copy := *event.Part
				last = &copy
			}
			return nil
		}
		if handled, err := tasks.call(map[string]any{"id": "spawn-1", "name": "Agent", "input": map[string]any{"description": "Inspect"}}, "", emit); !handled || err != nil {
			t.Fatalf("tasks.call failed: handled=%v err=%v", handled, err)
		}
		record := claudeCompletionToolResult("spawn-1")
		record["tool_use_result"] = map[string]any{
			"isAsync":         true,
			"status":          "async_launched",
			"agentId":         "agent-42",
			"totalDurationMs": float64(150),
		}
		item := record["message"].(map[string]any)["content"].([]any)[0].(map[string]any)
		if handled, err := tasks.result(item, record, emit); !handled || err != nil {
			t.Fatalf("tasks.result failed: handled=%v err=%v", handled, err)
		}
		if last == nil || last.Native == nil || last.Native.Task == nil || !last.Native.Task.Background || last.Native.Task.ID != "agent-42" || last.Native.Status != chatmodel.ToolRunning || last.Native.DurationMs != 150 {
			t.Fatalf("snake_case tool_use_result did not update async agent metadata: %+v", last)
		}
	})
}
