package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

// 夹具调用生产原生历史入口与传输层，只保存 provider 所有的日志；
// 不依赖 AgentResult、App completion bridge 或 Spool 正文存储，
// 不迁移 provider，也不激活冷子会话。
func dshHistorySubagentFixture(t *testing.T) *dshSubagentFixture {
	t.Helper()
	s := newDSHSubagentFixture(t)
	original := s.base.server.Config.Handler
	s.base.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/session/events" {
			original.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil {
			t.Error(err)
			return
		}
		var envelope struct {
			RPCID   string `json:"rpcId"`
			Payload struct {
				Args map[string]json.RawMessage `json:"args"`
			} `json:"payload"`
		}
		var req struct {
			Address    struct{ Kind, SessionID, ParentSessionID, ChildSessionID, Mode string } `json:"address"`
			ThroughSeq int64                                                                   `json:"throughSeq"`
			BeforeSeq  int64                                                                   `json:"beforeSeq"`
		}
		if json.Unmarshal(body, &envelope) != nil || json.Unmarshal(envelope.Payload.Args["request"], &req) != nil || req.Address.Kind != "subagent" {
			r.Body = io.NopCloser(bytes.NewReader(body))
			original.ServeHTTP(w, r)
			return
		}
		s.mu.Lock()
		valid := s.parents[req.Address.ChildSessionID] == req.Address.ParentSessionID && s.modes[req.Address.ChildSessionID] == req.Address.Mode
		s.mu.Unlock()
		result := map[string]any{"ok": valid}
		if !valid {
			result["error"] = map[string]any{"code": "subagent/unauthorized", "message": "private-id /private/provider/history"}
		} else {
			s.base.mu.Lock()
			s.base.requests = append(s.base.requests, "session/events")
			s.base.args = append(s.base.args, envelope.Payload.Args)
			var page []dshRecord
			for _, record := range s.base.records[req.Address.ChildSessionID] {
				if record.Event.Seq <= req.ThroughSeq && record.Event.Seq < req.BeforeSeq {
					page = append(page, record)
				}
			}
			s.base.mu.Unlock()
			more := len(page) > 2
			page = page[max(0, len(page)-2):]
			result["value"] = map[string]any{"records": page, "hasMore": more}
		}
		json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": envelope.RPCID, "result": result})
	})
	follow := s.base.followSnapshot
	s.base.followSnapshot = func(id string, opening map[string]any) {
		follow(id, opening)
		s.mu.Lock()
		parent, mode := s.parents[id], s.modes[id]
		s.mu.Unlock()
		if parent == "" {
			return
		}
		// 为 follow 与 events 都模拟 Host validateAddress。
		// 共享夹具只提供 header，原本不核验子会话 mode。
		s.base.mu.Lock()
		var req struct {
			Address  struct{ Kind, ParentSessionID, ChildSessionID, Mode string }
			Activate bool
		}
		for i := len(s.base.opens) - 1; i >= 0; i-- {
			if s.base.opens[i].Endpoint != "session/follow" {
				continue
			}
			json.Unmarshal(s.base.opens[i].Args["request"], &req)
			if req.Address.ChildSessionID == id {
				break
			}
		}
		s.base.mu.Unlock()
		if req.Activate || req.Address.Kind != "subagent" || req.Address.ParentSessionID != parent || req.Address.Mode != mode {
			opening["type"] = "unavailable"
			opening["records"] = []dshRecord{}
			return
		}
		records := opening["records"].([]dshRecord)
		if len(records) > 2 {
			opening["records"] = records[len(records)-2:]
			opening["hasMore"] = true
		}
	}
	return s
}

func dshHistoryRootRecords(child string) []dshRecord {
	return []dshRecord{
		dshTestRecord(0, "turn/start", `{"turn":1}`),
		dshTestRecord(1, "user/message", `{"id":"root-input","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"root task"}]}`),
		dshTestRecord(2, "subagent/catalog", fmt.Sprintf(`{"version":3,"childId":%q,"childCreatedAt":1000,"mode":"continuable","name":"worker"}`, child)),
		dshTestRecord(3, "assistant/message", `{"turn":1,"step":0,"message":{"id":"root-answer","role":"assistant","content":[{"type":"text","text":"ROOT_REPLY_ONLY"}]}}`),
		dshTestRecord(4, "turn/end", `{"turn":1,"reason":{"kind":"completed"}}`),
		dshTestRecord(5, "turn/start", `{"turn":2}`),
		dshTestRecord(6, "user/message", `{"id":"later-input","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"later root task"}]}`),
		dshTestRecord(7, "assistant/message", `{"turn":2,"step":0,"message":{"id":"later-answer","role":"assistant","content":[{"type":"text","text":"LATER_ROOT_REPLY_ONLY"}]}}`),
		dshTestRecord(8, "turn/end", `{"turn":2,"reason":{"kind":"completed"}}`),
	}
}

func dshHistoryChildRecords(summary, reason string) []dshRecord {
	return []dshRecord{
		dshTestRecord(0, "subagent/descriptor", `{"version":3,"mode":"continuable","provider":"spawn","label":"worker"}`),
		dshTestRecord(1, "turn/start", `{"turn":1}`),
		dshTestRecord(2, "user/message", `{"id":"child-input","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"inspect component"}]}`),
		dshTestRecord(3, "assistant/message", `{"turn":1,"step":0,"message":{"id":"child-tools","role":"assistant","content":[{"type":"tool-call","id":"read-1","name":"read_file","arguments":"{\"path\":\"component.go\"}"}]}}`),
		dshTestRecord(4, "tool/call", `{"turn":1,"step":0,"callId":"read-1","name":"read_file","arguments":"{\"path\":\"component.go\"}"}`),
		dshTestRecord(5, "tool/result", `{"turn":1,"step":0,"message":{"id":"child-tool-result","role":"tool","toolCallId":"read-1","content":[{"type":"text","text":"private child tool body"}]}}`),
		dshTestRecord(6, "assistant/message", fmt.Sprintf(`{"turn":1,"step":1,"message":{"id":"child-answer","role":"assistant","content":[{"type":"text","text":%q}]}}`, summary)),
		dshTestRecord(7, "turn/end", fmt.Sprintf(`{"turn":1,"reason":{"kind":%q}}`, reason)),
	}
}

func dshHistoryCards(history DSHHistory) []chatmodel.Part {
	var cards []chatmodel.Part
	for _, part := range history.Parts {
		if part.Native != nil && part.Native.Kind == "task" {
			cards = append(cards, part)
		}
	}
	return cards
}

func dshAssertPassiveHistory(t *testing.T, s *dshSubagentFixture) {
	t.Helper()
	s.base.mu.Lock()
	defer s.base.mu.Unlock()
	for _, method := range s.base.requests {
		switch method {
		case "session/activate", "session/prompt", "session/create", "session/migrate", "subagents/interruptByUser", "subagents/selectModelByUser":
			t.Fatalf("history wrote or activated native state: %s", method)
		}
	}
	for _, open := range s.base.opens {
		if open.Endpoint != "session/follow" {
			continue
		}
		var req struct {
			Address  struct{ Kind string }
			Activate *bool
		}
		json.Unmarshal(open.Args["request"], &req)
		if req.Address.Kind == "subagent" && (req.Activate == nil || *req.Activate) {
			t.Fatalf("history could activate a cold child: %s", open.Args["request"])
		}
	}
}

func TestDSHSubagentHistorySurvivesRereadAndRunnerRestart(t *testing.T) {
	s := dshHistorySubagentFixture(t)
	s.child("root", "child", false)
	s.mu.Lock()
	s.catalogs["root"][0].Name = "worker"
	s.mu.Unlock()
	s.base.records["root"] = dshHistoryRootRecords("child")
	s.base.records["child"] = dshHistoryChildRecords("CHILD_SUMMARY_ONLY", "completed")
	if time.Now().UnixMilli()-s.base.records["child"][7].Event.Time <= 30_000 {
		t.Fatal("fixture must be older than the completion bridge lifetime")
	}
	runner := s.base.runner(t)
	first, err := runner.History(t.Context(), "root")
	if err != nil {
		t.Fatal(err)
	}
	cards := dshHistoryCards(first)
	if len(cards) != 1 || cards[0].Native.Status != chatmodel.ToolCompleted || cards[0].Native.Task.WorkState != "idle" || cards[0].Native.Task.Summary != "CHILD_SUMMARY_ONLY" || cards[0].Native.Task.ToolUses != 1 || cards[0].Native.Task.LastTool != "read_file" || cards[0].Native.DurationMs != 6 {
		t.Fatalf("native task was not rebuilt: %+v", cards)
	}
	if len(cards[0].Native.Task.Steps) != 2 || cards[0].Native.Task.Steps[0].Status != chatmodel.ToolCompleted {
		t.Fatalf("native child tools/messages lost: %+v", cards[0].Native.Task)
	}
	if len(first.Turns) != 2 || first.Turns[0].Reply != "ROOT_REPLY_ONLY" || first.Turns[1].Reply != "LATER_ROOT_REPLY_ONLY" || len(first.Turns[0].Parts) != 3 || len(first.Turns[1].Parts) != 2 || cards[0].NativeTurnID != first.Turns[0].NativeTurnID {
		t.Fatalf("card moved to a later reply or polluted root content: %+v", first.Turns)
	}
	for _, part := range first.Parts {
		if part.Native == nil && strings.Contains(part.Text, "CHILD_") {
			t.Fatal("child body polluted root transcript")
		}
	}
	for _, turn := range first.Turns {
		if !reflect.DeepEqual(turn.Parts, first.Parts[turn.PartStart:turn.PartEnd]) || turn.InputEnd != turn.PartStart+1 {
			t.Fatal("invalid global turn bounds")
		}
	}
	again, err := runner.History(t.Context(), "root")
	if err != nil || !reflect.DeepEqual(first, again) {
		t.Fatalf("reread changed task identity or facts: %v", err)
	}
	if err := runner.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := s.base.runner(t)
	after, err := restarted.History(t.Context(), "root")
	if err != nil || !reflect.DeepEqual(first, after) {
		t.Fatalf("restart lost native task projection: %v", err)
	}
	s.base.mu.Lock()
	s.base.records["child"][6] = dshHistoryChildRecords("UPDATED_CHILD_SUMMARY", "completed")[6]
	s.base.mu.Unlock()
	updated, err := restarted.History(t.Context(), "root")
	if err != nil || updated.Version == first.Version || updated.State.Cursor != first.State.Cursor || dshHistoryCards(updated)[0].Native.Task.Summary != "UPDATED_CHILD_SUMMARY" {
		t.Fatalf("child-only update did not invalidate root history version: %v %+v", err, updated)
	}
	dshAssertPassiveHistory(t, s)
}

func TestDSHSubagentHistoryUnavailableChildrenAreLocal(t *testing.T) {
	s := dshHistorySubagentFixture(t)
	for _, id := range []string{"good", "missing-private-id", "foreign-private-id", "unknown-private-id", "bad-private-id", "nested"} {
		parent := "root"
		if id == "nested" {
			parent = "good"
		}
		s.child(parent, id, false)
		s.base.records[id] = dshHistoryChildRecords("summary", "completed")
	}
	s.base.records["root"] = dshHistoryRootRecords("good")
	s.mu.Lock()
	for i := range s.catalogs["root"] {
		s.catalogs["root"][i].Name = "worker"
	}
	s.catalogs["root"][3].Mode = "unknown"
	s.parents["foreign-private-id"] = "another-root"
	s.catalogs["good"][0].Name = "nested worker"
	s.catalogs["good"] = append(s.catalogs["good"], dshCatalogEntry{ID: "root", Mode: "continuable", CreatedAt: 1000, Name: "cycle"})
	s.mu.Unlock()
	follow := s.base.followSnapshot
	s.base.followSnapshot = func(id string, opening map[string]any) {
		follow(id, opening)
		if id == "missing-private-id" {
			delete(opening, "header")
		}
	}
	s.base.records["bad-private-id"][6].Event.Data = json.RawMessage(`{"unexpected":"/private/provider/history"}`)
	history, err := s.base.runner(t).History(t.Context(), "root")
	if err != nil || history.Status != "available" || history.Turns[0].Reply != "ROOT_REPLY_ONLY" || history.Turns[1].Reply != "LATER_ROOT_REPLY_ONLY" {
		t.Fatalf("child failure erased normal root history: %v %+v", err, history)
	}
	cards := dshHistoryCards(history)
	if len(cards) != 7 {
		t.Fatalf("local diagnostic cards missing: %+v", cards)
	}
	for _, card := range cards {
		if strings.Contains(card.Text, "private-id") || strings.Contains(card.Text, "/private/") || strings.Contains(card.Text, "Parent:") {
			t.Fatalf("diagnostic exposed native identity/path: %s", card.Text)
		}
		if card.Native.Task.ID == "good" || card.Native.Task.ID == "nested" {
			if card.Native.Status != chatmodel.ToolCompleted {
				t.Fatal("unrelated valid child lost")
			}
		} else if card.Native.Status != "unknown" || card.Native.Task.WorkState != "unknown" {
			t.Fatalf("unsupported/missing child fabricated completion: %+v", card)
		}
	}
	dshAssertPassiveHistory(t, s)
}

func TestDSHSubagentHistoryOnlyLatestVisibleWork(t *testing.T) {
	for _, reason := range []string{"completed", "aborted", "error"} {
		t.Run(reason, func(t *testing.T) {
			s := dshHistorySubagentFixture(t)
			s.child("root", "child", false)
			s.base.records["root"] = dshHistoryRootRecords("child")
			older := dshHistoryChildRecords("OLD_CHILD_SUMMARY", "completed")
			newer := dshHistoryChildRecords("LATEST_CHILD_SUMMARY", reason)[1:]
			for i := range newer {
				newer[i].Event.Seq = int64(8 + i)
				newer[i].Event.Time = int64(2000 + i)
				newer[i].Event.Data = bytes.ReplaceAll(newer[i].Event.Data, []byte(`"turn":1`), []byte(`"turn":2`))
			}
			s.base.records["child"] = append(older, newer...)
			history, err := s.base.runner(t).History(t.Context(), "root")
			if err != nil {
				t.Fatal(err)
			}
			card := dshHistoryCards(history)[0]
			wantStatus := chatmodel.ToolCompleted
			if reason == "aborted" {
				wantStatus = "stopped"
			} else if reason == "error" {
				wantStatus = chatmodel.ToolFailed
			}
			if card.Native.Status != wantStatus || card.Native.Task.Summary != "LATEST_CHILD_SUMMARY" || card.Native.Task.ToolUses != 1 || len(card.Native.Task.Steps) != 2 || strings.Contains(card.Text, "OLD_CHILD_SUMMARY") || card.Native.Task.StartedAt != 2000 {
				t.Fatalf("latest native work was not independently folded: %+v", card)
			}
		})
	}
}

func TestDSHSubagentHistoryRejectsSourceGenerationChange(t *testing.T) {
	s := dshHistorySubagentFixture(t)
	s.child("root", "child", false)
	s.base.records["root"] = dshHistoryRootRecords("child")
	s.base.records["child"] = dshHistoryChildRecords("CHILD_SUMMARY", "completed")
	runner := s.base.runner(t)
	follow := s.base.followSnapshot
	s.base.followSnapshot = func(id string, opening map[string]any) {
		follow(id, opening)
		if id == "child" {
			runner.mu.Lock()
			runner.home = "/different/native-source"
			runner.mu.Unlock()
		}
	}
	history, err := runner.History(context.Background(), "root")
	if err == nil || len(history.Parts) != 0 || len(history.Turns) != 0 {
		t.Fatalf("old-generation task bodies were published: %+v %v", history, err)
	}
	dshAssertPassiveHistory(t, s)
}

func TestDSHSubagentHistoryCatalogOnlyActivityHasItsOwnOwner(t *testing.T) {
	s := dshHistorySubagentFixture(t)
	s.base.records["root"] = append(dshHistoryRootRecords("not-current"), dshTestRecord(9, "subagent/catalog", `{"version":3,"childId":"external","childCreatedAt":1000,"mode":"external","name":"external worker"}`))
	s.catalogs["root"] = []dshCatalogEntry{{ID: "external", Mode: "external", CreatedAt: 1000, Name: "external worker"}}
	history, err := s.base.runner(t).History(t.Context(), "root")
	if err != nil || len(history.Turns) != 3 || len(dshHistoryCards(history)) != 1 {
		t.Fatalf("catalog-only task activity lost: %+v %v", history, err)
	}
	activity := history.Turns[2]
	if activity.NativeTurnID != dshIdentity("root", "event", 9) || activity.Reply != "" || activity.Prompt != "" || activity.InputEnd != activity.PartStart || len(activity.Parts) != 1 || len(history.Turns[1].Parts) != 2 {
		t.Fatalf("catalog-only task was guessed into a root reply: %+v", history.Turns)
	}
	dshAssertPassiveHistory(t, s)
}

func TestDSHSubagentHistoryDoesNotResurrectReplacedChildSummary(t *testing.T) {
	s := dshHistorySubagentFixture(t)
	s.child("root", "child", false)
	s.base.records["root"] = dshHistoryRootRecords("child")
	child := dshHistoryChildRecords("SHADOWED_CHILD_SUMMARY", "completed")
	replacement := dshTestRecord(8, "user/message", `{"id":"checkpoint","role":"user","source":{"kind":"context"},"content":[{"type":"text","text":"private checkpoint"}]}`)
	replacement.Event.SurfaceOp = json.RawMessage(`{"op":"replace","startSeq":6,"endSeq":6}`)
	replacement.Event.SourceEventSeqs = json.RawMessage(`[6]`)
	s.base.records["child"] = append(child, replacement)
	history, err := s.base.runner(t).History(t.Context(), "root")
	if err != nil {
		t.Fatal(err)
	}
	card := dshHistoryCards(history)[0]
	if card.Native.Task.Summary != "" || strings.Contains(card.Text, "SHADOWED") || strings.Contains(card.Text, "checkpoint") || card.Native.Task.ToolUses != 1 || len(card.Native.Task.Steps) != 1 {
		t.Fatalf("shadowed child surface was resurrected: %+v", card)
	}
}

func TestDSHSubagentHistoryReusedChildDoesNotRewriteCreatingTurn(t *testing.T) {
	for _, repeatCatalog := range []bool{false, true} {
		t.Run(fmt.Sprintf("repeat-catalog=%v", repeatCatalog), func(t *testing.T) {
			s := dshHistorySubagentFixture(t)
			s.child("root", "child", false)
			s.base.records["root"] = dshHistoryRootRecords("child")
			if repeatCatalog {
				records := s.base.records["root"]
				repeated := dshTestRecord(7, "subagent/catalog", `{"version":3,"childId":"child","childCreatedAt":1000,"mode":"continuable","name":"worker","label":"updated label"}`)
				for i := 7; i < len(records); i++ {
					records[i].Event.Seq++
				}
				s.base.records["root"] = append(append(records[:7:7], repeated), records[7:]...)
			}
			older := dshHistoryChildRecords("CHILD_RESULT_FOR_A", "completed")
			newer := dshHistoryChildRecords("CHILD_RESULT_FOR_B", "completed")[1:]
			// rc.3 relay 只证明发送者会话，没有父回合身份，不能据此把复用挂到 A/B。
			for _, work := range [][]dshRecord{older, newer} {
				for i := range work {
					if work[i].Event.Type == "user/message" {
						work[i].Event.Data = bytes.ReplaceAll(work[i].Event.Data, []byte(`"source":{"kind":"user"}`), []byte(`"source":{"kind":"agent-message","form":"relay","senderSessionId":"root"}`))
					}
				}
			}
			for i := range newer {
				newer[i].Event.Seq = int64(len(older) + i)
				// 故意相同时间：日志回合身份及顺序有效，墙钟不能证明根 owner。
				newer[i].Event.Time = older[i+1].Event.Time
				newer[i].Event.Data = bytes.ReplaceAll(newer[i].Event.Data, []byte(`"turn":1`), []byte(`"turn":2`))
			}
			s.base.records["child"] = append(older, newer...)
			runner := s.base.runner(t)
			history, err := runner.History(t.Context(), "root")
			if err != nil {
				t.Fatal(err)
			}
			cards := dshHistoryCards(history)
			if len(cards) != 1 || cards[0].Native.Task.Summary != "CHILD_RESULT_FOR_B" || cards[0].NativeTurnID != dshIdentity("child", "turn", 2) {
				t.Fatalf("reuse overwrote the creating turn: %+v", cards)
			}
			if len(history.Turns) != 3 || len(history.Turns[0].Parts) != 2 || len(history.Turns[1].Parts) != 2 || history.Turns[0].Reply != "ROOT_REPLY_ONLY" || history.Turns[1].Reply != "LATER_ROOT_REPLY_ONLY" {
				t.Fatalf("unproven reuse was attributed to a root reply: %+v", history.Turns)
			}
			if cards[0].Native.Task.ID != "child" || strings.Contains(cards[0].Text, "CHILD_RESULT_FOR_A") {
				t.Fatal("latest work lost control routing or resurrected old work")
			}
			again, err := runner.History(t.Context(), "root")
			if err != nil || !reflect.DeepEqual(history, again) {
				t.Fatalf("reuse projection changed on reread: %v", err)
			}
			dshAssertPassiveHistory(t, s)
		})
	}
}

func TestDSHSubagentHistorySlowFirstChildDoesNotStarveSiblings(t *testing.T) {
	s := dshHistorySubagentFixture(t)
	for _, id := range []string{"slow", "healthy-a", "healthy-b"} {
		s.child("root", id, false)
		s.base.records[id] = dshHistoryChildRecords("SUMMARY_"+id, "completed")
	}
	s.base.records["root"] = dshHistoryRootRecords("slow")
	var healthyOnce, slowOnce sync.Once
	healthyBeforeTimeout, slowFinished := make(chan struct{}), make(chan struct{})
	original := s.base.server.Config.Handler
	s.base.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/session/events" {
			body, err := io.ReadAll(r.Body)
			r.Body.Close()
			if err != nil {
				t.Error(err)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			var envelope struct {
				Payload struct{ Args map[string]json.RawMessage }
			}
			var req struct {
				Address struct{ ChildSessionID string }
			}
			json.Unmarshal(body, &envelope)
			json.Unmarshal(envelope.Payload.Args["request"], &req)
			if req.Address.ChildSessionID == "slow" {
				<-r.Context().Done()
				slowOnce.Do(func() { close(slowFinished) })
				return
			}
			if strings.HasPrefix(req.Address.ChildSessionID, "healthy-") {
				select {
				case <-slowFinished:
				default:
					healthyOnce.Do(func() { close(healthyBeforeTimeout) })
				}
			}
		}
		original.ServeHTTP(w, r)
	})
	runner := s.base.runner(t)
	started := time.Now()
	history, err := runner.History(t.Context(), "root")
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed >= dshSubagentHistoryBudget {
		t.Fatalf("one slow node consumed the entire projection budget: %v", elapsed)
	}
	select {
	case <-healthyBeforeTimeout:
	default:
		t.Fatal("healthy siblings waited for the slow node to time out")
	}
	cards := dshHistoryCards(history)
	if len(cards) != 3 || cards[0].Native.Task.ID != "slow" || cards[0].Native.Status != "unknown" {
		t.Fatalf("slow failure was not local or order changed: %+v", cards)
	}
	for i, id := range []string{"healthy-a", "healthy-b"} {
		if card := cards[i+1]; card.Native.Task.ID != id || card.Native.Status != chatmodel.ToolCompleted || card.Native.Task.Summary != "SUMMARY_"+id {
			t.Fatalf("healthy sibling was starved: %+v", card)
		}
	}
	again, err := runner.History(t.Context(), "root")
	if err != nil || !reflect.DeepEqual(history, again) {
		t.Fatalf("concurrent projection changed order or digest: %v", err)
	}
	dshAssertPassiveHistory(t, s)
}

func TestDSHSubagentHistoryBoundsConcurrentReads(t *testing.T) {
	s := dshHistorySubagentFixture(t)
	for i := 0; i < dshSubagentHistoryConcurrency+2; i++ {
		id := fmt.Sprintf("worker-%d", i)
		s.child("root", id, false)
		s.base.records[id] = dshHistoryChildRecords("SUMMARY_"+id, "completed")
	}
	s.base.records["root"] = dshHistoryRootRecords("worker-0")
	var mu sync.Mutex
	var releaseOnce sync.Once
	release := make(chan struct{})
	active, peak := 0, 0
	original := s.base.server.Config.Handler
	s.base.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/session/events" {
			original.ServeHTTP(w, r)
			return
		}
		mu.Lock()
		active++
		peak = max(peak, active)
		if active == dshSubagentHistoryConcurrency {
			releaseOnce.Do(func() { close(release) })
		}
		mu.Unlock()
		defer func() {
			mu.Lock()
			active--
			mu.Unlock()
		}()
		select {
		case <-release:
			original.ServeHTTP(w, r)
		case <-r.Context().Done():
		}
	})
	history, err := s.base.runner(t).History(t.Context(), "root")
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	observed := peak
	mu.Unlock()
	if observed != dshSubagentHistoryConcurrency {
		t.Fatalf("reads were not concurrent and bounded: peak=%d", observed)
	}
	cards := dshHistoryCards(history)
	if len(cards) != dshSubagentHistoryConcurrency+2 {
		t.Fatalf("bounded workers lost siblings: %d", len(cards))
	}
	for i, card := range cards {
		id := fmt.Sprintf("worker-%d", i)
		if card.Native.Task.ID != id || card.Native.Status != chatmodel.ToolCompleted || card.Native.Task.Summary != "SUMMARY_"+id {
			t.Fatalf("worker result or order changed: %+v", card)
		}
	}
	dshAssertPassiveHistory(t, s)
}

func TestDSHSubagentHistoryCurrentCatalogRevokesOldMembership(t *testing.T) {
	s := dshHistorySubagentFixture(t)
	s.child("root", "child", false)
	s.base.records["root"] = dshHistoryRootRecords("child")
	s.base.records["child"] = dshHistoryChildRecords("MUST_NOT_READ", "completed")
	s.mu.Lock()
	delete(s.catalogs, "root")
	s.mu.Unlock()
	// 完整的空目录表示创建事件已不再授予子会话访问权。
	history, err := s.base.runner(t).History(t.Context(), "root")
	if err != nil || len(dshHistoryCards(history)) != 0 || history.Turns[0].Reply != "ROOT_REPLY_ONLY" {
		t.Fatalf("obsolete catalog membership leaked a child: %+v %v", history, err)
	}
	s.base.mu.Lock()
	defer s.base.mu.Unlock()
	for _, open := range s.base.opens {
		var req struct {
			Address struct{ ChildSessionID string }
		}
		json.Unmarshal(open.Args["request"], &req)
		if req.Address.ChildSessionID == "child" {
			t.Fatal("read child without a current parent catalog")
		}
	}
}
