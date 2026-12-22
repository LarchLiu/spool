package agent

import "spool/sdk/acp"

// 实体归属不携带 callbacks，detach 后仍能安全更新原历史条目。
func (s *acpObservedSession) rememberEntity(decoded any, owner *acpTurn) {
	id, partID := "", ""
	generated := false
	switch value := decoded.(type) {
	case *acp.MessageChunk:
		kind := "text"
		if value.SessionUpdate == "agent_thought_chunk" {
			kind = "thinking"
		}
		if value.MessageID == "" {
			// 匿名正文仍有本连接的 canonical segment；只记录首次捕获的 owner。
			// 重放不以这些生成身份跨连接去重，也不把 idle 段迁到下一回合。
			s.turn.mu.Lock()
			stream := s.turn.textStream
			if stream != nil && stream.messageID == "" && stream.part.Kind == kind {
				partID = stream.part.ID
			}
			s.turn.mu.Unlock()
			if partID == "" {
				return
			}
			id, generated = "segment:"+partID, true
		} else {
			id, partID = value.MessageID, s.turn.id(kind, "message:"+value.MessageID)
		}
	case *acp.ToolCall:
		id, partID = value.ToolCallID, s.turn.id("tool", value.ToolCallID)
	default:
		return
	}
	if s.entities == nil {
		s.entities = make(map[string]acpEntityIdentity)
	}
	if _, exists := s.entities[partID]; exists {
		return
	}
	origin := ""
	if owner != nil {
		origin = owner.request.TurnID
	}
	if !generated && s.turn.clean(id) != id {
		id = ""
		origin = ""
	}
	s.entities[partID] = acpEntityIdentity{id: id, turnID: origin}
}

// 调用方持 p.mu、o.mu；所有权与 replay 在发布前捕获，而非锁外读取 active。
func (o *acpObserver) identifyLocked(events []acpObservedEvent) {
	for i := range events {
		e := &events[i]
		e.replay = o.p.replaying
		if e.event.Type == "model" && e.session == o.p.session.SessionID && o.p.active != nil && o.p.active.ctx.Err() == nil {
			e.turnID = o.p.active.request.TurnID
		}
		s := o.sessions[e.session]
		if s == nil || e.event.Part == nil {
			continue
		}
		identity := s.entities[e.event.Part.ID]
		e.entityID, e.turnID = identity.id, identity.turnID
	}
}
