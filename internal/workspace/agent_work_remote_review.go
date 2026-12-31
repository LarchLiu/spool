package workspace

import (
	"context"
	"encoding/json"
)

// 与 reviewWorkExecutions 的工作级门禁使用相同集合，只读取任务事实，不扩展候选读取权。
func (a *App) preflightWorkReviewExecutions(ctx context.Context, grant agentMCPGrant, items map[agentWorkAssignmentRef]bool, access *workRemoteAccess, refreshed map[string]bool) error {
	selected := make([]agentWorkAssignmentRef, 0, len(items))
	for item := range items {
		selected = append(selected, item)
	}
	encoded, _ := json.Marshal(selected)
	rows, err := a.store.db.QueryContext(ctx, `SELECT DISTINCT j.peer_id,j.task_id,j.turn_id FROM agent_delegation_executions j
	 JOIN agent_work_assignments a ON a.user_id=j.user_id AND a.origin_chat=j.origin_chat AND a.server=j.peer_id AND a.task_id=j.task_id AND a.turn_id=j.turn_id
	 JOIN agent_work_items i ON i.item_id=a.item_id AND i.revision=a.item_revision
	 WHERE j.user_id=? AND j.origin_chat=? AND j.peer_id<>'local' AND i.work_id IN (
	 SELECT s.work_id FROM agent_work_items s JOIN json_each(?) selected
	 ON s.item_id=json_extract(selected.value,'$.item_id') AND s.revision=json_extract(selected.value,'$.item_revision')
	 JOIN agent_work_specs spec ON spec.work_id=s.work_id AND spec.revision=s.spec_revision
	 WHERE spec.user_id=? AND spec.origin_chat=?)`, grant.identity.User.ID, grant.chat, string(encoded), grant.identity.User.ID, grant.chat)
	if err != nil {
		return err
	}
	var refs []agentWorkExecutionRef
	for rows.Next() {
		var ref agentWorkExecutionRef
		if err := rows.Scan(&ref.Server, &ref.TaskID, &ref.TurnID); err != nil {
			rows.Close()
			return err
		}
		refs = append(refs, ref)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, ref := range refs {
		key := ref.key()
		if refreshed[key] {
			continue
		}
		// 其他执行的读取失败使门禁不确定，不能用旧成功缓存放行，也不阻断无关分页。
		access.ExecutionIssues[key] = a.revalidateWorkRemoteReports(ctx, grant, ref) != nil
		refreshed[key] = true
	}
	return ctx.Err()
}
