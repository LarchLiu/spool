package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	chatmodel "spool/internal/model"
)

func TestClaudeBackgroundWorkKeepsProcessAndFollowupAlive(t *testing.T) {
	for _, prompt := range []string{"background-live", "background-live edges-only", "background-live local_agent", "background-live monitor_mcp", "background-live monitor_ws", "background-live mcp_task", "background-live local_workflow"} {
		t.Run(prompt, func(t *testing.T) {
			request := newAgentFixture(t, chatmodel.BackendClaude)
			request.Prompt = prompt
			runner := newTestRunner(t)
			runner.SetIdleTimeout(time.Minute)
			result, events := runFixture(t, runner, request)
			if result.Text != "Watching release Release passed" {
				t.Fatalf("background followup lost: %+v", result)
			}
			for _, event := range events {
				if !strings.Contains(prompt, "local_agent") && event.Part != nil && event.Part.Native != nil && event.Part.Native.Task != nil {
					t.Fatal("shell task shown as subagent", event)
				}
			}
			request.NativeSessionID, request.Prompt = result.SessionID, "next message"
			result, _ = runFixture(t, runner, request)
			if result.Text != "Hello world" || fixtureCount(t, request, "spawn") != 1 {
				t.Fatal("next message lost or process was reclaimed while working", result)
			}
		})
	}
}

func TestClaudeBackgroundWaitCanBeStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		p := &agentProcess{initialized: true, sessionID: NewSteerID(), permissionMode: chatmodel.DefaultPermissionMode("claude"), ctx: t.Context(), stdin: &approvalWriter{}, messages: make(chan map[string]any)}
		p.queued = []map[string]any{claudeWatchSnapshot(true), claudeReplyResult("", "Watching release")}
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			result, err, reusable := p.runClaude(ctx, AgentRequest{Backend: "claude", Prompt: "Watch release"}, func(AgentEvent) error { return nil })
			if !errors.Is(err, context.Canceled) || result.Text != "Watching release" || reusable {
				t.Errorf("background work could not be stopped: %+v reusable=%v err=%v", result, reusable, err)
			}
		}()
		synctest.Wait()
		if len(p.queued) != 0 {
			t.Fatal("main result was not read before cancellation")
		}
		select {
		case <-finished:
			t.Fatal("request ended before cancellation")
		default:
		}
		cancel()
		<-finished
	})
}

func TestClaudeResumeIgnoresOrphanResultAndRemainsConversational(t *testing.T) {
	request := newAgentFixture(t, chatmodel.BackendClaude)
	request.NativeSessionID, request.Prompt = NewSteerID(), "resume-background"
	runner := newTestRunner(t)
	result, _ := runFixture(t, runner, request)
	if result.Text != "Conversation resumed" || result.SessionID != request.NativeSessionID {
		t.Fatalf("resume ended on an orphaned task's result: %+v", result)
	}
	request.Prompt = "next message"
	result, _ = runFixture(t, runner, request)
	if result.Text != "Hello world" || fixtureCount(t, request, "spawn") != 1 {
		t.Fatal("resumed process did not accept the next message", result)
	}
}

func TestClaudeResumeStillReportsEmptyReplyToCurrentMessage(t *testing.T) {
	request := newAgentFixture(t, chatmodel.BackendClaude)
	request.NativeSessionID, request.Prompt = NewSteerID(), "resume-background empty-reply"
	runner := newTestRunner(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := runner.Run(ctx, request, nil)
	if err == nil || !strings.Contains(err.Error(), "finished without an assistant message") {
		t.Fatalf("current message's empty result was swallowed: %v", err)
	}
	request.Prompt = "next message"
	result, _ := runFixture(t, runner, request)
	if result.Text != "Hello world" {
		t.Fatal("empty reply broke later conversation", result)
	}
}

func TestClaudeBackgroundSnapshotOwnsMembership(t *testing.T) {
	var tasks claudeTasks
	emit := func(AgentEvent) error { return nil }
	system := func(event map[string]any) {
		t.Helper()
		if _, err := tasks.system(event, emit); err != nil {
			t.Fatal(err)
		}
	}
	system(map[string]any{"subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": "monitor", "task_type": "local_bash"}}})
	system(map[string]any{"subtype": "task_notification", "task_id": "monitor", "status": "completed"})
	if !tasks.running() {
		t.Fatal("terminal edge overrode the live snapshot")
	}
	system(map[string]any{"subtype": "background_tasks_changed", "tasks": []any{}})
	system(map[string]any{"subtype": "task_started", "task_id": "monitor", "task_type": "local_bash"})
	if tasks.running() {
		t.Fatal("late start revived work absent from the snapshot")
	}
	system(map[string]any{"subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": "cloud", "off_host": true}}})
	if tasks.running() {
		t.Fatal("off-host work held the local process open")
	}
}

func TestClaudeBackgroundSnapshotRetiresSubagentWithMissingBookend(t *testing.T) {
	var tasks claudeTasks
	emit := func(AgentEvent) error { return nil }
	for _, event := range []map[string]any{
		{"subtype": "task_started", "task_id": "child", "task_type": "local_agent"},
		{"subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": "child", "task_type": "local_agent"}}},
		{"subtype": "background_tasks_changed", "tasks": []any{}},
	} {
		if _, err := tasks.system(event, emit); err != nil {
			t.Fatal(err)
		}
	}
	if tasks.running() {
		t.Fatal("missing terminal edge held the request open after an empty snapshot")
	}
	var outcome string
	if err := tasks.abandon(func(event AgentEvent) error {
		outcome = event.Part.Native.Status
		return nil
	}); err != nil || outcome != "unknown" {
		t.Fatalf("missing task outcome invented: status=%q err=%v", outcome, err)
	}
}

func TestClaudeQuietMonitorOutlivesSubagentSilenceLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		p := &agentProcess{initialized: true, sessionID: NewSteerID(), permissionMode: chatmodel.DefaultPermissionMode("claude"), ctx: ctx, stdin: &approvalWriter{}, messages: make(chan map[string]any)}
		p.queued = []map[string]any{
			{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": "monitor", "task_type": "local_bash"}}},
			{"type": "result", "subtype": "success", "result": "Watching"},
		}
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			result, err, reusable := p.runClaude(ctx, AgentRequest{Backend: "claude", Prompt: "Watch release"}, func(AgentEvent) error { return nil })
			if err != nil || !reusable || result.Text != "Watching Release passed" {
				t.Errorf("quiet monitor lost: %+v reusable=%v err=%v", result, reusable, err)
			}
		}()
		synctest.Wait()
		time.Sleep(claudeTaskSilence + time.Minute)
		select {
		case <-finished:
			t.Fatal("monitor was abandoned while still in the native snapshot")
		default:
		}
		p.messages <- map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}}
		p.messages <- map[string]any{"type": "result", "subtype": "success", "result": " Release passed"}
		<-finished
	})
}

func TestClaudeBackgroundWaitStillAcceptsUserMessages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		p := &agentProcess{initialized: true, sessionID: NewSteerID(), permissionMode: chatmodel.DefaultPermissionMode("claude"), ctx: ctx, stdin: &approvalWriter{}, messages: make(chan map[string]any)}
		p.queued = []map[string]any{
			{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": "monitor", "task_type": "local_bash"}}},
			{"type": "result", "subtype": "success", "result": "Watching"},
		}
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			result, err, reusable := p.runClaude(ctx, AgentRequest{Backend: "claude", Prompt: "Watch release"}, func(AgentEvent) error { return nil })
			if err != nil || !reusable || result.Text != "Watching New answer" || result.Steered != 1 {
				t.Errorf("background user message lost: %+v reusable=%v err=%v", result, reusable, err)
			}
		}()
		synctest.Wait()
		id := NewSteerID()
		if err := p.steerClaude(id, AgentRequest{Prompt: "Continue talking while release runs"}); err != nil {
			t.Fatalf("background wait rejected user input: %v", err)
		}
		p.messages <- map[string]any{"type": "command_lifecycle", "command_uuid": id, "state": "started"}
		p.messages <- map[string]any{"type": "result", "subtype": "success", "user_message_uuid": id, "result": " New answer"}
		synctest.Wait()
		select {
		case <-finished:
			t.Fatal("reply to new input abandoned background work")
		default:
		}
		p.messages <- map[string]any{"type": "system", "subtype": "task_notification", "task_id": "monitor", "status": "completed", "skip_transcript": true}
		p.messages <- map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{}}
		<-finished
		if err := p.steerClaude(NewSteerID(), AgentRequest{Prompt: "Next turn"}); !errors.Is(err, ErrNoActiveTurn) {
			t.Fatalf("finished request kept accepting input: %v", err)
		}
	})
}

func TestClaudeAmbientMonitorDoesNotKeepRequestOpen(t *testing.T) {
	entry := map[string]any{"task_id": "watch", "task_type": "monitor_ws", "ambient": true}
	for _, frame := range []map[string]any{
		{"subtype": "background_tasks_changed", "tasks": []any{entry}},
		{"subtype": "task_started", "task_id": "watch", "task_type": "monitor_ws", "ambient": true},
	} {
		var tasks claudeTasks
		if _, err := tasks.system(frame, func(AgentEvent) error { return nil }); err != nil || tasks.running() {
			t.Fatalf("ambient watch held the request open: frame=%v err=%v", frame, err)
		}
	}
}

func TestClaudeBackgroundEdgeTracksOnlyBackgroundWork(t *testing.T) {
	var tasks claudeTasks
	apply := func(frame map[string]any, running bool) {
		t.Helper()
		frame["task_id"] = "shell"
		if _, err := tasks.system(frame, func(AgentEvent) error { return nil }); err != nil || tasks.running() != running {
			t.Fatalf("unexpected work membership: frame=%v running=%v err=%v", frame, tasks.running(), err)
		}
	}
	apply(map[string]any{"subtype": "task_started", "task_type": "local_bash", "is_backgrounded": false}, false)
	apply(map[string]any{"subtype": "task_updated", "patch": map[string]any{"is_backgrounded": true}}, true)
	apply(map[string]any{"subtype": "task_updated", "patch": map[string]any{"status": "completed"}}, false)
}
