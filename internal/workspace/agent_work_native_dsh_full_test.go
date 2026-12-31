package workspace

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

func writeWorkDSHResponse(w http.ResponseWriter, n int32, execute, kind, stop, content string, arguments []byte) {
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
}

func TestWorkNativeInstalledDSHCompleteReworkAndAcceptance(t *testing.T) {
	binary := strings.TrimSpace(os.Getenv("SPOOL_DSH_TEST_BIN"))
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN to run the isolated native DSH complete work flow")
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
	var calls atomic.Int32
	var mu sync.Mutex
	var complete json.RawMessage
	runner := agent.NewRunner(newTestRunner(t), nil)
	runner.ConfigureDSH(binary, "")
	runner.ConfigureDSHMCPBridge(true)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer req.Body.Close()
		var payload struct {
			Tools    []struct{ Name string }
			System   json.RawMessage
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if json.NewDecoder(req.Body).Decode(&payload) != nil {
			http.Error(w, "invalid local model request", http.StatusBadRequest)
			return
		}
		n := calls.Add(1)
		if n > 24 {
			http.Error(w, "native fixture model budget exceeded", http.StatusInternalServerError)
			return
		}
		var execute string
		for _, tool := range payload.Tools {
			if strings.Contains(tool.Name, "spool_code_mode") && strings.HasSuffix(tool.Name, "execute") {
				execute = tool.Name
			}
		}
		var system, prompt, code string
		_ = json.Unmarshal(payload.System, &system)
		if !strings.HasPrefix(system, "Create a concise title") {
			for i := len(payload.Messages) - 1; i >= 0; i-- {
				message := payload.Messages[i]
				if message.Role != "user" {
					continue
				}
				var blocks []struct {
					Type, Text string
					Content    []struct{ Type, Text string }
					IsError    bool `json:"is_error"`
				}
				if json.Unmarshal(message.Content, &blocks) != nil {
					_ = json.Unmarshal(message.Content, &prompt)
					break
				}
				for _, block := range blocks {
					if block.Type == "text" {
						prompt += block.Text + "\n"
					}
					if block.Type != "tool_result" {
						continue
					}
					if block.IsError {
						http.Error(w, fmt.Sprintf("native MCP failed: %+v", block.Content), http.StatusInternalServerError)
						return
					}
					for _, item := range block.Content {
						var state map[string]json.RawMessage
						if json.Unmarshal([]byte(item.Text), &state) != nil || state["first"] == nil {
							continue
						}
						body := json.RawMessage(item.Text)
						switch {
						case state["late"] != nil:
							mu.Lock()
							complete = append(json.RawMessage(nil), body...)
							mu.Unlock()
						case state["task"] != nil:
							code = agentfixture.WorkAcceptanceFinishCode(body)
						default:
							code = agentfixture.WorkAcceptanceReworkCode(body)
						}
					}
				}
				break
			}
			if code == "" && prompt != "" {
				_, code, _ = agentfixture.WorkAcceptanceFixtureCode(prompt)
			}
		}
		kind, stop := "text", "end_turn"
		var arguments []byte
		if code != "" {
			if execute == "" {
				http.Error(w, "native MCP bridge missing", http.StatusInternalServerError)
				return
			}
			kind, stop = "tool_use", "tool_use"
			arguments, _ = json.Marshal(map[string]string{"code": code})
		}
		writeWorkDSHResponse(w, n, execute, kind, stop, "Exact artifact work flow", arguments)
	}))
	t.Cleanup(provider.Close)
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")
	app, identity, chat := workPendingNativeParent(t, runner, chatmodel.BackendDSH, binary)
	setDSHChildBridge(app, true)
	original, corrected := prepareWorkNativeCommits(t, app, chat)
	input := fmt.Sprintf("fixture-work-full agent=%s original=%s corrected=%s", chatmodel.BackendDSH, original, corrected)
	result := runWorkNativeFull(t, app, identity, chat, input)
	mu.Lock()
	data, err := json.Marshal(map[string]any{"operation": "work.acceptance-full", "result": complete})
	mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	// DSH 使用真实二进制；独立 Worker 身份由实际任务和原生会话核对，而非夹具 PID 日志。
	requireWorkNativeFull(t, app, identity, chat, result, data, false)
}
