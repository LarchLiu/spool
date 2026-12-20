package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

// 覆盖实际 HTTP 信封而非复制生产归属或授权逻辑。
func overrideDSHSubagentRPC(t *testing.T, f *dshSubagentFixture, override func(string, map[string]json.RawMessage) (any, bool)) {
	t.Helper()
	original := f.base.server.Config.Handler
	f.base.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			original.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(body))
		var request struct {
			RPCID   string `json:"rpcId"`
			Method  string `json:"method"`
			Payload struct {
				Args map[string]json.RawMessage `json:"args"`
			} `json:"payload"`
		}
		if json.Unmarshal(body, &request) == nil {
			if value, ok := override(request.Method, request.Payload.Args); ok {
				json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": request.RPCID, "result": map[string]any{"ok": true, "value": value}})
				return
			}
		}
		original.ServeHTTP(w, r)
	})
}

func reserveDSHSubagentTracker(t *testing.T, f *dshSubagentFixture) (*DSHRunner, *dshSubagentTracker) {
	t.Helper()
	r := f.base.runner(t)
	q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.base.cwd}
	chat, _, release, err := r.reserve(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	if err := r.bind(q, chat, "root"); err != nil {
		t.Fatal(err)
	}
	tracker := newDSHSubagentTracker(r, r.host.client, q.ChatID, "root", func(AgentEvent) error { return nil })
	t.Cleanup(tracker.close)
	return r, tracker
}

func TestDSHSubagentUnknownHistoricalStateRejectsAdmission(t *testing.T) {
	f := newDSHSubagentFixture(t)
	f.child("root", "historical", true)
	f.badState = true
	_, tracker := reserveDSHSubagentTracker(t, f)
	if err := tracker.seedBeforePrompt(context.Background()); err == nil {
		t.Fatal("unconfirmed historical work was admitted")
	}
	if tracker.preExistingIdle["historical"] {
		t.Fatal("unconfirmed work was classified as idle")
	}
}

func TestDSHSubagentStopSignalsSiblingsBeforeSlowConfirmation(t *testing.T) {
	f := newDSHSubagentFixture(t)
	overrideDSHSubagentRPC(t, f, func(method string, args map[string]json.RawMessage) (any, bool) {
		var request struct {
			SessionID string `json:"sessionId"`
		}
		json.Unmarshal(args["request"], &request)
		if method == "session/state" && request.SessionID == "slow" {
			return map[string]any{"cursor": 0, "active": true, "running": true, "queue": []any{}, "pendingInput": []any{}}, true
		}
		return nil, false
	})
	_, tracker := reserveDSHSubagentTracker(t, f)
	if err := tracker.seedBeforePrompt(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.child("root", "slow", true)
	f.child("root", "fast", true)
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	if err := tracker.interruptOwnedChildren(ctx); err == nil {
		t.Fatal("slow child stop was falsely confirmed")
	}
	f.mu.Lock()
	seen := map[string]bool{}
	for _, id := range f.interrupts {
		seen[id] = true
	}
	f.mu.Unlock()
	if !seen["slow"] || !seen["fast"] {
		t.Fatalf("not all children received a signal: %v", seen)
	}
	f.base.mu.Lock()
	fastRunning := f.base.pending["fast"]
	f.base.mu.Unlock()
	if fastRunning {
		t.Fatal("slow sibling blocked fast child stop")
	}
}

func TestDSHSubagentStopUsesAddressProofBeforeFollowOpening(t *testing.T) {
	f := newDSHSubagentFixture(t)
	_, tracker := reserveDSHSubagentTracker(t, f)
	if err := tracker.seedBeforePrompt(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.child("root", "late", true)
	opening := make(chan struct{})
	release := make(chan struct{})
	original := f.base.followSnapshot
	var once sync.Once
	f.base.followSnapshot = func(id string, frame map[string]any) {
		original(id, frame)
		if id == "late" {
			once.Do(func() { close(opening); <-release })
		}
	}
	defer close(release)
	tracker.trackChild("root", dshCatalogEntry{ID: "late", Mode: "continuable"}, 1, true)
	select {
	case <-opening:
	case <-time.After(3 * time.Second):
		t.Fatal("child follow did not open")
	}
	tracker.mu.Lock()
	verified := tracker.tracked["late"].verified
	tracker.mu.Unlock()
	if verified {
		t.Fatal("fixture did not delay follow verification")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := tracker.interruptOwnedChildren(ctx); err != nil {
		t.Fatal(err)
	}
	parts := tracker.taskParts()
	if len(parts) != 1 || parts[0].Native.Status != "stopped" {
		t.Fatalf("final stop card=%+v", parts)
	}
	// 模拟在停止确认后到达的旧开始事件与旧 Running 采样。
	child := tracker.tracked["late"]
	tracker.applyChildEvent(child, dshTestRecord(1, "turn/start", `{"turn":0}`).Event, false)
	tracker.applyChildState(child, dshSessionState{Active: true, Running: true, Cursor: 0})
	parts = tracker.taskParts()
	if parts[0].Native.Status != "stopped" {
		t.Fatal("stale observer revived running task")
	}
}

func TestDSHSubagentFinalCleanupSupersedesTransientFailure(t *testing.T) {
	f := newDSHSubagentFixture(t)
	var mu sync.Mutex
	attempts := 0
	overrideDSHSubagentRPC(t, f, func(method string, _ map[string]json.RawMessage) (any, bool) {
		if method != "subagents/interruptByUser" {
			return nil, false
		}
		mu.Lock()
		attempts++
		first := attempts == 1
		mu.Unlock()
		if first {
			return map[string]any{"accepted": false}, true
		}
		return nil, false
	})
	r := f.base.runner(t)
	q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.base.cwd, Prompt: "root prompt"}
	f.base.promptRecords = func(id string, start int64, request string) []dshRecord {
		f.child(id, "owned", true)
		return []dshRecord{
			dshTestRecord(start, "turn/start", `{"turn":0}`),
			dshTestRecord(start+1, "user/message", `{"id":"input","role":"user","source":{"kind":"user","rpcId":"`+request+`"},"content":[{"type":"text","text":"root prompt"}]}`),
			dshTestRecord(start+2, "subagent/catalog", `{"version":3,"childId":"owned","mode":"continuable","name":"worker"}`),
			dshTestRecord(start+3, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`),
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		_, err := r.Run(ctx, q, func(event AgentEvent) error {
			if event.Part != nil && event.Part.ID == "dsh-subagent:owned" {
				select {
				case started <- struct{}{}:
				default:
				}
			}
			return nil
		})
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("run returned early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("child did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cleanup did not finish")
	}
	if state := r.Snapshot(q.ChatID); state.Cleanup != "" {
		t.Fatalf("resolved cleanup remained gated: %+v", state)
	}
	if _, _, release, err := r.reserve(context.Background(), q); err != nil {
		t.Fatalf("new admission failed: %v", err)
	} else {
		release()
	}
}

func TestDSHSubagentHostExitClearsOnlyLifecycleCleanup(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		t.Run(fmt.Sprint(mixed), func(t *testing.T) {
			r := NewDSHRunner()
			rootErr := errors.New("root input identity is unknown")
			childErr := &dshSubagentCleanupError{err: ErrDSHSubagentStopUnconfirmed}
			err := errors.Join(childErr, &DSHMCPBridgeError{Code: "cleanup_unverified"})
			if mixed {
				err = errors.Join(err, rootErr)
			}
			q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH}
			r.chats[q.ChatID] = &dshChat{cleanupErr: err, state: chatmodel.AgentState{Cleanup: "cleanup_unverified", Status: "unavailable"}}
			r.clearBridgeCleanupStateLocked()
			_, _, release, admissionErr := r.reserve(context.Background(), q)
			if mixed {
				if !errors.Is(admissionErr, rootErr) {
					t.Fatalf("lost root identity gate: %v", admissionErr)
				}
			} else {
				if admissionErr != nil {
					t.Fatal(admissionErr)
				}
				release()
			}
		})
	}
}

func TestDSHSubagentHistoricalNodeCountDoesNotBlockRunOrControl(t *testing.T) {
	f := newDSHSubagentFixture(t)
	for i := 0; i < dshSubagentMaxNodes+1; i++ {
		f.child("root", fmt.Sprintf("historical-%03d", i), false)
	}
	r := f.base.runner(t)
	q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, NativeSessionID: "root", WorkingDirectory: f.base.cwd, Prompt: "next prompt"}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := r.Run(ctx, q, func(AgentEvent) error { return nil }); err != nil {
		t.Fatalf("historical nodes blocked ordinary prompt: %v", err)
	}
	tree, err := r.Subagents(ctx, q)
	if err != nil || len(tree.Subagents) != dshSubagentMaxNodes {
		t.Fatalf("bounded tree=%d error=%v", len(tree.Subagents), err)
	}
	if _, err := r.SelectSubagentModel(ctx, q, "historical-000", "fixture", "second", ""); err != nil {
		t.Fatalf("oldest omitted node could not be controlled: %v", err)
	}
}

func TestDSHSubagentSnapshotBudgetIsSharedAndReleased(t *testing.T) {
	f := newDSHSubagentFixture(t)
	f.child("root", "child", false)
	c := f.base.client(t)
	var mu sync.Mutex
	peak := 0
	original := f.base.followSnapshot
	f.base.followSnapshot = func(id string, frame map[string]any) {
		original(id, frame)
		c.mu.Lock()
		count := c.observers
		c.mu.Unlock()
		mu.Lock()
		peak = max(peak, count)
		mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for range dshSubagentMaxNodes + 1 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := dshOpenSubagentSnapshot(ctx, c, dshSubagentAddress("root", "child", "continuable"), 1); err != nil {
				t.Error(err)
			}
		}()
	}
	root, err := c.open(ctx, "session/follow", dshArgs(map[string]any{"address": map[string]any{"kind": "session", "sessionId": "root"}, "activate": false}))
	if err != nil {
		t.Fatal(err)
	}
	var opening dshFollowFrame
	if err := root.next(ctx, &opening); err != nil {
		t.Fatal(err)
	}
	root.close()
	wg.Wait()
	c.mu.Lock()
	remaining, observers := len(c.streams), c.observers
	c.mu.Unlock()
	if peak > dshObserverStreams || observers != 0 || remaining != 0 {
		t.Fatalf("peak=%d observers=%d streams=%d", peak, observers, remaining)
	}
}

func TestDSHSubagentReusedChildProjectsOnlyNewWork(t *testing.T) {
	f := newDSHSubagentFixture(t)
	f.child("root", "child", false)
	f.base.publish("child", []dshRecord{
		dshTestRecord(1, "turn/start", `{"turn":0}`),
		dshTestRecord(2, "user/message", `{"id":"a","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"检查 A"}]}`),
		dshTestRecord(3, "tool/call", `{"turn":0,"step":0,"callId":"a-call","name":"old-tool","arguments":"{}"}`),
		dshTestRecord(4, "assistant/message", `{"turn":0,"message":{"id":"a-out","role":"assistant","content":[{"type":"text","text":"旧摘要"}]}}`),
		dshTestRecord(5, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`),
	})
	_, tracker := reserveDSHSubagentTracker(t, f)
	if err := tracker.seedBeforePrompt(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.base.publish("child", []dshRecord{
		dshTestRecord(6, "turn/start", `{"turn":1}`),
		dshTestRecord(7, "user/message", `{"id":"b","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"检查 B"}]}`),
		dshTestRecord(8, "tool/call", `{"turn":1,"step":0,"callId":"b-call","name":"new-tool","arguments":"{}"}`),
		dshTestRecord(9, "assistant/message", `{"turn":1,"message":{"id":"b-out","role":"assistant","content":[{"type":"text","text":"新摘要"}]}}`),
		dshTestRecord(10, "turn/end", `{"turn":1,"reason":{"kind":"completed"}}`),
	})
	if err := tracker.syncDiscoveredOwnedChildren(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		parts := tracker.taskParts()
		if len(parts) == 1 && parts[0].Native.Task.Summary == "新摘要" {
			progress := parts[0].Native.Task
			if progress.Prompt != "检查 B" || progress.ToolUses != 1 || progress.LastTool != "new-tool" {
				t.Fatalf("old work leaked: %+v", progress)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("new child work missing: %+v", parts)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestDSHSubagentNativeTerminalReasonMapping(t *testing.T) {
	for reason, want := range map[string]string{"completed": chatmodel.ToolCompleted, "aborted": "stopped", "interrupted": "stopped", "forked": "stopped", "blocked": chatmodel.ToolFailed, "max-tokens": chatmodel.ToolFailed, "error": chatmodel.ToolFailed, "future": "unknown"} {
		t.Run(reason, func(t *testing.T) {
			tracker := &dshSubagentTracker{}
			child := &dshTrackedSubagent{task: newLiveTask("task", "worker")}
			tracker.applyChildEvent(child, dshTestRecord(0, "turn/end", `{"reason":{"kind":"`+reason+`"}}`).Event, false)
			if child.task.status != want {
				t.Fatalf("status=%s want=%s", child.task.status, want)
			}
		})
	}
}

func TestDSHSubagentNestedOwnershipConcurrentCatalogUpdates(t *testing.T) {
	f := newDSHSubagentFixture(t)
	f.child("root", "child", true)
	f.child("child", "nested", true)
	_, tracker := reserveDSHSubagentTracker(t, f)
	entry := dshCatalogEntry{ID: "child", Mode: "continuable"}
	tracker.trackChild("root", entry, 1, false)
	tracker.mu.Lock()
	child := tracker.tracked["child"]
	child.task = newLiveTask("task", "worker")
	tracker.mu.Unlock()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 100 {
			tracker.trackChild("root", entry, 1, true)
		}
	}()
	go func() {
		defer wg.Done()
		for range 100 {
			tracker.applyChildEvent(child, dshTestRecord(0, "subagent/catalog", `{"version":3,"childId":"nested","mode":"continuable"}`).Event, false)
		}
	}()
	wg.Wait()
	tracker.mu.Lock()
	owned := tracker.tracked["child"].owned
	tracker.mu.Unlock()
	if !owned {
		t.Fatal("root ownership was lost")
	}
}
