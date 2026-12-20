package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

// 复用真实 mux/envelope 夹具，仅提供子 Agent 的持久目录与控制响应。
type dshSubagentFixture struct {
	base              *dshFixture
	mu                sync.Mutex
	catalogs          map[string][]dshCatalogEntry
	parents           map[string]string
	modes             map[string]string
	models            map[string]dshSelection
	interruptPolls    map[string]int
	interrupts        []string
	interruptRejected bool
	badState          bool
	stateOverride     json.RawMessage
	modelFailure      string
}

func newDSHSubagentFixture(t *testing.T) *dshSubagentFixture {
	f := newDSHFixture(t)
	s := &dshSubagentFixture{base: f, catalogs: map[string][]dshCatalogEntry{}, parents: map[string]string{}, modes: map[string]string{}, models: map[string]dshSelection{}, interruptPolls: map[string]int{}}
	original := f.server.Config.Handler
	f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api/remote.mux" {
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
		var envelope struct {
			RPCID, Method string
			Payload       struct{ Args map[string]json.RawMessage }
		}
		if json.Unmarshal(body, &envelope) != nil {
			original.ServeHTTP(w, r)
			return
		}
		var req struct {
			SessionID, ChildSessionID, Provider, Model, ReasoningEffort string
			Address                                                     struct{ Kind, SessionID, ChildSessionID, ParentSessionID, Mode string }
		}
		json.Unmarshal(envelope.Payload.Args["request"], &req)
		var value any
		var failure any
		s.mu.Lock()
		switch envelope.Method {
		case "session/list":
			value = map[string]any{"sessions": []any{}}
		case "session/projections":
			entries := s.catalogs[req.SessionID]
			if entries == nil {
				entries = []dshCatalogEntry{}
			}
			var selected any
			if current, ok := s.models[req.SessionID]; ok {
				selected = current
			}
			value = map[string]any{"kind": "sequenced", "asOfSeq": 0, "values": map[string]any{"workingDirectory": f.cwd, "subagentCatalog": entries, "modelSelection": map[string]any{"next": selected}, "permissions": map[string]any{"currentValue": "workspace-write"}}}
		case "session/page":
			id := req.Address.ChildSessionID
			if req.Address.Kind != "subagent" || s.parents[id] != req.Address.ParentSessionID || s.modes[id] != req.Address.Mode {
				failure = map[string]any{"code": "subagent/unauthorized", "message": "wrong parent or mode"}
			} else {
				f.mu.Lock()
				records := append([]dshRecord{}, f.records[id]...)
				f.mu.Unlock()
				value = map[string]any{"header": map[string]any{"id": id, "origin": "subagent", "parentSession": s.parents[id], "cwd": f.cwd, "version": 4}, "records": records, "cursor": len(records) - 1, "hasMore": false}
			}
		case "session/state":
			if s.stateOverride != nil {
				value = s.stateOverride
				break
			}
			if s.badState {
				value = map[string]any{}
				break
			}
			f.mu.Lock()
			if count := s.interruptPolls[req.SessionID]; count > 0 {
				s.interruptPolls[req.SessionID]--
				if count == 1 {
					f.pending[req.SessionID] = false
				}
			}
			value = map[string]any{"cursor": len(f.records[req.SessionID]) - 1, "active": true, "running": f.pending[req.SessionID], "queue": []any{}, "pendingInput": []any{}}
			f.mu.Unlock()
		case "subagents/interruptByUser":
			var id string
			json.Unmarshal(envelope.Payload.Args["childSessionId"], &id)
			s.interrupts = append(s.interrupts, id)
			if !s.interruptRejected {
				s.interruptPolls[id] = 3
			}
			value = map[string]any{"accepted": !s.interruptRejected}
		case "subagents/selectModelByUser":
			if s.modelFailure != "" {
				failure = map[string]any{"code": s.modelFailure, "message": "unconfirmed"}
			} else {
				selected := dshSelection{Provider: req.Provider, Model: req.Model, ReasoningEffort: req.ReasoningEffort}
				s.models[req.ChildSessionID] = selected
				value = map[string]any{"selected": selected}
			}
		default:
			s.mu.Unlock()
			original.ServeHTTP(w, r)
			return
		}
		s.mu.Unlock()
		f.mu.Lock()
		f.requests = append(f.requests, envelope.Method)
		f.args = append(f.args, envelope.Payload.Args)
		f.mu.Unlock()
		result := map[string]any{"ok": failure == nil, "value": value}
		if failure != nil {
			result["error"] = failure
			delete(result, "value")
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": envelope.RPCID, "result": result})
	})
	f.followSnapshot = func(id string, opening map[string]any) {
		s.mu.Lock()
		parent := s.parents[id]
		s.mu.Unlock()
		header := opening["header"].(map[string]any)
		if parent != "" {
			header["origin"] = "subagent"
			header["parentSession"] = parent
		} else {
			header["origin"] = ""
		}
	}
	return s
}

func (s *dshSubagentFixture) child(parent, id string, running bool) {
	s.mu.Lock()
	s.parents[id] = parent
	s.modes[id] = "continuable"
	s.catalogs[parent] = append(s.catalogs[parent], dshCatalogEntry{ID: id, Mode: "continuable", Name: id, CreatedAt: 1000})
	s.mu.Unlock()
	s.base.mu.Lock()
	s.base.records[id] = []dshRecord{dshTestRecord(0, "subagent/descriptor", `{"version":3,"mode":"continuable","provider":"spawn","label":"worker"}`)}
	s.base.pending[id] = running
	s.base.mu.Unlock()
}

func (s *dshSubagentFixture) event(event dshRemoteEvent) {
	s.base.mu.Lock()
	var targets []dshFixtureStream
	for _, stream := range s.base.streams {
		if stream.session == "" {
			targets = append(targets, stream)
		}
	}
	s.base.mu.Unlock()
	for _, target := range targets {
		s.base.send(target, event)
	}
}

func TestDSHSubagentOwnershipControlsAndStopConfirmation(t *testing.T) {
	f := newDSHSubagentFixture(t)
	f.child("root-a", "child-a", true)
	f.child("root-b", "child-b", true)
	r := f.base.runner(t)
	q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, NativeSessionID: "root-a", WorkingDirectory: f.base.cwd}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tree, err := r.Subagents(ctx, q)
	if err != nil || len(tree.Subagents) != 1 || tree.Subagents[0].ID != "child-a" {
		t.Fatalf("tree=%+v err=%v", tree, err)
	}
	if _, err := r.InterruptSubagent(ctx, q, "child-b"); !errors.Is(err, ErrDSHSubagentUnauthorized) {
		t.Fatalf("foreign interrupt=%v", err)
	}
	if _, err := r.SelectSubagentModel(ctx, q, "child-b", "fixture", "second", ""); !errors.Is(err, ErrDSHSubagentUnauthorized) {
		t.Fatalf("foreign selection=%v", err)
	}
	selected, err := r.SelectSubagentModel(ctx, q, "child-a", "fixture", "second", "")
	if err != nil || selected.Selected.Model != "second" {
		t.Fatalf("selection=%+v err=%v", selected, err)
	}
	started := time.Now()
	result, err := r.InterruptSubagent(ctx, q, "child-a")
	if err != nil || !result.Accepted || !result.Stopped || time.Since(started) < 2*dshSubagentPollInterval {
		t.Fatalf("interrupt=%+v err=%v duration=%v", result, err, time.Since(started))
	}
	f.base.mu.Lock()
	unrelatedRunning := f.base.pending["child-b"]
	f.base.mu.Unlock()
	if !unrelatedRunning {
		t.Fatal("unrelated child stopped")
	}
	f.mu.Lock()
	if len(f.interrupts) != 1 || f.interrupts[0] != "child-a" {
		t.Errorf("interrupts=%v", f.interrupts)
	}
	f.modelFailure = "subagent/model-selection-unconfirmed"
	f.mu.Unlock()
	if _, err := r.SelectSubagentModel(ctx, q, "child-a", "fixture", "first", ""); !errors.Is(err, ErrDSHSubagentModelUnconfirmed) {
		t.Fatalf("unconfirmed selection=%v", err)
	}
	f.base.mu.Lock()
	defer f.base.mu.Unlock()
	for i, method := range f.base.requests {
		if method == "subagents/selectModelByUser" {
			var input map[string]any
			json.Unmarshal(f.base.args[i]["request"], &input)
			if _, ok := input["reasoningEffort"]; ok {
				t.Fatal("default effort was included")
			}
		}
	}
}

func TestDSHSubagentRejectsUnverifiedModeAndIncompleteState(t *testing.T) {
	f := newDSHSubagentFixture(t)
	f.child("root", "child", true)
	c := f.base.client(t)
	f.mu.Lock()
	f.catalogs["root"][0].Mode = "one-shot"
	f.mu.Unlock()
	_, verified, err := dshVerifySubagentTree(context.Background(), c, "root")
	if err != nil || verified["child"].CanInterrupt {
		t.Fatalf("verified=%+v err=%v", verified, err)
	}
	f.mu.Lock()
	f.badState = true
	f.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Millisecond)
	defer cancel()
	if err := dshWaitSubagentQuiescent(ctx, c, "child"); !errors.Is(err, ErrDSHSubagentStopUnconfirmed) {
		t.Fatalf("incomplete state accepted=%v", err)
	}
}

func TestDSHSubagentPassiveStateContract(t *testing.T) {
	f := newDSHSubagentFixture(t)
	c := f.base.client(t)
	for _, test := range []struct {
		name, state    string
		valid, pending bool
	}{
		{"cold", `{"cursor":0,"active":false,"running":false,"queue":null,"pendingInput":[]}`, true, false},
		{"question", `{"cursor":0,"active":true,"running":false,"queue":[],"pendingInput":["question"]}`, true, true},
		{"missing queue", `{"cursor":0,"active":false,"running":false,"pendingInput":[]}`, false, false},
		{"missing pending input", `{"cursor":0,"active":false,"running":false,"queue":null}`, false, false},
		{"missing active", `{"cursor":0,"running":false,"queue":[],"pendingInput":[]}`, false, false},
		{"active without queue", `{"cursor":0,"active":true,"running":false,"queue":null,"pendingInput":[]}`, false, false},
		{"incomplete", `{}`, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			f.mu.Lock()
			f.stateOverride = json.RawMessage(test.state)
			f.mu.Unlock()
			state, err := dshReadSubagentState(context.Background(), c, "child")
			if (err == nil) != test.valid {
				t.Fatalf("state=%+v error=%v", state, err)
			}
			if !test.valid {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			err = dshWaitSubagentQuiescent(ctx, c, "child")
			if test.pending && !errors.Is(err, ErrDSHSubagentStopUnconfirmed) || !test.pending && err != nil {
				t.Fatalf("pending=%v stop confirmation=%v", test.pending, err)
			}
		})
	}
}

func TestDSHSubagentTaskProjectionWaitAndIsolation(t *testing.T) {
	f := newDSHSubagentFixture(t)
	f.child("other-root", "unrelated", true)
	r := f.base.runner(t)
	q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.base.cwd, Prompt: "root prompt"}
	created := make(chan struct{})
	f.base.promptRecords = func(id string, start int64, request string) []dshRecord {
		f.child(id, "child-owned", true)
		close(created)
		return []dshRecord{dshTestRecord(start, "turn/start", `{"turn":0}`), dshTestRecord(start+1, "user/message", `{"id":"input","role":"user","source":{"kind":"user","rpcId":"`+request+`"},"content":[{"type":"text","text":"root prompt"}]}`), dshTestRecord(start+2, "subagent/catalog", `{"version":3,"childId":"child-owned","childCreatedAt":1000,"mode":"continuable","name":"worker","label":"inspect"}`), dshTestRecord(start+3, "assistant/message", `{"turn":0,"step":0,"message":{"id":"root-answer","role":"assistant","content":[{"type":"text","text":"ROOT_REPLY_ONLY"}]}}`), dshTestRecord(start+4, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`)}
	}
	var mu sync.Mutex
	var events []AgentEvent
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	type completion struct {
		result AgentResult
		err    error
	}
	done := make(chan completion, 1)
	go func() {
		result, err := r.Run(ctx, q, func(event AgentEvent) error { mu.Lock(); events = append(events, event); mu.Unlock(); return nil })
		done <- completion{result, err}
	}()
	select {
	case <-created:
	case final := <-done:
		t.Fatalf("run failed before prompt: result=%+v err=%v", final.result, final.err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case result := <-done:
		t.Fatalf("parent returned before child completed: %+v", result)
	case <-time.After(350 * time.Millisecond):
	}
	f.base.publish("child-owned", []dshRecord{dshTestRecord(1, "turn/start", `{"turn":0}`), dshTestRecord(2, "user/message", `{"id":"work","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"inspect children"}]}`), dshTestRecord(3, "tool/call", `{"turn":0,"step":0,"callId":"child-call","name":"shell","arguments":"{\"command\":\"pwd\"}"}`), dshTestRecord(4, "tool/result", `{"turn":0,"step":0,"message":{"id":"child-result","role":"tool","toolCallId":"child-call","content":[{"type":"text","text":"ok"}]}}`), dshTestRecord(5, "assistant/message", `{"turn":0,"step":1,"message":{"id":"child-answer","role":"assistant","content":[{"type":"text","text":"CHILD_OUTPUT_ONLY"}]}}`), dshTestRecord(6, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`)})
	f.base.mu.Lock()
	f.base.pending["child-owned"] = false
	f.base.mu.Unlock()
	select {
	case final := <-done:
		if final.err != nil || final.result.Text != "ROOT_REPLY_ONLY" {
			t.Fatalf("result=%+v err=%v", final.result, final.err)
		}
		found := false
		for _, part := range final.result.Parts {
			if part.Native != nil && part.Native.Kind == "task" {
				task := part.Native.Task
				if task == nil || task.ID != "child-owned" || task.Summary != "CHILD_OUTPUT_ONLY" || task.ToolUses != 1 {
					t.Fatalf("task=%+v", task)
				}
				found = true
			} else if strings.Contains(part.Text, "CHILD_OUTPUT_ONLY") {
				t.Fatal("child output polluted root transcript")
			}
		}
		if !found {
			t.Fatal("missing final task card")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	mu.Lock()
	defer mu.Unlock()
	for _, event := range events {
		if event.Part != nil && strings.Contains(event.Part.Text, "CHILD_OUTPUT_ONLY") && (event.Part.Native == nil || event.Part.Native.Kind != "task") {
			t.Fatal("child emitted as root reply")
		}
	}
}

func TestDSHSubagentParentCancellationStopsOnlyOwned(t *testing.T) {
	f := newDSHSubagentFixture(t)
	f.child("root", "owned", true)
	f.child("other", "foreign", true)
	r := f.base.runner(t)
	q := AgentRequest{ChatID: chatmodel.NewID(), WorkingDirectory: f.base.cwd, Backend: chatmodel.BackendDSH}
	chat, ctx, release, err := r.reserve(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err = r.bind(q, chat, "root"); err != nil {
		t.Fatal(err)
	}
	tracker := newDSHSubagentTracker(r, r.host.client, q.ChatID, "root", func(AgentEvent) error { return nil })
	defer tracker.close()
	// 本次发布的目录事件触发跟踪；提交前既有运行中工作则必须拒绝，不能接管。
	if err := tracker.seedBeforePrompt(ctx); err == nil {
		t.Fatal("adopted unrelated pre-existing work")
	}
	tracker.observeRootEvent(dshTestRecord(0, "subagent/catalog", `{"version":3,"childId":"owned","mode":"continuable","name":"owned"}`).Event)
	deadline := time.Now().Add(time.Second)
	for {
		tracker.mu.Lock()
		verified := tracker.tracked["owned"].verified
		tracker.mu.Unlock()
		if verified {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child not verified")
		}
		time.Sleep(time.Millisecond)
	}
	if err := tracker.interruptOwnedChildren(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.interrupts) != 1 || f.interrupts[0] != "owned" {
		t.Fatalf("interrupts=%v", f.interrupts)
	}
}

func TestDSHSubagentRunCancellationCleanup(t *testing.T) {
	for _, reject := range []bool{false, true} {
		name := "confirmed"
		if reject {
			name = "unverified"
		}
		t.Run(name, func(t *testing.T) {
			f := newDSHSubagentFixture(t)
			f.child("other-root", "foreign", true)
			f.interruptRejected = reject
			r := f.base.runner(t)
			q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.base.cwd, Prompt: "root prompt"}
			f.base.promptRecords = func(id string, start int64, request string) []dshRecord {
				f.child(id, "owned", true)
				return []dshRecord{dshTestRecord(start, "turn/start", `{"turn":0}`), dshTestRecord(start+1, "user/message", `{"id":"input","role":"user","source":{"kind":"user","rpcId":"`+request+`"},"content":[{"type":"text","text":"root prompt"}]}`), dshTestRecord(start+2, "subagent/catalog", `{"version":3,"childId":"owned","mode":"continuable","name":"worker"}`), dshTestRecord(start+3, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`)}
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
				t.Fatalf("returned before child: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("child did not start")
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("cancel error=%v", err)
				}
			case <-time.After(15 * time.Second):
				t.Fatal("cancellation did not settle")
			}
			state := r.Snapshot(q.ChatID)
			if state == nil || (state.Cleanup == "cleanup_unverified") != reject || reject && state.Status != "unavailable" {
				t.Fatalf("cleanup=%+v", state)
			}
			f.mu.Lock()
			interrupts := append([]string{}, f.interrupts...)
			f.mu.Unlock()
			if len(interrupts) == 0 {
				t.Fatal("owned child was not interrupted")
			}
			for _, id := range interrupts {
				if id != "owned" {
					t.Fatalf("foreign interruption: %v", interrupts)
				}
			}
			f.base.mu.Lock()
			foreignRunning := f.base.pending["foreign"]
			f.base.mu.Unlock()
			if !foreignRunning {
				t.Fatal("foreign child affected")
			}
			if reject {
				r.mu.Lock()
				retained := len(r.retainedLibrary)
				r.mu.Unlock()
				if retained == 0 {
					t.Fatal("unverified cleanup released Library lifetime")
				}
				if _, err := r.Prepare(context.Background(), q); err == nil {
					t.Fatal("unverified chat admitted new work")
				}
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			r.mu.Lock()
			retained := len(r.retainedLibrary)
			r.mu.Unlock()
			if retained != 0 {
				t.Fatal("confirmed Host exit did not release retained resources")
			}
		})
	}
}

func TestDSHSubagentNewUnknownModeCannotConfirmCompletion(t *testing.T) {
	f := newDSHSubagentFixture(t)
	r := f.base.runner(t)
	tracker := newDSHSubagentTracker(r, r.host.client, "chat", "root", func(AgentEvent) error { return nil })
	defer tracker.close()
	if err := tracker.seedBeforePrompt(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.child("root", "unknown", true)
	f.mu.Lock()
	f.catalogs["root"][0].Mode = "unknown"
	f.modes["unknown"] = "unknown"
	f.mu.Unlock()
	if _, err := tracker.hasRunningOwnedChildren(context.Background()); err == nil {
		t.Fatal("unknown child was treated as completed work")
	}
	if err := tracker.interruptOwnedChildren(context.Background()); err == nil {
		t.Fatal("unknown child cleanup was falsely confirmed")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.interrupts) != 0 {
		t.Fatalf("controlled unknown child: %v", f.interrupts)
	}
}

func TestDSHSubagentTerminalStatusSurvivesPassiveSampling(t *testing.T) {
	f := newDSHSubagentFixture(t)
	f.child("root", "child", true)
	r := f.base.runner(t)
	tracker := newDSHSubagentTracker(r, r.host.client, "chat", "root", func(AgentEvent) error { return nil })
	defer tracker.close()
	child := &dshTrackedSubagent{entry: dshCatalogEntry{ID: "child", Mode: "continuable"}, task: newLiveTask("task", "worker")}
	tracker.applyChildEvent(child, dshTestRecord(1, "turn/end", `{"reason":"aborted"}`).Event, false)
	tracker.refreshChildState(child)
	f.base.mu.Lock()
	f.base.pending["child"] = false
	f.base.mu.Unlock()
	tracker.refreshChildState(child)
	if child.task.status != "stopped" {
		t.Fatalf("lost terminal status: %s", child.task.status)
	}
}

func TestDSHSubagentApprovalRoutesVerifiedRootAndRejectsStale(t *testing.T) {
	f := newDSHSubagentFixture(t)
	f.child("root-a", "child-a", true)
	f.child("root-b", "child-b", true)
	r := f.base.runner(t)
	var formsMu sync.Mutex
	var forms []chatmodel.ApprovalRequest
	var revokeDuringApproval, revoked bool
	q := AgentRequest{ChatID: chatmodel.NewID(), WorkingDirectory: f.base.cwd, Backend: chatmodel.BackendDSH, BeforeTranscript: func(context.Context) error {
		formsMu.Lock()
		defer formsMu.Unlock()
		if revoked {
			return errors.New("fixture source permission revoked")
		}
		return nil
	}, Approve: func(_ context.Context, form chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		formsMu.Lock()
		forms = append(forms, form)
		if revokeDuringApproval {
			revoked = true
		}
		formsMu.Unlock()
		if form.Kind == "elicitation" {
			return chatmodel.ApprovalResponse{Decision: "submit", Content: map[string]any{"0": "One"}}, nil
		}
		return chatmodel.ApprovalResponse{Decision: "allow"}, nil
	}}
	chat, ctx, release, err := r.reserve(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err = r.bind(q, chat, "root-a"); err != nil {
		t.Fatal(err)
	}
	approve, _, owner := r.resolveChildForEvent(ctx, r.host.client, "child-a")
	if approve == nil || owner == nil || owner.rootSessionID != "root-a" {
		t.Fatalf("owner=%+v", owner)
	}
	if handler, _, _ := r.resolveChildForEvent(ctx, r.host.client, "child-b"); handler != nil {
		t.Fatal("foreign child routed")
	}
	f.base.publish("child-a", []dshRecord{dshTestRecord(1, "turn/start", `{"turn":0}`), dshTestRecord(2, "tool/call", `{"turn":0,"step":0,"callId":"call","name":"shell","arguments":"{\"command\":\"pwd\"}"}`)})
	value, err := r.answerDSHEvent(ctx, r.host.client, dshRemoteEvent{AgentID: "child-a", EventID: "question", Event: "approval/request", Request: json.RawMessage(`{"toolName":"shell","callId":"call"}`)}, approve, owner)
	if err != nil || value != "allowed-once" {
		t.Fatalf("value=%v err=%v", value, err)
	}
	formsMu.Lock()
	if len(forms) != 1 || !strings.Contains(forms[0].Title, "Subagent") || !strings.Contains(forms[0].Detail, `"command":"pwd"`) {
		t.Errorf("forms=%+v", forms)
	}
	formsMu.Unlock()
	// 对 Host 确实转发的子提问保留路由能力；rc.3 的直接模型提问会在上游拒绝。
	question := dshRemoteEvent{AgentID: "child-a", EventID: "forwarded-question", Event: "user-questions/request", Request: json.RawMessage(`{"questions":[{"id":"q","question":"Choose","options":[{"label":"One"}]}]}`)}
	if _, err := r.answerDSHEvent(ctx, r.host.client, question, approve, owner); err != nil {
		t.Fatal(err)
	}
	formsMu.Lock()
	revokeDuringApproval = true
	formsMu.Unlock()
	if value, err := r.answerDSHEvent(ctx, r.host.client, question, approve, owner); err == nil {
		t.Fatalf("revoked source accepted stale answer: %v", value)
	}
	if handler, _, _ := r.resolveChildForEvent(ctx, r.host.client, "child-a"); handler != nil {
		t.Fatal("cached ownership bypassed revoked source")
	}
	formsMu.Lock()
	revoked = false
	formsMu.Unlock()
	r.mu.Lock()
	r.connection = context.Background()
	r.mu.Unlock()
	if handler, _, _ := r.resolveChildForEvent(ctx, r.host.client, "child-a"); handler != nil {
		t.Fatal("stale generation routed")
	}
}
