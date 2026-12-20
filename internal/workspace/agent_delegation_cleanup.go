package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

func (s *agentDelegationWait) freezeOwned() map[agentTaskPeerRef]agentDelegationOwnedTask {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frozen = true
	owned := make(map[agentTaskPeerRef]agentDelegationOwnedTask, len(s.owned))
	for ref, task := range s.owned {
		owned[ref] = task
	}
	return owned
}

func delegationTaskTerminal(status string) bool {
	switch status {
	case "completed", "failed", "stopped", "interrupted":
		return true
	default:
		return false
	}
}

// 仅停止本回合实际准入的精确任务。独立 context 只延长清理等待，生产入口仍重验
// 登录、源 parent、目标绑定和 task 所属回合；不复活已取消的 MCP grant。
func (a *App) stopOwnedAgentDelegations(state *agentDelegationWait) error {
	owned := state.freezeOwned()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var workers sync.WaitGroup
	failures := make(chan error, len(owned))
	for ref, owner := range owned {
		workers.Go(func() {
			if err := a.stopOwnedAgentDelegation(ctx, ref, owner); err != nil {
				failures <- fmt.Errorf("delegated task %s cleanup is unconfirmed: %w", ref.TaskID, err)
			}
		})
	}
	workers.Wait()
	close(failures)
	var result error
	for err := range failures {
		result = errors.Join(result, err)
	}
	return result
}

func (a *App) stopOwnedAgentDelegation(ctx context.Context, ref agentTaskPeerRef, owner agentDelegationOwnedTask) error {
	if owner.terminal {
		return nil // 已经由生产查询确认的终态，无须延长授权再次查询或停止。
	}
	call := func(operation string) (remoteAgentTask, error) {
		op := remoteAgentOperation{Server: ref.Server, federationAgentPayload: federationAgentPayload{Operation: operation, TaskID: ref.TaskID}}
		body, err := a.remoteAgentAuthorized(ctx, owner.grant.identity, owner.grant.chat, owner.grant.turn, op, nil)
		var task remoteAgentTask
		if err == nil {
			err = json.Unmarshal(body, &task)
		}
		if err == nil && (task.ID != ref.TaskID || owner.turn != "" && task.TurnID != owner.turn) {
			err = errors.New("task identity or target turn changed")
		}
		return task, err
	}
	task, err := call("task")
	if err != nil || delegationTaskTerminal(task.Status) {
		return err
	}
	if owner.turn == "" || !delegationTaskPending(task.Status) {
		return errors.New("admitted target turn is unavailable")
	}
	task, err = call("cancel")
	if err != nil {
		return err
	}
	for !delegationTaskTerminal(task.Status) {
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		task, err = call("task")
		if err != nil {
			return err
		}
	}
	return nil
}
