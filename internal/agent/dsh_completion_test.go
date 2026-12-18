package agent

import (
	"testing"
	"time"
)

func TestDSHSteerReviewF7RunCarriesFinalJournal(t *testing.T) {
	m := newDSHSteerFixture(t)
	r := m.f.runner(t)
	q, done, _ := m.start(t, r)
	m.finish(q.NativeSessionID, false, false)
	m.f.mu.Lock()
	cursor := int64(len(m.f.records[q.NativeSessionID]) - 1)
	m.f.mu.Unlock()
	select {
	case value := <-done:
		state := value.result.DSHHistoryState
		if value.err != nil || state == nil || state.SessionID != q.NativeSessionID || state.Cursor != cursor || len(state.ReplacedTurns) != 0 {
			t.Fatalf("final Run lost journal boundary: %+v %v", state, value.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("root failed to settle")
	}
}

func TestDSHSteerReviewF7ValidatedSurfaceEvidence(t *testing.T) {
	records := []dshRecord{
		dshTestRecord(0, "turn/start", `{"turn":0}`),
		dshTestRecord(1, "user/message", `{"id":"root","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"root"}]}`),
		dshTestRecord(2, "assistant/message", `{"turn":0,"step":0,"message":{"id":"answer","role":"assistant","content":[{"type":"text","text":"full answer"}]}}`),
		dshTestRecord(3, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`),
		dshTestRecord(4, "turn/start", `{"turn":1}`),
		dshTestRecord(5, "user/message", `{"id":"other","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"other"}]}`),
		dshTestRecord(6, "assistant/message", `{"turn":1,"step":0,"message":{"id":"other-answer","role":"assistant","content":[{"type":"text","text":"unrelated"}]}}`),
		dshTestRecord(7, "turn/end", `{"turn":1,"reason":{"kind":"completed"}}`),
		dshTestRecord(8, "user/message", `{"id":"checkpoint","role":"user","source":{"kind":"compact-checkpoint"},"content":[{"type":"text","text":"private"}]}`),
	}
	records[8].Event.SurfaceOp = []byte(`{"op":"replace","startSeq":1,"endSeq":2}`)
	records[8].Event.SourceEventSeqs = []byte(`[1,2]`)
	_, _, before, err := projectDSHHistoryState("session", records[:8])
	if err != nil || before.Cursor != 7 || len(before.ReplacedTurns) != 0 {
		t.Fatalf("ordinary events fabricated invalidation: %+v %v", before, err)
	}
	turns, parts, after, err := projectDSHHistoryState("session", records)
	root, other := dshIdentity("session", "turn", 0), dshIdentity("session", "turn", 1)
	if err != nil || after.Cursor != 8 || after.ReplacedTurns[root] != 8 || len(after.ReplacedTurns) != 1 || len(turns) != 1 || turns[0].NativeTurnID != other {
		t.Fatalf("replacement evidence missing/scopes differ: %+v turns=%+v %v", after, turns, err)
	}
	for _, part := range parts {
		if part.Text == "full answer" || part.Text == "private" {
			t.Fatal("hidden text resurrected")
		}
	}
	records[8].Event.SourceEventSeqs = []byte(`[1]`)
	if _, _, state, err := projectDSHHistoryState("session", records); err == nil || state != nil {
		t.Fatalf("partial/invalid replacement produced trusted evidence: %+v %v", state, err)
	}
}
