package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	chatmodel "spool/internal/model"
)

type claudeTestWriter func(map[string]any)

func (w claudeTestWriter) Write(data []byte) (int, error) {
	var frame map[string]any
	if err := json.Unmarshal(data, &frame); err != nil {
		return 0, err
	}
	w(frame)
	return len(data), nil
}

func (w claudeTestWriter) Close() error { return nil }

func claudeWatchSnapshot(live bool) map[string]any {
	entries := []any{}
	if live {
		entries = append(entries, map[string]any{"task_id": "watch", "task_type": "monitor_mcp"})
	}
	return map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": entries}
}

func claudeWatchEnded() map[string]any {
	return map[string]any{"type": "system", "subtype": "task_notification", "task_id": "watch", "status": "completed"}
}

func claudeReplyResult(id, text string) map[string]any {
	return map[string]any{"type": "result", "subtype": "success", "user_message_uuid": id, "result": text}
}

func claudeReplyError(id string) map[string]any {
	return map[string]any{"type": "result", "subtype": "error_during_execution", "user_message_uuid": id, "error": "provider failure details"}
}

func claudeReplyText(id, text string) map[string]any {
	return map[string]any{"type": "assistant", "user_message_uuid": id, "message": map[string]any{
		"id": NewSteerID(), "content": []any{map[string]any{"type": "text", "text": text}},
	}}
}

func claudeCommandState(id, state string) map[string]any {
	return map[string]any{"type": "command_lifecycle", "command_uuid": id, "state": state}
}

func TestClaudeTurnBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name    string
		frames  func(main, other string) []map[string]any
		want    string
		wantErr string
		steer   bool
		command bool
	}{
		{name: "named automatic follow-up", want: "Main Follow-up", frames: func(main, auto string) []map[string]any {
			return []map[string]any{claudeWatchSnapshot(true), claudeReplyResult(main, "Main"), claudeWatchEnded(), claudeWatchSnapshot(false),
				claudeReplyText(auto, " Follow-up"), claudeReplyResult(auto, " Follow-up")}
		}},
		{name: "scheduler start and result without text frames", want: "Main Follow-up", frames: func(main, auto string) []map[string]any {
			start := claudeCommandState(auto, "started")
			start["wakeup_source"] = "schedule_wakeup"
			return []map[string]any{claudeWatchSnapshot(true), claudeReplyResult(main, "Main"), start, claudeWatchSnapshot(false), claudeReplyResult(auto, " Follow-up")}
		}},
		{name: "notification before main result", want: "Main Follow-up", frames: func(main, auto string) []map[string]any {
			return []map[string]any{claudeWatchSnapshot(true), claudeWatchEnded(), claudeWatchSnapshot(false), claudeReplyResult(main, "Main"),
				claudeReplyText("", " Follow-up"), claudeReplyResult("", " Follow-up")}
		}},
		{name: "idle frame ends follow-up grace", want: "Main", frames: func(main, _ string) []map[string]any {
			return []map[string]any{claudeWatchSnapshot(true), claudeWatchEnded(), claudeWatchSnapshot(false), claudeReplyResult(main, "Main"),
				{"type": "system", "subtype": "session_state_changed", "state": "idle"}}
		}},
		{name: "steering before original", steer: true, want: "Steer Main", frames: func(main, steer string) []map[string]any {
			return []map[string]any{claudeCommandState(main, "queued"), claudeCommandState(steer, "started"), claudeReplyResult(steer, "Steer"),
				claudeCommandState(main, "started"), claudeReplyResult(main, " Main")}
		}},
		{name: "batched steering and original", steer: true, want: "Main and steer", frames: func(main, steer string) []map[string]any {
			result := claudeReplyResult(steer, "Main and steer")
			result["user_message_uuids"] = []any{main, steer}
			return []map[string]any{claudeCommandState(main, "queued"), result}
		}},
		{name: "legacy empty local command on a reused process", command: true, want: "Command completed.", frames: func(_, _ string) []map[string]any {
			r := claudeReplyResult("", "")
			r["num_turns"] = float64(0)
			return []map[string]any{r}
		}},
		{name: "legacy empty reply on a reused process", wantErr: "finished without an assistant message", frames: func(_, _ string) []map[string]any {
			r := claudeReplyResult("", "")
			r["num_turns"] = float64(0)
			return []map[string]any{r}
		}},
		{name: "steering error with a live monitor", steer: true, want: "Main Follow-up", wantErr: "provider failure details", frames: func(main, steer string) []map[string]any {
			return []map[string]any{claudeWatchSnapshot(true), claudeReplyResult(main, "Main"), claudeCommandState(steer, "started"), claudeReplyError(steer),
				claudeWatchEnded(), claudeWatchSnapshot(false), claudeReplyResult("", " Follow-up")}
		}},
		{name: "cancelled started input keeps the provider error", wantErr: "provider failure details", frames: func(main, _ string) []map[string]any {
			return []map[string]any{claudeCommandState(main, "started"), claudeCommandState(main, "cancelled"), claudeReplyError(main)}
		}},
		{name: "result-only follow-up repeats the same reply", want: "DoneDone", frames: func(main, _ string) []map[string]any {
			return []map[string]any{claudeWatchSnapshot(true), claudeReplyResult(main, "Done"), claudeWatchEnded(), claudeWatchSnapshot(false), claudeReplyResult("", "Done")}
		}},
		{name: "older streamed answer does not leak into the new one", want: "Main", frames: func(main, previous string) []map[string]any {
			return []map[string]any{claudeCommandState(main, "queued"),
				{"type": "stream_event", "user_message_uuid": previous, "event": map[string]any{"type": "message_start"}},
				{"type": "stream_event", "event": map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "text_delta", "text": "Old delta"}}},
				claudeReplyText(previous, "Old reply"), claudeReplyResult(previous, "Old reply"), claudeCommandState(main, "started"),
				claudeReplyText(main, "Main"), claudeReplyResult(main, "Main")}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				nativeID, other := NewSteerID(), NewSteerID()
				p := &agentProcess{initialized: true, sessionID: nativeID, permissionMode: chatmodel.DefaultPermissionMode("claude"), ctx: ctx, messages: make(chan map[string]any, 1)}
				request := AgentRequest{Backend: "claude", NativeSessionID: nativeID, Prompt: "Watch release"}
				if tc.command {
					request.Prompt = "/model"
					p.claudeCommands = []chatmodel.SlashCommand{{Name: "model", Kind: "control"}}
				}
				if tc.steer {
					p.model = "fixture"
				}
				p.stdin = claudeTestWriter(func(frame map[string]any) {
					if frame["type"] == "control_request" {
						p.messages <- map[string]any{"type": "control_response", "response": map[string]any{"request_id": frame["request_id"], "subtype": "success"}}
					} else if id := stringValue(frame["uuid"]); id != other {
						p.queued = tc.frames(id, other)
					}
				})
				sent, distinct := false, map[string]bool{}
				start := time.Now()
				result, err, reusable := p.runClaude(ctx, request, func(event AgentEvent) error {
					if tc.steer && !sent && event.Type == "model" {
						sent = true
						return p.steerClaude(other, AgentRequest{Prompt: "Steer"})
					}
					if event.Type == "delta" {
						distinct[event.Part.ID] = true
					}
					return nil
				})
				if !reusable || result.Text != tc.want || len(p.queued) != 0 || (tc.wantErr == "" && err != nil) || (tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr))) {
					t.Fatalf("result=%+v err=%v reusable=%v unread=%d; want text=%q err=%q", result, err, reusable, len(p.queued), tc.want, tc.wantErr)
				}
				if tc.name == "result-only follow-up repeats the same reply" && len(distinct) != 2 {
					t.Fatalf("two native turns shared one message: %v", distinct)
				}
				if tc.name == "idle frame ends follow-up grace" && time.Since(start) != 0 {
					t.Fatalf("idle frame did not end the grace period: %v", time.Since(start))
				}
			})
		})
	}
}

func TestClaudeLegacyBackgroundWaitIsBounded(t *testing.T) {
	for _, background := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*claudeTaskSilence)
			defer cancel()
			p := &agentProcess{initialized: true, sessionID: NewSteerID(), permissionMode: chatmodel.DefaultPermissionMode("claude"), ctx: ctx, stdin: &approvalWriter{}, messages: make(chan map[string]any)}
			p.queued = []map[string]any{
				{"type": "system", "subtype": "task_started", "task_id": "shell", "task_type": "local_bash", "is_backgrounded": background},
				claudeReplyResult("", "Main"),
			}
			start := time.Now()
			result, err, reusable := p.runClaude(ctx, AgentRequest{Backend: "claude", Prompt: "Run command"}, func(AgentEvent) error { return nil })
			want := time.Duration(0)
			if background {
				want = claudeTaskSilence
			}
			if err != nil || !reusable || result.Text != "Main" || time.Since(start) != want {
				t.Fatalf("background=%v result=%+v reusable=%v err=%v elapsed=%v want=%v", background, result, reusable, err, time.Since(start), want)
			}
		})
	}
}

func TestClaudeTaskSnapshotAndPatchesPublishCardChanges(t *testing.T) {
	var tasks claudeTasks
	var parts []chatmodel.Part
	apply := func(frame map[string]any) {
		t.Helper()
		if _, err := tasks.system(frame, func(event AgentEvent) error {
			parts = append(parts, *event.Part)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	latest := func() chatmodel.Part { return parts[len(parts)-1] }
	apply(map[string]any{"subtype": "task_started", "task_id": "child", "task_type": "local_agent", "run_id": "1", "is_backgrounded": false})
	first := latest()
	apply(map[string]any{"subtype": "task_updated", "task_id": "child", "run_id": "1", "patch": map[string]any{"status": "failed"}})
	if latest().Native.Status != chatmodel.ToolFailed || tasks.running() {
		t.Fatalf("terminal patch did not settle the task: %+v", latest().Native)
	}
	apply(map[string]any{"subtype": "task_notification", "task_id": "child", "run_id": "1", "status": "failed", "summary": "Detailed report"})
	if latest().Native.Task.Summary != "Detailed report" {
		t.Fatalf("terminal patch prevented the report: %+v", latest().Native.Task)
	}
	apply(map[string]any{"subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": "child", "run_id": "2"}}})
	if p := latest(); p.ID != first.ID || p.Native.Status != chatmodel.ToolRunning || !p.Native.Task.Background || p.Native.Task.Summary != "" {
		t.Fatalf("resumed task did not reset the existing card: %+v", p.Native)
	}
	before := len(parts)
	apply(map[string]any{"subtype": "task_notification", "task_id": "child", "run_id": "1", "status": "failed", "summary": "Late old report"})
	if len(parts) != before {
		t.Fatal("an old run overwrote the active card")
	}
	apply(map[string]any{"subtype": "task_started", "task_id": "second", "task_type": "local_agent", "run_id": "1", "is_backgrounded": false})
	apply(map[string]any{"subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": "second", "run_id": "1"}}})
	if p := latest(); p.Native.Task.ID != "second" || !p.Native.Task.Background {
		t.Fatalf("snapshot did not publish the foreground-to-background transition: %+v", p.Native)
	}
}

func TestClaudeStreamDeltaDoesNotLoseInputBoundaryDuringApproval(t *testing.T) {
	before := map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "text_delta", "text": "old"}}}
	after := map[string]any{"type": "stream_event", "user_message_uuid": "new-input", "event": map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "text_delta", "text": "new"}}}
	if foldQueuedDelta(before, after) {
		t.Fatal("approval queue folded away an input UUID")
	}
}
