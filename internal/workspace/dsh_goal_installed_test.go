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
)

func TestDSHInstalledGoalHTTP(t *testing.T) {
	binary := os.Getenv("SPOOL_DSH_TEST_BIN")
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for isolated installed goal HTTP check")
	}
	root := t.TempDir()
	for _, name := range []string{"home", "dsh", "xdg"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for key, value := range map[string]string{"HOME": "home", "USERPROFILE": "home", "DSH_HOME": "dsh", "XDG_CONFIG_HOME": "xdg"} {
		t.Setenv(key, filepath.Join(root, value))
	}
	for _, key := range []string{"DEEPSEEK_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "DEEPSEEK_AUTH_TOKEN"} {
		t.Setenv(key, "")
	}
	var modelCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		modelCalls.Add(1)
		http.Error(w, "model calls disabled", 403)
	}))
	defer provider.Close()
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	runner := agent.NewRunner(nil, nil)
	runner.ConfigureDSH(binary, "")
	app := NewApp(s, runner, "", "")
	defer app.Close()
	cookie, csrf := loginRequest(t, app, "dsh-owner")
	server := httptest.NewServer(app)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	request := func(method, path, body string, status int, out any) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1, dsh-goal-v1")
		response, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != status {
			var failure any
			_ = json.NewDecoder(response.Body).Decode(&failure)
			t.Fatalf("%s %s status=%d failure=%v", method, path, response.StatusCode, failure)
		}
		if out != nil {
			if err := json.NewDecoder(response.Body).Decode(out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var state chatmodel.AgentState
	request("POST", "/api/chats/"+chat.ID+"/agent", `{}`, 200, &state)
	var directory struct {
		Commands []chatmodel.SlashCommand `json:"commands"`
	}
	request("GET", "/api/permissions?backend=deepseek-harness&project_id="+chat.ProjectID+"&chat_id="+chat.ID, "", 200, &directory)
	command, found := chatmodel.FindSlashCommand(directory.Commands, "goal")
	if !found || command.ArgumentPolicy != "goal_control" || command.ExecutionMode != "operation" {
		t.Fatal("real goal producer not discovered", directory)
	}
	var accepted struct {
		Operation chatmodel.CommandOperation `json:"operation"`
	}
	request("POST", "/api/chats/"+chat.ID+"/commands", `{"command":"/goal","execution_mode":"operation"}`, 202, &accepted)
	if accepted.Operation.Kind != "goal" || !chatmodel.ValidID(accepted.Operation.ID) {
		t.Fatal(accepted)
	}
	for {
		var snapshot chatmodel.Session
		request("GET", "/api/chats/"+chat.ID, "", 200, &snapshot)
		if len(snapshot.CommandResults) > 0 {
			result := snapshot.CommandResults[len(snapshot.CommandResults)-1]
			if result.ID != accepted.Operation.ID || result.Kind != "goal" || result.Status != "completed" || result.HistoryStatus != "confirmed" || len(snapshot.Turns) != 0 {
				t.Fatal(result)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("real goal HTTP operation did not settle", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	request("POST", "/api/chats/"+chat.ID+"/commands", `{"command":"/goal objective","execution_mode":"operation"}`, 400, nil)
	request("POST", "/api/chats/"+chat.ID+"/goal", `{"action":"clear"}`, 409, nil)
	if modelCalls.Load() != 0 {
		t.Fatal("HTTP short controls invoked a model", modelCalls.Load())
	}
	t.Log("real pinned rc.3 Spool HTTP discovery → 202 goal operation → authoritative terminal; legacy dsh-goal-v1 receives downgraded goal_control")
}

func TestDSHInstalledGoalWorkHTTP(t *testing.T) {
	binary := os.Getenv("SPOOL_DSH_TEST_BIN")
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for isolated installed goal work HTTP check")
	}
	root := t.TempDir()
	for _, name := range []string{"home", "dsh", "xdg"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for key, value := range map[string]string{"HOME": "home", "USERPROFILE": "home", "DSH_HOME": "dsh", "XDG_CONFIG_HOME": "xdg"} {
		t.Setenv(key, filepath.Join(root, value))
	}
	for _, key := range []string{"DEEPSEEK_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "DEEPSEEK_AUTH_TOKEN"} {
		t.Setenv(key, "")
	}

	var mode atomic.Int32 // 0: hold until cancelled; 1: get_goal -> update_goal(complete) -> summary
	holdStarted := make(chan struct{}, 2)
	var modelCalls atomic.Int32
	writeSSE := func(w http.ResponseWriter, id string, blocks []map[string]any, stopReason string) {
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(event string, value any) {
			data, _ := json.Marshal(value)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
		}
		emit("message_start", map[string]any{"type": "message_start", "message": map[string]any{
			"id": id, "type": "message", "role": "assistant", "model": "deepseek-flash",
			"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
			"usage": map[string]any{"input_tokens": 1, "output_tokens": 0},
		}})
		for i, block := range blocks {
			if block["type"] == "tool_use" {
				inputJSON, _ := json.Marshal(block["input"])
				emit("content_block_start", map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]any{
					"type": "tool_use", "id": block["id"], "name": block["name"], "input": map[string]any{},
				}})
				emit("content_block_delta", map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{
					"type": "input_json_delta", "partial_json": string(inputJSON),
				}})
			} else {
				emit("content_block_start", map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]any{"type": "text", "text": ""}})
				emit("content_block_delta", map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "text_delta", "text": block["text"]}})
			}
			emit("content_block_stop", map[string]any{"type": "content_block_stop", "index": i})
		}
		emit("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stopReason, "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 4}})
		emit("message_stop", map[string]any{"type": "message_stop"})
	}

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var payload struct {
			Messages []json.RawMessage `json:"messages"`
		}
		if json.NewDecoder(r.Body).Decode(&payload) != nil || len(payload.Messages) == 0 {
			http.Error(w, "invalid model request", 400)
			return
		}
		modelCalls.Add(1)
		if mode.Load() == 0 {
			select {
			case holdStarted <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			return
		}
		raw, _ := json.Marshal(payload.Messages)
		body := string(raw)
		if strings.Contains(body, "The goal is marked complete") {
			writeSSE(w, "http-done", []map[string]any{{"type": "text", "text": "HTTP goal done."}}, "end_turn")
			return
		}
		if !strings.Contains(body, "http-get-1") {
			writeSSE(w, "http-get", []map[string]any{{"type": "tool_use", "id": "http-get-1", "name": "get_goal", "input": map[string]any{}}}, "tool_use")
			return
		}
		if strings.Contains(body, "http-upd-1") {
			http.Error(w, "unexpected repeated update_goal call: "+body, 500)
			return
		}
		var goalID string
		var goalRev int64
		for _, m := range payload.Messages {
			var msg struct {
				Content []struct {
					Type    string `json:"type"`
					Content any    `json:"content"`
				} `json:"content"`
			}
			if json.Unmarshal(m, &msg) != nil {
				continue
			}
			for _, block := range msg.Content {
				if block.Type != "tool_result" {
					continue
				}
				var text string
				switch v := block.Content.(type) {
				case string:
					text = v
				case []any:
					for _, item := range v {
						if obj, ok := item.(map[string]any); ok {
							if s, ok := obj["text"].(string); ok {
								text += s
							}
						}
					}
				}
				var parsed struct {
					Goal *struct {
						ID       string `json:"id"`
						Revision int64  `json:"revision"`
					} `json:"goal"`
				}
				if json.Unmarshal([]byte(text), &parsed) == nil && parsed.Goal != nil && parsed.Goal.ID != "" {
					goalID, goalRev = parsed.Goal.ID, parsed.Goal.Revision
				}
			}
		}
		if goalID == "" {
			http.Error(w, "failed to parse get_goal result from messages: "+body, 500)
			return
		}
		writeSSE(w, "http-complete", []map[string]any{{"type": "tool_use", "id": "http-upd-1", "name": "update_goal", "input": map[string]any{"goal_id": goalID, "revision": goalRev, "action": "complete"}}}, "tool_use")
	}))
	defer provider.Close()
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")

	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	runner := agent.NewRunner(nil, nil)
	runner.ConfigureDSH(binary, "")
	runner.ConfigureDSHMCPBridge(s.dshMCPBridgeEnabled())
	app := NewApp(s, runner, "", "")
	defer app.Close()
	cookie, csrf := loginRequest(t, app, "dsh-owner")
	server := httptest.NewServer(app)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	request := func(method, path, body string, status int, out any) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1, dsh-compact-v1, dsh-goal-v1, dsh-goal-work-v1")
		response, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != status {
			var failure any
			_ = json.NewDecoder(response.Body).Decode(&failure)
			t.Fatalf("%s %s status=%d failure=%v", method, path, response.StatusCode, failure)
		}
		if out != nil {
			if err := json.NewDecoder(response.Body).Decode(out); err != nil {
				t.Fatal(err)
			}
		}
	}

	waitIdle := func() chatmodel.Session {
		t.Helper()
		for {
			var snap chatmodel.Session
			request("GET", "/api/chats/"+chat.ID, "", 200, &snap)
			if snap.Status != chatmodel.StatusRunning {
				return snap
			}
			select {
			case <-ctx.Done():
				t.Fatal("chat did not become idle")
			case <-time.After(30 * time.Millisecond):
			}
		}
	}

	// Prepare and check full goal catalog policy for capable client.
	var state chatmodel.AgentState
	request("POST", "/api/chats/"+chat.ID+"/agent", `{}`, 200, &state)
	var directory struct {
		Commands []chatmodel.SlashCommand `json:"commands"`
	}
	request("GET", "/api/permissions?backend=deepseek-harness&project_id="+chat.ProjectID+"&chat_id="+chat.ID, "", 200, &directory)
	cmd, found := chatmodel.FindSlashCommand(directory.Commands, "goal")
	if !found || cmd.ArgumentPolicy != "goal" || cmd.ExecutionMode != "operation" {
		t.Fatalf("expected full goal policy, got %+v", directory.Commands)
	}

	// 1) POST /messages "/goal Initial HTTP objective" -> Stop -> pauses cleanly.
	mode.Store(0)
	var startedSnap chatmodel.Session
	request("POST", "/api/chats/"+chat.ID+"/messages", `{"message":"/goal Initial HTTP objective"}`, 202, &startedSnap)
	select {
	case <-holdStarted:
	case <-ctx.Done():
		t.Fatal("HTTP goal create did not start model")
	}
	if len(startedSnap.Turns) == 0 {
		t.Fatalf("missing running turn in accepted snapshot: %+v", startedSnap)
	}
	runningTurnID := startedSnap.Turns[len(startedSnap.Turns)-1].ID
	request("POST", "/api/chats/"+chat.ID+"/stop", fmt.Sprintf(`{"turn_id":%q}`, runningTurnID), 202, nil)
	afterStop := waitIdle()
	if afterStop.AgentState != nil && afterStop.AgentState.Cleanup != "" {
		t.Fatalf("Stop left unverified cleanup: %+v", afterStop.AgentState)
	}

	// 2) POST /messages "/goal edit Revised HTTP objective" while paused -> zero model calls, CommandResult receipt, no fake turn.
	callsBeforeEdit := modelCalls.Load()
	turnsBeforeEdit := len(afterStop.Turns)
	request("POST", "/api/chats/"+chat.ID+"/messages", `{"message":"/goal edit Revised HTTP objective"}`, 202, nil)
	var afterEdit chatmodel.Session
	for {
		afterEdit = waitIdle()
		if len(afterEdit.CommandResults) > len(afterStop.CommandResults) {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("paused edit receipt did not appear")
		case <-time.After(20 * time.Millisecond):
		}
	}
	if modelCalls.Load() != callsBeforeEdit || len(afterEdit.Turns) != turnsBeforeEdit {
		t.Fatalf("paused edit called model or fabricated turn: calls=%d->%d turns=%d->%d", callsBeforeEdit, modelCalls.Load(), turnsBeforeEdit, len(afterEdit.Turns))
	}
	lastReceipt := afterEdit.CommandResults[len(afterEdit.CommandResults)-1]
	if lastReceipt.Kind != "goal" || lastReceipt.Status != "completed" {
		t.Fatalf("unexpected edit receipt: %+v", lastReceipt)
	}

	// 3) POST /messages "/goal resume" -> model completes goal -> Goal completed receipt.
	mode.Store(1)
	request("POST", "/api/chats/"+chat.ID+"/messages", `{"message":"/goal resume"}`, 202, nil)
	var afterResume chatmodel.Session
	for {
		afterResume = waitIdle()
		if len(afterResume.CommandResults) > len(afterEdit.CommandResults) {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("resume completion receipt did not appear")
		case <-time.After(30 * time.Millisecond):
		}
	}
	finalReceipt := afterResume.CommandResults[len(afterResume.CommandResults)-1]
	if afterResume.Status != chatmodel.StatusCompleted || finalReceipt.Kind != "goal" || finalReceipt.Message != "Goal completed." {
		t.Fatalf("expected completed chat with Goal completed receipt, got status=%s receipt=%+v", afterResume.Status, finalReceipt)
	}
	t.Log("real pinned rc.3 full HTTP /goal workflow verified: discovery(goal) -> create -> Stop pause -> paused edit without model/turn -> resume complete")
}
