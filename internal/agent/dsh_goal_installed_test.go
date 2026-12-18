package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

// Real pinned rc.3, private home and loopback model. Direct goal-domain calls
// below set up native states; they are deliberately not public Spool routes.
func TestDSHInstalledGoalControls(t *testing.T) {
	binary := os.Getenv("SPOOL_DSH_TEST_BIN")
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for isolated installed goal verification")
	}
	root := t.TempDir()
	for _, name := range []string{"home", "dsh", "xdg", "workspace"} {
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
	var calls atomic.Int32
	modelStarted := make(chan struct{}, 1)
	allowModel := make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer req.Body.Close()
		var payload map[string]json.RawMessage
		if json.NewDecoder(req.Body).Decode(&payload) != nil || len(payload["messages"]) == 0 {
			http.Error(w, "invalid model request", 400)
			return
		}
		calls.Add(1)
		select {
		case modelStarted <- struct{}{}:
		default:
		}
		select {
		case <-allowModel:
		case <-req.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		frames := []struct {
			event string
			value any
		}{
			{"message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": "goal-fixture-message", "type": "message", "role": "assistant", "model": "deepseek-flash", "content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 1, "output_tokens": 0}}}},
			{"content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}}},
			{"content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": "Fixture round completed."}}},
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
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: filepath.Join(root, "workspace")}
	state, err := r.Prepare(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.NativeSessionID = state.NativeSessionID
	commands, ready, err := r.Commands(ctx, q)
	if err != nil || !ready {
		t.Fatal(ready, err)
	}
	goalCommand, found := chatmodel.FindSlashCommand(commands, "goal")
	if !found || goalCommand.ArgumentPolicy != "goal_control" || goalCommand.ExecutionMode != "operation" {
		t.Fatal("real producer unavailable", commands)
	}
	for _, line := range []string{"/goal", "/goal clear"} {
		result, err := r.Goal(ctx, q, line, nil)
		if err != nil || result.Status != "completed" {
			t.Fatalf("%s result=%+v err=%v", line, result, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("short control called a model")
	}
	// Verify the actual slash producer in a second private session. These raw
	// test calls are not exposed by Spool: the model remains blocked locally
	// until the fixture explicitly pauses/cancels it.
	other := q
	other.ChatID, other.NativeSessionID = chatmodel.NewID(), ""
	otherState, err := r.Prepare(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	other.NativeSessionID = otherState.NativeSessionID
	nativeControl := func(line string) {
		t.Helper()
		var receipt struct {
			CommandID string                 `json:"commandId"`
			Result    dshNativeCommandResult `json:"result"`
		}
		if err := r.host.client.call(ctx, "commands/execute", map[string]any{"agentId": other.NativeSessionID, "line": line, "submittedAttachments": []any{}}, &receipt); err != nil || receipt.Result.Kind != "success" {
			t.Fatalf("native %s result=%+v err=%v", line, receipt, err)
		}
	}
	nativeControl("/goal Isolated real producer objective")
	select {
	case <-modelStarted:
	case <-ctx.Done():
		t.Fatal("slash create did not start model work", ctx.Err())
	}
	nativeGoal, err := dshReadGoal(ctx, r.host.client, other.NativeSessionID)
	if err != nil || nativeGoal == nil || nativeGoal.MaxGoalRounds != 256 || nativeGoal.Activation != "armed" {
		t.Fatal("slash default budget/activation", nativeGoal, err)
	}
	nativeControl("/goal edit Replacement objective")
	nativeControl("/goal pause")
	if err := dshWaitIdle(ctx, r.host.client, other.NativeSessionID, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	nativeControl("/goal edit Paused replacement objective")
	nativeGoal, err = dshReadGoal(ctx, r.host.client, other.NativeSessionID)
	if err != nil || nativeGoal.Phase != "paused" || nativeGoal.Activation != "disarmed" || nativeGoal.Objective != "Paused replacement objective" {
		t.Fatal("paused edit changed activation", nativeGoal, err)
	}
	nativeControl("/goal resume")
	select {
	case <-modelStarted:
	case <-ctx.Done():
		t.Fatal("slash resume did not start model work", ctx.Err())
	}
	nativeControl("/goal clear")
	// Clear disarms future rounds but does not cancel this model request. The
	// handler success cannot be treated as completion of owned model work.
	var clearedState dshSessionState
	if err := r.host.client.call(ctx, "session/state", dshArgs(map[string]any{"sessionId": other.NativeSessionID}), &clearedState); err != nil || !clearedState.Running {
		t.Fatal("fixture did not demonstrate clear while model still runs", clearedState, err)
	}
	if err := r.host.client.call(ctx, "session/cancel", dshArgs(map[string]any{"sessionId": other.NativeSessionID}), nil); err != nil {
		t.Fatal(err)
	}
	if err := dshWaitIdle(ctx, r.host.client, other.NativeSessionID, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if own, err := dshReadGoal(ctx, r.host.client, q.NativeSessionID); err != nil || own != nil {
		t.Fatal("second session goal leaked to first", own, err)
	}
	beforeRoundCalls := calls.Load()
	// Seed an armed native goal with the real domain API and prove handler
	// completion precedes the model work. The Spool grammar must reject it.
	if _, err := r.Goal(ctx, q, "/goal unsafe automatic objective", nil); err == nil {
		t.Fatal("public create was admitted")
	}
	var created struct {
		Ref struct {
			ID       string `json:"id"`
			Revision int64  `json:"revision"`
		} `json:"ref"`
	}
	if err := r.host.client.call(ctx, "goals/create", map[string]any{"agentId": q.NativeSessionID, "request": map[string]any{"objective": "Isolated loopback goal fixture", "maxGoalRounds": 1}}, &created); err != nil {
		t.Fatal(err)
	}
	select {
	case <-modelStarted:
	case <-ctx.Done():
		t.Fatal("real native driver did not start", ctx.Err())
	}
	live, err := dshReadGoal(ctx, r.host.client, q.NativeSessionID)
	if err != nil || live == nil || live.MaxGoalRounds != 1 || live.Activation != "armed" {
		t.Fatal(live, err)
	}
	close(allowModel)
	// A plain assistant reply does not complete a goal. The one-round budget
	// must be consumed and reported as a durable round-limit blocker.
	for {
		live, err = dshReadGoal(ctx, r.host.client, q.NativeSessionID)
		if err != nil {
			t.Fatal(err)
		}
		if live != nil && live.Phase == "blocked" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("round budget did not settle", ctx.Err())
		case <-time.After(30 * time.Millisecond):
		}
	}
	if live.BlockedReason == nil || live.BlockedReason.Code != "round-limit" || *live.RoundsStarted != 1 || live.Activation != "disarmed" || calls.Load() != beforeRoundCalls+1 {
		t.Fatal("unexpected budget state", live, calls.Load())
	}
	if err := dshWaitIdle(ctx, r.host.client, q.NativeSessionID, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	result, err := r.Goal(ctx, q, "/goal", nil)
	if err != nil || result.Status != "completed" {
		t.Fatal(result, err)
	}
	result, err = r.Goal(ctx, q, "/goal clear", nil)
	if err != nil || result.Status != "completed" {
		t.Fatal(result, err)
	}
	// Pause is tested on an active goal with no remaining model authority by
	// creating then pausing synchronously before the driver checkpoint.
	if err := r.host.client.call(ctx, "goals/create", map[string]any{"agentId": q.NativeSessionID, "request": map[string]any{"objective": "Pause fixture", "maxGoalRounds": 1}}, &created); err != nil {
		t.Fatal(err)
	}
	if err := r.host.client.call(ctx, "goals/pause", map[string]any{"agentId": q.NativeSessionID, "ref": created.Ref}, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.host.client.call(ctx, "session/cancel", dshArgs(map[string]any{"sessionId": q.NativeSessionID}), nil); err != nil {
		t.Fatal(err)
	}
	if err := dshWaitIdle(ctx, r.host.client, q.NativeSessionID, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	result, err = r.Goal(ctx, q, "/goal", nil)
	if err != nil || result.Status != "completed" {
		t.Fatal(result, err)
	}
	after, err := dshReadGoal(ctx, r.host.client, q.NativeSessionID)
	if err != nil || after == nil || after.Phase != "paused" || after.Activation != "disarmed" {
		t.Fatal(after, err)
	}
	t.Log("real rc.3 slash create/edit/pause/resume/clear and default 256-round cap verified; clear returned while a model request still ran; one-round budget blocked; pause/cancel and shared-Host chat isolation verified; public create/edit/resume remain gated")
}
