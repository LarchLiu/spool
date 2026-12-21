package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
	"spool/sdk/acp"
)

func acpFixture(t *testing.T) (AgentRequest, ACPProfile) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("ACP process ownership is unsupported on this platform; fail-closed startup is tested separately")
	}
	fixture := agentfixture.New(t)
	backend := chatmodel.Backend("acp:fixture")
	profile := ACPProfile{Backend: backend, Executable: fixture.Binary, Args: []string{"--spool-acp-fixture"}, Env: []string{"HOME=" + fixture.Directory},
		RemoveEnv: []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "DEEPSEEK_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS"}}
	return AgentRequest{ChatID: fixture.ID, TurnID: chatmodel.NewID(), Backend: backend, WorkingDirectory: fixture.Directory, Prompt: "hello"}, profile
}

func acpTestRunner(t *testing.T, profiles ...ACPProfile) *ACPRunner {
	t.Helper()
	runner, err := NewACPRunner(profiles...)
	if err != nil {
		t.Fatal(err)
	}
	runner.cancelGrace = 100 * time.Millisecond
	t.Cleanup(func() { _ = runner.Close() })
	return runner
}

func runACPFixture(t *testing.T, runner *ACPRunner, request AgentRequest) (AgentResult, []AgentEvent) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var events []AgentEvent
	result, err := runner.Run(ctx, request, func(event AgentEvent) error { events = append(events, event); return nil })
	if err != nil {
		t.Fatalf("ACP fixture failed: %v (%#v)", err, result)
	}
	return result, events
}

func currentACPProcess(t *testing.T, runner *ACPRunner, id string) *acpProcess {
	t.Helper()
	runner.mu.Lock()
	defer runner.mu.Unlock()
	chat := runner.chats[id]
	if chat == nil || chat.process == nil {
		t.Fatal("ACP process is not reusable")
	}
	return chat.process
}

func TestACPRunnerTextToolsAndReuse(t *testing.T) {
	request, profile := acpFixture(t)
	runner := acpTestRunner(t, profile)
	first, events := runACPFixture(t, runner, request)
	if first.Text != "Hello hello tail" || first.Model != "provider/模型" || first.ReasoningEffort != "off" || chatmodel.ValidID(first.SessionID) {
		t.Fatal(first)
	}
	var deltas []string
	publishedModel := false
	for _, event := range events {
		if event.Type == "model" && event.Model == first.Model && event.ReasoningEffort == first.ReasoningEffort {
			publishedModel = true
		}
		if event.Type == "delta" {
			if !publishedModel {
				t.Fatal("text arrived before initial model metadata")
			}
			deltas = append(deltas, event.Part.ID)
		}
	}
	if len(deltas) != 3 || deltas[0] == "" || deltas[0] == deltas[1] || deltas[1] != deltas[2] {
		t.Fatal("text IDs did not preserve segment boundaries", deltas)
	}
	if len(first.Parts) != 5 {
		t.Fatalf("duplicate tool or text parts: %#v", first.Parts)
	}
	for _, part := range first.Parts {
		if part.Kind == "tool_use" && (!strings.Contains(part.Text, "echo hello") || part.Native.Status != chatmodel.ToolCompleted) {
			t.Fatal("partial update lost input/status", part)
		}
		if part.Kind == "tool_result" && part.Text != "output" {
			t.Fatal(part)
		}
	}
	request.NativeSessionID, request.Prompt = first.SessionID, "second"
	second, _ := runACPFixture(t, runner, request)
	if second.SessionID != first.SessionID || second.Text != "Hello second tail" || second.Parts[0].ID == first.Parts[0].ID {
		t.Fatal("turn/session identity mixed", second)
	}
	if fixtureCount(t, request, "initialize") != 1 || fixtureCount(t, request, "session/new") != 1 || fixtureCount(t, request, "session/prompt") != 2 {
		t.Fatal("connection was not reused")
	}
	for _, entry := range fixtureLog(t, request) {
		if entry["method"] != "initialize" {
			continue
		}
		params, _ := entry["params"].(map[string]any)
		info, _ := params["clientInfo"].(map[string]any)
		if info["name"] != "spool" || info["version"] != "acp-v1" {
			t.Fatal("Spool client identity changed", info)
		}
	}
	if !request.Backend.Valid() {
		t.Fatal("registered ACP identity is not a valid public backend")
	}
	if _, err := runner.Binary(chatmodel.BackendCodex); err == nil {
		t.Fatal("ACP runner fell back to native")
	}
}

func TestACPRunnerPermissionsRetainOptionAndDiff(t *testing.T) {
	for _, decision := range []string{"once:opaque", "always:opaque", "reject:opaque", "reject-always:opaque"} {
		t.Run(decision, func(t *testing.T) {
			request, profile := acpFixture(t)
			request.Prompt = "approval"
			var approval chatmodel.ApprovalRequest
			request.Approve = func(ctx context.Context, value chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
				approval = value
				return chatmodel.ApprovalResponse{Decision: decision}, nil
			}
			runner := acpTestRunner(t, profile)
			runACPFixture(t, runner, request)
			if len(approval.Decisions) != 4 || !strings.Contains(approval.Detail, `"oldText":"old"`) || !strings.Contains(approval.Detail, `"newText":"new"`) || !strings.Contains(approval.Detail, "echo hello") {
				t.Fatal("approval lost details", approval)
			}
			var selected string
			for _, log := range fixtureLog(t, request) {
				if log["method"] != "permission_result" {
					continue
				}
				result, _ := log["result"].(map[string]any)
				outcome, _ := result["outcome"].(map[string]any)
				selected, _ = outcome["optionId"].(string)
			}
			if selected != decision {
				t.Fatal("native option was rewritten", selected, decision)
			}
		})
	}
}

func TestACPRunnerInvalidPermissionDoesNotApprove(t *testing.T) {
	request, profile := acpFixture(t)
	request.Prompt = "approval"
	request.Approve = func(context.Context, chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		return chatmodel.ApprovalResponse{Decision: "invented", Allow: true}, nil
	}
	runner := acpTestRunner(t, profile)
	result, err := runner.Run(t.Context(), request, nil)
	if err == nil || !strings.Contains(err.Error(), "unknown option") || result.Text == "" {
		t.Fatal(result, err)
	}
	for _, log := range fixtureLog(t, request) {
		if log["method"] != "permission_result" {
			continue
		}
		value, _ := log["result"].(map[string]any)
		outcome, _ := value["outcome"].(map[string]any)
		if outcome["outcome"] != "cancelled" {
			t.Fatal("invalid option approved", outcome)
		}
	}
}

func TestACPRunnerStopAndBusyIsolation(t *testing.T) {
	request, profile := acpFixture(t)
	request.Prompt = "block"
	runner := acpTestRunner(t, profile)
	started := make(chan struct{})
	var once sync.Once
	finished := make(chan error, 1)
	go func() {
		_, err := runner.Run(t.Context(), request, func(event AgentEvent) error {
			if event.Type == "delta" {
				once.Do(func() { close(started) })
			}
			return nil
		})
		finished <- err
	}()
	<-started
	waitACPPromptSubmitted(t, runner, request.ChatID)
	if _, err := runner.Run(t.Context(), request, nil); err == nil {
		t.Fatal("concurrent same-chat prompt accepted")
	}
	runner.SetIdleTimeout(time.Millisecond)
	select {
	case err := <-finished:
		t.Fatal("idle timeout stopped running turn", err)
	case <-time.After(20 * time.Millisecond):
	}
	runner.Stop(request.ChatID)
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not finish")
	}
	if fixtureCount(t, request, "session/cancel") != 1 {
		t.Fatal("stop did not use protocol cancellation")
	}
}

func TestACPRunnerApprovalStopAndClose(t *testing.T) {
	request, profile := acpFixture(t)
	request.Prompt = "approval"
	waiting := make(chan struct{})
	request.Approve = func(ctx context.Context, _ chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		close(waiting)
		<-ctx.Done()
		return chatmodel.ApprovalResponse{}, ctx.Err()
	}
	runner := acpTestRunner(t, profile)
	finished := make(chan error, 1)
	go func() { _, err := runner.Run(t.Context(), request, nil); finished <- err }()
	<-waiting
	if err := runner.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-finished; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := runner.Run(t.Context(), request, nil); err == nil {
		t.Fatal("closed runner accepted work")
	}
	if err := runner.Close(); err != nil {
		t.Fatal("Close is not idempotent", err)
	}
}

func TestACPRunnerCancelTimeoutReapsProcess(t *testing.T) {
	request, profile := acpFixture(t)
	request.Prompt = "ignore-cancel"
	runner := acpTestRunner(t, profile)
	started := make(chan struct{})
	var once sync.Once
	finished := make(chan error, 1)
	go func() {
		_, err := runner.Run(t.Context(), request, func(event AgentEvent) error {
			if event.Type == "delta" {
				once.Do(func() { close(started) })
			}
			return nil
		})
		finished <- err
	}()
	<-started
	waitACPPromptSubmitted(t, runner, request.ChatID)
	start := time.Now()
	runner.Stop(request.ChatID)
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel timeout leaked process")
	}
	if time.Since(start) < runner.cancelGrace {
		t.Fatal("did not wait for protocol grace")
	}
}

func TestACPRunnerIdleAndOneShotDoNotFakeRestore(t *testing.T) {
	for _, oneShot := range []bool{false, true} {
		t.Run(map[bool]string{false: "idle", true: "one-shot"}[oneShot], func(t *testing.T) {
			request, profile := acpFixture(t)
			runner := acpTestRunner(t, profile)
			runner.SetIdleTimeout(20 * time.Millisecond)
			request.ReapAfterTurn = oneShot
			result, _ := runACPFixture(t, runner, request)
			if !oneShot {
				p := currentACPProcess(t, runner, request.ChatID)
				select {
				case <-p.done:
				case <-time.After(2 * time.Second):
					t.Fatal("idle process was not reclaimed")
				}
			}
			request.NativeSessionID = result.SessionID
			if _, err := runner.Run(t.Context(), request, nil); err == nil || !strings.Contains(err.Error(), "cannot be restored") {
				t.Fatal("silently created replacement session", err)
			}
			if fixtureCount(t, request, "session/new") != 1 {
				t.Fatal("restore failure created new session")
			}
		})
	}
}

func TestACPRunnerReplacementWaitsAndProfileRevisionIsolated(t *testing.T) {
	request, profile := acpFixture(t)
	runner := acpTestRunner(t, profile)
	runACPFixture(t, runner, request)
	old := currentACPProcess(t, runner, request.ChatID)
	profile.Revision = "second"
	if err := runner.ConfigureProfiles([]ACPProfile{profile}); err != nil {
		t.Fatal(err)
	}
	_, err := runner.Run(t.Context(), request, func(event AgentEvent) error {
		if event.Type == "session" {
			select {
			case <-old.done:
			default:
				return errors.New("replacement started before cleanup")
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if fixtureCount(t, request, "spawn") != 2 {
		t.Fatal("revision did not replace process")
	}
}

func TestACPRunnerUnsupportedRequestsNeverStart(t *testing.T) {
	for _, change := range []func(*AgentRequest){
		func(r *AgentRequest) { r.StageReadOnly = true }, func(r *AgentRequest) { r.SystemPrompt = "system" },
		func(r *AgentRequest) { r.PermissionMode = "fullAccess" }, func(r *AgentRequest) { r.WritableDirectories = []string{"/tmp"} },
		func(r *AgentRequest) { r.Prompt = "/goal do work" }, func(r *AgentRequest) { r.NativeSessionID = "old:session" },
		func(r *AgentRequest) { r.Backend = chatmodel.Backend("acp:unknown") }, func(r *AgentRequest) { r.Binary = "/untrusted" },
	} {
		request, profile := acpFixture(t)
		change(&request)
		runner := acpTestRunner(t, profile)
		if _, err := runner.Run(t.Context(), request, nil); err == nil {
			t.Fatal("unsupported input accepted", request)
		}
		if _, err := os.Stat(request.WorkingDirectory + "/fixture-log.jsonl"); !os.IsNotExist(err) {
			t.Fatal("unsupported request started CLI", err)
		}
	}
}

func TestACPRunnerBeforeTranscriptRechecksBeforePrompt(t *testing.T) {
	request, profile := acpFixture(t)
	revoked := errors.New("revoked")
	request.BeforeTranscript = func(context.Context) error { return revoked }
	runner := acpTestRunner(t, profile)
	if _, err := runner.Run(t.Context(), request, nil); !errors.Is(err, revoked) {
		t.Fatal(err)
	}
	if fixtureCount(t, request, "session/prompt") != 0 {
		t.Fatal("authorization failure sent prompt")
	}
}

func TestACPRunnerHTTPMCPAndSecretBoundaries(t *testing.T) {
	request, profile := acpFixture(t)
	request.MCP = &MCPServer{URL: "http://127.0.0.1:1/mcp", Token: strings.Repeat("t", 43)}
	runner := acpTestRunner(t, profile)
	result, _ := runACPFixture(t, runner, request)
	var found bool
	for _, log := range fixtureLog(t, request) {
		if log["method"] != "session/new" {
			continue
		}
		params, _ := log["params"].(map[string]any)
		servers, _ := params["mcpServers"].([]any)
		if len(servers) != 1 {
			t.Fatal(params)
		}
		server, _ := servers[0].(map[string]any)
		found = server["type"] == "http" && server["url"] == request.MCP.URL && strings.HasPrefix(server["name"].(string), "spool_code_mode_")
	}
	if !found {
		t.Fatal("MCP was not injected")
	}
	body, _ := json.Marshal(result)
	if strings.Contains(string(body), request.MCP.Token) {
		t.Fatal("token reached result")
	}
	request.Prompt = "stderr-secret"
	_, err := runner.Run(t.Context(), request, nil)
	if err == nil || strings.Contains(err.Error(), request.MCP.Token) || !strings.Contains(err.Error(), "[redacted]") {
		t.Fatal("token reached diagnostic", err)
	}
}

func TestACPRunnerCapabilityAndInitializationFailures(t *testing.T) {
	for _, flag := range []string{"SPOOL_TEST_ACP_NO_HTTP=1", "SPOOL_TEST_ACP_BAD_VERSION=1", "SPOOL_TEST_ACP_AUTH_REQUIRED=1"} {
		t.Run(flag, func(t *testing.T) {
			request, profile := acpFixture(t)
			profile.Env = append(profile.Env, flag)
			request.MCP = &MCPServer{URL: "http://127.0.0.1:1/mcp", Token: strings.Repeat("t", 43)}
			runner := acpTestRunner(t, profile)
			if _, err := runner.Run(t.Context(), request, nil); err == nil {
				t.Fatal("failed readiness accepted")
			}
			if fixtureCount(t, request, "session/prompt") != 0 {
				t.Fatal("failure sent prompt")
			}
		})
	}
}

func TestACPRunnerStopReasonsAndPartialCrash(t *testing.T) {
	for _, reason := range []string{"max_tokens", "max_turn_requests", "refusal", "cancelled", "unknown", "crash"} {
		t.Run(reason, func(t *testing.T) {
			request, profile := acpFixture(t)
			request.Prompt = "stop:" + reason
			if reason == "crash" {
				request.Prompt = reason
			}
			runner := acpTestRunner(t, profile)
			result, err := runner.Run(t.Context(), request, nil)
			if err == nil || result.Text != "partial" {
				t.Fatal("lost reason or partial output", result, err)
			}
			if reason == "cancelled" {
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			} else if reason != "crash" {
				var stop *acp.StopError
				if !errors.As(err, &stop) || stop.Reason != acp.StopReason(reason) {
					t.Fatal("lost stop reason", err)
				}
			}
		})
	}
}

func TestACPRunnerSilentTaskAndFreshTurnHandlers(t *testing.T) {
	request, profile := acpFixture(t)
	runner := acpTestRunner(t, profile)
	runner.SetIdleTimeout(20 * time.Millisecond)
	request.Prompt = "silent"
	result, _ := runACPFixture(t, runner, request)
	if result.Text != "after silence" {
		t.Fatal(result)
	}
	request.Prompt = "approval"
	firstCalls, secondCalls := 0, 0
	request.Approve = func(context.Context, chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		firstCalls++
		return chatmodel.ApprovalResponse{Decision: "once:opaque"}, nil
	}
	runACPFixture(t, runner, request)
	request.Approve = func(context.Context, chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		secondCalls++
		return chatmodel.ApprovalResponse{Decision: "reject:opaque"}, nil
	}
	runACPFixture(t, runner, request)
	if firstCalls != 1 || secondCalls != 1 {
		t.Fatal("old turn handler reused", firstCalls, secondCalls)
	}
}

func TestACPPreparedPermissionPinsOriginalTurn(t *testing.T) {
	request, profile := AgentRequest{}, ACPProfile{}
	ctx, cancel := context.WithCancel(t.Context())
	p := &acpProcess{session: acp.NewSessionResult{SessionID: "session"}, profile: profile}
	first := newACPTurn(ctx, cancel, request, func(AgentEvent) error { return nil }, p)
	calls := 0
	first.request.Approve = func(context.Context, chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		calls++
		return chatmodel.ApprovalResponse{Decision: "once"}, nil
	}
	p.active = first
	title := "tool"
	params, _ := json.Marshal(acp.PermissionParams{SessionID: "session", ToolCall: acp.ToolCall{ToolCallID: "tool", Title: &title}, Options: []acp.PermissionOption{{OptionID: "once", Name: "once", Kind: "allow_once"}}})
	prepared := p.prepareRequest(t.Context(), acp.Request{Method: "session/request_permission", Params: params})
	cancel()
	p.active = newACPTurn(t.Context(), func() {}, request, func(AgentEvent) error { return nil }, p)
	value, rpcErr := prepared.Run()
	prepared.Done()
	if rpcErr != nil || value.(acp.PermissionResult).Outcome.Outcome != "cancelled" || calls != 0 {
		t.Fatal("old approval reached new turn", value, rpcErr, calls)
	}
	if slices.ContainsFunc(p.active.result.Parts, func(part chatmodel.Part) bool { return part.Kind == "tool_use" }) {
		t.Fatal("old tool entered new turn")
	}
}

func waitACPFile(t *testing.T, request AgentRequest, name string) []byte {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		data, err := os.ReadFile(filepath.Join(request.WorkingDirectory, name))
		if err == nil && len(data) != 0 {
			return data
		}
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("fixture did not create %s", name)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitACPPromptSubmitted 确认单 writer 已越过 prompt 帧。对端输出可能先于宿主
// 收到写入确认；此时直接 Stop 会把未确认的提交按 fail-closed 断开连接。
func waitACPPromptSubmitted(t *testing.T, runner *ACPRunner, chatID string) {
	t.Helper()
	process := currentACPProcess(t, runner, chatID)
	if err := process.connection.Notify(t.Context(), "fixture/write-barrier", nil); err != nil {
		t.Fatal("ACP prompt submission barrier failed", err)
	}
}

func TestACPRunnerBlockedOutputStillSendsCancel(t *testing.T) {
	request, profile := acpFixture(t)
	request.Prompt = "block"
	runner := acpTestRunner(t, profile)
	runner.cancelGrace = time.Second
	started, release := make(chan struct{}), make(chan struct{})
	var once, releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	finished := make(chan error, 1)
	go func() {
		_, err := runner.Run(t.Context(), request, func(event AgentEvent) error {
			if event.Type == "delta" {
				once.Do(func() { close(started); <-release })
			}
			return nil
		})
		finished <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("fixture did not produce output")
	}
	waitACPPromptSubmitted(t, runner, request.ChatID)
	runner.Stop(request.ChatID)
	waitACPFile(t, request, "acp-cancel-seen")
	releaseOnce.Do(func() { close(release) })
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not finish after releasing output callback")
	}
}

func TestACPRunnerChatsStopIndependently(t *testing.T) {
	first, profile := acpFixture(t)
	second, secondProfile := acpFixture(t)
	// fixture launcher 固定其私有 cwd；两个 profile 各用自己的 launcher 和 HOME。
	second.Backend = chatmodel.Backend("acp:second-fixture")
	secondProfile.Backend = second.Backend
	first.Prompt, second.Prompt = "block", "block"
	runner := acpTestRunner(t, profile, secondProfile)
	start := func(request AgentRequest) <-chan error {
		ready := make(chan struct{})
		finished := make(chan error, 1)
		var once sync.Once
		go func() {
			_, err := runner.Run(t.Context(), request, func(event AgentEvent) error {
				if event.Type == "delta" {
					once.Do(func() { close(ready) })
				}
				return nil
			})
			finished <- err
		}()
		select {
		case <-ready:
		case err := <-finished:
			t.Fatal("chat failed before output", err)
		case <-time.After(3 * time.Second):
			t.Fatal("chat did not start")
		}
		return finished
	}
	firstDone, secondDone := start(first), start(second)
	waitACPPromptSubmitted(t, runner, first.ChatID)
	waitACPPromptSubmitted(t, runner, second.ChatID)
	runner.Stop(first.ChatID)
	select {
	case err := <-firstDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first chat did not stop")
	}
	select {
	case err := <-secondDone:
		t.Fatal("stopping first chat affected second", err)
	case <-time.After(20 * time.Millisecond):
	}
	runner.Stop(second.ChatID)
	select {
	case err := <-secondDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second chat did not stop")
	}
	if fixtureCount(t, first, "session/cancel") != 1 || fixtureCount(t, second, "session/cancel") != 1 {
		t.Fatal("chat cancellation was not independent")
	}
}

func TestACPRunnerEarlyResponseInvalidatesApprovalBeforeReuse(t *testing.T) {
	request, profile := acpFixture(t)
	request.Prompt = "early-response"
	firstCalls, secondCalls := 0, 0
	request.Approve = func(ctx context.Context, _ chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		firstCalls++
		<-ctx.Done()
		return chatmodel.ApprovalResponse{Decision: "once:opaque"}, nil
	}
	runner := acpTestRunner(t, profile)
	first, _ := runACPFixture(t, runner, request)
	request.NativeSessionID, request.Prompt = first.SessionID, "approval"
	request.Approve = func(context.Context, chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		secondCalls++
		return chatmodel.ApprovalResponse{Decision: "reject:opaque"}, nil
	}
	runACPFixture(t, runner, request)
	if firstCalls > 1 || secondCalls != 1 {
		t.Fatal("approval handler crossed turns", firstCalls, secondCalls)
	}
	var outcomes []string
	for _, log := range fixtureLog(t, request) {
		if log["method"] == "permission_result" {
			result, _ := log["result"].(map[string]any)
			outcome, _ := result["outcome"].(map[string]any)
			outcomes = append(outcomes, outcome["outcome"].(string))
		}
	}
	if !slices.Equal(outcomes, []string{"cancelled", "selected"}) {
		t.Fatal("stale permission was not cancelled before reuse", outcomes)
	}
}

func TestACPRunnerStopBeforeTranscriptNeverSendsPrompt(t *testing.T) {
	request, profile := acpFixture(t)
	ready := make(chan struct{})
	request.BeforeTranscript = func(ctx context.Context) error {
		close(ready)
		<-ctx.Done()
		return ctx.Err()
	}
	runner := acpTestRunner(t, profile)
	finished := make(chan error, 1)
	go func() { _, err := runner.Run(t.Context(), request, nil); finished <- err }()
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("BeforeTranscript did not start")
	}
	runner.Stop(request.ChatID)
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stop before prompt did not finish")
	}
	if fixtureCount(t, request, "session/prompt") != 0 {
		t.Fatal("cancelled BeforeTranscript still sent prompt")
	}
}

func TestACPRunnerStopDuringInitialization(t *testing.T) {
	request, profile := acpFixture(t)
	profile.Env = append(profile.Env, "SPOOL_TEST_ACP_BLOCK_INIT=1")
	runner := acpTestRunner(t, profile)
	finished := make(chan error, 1)
	go func() { _, err := runner.Run(t.Context(), request, nil); finished <- err }()
	waitACPFile(t, request, "acp-initialize-seen")
	runner.Stop(request.ChatID)
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stop during initialization did not finish")
	}
	if fixtureCount(t, request, "session/new") != 0 || fixtureCount(t, request, "session/prompt") != 0 {
		t.Fatal("cancelled initialization proceeded to session")
	}
}

func TestACPToolMetadataSecretAndPartialUpdate(t *testing.T) {
	secret := strings.Repeat("s", 43)
	profile := ACPProfile{Env: []string{"PROVIDER_API_KEY=" + secret}}
	p := &acpProcess{session: acp.NewSessionResult{SessionID: "session"}, profile: profile}
	turn := newACPTurn(t.Context(), func() {}, AgentRequest{}, func(AgentEvent) error { return nil }, p)
	body, _ := json.Marshal(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tool", "title": "tool", "kind": secret,
		"locations": []any{map[string]any{"path": secret}}, "rawInput": map[string]any{"input": "keep"}, "_meta": map[string]any{"vendor": "keep"},
		"content": []any{map[string]any{"type": "diff", "path": secret, "newText": "new"}}})
	if err := turn.update(body); err != nil {
		t.Fatal(err)
	}
	initial, _ := json.Marshal(turn.snapshot())
	if strings.Contains(string(initial), secret) {
		t.Fatal("secret leaked through initial structured tool metadata")
	}
	if err := turn.update(json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"tool","rawInput":null,"content":[],"locations":[],"status":"completed"}`)); err != nil {
		t.Fatal(err)
	}
	call := turn.tools["tool"]
	if !strings.Contains(string(call.RawInput), "keep") || !strings.Contains(string(call.Meta), "keep") || len(*call.Content) != 0 || len(*call.Locations) != 0 {
		t.Fatal("partial update discarded or failed to clear fields", call)
	}
	for _, chunk := range []string{secret[:20], secret[20:]} {
		text, _ := json.Marshal(acp.MessageChunk{SessionUpdate: "agent_message_chunk", Content: acp.ContentBlock{Type: "text", Text: chunk}})
		if err := turn.update(text); err != nil {
			t.Fatal(err)
		}
	}
	body, _ = json.Marshal(turn.snapshot())
	if strings.Contains(string(body), secret) {
		t.Fatal("secret leaked through structured metadata or split text chunks")
	}
}
