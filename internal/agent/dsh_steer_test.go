package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

// Real transport, with acceptance and durable consumption driven separately.
type dshSteerFixture struct {
	f              *dshFixture
	mu             sync.Mutex
	queue          map[string][]dshMessage
	steers         chan string
	block, entered chan struct{}
	unknown        bool
	rejectRoot     bool
}

func newDSHSteerFixture(t *testing.T) *dshSteerFixture {
	f := newDSHFixture(t)
	m := &dshSteerFixture{f: f, queue: map[string][]dshMessage{}, steers: make(chan string, 20)}
	f.server.Config.Handler = http.HandlerFunc(m.serve)
	return m
}

func (m *dshSteerFixture) record(id, kind string, data any) {
	body, _ := json.Marshal(data)
	m.f.mu.Lock()
	seq := int64(len(m.f.records[id]))
	m.f.mu.Unlock()
	m.f.publish(id, []dshRecord{dshTestRecord(seq, kind, string(body))})
}

func (m *dshSteerFixture) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		m.f.serve(w, r)
		return
	}
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	var raw struct {
		RPCID   string `json:"rpcId"`
		Method  string `json:"method"`
		Payload struct {
			Args struct {
				Request struct {
					Session string            `json:"sessionId"`
					Request string            `json:"requestId"`
					Mode    string            `json:"mode"`
					Item    string            `json:"itemId"`
					Content []json.RawMessage `json:"content"`
				} `json:"request"`
			} `json:"args"`
		} `json:"payload"`
	}
	if json.Unmarshal(body, &raw) != nil {
		m.f.serve(w, r)
		return
	}
	q := raw.Payload.Args.Request
	id := q.Session
	var value any = map[string]any{"accepted": true}
	switch raw.Method {
	case "goals/get":
		value = map[string]any{"id": "goal", "revision": 1, "objective": "owned elsewhere", "phase": "active", "activation": "armed", "maxGoalRounds": 10, "roundsStarted": 0, "createdAt": 1, "updatedAt": 1}
	case "session/prompt":
		m.mu.Lock()
		if m.rejectRoot && q.Mode == "queue" {
			message := dshMessage{ID: "unseen-root", Role: "user", Content: q.Content}
			message.Source.Kind = "user"
			message.Source.RPCID = q.Request
			m.record(id, "agent/inbox/spliced", map[string]any{"target": "next-turn", "start": 0, "inserted": []dshMessage{message}})
			m.record(id, "turn/start", map[string]any{"turn": 0})
			m.record(id, "agent/inbox/spliced", map[string]any{"target": "next-turn", "start": 0, "removedCount": 1, "inserted": []any{}})
			m.record(id, "turn/end", map[string]any{"turn": 0, "reason": map[string]any{"kind": "blocked"}})
			m.mu.Unlock()
			break
		}
		if m.unknown && q.Mode == "steer" {
			m.steers <- q.Request
			m.mu.Unlock()
			_, _ = w.Write([]byte("{"))
			return
		}
		if q.Mode == "steer" && m.entered != nil {
			close(m.entered)
			m.entered = nil
			block := m.block
			m.mu.Unlock()
			<-block
			m.mu.Lock()
		}
		message := dshMessage{ID: "native-" + q.Request, Role: "user", Content: q.Content}
		message.Source.Kind = "user"
		message.Source.RPCID = q.Request
		if q.Mode == "queue" {
			m.record(id, "turn/start", map[string]any{"turn": 0})
			m.record(id, "user/message", message)
			m.f.mu.Lock()
			m.f.pending[id] = true
			m.f.mu.Unlock()
		} else {
			m.record(id, "agent/inbox/spliced", map[string]any{"target": "next-step", "start": len(m.queue[id]), "inserted": []dshMessage{message}})
			m.queue[id] = append(m.queue[id], message)
			m.steers <- q.Request
		}
		m.mu.Unlock()
	case "session/state":
		m.mu.Lock()
		queue := []any{}
		for _, message := range m.queue[id] {
			placement := "steering"
			if message.Source.Kind != "user" {
				placement = "context"
			}
			queue = append(queue, map[string]any{"id": message.ID, "placement": placement, "rpcId": message.Source.RPCID, "content": message.Content})
		}
		m.f.mu.Lock()
		cursor, running := len(m.f.records[id])-1, m.f.pending[id]
		m.f.mu.Unlock()
		m.mu.Unlock()
		value = map[string]any{"cursor": cursor, "active": true, "running": running, "queue": queue, "pendingInput": []any{}}
	case "session/cancel":
		m.mu.Lock()
		m.f.mu.Lock()
		running := m.f.pending[id]
		m.f.pending[id] = false
		m.f.mu.Unlock()
		if running {
			m.record(id, "turn/end", map[string]any{"turn": 0, "reason": map[string]any{"kind": "aborted"}})
		}
		m.mu.Unlock()
	case "session/updateQueue":
		m.mu.Lock()
		for i, message := range m.queue[id] {
			if message.ID == q.Item {
				m.record(id, "agent/inbox/spliced", map[string]any{"target": "next-step", "start": i, "removedCount": 1, "inserted": []any{}, "outcome": "canceled"})
				m.queue[id] = append(m.queue[id][:i], m.queue[id][i+1:]...)
				break
			}
		}
		m.mu.Unlock()
	default:
		m.f.serve(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": raw.RPCID, "result": map[string]any{"ok": true, "value": value}})
}

func (m *dshSteerFixture) answer(id string, turn int, text string) {
	m.record(id, "assistant/message", map[string]any{"turn": turn, "step": 1, "message": map[string]any{"id": "answer-" + text, "role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}}})
	m.record(id, "turn/end", map[string]any{"turn": turn, "reason": map[string]any{"kind": "completed"}})
}

func (m *dshSteerFixture) finish(id string, secondTurn, unrelated bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	turn := 0
	if secondTurn {
		m.answer(id, 0, "root")
		turn = 1
		m.record(id, "turn/start", map[string]any{"turn": turn})
	}
	if len(m.queue[id]) > 0 {
		m.record(id, "agent/inbox/spliced", map[string]any{"target": "next-step", "start": 0, "removedCount": len(m.queue[id]), "inserted": []any{}})
		for _, message := range m.queue[id] {
			m.record(id, "user/message", message)
		}
		m.queue[id] = nil
	}
	m.answer(id, turn, "steered")
	if unrelated {
		m.record(id, "turn/start", map[string]any{"turn": 2})
		m.answer(id, 2, "UNOWNED")
	}
	m.f.mu.Lock()
	m.f.pending[id] = false
	m.f.mu.Unlock()
}

type dshSteerRunResult struct {
	result AgentResult
	err    error
}

func (m *dshSteerFixture) start(t *testing.T, r *DSHRunner) (AgentRequest, <-chan dshSteerRunResult, <-chan AgentEvent) {
	t.Helper()
	q := AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: m.f.cwd, Prompt: "same"}
	done := make(chan dshSteerRunResult, 1)
	events := make(chan AgentEvent, 100)
	started := make(chan struct{}, 1)
	go func() {
		result, err := r.Run(t.Context(), q, func(e AgentEvent) error {
			events <- e
			if e.Type == "turn" {
				started <- struct{}{}
			}
			return nil
		})
		done <- dshSteerRunResult{result, err}
	}()
	select {
	case <-started:
	case result := <-done:
		t.Fatalf("run failed to start: %+v", result)
	case <-time.After(5 * time.Second):
		t.Fatal("run did not start")
	}
	q.NativeSessionID = r.Snapshot(q.ChatID).NativeSessionID
	return q, done, events
}

func TestDSHSteerIdentityAndOwnedTurns(t *testing.T) {
	m := newDSHSteerFixture(t)
	r := m.f.runner(t)
	q, done, events := m.start(t, r)
	ids := []string{NewSteerID(), NewSteerID()}
	for _, id := range ids {
		if err := r.Steer(t.Context(), SteerRequest{ID: id, ChatID: q.ChatID, TurnID: q.TurnID, Prompt: "same"}); !errors.Is(err, ErrSteerPending) {
			t.Fatal(err)
		}
		<-m.steers
	}
	for len(events) > 0 {
		if e := <-events; e.Type == "steered" {
			t.Fatal("accepted was treated as consumed")
		}
	}
	m.finish(q.NativeSessionID, true, true)
	select {
	case value := <-done:
		if value.err != nil || value.result.TurnID != dshIdentity(q.NativeSessionID, "turn", 0) || value.result.Text != "rootsteered" || value.result.Steered != 2 || len(value.result.NativeTurnIDs) != 2 || len(value.result.SteeringEvents) != 2 {
			t.Fatalf("result=%+v err=%v", value.result, value.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("owned work did not finish")
	}
	seen := map[string]string{}
	for len(events) > 0 {
		e := <-events
		if e.Type == "steered" {
			if e.Part == nil || e.Part.NativeTurnID != dshIdentity(q.NativeSessionID, "turn", 1) {
				t.Fatalf("bad consumption: %+v", e)
			}
			seen[e.SteerID] = e.Part.InputID
		}
	}
	if len(seen) != 2 || seen[ids[0]] == seen[ids[1]] {
		t.Fatalf("same text merged: %v", seen)
	}
}

func TestDSHSteerStopWaitsDeliveryAndPreservesContextAndOtherChat(t *testing.T) {
	m := newDSHSteerFixture(t)
	r := m.f.runner(t)
	q, done, events := m.start(t, r)
	other, otherDone, _ := m.start(t, r)
	m.mu.Lock()
	m.block = make(chan struct{})
	entered := make(chan struct{})
	m.entered = entered
	m.mu.Unlock()
	if err := r.Steer(t.Context(), SteerRequest{ID: NewSteerID(), ChatID: q.ChatID, TurnID: q.TurnID, Prompt: "late"}); !errors.Is(err, ErrSteerPending) {
		t.Fatal(err)
	}
	<-entered
	r.Stop(q.ChatID)
	if err := r.Steer(t.Context(), SteerRequest{ChatID: q.ChatID, TurnID: q.TurnID, Prompt: "after stop"}); !errors.Is(err, ErrNoActiveTurn) {
		t.Fatal(err)
	}
	select {
	case <-done:
		t.Fatal("Stop abandoned admitted delivery")
	default:
	}
	m.mu.Lock()
	message := dshMessage{ID: "context-notice", Role: "user", Content: []json.RawMessage{json.RawMessage(`{"type":"text","text":"notice"}`)}}
	message.Source.Kind = "context"
	m.record(q.NativeSessionID, "agent/inbox/spliced", map[string]any{"target": "next-step", "start": 0, "inserted": []dshMessage{message}})
	m.queue[q.NativeSessionID] = []dshMessage{message}
	close(m.block)
	m.mu.Unlock()
	select {
	case value := <-done:
		if !errors.Is(value.err, context.Canceled) || value.result.AgentState.Cleanup != "" {
			t.Fatalf("Stop=%+v err=%v", value.result, value.err)
		}
		if len(value.result.SteeringEvents) != 1 || value.result.SteeringEvents[0].Type != "unsteered" {
			t.Fatalf("Stop lost final input settlement: %+v", value.result.SteeringEvents)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not converge")
	}
	m.mu.Lock()
	remaining := m.queue[q.NativeSessionID]
	m.mu.Unlock()
	if len(remaining) != 1 || remaining[0].ID != "context-notice" {
		t.Fatalf("context removed: %+v", remaining)
	}
	unsteered := 0
	for len(events) > 0 {
		if (<-events).Type == "unsteered" {
			unsteered++
		}
	}
	if unsteered != 1 {
		t.Fatalf("safe removed receipts=%d", unsteered)
	}
	select {
	case <-otherDone:
		t.Fatal("other chat stopped")
	default:
	}
	m.finish(other.NativeSessionID, false, false)
	select {
	case result := <-otherDone:
		if result.err != nil {
			t.Fatal(result.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("other chat stalled")
	}
}

func TestDSHSteerUnknownNeverReplaysOrClaimsCleanup(t *testing.T) {
	m := newDSHSteerFixture(t)
	m.unknown = true
	r := m.f.runner(t)
	q, done, _ := m.start(t, r)
	id := NewSteerID()
	if err := r.Steer(t.Context(), SteerRequest{ID: id, ChatID: q.ChatID, TurnID: q.TurnID, Prompt: "same"}); !errors.Is(err, ErrSteerPending) {
		t.Fatal(err)
	}
	<-m.steers
	select {
	case value := <-done:
		if value.err == nil || value.result.AgentState.Cleanup != "cleanup_unverified" || len(value.result.SteeringEvents) != 0 {
			t.Fatalf("unknown=%+v err=%v", value.result, value.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("unknown outcome did not terminate")
	}
	if err := r.Steer(t.Context(), SteerRequest{ID: id, ChatID: q.ChatID, TurnID: q.TurnID, Prompt: "same"}); !errors.Is(err, ErrNoActiveTurn) {
		t.Fatal(err)
	}
	if _, err := r.Run(t.Context(), q, nil); err == nil {
		t.Fatal("unverified cleanup admitted another Run")
	}
}

func TestDSHSteerControlsAndStaleTurnAreNotPosted(t *testing.T) {
	m := newDSHSteerFixture(t)
	r := m.f.runner(t)
	q, done, _ := m.start(t, r)
	for _, prompt := range []string{"/goal hi", "/skill", "/library:bad"} {
		if err := r.Steer(t.Context(), SteerRequest{ChatID: q.ChatID, TurnID: q.TurnID, Prompt: prompt}); !errors.Is(err, ErrNoActiveTurn) {
			t.Fatalf("%q: %v", prompt, err)
		}
	}
	if err := r.Steer(t.Context(), SteerRequest{ChatID: q.ChatID, TurnID: chatmodel.NewID(), Prompt: "plain"}); !errors.Is(err, ErrNoActiveTurn) {
		t.Fatal(err)
	}
	select {
	case request := <-m.steers:
		t.Fatalf("unexpected delivery: %s", request)
	default:
	}
	m.finish(q.NativeSessionID, false, false)
	<-done
}

func TestDSHSteerRunDoesNotWakeArmedGoal(t *testing.T) {
	m := newDSHSteerFixture(t)
	r := m.f.runner(t)
	id := "goal-session"
	m.f.records[id] = []dshRecord{dshTestRecord(0, "goal/change", "{}")}
	_, err := r.Run(t.Context(), AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, NativeSessionID: id, WorkingDirectory: m.f.cwd, Prompt: "must not wake goal"}, nil)
	if err == nil {
		t.Fatal("ordinary Run woke an armed goal")
	}
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	if len(m.f.records[id]) != 1 {
		t.Fatal("goal gate wrote a prompt")
	}
}

func TestDSHSteerClaimWithoutEchoDoesNotBecomeConsumedOrHang(t *testing.T) {
	m := newDSHSteerFixture(t)
	m.rejectRoot = true
	r := m.f.runner(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result, err := r.Run(ctx, AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: m.f.cwd, Prompt: "rejected pre-step"}, nil)
	if err == nil || ctx.Err() != nil || result.Steered != 0 || len(result.NativeTurnIDs) != 0 || result.AgentState.Cleanup != "cleanup_unverified" {
		t.Fatalf("claim-only result=%+v err=%v context=%v", result, err, ctx.Err())
	}
}
