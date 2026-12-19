package agent

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

func testDSHLibraryMCPEntry(t *testing.T, id, name string, cfg library.MCPConfig, enabled bool) library.Entry {
	t.Helper()
	entry := library.Entry{
		ID:          id,
		Kind:        library.KindMCP,
		Name:        name,
		Description: "Test MCP " + name,
		Enabled:     enabled,
		MCP:         &cfg,
	}
	normalized, err := library.NormalizeEntry(entry)
	if err != nil {
		t.Fatalf("normalize MCP entry %s: %v", name, err)
	}
	return normalized
}

func testDSHLibrarySkillEntry(t *testing.T, id, name, body string, userInvocable, enabled bool) library.Entry {
	t.Helper()
	invocable := "false"
	if userInvocable {
		invocable = "true"
	}
	skillMD := "---\nname: " + name + "\ndescription: Skill description for " + name + "\nuser-invocable: " + invocable + "\n---\n\n" + body + "\n"
	entry := library.Entry{
		ID:          id,
		Kind:        library.KindSkill,
		Name:        name,
		Description: "Skill description for " + name,
		Enabled:     enabled,
		Skill: &library.Skill{
			Name:        name,
			Description: "Skill description for " + name,
			Files: []library.File{
				{Path: "SKILL.md", Content: []byte(skillMD)},
				{Path: "scripts/run.sh", Content: []byte("#!/bin/sh\necho secret-script-body\n"), Executable: true},
			},
		},
	}
	normalized, err := library.NormalizeEntry(entry)
	if err != nil {
		t.Fatalf("normalize Skill entry %s: %v", name, err)
	}
	return normalized
}

func TestDSHLibraryMCPSpecsTransportAndValidation(t *testing.T) {
	workdir := t.TempDir()
	resolvedWorkdir, err := WorkingDirectory(workdir)
	if err != nil {
		t.Fatal(err)
	}

	httpEntry := testDSHLibraryMCPEntry(t, chatmodel.NewID(), "Docs Search", library.MCPConfig{
		Transport: "http",
		URL:       "http://127.0.0.1:8080/mcp",
		Headers:   map[string]string{"Authorization": "Bearer tok-v1"},
	}, true)
	stdioEntry := testDSHLibraryMCPEntry(t, chatmodel.NewID(), "Local Tooling", library.MCPConfig{
		Transport: "stdio",
		Command:   "/bin/sh",
		Args:      []string{"-c", "echo ok"},
		Env:       map[string]string{"API_KEY": "env-secret-v1"},
	}, true)

	specs, err := dshLibraryMCPSpecs(AgentRequest{
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: workdir,
		Library:          library.Runtime{MCPs: []library.Entry{httpEntry, stdioEntry}},
	})
	if err != nil {
		t.Fatalf("dshLibraryMCPSpecs valid HTTP+stdio: %v", err)
	}
	if len(specs) != 2 {
		t.Fatalf("expected 2 specs, got %d", len(specs))
	}
	if specs[0].Transport != "streamable-http" || specs[0].URL != "http://127.0.0.1:8080/mcp" || specs[0].ToolLoading != "eager" {
		t.Fatalf("unexpected HTTP spec: %+v", specs[0])
	}
	if specs[0].ServerName != "lib_docs_search" || !dshMCPServerNamePattern.MatchString(specs[0].ServerName) {
		t.Fatalf("unexpected HTTP server name: %q", specs[0].ServerName)
	}
	if specs[0].Headers["Authorization"] != "Bearer tok-v1" || specs[0].ResourceRevision == "" || specs[0].CredentialRevision == "" {
		t.Fatalf("HTTP spec missing headers or revisions: %+v", specs[0])
	}
	if specs[1].Transport != "stdio" || specs[1].Command != "/bin/sh" || specs[1].Cwd != resolvedWorkdir || specs[1].ToolLoading != "eager" {
		t.Fatalf("unexpected stdio spec: %+v", specs[1])
	}
	if specs[1].Env["API_KEY"] != "env-secret-v1" || specs[1].ServerName != "lib_local_tooling" {
		t.Fatalf("unexpected stdio env/name: %+v", specs[1])
	}

	// Credential update keeps ServerName stable while changing CredentialRevision and ReuseKey.
	httpUpdated := testDSHLibraryMCPEntry(t, httpEntry.ID, httpEntry.Name, library.MCPConfig{
		Transport: "http",
		URL:       "http://127.0.0.1:8080/mcp",
		Headers:   map[string]string{"Authorization": "Bearer tok-v2"},
	}, true)
	updatedSpecs, err := dshLibraryMCPSpecs(AgentRequest{
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: workdir,
		Library:          library.Runtime{MCPs: []library.Entry{httpUpdated}},
	})
	if err != nil {
		t.Fatalf("dshLibraryMCPSpecs updated HTTP: %v", err)
	}
	if updatedSpecs[0].ServerName != specs[0].ServerName {
		t.Fatalf("expected stable ServerName %q, got %q", specs[0].ServerName, updatedSpecs[0].ServerName)
	}
	if updatedSpecs[0].CredentialRevision == specs[0].CredentialRevision {
		t.Fatal("expected CredentialRevision to change after token rotation")
	}
	if updatedSpecs[0].ReuseKey() == specs[0].ReuseKey() {
		t.Fatal("expected ReuseKey to change after token rotation")
	}

	// SSE transport must be explicitly rejected without silent omission.
	sseEntry := testDSHLibraryMCPEntry(t, chatmodel.NewID(), "Legacy SSE", library.MCPConfig{
		Transport: "sse",
		URL:       "http://127.0.0.1:8080/sse",
	}, true)
	if _, err := dshLibraryMCPSpecs(AgentRequest{
		Backend: chatmodel.BackendDSH,
		Library: library.Runtime{MCPs: []library.Entry{httpEntry, sseEntry}},
	}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "sse") {
		t.Fatalf("expected explicit SSE rejection error, got %v", err)
	}

	// Disabled entry must be explicitly rejected.
	disabledEntry := testDSHLibraryMCPEntry(t, chatmodel.NewID(), "Disabled MCP", library.MCPConfig{
		Transport: "http",
		URL:       "http://127.0.0.1:8080/disabled",
	}, false)
	if _, err := dshLibraryMCPSpecs(AgentRequest{
		Backend: chatmodel.BackendDSH,
		Library: library.Runtime{MCPs: []library.Entry{disabledEntry}},
	}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "disabled") {
		t.Fatalf("expected explicit disabled rejection error, got %v", err)
	}

	// Reserved name "spool_code_mode" must never collide with host Code Mode.
	reservedEntry := testDSHLibraryMCPEntry(t, chatmodel.NewID(), "spool_code_mode", library.MCPConfig{
		Transport: "http",
		URL:       "http://127.0.0.1:8080/reserved",
	}, true)
	reservedSpecs, err := dshLibraryMCPSpecs(AgentRequest{
		Backend: chatmodel.BackendDSH,
		Library: library.Runtime{MCPs: []library.Entry{reservedEntry}},
	})
	if err != nil {
		t.Fatalf("reserved-like name should map safely: %v", err)
	}
	if reservedSpecs[0].ServerName == "spool_code_mode" || !dshMCPServerNamePattern.MatchString(reservedSpecs[0].ServerName) {
		t.Fatalf("unexpected ServerName for spool_code_mode entry: %q", reservedSpecs[0].ServerName)
	}

	// Pure non-ASCII and long names stay within 32 chars and remain distinct.
	zhA := testDSHLibraryMCPEntry(t, chatmodel.NewID(), "文档检索服务", library.MCPConfig{Transport: "http", URL: "http://127.0.0.1:8080/a"}, true)
	zhB := testDSHLibraryMCPEntry(t, chatmodel.NewID(), "代码分析服务", library.MCPConfig{Transport: "http", URL: "http://127.0.0.1:8080/b"}, true)
	longA := testDSHLibraryMCPEntry(t, chatmodel.NewID(), "enterprise-knowledge-graph-search-service-alpha", library.MCPConfig{Transport: "http", URL: "http://127.0.0.1:8080/la"}, true)
	longB := testDSHLibraryMCPEntry(t, chatmodel.NewID(), "enterprise-knowledge-graph-search-service-beta", library.MCPConfig{Transport: "http", URL: "http://127.0.0.1:8080/lb"}, true)
	edgeSpecs, err := dshLibraryMCPSpecs(AgentRequest{
		Backend: chatmodel.BackendDSH,
		Library: library.Runtime{MCPs: []library.Entry{zhA, zhB, longA, longB}},
	})
	if err != nil {
		t.Fatalf("non-ASCII and long names failed: %v", err)
	}
	seen := map[string]bool{}
	for _, spec := range edgeSpecs {
		if len(spec.ServerName) > 32 || !dshMCPServerNamePattern.MatchString(spec.ServerName) {
			t.Fatalf("invalid derived server name: %q", spec.ServerName)
		}
		if seen[spec.ServerName] {
			t.Fatalf("unexpected collision for distinct names: %q", spec.ServerName)
		}
		seen[spec.ServerName] = true
	}

	// Display name collision (case-insensitive) and normalized ServerName collision are rejected.
	dupA := testDSHLibraryMCPEntry(t, chatmodel.NewID(), "Alpha Service", library.MCPConfig{Transport: "http", URL: "http://127.0.0.1:8080/1"}, true)
	dupB := testDSHLibraryMCPEntry(t, chatmodel.NewID(), "alpha_service", library.MCPConfig{Transport: "http", URL: "http://127.0.0.1:8080/2"}, true)
	if _, err := dshLibraryMCPSpecs(AgentRequest{
		Backend: chatmodel.BackendDSH,
		Library: library.Runtime{MCPs: []library.Entry{dupA, dupB}},
	}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "conflict") {
		t.Fatalf("expected server name conflict error, got %v", err)
	}

	// SummaryOnly / NotesOnly turns must never attach Library MCPs.
	summarySpecs, err := dshLibraryMCPSpecs(AgentRequest{
		Backend:     chatmodel.BackendDSH,
		SummaryOnly: true,
		Library:     library.Runtime{MCPs: []library.Entry{httpEntry, sseEntry}},
	})
	if err != nil || len(summarySpecs) != 0 {
		t.Fatalf("expected SummaryOnly to ignore Library MCPs, got specs=%+v err=%v", summarySpecs, err)
	}
}

func TestDSHLibrarySkillsMaterializationAndDirectory(t *testing.T) {
	skill := testDSHLibrarySkillEntry(t, chatmodel.NewID(), "audit-guide", "# Audit Guide\nSecret skill body text", true, true)
	secretMCP := testDSHLibraryMCPEntry(t, chatmodel.NewID(), "Secret MCP", library.MCPConfig{
		Transport: "http",
		URL:       "http://127.0.0.1:9999/mcp",
		Headers:   map[string]string{"Authorization": "Bearer ULTRA_SECRET_MCP_CREDENTIAL"},
	}, true)

	req := AgentRequest{
		ChatID:  chatmodel.NewID(),
		Backend: chatmodel.BackendDSH,
		Prompt:  "Help audit this module",
		Library: library.Runtime{
			MCPs:   []library.Entry{secretMCP},
			Skills: []library.Entry{skill},
		},
	}

	lib, cleanup, err := prepareDSHLibrarySkills(context.Background(), req)
	if err != nil {
		t.Fatalf("prepareDSHLibrarySkills: %v", err)
	}
	defer cleanup()
	if lib == nil || len(lib.skills) != 1 || len(lib.roots) != 1 {
		t.Fatalf("unexpected materialized agentLibrary: %+v", lib)
	}

	// Verify zero MCP secrets were written into the materialized directory tree.
	skillDir := lib.roots[0]
	if err := filepath.WalkDir(filepath.Dir(filepath.Dir(skillDir)), func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(raw), "ULTRA_SECRET_MCP_CREDENTIAL") {
			t.Fatalf("MCP credential leaked into materialized skill file %s", path)
		}
		return nil
	}); err != nil {
		t.Fatalf("walk materialized dir: %v", err)
	}

	// Wire into DSHRunner and Runner.LibrarySkillDirectory to verify lifecycle gating.
	dshRunner := NewDSHRunner()
	defer dshRunner.Close()
	turnCtx, cancelTurn := context.WithCancel(context.Background())
	defer cancelTurn()

	dshRunner.mu.Lock()
	dshRunner.chats[req.ChatID] = &dshChat{
		busy:    true,
		turnCtx: turnCtx,
	}
	dshRunner.mu.Unlock()
	dshRunner.setDSHChatLibrary(req.ChatID, lib)

	dispatchRunner := &Runner{DSH: dshRunner}
	dir, err := dispatchRunner.LibrarySkillDirectory(req.ChatID, skill.ID, skill.Revision)
	if err != nil {
		t.Fatalf("Runner.LibrarySkillDirectory active DSH turn: %v", err)
	}
	if dir != skillDir {
		t.Fatalf("got skill dir %q, want %q", dir, skillDir)
	}
	if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil {
		t.Fatalf("expected SKILL.md in materialized dir: %v", err)
	}

	// Stale revision must fail.
	if _, err := dispatchRunner.LibrarySkillDirectory(req.ChatID, skill.ID, strings.Repeat("0", 64)); err == nil {
		t.Fatal("expected stale revision lookup to fail")
	}
	// Cancelled turn must fail.
	cancelTurn()
	if _, err := dispatchRunner.LibrarySkillDirectory(req.ChatID, skill.ID, skill.Revision); err == nil {
		t.Fatal("expected cancelled turn lookup to fail")
	}
	// Idle (non-busy) chat must fail even with non-cancelled ctx.
	dshRunner.mu.Lock()
	dshRunner.chats[req.ChatID].turnCtx = context.Background()
	dshRunner.chats[req.ChatID].busy = false
	dshRunner.mu.Unlock()
	if _, err := dispatchRunner.LibrarySkillDirectory(req.ChatID, skill.ID, skill.Revision); err == nil {
		t.Fatal("expected idle chat lookup to fail")
	}
	// Clearing library and running cleanup removes files on disk.
	dshRunner.clearDSHChatLibrary(req.ChatID, lib)
	cleanup()
	if _, err := os.Stat(skillDir); !os.IsNotExist(err) {
		t.Fatalf("expected materialized skill dir to be removed after cleanup, err=%v", err)
	}
}

func TestDSHLibraryPromptWrappingAndIsolation(t *testing.T) {
	skillBody := "UNIQUE_SKILL_BODY_MUST_NEVER_BE_IN_PROMPT"
	skill := testDSHLibrarySkillEntry(t, chatmodel.NewID(), "release-check", skillBody, true, true)
	nonInvocable := testDSHLibrarySkillEntry(t, chatmodel.NewID(), "background-only", "BG_SECRET", false, true)

	// 1. Ordinary prompt gets safe metadata catalog only (zero body) and round-trips cleanly.
	wrapped, err := dshLibraryPrompt(AgentRequest{
		Backend: chatmodel.BackendDSH,
		Prompt:  "Check the release artifacts",
		Library: library.Runtime{Skills: []library.Entry{skill, nonInvocable}},
	})
	if err != nil {
		t.Fatalf("dshLibraryPrompt ordinary: %v", err)
	}
	if !strings.Contains(wrapped, skill.ID) || !strings.Contains(wrapped, "library.skill") {
		t.Fatalf("expected catalog metadata and loader instructions, got: %s", wrapped)
	}
	if strings.Contains(wrapped, skillBody) || strings.Contains(wrapped, "BG_SECRET") || strings.Contains(wrapped, "secret-script-body") {
		t.Fatalf("SKILL.md or script body leaked into prompt: %s", wrapped)
	}
	if got := stripDSHLibraryPrompt(wrapped); got != "Check the release artifacts" {
		t.Fatalf("stripDSHLibraryPrompt ordinary = %q, want original prompt", got)
	}

	// 2. Explicit /library:<id> prompt wraps with catalog + directive (zero body) and round-trips.
	explicitCmd := "/library:" + skill.ID + " verify checksums"
	wrappedExplicit, err := dshLibraryPrompt(AgentRequest{
		Backend: chatmodel.BackendDSH,
		Prompt:  explicitCmd,
		Library: library.Runtime{Skills: []library.Entry{skill}},
	})
	if err != nil {
		t.Fatalf("dshLibraryPrompt explicit: %v", err)
	}
	if strings.Contains(wrappedExplicit, skillBody) {
		t.Fatalf("SKILL.md body leaked into explicit skill prompt: %s", wrappedExplicit)
	}
	if got := stripDSHLibraryPrompt(wrappedExplicit); got != explicitCmd {
		t.Fatalf("stripDSHLibraryPrompt explicit = %q, want %q", got, explicitCmd)
	}

	explicitNoArgs := "/library:" + skill.ID
	wrappedNoArgs, err := dshLibraryPrompt(AgentRequest{
		Backend: chatmodel.BackendDSH,
		Prompt:  explicitNoArgs,
		Library: library.Runtime{Skills: []library.Entry{skill}},
	})
	if err != nil {
		t.Fatalf("dshLibraryPrompt explicit no args: %v", err)
	}
	if got := stripDSHLibraryPrompt(wrappedNoArgs); got != explicitNoArgs {
		t.Fatalf("stripDSHLibraryPrompt explicit no args = %q, want %q", got, explicitNoArgs)
	}

	// 3. Invalid or non-user-invocable /library:<id> must fail with no prompt fallback.
	if _, err := dshLibraryPrompt(AgentRequest{
		Backend: chatmodel.BackendDSH,
		Prompt:  "/library:" + nonInvocable.ID,
		Library: library.Runtime{Skills: []library.Entry{nonInvocable}},
	}); err == nil {
		t.Fatal("expected non-user-invocable /library:<id> to fail")
	}
	if _, err := dshLibraryPrompt(AgentRequest{
		Backend: chatmodel.BackendDSH,
		Prompt:  "/library:" + chatmodel.NewID(),
		Library: library.Runtime{},
	}); err == nil {
		t.Fatal("expected unknown /library:<id> with empty skills to fail instead of falling back")
	}

	// 4. Native DSH slash commands and native skills must never be wrapped.
	for _, nativePrompt := range []string{"/plan draft architecture", "/goal ship 4B", "/compact", "/native-skill arg1"} {
		got, err := dshLibraryPrompt(AgentRequest{
			Backend: chatmodel.BackendDSH,
			Prompt:  nativePrompt,
			Library: library.Runtime{Skills: []library.Entry{skill}},
		})
		if err != nil {
			t.Fatalf("native slash %q returned error: %v", nativePrompt, err)
		}
		if got != nativePrompt {
			t.Fatalf("native slash %q was modified: %q", nativePrompt, got)
		}
	}

	// 5. Spoofed/unmatched text passes through stripDSHLibraryPrompt untouched.
	spoofed := dshLibraryPromptHeader + "not-json\n\nUser message:\nhi"
	if got := stripDSHLibraryPrompt(spoofed); got != spoofed {
		t.Fatalf("malformed header should not be stripped: %q", got)
	}
}

func TestDSHLibraryBridgeInstalledE2E(t *testing.T) {
	binary := strings.TrimSpace(os.Getenv("SPOOL_DSH_TEST_BIN"))
	if binary == "" {
		t.Skip("SPOOL_DSH_TEST_BIN not set; skipping real DSH 0.3.0-rc.3 Library MCP E2E")
	}

	root := t.TempDir()
	dshHome := filepath.Join(root, "dsh-home")
	xdgHome := filepath.Join(root, "xdg-config")
	workdir := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workdir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DSH_HOME", dshHome)
	t.Setenv("XDG_CONFIG_HOME", xdgHome)

	const (
		tokenV1     = "DSH_LIB_HTTP_SECRET_TOKEN_V1"
		tokenV2     = "DSH_LIB_HTTP_SECRET_TOKEN_V2"
		stdioSecret = "DSH_LIB_STDIO_SECRET_ENV_V1"
	)

	jsBin, err := exec.LookPath("bun")
	if err != nil {
		jsBin, err = exec.LookPath("node")
		if err != nil {
			t.Skip("neither bun nor node found in PATH")
		}
	}
	httpServer := newTestStreamableMCPServer(t)
	httpServer.SetToken(tokenV1, []testMCPTool{{Name: "docs_search", Description: "Search docs", ReplyPrefix: "v1"}})
	stdioScript := writeTestStdioMCPServerScript(t)

	httpID := chatmodel.NewID()
	stdioID := chatmodel.NewID()
	httpEntryV1 := testDSHLibraryMCPEntry(t, httpID, "Bridge Docs HTTP", library.MCPConfig{
		Transport: "http",
		URL:       httpServer.server.URL,
		Headers:   map[string]string{"Authorization": "Bearer " + tokenV1},
	}, true)
	stdioEntry := testDSHLibraryMCPEntry(t, stdioID, "Bridge Helper Stdio", library.MCPConfig{
		Transport: "stdio",
		Command:   jsBin,
		Args:      []string{stdioScript},
		Env:       map[string]string{"SPOOL_STDIO_SECRET": stdioSecret},
	}, true)

	specsV1, err := dshLibraryMCPSpecs(AgentRequest{
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: workdir,
		Library:          library.Runtime{MCPs: []library.Entry{httpEntryV1, stdioEntry}},
	})
	if err != nil {
		t.Fatalf("build V1 library specs: %v", err)
	}

	runner := NewDSHRunner()
	runner.ConfigureDSH(binary, "")
	runner.ConfigureDSHMCPBridge(true)
	defer runner.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	state, err := runner.Prepare(ctx, AgentRequest{
		ChatID:           chatmodel.NewID(),
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: workdir,
	})
	if err != nil {
		t.Fatalf("Prepare isolated DSH session: %v", err)
	}

	// 1. Mount both HTTP and stdio Library MCPs onto the real DSH session.
	syncV1, err := runner.DSHSyncSessionMCPs(ctx, state.NativeSessionID, specsV1)
	if err != nil {
		t.Fatalf("DSHSyncSessionMCPs V1 (HTTP+stdio): %v", err)
	}
	if len(syncV1.Servers) != 2 {
		t.Fatalf("expected 2 mounted Library MCP servers, got %+v", syncV1.Servers)
	}
	for _, srv := range syncV1.Servers {
		if srv.State != "connected" || srv.ToolCount < 1 {
			t.Fatalf("expected connected server with tools, got %+v", srv)
		}
	}

	// 2. Credential rotation: revoke V1, update HTTP token V1 -> V2, and verify in-place replacement.
	httpServer.RevokeToken(tokenV1)
	httpServer.SetToken(tokenV2, []testMCPTool{{Name: "docs_search_v2", Description: "Search docs v2", ReplyPrefix: "v2"}})
	httpEntryV2 := testDSHLibraryMCPEntry(t, httpID, "Bridge Docs HTTP", library.MCPConfig{
		Transport: "http",
		URL:       httpServer.server.URL,
		Headers:   map[string]string{"Authorization": "Bearer " + tokenV2},
	}, true)
	specsV2, err := dshLibraryMCPSpecs(AgentRequest{
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: workdir,
		Library:          library.Runtime{MCPs: []library.Entry{httpEntryV2, stdioEntry}},
	})
	if err != nil {
		t.Fatalf("build V2 library specs: %v", err)
	}
	if specsV2[0].ServerName != specsV1[0].ServerName || specsV2[0].ReuseKey() == specsV1[0].ReuseKey() {
		t.Fatalf("expected same ServerName and changed ReuseKey after credential update: v1=%+v v2=%+v", specsV1[0], specsV2[0])
	}
	if specsV2[1].ReuseKey() != specsV1[1].ReuseKey() {
		t.Fatal("expected unchanged stdio ReuseKey to stay identical")
	}

	syncV2, err := runner.DSHSyncSessionMCPs(ctx, state.NativeSessionID, specsV2)
	if err != nil {
		t.Fatalf("DSHSyncSessionMCPs V2 (rotated HTTP token): %v", err)
	}
	if len(syncV2.Servers) != 2 {
		t.Fatalf("expected 2 connected servers after rotation, got %+v", syncV2.Servers)
	}
	for _, srv := range syncV2.Servers {
		if srv.State != "connected" {
			t.Fatalf("expected connected server after rotation, got %+v", srv)
		}
	}

	// 3. Partial unmount (drop HTTP, keep stdio) then full unmount.
	syncStdioOnly, err := runner.DSHSyncSessionMCPs(ctx, state.NativeSessionID, specsV2[1:])
	if err != nil {
		t.Fatalf("DSHSyncSessionMCPs partial unmount: %v", err)
	}
	if len(syncStdioOnly.Servers) != 1 || syncStdioOnly.Servers[0].ServerName != specsV2[1].ServerName {
		t.Fatalf("expected only stdio server remaining, got %+v", syncStdioOnly.Servers)
	}

	unmount, err := runner.DSHUnmountSessionMCPs(ctx, state.NativeSessionID, false)
	if err != nil || !unmount.CloseConfirmed {
		t.Fatalf("DSHUnmountSessionMCPs failed: res=%+v err=%v", unmount, err)
	}
	statusAfter, err := runner.DSHSessionMCPStatus(ctx, state.NativeSessionID)
	if err != nil {
		t.Fatalf("DSHSessionMCPStatus after unmount: %v", err)
	}
	if len(statusAfter.Servers) != 0 {
		t.Fatalf("expected 0 mounted servers after unmount, got %+v", statusAfter.Servers)
	}

	// 4. Audit DSH_HOME and XDG_CONFIG_HOME to confirm zero Library MCP credentials persisted on disk.
	for _, scanRoot := range []string{dshHome, xdgHome} {
		if _, err := os.Stat(scanRoot); os.IsNotExist(err) {
			continue
		}
		if err := filepath.WalkDir(scanRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() {
				return walkErr
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			text := string(raw)
			for _, forbidden := range []string{tokenV1, tokenV2, stdioSecret, httpServer.server.URL} {
				if strings.Contains(text, forbidden) {
					t.Fatalf("Library MCP credential/URL %q persisted to %s", forbidden, path)
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("audit persistence under %s: %v", scanRoot, err)
		}
	}
}
