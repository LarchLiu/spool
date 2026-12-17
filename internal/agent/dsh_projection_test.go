package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"

	chatmodel "spool/internal/model"
)

func dshTestRecord(seq int64, kind, data string) dshRecord {
	event := dshEvent{Type: kind, Seq: seq, Time: 1000 + seq, Data: json.RawMessage(data)}
	if dshSurfaceType(kind) {
		event.SurfaceOp = json.RawMessage(`"append"`)
	}
	return dshRecord{Type: "event", Event: event}
}

func dshTestJSON(values ...string) []json.RawMessage {
	result := make([]json.RawMessage, len(values))
	for index, value := range values {
		result[index] = json.RawMessage(value)
	}
	return result
}

func TestDSHProjectionNativeHistory(t *testing.T) {
	records := []dshRecord{
		dshTestRecord(0, "turn/start", `{"turn":7}`),
		dshTestRecord(1, "user/message", `{"id":"input-7","role":"user","source":{"kind":"user","rpcId":"request-7"},"content":[{"type":"text","text":"repeat"}]}`),
		dshTestRecord(2, "assistant/message", `{"turn":7,"step":0,"message":{"id":"message-7","role":"assistant","source":{"kind":"model","model":"deepseek-v4"},"content":[{"type":"reasoning","text":"consider "},{"type":"text","text":"repeat"},{"type":"tool-call","id":"call-7","name":"read_file","arguments":"{\"path\":\"x\"}"}]},"stream":[]}`),
		dshTestRecord(3, "tool/call", `{"turn":7,"step":0,"callId":"call-7","name":"read_file","arguments":"{\"path\":\"x\"}"}`),
		dshTestRecord(4, "tool/result", `{"turn":7,"step":0,"message":{"id":"result-7","role":"tool","source":{"kind":"tool","callId":"call-7"},"toolCallId":"call-7","isError":true,"content":[{"type":"text","text":"not found"}]}}`),
		dshTestRecord(5, "user/message", `{"id":"injected-7","role":"user","source":{"kind":"context"},"content":[{"type":"text","text":"repeat"}]}`),
		dshTestRecord(6, "assistant/message", `{"turn":7,"step":1,"message":{"id":"answer-7","role":"assistant","source":{"kind":"model","model":"deepseek-v4"},"content":[{"type":"thinking","thinking":"again"},{"type":"text","text":"done"}]},"stream":[]}`),
		dshTestRecord(7, "turn/end", `{"turn":7,"reason":{"kind":"completed"}}`),
	}
	turns, parts, err := projectDSHHistory("session-a", records)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 1 || len(parts) != 7 {
		t.Fatalf("turns=%+v parts=%+v", turns, parts)
	}
	turn := turns[0]
	if turn.Status != chatmodel.StatusCompleted || turn.StartedAt != 1000 || turn.FinishedAt != 1007 || turn.PartStart != 0 || turn.InputEnd != 1 || turn.PartEnd != 7 || turn.NativePromptID != "input-7" || turn.Model != "deepseek-v4" || turn.Reply != "repeatdone" {
		t.Fatalf("turn=%+v", turn)
	}
	if parts[0].InputID != "input-7" || parts[0].NativeInputID != "input-7" || parts[0].ClientMessageID != "request-7" || turn.Prompt != "repeat" {
		t.Fatalf("input identity lost: %+v", parts)
	}
	if parts[1].Kind != "thinking" || parts[1].Text != "consider " || parts[5].Kind != "thinking" || parts[3].ID != "call-7" || parts[3].Name != "read_file" || parts[4].ID != "call-7" || parts[4].Name != "read_file" || parts[4].Native.Status != chatmodel.ToolFailed {
		t.Fatalf("reasoning/tool projection=%+v", parts)
	}
	if !reflect.DeepEqual(turn.Parts, parts) {
		t.Fatalf("turn parts differ: %+v", turn.Parts)
	}
	againTurns, againParts, againErr := projectDSHHistory("session-a", records)
	if againErr != nil || !reflect.DeepEqual(turns, againTurns) || !reflect.DeepEqual(parts, againParts) {
		t.Fatal("history replay changed observable identities or values")
	}
	_, otherParts, _ := projectDSHHistory("session-b", records)
	if parts[0].ID == otherParts[0].ID || parts[0].NativeTurnID == otherParts[0].NativeTurnID || parts[3].ID != otherParts[3].ID {
		t.Fatal("session identity must qualify parts and turns without changing native call IDs")
	}
}

func TestDSHProjectionHumanProvenance(t *testing.T) {
	for _, kind := range []string{
		"runtime-context", "time-context", "agent-instructions", "skill-catalog", "skill-invocation",
		"session-reference", "model-selection", "tool-jobs", "agent-message", "subagent-settled",
		"user-question-reply", "compact-checkpoint", "retry", "future-context", "",
	} {
		t.Run("source="+kind, func(t *testing.T) {
			injection, _ := json.Marshal(map[string]any{
				"id": "context", "role": "user", "source": map[string]any{"kind": kind},
				"content": []any{map[string]any{"type": "text", "text": "<system-reminder>injected</system-reminder>"}},
			})
			records := []dshRecord{
				dshTestRecord(0, "user/message", string(injection)),
				dshTestRecord(1, "turn/start", `{"turn":0}`),
				dshTestRecord(2, "user/message", `{"id":"human","role":"user","source":{"kind":"user","rpcId":"request"},"content":[{"type":"text","text":"<system-reminder>quoted by user</system-reminder>"}]}`),
				dshTestRecord(3, "user/message", string(injection)),
				dshTestRecord(4, "system/message", `{"message":{"id":"system","role":"system","content":[{"type":"text","text":"system instructions"}]}}`),
				dshTestRecord(5, "developer/message", `{"message":{"id":"developer","role":"developer","content":[{"type":"text","text":"developer instructions"}]}}`),
				dshTestRecord(6, "assistant/message", `{"turn":0,"step":0,"message":{"id":"answer","role":"assistant","source":{"kind":"model"},"content":[{"type":"text","text":"reply"}]}}`),
				dshTestRecord(7, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`),
			}
			turns, parts, err := projectDSHHistory("s", records)
			if err != nil || len(turns) != 1 || len(parts) != 2 {
				t.Fatalf("err=%v turns=%+v parts=%+v", err, turns, parts)
			}
			if turns[0].Prompt != "<system-reminder>quoted by user</system-reminder>" || turns[0].Reply != "reply" || turns[0].NativePromptID != "human" || turns[0].InputEnd != 1 || turns[0].PartEnd != 2 || parts[0].ClientMessageID != "request" {
				t.Fatalf("human input or turn ranges changed: turns=%+v parts=%+v", turns, parts)
			}
		})
	}
}

func TestDSHProjectionContextOnlyHistoryIsEmpty(t *testing.T) {
	records := []dshRecord{
		dshTestRecord(0, "user/message", `{"id":"context","role":"user","source":{"kind":"context"},"content":[{"type":"text","text":"session metadata"}]}`),
		dshTestRecord(1, "user/message", `{"id":"unknown","role":"user","content":[{"type":"text","text":"unattributed context"}]}`),
		dshTestRecord(2, "user/message", `{"id":"retry","role":"user","source":{"kind":"retry"},"content":[]}`),
	}
	turns, parts, err := projectDSHHistory("s", records)
	if err != nil || turns == nil || parts == nil || len(turns) != 0 || len(parts) != 0 {
		t.Fatalf("context-only history must be empty arrays: err=%v turns=%+v parts=%+v", err, turns, parts)
	}
}

func TestDSHProjectionHiddenSurfaceReplacement(t *testing.T) {
	records := []dshRecord{
		dshTestRecord(0, "turn/start", `{"turn":0}`),
		dshTestRecord(1, "user/message", `{"id":"human","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"old prompt"}]}`),
		dshTestRecord(2, "user/message", `{"id":"context","role":"user","source":{"kind":"context"},"content":[{"type":"text","text":"old context"}]}`),
		dshTestRecord(3, "assistant/message", `{"turn":0,"step":0,"message":{"id":"answer","role":"assistant","content":[{"type":"text","text":"old answer"}]}}`),
		dshTestRecord(4, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`),
		dshTestRecord(5, "user/message", `{"id":"checkpoint","role":"user","source":{"kind":"compact-checkpoint"},"content":[{"type":"text","text":"model-only summary"}]}`),
		dshTestRecord(6, "user/message", `{"id":"revised","role":"user","source":{"kind":"compact-checkpoint"},"content":[{"type":"text","text":"revised summary"}]}`),
		dshTestRecord(7, "turn/start", `{"turn":1}`),
		dshTestRecord(8, "user/message", `{"id":"new-human","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"new prompt"}]}`),
		dshTestRecord(9, "turn/end", `{"turn":1,"reason":{"kind":"completed"}}`),
	}
	records[5].Event.SurfaceOp = json.RawMessage(`{"op":"replace","startSeq":1,"endSeq":3}`)
	records[5].Event.SourceEventSeqs = json.RawMessage(`[1,2,3]`)
	records[6].Event.SurfaceOp = json.RawMessage(`{"op":"replace","startSeq":5,"endSeq":5}`)
	records[6].Event.SourceEventSeqs = json.RawMessage(`[5]`)
	turns, parts, err := projectDSHHistory("s", records)
	if err != nil || len(turns) != 1 || len(parts) != 1 || parts[0].Text != "new prompt" || turns[0].NativePromptID != "new-human" {
		t.Fatalf("hidden surface lost replacement identity: err=%v turns=%+v parts=%+v", err, turns, parts)
	}
}

func TestDSHProjectionSurfaceReplacement(t *testing.T) {
	records := []dshRecord{
		dshTestRecord(0, "system/message", `{"turn":0,"step":0,"message":{"id":"system","role":"system","content":[]}}`),
		dshTestRecord(1, "turn/start", `{"turn":0}`),
		dshTestRecord(2, "user/message", `{"id":"original","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"old"}]}`),
		dshTestRecord(3, "assistant/message", `{"turn":0,"step":0,"message":{"id":"old-answer","role":"assistant","content":[{"type":"tool-call","id":"obsolete-call","name":"read","arguments":"{}"}]}}`),
		dshTestRecord(4, "tool/call", `{"turn":0,"step":0,"callId":"obsolete-call","name":"read","arguments":"{}"}`),
		dshTestRecord(5, "tool/result", `{"turn":0,"step":0,"message":{"id":"old-result","role":"tool","toolCallId":"obsolete-call","content":[{"type":"text","text":"obsolete"}]}}`),
		dshTestRecord(6, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`),
		dshTestRecord(7, "user/message", `{"id":"summary","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"summary"}]}`),
		dshTestRecord(8, "user/message", `{"id":"second","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"retained"}]}`),
		dshTestRecord(9, "user/message", `{"id":"revised-summary","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"revised"}]}`),
	}
	records[7].Event.SurfaceOp = json.RawMessage(`{"op":"replace","startSeq":2,"endSeq":5}`)
	records[7].Event.SourceEventSeqs = json.RawMessage(`[2,3,5]`)
	// The second replace follows surface order [0,7,8], not event arithmetic.
	records[9].Event.SurfaceOp = json.RawMessage(`{"op":"replace","startSeq":7,"endSeq":7}`)
	records[9].Event.SourceEventSeqs = json.RawMessage(`[7]`)
	turns, parts, err := projectDSHHistory("s", records)
	if err != nil || len(parts) != 2 || parts[0].Text != "revised" || parts[1].Text != "retained" {
		t.Fatalf("replacement err=%v turns=%+v parts=%+v", err, turns, parts)
	}
	for _, part := range parts {
		if part.ID == "obsolete-call" {
			t.Fatal("shadowed tool call escaped its replaced assistant message")
		}
	}
	// Metadata-only citations are attribution, not replacement or text dedup.
	citation := dshTestRecord(10, "user/message", `{"id":"same-text-new-input","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"retained"}]}`)
	citation.Event.SourceEventSeqs = json.RawMessage(`[8]`)
	_, parts, err = projectDSHHistory("s", append(records, citation))
	if err != nil || len(parts) != 3 || parts[1].NativeInputID == parts[2].NativeInputID {
		t.Fatalf("citation deduplicated input: err=%v parts=%+v", err, parts)
	}
}

func TestDSHProjectionPartialHistory(t *testing.T) {
	prefix := dshTestRecord(4, "user/message", `{"id":"u","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"available"}]}`)
	for _, test := range []struct {
		name string
		bad  dshRecord
	}{
		{"unknown required", dshTestRecord(5, "future/required", `{}`)},
		{"image offload requires interpreter", dshTestRecord(5, "image/offload", `{}`)},
		{"invalid data", dshTestRecord(5, "assistant/message", `{"turn":0}`)},
		{"invalid surface", func() dshRecord {
			r := dshTestRecord(5, "user/message", `{"id":"x","role":"user","source":{"kind":"user"},"content":[]}`)
			r.Event.SurfaceOp = json.RawMessage(`{"op":"remove"}`)
			return r
		}()},
		{"missing surface", func() dshRecord { r := dshTestRecord(5, "user/message", `{}`); r.Event.SurfaceOp = nil; return r }()},
		{"unavailable replacement", func() dshRecord {
			r := dshTestRecord(5, "user/message", `{}`)
			r.Event.SurfaceOp = json.RawMessage(`{"op":"replace","startSeq":0,"endSeq":4}`)
			r.Event.SourceEventSeqs = json.RawMessage(`[0,4]`)
			return r
		}()},
		{"replacement lacks sources", func() dshRecord {
			r := dshTestRecord(5, "user/message", `{}`)
			r.Event.SurfaceOp = json.RawMessage(`{"op":"replace","startSeq":4,"endSeq":4}`)
			return r
		}()},
		{"extended replacement shape", func() dshRecord {
			r := dshTestRecord(5, "user/message", `{"id":"x","role":"user","source":{"kind":"user"},"content":[]}`)
			r.Event.SurfaceOp = json.RawMessage(`{"op":"replace","startSeq":4,"endSeq":4,"keepOld":true}`)
			r.Event.SourceEventSeqs = json.RawMessage(`[4]`)
			return r
		}()},
		{"null source sequence", func() dshRecord {
			r := dshTestRecord(5, "user/message", `{"id":"x","role":"user","source":{"kind":"user"},"content":[]}`)
			r.Event.SourceEventSeqs = json.RawMessage(`[null]`)
			return r
		}()},
		{"sequence gap", dshTestRecord(6, "turn/start", `{"turn":1}`)},
		{"duplicate sequence", dshTestRecord(4, "turn/start", `{"turn":1}`)},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns, parts, err := projectDSHHistory("s", []dshRecord{prefix, test.bad})
			if !errors.Is(err, errDSHPartialHistory) || len(parts) != 1 || parts[0].Text != "available" || len(turns) != 1 {
				t.Fatalf("err=%v turns=%+v parts=%+v", err, turns, parts)
			}
		})
	}
	ignorable := dshTestRecord(5, "future/informational", `{}`)
	ignorable.Event.Ignorable = true
	ignorable.Event.SurfaceOp = json.RawMessage(`{"future":"opaque"}`)
	_, parts, err := projectDSHHistory("s", []dshRecord{prefix, ignorable})
	if err != nil || len(parts) != 1 {
		t.Fatalf("ignorable event err=%v parts=%+v", err, parts)
	}
}

func TestDSHProjectionTurnOutcomesAndPageBoundary(t *testing.T) {
	for _, test := range []struct {
		reason string
		status chatmodel.SessionStatus
	}{
		{`{"kind":"completed"}`, chatmodel.StatusCompleted},
		{`{"kind":"aborted","reason":{"kind":"user"}}`, chatmodel.StatusStopped},
		{`{"kind":"interrupted"}`, chatmodel.StatusInterrupted},
		{`{"kind":"forked"}`, chatmodel.StatusInterrupted},
		{`{"kind":"error","error":{"message":"offline","code":"UNKNOWN"}}`, chatmodel.StatusFailed},
		{`{"kind":"max-tokens"}`, chatmodel.StatusFailed},
		{`{"kind":"blocked"}`, chatmodel.StatusFailed},
	} {
		t.Run(test.reason, func(t *testing.T) {
			records := []dshRecord{
				dshTestRecord(20, "user/message", `{"id":"u","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"input"}]}`),
				dshTestRecord(21, "assistant/attempt", `{"turn":3,"step":0,"stream":[{"type":"text-chunks","time0":1,"index":0,"dt":[],"texts":["failed attempt is not history"]}]}`),
				dshTestRecord(22, "turn/end", `{"turn":3,"reason":`+test.reason+`}`),
			}
			turns, parts, err := projectDSHHistory("s", records)
			if err != nil || len(turns) != 1 || len(parts) != 1 || turns[0].Status != test.status || turns[0].PartEnd != 1 || turns[0].NativePromptID != "u" {
				t.Fatalf("err=%v turns=%+v parts=%+v", err, turns, parts)
			}
		})
	}
}

func TestDSHProjectionGlobalTurnRanges(t *testing.T) {
	records := []dshRecord{
		dshTestRecord(0, "turn/start", `{"turn":0}`),
		dshTestRecord(1, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`),
		dshTestRecord(2, "turn/start", `{"turn":1}`),
		dshTestRecord(3, "user/message", `{"id":"u1","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"first"}]}`),
		dshTestRecord(4, "assistant/message", `{"turn":1,"step":0,"message":{"id":"a1","role":"assistant","content":[{"type":"text","text":"answer"}]}}`),
		dshTestRecord(5, "turn/end", `{"turn":1,"reason":{"kind":"completed"}}`),
		dshTestRecord(6, "turn/start", `{"turn":2}`),
		dshTestRecord(7, "user/message", `{"id":"u2","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"second"},{"type":"text","text":" input"}]}`),
		// A late result is still owned by turn 1 and must stay in its range.
		dshTestRecord(8, "tool/result", `{"turn":1,"step":0,"message":{"id":"r1","role":"tool","toolCallId":"late","content":[{"type":"text","text":"late result"}]}}`),
		dshTestRecord(9, "turn/end", `{"turn":2,"reason":{"kind":"completed"}}`),
	}
	turns, parts, err := projectDSHHistory("s", records)
	if err != nil || len(turns) != 3 || len(parts) != 5 {
		t.Fatalf("err=%v turns=%+v parts=%+v", err, turns, parts)
	}
	wantRanges := [][3]int{{0, 0, 0}, {0, 1, 3}, {3, 5, 5}}
	for index, turn := range turns {
		if [3]int{turn.PartStart, turn.InputEnd, turn.PartEnd} != wantRanges[index] || len(turn.Parts) != turn.PartEnd-turn.PartStart || len(turn.Parts) > 0 && !reflect.DeepEqual(turn.Parts, parts[turn.PartStart:turn.PartEnd]) {
			t.Fatalf("turn %d has inconsistent global range: %+v", index, turn)
		}
		for _, part := range turn.Parts {
			if part.NativeTurnID != turn.NativeTurnID {
				t.Fatalf("part owner=%q turn owner=%q", part.NativeTurnID, turn.NativeTurnID)
			}
		}
	}
}

func TestDSHStreamCompactProjection(t *testing.T) {
	chunks := dshTestJSON(
		`{"type":"reasoning-chunks","time0":10,"index":8,"dt":[2],"texts":["think ","first"]}`,
		`{"type":"text-chunks","time0":20,"index":2,"dt":[-1],"texts":["hel","lo "]}`,
		`{"type":"text-chunks","time0":23,"index":2,"dt":[],"texts":["world"]}`,
		`{"type":"tool-call-chunks","time0":24,"index":5,"dt":[1],"id":"call","name":"read","args":["{\"path\":","\"x\"}"]}`,
		`{"type":"chunk","time":30,"chunk":{"type":"block-end","index":2,"block":{"type":"text","text":"authoritative"}}}`,
		`{"type":"chunk","time":31,"chunk":{"type":"text-delta","index":2,"text":" ignored"}}`,
		`{"type":"chunk","time":32,"chunk":{"type":"finish","reason":{"kind":"tool-calls"}}}`,
	)
	parts, err := dshStreamParts("attempt", chunks)
	if err != nil || len(parts) != 3 || parts[0].Kind != "thinking" || parts[0].Text != "think first" || parts[1].Text != "authoritative" || parts[2].Text != `{"path":"x"}` || parts[2].ID != "call" || parts[2].Name != "read" {
		t.Fatalf("err=%v parts=%+v", err, parts)
	}
	if !parts[0].Replace || !parts[1].Replace || !parts[2].Replace || parts[0].Timestamp != 10 || parts[1].Timestamp != 20 {
		t.Fatalf("snapshot semantics=%+v", parts)
	}
	before, _ := dshStreamParts("attempt", chunks[:2])
	if before[0].ID != parts[0].ID || before[1].ID != parts[1].ID || before[1].Text != "hello " {
		t.Fatalf("unstable streaming identity: before=%+v after=%+v", before, parts)
	}
	other, _ := dshStreamParts("other-attempt", chunks)
	if parts[0].ID == other[0].ID || parts[2].ID != other[2].ID {
		t.Fatal("attempt IDs must qualify block identities while preserving native calls")
	}
}

func TestDSHStreamRawChunksAndPartialError(t *testing.T) {
	chunks := dshTestJSON(
		`{"type":"block-start","index":3,"blockType":"text"}`,
		`{"type":"text-delta","index":3,"text":"safe prefix"}`,
		`{"type":"reasoning-delta","index":1,"text":"reason"}`,
	)
	parts, err := dshStreamParts("a", chunks)
	if err != nil || len(parts) != 2 || parts[0].Text != "safe prefix" || parts[1].Text != "reason" {
		t.Fatalf("err=%v parts=%+v", err, parts)
	}
	for _, invalid := range []string{
		`{"type":"text-chunks","time0":10,"index":3,"dt":[],"texts":["x","y"]}`,
		`{"type":"text-chunks","time0":9007199254740991,"index":3,"dt":[1],"texts":["x","y"]}`,
		`{"type":"text-chunks","time0":10,"index":3,"dt":[],"texts":[null]}`,
		`{"type":"text-chunks","time0":10,"index":3,"dt":[null],"texts":["x","y"]}`,
		`{"type":"text-chunks","time0":10,"index":3,"dt":[],"texts":["x"],"future":true}`,
		`{"type":"tool-call-chunks","time0":10,"index":4,"dt":[],"args":["{}"],"id":"c","name":null}`,
		`{"type":"unknown"}`,
		`{"type":"tool-call-delta","index":4,"id":"call"}`,
		`{"type":"reasoning-delta","index":3,"text":"wrong type"}`,
	} {
		partial, partialErr := dshStreamParts("a", append(append([]json.RawMessage{}, chunks...), json.RawMessage(invalid)))
		if !errors.Is(partialErr, errDSHPartialStream) || !reflect.DeepEqual(parts, partial) {
			t.Fatalf("invalid=%s err=%v parts=%+v", invalid, partialErr, partial)
		}
	}
}

func TestDSHStreamAttachmentWaitsForCompleteBlock(t *testing.T) {
	chunks := dshTestJSON(
		`{"type":"block-start","index":0,"blockType":"image"}`,
		`{"type":"block-end","index":0,"block":{"type":"image","attachment":{"attachmentId":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","name":"photo.png","mediaType":"image/png","bytes":12,"width":1,"height":1}}}`,
	)
	parts, err := dshStreamParts("a", chunks[:1])
	if err != nil || len(parts) != 0 {
		t.Fatalf("unassembled attachment err=%v parts=%+v", err, parts)
	}
	parts, err = dshStreamParts("a", chunks)
	if err != nil || len(parts) != 1 || parts[0].Text != "[image] photo.png" || parts[0].ImageURL != "" || parts[0].FilePath != "" {
		t.Fatalf("attachment err=%v parts=%+v", err, parts)
	}
}

func TestDSHProjectionUnsupportedNativeAttachmentsRemainReadable(t *testing.T) {
	for _, test := range []struct {
		name, kind string
		ref        chatmodel.AttachmentNative
	}{
		{"oversize-file", "file", chatmodel.AttachmentNative{ID: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "large.txt", Bytes: 20 << 20}},
		{"oversize-image", "image", chatmodel.AttachmentNative{ID: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "large.png", MediaType: "image/png", Bytes: 100, Width: 6000, Height: 6000}},
		{"image-without-dimensions", "image", chatmodel.AttachmentNative{ID: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "photo.png", MediaType: "image/png", Bytes: 100}},
	} {
		t.Run(test.name, func(t *testing.T) {
			block, err := json.Marshal(map[string]any{"type": test.kind, "attachment": test.ref})
			if err != nil {
				t.Fatal(err)
			}
			records := []dshRecord{
				dshTestRecord(0, "turn/start", `{"turn":0}`),
				dshTestRecord(1, "user/message", fmt.Sprintf(`{"id":"human","role":"user","source":{"kind":"user"},"content":[%s]}`, block)),
				dshTestRecord(2, "assistant/message", `{"turn":0,"step":0,"message":{"id":"call-message","role":"assistant","content":[{"type":"tool-call","id":"call","name":"read","arguments":"{}"}]}}`),
				dshTestRecord(3, "tool/result", fmt.Sprintf(`{"turn":0,"step":0,"message":{"id":"result","role":"tool","toolCallId":"call","content":[%s]}}`, block)),
				dshTestRecord(4, "assistant/message", `{"turn":0,"step":1,"message":{"id":"answer","role":"assistant","content":[{"type":"text","text":"done"}]}}`),
				dshTestRecord(5, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`),
			}
			turns, parts, err := projectDSHHistory("native-session", records)
			if err != nil || len(turns) != 1 || len(parts) != 4 || turns[0].Status != chatmodel.StatusCompleted || turns[0].Reply != "done" {
				t.Fatalf("unsupported attachment interrupted history: err=%v turns=%+v parts=%+v", err, turns, parts)
			}
			want := "[" + test.kind + "] " + test.ref.Name
			if parts[0].Text != want || parts[0].NativeAttachment != nil || parts[0].Attachment != nil || parts[2].Text != want {
				t.Fatalf("unsupported attachment placeholder was lost or became downloadable: %+v", parts)
			}
		})
	}
}

func TestDSHStreamTruncatedCallsAreNotExecutable(t *testing.T) {
	for _, finish := range []string{"max-tokens", "aborted", "error"} {
		chunks := dshTestJSON(
			`{"type":"text-delta","index":0,"text":"visible"}`,
			`{"type":"tool-call-delta","index":1,"id":"call","name":"read","argumentsDelta":"{"}`,
			`{"type":"finish","reason":{"kind":"`+finish+`"}}`,
		)
		parts, err := dshStreamParts("a", chunks)
		if err != nil || len(parts) != 1 || parts[0].Text != "visible" {
			t.Fatalf("finish=%s err=%v parts=%+v", finish, err, parts)
		}
	}
}
