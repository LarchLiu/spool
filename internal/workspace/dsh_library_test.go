package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"spool/internal/agent"
	"spool/internal/library"
	chatmodel "spool/internal/model"
)

func saveTestLibraryMCP(t *testing.T, store *Store, name string, cfg library.MCPConfig, enabled bool) library.Entry {
	t.Helper()
	entry, err := store.SaveLibraryItem(library.Entry{
		Kind:        library.KindMCP,
		Name:        name,
		Description: "MCP " + name,
		Enabled:     enabled,
		MCP:         &cfg,
	})
	if err != nil {
		t.Fatalf("save library MCP %s: %v", name, err)
	}
	return entry
}

func saveTestLibrarySkill(t *testing.T, store *Store, name, body string, userInvocable, enabled bool) library.Entry {
	t.Helper()
	invocable := "false"
	if userInvocable {
		invocable = "true"
	}
	skillMD := "---\nname: " + name + "\ndescription: Skill " + name + "\nuser-invocable: " + invocable + "\n---\n\n" + body + "\n"
	entry, err := store.SaveLibraryItem(library.Entry{
		Kind:        library.KindSkill,
		Name:        name,
		Description: "Skill " + name,
		Enabled:     enabled,
		Skill: &library.Skill{
			Name:        name,
			Description: "Skill " + name,
			Files: []library.File{
				{Path: "SKILL.md", Content: []byte(skillMD)},
				{Path: "scripts/tool.sh", Content: []byte("#!/bin/sh\necho ok\n"), Executable: true},
			},
		},
	})
	if err != nil {
		t.Fatalf("save library skill %s: %v", name, err)
	}
	return entry
}

func bindTestProjectLibrary(t *testing.T, store *Store, projectID string, bindings library.Bindings) {
	t.Helper()
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := saveProjectLibraryBindings(tx, projectID, &bindings); err != nil {
		t.Fatalf("save project library bindings: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func dshLibraryTestEnv(t *testing.T, username string) (*Store, User, Project, chatmodel.Session) {
	t.Helper()
	store := testStore(t)
	user := testUser(t, store, username)
	project := testProject(t, store, user)
	if err := store.saveAgent(AgentInfo{Backend: chatmodel.BackendDSH, Enabled: true, Installed: true}); err != nil {
		t.Fatal(err)
	}
	chat, err := store.CreateChat(user.ID, project.ID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}
	return store, user, project, chat
}

type stubDSHSkillDirectoryRunner struct {
	*agent.Runner
	dirs map[string]string
}

func (s *stubDSHSkillDirectoryRunner) LibrarySkillDirectory(chat, id, revision string) (string, error) {
	if dir, ok := s.dirs[chat+"\x00"+id+"\x00"+revision]; ok {
		return dir, nil
	}
	return s.Runner.LibrarySkillDirectory(chat, id, revision)
}

func TestDSHLibraryCapabilitiesGatedByBridge(t *testing.T) {
	off := dshSessionCapabilitiesFor(false)
	if off.MCP || off.LibraryMCP || off.LibraryStdio || off.LibrarySSE || off.LibrarySkills {
		t.Fatalf("bridge-off capabilities must keep all Library/MCP flags false: %+v", off)
	}
	on := dshSessionCapabilitiesFor(true)
	if !on.MCP || !on.LibraryMCP || !on.LibraryStdio || on.LibrarySSE || !on.LibrarySkills {
		t.Fatalf("bridge-on capabilities must publish HTTP+stdio+Skills and keep LibrarySSE=false: %+v", on)
	}

	store, user, _, chat := dshLibraryTestEnv(t, "dsh-cap-user")
	runner := agent.NewRunner(agent.NewCLIRunner(), nil)
	app := NewApp(store, runner, "", "")
	t.Cleanup(func() { _ = app.Close() })

	_, identity, err := store.login(user.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	fetchCaps := func(header string) chatmodel.AgentCapabilities {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/chats/"+chat.ID+"/agent", nil)
		req.Header.Set("X-Spool-Client-Capabilities", header)
		rec := httptest.NewRecorder()
		app.dshAgentResponse(rec, req, identity, chat, "agent")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET agent status=%d body=%s", rec.Code, rec.Body.String())
		}
		var state chatmodel.AgentState
		if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
			t.Fatal(err)
		}
		return state.Capabilities
	}

	modernCaps := "agent-profiles-v1, dsh-native-v1, dsh-library-v1"
	legacyCaps := "agent-profiles-v1, dsh-native-v1"

	capsDefault := fetchCaps(modernCaps)
	if !capsDefault.MCP || !capsDefault.LibraryMCP || !capsDefault.LibraryStdio || capsDefault.LibrarySSE || !capsDefault.LibrarySkills {
		t.Fatalf("默认 bridge 应提供 HTTP／stdio／Skills 能力但不提供 SSE：%+v", capsDefault)
	}
	app.configMu.Lock()
	app.settings.DSHMCPBridgeEnabled = false
	app.configMu.Unlock()

	capsOff := fetchCaps(modernCaps)
	if capsOff.LibraryMCP || capsOff.LibrarySkills || capsOff.MCP {
		t.Fatalf("expected bridge-off /agent capabilities to hide Library: %+v", capsOff)
	}

	app.configMu.Lock()
	app.settings.DSHMCPBridgeEnabled = true
	app.configMu.Unlock()

	capsOn := fetchCaps(modernCaps)
	if !capsOn.MCP || !capsOn.LibraryMCP || !capsOn.LibraryStdio || capsOn.LibrarySSE || !capsOn.LibrarySkills {
		t.Fatalf("expected bridge-on /agent capabilities to advertise HTTP+stdio+Skills without SSE: %+v", capsOn)
	}

	// Legacy client without dsh-library-v1 must not receive Library capability flags.
	capsLegacy := fetchCaps(legacyCaps)
	if capsLegacy.LibraryMCP || capsLegacy.LibraryStdio || capsLegacy.LibrarySSE || capsLegacy.LibrarySkills {
		t.Fatalf("expected legacy client without dsh-library-v1 to hide Library flags: %+v", capsLegacy)
	}

	// Store.Agents() must dynamically reflect runtime DSHMCPBridgeEnabled changes for ready DSH.
	readyDSH := AgentInfo{
		Backend:        chatmodel.BackendDSH,
		Enabled:        true,
		Installed:      true,
		DiscoveryState: "ready",
		Capabilities:   &off,
	}
	if err := store.saveAgent(readyDSH); err != nil {
		t.Fatal(err)
	}
	baseSettings, err := store.Settings()
	if err != nil {
		t.Fatal(err)
	}
	baseSettings.DSHMCPBridgeEnabled = true
	if err := store.saveSettings(baseSettings, saveSettingsOptions{dshMCPBridgeSet: true}); err != nil {
		t.Fatal(err)
	}
	agentsOn, err := store.Agents()
	if err != nil {
		t.Fatal(err)
	}
	var dshOn *AgentInfo
	for i := range agentsOn {
		if agentsOn[i].Backend == chatmodel.BackendDSH {
			dshOn = &agentsOn[i]
		}
	}
	if dshOn == nil || dshOn.Capabilities == nil || !dshOn.Capabilities.MCP || !dshOn.Capabilities.LibraryMCP || !dshOn.Capabilities.LibraryStdio || dshOn.Capabilities.LibrarySSE || !dshOn.Capabilities.LibrarySkills {
		t.Fatalf("expected Store.Agents() to dynamically publish bridge-on DSH capabilities, got %+v", dshOn)
	}
	legacyReq := httptest.NewRequest(http.MethodGet, "/api/agents", nil)
	legacyReq.Header.Set("X-Spool-Client-Capabilities", legacyCaps)
	for _, item := range agentsForClient(legacyReq, agentsOn) {
		if item.Backend == chatmodel.BackendDSH && item.Capabilities != nil {
			if item.Capabilities.LibraryMCP || item.Capabilities.LibraryStdio || item.Capabilities.LibrarySSE || item.Capabilities.LibrarySkills {
				t.Fatalf("expected agentsForClient to strip Library flags for legacy client: %+v", item.Capabilities)
			}
		}
	}
	baseSettings.DSHMCPBridgeEnabled = false
	if err := store.saveSettings(baseSettings, saveSettingsOptions{dshMCPBridgeSet: true}); err != nil {
		t.Fatal(err)
	}
	agentsOff, err := store.Agents()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range agentsOff {
		if item.Backend == chatmodel.BackendDSH && item.Capabilities != nil {
			if item.Capabilities.MCP || item.Capabilities.LibraryMCP || item.Capabilities.LibraryStdio || item.Capabilities.LibrarySkills {
				t.Fatalf("expected Store.Agents() to dynamically clear bridge-off DSH capabilities: %+v", item.Capabilities)
			}
		}
	}
}

func TestDSHLibraryValidationMatrix(t *testing.T) {
	store, _, project, chat := dshLibraryTestEnv(t, "dsh-val-user")
	projectID := project.ID

	httpMCP := saveTestLibraryMCP(t, store, "Docs HTTP", library.MCPConfig{
		Transport: "http",
		URL:       "http://127.0.0.1:8080/mcp",
		Headers:   map[string]string{"Authorization": "Bearer secret"},
	}, true)
	stdioMCP := saveTestLibraryMCP(t, store, "Helper Stdio", library.MCPConfig{
		Transport: "stdio",
		Command:   "/bin/sh",
		Args:      []string{"-c", "echo ok"},
	}, true)
	sseMCP := saveTestLibraryMCP(t, store, "Legacy SSE", library.MCPConfig{
		Transport: "sse",
		URL:       "http://127.0.0.1:8080/sse",
	}, true)
	disabledMCP := saveTestLibraryMCP(t, store, "Disabled HTTP", library.MCPConfig{
		Transport: "http",
		URL:       "http://127.0.0.1:8080/disabled",
	}, true)
	conflictMCPA := saveTestLibraryMCP(t, store, "Team Docs", library.MCPConfig{
		Transport: "http",
		URL:       "http://127.0.0.1:8080/a",
	}, true)
	conflictMCPB := saveTestLibraryMCP(t, store, "team_docs", library.MCPConfig{
		Transport: "http",
		URL:       "http://127.0.0.1:8080/b",
	}, true)

	invocableSkill := saveTestLibrarySkill(t, store, "code-audit", "# Code Audit\nBody text", true, true)
	hiddenSkill := saveTestLibrarySkill(t, store, "auto-context", "# Auto Context\nBody text", false, true)
	disabledSkill := saveTestLibrarySkill(t, store, "disabled-guide", "# Disabled\nBody text", true, false)

	bindTestProjectLibrary(t, store, projectID, library.Bindings{
		MCPs:   []string{httpMCP.ID, stdioMCP.ID},
		Skills: []string{invocableSkill.ID, hiddenSkill.ID},
	})

	runner := agent.NewRunner(agent.NewCLIRunner(), nil)
	app := NewApp(store, runner, "", "")
	t.Cleanup(func() { _ = app.Close() })

	// 1. 显式关闭 bridge 后，拒绝项目默认 MCP、绑定 Skills 与 /library:<id>。
	app.configMu.Lock()
	app.settings.DSHMCPBridgeEnabled = false
	app.configMu.Unlock()
	if err := app.validateDSHInput(chat, messageInput{Message: "hello"}, chatmodel.CodexOptions{}); err == nil {
		t.Fatal("expected bridge OFF to reject DSH chat with Library resources")
	}
	if err := app.validateDSHInput(chat, messageInput{Message: "/library:" + invocableSkill.ID}, chatmodel.CodexOptions{}); err == nil {
		t.Fatal("expected bridge OFF to reject /library:<id>")
	}

	// 2. Enable bridge: project-default HTTP + stdio MCPs and bound Skills are allowed.
	app.configMu.Lock()
	app.settings.DSHMCPBridgeEnabled = true
	app.configMu.Unlock()

	if err := app.validateDSHInput(chat, messageInput{Message: "Summarize the project"}, chatmodel.CodexOptions{}); err != nil {
		t.Fatalf("expected bridge ON with HTTP+stdio project defaults to pass: %v", err)
	}

	// 3. Explicit /library:<id> passes even on an unprepared DSH chat (skips validateDSHSkill),
	//    while attachments, non-user-invocable, disabled, and unknown IDs are rejected.
	if err := app.validateDSHInput(chat, messageInput{Message: "/library:" + invocableSkill.ID + " inspect auth"}, chatmodel.CodexOptions{}); err != nil {
		t.Fatalf("expected valid /library:<id> on DSH chat to pass: %v", err)
	}
	if err := app.validateDSHInput(chat, messageInput{
		Message: "/library:" + invocableSkill.ID,
		files:   []uploadedAttachment{{Attachment: chatmodel.Attachment{Name: "a.txt"}}},
	}, chatmodel.CodexOptions{}); err == nil {
		t.Fatal("expected /library:<id> with attachments to be rejected")
	}
	for _, badCmd := range []string{
		"/library:" + hiddenSkill.ID,
		"/library:" + disabledSkill.ID,
		"/library:" + chatmodel.NewID(),
	} {
		if err := app.validateDSHInput(chat, messageInput{Message: badCmd}, chatmodel.CodexOptions{}); err == nil {
			t.Fatalf("expected %q to be rejected with no prompt fallback", badCmd)
		}
	}

	// 4. Selecting an SSE MCP must fail explicitly (never silently omitted).
	if _, err := store.UpdateChatLibraryMCP(chat.ID, sseMCP.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := app.validateDSHInput(chat, messageInput{Message: "hello"}, chatmodel.CodexOptions{}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "sse") {
		t.Fatalf("expected explicit SSE rejection, got %v", err)
	}
	if _, err := store.ResetChatLibraryMCPs(chat.ID); err != nil {
		t.Fatal(err)
	}

	// 5. Disabling an already-selected MCP must fail explicitly (never silently disappear).
	if _, err := store.UpdateChatLibraryMCP(chat.ID, disabledMCP.ID, true); err != nil {
		t.Fatal(err)
	}
	disabledMCP.Enabled = false
	if _, err := store.SaveLibraryItem(disabledMCP); err != nil {
		t.Fatal(err)
	}
	if err := app.validateDSHInput(chat, messageInput{Message: "hello"}, chatmodel.CodexOptions{}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "disabled") {
		t.Fatalf("expected explicit disabled MCP rejection, got %v", err)
	}
	if _, err := store.ResetChatLibraryMCPs(chat.ID); err != nil {
		t.Fatal(err)
	}

	// 6. Selecting a deleted (missing) MCP must fail explicitly (never silently disappear).
	tempMCP := saveTestLibraryMCP(t, store, "Temp MCP", library.MCPConfig{
		Transport: "http",
		URL:       "http://127.0.0.1:8080/temp",
	}, true)
	if _, err := store.UpdateChatLibraryMCP(chat.ID, tempMCP.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteLibraryItem(tempMCP.ID); err != nil {
		t.Fatal(err)
	}
	if err := app.validateDSHInput(chat, messageInput{Message: "hello"}, chatmodel.CodexOptions{}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "unavailable") {
		t.Fatalf("expected explicit missing MCP rejection, got %v", err)
	}
	if _, err := store.ResetChatLibraryMCPs(chat.ID); err != nil {
		t.Fatal(err)
	}

	// 7. Conflicting MCP server names must fail explicitly.
	if _, err := store.UpdateChatLibraryMCP(chat.ID, conflictMCPA.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateChatLibraryMCP(chat.ID, conflictMCPB.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := app.validateDSHInput(chat, messageInput{Message: "hello"}, chatmodel.CodexOptions{}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "conflict") {
		t.Fatalf("expected explicit MCP name conflict error, got %v", err)
	}
}

func TestDSHLibraryPermissionsCatalog(t *testing.T) {
	store, user, project, chat := dshLibraryTestEnv(t, "dsh-perm-user")
	projectID := project.ID

	httpMCP := saveTestLibraryMCP(t, store, "Docs HTTP", library.MCPConfig{Transport: "http", URL: "http://127.0.0.1:8080/mcp"}, true)
	sseMCP := saveTestLibraryMCP(t, store, "Legacy SSE", library.MCPConfig{Transport: "sse", URL: "http://127.0.0.1:8080/sse"}, true)
	invocableSkill := saveTestLibrarySkill(t, store, "review-pr", "# Review PR\nInstructions", true, true)
	hiddenSkill := saveTestLibrarySkill(t, store, "internal-only", "# Internal\nInstructions", false, true)
	bindTestProjectLibrary(t, store, projectID, library.Bindings{
		MCPs:   []string{httpMCP.ID},
		Skills: []string{invocableSkill.ID, hiddenSkill.ID},
	})

	runner := agent.NewRunner(agent.NewCLIRunner(), nil)
	app := NewApp(store, runner, "", "")
	t.Cleanup(func() { _ = app.Close() })

	fetchPerms := func(chatID, capsHeader string) map[string]any {
		t.Helper()
		url := "/api/permissions?project_id=" + projectID + "&backend=" + string(chatmodel.BackendDSH)
		if chatID != "" {
			url += "&chat_id=" + chatID
		}
		req := httptest.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("X-Spool-Client-Capabilities", capsHeader)
		rec := httptest.NewRecorder()
		app.dshCommandsResponse(rec, req, user.ID, projectID, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET permissions (%s) status=%d body=%s", url, rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	modernCaps := "agent-profiles-v1, dsh-native-v1, dsh-library-v1"
	legacyCaps := "agent-profiles-v1, dsh-native-v1"

	// 显式关闭 bridge 后，不提供 Library 目录与 library:<id> 命令。
	app.configMu.Lock()
	app.settings.DSHMCPBridgeEnabled = false
	app.configMu.Unlock()
	offDraft := fetchPerms("", modernCaps)
	if _, exists := offDraft["library"]; exists {
		t.Fatalf("expected bridge OFF to omit library catalog, got %+v", offDraft["library"])
	}
	if rawCmds, _ := offDraft["commands"].([]any); len(rawCmds) != 0 {
		t.Fatalf("expected bridge OFF draft to have no library commands, got %+v", rawCmds)
	}

	// Bridge ON: draft (no chat_id) and unprepared chat both expose library catalog + user-invocable skill commands
	// to dsh-library-v1 clients, while legacy clients without dsh-library-v1 still receive clean native-only output.
	app.configMu.Lock()
	app.settings.DSHMCPBridgeEnabled = true
	app.configMu.Unlock()

	legacyDraft := fetchPerms("", legacyCaps)
	if _, exists := legacyDraft["library"]; exists {
		t.Fatalf("expected legacy client without dsh-library-v1 to omit library catalog, got %+v", legacyDraft["library"])
	}
	if rawCmds, _ := legacyDraft["commands"].([]any); len(rawCmds) != 0 {
		t.Fatalf("expected legacy client without dsh-library-v1 to omit library commands, got %+v", rawCmds)
	}

	for _, targetChat := range []string{"", chat.ID} {
		// Note: for chat.ID != "", dshCommandsResponse reads identity from session cookie,
		// so test the draft path via dshCommandsResponse and chat path via dshLibraryCatalogAndCommands.
		if targetChat != "" {
			// Verify native skills with colliding library:<id> names or aliases never duplicate tokens.
			nativeWithCollisions := []chatmodel.SlashCommand{
				{Name: "plan", Kind: "control", Scope: "native"},
				{Name: "custom-skill", Aliases: []string{"cs", "library:" + invocableSkill.ID, "LIBRARY:other"}, Kind: "skill", Scope: "native"},
				{Name: "LIBRARY:" + invocableSkill.ID, Kind: "skill", Scope: "native"},
			}
			libCat, merged, err := app.dshLibraryCatalogAndCommands(projectID, targetChat, nativeWithCollisions)
			if err != nil {
				t.Fatalf("dshLibraryCatalogAndCommands: %v", err)
			}
			if libCat == nil || libCat.Version != 1 || len(libCat.MCPs) != 2 {
				t.Fatalf("unexpected chat library catalog: %+v", libCat)
			}
			if len(merged) != 3 || merged[0].Name != "plan" || merged[1].Name != "custom-skill" || merged[2].Name != "library:"+invocableSkill.ID || merged[2].Scope != "library" {
				t.Fatalf("unexpected merged commands: %+v", merged)
			}
			if len(merged[1].Aliases) != 1 || merged[1].Aliases[0] != "cs" {
				t.Fatalf("expected library: aliases stripped from native skill, got %+v", merged[1].Aliases)
			}
			seen := map[string]bool{}
			for _, cmd := range merged {
				for _, tok := range append([]string{cmd.Name}, cmd.Aliases...) {
					key := strings.ToLower(tok)
					if seen[key] {
						t.Fatalf("duplicate case-insensitive token %q in merged commands: %+v", tok, merged)
					}
					seen[key] = true
				}
			}
			continue
		}
		onDraft := fetchPerms("", modernCaps)
		rawLib, ok := onDraft["library"].(map[string]any)
		if !ok || rawLib["version"] != float64(1) {
			t.Fatalf("expected version=1 library catalog when bridge ON, got %+v", onDraft["library"])
		}
		rawMCPs, _ := rawLib["mcps"].([]any)
		if len(rawMCPs) != 2 {
			t.Fatalf("expected 2 MCP entries (HTTP + SSE metadata), got %+v", rawMCPs)
		}
		foundSSE := false
		for _, item := range rawMCPs {
			m := item.(map[string]any)
			if m["id"] == sseMCP.ID && m["transport"] == "sse" {
				foundSSE = true
			}
		}
		if !foundSSE {
			t.Fatalf("expected SSE MCP transport metadata in catalog for client-side disable display: %+v", rawMCPs)
		}
		rawCmds, _ := onDraft["commands"].([]any)
		if len(rawCmds) != 1 {
			t.Fatalf("expected exactly 1 user-invocable library skill command, got %+v", rawCmds)
		}
		cmd := rawCmds[0].(map[string]any)
		if cmd["name"] != "library:"+invocableSkill.ID || cmd["scope"] != "library" {
			t.Fatalf("unexpected library command entry: %+v", cmd)
		}
	}
}

func TestDSHLibraryCodeModeSkillLoader(t *testing.T) {
	store, user, project, chat := dshLibraryTestEnv(t, "dsh-cm-user")
	boundSkill := saveTestLibrarySkill(t, store, "bound-guide", "# Bound Guide\nBound instructions body", false, true)
	explicitSkill := saveTestLibrarySkill(t, store, "explicit-guide", "# Explicit Guide\nExplicit instructions body", true, true)
	bindTestProjectLibrary(t, store, project.ID, library.Bindings{
		Skills: []string{boundSkill.ID},
	})

	forkChat, err := store.CreateChat(user.ID, project.ID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}

	materializedDir := t.TempDir()
	baseRunner := agent.NewRunner(agent.NewCLIRunner(), nil)
	runner := &stubDSHSkillDirectoryRunner{
		Runner: baseRunner,
		dirs: map[string]string{
			chat.ID + "\x00" + explicitSkill.ID + "\x00" + explicitSkill.Revision: materializedDir,
		},
	}
	app := NewApp(store, runner, "", "")
	t.Cleanup(func() {
		app.closeAgentMCP()
		_ = app.Close()
	})

	prompt := "/library:" + explicitSkill.ID + " audit module"
	turn, err := store.beginTurnBy(chat.ID, prompt, chatmodel.BackendDSH, "ask", nil, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	app.liveMu.Lock()
	app.live[chat.ID] = turn
	app.liveMu.Unlock()

	app.configMu.Lock()
	app.settings.DSHMCPBridgeEnabled = true
	app.configMu.Unlock()

	_, identity, err := store.login(user.Username, "test-password-2026")
	if err != nil {
		t.Fatalf("login test user: %v", err)
	}
	mcpInfo, revoke, err := app.agentMCPGrant(context.Background(), identity, chat.ID, turn.ID)
	if err != nil || mcpInfo == nil {
		t.Fatalf("mint grant: mcp=%+v err=%v", mcpInfo, err)
	}
	defer revoke()
	app.agentMCP.mu.Lock()
	grant := *app.agentMCP.grants[tokenHash(mcpInfo.Token)]
	app.agentMCP.mu.Unlock()
	grant.token = mcpInfo.Token

	// Bridge OFF: DSH must NOT receive library.skills / library.skill capabilities.
	app.configMu.Lock()
	app.settings.DSHMCPBridgeEnabled = false
	app.configMu.Unlock()
	if caps := app.librarySkillCodeModeCapabilities(grant); len(caps) != 0 {
		t.Fatalf("expected no library skill capabilities when bridge is OFF, got %d", len(caps))
	}

	// Bridge ON: DSH receives library.skills and library.skill capabilities.
	app.configMu.Lock()
	app.settings.DSHMCPBridgeEnabled = true
	app.configMu.Unlock()

	if _, _, _, err := app.codeModeLibrarySkillTurn(grant); err != nil {
		t.Fatalf("codeModeLibrarySkillTurn: %v", err)
	}
	caps := app.librarySkillCodeModeCapabilities(grant)
	if len(caps) != 2 || caps[0].ID != "library.skills" || caps[1].ID != "library.skill" {
		t.Fatalf("expected library.skills and library.skill capabilities for active DSH turn, got %+v", caps)
	}

	// 1. library.skills returns both bound and explicitly selected skills (safe metadata only).
	listRaw, err := caps[0].Call(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("call library.skills: %v", err)
	}
	listRes := listRaw.(codeModeLibrarySkillsResult)
	if listRes.Total != 2 || len(listRes.Skills) != 2 {
		t.Fatalf("expected 2 authorized skills (bound + explicit), got %+v", listRes)
	}

	// 1b. library.skill loads SKILL.md on demand with materialized private directory and file metadata.
	skillArgs, _ := json.Marshal(map[string]any{"id": explicitSkill.ID, "revision": explicitSkill.Revision})
	readRaw, err := caps[1].Call(context.Background(), skillArgs)
	if err != nil {
		t.Fatalf("call library.skill: %v", err)
	}
	readRes := readRaw.(codeModeLibrarySkillResult)
	if readRes.Directory != materializedDir || !strings.Contains(readRes.Content, "Explicit instructions body") {
		t.Fatalf("unexpected library.skill result: %+v", readRes)
	}
	if len(readRes.Files) != 2 {
		t.Fatalf("expected 2 skill files (SKILL.md + scripts/tool.sh), got %+v", readRes.Files)
	}
	// Stale revision must fail on library.skill.
	staleArgs, _ := json.Marshal(map[string]any{"id": explicitSkill.ID, "revision": strings.Repeat("0", 64)})
	if _, err := caps[1].Call(context.Background(), staleArgs); err == nil {
		t.Fatal("expected stale revision on library.skill to fail")
	}

	// 2. Verify library.skill rejects cross-chat/forked grant (re-authorization on fork/resume).
	forkGrant := grant
	forkGrant.chat = forkChat.ID
	if _, _, _, err := app.codeModeLibrarySkillTurn(forkGrant); err == nil {
		t.Fatal("expected forked chat ID with parent grant token to be rejected")
	}

	// 3. Ending the live turn immediately blocks library.skills and library.skill.
	app.liveMu.Lock()
	ended := app.live[chat.ID]
	ended.Status = chatmodel.StatusCompleted
	app.live[chat.ID] = ended
	app.liveMu.Unlock()
	if _, err := caps[0].Call(context.Background(), json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected ended DSH turn to reject library.skills call")
	}
}
