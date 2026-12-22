package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

// 跨平台执行真实 Run 与生产 ACP dispatcher，无需启动 owned OS 进程。
// macOS 有意拒绝不具备可靠 ownership 的启动路径，因此这里直接装配协议连接。
func observerFinishRunner(t *testing.T, hooks ACPChatHooks, prompt func(context.Context, *acp.Connection) (any, *acp.RPCError)) (*ACPRunner, AgentRequest, *acpProcess, *acp.Connection) {
	t.Helper()
	p := stateProcess(t)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	profile := p.profile
	profile.Executable = binary
	r := acpTestRunner(t, profile)
	request := AgentRequest{ChatID: chatmodel.NewID(), Backend: profile.Backend, WorkingDirectory: t.TempDir(), NativeSessionID: "root", Prompt: "finish"}
	request.WorkingDirectory, err = WorkingDirectory(request.WorkingDirectory)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SetChatHooks(request.ChatID, hooks); err != nil {
		t.Fatal(err)
	}
	env, err := acpEnvironment(profile, binary, request.WorkingDirectory)
	if err != nil {
		t.Fatal(err)
	}
	p.profile, p.profile.Env = profile, env
	p.protected = protectedACPValues(p.profile, MCPServer{})
	p.observer = newACPObserver(r, request.ChatID, hooks)
	p.observer.p = p
	p.client.Capabilities.Subagents = &acp.Capability{}
	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	p.connection = acp.NewConnection(cr, cw, p.client.NotificationHandler(acp.Handler{Notification: p.notification, PrepareRequest: p.prepareRequest}), acp.Limits{})
	p.client.Connection = p.connection
	ready := make(chan struct{})
	var peer *acp.Connection
	peer = acp.NewConnection(sr, sw, acp.Handler{Request: func(ctx context.Context, request acp.Request) (any, *acp.RPCError) {
		<-ready
		if request.Method != "session/prompt" {
			return nil, &acp.RPCError{Code: acp.MethodNotFound, Message: "unexpected test method"}
		}
		return prompt(ctx, peer)
	}}, acp.Limits{})
	close(ready)
	p.done = make(chan struct{})
	go func() {
		<-p.ctx.Done()
		_ = peer.Close()
		_ = p.connection.Close()
		close(p.done)
	}()
	t.Cleanup(func() { p.cancel(); <-p.done })
	r.mu.Lock()
	r.chats[request.ChatID] = &acpChat{profile: p.profile, binary: binary, directory: request.WorkingDirectory, env: env, process: p}
	r.mu.Unlock()
	return r, request, p, peer
}

func observerFinishNotify(ctx context.Context, peer *acp.Connection, session, raw string) *acp.RPCError {
	if err := peer.Notify(ctx, "session/update", acp.SessionUpdate{SessionID: session, Update: json.RawMessage(raw)}); err != nil {
		return &acp.RPCError{Code: acp.InternalError, Message: err.Error()}
	}
	return nil
}

func observerFinishToolParts(events []AgentEvent) map[string]chatmodel.Part {
	parts := make(map[string]chatmodel.Part)
	for _, event := range events {
		if p := event.Part; p != nil && (p.Kind == "tool_use" || p.Kind == "tool_result") {
			parts[p.ID+"/"+p.Kind] = *p
		}
	}
	return parts
}

func observerFinishRootEvents(log *acpObservedLog) []AgentEvent {
	var events []AgentEvent
	for _, e := range log.snapshot() {
		if e.SessionID == "root" {
			events = append(events, e.Event)
		}
	}
	return events
}

func TestACPObserverPublishesInitialAndUpdatedModelWithTurnIdentity(t *testing.T) {
	log := &acpObservedLog{}
	r, request, p, _ := observerFinishRunner(t, ACPChatHooks{OnEvent: log.emit}, func(ctx context.Context, peer *acp.Connection) (any, *acp.RPCError) {
		if err := observerFinishNotify(ctx, peer, "root", `{"sessionUpdate":"config_option_update","configOptions":[{"id":"model","name":"Model","category":"model","type":"select","currentValue":"beta","options":[{"value":"beta","name":"Beta"}]},{"id":"effort","name":"Effort","category":"thought_level","type":"select","currentValue":"high","options":[{"value":"high","name":"High"}]}]}`); err != nil {
			return nil, err
		}
		return acp.PromptResult{StopReason: acp.EndTurn}, nil
	})
	request.TurnID = chatmodel.NewID()
	if err := p.client.Registry.SetConfig("root", []acp.ConfigOption{{ID: "model", Name: "Model", Category: "model", Type: "select", CurrentValue: acp.SelectValue("alpha"), Options: &acp.SelectOptions{Values: []acp.SelectOption{{Value: "alpha", Name: "Alpha"}}}}}); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	err := p.refreshStateLocked()
	p.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	result, err := r.Run(t.Context(), request, nil)
	if err != nil || result.Model != "beta" || result.ReasoningEffort != "high" {
		t.Fatal("foreground model did not follow config notification", result, err)
	}
	var models []string
	for _, event := range log.snapshot() {
		if event.Event.Type != "model" {
			continue
		}
		if event.TurnID != request.TurnID || event.SessionID != "root" || event.Replay {
			t.Fatal("model event lost foreground ownership", event)
		}
		models = append(models, event.Event.Model)
	}
	if !reflect.DeepEqual(models, []string{"alpha", "beta"}) {
		t.Fatal("canonical stream missed initial or updated model", models)
	}
	if err := applyState(t, p, "root", `{"sessionUpdate":"config_option_update","configOptions":[]}`); err != nil {
		t.Fatal(err)
	}
	events := log.snapshot()
	if event := events[len(events)-2]; event.Event.Type != "model" || event.TurnID != "" {
		t.Fatal("idle model change acquired the completed turn", event)
	}
}

func TestACPObserverFinishRootMatchesRunForEveryStop(t *testing.T) {
	for _, reason := range []string{"end_turn", "refusal", "cancelled", "max_tokens", "max_turn_requests", "unknown", "rpc-error"} {
		t.Run(reason, func(t *testing.T) {
			log := &acpObservedLog{}
			r, request, p, _ := observerFinishRunner(t, ACPChatHooks{OnEvent: log.emit}, func(ctx context.Context, peer *acp.Connection) (any, *acp.RPCError) {
				for _, raw := range []string{
					`{"sessionUpdate":"tool_call","toolCallId":"unfinished","title":"Unfinished","kind":"execute","status":"in_progress","rawInput":{"command":"keep input"},"rawOutput":{"output":"keep output"}}`,
					`{"sessionUpdate":"tool_call","toolCallId":"pending","title":"Pending","status":"pending"}`,
					`{"sessionUpdate":"tool_call","toolCallId":"completed","title":"Completed","status":"completed"}`,
					`{"sessionUpdate":"tool_call","toolCallId":"failed","title":"Failed","status":"failed"}`,
				} {
					if err := observerFinishNotify(ctx, peer, "root", raw); err != nil {
						return nil, err
					}
				}
				if reason == "rpc-error" {
					return nil, &acp.RPCError{Code: acp.InternalError, Message: "prompt failed"}
				}
				return acp.PromptResult{StopReason: acp.StopReason(reason)}, nil
			})
			var front []AgentEvent
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			result, err := r.Run(ctx, request, func(event AgentEvent) error { front = append(front, cloneACPEvent(event)); return nil })
			if (err == nil) != (reason == "end_turn") || !result.PartsFinal {
				t.Fatal("terminal result changed", result, err)
			}
			if reason == "cancelled" && !errors.Is(err, context.Canceled) {
				t.Fatal("cancelled lost error identity", err)
			}
			if reason != "end_turn" && reason != "cancelled" && reason != "rpc-error" {
				var stop *acp.StopError
				if !errors.As(err, &stop) || stop.Reason != acp.StopReason(reason) {
					t.Fatal("stop reason changed", err)
				}
			}
			observed := observerFinishToolParts(observerFinishRootEvents(log))
			foreground := observerFinishToolParts(front)
			if len(observed) != 8 || len(foreground) != 8 || len(result.Parts) != 8 {
				t.Fatal("missing terminal tool parts", observed, foreground, result.Parts)
			}
			for _, part := range result.Parts {
				if latest := foreground[part.ID+"/"+part.Kind]; latest.Native == nil || latest.Native.Status != part.Native.Status || latest.Text != part.Text {
					t.Fatal("foreground events disagree with result", latest, part)
				}
			}
			for _, use := range observed {
				if use.Kind != "tool_use" {
					continue
				}
				want := chatmodel.ToolFailed
				if use.Name == "Completed" {
					want = chatmodel.ToolCompleted
				}
				output := observed[use.ID+"/tool_result"]
				if use.Native.Status != want || output.Native == nil || output.Native.Status != want {
					t.Fatal("observer retained running tool", use, output)
				}
				matching := slices.IndexFunc(result.Parts, func(part chatmodel.Part) bool { return part.Kind == "tool_use" && part.Name == use.Name })
				if matching < 0 || result.Parts[matching].Native.Status != want || result.Parts[matching].Text != use.Text {
					t.Fatal("observer disagrees with returned invocation", use, result.Parts)
				}
				if use.Name == "Unfinished" && (use.Text != `{"command":"keep input"}` || use.Native.Kind != "execute" || output.Text != `{"output":"keep output"}`) {
					t.Fatal("settlement discarded partial tool data", use, output)
				}
				terminalEvents := 0
				for _, event := range observerFinishRootEvents(log) {
					if event.Part != nil && event.Part.ID == use.ID && event.Part.Native.Status == want {
						terminalEvents++
					}
				}
				if terminalEvents != 2 {
					t.Fatal("terminal parts missing or published twice", use.Name, terminalEvents)
				}
			}
			p.observer.mu.Lock()
			root := p.observer.sessions["root"]
			for id, call := range root.turn.tools {
				if call.Status == nil || *call.Status == "in_progress" || *call.Status == "pending" || root.owners["tool:"+id] != nil {
					t.Error("root projection or owner was not settled", id, call)
				}
			}
			p.observer.mu.Unlock()
		})
	}
}

func TestACPObserverFinishLeavesChildAndOldRootToolsIndependent(t *testing.T) {
	log := &acpObservedLog{}
	childComplete := make(chan struct{}, 1)
	hooks := ACPChatHooks{OnEvent: func(ctx context.Context, e ACPChatEvent) error {
		_ = log.emit(ctx, e)
		if e.SessionID == "child" && e.Event.Part != nil && e.Event.Part.Kind == "tool_result" && e.Event.Part.Native != nil && e.Event.Part.Native.Status == chatmodel.ToolCompleted {
			childComplete <- struct{}{}
		}
		return nil
	}}
	var prompts int
	r, request, p, peer := observerFinishRunner(t, hooks, func(ctx context.Context, peer *acp.Connection) (any, *acp.RPCError) {
		prompts++
		updates := [][2]string{{"root", `{"sessionUpdate":"tool_call","toolCallId":"new-root","title":"New root","status":"in_progress"}`}}
		if prompts == 1 {
			updates = [][2]string{
				{"root", `{"sessionUpdate":"tool_call","toolCallId":"root-tool","title":"Root","status":"in_progress"}`},
				{"root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"unknown"}}`},
				{"child", `{"sessionUpdate":"tool_call","toolCallId":"child-tool","title":"Child","status":"in_progress"}`},
			}
		}
		for _, update := range updates {
			if err := observerFinishNotify(ctx, peer, update[0], update[1]); err != nil {
				return nil, err
			}
		}
		return acp.PromptResult{StopReason: acp.Refusal}, nil
	})
	// 本轮前台之外创建的工具不能随本轮一起结算。
	subagentUpdate(t, p, "root", `{"sessionUpdate":"tool_call","toolCallId":"background-root","title":"Background root","status":"in_progress"}`)
	var front []AgentEvent
	result, err := r.Run(t.Context(), request, func(event AgentEvent) error { front = append(front, cloneACPEvent(event)); return nil })
	var stop *acp.StopError
	if !errors.As(err, &stop) || stop.Reason != acp.Refusal {
		t.Fatal(err)
	}
	before := append([]AgentEvent(nil), front...)
	p.observer.mu.Lock()
	child := p.observer.sessions["child"]
	if *child.turn.tools["child-tool"].Status != "in_progress" || child.state.WorkState.State != "unknown" || child.task.status != "unknown" || *p.observer.sessions["root"].turn.tools["background-root"].Status != "in_progress" {
		t.Error("prompt completion changed independent work", child)
	}
	p.observer.mu.Unlock()
	for _, e := range log.snapshot() {
		if e.SessionID == "child" && e.Event.Part != nil && e.Event.Part.Native != nil && e.Event.Part.Native.Status == chatmodel.ToolFailed {
			t.Fatal("prompt refusal failed child tool", e)
		}
	}
	if err := observerFinishNotify(t.Context(), peer, "child", `{"sessionUpdate":"tool_call_update","toolCallId":"child-tool","status":"completed","rawOutput":"child finished"}`); err != nil {
		t.Fatal(err)
	}
	select {
	case <-childComplete:
	case <-time.After(time.Second):
		t.Fatal("background child completion was not published")
	}
	if !reflect.DeepEqual(front, before) || slices.ContainsFunc(result.Parts, func(part chatmodel.Part) bool { return part.Name == "Child" }) {
		t.Fatal("background completion mutated the returned foreground", result, front)
	}
	second, err := r.Run(t.Context(), request, nil)
	if !errors.As(err, &stop) || stop.Reason != acp.Refusal || currentACPProcess(t, r, request.ChatID) != p {
		t.Fatal("terminal settlement prevented reuse", err)
	}
	if slices.ContainsFunc(second.Parts, func(part chatmodel.Part) bool {
		return part.Name == "Root" || part.Name == "Background root" || part.Name == "Child"
	}) {
		t.Fatal("old tools migrated into next foreground", second.Parts)
	}
	p.observer.mu.Lock()
	if *child.turn.tools["child-tool"].Status != "completed" || *p.observer.sessions["root"].turn.tools["background-root"].Status != "in_progress" {
		t.Error("next prompt resettled unrelated tools")
	}
	p.observer.mu.Unlock()
}

func TestACPObserverFinishCancelledForegroundStillPublishesRoot(t *testing.T) {
	log := &acpObservedLog{}
	r, request, p, _ := observerFinishRunner(t, ACPChatHooks{OnEvent: log.emit}, func(ctx context.Context, peer *acp.Connection) (any, *acp.RPCError) {
		for _, update := range [][2]string{
			{"root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"unknown"}}`},
			{"child", `{"sessionUpdate":"tool_call","toolCallId":"child-tool","title":"Child","status":"in_progress"}`},
			{"root", `{"sessionUpdate":"tool_call","toolCallId":"root-tool","title":"Root","status":"in_progress"}`},
		} {
			if err := observerFinishNotify(ctx, peer, update[0], update[1]); err != nil {
				return nil, err
			}
		}
		return acp.PromptResult{StopReason: acp.Cancelled}, nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	result, err := r.Run(ctx, request, func(e AgentEvent) error {
		if e.Part != nil && e.Part.Name == "Root" {
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || !result.PartsFinal {
		t.Fatal("foreground cancellation was lost", result, err)
	}
	observed := observerFinishToolParts(observerFinishRootEvents(log))
	if len(observed) != 2 {
		t.Fatal("cancelled foreground lost observer terminal parts", observed)
	}
	for _, part := range observed {
		if part.Native.Status != chatmodel.ToolFailed {
			t.Fatal("observer retained cancelled root tool", part)
		}
	}
	p.observer.mu.Lock()
	if *p.observer.sessions["child"].turn.tools["child-tool"].Status != "in_progress" {
		t.Error("foreground cancellation finalized child tool")
	}
	p.observer.mu.Unlock()
}

func TestACPObserverFinishPreservesRootBackgroundText(t *testing.T) {
	log := &acpObservedLog{}
	continued := make(chan struct{}, 1)
	hooks := ACPChatHooks{OnEvent: func(ctx context.Context, e ACPChatEvent) error {
		_ = log.emit(ctx, e)
		if e.Event.Type == "delta" {
			continued <- struct{}{}
		}
		return nil
	}}
	r, request, _, peer := observerFinishRunner(t, hooks, func(ctx context.Context, peer *acp.Connection) (any, *acp.RPCError) {
		if err := observerFinishNotify(ctx, peer, "root", `{"sessionUpdate":"agent_message_chunk","messageId":"background","content":{"type":"text","text":"fixture-"}}`); err != nil {
			return nil, err
		}
		return acp.PromptResult{StopReason: acp.EndTurn}, nil
	})
	result, err := r.Run(t.Context(), request, nil)
	if err != nil || result.Text != "[redacted]" {
		t.Fatal("foreground residual was not finalized", result, err)
	}
	if err := observerFinishNotify(t.Context(), peer, "root", `{"sessionUpdate":"agent_message_chunk","messageId":"background","content":{"type":"text","text":"secret"}}`); err != nil {
		t.Fatal(err)
	}
	select {
	case <-continued:
	case <-time.After(time.Second):
		t.Fatal("background text stream was closed by Run finish")
	}
	for _, event := range observerFinishRootEvents(log) {
		if event.Type == "delta" && (event.Text != "[redacted]" || event.Part.Text != "[redacted]") {
			t.Fatal("Run finish broke session redaction", event)
		}
	}
	if result.Text != "[redacted]" {
		t.Fatal("background continuation mutated returned result")
	}
}

func TestACPObserverFinishWaitsForChildAndReportsSinkFailure(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(map[bool]string{false: "child-idle", true: "sink-error"}[reject], func(t *testing.T) {
			log := &acpObservedLog{}
			started := make(chan struct{})
			var once sync.Once
			hooks := ACPChatHooks{OnEvent: func(ctx context.Context, e ACPChatEvent) error {
				_ = log.emit(ctx, e)
				if e.SessionID == "child" && e.Event.Part != nil && e.Event.Part.Name == "Child" {
					once.Do(func() { close(started) })
				}
				if reject && e.SessionID == "root" && e.Event.Part != nil && e.Event.Part.Native != nil && e.Event.Part.Native.Status == chatmodel.ToolFailed {
					return errors.New("private sink error")
				}
				return nil
			}}
			r, request, p, peer := observerFinishRunner(t, hooks, func(ctx context.Context, peer *acp.Connection) (any, *acp.RPCError) {
				for _, update := range [][2]string{
					{"root", `{"sessionUpdate":"tool_call","toolCallId":"root-tool","title":"Root","status":"in_progress"}`},
					{"root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"running"}}`},
					{"child", `{"sessionUpdate":"tool_call","toolCallId":"child-tool","title":"Child","status":"in_progress"}`},
				} {
					if err := observerFinishNotify(ctx, peer, update[0], update[1]); err != nil {
						return nil, err
					}
				}
				return acp.PromptResult{StopReason: acp.EndTurn}, nil
			})
			type outcome struct {
				result AgentResult
				err    error
			}
			finished := make(chan outcome, 1)
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			go func() { result, err := r.Run(ctx, request, nil); finished <- outcome{result, err} }()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("child did not start", ctx.Err())
			}
			select {
			case got := <-finished:
				t.Fatal("prompt finish released a running child", got)
			case <-time.After(10 * time.Millisecond):
			}
			if err := observerFinishNotify(ctx, peer, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"idle","stopReason":"end_turn"}}`); err != nil {
				t.Fatal(err)
			}
			var got outcome
			select {
			case got = <-finished:
			case <-ctx.Done():
				t.Fatal("child idle did not release finish", ctx.Err())
			}
			if (got.err != nil) != reject || !got.result.PartsFinal {
				t.Fatal("sink failure or result was lost", got)
			}
			if reject && (strings.Contains(got.err.Error(), "private sink error") || p.ctx.Err() == nil) {
				t.Fatal("sink failure was not fail closed", got.err)
			}
			for _, part := range got.result.Parts {
				if part.Kind == "tool_use" && part.Name == "Root" && part.Native.Status != chatmodel.ToolFailed {
					t.Fatal("returned root tool was not settled", part)
				}
				if part.Native != nil && part.Native.Task != nil && (part.Native.Status != chatmodel.ToolCompleted || part.Native.Task.WorkState != "idle") {
					t.Fatal("root finish changed child final state", part)
				}
			}
			p.observer.mu.Lock()
			if *p.observer.sessions["child"].turn.tools["child-tool"].Status != "in_progress" {
				t.Error("root finish settled child tools")
			}
			p.observer.mu.Unlock()
		})
	}
}
