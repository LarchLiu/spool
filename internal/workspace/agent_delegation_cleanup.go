package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	chatmodel "spool/internal/model"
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

func (a *App) stopOwnedAgentDelegation(ctx context.Context, ref agentTaskPeerRef, owner agentDelegationOwnedTask) (stopErr error) {
	if owner.grant.mandate == nil && owner.terminal && owner.status != "interrupted" {
		return nil // 已核实的终态不需要再获取取消权限。
	}
	if owner.turn == "" {
		return errors.New("admitted target turn is unavailable")
	}
	attempt := chatmodel.NewID()
	requested, err := a.store.requestDelegationStop(ref, owner, attempt)
	if err != nil {
		return err // 停止意图未落盘，不发送取消。
	}
	if !requested {
		return nil // 持久事实已解决；旧快照不重新获取取消权限或打开停止义务。
	}
	defer func() {
		state, reason := "confirmed", ""
		if stopErr != nil {
			state, reason = "unconfirmed", "verification_failed"
			if errors.Is(stopErr, errDelegationExecutionChanged) {
				reason = "execution_changed"
			} else if errors.Is(stopErr, context.DeadlineExceeded) {
				reason = "timeout"
			}
		}
		stopErr = errors.Join(stopErr, a.store.recordDelegationStop(ref, owner, attempt, state, reason))
	}()
	call := func(operation string) (remoteAgentTask, error) {
		// 清理期限只用于核实精确执行和取消，不等待远端工作报告分页。
		op := remoteAgentOperation{Server: ref.Server, singleTaskRead: true, federationAgentPayload: federationAgentPayload{Operation: operation, TaskID: ref.TaskID}}
		var body json.RawMessage
		var err error
		if owner.grant.mandate != nil {
			body, err = a.workMandateOwnedCleanup(ctx, ref, owner, operation)
		} else {
			body, err = a.remoteAgentAuthorized(ctx, owner.grant.identity, owner.grant.chat, owner.grant.turn, op, nil)
		}
		var task remoteAgentTask
		if err == nil {
			err = json.Unmarshal(body, &task)
		}
		if err == nil && (task.ID != ref.TaskID || task.TurnID != owner.turn) {
			err = errDelegationExecutionChanged
		}
		if err == nil && task.Status == "interrupted" {
			err = errors.New("interrupted task does not confirm native execution stopped")
		}
		return task, err
	}
	confirmed := func(task remoteAgentTask) bool {
		return delegationTaskTerminal(task.Status) && (owner.grant.mandate == nil || task.ExecutionQuiescent)
	}
	task, err := call("task")
	if err != nil || confirmed(task) {
		return err
	}
	if !delegationTaskTerminal(task.Status) {
		if owner.turn == "" || !delegationTaskPending(task.Status) {
			return errors.New("admitted target turn is unavailable")
		}
		if settled, err := a.store.delegationExecutionSettled(ctx, ref, owner); err != nil || settled {
			return err // 查询期间人工核实的终态也不能被旧清理快照重新取消。
		}
		task, err = call("cancel")
		if err != nil {
			return err
		}
	}
	for !confirmed(task) {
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
