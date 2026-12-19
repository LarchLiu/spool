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
