package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

type acpObservedLog struct {
	mu     sync.Mutex
	events []ACPChatEvent
}

func (l *acpObservedLog) emit(_ context.Context, e ACPChatEvent) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
	return nil
}
func (l *acpObservedLog) snapshot() []ACPChatEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]ACPChatEvent(nil), l.events...)
}

func observedProcess(t *testing.T, hooks ACPChatHooks) (*acpProcess, *acp.Connection) {
	t.Helper()
	p := stateProcess(t)
	p.observer = newACPObserver(nil, chatmodel.NewID(), hooks)
	p.observer.p = p
	p.client.Capabilities.Subagents = &acp.Capability{}
	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	p.connection = acp.NewConnection(cr, cw, p.client.NotificationHandler(acp.Handler{Notification: p.notification, PrepareRequest: p.prepareRequest}), acp.Limits{})
	p.client.Connection = p.connection
	peer := acp.NewConnection(sr, sw, acp.Handler{}, acp.Limits{})
	t.Cleanup(func() { p.cancel(); _ = peer.Close(); _ = p.connection.Close() })
	return p, peer
}

func observedTurn(p *acpProcess, approve func(context.Context, chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error)) *acpTurn {
	ctx, cancel := context.WithCancel(p.ctx)
	turn := newACPTurn(ctx, cancel, AgentRequest{Approve: approve}, func(AgentEvent) error { return nil }, p)
	p.mu.Lock()
	p.active = turn
	p.mu.Unlock()
	return turn
}

func subagentUpdate(t *testing.T, p *acpProcess, outer, raw string) {
	t.Helper()
	if err := applyState(t, p, outer, raw); err != nil {
		t.Fatal(err)
	}
}

func TestACPSubagentsSessionsStatesAndOwnership(t *testing.T) {
	log := &acpObservedLog{}
	p, _ := observedProcess(t, ACPChatHooks{OnEvent: log.emit})
	front := observedTurn(p, nil)
	for _, item := range [][2]string{
		{"root", `{"sessionUpdate":"subagent_update","sessionId":"child","title":"Worker","description":"Work","capabilities":{"cancel":{}},"state":{"state":"running"}}`},
		{"child", `{"sessionUpdate":"subagent_update","sessionId":"grand","state":{"state":"requires_action"}}`},
		{"root", `{"sessionUpdate":"agent_message_chunk","messageId":"same","content":{"type":"text","text":"root answer"}}`},
		{"child", `{"sessionUpdate":"agent_message_chunk","messageId":"same","content":{"type":"text","text":"child answer"}}`},
		{"grand", `{"sessionUpdate":"agent_message_chunk","messageId":"same","content":{"type":"text","text":"grand answer"}}`},
		{"root", `{"sessionUpdate":"tool_call","toolCallId":"same","title":"Root tool","status":"completed"}`},
		{"child", `{"sessionUpdate":"tool_call","toolCallId":"same","title":"Child tool","status":"in_progress"}`},
		{"root", `{"sessionUpdate":"plan_update","plan":{"type":"markdown","planId":"p","content":"root plan"}}`},
		{"root", `{"sessionUpdate":"session_info_update","title":"Root title"}`},
	} {
		subagentUpdate(t, p, item[0], item[1])
	}
	waiting := make(chan error, 1)
	go func() { waiting <- p.observer.wait(t.Context(), front) }()
	select {
	case err := <-waiting:
		t.Fatal("confirmed children released early", err)
	case <-time.After(10 * time.Millisecond):
	}
	subagentUpdate(t, p, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"idle"}}`)
	select {
	case err := <-waiting:
		t.Fatal("grandchild was not included", err)
	case <-time.After(10 * time.Millisecond):
	}
	subagentUpdate(t, p, "child", `{"sessionUpdate":"subagent_update","sessionId":"grand","state":{"state":"unknown"}}`)
	select {
	case err := <-waiting:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("unknown child blocked forever")
	}
	front.cancel()
	front.pending.Wait()
	front.finish()
	first := front.snapshot()
	if first.Text != "root answer" || first.ACPState.Title == nil || *first.ACPState.Title != "Root title" || len(first.ACPState.Plans) != 1 {
		t.Fatal(first)
	}
	ids := map[string]string{}
	for _, e := range log.snapshot() {
		if e.Event.Type == "delta" && e.Event.Part != nil {
			ids[e.SessionID] = e.Event.Part.ID
		}
	}
	if len(ids) != 3 || ids["root"] == ids["child"] || ids["child"] == ids["grand"] {
		t.Fatal("session-local IDs collided", ids)
	}
	var idle *chatmodel.TaskProgress
	for _, part := range first.Parts {
		if part.Native != nil && part.Native.Task != nil && part.Native.Task.ID == "child" {
			idle = part.Native.Task
			if part.Native.Status != "unknown" {
				t.Fatal("idle without reason became completed", part)
			}
		}
	}
	if idle == nil || idle.WorkState != "idle" || idle.ParentID != "root" || len(idle.Steps) != 2 {
		t.Fatal(idle)
	}
	// 已知旧实体只能更新 observer；不能污染下一轮前台。
	next := observedTurn(p, nil)
	subagentUpdate(t, p, "root", `{"sessionUpdate":"tool_call_update","toolCallId":"same","status":"failed"}`)
	subagentUpdate(t, p, "root", `{"sessionUpdate":"agent_message_chunk","messageId":"same","content":{"type":"text","text":" old tail"}}`)
	if next.snapshot().Text != "" || len(next.snapshot().Parts) != 0 {
		t.Fatal("old entity migrated to next turn", next.snapshot())
	}
	subagentUpdate(t, p, "root", `{"sessionUpdate":"agent_message_chunk","messageId":"new","content":{"type":"text","text":"new answer"}}`)
	if next.snapshot().Text != "new answer" || first.Text != "root answer" {
		t.Fatal("foreground snapshots changed")
	}
	next.cancel()
}

func TestACPSubagentsMessagesRedactionAndClear(t *testing.T) {
	log := &acpObservedLog{}
	p, _ := observedProcess(t, ACPChatHooks{OnEvent: log.emit})
	subagentUpdate(t, p, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":null}`)
	for _, raw := range []string{
		`{"sessionUpdate":"session_message_chunk","messageId":"m","content":{"type":"text","text":"fixture-"}}`,
		`{"sessionUpdate":"session_message_chunk","messageId":"m","content":{"type":"text","text":"secret"}}`,
		`{"sessionUpdate":"session_message","messageId":"m","senderSessionId":"late","recipientSessionId":"root","senderMessageId":"original","_meta":{"flag":false}}`,
		`{"sessionUpdate":"session_message","messageId":"m","content":[{"type":"text","text":"fixture-"},{"type":"text","text":"secret"}]}`,
		`{"sessionUpdate":"session_message","messageId":"m","content":null,"senderSessionId":null}`,
		`{"sessionUpdate":"session_message","messageId":"m","content":[]}`,
	} {
		subagentUpdate(t, p, "child", raw)
	}
	var messages []ACPChatEvent
	for _, e := range log.snapshot() {
		if e.Message != nil {
			messages = append(messages, e)
			b, _ := json.Marshal(e)
			if strings.Contains(string(b), "fixture-") || strings.Contains(string(b), "secret") {
				t.Fatal("message credential leaked", string(b))
			}
		}
	}
	if len(messages) != 6 || !messages[0].Event.Part.Replace || messages[0].Event.Part.Text != "[redacted]" || messages[1].Event.Part.Text != "[redacted]" {
		t.Fatal(messages)
	}
	if messages[2].Message.SenderSessionID == nil || *messages[2].Message.SenderSessionID != "late" || messages[2].Event.Part.ID != messages[0].Event.Part.ID {
		t.Fatal("late metadata created a new message")
	}
	if messages[4].Message.Content != nil || messages[4].Event.Part.Text != "" || messages[5].Message.Content == nil || len(*messages[5].Message.Content) != 0 {
		t.Fatal("null/empty failed to clear")
	}
	p.observer.mu.Lock()
	s := p.observer.sessions["child"]
	if len(s.task.steps) != 1 || s.task.steps[0].Text != "" || s.task.progress.WorkState != "unset" {
		t.Fatal(s.task)
	}
	p.observer.mu.Unlock()
}

func testACPPermission(session, id string) acp.PermissionParams {
	title := "Tool"
	return acp.PermissionParams{SessionID: session, ToolCall: acp.ToolCall{ToolCallID: id, Title: &title}, Options: []acp.PermissionOption{{OptionID: "once:opaque", Name: "Allow once", Kind: "allow_once"}}}
}

func TestACPSubagentsPermissionOwnerAndBackground(t *testing.T) {
	log := &acpObservedLog{}
	var mu sync.Mutex
	frontCalls, backgroundCalls := 0, 0
	p, _ := observedProcess(t, ACPChatHooks{OnEvent: log.emit, Approve: func(_ context.Context, a ACPPermissionRequest) (chatmodel.ApprovalResponse, error) {
		mu.Lock()
		defer mu.Unlock()
		backgroundCalls++
		if a.SessionID != "child" || a.ChatID == "" {
			t.Error(a)
		}
		return chatmodel.ApprovalResponse{Decision: "once:opaque"}, nil
	}})
	front := observedTurn(p, func(_ context.Context, a chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		mu.Lock()
		defer mu.Unlock()
		frontCalls++
		if !strings.HasPrefix(a.Title, "Worker:") {
			t.Error(a)
		}
		return chatmodel.ApprovalResponse{Decision: "once:opaque"}, nil
	})
	subagentUpdate(t, p, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","title":"Worker","state":{"state":"running"}}`)
	prepared := p.observer.preparePermission(t.Context(), testACPPermission("child", "tool"), 200)
	answer, rpcErr := prepared.Run()
	if rpcErr != nil || answer.(acp.PermissionResult).Outcome.OptionID != "once:opaque" {
		t.Fatal(answer, rpcErr)
	}
	subagentUpdate(t, p, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"idle","stopReason":"end_turn"}}`)
	waiting := make(chan error, 1)
	go func() { waiting <- p.observer.wait(t.Context(), front) }()
	select {
	case err := <-waiting:
		t.Fatal("request write completion wasn't awaited", err)
	case <-time.After(10 * time.Millisecond):
	}
	prepared.Done()
	select {
	case err := <-waiting:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("request completion did not release wait")
	}
	front.cancel()
	front.pending.Wait()
	// 旧工具保留 session 归属，但其旧回调已解除；下一轮只能使用独立 chat hook。
	next := observedTurn(p, func(context.Context, chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		t.Error("old child approval migrated")
		return chatmodel.ApprovalResponse{}, nil
	})
	prepared = p.observer.preparePermission(t.Context(), testACPPermission("child", "tool"), 200)
	answer, rpcErr = prepared.Run()
	prepared.Done()
	if rpcErr != nil || answer.(acp.PermissionResult).Outcome.OptionID != "once:opaque" {
		t.Fatal(answer, rpcErr)
	}
	mu.Lock()
	if frontCalls != 1 || backgroundCalls != 1 {
		t.Fatal(frontCalls, backgroundCalls)
	}
	mu.Unlock()
	next.cancel()
}

func TestACPSubagentsPermissionEOFAndMissingHook(t *testing.T) {
	for _, withHook := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing", true: "EOF"}[withHook], func(t *testing.T) {
			log := &acpObservedLog{}
			started := make(chan struct{})
			hooks := ACPChatHooks{OnEvent: log.emit}
			if withHook {
				hooks.Approve = func(ctx context.Context, _ ACPPermissionRequest) (chatmodel.ApprovalResponse, error) {
					close(started)
					<-ctx.Done()
					return chatmodel.ApprovalResponse{}, ctx.Err()
				}
			}
			p, peer := observedProcess(t, hooks)
			subagentUpdate(t, p, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"idle"}}`)
			finished := make(chan error, 1)
			go func() {
				var result acp.PermissionResult
				err := peer.Call(t.Context(), "session/request_permission", testACPPermission("child", "background"), &result)
				if err == nil && result.Outcome.Outcome != "cancelled" {
					err = errors.New("missing hook approved")
				}
				finished <- err
			}()
			if withHook {
				select {
				case <-started:
				case <-time.After(time.Second):
					t.Fatal("hook not started")
				}
				_ = peer.Close()
			}
			select {
			case err := <-finished:
				if !withHook && err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("permission worker hung on EOF")
			}
			closed := make(chan struct{})
			go func() { _ = p.connection.Close(); close(closed) }()
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("Close waited for process cancellation")
			}
		})
	}
}

func TestACPSubagentsSinkFailureBudgetAndImmutable(t *testing.T) {
	log := &acpObservedLog{}
	p, _ := observedProcess(t, ACPChatHooks{OnEvent: log.emit})
	subagentUpdate(t, p, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"running"}}`)
	subagentUpdate(t, p, "child", `{"sessionUpdate":"agent_message_chunk","messageId":"m","content":{"type":"text","text":"fixture-"}}`)
	subagentUpdate(t, p, "child", `{"sessionUpdate":"agent_message_chunk","messageId":"m","content":{"type":"text","text":"secret"}}`)
	for _, e := range log.snapshot() {
		if e.Event.Part != nil && strings.Contains(e.Event.Part.Text, "fixture-") {
			t.Fatal("split secret leaked")
		}
		if e.Event.Part != nil && e.Event.Part.Native != nil && e.Event.Part.Native.Task != nil {
			e.Event.Part.Native.Task.Steps = nil
			e.Event.Part.Native.Task.WorkState = "mutated"
		}
	}
	p.observer.mu.Lock()
	s := p.observer.sessions["child"]
	if s.task.progress.WorkState != "running" || len(s.task.steps) != 1 {
		t.Fatal("hook mutated projection")
	}
	p.observer.bytes = acpTurnOutputLimit
	p.observer.mu.Unlock()
	prepared := p.observer.preparePermission(t.Context(), testACPPermission("child", "too-big"), 1)
	answer, rpcErr := prepared.Run()
	if prepared.Done != nil {
		prepared.Done()
	}
	if rpcErr != nil || answer.(acp.PermissionResult).Outcome.Outcome != "cancelled" || p.ctx.Err() == nil {
		t.Fatal("budget wasn't fail closed", answer, rpcErr)
	}
	q, _ := observedProcess(t, ACPChatHooks{OnEvent: func(context.Context, ACPChatEvent) error { return errors.New("private-hook-error") }})
	err := applyState(t, q, "root", `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"answer"}}`)
	if err == nil || strings.Contains(err.Error(), "private-hook-error") || q.ctx.Err() == nil {
		t.Fatal(err)
	}
}

func TestACPSubagentsDisconnectedDoesNotComplete(t *testing.T) {
	log := &acpObservedLog{}
	p, _ := observedProcess(t, ACPChatHooks{OnEvent: log.emit})
	subagentUpdate(t, p, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"running"}}`)
	p.client.Disconnect()
	p.observer.disconnected()
	// Disconnect 的异步通知可能在工具更新之后再发布状态事件，不能假定末项有 Part。
	for _, e := range log.snapshot() {
		part := e.Event.Part
		if part != nil && part.Native != nil && part.Native.Task != nil && part.Native.Task.WorkState == "unknown" {
			if e.State == nil || e.State.Connected || part.Native.Status != "unknown" {
				t.Fatal(e)
			}
			return
		}
	}
	t.Fatal("断连未将子任务标记为 unknown")
}
