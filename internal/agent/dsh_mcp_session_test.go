package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

func TestDSHMCPSessionSpecAndValidation(t *testing.T) {
	token := "spool-secret-token-xyz-987654"
	spec, err := buildDSHCodeModeMCPSpec(&MCPServer{
		URL:   "http://127.0.0.1:43210/mcp",
		Token: token,
	})
	if err != nil {
		t.Fatalf("buildDSHCodeModeMCPSpec: %v", err)
	}
	wantSum := sha256.Sum256([]byte(token))
	wantCredRev := hex.EncodeToString(wantSum[:])
	if spec.ServerName != dshCodeModeMCPServerName || spec.Transport != "streamable-http" || spec.ToolLoading != "eager" {
		t.Fatalf("unexpected spec metadata: %+v", spec)
	}
	if spec.Headers["Authorization"] != "Bearer "+token {
		t.Fatalf("expected Bearer authorization header, got %+v", spec.Headers)
	}
	if spec.CredentialRevision != wantCredRev || strings.Contains(spec.CredentialRevision, token) {
		t.Fatalf("CredentialRevision must be sha256 hex digest without raw token, got %q", spec.CredentialRevision)
	}
	spec2, err := buildDSHCodeModeMCPSpec(&MCPServer{URL: "http://127.0.0.1:43210/mcp", Token: "different-token"})
	if err != nil {
		t.Fatal(err)
	}
	if spec.ReuseKey() == spec2.ReuseKey() {
		t.Fatal("different bearer tokens must produce different ReuseKeys")
	}

	// dshDesiredMCPSpecs combines built-in Code Mode and extra specs (4B hook) and rejects duplicate names.
	extra := []DSHMCPServerSpec{{
		ServerName:         "lib_docs",
		Transport:          "streamable-http",
		URL:                "http://127.0.0.1:43211/mcp",
		ToolLoading:        "eager",
		ResourceRevision:   "r1",
		CredentialRevision: "c1",
	}}
	combined, err := dshDesiredMCPSpecs(AgentRequest{
		MCP: &MCPServer{URL: "http://127.0.0.1:43210/mcp", Token: token},
	}, extra)
	if err != nil || len(combined) != 2 || combined[0].ServerName != dshCodeModeMCPServerName || combined[1].ServerName != "lib_docs" {
		t.Fatalf("dshDesiredMCPSpecs failed: specs=%+v err=%v", combined, err)
	}
	_, dupErr := dshDesiredMCPSpecs(AgentRequest{
		MCP: &MCPServer{URL: "http://127.0.0.1:43210/mcp", Token: token},
	}, []DSHMCPServerSpec{{
		ServerName:  dshCodeModeMCPServerName,
		Transport:   "streamable-http",
		URL:         "http://127.0.0.1:43212/mcp",
		ToolLoading: "eager",
	}})
	var bridgeErr *DSHMCPBridgeError
	if !errors.As(dupErr, &bridgeErr) || bridgeErr.Code != "duplicate_server" {
		t.Fatalf("expected duplicate_server error, got %v", dupErr)
	}

	// validateDSHRequest accepts valid built-in Code Mode MCP while still rejecting malformed MCP, 5B workflows, and 4B Library fields.
	validReq := AgentRequest{
		ChatID:  chatmodel.NewID(),
		Backend: chatmodel.BackendDSH,
		MCP:     &MCPServer{URL: "http://127.0.0.1:43210/mcp", Token: token},
	}
	if err := validateDSHRequest(validReq); err != nil {
		t.Fatalf("expected valid DSH request with built-in MCP to pass, got %v", err)
	}
	badRequests := []struct {
		name string
		req  AgentRequest
	}{
		{"missing_token", AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, MCP: &MCPServer{URL: "http://127.0.0.1:1/mcp"}}},
		{"missing_url", AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, MCP: &MCPServer{Token: "tok"}}},
		{"stage_read_only", AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, MCP: validReq.MCP, StageReadOnly: true}},
		{"summary_only", AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, MCP: validReq.MCP, SummaryOnly: true}},
		{"notes_only", AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, MCP: validReq.MCP, NotesOnly: true}},
		{"reap_after_turn", AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, MCP: validReq.MCP, ReapAfterTurn: true}},
		{"system_prompt", AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, MCP: validReq.MCP, SystemPrompt: "override"}},
		{"meeting_receiver", AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, MCP: validReq.MCP, MeetingReceiver: "m1"}},
		{"writable_dirs", AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, MCP: validReq.MCP, WritableDirectories: []string{"/tmp"}}},
		{"library_mcps", AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, MCP: validReq.MCP, Library: library.Runtime{MCPs: []library.Entry{{ID: "m1"}}}}},
		{"library_skills", AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, MCP: validReq.MCP, Library: library.Runtime{Skills: []library.Entry{{ID: "s1"}}}}},
	}
	for _, tc := range badRequests {
		if err := validateDSHRequest(tc.req); err == nil {
			t.Fatalf("expected validateDSHRequest to reject %s", tc.name)
		}
	}

	// Real DSH permission and durable plan/mode helpers.
	if !dshPermissionIsPlan([]chatmodel.AgentConfigOption{{ID: "permission", Category: "permission", CurrentValue: "plan"}}, nil) {
		t.Fatal("permission=plan must report plan=true")
	}
	if !dshPermissionIsPlan([]chatmodel.AgentConfigOption{{ID: "permission", Category: "permission", CurrentValue: "read-only"}}, nil) {
		t.Fatal("permission=read-only must report plan=true")
	}
	if dshPermissionIsPlan([]chatmodel.AgentConfigOption{{ID: "permission", Category: "permission", CurrentValue: "workspace-write"}}, nil) {
		t.Fatal("permission=workspace-write must report plan=false")
	}
	if !dshPermissionIsPlan(nil, chatmodel.AgentConfigSettings{"permission": json.RawMessage(`"read-only"`)}) {
		t.Fatal("settings fallback permission=read-only must report plan=true")
	}
	if !dshRecordsPlanModeActive([]dshRecord{
		dshTestRecord(1, "plan/mode", `{"active":true}`),
	}) {
		t.Fatal("plan/mode active=true should fold to true")
	}
	if dshRecordsPlanModeActive([]dshRecord{
		dshTestRecord(1, "plan/mode", `{"active":true}`),
		dshTestRecord(2, "plan/mode", `{"active":false}`),
	}) {
		t.Fatal("plan/mode active=false should supersede prior true")
	}
}

type dshMCPSessionBridgeCall struct {
	Action    string              `json:"action"`
	SessionID string              `json:"sessionId"`
	Force     bool                `json:"force"`
	Servers   []dshBridgeWireSpec `json:"servers"`
}

type dshMCPSessionFixture struct {
	base         *dshFixture
	server       *httptest.Server
	secret       string
	mu           sync.Mutex
	events       []string
	calls        []dshMCPSessionBridgeCall
	syncErr      *DSHMCPBridgeError
	unmountErr   *DSHMCPBridgeError
	beforeBridge func(dshMCPSessionBridgeCall)
}

func newDSHMCPSessionFixture(t *testing.T) *dshMCPSessionFixture {
	t.Helper()
	base := newDSHFixture(t)
	mf := &dshMCPSessionFixture{
		base:   base,
		secret: "fixture-bridge-secret-1234",
	}
	mf.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/spool/mcp-bridge" {
			mf.serveBridge(w, r)
			return
		}
		mf.base.mu.Lock()
		before := len(mf.base.requests)
		mf.base.mu.Unlock()
		mf.base.serve(w, r)
		mf.base.mu.Lock()
		if len(mf.base.requests) > before {
			added := append([]string(nil), mf.base.requests[before:]...)
			mf.base.mu.Unlock()
			mf.mu.Lock()
			for _, method := range added {
				mf.events = append(mf.events, "rpc:"+method)
			}
			mf.mu.Unlock()
			return
		}
		mf.base.mu.Unlock()
	}))
	t.Cleanup(mf.server.Close)
	return mf
}

func (mf *dshMCPSessionFixture) serveBridge(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie("dsh-fixture"); err != nil {
		http.Error(w, "missing cookie", http.StatusForbidden)
		return
	}
	if r.Header.Get("X-Spool-Bridge-Secret") != mf.secret {
		http.Error(w, "missing secret", http.StatusForbidden)
		return
	}
	var call dshMCPSessionBridgeCall
	if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	mf.mu.Lock()
	mf.calls = append(mf.calls, call)
	mf.events = append(mf.events, "bridge:"+call.Action)
	syncErr := mf.syncErr
	unmountErr := mf.unmountErr
	beforeBridge := mf.beforeBridge
	mf.mu.Unlock()
	if beforeBridge != nil {
		beforeBridge(call)
	}

	w.Header().Set("Content-Type", "application/json")
	switch call.Action {
	case "sync":
		if syncErr != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":    false,
				"code":  syncErr.Code,
				"error": syncErr.Message,
			})
			return
		}
		servers := make([]map[string]any, 0, len(call.Servers))
		for _, s := range call.Servers {
			servers = append(servers, map[string]any{
				"serverName": s.ServerName,
				"transport":  s.Transport,
				"reuseKey":   s.ReuseKey,
				"state":      "connected",
				"toolCount":  2,
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":        true,
			"sessionId": call.SessionID,
			"servers":   servers,
			"reused":    []string{},
			"replaced":  []string{},
			"removed":   []string{},
		})
	case "unmount":
		if unmountErr != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":    false,
				"code":  unmountErr.Code,
				"error": unmountErr.Message,
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":             true,
			"sessionId":      call.SessionID,
			"unmounted":      []string{dshCodeModeMCPServerName},
			"closeConfirmed": true,
		})
	default:
		http.Error(w, "unknown action", http.StatusBadRequest)
	}
}

func (mf *dshMCPSessionFixture) runner(t *testing.T, bridgeEnabled bool) *DSHRunner {
	t.Helper()
	u, err := url.Parse(mf.server.URL + "/connect?token=fixture-token")
	if err != nil {
		t.Fatal(err)
	}
	client, err := connectDSH(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	r := NewDSHRunner()
	binary, _ := os.Executable()
	r.ConfigureDSH(binary, "")
	r.mcpBridgeEnabled = bridgeEnabled
	r.hostMCPBridge = bridgeEnabled
	done := make(chan struct{})
	r.host = &dshHost{
		client:        client,
		clientID:      "generation-1",
		home:          mf.base.cwd,
		done:          done,
		control:       agentProcessControl{stop: func() error { close(done); return nil }},
		bridgeEnabled: bridgeEnabled,
		bridgeSecret:  mf.secret,
	}
	r.hostBinary = binary
	r.connection = client.ctx
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	return r
}

func TestDSHMCPSessionCapabilitiesAndBridgeDisabledRejection(t *testing.T) {
	mf := newDSHMCPSessionFixture(t)
	r := mf.runner(t, false)
	chatID := chatmodel.NewID()

	state, err := r.Prepare(t.Context(), AgentRequest{
		ChatID:           chatID,
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: mf.base.cwd,
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if state.Capabilities.MCP {
		t.Fatal("Capabilities.MCP must be false when DSH MCP bridge is disabled")
	}

	_, err = r.Run(t.Context(), AgentRequest{
		ChatID:           chatID,
		TurnID:           chatmodel.NewID(),
		Backend:          chatmodel.BackendDSH,
		NativeSessionID:  state.NativeSessionID,
		WorkingDirectory: mf.base.cwd,
		Prompt:           "inspect project",
		MCP:              &MCPServer{URL: "http://127.0.0.1:43210/mcp", Token: "tok-disabled"},
	}, nil)
	var bridgeErr *DSHMCPBridgeError
	if !errors.As(err, &bridgeErr) || bridgeErr.Code != "bridge_disabled" {
		t.Fatalf("expected explicit bridge_disabled error when q.MCP != nil while bridge disabled, got %v", err)
	}
	mf.base.mu.Lock()
	promptCalled := slices.Contains(mf.base.requests, "session/prompt")
	mf.base.mu.Unlock()
	if promptCalled {
		t.Fatal("session/prompt must never be called when bridge_disabled rejects q.MCP")
	}
}

func TestDSHMCPSessionRunSyncBeforePromptAndUnmountOnIdle(t *testing.T) {
	mf := newDSHMCPSessionFixture(t)
	r := mf.runner(t, true)
	chatID := chatmodel.NewID()
	token := "turn-bearer-secret-42"

	state, err := r.Prepare(t.Context(), AgentRequest{
		ChatID:           chatID,
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: mf.base.cwd,
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if !state.Capabilities.MCP {
		t.Fatal("Capabilities.MCP must be true when DSH MCP bridge is enabled")
	}

	res, err := r.Run(t.Context(), AgentRequest{
		ChatID:           chatID,
		TurnID:           chatmodel.NewID(),
		Backend:          chatmodel.BackendDSH,
		NativeSessionID:  state.NativeSessionID,
		WorkingDirectory: mf.base.cwd,
		Prompt:           "hello with code mode",
		MCP:              &MCPServer{URL: "http://127.0.0.1:43210/mcp", Token: token},
	}, nil)
	if err != nil {
		t.Fatalf("Run with built-in MCP: %v", err)
	}
	if res.Text == "" {
		t.Fatal("expected assistant text from completed turn")
	}

	mf.mu.Lock()
	events := append([]string(nil), mf.events...)
	calls := append([]dshMCPSessionBridgeCall(nil), mf.calls...)
	mf.mu.Unlock()

	syncIdx := slices.Index(events, "bridge:sync")
	promptIdx := slices.Index(events, "rpc:session/prompt")
	unmountIdx := slices.Index(events, "bridge:unmount")
	if syncIdx < 0 || promptIdx < 0 || unmountIdx < 0 || !(syncIdx < promptIdx && promptIdx < unmountIdx) {
		t.Fatalf("expected ordering bridge:sync < rpc:session/prompt < bridge:unmount, got %v", events)
	}
	if len(calls) != 2 || len(calls[0].Servers) != 1 {
		t.Fatalf("expected 1 sync + 1 unmount call, got %+v", calls)
	}
	mounted := calls[0].Servers[0]
	if mounted.ServerName != dshCodeModeMCPServerName || mounted.Transport != "streamable-http" || mounted.Headers["Authorization"] != "Bearer "+token {
		t.Fatalf("unexpected mounted spec: %+v", mounted)
	}
	if calls[1].Action != "unmount" || calls[1].Force {
		t.Fatalf("expected idle force=false unmount, got %+v", calls[1])
	}

	// Sync failure must abort before sending session/prompt.
	mf.mu.Lock()
	mf.syncErr = &DSHMCPBridgeError{Code: "connect_failed", Message: "endpoint unreachable"}
	mf.events = nil
	mf.mu.Unlock()

	_, err = r.Run(t.Context(), AgentRequest{
		ChatID:           chatID,
		TurnID:           chatmodel.NewID(),
		Backend:          chatmodel.BackendDSH,
		NativeSessionID:  state.NativeSessionID,
		WorkingDirectory: mf.base.cwd,
		Prompt:           "must not send prompt",
		MCP:              &MCPServer{URL: "http://127.0.0.1:43210/mcp", Token: token},
	}, nil)
	var bridgeErr *DSHMCPBridgeError
	if !errors.As(err, &bridgeErr) || bridgeErr.Code != "connect_failed" {
		t.Fatalf("expected connect_failed error, got %v", err)
	}
	mf.mu.Lock()
	eventsAfterFail := append([]string(nil), mf.events...)
	mf.syncErr = nil
	mf.unmountErr = &DSHMCPBridgeError{Code: "cleanup_unverified", Message: "close timed out"}
	mf.mu.Unlock()
	if slices.Contains(eventsAfterFail, "rpc:session/prompt") {
		t.Fatalf("session/prompt must not run after bridge sync failure: %v", eventsAfterFail)
	}

	// Unmount failure must surface cleanup_unverified and mark chat unavailable.
	_, err = r.Run(t.Context(), AgentRequest{
		ChatID:           chatID,
		TurnID:           chatmodel.NewID(),
		Backend:          chatmodel.BackendDSH,
		NativeSessionID:  state.NativeSessionID,
		WorkingDirectory: mf.base.cwd,
		Prompt:           "unmount fails after turn",
		MCP:              &MCPServer{URL: "http://127.0.0.1:43210/mcp", Token: token},
	}, nil)
	if !errors.As(err, &bridgeErr) || bridgeErr.Code != "cleanup_unverified" {
		t.Fatalf("expected cleanup_unverified on unmount failure, got %v", err)
	}
	snap := r.Snapshot(chatID)
	if snap == nil || snap.Cleanup != "cleanup_unverified" || snap.Status != "unavailable" {
		t.Fatalf("expected cleanup_unverified + unavailable snapshot after unmount failure, got %+v", snap)
	}
}

func TestDSHMCPSessionHostPlanningSyncInitialAndLiveEvents(t *testing.T) {
	mf := newDSHMCPSessionFixture(t)
	r := mf.runner(t, true)
	chatID := chatmodel.NewID()

	// Seed a session with prior durable plan/mode=true and live transitions during the turn.
	sessionID := "session-plan-sync"
	mf.base.mu.Lock()
	mf.base.records[sessionID] = []dshRecord{
		dshTestRecord(0, "plan/mode", `{"active":true}`),
	}
	mf.base.promptRecords = func(id string, start int64, requestID string) []dshRecord {
		return []dshRecord{
			dshTestRecord(start, "turn/start", `{"turn":0}`),
			dshTestRecord(start+1, "user/message", `{"id":"input-`+id+`","role":"user","source":{"kind":"user","rpcId":"`+requestID+`"},"content":[{"type":"text","text":"switch modes"}]}`),
			dshTestRecord(start+2, "plan/mode", `{"active":false}`),
			dshTestRecord(start+3, "permission/preset", `{"preset":"read-only"}`),
			dshTestRecord(start+4, "permission/preset", `{"preset":"workspace-write"}`),
			dshTestRecord(start+5, "plan/mode", `{"active":true}`),
			dshTestRecord(start+6, "assistant/message", `{"turn":0,"step":0,"message":{"id":"answer","role":"assistant","source":{"kind":"model","model":"first"},"content":[{"type":"text","text":"mode transitions observed"}]},"stream":[]}`),
			dshTestRecord(start+7, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`),
		}
	}
	mf.base.mu.Unlock()

	var mu sync.Mutex
	var transitions []bool
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	_, err := r.Run(ctx, AgentRequest{
		ChatID:           chatID,
		TurnID:           chatmodel.NewID(),
		Backend:          chatmodel.BackendDSH,
		NativeSessionID:  sessionID,
		WorkingDirectory: mf.base.cwd,
		Prompt:           "switch modes",
		MCP:              &MCPServer{URL: "http://127.0.0.1:43210/mcp", Token: "plan-sync-token"},
		SetHostPlanning: func(planning bool) {
			mu.Lock()
			transitions = append(transitions, planning)
			mu.Unlock()
		},
	}, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	// Expected sequence:
	// 1. initial: true (from durable plan/mode=true in journal)
	// 2. live plan/mode=false -> false
	// 3. live permission/preset=read-only -> true
	// 4. live permission/preset=workspace-write -> false
	// 5. live plan/mode=true -> true
	want := []bool{true, false, true, false, true}
	mu.Lock()
	got := append([]bool(nil), transitions...)
	mu.Unlock()
	if !slices.Equal(got, want) {
		t.Fatalf("SetHostPlanning transitions = %v, want %v", got, want)
	}
	snap := r.Snapshot(chatID)
	if snap == nil {
		t.Fatal("expected non-nil snapshot")
	}
	if gotPerm := dshPermissionIsPlan(snap.ConfigOptions, nil); gotPerm {
		t.Fatalf("expected final permission option workspace-write (plan=false), got options=%+v", snap.ConfigOptions)
	}
	if !snap.Capabilities.MCP || !snap.Capabilities.LibraryMCP || !snap.Capabilities.LibraryStdio || snap.Capabilities.LibrarySSE || !snap.Capabilities.LibrarySkills {
		t.Fatalf("expected bridge-enabled DSH snapshot to publish Library capabilities without SSE, got %+v", snap.Capabilities)
	}
}

func TestDSHMCPSessionEmptyPresetAndBridgeCleanupTracking(t *testing.T) {
	// 1. Empty or whitespace permission/preset event must be ignored (never clears read-only).
	for _, raw := range []string{`{"preset":""}`, `{"preset":"   "}`, `{}`} {
		if preset, ok := dshEventPermissionPreset(dshTestRecord(1, "permission/preset", raw).Event); ok || preset != "" {
			t.Fatalf("dshEventPermissionPreset(%s) = (%q, %v), want (\"\", false)", raw, preset, ok)
		}
	}

	// 2. Non-cleanup_unverified bridgeSync failure must attempt bridgeUnmount to clear partial mounts.
	mf := newDSHMCPSessionFixture(t)
	r := mf.runner(t, true)
	chatID := chatmodel.NewID()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	state, err := r.Prepare(ctx, AgentRequest{
		ChatID:           chatID,
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: mf.base.cwd,
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	mf.mu.Lock()
	mf.syncErr = &DSHMCPBridgeError{Code: "mount_timeout", Message: "partial mount timed out"}
	mf.mu.Unlock()

	_, err = r.Run(ctx, AgentRequest{
		ChatID:           chatID,
		TurnID:           chatmodel.NewID(),
		Backend:          chatmodel.BackendDSH,
		NativeSessionID:  state.NativeSessionID,
		WorkingDirectory: mf.base.cwd,
		Prompt:           "sync fails partially",
		MCP:              &MCPServer{URL: "http://127.0.0.1:43210/mcp", Token: "partial-mount-token"},
	}, nil)
	if err == nil {
		t.Fatal("expected bridgeSync error")
	}
	mf.mu.Lock()
	sawUnmount := false
	for _, call := range mf.calls {
		if call.Action == "unmount" && call.SessionID == state.NativeSessionID {
			sawUnmount = true
		}
	}
	mf.mu.Unlock()
	if !sawUnmount {
		t.Fatal("expected bridgeUnmount after non-cleanup_unverified bridgeSync failure")
	}

	// 3. When both bridgeSync and fallback bridgeUnmount fail, record cleanup_unverified in r.bridgeCleanupErr.
	mf.mu.Lock()
	mf.unmountErr = &DSHMCPBridgeError{Code: "cleanup_unverified", Message: "unmount also failed"}
	mf.mu.Unlock()
	_, err = r.Run(ctx, AgentRequest{
		ChatID:           chatID,
		TurnID:           chatmodel.NewID(),
		Backend:          chatmodel.BackendDSH,
		NativeSessionID:  state.NativeSessionID,
		WorkingDirectory: mf.base.cwd,
		Prompt:           "sync and unmount both fail",
		MCP:              &MCPServer{URL: "http://127.0.0.1:43210/mcp", Token: "partial-mount-token-2"},
	}, nil)
	if err == nil {
		t.Fatal("expected error when sync and unmount both fail")
	}
	r.mu.Lock()
	recordedErr := r.bridgeCleanupErr[state.NativeSessionID]
	chat := r.chats[chatID]
	wasMounted := chat != nil && chat.mcpMounted
	r.mu.Unlock()
	if recordedErr == nil {
		t.Fatal("expected r.bridgeCleanupErr[sessionID] to be recorded when fallback unmount fails")
	}
	if !wasMounted {
		t.Fatal("expected chat.mcpMounted=true when fallback unmount fails")
	}

	// 4. clearBridgeCleanupStateLocked resets chat.mcpMounted to false.
	r.mu.Lock()
	r.clearBridgeCleanupStateLocked()
	mountedAfterClear := chat.mcpMounted
	r.mu.Unlock()
	if mountedAfterClear {
		t.Fatal("expected clearBridgeCleanupStateLocked to reset chat.mcpMounted=false")
	}

	// 5. bind() switching chat.session resets chat.mcpMounted to false.
	r.mu.Lock()
	chat.mcpMounted = true
	r.mu.Unlock()
	if err := r.bind(AgentRequest{ChatID: chatID}, chat, "session-other"); err != nil {
		t.Fatalf("bind new session: %v", err)
	}
	r.mu.Lock()
	mountedAfterBind := chat.mcpMounted
	r.mu.Unlock()
	if mountedAfterBind {
		t.Fatal("expected bind() switching chat.session to reset chat.mcpMounted=false")
	}
}

func TestDSHMCPSessionLibraryMCPAndSkillRunE2E(t *testing.T) {
	mf := newDSHMCPSessionFixture(t)
	r := mf.runner(t, true)
	chatID := chatmodel.NewID()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	httpMCP := library.Entry{
		ID:       chatmodel.NewID(),
		Kind:     library.KindMCP,
		Name:     "Docs HTTP",
		Enabled:  true,
		Revision: "rev-http-1",
		MCP: &library.MCPConfig{
			Transport: "http",
			URL:       "http://127.0.0.1:43211/mcp",
			Headers:   map[string]string{"Authorization": "Bearer secret-lib-token"},
		},
	}
	skill := testDSHLibrarySkillEntry(t, chatmodel.NewID(), "audit-check", "AUDIT_SECRET_BODY", true, true)

	var observedSkillDir string
	var observedSkillErr error
	var observedPrompt string
	mf.base.mu.Lock()
	mf.base.promptRecords = func(id string, start int64, requestID string) []dshRecord {
		observedSkillDir, observedSkillErr = r.LibrarySkillDirectory(chatID, skill.ID, skill.Revision)
		// 通过 Session 和 requestId 匹配 prompt，避免并发 RPC 干扰捕获。
		mf.base.mu.Lock()
		for i, method := range mf.base.requests {
			if method != "session/prompt" {
				continue
			}
			var request struct {
				SessionID string `json:"sessionId"`
				RequestID string `json:"requestId"`
				Content   []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			}
			if json.Unmarshal(mf.base.args[i]["request"], &request) != nil || request.SessionID != id || request.RequestID != requestID {
				continue
			}
			for _, block := range request.Content {
				if block.Type == "text" {
					observedPrompt = block.Text
					break
				}
			}
			break
		}
		mf.base.mu.Unlock()
		return []dshRecord{
			dshTestRecord(start, "turn/start", `{"turn":0}`),
			dshTestRecord(start+1, "user/message", `{"id":"input-`+id+`","role":"user","source":{"kind":"user","rpcId":"`+requestID+`"},"content":[{"type":"text","text":`+dshMustJSONString(t, observedPrompt)+`}]}`),
			dshTestRecord(start+2, "assistant/message", `{"turn":0,"step":0,"message":{"id":"answer","role":"assistant","source":{"kind":"model","model":"first"},"content":[{"type":"text","text":"library skill done"}]},"stream":[]}`),
			dshTestRecord(start+3, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`),
		}
	}
	mf.base.mu.Unlock()

	userCmd := "/library:" + skill.ID + " inspect module"
	res, err := r.Run(ctx, AgentRequest{
		ChatID:           chatID,
		TurnID:           chatmodel.NewID(),
		Backend:          chatmodel.BackendDSH,
		WorkingDirectory: mf.base.cwd,
		Prompt:           userCmd,
		MCP:              &MCPServer{URL: "http://127.0.0.1:43210/mcp", Token: "code-mode-token"},
		Library: library.Runtime{
			MCPs:   []library.Entry{httpMCP},
			Skills: []library.Entry{skill},
		},
	}, nil)
	if err != nil {
		t.Fatalf("DSHRunner.Run with Library MCP + /library:<id> failed: %v", err)
	}
	if observedSkillErr != nil || observedSkillDir == "" {
		t.Fatalf("expected active LibrarySkillDirectory during DSH run, got dir=%q err=%v", observedSkillDir, observedSkillErr)
	}
	if strings.Contains(observedPrompt, "AUDIT_SECRET_BODY") {
		t.Fatal("SKILL.md body leaked into DSH prompt")
	}
	// Verify bridgeSync mounted both spool_code_mode and the Library HTTP MCP.
	mf.mu.Lock()
	var syncedNames []string
	for _, call := range mf.calls {
		if call.Action == "sync" {
			for _, srv := range call.Servers {
				syncedNames = append(syncedNames, srv.ServerName)
			}
		}
	}
	mf.mu.Unlock()
	if !slices.Contains(syncedNames, "spool_code_mode") || !slices.Contains(syncedNames, "lib_docs_http") {
		t.Fatalf("expected bridgeSync to mount spool_code_mode and lib_docs_http, got %v", syncedNames)
	}
	// Verify projected history stripped the injected Library prompt header back to /library:<id>.
	hist, err := r.History(ctx, res.SessionID)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	foundCleanUser := false
	for _, part := range hist.Parts {
		if part.Role == "user" && part.Kind == "text" {
			if part.Text != userCmd {
				t.Fatalf("expected projected user prompt to strip header to %q, got %q", userCmd, part.Text)
			}
			foundCleanUser = true
		}
	}
	if !foundCleanUser {
		t.Fatalf("expected projected user message in DSHHistory, got %+v", hist.Parts)
	}
	// After turn ends, LibrarySkillDirectory must be cleared and inaccessible.
	if _, err := r.LibrarySkillDirectory(chatID, skill.ID, skill.Revision); err == nil {
		t.Fatal("expected LibrarySkillDirectory to fail after DSH turn ends")
	}
}

func dshMustJSONString(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
