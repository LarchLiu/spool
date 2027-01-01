package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestDSHRunnerResumedSurfaceReplacement(t *testing.T) {
	f := newDSHFixture(t)
	id := "resumed-session"
	f.records[id] = []dshRecord{
		dshTestRecord(0, "turn/start", `{"turn":0}`),
		dshTestRecord(1, "user/message", `{"id":"old-input","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"old prompt"}]}`),
		dshTestRecord(2, "assistant/message", `{"turn":0,"step":0,"message":{"id":"old-answer","role":"assistant","content":[{"type":"text","text":"old answer"}]}}`),
		dshTestRecord(3, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`),
	}
	f.promptRecords = func(_ string, seq int64, rpc string) []dshRecord {
		body, _ := json.Marshal(map[string]any{"id": "new-input", "role": "user", "source": map[string]any{"kind": "user", "rpcId": rpc}, "content": []any{map[string]any{"type": "text", "text": "new prompt"}}})
		records := []dshRecord{
			dshTestRecord(seq, "turn/start", `{"turn":1}`),
			dshTestRecord(seq+1, "user/message", string(body)),
			dshTestRecord(seq+2, "user/message", `{"id":"summary","role":"user","source":{"kind":"compact-checkpoint"},"content":[{"type":"text","text":"private summary"}]}`),
			dshTestRecord(seq+3, "assistant/message", `{"turn":1,"step":0,"message":{"id":"new-answer","role":"assistant","content":[{"type":"text","text":"new answer"}]}}`),
			dshTestRecord(seq+4, "turn/end", `{"turn":1,"reason":{"kind":"completed"}}`),
		}
		records[2].Event.SurfaceOp = json.RawMessage(`{"op":"replace","startSeq":1,"endSeq":2}`)
		records[2].Event.SourceEventSeqs = json.RawMessage(`[1,2]`)
		return records
	}
	runner := f.runner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bound, replaced := false, false
	result, err := runner.Run(ctx, AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, NativeSessionID: id, Prompt: "new prompt"}, func(event AgentEvent) error {
		if event.Type == "turn" {
			bound = event.TurnID == dshIdentity(id, "turn", 1)
		}
		if event.Type == "history" {
			replaced = true
			if !bound || event.TurnID != dshIdentity(id, "turn", 1) || event.History == nil || len(event.History.Turns) != 1 || event.History.Turns[0].Prompt != "new prompt" {
				t.Errorf("incorrect replacement or missing early binding: %+v", event)
			}
			for _, part := range event.History.Parts {
				if strings.Contains(part.Text, "old") || strings.Contains(part.Text, "private") {
					t.Errorf("stale surface exposed: %+v", part)
				}
			}
		}
		if event.Part != nil && strings.Contains(event.Part.Text, "old") {
			t.Errorf("old output replayed into current turn: %+v", event.Part)
		}
		return nil
	})
	if err != nil || !bound || !replaced || result.Text != "new answer" || len(result.Parts) != 1 {
		t.Fatalf("result=%+v bound=%v replacement=%v err=%v", result, bound, replaced, err)
	}
}

func TestDSHRunnerNativeAbortIsStopped(t *testing.T) {
	f := newDSHFixture(t)
	f.promptRecords = func(_ string, seq int64, rpc string) []dshRecord {
		body, _ := json.Marshal(map[string]any{"id": "input", "role": "user", "source": map[string]any{"kind": "user", "rpcId": rpc}, "content": []any{map[string]any{"type": "text", "text": "prompt"}}})
		return []dshRecord{dshTestRecord(seq, "turn/start", `{"turn":0}`), dshTestRecord(seq+1, "user/message", string(body)), dshTestRecord(seq+2, "turn/end", `{"turn":0,"reason":{"kind":"aborted"}}`)}
	}
	r := f.runner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := r.Run(ctx, AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, Prompt: "prompt"}, nil)
	if !errors.Is(err, context.Canceled) || ctx.Err() != nil || !result.PartsFinal {
		t.Fatalf("native abort not propagated: result=%+v err=%v context=%v", result, err, ctx.Err())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, method := range f.requests {
		if method == "session/cancel" {
			t.Fatal("completed native abort triggered redundant cancellation")
		}
	}
}

func TestDSHFreshSessionDoesNotReuseIdleNativeContext(t *testing.T) {
	f := newDSHFixture(t)
	f.promptMode = "context"
	r := f.runner(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	q := AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd}
	old, err := r.Prepare(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	ordinary, err := r.Prepare(ctx, q)
	if err != nil || ordinary.NativeSessionID != old.NativeSessionID {
		t.Fatal("普通聊天的空 ID 没有继续原会话", ordinary, err)
	}
	if err := r.StopAndWait(ctx, q.ChatID); err != nil {
		t.Fatal(err)
	}
	q.FreshSession, q.Prompt = true, "hello"
	result, err := r.Run(ctx, q, nil)
	if err != nil || result.SessionID == "" || result.SessionID == old.NativeSessionID || result.Text != "hello back" {
		t.Fatal("合法恢复没有创建新原生会话", result, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	creates, prompts := 0, 0
	for _, method := range f.requests {
		if method == "session/create" {
			creates++
		}
		if method == "session/prompt" {
			prompts++
		}
	}
	if creates != 2 || prompts != 1 || len(f.records[old.NativeSessionID]) != 0 || len(f.records[result.SessionID]) == 0 {
		t.Fatal("输入被重放到旧会话或重复提交", creates, prompts)
	}
}

func TestDSHStreamProjectionIncrementalAndBounded(t *testing.T) {
	p := dshStreamProjection{attemptID: "attempt", blocks: map[int64]*dshStreamBlock{}}
	const count = 10000
	raw := json.RawMessage(`{"type":"text-delta","index":0,"text":"x"}`)
	for range count {
		if err := p.pushRecord(raw); err != nil {
			t.Fatal(err)
		}
	}
	parts := p.parts()
	if len(parts) != 1 || parts[0].Text != strings.Repeat("x", count) || p.records != count || len(p.blocks) != 1 {
		t.Fatalf("incremental projection lost data: records=%d parts=%+v", p.records, parts)
	}
	p.bytes = dshMaxStreamBytes - len(raw) + 1
	if err := p.pushRecord(raw); err == nil {
		t.Fatal("byte limit was not enforced")
	}
	p.bytes = 0
	p.records = dshMaxStreamRecords
	if err := p.pushRecord(raw); err == nil {
		t.Fatal("record limit was not enforced")
	}
}
