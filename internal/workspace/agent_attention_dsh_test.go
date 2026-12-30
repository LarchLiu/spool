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

func TestAttentionInstalledDSHResumesAfterBridgeRelease(t *testing.T) {
	binary := strings.TrimSpace(os.Getenv("SPOOL_DSH_TEST_BIN"))
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN to run the isolated native DSH Attention flow")
	}
	for _, server := range []string{localAgentServer, "remote"} {
		t.Run(server, func(t *testing.T) {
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
			var calls atomic.Int32
			var app *App
			var attentionID atomic.Value
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				defer req.Body.Close()
				var payload struct {
					Tools []struct {
						Name string `json:"name"`
					} `json:"tools"`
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
				if execute == "" {
					http.Error(w, "Attention bridge is not mounted", 500)
					return
				}
				n := calls.Add(1)
				kind, stop, content := "text", "end_turn", "Waiting for the user"
				var arguments []byte
				if n == 1 || n == 3 {
					kind, stop = "tool_use", "tool_use"
					code := `return await api.call("attention.ask", {request_id:"dsh-attention-question",question:"Which existing result should I keep?",recipient:"user_required",wait:true});`
					if n == 3 {
						id, _ := attentionID.Load().(string)
						var body string
						if app.store.db.QueryRow(`SELECT body FROM agent_attentions WHERE id=?`, id).Scan(&body) != nil {
							http.Error(w, "question is unavailable", 500)
							return
						}
						var item agentAttention
						if json.Unmarshal([]byte(body), &item) != nil {
							http.Error(w, "invalid question", 500)
							return
						}
						args, _ := json.Marshal(agentAttentionAckInput{agentAttentionTarget: agentAttentionTarget{ID: item.ID, TaskID: item.TaskID, TurnID: item.TurnID}, AnswerRevision: 1})
						code = `return await api.call("attention.ack", ` + string(args) + `);`
					}
					arguments, _ = json.Marshal(map[string]string{"code": code})
				}
				if n == 4 {
					content = "Attention was processed in the original task"
				}
				w.Header().Set("Content-Type", "text/event-stream")
				frame := func(event string, value any) {
					data, _ := json.Marshal(value)
					fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
				}
				frame("message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": fmt.Sprintf("attention-%d", n), "type": "message", "role": "assistant", "model": "deepseek-flash", "content": []any{}, "stop_reason": nil, "usage": map[string]any{"input_tokens": 1, "output_tokens": 0}}})
				block := map[string]any{"type": kind, "text": ""}
				delta := map[string]any{"type": "text_delta", "text": content}
				if kind == "tool_use" {
					block = map[string]any{"type": kind, "id": fmt.Sprintf("attention-call-%d", n), "name": execute, "input": map[string]any{}}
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
			runner := agent.NewRunner(newTestRunner(t), nil)
			runner.ConfigureDSH(binary, "")
			runner.ConfigureDSHMCPBridge(true)
			var m federationCodeModeFixture
			var worker *App
			if server == localAgentServer {
				m = newLocalDelegationCapabilityFixture(t, runner)
				m.peer, worker = localAgentServer, m.a
			} else {
				f := remoteFixtureForTest(t, runner)
				m, worker = newFederationCodeModeFixture(t, f), f.b
			}
			m.direct = true
			app = m.a
			enableFederationDSH(t, worker)
			setDSHChildBridge(worker, true)
			var task remoteAgentMCPTask
			if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{"server": m.peer, "project": m.project, "agent": chatmodel.BackendDSH, "message": "Ask the user, then continue within the existing scope", "request_id": chatmodel.NewID()}, allowFederationCodeMode).data(t), &task); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			var item agentAttention
			for {
				var body string
				if app.store.db.QueryRow(`SELECT body FROM agent_attentions WHERE task_id=? AND turn_id=?`, task.ID, task.TurnID).Scan(&body) == nil {
					json.Unmarshal([]byte(body), &item)
				}
				state := runner.DSHSnapshot(task.Conversation)
				if item.ID != "" && state != nil && state.Status == "ready" {
					status, err := runner.DSHSessionMCPStatus(ctx, state.NativeSessionID)
					if err == nil && len(status.Servers) == 0 {
						break
					}
				}
				select {
				case <-ctx.Done():
					t.Fatalf("DSH did not release its bridge while waiting: calls=%d state=%+v item=%+v", calls.Load(), state, item)
				case <-time.After(10 * time.Millisecond):
				}
			}
			attentionID.Store(item.ID)
			before := runner.DSHSnapshot(task.Conversation)
			turn, ok := worker.store.runtimeTurn(task.Conversation)
			if !ok || turn.ID != task.TurnID || turn.Status != chatmodel.StatusRunning {
				t.Fatalf("native completion ended the waiting application turn: %+v", turn)
			}
			if _, err := app.respondAgentAttention(ctx, m.identity, m.origin, nil, agentAttentionRespond{Server: m.peer, agentAttentionTarget: agentAttentionTarget{ID: item.ID, TaskID: item.TaskID, TurnID: item.TurnID}, Text: "Keep the existing result"}); err != nil {
				t.Fatal(err)
			}
			waitAttentionExecutions(t, worker)
			stored := storedAttention(t, app, item.ID)
			after := runner.DSHSnapshot(task.Conversation)
			if stored.State != attentionAcked || stored.Answer == nil || stored.Answer.ProcessedAt == 0 || stored.SystemResumes != 1 || calls.Load() != 4 || after == nil || after.NativeSessionID != before.NativeSessionID {
				t.Fatalf("native DSH did not consume the answer in the same session: calls=%d item=%+v before=%+v after=%+v", calls.Load(), stored, before, after)
			}
		})
	}
}
