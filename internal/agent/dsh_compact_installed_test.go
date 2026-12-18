package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

// 使用真实 rc.3 Host 和 run 内 loopback 模型，不访问真实 provider/session。
func TestDSHInstalledCompact(t *testing.T) {
	binary := os.Getenv("SPOOL_DSH_TEST_BIN")
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for isolated installed compaction")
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
	var phase, calls, compactCalls atomic.Int32
	cancelStarted := make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		defer request.Body.Close()
		var payload map[string]json.RawMessage
		if json.NewDecoder(request.Body).Decode(&payload) != nil || len(payload["messages"]) == 0 {
			http.Error(w, "invalid model request", 400)
			return
		}
		calls.Add(1)
		text := "local fixture reply"
		switch phase.Load() {
		case 1:
			compactCalls.Add(1)
			// 真实 blocking RPC 超过旧的默认 30 秒仍应完成。
			select {
			case <-time.After(31 * time.Second):
			case <-request.Context().Done():
				return
			}
			text = "Summary of the isolated fixture discussion."
		case 2:
			if compactCalls.Add(1) == 2 {
				close(cancelStarted)
			}
			<-request.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		frames := []struct {
			event string
			value any
		}{
			{"message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": "fixture-message", "type": "message", "role": "assistant", "model": "deepseek-flash", "content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 1, "output_tokens": 0}}}},
			{"content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}}},
			{"content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": text}}},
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
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: filepath.Join(root, "workspace")}
	state, err := r.Prepare(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.NativeSessionID = state.NativeSessionID
	empty, err := r.Compact(ctx, q, "/compact", nil)
	if err != nil || empty.Status != "completed" || empty.Text != "No compactable history yet." || calls.Load() != 0 {
		t.Fatalf("empty compact=%+v err=%v calls=%d", empty, err, calls.Load())
	}
	for i := 0; i < 2; i++ {
		turn := q
		turn.TurnID = chatmodel.NewID()
		turn.Prompt = fmt.Sprintf("Isolated fixture discussion %d", i)
		if _, err := r.Run(ctx, turn, nil); err != nil {
			t.Fatal(err)
		}
	}
	before, err := r.History(ctx, q.NativeSessionID)
	if err != nil {
		t.Fatal(err)
	}
	phase.Store(1)
	started := time.Now()
	result, err := r.Compact(ctx, q, "/compact", nil)
	if err != nil || result.Status != "completed" || result.HistoryStatus != "confirmed" || compactCalls.Load() != 1 || time.Since(started) < 30*time.Second {
		t.Fatalf("real compact=%+v err=%v compactCalls=%d", result, err, compactCalls.Load())
	}
	after, err := r.History(ctx, q.NativeSessionID)
	if err != nil || after.Version == before.Version || len(after.Parts) >= len(before.Parts) {
		t.Fatalf("history not replaced: before=%d after=%d err=%v", len(before.Parts), len(after.Parts), err)
	}
	phase.Store(0)
	turn := q
	turn.TurnID = chatmodel.NewID()
	turn.Prompt = "Fresh fixture discussion after compaction"
	if _, err := r.Run(ctx, turn, nil); err != nil {
		t.Fatal(err)
	}
	phase.Store(2)
	stopCtx, stop := context.WithCancel(ctx)
	finished := make(chan DSHCommandResult, 1)
	go func() { value, _ := r.Compact(stopCtx, q, "/compact", nil); finished <- value }()
	select {
	case <-cancelStarted:
	case <-time.After(10 * time.Second):
		stop()
		t.Fatal("summary model did not start")
	}
	stop()
	select {
	case stopped := <-finished:
		if stopped.Status != "unknown" && stopped.Status != "stopped" {
			t.Fatalf("cancel result=%+v", stopped)
		}
		if stopped.HistoryStatus != "confirmed" || stopped.AgentState == nil || stopped.AgentState.Cleanup != "" {
			t.Fatalf("maintenance did not converge: %+v", stopped)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("real maintenance cancellation did not finish")
	}
	if compactCalls.Load() != 2 {
		t.Fatal("summary command was retried", compactCalls.Load())
	}
	persisted, err := r.History(ctx, q.NativeSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := NewDSHRunner()
	reopened.ConfigureDSH(binary, "")
	defer reopened.Close()
	fresh, err := reopened.History(ctx, q.NativeSessionID)
	if err != nil || !reflect.DeepEqual(fresh.Parts, persisted.Parts) {
		t.Fatalf("flushed native history did not reopen: fresh=%+v expectedVersion=%s err=%v", fresh, persisted.Version, err)
	}
	t.Logf("real rc.3 compact completed after %.1fs; model requests=%d; cancelled maintenance and reopened native history", time.Since(started).Seconds(), calls.Load())
}
