package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

func (o *acpObserver) accountLocked(size int) error {
	if size < 0 || size > acpTurnOutputLimit-o.bytes {
		return errors.New("ACP observed output exceeds size limit")
	}
	o.bytes += size
	return nil
}

// 调用方持 p.mu、o.mu；只接受 SDK 已验证的会话，不自行 load／恢复 child。
func (o *acpObserver) sessionLocked(id string) (*acpObservedSession, error) {
	snapshot, err := o.p.client.Registry.Snapshot(id)
	if err != nil {
		return nil, err
	}
	protected := o.p.protectedValues()
	if cleanACPVisible(id, protected) != id {
		return nil, errors.New("ACP session identity contains a protected value")
	}
	s := o.sessions[id]
	if s == nil {
		turn := &acpTurn{ctx: o.p.ctx, cancel: func() {}, seed: o.generation + "\x00" + id, tools: make(map[string]acp.ToolCall), protected: append([]string(nil), protected...)}
		turn.result.SessionID = id
		s = &acpObservedSession{turn: turn, owners: make(map[string]*acpTurn), entities: make(map[string]acpEntityIdentity)}
		if snapshot.ParentID != "" {
			s.task = newLiveTask(turn.id("task", id), "Subagent")
			s.task.progress.ID = id
			s.task.progress.ParentID = snapshot.ParentID
			origin := ""
			if o.p.active != nil {
				origin = o.p.active.request.TurnID
			}
			s.entities[s.task.part.ID] = acpEntityIdentity{id: id, turnID: origin}
		}
		// turn 内部回调只收集事件，不在投影锁内调用宿主。
		turn.emit = func(e AgentEvent) error { s.events = append(s.events, cloneACPEvent(e)); return nil }
		o.sessions[id] = s
	}
	s.state = acpStateFromSnapshot(snapshot, protected)
	o.p.decorateACPState(s.state)
	options, err := rawACPConfigOptions(snapshot.ConfigOptions)
	if err != nil {
		return nil, err
	}
	s.turn.mu.Lock()
	s.turn.readConfig(options)
	s.turn.mu.Unlock()
	if s.task != nil {
		o.taskStateLocked(s)
	}
	return s, nil
}

func (o *acpObserver) taskStateLocked(s *acpObservedSession) {
	state := s.state
	if state.Title != nil {
		s.task.part.Name = chatmodel.Clip(*state.Title, 240)
	} else {
		s.task.part.Name = "Subagent"
	}
	if state.Description != nil {
		s.task.description = chatmodel.Clip(*state.Description, taskStepBytes)
	} else {
		s.task.description = ""
	}
	s.task.progress.WorkState = "unset"
	s.task.status = "unknown"
	if state.WorkState == nil {
		return
	}
	s.task.progress.WorkState = state.WorkState.State
	switch state.WorkState.State {
	case "running", "requires_action":
		s.task.status = chatmodel.ToolRunning
	case "idle":
		if reason := state.WorkState.StopReason; reason != nil {
			switch *reason {
			case acp.EndTurn:
				s.task.status = chatmodel.ToolCompleted
			case acp.Cancelled:
				s.task.status = "stopped"
			case acp.Refusal:
				s.task.status = chatmodel.ToolDeclined
			case acp.MaxTokens, acp.MaxTurnRequests, "error":
				s.task.status = chatmodel.ToolFailed
			}
		}
	}
	if !state.Connected {
		s.task.progress.WorkState = "unknown"
		if s.task.status == chatmodel.ToolRunning {
			s.task.status = "unknown"
		}
	}
}

func (o *acpObserver) ownerLocked(s *acpObservedSession, key string) *acpTurn {
	if key != "" {
		if owner, known := s.owners[key]; known {
			if owner != nil && owner.ctx.Err() == nil {
				return owner
			}
			return nil
		}
		s.owners[key] = o.p.active
	}
	if o.p.active != nil && o.p.active.ctx.Err() == nil {
		return o.p.active
	}
	return nil
}

// 有序阶段把前台投影也计入 pending；detach 后 Wait 不会漏掉锁外的发布。
type acpFrontDelivery struct {
	turn           *acpTurn
	previous, done chan struct{}
}

func (o *acpObserver) admitLocked(front *acpTurn) *acpFrontDelivery {
	if front != nil && front.ctx.Err() == nil {
		front.pending.Add(1)
		o.deliveries++
		delivery := &acpFrontDelivery{turn: front, previous: o.frontTail, done: make(chan struct{})}
		o.frontTail = delivery.done
		return delivery
	}
	return nil
}

func (o *acpObserver) delivered(delivery *acpFrontDelivery) {
	// 即使本批失败也不抢过此前批次；这里不持投影锁。
	<-delivery.previous
	close(delivery.done)
	delivery.turn.pending.Done()
	o.mu.Lock()
	o.deliveries--
	o.mu.Unlock()
	o.activity()
	o.signal()
}

func (o *acpObserver) notification(ctx context.Context, update acp.SessionUpdate, size int) error {
	decoded, err := acp.DecodeUpdate(update.Update)
	if err != nil {
		return err
	}
	o.activity()
	o.p.mu.Lock()
	o.mu.Lock()
	if err = o.accountLocked(size); err != nil {
		o.mu.Unlock()
		o.p.mu.Unlock()
		return err
	}
	if o.p.creatingSession {
		if len(o.initial) >= 64 {
			o.mu.Unlock()
			o.p.mu.Unlock()
			return errors.New("ACP initial updates exceed size limit")
		}
		update.Update = append(json.RawMessage(nil), update.Update...)
		o.initial = append(o.initial, update)
		o.mu.Unlock()
		o.p.mu.Unlock()
		return nil
	}
	events, front, err := o.projectLocked(update, decoded)
	delivery := o.admitLocked(front)
	o.mu.Unlock()
	o.p.mu.Unlock()
	if delivery != nil {
		defer o.delivered(delivery)
		<-delivery.previous
	} else {
		front = nil
	}
	if err != nil {
		return err
	}
	o.activity()
	defer o.signal()
	sinkErr := o.publish(ctx, events)
	forwardErr := o.forward(front, update, decoded, events)
	if sinkErr != nil {
		return sinkErr
	}
	return forwardErr
}

func (o *acpObserver) projectLocked(update acp.SessionUpdate, decoded any) ([]acpObservedEvent, *acpTurn, error) {
	s, err := o.sessionLocked(update.SessionID)
	if err != nil {
		return nil, nil, err
	}
	var events []acpObservedEvent
	front := o.p.active
	switch value := decoded.(type) {
	case *acp.SubagentUpdate:
		child, err := o.sessionLocked(value.SessionID)
		if err != nil {
			return nil, nil, err
		}
		if child.state.WorkState != nil && child.state.WorkState.State == "idle" {
			// idle 不关闭 session／message；后台续写仍共用原脱敏流。
			if child.state.WorkState.StopReason != nil && *child.state.WorkState.StopReason == acp.Cancelled {
				// Agent 已确认取消这一 session；仅取消该 session 的未决请求。
				for request := range o.requests {
					if request.session == value.SessionID {
						request.cancel()
					}
				}
			}
		}
		events = append(events, o.drainLocked(value.SessionID, child)...)
		events = append(events, acpObservedEvent{session: value.SessionID, event: AgentEvent{Type: "acp_state", SessionID: value.SessionID, ACPState: cloneACPState(child.state)}, state: cloneACPState(child.state)})
		events = append(events, o.taskEventLocked(value.SessionID, child)...)
	case *acp.SessionMessage, *acp.SessionMessageChunk:
		events, err = o.messageLocked(update.SessionID, s, decoded)
	case *acp.MessageChunk, *acp.ToolCall:
		key := ""
		switch v := decoded.(type) {
		case *acp.MessageChunk:
			if v.MessageID != "" {
				key = "message:" + v.MessageID
			}
		case *acp.ToolCall:
			key = "tool:" + v.ToolCallID
		}
		owner := o.ownerLocked(s, key)
		if s.task == nil {
			front = owner
		}
		if err = s.turn.update(update.Update); err != nil {
			return nil, nil, err
		}
		// update 创建实际 canonical 文本段后才记录匿名实体，排空前固定其原始归属。
		s.rememberEntity(decoded, owner)
		events = o.drainLocked(update.SessionID, s)
	case *acp.ConfigOptionUpdate:
		s.events = append(s.events, AgentEvent{Type: "model", Model: s.turn.result.Model, ReasoningEffort: s.turn.result.ReasoningEffort})
		events = o.drainLocked(update.SessionID, s)
	default:
		if _, unknown := decoded.(acp.UnknownUpdate); unknown {
			return nil, nil, nil
		}
		// metadata 不打断普通文本流；跨 chunk 凭据前缀留在对应 session。
	}
	if err != nil {
		return nil, nil, err
	}
	if s.task == nil {
		if err = o.p.refreshStateLocked(); err != nil {
			return nil, nil, err
		}
		switch decoded.(type) {
		case *acp.MessageChunk, *acp.ToolCall:
		default:
			events = append(events, acpObservedEvent{session: update.SessionID, event: AgentEvent{Type: "acp_state", SessionID: update.SessionID, ACPState: cloneACPState(s.state)}, state: cloneACPState(s.state)})
		}
	} else {
		events = append(events, o.taskEventLocked(update.SessionID, s)...)
	}
	o.identifyLocked(events)
	return events, front, nil
}

func (o *acpObserver) drainLocked(id string, s *acpObservedSession) []acpObservedEvent {
	var events []acpObservedEvent
	for _, e := range s.events {
		e.SessionID = id
		events = append(events, acpObservedEvent{session: id, event: e, state: cloneACPState(s.state)})
		if s.task == nil || e.Part == nil {
			continue
		}
		part := e.Part
		if part.Kind == "text" || part.Kind == "thinking" {
			text := part.Text
			for _, step := range s.task.steps {
				if step.ID == part.ID {
					text = step.Text + text
					break
				}
			}
			text = chatmodel.Clip(text, taskStepBytes)
			s.task.progress.Summary = text
			s.task.step(chatmodel.TaskStep{ID: part.ID, Kind: chatmodel.TaskStepMessage, Text: text})
		} else if part.Kind == "tool_use" || part.Kind == "tool_result" {
			status := ""
			if part.Native != nil {
				status = part.Native.Status
			}
			if part.Kind == "tool_use" {
				s.task.tool(part.ID, part.Name)
			}
			s.task.step(chatmodel.TaskStep{ID: part.ID, Kind: "tool", Name: part.Name, Text: part.Text, Status: status})
		}
	}
	s.events = nil
	events = append(events, o.taskEventLocked(id, s)...)
	o.identifyLocked(events)
	return events
}

func (o *acpObserver) taskEventLocked(id string, s *acpObservedSession) []acpObservedEvent {
	if s.task == nil {
		return nil
	}
	e, changed := s.task.event()
	if !changed {
		return nil
	}
	e.SessionID = id
	events := []acpObservedEvent{{session: id, event: cloneACPEvent(e), state: cloneACPState(s.state)}}
	o.identifyLocked(events)
	return events
}

func (o *acpObserver) forward(front *acpTurn, update acp.SessionUpdate, decoded any, events []acpObservedEvent) error {
	if front == nil {
		return nil
	}
	// 子正文只发布到 observer，前台只接收任务卡快照。
	for _, e := range events {
		if e.event.Part == nil || e.event.Part.Native == nil || e.event.Part.Native.Task == nil {
			continue
		}
		part := *cloneACPEvent(e.event).Part
		part.Replace = true
		front.mu.Lock()
		event, err := front.storeToolPart(part)
		front.mu.Unlock()
		if err != nil {
			return err
		}
		if front.ctx.Err() == nil {
			if err = front.emit(event); err != nil {
				return err
			}
		}
	}
	if update.SessionID != front.result.SessionID {
		return nil
	}
	switch decoded.(type) {
	case *acp.MessageChunk, *acp.ToolCall:
		if err := front.update(update.Update); err != nil {
			return err
		}
	case *acp.ConfigOptionUpdate:
		for _, e := range events {
			if e.session == update.SessionID && e.state != nil {
				options, err := rawACPConfigOptions(e.state.ConfigOptions)
				if err != nil {
					return err
				}
				front.mu.Lock()
				front.readConfig(options)
				model := AgentEvent{Type: "model", Model: front.result.Model, ReasoningEffort: front.result.ReasoningEffort}
				front.mu.Unlock()
				if err = front.emit(model); err != nil {
					return err
				}
				break
			}
		}
	}
	for _, e := range events {
		if e.session == update.SessionID && e.event.Type == "acp_state" {
			return front.observeACPState(e.state)
		}
	}
	return nil
}

func (o *acpObserver) messageLocked(id string, s *acpObservedSession, decoded any) ([]acpObservedEvent, error) {
	messageID := ""
	switch v := decoded.(type) {
	case *acp.SessionMessage:
		messageID = v.MessageID
	case *acp.SessionMessageChunk:
		messageID = v.MessageID
	}
	snapshot, err := o.p.client.Registry.Snapshot(id)
	if err != nil {
		return nil, err
	}
	for _, message := range snapshot.Messages {
		if message.MessageID != messageID {
			continue
		}
		// 完整替换仍可能以凭据前缀结尾，不能先发布前缀再等待下一 chunk。
		safe := func(text string) string {
			stream := acpTextStream{}
			clean := stream.redact(text, s.turn.protected)
			if stream.pending != "" {
				clean += "[redacted]"
			}
			return clean
		}
		b, _ := json.Marshal(message)
		b = sanitizeACPJSON(b, s.turn.protected)
		var visible acp.SessionMessageSnapshot
		if json.Unmarshal(b, &visible) != nil {
			return nil, errors.New("ACP message cannot be projected")
		}
		var text strings.Builder
		if visible.Content != nil {
			stream := acpTextStream{}
			lastText := -1
			for i := range *visible.Content {
				block := &(*visible.Content)[i]
				if block.Type == "text" {
					block.Text = stream.redact(block.Text, s.turn.protected)
					lastText = i
				}
			}
			if stream.pending != "" && lastText >= 0 {
				(*visible.Content)[lastText].Text += "[redacted]"
			}
			for i := range *visible.Content {
				block := &(*visible.Content)[i]
				if block.Type == "text" {
					// 扩展 text block 序列化优先使用 Raw，必须同步脱敏正文。
					if len(block.Raw) != 0 {
						var fields map[string]json.RawMessage
						if json.Unmarshal(block.Raw, &fields) != nil {
							return nil, errors.New("ACP message content cannot be projected")
						}
						fields["text"], _ = json.Marshal(block.Text)
						block.Raw, err = json.Marshal(fields)
						if err != nil {
							return nil, errors.New("ACP message content cannot be projected")
						}
					}
					text.WriteString(block.Text)
				} else {
					text.WriteString("[Unsupported ACP message content]")
				}
			}
		}
		// 跨 content block 的凭据也要在合并后的展示文本中遮蔽。
		clean := safe(text.String())
		part := chatmodel.Part{ID: s.turn.id("session_message", messageID), Role: "assistant", Kind: "text", Text: clean, Replace: true}
		if s.entities == nil {
			s.entities = make(map[string]acpEntityIdentity)
		}
		s.entities[part.ID] = acpEntityIdentity{id: messageID}
		if visible.SenderSessionID != nil {
			part.Name = safe(*visible.SenderSessionID)
		}
		events := []acpObservedEvent{{session: id, event: AgentEvent{Type: "acp_message", SessionID: id, Part: &part}, state: cloneACPState(s.state), message: &visible}}
		if s.task != nil {
			step := chatmodel.TaskStep{ID: part.ID, Kind: chatmodel.TaskStepMessage, Text: chatmodel.Clip(clean, taskStepBytes)}
			found := false
			for i := range s.task.steps {
				if s.task.steps[i].ID == part.ID {
					s.task.steps[i] = step
					found = true
					break
				}
			}
			if !found {
				s.task.step(step)
			}
			s.task.progress.Summary = step.Text
			events = append(events, o.taskEventLocked(id, s)...)
		}
		return events, nil
	}
	return nil, nil
}

// bind 重放宿主在 session/new 之前有界暂存的正文；状态／拓扑仍来自 SDK。
func (o *acpObserver) bind(ctx context.Context) error {
	first := true
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		o.p.mu.Lock()
		o.mu.Lock()
		if !first && len(o.initial) == 0 {
			o.p.creatingSession = false
			o.p.replaying = false
			o.mu.Unlock()
			o.p.mu.Unlock()
			return nil
		}
		var events []acpObservedEvent
		var err error
		for _, update := range o.initial {
			decoded, e := acp.DecodeUpdate(update.Update)
			if e != nil {
				err = e
				break
			}
			es, _, e := o.projectLocked(update, decoded)
			if e != nil {
				err = e
				break
			}
			events = append(events, es...)
		}
		o.initial = nil
		if err == nil && first {
			var snapshots []acp.SessionSnapshot
			snapshots, err = o.p.client.Registry.Subtree(o.p.session.SessionID)
			for _, snapshot := range snapshots {
				s, e := o.sessionLocked(snapshot.SessionID)
				if e != nil {
					err = e
					break
				}
				events = append(events, acpObservedEvent{session: snapshot.SessionID, event: AgentEvent{Type: "acp_state", SessionID: snapshot.SessionID, ACPState: cloneACPState(s.state)}, state: cloneACPState(s.state)})
				events = append(events, o.taskEventLocked(snapshot.SessionID, s)...)
			}
		}
		first = false
		o.identifyLocked(events)
		o.mu.Unlock()
		o.p.mu.Unlock()
		if err != nil {
			return err
		}
		// 发布期间仍有界暂存新通知，避免 initial 快照晚于新事件覆盖显示。
		if err = o.publish(ctx, events); err != nil {
			return err
		}
	}
}

// 调用方持 p.mu；新 prompt 只切换匿名 Part 身份，保留同 session 的未决脱敏前缀。
// 有 messageId 的旧实体不切段；前台副本也继承前缀，不能泄漏下一 Run 的凭据后半段。
func (o *acpObserver) beginFrontLocked(front *acpTurn) ([]acpObservedEvent, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	s := o.sessions[o.p.session.SessionID]
	if s == nil {
		return nil, nil
	}
	s.turn.mu.Lock()
	if stream := s.turn.textStream; stream != nil && stream.messageID == "" {
		s.turn.beginAnonymousPart(stream)
		front.mu.Lock()
		front.beginAnonymousPart(stream)
		front.mu.Unlock()
	}
	s.turn.mu.Unlock()
	return nil, nil
}

func (o *acpObserver) frontTasks(turn *acpTurn) error {
	o.p.mu.Lock()
	o.mu.Lock()
	var events []acpObservedEvent
	for id, s := range o.sessions {
		if s.task != nil && s.task.last.Native != nil {
			events = append(events, acpObservedEvent{session: id, event: AgentEvent{Part: cloneACPEvent(AgentEvent{Part: &s.task.last}).Part}})
		}
	}
	delivery := o.admitLocked(turn)
	o.mu.Unlock()
	o.p.mu.Unlock()
	if delivery == nil {
		return nil
	}
	defer o.delivered(delivery)
	<-delivery.previous
	return o.forward(turn, acp.SessionUpdate{}, nil, events)
}
