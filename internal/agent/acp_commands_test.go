package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"spool/internal/builtinskills"
	"spool/internal/library"
	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

func TestProjectACPAvailableCommandsFiltersReservedAndNormalizes(t *testing.T) {
	commands := []acp.AvailableCommand{
		{Name: "usage", Description: "  Show\n\tcontext usage  "},
		{Name: "plan", Description: "Plan work", Input: &acp.AvailableCommandInput{Hint: "  task\noutline "}},
		{Name: "Plan", Description: "Duplicate case-insensitive"},
		{Name: "plugin:review", Description: "Plugin skill"},
		{Name: "wiki", Description: "Reserved client command"},
		{Name: "mcps", Description: "Reserved client command"},
		{Name: "mcp", Description: "Reserved"},
		{Name: "library:abc", Description: "Reserved library namespace"},
		{Name: "/leading", Description: "Invalid leading slash"},
		{Name: "has space", Description: "Invalid space"},
		{Name: "goal", Description: "Native goal command", Input: &acp.AvailableCommandInput{Hint: "objective"}},
	}
	projected := ProjectACPAvailableCommands(commands)
	if len(projected) != 4 {
		t.Fatalf("expected 4 projected commands, got %#v", projected)
	}
	if projected[0].Name != "usage" || projected[0].Description != "Show context usage" || projected[0].Kind != "prompt" || projected[0].Scope != "native" {
		t.Fatalf("unexpected usage command: %#v", projected[0])
	}
	if projected[1].Name != "plan" || projected[1].ArgumentHint != "task outline" {
		t.Fatalf("unexpected plan command: %#v", projected[1])
	}
	if projected[2].Name != "plugin:review" || projected[3].Name != "goal" || projected[3].ArgumentHint != "objective" {
		t.Fatalf("unexpected remaining commands: %#v", projected)
	}
	if ACPCommandsRevision(false, commands) != "" {
		t.Fatal("unknown commands should have empty revision")
	}
	if ACPCommandsRevision(true, nil) == "" {
		t.Fatal("known empty commands should still have stable revision")
	}
}

func TestACPStateRedactsAvailableCommands(t *testing.T) {
	p := stateProcess(t)
	if err := applyState(t, p, "root", `{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"usage","description":"Secret fixture-secret","input":{"hint":"arg fixture-secret"}}]}`); err != nil {
		t.Fatal(err)
	}
	if p.state == nil || !p.state.AvailableCommandsKnown || len(p.state.AvailableCommands) != 1 {
		t.Fatalf("expected commands in state, got %#v", p.state)
	}
	body, err := json.Marshal(p.state.AvailableCommands)
	if err != nil || strings.Contains(string(body), "fixture-secret") {
		t.Fatalf("secret leaked in available commands: %s (%v)", string(body), err)
	}
}

func TestACPRunnerNativeCommandsPrepareRunAndLibraryBypass(t *testing.T) {
	const rawCommands = `[{"name":"usage","description":"Show usage"},{"name":"plan","description":"Plan changes","input":{"hint":"task"}},{"name":"goal","description":"Set native goal","input":{"hint":"objective"}}]`
	for _, afterResponse := range []bool{false, true} {
		name := "before_response"
		if afterResponse {
			name = "after_response"
		}
		t.Run(name, func(t *testing.T) {
			request, profile := acpFixture(t)
			profile.Backend = chatmodel.BackendAntigravity
			profile.AllowCommands = true
			profile.Env = append(profile.Env, "SPOOL_TEST_ACP_COMMANDS="+rawCommands)
			if afterResponse {
				profile.Env = append(profile.Env, "SPOOL_TEST_ACP_COMMANDS_AFTER_RESPONSE=1")
			}
			request.Backend = chatmodel.BackendAntigravity
			runner := acpTestRunner(t, profile)

			// 即使配置入口请求复用，首次启动仍须等待延迟到达的命令目录。
			prepareRequest := request
			prepareRequest.ReuseIdleProcess = true
			prepared, err := runner.Prepare(t.Context(), prepareRequest)
			if err != nil {
				t.Fatal(err)
			}
			if prepared == nil || !prepared.AvailableCommandsKnown || len(prepared.AvailableCommands) != 3 {
				t.Fatalf("Prepare did not capture available commands: %#v", prepared)
			}
			public := PublicAgentState(prepared)
			if !public.Capabilities.Commands || public.CommandsRevision == "" {
				t.Fatalf("public state missing command capability/revision: %#v", public)
			}

			// Native ACP command must bypass Library Skills header wrapping so agy still sees leading "/".
			entry := acpSkillFixture(t, "skill body")
			request.MCP = &MCPServer{URL: "http://127.0.0.1:1/mcp", Token: strings.Repeat("x", 43)}
			request.Library = library.Runtime{Skills: []library.Entry{entry}}
			request.Prompt = "/plan refactor auth"
			request.ACPNativeCommand = "plan"
			result, err := runner.Run(t.Context(), request, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(result.Text, "/plan refactor auth") {
				t.Fatalf("unexpected reply: %q", result.Text)
			}
			if strings.Contains(result.Text, acpLibraryPromptHeader) {
				t.Fatalf("native slash command was wrapped with Library Skills header: %q", result.Text)
			}

			// Unadvertised command fails closed before session/prompt.
			beforePrompts := fixtureCount(t, request, "session/prompt")
			request.Prompt = "/unknown do thing"
			request.ACPNativeCommand = "unknown"
			if _, err := runner.Run(t.Context(), request, nil); err == nil {
				t.Fatal("unadvertised ACP command was sent")
			}
			if fixtureCount(t, request, "session/prompt") != beforePrompts {
				t.Fatal("unadvertised ACP command sent session/prompt")
			}
		})
	}
}

type acpCommandsWaitContext struct {
	context.Context
	entered chan struct{}
	once    sync.Once
}

func (c *acpCommandsWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.entered) })
	return c.Context.Done()
}

func TestACPWaitCommandsReadyOutcomes(t *testing.T) {
	for _, outcome := range []string{"advertised", "cancelled", "disconnected", "timeout"} {
		t.Run(outcome, func(t *testing.T) {
			reader, peerWriter := io.Pipe()
			peerReader, writer := io.Pipe()
			p := &acpProcess{ctx: t.Context(), commandsReady: make(chan struct{})}
			p.connection = acp.NewConnection(reader, writer, acp.Handler{}, acp.Limits{})
			t.Cleanup(func() {
				_ = p.connection.Close()
				_ = peerReader.Close()
				_ = peerWriter.Close()
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			observed := &acpCommandsWaitContext{Context: ctx, entered: make(chan struct{})}
			finished := make(chan error, 1)
			wait := time.Second
			if outcome == "timeout" {
				wait = 20 * time.Millisecond
			}
			go func() { finished <- p.waitCommandsReady(observed, wait) }()
			select {
			case <-observed.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("命令等待未开始")
			}
			switch outcome {
			case "advertised":
				p.mu.Lock()
				p.state = &ACPStateSnapshot{AvailableCommandsKnown: true}
				p.mu.Unlock()
				p.markCommandsReady()
			case "cancelled":
				cancel()
			case "disconnected":
				_ = p.connection.Close()
			}
			select {
			case err := <-finished:
				switch outcome {
				case "cancelled":
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("取消未传播：%v", err)
					}
				case "disconnected":
					if !errors.Is(err, acp.ErrClosed) {
						t.Fatalf("连接终止未传播：%v", err)
					}
				default:
					if err != nil {
						t.Fatal(err)
					}
				}
			case <-time.After(3 * time.Second):
				t.Fatal("命令等待未结束")
			}
			if outcome == "timeout" && p.commandsKnown() {
				t.Fatal("无广告超时不能伪造已发现目录")
			}
		})
	}
}

func TestACPWaitCommandsReadyRejectsCancelledKnownCommands(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p := &acpProcess{state: &ACPStateSnapshot{AvailableCommandsKnown: true}}
	if err := p.waitCommandsReady(ctx, acpInitialCommandsWait); !errors.Is(err, context.Canceled) {
		t.Fatalf("已发现命令不能覆盖取消状态：%v", err)
	}
}

func TestACPRunnerPrepareCommandsCancellation(t *testing.T) {
	for _, outcome := range []string{"cancelled", "stopped", "disconnected", "timeout"} {
		t.Run(outcome, func(t *testing.T) {
			request, profile := acpFixture(t)
			profile.AllowCommands = true
			runner := acpTestRunner(t, profile)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			request.ReconcileConfig = func(context.Context, []string) error {
				p := currentACPProcess(t, runner, request.ChatID)
				if p.commandsKnown() {
					t.Fatal("夹具不能提前广告命令")
				}
				if outcome != "timeout" {
					timer := time.AfterFunc(20*time.Millisecond, func() {
						switch outcome {
						case "cancelled":
							cancel()
						case "stopped":
							runner.Stop(request.ChatID)
						case "disconnected":
							_ = p.connection.Close()
						}
					})
					t.Cleanup(func() { timer.Stop() })
				}
				return nil
			}
			prepared, err := runner.Prepare(ctx, request)
			if outcome == "timeout" {
				if err != nil || prepared == nil || prepared.AvailableCommandsKnown {
					t.Fatalf("无广告超时应成功返回 unknown：%#v，%v", prepared, err)
				}
				_ = currentACPProcess(t, runner, request.ChatID)
				return
			}
			want := context.Canceled
			if outcome == "disconnected" {
				want = acp.ErrClosed
			}
			if !errors.Is(err, want) {
				t.Fatalf("准备终止错误未传播：%v，期望 %v", err, want)
			}
			runner.mu.Lock()
			retained := runner.chats[request.ChatID] != nil
			runner.mu.Unlock()
			if retained {
				t.Fatal("已终止的 Prepare 保留了可复用进程")
			}
		})
	}
}

func TestACPRunnerWikiCommandExpansionAndHistoryRoundTrip(t *testing.T) {
	request, profile := acpFixture(t)
	profile.Backend = chatmodel.BackendAntigravity
	profile.AllowCommands = true
	request.Backend = chatmodel.BackendAntigravity
	runner := acpTestRunner(t, profile)

	// Invalid /wiki inputs and spoofed native /wiki must fail closed before starting a process.
	for _, bad := range []struct {
		prompt string
		native string
	}{
		{prompt: "/wiki"},
		{prompt: "/wiki ask"},
		{prompt: "/wiki bad"},
		{prompt: "/wiki ask How does auth work?", native: "wiki"},
	} {
		req := request
		req.Prompt = bad.prompt
		req.ACPNativeCommand = bad.native
		if _, err := runner.Run(t.Context(), req, nil); err == nil {
			t.Fatalf("expected error for %+v", bad)
		}
	}
	if _, err := os.Stat(filepath.Join(request.WorkingDirectory, "fixture-log.jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected /wiki commands started the fixture: %v", err)
	}

	// Valid /wiki expands via builtinskills and round-trips cleanly through history cleanup,
	// both with and without Library Skills bound.
	const prompt = "/wiki ask 权限如何生效？"
	wantExpanded, err := builtinskills.Expand(prompt)
	if err != nil {
		t.Fatal(err)
	}
	plainReq := request
	plainReq.Prompt = prompt
	plainText, err := acpLibraryPrompt(plainReq)
	if err != nil {
		t.Fatal(err)
	}
	if plainText != wantExpanded || !strings.HasPrefix(plainText, "<app-context>\n") {
		t.Fatalf("unexpected plain /wiki expansion: %q", plainText)
	}
	if restored := cleanUserTextBlocks([]string{stripACPLibraryPrompt(plainText)}, false).Text; restored != prompt {
		t.Fatalf("plain /wiki history round-trip=%q want %q", restored, prompt)
	}

	entry := acpSkillFixture(t, "skill body")
	libReq := request
	libReq.Prompt = prompt
	libReq.MCP = &MCPServer{URL: "http://127.0.0.1:1/mcp", Token: strings.Repeat("x", 43)}
	libReq.Library = library.Runtime{Skills: []library.Entry{entry}}
	libText, err := acpLibraryPrompt(libReq)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(libText, acpLibraryPromptHeader) || !strings.Contains(libText, "<app-context>\n") {
		t.Fatalf("unexpected library-wrapped /wiki expansion: %q", libText)
	}
	if restored := cleanUserTextBlocks([]string{stripACPLibraryPrompt(libText)}, false).Text; restored != prompt {
		t.Fatalf("library-wrapped /wiki history round-trip=%q want %q", restored, prompt)
	}

	// Execute /wiki end-to-end against ACP fixture without prior Prepare.
	result, err := runner.Run(t.Context(), plainReq, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Text, "<app-context>") || !strings.Contains(result.Text, prompt) {
		t.Fatalf("expected expanded /wiki prompt in fixture reply, got %q", result.Text)
	}
}
