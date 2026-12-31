package workspace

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

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

func TestWorkPendingAcceptanceInstalledDSHContinuesOnceAndHandsBack(t *testing.T) {
	binary := strings.TrimSpace(os.Getenv("SPOOL_DSH_TEST_BIN"))
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN to run the isolated native DSH pending acceptance flow")
	}
	root := t.TempDir()
	for _, name := range []string{"home", "dsh", "xdg"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("USERPROFILE", filepath.Join(root, "home"))
	t.Setenv("DSH_HOME", filepath.Join(root, "dsh"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "xdg"))
	for _, key := range []string{"DEEPSEEK_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "DEEPSEEK_AUTH_TOKEN"} {
		t.Setenv(key, "")
	}
	var calls, titles atomic.Int32
	var firstSession atomic.Value
	var app *App
	var chat chatmodel.Session
	runner := agent.NewRunner(newTestRunner(t), nil)
	runner.ConfigureDSH(binary, "")
	runner.ConfigureDSHMCPBridge(true)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer req.Body.Close()
		var payload struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
			Messages json.RawMessage `json:"messages"`
			System   json.RawMessage `json:"system"`
		}
		if json.NewDecoder(req.Body).Decode(&payload) != nil {
			http.Error(w, "invalid local model request", 400)
			return
		}
		var execute string
		for _, tool := range payload.Tools {
			if strings.Contains(tool.Name, "spool_code_mode") && strings.HasSuffix(tool.Name, "execute") {
				execute = tool.Name
			}
		}
		var system string
		_ = json.Unmarshal(payload.System, &system)
		// DSH 首个父会话会独立请求标题；标题生成不是工作回合或工具调用。
		isTitle := strings.HasPrefix(system, "Create a concise title")
		var n int32
		if isTitle {
			if titles.Add(1) > 1 {
				http.Error(w, "title budget exceeded", 500)
				return
			}
		} else {
			n = calls.Add(1)
			if execute == "" || n > 4 {
				http.Error(w, "pending acceptance bridge missing or model budget exceeded", 500)
				return
			}
		}
		kind, stop, content := "text", "end_turn", "Artifact is ready; acceptance is unfinished"
		if isTitle {
			content = "Exact artifact acceptance"
		}
		var arguments []byte
		if n == 1 || n == 3 {
			state := runner.DSHSnapshot(chat.ID)
			if state == nil || state.NativeSessionID == "" {
				http.Error(w, "native session unavailable", 500)
				return
			}
			if n == 1 {
				firstSession.Store(state.NativeSessionID)
			} else if nativeID, _ := firstSession.Load().(string); nativeID != state.NativeSessionID {
				http.Error(w, "native session changed", 500)
				return
			}
			kind, stop = "tool_use", "tool_use"
			code := agentfixture.WorkAcceptanceStartCode(string(chatmodel.BackendDSH))
			if n == 3 {
				if !strings.Contains(string(payload.Messages), "[Spool pending acceptance]") {
					http.Error(w, "host continuation not delivered", 500)
					return
				}
				var submissionID string
				if app.store.db.QueryRow(`SELECT submission_id FROM agent_work_submissions WHERE origin_chat=?`, chat.ID).Scan(&submissionID) != nil {
					http.Error(w, "exact work submission unavailable", 500)
					return
				}
				code = agentfixture.WorkAcceptanceReviewCode(submissionID)
			}
			arguments, _ = json.Marshal(map[string]string{"code": code})
		}
		w.Header().Set("Content-Type", "text/event-stream")
		frame := func(event string, value any) {
			data, _ := json.Marshal(value)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
		}
		frame("message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": fmt.Sprintf("work-%d", n), "type": "message", "role": "assistant", "model": "deepseek-flash", "content": []any{}, "stop_reason": nil, "usage": map[string]any{"input_tokens": 1, "output_tokens": 0}}})
		block := map[string]any{"type": kind, "text": ""}
		delta := map[string]any{"type": "text_delta", "text": content}
		if kind == "tool_use" {
			block = map[string]any{"type": kind, "id": fmt.Sprintf("work-call-%d", n), "name": execute, "input": map[string]any{}}
			delta = map[string]any{"type": "input_json_delta", "partial_json": string(arguments)}
		}
		frame("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": block})
		frame("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": delta})
		frame("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
		frame("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 3}})
		frame("message_stop", map[string]any{"type": "message_stop"})
	}))
	t.Cleanup(provider.Close)
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")
	var identity authIdentity
	app, identity, chat = workPendingNativeParent(t, runner, chatmodel.BackendDSH, binary)
	setDSHChildBridge(app, true)
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), agentIdentityKey{}, identity), 45*time.Second)
	defer cancel()
	result, err := app.runTurn(ctx, chat.ID, "fixture-work-parent agent="+string(chatmodel.BackendDSH), nil)
	if err != nil {
		t.Fatalf("native DSH pending work flow failed: calls=%d (%v)", calls.Load(), err)
	}
	requireWorkPendingNativeHandoff(t, app, identity, chat)
	nativeID, _ := firstSession.Load().(string)
	if calls.Load() != 4 || nativeID == "" || result.SessionID != nativeID {
		t.Fatalf("DSH did not continue once in the original session: calls=%d before=%q after=%q", calls.Load(), nativeID, result.SessionID)
	}
	stored, ok := app.store.getSession(chat.ID)
	if !ok {
		t.Fatal("DSH parent disappeared")
	}
	history, err := app.store.readHistoryContext(ctx, stored)
	if err != nil {
		t.Fatal(err)
	}
	markers := 0
	for _, turn := range history.Turns {
		for _, part := range turn.Parts {
			if part.Role == "system" && part.Kind == "work_acceptance" {
				markers++
			}
		}
	}
	if markers != 1 {
		t.Fatalf("native DSH history lost or repeated the persistent host handoff: %d", markers)
	}
}
