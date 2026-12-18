package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

// The installed rc.3 Host sees only this run's home and a loopback model.
func TestDSHInstalledSteer(t *testing.T) {
	binary := os.Getenv("SPOOL_DSH_TEST_BIN")
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for isolated installed steering")
	}
	root := t.TempDir()
	for _, name := range []string{"home", "dsh", "xdg", "workspace"} {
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
	firstStarted, releaseFirst := make(chan struct{}), make(chan struct{})
	stopStarted := make(chan struct{}, 1)
	var release sync.Once
	defer release.Do(func() { close(releaseFirst) })
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		defer request.Body.Close()
		var payload map[string]json.RawMessage
		if json.NewDecoder(request.Body).Decode(&payload) != nil || len(payload["messages"]) == 0 {
			http.Error(w, "invalid model request", 400)
			return
		}
		if calls.Add(1) == 1 {
			close(firstStarted)
			select {
			case <-releaseFirst:
			case <-request.Context().Done():
				return
			}
		}
		if strings.Contains(string(payload["messages"]), "stop-root-fixture") {
			select {
			case stopStarted <- struct{}{}:
			default:
			}
			<-request.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		frames := []struct {
			event string
			value any
		}{
			{"message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": "fixture", "type": "message", "role": "assistant", "model": "deepseek-flash", "content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 1, "output_tokens": 0}}}},
			{"content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}}},
			{"content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": "local steer fixture reply"}}},
			{"content_block_stop", map[string]any{"type": "content_block_stop", "index": 0}},
			{"message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 3}}},
			{"message_stop", map[string]any{"type": "message_stop"}},
		}
		for _, frame := range frames {
			data, _ := json.Marshal(frame.value)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", frame.event, data)
		}
	}))
	defer provider.Close()
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")
	r := NewDSHRunner()
	r.ConfigureDSH(binary, "")
	defer r.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	q := AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: filepath.Join(root, "workspace"), Prompt: "root-fixture"}
	done := make(chan dshSteerRunResult, 1)
	events := make(chan AgentEvent, 200)
	go func() {
		result, err := r.Run(ctx, q, func(e AgentEvent) error { events <- e; return nil })
		done <- dshSteerRunResult{result, err}
	}()
	select {
	case <-firstStarted:
	case value := <-done:
		t.Fatalf("run ended before model: %v", value.err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	ids := []string{NewSteerID(), NewSteerID()}
	for _, id := range ids {
		if err := r.Steer(ctx, SteerRequest{ID: id, ChatID: q.ChatID, TurnID: q.TurnID, Prompt: "same-steer-fixture"}); !errors.Is(err, ErrSteerPending) {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.mu.Lock()
		active := r.chats[q.ChatID].run
		admitted := active != nil && active.inputs["spool-steer-"+ids[0]].native != "" && active.inputs["spool-steer-"+ids[1]].native != ""
		r.mu.Unlock()
		if admitted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("real native queue admission missing")
		}
		time.Sleep(10 * time.Millisecond)
	}
	release.Do(func() { close(releaseFirst) })
	var value dshSteerRunResult
	select {
	case value = <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if value.err != nil || value.result.Steered != 2 || value.result.AgentState.Cleanup != "" {
		t.Fatalf("real steering result=%+v err=%v", value.result, value.err)
	}
	q.NativeSessionID = value.result.SessionID
	history, err := r.History(ctx, q.NativeSessionID)
	if err != nil {
		t.Fatal(err)
	}
	native := map[string]string{}
	for _, part := range history.Parts {
		if part.Role == "user" && part.Text == "same-steer-fixture" {
			native[part.InputID] = part.NativeInputID
		}
	}
	if len(native) != 2 || native[ids[0]] == "" || native[ids[0]] == native[ids[1]] {
		t.Fatalf("real same-text inputs merged/lost identity: %v", native)
	}
	t.Logf("rc.3 native steering consumed=%d model_calls=%d native_turn=%s", value.result.Steered, calls.Load(), value.result.TurnID)
	q.TurnID = chatmodel.NewID()
	q.Prompt = "stop-root-fixture"
	go func() { result, err := r.Run(ctx, q, nil); done <- dshSteerRunResult{result, err} }()
	select {
	case <-stopStarted:
	case value := <-done:
		t.Fatalf("stop run ended before model: %v", value.err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	id := NewSteerID()
	if err := r.Steer(ctx, SteerRequest{ID: id, ChatID: q.ChatID, TurnID: q.TurnID, Prompt: "must-not-run-after-stop"}); !errors.Is(err, ErrSteerPending) {
		t.Fatal(err)
	}
	if err := r.StopAndWait(ctx, q.ChatID); err != nil {
		t.Fatal(err)
	}
	select {
	case value = <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if !errors.Is(value.err, context.Canceled) || value.result.AgentState.Cleanup != "" {
		t.Fatalf("real Stop=%+v err=%v", value.result, value.err)
	}
	r.mu.Lock()
	c := r.host.client
	r.mu.Unlock()
	var state dshSessionState
	if err := c.call(ctx, "session/state", dshArgs(map[string]any{"sessionId": q.NativeSessionID}), &state); err != nil || state.Running || dshQueueHasWork(state.Queue) || len(state.PendingInput) != 0 {
		t.Fatalf("real Stop retained work: %+v err=%v", state, err)
	}
}
