package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	chatmodel "spool/internal/model"
)

const agentWorkCheckSchema = `
CREATE TABLE IF NOT EXISTS agent_work_check_reads(
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, check_read_id TEXT NOT NULL UNIQUE,
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, candidate_id TEXT NOT NULL,
 request_id TEXT NOT NULL, body TEXT NOT NULL,
 UNIQUE(user_id,origin_chat,request_id),
 FOREIGN KEY(origin_chat) REFERENCES sessions(id) ON DELETE CASCADE,
 FOREIGN KEY(candidate_id) REFERENCES agent_work_candidates(candidate_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_work_check_reads_candidate ON agent_work_check_reads(user_id,origin_chat,candidate_id,sequence);
`

var errWorkCheckUnavailable = errors.New("Exact native tool output is unavailable, ambiguous, incomplete or changed; inspect check_tools again. No check execution or candidate verification is inferred")

type agentWorkCheckInput struct {
	CandidateID string `json:"candidate_id"`
	RequestID   string `json:"request_id"`
	ToolRef     string `json:"tool_ref"`
	ToolVersion string `json:"tool_version"`
}

type agentWorkCheckRead struct {
	agentWorkAssignmentRef
	ID            string                     `json:"check_read_id"`
	WorkID        string                     `json:"work_id"`
	SpecRevision  int                        `json:"spec_revision"`
	Execution     agentWorkExecutionRef      `json:"execution"`
	Request       agentWorkCheckInput        `json:"request"`
	SourceChat    string                     `json:"source_chat"`
	SourceSession string                     `json:"source_session,omitempty"`
	SourceTurn    string                     `json:"source_turn,omitempty"`
	SourceAgent   chatmodel.Backend          `json:"source_agent"`
	ToolID        string                     `json:"tool_id"`
	ToolName      string                     `json:"tool_name,omitempty"`
	Status        string                     `json:"reported_status"`
	ExitCode      *int                       `json:"reported_exit_code,omitempty"`
	DurationMs    int64                      `json:"reported_duration_ms,omitempty"`
	Fingerprint   string                     `json:"fingerprint"`
	Source        string                     `json:"source"`
	Verification  string                     `json:"verification"`
	Reason        string                     `json:"reason"`
	ReadState     string                     `json:"read_state"`
	ReadBy        string                     `json:"read_by"`
	ReadTurn      string                     `json:"read_turn"`
	ReadAgent     chatmodel.Backend          `json:"read_agent"`
	ObservedAt    int64                      `json:"observed_at"`
	ReadAt        int64                      `json:"read_at"`
	Output        string                     `json:"output,omitempty"`
	Remote        *workRemoteCandidateOrigin `json:"remote,omitempty"`
	// 原生路径只用于当前请求的复验，不进入工具返回或持久记录。
	target workCheckTarget
}

type workCheckTarget struct {
	Candidate        agentWorkCandidate
	Chat             string
	Backend          chatmodel.Backend
	Session          string
	Path             string
	NativeTurn       string
	NativeIDs        []string
	remoteGeneration string
}

type workCheckTool struct {
	Ref        string `json:"tool_ref"`
	Version    string `json:"tool_version"`
	ID         string `json:"tool_id"`
	Name       string `json:"tool_name,omitempty"`
	Status     string `json:"reported_status"`
	ExitCode   *int   `json:"reported_exit_code,omitempty"`
	Bytes      int    `json:"bytes"`
	NativeTurn string `json:"source_turn,omitempty"`
	output     string
	duration   int64
}

func (a *App) parentWorkCheckCapabilities(grant agentMCPGrant) []codeModeCapability {
	id := workText(128)
	return []codeModeCapability{
		workCapability("check_tools", "read", "List eight complete terminal native tool results from the candidate's exact local or explicitly negotiated remote execution. Returns refs and full structured fingerprints, not output or read receipts. tool_version is this fingerprint, NOT the UI's text-only version. Pass next as after; missing native history or ambiguous identity is rejected. Does not run checks or assert candidate consistency.",
			codeModeSchema(map[string]any{"candidate_id": id, "after": workText(2048)}, "candidate_id"),
			func(ctx context.Context, in struct {
				CandidateID string `json:"candidate_id"`
				After       string `json:"after"`
			}) (any, error) {
				candidate, err := a.workCheckCandidate(ctx, grant, in.CandidateID)
				if err != nil {
					return nil, err
				}
				if candidate.Request.Execution.Server != localAgentServer {
					receipt, err := a.requestWorkRemoteCheck(ctx, grant, candidate, "tools", agentWorkCheckInput{}, in.After)
					return receipt.Tools, err
				}
				target, chat, err := a.workCheckSnapshot(ctx, grant, in.CandidateID, "")
				if err != nil {
					return nil, err
				}
				tools, err := workCheckTools(chat, target.Candidate.Request.Execution.TurnID, target.NativeTurn)
				if err != nil {
					return nil, err
				}
				page, err := pageWorkCheckTools(tools, in.After)
				if err != nil {
					return nil, err
				}
				_, err = a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) { return nil, a.recheckWorkCheckTarget(ctx, tx, grant, target) })
				return page, err
			}),
		workCapability("read_check", "read", "Read one complete bounded native tool output using check_tools' exact ref and structured tool_version. Only returning this complete object in a successful execute result records an agent_observed read receipt. Internal reads, partial objects, strings and failed scripts do not. Remote reads require work-check-reads-v1 and current exact task/share permission. Native status/exit code and signed remote origins are provider facts, not host_verified execution or proof the check ran on this candidate. Does not run tools, accept work or grant permission.",
			codeModeSchema(map[string]any{"candidate_id": id, "request_id": id, "tool_ref": workText(2048), "tool_version": workText(64)}, "candidate_id", "request_id", "tool_ref", "tool_version"),
			func(ctx context.Context, in agentWorkCheckInput) (any, error) { return a.readWorkCheck(ctx, grant, in) }),
		workCapability("check_reads", "read", "Read two durable native output read receipts for an exact candidate under current permission. Receipts retain provider facts and real reader identity, never raw output. They are historical agent_observed facts with unverified candidate binding, not acceptance. Pass next as after. Does not access native history, restore grants or start execution.",
			codeModeSchema(map[string]any{"candidate_id": id, "after": workInteger(1, 1<<53-1)}, "candidate_id"),
			func(ctx context.Context, in struct {
				CandidateID string `json:"candidate_id"`
				After       int64  `json:"after"`
			}) (any, error) {
				if !chatmodel.ValidID(in.CandidateID) || in.After < 0 {
					return nil, errAgentWorkAccess
				}
				return a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
					if _, err := a.readWorkEvidenceCandidate(ctx, tx, grant, in.CandidateID, false); err != nil {
						return nil, err
					}
					return listWorkCheckReads(ctx, tx, grant, in.CandidateID, in.After)
				})
			}),
	}
}

func (a *App) workCheckTarget(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, id string) (workCheckTarget, error) {
	var target workCheckTarget
	if !chatmodel.ValidID(id) {
		return target, errAgentWorkAccess
	}
	candidate, err := a.readWorkEvidenceCandidate(ctx, tx, grant, id, true)
	if err != nil {
		return target, err
	}
	target.Candidate, target.Chat = candidate, grant.chat
	if ref := candidate.Request.Execution; ref.TaskID != "" {
		if err := tx.QueryRowContext(ctx, `SELECT conversation_id FROM agent_work_assignments WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=?`, grant.identity.User.ID, grant.chat, ref.Server, ref.TaskID, ref.TurnID).Scan(&target.Chat); err != nil {
			return target, err
		}
	}
	return workCheckNativeTarget(ctx, tx, target)
}

func workCheckNativeTarget(ctx context.Context, tx *sql.Tx, target workCheckTarget) (workCheckTarget, error) {
	candidate := target.Candidate
	if err := tx.QueryRowContext(ctx, `SELECT backend,native_session_id,native_session_path FROM sessions WHERE id=?`, target.Chat).Scan(&target.Backend, &target.Session, &target.Path); err != nil {
		return target, err
	}
	var session string
	if err := tx.QueryRowContext(ctx, `SELECT native_session_id,native_turn_id FROM turn_actors WHERE session_id=? AND turn_id=?`, target.Chat, candidate.Request.Execution.TurnID).Scan(&session, &target.NativeTurn); err != nil {
		return target, errWorkCheckUnavailable
	}
	if session != "" && session != target.Session || target.NativeTurn != "" && session != target.Session {
		return target, errWorkCheckUnavailable
	}
	if target.NativeTurn != "" {
		var owners int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM turn_actors WHERE session_id=? AND native_turn_id=? AND (native_session_id=? OR native_session_id='')`, target.Chat, target.NativeTurn, target.Session).Scan(&owners); err != nil {
			return target, err
		}
		if owners != 1 {
			return target, errWorkCheckUnavailable
		}
	}
	return target, nil
}

func (a *App) recheckWorkCheckTarget(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, before workCheckTarget) error {
	if before.Candidate.Request.Execution.Server != localAgentServer {
		candidate, err := a.readWorkEvidenceCandidate(ctx, tx, grant, before.Candidate.ID, true)
		if err != nil {
			return err
		}
		access, ok := ctx.Value(workRemoteAccessKey{}).(*workRemoteAccess)
		if !ok || access.Generations[candidate.Request.Execution.key()] != before.remoteGeneration || workTestDigest(candidate.Remote) != workTestDigest(before.Candidate.Remote) {
			return errWorkCheckUnavailable
		}
		return nil
	}
	now, err := a.workCheckTarget(ctx, tx, grant, before.Candidate.ID)
	if err != nil {
		return err
	}
	if !sameWorkCheckSource(now, before) || now.NativeTurn != before.NativeTurn {
		return errWorkCheckUnavailable
	}
	return checkWorkCheckNativeOwners(ctx, tx, before)
}

func checkWorkCheckNativeOwners(ctx context.Context, tx *sql.Tx, target workCheckTarget) error {
	if len(target.NativeIDs) == 0 {
		return nil
	}
	ids, err := json.Marshal(target.NativeIDs)
	if err != nil {
		return err
	}
	var ambiguous bool
	// 分组内部的不同原生 alias 也不能同时属于另一应用执行。
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM turn_actors WHERE session_id=? AND turn_id<>? AND (native_session_id=? OR native_session_id='') AND native_turn_id<>'' AND native_turn_id IN (SELECT value FROM json_each(?)))`, target.Chat, target.Candidate.Request.Execution.TurnID, target.Session, string(ids)).Scan(&ambiguous); err != nil {
		return err
	}
	if ambiguous {
		return errWorkCheckUnavailable
	}
	return nil
}

func sameWorkCheckSource(a, b workCheckTarget) bool {
	return a.Chat == b.Chat && a.Backend == b.Backend && a.Session == b.Session && a.Path == b.Path
}

func (a *App) workCheckSnapshot(ctx context.Context, grant agentMCPGrant, id, ref string) (workCheckTarget, chatmodel.Session, error) {
	var chat chatmodel.Session
	value, err := a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) { return a.workCheckTarget(ctx, tx, grant, id) })
	if err != nil {
		return workCheckTarget{}, chat, err
	}
	target := value.(workCheckTarget)
	return a.snapshotWorkCheckNative(ctx, grant.identity.User.ID, target, ref, func(before workCheckTarget, chat chatmodel.Session) (workCheckTarget, error) {
		value, err := a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
			now, err := a.workCheckTarget(ctx, tx, grant, id)
			return finishWorkCheckSnapshot(ctx, tx, before, now, chat, err)
		})
		if err != nil {
			return before, err
		}
		return value.(workCheckTarget), nil
	})
}

// 两种来源共用原生投影与唯一归属核查；调用者提供自己的授权事务，不合成 runtime grant。
func (a *App) snapshotWorkCheckNative(ctx context.Context, user string, target workCheckTarget, ref string, recheck func(workCheckTarget, chatmodel.Session) (workCheckTarget, error)) (workCheckTarget, chatmodel.Session, error) {
	var chat chatmodel.Session
	// 原生历史 I/O 始终在 SQLite 事务和 live 锁之外。
	chat, ok := a.accessibleChatContext(ctx, user, target.Chat)
	if !ok {
		return target, chat, errAgentWorkAccess
	}
	chat = a.snapshotWithTool(ctx, chat, ref)
	if chat.History != nil && chat.History.Error != "" {
		return target, chat, errWorkCheckUnavailable
	}
	// 单项原生定位也须经过真实应用回合归属映射，不能把原生 turn 当应用 turn。
	chat.NativeSessionID = target.Session
	if err := a.store.attributeTurnsContext(ctx, &chat); err != nil {
		return target, chat, err
	}
	// attributeTurns 可将已完成回合的 seek anchor 持久解析为原生 ID。
	// 重新取映射，且拒绝 I/O 期间改变的来源或已有绑定；不改写 history-* ID。
	now, err := recheck(target, chat)
	return now, chat, err
}

func finishWorkCheckSnapshot(ctx context.Context, tx *sql.Tx, before, now workCheckTarget, chat chatmodel.Session, err error) (workCheckTarget, error) {
	if err != nil {
		return now, err
	}
	if !sameWorkCheckSource(now, before) || before.NativeTurn != "" && before.NativeTurn != now.NativeTurn {
		return now, errWorkCheckUnavailable
	}
	turn, err := workCheckTurn(chat, now.Candidate.Request.Execution.TurnID, now.NativeTurn)
	if err != nil {
		return now, err
	}
	now.NativeIDs = slices.Clone(turn.NativeTurnIDs)
	if turn.NativeTurnID != "" {
		now.NativeIDs = append(now.NativeIDs, turn.NativeTurnID)
	}
	return now, checkWorkCheckNativeOwners(ctx, tx, now)
}

func workCheckTurn(chat chatmodel.Session, turnID, nativeID string) (*chatmodel.Turn, error) {
	var turn *chatmodel.Turn
	for i := range chat.Turns {
		candidate := &chat.Turns[i]
		nativeMatch := nativeID != "" && (candidate.NativeTurnID == nativeID || slices.Contains(candidate.NativeTurnIDs, nativeID))
		if candidate.ID == turnID || nativeMatch {
			if turn != nil || candidate.ID == turnID && nativeID != "" && !nativeMatch {
				return nil, errWorkCheckUnavailable
			}
			turn = candidate
		}
	}
	if turn == nil || turn.PartStart < 0 || turn.PartEnd > len(chat.Transcript.Parts) || turn.PartEnd < turn.PartStart {
		return nil, errWorkCheckUnavailable
	}
	return turn, nil
}

func workCheckTools(chat chatmodel.Session, turnID, nativeID string) ([]workCheckTool, error) {
	turn, err := workCheckTurn(chat, turnID, nativeID)
	if err != nil {
		return nil, err
	}
	parts := chat.Transcript.Parts[turn.PartStart:turn.PartEnd]
	type identity struct{ id, owner string }
	type pair struct {
		call           *chatmodel.Part
		calls, results int
	}
	pairs := make(map[identity]pair)
	for i := range parts {
		part := &parts[i]
		if part.ID == "" || !(part.Kind == "tool_use" && part.Role == "assistant" || part.Kind == "tool_result" && part.Role == "tool") {
			continue
		}
		key := identity{part.ID, nativePartTurnID(*turn, *part)}
		entry := pairs[key]
		if part.Kind == "tool_use" {
			entry.call = part
			entry.calls++
		} else {
			entry.results++
		}
		pairs[key] = entry
	}
	tools := []workCheckTool{}
	for i, part := range parts {
		if part.Kind != "tool_result" || part.Role != "tool" || part.ID == "" {
			continue
		}
		owner := nativePartTurnID(*turn, part)
		entry := pairs[identity{part.ID, owner}]
		if entry.results != 1 || entry.calls > 1 {
			return nil, errWorkCheckUnavailable
		}
		call := entry.call
		if part.Cut != 0 || len(part.Images) != 0 || part.ImageURL != "" || part.Attachment != nil || part.NativeAttachment != nil || part.Voice != nil || part.FilePath != "" || len(part.Text) > 32<<10 ||
			!validWorkText(32<<10, part.Text) || !boundedWorkCheckNative(part.Native) || call != nil && (call.Cut != 0 || !validWorkText(32<<10, call.Text) || !boundedWorkCheckNative(call.Native) || len(call.Images) != 0 || call.Attachment != nil) {
			continue
		}
		native := part.Native
		if (native == nil || native.Status == "") && call != nil {
			native = call.Native
		}
		if native == nil || !slices.Contains([]string{chatmodel.ToolCompleted, chatmodel.ToolFailed, chatmodel.ToolDeclined}, native.Status) {
			continue
		}
		// DSH 保留调用时的 running，结果单独报告完成/失败；只有矛盾终态才拒绝。
		if call != nil && call.Native != nil && slices.Contains([]string{chatmodel.ToolCompleted, chatmodel.ToolFailed, chatmodel.ToolDeclined}, call.Native.Status) && call.Native.Status != native.Status {
			continue
		}
		if !validWorkText(256, part.ID) || !validWorkText(256, owner) {
			continue
		}
		tool := workCheckTool{Ref: toolPartRef(chat.ID, *turn, turn.PartStart+i, part), ID: part.ID, Status: native.Status, ExitCode: native.ExitCode, duration: native.DurationMs, Bytes: len(part.Text), NativeTurn: owner, output: part.Text}
		if call != nil {
			tool.Name = call.Name
			if !validWorkText(128, tool.Name) {
				continue
			}
			if call.Native != nil {
				if tool.ExitCode == nil {
					tool.ExitCode = call.Native.ExitCode
				}
				if tool.duration == 0 {
					tool.duration = call.Native.DurationMs
				}
			}
		}
		// 指纹覆盖完整原生结构与归属；不包含 UI 摘要缓存和显示状态。
		type fact struct {
			ID, Owner, Role, Kind, Name, Text string
			Cut                               int
			Native                            *chatmodel.ToolNative
		}
		resultFact := fact{part.ID, owner, part.Role, part.Kind, part.Name, part.Text, part.Cut, part.Native}
		var callFact *fact
		if call != nil {
			callFact = &fact{call.ID, nativePartTurnID(*turn, *call), call.Role, call.Kind, call.Name, call.Text, call.Cut, call.Native}
		}
		body, err := json.Marshal(struct {
			Result fact
			Call   *fact
		}{resultFact, callFact})
		if err != nil || len(body) > 128<<10 {
			continue
		}
		hash := sha256.Sum256(body)
		tool.Version = hex.EncodeToString(hash[:])
		tools = append(tools, tool)
	}
	return tools, nil
}

// 先限制原生结构再序列化，防止显示元数据绕过输出预算；任务进度不冒充原生检查结果。
func boundedWorkCheckNative(native *chatmodel.ToolNative) bool {
	if native == nil {
		return true
	}
	if native.OutputIncomplete || native.Task != nil || len(native.Operations) > 64 || len(native.Files) > 64 {
		return false
	}
	fields := []string{native.Kind, native.Path, native.Query, native.Status}
	for _, operation := range native.Operations {
		fields = append(fields, operation.Kind, operation.Command, operation.Path, operation.Query)
	}
	for _, file := range native.Files {
		fields = append(fields, file.Path, file.Kind, file.MovePath)
	}
	return validWorkText(32<<10, fields...)
}

func (a *App) readWorkCheck(ctx context.Context, grant agentMCPGrant, in agentWorkCheckInput) (agentWorkCheckRead, error) {
	var read agentWorkCheckRead
	if !chatmodel.ValidID(in.CandidateID) || !chatmodel.ValidID(in.RequestID) || !validWorkText(2048, in.ToolRef) || in.ToolRef == "" || len(in.ToolVersion) != 64 {
		return read, errWorkCheckUnavailable
	}
	candidate, err := a.workCheckCandidate(ctx, grant, in.CandidateID)
	if err != nil {
		return read, err
	}
	if candidate.Request.Execution.Server != localAgentServer {
		return a.readRemoteWorkCheck(ctx, grant, candidate, in)
	}
	target, chat, err := a.workCheckSnapshot(ctx, grant, in.CandidateID, in.ToolRef)
	if err != nil {
		return read, err
	}
	tools, err := workCheckTools(chat, target.Candidate.Request.Execution.TurnID, target.NativeTurn)
	if err != nil {
		return read, err
	}
	index := slices.IndexFunc(tools, func(tool workCheckTool) bool { return tool.Ref == in.ToolRef && tool.Version == in.ToolVersion })
	if index < 0 {
		return read, errWorkCheckUnavailable
	}
	tool := tools[index]
	candidate = target.Candidate
	read = agentWorkCheckRead{agentWorkAssignmentRef: candidate.agentWorkAssignmentRef, ID: chatmodel.NewID(), WorkID: candidate.WorkID, SpecRevision: candidate.SpecRevision,
		Execution: candidate.Request.Execution, Request: in, SourceChat: target.Chat, SourceSession: target.Session, SourceTurn: tool.NativeTurn, SourceAgent: target.Backend,
		ToolID: tool.ID, ToolName: tool.Name, Status: tool.Status, ExitCode: tool.ExitCode, DurationMs: tool.duration, Fingerprint: tool.Version,
		Source: "native_tool", Verification: "unverified", Reason: "candidate_check_binding_unverified", ReadState: "awaiting_delivery",
		ReadBy: grant.identity.User.ID, ReadTurn: grant.turn, ObservedAt: time.Now().UnixMilli(), Output: tool.output, target: target}
	return a.finishWorkCheckRead(ctx, grant, read)
}

func (a *App) finishWorkCheckRead(ctx context.Context, grant agentMCPGrant, read agentWorkCheckRead) (agentWorkCheckRead, error) {
	target, in := read.target, read.Request
	_, err := a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
		if err := a.recheckWorkCheckTarget(ctx, tx, grant, target); err != nil {
			return nil, err
		}
		if err := tx.QueryRowContext(ctx, `SELECT backend FROM sessions WHERE id=?`, grant.chat).Scan(&read.ReadAgent); err != nil {
			return nil, err
		}
		stored, found, err := readWorkCheckRequest(ctx, tx, grant, in)
		if err != nil {
			return nil, err
		}
		if found {
			if workCheckProviderDigest(stored, false) != workCheckProviderDigest(read, false) {
				return nil, errWorkCheckUnavailable
			}
			stored.Output, stored.ToolName, stored.target = read.Output, read.ToolName, target
			read = stored
		}
		return nil, nil
	})
	return read, err
}

func readWorkCheckRequest(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in agentWorkCheckInput) (agentWorkCheckRead, bool, error) {
	read, err := readWorkJSON[agentWorkCheckRead](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_check_reads WHERE user_id=? AND origin_chat=? AND request_id=?`, grant.identity.User.ID, grant.chat, in.RequestID))
	if errors.Is(err, errAgentWorkAccess) {
		return read, false, nil
	}
	if err == nil && read.Request != in {
		err = errors.New("Check read request ID already belongs to different inputs")
	}
	return read, err == nil, err
}
