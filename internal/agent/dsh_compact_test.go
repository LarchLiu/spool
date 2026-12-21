package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func compactJournal(base int64, noHistory bool, failed bool) ([]dshRecord, dshNativeCommandResult) {
	text := "Compacted 2 history items (~12 tokens)."
	kind := "success"
	if failed {
		kind, text = "error", "Compaction finished, but the session could not be saved."
	}
	if noHistory {
		text = "No compactable history yet."
	}
	run := dshTestRecord(base, "command/run", `{"commandId":"compact-id","name":"compact","args":"","source":{"kind":"user"}}`)
	if noHistory {
		return []dshRecord{run, dshTestRecord(base+1, "command/done", `{"commandId":"compact-id","kind":"success","text":"No compactable history yet."}`)}, dshNativeCommandResult{Kind: kind, Text: &text}
	}
	seq := base + 2
	result := dshNativeCommandResult{Kind: kind, Text: &text, SourceEventSeq: &seq}
	if failed {
		result.SourceEventSeq = nil
	}
	payload, _ := json.Marshal(map[string]any{"commandId": "compact-id", "kind": kind, "text": text, "sourceEventSeq": result.SourceEventSeq})
	if failed {
		payload, _ = json.Marshal(map[string]any{"commandId": "compact-id", "kind": kind, "text": text})
	}
	replacement := dshTestRecord(base+3, "user/message", `{"id":"checkpoint","role":"user","source":{"kind":"compact-checkpoint","compactionId":"compaction-id","sourceCommandId":"compact-id"},"content":[{"type":"text","text":"private summary"}]}`)
	replacement.Event.SurfaceOp = json.RawMessage(`{"op":"replace","startSeq":0,"endSeq":2}`)
	replacement.Event.SourceEventSeqs = json.RawMessage(fmt.Sprintf(`[%d,%d,0,2]`, base+1, base+2))
	return []dshRecord{run,
		dshTestRecord(base+1, "compaction/start", `{"compactionId":"compaction-id","sourceCommandId":"compact-id","turn":null}`),
		dshTestRecord(base+2, "compaction/summary", `{"compactionId":"compaction-id","sourceCommandId":"compact-id","shadowedRange":{"start":0,"end":2},"shadowedSeqs":[0,2],"summary":[]}`),
		replacement,
		dshTestRecord(base+4, "compaction/end", `{"compactionId":"compaction-id","sourceCommandId":"compact-id","turn":null}`),
		dshTestRecord(base+5, "command/done", string(payload)),
	}, result
}

func compactOldHistory() []dshRecord {
	return []dshRecord{
		dshTestRecord(0, "user/message", `{"id":"first","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"old first"}]}`),
		dshTestRecord(1, "working-directory/change", `{}`),
		dshTestRecord(2, "user/message", `{"id":"last","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"old last"}]}`),
	}
}

func TestDSHCompactJournal(t *testing.T) {
	for _, noHistory := range []bool{false, true} {
		t.Run(fmt.Sprint(noHistory), func(t *testing.T) {
			records, result := compactJournal(3, noHistory, false)
			all := append(compactOldHistory(), records...)
			if err := dshConfirmCompact(all, 2, "compact", "/compact", "compact-id", result); err != nil {
				t.Fatal(err)
			}
			_, parts, err := projectDSHHistory("source", all)
			if err != nil {
				t.Fatal(err)
			}
			if !noHistory && len(parts) != 0 {
				t.Fatalf("compacted private checkpoint leaked or old surface retained: %+v", parts)
			}
		})
	}
	t.Run("wrong summary identity", func(t *testing.T) {
		records, result := compactJournal(3, false, false)
		records[2].Event.Data = json.RawMessage(`{"compactionId":"wrong","sourceCommandId":"compact-id","shadowedSeqs":[0,2]}`)
		if dshConfirmCompact(records, 2, "compact", "/compact", "compact-id", result) == nil {
			t.Fatal("accepted wrong summary")
		}
	})
	t.Run("summary without replacement", func(t *testing.T) {
		records, result := compactJournal(3, false, false)
		records = append(records[:3], records[4:]...)
		if dshConfirmCompact(records, 2, "compact", "/compact", "compact-id", result) == nil {
			t.Fatal("accepted missing replacement")
		}
	})
	t.Run("omitted shadowed node", func(t *testing.T) {
		records, result := compactJournal(3, false, false)
		records[3].Event.SourceEventSeqs = json.RawMessage(`[0]`)
		if dshConfirmCompact(records, 2, "compact", "/compact", "compact-id", result) == nil {
			t.Fatal("accepted incomplete source set")
		}
	})
}

type compactProtocolFixture struct {
	commands          *dshCommandsFixture
	noHistory, failed bool
	delay             <-chan struct{}
	started           chan struct{}
	noiseEvents       int
	cancelFailure     bool
	maintenance       bool // guarded by commands.f.mu
}

func newCompactProtocolFixture(t *testing.T) (*compactProtocolFixture, *DSHRunner) {
	t.Helper()
	f := newDSHFixture(t)
	metadata := &dshSessionFixture{f: f, items: []dshSessionSummary{}, archived: map[string]bool{}, children: map[string]bool{}, cwd: map[string]string{}, queue: map[string]bool{}, pendingInput: map[string]bool{}}
	f.metadata = metadata
	commands := &dshCommandsFixture{f: f, metadata: metadata, descriptors: []dshCommandDescriptor{{DefinitionID: dshCompactDefinition, Name: "compact", Description: "Compact older conversation history"}}, skills: []dshSkillDescriptor{}, cold: map[string]bool{}}
	fixture := &compactProtocolFixture{commands: commands, started: make(chan struct{})}
	f.server.Close()
	f.server = httptest.NewServer(http.HandlerFunc(fixture.serve))
	metadata.add("source-session", 1, compactOldHistory())
	return fixture, f.runner(t)
}

func (f *compactProtocolFixture) serve(w http.ResponseWriter, r *http.Request) {
	method := strings.TrimPrefix(r.URL.Path, "/api/")
	if method != "commands/execute" && method != "session/wait" && !(method == "session/cancel" && f.cancelFailure) {
		f.commands.serve(w, r)
		return
	}
	var envelope struct {
		Type    string `json:"type"`
		RPCID   string `json:"rpcId"`
		Method  string `json:"method"`
		Payload struct {
			Args map[string]json.RawMessage `json:"args"`
		} `json:"payload"`
	}
	if json.NewDecoder(r.Body).Decode(&envelope) != nil || envelope.Type != "client-request" || envelope.Method != method {
		http.Error(w, "invalid envelope", 400)
		return
	}
	if _, err := r.Cookie("dsh-fixture"); err != nil {
		http.Error(w, "cookie", 403)
		return
	}
	args := envelope.Payload.Args
	f.commands.f.mu.Lock()
	f.commands.f.requests = append(f.commands.f.requests, method)
	f.commands.f.args = append(f.commands.f.args, args)
	f.commands.f.mu.Unlock()
	var value any
	if method == "session/cancel" {
		http.Error(w, "cancellation unavailable", 500)
		return
	}
	if method == "session/wait" {
		var request struct {
			SessionID   string `json:"sessionId"`
			TimeoutMS   int64  `json:"timeoutMs"`
			MaxMessages int    `json:"maxMessages"`
		}
		if len(args) != 1 || json.Unmarshal(args["request"], &request) != nil || request.SessionID != "source-session" || request.TimeoutMS <= 0 || request.MaxMessages != 1 {
			http.Error(w, "invalid wait contract", 400)
			return
		}
		f.commands.f.mu.Lock()
		reason := "idle"
		if f.maintenance {
			reason = "timeout"
		}
		value = map[string]any{"reason": reason, "state": map[string]any{"cursor": len(f.commands.f.records[request.SessionID]) - 1, "active": true, "running": false, "queue": []any{}, "pendingInput": []any{}}, "output": map[string]any{"records": []any{}, "truncated": false}}
		f.commands.f.mu.Unlock()
	} else {
		var id, line string
		var attachments []any
		if len(args) != 3 || json.Unmarshal(args["agentId"], &id) != nil || id != "source-session" || json.Unmarshal(args["line"], &line) != nil || line != "/compact" || json.Unmarshal(args["submittedAttachments"], &attachments) != nil || attachments == nil || len(attachments) != 0 {
			http.Error(w, "invalid compact contract", 400)
			return
		}
		f.commands.f.mu.Lock()
		f.maintenance = true
		f.commands.f.mu.Unlock()
		close(f.started)
		if f.cancelFailure {
			http.Error(w, "compact outcome unknown", 500)
			return
		}
		for index := 0; index < f.noiseEvents; index++ {
			f.commands.f.mu.Lock()
			seq := int64(len(f.commands.f.records[id]))
			f.commands.f.mu.Unlock()
			f.commands.f.publish(id, []dshRecord{dshTestRecord(seq, "working-directory/change", `{}`)})
		}
		if f.delay != nil {
			select {
			case <-f.delay:
			case <-r.Context().Done():
				f.commands.f.mu.Lock()
				f.maintenance = false
				f.commands.f.mu.Unlock()
				return
			}
		}
		f.commands.f.mu.Lock()
		base := int64(len(f.commands.f.records[id]))
		f.commands.f.mu.Unlock()
		records, result := compactJournal(base, f.noHistory, f.failed)
		f.commands.f.publish(id, records)
		f.commands.f.mu.Lock()
		f.maintenance = false
		f.commands.f.mu.Unlock()
		value = map[string]any{"commandId": "compact-id", "result": result}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": envelope.RPCID, "result": map[string]any{"ok": true, "value": value}})
}

func TestDSHCompactProtocol(t *testing.T) {
	for _, scenario := range []string{"normal", "no history", "failure after replacement"} {
		t.Run(scenario, func(t *testing.T) {
			f, r := newCompactProtocolFixture(t)
			f.commands.metadata.listFailure = true
			f.noHistory = scenario == "no history"
			f.failed = scenario == "failure after replacement"
			q := dshMetadataRequest(f.commands.f)
			started := false
			result, err := r.Compact(t.Context(), q, "/compact", func() { started = true })
			if !started || result.HistoryStatus != "confirmed" {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			if f.failed {
				if err == nil || result.Status != "failed" {
					t.Fatalf("result=%+v err=%v", result, err)
				}
			} else if err != nil || result.Status != "completed" {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			if strings.Contains(result.Text, "private summary") || strings.Contains(result.Text, q.NativeSessionID) {
				t.Fatal("private data in receipt")
			}
			if dshCountRPC(f.commands.f, "session/list") != 0 {
				t.Fatal("compact 依赖全局会话目录")
			}
			if dshCountRPC(f.commands.f, "session/prompt") != 0 || dshCountRPC(f.commands.f, "session/selectModel") != 0 || dshCountRPC(f.commands.f, "permissionPresets/set") != 0 {
				t.Fatal("compact changed config or made ordinary turn")
			}
		})
	}
}

func TestDSHCompactDelayedJournalReadback(t *testing.T) {
	for _, noHistory := range []bool{false, true} {
		t.Run(fmt.Sprint(noHistory), func(t *testing.T) {
			f, r := newCompactProtocolFixture(t)
			f.noHistory = noHistory
			var reads atomic.Int32
			f.commands.f.followSnapshot = func(_ string, opening map[string]any) {
				records := opening["records"].([]dshRecord)
				if len(records) == 0 || records[len(records)-1].Event.Type != "command/done" {
					return
				}
				if reads.Add(1) <= 2 {
					// 原生 execute 和 wait 已完成，但 appendLogOnly 的记录
					// 尚未出现在当前固定日志快照中。
					opening["records"] = records[:len(records)-1]
					opening["cursor"] = records[len(records)-2].Event.Seq
				}
			}
			result, err := r.Compact(t.Context(), dshMetadataRequest(f.commands.f), "/compact", nil)
			if err != nil || result.Status != "completed" || result.HistoryStatus != "confirmed" || reads.Load() < 3 {
				t.Fatalf("delayed journal not confirmed: result=%+v reads=%d err=%v", result, reads.Load(), err)
			}
			if dshCountRPC(f.commands.f, "commands/execute") != 1 || dshCountRPC(f.commands.f, "session/cancel") != 0 {
				t.Fatal("readback replayed or cancelled a settled compact")
			}
		})
	}
}

func TestDSHCompactJournalReadbackCancellation(t *testing.T) {
	f, r := newCompactProtocolFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var reads atomic.Int32
	f.commands.f.followSnapshot = func(_ string, opening map[string]any) {
		records := opening["records"].([]dshRecord)
		if len(records) == 0 || records[len(records)-1].Event.Type != "command/done" {
			return
		}
		opening["records"] = records[:len(records)-1]
		opening["cursor"] = records[len(records)-2].Event.Seq
		if reads.Add(1) == 2 {
			cancel()
		}
	}
	result, err := r.Compact(ctx, dshMetadataRequest(f.commands.f), "/compact", nil)
	if !errors.Is(err, context.Canceled) || result.Status != "unknown" || ctx.Err() != context.Canceled {
		t.Fatalf("cancelled readback falsely confirmed: result=%+v err=%v ctx=%v", result, err, ctx.Err())
	}
	executes, cancels := dshCountRPC(f.commands.f, "commands/execute"), dshCountRPC(f.commands.f, "session/cancel")
	if executes != 1 || cancels != 0 || r.host.client.ctx.Err() != nil {
		t.Fatalf("cancelled readback replayed command or interrupted settled maintenance: executes=%d cancels=%d host=%v failure=%v reads=%d", executes, cancels, r.host.client.ctx.Err(), r.host.client.failure(), reads.Load())
	}
}

func TestDSHCompactCancellation(t *testing.T) {
	f, r := newCompactProtocolFixture(t)
	gate := make(chan struct{})
	f.delay = gate
	q := dshMetadataRequest(f.commands.f)
	ctx, cancel := context.WithCancel(t.Context())
	finished := make(chan DSHCommandResult, 1)
	go func() { result, _ := r.Compact(ctx, q, "/compact", nil); finished <- result }()
	select {
	case <-f.started:
	case <-time.After(5 * time.Second):
		t.Fatal("compact did not start")
	}
	cancel()
	select {
	case result := <-finished:
		if result.Status != "unknown" || result.HistoryStatus != "confirmed" {
			t.Fatalf("cancellation falsely proved result: %+v", result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("maintenance cancellation did not converge")
	}
	if dshCountRPC(f.commands.f, "session/cancel") != 1 || r.host.client.ctx.Err() != nil {
		t.Fatal("cancel replayed or closed shared host")
	}
}

func TestDSHCompactRejectsArgumentsAndShortPath(t *testing.T) {
	f, r := newCompactProtocolFixture(t)
	q := dshMetadataRequest(f.commands.f)
	for _, line := range []string{"/compact off", "/compact text"} {
		if _, err := r.Compact(t.Context(), q, line, nil); err == nil {
			t.Fatal("accepted compact argument")
		}
	}
	if _, err := r.Command(t.Context(), q, "/compact"); err == nil {
		t.Fatal("short path executed maintenance")
	}
	if dshCountRPC(f.commands.f, "commands/execute") != 0 {
		t.Fatal("rejected request wrote native command")
	}
}
