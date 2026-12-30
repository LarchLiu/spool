package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"time"
)

// 与委派回执共用同一个成功脚本返回边界；内部读取、字符串和部分结果不算交付。
type agentAttentionDeliveryKey struct{}

type agentAttentionDelivery struct {
	mu       sync.Mutex
	observed map[string]agentAttention
}

func (d *agentAttentionDelivery) observe(id string, value any) {
	if d == nil || id != "attention.wait" {
		return
	}
	item, ok := value.(agentAttention)
	if !ok || item.State != attentionReady || item.Answer == nil {
		return
	}
	body, err := json.Marshal(item)
	if err != nil {
		return
	}
	canonical, err := delegationJSONValue(body)
	if err != nil {
		return
	}
	body, err = json.Marshal(canonical)
	if err != nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.observed == nil {
		d.observed = make(map[string]agentAttention)
	}
	d.observed[string(body)] = item
}

func (d *agentAttentionDelivery) delivered(ctx context.Context, a *App, grant agentMCPGrant, body json.RawMessage) (json.RawMessage, error) {
	value, err := delegationJSONValue(body)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	queue := []any{value}
	seen := make(map[string]bool)
	for len(queue) > 0 {
		last := len(queue) - 1
		current := queue[last]
		queue = queue[:last]
		switch current := current.(type) {
		case map[string]any:
			if _, ok := current["attention_id"].(string); ok {
				encoded, err := json.Marshal(current)
				if err != nil {
					return nil, err
				}
				key := string(encoded)
				if observed, ok := d.observed[key]; ok && !seen[key] {
					item, err := a.markAttentionAnswerDelivered(ctx, grant, observed, false)
					if err != nil {
						return nil, err
					}
					if answer, ok := current["answer"].(map[string]any); ok && item.Answer != nil {
						answer["delivered_at"] = item.Answer.DeliveredAt
						answer["read_at"] = item.Answer.ReadAt
					}
					seen[key] = true
				}
			}
			for _, field := range current {
				queue = append(queue, field)
			}
		case []any:
			queue = append(queue, current...)
		}
	}
	updated, err := json.Marshal(value)
	return updated, err
}

func (a *App) markAttentionAnswerDelivered(ctx context.Context, grant agentMCPGrant, delivered agentAttention, resumed bool) (agentAttention, error) {
	if grant.messageTask != nil && grant.messageTask.peer != localAgentServer {
		return a.remoteAttentionValue(ctx, grant, remoteAttentionRequest{Operation: "delivered", Delivered: &delivered, Resumed: resumed}, 0)
	}
	changed := false
	value, err := a.attentionChildOperation(ctx, grant, agentAttentionTarget{ID: delivered.ID, TaskID: delivered.TaskID, TurnID: delivered.TurnID}, true, func(tx *sql.Tx, item agentAttention) (any, error) {
		if delivered.Answer == nil || item.Answer == nil || item.Answer.Revision != delivered.Answer.Revision ||
			item.Answer.Text != delivered.Answer.Text || item.Answer.Option != delivered.Answer.Option || item.Answer.By != delivered.Answer.By {
			return nil, errAttentionConflict
		}
		if item.State == attentionAcked || item.State == attentionReturn {
			return item, nil
		}
		if item.State != attentionReady {
			return nil, errAttentionConflict
		}
		now := time.Now().UnixMilli()
		if item.Answer.DeliveredAt != 0 {
			if resumed && item.ReminderAt == 0 {
				item.ReminderAt = now
				item.SystemResumes++
				if err := updateAgentAttention(ctx, tx, item); err != nil {
					return nil, err
				}
				changed = true
			}
			return item, nil
		}
		item.Answer.DeliveredAt, item.Answer.ReadAt = now, now
		if resumed {
			item.SystemResumes++
		}
		if err := updateAgentAttention(ctx, tx, item); err != nil {
			return nil, err
		}
		changed = true
		return item, nil
	})
	if err != nil {
		return agentAttention{}, err
	}
	if changed {
		a.attentionChanged()
	}
	return value.(agentAttention), nil
}
