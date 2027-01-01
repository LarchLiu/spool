package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	chatmodel "spool/internal/model"
)

const federationWorkVerifiedInputs = "work-verified-inputs-v1"
const federationWorkVerifiedInput = "work-verified-input-v1"
const federationWorkChecksV2 = "work-required-checks-v2"
const workRemoteObjectBytes = 256 << 10
const workRemoteObjectEnvironment = "federated_raw_git_v1:source_hash_verification:complete_scoped_objects:no_execution:no_archive"

type workRemoteObject struct {
	Kind string `json:"kind"`
	ID   string `json:"object_id"`
	Body []byte `json:"body"`
}

type workRemoteObjectBundle struct {
	CandidateID string                    `json:"candidate_id"`
	Origin      workRemoteCandidateOrigin `json:"origin"`
	Prefix      string                    `json:"prefix"`
	Objects     []workRemoteObject        `json:"objects"`
}

// 原始对象只在本次内存读取中存在。持久收据保存源宿主复算的摘要，绝不保存正文或授权。
type workRemoteInputProof struct {
	CandidateID string                    `json:"candidate_id"`
	Origin      workRemoteCandidateOrigin `json:"origin"`
	Digest      string                    `json:"input_digest"`
	Objects     int                       `json:"object_count"`
	Bytes       int                       `json:"bytes"`
}
type workVerifiedInputKey struct{}
type workVerifiedInput struct {
	candidate agentWorkCandidate
	bundle    workRemoteObjectBundle
	proof     workRemoteInputProof
}

func (a *App) remoteWorkObjectTarget(ctx context.Context, tx *sql.Tx, peer, subject, user, origin string, in workRemoteCheckRequest, authorize func(*sql.Tx) error) (workCandidateTarget, agentWorkCandidate, string, error) {
	var target workCandidateTarget
	if err := authorize(tx); err != nil {
		return target, agentWorkCandidate{}, "", err
	}
	child, err := a.store.checkAgentTaskMessageTarget(ctx, tx, agentTaskMessageScope{peer: peer, subject: subject, user: user, parent: origin, task: in.Execution.TaskID}, "", in.Execution.TurnID, false)
	if err != nil {
		return target, agentWorkCandidate{}, "", err
	}
	var body, turn string
	if err := tx.QueryRowContext(ctx, `SELECT body,turn_id FROM agent_work_remote_copies WHERE task_id=? AND peer_id=? AND subject=? AND user_id=? AND origin_chat=?`, in.Execution.TaskID, peer, subject, user, origin).Scan(&body, &turn); err != nil || turn != in.Execution.TurnID {
		return target, agentWorkCandidate{}, "", errAgentWorkAccess
	}
	var share remoteWorkShare
	if json.Unmarshal([]byte(body), &share) != nil || share.Item.Server != in.Execution.Server {
		return target, agentWorkCandidate{}, "", errAgentWorkAccess
	}
	candidate, err := readWorkJSON[agentWorkCandidate](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_remote_candidates WHERE task_id=? AND turn_id=? AND candidate_id=?`, in.Execution.TaskID, turn, in.CandidateID))
	if err != nil {
		return target, candidate, "", err
	}
	target.Item = share.Item
	if err := tx.QueryRowContext(ctx, `SELECT p.id,p.path,p.name FROM projects p JOIN project_members m ON m.project_id=p.id JOIN sessions s ON s.project_id=p.id WHERE p.id=? AND p.archived=0 AND m.user_id=? AND s.id=?`, share.Item.Project, user, child).Scan(&target.Project.ID, &target.Project.Path, &target.Project.Name); err != nil {
		return target, candidate, "", errAgentWorkAccess
	}
	boundaries, _, err := workHostProjectBoundaries(ctx, tx)
	if err != nil {
		return target, candidate, "", err
	}
	scope := remoteCandidateScope(share, target.Project, boundaries)
	if candidate.Remote == nil || candidate.Request.Execution != in.Execution || candidate.agentWorkAssignmentRef != scope.Item || candidate.WorkID != scope.WorkID || candidate.SpecRevision != scope.SpecRevision || candidate.Remote.ShareID != scope.Origin.ShareID || candidate.Remote.ShareRevision != scope.Origin.ShareRevision || candidate.Remote.ScopeDigest != scope.Origin.ScopeDigest {
		return target, candidate, "", errAgentWorkRevision
	}
	return target, candidate, child, nil
}

// 独立协商的固定候选读取；不接受任意 object_id 或路径，不展开其它项目、历史或活动文件。
func (a *App) receiveRemoteWorkVerifiedInput(ctx context.Context, peer, subject, user string, request federationAgentPayload, authorize func(*sql.Tx) error) (any, error) {
	var in workRemoteCheckRequest
	expected := federationAgentPayload{Operation: federationWorkVerifiedInput, OriginChat: request.OriginChat, TaskID: request.TaskID, Context: request.Context}
	if request.WorkMandateSource != nil {
		expected.OriginTurn, expected.WorkMandateSource = request.OriginTurn, request.WorkMandateSource
	}
	if workTestDigest(request) != workTestDigest(expected) || len(request.Context) > 8192 || decodeCodeModeArgs(json.RawMessage(request.Context), &in) != nil || in.Operation != "objects" || !chatmodel.ValidID(in.CandidateID) || !chatmodel.ValidID(in.Execution.TaskID) || !chatmodel.ValidID(in.Execution.TurnID) || in.Execution.TaskID != request.TaskID || in.Execution.Server == "" || in.Execution.Conversation != "" || in.Execution.ItemID != "" || in.ToolRef != "" || in.ToolVersion != "" || in.After != "" {
		return nil, errAgentWorkAccess
	}
	read := func(tx *sql.Tx) (workCandidateTarget, agentWorkCandidate, error) {
		target, candidate, _, err := a.remoteWorkObjectTarget(ctx, tx, peer, subject, user, request.OriginChat, in, authorize)
		return target, candidate, err
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	target, candidate, err := read(tx)
	if err != nil {
		return nil, err
	}
	if !candidate.Immutable || candidate.Request.Kind != "git_commit" {
		return nil, errWorkCandidateUnavailable
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	workspace, err := a.store.resolveDelegationWorkspace(ctx, target.Project, target.Item.Workspace)
	if err != nil {
		return nil, err
	}
	boundaries, projects, err := workHostProjectBoundaries(ctx, a.store.db)
	if err != nil {
		return nil, err
	}
	mappings := localSessionProjects(projects)
	allowed := func(path string) bool {
		return workspaceGitPath(workspace.Directory, path, func(absolute string) bool {
			return !a.store.protectedServicePath(absolute) && matchLocalSessionProject(absolute, mappings).ID == target.Project.ID
		})
	}
	bundle := workRemoteObjectBundle{CandidateID: candidate.ID, Origin: *candidate.Remote, Objects: []workRemoteObject{}}
	objects := map[string][]byte{}
	total := 0
	check := runWorkGitTreeCheckWithReader(ctx, candidate, allowed, func(ctx context.Context, limit int, args ...string) ([]byte, error) {
		if len(args) == 4 && args[2] == "rev-parse" && args[3] == "--show-prefix" {
			body, err := readWorkspaceGit(ctx, workspace.Directory, limit, args...)
			bundle.Prefix = string(body)
			return body, err
		}
		if len(args) != 5 || args[2] != "cat-file" {
			return nil, errWorkCandidateUnavailable
		}
		key := args[3] + ":" + args[4]
		if body, found := objects[key]; found {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if len(body) > limit {
				return nil, errWorkCandidateUnavailable
			}
			return body, nil
		}
		body, err := readWorkspaceGit(ctx, workspace.Directory, min(limit, workRemoteObjectBytes-total), args...)
		if err != nil {
			return nil, err
		}
		total += len(body)
		if total > workRemoteObjectBytes {
			return nil, errWorkCandidateUnavailable
		}
		objects[key] = body
		bundle.Objects = append(bundle.Objects, workRemoteObject{args[3], args[4], body})
		return body, nil
	})
	if check.Status != "passed" || check.Verification != "verified" {
		return nil, errWorkCandidateUnavailable
	}
	// 与固定候选的完整目录摘要闭合，不仅核对 commit/tree 名称。
	localCandidate := candidate
	localCandidate.Remote = nil // 目标端读取自己的已授权对象；源端必须使用已复算的内存输入。
	snapshot, afterBoundaries, err := a.workCommandSnapshot(ctx, target, localCandidate, "")
	if err != nil || snapshot.Digest != candidate.Remote.SnapshotDigest || afterBoundaries != boundaries {
		return nil, errWorkCandidateUnavailable
	}
	tx, err = a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now, current, err := read(tx)
	if err != nil {
		return nil, err
	}
	latest, _, err := workHostProjectBoundaries(ctx, tx)
	if err != nil {
		return nil, err
	}
	if latest != boundaries || now.Project.Path != target.Project.Path || workTestDigest(current) != workTestDigest(candidate) {
		return nil, errAgentWorkRevision
	}
	return bundle, tx.Commit()
}

func (bundle workRemoteObjectBundle) reader() workGitReader {
	return func(ctx context.Context, limit int, args ...string) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(args) == 4 && args[2] == "rev-parse" && args[3] == "--show-prefix" {
			if len(bundle.Prefix) > limit {
				return nil, errWorkCandidateUnavailable
			}
			return []byte(bundle.Prefix), nil
		}
		if len(args) != 5 || args[2] != "cat-file" {
			return nil, errWorkCandidateUnavailable
		}
		for _, object := range bundle.Objects {
			if object.Kind == args[3] && object.ID == args[4] {
				if len(object.Body) > limit {
					return nil, errWorkCandidateUnavailable
				}
				return object.Body, nil
			}
		}
		return nil, errWorkCandidateUnavailable
	}
}
func verifyWorkRemoteBundle(ctx context.Context, candidate agentWorkCandidate, bundle workRemoteObjectBundle) (workRemoteInputProof, error) {
	proof := workRemoteInputProof{CandidateID: candidate.ID, Digest: workTestDigest(bundle), Objects: len(bundle.Objects)}
	if candidate.Remote == nil || bundle.CandidateID != candidate.ID || bundle.Origin != *candidate.Remote || len(bundle.Objects) == 0 || len(bundle.Objects) > 512 || len(bundle.Prefix) > 4096 {
		return proof, errWorkCandidateUnavailable
	}
	proof.Origin = bundle.Origin
	prefix := strings.TrimSuffix(strings.TrimSuffix(bundle.Prefix, "\n"), "/")
	if bundle.Prefix != "" && bundle.Prefix != "\n" && (bundle.Prefix != prefix+"/\n" || !validWorkReviewPath(prefix)) {
		return proof, errWorkCandidateUnavailable
	}
	seen := map[string]bool{}
	for _, object := range bundle.Objects {
		key := object.Kind + ":" + object.ID
		proof.Bytes += len(object.Body)
		if seen[key] || !slices.Contains([]string{"commit", "tree", "blob"}, object.Kind) || !gitCommitID.MatchString(object.ID) || len(object.ID) != len(candidate.Head) || proof.Bytes > workRemoteObjectBytes || workGitObjectHash(object.Kind, object.Body, object.ID) != object.ID {
			return proof, errWorkCandidateUnavailable
		}
		seen[key] = true
	}
	used := map[string]bool{}
	reader := bundle.reader()
	check := runWorkGitTreeCheckWithReader(ctx, candidate, validWorkReviewPathOrRoot, func(ctx context.Context, limit int, args ...string) ([]byte, error) {
		if len(args) == 5 {
			used[args[3]+":"+args[4]] = true
		}
		return reader(ctx, limit, args...)
	})
	if check.Status != "passed" || len(used) != len(bundle.Objects) {
		return proof, errWorkCandidateUnavailable
	}
	return proof, nil
}
func validWorkReviewPathOrRoot(path string) bool {
	return path == "" || validWorkReviewPath(filepath.ToSlash(path))
}

func (a *App) requestWorkVerifiedInput(ctx context.Context, grant agentMCPGrant, candidate agentWorkCandidate) (workVerifiedInput, error) {
	var out workVerifiedInput
	peer, err := federationPeer(a.store.db, candidate.Request.Execution.Server)
	if err != nil {
		return out, err
	}
	authorize := func() error { return a.authorizeWorkRemote(ctx, grant, peer) }
	ok, err := a.probeRemoteWorkCapability(ctx, grant.identity, peer, federationWorkVerifiedInputs, authorize)
	if err != nil {
		return out, err
	}
	if !ok {
		return out, errors.New("Remote source-verifiable inputs are not supported; no objects were read")
	}
	ticket, err := a.federationIssueForSource(workMandateContext(ctx, grant), grant.identity, peer.ID)
	if err != nil {
		return out, err
	}
	body, _ := json.Marshal(workRemoteCheckRequest{Operation: "objects", Execution: candidate.Request.Execution, CandidateID: candidate.ID})
	request := federationAgentPayload{Operation: federationWorkVerifiedInput, OriginChat: grant.chat, TaskID: candidate.Request.Execution.TaskID, Context: string(body)}
	answer, err := a.federationSendAuthorized(ctx, peer, federationMessage{Action: federationAgentAction, Value: ticket, Agent: &request}, authorize)
	if err != nil {
		return out, err
	}
	if answer.Agent == nil || answer.Agent.Operation != federationWorkVerifiedInput || answer.Agent.Error != "" || len(answer.Agent.Result) > 512<<10 || decodeCodeModeArgs(answer.Agent.Result, &out.bundle) != nil {
		return out, errWorkCandidateUnavailable
	}
	out.candidate = candidate
	out.proof, err = verifyWorkRemoteBundle(ctx, candidate, out.bundle)
	if err != nil {
		return out, err
	}
	snapshot, _, err := a.workCommandSnapshot(context.WithValue(ctx, workVerifiedInputKey{}, &out), workCandidateTarget{}, candidate, "")
	if err != nil || snapshot.Digest != candidate.Remote.SnapshotDigest {
		return out, errWorkCandidateUnavailable
	}
	finish := func(tx *sql.Tx) (any, error) {
		current, err := a.readWorkEvidenceCandidate(ctx, tx, grant, candidate.ID, true)
		if err != nil {
			return nil, err
		}
		access, ok := ctx.Value(workRemoteAccessKey{}).(*workRemoteAccess)
		if !ok || access.Generations[candidate.Request.Execution.key()] != peer.generation || workTestDigest(current) != workTestDigest(candidate) {
			return nil, errAgentWorkRevision
		}
		return nil, nil
	}
	if grant.token != "" {
		_, err = a.parentWorkOperation(ctx, grant, false, finish)
	} else {
		_, err = a.humanWorkOperation(ctx, grant.identity, grant.chat, func(tx *sql.Tx, _ agentMCPGrant) (any, error) { return finish(tx) })
	}
	return out, err
}

func workInput(ctx context.Context, candidate agentWorkCandidate) (*workVerifiedInput, error) {
	input, ok := ctx.Value(workVerifiedInputKey{}).(*workVerifiedInput)
	if !ok || input.candidate.ID != candidate.ID || input.candidate.Head != candidate.Head || input.candidate.Tree != candidate.Tree || workTestDigest(input.candidate.Remote) != workTestDigest(candidate.Remote) {
		return nil, errWorkCandidateUnavailable
	}
	return input, nil
}

// 下载须另获真人确认；原请求重试只读历史，不重放下载、脚本、命令或文件外发。
func (a *App) prepareWorkVerifiedInputs(ctx context.Context, grant agentMCPGrant, raw json.RawMessage, operation string) (context.Context, error) {
	var in agentWorkHostCheckInput
	if decodeCodeModeArgs(raw, &in) != nil {
		return ctx, errAgentWorkAccess
	}
	value, err := a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
		candidate, err := a.readWorkEvidenceCandidate(ctx, tx, grant, in.CandidateID, false)
		if err != nil {
			return nil, err
		}
		if candidate.Remote == nil {
			return nil, nil
		}
		// 两个命名空间分别幂等，不能拿另一种检查的 request_id 跳过确认。
		if operation == "work.verify_check" {
			if _, found, err := readWorkHostCheckRequest(ctx, tx, grant, in); err != nil || found {
				return nil, err
			}
		} else {
			if _, found, err := readWorkIndependentRequest(ctx, tx, grant, in); err != nil || found {
				return nil, err
			}
		}
		candidate, err = a.readWorkEvidenceCandidate(ctx, tx, grant, in.CandidateID, true)
		if err != nil {
			return nil, err
		}
		spec, err := readWorkSpec(ctx, tx, grant, candidate.WorkID, candidate.SpecRevision)
		if err != nil {
			return nil, err
		}
		for _, requirement := range spec.RequiredChecks {
			if requirement.ID == in.CheckID && (operation == "work.verify_check" && slices.Contains([]string{workGitTreeVerifier, workJSTestVerifier, workCommandVerifier}, requirement.Verifier) || operation == "work.review_check" && requirement.Verifier == workContentReviewer) {
				return candidate, nil
			}
		}
		return nil, errWorkCheckUnavailable
	})
	if err != nil || value == nil {
		return ctx, err
	}
	candidate := value.(agentWorkCandidate)
	approval := chatmodel.ApprovalRequest{ID: chatmodel.NewID(), Kind: "permission", Title: "Read remote immutable check inputs", Detail: fmt.Sprintf("Read the complete original Git objects into source-host memory for this exact check. No archive, native tools, remote command, acceptance or new recipient. Execution and model review require their own confirmation.\nServer: %s\nCandidate: %s\nCommit: %s\nTree: %s\nShare: %s\nCheck: %s\nMaximum raw bytes: %d", candidate.Request.Execution.Server, candidate.ID, candidate.Head, candidate.Tree, candidate.Remote.ShareID, in.CheckID, workRemoteObjectBytes)}
	answer, err := a.awaitScopedApproval(ctx, grant.chat, grant.turn, grant.identity.User.ID, approval, nil)
	if err != nil {
		return ctx, err
	}
	if !answer.Allow {
		return ctx, errors.New("The user declined reading remote check inputs")
	}
	input, err := a.requestWorkVerifiedInput(ctx, grant, candidate)
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, workVerifiedInputKey{}, &input), nil
}

func (a *App) refreshWorkVerifiedInputs(ctx context.Context, grant agentMCPGrant, candidate agentWorkCandidate) error {
	if candidate.Remote == nil {
		return nil
	}
	input, err := workInput(ctx, candidate)
	if err != nil {
		return err
	}
	next, err := a.requestWorkVerifiedInput(ctx, grant, input.candidate)
	if err != nil {
		return err
	}
	if next.proof != input.proof {
		return errWorkCandidateUnavailable
	}
	return nil
}
func remoteInputProof(ctx context.Context, candidate agentWorkCandidate) *workRemoteInputProof {
	if candidate.Remote == nil {
		return nil
	}
	input, err := workInput(ctx, candidate)
	if err != nil {
		return nil
	}
	proof := input.proof
	return &proof
}
func (a *App) workCheckAuthority(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, target *workCandidateTarget, candidate agentWorkCandidate) (int64, error) {
	if candidate.Remote == nil {
		if err := tx.QueryRowContext(ctx, `SELECT name FROM projects WHERE id=?`, target.Project.ID).Scan(&target.Project.Name); err != nil {
			return 0, err
		}
		if err := a.checkLocalDelegationTx(ctx, tx, grant, target.Project); err != nil {
			return 0, err
		}
	} else {
		if _, err := workInput(ctx, candidate); err != nil {
			return 0, err
		}
		target.Project.Name = target.Project.ID
	}
	var authority int64
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(revision),0) FROM agent_work_delegation_epochs WHERE scope IN ('user:'||?, 'project:'||(SELECT project_id FROM sessions WHERE id=?), 'project:'||?)`, grant.identity.User.ID, grant.chat, target.Project.ID).Scan(&authority)
	return authority, err
}

func validWorkInputProof(proof *workRemoteInputProof, candidate agentWorkCandidate) bool {
	return proof != nil && candidate.Remote != nil && proof.CandidateID == candidate.ID && proof.Origin == *candidate.Remote && len(proof.Digest) == 64 && gitCommitID.MatchString(proof.Digest) && proof.Objects > 0 && proof.Objects <= 512 && proof.Bytes >= 0 && proof.Bytes <= workRemoteObjectBytes
}

// 本机与远端共用同一对象链校验和路径规则；远端从本次已复算的内存对象读取，不访问源宿主活动目录。
func (a *App) workCheckObjectReader(ctx context.Context, target workCandidateTarget, candidate agentWorkCandidate) (workGitReader, func(string) bool, string, error) {
	boundaries, projects, err := workHostProjectBoundaries(ctx, a.store.db)
	if err != nil {
		return nil, nil, "", err
	}
	if candidate.Remote != nil {
		input, err := workInput(ctx, candidate)
		if err != nil {
			return nil, nil, "", err
		}
		return input.bundle.reader(), validWorkReviewPathOrRoot, boundaries, nil
	}
	workspace, err := a.store.resolveDelegationWorkspace(ctx, target.Project, target.Item.Workspace)
	if err != nil {
		return nil, nil, "", err
	}
	mappings := localSessionProjects(projects)
	allowed := func(path string) bool {
		return workspaceGitPath(workspace.Directory, path, func(absolute string) bool {
			return !a.store.protectedServicePath(absolute) && matchLocalSessionProject(absolute, mappings).ID == target.Project.ID
		})
	}
	return func(ctx context.Context, limit int, args ...string) ([]byte, error) {
		return readWorkspaceGit(ctx, workspace.Directory, limit, args...)
	}, allowed, boundaries, nil
}
