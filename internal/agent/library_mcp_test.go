package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

func writeLibraryMCPFixture(t *testing.T, request AgentRequest, options map[string]any) {
	t.Helper()
	body, err := json.Marshal(options)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(request.WorkingDirectory, "fixture-library-mcp.json"), body, 0600); err != nil {
		t.Fatal(err)
	}
}

func assertLibraryMCPFailure(t *testing.T, request AgentRequest, err error, turns int) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "Library MCP") || !strings.Contains(err.Error(), "no message was sent") {
		t.Fatalf("missing explicit binding error: %v", err)
	}
	for _, secret := range []string{"private-http-secret", "private-stdio-secret", "Authorization=", "API_KEY=", "example.invalid"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("binding error exposed native configuration: %v", err)
		}
	}
	if fixtureCount(t, request, "user") != turns && request.Backend == chatmodel.BackendClaude || fixtureCount(t, request, "turn/start") != turns && request.Backend == chatmodel.BackendCodex || fixtureCount(t, request, "review/start") != 0 {
		t.Fatalf("binding failure sent model input: %v", err)
	}
}

func TestLibraryMCPFailuresBeforeInference(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex} {
		for _, status := range []string{"failed", "missing", "unsupported", "disabled", "authenticationRequired", "legacy", "malformed"} {
			t.Run(string(backend)+"/"+status, func(t *testing.T) {
				t.Parallel()
				request := newAgentFixture(t, backend)
				request.Library = library.Runtime{MCPs: testLibraryMCPs()}
				writeLibraryMCPFixture(t, request, map[string]any{"status": status})
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				_, err := newTestRunner(t).Run(ctx, request, nil)
				assertLibraryMCPFailure(t, request, err, 0)
			})
		}
	}
	for _, status := range []string{"cancelled", "tools-error"} {
		t.Run("codex/"+status, func(t *testing.T) {
			t.Parallel()
			request := newAgentFixture(t, chatmodel.BackendCodex)
			request.Library = library.Runtime{MCPs: testLibraryMCPs()}
			writeLibraryMCPFixture(t, request, map[string]any{"status": status})
			_, err := newTestRunner(t).Run(t.Context(), request, nil)
			assertLibraryMCPFailure(t, request, err, 0)
		})
	}
}

func TestLibraryMCPNativeStartupErrorsAreSafe(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex} {
		for _, stage := range []string{"startup", "thread"} {
			if backend == chatmodel.BackendClaude && stage == "thread" {
				continue
			}
			t.Run(string(backend)+"/"+stage, func(t *testing.T) {
				t.Parallel()
				request := newAgentFixture(t, backend)
				request.Library = library.Runtime{MCPs: testLibraryMCPs()}
				marker := "fixture-library-mcp-" + stage + "-error"
				if err := os.WriteFile(filepath.Join(request.WorkingDirectory, marker), []byte("Authorization=private-http-secret API_KEY=private-stdio-secret"), 0600); err != nil {
					t.Fatal(err)
				}
				_, err := newTestRunner(t).Run(t.Context(), request, nil)
				assertLibraryMCPFailure(t, request, err, 0)
			})
		}
	}
}

func TestLibraryMCPAllBindingsReadyBeforeInference(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex} {
		t.Run(string(backend), func(t *testing.T) {
			t.Parallel()
			request := newAgentFixture(t, backend)
			request.Library = library.Runtime{MCPs: testLibraryMCPs()}
			// The application MCP and a failed unrelated native server must not
			// be mistaken for either required Library binding.
			request.MCP = &MCPServer{URL: "http://127.0.0.1:12345/mcp", Token: strings.Repeat("s", 43)}
			writeLibraryMCPFixture(t, request, map[string]any{"pending": 2, "paginate": backend == chatmodel.BackendCodex})
			runFixture(t, newTestRunner(t), request)
			checks := 0
			for _, event := range fixtureLog(t, request) {
				value, _ := event["value"].(map[string]any)
				if event["method"] == "mcpServerStatus/list" || event["method"] == "control_request" && nestedString(value, "request", "subtype") == "mcp_status" {
					checks++
				}
				if event["method"] == "user" || event["method"] == "turn/start" {
					minimum := 3
					if backend == chatmodel.BackendCodex {
						minimum = 6 // Two-page discovery and a pending retry, then the second binding.
					}
					if checks < minimum {
						t.Fatalf("model input preceded confirmed MCP readiness: %d checks", checks)
					}
				}
			}
		})
	}
}

func TestLibraryMCPOneFailedBindingBlocksAllInput(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex} {
		t.Run(string(backend), func(t *testing.T) {
			t.Parallel()
			request := newAgentFixture(t, backend)
			request.Library = library.Runtime{MCPs: testLibraryMCPs()}
			request.Prompt = "/review"
			writeLibraryMCPFixture(t, request, map[string]any{"overrides": map[string]string{request.Library.MCPs[1].ID: "failed"}})
			_, err := newTestRunner(t).Run(t.Context(), request, nil)
			assertLibraryMCPFailure(t, request, err, 0)
			if !strings.Contains(err.Error(), request.Library.MCPs[1].Name) {
				t.Fatalf("failed binding was not identified: %v", err)
			}
		})
	}
}

func TestLibraryMCPReusedSessionRechecksBindings(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex} {
		t.Run(string(backend), func(t *testing.T) {
			t.Parallel()
			request := newAgentFixture(t, backend)
			request.Library = library.Runtime{Revision: "unchanged-bindings", MCPs: testLibraryMCPs()}
			runner := newTestRunner(t)
			first, _ := runFixture(t, runner, request)
			process := currentProcess(t, runner, request.ChatID)
			writeLibraryMCPFixture(t, request, map[string]any{"status": "failed"})
			request.NativeSessionID = first.SessionID
			_, err := runner.Run(t.Context(), request, nil)
			assertLibraryMCPFailure(t, request, err, 1)
			if fixtureCount(t, request, "spawn") != 1 {
				t.Fatal("binding check unexpectedly replaced the reusable native process")
			}
			waitProcessExit(t, process)
		})
	}
}

func TestLibraryMCPPendingCancelledBeforeInference(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex} {
		t.Run(string(backend), func(t *testing.T) {
			t.Parallel()
			request := newAgentFixture(t, backend)
			request.Library = library.Runtime{MCPs: testLibraryMCPs()}
			runner := newTestRunner(t)
			first, _ := runFixture(t, runner, request)
			request.NativeSessionID = first.SessionID
			writeLibraryMCPFixture(t, request, map[string]any{"status": "starting"})
			checks := func() int {
				count := 0
				for _, event := range fixtureLog(t, request) {
					value, _ := event["value"].(map[string]any)
					if event["method"] == "mcpServerStatus/list" || event["method"] == "control_request" && nestedString(value, "request", "subtype") == "mcp_status" {
						count++
					}
				}
				return count
			}
			before := checks()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := runner.Run(ctx, request, nil); done <- err }()
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			ready := time.NewTimer(5 * time.Second)
			defer ready.Stop()
			for checks() == before {
				select {
				case err := <-done:
					t.Fatalf("pending MCP finished before cancellation: %v", err)
				case <-ready.C:
					t.Fatal("pending MCP status was not requested")
				case <-ticker.C:
				}
			}
			cancel()
			stopped := time.NewTimer(5 * time.Second)
			defer stopped.Stop()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("pending MCP did not honor cancellation: %v", err)
				}
			case <-stopped.C:
				t.Fatal("pending MCP did not stop after cancellation")
			}
			if backend == chatmodel.BackendClaude && fixtureCount(t, request, "user") != 1 || backend == chatmodel.BackendCodex && fixtureCount(t, request, "turn/start") != 1 {
				t.Fatal("pending MCP sent more model input before cancellation")
			}
		})
	}
}

func TestLibraryMCPUnboundApplicationDoesNotRequireStatus(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex} {
		t.Run(string(backend), func(t *testing.T) {
			t.Parallel()
			request := newAgentFixture(t, backend)
			request.MCP = &MCPServer{URL: "http://127.0.0.1:12345/mcp", Token: strings.Repeat("s", 43)}
			writeLibraryMCPFixture(t, request, map[string]any{"status": "unsupported"})
			runFixture(t, newTestRunner(t), request)
			for _, event := range fixtureLog(t, request) {
				value, _ := event["value"].(map[string]any)
				if event["method"] == "mcpServerStatus/list" || event["method"] == "control_request" && nestedString(value, "request", "subtype") == "mcp_status" {
					t.Fatal("unbound application MCP was subjected to a Library gate")
				}
			}
		})
	}
}
