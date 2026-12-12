package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func releaseACPBackground(t *testing.T, request AgentRequest) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(request.WorkingDirectory, "acp-background-release"), []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestACPRunnerSubagentsParentResponseAndReuse(t *testing.T) {
	request, profile := acpFixture(t)
	request.Prompt = "subagents"
	runner := acpTestRunner(t, profile)
	log := &acpObservedLog{}
	started := make(chan struct{})
	var once sync.Once
	if err := runner.SetChatHooks(request.ChatID, ACPChatHooks{OnEvent: func(ctx context.Context, e ACPChatEvent) error {
		_ = log.emit(ctx, e)
		if e.SessionID == "child" {
			once.Do(func() { close(started) })
		}
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	approved := 0
	request.Approve = func(_ context.Context, a chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		approved++
		if !strings.HasPrefix(a.Title, "Worker:") {
			t.Error(a)
		}
		return chatmodel.ApprovalResponse{Decision: "once:opaque"}, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	type outcome struct {
		result AgentResult
		err    error
	}
	finished := make(chan outcome, 1)
	go func() { result, err := runner.Run(ctx, request, nil); finished <- outcome{result, err} }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case got := <-finished:
		t.Fatal("parent response released a running child", got)
	case <-time.After(30 * time.Millisecond):
	}
	releaseACPBackground(t, request)
	var first AgentResult
	select {
	case got := <-finished:
		if got.err != nil {
			t.Fatal(got.err)
		}
		first = got.result
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if approved != 1 || first.Text != "parent automatic follow-up" {
		t.Fatal(approved, first)
	}
	var child *chatmodel.TaskProgress
	for _, part := range first.Parts {
		if part.Native != nil && part.Native.Task != nil {
			child = part.Native.Task
			if part.Native.Status != chatmodel.ToolCompleted {
				t.Fatal(part)
			}
		}
	}
	if child == nil || child.ID != "child" || child.WorkState != "idle" || child.Summary != "child output" {
		t.Fatal(child)
	}
	if err := runner.SetChatHooks(request.ChatID, ACPChatHooks{OnEvent: log.emit}); err == nil {
		t.Fatal("live capability/approval policy changed")
	}
	request.Prompt = "second"
	request.NativeSessionID = first.SessionID
	request.Approve = nil
	second, _ := runACPFixture(t, runner, request)
	if second.SessionID != first.SessionID || second.Text != "Hello second tail" || first.Text != "parent automatic follow-up" {
		t.Fatal(first, second)
	}
	for _, method := range []string{"session/load", "session/resume"} {
		if fixtureCount(t, request, method) != 0 {
			t.Fatal("client tried to restore a child", method)
		}
	}
	if fixtureCount(t, request, "initialize") != 1 || fixtureCount(t, request, "session/new") != 1 || fixtureCount(t, request, "session/prompt") != 2 {
		t.Fatal("connection wasn't reused")
	}
	for _, entry := range fixtureLog(t, request) {
		if entry["method"] == "initialize" {
			params, _ := entry["params"].(map[string]any)
			caps, _ := params["clientCapabilities"].(map[string]any)
			if caps["subagents"] == nil {
				t.Fatal(caps)
			}
		}
	}
}

func TestACPRunnerSubagentsAfterRunAndNextTurn(t *testing.T) {
	request, profile := acpFixture(t)
	request.Prompt = "subagents-background"
	runner := acpTestRunner(t, profile)
	log := &acpObservedLog{}
	complete := make(chan struct{})
	var once sync.Once
	permissionStarted := make(chan struct{})
	permissionRelease := make(chan struct{})
	if err := runner.SetChatHooks(request.ChatID, ACPChatHooks{
		OnEvent: func(ctx context.Context, e ACPChatEvent) error {
			_ = log.emit(ctx, e)
			if e.SessionID == "child" && e.State != nil && e.State.WorkState != nil && e.State.WorkState.State == "idle" {
				once.Do(func() { close(complete) })
			}
			return nil
		},
		Approve: func(ctx context.Context, a ACPPermissionRequest) (chatmodel.ApprovalResponse, error) {
			if a.SessionID != "child" {
				t.Error(a)
			}
			close(permissionStarted)
			select {
			case <-ctx.Done():
				return chatmodel.ApprovalResponse{}, ctx.Err()
			case <-permissionRelease:
				return chatmodel.ApprovalResponse{Decision: "once:opaque"}, nil
			}
		},
	}); err != nil {
		t.Fatal(err)
	}
	request.Approve = func(context.Context, chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		t.Error("returned Run callback was retained")
		return chatmodel.ApprovalResponse{}, nil
	}
	first, _ := runACPFixture(t, runner, request)
	if first.Text != "parent" {
		t.Fatal(first)
	}
	releaseACPBackground(t, request)
	select {
	case <-permissionStarted:
	case <-time.After(time.Second):
		t.Fatal("background approval was not delivered")
	}
	request.NativeSessionID = first.SessionID
	request.Prompt = "second"
	request.Approve = func(context.Context, chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		t.Error("old approval was moved to new turn")
		return chatmodel.ApprovalResponse{}, nil
	}
	finished := make(chan error, 1)
	var second AgentResult
	go func() { var err error; second, err = runner.Run(t.Context(), request, nil); finished <- err }()
	close(permissionRelease)
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("next Run did not settle")
	}
	select {
	case <-complete:
	case <-time.After(time.Second):
		t.Fatal("background child wasn't completed")
	}
	if first.Text != "parent" || second.Text != "Hello second tail" {
		t.Fatal("background text contaminated Run", first, second)
	}
	found := false
	for _, e := range log.snapshot() {
		if e.SessionID == first.SessionID && e.Event.Type == "delta" && e.Event.Text == " automatic follow-up" {
			found = true
		}
	}
	if !found {
		t.Fatal("automatic parent follow-up was lost")
	}
}

func TestACPRunnerSubagentsStopGraceAndBackgroundClose(t *testing.T) {
	for _, mode := range []string{"subagents-ignore-cancel", "subagents-background"} {
		t.Run(mode, func(t *testing.T) {
			request, profile := acpFixture(t)
			request.Prompt = mode
			runner := acpTestRunner(t, profile)
			started := make(chan struct{})
			var once sync.Once
			hooks := ACPChatHooks{OnEvent: func(_ context.Context, e ACPChatEvent) error {
				if e.SessionID == "child" {
					once.Do(func() { close(started) })
				}
				return nil
			}}
			if mode == "subagents-background" {
				hooks.Approve = func(ctx context.Context, _ ACPPermissionRequest) (chatmodel.ApprovalResponse, error) {
					<-ctx.Done()
					return chatmodel.ApprovalResponse{}, ctx.Err()
				}
			}
			if err := runner.SetChatHooks(request.ChatID, hooks); err != nil {
				t.Fatal(err)
			}
			if mode == "subagents-background" {
				_, _ = runACPFixture(t, runner, request)
				releaseACPBackground(t, request)
				if err := runner.Close(); err != nil {
					t.Fatal(err)
				}
				return
			}
			finished := make(chan error, 1)
			go func() { _, err := runner.Run(t.Context(), request, nil); finished <- err }()
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("child didn't start")
			}
			runner.Stop(request.ChatID)
			select {
			case err := <-finished:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("ignored cancel exceeded grace")
			}
			runner.mu.Lock()
			chat := runner.chats[request.ChatID]
			runner.mu.Unlock()
			if chat != nil {
				t.Fatal("unsafe process remained reusable")
			}
		})
	}
}

func TestACPRunnerSubagentsInitialUpdatesAndRootOnly(t *testing.T) {
	for _, observed := range []bool{false, true} {
		t.Run(map[bool]string{false: "root-only", true: "observer"}[observed], func(t *testing.T) {
			request, profile := acpFixture(t)
			profile.Env = append(profile.Env, "SPOOL_TEST_ACP_INITIAL_SUBAGENT=1")
			runner := acpTestRunner(t, profile)
			log := &acpObservedLog{}
			if observed {
				if err := runner.SetChatHooks(request.ChatID, ACPChatHooks{OnEvent: log.emit}); err != nil {
					t.Fatal(err)
				}
			} else {
				request.Prompt = "subagents"
			}
			result, _ := runACPFixture(t, runner, request)
			if observed {
				if result.Text != "Hello hello tail" {
					t.Fatal(result)
				}
				found := false
				for _, e := range log.snapshot() {
					if e.Event.Text == "initial background" {
						found = true
					}
				}
				if !found {
					t.Fatal("initial session text was lost")
				}
			} else if result.Text != "root-only" {
				t.Fatal(result)
			}
		})
	}
}
