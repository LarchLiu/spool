package agent

import (
	"encoding/json"
	"testing"

	"spool/internal/builtinskills"
	chatmodel "spool/internal/model"
)

func TestDSHWikiNativeProjectionDoesNotUnwrapUserJSON(t *testing.T) {
	const body = `{"question":"literal JSON question","snapshot":{"documents":[{"content":"reference facts"}]}}`
	user, err := json.Marshal(map[string]any{
		"id": "native-local-input", "role": "user",
		"source":  map[string]string{"kind": "user", "rpcId": "spool-" + chatmodel.NewID()},
		"content": []map[string]string{{"type": "text", "text": body}},
	})
	if err != nil {
		t.Fatal(err)
	}
	turns, parts, err := projectDSHHistory("native-session", []dshRecord{
		dshTestRecord(0, "turn/start", `{"turn":0}`),
		dshTestRecord(1, "user/message", string(user)),
		dshTestRecord(2, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`),
	})
	if err != nil || len(turns) != 1 || len(parts) != 1 || parts[0].Text != body || turns[0].Prompt != body {
		t.Fatalf("native-local JSON was reinterpreted without host Wiki identity: turns=%+v parts=%+v err=%v", turns, parts, err)
	}
}

func TestDSHWikiBuiltinUsesPromptAndKeepsOriginalHistory(t *testing.T) {
	for _, command := range []string{"/wiki create", "/wiki update", "/wiki revise 调整说明", "/wiki regenerate", "/wiki ask 权限如何生效？", "/wiki assess 调整权限"} {
		t.Run(command, func(t *testing.T) {
			f := newDSHFixture(t)
			// 基础夹具的无附件 echo 固定为 hello；这里投影真正提交的文本。
			f.promptRecords = func(id string, start int64, requestID string) []dshRecord {
				f.mu.Lock()
				raw := append(json.RawMessage(nil), f.args[len(f.args)-1]["request"]...)
				f.mu.Unlock()
				var request struct {
					Content json.RawMessage `json:"content"`
				}
				if err := json.Unmarshal(raw, &request); err != nil {
					t.Error(err)
				}
				user, _ := json.Marshal(map[string]any{"id": "wiki-input", "role": "user", "source": map[string]any{"kind": "user", "rpcId": requestID}, "content": request.Content})
				return []dshRecord{
					dshTestRecord(start, "turn/start", `{"turn":0}`),
					dshTestRecord(start+1, "user/message", string(user)),
					dshTestRecord(start+2, "assistant/message", `{"turn":0,"step":0,"message":{"id":"wiki-answer","role":"assistant","content":[{"type":"text","text":"done"}]}}`),
					dshTestRecord(start+3, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`),
				}
			}
			r := f.runner(t)
			q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, Prompt: command}
			result, err := r.Run(t.Context(), q, func(AgentEvent) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			expected, err := builtinskills.Expand(command)
			if err != nil {
				t.Fatal(err)
			}
			f.mu.Lock()
			var actual string
			for i, method := range f.requests {
				if method == "commands/execute" {
					t.Fatal("Spool Wiki was sent to a native command")
				}
				if method != "session/prompt" {
					continue
				}
				var request struct {
					Content []struct{ Type, Text string } `json:"content"`
				}
				if err := json.Unmarshal(f.args[i]["request"], &request); err != nil {
					t.Fatal(err)
				}
				for _, item := range request.Content {
					if item.Type == "text" {
						actual += item.Text
					}
				}
			}
			f.mu.Unlock()
			if actual != expected {
				t.Fatalf("Wiki guide was not expanded: got %d bytes, want %d", len(actual), len(expected))
			}
			history, err := r.History(t.Context(), result.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, part := range history.Parts {
				if part.Role == "user" {
					found = true
					if part.Text != command {
						t.Fatalf("bundled guide leaked into display: %q", part.Text)
					}
				}
			}
			if !found {
				t.Fatal("missing original Wiki command in native history")
			}
		})
	}
}
