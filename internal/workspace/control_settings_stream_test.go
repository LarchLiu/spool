package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func readControlSettingsFrame(t *testing.T, stream *streamRecorder) (string, chatmodel.Session, map[string]json.RawMessage) {
	t.Helper()
	select {
	case chunk := <-stream.writes:
		frame := string(chunk)
		event, _, _ := strings.Cut(strings.TrimPrefix(frame, "event: "), "\n")
		_, data, _ := strings.Cut(frame, "data: ")
		var chat chatmodel.Session
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(strings.TrimSpace(data)), &chat); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(data)), &fields); err != nil {
			t.Fatal(err)
		}
		return event, chat, fields
	case <-time.After(5 * time.Second):
		t.Fatal("missing control settings SSE frame")
		return "", chatmodel.Session{}, nil
	}
}

func TestChatMetadataIncludesExplicitEmptyControlSettings(t *testing.T) {
	t.Parallel()
	body, err := json.Marshal(sessionMetadata(chatmodel.Session{ID: "empty", Backend: chatmodel.BackendClaude}))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"model", "reasoning_effort", "permission_mode"} {
		if string(fields[key]) != `""` {
			t.Fatalf("%s must explicitly clear old client settings: %s", key, body)
		}
	}
	if string(fields["backend"]) != `"claude"` {
		t.Fatalf("metadata lost backend: %s", body)
	}
}

func TestQueuedNativeControlSettingsStreamWithoutTurnsAndSurviveReconnect(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"/plan", "/model new-model"} {
		t.Run(command, func(t *testing.T) {
			a, s, _, _, chat, runner := nativeCommandFixture(t, chatmodel.BackendClaude)
			runner.commands = append(runner.commands, chatmodel.SlashCommand{Name: "model", Kind: "control"})
			if _, err := s.db.Exec(`UPDATE sessions SET model='old-model',reasoning_effort='high',permission_mode='acceptEdits' WHERE id=?`, chat.ID); err != nil {
				t.Fatal(err)
			}
			cookie, csrf := loginRequest(t, a, "alice")
			wantModel, wantPermission := "", "plan"
			if command != "/plan" {
				wantModel, wantPermission = "new-model", "acceptEdits"
			}
			for connection := range 2 {
				ctx, cancel := context.WithCancel(t.Context())
				request := localRequest(http.MethodGet, "/api/chats/"+chat.ID+"/events", nil).WithContext(ctx)
				request.AddCookie(cookie)
				stream := newStreamRecorder()
				done := make(chan struct{})
				go func() { defer close(done); a.ServeHTTP(stream, request) }()
				func() {
					defer func() { cancel(); <-done }()
					event, value, fields := readControlSettingsFrame(t, stream)
					if event != "snapshot" || len(value.Turns) != 0 || len(value.Transcript.Parts) != 0 {
						t.Fatalf("empty chat initialization invented history: %s %+v", event, value)
					}
					if connection == 0 {
						if value.Model != "old-model" || value.ReasoningEffort != "high" || value.PermissionMode != "acceptEdits" {
							t.Fatalf("initial control settings lost: %+v", value)
						}
						body, _ := json.Marshal(map[string]string{"message": command, "delivery": "queue", "permission_mode": "acceptEdits", "client_message_id": "settings-control"})
						if response := apiRequest(a, http.MethodPost, "/api/chats/"+chat.ID+"/messages", string(body), cookie, csrf); response.Code != 202 {
							t.Fatalf("queued control: %d %s", response.Code, response.Body.String())
						}
						// 队列状态也会唤醒空聊天流，但不能生成虚假的回合。
						for range 5 {
							event, value, fields = readControlSettingsFrame(t, stream)
							if event != "metadata" && event != "ping" {
								t.Fatalf("native control created a turn: %s %+v", event, value)
							}
							if len(value.CommandResults) != 0 {
								break
							}
						}
						for _, key := range []string{"backend", "model", "reasoning_effort", "permission_mode"} {
							if _, present := fields[key]; !present {
								t.Fatalf("control metadata omitted %s: %+v", key, fields)
							}
						}
					}
					if value.Model != wantModel || value.ReasoningEffort != "" || value.PermissionMode != wantPermission || value.Backend != chatmodel.BackendClaude || len(value.CommandResults) != 1 || len(value.Turns) != 0 || len(value.Transcript.Parts) != 0 {
						t.Fatalf("control settings lost or invented history on connection %d: %+v", connection, value)
					}
					if connection == 0 && string(fields["reasoning_effort"]) != `""` {
						t.Fatalf("metadata did not clear effort: %+v", fields)
					}
				}()
			}
		})
	}
}
