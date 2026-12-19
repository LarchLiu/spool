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
	if !found || goalCommand.ArgumentPolicy != dshArgPolicyGoal || goalCommand.ExecutionMode != "operation" {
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
	t.Log("real rc.3 slash create/edit/pause/resume/clear and default 256-round cap verified; clear returned while a model request still ran; one-round budget blocked; pause/cancel and shared-Host chat isolation verified")
}

func writeAnthropicSSE(w http.ResponseWriter, id string, blocks []map[string]any, stopReason string) {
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
			emit("content_block_start", map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]any{
				"type": "text", "text": "",
			}})
			emit("content_block_delta", map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{
				"type": "text_delta", "text": block["text"],
			}})
		}
		emit("content_block_stop", map[string]any{"type": "content_block_stop", "index": i})
	}
	emit("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stopReason, "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 4}})
	emit("message_stop", map[string]any{"type": "message_stop"})
}

func TestDSHInstalledGoalWorkLifecycle(t *testing.T) {
	binary := os.Getenv("SPOOL_DSH_TEST_BIN")
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for isolated installed goal work verification")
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

	type modelMode int
	const (
		modeMultiRoundComplete modelMode = iota
		modeHoldUntilCancelled
		modeHoldThenCompleteAfterSteer
	)
	var mode atomic.Int32
	var modelCalls atomic.Int32
	holdStarted := make(chan struct{}, 4)
	releaseSteer := make(chan struct{})
	var latestGoalID atomic.Value
	var latestGoalRev atomic.Int64

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer req.Body.Close()
		var payload struct {
			Messages []json.RawMessage `json:"messages"`
		}
		if json.NewDecoder(req.Body).Decode(&payload) != nil || len(payload.Messages) == 0 {
			http.Error(w, "invalid model request", 400)
			return
		}
		call := modelCalls.Add(1)
		rawAll, _ := json.Marshal(payload.Messages)
		body := string(rawAll)

		switch modelMode(mode.Load()) {
		case modeMultiRoundComplete:
			switch call {
			case 1:
				writeAnthropicSSE(w, "msg-r1", []map[string]any{{"type": "text", "text": "Round 1 progress."}}, "end_turn")
			case 2:
				writeAnthropicSSE(w, "msg-r2-get", []map[string]any{{"type": "tool_use", "id": "tu-get-1", "name": "get_goal", "input": map[string]any{}}}, "tool_use")
			case 3:
				id, _ := latestGoalID.Load().(string)
				rev := latestGoalRev.Load()
				writeAnthropicSSE(w, "msg-r2-complete", []map[string]any{{"type": "tool_use", "id": "tu-upd-1", "name": "update_goal", "input": map[string]any{"goal_id": id, "revision": rev, "action": "complete"}}}, "tool_use")
			default:
				writeAnthropicSSE(w, "msg-r2-done", []map[string]any{{"type": "text", "text": "Goal finished across 2 rounds."}}, "end_turn")
			}
		case modeHoldUntilCancelled:
			select {
			case holdStarted <- struct{}{}:
			default:
			}
			<-req.Context().Done()
		case modeHoldThenCompleteAfterSteer:
			if !strings.Contains(body, "mid-turn steer note") {
				select {
				case holdStarted <- struct{}{}:
				default:
				}
				select {
				case <-releaseSteer:
				case <-req.Context().Done():
					return
				}
				writeAnthropicSSE(w, "msg-res-1", []map[string]any{{"type": "text", "text": "Waiting for steer."}}, "end_turn")
				return
			}
			if strings.Contains(body, "<goal_complete>") || strings.Contains(body, "tu-upd-2") {
				writeAnthropicSSE(w, "msg-res-done", []map[string]any{{"type": "text", "text": "Resumed goal completed with steer."}}, "end_turn")
				return
			}
			id, _ := latestGoalID.Load().(string)
			rev := latestGoalRev.Load()
			writeAnthropicSSE(w, "msg-res-complete", []map[string]any{{"type": "tool_use", "id": "tu-upd-2", "name": "update_goal", "input": map[string]any{"goal_id": id, "revision": rev, "action": "complete"}}}, "tool_use")
		}
	}))
	defer provider.Close()
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")

	r := NewDSHRunner()
	r.ConfigureDSH(binary, "")
	defer r.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: filepath.Join(root, "workspace")}
	state, err := r.Prepare(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.NativeSessionID = state.NativeSessionID

	currentClient := func() *dshClient {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.host.client
	}
	client := currentClient()
	syncCtx, stopSync := context.WithCancel(ctx)
	syncDone := make(chan struct{})
	defer func() {
		stopSync()
		<-syncDone
	}()
	syncGoalRef := func() {
		defer close(syncDone)
		for i := 0; i < 100; i++ {
			if g, err := dshReadGoal(syncCtx, client, q.NativeSessionID); err == nil && g != nil {
				latestGoalID.Store(g.ID)
				latestGoalRev.Store(g.Revision)
				return
			}
			select {
			case <-syncCtx.Done():
				return
			case <-time.After(25 * time.Millisecond):
			}
		}
	}

	// 1) /goal <objective> drives 2 automatic rounds and finishes with complete notice.
	mode.Store(int32(modeMultiRoundComplete))
	qCreate := q
	qCreate.Prompt = "/goal Finish two-round task"
	go syncGoalRef()
	var streamed strings.Builder
	res, err := r.Run(ctx, qCreate, func(ev AgentEvent) error {
		if ev.Type == "delta" {
			streamed.WriteString(ev.Text)
		} else if ev.Type == "part" && ev.Part != nil && ev.Part.Kind == "text" {
			streamed.WriteString(ev.Part.Text)
		}
		return nil
	})
	stopSync()
	<-syncDone
	if err != nil {
		t.Fatalf("goal create run failed: %v", err)
	}
	if len(res.NativeTurnIDs) != 2 {
		t.Fatalf("expected 2 owned goal turns, got %+v", res.NativeTurnIDs)
	}
	if res.CommandResult == nil || res.CommandResult.Status != "completed" || res.CommandResult.Text != "Goal completed." {
		t.Fatalf("expected Goal completed notice, got %+v", res.CommandResult)
	}
	if !strings.Contains(streamed.String(), "Round 1 progress.") || !strings.Contains(streamed.String(), "Goal finished across 2 rounds.") {
		t.Fatalf("missing streamed output across rounds: %q", streamed.String())
	}
	afterCreate, err := dshReadGoal(ctx, currentClient(), q.NativeSessionID)
	if err != nil || afterCreate == nil || afterCreate.Phase != "complete" || afterCreate.Activation != "disarmed" {
		t.Fatalf("unexpected goal after create completion: %+v err=%v", afterCreate, err)
	}

	// 2) /goal edit on complete goal implicitly creates a new armed goal; Stop pauses & settles cleanly.
	mode.Store(int32(modeHoldUntilCancelled))
	runCtx, runCancel := context.WithCancel(ctx)
	qEditComplete := q
	qEditComplete.Prompt = "/goal edit Second objective from complete"
	stopDone := make(chan error, 1)
	go func() {
		_, runErr := r.Run(runCtx, qEditComplete, nil)
		stopDone <- runErr
	}()
	select {
	case <-holdStarted:
	case <-ctx.Done():
		t.Fatal("edit-on-complete did not start model round")
	}
	runCancel()
	select {
	case stopErr := <-stopDone:
		if !errors.Is(stopErr, context.Canceled) {
			t.Fatalf("expected canceled error on Stop, got %v", stopErr)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("goal Stop did not converge")
	}
	if snap := r.Snapshot(q.ChatID); snap == nil || snap.Cleanup != "" {
		t.Fatalf("goal Stop left unverified cleanup: %+v", snap)
	}
	afterStop, err := dshReadGoal(ctx, currentClient(), q.NativeSessionID)
	if err != nil || afterStop == nil || afterStop.ID == afterCreate.ID || afterStop.Phase != "paused" || afterStop.Activation != "disarmed" {
		t.Fatalf("expected new paused/disarmed goal after Stop, got %+v err=%v", afterStop, err)
	}

	// 3) /goal edit on paused goal updates objective without starting model work or native turns.
	callsBeforePausedEdit := modelCalls.Load()
	qPausedEdit := q
	qPausedEdit.Prompt = "/goal edit Revised while paused"
	editRes, err := r.Run(ctx, qPausedEdit, nil)
	if err != nil {
		t.Fatalf("paused edit failed: %v", err)
	}
	if modelCalls.Load() != callsBeforePausedEdit || len(editRes.NativeTurnIDs) != 0 || editRes.CommandResult == nil || editRes.CommandResult.Status != "completed" || editRes.CommandResult.HistoryStatus != "confirmed" {
		t.Fatalf("paused edit started model or missed receipt: calls=%d->%d res=%+v", callsBeforePausedEdit, modelCalls.Load(), editRes)
	}
	afterEdit, err := dshReadGoal(ctx, currentClient(), q.NativeSessionID)
	if err != nil || afterEdit == nil || afterEdit.Phase != "paused" || afterEdit.Activation != "disarmed" || afterEdit.Objective != "Revised while paused" {
		t.Fatalf("unexpected goal after paused edit: %+v err=%v", afterEdit, err)
	}

	// 4) /goal resume restarts the goal, accepts mid-turn Steer, and completes cleanly.
	latestGoalID.Store(afterEdit.ID)
	latestGoalRev.Store(afterEdit.Revision + 1)
	mode.Store(int32(modeHoldThenCompleteAfterSteer))
	qResume := q
	qResume.TurnID = chatmodel.NewID()
	qResume.Prompt = "/goal resume"
	type runOutcome struct {
		res AgentResult
		err error
	}
	resumeDone := make(chan runOutcome, 1)
	go func() {
		out, runErr := r.Run(ctx, qResume, nil)
		resumeDone <- runOutcome{out, runErr}
	}()
	select {
	case <-holdStarted:
	case <-ctx.Done():
		t.Fatal("resume did not start model round")
	}
	if current, err := dshReadGoal(ctx, currentClient(), q.NativeSessionID); err == nil && current != nil {
		latestGoalID.Store(current.ID)
		latestGoalRev.Store(current.Revision)
	}
	if err := r.Steer(ctx, SteerRequest{ID: NewSteerID(), ChatID: q.ChatID, TurnID: qResume.TurnID, Prompt: "mid-turn steer note"}); err != nil && !errors.Is(err, ErrSteerPending) {
		t.Fatalf("mid-turn steer during goal failed: %v", err)
	}
	// Give the async session/prompt steer RPC a moment to land before releasing round 1.
	time.Sleep(150 * time.Millisecond)
	close(releaseSteer)
	select {
	case out := <-resumeDone:
		if out.err != nil {
			t.Fatalf("goal resume failed: %v", out.err)
		}
		if out.res.Steered != 1 || len(out.res.NativeTurnIDs) < 1 || !strings.Contains(out.res.Text, "Resumed goal completed with steer.") {
			t.Fatalf("expected steer + resumed completion, got steered=%d turns=%+v text=%q", out.res.Steered, out.res.NativeTurnIDs, out.res.Text)
		}
		if out.res.CommandResult == nil || out.res.CommandResult.Text != "Goal completed." {
			t.Fatalf("expected Goal completed notice after resume, got %+v", out.res.CommandResult)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("goal resume did not finish")
	}
	afterResume, err := dshReadGoal(ctx, currentClient(), q.NativeSessionID)
	if err != nil || afterResume == nil || afterResume.Phase != "complete" || afterResume.Activation != "disarmed" {
		t.Fatalf("unexpected goal after resume: %+v err=%v", afterResume, err)
	}
	t.Log("real pinned rc.3 full /goal lifecycle verified: create multi-round auto-continuation + complete, edit-on-complete + Stop pause convergence, paused edit without model/turn, resume + mid-turn steering + complete")
}
