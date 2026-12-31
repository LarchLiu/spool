package workspace

import (
	"bytes"
	"encoding/json"
	"sync"
)

// 内部 api.call 的结果不等于模型收到的工具结果；仅确认本次执行实际返回的完整回执。
type agentDelegationDeliveryKey struct{}

type agentDelegationDelivery struct {
	mu       sync.Mutex
	observed map[agentTaskPeerRef]delegationDeliveryReceipt
}

type delegationDeliveryReceipt struct {
	state  *agentDelegationWait
	bodies map[string]struct{}
}

func delegationJSONValue(body json.RawMessage) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	err := decoder.Decode(&value)
	return value, err
}

func (d *agentDelegationDelivery) observe(state *agentDelegationWait, operation remoteAgentOperation, body json.RawMessage) {
	if d == nil || state == nil || operation.Operation != "delegate" && operation.Operation != "task" && operation.Operation != "cancel" {
		return
	}
	var task remoteAgentMCPTask
	if json.Unmarshal(body, &task) != nil || task.ID == "" || !delegationTaskTerminal(task.Status) {
		return
	}
	value, err := delegationJSONValue(body)
	if err != nil {
		return
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.observed == nil {
		d.observed = make(map[agentTaskPeerRef]delegationDeliveryReceipt)
	}
	ref := agentTaskPeerRef{Server: operation.Server, TaskID: task.ID}
	state.mu.Lock()
	owner, owned := state.owned[ref]
	state.mu.Unlock()
	if owned && owner.turn != "" && task.TurnID != owner.turn {
		return
	}
	receipt := d.observed[ref]
	if receipt.bodies == nil {
		receipt = delegationDeliveryReceipt{state: state, bodies: make(map[string]struct{})}
	}
	// 同一执行中的 delegate/task 回执结构或时间可能不同；保留所有完整版本。
	receipt.bodies[string(canonical)] = struct{}{}
	d.observed[ref] = receipt
}

func (d *agentDelegationDelivery) delivered(body json.RawMessage) {
	value, err := delegationJSONValue(body)
	if err != nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	byBody := make(map[string][]agentTaskPeerRef, len(d.observed))
	for ref, receipt := range d.observed {
		for body := range receipt.bodies {
			byBody[body] = append(byBody[body], ref)
		}
	}
	// 迭代遍历，避免深层工具返回值消耗递归栈。字符串内的 JSON 不作为完整回执。
	queue := []any{value}
	for len(queue) > 0 {
		last := len(queue) - 1
		current := queue[last]
		queue = queue[:last]
		switch current := current.(type) {
		case map[string]any:
			if _, ok := current["task_id"].(string); ok {
				canonical, err := json.Marshal(current)
				if err == nil {
					// 相同正文可能来自不同服务器；无法确定归属时保留续接兜底。
					if refs := byBody[string(canonical)]; len(refs) == 1 {
						ref := refs[0]
						receipt := d.observed[ref]
						// 同一脚本可在观察到未启动的失败回执后重试，任务 ID 不变但执行已变化。
						turn, _ := current["turn_id"].(string)
						receipt.state.mu.Lock()
						if receipt.state.owned[ref].turn == turn {
							delete(receipt.state.pending, ref)
						}
						receipt.state.mu.Unlock()
					}
				}
			}
			for _, field := range current {
				queue = append(queue, field)
			}
		case []any:
			queue = append(queue, current...)
		}
	}
}
