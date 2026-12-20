package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestDSHSubagentCleanupConvergesAfterLateDescendants(t *testing.T) {
	f := newDSHSubagentFixture(t)
	_, tracker := reserveDSHSubagentTracker(t, f)
	if err := tracker.seedBeforePrompt(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.child("root", "first", true)
	f.child("foreign-root", "foreign", true)
	var once sync.Once
	var next sync.Once
	overrideDSHSubagentRPC(t, f, func(method string, args map[string]json.RawMessage) (any, bool) {
		if method == "subagents/interruptByUser" {
			var id string
			json.Unmarshal(args["childSessionId"], &id)
			if id == "first" {
				once.Do(func() { f.child("first", "late", true) })
			}
			if id == "late" {
				next.Do(func() { f.child("late", "last", true) })
			}
		}
		return nil, false
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := tracker.interruptOwnedChildren(ctx); err != nil {
		t.Fatal(err)
	}
	f.base.mu.Lock()
	defer f.base.mu.Unlock()
	for _, id := range []string{"first", "late", "last"} {
		if f.base.pending[id] {
			t.Fatalf("late descendant %s survived successful cleanup", id)
		}
	}
	if !f.base.pending["foreign"] {
		t.Fatal("cleanup stopped unrelated work")
	}
}

func TestDSHSubagentLiveProjectionRetractsReplacedSurface(t *testing.T) {
	f := dshHistorySubagentFixture(t)
	f.child("root", "child", false)
	f.base.records["child"] = dshHistoryChildRecords("SHADOWED_SUMMARY", "completed")
	_, tracker := reserveDSHSubagentTracker(t, f)
	child := &dshTrackedSubagent{entry: dshCatalogEntry{ID: "child", Mode: "continuable", Name: "worker"}, parentID: "root", cursor: -1, startCursor: -1}
	tracker.tracked["child"], tracker.order = child, []string{"child"}
	address := dshSubagentAddress("root", "child", "continuable")
	if err := tracker.sampleChild(child, address); err != nil {
		t.Fatal(err)
	}
	if card := tracker.taskParts()[0]; card.Native.Task.Summary != "SHADOWED_SUMMARY" || card.Native.Task.ToolUses != 1 {
		t.Fatalf("initial card=%+v", card)
	}
	replacement := dshTestRecord(8, "user/message", `{"id":"checkpoint","role":"user","source":{"kind":"context"},"content":[{"type":"text","text":"private checkpoint"}]}`)
	replacement.Event.SurfaceOp = json.RawMessage(`{"op":"replace","startSeq":3,"endSeq":6}`)
	replacement.Event.SourceEventSeqs = json.RawMessage(`[3,5,6]`)
	f.base.publish("child", []dshRecord{replacement})
	if err := tracker.sampleChild(child, address); err != nil {
		t.Fatal(err)
	}
	card := tracker.taskParts()[0]
	if card.Native.Task.Summary != "" || card.Native.Task.ToolUses != 0 || len(card.Native.Task.Steps) != 0 || strings.Contains(card.Text, "SHADOWED") || strings.Contains(card.Text, "checkpoint") {
		t.Fatalf("replaced surface survived live projection: %+v", card)
	}
	if card.Native.Status != chatmodel.ToolCompleted || card.Native.Task.Prompt != "inspect component" {
		t.Fatalf("replacement damaged current work: %+v", card)
	}
}

func TestDSHSubagentSnapshotIncompleteNeverAdvancesObservation(t *testing.T) {
	for _, fault := range []string{"missing-cursor", "missing-records", "null-records", "missing-more", "missing-tail", "missing-middle", "missing-head", "empty"} {
		t.Run(fault, func(t *testing.T) {
			f := newDSHSubagentFixture(t)
			f.child("root", "child", false)
			f.base.records["child"] = dshHistoryChildRecords("MUST_NOT_COMPLETE", "completed")
			original := f.base.followSnapshot
			f.base.followSnapshot = func(id string, frame map[string]any) {
				original(id, frame)
				if id != "child" {
					return
				}
				records := frame["records"].([]dshRecord)
				switch fault {
				case "missing-cursor":
					delete(frame, "cursor")
				case "missing-records":
					delete(frame, "records")
				case "null-records":
					frame["records"] = nil
				case "missing-more":
					delete(frame, "hasMore")
				case "missing-tail":
					frame["records"] = records[:len(records)-1]
				case "missing-middle":
					frame["records"] = append(append([]dshRecord{}, records[:4]...), records[5:]...)
				case "missing-head":
					frame["records"] = records[1:]
				case "empty":
					frame["records"] = []dshRecord{}
				}
			}
			_, tracker := reserveDSHSubagentTracker(t, f)
			child := &dshTrackedSubagent{entry: dshCatalogEntry{ID: "child", Mode: "continuable"}, parentID: "root", owned: true, cursor: -1, startCursor: -1}
			tracker.tracked["child"], tracker.ownedIDs["child"] = child, true
			err := tracker.sampleChild(child, dshSubagentAddress("root", "child", "continuable"))
			if err == nil || child.cursor != -1 || child.verified {
				t.Fatalf("incomplete snapshot was acknowledged: cursor=%d verified=%v error=%v", child.cursor, child.verified, err)
			}
			tracker.markChildUnavailable(child, err)
			if running, err := tracker.hasRunningOwnedChildren(t.Context()); !running && err == nil {
				t.Fatal("parent was allowed to complete after an incomplete child snapshot")
			}
		})
	}
}

func TestDSHSubagentCallbackFailureSurvivesSamplingAndCleanup(t *testing.T) {
	f := newDSHSubagentFixture(t)
	f.child("root", "child", false)
	f.base.records["child"] = dshHistoryChildRecords("summary", "completed")
	_, tracker := reserveDSHSubagentTracker(t, f)
	failure := errors.New("task storage failed")
	tracker.emit = func(AgentEvent) error { return failure }
	child := &dshTrackedSubagent{entry: dshCatalogEntry{ID: "child", Mode: "continuable"}, parentID: "root", cursor: -1, startCursor: -1}
	address := dshSubagentAddress("root", "child", "continuable")
	if err := tracker.sampleChild(child, address); err != nil {
		t.Fatal(err)
	}
	tracker.emit = func(AgentEvent) error { return nil }
	if err := tracker.sampleChild(child, address); err != nil {
		t.Fatal(err)
	}
	tracker.settleChildStop(child, false)
	if !errors.Is(tracker.callbackError(), failure) {
		t.Fatal("successful observation or cleanup erased callback failure")
	}
}

func TestDSHSubagentCallbackFailurePropagatesFromRun(t *testing.T) {
	for _, mode := range []string{"continuable", "external"} {
		t.Run(mode, func(t *testing.T) {
			f := newDSHSubagentFixture(t)
			r := f.base.runner(t)
			failure := errors.New("task delivery failed")
			f.base.promptRecords = func(id string, start int64, request string) []dshRecord {
				if mode == "continuable" {
					f.child(id, "child", false)
					f.base.mu.Lock()
					f.base.records["child"] = dshHistoryChildRecords("summary", "completed")
					f.base.mu.Unlock()
				} else {
					f.mu.Lock()
					f.catalogs[id] = []dshCatalogEntry{{ID: "child", Mode: mode, CreatedAt: 1000}}
					f.mu.Unlock()
				}
				return []dshRecord{
					dshTestRecord(start, "turn/start", `{"turn":0}`),
					dshTestRecord(start+1, "user/message", `{"id":"input","role":"user","source":{"kind":"user","rpcId":"`+request+`"},"content":[{"type":"text","text":"root prompt"}]}`),
					dshTestRecord(start+2, "subagent/catalog", fmt.Sprintf(`{"version":3,"childId":"child","childCreatedAt":1000,"mode":%q}`, mode)),
					dshTestRecord(start+3, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`),
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			_, err := r.Run(ctx, AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.base.cwd, Prompt: "root prompt"}, func(event AgentEvent) error {
				if event.Part != nil && event.Part.Native != nil && event.Part.Native.Kind == "task" {
					return failure
				}
				return nil
			})
			if !errors.Is(err, failure) {
				t.Fatalf("Run swallowed task callback error: %v", err)
			}
		})
	}
}

func TestDSHSubagentQuiescentCleanupBeforeOpeningNeverInventsRunning(t *testing.T) {
	f := newDSHSubagentFixture(t)
	f.child("root", "child", false)
	f.base.records["child"] = dshHistoryChildRecords("summary", "completed")
	opening, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	original := f.base.followSnapshot
	var once sync.Once
	f.base.followSnapshot = func(id string, frame map[string]any) {
		original(id, frame)
		if id == "child" {
			once.Do(func() { close(opening); <-release })
		}
	}
	_, tracker := reserveDSHSubagentTracker(t, f)
	tracker.trackChild("root", dshCatalogEntry{ID: "child", Mode: "continuable"}, 1, true)
	select {
	case <-opening:
	case <-time.After(2 * time.Second):
		t.Fatal("snapshot did not start")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := tracker.interruptOwnedChildren(ctx); err != nil {
		t.Fatal(err)
	}
	card := tracker.taskParts()[0]
	if card.Native.Status != "unknown" || card.Native.Task.WorkState != "idle" {
		t.Fatalf("unobserved quiescent work received invented status: %+v", card)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.interrupts) != 0 {
		t.Fatal("already quiescent work was interrupted")
	}
}

func TestDSHSubagentApprovalTargetIgnoresUnrelatedHistory(t *testing.T) {
	for _, nested := range []bool{false, true} {
		t.Run(fmt.Sprint(nested), func(t *testing.T) {
			f := newDSHSubagentFixture(t)
			for i := range 150 {
				f.child("root", fmt.Sprintf("history-%d", i), false)
			}
			parent := "root"
			if nested {
				f.child("root", "parent", true)
				parent = "parent"
			}
			f.child(parent, "target", true)
			var mu sync.Mutex
			unrelatedReads := 0
			overrideDSHSubagentRPC(t, f, func(method string, args map[string]json.RawMessage) (any, bool) {
				var request struct {
					SessionID string
					Address   struct{ ChildSessionID string }
				}
				json.Unmarshal(args["request"], &request)
				if method == "session/page" || method == "session/state" || method == "session/projections" {
					time.Sleep(10 * time.Millisecond)
				}
				if method == "session/page" && strings.HasPrefix(request.Address.ChildSessionID, "history-") || method == "session/state" && strings.HasPrefix(request.SessionID, "history-") {
					mu.Lock()
					unrelatedReads++
					mu.Unlock()
				}
				return nil, false
			})
			r := f.base.runner(t)
			q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.base.cwd,
				Approve: func(context.Context, chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
					return chatmodel.ApprovalResponse{Decision: "allow"}, nil
				}}
			chat, turnCtx, release, err := r.reserve(t.Context(), q)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			if err := r.bind(q, chat, "root"); err != nil {
				t.Fatal(err)
			}
			approve, resolved, owner := r.resolveChildForEvent(turnCtx, r.host.client, "target")
			if approve == nil || resolved != turnCtx || owner == nil || owner.parentSessionID != parent {
				t.Fatalf("healthy approval target was lost: owner=%+v", owner)
			}
			if err := r.checkChildInteraction(turnCtx, r.host.client, "target", owner); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if unrelatedReads != 0 {
				t.Fatalf("approval inspected %d unrelated histories/states", unrelatedReads)
			}
		})
	}
}
