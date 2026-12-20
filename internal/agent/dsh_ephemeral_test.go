package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	chatmodel "spool/internal/model"
)

func TestDSHEphemeralSelectionUsesEffectiveConfiguration(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")
	q := AgentRequest{SummaryOnly: true, Model: dshModelID("unsupported", "old"), ReasoningEffort: "old"}
	q.ConfigDefaults = chatmodel.AgentConfigSettings{"model": json.RawMessage(`"[\"deepseek-official\",\"saved-model\"]"`), "reasoning_effort": json.RawMessage(`"high"`)}
	q.ConfigOptions = chatmodel.AgentConfigSettings{"model": json.RawMessage(`"[\"deepseek-official\",\"selected-model\"]"`), "reasoning_effort": json.RawMessage(`""`)}
	selection, err := dshMemoryRequest(q)
	if err != nil || selection.Model != "selected-model" || selection.Provider != "deepseek-official" || selection.ReasoningEffort != "" {
		t.Fatalf("effective selection=%+v err=%v", selection, err)
	}
	q.Model, q.ReasoningEffort, q.ConfigOptions = "", "", nil
	selection, err = dshMemoryRequest(q)
	if err != nil || selection.Model != "saved-model" || selection.ReasoningEffort != "high" {
		t.Fatalf("inherited selection=%+v err=%v", selection, err)
	}
}

func TestDSHEphemeralRejectsUnsafeRequestsBeforeLaunch(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")
	base := AgentRequest{SummaryOnly: true}
	for _, change := range []func(*AgentRequest){
		func(q *AgentRequest) { q.SummaryOnly = false },
		func(q *AgentRequest) { q.NativeSessionID = "persisted" },
		func(q *AgentRequest) { q.NativeSessionPath = "/native/history" },
		func(q *AgentRequest) { q.ForkThroughTurn = "turn" },
		func(q *AgentRequest) { q.MCP = &MCPServer{} },
		func(q *AgentRequest) { q.Files = []chatmodel.AgentAttachment{{}} },
		func(q *AgentRequest) { q.Attachments = []chatmodel.AgentAttachment{{}} },
		func(q *AgentRequest) { q.WritableDirectories = []string{"/write"} },
		func(q *AgentRequest) { q.PermissionMode = "read-only" },
		func(q *AgentRequest) {
			q.ConfigOptions = chatmodel.AgentConfigSettings{"permission": json.RawMessage(`"default"`)}
		},
		func(q *AgentRequest) {
			q.ConfigOptions = chatmodel.AgentConfigSettings{"unknown": json.RawMessage(`"value"`)}
		},
		func(q *AgentRequest) {
			q.ConfigOptions = chatmodel.AgentConfigSettings{"model": json.RawMessage(`123`)}
		},
	} {
		q := base
		change(&q)
		if _, err := dshMemoryRequest(q); err == nil {
			t.Fatalf("unsafe request accepted: %+v", q)
		}
	}
	r := NewDSHRunner()
	r.ConfigureDSH("/does/not/exist", "")
	q := AgentRequest{Backend: chatmodel.BackendDSH, NotesOnly: true, EphemeralNotes: true, StageReadOnly: true, ReapAfterTurn: true, SystemPrompt: "notes", Prompt: `{}`}
	if err := r.preflightDSHEphemeral(context.Background(), q); err == nil || !strings.Contains(err.Error(), "authorization check") {
		t.Fatalf("missing transcript gate reached launch: %v", err)
	}
	q.BeforeTranscript = func(context.Context) error { return nil }
	if _, err := dshMemoryRequest(q); err != nil {
		t.Fatalf("isolated meeting rejected: %v", err)
	}
	t.Setenv("DEEPSEEK_API_KEY", "")
	if selection, err := dshMemoryRequest(base); err != nil || selection.Provider != "" {
		t.Fatalf("default must remain unresolved until native owner authorization: %+v %v", selection, err)
	}
}

func TestDSHEphemeralEnvironmentHasNoHomeOrCredentialInheritance(t *testing.T) {
	t.Setenv("HOME", "/never-read-this-home")
	t.Setenv("DSH_HOME", "/never-read-this-dsh")
	t.Setenv("NODE_OPTIONS", "--require=/unsafe")
	t.Setenv("NODE_PATH", "/unsafe/modules")
	t.Setenv("ANTHROPIC_API_KEY", "never-inherit")
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")
	root := t.TempDir()
	env := dshMemoryEnvironment(root)
	for _, entry := range env {
		if strings.Contains(entry, "never-read") || strings.Contains(entry, "never-inherit") || strings.HasPrefix(entry, "NODE_") {
			t.Fatalf("unsafe inherited environment: %s", entry)
		}
	}
	if !strings.Contains(strings.Join(env, "\n"), "HOME="+filepath.Join(root, "no-storage", "home")) {
		t.Fatal("ephemeral environment did not use its owned home")
	}
}

func TestDSHEphemeralLauncherResolution(t *testing.T) {
	root := t.TempDir()
	node, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	anchor := filepath.Join(root, "native.js")
	if err := os.WriteFile(anchor, []byte("// installation anchor"), 0600); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(root, "dsh")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nexec \""+node+"\" \""+anchor+"\" \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	gotNode, gotAnchor, err := dshMemoryInstallation(launcher)
	if err != nil || gotNode != node || gotAnchor != anchor {
		t.Fatalf("launcher=%q %q %v", gotNode, gotAnchor, err)
	}
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nexec dsh-from-private-bundle \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dshMemoryInstallation(launcher); err == nil {
		t.Fatal("private bundle was accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")
	if _, err := NewDSHRunner().runDSHEphemeral(ctx, AgentRequest{SummaryOnly: true}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled before startup: %v", err)
	}
}

func TestDSHEphemeralBufferedFramesPrecedeEOF(t *testing.T) {
	for _, types := range [][]string{{"environment", "catalog"}, {"ready", "assistant", "result"}} {
		t.Run(types[len(types)-1], func(t *testing.T) {
			var input strings.Builder
			for _, kind := range types {
				if err := json.NewEncoder(&input).Encode(dshMemoryFrame{Type: kind}); err != nil {
					t.Fatal(err)
				}
			}
			events := make(chan dshMemoryRead, 16)
			var cleanup atomic.Bool
			// 读取方先完成并关闭通道，再消费，确定性覆盖最终帧与 EOF 同时可见。
			if !readDSHMemoryFrames(t.Context(), strings.NewReader(input.String()), events, &cleanup) {
				t.Fatal("clean EOF did not confirm native stdout closure")
			}
			for _, kind := range types {
				event, open := <-events
				if !open || event.err != nil || event.frame.Type != kind {
					t.Fatalf("final frames lost before EOF: %+v open=%v, want %s", event, open, kind)
				}
			}
			if _, open := <-events; open {
				t.Fatal("reader did not close after the final frame")
			}
		})
	}
}

func TestDSHEphemeralReadErrorsFollowQueuedFrames(t *testing.T) {
	failure := errors.New("fixture read failure")
	for _, tc := range []struct {
		name  string
		input io.Reader
		want  string
	}{
		{"invalid frame", strings.NewReader("{\"type\":\"assistant\"}\ninvalid\n"), "invalid frame"},
		{"read failure", io.MultiReader(strings.NewReader("{\"type\":\"assistant\"}\n"), dshMemoryErrorReader{failure}), failure.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := make(chan dshMemoryRead, 16)
			var cleanup atomic.Bool
			if readDSHMemoryFrames(t.Context(), tc.input, events, &cleanup) {
				t.Fatal("read failure was mistaken for native process exit")
			}
			if event := <-events; event.frame.Type != "assistant" || event.err != nil {
				t.Fatalf("queued frame lost: %+v", event)
			}
			if event := <-events; event.err == nil || !strings.Contains(event.err.Error(), tc.want) {
				t.Fatalf("read error lost: %+v", event)
			}
		})
	}
}

type dshMemoryErrorReader struct{ err error }

func (r dshMemoryErrorReader) Read([]byte) (int, error) { return 0, r.err }

func TestDSHEphemeralCanceledReaderStillObservesCleanup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	events := make(chan dshMemoryRead) // 取消后的清理帧不能阻塞在无人消费的通道。
	var cleanup atomic.Bool
	readDSHMemoryFrames(ctx, strings.NewReader("{\"type\":\"error\",\"cleanupUnverified\":true}\n"), events, &cleanup)
	if !cleanup.Load() {
		t.Fatal("canceled reader dropped cleanup failure")
	}
}

func TestDSHEphemeralPrivateEnvironmentIsBoundedAndSelective(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "fixture-openai")
	t.Setenv("AZURE_OPENAI_API_KEY", "fixture-azure")
	t.Setenv("UNRELATED_API_KEY", "must-not-send")
	values, err := dshMemoryRequestedEnvironment([]string{"OPENAI_API_KEY", "AZURE_OPENAI_API_KEY"})
	if err != nil || len(values) != 2 || values["OPENAI_API_KEY"] != "fixture-openai" || values["AZURE_OPENAI_API_KEY"] != "fixture-azure" {
		t.Fatalf("native authorization references lost: %+v %v", values, err)
	}
	for _, names := range [][]string{{"OPENAI_API_KEY", "OPENAI_API_KEY"}, {"OPENAI_API_KEY", "NODE_OPTIONS"}, {"HOME"}, {"DEEPSEEK_BASE_URL"}, make([]string, 65)} {
		if values, err := dshMemoryRequestedEnvironment(names); err == nil || values != nil {
			t.Fatalf("unsafe or duplicate references accepted: %v", names)
		}
	}
}

func TestDSHEphemeralJavaScriptKernel(t *testing.T) {
	binary, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("Bun is required for the embedded kernel unit tests")
	}
	cmd := exec.Command(binary, "test", "./dshmemory/kernel.test.mjs", "./dshmemory/provider.test.mjs")
	body, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("embedded kernel tests: %v\n%s", err, body)
	}
}
