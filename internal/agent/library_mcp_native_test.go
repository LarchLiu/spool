package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

// 显式启用本机 CLI 协议检查；仅允许本地 MCP 初始化和目录请求，
// 不发送用户消息或 turn/start。
func TestLibraryMCPRealNativeConnections(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex} {
		t.Run(string(backend), func(t *testing.T) {
			key := "SPOOL_CLAUDE_LIBRARY_BIN"
			if backend == chatmodel.BackendCodex {
				key = "SPOOL_CODEX_LIBRARY_BIN"
			}
			binary := os.Getenv(key)
			if binary == "" {
				t.Skip("set " + key + " for the isolated native protocol check")
			}
			for _, failed := range []bool{false, true} {
				t.Run(fmt.Sprintf("failed=%t", failed), func(t *testing.T) {
					var calls, unexpected atomic.Int32
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.Method == http.MethodDelete {
							w.WriteHeader(http.StatusNoContent)
							return
						}
						if r.Method != http.MethodPost {
							w.WriteHeader(http.StatusMethodNotAllowed)
							return
						}
						if failed && r.URL.Path == "/failed" {
							w.WriteHeader(http.StatusForbidden)
							_, _ = w.Write([]byte("Authorization=private-http-secret"))
							return
						}
						var request struct {
							ID     any    `json:"id"`
							Method string `json:"method"`
						}
						if json.NewDecoder(r.Body).Decode(&request) != nil {
							unexpected.Add(1)
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						if request.ID == nil {
							w.WriteHeader(http.StatusAccepted)
							return
						}
						var result any
						switch request.Method {
						case "initialize":
							result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "local-only", "version": "1"}}
						case "tools/list":
							calls.Add(1)
							result = map[string]any{"tools": []any{}}
						case "resources/list":
							result = map[string]any{"resources": []any{}}
						case "resources/templates/list":
							result = map[string]any{"resourceTemplates": []any{}}
						case "prompts/list":
							result = map[string]any{"prompts": []any{}}
						case "server/discover":
							// Claude 在标准 MCP 目录前探测该可选扩展，
							// 测试无需实现扩展。
							w.Header().Set("Content-Type", "application/json")
							_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32601, "message": "Method not supported"}})
							return
						default:
							t.Logf("unexpected local MCP protocol method %q", request.Method)
							unexpected.Add(1)
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						w.Header().Set("Content-Type", "application/json")
						_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
					}))
					defer server.Close()
					home := t.TempDir()
					t.Setenv("HOME", home)
					t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
					t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
					t.Setenv("CLAUDE_CODE_SIMPLE", "1")
					t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
					t.Setenv("CLAUDE_CODE_DISABLE_METRICS", "1")
					t.Setenv("CLAUDE_CODE_DISABLE_CRASH_REPORTS", "1")
					t.Setenv("ANTHROPIC_API_KEY", "offline-test-only")
					t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
					t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
					t.Setenv("ANTHROPIC_BASE_URL", server.URL+"/no-model")
					t.Setenv("OPENAI_API_KEY", "offline-test-only")
					// 阻止无关的原生后台请求访问外网。
					t.Setenv("HTTP_PROXY", "http://127.0.0.1:9")
					t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9")
					t.Setenv("ALL_PROXY", "http://127.0.0.1:9")
					t.Setenv("NO_PROXY", "127.0.0.1,localhost")
					if backend == chatmodel.BackendCodex {
						if err := os.MkdirAll(os.Getenv("CODEX_HOME"), 0700); err != nil {
							t.Fatal(err)
						}
						config := fmt.Sprintf("model_provider = \"offline\"\nmodel = \"test-model\"\n[model_providers.offline]\nname = \"Offline\"\nbase_url = %q\nwire_api = \"responses\"\nrequires_openai_auth = false\n", server.URL+"/no-model")
						if err := os.WriteFile(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml"), []byte(config), 0600); err != nil {
							t.Fatal(err)
						}
					}
					entry := func(name, path string) library.Entry {
						return library.Entry{ID: chatmodel.NewID(), Kind: library.KindMCP, Name: name, Enabled: true, MCP: &library.MCPConfig{Transport: "http", URL: server.URL + path, Headers: map[string]string{"Authorization": "private-http-secret"}}}
					}
					request := AgentRequest{Backend: backend, Binary: binary, WorkingDirectory: t.TempDir(), Library: library.Runtime{MCPs: []library.Entry{entry("first", "/ready"), entry("second", "/failed")}}}
					ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
					defer cancel()
					process, err := startAgentProcess(ctx, request)
					if err != nil {
						t.Fatal(err)
					}
					defer func() { cancel(); <-process.done }()
					if backend == chatmodel.BackendClaude {
						if _, err := process.claudeControl(ctx, map[string]any{"subtype": "initialize"}); err != nil {
							t.Fatal(err)
						}
						err = process.validateClaudeLibraryMCPs(ctx)
					} else {
						if err := process.initializeCodex(ctx); err != nil {
							t.Fatal(err)
						}
						overrides, configErr := process.codexLibraryOverrides(ctx, request.WorkingDirectory)
						if configErr != nil {
							t.Fatal(configErr)
						}
						response, openErr := process.codexRPC(ctx, "thread/start", map[string]any{"cwd": request.WorkingDirectory, "config": overrides, "approvalPolicy": "never", "sandbox": "read-only", "model": "test-model", "modelProvider": "offline"})
						if openErr != nil {
							t.Fatal(openErr)
						}
						process.sessionID = nestedString(response, "thread", "id")
						err = process.validateCodexLibraryMCPs(ctx)
					}
					if failed && (err == nil || !strings.Contains(err.Error(), "Library MCP") || strings.Contains(err.Error(), "private-http-secret")) || !failed && err != nil {
						t.Fatalf("native binding validation failed=%t: %v", failed, err)
					}
					if !failed && calls.Load() < 2 || unexpected.Load() != 0 {
						t.Fatalf("native check did not stay within MCP catalogs: catalogs=%d unexpected=%d", calls.Load(), unexpected.Load())
					}
				})
			}
		})
	}
}
