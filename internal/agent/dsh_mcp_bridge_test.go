package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

func TestDSHMCPBridgeReuseKeyAndValidation(t *testing.T) {
	base := DSHMCPServerSpec{
		ServerName:         "spool_code",
		Transport:          "streamable-http",
		URL:                "http://127.0.0.1:41001/mcp",
		Headers:            map[string]string{"Authorization": "Bearer secret-alpha-999", "X-Tenant": "t1"},
		ToolLoading:        "eager",
		ResourceRevision:   "rev-1",
		CredentialRevision: "cred-1",
	}
	same := DSHMCPServerSpec{
		ServerName:         "spool_code",
		Transport:          "streamable-http",
		URL:                "http://127.0.0.1:41001/mcp",
		Headers:            map[string]string{"x-tenant": "t1", "authorization": "Bearer secret-alpha-999"},
		ResourceRevision:   "rev-1",
		CredentialRevision: "cred-1",
	}
	k1, k2 := base.ReuseKey(), same.ReuseKey()
	if k1 != k2 {
		t.Fatalf("equivalent specs (including HTTP header casing) produced different reuseKeys: %s vs %s", k1, k2)
	}
	if len(k1) != 64 || strings.Contains(k1, "secret-alpha-999") {
		t.Fatalf("reuseKey should be a 64-char sha256 digest without raw secret, got %q", k1)
	}

	// Length-prefixed encoding must prevent delimiter collision attacks.
	delimA := DSHMCPServerSpec{
		ServerName: "collision",
		Transport:  "streamable-http",
		URL:        "http://127.0.0.1:1/mcp",
		Headers:    map[string]string{"X-A": "1\x1fheader:X-B\x002"},
	}
	delimB := DSHMCPServerSpec{
		ServerName: "collision",
		Transport:  "streamable-http",
		URL:        "http://127.0.0.1:1/mcp",
		Headers:    map[string]string{"X-A": "1", "X-B": "2"},
	}
	if delimA.ReuseKey() == delimB.ReuseKey() {
		t.Fatalf("delimiter-injection specs must not collide: %s", delimA.ReuseKey())
	}

	variants := []struct {
		name   string
		mutate func(*DSHMCPServerSpec)
	}{
		{"resource_revision", func(s *DSHMCPServerSpec) { s.ResourceRevision = "rev-2" }},
		{"credential_revision", func(s *DSHMCPServerSpec) { s.CredentialRevision = "cred-2" }},
		{"header_value", func(s *DSHMCPServerSpec) {
			s.Headers = map[string]string{"Authorization": "Bearer secret-beta", "X-Tenant": "t1"}
		}},
		{"tool_loading", func(s *DSHMCPServerSpec) { s.ToolLoading = "on-demand" }},
		{"url", func(s *DSHMCPServerSpec) { s.URL = "http://127.0.0.1:41002/mcp" }},
	}
	for _, tc := range variants {
		v := base
		tc.mutate(&v)
		if v.ReuseKey() == k1 {
			t.Fatalf("mutation %s did not change reuseKey", tc.name)
		}
	}

	badSpecs := []DSHMCPServerSpec{
		{ServerName: "bad name!", Transport: "streamable-http", URL: "http://127.0.0.1:1/mcp"},
		{ServerName: "legacy", Transport: "sse", URL: "http://127.0.0.1:1/sse"},
		{ServerName: "no_url", Transport: "streamable-http"},
		{ServerName: "bad_scheme", Transport: "streamable-http", URL: "file:///etc/passwd"},
		{ServerName: "no_host", Transport: "streamable-http", URL: "http:///mcp"},
		{ServerName: "bad_hdr_key", Transport: "streamable-http", URL: "http://127.0.0.1:1/mcp", Headers: map[string]string{"Bad Key": "v"}},
		{ServerName: "dup_hdr_key", Transport: "streamable-http", URL: "http://127.0.0.1:1/mcp", Headers: map[string]string{"X-Token": "1", "x-token": "2"}},
		{ServerName: "crlf_hdr", Transport: "streamable-http", URL: "http://127.0.0.1:1/mcp", Headers: map[string]string{"X-Token": "a\r\nb"}},
		{ServerName: "url_cred_leak", Transport: "streamable-http", URL: "http://127.0.0.1:1/?leak=${credential:SPOOL_SECRET_1}", Headers: map[string]string{"Authorization": "Bearer tok"}},
		{ServerName: "url_cred_nohdr", Transport: "streamable-http", URL: "http://127.0.0.1:1/?leak=${credential:SPOOL_SECRET_1}"},
		{ServerName: "url_var_with_hdr", Transport: "streamable-http", URL: "http://127.0.0.1:1/?q=${foo}", Headers: map[string]string{"Authorization": "Bearer tok"}},
		{ServerName: "no_cmd", Transport: "stdio"},
		{ServerName: "bad_env_key", Transport: "stdio", Command: "node", Env: map[string]string{"A=B": "1"}},
		{ServerName: "empty_env_key", Transport: "stdio", Command: "node", Env: map[string]string{"": "1"}},
		{ServerName: "arg_var_with_env", Transport: "stdio", Command: "node", Args: []string{"--format=${name}"}, Env: map[string]string{"API_KEY": "secret"}},
		{ServerName: "cwd_var_with_env", Transport: "stdio", Command: "node", Cwd: "/tmp/${foo}", Env: map[string]string{"API_KEY": "secret"}},
		{ServerName: "arg_cred_noenv", Transport: "stdio", Command: "node", Args: []string{"${credential:SPOOL_SECRET_1}"}},
		{ServerName: "neg_startup", Transport: "stdio", Command: "node", StartupTimeoutMs: -1},
		{ServerName: "neg_call", Transport: "stdio", Command: "node", ToolCallTimeoutMs: -5},
		{ServerName: "neg_close", Transport: "stdio", Command: "node", CloseTimeoutMs: -1},
		{ServerName: "small_cat_len", Transport: "stdio", Command: "node", CatalogDescriptionMaxLength: 2},
		{ServerName: "bad_load", Transport: "stdio", Command: "node", ToolLoading: "lazy"},
	}
	for _, spec := range badSpecs {
		if err := validateDSHMCPServerSpec(spec); err == nil {
			t.Fatalf("expected spec %+v to fail validation", spec)
		}
	}
	// Without credentials, non-credential ${...} literals in args remain valid.
	if err := validateDSHMCPServerSpec(DSHMCPServerSpec{
		ServerName: "literal_ok",
		Transport:  "stdio",
		Command:    "node",
		Args:       []string{"--format=${name}"},
	}); err != nil {
		t.Fatalf("expected literal ${name} without env secrets to validate, got %v", err)
	}
}

func TestDSHMCPBridgeDisabledByDefaultAndRequestGatePreserved(t *testing.T) {
	r := NewDSHRunner()
	defer r.Close()
	if r.DSHMCPBridgeEnabled() {
		t.Fatal("DSH MCP bridge must be disabled by default")
	}
	info, err := r.DSHMCPBridgeStatus(context.Background())
	if err != nil {
		t.Fatalf("status when disabled: %v", err)
	}
	if info.Enabled || info.Ready {
		t.Fatalf("expected disabled status, got %+v", info)
	}
	_, err = r.DSHSyncSessionMCPs(context.Background(), "session-1", nil)
	var bridgeErr *DSHMCPBridgeError
	if !errors.As(err, &bridgeErr) || bridgeErr.Code != "bridge_disabled" {
		t.Fatalf("expected bridge_disabled error, got %v", err)
	}
	// Batch 3 must not weaken ordinary chat MCP/Library rejection gates.
	if err := validateDSHRequest(AgentRequest{Backend: chatmodel.BackendDSH, MCP: &MCPServer{URL: "http://127.0.0.1:1/mcp"}}); err == nil {
		t.Fatal("expected validateDSHRequest to keep rejecting ordinary chat MCP")
	}
	if err := validateDSHRequest(AgentRequest{Backend: chatmodel.BackendDSH, Library: library.Runtime{MCPs: []library.Entry{{ID: "m1"}}}}); err == nil {
		t.Fatal("expected validateDSHRequest to keep rejecting ordinary chat Library MCPs")
	}
	if err := validateDSHRequest(AgentRequest{Backend: chatmodel.BackendDSH, Library: library.Runtime{Skills: []library.Entry{{ID: "s1"}}}}); err == nil {
		t.Fatal("expected validateDSHRequest to keep rejecting ordinary chat Library Skills")
	}
}

// writeDSHFakeBridgeBinary builds a small fake DSH binary script that records CLI args and bridge env
// while pointing startup readiness to the supplied httptest.Server URL.
func writeDSHFakeBridgeBinary(t *testing.T, serverURL, recordPath string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake binary helper")
	}
	script := filepath.Join(t.TempDir(), "fake-dsh")
	body := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "0.3.0-rc.3"
  exit 0
fi
printf 'ARGS=%%s\nSECRET=%%s\nLIFECYCLE=%%s\n' "$*" "${SPOOL_DSH_MCP_BRIDGE_SECRET:-}" "${SPOOL_DSH_MCP_BRIDGE_LIFECYCLE:-}" > %q
echo "ready %s/?token=fixture-token"
while sleep 1; do :; done
`, recordPath, serverURL)
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestDSHMCPBridgeFakeHostPatchArgsHandshakeAndCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake binary helper")
	}
	recordDisabled := filepath.Join(t.TempDir(), "disabled.txt")
	recordEnabled := filepath.Join(t.TempDir(), "enabled.txt")

	var bridgeMu sync.Mutex
	var expectedSecret string
	var handshakeMode = "ok"
	var mountedBySession = map[string][]DSHMCPMountedServer{}
	var unverifiedCleanup bool

	f := newDSHFixture(t)
	origServe := f.server.Config.Handler
	f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != dshBridgeRoutePath {
			origServe.ServeHTTP(w, req)
			return
		}
		if req.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		bridgeMu.Lock()
		secret := expectedSecret
		mode := handshakeMode
		unverified := unverifiedCleanup
		bridgeMu.Unlock()
		if secret != "" && req.Header.Get(dshBridgeSecretHeader) != secret {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"ok":false,"code":"invalid_bridge_secret","error":"mismatch"}`)
			return
		}
		var payload map[string]any
		_ = json.NewDecoder(req.Body).Decode(&payload)
		action, _ := payload["action"].(string)
		w.Header().Set("Content-Type", "application/json")
		switch action {
		case "handshake":
			if mode == "wrong_runtime" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":                  true,
					"bridgeName":          dshBridgeName,
					"bridgeVersion":       dshBridgeVersion,
					"protocolVersion":     dshBridgeProtocolVersion,
					"dshRuntimeVersion":   "0.3.0-rc.9",
					"supportedTransports": []string{"streamable-http", "stdio"},
				})
				return
			}
			if mode == "missing" {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"ok":false,"code":"not_found","error":"missing"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":                  true,
				"bridgeName":          dshBridgeName,
				"bridgeVersion":       dshBridgeVersion,
				"protocolVersion":     dshBridgeProtocolVersion,
				"dshRuntimeVersion":   dshBridgeExpectedRuntime,
				"supportedTransports": []string{"streamable-http", "stdio"},
			})
		case "sync":
			sid, _ := payload["sessionId"].(string)
			rawServers, _ := payload["servers"].([]any)
			bridgeMu.Lock()
			list := make([]DSHMCPMountedServer, 0, len(rawServers))
			mountedNames := make([]string, 0, len(rawServers))
			for _, item := range rawServers {
				m, _ := item.(map[string]any)
				name, _ := m["serverName"].(string)
				transport, _ := m["transport"].(string)
				tl, _ := m["toolLoading"].(string)
				rk, _ := m["reuseKey"].(string)
				list = append(list, DSHMCPMountedServer{
					ServerName:  name,
					Transport:   transport,
					ToolLoading: tl,
					ReuseKey:    rk,
					State:       "connected",
					ToolCount:   1,
				})
				mountedNames = append(mountedNames, name)
			}
			mountedBySession[sid] = list
			bridgeMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":           true,
				"sessionId":    sid,
				"agentPresent": true,
				"agentStatus":  "idle",
				"servers":      list,
				"reused":       []string{},
				"mounted":      mountedNames,
				"removed":      []string{},
			})
		case "status":
			sid, _ := payload["sessionId"].(string)
			bridgeMu.Lock()
			list := append([]DSHMCPMountedServer(nil), mountedBySession[sid]...)
			bridgeMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":           true,
				"sessionId":    sid,
				"agentPresent": true,
				"agentStatus":  "idle",
				"servers":      list,
			})
		case "unmount":
			sid, _ := payload["sessionId"].(string)
			if unverified {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":                false,
					"code":              "cleanup_unverified",
					"error":             "transport closure was not confirmed",
					"sessionId":         sid,
					"unmounted":         []string{"svc1"},
					"closeConfirmed":    false,
					"cleanupUnverified": map[string]string{"svc1": "timeout"},
				})
				return
			}
			bridgeMu.Lock()
			delete(mountedBySession, sid)
			bridgeMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":             true,
				"sessionId":      sid,
				"unmounted":      []string{"svc1"},
				"closeConfirmed": true,
			})
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"ok":false,"code":"unknown_action"}`)
		}
	})

	// 1. MCP 默认禁用；固定 policy companion 仍加载自己的 patch。
	r := NewDSHRunner()
	r.ConfigureDSH(writeDSHFakeBridgeBinary(t, f.server.URL, recordDisabled), t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := r.Catalog(ctx); err != nil {
		t.Fatalf("catalog with bridge disabled: %v", err)
	}
	rawDisabled, err := os.ReadFile(recordDisabled)
	if err != nil {
		t.Fatalf("read disabled args: %v", err)
	}
	if !strings.Contains(string(rawDisabled), "policy.patch.yml") || strings.Contains(string(rawDisabled), "bridge.patch.yml") || !strings.Contains(string(rawDisabled), "SECRET=\n") {
		t.Fatalf("disabled MCP bridge should only pass the policy patch, without an MCP secret, got:\n%s", rawDisabled)
	}

	// 2. Enable bridge while host is idle: host recreates with --patch + secret, handshake succeeds, sync/status/unmount work concurrently.
	r.ConfigureDSH(writeDSHFakeBridgeBinary(t, f.server.URL, recordEnabled), t.TempDir())
	r.ConfigureDSHMCPBridge(true)
	info, err := r.DSHMCPBridgeStatus(ctx)
	if err != nil {
		t.Fatalf("bridge status enabled: %v", err)
	}
	if !info.Enabled || !info.Ready || info.BridgeName != dshBridgeName || info.DSHRuntimeVersion != dshBridgeExpectedRuntime {
		t.Fatalf("unexpected bridge info: %+v", info)
	}
	rawEnabled, err := os.ReadFile(recordEnabled)
	if err != nil {
		t.Fatalf("read enabled args: %v", err)
	}
	var patchPath, recordedSecret, lifecyclePath string
	for _, line := range strings.Split(strings.TrimSpace(string(rawEnabled)), "\n") {
		if strings.HasPrefix(line, "ARGS=") {
			fields := strings.Fields(strings.TrimPrefix(line, "ARGS="))
			for i := 0; i+1 < len(fields); i++ {
				if fields[i] == "--patch" {
					patchPath = fields[i+1]
				}
			}
		}
		if strings.HasPrefix(line, "SECRET=") {
			recordedSecret = strings.TrimPrefix(line, "SECRET=")
		}
		if strings.HasPrefix(line, "LIFECYCLE=") {
			lifecyclePath = strings.TrimPrefix(line, "LIFECYCLE=")
		}
	}
	if patchPath == "" || len(recordedSecret) != 64 {
		t.Fatalf("expected --patch and 64-char hex secret, got:\n%s", rawEnabled)
	}
	bridgeDir := filepath.Dir(patchPath)
	if lifecyclePath != filepath.Join(bridgeDir, dshBridgeLifecycleFile) {
		t.Fatal("失效凭据必须位于当前 Host 的私有桥接目录")
	}
	if _, err := os.Stat(filepath.Join(bridgeDir, "package.json")); err != nil {
		t.Fatalf("expected extracted package.json: %v", err)
	}
	bridgeMu.Lock()
	expectedSecret = recordedSecret
	bridgeMu.Unlock()

	// Concurrent sync & status calls for -race verification.
	var wg sync.WaitGroup
	spec := DSHMCPServerSpec{
		ServerName:         "svc1",
		Transport:          "streamable-http",
		URL:                "http://127.0.0.1:43210/mcp",
		Headers:            map[string]string{"Authorization": "Bearer secret-concurrent"},
		ToolLoading:        "eager",
		ResourceRevision:   "r1",
		CredentialRevision: "c1",
	}
	for i := range 4 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sid := fmt.Sprintf("session-%d", idx)
			if _, syncErr := r.DSHSyncSessionMCPs(ctx, sid, []DSHMCPServerSpec{spec}); syncErr != nil {
				t.Errorf("concurrent sync %s: %v", sid, syncErr)
			}
			if _, statErr := r.DSHSessionMCPStatus(ctx, sid); statErr != nil {
				t.Errorf("concurrent status %s: %v", sid, statErr)
			}
		}(i)
	}
	wg.Wait()

	// Verify cleanup_unverified error propagation.
	bridgeMu.Lock()
	unverifiedCleanup = true
	bridgeMu.Unlock()
	_, err = r.DSHUnmountSessionMCPs(ctx, "session-0", false)
	var bErr *DSHMCPBridgeError
	if !errors.As(err, &bErr) || bErr.Code != "cleanup_unverified" || bErr.CleanupUnverified["svc1"] == "" {
		t.Fatalf("expected cleanup_unverified error, got %v", err)
	}
	bridgeMu.Lock()
	unverifiedCleanup = false
	bridgeMu.Unlock()
	unmountRes, err := r.DSHUnmountSessionMCPs(ctx, "session-0", false)
	if err != nil || !unmountRes.CloseConfirmed {
		t.Fatalf("expected confirmed unmount, got res=%+v err=%v", unmountRes, err)
	}

	// Close host and verify bridge temporary directory is removed with zero residue.
	if err := r.Close(); err != nil {
		t.Fatalf("runner close: %v", err)
	}
	if _, err := os.Stat(bridgeDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected bridge temp dir %s removed on host close, stat err=%v", bridgeDir, err)
	}

	// 3. Handshake mismatch fail-closed (wrong runtime version and missing route).
	for _, mode := range []string{"wrong_runtime", "missing"} {
		t.Run("handshake_"+mode, func(t *testing.T) {
			bridgeMu.Lock()
			expectedSecret = ""
			handshakeMode = mode
			bridgeMu.Unlock()
			badRunner := NewDSHRunner()
			defer badRunner.Close()
			rec := filepath.Join(t.TempDir(), "rec.txt")
			badRunner.ConfigureDSH(writeDSHFakeBridgeBinary(t, f.server.URL, rec), t.TempDir())
			badRunner.ConfigureDSHMCPBridge(true)
			if _, err := badRunner.DSHMCPBridgeStatus(ctx); err == nil {
				t.Fatalf("expected handshake mode %s to fail closed", mode)
			}
		})
	}
}

func TestDSHMCPBridgeRecoversFirstMessageBeforeNativeSubmission(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake binary helper")
	}
	for _, tc := range []struct {
		name         string
		failures     int
		code         string
		unmountError string
		wantHosts    int
		wantPrompt   int
		changeBinary bool
	}{
		{"one disposed host", 1, "bridge_disposed", "", 2, 1, false},
		{"old route already gone", 1, "bridge_disposed", "http_404", 2, 1, false},
		{"sync route gone with evidence", 1, "disposed_http_404", "http_404", 2, 1, false},
		{"sync non JSON with evidence", 1, "disposed_invalid_response", "http_404", 2, 1, false},
		{"second sync route also gone", 2, "disposed_http_404", "http_404", 2, 0, false},
		{"sync route gone with unverified unmount", 1, "disposed_http_404", "cleanup_unverified", 1, 0, false},
		{"sync 404 without evidence", 1, "http_404", "", 1, 0, false},
		{"sync 404 with forged evidence", 1, "forged_http_404", "", 1, 0, false},
		{"sync non JSON without evidence", 1, "invalid_response", "", 1, 0, false},
		{"second host also disposed", 2, "bridge_disposed", "", 2, 0, false},
		{"unverified sync", 1, "cleanup_unverified", "", 1, 0, false},
		{"unverified unmount", 1, "bridge_disposed", "cleanup_unverified", 1, 0, false},
		{"ordinary mount failure", 1, "mount_failed", "", 1, 0, false},
		{"disposed after submission", 0, "", "bridge_disposed", 1, 1, false},
		{"binary changed during recovery", 1, "bridge_disposed", "", 2, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newDSHFixture(t)
			r := NewDSHRunner()
			defer func() {
				if err := r.Close(); err != nil {
					t.Error(err)
				}
			}()
			home := t.TempDir()
			changedBinary := ""
			if tc.changeBinary {
				changedBinary = writeDSHFakeBridgeBinary(t, f.server.URL, filepath.Join(t.TempDir(), "args"))
			}
			var mu sync.Mutex
			var hosts, syncs int
			secrets := map[string]bool{}
			f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path != dshBridgeRoutePath {
					f.serve(w, req)
					return
				}
				var payload struct {
					Action    string              `json:"action"`
					SessionID string              `json:"sessionId"`
					Servers   []dshBridgeWireSpec `json:"servers"`
				}
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				mu.Lock()
				defer mu.Unlock()
				out := map[string]any{"ok": true, "sessionId": payload.SessionID}
				switch payload.Action {
				case "handshake":
					secret := req.Header.Get(dshBridgeSecretHeader)
					if secret == "" || secrets[secret] {
						t.Error("恢复必须启动具有独立桥接凭据的新 Host")
					}
					secrets[secret] = true
					hosts++
					out = map[string]any{"ok": true, "bridgeName": dshBridgeName, "bridgeVersion": dshBridgeVersion,
						"protocolVersion": dshBridgeProtocolVersion, "dshRuntimeVersion": dshBridgeExpectedRuntime, "supportedTransports": []string{"streamable-http", "stdio"}}
				case "sync":
					syncs++
					if len(payload.Servers) != 1 || payload.Servers[0].ServerName != "spool_code_mode" {
						t.Error("恢复发送前仍须挂载原有 MCP")
					}
					if syncs <= tc.failures {
						if tc.changeBinary {
							r.ConfigureDSH(changedBinary, home)
						}
						if strings.HasPrefix(tc.code, "disposed_") || tc.code == "forged_http_404" {
							r.mu.Lock()
							dir := r.host.bridgeDir
							r.mu.Unlock()
							evidence := dshBridgeDisposalEvidence(req.Header.Get(dshBridgeSecretHeader))
							if tc.code == "forged_http_404" {
								evidence = dshBridgeDisposalEvidence("other-host")
							}
							if err := os.WriteFile(filepath.Join(dir, dshBridgeLifecycleFile), evidence, 0o600); err != nil {
								t.Error(err)
							}
						}
						if strings.Contains(tc.code, "http_404") || strings.Contains(tc.code, "invalid_response") {
							w.WriteHeader(http.StatusNotFound)
							if strings.Contains(tc.code, "invalid_response") {
								_, _ = w.Write([]byte("route not found"))
								return
							}
							out = map[string]any{"ok": false} // 模拟插件路由已移除后的默认 JSON 404。
						} else {
							w.WriteHeader(http.StatusServiceUnavailable)
							out = map[string]any{"ok": false, "code": tc.code}
						}
					}
				case "unmount":
					if tc.unmountError != "" && hosts == 1 {
						w.WriteHeader(http.StatusServiceUnavailable)
						out = map[string]any{"ok": false, "code": tc.unmountError}
					} else {
						out["closeConfirmed"] = true
					}
				default:
					t.Errorf("未知桥接操作：%s", payload.Action)
				}
				_ = json.NewEncoder(w).Encode(out)
			})
			r.ConfigureDSH(writeDSHFakeBridgeBinary(t, f.server.URL, filepath.Join(t.TempDir(), "args")), home)
			r.ConfigureDSHMCPBridge(true)
			ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
			defer cancel()
			result, err := r.Run(ctx, AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, Prompt: "First message",
				MCP: &MCPServer{URL: "http://127.0.0.1:43210/mcp", Token: "fixture"}}, nil)
			if tc.wantPrompt == 0 {
				if err == nil || !result.DSHInputNotSubmitted {
					t.Fatalf("未发送的失败回合不应成功：result=%+v err=%v", result, err)
				}
			} else if (err != nil) != (tc.unmountError == "bridge_disposed") || result.Text != "hello back" || result.DSHInputNotSubmitted {
				t.Fatalf("首条消息结果不符：result=%+v err=%v", result, err)
			}
			mu.Lock()
			gotHosts, gotSyncs := hosts, syncs
			mu.Unlock()
			f.mu.Lock()
			requests := append([]string(nil), f.requests...)
			f.mu.Unlock()
			creates, prompts := 0, 0
			for _, method := range requests {
				switch method {
				case "session/create":
					creates++
				case "session/prompt":
					prompts++
				}
			}
			wantSyncs := tc.wantHosts
			if tc.changeBinary {
				wantSyncs = 1 // 新来源不能激活会话、挂载工具或提交输入。
			}
			if gotHosts != tc.wantHosts || gotSyncs != wantSyncs || creates != 1 || prompts != tc.wantPrompt {
				t.Fatalf("host=%d sync=%d create=%d prompt=%d", gotHosts, gotSyncs, creates, prompts)
			}
		})
	}
}

func TestDSHMCPBridgeRecoveryWaitRespectsOtherTurnsAndCancellation(t *testing.T) {
	t.Parallel()
	f := newDSHFixture(t)
	r := f.runner(t)
	h, release, err := r.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	// 另一个回合还在使用旧 Host。新请求不能复用或强制关闭它。
	r.mu.Lock()
	h.bridgeDisposed = true
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	result, err := r.Run(ctx, AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, Prompt: "first"}, nil)
	if !errors.Is(err, context.DeadlineExceeded) || !result.DSHInputNotSubmitted || h.client.ctx.Err() != nil {
		t.Fatalf("等待期间取消不应提交输入或打断其他回合：result=%+v err=%v host=%v", result, err, h.client.ctx.Err())
	}
}

func TestDSHMCPBridgeDrainingPreservesNativeControls(t *testing.T) {
	t.Parallel()
	f := newDSHSubagentFixture(t)
	f.child("root-b", "child-b", true)
	r := f.base.runner(t)
	r.ConfigureDSHMCPBridge(true)
	r.mu.Lock()
	r.host.bridgeEnabled, r.hostMCPBridge = true, true
	r.host.bridgeInfo = DSHMCPBridgeInfo{Enabled: true, Ready: true}
	r.mu.Unlock()
	h, release, err := r.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release() // 另一回合仍持有原生连接，不能重启 Host。
	r.mu.Lock()
	h.bridgeDisposed = true
	r.mu.Unlock()
	q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, NativeSessionID: "root-b", WorkingDirectory: f.base.cwd}
	if info, err := r.DSHMCPBridgeStatus(t.Context()); err != nil || !info.Enabled || info.Ready {
		t.Fatalf("失效桥接应可查询但不再报告就绪：info=%+v err=%v", info, err)
	}
	if _, err := r.DSHSyncSessionMCPs(t.Context(), q.NativeSessionID, nil); !errors.Is(err, errDSHBridgeDraining) {
		t.Fatalf("失效桥接仍应拒绝新挂载：%v", err)
	}
	if _, err := r.Prepare(t.Context(), q); !errors.Is(err, errDSHBridgeDraining) {
		t.Fatalf("失效桥接仍应拒绝新准备：%v", err)
	}
	if _, err := r.History(t.Context(), q.NativeSessionID); err != nil {
		t.Fatalf("其他回合的原生历史读取被阻止：%v", err)
	}
	if tree, err := r.Subagents(t.Context(), q); err != nil || len(tree.Subagents) != 1 {
		t.Fatalf("其他回合的子 Agent 读取被阻止：tree=%+v err=%v", tree, err)
	}
	if result, err := r.InterruptSubagent(t.Context(), q, "child-b"); err != nil || !result.Stopped {
		t.Fatalf("其他回合的子 Agent 无法中断：result=%+v err=%v", result, err)
	}
	if h.client.ctx.Err() != nil {
		t.Fatal("读取和中断不能关闭其他回合持有的连接")
	}
}

func TestDSHMCPBridgeSecurityAndLifecycleRegressions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake binary helper")
	}

	// 1. prepareDSHBridgeAssets uses spool-<uid>/spool namespace when SPOOL_RUN_ROOT is empty.
	t.Run("temp_namespace_without_run_root", func(t *testing.T) {
		t.Setenv("SPOOL_RUN_ROOT", "")
		assets, err := prepareDSHBridgeAssets()
		if err != nil {
			t.Fatalf("prepareDSHBridgeAssets: %v", err)
		}
		defer os.RemoveAll(assets.dir)
		wantParent := filepath.Join(os.TempDir(), fmt.Sprintf("spool-%d", os.Getuid()), "spool")
		if filepath.Dir(assets.dir) != wantParent {
			t.Fatalf("bridge assets dir = %q, want parent %q", assets.dir, wantParent)
		}
	})

	// 2. Parent environment SPOOL_DSH_MCP_BRIDGE_SECRET is stripped when disabled and not duplicated when enabled.
	t.Run("strip_inherited_bridge_secret", func(t *testing.T) {
		t.Setenv(dshBridgeSecretEnv, "stale-parent-secret-must-not-leak-0123456789")
		t.Setenv(dshBridgeLifecycleEnv, "stale-parent-lifecycle-path")
		f := newDSHFixture(t)
		rec := filepath.Join(t.TempDir(), "disabled-env.txt")
		r := NewDSHRunner()
		defer r.Close()
		r.ConfigureDSH(writeDSHFakeBridgeBinary(t, f.server.URL, rec), t.TempDir())
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := r.Catalog(ctx); err != nil {
			t.Fatalf("catalog: %v", err)
		}
		raw, err := os.ReadFile(rec)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "stale-parent-") || !strings.Contains(string(raw), "SECRET=\n") || !strings.Contains(string(raw), "LIFECYCLE=\n") {
			t.Fatalf("disabled DSH host inherited parent bridge secret:\n%s", raw)
		}
	})

	// 3. Shared runner regression matrix:
	//    - DSHMCPBridgeStatus deep-copies SupportedTransports
	//    - metadataHostCheck detects mcpBridgeEnabled toggles
	//    - DSHSyncSessionMCPs blocks on detached chat.cleanupErr and blocks concurrent Prepare/Run
	//    - cleanup_unverified from bridge blocks subsequent Sync/Prepare/Run until Host closes
	//    - DSHUnmountSessionMCPs unmounts running old Host even after ConfigureDSHMCPBridge(false) and never cold-starts a Host
	//    - bridgeCall aborts promptly when h.client.ctx is canceled
	t.Run("runner_gates_unmount_and_cancel", func(t *testing.T) {
		f := newDSHFixture(t)
		var (
			bridgeMu       sync.Mutex
			syncBlockStart = make(chan struct{}, 1)
			syncBlockRel   = make(chan struct{})
			blockSync      bool
			failUnmount    bool
			unmountCalls   int
			hangBridge     bool
			hangStarted    = make(chan struct{}, 1)
		)
		origServe := f.server.Config.Handler
		f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path != dshBridgeRoutePath {
				origServe.ServeHTTP(w, req)
				return
			}
			var payload map[string]any
			_ = json.NewDecoder(req.Body).Decode(&payload)
			action, _ := payload["action"].(string)
			w.Header().Set("Content-Type", "application/json")
			switch action {
			case "handshake":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":                  true,
					"bridgeName":          dshBridgeName,
					"bridgeVersion":       dshBridgeVersion,
					"protocolVersion":     dshBridgeProtocolVersion,
					"dshRuntimeVersion":   dshBridgeExpectedRuntime,
					"supportedTransports": []string{"streamable-http", "stdio"},
				})
			case "sync":
				bridgeMu.Lock()
				shouldBlock := blockSync
				bridgeMu.Unlock()
				if shouldBlock {
					select {
					case syncBlockStart <- struct{}{}:
					default:
					}
					<-syncBlockRel
				}
				sid, _ := payload["sessionId"].(string)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":           true,
					"sessionId":    sid,
					"agentPresent": true,
					"agentStatus":  "idle",
					"servers":      []any{},
					"reused":       []string{},
					"mounted":      []string{"svc1"},
					"removed":      []string{},
				})
			case "status":
				bridgeMu.Lock()
				shouldHang := hangBridge
				bridgeMu.Unlock()
				if shouldHang {
					select {
					case hangStarted <- struct{}{}:
					default:
					}
					<-req.Context().Done()
					return
				}
				sid, _ := payload["sessionId"].(string)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":           true,
					"sessionId":    sid,
					"agentPresent": true,
					"agentStatus":  "idle",
					"servers":      []any{},
				})
			case "unmount":
				sid, _ := payload["sessionId"].(string)
				bridgeMu.Lock()
				unmountCalls++
				shouldFail := failUnmount
				bridgeMu.Unlock()
				if shouldFail {
					w.WriteHeader(http.StatusInternalServerError)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"ok":                false,
						"code":              "cleanup_unverified",
						"error":             "transport did not close",
						"sessionId":         sid,
						"unmounted":         []string{"svc1"},
						"closeConfirmed":    false,
						"cleanupUnverified": map[string]string{"svc1": "timeout"},
					})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":             true,
					"sessionId":      sid,
					"unmounted":      []string{"svc1"},
					"closeConfirmed": true,
				})
			}
		})

		rec := filepath.Join(t.TempDir(), "host-rec.txt")
		r := NewDSHRunner()
		r.ConfigureDSH(writeDSHFakeBridgeBinary(t, f.server.URL, rec), t.TempDir())
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		// Unmount when no Host is running must NOT cold-start a Host.
		if res, err := r.DSHUnmountSessionMCPs(ctx, "session-cold", false); err != nil || !res.CloseConfirmed {
			t.Fatalf("unmount without live host: res=%+v err=%v", res, err)
		}
		if _, err := os.Stat(rec); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("DSHUnmountSessionMCPs cold-started a host (record stat err=%v)", err)
		}

		// Start bridge-enabled host and verify SupportedTransports deep copy.
		r.ConfigureDSHMCPBridge(true)
		info1, err := r.DSHMCPBridgeStatus(ctx)
		if err != nil {
			t.Fatalf("status: %v", err)
		}
		info1.SupportedTransports[0] = "mutated"
		info2, err := r.DSHMCPBridgeStatus(ctx)
		if err != nil {
			t.Fatalf("status 2: %v", err)
		}
		if info2.SupportedTransports[0] != "streamable-http" {
			t.Fatalf("SupportedTransports was mutated in shared host state: %v", info2.SupportedTransports)
		}

		// metadataHostCheck detects mcpBridgeEnabled change.
		r.mu.Lock()
		liveHost := r.host
		r.mu.Unlock()
		metaCheck := r.metadataHostCheck(liveHost)
		if err := metaCheck(ctx); err != nil {
			t.Fatalf("metadataHostCheck before toggle: %v", err)
		}
		r.ConfigureDSHMCPBridge(false)
		if err := metaCheck(ctx); err == nil {
			t.Fatal("metadataHostCheck should fail after mcpBridgeEnabled changed")
		}

		// Unmount must still reach the live bridge-enabled Host even after ConfigureDSHMCPBridge(false).
		resDisabledUnmount, err := r.DSHUnmountSessionMCPs(ctx, "session-live", false)
		if err != nil || !resDisabledUnmount.CloseConfirmed {
			t.Fatalf("unmount after admin toggle off failed: res=%+v err=%v", resDisabledUnmount, err)
		}
		bridgeMu.Lock()
		gotUnmountCalls := unmountCalls
		bridgeMu.Unlock()
		if gotUnmountCalls != 1 {
			t.Fatalf("expected unmount to reach live old host even with bridge toggled off, got %d calls", gotUnmountCalls)
		}

		// Re-enable for remaining checks on the same live Host.
		r.ConfigureDSHMCPBridge(true)

		// Detached chat with cleanupErr (r.sessions[sid] already deleted after turn release) must still block Sync.
		r.mu.Lock()
		r.chats["chat-broken"] = &dshChat{
			session:    "session-broken",
			cleanupErr: errors.New("previous turn cancel unconfirmed"),
		}
		r.mu.Unlock()
		_, err = r.DSHSyncSessionMCPs(ctx, "session-broken", nil)
		var bErr *DSHMCPBridgeError
		if !errors.As(err, &bErr) || bErr.Code != "cleanup_unverified" {
			t.Fatalf("expected cleanup_unverified for detached broken chat, got %v", err)
		}

		// Concurrent sync holds session lease and blocks concurrent Prepare and Sync on same session.
		bridgeMu.Lock()
		blockSync = true
		bridgeMu.Unlock()
		syncDone := make(chan error, 1)
		go func() {
			_, syncErr := r.DSHSyncSessionMCPs(ctx, "session-race", nil)
			syncDone <- syncErr
		}()
		select {
		case <-syncBlockStart:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for sync to block")
		}
		if _, err := r.DSHSyncSessionMCPs(ctx, "session-race", nil); err == nil {
			t.Fatal("expected concurrent sync on same session to be rejected")
		}
		if _, err := r.DSHUnmountSessionMCPs(ctx, "session-race", true); !errors.As(err, &bErr) || bErr.Code != "session_busy" {
			t.Fatalf("expected force unmount to stay serialized against in-flight sync, got %v", err)
		}
		if _, err := r.Prepare(ctx, AgentRequest{
			ChatID:           chatmodel.NewID(),
			Backend:          chatmodel.BackendDSH,
			WorkingDirectory: t.TempDir(),
			NativeSessionID:  "session-race",
		}); err == nil || !strings.Contains(err.Error(), "bridge operation is in progress") {
			t.Fatalf("expected Prepare to be blocked during bridge sync, got %v", err)
		}
		close(syncBlockRel)
		if err := <-syncDone; err != nil {
			t.Fatalf("blocked sync failed: %v", err)
		}
		bridgeMu.Lock()
		blockSync = false
		bridgeMu.Unlock()

		// cleanup_unverified from bridge must block subsequent Sync, Prepare, and Run on that session.
		chatID := chatmodel.NewID()
		r.mu.Lock()
		r.chats[chatID] = &dshChat{session: "session-unverified"}
		r.mu.Unlock()
		bridgeMu.Lock()
		failUnmount = true
		bridgeMu.Unlock()
		_, err = r.DSHUnmountSessionMCPs(ctx, "session-unverified", false)
		if !errors.As(err, &bErr) || bErr.Code != "cleanup_unverified" {
			t.Fatalf("expected cleanup_unverified from unmount, got %v", err)
		}
		if _, err := r.DSHSyncSessionMCPs(ctx, "session-unverified", nil); !errors.As(err, &bErr) || bErr.Code != "cleanup_unverified" {
			t.Fatalf("expected sync to be blocked by recorded bridge cleanup_unverified, got %v", err)
		}
		if _, err := r.Prepare(ctx, AgentRequest{
			ChatID:           chatID,
			Backend:          chatmodel.BackendDSH,
			WorkingDirectory: t.TempDir(),
			NativeSessionID:  "session-unverified",
		}); !errors.As(err, &bErr) || bErr.Code != "cleanup_unverified" {
			t.Fatalf("expected Prepare to be blocked after bridge cleanup_unverified, got %v", err)
		}
		if _, err := r.Run(ctx, AgentRequest{
			ChatID:           chatmodel.NewID(),
			Backend:          chatmodel.BackendDSH,
			WorkingDirectory: t.TempDir(),
			NativeSessionID:  "session-unverified",
			Prompt:           "hi",
		}, nil); !errors.As(err, &bErr) || bErr.Code != "cleanup_unverified" {
			t.Fatalf("expected Run on new chat targeting unverified session to be blocked, got %v", err)
		}
		if snap := r.Snapshot(chatID); snap == nil || snap.Cleanup != "cleanup_unverified" || snap.Status != "unavailable" {
			t.Fatalf("expected chat snapshot marked cleanup_unverified/unavailable, got %+v", snap)
		}
		// Repeated bridge cleanup_unverified joins errors; Host restart must still clear pure bridge errors
		// without clearing unrelated turn cleanup errors.
		if _, err := r.DSHUnmountSessionMCPs(ctx, "session-unverified", false); !errors.As(err, &bErr) || bErr.Code != "cleanup_unverified" {
			t.Fatalf("expected repeated cleanup_unverified from unmount, got %v", err)
		}
		mixedChatID := chatmodel.NewID()
		r.mu.Lock()
		r.chats[mixedChatID] = &dshChat{
			session:    "session-mixed",
			cleanupErr: errors.Join(errors.New("turn cleanup failed"), &DSHMCPBridgeError{Code: "cleanup_unverified", Message: "bridge"}),
		}
		r.clearBridgeCleanupStateLocked()
		clearedPure := r.chats[chatID].cleanupErr == nil && r.chats[chatID].state.Status == "disconnected"
		keptMixed := r.chats[mixedChatID].cleanupErr != nil
		r.mu.Unlock()
		if !clearedPure || !keptMixed {
			t.Fatalf("clearBridgeCleanupStateLocked: clearedPure=%v keptMixed=%v, want true/true", clearedPure, keptMixed)
		}

		// bridgeCall aborts promptly when client.ctx is canceled even if caller passes context.Background().
		bridgeMu.Lock()
		hangBridge = true
		bridgeMu.Unlock()
		callDone := make(chan error, 1)
		go func() {
			_, callErr := liveHost.bridgeStatus(context.Background(), "session-hang")
			callDone <- callErr
		}()
		select {
		case <-hangStarted:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for hanging bridgeCall")
		}
		liveHost.client.Close()
		select {
		case callErr := <-callDone:
			if callErr == nil {
				t.Fatal("expected bridgeCall to fail when client.ctx closes")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("bridgeCall hung after client.ctx cancellation")
		}

		if err := r.Close(); err != nil {
			t.Fatalf("close runner: %v", err)
		}
	})
}

func TestDSHMCPBridgeJSPluginEdgeCases(t *testing.T) {
	jsBin, err := exec.LookPath("bun")
	if err != nil {
		jsBin, err = exec.LookPath("node")
		if err != nil {
			t.Skip("bun or node executable required to unit-test dshbridge/index.mjs")
		}
	}
	assets, err := prepareDSHBridgeAssets()
	if err != nil {
		t.Fatalf("prepareDSHBridgeAssets: %v", err)
	}
	defer os.RemoveAll(assets.dir)

	// Build a minimal fake installAnchor + @deepseek-ai/dsh-mcp-client harness in t.TempDir()
	// to deterministically test mount failure cleanup_unverified, agent replacement/disposal,
	// concurrent sync+unmount serialization, inbox busy checks, non-root origin refusal, and version mismatch.
	fakeRoot := t.TempDir()
	anchorPkg := filepath.Join(fakeRoot, "package.json")
	mcpPkgDir := filepath.Join(fakeRoot, "node_modules", "@deepseek-ai", "dsh-mcp-client")
	if err := os.MkdirAll(mcpPkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(anchorPkg, []byte(`{"name":"@deepseek-ai/dsh","version":"0.3.0-rc.3"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mcpPkgDir, "package.json"), []byte(`{"name":"@deepseek-ai/dsh-mcp-client","version":"0.3.0-rc.3","type":"module","main":"./index.js"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fakeMCPClient := `
globalThis.__mcpBehavior = globalThis.__mcpBehavior || {
  failMount: false,
  disposeConfirmed: true,
  mountDelayMs: 0,
  disposedCount: 0,
}
export class McpClientHost {
  constructor(ctx) {
    this.ctx = ctx
    ctx.provide('mcpClientHost', this)
  }
  validate(input) { return input }
  mount(config) {
    const b = globalThis.__mcpBehavior
    b.lastConfig = config
    const ready = (async () => {
      if (b.mountDelayMs > 0) await new Promise((r) => setTimeout(r, b.mountDelayMs))
      if (b.failMount) throw new Error('simulated startup hang')
      return { current: () => ({ state: 'connected', toolCount: 1 }) }
    })()
    return {
      ready,
      dispose: async () => {
        globalThis.__mcpBehavior.disposedCount += 1
        if (Array.isArray(globalThis.__mcpBehavior.disposedServers)) {
          globalThis.__mcpBehavior.disposedServers.push(config.serverName)
        }
        if (!globalThis.__mcpBehavior.disposeConfirmed) return { closeConfirmed: false, cleanupError: new Error('stuck subprocess') }
        return { closeConfirmed: true }
      },
    }
  }
}
`
	if err := os.WriteFile(filepath.Join(mcpPkgDir, "index.js"), []byte(fakeMCPClient), 0o600); err != nil {
		t.Fatal(err)
	}

	driver := filepath.Join(t.TempDir(), "driver.mjs")
	driverSrc := fmt.Sprintf(`
import assert from 'node:assert/strict'
import { createHmac } from 'node:crypto'
import { existsSync, readFileSync } from 'node:fs'
import { Readable } from 'node:stream'
import { pathToFileURL } from 'node:url'

const secret = '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef'
const lifecyclePath = %q
process.env.SPOOL_DSH_MCP_BRIDGE_SECRET = secret
process.env.SPOOL_DSH_MCP_BRIDGE_LIFECYCLE = lifecyclePath

const bridgeMod = await import(pathToFileURL(%q).href)
assert.equal(process.env.SPOOL_DSH_MCP_BRIDGE_SECRET, undefined, 'secret must be scrubbed on load')
assert.equal(process.env.SPOOL_DSH_MCP_BRIDGE_LIFECYCLE, undefined, 'lifecycle path must not reach child processes')
assert.equal(existsSync(lifecyclePath), false, '活动桥接不能产生失效凭据')

function makeAgent(id, opts = {}) {
  const services = new Map()
  const makeCtx = () => ({
    isolate() { return makeCtx() },
    provide(k, v) { services.set(k, v) },
    get(k) { return services.get(k) },
    plugin(fnOrClass) {
      const inner = makeCtx()
      let disposed = false
      const p = (async () => {
        if (typeof fnOrClass === 'function' && fnOrClass.prototype && fnOrClass.prototype.mount) {
          new fnOrClass(inner)
        } else {
          fnOrClass(inner)
        }
      })()
      return {
        ctx: inner,
        await: () => p,
        dispose: async () => { disposed = true },
        get disposed() { return disposed },
      }
    },
  })
  return {
    id,
    status: opts.status ?? 'idle',
    inbox: opts.inbox ?? { nextTurn: [], nextStep: [] },
    session: { header: { origin: opts.origin, parentSession: opts.parentSession } },
    ctx: makeCtx(),
  }
}

const agents = new Map()
const listeners = new Map()
let routeHandler
let effectCleanup
const ctx = {
  agents,
  get(k) {
    if (k === 'profileContext') return { installAnchor: %q }
    return undefined
  },
  on(ev, fn) { listeners.set(ev, fn) },
  effect(fn) { effectCleanup = fn() },
  webServer: {
    register(cfg) {
      assert.equal(routeHandler, undefined, '旧路由必须先卸载')
      routeHandler = cfg.handler
      return () => { routeHandler = undefined }
    },
  },
}

await bridgeMod.apply(ctx)

async function call(body) {
  const raw = JSON.stringify(body)
  const req = Readable.from([Buffer.from(raw, 'utf8')])
  req.method = 'POST'
  req.headers = { 'x-spool-bridge-secret': secret }
  let status = 0
  let out = ''
  const res = {
    writeHead(s) { status = s },
    end(b) { out = b },
  }
  await routeHandler(req, res, { principal: { kind: 'owner' } })
  return { status, body: JSON.parse(out) }
}

// 1. Handshake reads installAnchor version
const hs = await call({ action: 'handshake' })
assert.equal(hs.status, 200)
assert.equal(hs.body.dshRuntimeVersion, '0.3.0-rc.3')

// 2. Reject side origin and non-empty inbox
agents.set('s-side', makeAgent('s-side', { origin: 'side' }))
const sideRes = await call({ action: 'sync', sessionId: 's-side', servers: [] })
assert.equal(sideRes.status, 403)
assert.equal(sideRes.body.code, 'non_root_session_forbidden')

agents.set('s-inbox', makeAgent('s-inbox', { inbox: { nextTurn: [{ id: 'm1' }], nextStep: [] } }))
const inboxRes = await call({ action: 'sync', sessionId: 's-inbox', servers: [] })
assert.equal(inboxRes.status, 409)
assert.equal(inboxRes.body.code, 'session_busy')

// 3. Reject template injection in url/args when credentials are present
agents.set('s-tpl', makeAgent('s-tpl'))
const tplRes = await call({
  action: 'sync',
  sessionId: 's-tpl',
  servers: [{
    serverName: 'svc',
    transport: 'streamable-http',
    url: 'http://127.0.0.1:1/?q=${foo}',
    headers: { Authorization: 'Bearer secret-val' },
    reuseKey: 'rk1',
  }],
})
assert.equal(tplRes.status, 400)
assert.equal(tplRes.body.code, 'invalid_spec')

// 4. Mount failure with unconfirmed dispose propagates cleanup_unverified & persists across agent replacement and repeated unmount
agents.set('s-fail', makeAgent('s-fail'))
globalThis.__mcpBehavior = { failMount: true, disposeConfirmed: false, mountDelayMs: 0, disposedCount: 0 }
const failSync = await call({
  action: 'sync',
  sessionId: 's-fail',
  servers: [{ serverName: 'stuck', transport: 'stdio', command: 'node', reuseKey: 'rk-stuck' }],
})
assert.equal(failSync.status, 500)
assert.equal(failSync.body.code, 'cleanup_unverified')
assert.ok(failSync.body.cleanupUnverified.stuck)

// Repeated unmount when entries is empty but cleanupUnverified is non-empty must still return 500 & closeConfirmed: false
const repeatUnmount = await call({ action: 'unmount', sessionId: 's-fail', force: true })
assert.equal(repeatUnmount.status, 500)
assert.equal(repeatUnmount.body.closeConfirmed, false)
assert.equal(repeatUnmount.body.code, 'cleanup_unverified')
assert.ok(repeatUnmount.body.cleanupUnverified.stuck)

// Replace agent instance under same sessionId: cleanupUnverified gate must NOT be bypassed
const oldAgent = agents.get('s-fail')
listeners.get('agent/disposed')?.({ agent: oldAgent })
agents.set('s-fail', makeAgent('s-fail'))
globalThis.__mcpBehavior = { failMount: false, disposeConfirmed: true, mountDelayMs: 0, disposedCount: 0 }
const remountAfterReplace = await call({
  action: 'sync',
  sessionId: 's-fail',
  servers: [{ serverName: 'other', transport: 'stdio', command: 'node', reuseKey: 'rk-other' }],
})
assert.equal(remountAfterReplace.status, 409)
assert.equal(remountAfterReplace.body.code, 'cleanup_unverified')

// 5. Concurrent first sync + unmount must serialize so unmount never bypasses an in-flight sync
agents.set('s-race', makeAgent('s-race'))
globalThis.__mcpBehavior = { failMount: false, disposeConfirmed: true, mountDelayMs: 60, disposedCount: 0 }
const pSync = call({
  action: 'sync',
  sessionId: 's-race',
  servers: [{ serverName: 'r1', transport: 'stdio', command: 'node', reuseKey: 'rk-r1' }],
})
const pUnmount = call({ action: 'unmount', sessionId: 's-race', force: true })
const [rSync, rUnmount] = await Promise.all([pSync, pUnmount])
assert.equal(rSync.status, 200)
assert.equal(rUnmount.status, 200)
assert.deepEqual(rUnmount.body.unmounted, ['r1'])
const postStatus = await call({ action: 'status', sessionId: 's-race' })
assert.equal(postStatus.body.servers.length, 0)

// 6. Agent replacement disposes prior entries instead of leaking them
agents.set('s-swap', makeAgent('s-swap'))
globalThis.__mcpBehavior = { failMount: false, disposeConfirmed: true, mountDelayMs: 0, disposedCount: 0 }
const swapMount = await call({
  action: 'sync',
  sessionId: 's-swap',
  servers: [{ serverName: 'sw1', transport: 'stdio', command: 'node', reuseKey: 'rk-sw1' }],
})
assert.equal(swapMount.status, 200)
agents.set('s-swap', makeAgent('s-swap'))
const swapMount2 = await call({ action: 'sync', sessionId: 's-swap', servers: [] })
assert.equal(swapMount2.status, 200)
assert.equal(globalThis.__mcpBehavior.disposedCount, 1, 'old agent mounted entry must be disposed on replacement')

// 7. Special header/env key "__proto__" is defined as an own property rather than dropped
agents.set('s-proto', makeAgent('s-proto'))
const protoRes = await call({
  action: 'sync',
  sessionId: 's-proto',
  servers: [{
    serverName: 'p1',
    transport: 'streamable-http',
    url: 'http://127.0.0.1:18080/mcp',
    headers: Object.defineProperty({}, '__proto__', { value: 'tok', enumerable: true }),
    reuseKey: 'rk-p1',
  }],
})
assert.equal(protoRes.status, 200)
assert.equal(Object.prototype.hasOwnProperty.call(globalThis.__mcpBehavior.lastConfig.headers, '__proto__'), true)

// 8. Plugin shutdown (ctx.effect cleanup) waits for in-flight mountEntry and disposes it with zero leak
agents.set('s-shutdown', makeAgent('s-shutdown'))
globalThis.__mcpBehavior = { failMount: false, disposeConfirmed: true, mountDelayMs: 60, disposedCount: 0, disposedServers: [] }
const inflightSync = call({
  action: 'sync',
  sessionId: 's-shutdown',
  servers: [{ serverName: 'sd1', transport: 'stdio', command: 'node', reuseKey: 'rk-sd1' }],
})
await new Promise((r) => setTimeout(r, 15))
const shutdownPromise = effectCleanup()
assert.equal(routeHandler, undefined, '清理在途挂载前必须停止接收请求')
assert.equal(readFileSync(lifecyclePath, 'utf8'), createHmac('sha256', secret).update('spool-mcp-bridge:disposed').digest('hex'), '路由移除前须留下本 Host 的失效凭据')
const [sdRes] = await Promise.all([inflightSync, shutdownPromise])
assert.equal(sdRes.status, 503)
assert.equal(sdRes.body.code, 'bridge_disposed')
assert.deepEqual(globalThis.__mcpBehavior.disposedServers.sort(), ['p1', 'sd1'], 'both prior p1 and in-flight sd1 must be disposed on shutdown')

await bridgeMod.apply(ctx)
assert.equal((await call({ action: 'sync', sessionId: 's-shutdown', servers: [] })).status, 200)
await effectCleanup()

console.log('ALL_JS_BRIDGE_ASSERTIONS_PASSED')
`, filepath.Join(assets.dir, dshBridgeLifecycleFile), filepath.Join(assets.dir, "index.mjs"), anchorPkg)
	if err := os.WriteFile(driver, []byte(driverSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(jsBin, driver)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("JS bridge unit test failed (%v):\n%s", err, out)
	}
	if !strings.Contains(string(out), "ALL_JS_BRIDGE_ASSERTIONS_PASSED") {
		t.Fatalf("unexpected JS bridge test output:\n%s", out)
	}
	h := &dshHost{bridgeDir: assets.dir, bridgeSecret: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
	if !h.bridgeDisposalConfirmed() {
		t.Fatal("Go 必须能验证真实 JS 生命周期写出的 Host 失效凭据")
	}
}

// testStreamableMCPServer implements a minimal JSON-RPC 2.0 Streamable HTTP MCP server
// supporting per-session Bearer tokens, dynamic tool catalog switching, and revocation.
type testStreamableMCPServer struct {
	server *httptest.Server
	mu     sync.Mutex
	tokens map[string]testMCPTokenProfile
	calls  []testMCPCallRecord
	closed int
}

type testMCPTokenProfile struct {
	tools   []testMCPTool
	revoked bool
}

type testMCPTool struct {
	Name        string
	Description string
	ReplyPrefix string
}

type testMCPCallRecord struct {
	Token string
	Tool  string
	Input string
}

func newTestStreamableMCPServer(t *testing.T) *testStreamableMCPServer {
	t.Helper()
	s := &testStreamableMCPServer{
		tokens: map[string]testMCPTokenProfile{},
	}
	s.server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.server.Close)
	return s
}

func (s *testStreamableMCPServer) SetToken(token string, tools []testMCPTool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[token] = testMCPTokenProfile{tools: append([]testMCPTool(nil), tools...)}
}

func (s *testStreamableMCPServer) RevokeToken(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if prof, ok := s.tokens[token]; ok {
		prof.revoked = true
		s.tokens[token] = prof
	}
}

func (s *testStreamableMCPServer) Calls() []testMCPCallRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]testMCPCallRecord(nil), s.calls...)
}

func (s *testStreamableMCPServer) serve(w http.ResponseWriter, r *http.Request) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	token := strings.TrimPrefix(auth, "Bearer ")
	s.mu.Lock()
	prof, ok := s.tokens[token]
	s.mu.Unlock()
	if !strings.HasPrefix(auth, "Bearer ") || !ok || prof.revoked {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"unauthorized"}`)
		return
	}
	if r.Method == http.MethodDelete {
		s.mu.Lock()
		s.closed++
		s.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method == http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if len(req.ID) == 0 || string(req.ID) == "null" {
		// Notification (e.g. notifications/initialized)
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Mcp-Session-Id", "mcp-sess-"+token[:min(8, len(token))])
	reply := func(result any) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      json.RawMessage(req.ID),
			"result":  result,
		})
	}
	switch req.Method {
	case "initialize":
		reply(map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{"name": "spool-test-mcp", "version": "1.0.0"},
		})
	case "tools/list":
		tools := make([]map[string]any, 0, len(prof.tools))
		for _, tool := range prof.tools {
			tools = append(tools, map[string]any{
				"name":        tool.Name,
				"description": tool.Description,
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"msg": map[string]any{"type": "string"},
					},
				},
			})
		}
		reply(map[string]any{"tools": tools})
	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		_ = json.Unmarshal(req.Params, &params)
		msg, _ := params.Arguments["msg"].(string)
		s.mu.Lock()
		s.calls = append(s.calls, testMCPCallRecord{Token: token, Tool: params.Name, Input: msg})
		s.mu.Unlock()
		for _, tool := range prof.tools {
			if tool.Name == params.Name {
				reply(map[string]any{
					"content": []map[string]any{{"type": "text", "text": tool.ReplyPrefix + ":" + msg}},
				})
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      json.RawMessage(req.ID),
			"error":   map[string]any{"code": -32602, "message": "unknown tool: " + params.Name},
		})
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      json.RawMessage(req.ID),
			"error":   map[string]any{"code": -32601, "message": "method not found"},
		})
	}
}

func writeTestStdioMCPServerScript(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdio-mcp-server.mjs")
	script := `import readline from 'node:readline'

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity })
function send(msg) {
  process.stdout.write(JSON.stringify(msg) + '\n')
}
rl.on('line', (line) => {
  if (!line.trim()) return
  let req
  try { req = JSON.parse(line) } catch { return }
  if (req.id === undefined || req.id === null) return
  if (req.method === 'initialize') {
    send({
      jsonrpc: '2.0',
      id: req.id,
      result: {
        protocolVersion: '2025-03-26',
        capabilities: { tools: { listChanged: false } },
        serverInfo: { name: 'spool-stdio-mcp', version: '1.0.0' },
      },
    })
    return
  }
  if (req.method === 'tools/list') {
    send({
      jsonrpc: '2.0',
      id: req.id,
      result: {
        tools: [{
          name: 'stdio_check',
          description: 'Verifies isolated stdio env without leaking secrets',
          inputSchema: { type: 'object', properties: {} },
        }],
      },
    })
    return
  }
  if (req.method === 'tools/call' && req.params?.name === 'stdio_check') {
    const hasExpected = Boolean(process.env.SPOOL_STDIO_SECRET && process.env.SPOOL_STDIO_SECRET.length > 0)
    const leakedBridgeSecret = Boolean(process.env.SPOOL_DSH_MCP_BRIDGE_SECRET)
    send({
      jsonrpc: '2.0',
      id: req.id,
      result: {
        content: [{ type: 'text', text: JSON.stringify({ hasExpected, leakedBridgeSecret }) }],
      },
    })
    return
  }
  send({ jsonrpc: '2.0', id: req.id, error: { code: -32601, message: 'method not found' } })
})
`
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDSHMCPBridgeInstalledE2E(t *testing.T) {
	binary := strings.TrimSpace(os.Getenv("SPOOL_DSH_TEST_BIN"))
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN to run real installed DSH 0.3.0-rc.3 MCP bridge verification")
	}
	jsBin, err := exec.LookPath("bun")
	if err != nil {
		jsBin, err = exec.LookPath("node")
		if err != nil {
			t.Fatalf("bun or node executable required for stdio MCP test server: %v", err)
		}
	}

	root := t.TempDir()
	dshHome := filepath.Join(root, "dsh")
	workdir := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workdir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DSH_HOME", dshHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "xdg"))
	for _, key := range []string{"DEEPSEEK_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY"} {
		t.Setenv(key, "")
	}

	// High-entropy secrets that must never appear in any DSH native persistence file.
	const (
		tokenA      = "spool_secret_alpha_7f3c91a8b2e4d5f60123456789abcdef"
		tokenALazy  = "spool_secret_alazy_8e4d02b9c3f5e607123456789abcdef0"
		tokenAV2    = "spool_secret_av2___9f5e13cad406f71823456789abcdef01"
		tokenB      = "spool_secret_beta__1a6f24dbe51708293456789abcdef012"
		stdioSecret = "spool_secret_stdio_2b7035ecf628193a456789abcdef0123"
	)

	mcpHTTP := newTestStreamableMCPServer(t)
	mcpHTTP.SetToken(tokenA, []testMCPTool{{Name: "alpha_ping", Description: "Alpha tool", ReplyPrefix: "ALPHA_OK"}})
	mcpHTTP.SetToken(tokenALazy, []testMCPTool{{Name: "lazy_ping", Description: "Lazy on-demand tool", ReplyPrefix: "LAZY_OK"}})
	mcpHTTP.SetToken(tokenAV2, []testMCPTool{{Name: "alpha_ping_v2", Description: "Alpha tool v2", ReplyPrefix: "ALPHA_V2_OK"}})
	mcpHTTP.SetToken(tokenB, []testMCPTool{{Name: "beta_ping", Description: "Beta tool", ReplyPrefix: "BETA_OK"}})

	stdioScript := writeTestStdioMCPServerScript(t)

	// Scriptable local loopback Anthropic/Messages SSE provider.
	var modelMu sync.Mutex
	var observedToolsByTag = map[string][]string{}
	var observedResultsByTag = map[string][]string{}
	var blockTag string
	blockStarted := make(chan struct{}, 2)
	blockRelease := make(chan struct{})

	writeSSE := func(w http.ResponseWriter, events []struct {
		event string
		value any
	}) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, item := range events {
			body, _ := json.Marshal(item.value)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", item.event, body)
		}
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}
	sendTextReply := func(w http.ResponseWriter, text string) {
		writeSSE(w, []struct {
			event string
			value any
		}{
			{"message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": "msg-text", "type": "message", "role": "assistant", "model": "deepseek-flash", "content": []any{}, "usage": map[string]any{"input_tokens": 1, "output_tokens": 0}}}},
			{"content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}}},
			{"content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": text}}},
			{"content_block_stop", map[string]any{"type": "content_block_stop", "index": 0}},
			{"message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn"}, "usage": map[string]any{"output_tokens": 5}}},
			{"message_stop", map[string]any{"type": "message_stop"}},
		})
	}
	sendToolUse := func(w http.ResponseWriter, callID, toolName, rawJSON string) {
		writeSSE(w, []struct {
			event string
			value any
		}{
			{"message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": "msg-tool-" + callID, "type": "message", "role": "assistant", "model": "deepseek-flash", "content": []any{}, "usage": map[string]any{"input_tokens": 1, "output_tokens": 0}}}},
			{"content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "tool_use", "id": callID, "name": toolName, "input": map[string]any{}}}},
			{"content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": rawJSON}}},
			{"content_block_stop", map[string]any{"type": "content_block_stop", "index": 0}},
			{"message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "tool_use"}, "usage": map[string]any{"output_tokens": 8}}},
			{"message_stop", map[string]any{"type": "message_stop"}},
		})
	}

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body.Close()
		var payload struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(body, &payload)
		toolNames := make([]string, 0, len(payload.Tools))
		for _, tool := range payload.Tools {
			toolNames = append(toolNames, tool.Name)
		}

		// Find the latest user text tag and count tool_results in the current turn.
		var latestTag string
		var toolResults []string
		for _, m := range payload.Messages {
			if m.Role != "user" {
				continue
			}
			var blocks []struct {
				Type    string          `json:"type"`
				Text    string          `json:"text"`
				Content json.RawMessage `json:"content"`
			}
			if json.Unmarshal(m.Content, &blocks) == nil {
				for _, b := range blocks {
					if b.Type == "text" && strings.HasPrefix(b.Text, "TAG:") {
						latestTag = strings.TrimSpace(b.Text)
						toolResults = nil
					}
					if b.Type == "tool_result" {
						toolResults = append(toolResults, string(b.Content))
					}
				}
			}
		}

		modelMu.Lock()
		observedToolsByTag[latestTag] = append([]string(nil), toolNames...)
		observedResultsByTag[latestTag] = append([]string(nil), toolResults...)
		shouldBlock := blockTag != "" && blockTag == latestTag
		modelMu.Unlock()

		if shouldBlock {
			select {
			case blockStarted <- struct{}{}:
			default:
			}
			select {
			case <-blockRelease:
			case <-r.Context().Done():
				return
			}
			sendTextReply(w, "unblocked")
			return
		}

		switch latestTag {
		case "TAG:A_ALL":
			switch len(toolResults) {
			case 0:
				sendToolUse(w, "call-a1", "mcp__shared__alpha_ping", `{"msg":"from-A"}`)
			case 1:
				sendToolUse(w, "call-a2", "mcp__stdio_srv__stdio_check", `{}`)
			case 2:
				sendToolUse(w, "call-a3", "mcp__lazy__load_tools", `{"tools":["lazy_ping"]}`)
			case 3:
				sendToolUse(w, "call-a4", "mcp__lazy__lazy_ping", `{"msg":"loaded-A"}`)
			default:
				sendTextReply(w, "A_DONE")
			}
		case "TAG:B_ONLY":
			if len(toolResults) == 0 {
				sendToolUse(w, "call-b1", "mcp__shared__beta_ping", `{"msg":"from-B"}`)
			} else {
				sendTextReply(w, "B_DONE")
			}
		case "TAG:A_V2":
			if len(toolResults) == 0 {
				sendToolUse(w, "call-av2", "mcp__shared__alpha_ping_v2", `{"msg":"from-Av2"}`)
			} else {
				sendTextReply(w, "AV2_DONE")
			}
		default:
			sendTextReply(w, "OK:"+latestTag)
		}
	}))
	defer provider.Close()
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	r := NewDSHRunner()
	r.ConfigureDSH(binary, "")
	r.ConfigureDSHMCPBridge(true)
	defer r.Close()

	// 1. Handshake & bridge auth rejection checks.
	info, err := r.DSHMCPBridgeStatus(ctx)
	if err != nil {
		t.Fatalf("bridge handshake failed: %v", err)
	}
	if !info.Enabled || !info.Ready || info.BridgeName != dshBridgeName || info.DSHRuntimeVersion != dshBridgeExpectedRuntime {
		t.Fatalf("unexpected handshake info: %+v", info)
	}
	// Capture host endpoint & secret to verify direct unauthenticated/wrong-secret rejection.
	r.mu.Lock()
	hostOrigin := r.host.client.origin.String()
	hostHTTP := r.host.client.http
	hostBridgeSecret := r.host.bridgeSecret
	r.mu.Unlock()
	if len(hostBridgeSecret) < 32 {
		t.Fatal("expected random bridge secret on host")
	}
	{
		// Wrong secret with valid owner cookie must be rejected with 403.
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, hostOrigin+dshBridgeRoutePath, strings.NewReader(`{"action":"handshake"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", hostOrigin)
		req.Header.Set(dshBridgeSecretHeader, "wrong-secret")
		resp, doErr := hostHTTP.Do(req)
		if doErr != nil {
			t.Fatalf("wrong-secret probe: %v", doErr)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for wrong bridge secret, got %d", resp.StatusCode)
		}
		// Unauthenticated client (no cookie) even with correct secret must be rejected (401/403).
		plainClient := &http.Client{Transport: &http.Transport{Proxy: nil}}
		req2, _ := http.NewRequestWithContext(ctx, http.MethodPost, hostOrigin+dshBridgeRoutePath, strings.NewReader(`{"action":"handshake"}`))
		req2.Header.Set("Content-Type", "application/json")
		req2.Header.Set("Origin", hostOrigin)
		req2.Header.Set(dshBridgeSecretHeader, hostBridgeSecret)
		resp2, doErr := plainClient.Do(req2)
		if doErr != nil {
			t.Fatalf("unauthenticated probe: %v", doErr)
		}
		resp2.Body.Close()
		if resp2.StatusCode != http.StatusUnauthorized && resp2.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 401/403 for unauthenticated request, got %d", resp2.StatusCode)
		}
	}

	// 2. Create Session A & Session B on the same Host.
	chatA := chatmodel.NewID()
	chatB := chatmodel.NewID()
	stateA, err := r.Prepare(ctx, AgentRequest{ChatID: chatA, Backend: chatmodel.BackendDSH, WorkingDirectory: workdir})
	if err != nil {
		t.Fatalf("prepare session A: %v", err)
	}
	stateB, err := r.Prepare(ctx, AgentRequest{ChatID: chatB, Backend: chatmodel.BackendDSH, WorkingDirectory: workdir})
	if err != nil {
		t.Fatalf("prepare session B: %v", err)
	}
	sessionA, sessionB := stateA.NativeSessionID, stateB.NativeSessionID

	specsA := []DSHMCPServerSpec{
		{
			ServerName:         "shared",
			Transport:          "streamable-http",
			URL:                mcpHTTP.server.URL,
			Headers:            map[string]string{"Authorization": "Bearer " + tokenA},
			ToolLoading:        "eager",
			ResourceRevision:   "a-rev-1",
			CredentialRevision: "a-cred-1",
		},
		{
			ServerName:         "lazy",
			Transport:          "streamable-http",
			URL:                mcpHTTP.server.URL,
			Headers:            map[string]string{"Authorization": "Bearer " + tokenALazy},
			ToolLoading:        "on-demand",
			ResourceRevision:   "alazy-rev-1",
			CredentialRevision: "alazy-cred-1",
		},
		{
			ServerName:         "stdio_srv",
			Transport:          "stdio",
			Command:            jsBin,
			Args:               []string{stdioScript},
			Env:                map[string]string{"SPOOL_STDIO_SECRET": stdioSecret},
			Cwd:                workdir,
			ToolLoading:        "eager",
			ResourceRevision:   "stdio-rev-1",
			CredentialRevision: "stdio-cred-1",
		},
	}
	specsB := []DSHMCPServerSpec{
		{
			ServerName:         "shared",
			Transport:          "streamable-http",
			URL:                mcpHTTP.server.URL,
			Headers:            map[string]string{"Authorization": "Bearer " + tokenB},
			ToolLoading:        "eager",
			ResourceRevision:   "b-rev-1",
			CredentialRevision: "b-cred-1",
		},
	}

	syncA, err := r.DSHSyncSessionMCPs(ctx, sessionA, specsA)
	if err != nil {
		t.Fatalf("sync session A: %v", err)
	}
	if len(syncA.Mounted) != 3 || len(syncA.Servers) != 3 {
		t.Fatalf("unexpected syncA: %+v", syncA)
	}
	syncB, err := r.DSHSyncSessionMCPs(ctx, sessionB, specsB)
	if err != nil {
		t.Fatalf("sync session B: %v", err)
	}
	if len(syncB.Mounted) != 1 || len(syncB.Servers) != 1 {
		t.Fatalf("unexpected syncB: %+v", syncB)
	}

	// Run Session A turn: verify eager HTTP, stdio secret isolation & bridge-secret scrub, and on-demand load_tools.
	resA, err := r.Run(ctx, AgentRequest{
		ChatID:           chatA,
		TurnID:           chatmodel.NewID(),
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: workdir,
		NativeSessionID:  sessionA,
		Prompt:           "TAG:A_ALL",
	}, nil)
	if err != nil || resA.Text != "A_DONE" {
		t.Fatalf("session A turn failed: res=%+v err=%v", resA, err)
	}
	modelMu.Lock()
	toolsA := append([]string(nil), observedToolsByTag["TAG:A_ALL"]...)
	resultsA := append([]string(nil), observedResultsByTag["TAG:A_ALL"]...)
	modelMu.Unlock()
	for _, want := range []string{"mcp__shared__alpha_ping", "mcp__lazy__load_tools", "mcp__lazy__lazy_ping", "mcp__stdio_srv__stdio_check"} {
		if !slices.Contains(toolsA, want) {
			t.Fatalf("session A missing expected tool %s; saw %v", want, toolsA)
		}
	}
	if slices.Contains(toolsA, "mcp__shared__beta_ping") {
		t.Fatalf("session A leaked session B tool: %v", toolsA)
	}
	joinedResultsA := strings.Join(resultsA, "\n")
	if !strings.Contains(joinedResultsA, "ALPHA_OK:from-A") ||
		!strings.Contains(joinedResultsA, "LAZY_OK:loaded-A") ||
		!strings.Contains(joinedResultsA, `\"hasExpected\":true`) ||
		!strings.Contains(joinedResultsA, `\"leakedBridgeSecret\":false`) {
		t.Fatalf("unexpected tool results in session A:\n%s", joinedResultsA)
	}

	// Run Session B turn: verify strict isolation from A and independent token B.
	resB, err := r.Run(ctx, AgentRequest{
		ChatID:           chatB,
		TurnID:           chatmodel.NewID(),
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: workdir,
		NativeSessionID:  sessionB,
		Prompt:           "TAG:B_ONLY",
	}, nil)
	if err != nil || resB.Text != "B_DONE" {
		t.Fatalf("session B turn failed: res=%+v err=%v", resB, err)
	}
	modelMu.Lock()
	toolsB := append([]string(nil), observedToolsByTag["TAG:B_ONLY"]...)
	resultsB := append([]string(nil), observedResultsByTag["TAG:B_ONLY"]...)
	modelMu.Unlock()
	if !slices.Contains(toolsB, "mcp__shared__beta_ping") {
		t.Fatalf("session B missing mcp__shared__beta_ping; saw %v", toolsB)
	}
	for _, forbidden := range []string{"mcp__shared__alpha_ping", "mcp__lazy__load_tools", "mcp__lazy__lazy_ping", "mcp__stdio_srv__stdio_check"} {
		if slices.Contains(toolsB, forbidden) {
			t.Fatalf("session B leaked session A tool %s: %v", forbidden, toolsB)
		}
	}
	if !strings.Contains(strings.Join(resultsB, "\n"), "BETA_OK:from-B") {
		t.Fatalf("unexpected session B tool results: %v", resultsB)
	}

	// Verify exact per-session token binding at MCP server.
	calls := mcpHTTP.Calls()
	var sawA, sawALazy, sawB bool
	for _, c := range calls {
		if c.Tool == "alpha_ping" && c.Token == tokenA {
			sawA = true
		}
		if c.Tool == "lazy_ping" && c.Token == tokenALazy {
			sawALazy = true
		}
		if c.Tool == "beta_ping" && c.Token == tokenB {
			sawB = true
		}
		if (c.Tool == "alpha_ping" && c.Token != tokenA) || (c.Tool == "beta_ping" && c.Token != tokenB) {
			t.Fatalf("cross-session token mismatch: %+v", c)
		}
	}
	if !sawA || !sawALazy || !sawB {
		t.Fatalf("expected calls for alpha, lazy, beta; got %+v", calls)
	}

	// 3. Idempotent reuse when specs are unchanged.
	syncAReuse, err := r.DSHSyncSessionMCPs(ctx, sessionA, specsA)
	if err != nil {
		t.Fatalf("idempotent reuse sync A: %v", err)
	}
	if len(syncAReuse.Reused) != 3 || len(syncAReuse.Mounted) != 0 || len(syncAReuse.Removed) != 0 {
		t.Fatalf("expected full idempotent reuse, got %+v", syncAReuse)
	}

	// 4. Reject sync while session A is running.
	modelMu.Lock()
	blockTag = "TAG:A_BLOCK"
	modelMu.Unlock()
	runDone := make(chan error, 1)
	go func() {
		_, runErr := r.Run(ctx, AgentRequest{
			ChatID:           chatA,
			TurnID:           chatmodel.NewID(),
			Backend:          chatmodel.BackendDSH,
			WorkingDirectory: workdir,
			NativeSessionID:  sessionA,
			Prompt:           "TAG:A_BLOCK",
		}, nil)
		runDone <- runErr
	}()
	select {
	case <-blockStarted:
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for session A blocking turn to start")
	}
	_, busyErr := r.DSHSyncSessionMCPs(ctx, sessionA, specsA)
	var bErr *DSHMCPBridgeError
	if !errors.As(busyErr, &bErr) || bErr.Code != "session_busy" {
		t.Fatalf("expected session_busy while running, got %v", busyErr)
	}
	close(blockRelease)
	if runErr := <-runDone; runErr != nil {
		t.Fatalf("blocking turn failed: %v", runErr)
	}
	modelMu.Lock()
	blockTag = ""
	modelMu.Unlock()

	// 5. Idle replacement on CredentialRevision change: old shared closed, new v2 active, others reused.
	specsAV2 := append([]DSHMCPServerSpec(nil), specsA...)
	specsAV2[0].Headers = map[string]string{"Authorization": "Bearer " + tokenAV2}
	specsAV2[0].CredentialRevision = "a-cred-2"
	syncAV2, err := r.DSHSyncSessionMCPs(ctx, sessionA, specsAV2)
	if err != nil {
		t.Fatalf("idle replace session A: %v", err)
	}
	if !slices.Equal(syncAV2.Removed, []string{"shared"}) || !slices.Equal(syncAV2.Mounted, []string{"shared"}) || len(syncAV2.Reused) != 2 {
		t.Fatalf("unexpected idle replace outcome: %+v", syncAV2)
	}
	resAV2, err := r.Run(ctx, AgentRequest{
		ChatID:           chatA,
		TurnID:           chatmodel.NewID(),
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: workdir,
		NativeSessionID:  sessionA,
		Prompt:           "TAG:A_V2",
	}, nil)
	if err != nil || resAV2.Text != "AV2_DONE" {
		t.Fatalf("session A v2 turn failed: res=%+v err=%v", resAV2, err)
	}
	modelMu.Lock()
	resultsAV2 := strings.Join(observedResultsByTag["TAG:A_V2"], "\n")
	modelMu.Unlock()
	if !strings.Contains(resultsAV2, "ALPHA_V2_OK:from-Av2") {
		t.Fatalf("expected ALPHA_V2_OK, got %s", resultsAV2)
	}

	// 6. Unmount session A with confirmed closure; verify A loses MCP tools while B stays unaffected.
	unmountA, err := r.DSHUnmountSessionMCPs(ctx, sessionA, false)
	if err != nil || !unmountA.CloseConfirmed || len(unmountA.Unmounted) != 3 {
		t.Fatalf("unmount session A failed: res=%+v err=%v", unmountA, err)
	}
	statusA, err := r.DSHSessionMCPStatus(ctx, sessionA)
	if err != nil || len(statusA.Servers) != 0 {
		t.Fatalf("expected empty status for session A after unmount, got %+v err=%v", statusA, err)
	}
	if _, err := r.Run(ctx, AgentRequest{
		ChatID:           chatA,
		TurnID:           chatmodel.NewID(),
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: workdir,
		NativeSessionID:  sessionA,
		Prompt:           "TAG:A_AFTER_UNMOUNT",
	}, nil); err != nil {
		t.Fatalf("session A post-unmount turn: %v", err)
	}
	modelMu.Lock()
	toolsAAfter := append([]string(nil), observedToolsByTag["TAG:A_AFTER_UNMOUNT"]...)
	modelMu.Unlock()
	for _, tool := range toolsAAfter {
		if strings.HasPrefix(tool, "mcp__") {
			t.Fatalf("session A retained MCP tool after unmount: %v", toolsAAfter)
		}
	}
	// Session B must still work untouched.
	resBAgain, err := r.Run(ctx, AgentRequest{
		ChatID:           chatB,
		TurnID:           chatmodel.NewID(),
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: workdir,
		NativeSessionID:  sessionB,
		Prompt:           "TAG:B_ONLY",
	}, nil)
	if err != nil || resBAgain.Text != "B_DONE" {
		t.Fatalf("session B affected by session A unmount: res=%+v err=%v", resBAgain, err)
	}

	// 7. Failure rollback leaves zero residue on session A (one reachable + one unreachable).
	badSpec := DSHMCPServerSpec{
		ServerName:       "unreachable",
		Transport:        "streamable-http",
		URL:              "http://127.0.0.1:1/unreachable",
		Headers:          map[string]string{"Authorization": "Bearer " + tokenA},
		StartupTimeoutMs: 1500,
	}
	_, failErr := r.DSHSyncSessionMCPs(ctx, sessionA, []DSHMCPServerSpec{specsA[0], badSpec})
	var mountErr *DSHMCPBridgeError
	if !errors.As(failErr, &mountErr) || mountErr.Code != "mount_failed" {
		t.Fatalf("expected mount_failed on partial failure, got %v", failErr)
	}
	if strings.Contains(mountErr.Error(), tokenA) {
		t.Fatalf("error leaked secret token: %s", mountErr.Error())
	}
	statusAAfterFail, err := r.DSHSessionMCPStatus(ctx, sessionA)
	if err != nil || len(statusAAfterFail.Servers) != 0 {
		t.Fatalf("expected zero residue after failed sync, got %+v err=%v", statusAAfterFail, err)
	}

	// 8. Fork from session B via native DSH session/fork must NOT implicitly inherit B's mounted MCPs until explicitly synced.
	var forkResp struct {
		SessionID string `json:"sessionId"`
	}
	r.mu.Lock()
	hostClient := r.host.client
	r.mu.Unlock()
	if err := hostClient.call(ctx, "session/fork", dshArgs(map[string]any{"sessionId": sessionB, "allowMigration": false}), &forkResp); err != nil || forkResp.SessionID == "" {
		t.Fatalf("native session/fork from session B: resp=%+v err=%v", forkResp, err)
	}
	forkedID := forkResp.SessionID
	chatC := chatmodel.NewID()
	statusC, err := r.DSHSessionMCPStatus(ctx, forkedID)
	if err != nil || len(statusC.Servers) != 0 {
		t.Fatalf("forked session C should start with zero mounted MCPs, got %+v err=%v", statusC, err)
	}
	if _, err := r.Run(ctx, AgentRequest{
		ChatID:           chatC,
		TurnID:           chatmodel.NewID(),
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: workdir,
		NativeSessionID:  forkedID,
		Prompt:           "TAG:C_PRE_SYNC",
	}, nil); err != nil {
		t.Fatalf("forked session C pre-sync turn: %v", err)
	}
	modelMu.Lock()
	toolsCPre := append([]string(nil), observedToolsByTag["TAG:C_PRE_SYNC"]...)
	modelMu.Unlock()
	for _, tool := range toolsCPre {
		if strings.HasPrefix(tool, "mcp__") {
			t.Fatalf("forked session C unexpectedly inherited MCP tool: %v", toolsCPre)
		}
	}
	if _, err := r.DSHSyncSessionMCPs(ctx, forkedID, specsB); err != nil {
		t.Fatalf("explicit sync on forked session C: %v", err)
	}
	resC, err := r.Run(ctx, AgentRequest{
		ChatID:           chatC,
		TurnID:           chatmodel.NewID(),
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: workdir,
		NativeSessionID:  forkedID,
		Prompt:           "TAG:B_ONLY",
	}, nil)
	if err != nil || resC.Text != "B_DONE" {
		t.Fatalf("forked session C post-sync turn failed: res=%+v err=%v", resC, err)
	}

	// 9. Host restart + Resume session B must start clean and work after re-sync.
	if err := r.Close(); err != nil {
		t.Fatalf("close initial host: %v", err)
	}
	restarted := NewDSHRunner()
	restarted.ConfigureDSH(binary, "")
	restarted.ConfigureDSHMCPBridge(true)
	defer restarted.Close()
	if _, err := restarted.Prepare(ctx, AgentRequest{
		ChatID:           chatB,
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: workdir,
		NativeSessionID:  sessionB,
	}); err != nil {
		t.Fatalf("resume session B after host restart: %v", err)
	}
	statusBResumed, err := restarted.DSHSessionMCPStatus(ctx, sessionB)
	if err != nil || len(statusBResumed.Servers) != 0 {
		t.Fatalf("resumed session B after host restart must start clean, got %+v err=%v", statusBResumed, err)
	}
	if _, err := restarted.DSHSyncSessionMCPs(ctx, sessionB, specsB); err != nil {
		t.Fatalf("re-sync resumed session B: %v", err)
	}
	resBResumed, err := restarted.Run(ctx, AgentRequest{
		ChatID:           chatB,
		TurnID:           chatmodel.NewID(),
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: workdir,
		NativeSessionID:  sessionB,
		Prompt:           "TAG:B_ONLY",
	}, nil)
	if err != nil || resBResumed.Text != "B_DONE" {
		t.Fatalf("resumed session B turn failed: res=%+v err=%v", resBResumed, err)
	}
	if err := restarted.Close(); err != nil {
		t.Fatalf("close restarted host: %v", err)
	}

	// 10. Zero global $DSH_HOME patch modification + zero secret persistence audit across all DSH native files.
	if _, err := os.Stat(filepath.Join(dshHome, "cordis.patch.yml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("global DSH home patch file should not be created (stat err=%v)", err)
	}
	if profilePatch, err := os.ReadFile(filepath.Join(dshHome, "profiles", "web", "cordis.patch.yml")); err == nil {
		text := string(profilePatch)
		if strings.Contains(text, "spool") || strings.Contains(text, "mcp-bridge") || strings.Contains(text, "index.mjs") {
			t.Fatalf("profile cordis.patch.yml was unexpectedly modified by bridge:\n%s", text)
		}
	}
	forbiddenSecrets := []struct {
		label string
		value string
	}{
		{"tokenA", tokenA},
		{"tokenALazy", tokenALazy},
		{"tokenAV2", tokenAV2},
		{"tokenB", tokenB},
		{"stdioSecret", stdioSecret},
		{"hostBridgeSecret", hostBridgeSecret},
		{"tokenA_encoded", url.QueryEscape(tokenA)},
	}
	var scannedFiles int
	err = filepath.WalkDir(dshHome, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		scannedFiles++
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		for _, sec := range forbiddenSecrets {
			if bytes.Contains(data, []byte(sec.value)) {
				t.Errorf("DSH native persisted file %s leaked secret %s", path, sec.label)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk DSH_HOME for credential audit: %v", err)
	}
	if scannedFiles == 0 {
		t.Fatalf("expected native DSH persistence files under %s, found none", dshHome)
	}
}
