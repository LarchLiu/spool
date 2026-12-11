package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	chatmodel "spool/internal/model"
)

func TestClaudeMCPTimeoutPreservesExplicitEnvironment(t *testing.T) {
	for _, test := range []struct{ name, env, want string }{
		{"unset", "", "MCP_TOOL_TIMEOUT=250000"},
		{"explicit", "800000", "MCP_TOOL_TIMEOUT=800000"},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := newAgentFixture(t, chatmodel.BackendClaude)
			request.MCP = &MCPServer{URL: "http://127.0.0.1:12345/mcp", Token: strings.Repeat("s", 43)}
			t.Setenv("MCP_TOOL_TIMEOUT", test.env)
			if test.env == "" {
				if err := os.Unsetenv("MCP_TOOL_TIMEOUT"); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			p, err := startAgentProcess(ctx, request)
			if err != nil {
				cancel()
				t.Fatal(err)
			}
			defer func() { cancel(); <-p.done }()
			if !slices.Contains(p.cmd.Env, test.want) {
				t.Fatalf("Claude process did not receive %q", test.want)
			}
		})
	}
}

func TestClaudeMCPApprovalRoundTrip(t *testing.T) {
	for _, test := range []struct {
		name, mode, decision, reply string
	}{
		{"manual-allow", "manual", "allow", `{"behavior":"allow","toolUseID":"mcp-search","updatedInput":{"query":"admin.settings.get"}}`},
		{"manual-deny", "manual", "deny", `{"behavior":"deny","toolUseID":"mcp-search","message":"The user declined this operation."}`},
		{"dont-ask", "dontAsk", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := newAgentFixture(t, chatmodel.BackendClaude)
			request.Prompt, request.PermissionMode = "mcp-approval-test", test.mode
			request.MCP = &MCPServer{URL: "http://127.0.0.1:12345/mcp", Token: strings.Repeat("s", 43)}
			request.Approve = func(_ context.Context, approval chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
				if test.reply == "" || approval.Title != "mcp__spool_code_mode_fixture__search" || !strings.Contains(approval.Detail, "admin.settings.get") {
					t.Errorf("unexpected approval request: %#v", approval)
				}
				return chatmodel.ApprovalResponse{Decision: test.decision}, nil
			}
			result, _ := runFixture(t, newTestRunner(t), request)
			if result.PermissionMode != test.mode {
				t.Fatalf("permission mode changed from %q to %q", test.mode, result.PermissionMode)
			}
			var replies []any
			for _, entry := range fixtureLog(t, request) {
				if entry["method"] == "permission-reply" {
					replies = append(replies, entry["value"])
				}
			}
			if test.reply == "" {
				if len(replies) != 0 {
					t.Fatalf("unexpected MCP permission reply: %#v", replies)
				}
				return
			}
			want := elicitationParams(t, `{"type":"control_response","response":{"subtype":"success","request_id":"permission-1","response":`+test.reply+`}}`)
			if !reflect.DeepEqual(replies, []any{want}) {
				t.Fatalf("wrong MCP permission reply: got %#v, want %#v", replies, want)
			}
		})
	}
}

func TestApplicationMCPNativeConfigurationAndCleanup(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude} {
		t.Run(string(backend), func(t *testing.T) {
			request := newAgentFixture(t, backend)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
			t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
			originals := map[string]string{
				filepath.Join(home, ".codex", "config.toml"):                              "model = \"user-model\"\n[mcp_servers.personal]\ncommand = \"user-mcp\"\n",
				filepath.Join(home, ".claude", "settings.json"):                           `{"permissions":{"allow":["Read"]}}`,
				filepath.Join(home, ".claude.json"):                                       `{"mcpServers":{"personal":{"command":"user-mcp"},"spool":{"command":"keep-user-spool"}}}`,
				filepath.Join(request.WorkingDirectory, ".mcp.json"):                      `{"mcpServers":{"project":{"command":"project-mcp"},"spool":{"command":"keep-project-spool"}}}`,
				filepath.Join(request.WorkingDirectory, "fixture-config.json"):            `{"mcp_servers":{"spool":{"url":"https://example.invalid/user-mcp","enabled":false},"spool_code_mode_1":{"command":"keep-this-too"}}}`,
				filepath.Join(request.WorkingDirectory, ".claude", "settings.local.json"): `{"enabledMcpjsonServers":["project"]}`,
			}
			for path, text := range originals {
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0640); err != nil {
					t.Fatal(err)
				}
			}
			request.MCP = &MCPServer{URL: "http://127.0.0.1:12345/mcp", Token: strings.Repeat("s", 43)}
			runner := newTestRunner(t)
			result, _ := runFixture(t, runner, request)
			var configPath string
			var found bool
			for _, entry := range fixtureLog(t, request) {
				if entry["method"] == "thread/start" {
					found = true
					value := entry["value"].(map[string]any)
					params := value["params"].(map[string]any)
					config := params["config"].(map[string]any)
					const prefix = "mcp_servers.spool_code_mode_2."
					headers, _ := config[prefix+"env_http_headers"].(map[string]any)
					if config[prefix+"url"] != request.MCP.URL || headers["Authorization"] != "SPOOL_AGENT_MCP_AUTHORIZATION" {
						t.Fatal("Codex lost isolated MCP configuration", config)
					}
					for key := range config {
						if !strings.HasPrefix(key, prefix) {
							t.Fatalf("Codex changed another MCP server: %s", key)
						}
					}
				}
				if entry["method"] == "spawn" && backend == chatmodel.BackendClaude {
					args := entry["args"].([]any)
					for i, arg := range args {
						if strings.Contains(arg.(string), request.MCP.Token) {
							t.Fatal("MCP capability leaked into command arguments")
						}
						if arg == "--mcp-config" {
							configPath = args[i+1].(string)
						}
					}
					body, err := os.ReadFile(configPath)
					if err != nil {
						t.Fatal(err)
					}
					var config struct {
						Servers map[string]struct {
							URL     string
							Headers map[string]string
						} `json:"mcpServers"`
					}
					if json.Unmarshal(body, &config) != nil || len(config.Servers) != 1 {
						t.Fatal("Claude lost private MCP configuration")
					}
					for name, server := range config.Servers {
						if !strings.HasPrefix(name, "spool_code_mode_") || server.URL != request.MCP.URL || server.Headers["Authorization"] != "Bearer "+request.MCP.Token {
							t.Fatal("Claude MCP was not isolated from configured servers")
						}
					}
					info, _ := os.Stat(configPath)
					if info.Mode().Perm() != 0600 {
						t.Fatal("MCP configuration is not private")
					}
					found = true
				}
			}
			if !found {
				t.Fatal("MCP not injected")
			}
			// A different turn capability cannot reuse the previous process's auth.
			request.NativeSessionID = result.SessionID
			request.MCP = &MCPServer{URL: request.MCP.URL, Token: strings.Repeat("t", 43)}
			result, _ = runFixture(t, runner, request)
			if fixtureCount(t, request, "spawn") != 2 {
				t.Fatal("changed MCP capability reused a stale process")
			}
			if configPath != "" {
				if _, err := os.Stat(configPath); !os.IsNotExist(err) {
					t.Fatal("previous turn's MCP configuration survived its replacement", err)
				}
			}
			// Turning off injection resumes the native session in a process with
			// no Spool MCP arguments or app-server configuration overrides.
			request.NativeSessionID, request.MCP = result.SessionID, nil
			runFixture(t, runner, request)
			if fixtureCount(t, request, "spawn") != 3 {
				t.Fatal("disabled MCP retained the old process")
			}
			var lastSpawn, lastThread map[string]any
			for _, entry := range fixtureLog(t, request) {
				if entry["method"] == "spawn" {
					lastSpawn = entry
				}
				if entry["method"] == "thread/resume" {
					lastThread = entry
				}
			}
			if backend == chatmodel.BackendClaude {
				for _, arg := range lastSpawn["args"].([]any) {
					if arg == "--mcp-config" || arg == "--strict-mcp-config" {
						t.Fatal("disabled injection changed Claude MCP configuration")
					}
				}
			} else {
				params := lastThread["value"].(map[string]any)["params"].(map[string]any)
				if params["config"] != nil {
					t.Fatal("disabled injection retained Codex overrides", params["config"])
				}
			}
			if err := runner.Close(); err != nil {
				t.Fatal(err)
			}
			if configPath != "" {
				if _, err := os.Stat(configPath); !os.IsNotExist(err) {
					t.Fatal("private MCP configuration was not removed", err)
				}
			}
			for path, original := range originals {
				body, err := os.ReadFile(path)
				if err != nil || string(body) != original {
					t.Fatal("MCP injection modified existing agent configuration", path, err)
				}
				info, err := os.Stat(path)
				if err != nil || info.Mode().Perm() != 0640 {
					t.Fatal("MCP injection changed configuration permissions", path, err)
				}
			}
		})
	}
}
