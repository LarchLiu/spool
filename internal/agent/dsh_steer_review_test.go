package agent

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDSHSteerReviewF1RootIdleWaitsOutstandingDelivery(t *testing.T) {
	m := newDSHSteerFixture(t)
	r := m.f.runner(t)
	q, done, _ := m.start(t, r)
	m.mu.Lock()
	m.block = make(chan struct{})
	entered := make(chan struct{})
	m.entered = entered
	m.mu.Unlock()
	released := false
	defer func() {
		if !released {
			close(m.block)
		}
	}()
	if err := r.Steer(t.Context(), SteerRequest{ID: NewSteerID(), ChatID: q.ChatID, TurnID: q.TurnID, Prompt: "late delivery"}); !errors.Is(err, ErrSteerPending) {
		t.Fatal(err)
	}
	<-entered
	m.finish(q.NativeSessionID, false, false)
	// The durable root is complete while this admitted HTTP write is blocked.
	// Two ticker intervals exercise both the idle sample and its next boundary.
	timer := time.NewTimer(650 * time.Millisecond)
	defer timer.Stop()
	<-timer.C
	r.mu.Lock()
	closed := r.chats[q.ChatID].run.closed
	r.mu.Unlock()
	close(m.block)
	released = true
	if closed {
		value := <-done
		t.Fatalf("F1: outstanding delivery closed successful root: %v", value.err)
	}
	<-m.steers
	m.mu.Lock()
	m.record(q.NativeSessionID, "turn/start", map[string]any{"turn": 1})
	m.record(q.NativeSessionID, "agent/inbox/spliced", map[string]any{"target": "next-step", "start": 0, "removedCount": len(m.queue[q.NativeSessionID]), "inserted": []any{}})
	for _, message := range m.queue[q.NativeSessionID] {
		m.record(q.NativeSessionID, "user/message", message)
	}
	m.queue[q.NativeSessionID] = nil
	m.answer(q.NativeSessionID, 1, "steered")
	m.f.mu.Lock()
	m.f.pending[q.NativeSessionID] = false
	m.f.mu.Unlock()
	m.mu.Unlock()
	select {
	case value := <-done:
		if value.err != nil || value.result.Steered != 1 {
			t.Fatalf("delivery lost after idle root: %+v %v", value.result, value.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("delivery failed to settle")
	}
}

func TestDSHSteerReviewF3CompactionHidesOwnedTurn(t *testing.T) {
	for _, reason := range []string{"completed", "error"} {
		t.Run(reason, func(t *testing.T) {
			q := AgentRequest{TurnID: "root"}
			run := newDSHActiveRun(q, nil, context.Background(), "session", "root-request")
			steer := NewSteerID()
			request := "spool-steer-" + steer
			run.inputs[request] = &dshRunInput{id: steer, request: request, state: "accepted"}
			run.order = append(run.order, request)
			records := []dshRecord{
				dshTestRecord(0, "turn/start", `{"turn":0}`),
				dshTestRecord(1, "user/message", `{"id":"root-item","role":"user","source":{"kind":"user","rpcId":"root-request"},"content":[{"type":"text","text":"root"}]}`),
				dshTestRecord(2, "assistant/message", `{"turn":0,"step":0,"message":{"id":"root-answer","role":"assistant","content":[{"type":"text","text":"must stay hidden"}]}}`),
				dshTestRecord(3, "turn/end", `{"turn":0,"reason":{"kind":"`+reason+`","error":{"message":"hidden failure"}}}`),
				dshTestRecord(4, "turn/start", `{"turn":1}`),
				dshTestRecord(5, "user/message", `{"id":"steer-item","role":"user","source":{"kind":"user","rpcId":"`+request+`"},"content":[{"type":"text","text":"steer"}]}`),
				dshTestRecord(6, "assistant/message", `{"turn":1,"step":0,"message":{"id":"steer-answer","role":"assistant","content":[{"type":"text","text":"visible"}]}}`),
				dshTestRecord(7, "turn/end", `{"turn":1,"reason":{"kind":"completed"}}`),
				dshTestRecord(8, "user/message", `{"id":"checkpoint","role":"user","source":{"kind":"compact-checkpoint"},"content":[{"type":"text","text":"private summary"}]}`),
			}
			records[8].Event.SurfaceOp = []byte(`{"op":"replace","startSeq":1,"endSeq":2}`)
			records[8].Event.SourceEventSeqs = []byte(`[1,2]`)
			for _, record := range records {
				if err := run.observe("session", record.Event); err != nil {
					t.Fatal(err)
				}
			}
			turns, _, err := projectDSHHistory("session", records)
			if err != nil {
				t.Fatal(err)
			}
			if len(turns) != 1 || !run.ready() {
				t.Fatalf("fixture did not hide one completed owner: %+v", turns)
			}
			result, err := run.result(turns)
			if result.Text != "visible" || len(result.NativeTurnIDs) != 2 || (reason == "completed" && err != nil) || (reason == "error" && err == nil) {
				t.Fatalf("F3: shadowed owned terminal lost: %+v %v", result, err)
			}
		})
	}
}
