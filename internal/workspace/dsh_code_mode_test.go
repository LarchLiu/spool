package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/internal/wiki"
)

func dshCodeModeSetBridge(t *testing.T, service *Service, enabled bool) {
	t.Helper()
	if err := service.SetDSHMCPBridgeEnabled(enabled); err != nil {
		t.Fatalf("SetDSHMCPBridgeEnabled(%v): %v", enabled, err)
	}
}

func dshCodeModeRegisterAgent(t *testing.T, store *Store) {
	t.Helper()
	if err := store.saveAgent(AgentInfo{Backend: chatmodel.BackendDSH, Enabled: true, Installed: true}); err != nil {
		t.Fatalf("saveAgent(dsh): %v", err)
	}
}

func dshCodeModeActivateTurn(t *testing.T, app *App, identity authIdentity, chatID, prompt string) (*agent.MCPServer, agentMCPGrant, func(), chatmodel.Turn) {
	t.Helper()
	turn, err := app.store.beginTurnBy(chatID, prompt, chatmodel.BackendDSH, "ask", nil, identity.User.ID)
	if err != nil {
		t.Fatalf("beginTurnBy: %v", err)
	}
	app.liveMu.Lock()
	app.live[chatID] = turn
	app.liveMu.Unlock()

	mcp, release, err := app.agentMCPGrant(t.Context(), identity, chatID, turn.ID)
	if err != nil {
		t.Fatalf("agentMCPGrant: %v", err)
	}
	if mcp == nil {
		return nil, agentMCPGrant{}, release, turn
	}
	app.agentMCP.mu.Lock()
	grant := *app.agentMCP.grants[tokenHash(mcp.Token)]
	grant.steers = nil
	app.agentMCP.mu.Unlock()
	return mcp, grant, release, turn
}

func TestDSHCodeModeGatesAndDomainBoundaryMatrix(t *testing.T) {
	service, _ := settingsService(t)
	store := service.Store
	app := service.app
	t.Cleanup(app.closeAgentMCP)
	dshCodeModeRegisterAgent(t, store)

	admin := testUser(t, store, "dsh-cm-admin")
	// First user in fresh store is admin; second user is a non-admin member for role boundary checks.
	member := testUser(t, store, "dsh-cm-member")
	project := testProject(t, store, admin, member)

	// Seed a real Wiki document in the project directory.
	wikiFile := filepath.Join(project.Path, wiki.Directory, "overview.md")
	if err := os.MkdirAll(filepath.Dir(wikiFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wikiFile, []byte("# Overview\n\nDSH Code Mode architecture reference.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, adminID, err := store.login(admin.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	_, memberID, err := store.login(member.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}

	chat, err := store.CreateChat(admin.ID, project.ID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}

	// 默认开启时，普通用户会话直接获得受控 MCP；显式关闭仍立即生效。
	if !app.allowsAgentCodeMode(chat) {
		t.Fatal("默认 bridge 应允许普通用户 DSH 会话接入 Code Mode")
	}
	mcpDefault, _, releaseDefault, defaultTurn := dshCodeModeActivateTurn(t, app, adminID, chat.ID, "inspect project")
	releaseDefault()
	if mcpDefault == nil {
		t.Fatal("默认 bridge 应为普通用户 DSH 会话创建 MCP grant")
	}
	if err := store.finishTurn(chat.ID, defaultTurn.ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted, ""); err != nil {
		t.Fatal(err)
	}
	dshCodeModeSetBridge(t, service, false)

	// 1. 显式关闭 bridge 后，普通 DSH 会话不能使用 Code Mode。
	if allowsAgentCodeMode(chat) {
		t.Fatal("static allowsAgentCodeMode must keep returning false for DSH")
	}
	if app.allowsAgentCodeMode(chat) {
		t.Fatal("app.allowsAgentCodeMode must return false when DSHMCPBridgeEnabled is false")
	}
	mcpDisabled, _, releaseDisabled, _ := dshCodeModeActivateTurn(t, app, adminID, chat.ID, "inspect project")
	releaseDisabled()
	if mcpDisabled != nil {
		t.Fatalf("expected nil MCP grant when bridge is disabled, got %+v", mcpDisabled)
	}
	if _, err := app.codeModeCapabilities(agentMCPGrant{chat: chat.ID, identity: adminID, ctx: t.Context()}); err == nil {
		t.Fatal("expected codeModeCapabilities to reject DSH chat while bridge is disabled")
	}
	if err := store.finishTurn(chat.ID, app.live[chat.ID].ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted, ""); err != nil {
		t.Fatal(err)
	}

	// 2. Enable bridge via administrator switch.
	dshCodeModeSetBridge(t, service, true)
	if allowsAgentCodeMode(chat) {
		t.Fatal("static allowsAgentCodeMode must remain false for DSH even after bridge is enabled")
	}
	if !app.allowsAgentCodeMode(chat) {
		t.Fatal("app.allowsAgentCodeMode must allow ordinary user DSH chat when bridge is enabled")
	}

	// Non-ordinary DSH sessions must stay blocked even when bridge is enabled.
	blockedSessions := []struct {
		name string
		s    chatmodel.Session
	}{
		{"automation", chatmodel.Session{ID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, OriginKind: "user", AutomationChat: true}},
		{"project_plugin", chatmodel.Session{ID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, OriginKind: "user", ProjectPlugin: "issues"}},
		{"local_session", chatmodel.Session{ID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, OriginKind: "user", LocalSession: true}},
		{"local_origin", chatmodel.Session{ID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, OriginKind: "local"}},
		{"delegated_origin", chatmodel.Session{ID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, OriginKind: "agent_delegation"}},
	}
	for _, tc := range blockedSessions {
		if app.allowsAgentCodeMode(tc.s) {
			t.Fatalf("non-ordinary DSH session %s must be rejected", tc.name)
		}
	}

	// 3. Verify per-domain admission through the production dispatcher.
	mcp, grant, release, turn := dshCodeModeActivateTurn(t, app, adminID, chat.ID, "inspect project and settings")
	defer release()
	if mcp == nil || mcp.URL == "" || mcp.Token == "" {
		t.Fatal("expected active production MCP grant for enabled ordinary DSH chat")
	}

	caps, err := app.codeModeCapabilities(grant)
	if err != nil {
		t.Fatalf("codeModeCapabilities: %v", err)
	}
	capIDs := map[string]bool{}
	for _, cap := range caps {
		capIDs[cap.ID] = true
	}

	mustExpose := []string{
		"wiki.search", "wiki.read", "wiki.skill", "intelligent-ui.skill",
		"kanban.list", "kanban.read", "kanban.create", "kanban.update",
		"meetings.search", "meetings.status", "meetings.generate_dialogue", "meetings.generate_notes",
		"federation.projects", "federation.agents", "federation.delegate", "federation.task",
		"federation.send", "federation.inbox", "federation.approvals", "federation.review",
		"admin.settings.get", "admin.settings.status", "admin.settings.operations.list",
	}
	for _, id := range mustExpose {
		if !capIDs[id] {
			t.Fatalf("expected DSH Code Mode to expose %q; got %v", id, capIDs)
		}
	}

	// Exposed workflow capabilities still enforce their production schemas and
	// grants; listing one is never admission to create a task or generation.
	for _, id := range []string{"federation.delegate", "meetings.generate_dialogue", "meetings.generate_notes"} {
		if _, err := app.callCodeModeCapability(t.Context(), grant, id, json.RawMessage(`{}`)); err == nil {
			t.Fatalf("callCodeModeCapability(%q) accepted an invalid workflow request", id)
		}
	}
	searchFed, err := app.searchCodeMode(grant, json.RawMessage(`{"query":"federation","limit":10}`))
	if err != nil {
		t.Fatalf("searchCodeMode(federation): %v", err)
	}
	if len(searchFed.Capabilities) == 0 {
		t.Fatalf("searchCodeMode did not expose authorized federation capabilities for DSH: %+v", searchFed.Capabilities)
	}

	// Instructions describe supported workflows without bypassing confirmation.
	initReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, mcp.URL, bytes.NewReader([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)))
	initReq.Header.Set("Content-Type", "application/json")
	initReq.Header.Set("Authorization", "Bearer "+mcp.Token)
	initResp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 5 * time.Second}).Do(initReq)
	if err != nil {
		t.Fatalf("initialize request: %v", err)
	}
	var initBody struct {
		Result struct {
			Instructions string `json:"instructions"`
		} `json:"result"`
	}
	if err := json.NewDecoder(initResp.Body).Decode(&initBody); err != nil {
		initResp.Body.Close()
		t.Fatal(err)
	}
	initResp.Body.Close()
	if !strings.Contains(initBody.Result.Instructions, "federation.delegate") || !strings.Contains(initBody.Result.Instructions, "originating user must confirm") {
		t.Fatalf("DSH MCP instructions omitted workflow admission boundaries: %q", initBody.Result.Instructions)
	}

	// 4. Exercise real production capabilities across all allowed domains.
	wikiSearchRes, err := app.callCodeModeCapability(t.Context(), grant, "wiki.search", json.RawMessage(`{"query":"architecture"}`))
	if err != nil {
		t.Fatalf("wiki.search: %v", err)
	}
	rawWikiSearch, _ := json.Marshal(wikiSearchRes)
	if !strings.Contains(string(rawWikiSearch), "overview.md") {
		t.Fatalf("expected overview.md in wiki.search result, got %s", rawWikiSearch)
	}
	if _, err := app.callCodeModeCapability(t.Context(), grant, "wiki.read", json.RawMessage(`{"path":"overview.md"}`)); err != nil {
		t.Fatalf("wiki.read: %v", err)
	}
	if _, err := app.callCodeModeCapability(t.Context(), grant, "wiki.skill", json.RawMessage(`{"action":"ask"}`)); err != nil {
		t.Fatalf("wiki.skill(ask): %v", err)
	}

	createdRaw, err := app.callCodeModeCapability(t.Context(), grant, "kanban.create", json.RawMessage(`{"title":"DSH Kanban Card","description":"Created via DSH Code Mode"}`))
	if err != nil {
		t.Fatalf("kanban.create: %v", err)
	}
	createdBytes, _ := json.Marshal(createdRaw)
	var created struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	if err := json.Unmarshal(createdBytes, &created); err != nil || created.ID == "" {
		t.Fatalf("unexpected kanban.create output: %s", createdBytes)
	}
	if _, err := app.callCodeModeCapability(t.Context(), grant, "kanban.update", json.RawMessage(fmt.Sprintf(`{"id":%q,"version":%d,"status":"ready"}`, created.ID, created.Version))); err != nil {
		t.Fatalf("kanban.update: %v", err)
	}
	if _, err := app.callCodeModeCapability(t.Context(), grant, "kanban.read", json.RawMessage(fmt.Sprintf(`{"id":%q}`, created.ID))); err != nil {
		t.Fatalf("kanban.read: %v", err)
	}
	if _, err := app.callCodeModeCapability(t.Context(), grant, "meetings.search", json.RawMessage(`{"query":"standup"}`)); err != nil {
		t.Fatalf("meetings.search: %v", err)
	}
	if _, err := app.callCodeModeCapability(t.Context(), grant, "admin.settings.get", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("admin.settings.get: %v", err)
	}

	// 5. Cross-user & non-admin isolation: member cannot see admin capabilities, and cannot use admin's chat grant.
	memberChat, err := store.CreateChat(member.ID, project.ID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}
	_, memberGrant, memberRelease, _ := dshCodeModeActivateTurn(t, app, memberID, memberChat.ID, "member check")
	defer memberRelease()
	memberCaps, err := app.codeModeCapabilities(memberGrant)
	if err != nil {
		t.Fatalf("member codeModeCapabilities: %v", err)
	}
	for _, cap := range memberCaps {
		if strings.HasPrefix(cap.ID, "admin.") {
			t.Fatalf("non-admin member must not see admin capability %q", cap.ID)
		}
	}
	// Cross-turn tamper check.
	wrongTurn := grant
	wrongTurn.turn = chatmodel.NewID()
	if _, err := app.codeModeCapabilities(wrongTurn); err == nil {
		t.Fatal("mismatched turn ID must be rejected")
	}

	// 6. Disabling admin switch immediately blocks subsequent calls even on an active grant.
	dshCodeModeSetBridge(t, service, false)
	if _, err := app.callCodeModeCapability(t.Context(), grant, "kanban.list", json.RawMessage(`{}`)); err == nil {
		t.Fatal("disabling DSHMCPBridgeEnabled must immediately block existing DSH grant calls")
	}

	// Re-enable and verify ended turn rejection.
	dshCodeModeSetBridge(t, service, true)
	if err := store.finishTurn(chat.ID, turn.ID, agent.AgentResult{Text: "done"}, nil, chatmodel.StatusCompleted, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := app.codeModeCapabilities(grant); err == nil {
		t.Fatal("ended DSH turn must reject subsequent Code Mode calls")
	}
}

func TestDSHCodeModePlanModeAndWriteEpochAndRevocation(t *testing.T) {
	service, _ := settingsService(t)
	store := service.Store
	app := service.app
	t.Cleanup(app.closeAgentMCP)
	dshCodeModeRegisterAgent(t, store)
	dshCodeModeSetBridge(t, service, true)

	admin := testUser(t, store, "dsh-plan-admin")
	project := testProject(t, store, admin)
	_, identity, err := store.login(admin.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}

	// Case 1: Saved DSH permission=read-only starts grant in plan/read-only mode immediately.
	roChat, err := store.CreateChat(admin.ID, project.ID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.saveAgentConfigChoices(roChat.ID, chatmodel.AgentConfigSettings{
		"permission": json.RawMessage(`"read-only"`),
	}); err != nil {
		t.Fatal(err)
	}
	_, roGrant, roRelease, _ := dshCodeModeActivateTurn(t, app, identity, roChat.ID, "review board")
	defer roRelease()
	if !roGrant.plan || !roGrant.nativePlanning || roGrant.fixedReadOnly {
		t.Fatalf("expected initial nativePlanning=true, fixedReadOnly=false for read-only DSH chat, got %+v", roGrant)
	}
	if _, err := app.callCodeModeCapability(t.Context(), roGrant, "kanban.create", json.RawMessage(`{"title":"blocked"}`)); err == nil {
		t.Fatal("kanban.create must be blocked in read-only DSH mode")
	}
	caps, err := app.codeModeCapabilities(roGrant)
	if err != nil {
		t.Fatal(err)
	}
	for id, shouldExpose := range map[string]bool{"federation.approvals": true, "federation.inbox": true, "federation.review": false, "federation.send": false} {
		if exposed := slices.ContainsFunc(caps, func(cap codeModeCapability) bool { return cap.ID == id }); exposed != shouldExpose {
			t.Fatalf("read-only DSH capability %s: exposed=%t, want %t", id, exposed, shouldExpose)
		}
	}

	// Case 2: /plan <message> starts in plan mode; /plan off does not.
	planChat, err := store.CreateChat(admin.ID, project.ID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}
	_, planGrant, planRelease, planTurn := dshCodeModeActivateTurn(t, app, identity, planChat.ID, "/plan design refactor")
	if !planGrant.plan {
		t.Fatal("/plan <message> must start grant in plan=true")
	}
	planRelease()
	if err := store.finishTurn(planChat.ID, planTurn.ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted, ""); err != nil {
		t.Fatal(err)
	}

	// Case 3: Dynamic SetHostPlanning transitions + writeEpoch protection + revocation.
	mcp, grant, release, turn := dshCodeModeActivateTurn(t, app, identity, planChat.ID, "work on board")
	if grant.plan {
		t.Fatal("ordinary workspace-write DSH turn must start with plan=false")
	}
	setPlanning := app.agentMCPPlanningCallback(mcp, turn.ID)

	// Capture a snapshot of the grant before entering plan mode (simulates an in-flight write started pre-transition).
	staleGrant := grant

	// Enter plan mode dynamically via SetHostPlanning(true).
	setPlanning(true)
	searchInPlan, err := app.searchCodeMode(grant, json.RawMessage(`{"query":"kanban","limit":10}`))
	if err != nil {
		t.Fatalf("searchCodeMode in plan mode: %v", err)
	}
	for _, entry := range searchInPlan.Capabilities {
		if entry.Access != "read" {
			t.Fatalf("write capability %q leaked into search while in DSH plan mode", entry.ID)
		}
	}
	if _, err := app.callCodeModeCapability(t.Context(), grant, "kanban.create", json.RawMessage(`{"title":"blocked in plan"}`)); err == nil {
		t.Fatal("kanban.create must fail after SetHostPlanning(true)")
	}
	if _, err := app.callCodeModeCapability(t.Context(), grant, "wiki.skill", json.RawMessage(`{"action":"update"}`)); err == nil {
		t.Fatal("wiki.skill maintenance action must be blocked while in DSH plan mode")
	}
	if _, err := app.callCodeModeCapability(t.Context(), grant, "wiki.skill", json.RawMessage(`{"action":"ask"}`)); err != nil {
		t.Fatalf("wiki.skill(ask) must remain allowed in plan mode: %v", err)
	}

	// Exit plan mode dynamically via SetHostPlanning(false).
	setPlanning(false)

	// Stale pre-transition grant snapshot must NOT commit across writeEpoch transition!
	committedStale := false
	if err := app.agentMCP.commitWrite(t.Context(), staleGrant, func() error {
		committedStale = true
		return nil
	}); err == nil || committedStale {
		t.Fatalf("stale writeEpoch grant must not commit after plan mode round-trip: err=%v committed=%v", err, committedStale)
	}

	// Fresh call after exiting plan mode must succeed.
	if _, err := app.callCodeModeCapability(t.Context(), grant, "kanban.create", json.RawMessage(`{"title":"allowed after exit plan"}`)); err != nil {
		t.Fatalf("kanban.create should succeed after SetHostPlanning(false): %v", err)
	}

	// Revoke grant and confirm immediate HTTP 401 and commitWrite rejection.
	release()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, mcp.URL, bytes.NewReader([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+mcp.Token)
	resp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("post-revoke HTTP call: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after revocation, got %d", resp.StatusCode)
	}
	if err := app.agentMCP.commitWrite(t.Context(), grant, func() error { return nil }); err == nil {
		t.Fatal("commitWrite must fail after revocation")
	}
}

func TestDSHCodeModeInstalledRealDSHE2E(t *testing.T) {
	binary := strings.TrimSpace(os.Getenv("SPOOL_DSH_TEST_BIN"))
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for isolated real DSH 0.3.0-rc.3 Code Mode E2E")
	}

	root := t.TempDir()
	for _, dir := range []string{"home", "dsh", "xdg"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	dshHome := filepath.Join(root, "dsh")
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("USERPROFILE", filepath.Join(root, "home"))
	t.Setenv("DSH_HOME", dshHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "xdg"))
	for _, key := range []string{"DEEPSEEK_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "DEEPSEEK_AUTH_TOKEN"} {
		t.Setenv(key, "")
	}

	// Set up real Spool workspace with a project containing a Wiki document and a Kanban thread.
	service, _ := settingsService(t)
	store := service.Store
	app := service.app
	t.Cleanup(app.closeAgentMCP)
	dshCodeModeRegisterAgent(t, store)
	dshCodeModeSetBridge(t, service, true)

	admin := testUser(t, store, "dsh-e2e-admin")
	project := testProject(t, store, admin)
	const wikiSentinel = "DSH-WIKI-SENTINEL-4A-991"
	const threadTitle = "DSH Batch 4A Real E2E Thread"

	wikiPath := filepath.Join(project.Path, wiki.Directory, "architecture.md")
	if err := os.MkdirAll(filepath.Dir(wikiPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wikiPath, []byte("# Architecture\n\nToken: "+wikiSentinel+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, identity, err := store.login(admin.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	chat, err := store.CreateChat(admin.ID, project.ID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}
	mcp, grant, release, turn := dshCodeModeActivateTurn(t, app, identity, chat.ID, "Read our Kanban board and Wiki architecture sentinel via Spool Code Mode")
	defer release()
	if mcp == nil {
		t.Fatal("expected production MCP grant for real DSH E2E")
	}
	if _, err := app.callCodeModeCapability(t.Context(), grant, "kanban.create", json.RawMessage(fmt.Sprintf(`{"title":%q,"description":"Verify real DSH Code Mode end-to-end","acceptance":"Must read via MCP","priority":"P1"}`, threadTitle))); err != nil {
		t.Fatalf("seed planning thread: %v", err)
	}

	// Local loopback Anthropic Messages SSE model driving real spool_code_mode search -> execute -> final text.
	var step atomic.Int32
	var sawSearchResult atomic.Bool
	var sawExecuteResult atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer req.Body.Close()
		var payload struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
			Messages json.RawMessage `json:"messages"`
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			http.Error(w, "invalid model payload", http.StatusBadRequest)
			return
		}
		var searchTool, executeTool string
		for _, tool := range payload.Tools {
			if strings.Contains(tool.Name, "spool_code_mode") && strings.HasSuffix(tool.Name, "search") {
				searchTool = tool.Name
			}
			if strings.Contains(tool.Name, "spool_code_mode") && strings.HasSuffix(tool.Name, "execute") {
				executeTool = tool.Name
			}
		}
		if searchTool == "" || executeTool == "" {
			http.Error(w, fmt.Sprintf("spool_code_mode tools not mounted in DSH model catalog: %+v", payload.Tools), http.StatusInternalServerError)
			return
		}

		writeSSE := func(frames []struct {
			event string
			value any
		}) {
			w.Header().Set("Content-Type", "text/event-stream")
			for _, f := range frames {
				data, _ := json.Marshal(f.value)
				_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", f.event, data)
			}
		}

		callNum := step.Add(1)
		messagesText := string(payload.Messages)
		switch callNum {
		case 1:
			argsJSON := `{"query":"kanban","limit":10}`
			writeSSE([]struct {
				event string
				value any
			}{
				{"message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": "msg-1", "type": "message", "role": "assistant", "model": "deepseek-flash", "content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 10, "output_tokens": 0}}}},
				{"content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "tool_use", "id": "toolu_search_1", "name": searchTool, "input": map[string]any{}}}},
				{"content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": argsJSON}}},
				{"content_block_stop", map[string]any{"type": "content_block_stop", "index": 0}},
				{"message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "tool_use", "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 5}}},
				{"message_stop", map[string]any{"type": "message_stop"}},
			})
		case 2:
			if strings.Contains(messagesText, "kanban.list") && !strings.Contains(messagesText, "federation.delegate") {
				sawSearchResult.Store(true)
			}
			code := `const threads = await api.call("kanban.list", {});
const found = await api.call("wiki.search", { query: "` + wikiSentinel + `" });
const doc = await api.call("wiki.read", { path: found.hits[0].path, revision: found.revision });
return { title: threads.items[0].title, wikiPath: doc.path, hasSentinel: doc.content.includes("` + wikiSentinel + `") };`
			argsBytes, _ := json.Marshal(map[string]any{"code": code})
			writeSSE([]struct {
				event string
				value any
			}{
				{"message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": "msg-2", "type": "message", "role": "assistant", "model": "deepseek-flash", "content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 20, "output_tokens": 0}}}},
				{"content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "tool_use", "id": "toolu_exec_2", "name": executeTool, "input": map[string]any{}}}},
				{"content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": string(argsBytes)}}},
				{"content_block_stop", map[string]any{"type": "content_block_stop", "index": 0}},
				{"message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "tool_use", "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 10}}},
				{"message_stop", map[string]any{"type": "message_stop"}},
			})
		default:
			if strings.Contains(messagesText, threadTitle) && strings.Contains(messagesText, "architecture.md") && strings.Contains(messagesText, "true") {
				sawExecuteResult.Store(true)
			}
			writeSSE([]struct {
				event string
				value any
			}{
				{"message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": "msg-3", "type": "message", "role": "assistant", "model": "deepseek-flash", "content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 30, "output_tokens": 0}}}},
				{"content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}}},
				{"content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": "Verified Kanban thread and Wiki sentinel via Spool Code Mode."}}},
				{"content_block_stop", map[string]any{"type": "content_block_stop", "index": 0}},
				{"message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 10}}},
				{"message_stop", map[string]any{"type": "message_stop"}},
			})
		}
	}))
	defer provider.Close()
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")

	dshRunner := agent.NewDSHRunner()
	dshRunner.ConfigureDSH(binary, "")
	dshRunner.ConfigureDSHMCPBridge(true)
	defer dshRunner.Close()

	e2eCtx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	res, err := dshRunner.Run(e2eCtx, agent.AgentRequest{
		ChatID:             chat.ID,
		TurnID:             turn.ID,
		Backend:            chatmodel.BackendDSH,
		WorkingDirectory:   project.Path,
		Prompt:             "Read our Kanban board and Wiki architecture sentinel via Spool Code Mode",
		MCP:                mcp,
		RestrictHostWrites: func() { app.restrictAgentMCPWrites(mcp, turn.ID) },
		SetHostPlanning:    app.agentMCPPlanningCallback(mcp, turn.ID),
		Approve: func(context.Context, chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
			return chatmodel.ApprovalResponse{Decision: "allow"}, nil
		},
	}, nil)
	if err != nil {
		t.Fatalf("real DSH Run with built-in Code Mode failed: %v", err)
	}
	if !sawSearchResult.Load() {
		t.Fatal("model never observed Spool Code Mode search result containing kanban.list")
	}
	if !sawExecuteResult.Load() {
		t.Fatal("model never observed Spool Code Mode execute result containing real Kanban thread & Wiki sentinel")
	}
	if !strings.Contains(res.Text, "Verified Kanban thread") {
		t.Fatalf("unexpected final assistant text: %q", res.Text)
	}

	// Verify automatic idle unmount removed spool_code_mode from the DSH session.
	status, err := dshRunner.DSHSessionMCPStatus(e2eCtx, res.SessionID)
	if err != nil {
		t.Fatalf("DSHSessionMCPStatus after turn: %v", err)
	}
	if len(status.Servers) != 0 {
		t.Fatalf("expected 0 mounted MCP servers after turn completion, got %+v", status.Servers)
	}

	// Revoke grant and verify MCP HTTP endpoint rejects immediately.
	release()
	req, _ := http.NewRequestWithContext(e2eCtx, http.MethodPost, mcp.URL, bytes.NewReader([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+mcp.Token)
	resp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("post-revoke check: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after revocation, got %d", resp.StatusCode)
	}

	// Security audit: ensure zero plaintext MCP bearer tokens were written to isolated $DSH_HOME files.
	var leaked []string
	if err := filepath.WalkDir(dshHome, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if bytes.Contains(data, []byte(mcp.Token)) {
			leaked = append(leaked, path)
		}
		return nil
	}); err != nil {
		t.Fatalf("walk DSH_HOME for token audit: %v", err)
	}
	if len(leaked) > 0 {
		slices.Sort(leaked)
		t.Fatalf("plaintext MCP token leaked into DSH_HOME files: %v", leaked)
	}
}

type stubDSHSnapshotRunner struct {
	agent.AgentRunner
	state *chatmodel.AgentState
}

func (s *stubDSHSnapshotRunner) DSHSnapshot(string) *chatmodel.AgentState { return s.state }

func TestDSHCodeModeWriteAuthNoDeadlockAndPermissionPrecedence(t *testing.T) {
	service, _ := settingsService(t)
	store := service.Store
	app := service.app
	t.Cleanup(app.closeAgentMCP)
	dshCodeModeRegisterAgent(t, store)
	dshCodeModeSetBridge(t, service, true)

	admin := testUser(t, store, "dsh-reg-admin")
	project := testProject(t, store, admin)
	_, identity, err := store.login(admin.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	chat, err := store.CreateChat(admin.ID, project.ID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}
	_, grant, release, _ := dshCodeModeActivateTurn(t, app, identity, chat.ID, "write board")
	defer release()

	// 1. Disabling DSHMCPBridgeEnabled while a SQLite tx is already open on MaxOpenConns(1)
	//    must reject via in-memory activeSettings without deadlocking on store.db.
	auth := app.dshCodeModeThreadWriteAuthorization(t.Context(), grant, project.ID)
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	app.configMu.Lock()
	app.settings.DSHMCPBridgeEnabled = false
	app.configMu.Unlock()
	if app.dshMCPBridgeEnabled() {
		t.Fatal("app.dshMCPBridgeEnabled must immediately reflect false without falling back to SQLite")
	}
	done := make(chan error, 1)
	go func() {
		done <- auth.Check(t.Context(), tx)
	}()
	select {
	case checkErr := <-done:
		if checkErr == nil {
			t.Fatal("expected dshCodeModeThreadWriteAuthorization.Check to fail when bridge is disabled")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("dshCodeModeThreadWriteAuthorization.Check deadlocked on open SQLite tx")
	}
	_ = tx.Rollback()

	// Re-enable bridge for precedence and fail-closed checks.
	app.configMu.Lock()
	app.settings.DSHMCPBridgeEnabled = true
	app.configMu.Unlock()

	// 2. Turn's explicit ConfigOptions["permission"]=read-only must win over stale workspace-write snapshot.
	snapApp := &App{
		runner: &stubDSHSnapshotRunner{
			state: &chatmodel.AgentState{
				Status:    "ready",
				Connected: true,
				ConfigOptions: []chatmodel.AgentConfigOption{
					{ID: "permission", Category: "permission", CurrentValue: "workspace-write"},
				},
			},
		},
	}
	turnRO := chatmodel.Turn{
		Prompt:        "inspect repo",
		ConfigOptions: chatmodel.AgentConfigSettings{"permission": json.RawMessage(`"read-only"`)},
	}
	if !snapApp.dshInitialHostPlanning(chat, turnRO, chatmodel.AgentConfigSettings{"permission": json.RawMessage(`"workspace-write"`)}) {
		t.Fatal("turn ConfigOptions[permission]=read-only must override stale workspace-write snapshot and saved config")
	}
	turnPlanMode := chatmodel.Turn{
		Prompt:         "inspect repo",
		PermissionMode: "read-only",
	}
	if !snapApp.dshInitialHostPlanning(chat, turnPlanMode, chatmodel.AgentConfigSettings{"permission": json.RawMessage(`"workspace-write"`)}) {
		t.Fatal("turn PermissionMode=read-only must set initial plan=true")
	}

	// 3. Corrupted saved agent_config must fail closed in agentMCPGrant instead of minting writable grant.
	badChat, err := store.CreateChat(admin.ID, project.ID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}
	badTurn, err := store.beginTurnBy(badChat.ID, "hello", chatmodel.BackendDSH, "", nil, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	app.liveMu.Lock()
	app.live[badChat.ID] = badTurn
	app.liveMu.Unlock()
	if _, err := store.db.Exec(`INSERT INTO agent_chat_config(chat_id, body) VALUES(?, '{"permission":not-json}')`, badChat.ID); err != nil {
		t.Fatal(err)
	}
	if mcp, _, err := app.agentMCPGrant(t.Context(), identity, badChat.ID, badTurn.ID); err == nil || mcp != nil {
		t.Fatalf("expected agentMCPGrant to fail closed on corrupted agent_config, got mcp=%+v err=%v", mcp, err)
	}
}
