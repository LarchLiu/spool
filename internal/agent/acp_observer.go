package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

// ACPChatHooks 属于 chat／连接，而非某次 Run。回调须快速返回，不得等待同连接 RPC 或 Close。
// OnEvent 是完整 session 流；Run.emit 只是前台视图，不能把两者重复写为两份历史。
type ACPChatHooks struct {
	OnEvent func(context.Context, ACPChatEvent) error
	Approve func(context.Context, ACPPermissionRequest) (chatmodel.ApprovalResponse, error)
}

type ACPChatEvent struct {
	ChatID, RootSessionID, SessionID string
	Generation, TurnID, EntityID     string
	Replay                           bool
	Event                            AgentEvent
	State                            *ACPStateSnapshot
	Message                          *acp.SessionMessageSnapshot
}

type ACPPermissionRequest struct {
	Generation                       string
	ChatID, RootSessionID, SessionID string
	Request                          chatmodel.ApprovalRequest
}

// SetChatHooks 仅供可信 Go 宿主在首次启动前装配。不改变存活连接的能力／审批策略。
func (r *ACPRunner) SetChatHooks(chatID string, hooks ACPChatHooks) error {
	if !chatmodel.ValidID(chatID) || hooks.OnEvent == nil {
		return errors.New("ACP chat hooks require an identity and event handler")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return errors.New("ACP runner is closed")
	}
	if c := r.chats[chatID]; c != nil && (c.busy || c.process != nil) {
		return errors.New("ACP chat hooks cannot change on an existing process")
	}
	if r.hooks == nil {
		r.hooks = make(map[string]ACPChatHooks)
	}
	r.hooks[chatID] = hooks
	return nil
}

type acpObservedSession struct {
	turn  *acpTurn
	task  *liveTask
	state *ACPStateSnapshot
	// nil owner 仍表示已知实体；结束后不保留旧回合回调，也不迁到新回合。
	owners   map[string]*acpTurn
	entities map[string]acpEntityIdentity
	events   []AgentEvent
}

type acpEntityIdentity struct{ id, turnID string }

type acpObservedEvent struct {
	session          string
	entityID, turnID string
	replay           bool
	event            AgentEvent
	state            *ACPStateSnapshot
	message          *acp.SessionMessageSnapshot
}

type acpObserver struct {
	p                  *acpProcess
	r                  *ACPRunner
	chatID, generation string
	hooks              ACPChatHooks
	// 投影采用 p.mu → mu；调用任何宿主 hook 前释放这两把锁。
	mu         sync.Mutex
	sessions   map[string]*acpObservedSession
	requests   map[*acpObservedPermission]struct{}
	deliveries int
	frontTail  chan struct{}
	changed    chan struct{}
	bytes      int
	initial    []acp.SessionUpdate
	stopping   bool
	err        error
}

type acpObservedPermission struct {
	cancel  context.CancelFunc
	session string
	owner   *acpTurn
}

func newACPObserver(r *ACPRunner, chatID string, hooks ACPChatHooks) *acpObserver {
	tail := make(chan struct{})
	close(tail)
	return &acpObserver{r: r, chatID: chatID, generation: newUUID(), hooks: hooks, frontTail: tail,
		sessions: make(map[string]*acpObservedSession), requests: make(map[*acpObservedPermission]struct{}), changed: make(chan struct{}, 1)}
}

func (o *acpObserver) signal() {
	select {
	case o.changed <- struct{}{}:
	default:
	}
}

func (o *acpObserver) fail(message string) error {
	err := errors.New(message)
	o.mu.Lock()
	if o.err == nil {
		o.err = err
	}
	o.mu.Unlock()
	o.signal()
	o.p.cancel()
	return err
}

func (o *acpObserver) publish(ctx context.Context, events []acpObservedEvent) error {
	for _, e := range events {
		event := ACPChatEvent{ChatID: o.chatID, RootSessionID: o.p.sessionID(), SessionID: e.session,
			Generation: o.generation, TurnID: e.turnID, EntityID: e.entityID, Replay: e.replay,
			Event: cloneACPEvent(e.event), State: cloneACPState(e.state), Message: e.message}
		if err := o.hooks.OnEvent(ctx, event); err != nil {
			return o.fail("ACP session event handler failed")
		}
	}
	return nil
}

// 可信 Go 消费方也不能修改内部快照，Native 不依赖公共 JSON 的省略规则。
func cloneACPEvent(e AgentEvent) AgentEvent {
	e.ACPState = cloneACPState(e.ACPState)
	if e.Part != nil {
		b, _ := json.Marshal(e.Part)
		var p chatmodel.Part
		_ = json.Unmarshal(b, &p)
		p.Replace, p.NativeTurnID, p.NativeInputID = e.Part.Replace, e.Part.NativeTurnID, e.Part.NativeInputID
		if e.Part.Native != nil {
			b, _ = json.Marshal(e.Part.Native)
			p.Native = &chatmodel.ToolNative{}
			_ = json.Unmarshal(b, p.Native)
			if e.Part.Native.Task != nil {
				for i := range e.Part.Native.Task.Steps {
					p.Native.Task.Steps[i].ID = e.Part.Native.Task.Steps[i].ID
					p.Native.Task.Steps[i].Input = e.Part.Native.Task.Steps[i].Input
				}
			}
		}
		e.Part = &p
	}
	return e
}

// 后台活动与 idle timer 在 runner 锁内排序，不能被上一代计时器清理。
func (o *acpObserver) activity() {
	if o.r == nil {
		return
	}
	o.r.mu.Lock()
	defer o.r.mu.Unlock()
	c := o.r.chats[o.chatID]
	if c == nil || c.process != o.p {
		return
	}
	c.idleSince = time.Now()
	if !c.busy {
		o.r.scheduleIdleLocked(o.chatID, c)
	}
}

func (o *acpObserver) busyLocked() bool {
	if len(o.requests) != 0 || o.deliveries != 0 {
		return true
	}
	for _, s := range o.sessions {
		if s.state != nil && s.state.Connected && s.state.WorkState != nil &&
			(s.state.WorkState.State == "running" || s.state.WorkState.State == "requires_action") {
			return true
		}
	}
	return false
}

func (o *acpObserver) busy() bool { o.mu.Lock(); defer o.mu.Unlock(); return o.busyLocked() }

func (o *acpObserver) wait(ctx context.Context, turn *acpTurn) error {
	for {
		o.p.mu.Lock()
		o.mu.Lock()
		err, busy := o.err, o.busyLocked()
		var events []acpObservedEvent
		if err == nil && ctx.Err() == nil && !busy {
			events, err = o.finishRootLocked(turn)
			o.detachLocked(turn)
		}
		o.mu.Unlock()
		o.p.mu.Unlock()
		// detach 后即使前台同时取消，也不能丢掉已物化的权威终态。
		if !busy {
			err = errors.Join(err, o.publish(o.p.ctx, events))
		}
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !busy {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-o.p.connection.Done():
			return o.p.connection.Err()
		case <-o.changed:
		}
	}
}

// 调用方持 p.mu、o.mu，在 detach 清除归属前结算本轮 root 工具。
// session 文本流和 child 工作独立于前台回合，不能对整个 session 调用 finish。
func (o *acpObserver) finishRootLocked(turn *acpTurn) ([]acpObservedEvent, error) {
	id := o.p.session.SessionID
	s := o.sessions[id]
	if s == nil {
		return nil, nil
	}
	s.turn.mu.Lock()
	failed := "failed"
	var finishErr error
	for toolID, call := range s.turn.tools {
		if s.owners["tool:"+toolID] != turn || call.Status != nil && (*call.Status == "completed" || *call.Status == "failed") {
			continue
		}
		if err := s.turn.mergeTool(acp.ToolCall{ToolCallID: toolID, Status: &failed}); err != nil {
			finishErr = errors.Join(finishErr, err)
		}
	}
	s.turn.mu.Unlock()
	return o.drainLocked(id, s), finishErr
}

func (o *acpObserver) detachLocked(turn *acpTurn) {
	if o.p.active == turn {
		o.p.active = nil
	}
	for _, s := range o.sessions {
		for key, owner := range s.owners {
			if owner == turn {
				s.owners[key] = nil
			}
		}
	}
}

func (o *acpObserver) stopRequests() {
	o.mu.Lock()
	o.stopping = true
	var cancels []context.CancelFunc
	for request := range o.requests {
		cancels = append(cancels, request.cancel)
	}
	o.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	o.signal()
}

// 断连不是成功；保留最后工具／消息，停止显示已确认的当前活动。
func (o *acpObserver) disconnected() {
	o.stopRequests()
	o.p.mu.Lock()
	o.mu.Lock()
	var events []acpObservedEvent
	for id, s := range o.sessions {
		if s.state == nil {
			continue
		}
		s.state = cloneACPState(s.state)
		s.state.Connected = false
		events = append(events, acpObservedEvent{session: id, event: AgentEvent{Type: "acp_disconnected", SessionID: id}, state: cloneACPState(s.state)})
		if s.task != nil {
			s.task.progress.WorkState = "unknown"
			if s.task.status == chatmodel.ToolRunning {
				s.task.status = "unknown"
			}
			events = append(events, o.taskEventLocked(id, s)...)
		}
	}
	o.mu.Unlock()
	o.p.mu.Unlock()
	_ = o.publish(o.p.ctx, events)
	o.signal()
}

// 只给 SDK 当前允许取消的 child 发送 cancel；写出通知不代表停工。
func (o *acpObserver) cancelChildren(ctx context.Context) {
	o.mu.Lock()
	ids := make([]string, 0, len(o.sessions))
	for id, s := range o.sessions {
		if s.task != nil {
			ids = append(ids, id)
		}
	}
	o.mu.Unlock()
	for _, id := range ids {
		_ = o.p.client.Cancel(ctx, id)
	}
}

// preparePermission 在有序阶段捕获 session／owner／不可变审批快照，异步部分不读 active。
func (o *acpObserver) preparePermission(ctx context.Context, params acp.PermissionParams, size int) acp.PreparedRequest {
	cancelled := func() acp.PreparedRequest {
		return acp.PreparedRequest{Run: func() (any, *acp.RPCError) { return acp.CancelledPermission(), nil }}
	}
	o.activity()
	o.p.mu.Lock()
	o.mu.Lock()
	if o.stopping || o.p.creatingSession {
		o.mu.Unlock()
		o.p.mu.Unlock()
		return cancelled()
	}
	s, err := o.sessionLocked(params.SessionID)
	if err != nil {
		o.mu.Unlock()
		o.p.mu.Unlock()
		return cancelled()
	}
	if err = o.accountLocked(size); err != nil {
		o.mu.Unlock()
		o.p.mu.Unlock()
		_ = o.fail("ACP observed output exceeds size limit")
		return cancelled()
	}
	owner := o.ownerLocked(s, "tool:"+params.ToolCall.ToolCallID)
	requestCtx, cancel := context.WithCancel(ctx)
	var stopOwner func() bool
	if owner != nil {
		stopOwner = context.AfterFunc(owner.ctx, cancel)
		owner.pending.Add(1)
	}
	pending := &acpObservedPermission{cancel: cancel, session: params.SessionID, owner: owner}
	o.requests[pending] = struct{}{}
	delivery := o.admitLocked(owner)
	s.rememberEntity(&params.ToolCall, owner)
	approval, rpcErr := s.turn.preparePermission(params, size)
	if s.task != nil {
		approval.Title = s.task.part.Name + ": " + approval.Title
	}
	events := o.drainLocked(params.SessionID, s)
	o.mu.Unlock()
	o.p.mu.Unlock()
	if delivery != nil {
		defer o.delivered(delivery)
		<-delivery.previous
	}
	if rpcErr != nil {
		_ = o.fail("invalid or unsupported ACP permission request")
	}
	if err = o.publish(ctx, events); err != nil {
		rpcErr = &acp.RPCError{Code: acp.InternalError, Message: "ACP session event handler failed"}
	}
	if owner != nil && rpcErr == nil {
		if s.task == nil {
			_, rpcErr = owner.preparePermission(params, size)
		} else if err = o.forward(owner, acp.SessionUpdate{}, nil, events); err != nil {
			_ = o.fail("ACP foreground event handler failed")
			rpcErr = &acp.RPCError{Code: acp.InternalError, Message: "ACP foreground event handler failed"}
		}
	}
	o.activity()
	o.signal()
	return acp.PreparedRequest{
		Run: func() (any, *acp.RPCError) {
			if rpcErr != nil {
				return nil, rpcErr
			}
			if requestCtx.Err() != nil {
				return acp.CancelledPermission(), nil
			}
			var approve func(context.Context, chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error)
			if owner != nil {
				approve = owner.request.Approve
			} else if o.hooks.Approve != nil {
				approve = func(c context.Context, a chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
					return o.hooks.Approve(c, ACPPermissionRequest{Generation: o.generation, ChatID: o.chatID, RootSessionID: o.p.sessionID(), SessionID: params.SessionID, Request: a})
				}
			}
			if approve == nil || len(approval.Decisions) == 0 {
				return acp.CancelledPermission(), nil
			}
			answer, err := approve(requestCtx, approval)
			if requestCtx.Err() != nil {
				return acp.CancelledPermission(), nil
			}
			if err != nil {
				_ = o.fail("ACP approval handler failed")
				return acp.CancelledPermission(), nil
			}
			answer, err = approval.NormalizeResponse(answer)
			if err != nil {
				_ = o.fail("ACP approval returned an unknown option")
				return acp.CancelledPermission(), nil
			}
			return acp.PermissionResult{Outcome: acp.PermissionOutcome{Outcome: "selected", OptionID: answer.Decision}}, nil
		},
		Done: func() {
			cancel()
			if stopOwner != nil {
				stopOwner()
			}
			o.mu.Lock()
			delete(o.requests, pending)
			o.mu.Unlock()
			if owner != nil {
				owner.pending.Done()
			}
			o.activity()
			o.signal()
		},
	}
}
