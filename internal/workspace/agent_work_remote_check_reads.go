package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	chatmodel "spool/internal/model"
)

const federationWorkCheckReads = "work-check-reads-v1"
const federationWorkCheckRead = "work-check-read-v1"

type workCheckToolPage struct {
	Items []workCheckTool `json:"items"`
	Next  string          `json:"next,omitempty"`
}
type workRemoteCheckRequest struct {
	Operation   string                `json:"operation"`
	Execution   agentWorkExecutionRef `json:"execution"`
	CandidateID string                `json:"candidate_id"`
	ToolRef     string                `json:"tool_ref,omitempty"`
	ToolVersion string                `json:"tool_version,omitempty"`
	After       string                `json:"after,omitempty"`
}

// 目标只返回本次精确原生事实，不记录源端读取者、不发送原生路径或调用输入。
type workRemoteCheckReceipt struct {
	Origin        workRemoteCandidateOrigin `json:"origin"`
	CandidateID   string                    `json:"candidate_id"`
	SourceChat    string                    `json:"source_chat"`
	SourceSession string                    `json:"source_session"`
	SourceAgent   chatmodel.Backend         `json:"source_agent"`
	Tools         *workCheckToolPage        `json:"tools,omitempty"`
	Tool          *workCheckTool            `json:"tool,omitempty"`
	Output        *string                   `json:"output,omitempty"`
	DurationMs    int64                     `json:"reported_duration_ms,omitempty"`
}

func pageWorkCheckTools(tools []workCheckTool, after string) (workCheckToolPage, error) {
	start := 0
	if after != "" {
		start = slices.IndexFunc(tools, func(tool workCheckTool) bool { return tool.Ref == after }) + 1
		if start == 0 {
			return workCheckToolPage{}, errWorkCheckUnavailable
		}
	}
	page := workCheckToolPage{Items: tools[start:min(start+8, len(tools))]}
	if len(tools) > start+8 {
		page.Next = tools[start+7].Ref
	}
	return page, nil
}

func (a *App) workCheckCandidate(ctx context.Context, grant agentMCPGrant, id string) (agentWorkCandidate, error) {
	value, err := a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) { return a.readWorkEvidenceCandidate(ctx, tx, grant, id, true) })
	if err != nil {
		return agentWorkCandidate{}, err
	}
	return value.(agentWorkCandidate), nil
}

func (a *App) receiveRemoteWorkCheck(ctx context.Context, peer, subject, user string, request federationAgentPayload, authorize func(*sql.Tx) error) (any, error) {
	var in workRemoteCheckRequest
	expected := federationAgentPayload{Operation: federationWorkCheckRead, OriginChat: request.OriginChat, TaskID: request.TaskID, Context: request.Context}
	if workTestDigest(request) != workTestDigest(expected) || len(request.Context) > 8192 || decodeCodeModeArgs(json.RawMessage(request.Context), &in) != nil || !slices.Contains([]string{"tools", "read"}, in.Operation) || !chatmodel.ValidID(in.CandidateID) || !chatmodel.ValidID(in.Execution.TurnID) || !chatmodel.ValidID(in.Execution.TaskID) || in.Execution.TaskID != request.TaskID || in.Execution.Server == "" || in.Execution.Conversation != "" || in.Execution.ItemID != "" || !validWorkText(2048, in.ToolRef, in.After) {
		return nil, errAgentWorkAccess
	}
	if in.Operation == "tools" && (in.ToolRef != "" || in.ToolVersion != "") || in.Operation == "read" && (in.ToolRef == "" || len(in.ToolVersion) != 64 || !gitCommitID.MatchString(in.ToolVersion) || in.After != "") {
		return nil, errWorkCheckUnavailable
	}
	var origin workRemoteCandidateOrigin
	readTarget := func(tx *sql.Tx) (workCheckTarget, error) {
		if err := authorize(tx); err != nil {
			return workCheckTarget{}, err
		}
		child, err := a.store.checkAgentTaskMessageTarget(ctx, tx, agentTaskMessageScope{peer: peer, subject: subject, user: user, parent: request.OriginChat, task: request.TaskID}, "", "", false)
		if err != nil {
			return workCheckTarget{}, err
		}
		var body, turn string
		if err := tx.QueryRowContext(ctx, `SELECT body,turn_id FROM agent_work_remote_copies WHERE task_id=? AND peer_id=? AND subject=? AND user_id=? AND origin_chat=?`, request.TaskID, peer, subject, user, request.OriginChat).Scan(&body, &turn); err != nil || turn != in.Execution.TurnID {
			return workCheckTarget{}, errAgentWorkAccess
		}
		var share remoteWorkShare
		if json.Unmarshal([]byte(body), &share) != nil || share.Item.Server != in.Execution.Server {
			return workCheckTarget{}, errAgentWorkAccess
		}
		candidate, err := readWorkJSON[agentWorkCandidate](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_remote_candidates WHERE task_id=? AND turn_id=? AND candidate_id=?`, request.TaskID, turn, in.CandidateID))
		if err != nil {
			return workCheckTarget{}, err
		}
		var project Project
		if err := tx.QueryRowContext(ctx, `SELECT p.id,p.path FROM projects p JOIN project_members m ON m.project_id=p.id JOIN sessions s ON s.project_id=p.id WHERE p.id=? AND p.archived=0 AND m.user_id=? AND s.id=?`, share.Item.Project, user, child).Scan(&project.ID, &project.Path); err != nil {
			return workCheckTarget{}, errAgentWorkAccess
		}
		boundaries, _, err := workHostProjectBoundaries(ctx, tx)
		if err != nil {
			return workCheckTarget{}, err
		}
		scope := remoteCandidateScope(share, project, boundaries)
		if candidate.Remote == nil || candidate.Request.Execution != in.Execution || candidate.agentWorkAssignmentRef != scope.Item || candidate.WorkID != scope.WorkID || candidate.SpecRevision != scope.SpecRevision || candidate.Remote.ShareID != scope.Origin.ShareID || candidate.Remote.ShareRevision != scope.Origin.ShareRevision || candidate.Remote.ScopeDigest != scope.Origin.ScopeDigest {
			return workCheckTarget{}, errAgentWorkRevision
		}
		origin = *candidate.Remote
		return workCheckNativeTarget(ctx, tx, workCheckTarget{Candidate: candidate, Chat: child})
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	target, err := readTarget(tx)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	target, chat, err := a.snapshotWorkCheckNative(ctx, user, target, in.ToolRef, func(before workCheckTarget, chat chatmodel.Session) (workCheckTarget, error) {
		tx, err := a.store.db.BeginTx(ctx, nil)
		if err != nil {
			return before, err
		}
		defer tx.Rollback()
		now, err := readTarget(tx)
		now, err = finishWorkCheckSnapshot(ctx, tx, before, now, chat, err)
		if err != nil {
			return now, err
		}
		return now, tx.Commit()
	})
	if err != nil {
		return nil, err
	}
	tools, err := workCheckTools(chat, in.Execution.TurnID, target.NativeTurn)
	if err != nil {
		return nil, err
	}
	out := workRemoteCheckReceipt{Origin: origin, CandidateID: in.CandidateID, SourceChat: target.Chat, SourceSession: target.Session, SourceAgent: target.Backend}
	if in.Operation == "tools" {
		page, err := pageWorkCheckTools(tools, in.After)
		if err != nil {
			return nil, err
		}
		out.Tools = &page
	} else {
		index := slices.IndexFunc(tools, func(tool workCheckTool) bool { return tool.Ref == in.ToolRef && tool.Version == in.ToolVersion })
		if index < 0 {
			return nil, errWorkCheckUnavailable
		}
		tool := tools[index]
		output := tool.output
		out.Tool, out.Output, out.DurationMs = &tool, &output, tool.duration
	}
	// 原生 I/O 后再核查同一票据、任务和映射；事务内没有联网或原生读取。
	tx, err = a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now, err := readTarget(tx)
	if err != nil {
		return nil, err
	}
	if !sameWorkCheckSource(now, target) || now.NativeTurn != target.NativeTurn {
		return nil, errWorkCheckUnavailable
	}
	if err := checkWorkCheckNativeOwners(ctx, tx, target); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

func validRemoteCheckTool(tool workCheckTool) bool {
	return tool.Ref != "" && validWorkText(2048, tool.Ref) && tool.ID != "" && validWorkText(256, tool.ID, tool.NativeTurn) && validWorkText(128, tool.Name) && len(tool.Version) == 64 && gitCommitID.MatchString(tool.Version) && tool.Bytes >= 0 && tool.Bytes <= 32<<10 && slices.Contains([]string{chatmodel.ToolCompleted, chatmodel.ToolFailed, chatmodel.ToolDeclined}, tool.Status)
}

func (a *App) requestWorkRemoteCheck(ctx context.Context, grant agentMCPGrant, candidate agentWorkCandidate, operation string, input agentWorkCheckInput, after string) (workRemoteCheckReceipt, error) {
	var out workRemoteCheckReceipt
	peer, err := federationPeer(a.store.db, candidate.Request.Execution.Server)
	if err != nil {
		return out, err
	}
	authorize := func() error { return a.authorizeWorkRemote(ctx, grant, peer) }
	supported, err := a.probeRemoteWorkCapability(ctx, grant.identity, peer, federationWorkCheckReads, authorize)
	if err != nil {
		return out, err
	}
	if !supported {
		return out, errWorkCheckUnavailable
	}
	in := workRemoteCheckRequest{Operation: operation, Execution: candidate.Request.Execution, CandidateID: candidate.ID, ToolRef: input.ToolRef, ToolVersion: input.ToolVersion, After: after}
	body, _ := json.Marshal(in)
	ticket, err := a.store.federationIssue(grant.identity, peer.ID)
	if err != nil {
		return out, err
	}
	request := federationAgentPayload{Operation: federationWorkCheckRead, OriginChat: grant.chat, TaskID: in.Execution.TaskID, Context: string(body)}
	answer, err := a.federationSendAuthorized(ctx, peer, federationMessage{Action: federationAgentAction, Value: ticket, Agent: &request}, authorize)
	if err != nil {
		return out, err
	}
	if answer.Agent != nil && answer.Agent.Error != "" {
		return out, fmt.Errorf("Remote native check read: %s", answer.Agent.Error)
	}
	if answer.Agent == nil || answer.Agent.Operation != federationWorkCheckRead || answer.Agent.Error != "" || len(answer.Agent.Result) > 64<<10 || decodeCodeModeArgs(answer.Agent.Result, &out) != nil || candidate.Remote == nil || workTestDigest(out.Origin) != workTestDigest(candidate.Remote) || out.CandidateID != candidate.ID || !chatmodel.ValidID(out.SourceChat) || !validWorkText(256, out.SourceSession) || !out.SourceAgent.Valid() {
		return out, errWorkCheckUnavailable
	}
	if operation == "tools" {
		if out.Tools == nil || out.Tool != nil || out.Output != nil || out.DurationMs != 0 || out.Tools.Items == nil || len(out.Tools.Items) > 8 {
			return out, errWorkCheckUnavailable
		}
		seen := map[string]bool{}
		for _, tool := range out.Tools.Items {
			if !validRemoteCheckTool(tool) || seen[tool.Ref] {
				return out, errWorkCheckUnavailable
			}
			seen[tool.Ref] = true
		}
		if out.Tools.Next != "" && (len(out.Tools.Items) != 8 || out.Tools.Next != out.Tools.Items[7].Ref) {
			return out, errWorkCheckUnavailable
		}
	} else if out.Tools != nil || out.Tool == nil || out.Output == nil || !validRemoteCheckTool(*out.Tool) || out.DurationMs < 0 || out.Tool.Ref != input.ToolRef || out.Tool.Version != input.ToolVersion || len(*out.Output) != out.Tool.Bytes || !validWorkText(32<<10, *out.Output) {
		return out, errWorkCheckUnavailable
	}
	// 最终事务使用本次入口的精确服务器代际，不用新代际的返回覆盖旧授权。
	_, err = a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
		_, err := a.readWorkEvidenceCandidate(ctx, tx, grant, candidate.ID, true)
		if err != nil {
			return nil, err
		}
		var conversation string
		ref := candidate.Request.Execution
		if err := tx.QueryRowContext(ctx, `SELECT conversation_id FROM agent_work_assignments WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=?`, grant.identity.User.ID, grant.chat, ref.Server, ref.TaskID, ref.TurnID).Scan(&conversation); err != nil {
			return nil, err
		}
		item, err := readWorkItem(ctx, tx, grant, candidate.agentWorkAssignmentRef)
		if err != nil {
			return nil, err
		}
		if out.SourceChat != conversation || out.SourceAgent != item.Backend {
			return nil, errWorkCheckUnavailable
		}
		return nil, nil
	})
	return out, err
}

func (a *App) readRemoteWorkCheck(ctx context.Context, grant agentMCPGrant, candidate agentWorkCandidate, in agentWorkCheckInput) (agentWorkCheckRead, error) {
	receipt, err := a.requestWorkRemoteCheck(ctx, grant, candidate, "read", in, "")
	if err != nil {
		return agentWorkCheckRead{}, err
	}
	tool := receipt.Tool
	access := ctx.Value(workRemoteAccessKey{}).(*workRemoteAccess)
	read := agentWorkCheckRead{agentWorkAssignmentRef: candidate.agentWorkAssignmentRef, ID: chatmodel.NewID(), WorkID: candidate.WorkID, SpecRevision: candidate.SpecRevision, Execution: candidate.Request.Execution, Request: in, SourceChat: receipt.SourceChat, SourceSession: receipt.SourceSession, SourceTurn: tool.NativeTurn, SourceAgent: receipt.SourceAgent, ToolID: tool.ID, ToolName: tool.Name, Status: tool.Status, ExitCode: tool.ExitCode, DurationMs: receipt.DurationMs, Fingerprint: tool.Version, Source: "native_tool", Verification: "unverified", Reason: "candidate_check_binding_unverified", ReadState: "awaiting_delivery", ReadBy: grant.identity.User.ID, ReadTurn: grant.turn, ObservedAt: time.Now().UnixMilli(), Output: *receipt.Output, Remote: &receipt.Origin, target: workCheckTarget{Candidate: candidate, remoteGeneration: access.Generations[candidate.Request.Execution.key()]}}
	return a.finishWorkCheckRead(ctx, grant, read)
}

func workCheckProviderDigest(read agentWorkCheckRead, output bool) string {
	text := ""
	if output {
		text = read.Output
	}
	return workTestDigest(struct {
		Execution                 agentWorkExecutionRef
		Chat, Session, Turn       string
		Agent                     chatmodel.Backend
		Tool, Status, Fingerprint string
		Exit                      *int
		Duration                  int64
		Remote                    *workRemoteCandidateOrigin
		Output                    string
	}{read.Execution, read.SourceChat, read.SourceSession, read.SourceTurn, read.SourceAgent, read.ToolID, read.Status, read.Fingerprint, read.ExitCode, read.DurationMs, read.Remote, text})
}

func listWorkCheckReads(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, candidate string, after int64) (any, error) {
	rows, err := tx.QueryContext(ctx, `SELECT sequence,body FROM agent_work_check_reads WHERE user_id=? AND origin_chat=? AND candidate_id=? AND sequence>? ORDER BY sequence LIMIT 3`, grant.identity.User.ID, grant.chat, candidate, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := struct {
		Items []agentWorkCheckRead `json:"items"`
		Next  int64                `json:"next,omitempty"`
	}{Items: []agentWorkCheckRead{}}
	var sequence int64
	for rows.Next() {
		if len(page.Items) == 2 {
			page.Next = sequence
			break
		}
		var body string
		var read agentWorkCheckRead
		if err := rows.Scan(&sequence, &body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &read); err != nil {
			return nil, err
		}
		page.Items = append(page.Items, read)
	}
	return page, rows.Err()
}
