package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestDSHMCPBridgeSettingsDefaultsAndExplicitDisable(t *testing.T) {
	t.Parallel()
	if !DefaultSettings().DSHMCPBridgeEnabled {
		t.Fatal("DSHMCPBridgeEnabled 应默认开启")
	}
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"fresh", "", true},
		{"legacy_missing", `{"server_name":"Legacy"}`, true},
		{"explicit_false", `{"dsh_mcp_bridge_enabled":false}`, false},
		{"explicit_true", `{"dsh_mcp_bridge_enabled":true}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := testStore(t)
			if tc.body != "" {
				if _, err := store.db.Exec(`INSERT INTO settings VALUES('server',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, tc.body); err != nil {
					t.Fatal(err)
				}
			}
			settings, err := store.Settings()
			if err != nil || settings.DSHMCPBridgeEnabled != tc.want {
				t.Fatalf("bridge 设置读取错误：got=%v want=%v err=%v", settings.DSHMCPBridgeEnabled, tc.want, err)
			}
			// 普通客户端不管理该字段；即使提交相反值，也不能覆盖宿主设置。
			settings.DSHMCPBridgeEnabled = !tc.want
			if err := store.SaveSettings(settings); err != nil {
				t.Fatal(err)
			}
			var body string
			if err := store.db.QueryRow(`SELECT value FROM settings WHERE key='server'`).Scan(&body); err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal([]byte(body), &fields); err != nil {
				t.Fatal(err)
			}
			var enabled bool
			if err := json.Unmarshal(fields["dsh_mcp_bridge_enabled"], &enabled); err != nil || enabled != tc.want {
				t.Fatalf("bridge 布尔值必须明确持久化：want=%v err=%v body=%s", tc.want, err, body)
			}
			other, err := OpenStore(store.Root())
			if err != nil {
				t.Fatal(err)
			}
			defer other.Close()
			reloaded, err := other.Settings()
			if err != nil || reloaded.DSHMCPBridgeEnabled != tc.want {
				t.Fatalf("重新打开 Store 丢失 bridge 设置：got=%v want=%v err=%v", reloaded.DSHMCPBridgeEnabled, tc.want, err)
			}
		})
	}
}

func TestDSHMCPBridgeAdminSettingPersistenceAndGates(t *testing.T) {
	service, _ := settingsService(t)
	checkSynced := func(want bool) {
		t.Helper()
		saved, err := service.Store.Settings()
		if err != nil {
			t.Fatal(err)
		}
		if saved.DSHMCPBridgeEnabled != want {
			t.Fatalf("saved DSHMCPBridgeEnabled=%v, want %v", saved.DSHMCPBridgeEnabled, want)
		}
		service.mu.Lock()
		live := service.runner != nil && service.runner.DSHMCPBridgeEnabled()
		service.mu.Unlock()
		if live != want {
			t.Fatalf("runner DSHMCPBridgeEnabled=%v, want %v", live, want)
		}
	}

	checkSynced(true)
	for _, want := range []bool{false, true} {
		if err := service.SetDSHMCPBridgeEnabled(want); err != nil {
			t.Fatalf("设置 bridge=%v：%v", want, err)
		}
		checkSynced(want)
		if service.Status().RestartRequired {
			t.Fatalf("切换 bridge 不应要求重启：%v", service.Status().PendingChanges)
		}

		// 无关设置、旧版全量表单与服务重启都必须保留显式开启／关闭。
		next, err := service.Store.Settings()
		if err != nil {
			t.Fatal(err)
		}
		next.IdleMinutes++
		next.DSHMCPBridgeEnabled = !want
		if err := service.SaveSettings(next); err != nil {
			t.Fatal(err)
		}
		checkSynced(want)
		legacyFull := DefaultSettings()
		legacyFull.IdleMinutes = next.IdleMinutes
		if err := service.Store.SaveSettings(legacyFull); err != nil {
			t.Fatal(err)
		}
		if err := service.Restart(); err != nil {
			t.Fatal(err)
		}
		checkSynced(want)
	}

	// Ordinary DSH chat product gates must stay closed in Batch 3 even when bridge is enabled.
	dshChat := chatmodel.Session{
		ID:         chatmodel.NewID(),
		Backend:    chatmodel.BackendDSH,
		OriginKind: "user",
	}
	if allowsAgentCodeMode(dshChat) {
		t.Fatal("ordinary DSH chat must remain blocked from product Code Mode in Batch 3")
	}
	service.mu.Lock()
	app := service.app
	service.mu.Unlock()
	if err := app.validateDSHInput(dshChat, messageInput{
		Message:    "ordinary text",
		MCPServers: []string{"spool_federation"},
	}, chatmodel.CodexOptions{}); err == nil {
		t.Fatal("expected validateDSHInput to keep rejecting MCPServers on DSH chats in Batch 3")
	}

	// Turning the admin switch back off propagates immediately.
	if err := service.SetDSHMCPBridgeEnabled(false); err != nil {
		t.Fatalf("disable DSH MCP bridge: %v", err)
	}
	checkSynced(false)
}

func TestDSHMCPBridgeProductionAgentMCPRuntimeAndRevocation(t *testing.T) {
	store := testStore(t)
	admin := testUser(t, store, "admin-mcp")
	project := testProject(t, store, admin)
	grantA := codeModeProjectTestGrant(t, store, admin, project)
	grantB := codeModeProjectTestGrant(t, store, admin, project)

	runner := agent.NewRunner(agent.NewCLIRunner(), nil)
	app := NewApp(store, runner, "", "")
	t.Cleanup(func() {
		app.closeAgentMCP()
		_ = runner.Close()
	})

	turnA, err := store.beginTurnBy(grantA.chat, "Inspect project", chatmodel.BackendCodex, "ask", nil, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	turnB, err := store.beginTurnBy(grantB.chat, "Inspect project B", chatmodel.BackendCodex, "ask", nil, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	app.liveMu.Lock()
	app.live[grantA.chat] = turnA
	app.live[grantB.chat] = turnB
	app.liveMu.Unlock()

	ctx := context.Background()
	mcpA, revokeA, err := app.agentMCPGrant(ctx, grantA.identity, grantA.chat, turnA.ID)
	if err != nil || mcpA == nil || mcpA.URL == "" || mcpA.Token == "" {
		t.Fatalf("mint production grant A: mcp=%+v err=%v", mcpA, err)
	}
	mcpB, revokeB, err := app.agentMCPGrant(ctx, grantB.identity, grantB.chat, turnB.ID)
	if err != nil || mcpB == nil || mcpB.Token == "" || mcpB.Token == mcpA.Token {
		t.Fatalf("mint independent production grant B: mcp=%+v err=%v", mcpB, err)
	}
	defer revokeB()

	callToolsList := func(endpoint, token string) int {
		t.Helper()
		payload := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		client := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 5 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("MCP HTTP request failed: %v", err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	if code := callToolsList(mcpA.URL, mcpA.Token); code != http.StatusOK {
		t.Fatalf("expected active production grant A to succeed (200), got %d", code)
	}
	if code := callToolsList(mcpB.URL, mcpB.Token); code != http.StatusOK {
		t.Fatalf("expected active production grant B to succeed (200), got %d", code)
	}
	if code := callToolsList(mcpA.URL, "invalid-token"); code != http.StatusUnauthorized {
		t.Fatalf("expected invalid token to be rejected (401), got %d", code)
	}

	// When real installed DSH 0.3.0-rc.3 is provided, mount the production agentMCPRuntime
	// endpoint onto an isolated DSH session via the bridge, confirm tools/list compatibility,
	// then revoke grant A and confirm bridge unmount + immediate rejection.
	if binary := strings.TrimSpace(os.Getenv("SPOOL_DSH_TEST_BIN")); binary != "" {
		root := t.TempDir()
		dshHome := filepath.Join(root, "dsh")
		workdir := filepath.Join(root, "workspace")
		if err := os.MkdirAll(workdir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DSH_HOME", dshHome)
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "xdg"))
		dshRunner := agent.NewDSHRunner()
		dshRunner.ConfigureDSH(binary, "")
		dshRunner.ConfigureDSHMCPBridge(true)
		defer dshRunner.Close()

		e2eCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		state, err := dshRunner.Prepare(e2eCtx, agent.AgentRequest{
			ChatID:           chatmodel.NewID(),
			Backend:          chatmodel.BackendDSH,
			WorkingDirectory: workdir,
		})
		if err != nil {
			t.Fatalf("prepare isolated DSH session: %v", err)
		}
		syncRes, err := dshRunner.DSHSyncSessionMCPs(e2eCtx, state.NativeSessionID, []agent.DSHMCPServerSpec{
			{
				ServerName:         "spool_prod",
				Transport:          "streamable-http",
				URL:                mcpA.URL,
				Headers:            map[string]string{"Authorization": "Bearer " + mcpA.Token},
				ToolLoading:        "eager",
				ResourceRevision:   "prod-1",
				CredentialRevision: "grant-a",
			},
		})
		if err != nil {
			t.Fatalf("mount production agentMCPRuntime onto real DSH 0.3.0-rc.3 session: %v", err)
		}
		if len(syncRes.Servers) != 1 || syncRes.Servers[0].State != "connected" || syncRes.Servers[0].ToolCount < 2 {
			t.Fatalf("expected connected Spool Code Mode server with search+execute tools, got %+v", syncRes.Servers)
		}
		// Revoke grant A first, then unmount from DSH session and verify confirmed closure.
		revokeA()
		unmountRes, err := dshRunner.DSHUnmountSessionMCPs(e2eCtx, state.NativeSessionID, false)
		if err != nil || !unmountRes.CloseConfirmed {
			t.Fatalf("unmount after grant revocation failed: res=%+v err=%v", unmountRes, err)
		}
	} else {
		revokeA()
	}

	// Revoked grant A must be rejected immediately while independent grant B stays valid.
	if code := callToolsList(mcpA.URL, mcpA.Token); code == http.StatusOK {
		t.Fatalf("revoked grant A was still accepted with HTTP %d", code)
	}
	if code := callToolsList(mcpB.URL, mcpB.Token); code != http.StatusOK {
		t.Fatalf("independent grant B affected by grant A revocation: HTTP %d", code)
	}
}
