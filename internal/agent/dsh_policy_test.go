package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestDSHPolicyRejectsUnsupportedIsolation(t *testing.T) {
	base := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH}
	for _, change := range []func(*AgentRequest){
		func(q *AgentRequest) { q.StageReadOnly = true },
		func(q *AgentRequest) { q.WritableDirectories = []string{"/untrusted"} },
		func(q *AgentRequest) {
			q.DSHNoTools = true
			q.MCP = &MCPServer{URL: "http://localhost", Token: "fixture"}
		},
		func(q *AgentRequest) {
			q.SummaryOnly = true
			q.SystemPrompt = "summary"
			q.NativeSessionID = "existing"
		},
	} {
		q := base
		change(&q)
		if err := validateDSHRequest(q); err == nil {
			t.Fatalf("unconfirmed isolation accepted: %+v", q)
		}
	}
	q := base
	q.DSHNoTools, q.StageReadOnly, q.SystemPrompt, q.ReapAfterTurn = true, true, "trusted", true
	if err := validateDSHRequest(q); err != nil {
		t.Fatal(err)
	}
	q.InputID = "continuation-input"
	if dshPolicyLease(q) != q.InputID {
		t.Fatal("continuation did not take independent native input identity")
	}
}

func TestDSHPolicyCloseRetainsIndependentMemoryCleanup(t *testing.T) {
	r := NewDSHRunner()
	r.chats["owned"] = &dshChat{cleanupErr: errDSHEphemeralCleanupUnverified}
	if err := r.Close(); !errors.Is(err, errDSHEphemeralCleanupUnverified) {
		t.Fatalf("Close hid independent memory cleanup failure: %v", err)
	}
}

func TestDSHPolicyInstalledTrustedPromptNoToolsAndReap(t *testing.T) {
	binary := strings.TrimSpace(os.Getenv("SPOOL_DSH_TEST_BIN"))
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for isolated real rc.3 policy verification")
	}
	root := t.TempDir()
	for _, dir := range []string{"home", "dsh", "xdg", "workspace"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for key, dir := range map[string]string{"HOME": "home", "USERPROFILE": "home", "DSH_HOME": "dsh", "XDG_CONFIG_HOME": "xdg"} {
		t.Setenv(key, filepath.Join(root, dir))
	}
	for _, key := range []string{"DEEPSEEK_AUTH_TOKEN", "OPENAI_API_KEY", "ANTHROPIC_API_KEY"} {
		t.Setenv(key, "")
	}
	var mu sync.Mutex
	var requests [][]byte
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		req.Body.Close()
		// 持久 profile 仍可生成标题；它不是本工作流 Agent 的模型请求。
		var payload struct {
			System string `json:"system"`
		}
		if json.Unmarshal(body, &payload) == nil && strings.HasPrefix(payload.System, "Create a concise title") {
			writeAnthropicSSE(w, "fixture-title", []map[string]any{{"type": "text", "text": "Fixture title"}}, "end_turn")
			return
		}
		mu.Lock()
		requests = append(requests, body)
		n := len(requests)
		mu.Unlock()
		if n == 1 {
			writeAnthropicSSE(w, "hidden-tool", []map[string]any{{"type": "tool_use", "id": "hidden-tool", "name": "bash", "input": map[string]any{"command": "touch forbidden-policy-output"}}}, "tool_use")
		} else {
			writeAnthropicSSE(w, "policy-result", []map[string]any{{"type": "text", "text": "POLICY_VERIFIED_REPLY"}}, "end_turn")
		}
	}))
	defer provider.Close()
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")
	r := NewDSHRunner()
	r.ConfigureDSH(binary, "")
	defer func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	q := AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: filepath.Join(root, "workspace"), Prompt: "fixture question", SystemPrompt: "SPOOL_TRUSTED_POLICY_ONLY", DSHNoTools: true, StageReadOnly: true, ReapAfterTurn: true}
	if err := r.Preflight(ctx, q); err != nil {
		t.Fatal(err)
	}
	result, err := r.Run(ctx, q, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Text != "POLICY_VERIFIED_REPLY" || result.SessionID == "" || len(result.NativeTurnIDs) != 1 {
		t.Fatalf("unexpected native result: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(q.WorkingDirectory, "forbidden-policy-output")); !os.IsNotExist(err) {
		t.Fatalf("hidden tool executed: %v", err)
	}
	mu.Lock()
	bodies := append([][]byte(nil), requests...)
	mu.Unlock()
	if len(bodies) < 2 {
		t.Fatal("hidden tool denial was not observed")
	}
	for _, body := range bodies {
		var payload struct {
			System json.RawMessage
			Tools  []json.RawMessage
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatal(err)
		}
		if len(payload.Tools) != 0 || !strings.Contains(string(payload.System), "SPOOL_TRUSTED_POLICY_ONLY") {
			t.Fatalf("policy was not enforced: %s", body)
		}
	}
	r.mu.Lock()
	host := r.host
	r.mu.Unlock()
	state, err := dshReadSubagentState(ctx, host.client, result.SessionID)
	if err != nil || state.Active || state.Running {
		t.Fatalf("owned native handle was not reaped: %+v %v", state, err)
	}
	q.NativeSessionID = result.SessionID
	q.InputID = chatmodel.NewID()
	// 原生续聊也执行输入前的来源复验，不能误拒绝当前回合持有的租约。
	source := AgentRequest{Backend: q.Backend, NativeSessionID: q.NativeSessionID, WorkingDirectory: q.WorkingDirectory}
	q.BeforeTranscript = func(ctx context.Context) error { return r.Preflight(ctx, source) }
	if err := r.Preflight(ctx, q); err != nil {
		t.Fatalf("cold owned continuation preflight failed: %v", err)
	}
	next, err := r.Run(ctx, q, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(next.NativeTurnIDs) != 1 || next.NativeTurnIDs[0] == result.NativeTurnIDs[0] {
		t.Fatalf("continuation reused native identity: %+v", next)
	}
	// 不 reap 的 owned handle 在下一租约重装策略，且不污染另一个普通 chat。
	q.ReapAfterTurn, q.InputID = false, chatmodel.NewID()
	if _, err := r.Run(ctx, q, nil); err != nil {
		t.Fatal(err)
	}
	other, err := r.Run(ctx, AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH,
		WorkingDirectory: q.WorkingDirectory, Prompt: "independent ordinary chat"}, nil)
	if err != nil || other.SessionID == result.SessionID {
		t.Fatalf("independent chat failed: %+v %v", other, err)
	}
	mu.Lock()
	otherBody := append([]byte(nil), requests[len(requests)-1]...)
	mu.Unlock()
	var otherPayload struct {
		System string
		Tools  []json.RawMessage
	}
	if json.Unmarshal(otherBody, &otherPayload) != nil || len(otherPayload.Tools) == 0 || otherPayload.System == q.SystemPrompt {
		t.Fatal("workflow policy leaked into independent chat")
	}
	foreign := q
	foreign.NativeSessionID = other.SessionID
	if err := r.Preflight(ctx, foreign); err == nil {
		t.Fatal("preflight adopted another component's live handle")
	}
	q.InputID = chatmodel.NewID()
	if err := r.Preflight(ctx, q); err != nil {
		t.Fatalf("warm owned continuation preflight failed: %v", err)
	}
	if _, err := r.Run(ctx, q, nil); err != nil {
		t.Fatalf("same owned handle did not reinstall policy: %v", err)
	}
}

type dshPolicyTestRequest struct {
	Action, SessionID, Lease, CWD, SystemPrompt string
	Create, NoTools, Reap                       bool
}

func interceptDSHPolicy(t *testing.T, f *dshFixture, handler func(http.ResponseWriter, dshPolicyTestRequest)) {
	t.Helper()
	original := f.server.Config.Handler
	f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/spool/execution-policy" {
			original.ServeHTTP(w, req)
			return
		}
		var body dshPolicyTestRequest
		if req.Method != http.MethodPost || req.Header.Get("X-Spool-Policy-Secret") == "" || json.NewDecoder(req.Body).Decode(&body) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		handler(w, body)
	})
}

func replyDSHPolicy(w http.ResponseWriter, body dshPolicyTestRequest) {
	result := map[string]any{"ok": true, "sessionId": body.SessionID, "lease": body.Lease}
	switch body.Action {
	case "handshake":
		result = map[string]any{"ok": true, "runtimeVersion": dshBridgeExpectedRuntime, "protocol": 1, "noTools": true, "trustedPrompt": true, "reap": true}
	case "prepare":
		result["noTools"], result["reap"], result["systemPrompt"] = body.NoTools, body.Reap, body.SystemPrompt != ""
	case "release":
		result["released"] = true
	}
	_ = json.NewEncoder(w).Encode(result)
}

func enableDSHPolicyFixture(r *DSHRunner) {
	r.host.policyEnabled, r.host.policySecret = true, strings.Repeat("a", 64)
}

func TestDSHPolicyCallDiagnostics(t *testing.T) {
	const private = "PRIVATE_TOKEN /private/provider-home trusted-system-prompt"
	for _, action := range []string{"handshake", "inspect", "prepare", "release"} {
		t.Run(action, func(t *testing.T) {
			f := newDSHFixture(t)
			interceptDSHPolicy(t, f, func(w http.ResponseWriter, body dshPolicyTestRequest) {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "reason": "PresetMountFailed", "error": private})
			})
			r := f.runner(t)
			enableDSHPolicyFixture(r)
			err := r.host.policyCall(t.Context(), map[string]any{"action": action}, nil)
			if err == nil || !strings.Contains(err.Error(), "action="+action) || !strings.Contains(err.Error(), "HTTP 409") || !strings.Contains(err.Error(), "reason=PresetMountFailed") || strings.Contains(err.Error(), private) {
				t.Fatalf("missing or unsafe policy diagnostics: %v", err)
			}
		})
	}
	for _, reason := range []any{"TypeError", "CredentialError", private, strings.Repeat("A", 4096), map[string]any{"token": private}, nil} {
		t.Run(fmt.Sprintf("reason-%T-%s", reason, dshPolicyReason(fmt.Sprint(reason))), func(t *testing.T) {
			f := newDSHFixture(t)
			interceptDSHPolicy(t, f, func(w http.ResponseWriter, body dshPolicyTestRequest) {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "reason": reason, "error": private})
			})
			r := f.runner(t)
			enableDSHPolicyFixture(r)
			err := r.host.policyCall(t.Context(), map[string]any{"action": "prepare"}, nil)
			want := "UnknownError"
			if reason == "TypeError" {
				want = "TypeError"
			}
			if err == nil || !strings.Contains(err.Error(), "reason="+want) || strings.Contains(err.Error(), private) || strings.Contains(err.Error(), "CredentialError") {
				t.Fatalf("untrusted reason was exposed: %v", err)
			}
		})
	}
	for _, body := range []string{private, `{"ok":false,"reason":"TypeError"`, `{"ok":false,"reason":"TypeError","extra":}`} {
		t.Run("invalid-response", func(t *testing.T) {
			f := newDSHFixture(t)
			interceptDSHPolicy(t, f, func(w http.ResponseWriter, _ dshPolicyTestRequest) {
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, body)
			})
			r := f.runner(t)
			enableDSHPolicyFixture(r)
			err := r.host.policyCall(t.Context(), map[string]any{"action": "inspect"}, nil)
			if err == nil || !strings.Contains(err.Error(), "action=inspect, HTTP 409, reason=UnknownError") || strings.Contains(err.Error(), private) {
				t.Fatalf("malformed response was exposed or trusted: %v", err)
			}
		})
	}
	for _, action := range []string{"prepare", private} {
		err := (*dshHost)(nil).policyCall(t.Context(), map[string]any{"action": action}, nil)
		want := "prepare"
		if action == private {
			want = "unknown"
		}
		if err == nil || !strings.Contains(err.Error(), "action="+want) || strings.Contains(err.Error(), private) {
			t.Fatalf("unavailable host leaked or lost its action: %v", err)
		}
	}
}

func TestDSHPolicyPreflightPreservesActiveOrdinaryHost(t *testing.T) {
	for _, handshakeFails := range []bool{false, true} {
		t.Run(fmt.Sprint(handshakeFails), func(t *testing.T) {
			f := newDSHFixture(t)
			var calls []dshPolicyTestRequest
			var mu sync.Mutex
			interceptDSHPolicy(t, f, func(w http.ResponseWriter, body dshPolicyTestRequest) {
				mu.Lock()
				calls = append(calls, body)
				mu.Unlock()
				if handshakeFails {
					w.WriteHeader(http.StatusConflict)
					return
				}
				replyDSHPolicy(w, body)
			})
			r := NewDSHRunner()
			r.ConfigureDSH(writeDSHFakeBridgeBinary(t, f.server.URL, filepath.Join(t.TempDir(), "launch.txt")), t.TempDir())
			t.Cleanup(func() {
				if err := r.Close(); err != nil {
					t.Error(err)
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			// 实际启动并持有与普通回合相同的 Host 引用。
			h, unref, err := r.acquire(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer unref()
			if !h.policyEnabled || len(h.policySecret) != 64 || h.policyDir == "" {
				t.Fatal("ordinary Host did not load the stable policy companion")
			}
			q := AgentRequest{Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, SystemPrompt: "trusted", DSHNoTools: true}
			err = r.Preflight(ctx, q)
			if (err != nil) != handshakeFails {
				t.Fatalf("preflight: %v", err)
			}
			if _, err := r.Catalog(ctx); err != nil {
				t.Fatalf("preflight blocked ordinary catalog: %v", err)
			}
			result, err := r.Run(ctx, AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, Prompt: "ordinary"}, nil)
			if err != nil || result.Text != "hello back" {
				t.Fatalf("ordinary turn after preflight: %+v %v", result, err)
			}
			if r.host != h {
				t.Fatal("preflight replaced the active ordinary Host")
			}
			select {
			case <-h.done:
				t.Fatal("preflight stopped the active Host")
			default:
			}
			mu.Lock()
			defer mu.Unlock()
			if len(calls) != 1 || calls[0].Action != "handshake" {
				t.Fatalf("preflight created or released a session: %+v", calls)
			}
		})
	}
}

func TestDSHPolicyRunDoesNotReleasePreviousLeaseBeforePrepare(t *testing.T) {
	for _, previousPolicy := range []bool{false, true} {
		t.Run(fmt.Sprint(previousPolicy), func(t *testing.T) {
			f := newDSHFixture(t)
			var mu sync.Mutex
			var calls []dshPolicyTestRequest
			interceptDSHPolicy(t, f, func(w http.ResponseWriter, body dshPolicyTestRequest) {
				mu.Lock()
				calls = append(calls, body)
				mu.Unlock()
				replyDSHPolicy(w, body)
			})
			r := f.runner(t)
			enableDSHPolicyFixture(r)
			q := AgentRequest{ChatID: chatmodel.NewID(), InputID: "previous-input", Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, Prompt: "previous"}
			if previousPolicy {
				q.SystemPrompt = "trusted"
			}
			previous, err := r.Run(t.Context(), q, nil)
			if err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			before := len(calls)
			mu.Unlock()
			denied := errors.New("transcript access denied")
			q.InputID, q.SystemPrompt, q.ReapAfterTurn = "current-input", "trusted", true
			q.BeforeTranscript = func(context.Context) error { return denied }
			result, err := r.Run(t.Context(), q, nil)
			if !errors.Is(err, denied) || result.AgentState == nil || result.AgentState.Cleanup != "" || result.SessionID != previous.SessionID {
				t.Fatalf("pre-prepare denial changed the previous lease: %+v %v", result, err)
			}
			mu.Lock()
			if len(calls) != before {
				t.Errorf("pre-prepare denial sent policy calls: %+v", calls[before:])
			}
			mu.Unlock()
			q.SystemPrompt, q.ReapAfterTurn, q.BeforeTranscript = "", false, nil
			if _, err := r.Prepare(t.Context(), q); err != nil {
				t.Fatalf("denial poisoned the old chat: %v", err)
			}
		})
	}
}

func TestDSHPolicyRunReleasesAttemptAfterTranscriptRevocation(t *testing.T) {
	f := newDSHFixture(t)
	var mu sync.Mutex
	var calls []dshPolicyTestRequest
	interceptDSHPolicy(t, f, func(w http.ResponseWriter, body dshPolicyTestRequest) {
		mu.Lock()
		calls = append(calls, body)
		mu.Unlock()
		replyDSHPolicy(w, body)
	})
	r := f.runner(t)
	enableDSHPolicyFixture(r)
	denied := errors.New("transcript revoked after prepare")
	checks := 0
	q := AgentRequest{ChatID: chatmodel.NewID(), InputID: "owned-input", Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, SystemPrompt: "trusted", ReapAfterTurn: true, BeforeTranscript: func(context.Context) error {
		checks++
		if checks == 2 {
			return denied
		}
		return nil
	}}
	result, err := r.Run(t.Context(), q, nil)
	if !errors.Is(err, denied) || result.AgentState == nil || result.AgentState.Cleanup != "" {
		t.Fatalf("revocation cleanup: %+v %v", result, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 || calls[0].Action != "prepare" || calls[1].Action != "release" || calls[1].SessionID != calls[0].SessionID || calls[1].Lease != q.InputID || !calls[1].Reap {
		t.Fatalf("current prepare attempt was not reaped: %+v", calls)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, method := range f.requests {
		if method == "session/prompt" {
			t.Fatal("revoked transcript was submitted")
		}
	}
}

func TestDSHPolicySourcePreflightDuringOwnedRun(t *testing.T) {
	for _, moved := range []bool{false, true} {
		t.Run(fmt.Sprintf("projected-directory-changed-%t", moved), func(t *testing.T) {
			f, metadata, r := newDSHSessionFixture(t)
			metadata.add("source", 1, []dshRecord{})
			enableDSHPolicyFixture(r)
			var mu sync.Mutex
			var calls []dshPolicyTestRequest
			owned := false
			interceptDSHPolicy(t, f, func(w http.ResponseWriter, body dshPolicyTestRequest) {
				mu.Lock()
				defer mu.Unlock()
				calls = append(calls, body)
				switch body.Action {
				case "inspect":
					if owned {
						w.WriteHeader(http.StatusConflict)
						_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "reason": "OwnershipUnavailable"})
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "sessionId": body.SessionID, "eligible": true})
					return
				case "prepare":
					owned = true
				case "release":
					owned = false
				}
				replyDSHPolicy(w, body)
			})
			alternate := t.TempDir()
			if moved {
				f.followSnapshot = func(id string, opening map[string]any) {
					f.mu.Lock()
					defer f.mu.Unlock()
					var request struct {
						Activate bool `json:"activate"`
					}
					if err := json.Unmarshal(f.opens[len(f.opens)-1].Args["request"], &request); err != nil {
						t.Error(err)
						return
					}
					if !request.Activate {
						return
					}
					// header.cwd 保持不变，仅在激活后改变原生投影目录。
					metadata.projectedCWD = map[string]string{id: alternate}
					opening["projections"] = map[string]any{"kind": "baseline", "values": map[string]any{"workingDirectory": alternate}}
				}
			}
			q := AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH,
				NativeSessionID: "source", WorkingDirectory: f.cwd, Prompt: "read project files", ReapAfterTurn: true}
			if err := r.Preflight(t.Context(), q); err != nil {
				t.Fatalf("initial continuation preflight: %v", err)
			}
			q.BeforeTranscript = func(ctx context.Context) error {
				// 输入前只复验来源，不再次检查空闲租约，也不预留新的执行槽。
				return r.Preflight(ctx, AgentRequest{Backend: q.Backend, NativeSessionID: q.NativeSessionID, WorkingDirectory: q.WorkingDirectory})
			}
			result, runErr := r.Run(t.Context(), q, nil)
			f.mu.Lock()
			prompts := 0
			for _, method := range f.requests {
				if method == "session/prompt" {
					prompts++
				}
			}
			f.mu.Unlock()
			if moved {
				if !errors.Is(runErr, ErrDSHCommandSourceRejected) || prompts != 0 {
					t.Fatalf("changed source reached native input: prompts=%d err=%v", prompts, runErr)
				}
			} else if runErr != nil || prompts != 1 || result.Text != "hello back" {
				t.Fatalf("owned continuation did not complete: prompts=%d result=%+v err=%v", prompts, result, runErr)
			}
			mu.Lock()
			defer mu.Unlock()
			inspections, releases := 0, 0
			for _, call := range calls {
				if call.Action == "inspect" {
					inspections++
				}
				if call.Action == "release" && call.SessionID == q.NativeSessionID && call.Lease == q.TurnID && call.Reap {
					releases++
				}
			}
			if inspections != 1 || releases != 1 || owned {
				t.Fatalf("source check inspected or retained its own lease: inspections=%d releases=%d owned=%t", inspections, releases, owned)
			}
		})
	}
}

func TestDSHPolicyRunRecoversUnconfirmedPrepareIdentity(t *testing.T) {
	for _, mode := range []string{"disconnect", "truncated", "foreign-session", "foreign-lease"} {
		for _, releaseFails := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/release-fails-%t", mode, releaseFails), func(t *testing.T) {
				f := newDSHFixture(t)
				var mu sync.Mutex
				var calls []dshPolicyTestRequest
				live := map[string]string{}
				interceptDSHPolicy(t, f, func(w http.ResponseWriter, body dshPolicyTestRequest) {
					mu.Lock()
					defer mu.Unlock()
					calls = append(calls, body)
					if body.Action == "prepare" {
						if !body.Create || !validDSHID(body.SessionID) {
							t.Error("new prepare has no preallocated create identity")
						}
						live[body.SessionID] = body.Lease
						switch mode {
						case "disconnect":
							panic(http.ErrAbortHandler)
						case "truncated":
							_, _ = io.WriteString(w, `{"ok":true,`)
							return
						case "foreign-session":
							body.SessionID = "another-owned-session"
						case "foreign-lease":
							body.Lease = "another-owned-lease"
						}
					} else if body.Action == "release" {
						if releaseFails || live[body.SessionID] != body.Lease {
							w.WriteHeader(http.StatusConflict)
							return
						}
						delete(live, body.SessionID)
					}
					replyDSHPolicy(w, body)
				})
				r := f.runner(t)
				enableDSHPolicyFixture(r)
				q := AgentRequest{ChatID: chatmodel.NewID(), InputID: "owned-input", Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, SystemPrompt: "trusted", ReapAfterTurn: true}
				result, err := r.Run(t.Context(), q, nil)
				if err == nil || result.SessionID != "" || result.AgentState == nil || result.AgentState.NativeSessionID != "" {
					t.Fatalf("unconfirmed prepare was bound: %+v %v", result, err)
				}
				if (result.AgentState.Cleanup == "cleanup_unverified") != releaseFails {
					t.Fatalf("cleanup gate: %+v %v", result, err)
				}
				mu.Lock()
				if len(calls) != 2 || calls[1].Action != "release" || calls[1].SessionID != calls[0].SessionID || calls[1].Lease != q.InputID || !calls[1].Reap || (len(live) != 0) != releaseFails {
					t.Errorf("cleanup lost the actual prepare identity: calls=%+v live=%+v", calls, live)
				}
				mu.Unlock()
				if releaseFails {
					if _, err := r.Run(t.Context(), q, nil); err == nil {
						t.Fatal("unverified cleanup admitted a new turn")
					}
					mu.Lock()
					if len(calls) != 2 {
						t.Error("blocked turn sent another policy request")
					}
					mu.Unlock()
				}
				f.mu.Lock()
				defer f.mu.Unlock()
				for _, method := range f.requests {
					if method == "session/prompt" {
						t.Fatal("unconfirmed session received input")
					}
				}
			})
		}
	}
}

func TestDSHPolicyPrepareRetainsCleanupGateOnUnconfirmedAttempt(t *testing.T) {
	f := newDSHFixture(t)
	var mu sync.Mutex
	var calls []dshPolicyTestRequest
	interceptDSHPolicy(t, f, func(w http.ResponseWriter, body dshPolicyTestRequest) {
		mu.Lock()
		calls = append(calls, body)
		mu.Unlock()
		if body.Action == "prepare" {
			_, _ = io.WriteString(w, `{"ok":true,`)
			return
		}
		w.WriteHeader(http.StatusConflict)
	})
	r := f.runner(t)
	enableDSHPolicyFixture(r)
	q := AgentRequest{ChatID: chatmodel.NewID(), InputID: "owned-prepare", Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, SystemPrompt: "trusted", ReapAfterTurn: true}
	state, err := r.Prepare(t.Context(), q)
	if err == nil || state == nil || state.Cleanup != "cleanup_unverified" || state.NativeSessionID != "" {
		t.Fatalf("non-Run prepare lost its cleanup gate: %+v %v", state, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 || calls[1].Action != "release" || calls[0].SessionID != calls[1].SessionID || calls[1].Lease != q.InputID {
		t.Fatalf("non-Run cleanup lost the attempted identity: %+v", calls)
	}
}

func TestDSHPolicyCompanionLeaseAndDelayedPrepareLifecycle(t *testing.T) {
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Fatal("Bun is required for policy companion behavior tests")
	}
	assets, err := prepareDSHPolicyAssets()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(assets.dir)
	root := t.TempDir()
	anchor := filepath.Join(root, "package.json")
	if err := os.WriteFile(anchor, []byte(`{"version":"0.3.0-rc.3"}`), 0600); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"dsh-agent":                `export function installModelSelection() {}`,
		"dsh-scope":                `export function scopeOf(ctx) { return ctx }`,
		"dsh-tool-registry-native": `export class NativeToolRegistry { register() {} include() {} }`,
	} {
		dir := filepath.Join(root, "node_modules", "@deepseek-ai", name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"type":"module","main":"./index.js"}`), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	driver := filepath.Join(t.TempDir(), "policy-driver.mjs")
	const source = `
import assert from 'node:assert/strict'
import { Readable } from 'node:stream'
import { pathToFileURL } from 'node:url'
const secret = 'a'.repeat(64)
process.env.SPOOL_DSH_POLICY_SECRET = secret
const policy = await import(pathToFileURL(process.argv[2]).href)
assert.equal(process.env.SPOOL_DSH_POLICY_SECRET, undefined)
const live = new Map(), cold = new Map(), disposals = [], creates = [], resumes = []
const failDispose = new Set()
let nativeFailure = ''
function failNative(operation) {
  if (nativeFailure !== operation) return
  const error = new Error('PRIVATE_TOKEN /private/provider-home trusted-system-prompt')
  error.code = 'PRIVATE_NATIVE_CODE'
  throw error
}
let started, unblock
const entered = new Promise(resolve => { started = resolve })
const gate = new Promise(resolve => { unblock = resolve })
function makeAgent(id, header = { cwd: '/workspace' }) {
  const agent = { id, status: 'idle', inbox: { nextTurn: [], nextStep: [] }, session: { header }, policies: 0 }
  const install = () => { agent.policies++; return () => { agent.policies-- } }
  agent.ctx = { systemPrompt: { section: install }, tools: { restrict: install, guard: install, setRoot: install, getAll: () => [] } }
  return agent
}
async function obtain(id, options, create) {
  failNative(create ? 'create' : 'resume')
  if (create) {
    creates.push(id)
    if (cold.has(id)) throw new Error('existing cold identity')
  } else {
    resumes.push(id)
    if (!cold.has(id)) throw new Error('unknown cold identity')
  }
  if (id === 'delayed-create') { started(); await gate }
  const header = create ? { cwd: options.meta.cwd } : cold.get(id)
  const agent = makeAgent(id, header)
  await options.setup(agent.ctx)
  cold.set(id, header)
  live.set(id, agent)
  return { agent, dispose: async () => {
    if (failDispose.has(id)) throw new Error('disposal failed')
    assert.equal(live.get(id), agent, 'must dispose only the acquired native handle')
    live.delete(id); disposals.push(id)
  } }
}
let handler
const cleanups = []
const ctx = {
  get: key => key === 'profileContext' ? { installAnchor: process.argv[3] } : undefined,
  fiber: { assertActive() { failNative('owner') } },
  agentDefaultModel: { currentSelection: () => ({ provider: 'fixture', model: 'fixture' }) },
  agentPresets: { resolve: async () => { failNative('preset-resolve'); return { id: 'fixture' } }, mount: async () => { failNative('preset-mount') } },
  agents: { get: id => live.get(id), create: options => obtain(options.sessionId, options, true), resume: options => obtain(options.resumeSessionId, options, false) },
  effect: fn => { cleanups.push(fn()) },
  webServer: { register: cfg => { handler = cfg.handler; return () => {} } },
}
await policy.apply(ctx)
async function call(body) {
  const req = Readable.from([Buffer.from(JSON.stringify(body))])
  req.method = 'POST'; req.headers = { 'x-spool-policy-secret': secret }
  let status, result
  await handler(req, { writeHead: s => { status = s }, end: text => { result = JSON.parse(text) } }, { principal: { kind: 'owner' } })
  return { status, body: result }
}
const prepare = (id, lease, create = true) => ({ action: 'prepare', sessionId: id, lease, cwd: '/workspace', systemPrompt: 'trusted', noTools: true, reap: true, ...(create ? { create: true } : {}) })
const release = (id, lease, reap = true) => ({ action: 'release', sessionId: id, lease, reap })
assert.equal((await call({ action: 'handshake' })).status, 200)
// 调用者预分配的 ID 必须创建新会话，不能恢复不相关的冷会话。
assert.equal((await call(prepare('preallocated', 'first-lease'))).status, 200)
assert.deepEqual(creates, ['preallocated']); assert.deepEqual(resumes, [])
const first = live.get('preallocated')
const foreignLease = await call(release('preallocated', 'foreign-lease'))
assert.equal(foreignLease.status, 409)
assert.equal(foreignLease.body.reason, 'OwnershipUnavailable')
assert.equal(live.get('preallocated'), first); assert.equal(disposals.length, 0)
// 即使调用者丢失回执，也能回收已成功准备的 handle。
assert.equal((await call(release('preallocated', 'first-lease'))).status, 200)
assert.equal(live.has('preallocated'), false)
assert.equal((await call(prepare('preallocated', 'second-lease', false))).status, 200)
assert.deepEqual(resumes, ['preallocated'])
const second = live.get('preallocated')
assert.equal((await call(release('preallocated', 'second-lease', false))).status, 200)
assert.equal(second.policies, 0)
assert.equal((await call(release('preallocated', 'second-lease'))).status, 409)
assert.equal((await call(prepare('preallocated', 'third-lease', false))).status, 200)
assert.equal(live.get('preallocated'), second)
const duplicateCreate = await call(prepare('preallocated', 'third-lease'))
assert.equal(duplicateCreate.status, 409)
assert.equal(duplicateCreate.body.reason, 'SessionAlreadyOwned')
assert.equal((await call(release('preallocated', 'second-lease'))).status, 409)
assert.equal(live.get('preallocated'), second)
assert.equal((await call(release('preallocated', 'third-lease'))).status, 200)
// create 不能接管其他组件的 handle 或既有冷会话 ID。
const foreign = makeAgent('foreign')
live.set('foreign', foreign)
assert.equal((await call(prepare('foreign', 'owned-lease'))).status, 409)
assert.equal((await call(release('foreign', 'owned-lease'))).status, 409)
assert.equal(live.get('foreign'), foreign)
cold.set('cold-foreign', { cwd: '/workspace' })
assert.equal((await call(prepare('cold-foreign', 'owned-lease'))).status, 409)
assert.equal(live.has('cold-foreign'), false)
assert.deepEqual(resumes, ['preallocated'])
// 客户端超时后的 release 必须等待同 ID 串行链中的 create。
const pendingPrepare = call(prepare('delayed-create', 'delayed-lease'))
await entered
let releaseFinished = false
const pendingRelease = call(release('delayed-create', 'delayed-lease')).then(result => { releaseFinished = true; return result })
await new Promise(resolve => setTimeout(resolve, 20))
assert.equal(releaseFinished, false, 'release must not report no slot before a late create')
assert.equal(live.has('delayed-create'), false)
unblock()
assert.equal((await pendingPrepare).status, 200)
assert.equal((await pendingRelease).status, 200)
assert.equal(live.has('delayed-create'), false)
assert.equal(disposals.filter(id => id === 'delayed-create').length, 1)
// 释放失败仍属于清理未确认，不能据此授权其他 lease。
assert.equal((await call(prepare('cleanup-failure', 'current-lease'))).status, 200)
failDispose.add('cleanup-failure')
const disposeFailure = await call(release('cleanup-failure', 'current-lease'))
assert.equal(disposeFailure.status, 409)
assert.equal(disposeFailure.body.reason, 'SessionDisposeFailed')
assert.equal((await call(prepare('cleanup-failure', 'next-lease', false))).status, 409)
assert.equal((await call(release('cleanup-failure', 'next-lease'))).status, 409)
assert.equal(live.has('cleanup-failure'), true)
failDispose.delete('cleanup-failure')
assert.equal((await call(release('cleanup-failure', 'current-lease'))).status, 200)
// 原生 setup/create/resume 异常只返回固定阶段码，不传播 message 或 code。
for (const [operation, reason] of [
  ['owner', 'OwnerCheckFailed'], ['preset-resolve', 'PresetResolutionFailed'],
  ['preset-mount', 'PresetMountFailed'], ['create', 'SessionCreateFailed'], ['resume', 'SessionResumeFailed'],
]) {
  nativeFailure = operation
  const id = 'failure-' + operation
  if (operation === 'resume') cold.set(id, { cwd: '/workspace' })
  const response = await call({ ...prepare(id, 'failure-lease', operation !== 'resume'), noTools: false })
  assert.equal(response.status, 409)
  assert.equal(response.body.reason, reason)
  assert.equal(live.has(id), false)
  for (const secret of ['PRIVATE_TOKEN', '/private/provider-home', 'trusted-system-prompt', 'PRIVATE_NATIVE_CODE']) {
    assert.equal(JSON.stringify(response.body).includes(secret), false)
  }
  nativeFailure = ''
}
const invalidLease = await call({ ...prepare('invalid-lease', 'lease'), lease: 'invalid lease' })
assert.equal(invalidLease.status, 409)
assert.equal(invalidLease.body.reason, 'InvalidLease')
const unsupported = await call({ action: 'PRIVATE_TOKEN' })
assert.equal(unsupported.status, 409)
assert.equal(unsupported.body.reason, 'UnsupportedOperation')
assert.equal(JSON.stringify(unsupported.body).includes('PRIVATE_TOKEN'), false)
for (const cleanup of cleanups.reverse()) await cleanup()
assert.equal(live.get('foreign'), foreign, 'plugin cleanup must not dispose another component')
assert.deepEqual([...live.keys()], ['foreign'])
console.log('policy companion lease and delayed prepare lifecycle verified')
`
	if err := os.WriteFile(driver, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bun, driver, filepath.Join(assets.dir, "policy.mjs"), anchor)
	cmd.Dir = t.TempDir()
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("policy companion lifecycle: %v\n%s", err, output)
	}
}
