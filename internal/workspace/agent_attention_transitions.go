package workspace

import "time"

// 本机与签名远端路径使用相同的不可改写答复和消费状态机。
func applyAttentionResponse(item *agentAttention, in agentAttentionRespond, parent bool) (bool, error) {
	if parent && item.Recipient != attentionParent && !(in.Escalate && item.AskedOf == attentionParent) {
		return false, errAttentionAccess
	}
	by, answer := "user", in.Text
	if parent {
		by = attentionParent
	}
	if in.Option > 0 {
		if in.Option > len(item.Options) {
			return false, errAttentionAccess
		}
		answer = item.Options[in.Option-1]
	}
	switch {
	case in.Return && item.State == attentionReturn && (item.Answer == nil && in.AnswerRevision == 0 || item.Answer != nil && item.Answer.Revision == in.AnswerRevision),
		in.Escalate && item.State == attentionOpen && item.Recipient == attentionUser && item.AskedOf == attentionParent,
		item.State == attentionReady && answer != "" && item.Answer != nil && item.Answer.By == by && item.Answer.Text == answer && item.Answer.Option == in.Option:
		return false, nil
	case in.Return && item.State == attentionOpen && in.AnswerRevision == 0,
		in.Return && item.State == attentionReady && item.Answer != nil && item.Answer.Revision == in.AnswerRevision:
		item.State, item.Reason = attentionReturn, "explicit_handoff"
	case item.State == attentionOpen && in.Escalate:
		item.Recipient, item.ParentDeliveredAt = attentionUser, 0
	case item.State == attentionOpen && answer != "":
		item.Answer = &agentAttentionAnswer{Revision: 1, By: by, Text: answer, Option: in.Option, CreatedAt: time.Now().UnixMilli()}
		item.State, item.ParentDeliveredAt = attentionReady, 0
	default:
		return false, errAttentionConflict
	}
	return true, nil
}

func sameAttentionAnswer(a, b agentAttention) bool {
	return a.ID == b.ID && a.Server == b.Server && a.TaskID == b.TaskID && a.TurnID == b.TurnID && a.ParentTurn == b.ParentTurn && a.Wait == b.Wait &&
		a.Answer != nil && b.Answer != nil &&
		a.Answer.Revision == b.Answer.Revision && a.Answer.Text == b.Answer.Text && a.Answer.Option == b.Answer.Option && a.Answer.By == b.Answer.By
}

func applyAttentionDelivery(item *agentAttention, delivered agentAttention, resumed bool) (bool, error) {
	if !sameAttentionAnswer(*item, delivered) {
		return false, errAttentionConflict
	}
	if item.State == attentionAcked || item.State == attentionReturn {
		return false, nil
	}
	if item.State != attentionReady {
		return false, errAttentionConflict
	}
	now := time.Now().UnixMilli()
	if item.Answer.DeliveredAt != 0 {
		if !resumed || item.ReminderAt != 0 {
			return false, nil
		}
		item.ReminderAt = now
		item.SystemResumes++
		return true, nil
	}
	item.Answer.DeliveredAt, item.Answer.ReadAt = now, now
	if resumed {
		item.SystemResumes++
	}
	return true, nil
}

func applyAttentionAck(item *agentAttention, in agentAttentionAckInput, resume *agentAttention) (bool, error) {
	if item.Answer == nil || item.Answer.Revision != in.AnswerRevision {
		return false, errAttentionConflict
	}
	resumed := resume != nil && sameAttentionAnswer(*item, *resume)
	if item.Answer.ReadAt == 0 && !resumed {
		return false, errAttentionConflict
	}
	state := attentionAcked
	if in.Return {
		state = attentionReturn
	}
	if item.State == state {
		return false, nil
	}
	if item.State != attentionReady {
		return false, errAttentionConflict
	}
	if resumed {
		if _, err := applyAttentionDelivery(item, *resume, true); err != nil {
			return false, err
		}
	}
	item.State = state
	if !in.Return {
		item.Answer.ProcessedAt = time.Now().UnixMilli()
	}
	return true, nil
}
