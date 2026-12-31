package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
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
	var batch []agentAttention
	seen := make(map[string]int)
	answers := make(map[string][]map[string]any)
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
				if observed, ok := d.observed[string(encoded)]; ok {
					if i, found := seen[observed.ID]; !found {
						seen[observed.ID] = len(batch)
						batch = append(batch, observed)
					} else if !sameAttentionAnswer(batch[i], observed) {
						return nil, errAttentionConflict
					}
					// 完整返回的同一答复只登记一次，每份副本都补上相同的收据。
					answers[observed.ID] = append(answers[observed.ID], current["answer"].(map[string]any))
				}
			}
			for _, field := range current {
				queue = append(queue, field)
			}
		case []any:
			queue = append(queue, current...)
		}
	}
	if len(batch) > 0 {
		items, err := a.markAttentionAnswersDelivered(ctx, grant, batch, false)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			for _, answer := range answers[item.ID] {
				answer["delivered_at"] = item.Answer.DeliveredAt
				answer["read_at"] = item.Answer.ReadAt
			}
		}
	}
	return json.Marshal(value)
}

func (a *App) markAttentionAnswersDelivered(ctx context.Context, grant agentMCPGrant, batch []agentAttention, resumed bool) ([]agentAttention, error) {
	if len(batch) == 0 || len(batch) > attentionLimit || resumed && len(batch) != 1 || grant.messageTask == nil {
		return nil, errAttentionAccess
	}
	if grant.messageTask.peer != localAgentServer {
		return a.remoteAttentionDeliveries(ctx, grant, batch, resumed)
	}
	var changed bool
	value, err := a.childWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		parentTurn, err := a.checkAttentionChildTx(ctx, tx, grant)
		if err != nil {
			return nil, err
		}
		scope := grant.messageTask
		items, dirty, err := deliverAttentionAnswersTx(ctx, tx, scope.user, scope.parent, parentTurn, localAgentServer, scope.task, grant.turn, batch, resumed)
		changed = dirty
		return items, err
	})
	if err != nil {
		return nil, err
	}
	if changed {
		a.attentionChanged()
	}
	return value.([]agentAttention), nil
}

// 在授权事务内先核实整批执行与答复，再原子写入；幂等重试返回原收据。
func deliverAttentionAnswersTx(ctx context.Context, tx *sql.Tx, user, parent, parentTurn, server, task, turn string, batch []agentAttention, resumed bool) ([]agentAttention, bool, error) {
	items := make([]agentAttention, 0, len(batch))
	var updates []agentAttention
	seen := make(map[string]bool)
	for _, delivered := range batch {
		target := agentAttentionTarget{ID: delivered.ID, TaskID: delivered.TaskID, TurnID: delivered.TurnID}
		if !target.valid() || seen[target.ID] || delivered.Server != server || delivered.ParentTurn != parentTurn || target.TaskID != task || target.TurnID != turn {
			return nil, false, errAttentionAccess
		}
		seen[target.ID] = true
		item, err := readAgentAttentionOnServer(ctx, tx, user, parent, server, target)
		if err != nil {
			return nil, false, err
		}
		changed, err := applyAttentionDelivery(&item, delivered, resumed)
		if err != nil {
			return nil, false, err
		}
		items = append(items, item)
		if changed {
			updates = append(updates, item)
		}
	}
	for _, item := range updates {
		if err := updateAgentAttention(ctx, tx, item); err != nil {
			return nil, false, err
		}
	}
	return items, len(updates) > 0, nil
}
