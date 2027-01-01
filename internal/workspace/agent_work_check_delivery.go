package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"
)

type agentWorkCheckDeliveryKey struct{}

// 只认本次脚本实际观察到并完整返回的对象；JSON 字符串和部分字段不建立读取事实。
type agentWorkCheckDelivery struct {
	mu       sync.Mutex
	observed map[string]agentWorkCheckRead
}

func (d *agentWorkCheckDelivery) observe(id string, value any) {
	if d == nil || id != "work.read_check" {
		return
	}
	read, ok := value.(agentWorkCheckRead)
	if !ok {
		return
	}
	body, err := json.Marshal(read)
	if err != nil {
		return
	}
	value, err = delegationJSONValue(body)
	if err != nil {
		return
	}
	body, err = json.Marshal(value)
	if err != nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.observed == nil {
		d.observed = make(map[string]agentWorkCheckRead)
	}
	d.observed[string(body)] = read
}

func (d *agentWorkCheckDelivery) delivered(ctx context.Context, a *App, grant agentMCPGrant, body json.RawMessage) (json.RawMessage, error) {
	value, err := delegationJSONValue(body)
	if err != nil {
		return nil, err
	}
	type match struct {
		object map[string]any
		read   agentWorkCheckRead
	}
	var matches []match
	d.mu.Lock()
	queue := []any{value}
	for len(queue) > 0 {
		current := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		switch current := current.(type) {
		case map[string]any:
			if _, ok := current["check_read_id"]; ok {
				encoded, err := json.Marshal(current)
				if err != nil {
					d.mu.Unlock()
					return nil, err
				}
				if read, ok := d.observed[string(encoded)]; ok {
					matches = append(matches, match{current, read})
				}
			}
			for _, field := range current {
				queue = append(queue, field)
			}
		case []any:
			queue = append(queue, current...)
		}
	}
	d.mu.Unlock()
	if len(matches) == 0 {
		return body, nil
	}
	// 先完整复验所有原生来源，再在单事务中记录；失败的最终返回不会留下部分收据。
	checked := make(map[string]bool)
	for _, match := range matches {
		read := match.read
		if checked[read.ID] {
			continue
		}
		if read.Remote != nil {
			raw, _ := json.Marshal(read.Request)
			scoped, err := a.preflightWorkRemoteRecords(ctx, grant, raw, "work.read_check")
			if err != nil {
				return nil, err
			}
			next, err := a.readWorkCheck(scoped, grant, read.Request)
			if err != nil {
				return nil, err
			}
			if next.target.remoteGeneration != read.target.remoteGeneration || workCheckProviderDigest(next, true) != workCheckProviderDigest(read, true) || next.ToolName != read.ToolName {
				return nil, errWorkCheckUnavailable
			}
			access := scoped.Value(workRemoteAccessKey{}).(*workRemoteAccess)
			if prior, ok := ctx.Value(workRemoteAccessKey{}).(*workRemoteAccess); ok {
				for key, proof := range prior.Proofs {
					if generation, found := access.Generations[key]; found && generation != prior.Generations[key] {
						return nil, errWorkCheckUnavailable
					}
					access.Proofs[key], access.Generations[key] = proof, prior.Generations[key]
				}
			}
			ctx = context.WithValue(ctx, workRemoteAccessKey{}, access)
			checked[read.ID] = true
			continue
		}
		target, chat, err := a.workCheckSnapshot(ctx, grant, read.Request.CandidateID, read.Request.ToolRef)
		if err != nil {
			return nil, err
		}
		if !sameWorkCheckSource(target, read.target) || target.NativeTurn != read.target.NativeTurn {
			return nil, errWorkCheckUnavailable
		}
		tools, err := workCheckTools(chat, read.Execution.TurnID, target.NativeTurn)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(tools, func(tool workCheckTool) bool {
			return tool.Ref == read.Request.ToolRef && tool.Version == read.Fingerprint
		}) {
			return nil, errWorkCheckUnavailable
		}
		checked[read.ID] = true
	}
	result, err := a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
		for _, match := range matches {
			read := match.read
			if err := a.recheckWorkCheckTarget(ctx, tx, grant, read.target); err != nil {
				return nil, err
			}
			stored, found, err := readWorkCheckRequest(ctx, tx, grant, read.Request)
			if err != nil {
				return nil, err
			}
			if found {
				if workCheckProviderDigest(stored, false) != workCheckProviderDigest(read, false) {
					return nil, errWorkCheckUnavailable
				}
				read = stored
			} else {
				if err := a.checkRecoveryItemMutation(ctx, tx, grant, read.target.Candidate.agentWorkAssignmentRef); err != nil {
					return nil, err
				}
				var count int
				if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_work_check_reads WHERE candidate_id=?`, read.Request.CandidateID).Scan(&count); err != nil {
					return nil, err
				}
				if count >= 32 {
					return nil, errors.New("This candidate's native output read receipt limit has been reached")
				}
				read.Source, read.ReadState, read.ReadAt = "agent_observed", "delivered", time.Now().UnixMilli()
				// 工具标题也可能含命令参数或秘密，仅在当前授权返回中保留。
				read.Output, read.ToolName = "", ""
				encoded, err := json.Marshal(read)
				if err != nil {
					return nil, err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO agent_work_check_reads(check_read_id,user_id,origin_chat,candidate_id,request_id,body) VALUES(?,?,?,?,?,?)`, read.ID, grant.identity.User.ID, grant.chat, read.Request.CandidateID, read.Request.RequestID, string(encoded)); err != nil {
					return nil, err
				}
			}
			match.object["check_read_id"], match.object["source"], match.object["read_state"], match.object["read_at"] = read.ID, read.Source, read.ReadState, read.ReadAt
			match.object["read_by"], match.object["read_turn"], match.object["read_agent"], match.object["observed_at"] = read.ReadBy, read.ReadTurn, read.ReadAgent, read.ObservedAt
		}
		// 序列化也在提交前完成，避免失败结果留下“已读取”的持久事实。
		return json.Marshal(value)
	})
	if err != nil {
		return nil, err
	}
	return json.RawMessage(result.([]byte)), nil
}
