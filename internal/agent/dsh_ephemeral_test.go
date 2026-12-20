package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
		func(q *AgentRequest) { q.Model = dshModelID("deepseek-account", "model") },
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
	if _, err := dshMemoryRequest(base); err == nil {
		t.Fatal("dynamic native credentials were implicitly accepted")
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

func TestDSHEphemeralJavaScriptKernel(t *testing.T) {
	binary, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("Bun is required for the embedded kernel unit tests")
	}
	cmd := exec.Command(binary, "test", "./dshmemory/kernel.test.mjs")
	body, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("embedded kernel tests: %v\n%s", err, body)
	}
}
