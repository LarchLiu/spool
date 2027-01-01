package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	chatmodel "spool/internal/model"
)

const federationWorkCandidates = "work-candidates-v1"
const federationWorkCandidate = "work-candidate-v1"
const agentWorkRemoteCandidateSchema = `
CREATE TABLE IF NOT EXISTS agent_work_remote_candidates(
 candidate_id TEXT PRIMARY KEY, task_id TEXT NOT NULL REFERENCES agent_work_remote_copies(task_id) ON DELETE CASCADE,
 turn_id TEXT NOT NULL, request_id TEXT NOT NULL, body TEXT NOT NULL,
 UNIQUE(task_id,turn_id,request_id)
);
`

// 远端宿主身份不是源宿主检查通过；来源与快照摘要随候选保存，不保存路径或正文。
type workRemoteCandidateOrigin struct {
	ShareID        string `json:"share_id"`
	ShareRevision  int    `json:"share_revision"`
	ScopeDigest    string `json:"scope_digest"`
	SnapshotDigest string `json:"snapshot_digest"`
}
type workRemoteCandidateRequest struct {
	Operation   string                  `json:"operation"`
	Input       agentWorkCandidateInput `json:"input"`
	CandidateID string                  `json:"candidate_id,omitempty"`
}
type workRemoteCandidateReceipt struct {
	Origin       workRemoteCandidateOrigin `json:"origin"`
	Item         agentWorkAssignmentRef    `json:"item"`
	WorkID       string                    `json:"work_id"`
	SpecRevision int                       `json:"spec_revision"`
	Candidate    *agentWorkCandidate       `json:"candidate,omitempty"`
}
type workRemoteAccessKey struct{}
type workRemoteAccess struct {
	Grant           agentMCPGrant
	Proofs          map[string]workRemoteCandidateReceipt
	Generations     map[string]string
	ExecutionIssues map[string]bool
}

func remoteCandidateScope(share remoteWorkShare, project Project, boundaries string) workRemoteCandidateReceipt {
	return workRemoteCandidateReceipt{Origin: workRemoteCandidateOrigin{ShareID: share.ID, ShareRevision: share.Revision, ScopeDigest: workTestDigest([]string{project.ID, project.Path, share.Item.Workspace, boundaries})}, Item: share.Item.agentWorkAssignmentRef, WorkID: share.Spec.WorkID, SpecRevision: share.Spec.Revision}
}

// 当前短期票据和真实任务归属约束所有请求；不借用 Worker 或原父回合的 grant。
func (a *App) receiveRemoteWorkCandidate(ctx context.Context, peer, subject, user string, request federationAgentPayload, authorize func(*sql.Tx) error) (any, error) {
	var in workRemoteCandidateRequest
	if request.WorkShare != nil || request.WorkspaceID != "" || request.Project != "" || request.OriginTurn != "" && request.WorkMandateSource == nil || len(request.Context) > 8192 || decodeCodeModeArgs(json.RawMessage(request.Context), &in) != nil || !slices.Contains([]string{"scope", "capture", "observe"}, in.Operation) {
		return nil, errAgentWorkAccess
	}
	in.Input.Execution.normalize()
	ref := in.Input.Execution
	if ref.TaskID != request.TaskID || !chatmodel.ValidID(ref.TaskID) || !chatmodel.ValidID(ref.TurnID) || ref.Conversation != "" || ref.ItemID != "" {
		return nil, errAgentWorkAccess
	}
	if in.Operation == "scope" {
		if in.CandidateID != "" || in.Input.RequestID != "" || in.Input.Kind != "" || in.Input.Commit != "" || len(in.Input.Paths) != 0 {
			return nil, errAgentWorkAccess
		}
	} else if in.Operation == "capture" {
		if in.Input.validate() != nil || in.CandidateID != "" || in.Input.Kind != "git_commit" {
			return nil, errAgentWorkAccess
		}
	} else if !chatmodel.ValidID(in.CandidateID) || in.Input.RequestID != "" || in.Input.Kind != "" || in.Input.Commit != "" || len(in.Input.Paths) != 0 {
		return nil, errAgentWorkAccess
	}

	var share remoteWorkShare
	var project Project
	var prior agentWorkCandidate
	found := false
	read := func(tx *sql.Tx) (workRemoteCandidateReceipt, error) {
		if err := authorize(tx); err != nil {
			return workRemoteCandidateReceipt{}, err
		}
		if _, err := a.store.checkAgentTaskMessageTarget(ctx, tx, agentTaskMessageScope{peer: peer, subject: subject, user: user, parent: request.OriginChat, task: request.TaskID}, "", ref.TurnID, false); err != nil {
			return workRemoteCandidateReceipt{}, err
		}
		var turn, body string
		if err := tx.QueryRowContext(ctx, `SELECT turn_id,body FROM agent_work_remote_copies WHERE task_id=? AND peer_id=? AND subject=? AND user_id=? AND origin_chat=?`, ref.TaskID, peer, subject, user, request.OriginChat).Scan(&turn, &body); err != nil || turn != ref.TurnID {
			return workRemoteCandidateReceipt{}, errAgentWorkAccess
		}
		if json.Unmarshal([]byte(body), &share) != nil || share.Item.Server != ref.Server {
			return workRemoteCandidateReceipt{}, errAgentWorkAccess
		}
		if err := tx.QueryRowContext(ctx, `SELECT p.id,p.path FROM projects p JOIN project_members m ON m.project_id=p.id WHERE p.id=? AND m.user_id=? AND p.archived=0`, share.Item.Project, user).Scan(&project.ID, &project.Path); err != nil {
			return workRemoteCandidateReceipt{}, errAgentWorkAccess
		}
		boundaries, _, err := workHostProjectBoundaries(ctx, tx)
		if err != nil {
			return workRemoteCandidateReceipt{}, err
		}
		return remoteCandidateScope(share, project, boundaries), nil
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	before, err := read(tx)
	if err != nil {
		return nil, err
	}
	if in.Operation == "scope" {
		return before, tx.Commit()
	}
	var row *sql.Row
	if in.Operation == "capture" {
		row = tx.QueryRowContext(ctx, `SELECT body FROM agent_work_remote_candidates WHERE task_id=? AND turn_id=? AND request_id=?`, ref.TaskID, ref.TurnID, in.Input.RequestID)
	} else {
		row = tx.QueryRowContext(ctx, `SELECT body FROM agent_work_remote_candidates WHERE task_id=? AND turn_id=? AND candidate_id=?`, ref.TaskID, ref.TurnID, in.CandidateID)
	}
	prior, err = readWorkJSON[agentWorkCandidate](row)
	if err == nil {
		found = true
	} else if !errors.Is(err, errAgentWorkAccess) {
		return nil, err
	}
	if found && prior.Remote == nil {
		return nil, errAgentWorkAccess
	}
	if in.Operation == "capture" && found {
		if workTestDigest(prior.Request) != workTestDigest(in.Input) {
			return nil, errors.New("Remote candidate request already belongs to different inputs")
		}
		before.Candidate = &prior
		before.Origin.SnapshotDigest = prior.Remote.SnapshotDigest
		return before, tx.Commit()
	}
	if in.Operation == "observe" && !found {
		return nil, errAgentWorkAccess
	}
	if err := tx.Rollback(); err != nil {
		return nil, err
	}
	input := in.Input
	if found {
		input = prior.Request
	}
	workspace, err := a.store.resolveDelegationWorkspace(ctx, project, share.Item.Workspace)
	if err != nil {
		return nil, err
	}
	observed, err := a.observeWorkCandidate(ctx, workspace.Directory, project.ID, input)
	if err != nil {
		return nil, err
	}
	target := workCandidateTarget{Item: share.Item, Project: project}
	snapshot, boundaries, err := a.workCommandSnapshot(ctx, target, observed, "")
	if err != nil {
		return nil, err
	}
	if before.Origin.ScopeDigest != remoteCandidateScope(share, project, boundaries).Origin.ScopeDigest {
		return nil, errAgentWorkRevision
	}
	if found && (observed.Head != prior.Head || observed.Tree != prior.Tree || snapshot.Digest != prior.Remote.SnapshotDigest) {
		return nil, errWorkCandidateUnavailable
	}
	observed.ID, observed.agentWorkAssignmentRef = chatmodel.NewID(), share.Item.agentWorkAssignmentRef
	observed.WorkID, observed.SpecRevision = share.Spec.WorkID, share.Spec.Revision
	observed.Remote = &before.Origin
	observed.Remote.SnapshotDigest = snapshot.Digest
	if found {
		observed = prior
	}
	tx, err = a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	after, err := read(tx)
	if err != nil {
		return nil, err
	}
	if before.Origin.ScopeDigest != after.Origin.ScopeDigest || before.Item != after.Item || before.WorkID != after.WorkID || before.SpecRevision != after.SpecRevision {
		return nil, errAgentWorkRevision
	}
	if in.Operation == "capture" {
		stored, readErr := readWorkJSON[agentWorkCandidate](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_remote_candidates WHERE task_id=? AND turn_id=? AND request_id=?`, ref.TaskID, ref.TurnID, in.Input.RequestID))
		if readErr == nil {
			if workTestDigest(stored.Request) != workTestDigest(in.Input) {
				return nil, errAgentWorkRevision
			}
			observed = stored
		} else {
			if !errors.Is(readErr, errAgentWorkAccess) {
				return nil, readErr
			}
			var count int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_work_remote_candidates WHERE task_id=? AND turn_id=?`, ref.TaskID, ref.TurnID).Scan(&count); err != nil {
				return nil, err
			}
			if count >= 32 {
				return nil, errors.New("Remote execution candidate limit reached")
			}
			body, _ := json.Marshal(observed)
			if _, err := tx.ExecContext(ctx, `INSERT INTO agent_work_remote_candidates VALUES(?,?,?,?,?)`, observed.ID, ref.TaskID, ref.TurnID, in.Input.RequestID, string(body)); err != nil {
				return nil, err
			}
		}
	}
	after.Candidate = &observed
	after.Origin.SnapshotDigest = observed.Remote.SnapshotDigest
	return after, tx.Commit()
}

// 准备自动恢复时尚未创建 MCP token，仍须按原授权核验每次远端观察。
func (a *App) workRemoteOperation(ctx context.Context, grant agentMCPGrant, call func(*sql.Tx, agentMCPGrant) (any, error)) (any, error) {
	if grant.token != "" {
		return a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) { return call(tx, grant) })
	}
	if grant.mandate != nil {
		return a.withWorkMandateOperation(ctx, *grant.mandate, call)
	}
	return a.humanWorkOperation(ctx, grant.identity, grant.chat, call)
}

func (a *App) authorizeWorkRemote(ctx context.Context, grant agentMCPGrant, peer FederationPeer) error {
	if grant.token != "" {
		if err := a.authorizeFederationCodeMode(grant, "task"); err != nil {
			return err
		}
	} else if err := a.authorizeRemoteAgentSource(ctx, grant.identity, grant.chat); err != nil {
		return err
	}
	current, err := federationPeer(a.store.db, peer.ID)
	if err != nil || current.generation != peer.generation || !a.federationCodeModeRoute(current, grant.identity.User.ID) {
		return errFederationDenied
	}
	return nil
}
func (a *App) requestWorkRemoteCandidate(ctx context.Context, grant agentMCPGrant, in workRemoteCandidateRequest) (workRemoteCandidateReceipt, error) {
	var receipt workRemoteCandidateReceipt
	peer, err := federationPeer(a.store.db, in.Input.Execution.Server)
	if err != nil {
		return receipt, err
	}
	authorize := func() error { return a.authorizeWorkRemote(ctx, grant, peer) }
	if err := authorize(); err != nil {
		return receipt, err
	}
	ticket, err := a.federationIssueForSource(workMandateContext(ctx, grant), grant.identity, peer.ID)
	if err != nil {
		return receipt, err
	}
	body, _ := json.Marshal(in)
	request := federationAgentPayload{Operation: federationWorkCandidate, OriginChat: grant.chat, TaskID: in.Input.Execution.TaskID, Context: string(body)}
	answer, err := a.federationSendAuthorized(ctx, peer, federationMessage{Action: federationAgentAction, Value: ticket, Agent: &request}, authorize)
	if err != nil {
		return receipt, err
	}
	if answer.Agent == nil || answer.Agent.Operation != federationWorkCandidate || answer.Agent.Error != "" || decodeCodeModeArgs(answer.Agent.Result, &receipt) != nil || !chatmodel.ValidID(receipt.Origin.ShareID) || receipt.Origin.ShareRevision != 1 || len(receipt.Origin.ScopeDigest) != 64 || !gitCommitID.MatchString(receipt.Origin.ScopeDigest) || !chatmodel.ValidID(receipt.Item.ItemID) || receipt.Item.ItemRevision < 1 || !chatmodel.ValidID(receipt.WorkID) || receipt.SpecRevision < 1 {
		return receipt, errAgentWorkAccess
	}
	if in.Operation == "scope" {
		if receipt.Candidate != nil || receipt.Origin.SnapshotDigest != "" {
			return receipt, errAgentWorkAccess
		}
	} else if receipt.Candidate == nil || len(receipt.Origin.SnapshotDigest) != 64 || !gitCommitID.MatchString(receipt.Origin.SnapshotDigest) {
		return receipt, errAgentWorkAccess
	}
	return receipt, authorize()
}

// 新执行与最近一次提交可能属于不同 Worker。仅为恢复范围内的写入补齐旧提交的证明，
// 与目标执行分别核验；事务内仍按最新提交决定是否允许写入。
func (a *App) recoveryReviewCandidate(ctx context.Context, grant agentMCPGrant, items map[agentWorkAssignmentRef]bool, execution agentWorkExecutionRef) (agentWorkCandidate, error) {
	var candidate agentWorkCandidate
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return candidate, err
	}
	defer tx.Rollback()
	record, recovering, err := readWorkRecoveryForTurn(ctx, tx, grant)
	if err != nil || !recovering {
		return candidate, err
	}
	if execution.TurnID != "" {
		item, _, _, err := a.ownedWorkExecution(ctx, tx, grant, execution)
		if err != nil {
			return candidate, err
		}
		items[item.agentWorkAssignmentRef] = true
	}
	for _, item := range record.Remaining {
		if item.Server == localAgentServer || !items[item.agentWorkAssignmentRef] {
			continue
		}
		id, err := recoveryAcceptanceSubmission(ctx, tx, grant, item.agentWorkAssignmentRef)
		if err != nil || id == "" {
			return candidate, err
		}
		return readWorkJSON[agentWorkCandidate](tx.QueryRowContext(ctx, `SELECT c.body FROM agent_work_candidates c JOIN agent_work_submissions s USING(user_id,origin_chat,candidate_id)
			WHERE s.user_id=? AND s.origin_chat=? AND s.submission_id=?`, grant.identity.User.ID, grant.chat, id))
	}
	return candidate, nil
}

// 每次工具/人工入口只核查明确引用的源端记录，不在事务内联网，不恢复旧授权。
func (a *App) preflightWorkRemoteRecords(ctx context.Context, grant agentMCPGrant, raw json.RawMessage, operation string) (context.Context, error) {
	var input struct {
		CandidateID  string                `json:"candidate_id"`
		HostCheckID  string                `json:"host_check_id"`
		AcceptanceID string                `json:"acceptance_id"`
		RequestID    string                `json:"request_id"`
		SubmissionID string                `json:"submission_id"`
		ItemID       string                `json:"item_id"`
		ItemRevision int                   `json:"item_revision"`
		After        int64                 `json:"-"`
		Execution    agentWorkExecutionRef `json:"execution"`
		Target       agentWorkExecutionRef `json:"target"`
		ToRevision   int                   `json:"to_item_revision"`
	}
	if json.Unmarshal(raw, &input) != nil {
		return ctx, errAgentWorkAccess
	}
	if operation != "work.check_tools" {
		var cursor struct {
			After json.RawMessage `json:"after"`
		}
		if json.Unmarshal(raw, &cursor) != nil || len(cursor.After) != 0 && json.Unmarshal(cursor.After, &input.After) != nil {
			return ctx, errAgentWorkAccess
		}
	}
	query := `SELECT c.sequence,c.body FROM agent_work_candidates c WHERE c.user_id=? AND c.origin_chat=? AND c.candidate_id=?`
	args := []any{grant.identity.User.ID, grant.chat, input.CandidateID}
	pending, list := operation == "pending", operation == "list"
	review := slices.Contains([]string{"work.delegate_rework", "work.reworks", "reworks", "review", "pending", "work.review_candidate", "work.decide_candidate", "work.acceptances", "decisions", "confirm_checks", "decide"}, operation)
	switch {
	case input.HostCheckID != "" && operation == "work.stop_check":
		query = `SELECT c.sequence,c.body FROM agent_work_candidates c JOIN agent_work_host_checks h ON h.candidate_id=c.candidate_id WHERE c.user_id=? AND c.origin_chat=? AND h.user_id=c.user_id AND h.origin_chat=c.origin_chat AND h.host_check_id=?`
		args[2] = input.HostCheckID
	case input.AcceptanceID != "":
		query = `SELECT c.sequence,c.body FROM agent_work_candidates c JOIN agent_work_submissions s ON s.candidate_id=c.candidate_id JOIN agent_work_acceptances d ON d.submission_id=s.submission_id WHERE c.user_id=? AND c.origin_chat=? AND d.acceptance_id=?`
		args[2] = input.AcceptanceID
	case input.SubmissionID != "":
		query = `SELECT s.sequence,c.body FROM agent_work_candidates c JOIN agent_work_submissions s ON s.candidate_id=c.candidate_id WHERE c.user_id=? AND c.origin_chat=? AND s.submission_id=?`
		args[2] = input.SubmissionID
	case input.ItemID != "" && operation == "work.submissions":
		query = `SELECT s.sequence,c.body FROM agent_work_candidates c JOIN agent_work_submissions s ON s.candidate_id=c.candidate_id WHERE s.user_id=? AND s.origin_chat=? AND s.item_id=? AND s.item_revision=? AND s.sequence>? ORDER BY s.sequence LIMIT 3`
		args = []any{grant.identity.User.ID, grant.chat, input.ItemID, input.ItemRevision, input.After}
	case input.ItemID != "" && operation != "work.carry_forward" && operation != "work.parent_summary":
		query = `SELECT c.sequence,c.body FROM agent_work_candidates c WHERE c.user_id=? AND c.origin_chat=? AND c.item_id=? AND c.item_revision=? AND c.sequence>? ORDER BY c.sequence LIMIT 3`
		args = []any{grant.identity.User.ID, grant.chat, input.ItemID, input.ItemRevision, input.After}
	case pending:
		// 与实际收尾相同的本回合工作集合，逐页完整处理；旧无关工作不能唤醒本回合。
		query = `SELECT s.sequence,c.body FROM agent_work_candidates c JOIN agent_work_submissions s ON s.candidate_id=c.candidate_id
		 WHERE s.user_id=? AND s.origin_chat=?
		 AND NOT EXISTS(SELECT 1 FROM agent_work_submissions n WHERE n.user_id=s.user_id AND n.origin_chat=s.origin_chat AND n.item_id=s.item_id AND n.sequence>s.sequence)
		 AND (json_extract(s.body,'$.submitted_turn')=? OR EXISTS(
		 SELECT 1 FROM agent_work_parent_executions p JOIN agent_work_items i ON i.item_id=p.item_id AND i.revision=p.item_revision
		 WHERE p.user_id=s.user_id AND p.origin_chat=s.origin_chat AND p.turn_id=? AND i.work_id=json_extract(s.body,'$.work_id')) OR EXISTS(
		 SELECT 1 FROM agent_work_assignments a JOIN agent_work_items i ON i.item_id=a.item_id AND i.revision=a.item_revision
		 JOIN agent_delegation_executions e ON e.user_id=a.user_id AND e.origin_chat=a.origin_chat AND e.peer_id=a.server AND e.task_id=a.task_id AND e.turn_id=a.turn_id
		 WHERE a.user_id=s.user_id AND a.origin_chat=s.origin_chat AND e.origin_turn=? AND i.work_id=json_extract(s.body,'$.work_id')))
		 AND s.sequence>? ORDER BY s.sequence LIMIT 32`
		args = []any{grant.identity.User.ID, grant.chat, grant.turn, grant.turn, grant.turn, int64(0)}
	case list:
		query = `SELECT s.sequence,c.body FROM agent_work_candidates c JOIN agent_work_submissions s ON s.candidate_id=c.candidate_id WHERE s.user_id=? AND s.origin_chat=? AND s.sequence>? ORDER BY s.sequence LIMIT 33`
		args[2] = input.After
	}
	access := &workRemoteAccess{Grant: grant, Proofs: map[string]workRemoteCandidateReceipt{}, Generations: map[string]string{}, ExecutionIssues: map[string]bool{}}
	refreshed := map[string]bool{}
	for {
		rows, err := a.store.db.QueryContext(ctx, query, args...)
		if err != nil {
			return ctx, err
		}
		refs := map[string]agentWorkExecutionRef{}
		origins := map[string]*workRemoteCandidateOrigin{}
		items := map[agentWorkAssignmentRef]bool{}
		var after int64
		count := 0
		for rows.Next() {
			var candidate agentWorkCandidate
			var body []byte
			if err := rows.Scan(&after, &body); err != nil {
				rows.Close()
				return ctx, err
			}
			if json.Unmarshal(body, &candidate) != nil {
				rows.Close()
				return ctx, errAgentWorkAccess
			}
			count++
			items[candidate.agentWorkAssignmentRef] = true
			ref := candidate.Request.Execution
			if ref.Server != localAgentServer && candidate.Remote != nil {
				refs[ref.key()], origins[ref.key()] = ref, candidate.Remote
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return ctx, err
		}
		if grant.token != "" && slices.Contains(recoveryMutationCapabilities, operation) {
			execution := input.Execution
			switch operation {
			case "work.parent_summary":
				if err := json.Unmarshal(raw, &execution); err != nil {
					return ctx, err
				}
			case "work.replace_execution":
				execution = input.Target
			case "work.carry_forward":
				items[agentWorkAssignmentRef{ItemID: input.ItemID, ItemRevision: input.ToRevision}] = true
			}
			candidate, err := a.recoveryReviewCandidate(ctx, grant, items, execution)
			if err != nil {
				return ctx, err
			}
			if candidate.Remote != nil {
				ref := candidate.Request.Execution
				refs[ref.key()], origins[ref.key()] = ref, candidate.Remote
				review = true
			}
		}
		if review {
			if err := a.preflightWorkReworkRefs(ctx, grant, operation, items, input.After, input.RequestID, refs, origins); err != nil {
				return ctx, err
			}
		}
		ref := input.Execution
		ref.normalize()
		if ref.Server != localAgentServer {
			refs[ref.key()] = ref
		}
		for key, ref := range refs {
			if _, checked := access.Proofs[key]; checked {
				continue
			}
			peer, err := federationPeer(a.store.db, ref.Server)
			if err == nil {
				var supported bool
				supported, err = a.probeRemoteWorkCapability(ctx, grant.identity, peer, federationWorkCandidates, func() error { return a.authorizeWorkRemote(ctx, grant, peer) })
				if err == nil && !supported {
					err = errAgentWorkAccess
				}
			}
			var receipt workRemoteCandidateReceipt
			if err == nil {
				// 元数据协议只携带精确 task/turn；持久投影的 conversation_id 不扩展读取范围。
				exact := agentWorkExecutionRef{Server: ref.Server, TaskID: ref.TaskID, TurnID: ref.TurnID}
				receipt, err = a.requestWorkRemoteCandidate(ctx, grant, workRemoteCandidateRequest{Operation: "scope", Input: agentWorkCandidateInput{Execution: exact}})
			}
			if origin := origins[key]; err == nil && origin != nil && (receipt.Origin.ShareID != origin.ShareID || receipt.Origin.ShareRevision != origin.ShareRevision) {
				err = errAgentWorkAccess
			}
			if err == nil {
				err = a.revalidateWorkRemoteReports(ctx, grant, ref)
			}
			if err != nil {
				if list {
					continue
				}
				return ctx, err
			}
			access.Proofs[key], access.Generations[key], refreshed[key] = receipt, peer.generation, true
		}
		if review {
			if err := a.preflightWorkReviewExecutions(ctx, grant, items, access, refreshed); err != nil {
				return ctx, err
			}
		}
		if !pending || count < 32 {
			return context.WithValue(ctx, workRemoteAccessKey{}, access), nil
		}
		args[len(args)-1] = after
	}
}
func (a *App) revalidateWorkRemoteReports(ctx context.Context, grant agentMCPGrant, ref agentWorkExecutionRef) error {
	peer, err := federationPeer(a.store.db, ref.Server)
	if err != nil {
		return err
	}
	// task 的既有读取路径更新终态/停止事实与报告，但不启动或续接 Worker。
	body, err := a.remoteAgentAuthorized(ctx, grant.identity, grant.chat, grant.turn, remoteAgentOperation{Server: ref.Server, singleTaskRead: true, federationAgentPayload: federationAgentPayload{Operation: "task", TaskID: ref.TaskID}}, func(string) error { return a.authorizeWorkRemote(ctx, grant, peer) })
	if err != nil {
		return err
	}
	var task remoteAgentTask
	if json.Unmarshal(body, &task) != nil || task.ID != ref.TaskID || task.TurnID != ref.TurnID || !delegationTaskPending(task.Status) && !delegationTaskTerminal(task.Status) {
		return errAgentWorkAccess
	}
	if err := a.refreshRemoteWorkReports(ctx, grant, peer, task, func() error { return a.authorizeWorkRemote(ctx, grant, peer) }); err != nil {
		return err
	}
	if err := a.authorizeWorkRemote(ctx, grant, peer); err != nil {
		return err
	}
	if err := a.recordWorkRemoteTaskObservation(ctx, grant, peer, task); err != nil {
		return err
	}
	return a.authorizeWorkRemote(ctx, grant, peer)
}

// 终态相互冲突时保留原终态并持久标记未知，不能被旧 completed 掩盖。
func (a *App) recordWorkRemoteTaskObservation(ctx context.Context, grant agentMCPGrant, peer FederationPeer, task remoteAgentTask) error {
	manualOrphan := false
	if grant.token == "" && grant.mandate == nil {
		var parentTurn string
		if err := a.store.db.QueryRowContext(ctx, `SELECT origin_turn FROM agent_delegation_executions WHERE user_id=? AND origin_chat=? AND peer_id=? AND task_id=? AND turn_id=?`, grant.identity.User.ID, grant.chat, peer.ID, task.ID, task.TurnID).Scan(&parentTurn); err != nil {
			return err
		}
		a.turnMu.Lock()
		parent := a.activeTurns[grant.chat]
		manualOrphan = parent == nil || parent.id != parentTurn || parent.ctx != nil && parent.ctx.Err() != nil
		a.turnMu.Unlock()
	}
	record := func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		if err := a.checkRemoteWorkSourceTx(ctx, tx, scope, peer.ID); err != nil {
			return nil, err
		}
		current, err := federationPeer(tx, peer.ID)
		if err != nil || current.generation != peer.generation {
			return nil, errAgentWorkAccess
		}
		var prior string
		if err := tx.QueryRowContext(ctx, `SELECT last_status FROM agent_delegation_executions WHERE user_id=? AND origin_chat=? AND peer_id=? AND task_id=? AND turn_id=?`, scope.identity.User.ID, scope.chat, peer.ID, task.ID, task.TurnID).Scan(&prior); err != nil {
			return nil, err
		}
		if slices.Contains([]string{"completed", "failed", "stopped"}, prior) && prior != task.Status {
			_, err := tx.ExecContext(ctx, `UPDATE agent_delegation_executions SET query_issue='remote_execution_status_conflict' WHERE user_id=? AND origin_chat=? AND peer_id=? AND task_id=? AND turn_id=?`, scope.identity.User.ID, scope.chat, peer.ID, task.ID, task.TurnID)
			return true, err
		}
		if err := updateDelegationExecution(ctx, tx, scope.identity.User.ID, scope.chat, peer.ID, task, manualOrphan); err != nil {
			return nil, err
		}
		if delegationTaskTerminal(task.Status) {
			_, err = tx.ExecContext(ctx, `UPDATE agent_attentions SET body=json_set(body,'$.state','expired','$.reason','execution_inactive') WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=? AND json_extract(body,'$.state') IN ('awaiting_answer','awaiting_worker')`, scope.identity.User.ID, scope.chat, peer.ID, task.ID, task.TurnID)
		}
		return false, err
	}
	value, err := a.workRemoteOperation(ctx, grant, record)
	if err != nil {
		return err
	}
	if value.(bool) {
		return errors.New("Remote execution status conflicts with the original terminal fact")
	}
	return nil
}

func workRemoteProof(ctx context.Context, grant agentMCPGrant, ref agentWorkExecutionRef) (workRemoteCandidateReceipt, error) {
	access, ok := ctx.Value(workRemoteAccessKey{}).(*workRemoteAccess)
	if !ok || access.Grant.identity.User.ID != grant.identity.User.ID || access.Grant.identity.TokenHash != grant.identity.TokenHash || access.Grant.chat != grant.chat || access.Grant.token != grant.token || access.Grant.turn != grant.turn || access.Grant.writeEpoch != grant.writeEpoch {
		return workRemoteCandidateReceipt{}, errAgentWorkAccess
	}
	proof, ok := access.Proofs[ref.key()]
	if !ok {
		return proof, errAgentWorkAccess
	}
	return proof, nil
}

var recoveryMutationCapabilities = []string{
	"work.parent_summary", "work.replace_execution", "work.carry_forward", "work.capture_candidate", "work.submit_candidate",
	"work.record_evidence", "work.verify_check", "work.review_check", "work.read_check", "work.decide_candidate",
}

func (a *App) guardRemoteWorkCapabilities(grant agentMCPGrant, caps []codeModeCapability) []codeModeCapability {
	guarded := []string{"work.candidates", "work.evidence", "work.submissions", "work.review_candidate", "work.acceptances", "work.host_checks", "work.stop_check", "work.check_reads", "work.check_tools", "work.independent_reviews", "work.reworks", "work.delegate_rework"}
	for i := range caps {
		if !slices.Contains(guarded, caps[i].ID) && !slices.Contains(recoveryMutationCapabilities, caps[i].ID) {
			continue
		}
		original := caps[i]
		caps[i].Call = func(ctx context.Context, raw json.RawMessage) (any, error) {
			if err := validateCodeModeSchema(raw, original.InputSchema, original.AllowSchemaNull); err != nil {
				return nil, err
			}
			scoped, err := a.preflightWorkRemoteRecords(ctx, grant, raw, original.ID)
			if err != nil {
				return nil, err
			}
			return original.Call(scoped, raw)
		}
	}
	return caps
}

func (a *App) captureRemoteWorkCandidate(ctx context.Context, grant agentMCPGrant, in agentWorkCandidateInput) (any, error) {
	proof, err := workRemoteProof(ctx, grant, in.Execution)
	if err != nil {
		return nil, err
	}
	value, err := a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		target, err := a.checkWorkCandidateTarget(ctx, tx, grant, in.Execution)
		if err != nil {
			return nil, err
		}
		prior, found, err := readWorkCandidateRequest(ctx, tx, grant, in)
		if err != nil {
			return nil, err
		}
		if found {
			return prior, nil
		}
		return target, a.checkRecoveryItemMutation(ctx, tx, grant, target.Item.agentWorkAssignmentRef)
	})
	if err != nil {
		return nil, err
	}
	if prior, ok := value.(agentWorkCandidate); ok {
		return prior, nil
	}
	if in.Kind != "git_commit" {
		return nil, errors.New("Remote candidate v1 supports only an exact immutable commit; mutable coordination is not negotiated")
	}
	receipt, err := a.requestWorkRemoteCandidate(ctx, grant, workRemoteCandidateRequest{Operation: "capture", Input: in})
	if err != nil {
		return nil, err
	}
	candidate := receipt.Candidate
	target := value.(workCandidateTarget)
	if candidate == nil || !chatmodel.ValidID(candidate.ID) || candidate.Remote == nil || !candidate.Immutable || !candidate.IdentityVerified || candidate.Head != in.Commit || len(candidate.Tree) != len(in.Commit) || !gitCommitID.MatchString(candidate.Tree) || candidate.CreatedAt <= 0 || workTestDigest(candidate.Request) != workTestDigest(in) || candidate.agentWorkAssignmentRef != target.Item.agentWorkAssignmentRef || candidate.WorkID != target.Item.WorkID || candidate.SpecRevision != target.Item.SpecRevision || receipt.Item != proof.Item || receipt.WorkID != proof.WorkID || receipt.SpecRevision != proof.SpecRevision || receipt.Origin.ShareRevision != proof.Origin.ShareRevision || receipt.Origin.ShareID != proof.Origin.ShareID || receipt.Origin.ScopeDigest != proof.Origin.ScopeDigest || len(receipt.Origin.SnapshotDigest) != 64 || workTestDigest(candidate.Remote) != workTestDigest(receipt.Origin) {
		return nil, errAgentWorkAccess
	}
	// 源宿主没有本机协调/核验依据，签名身份不能自动升级验收资格。
	candidate.IdentityVerified = false
	candidate.Verification, candidate.Source, candidate.Reason = "unverified", "host_observed", "remote_identity_unverified"
	return a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		current, err := a.checkWorkCandidateTarget(ctx, tx, grant, in.Execution)
		if err != nil {
			return nil, err
		}
		if current.Project.Path != target.Project.Path || current.Item.agentWorkAssignmentRef != target.Item.agentWorkAssignmentRef {
			return nil, errAgentWorkRevision
		}
		if prior, found, err := readWorkCandidateRequest(ctx, tx, grant, in); err != nil || found {
			return prior, err
		}
		if err := a.checkRecoveryItemMutation(ctx, tx, grant, current.Item.agentWorkAssignmentRef); err != nil {
			return nil, err
		}
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_work_candidates WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=?`, grant.identity.User.ID, grant.chat, candidate.ItemID, candidate.ItemRevision).Scan(&count); err != nil {
			return nil, err
		}
		if count >= 32 {
			return nil, errors.New("Work item candidate limit reached")
		}
		body, _ := json.Marshal(candidate)
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_candidates(candidate_id,user_id,origin_chat,item_id,item_revision,request_id,body) VALUES(?,?,?,?,?,?,?)`, candidate.ID, grant.identity.User.ID, grant.chat, candidate.ItemID, candidate.ItemRevision, in.RequestID, string(body))
		return *candidate, err
	})
}

func (s *workCandidateSnapshot) observeRemote(ctx context.Context, a *App) error {
	access, ok := ctx.Value(workRemoteAccessKey{}).(*workRemoteAccess)
	if !ok || s.Candidate.Remote == nil {
		return errAgentWorkAccess
	}
	receipt, err := a.requestWorkRemoteCandidate(ctx, access.Grant, workRemoteCandidateRequest{Operation: "observe", Input: agentWorkCandidateInput{Execution: s.Candidate.Request.Execution}, CandidateID: s.Candidate.ID})
	if err != nil {
		return err
	}
	candidate := receipt.Candidate
	if candidate == nil || candidate.ID != s.Candidate.ID || candidate.Head != s.Candidate.Head || candidate.Tree != s.Candidate.Tree || candidate.WorkID != s.Candidate.WorkID || candidate.SpecRevision != s.Candidate.SpecRevision || candidate.agentWorkAssignmentRef != s.Candidate.agentWorkAssignmentRef || workTestDigest(candidate.Request) != workTestDigest(s.Candidate.Request) || receipt.Item != s.Candidate.agentWorkAssignmentRef || receipt.WorkID != s.Candidate.WorkID || receipt.SpecRevision != s.Candidate.SpecRevision || workTestDigest(candidate.Remote) != workTestDigest(s.Candidate.Remote) || workTestDigest(receipt.Origin) != workTestDigest(s.Candidate.Remote) {
		return errWorkCandidateUnavailable
	}
	if s.gitIntegrity || len(s.verifiedFiles) > 0 || len(s.commandSnapshots) > 0 {
		input, err := a.requestWorkVerifiedInput(ctx, access.Grant, s.Candidate)
		if err != nil {
			return err
		}
		verified := context.WithValue(ctx, workVerifiedInputKey{}, &input)
		for _, expected := range s.commandSnapshots {
			observed, boundaries, err := a.workCommandSnapshot(verified, s.Target, s.Candidate, "")
			if err != nil {
				return err
			}
			if observed != expected {
				return errWorkCandidateUnavailable
			}
			s.boundaries = boundaries
		}
		for _, artifacts := range s.verifiedFiles {
			paths := make([]string, len(artifacts))
			for i, file := range artifacts {
				paths[i] = file.Path
			}
			files, boundaries, err := a.workImmutableTextFiles(verified, s.Target, s.Candidate, paths)
			if err != nil {
				return err
			}
			if !slices.Equal(artifacts, workFileArtifacts(files)) {
				return errWorkCandidateUnavailable
			}
			s.boundaries = boundaries
		}
		if s.gitIntegrity {
			boundaries, _, err := workHostProjectBoundaries(ctx, a.store.db)
			if err != nil {
				return err
			}
			s.boundaries = boundaries
		}
	}
	return nil
}

func (a *App) checkWorkRemoteProofTx(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, ref agentWorkExecutionRef) (workRemoteCandidateReceipt, error) {
	proof, err := workRemoteProof(ctx, grant, ref)
	if err != nil {
		return proof, err
	}
	if err := a.checkRemoteWorkSourceTx(ctx, tx, grant, ref.Server); err != nil {
		return proof, err
	}
	access := ctx.Value(workRemoteAccessKey{}).(*workRemoteAccess)
	peer, err := federationPeer(tx, ref.Server)
	if err != nil || peer.generation != access.Generations[ref.key()] {
		return proof, errAgentWorkAccess
	}
	return proof, nil
}
