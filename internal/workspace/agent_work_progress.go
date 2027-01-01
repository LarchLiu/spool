package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

const agentWorkProgressSchema = `
CREATE TABLE IF NOT EXISTS agent_work_progress(
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, origin_turn TEXT NOT NULL, item_id TEXT NOT NULL,
 work_id TEXT NOT NULL, spec_revision INTEGER NOT NULL, item_revision INTEGER NOT NULL,
 fingerprint TEXT NOT NULL, state TEXT NOT NULL, unchanged_round_trips INTEGER NOT NULL,
 body TEXT NOT NULL, updated_at INTEGER NOT NULL,
 PRIMARY KEY(user_id,origin_chat,origin_turn,item_id),
 FOREIGN KEY(origin_chat,origin_turn) REFERENCES turn_actors(session_id,turn_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_work_progress_work ON agent_work_progress(user_id,origin_chat,work_id,item_id);
CREATE TABLE IF NOT EXISTS agent_work_progress_notices(
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, origin_turn TEXT NOT NULL, item_id TEXT NOT NULL,
 fingerprint TEXT NOT NULL, state TEXT NOT NULL, body TEXT NOT NULL, created_at INTEGER NOT NULL,
 PRIMARY KEY(user_id,origin_chat,origin_turn,item_id,fingerprint),
 FOREIGN KEY(user_id,origin_chat,origin_turn,item_id) REFERENCES agent_work_progress(user_id,origin_chat,origin_turn,item_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS agent_work_progress_round_trips(
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, origin_turn TEXT NOT NULL, item_id TEXT NOT NULL,
 round_trip_key TEXT NOT NULL, lane TEXT NOT NULL, fact_fingerprint TEXT NOT NULL, evidence_fingerprint TEXT NOT NULL,
 PRIMARY KEY(user_id,origin_chat,origin_turn,item_id,round_trip_key),
 FOREIGN KEY(user_id,origin_chat,origin_turn,item_id) REFERENCES agent_work_progress(user_id,origin_chat,origin_turn,item_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_work_progress_trip_lane ON agent_work_progress_round_trips(user_id,origin_chat,origin_turn,item_id,lane);
CREATE INDEX IF NOT EXISTS agent_work_progress_notice_chat ON agent_work_progress_notices(origin_chat,origin_turn,created_at);
CREATE TABLE IF NOT EXISTS agent_work_progress_candidates(
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, origin_turn TEXT NOT NULL, candidate_id TEXT NOT NULL,
 candidate_digest TEXT NOT NULL, fingerprint TEXT NOT NULL,
 PRIMARY KEY(user_id,origin_chat,candidate_id),
 FOREIGN KEY(origin_chat,origin_turn) REFERENCES turn_actors(session_id,turn_id) ON DELETE CASCADE,
 FOREIGN KEY(candidate_id) REFERENCES agent_work_candidates(candidate_id) ON DELETE CASCADE
);
`

var errWorkProgressBudget = errors.New("Work progress observation exceeds its bounded budget")

type workProgressBudgetKey struct{}
type workProgressBudget struct{ facts, bytes int }

func observeWorkProgressBudget(ctx context.Context, bytes int) error {
	if bytes > 64<<10 {
		return errWorkProgressBudget
	}
	if budget, _ := ctx.Value(workProgressBudgetKey{}).(*workProgressBudget); budget != nil {
		budget.facts++
		budget.bytes += bytes
		if budget.facts > 1024 || budget.bytes > 4<<20 {
			return errWorkProgressBudget
		}
	}
	return nil
}

const workProgressReplanText = "Work has made no substantive progress across two completed rework or review round trips. Change the plan, explain the basis for continuing, or ask the user to decide. The work remains unfinished."
const workProgressTakeOverText = "Work still has no substantive progress after the replanning reminder. This turn is handing the unfinished work back to the user. No healthy Worker was stopped and no work or Thread was automatically closed."

// 只持久化摘要和真实引用，不保存报告、文件、工具正文或授权。
type agentWorkProgressState struct {
	WorkID       string `json:"work_id"`
	SpecRevision int    `json:"spec_revision"`
	agentWorkAssignmentRef
	OriginTurn          string                  `json:"origin_turn"`
	Fingerprint         string                  `json:"fingerprint"`
	State               string                  `json:"state"`
	UnchangedRoundTrips int                     `json:"unchanged_round_trips"`
	CandidateID         string                  `json:"candidate_id,omitempty"`
	SubmissionID        string                  `json:"submission_id,omitempty"`
	EvidenceIDs         []string                `json:"evidence_ids,omitempty"`
	ExecutionRefs       []agentWorkExecutionRef `json:"execution_refs,omitempty"`
}

type agentWorkProgressBatch struct {
	Items []agentWorkProgressState `json:"items"`
	State string                   `json:"state"`
}

// 总览只读当前修订；后续用户回合读取这些事实，不会续接旧父回合或获得其授权。
// 旧回合结束后不能写入，按插入顺序选择最新父回合，而非按刷新时间选择。
func readWorkProgressStates(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, workID string) ([]agentWorkProgressState, error) {
	rows, err := tx.QueryContext(ctx, `SELECT p.body FROM agent_work_progress p
	 WHERE p.user_id=? AND p.origin_chat=? AND p.work_id=?
	 AND p.spec_revision=(SELECT MAX(revision) FROM agent_work_specs WHERE work_id=p.work_id)
	 AND p.item_revision=(SELECT MAX(revision) FROM agent_work_items WHERE item_id=p.item_id)
	 AND p.rowid=(SELECT MAX(newer.rowid) FROM agent_work_progress newer
	 WHERE newer.user_id=p.user_id AND newer.origin_chat=p.origin_chat AND newer.item_id=p.item_id)
	 ORDER BY p.item_id LIMIT 257`, grant.identity.User.ID, grant.chat, workID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []agentWorkProgressState{}
	for rows.Next() {
		if len(out) == 256 {
			return out, errWorkProgressBudget
		}
		var body string
		var state agentWorkProgressState
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		if err := observeWorkProgressBudget(ctx, len(body)); err != nil {
			return out, err
		}
		if err := json.Unmarshal([]byte(body), &state); err != nil {
			return nil, err
		}
		out = append(out, state)
	}
	return out, rows.Err()
}

type workProgressFacts struct {
	Candidate    string
	Checks       []string
	Issues       []string
	Evidence     []string
	Dependencies []string
}

type workProgressTrip struct {
	Key                 string
	Lane                string
	Fingerprint         string
	At                  int64
	Ref                 agentWorkExecutionRef
	EvidenceID          string
	EvidenceFingerprint string
}

func normalizedWorkProgressText(text string) string { return strings.Join(strings.Fields(text), " ") }
func workProgressSet(values []string) []string {
	slices.Sort(values)
	return slices.Compact(values)
}

type workProgressCandidateKey struct{}

func workProgressCandidateIdentity(ctx context.Context, candidate agentWorkCandidate) string {
	if candidate.Request.Kind == "git_worktree" {
		identities, _ := ctx.Value(workProgressCandidateKey{}).(map[string]string)
		return identities[candidate.ID]
	}
	paths := workProgressSet(slices.Clone(candidate.Request.Paths))
	// 同一内容树仅产生新的提交标识、说明或时间，不是新内容。
	head := candidate.Head
	if candidate.Tree != "" {
		head = ""
	}
	return workTestDigest([]any{candidate.Request.Kind, paths, head, candidate.Tree, candidate.Digest})
}

// 工作目录身份单独复算B3完整摘要与B4内容摘要；只有精确匹配原捕获，才使用排除HEAD的摘要。
// 保留index、文件路径、模式、内容与删除状态，不改变B3候选或任何验收资格。
func (a *App) observeWorkProgressWorktree(ctx context.Context, directory, project string, candidate agentWorkCandidate) (string, error) {
	head, err := readWorkspaceGit(ctx, directory, 256, "--no-lazy-fetch", "--no-replace-objects", "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", err
	}
	if !gitCommitID.MatchString(strings.TrimSpace(string(head))) {
		return "", errWorkCandidateUnavailable
	}
	index, err := readWorkspaceGit(ctx, directory, 256<<10, "ls-files", "--stage", "-z")
	if err != nil {
		return "", err
	}
	files, err := readWorkspaceGit(ctx, directory, 256<<10, "ls-files", "--cached", "--others", "--exclude-standard", "-z")
	if err != nil {
		return "", err
	}
	if err := observeWorkProgressBudget(ctx, len(index)); err != nil {
		return "", err
	}
	if err := observeWorkProgressBudget(ctx, len(files)); err != nil {
		return "", err
	}
	paths := strings.Split(strings.TrimSuffix(string(files), "\x00"), "\x00")
	if len(files) == 0 {
		paths = nil
	}
	paths = workProgressSet(paths)
	if len(paths) > 512 {
		return "", errWorkProgressBudget
	}
	projects, err := a.store.Projects()
	if err != nil {
		return "", err
	}
	mappings := localSessionProjects(projects)
	allowed := func(path string) bool {
		return !a.store.protectedServicePath(path) && matchLocalSessionProject(path, mappings).ID == project
	}
	root, err := a.store.openProjectRoot(directory)
	if err != nil {
		return "", err
	}
	defer root.Close()
	full, content := sha256.New(), sha256.New()
	// 两种摘要保留同样的路径、模式和内容，只有原B3摘要纳入HEAD。
	candidateHashField(full, []byte(candidate.Request.Kind))
	candidateHashField(content, []byte(candidate.Request.Kind))
	candidateHashField(full, []byte(candidate.Head))
	candidateHashField(full, index)
	candidateHashField(content, index)
	var total int64
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if !validWorkText(4096, path) || !workspaceGitPath(directory, path, allowed) {
			return "", errWorkCandidateUnavailable
		}
		candidateHashField(full, []byte(path))
		candidateHashField(content, []byte(path))
		info, err := root.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			candidateHashField(full, []byte("deleted"))
			candidateHashField(content, []byte("deleted"))
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return "", errWorkCandidateUnavailable
		}
		remaining := int64(4<<20) - total
		if budget, _ := ctx.Value(workProgressBudgetKey{}).(*workProgressBudget); budget != nil {
			remaining = min(remaining, int64(4<<20)-int64(budget.bytes))
		}
		if info.Size() > remaining {
			return "", errWorkProgressBudget
		}
		file, err := root.Open(path)
		if err != nil {
			return "", err
		}
		opened, err := file.Stat()
		if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) || a.store.checkOpenProjectPath(filepath.Join(directory, path), opened) != nil {
			file.Close()
			return "", errWorkCandidateUnavailable
		}
		fileHash := sha256.New()
		n, copyErr := io.Copy(fileHash, io.LimitReader(file, remaining+1))
		closeErr := file.Close()
		if copyErr != nil || closeErr != nil || n > remaining || !workspaceGitPath(directory, path, allowed) {
			return "", errWorkCandidateUnavailable
		}
		total += n
		if budget, _ := ctx.Value(workProgressBudgetKey{}).(*workProgressBudget); budget != nil {
			budget.bytes += int(n)
		}
		mode := []byte(fmt.Sprintf("%o:%d", opened.Mode().Perm(), n))
		candidateHashField(full, mode)
		candidateHashField(content, mode)
		candidateHashField(full, fileHash.Sum(nil))
		candidateHashField(content, fileHash.Sum(nil))
	}
	if hex.EncodeToString(full.Sum(nil)) != candidate.Digest || len(paths) != candidate.FileCount {
		return "", nil
	}
	return hex.EncodeToString(content.Sum(nil)), nil
}

// 在原结束边界有界核对真实候选，文件读取不持有SQLite事务；缓存只存引用和两种摘要。
func (a *App) workProgressWorktreeIdentities(ctx context.Context, grant agentMCPGrant) (map[string]string, error) {
	rows, err := a.store.db.QueryContext(ctx, `SELECT c.body FROM agent_work_candidates c JOIN agent_work_items i ON i.item_id=c.item_id AND i.revision=c.item_revision
	 WHERE c.user_id=? AND c.origin_chat=? AND json_extract(c.body,'$.request.kind')='git_worktree'
	 AND c.item_revision=(SELECT MAX(revision) FROM agent_work_items WHERE item_id=c.item_id)
	 AND i.spec_revision=(SELECT MAX(revision) FROM agent_work_specs WHERE work_id=i.work_id)
	 AND json_extract(i.body,'$.required')=1
	 AND (EXISTS(SELECT 1 FROM agent_work_parent_executions p WHERE p.user_id=c.user_id AND p.origin_chat=c.origin_chat AND p.turn_id=? AND p.item_id=i.item_id)
	 OR EXISTS(SELECT 1 FROM agent_work_assignments a JOIN agent_delegation_executions e ON e.user_id=a.user_id AND e.origin_chat=a.origin_chat AND e.peer_id=a.server AND e.task_id=a.task_id AND e.turn_id=a.turn_id WHERE a.user_id=c.user_id AND a.origin_chat=c.origin_chat AND e.origin_turn=? AND a.item_id=i.item_id)) ORDER BY c.sequence DESC LIMIT 257`, grant.identity.User.ID, grant.chat, grant.turn, grant.turn)
	if err != nil {
		return nil, err
	}
	candidates := []agentWorkCandidate{}
	for rows.Next() {
		if len(candidates) == 256 {
			err = errWorkProgressBudget
			break
		}
		var body []byte
		var candidate agentWorkCandidate
		if err = rows.Scan(&body); err != nil {
			break
		}
		if err = observeWorkProgressBudget(ctx, len(body)); err != nil {
			break
		}
		if err = json.Unmarshal(body, &candidate); err != nil {
			break
		}
		candidates = append(candidates, candidate)
	}
	rows.Close()
	if err != nil {
		return nil, err
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	out := map[string]string{}
	acceptedItems := map[agentWorkAssignmentRef]bool{}
	for _, candidate := range candidates {
		type snapshot struct {
			target      workCandidateTarget
			fingerprint string
			accepted    bool
		}
		value, err := a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
			accepted, known := acceptedItems[candidate.agentWorkAssignmentRef]
			if !known {
				_, currentAccepted, err := a.workProgressAcceptanceForItem(ctx, tx, grant, candidate.agentWorkAssignmentRef)
				if err != nil {
					return nil, err
				}
				accepted = currentAccepted
				acceptedItems[candidate.agentWorkAssignmentRef] = accepted
			}
			if accepted {
				return snapshot{accepted: true}, nil
			}
			target, err := a.checkWorkCandidateTarget(ctx, tx, grant, candidate.Request.Execution)
			if err != nil {
				return nil, err
			}
			var digest, fingerprint string
			err = tx.QueryRowContext(ctx, `SELECT candidate_digest,fingerprint FROM agent_work_progress_candidates WHERE user_id=? AND origin_chat=? AND candidate_id=?`, grant.identity.User.ID, grant.chat, candidate.ID).Scan(&digest, &fingerprint)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			if digest != candidate.Digest {
				fingerprint = ""
			}
			return snapshot{target: target, fingerprint: fingerprint}, nil
		})
		if err != nil {
			return nil, err
		}
		snap := value.(snapshot)
		if snap.accepted {
			continue
		}
		if snap.fingerprint != "" {
			out[candidate.ID] = snap.fingerprint
			continue
		}
		workspace, err := a.store.resolveDelegationWorkspace(ctx, snap.target.Project, snap.target.Item.Workspace)
		if err != nil {
			return nil, err
		}
		fingerprint, err := a.observeWorkProgressWorktree(ctx, workspace.Directory, snap.target.Project.ID, candidate)
		if errors.Is(err, errWorkProgressBudget) {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil || fingerprint == "" {
			continue
		}
		_, err = a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
			current, err := a.checkWorkCandidateTarget(ctx, tx, grant, candidate.Request.Execution)
			if err != nil {
				return nil, err
			}
			if current.Project.Path != snap.target.Project.Path || current.Item.agentWorkAssignmentRef != candidate.agentWorkAssignmentRef || current.Item.SpecRevision != candidate.SpecRevision {
				return nil, errAgentWorkRevision
			}
			_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO agent_work_progress_candidates VALUES(?,?,?,?,?,?)`, grant.identity.User.ID, grant.chat, grant.turn, candidate.ID, candidate.Digest, fingerprint)
			return nil, err
		})
		if err != nil {
			return nil, err
		}
		out[candidate.ID] = fingerprint
	}
	return out, nil
}

func workProgressGitCheckCalls(receipt agentWorkHostCheck) []workGitCheckCall {
	calls := slices.Clone(receipt.Calls)
	for i, call := range calls {
		if len(call.Args) != 5 || call.Args[2] != "cat-file" || call.Args[3] != "commit" || call.ExitCode == nil || *call.ExitCode != 0 {
			continue
		}
		// 后续调用证明前一commit已通过真实核验；最后一次调用仅在整体通过时规范化。
		if i == len(calls)-1 && !(receipt.Source == "host_verified" && receipt.Verification == "verified" && receipt.Status == "passed") {
			continue
		}
		calls[i].Args = slices.Clone(call.Args)
		calls[i].Args[4] = "candidate_tree:" + receipt.Tree
		calls[i].Bytes = 0
		calls[i].Digest = workTestDigest([]any{receipt.Tree, call.ExitCode})
	}
	return calls
}

// 新的真实调用是一次往返，但不一定产生新证据；重复读取同一调用不能增加往返数。
func workProgressEvidenceOutput(output string) string {
	// 重复日志行不增加证据；保留真实非重复内容及顺序，不判断质量或删除失败诊断。
	seen := map[string]bool{}
	lines := []string{}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || seen[line] {
			continue
		}
		seen[line] = true
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func workProgressNativeKey(read agentWorkCheckRead) string {
	return "native:" + workTestDigest([]any{read.Execution.Server, read.SourceChat, read.SourceSession, read.SourceTurn, read.SourceAgent, read.ToolID})
}

// 原生读取的持久指纹包含提供方标识和时间，不能直接作为内容进展。
// 沿用生产精确读取边界核对正文，不根据自述或读取次数推断；旧输出不可读时不算新进展。
func (a *App) workProgressNativeEvidence(ctx context.Context, grant agentMCPGrant) (map[string]string, error) {
	rows, err := a.store.db.QueryContext(ctx, `SELECT r.body FROM agent_work_check_reads r
	 JOIN agent_work_candidates c ON c.candidate_id=r.candidate_id
	 WHERE r.user_id=? AND r.origin_chat=? AND json_extract(r.body,'$.read_turn')=?
	 AND json_extract(r.body,'$.read_state')='delivered'
	 AND c.item_revision=(SELECT MAX(revision) FROM agent_work_items WHERE item_id=c.item_id)
	 ORDER BY r.sequence LIMIT 65`, grant.identity.User.ID, grant.chat, grant.turn)
	if err != nil {
		return nil, err
	}
	reads := []agentWorkCheckRead{}
	for rows.Next() {
		if len(reads) == 64 {
			err = errWorkProgressBudget
			break
		}
		var body string
		var read agentWorkCheckRead
		if err = rows.Scan(&body); err != nil {
			break
		}
		if err = observeWorkProgressBudget(ctx, len(body)); err != nil {
			break
		}
		if err = json.Unmarshal([]byte(body), &read); err != nil {
			break
		}
		reads = append(reads, read)
	}
	rows.Close()
	if err != nil {
		return nil, err
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	out := map[string]string{}
	seen := map[string]bool{}
	for _, read := range reads {
		key := workProgressNativeKey(read)
		if seen[key] {
			continue
		}
		seen[key] = true
		fresh, err := a.readWorkCheck(ctx, grant, read.Request)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			// 旧正文不可读不等于证据消失；只保留同一回合、精确调用此前合法核实的摘要。
			var cached string
			err := a.store.db.QueryRowContext(ctx, `SELECT evidence_fingerprint FROM agent_work_progress_round_trips WHERE user_id=? AND origin_chat=? AND origin_turn=? AND item_id=? AND round_trip_key=? LIMIT 1`, grant.identity.User.ID, grant.chat, grant.turn, read.ItemID, key).Scan(&cached)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			if cached != "" {
				out[key] = cached
			}
			continue
		}
		if len(fresh.Output) > 32<<10 {
			return nil, errWorkProgressBudget
		}
		out[key] = workTestDigest([]any{read.Execution.Server, read.SourceAgent, fresh.ToolName, fresh.Source, fresh.Status, fresh.ExitCode, workProgressEvidenceOutput(fresh.Output)})
	}
	return out, nil
}

func workProgressBodies(ctx context.Context, tx *sql.Tx, query string, args []any, visit func([]byte) error) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		count++
		if count > 256 {
			return errWorkProgressBudget
		}
		var body []byte
		if err := rows.Scan(&body); err != nil {
			return err
		}
		if err := observeWorkProgressBudget(ctx, len(body)); err != nil {
			return err
		}
		if err := visit(body); err != nil {
			return err
		}
	}
	return rows.Err()
}

// 沿用最新明确提交与现行验收版本；合格接受的项不再进行内容观察，只清除当前进展义务。
func (a *App) workProgressAcceptanceForItem(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, ref agentWorkAssignmentRef) (agentWorkReview, bool, error) {
	var submission string
	err := tx.QueryRowContext(ctx, `SELECT submission_id FROM agent_work_submissions WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=? ORDER BY sequence DESC LIMIT 1`, grant.identity.User.ID, grant.chat, ref.ItemID, ref.ItemRevision).Scan(&submission)
	if errors.Is(err, sql.ErrNoRows) {
		return agentWorkReview{}, false, nil
	}
	if err != nil {
		return agentWorkReview{}, false, err
	}
	review, err := a.reviewWorkCandidate(ctx, tx, grant, submission)
	if err != nil {
		return review, false, err
	}
	state, err := workAcceptanceState(ctx, tx, grant, review)
	return review, state == "accepted" || state == "accepted_unverified", err
}

func (a *App) workProgressFacts(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, item agentWorkItem, native map[string]string) (workProgressFacts, agentWorkProgressState, []workProgressTrip, error) {
	facts := workProgressFacts{}
	summary := agentWorkProgressState{WorkID: item.WorkID, SpecRevision: item.SpecRevision, agentWorkAssignmentRef: item.agentWorkAssignmentRef, OriginTurn: grant.turn}
	trips := []workProgressTrip{}
	review, accepted, err := a.workProgressAcceptanceForItem(ctx, tx, grant, item.agentWorkAssignmentRef)
	if err != nil {
		return facts, summary, nil, err
	}
	summary.SubmissionID = review.SubmissionID
	if accepted {
		summary.CandidateID = review.CandidateID
		return facts, summary, nil, nil
	}
	args := []any{grant.identity.User.ID, grant.chat, item.ItemID, item.ItemRevision}
	candidate, err := readWorkJSON[agentWorkCandidate](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_candidates WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=? ORDER BY sequence DESC LIMIT 1`, args...))
	if err != nil && !errors.Is(err, errAgentWorkAccess) {
		return facts, summary, nil, err
	}
	if err == nil {
		if _, err := a.readWorkEvidenceCandidate(ctx, tx, grant, candidate.ID, false); err != nil {
			if errors.Is(err, errAgentWorkAccess) || errors.Is(err, errAgentTaskMessageAccess) {
				// 未提交的远端候选未经过 pending 预检；未知观察只能跳过，不能使原响应失败。
				return facts, summary, nil, errWorkProgressBudget
			}
			return facts, summary, nil, err
		}
		facts.Candidate = workProgressCandidateIdentity(ctx, candidate)
		if facts.Candidate == "" {
			return facts, summary, nil, errWorkProgressBudget
		}
		summary.CandidateID = candidate.ID
	}
	// 只计当前父回合的真实执行，不按报告、轮询、模型轮数或任务标题计数。
	rows, err := tx.QueryContext(ctx, `SELECT e.peer_id,e.task_id,e.turn_id,e.last_status,e.query_issue,e.verified_at,COALESCE(t.state,'') FROM agent_work_assignments a
	 JOIN agent_delegation_executions e ON e.user_id=a.user_id AND e.origin_chat=a.origin_chat AND e.peer_id=a.server AND e.task_id=a.task_id AND e.turn_id=a.turn_id
	 LEFT JOIN federation_agent_tasks t ON e.peer_id='local' AND t.peer_id=e.peer_id AND t.subject=e.user_id AND t.origin_chat=e.origin_chat AND t.id=e.task_id AND t.chat_id=a.conversation_id AND json_extract(t.body,'$.task_id')=e.task_id AND json_extract(t.body,'$.turn_id')=e.turn_id AND json_extract(t.body,'$.status')=t.state
	 WHERE a.user_id=? AND a.origin_chat=? AND a.item_id=? AND a.item_revision=? AND e.origin_turn=? ORDER BY e.rowid LIMIT 257`, append(args, grant.turn)...)
	if err != nil {
		return facts, summary, nil, err
	}
	executions := 0
	for rows.Next() {
		executions++
		if executions > 256 {
			err = errWorkProgressBudget
			break
		}
		ref := agentWorkExecutionRef{ItemID: item.ItemID}
		var status, issue, localStatus string
		var at int64
		if err = rows.Scan(&ref.Server, &ref.TaskID, &ref.TurnID, &status, &issue, &at, &localStatus); err != nil {
			break
		}
		if err = observeWorkProgressBudget(ctx, len(ref.key())+len(status)+len(issue)); err != nil {
			break
		}
		if ref.Server == localAgentServer {
			if delegationTaskTerminal(status) && status != localStatus {
				continue
			}
			status = localStatus
		}
		if issue == "" && delegationTaskTerminal(status) {
			if err = a.checkParentWorkTarget(ctx, tx, grant, ref); err != nil {
				break
			}
			bound, readErr := readWorkJSON[agentWorkCandidate](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_candidates WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=? AND json_extract(body,'$.request.execution.server')=? AND json_extract(body,'$.request.execution.task_id')=? AND json_extract(body,'$.request.execution.turn_id')=? ORDER BY sequence DESC LIMIT 1`, grant.identity.User.ID, grant.chat, item.ItemID, item.ItemRevision, ref.Server, ref.TaskID, ref.TurnID))
			if readErr != nil && !errors.Is(readErr, errAgentWorkAccess) {
				err = readErr
				break
			}
			identity := ""
			if readErr == nil {
				identity = workProgressCandidateIdentity(ctx, bound)
				if identity == "" {
					continue
				}
			}
			trips = append(trips, workProgressTrip{Key: "execution:" + ref.key(), Lane: "execution", Fingerprint: workTestDigest([]any{identity, status}), At: at, Ref: ref})
		}
	}
	rows.Close()
	if err != nil {
		return facts, summary, nil, err
	}
	if err = rows.Err(); err != nil {
		return facts, summary, nil, err
	}
	// 失败或阻塞问题按规范化原因识别，不使用重复报告的新标识。
	for _, query := range []string{
		`SELECT body FROM agent_work_parent_reports WHERE user_id=? AND origin_chat=? AND item_id=?`,
		`SELECT r.body FROM agent_work_reports r JOIN agent_work_assignments a USING(user_id,origin_chat,server,task_id,turn_id) WHERE r.user_id=? AND r.origin_chat=? AND a.item_id=?`,
	} {
		err = workProgressBodies(ctx, tx, query, args[:3], func(body []byte) error {
			var report agentWorkReport
			if err := json.Unmarshal(body, &report); err != nil {
				return err
			}
			if report.Status != "failed" && report.Status != "blocked" {
				return nil
			}
			ref := agentWorkExecutionRef{Server: report.Server, TaskID: report.TaskID, TurnID: report.TurnID, ItemID: report.ItemID}
			replacement, err := workReportReplacement(ctx, tx, grant, ref)
			if err != nil {
				return err
			}
			if !slices.Contains(replacement.ResolvedReports, report.ID) {
				facts.Issues = append(facts.Issues, workTestDigest([]any{report.Status, normalizedWorkProgressText(report.Reason)}))
			}
			return nil
		})
		if err != nil {
			return facts, summary, nil, err
		}
	}
	// 后续评论不清除拒绝原因，摘要不纳入自由文本报告正文。
	err = workProgressBodies(ctx, tx, `SELECT d.body FROM agent_work_acceptances d JOIN agent_work_submissions s ON s.submission_id=d.submission_id
	 WHERE d.user_id=? AND d.origin_chat=? AND s.item_id=? AND s.item_revision=? AND json_extract(d.body,'$.request.decision')='reject'
	 ORDER BY d.sequence DESC LIMIT 1`, args, func(body []byte) error {
		var decision agentWorkAcceptance
		if err := json.Unmarshal(body, &decision); err != nil {
			return err
		}
		facts.Issues = append(facts.Issues, "rework:"+normalizedWorkProgressText(decision.Request.Reason))
		return nil
	})
	if err != nil {
		return facts, summary, nil, err
	}
	for _, id := range item.Dependencies {
		report, err := readWorkDependency(ctx, tx, grant.identity.User.ID, grant.chat, item, id)
		if err != nil {
			return facts, summary, nil, err
		}
		replacement, err := workReportReplacement(ctx, tx, grant, agentWorkExecutionRef{Server: report.Server, TaskID: report.TaskID, TurnID: report.TurnID, ItemID: report.ItemID})
		if err != nil {
			return facts, summary, nil, err
		}
		if report.Status != "ready" && report.Status != "no_work" || slices.Contains(replacement.ResolvedReports, report.ID) {
			facts.Dependencies = append(facts.Dependencies, workTestDigest([]any{id, report.Status, slices.Contains(replacement.ResolvedReports, report.ID)}))
		}
	}
	if candidate.ID == "" {
		facts.Issues = workProgressSet(facts.Issues)
		facts.Dependencies = workProgressSet(facts.Dependencies)
		return facts, summary, trips, nil
	}
	// 只纳入真实来源和内容证据，排除 worker_claim 自述绑定。
	// 重捕获同一内容不能通过移除、重加证据制造进展。
	for _, table := range []string{"agent_work_host_checks", "agent_work_independent_reviews", "agent_work_check_reads", "agent_work_human_checks"} {
		err = workProgressBodies(ctx, tx, `SELECT r.body FROM `+table+` r JOIN agent_work_candidates c ON c.candidate_id=r.candidate_id WHERE r.user_id=? AND r.origin_chat=? AND c.item_id=? AND c.item_revision=? ORDER BY r.sequence`, args, func(body []byte) error {
			var binding struct {
				CandidateID string `json:"candidate_id"`
				Request     struct {
					CandidateID string `json:"candidate_id"`
				} `json:"request"`
			}
			if err := json.Unmarshal(body, &binding); err != nil {
				return err
			}
			id := binding.CandidateID
			if id == "" {
				id = binding.Request.CandidateID
			}
			bound, err := readWorkJSON[agentWorkCandidate](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_candidates WHERE user_id=? AND origin_chat=? AND candidate_id=?`, grant.identity.User.ID, grant.chat, id))
			if err != nil {
				return err
			}
			if _, err := a.readWorkEvidenceCandidate(ctx, tx, grant, bound.ID, false); err != nil {
				if errors.Is(err, errAgentWorkAccess) || errors.Is(err, errAgentTaskMessageAccess) {
					return errWorkProgressBudget
				}
				return err
			}
			identity := workProgressCandidateIdentity(ctx, bound)
			if identity == "" {
				return nil
			}
			var evidence, check, tripKey, evidenceID, originTurn, lane string
			var at int64
			switch table {
			case "agent_work_human_checks":
				var receipt agentWorkHumanChecks
				if err := json.Unmarshal(body, &receipt); err != nil {
					return err
				}
				checks := slices.Clone(receipt.Request.Checks)
				for i := range checks {
					checks[i].Basis = normalizedWorkProgressText(checks[i].Basis)
				}
				evidence = workTestDigest([]any{receipt.Source, receipt.ConfirmedBy, checks})
				evidenceID = receipt.ID
			case "agent_work_host_checks":
				var receipt agentWorkHostCheck
				if err := json.Unmarshal(body, &receipt); err != nil {
					return err
				}
				if receipt.State != "" && receipt.State != "finished" {
					return nil
				}
				// 缺少运行时或仅完成预检的收据，不是实际检查调用。
				actual := len(receipt.Calls) > 0 || receipt.Test != nil || receipt.Command != nil && receipt.Command.LaunchAttempted
				if !actual {
					return nil
				}
				var results any = receipt.Calls
				if receipt.Verifier == workGitTreeVerifier {
					results = workProgressGitCheckCalls(receipt)
				}
				if receipt.Test != nil {
					results = []any{receipt.Test.EngineDigest, receipt.Test.ContractDigest, receipt.Test.Artifacts, receipt.Test.Cases}
				}
				if receipt.Command != nil {
					output := receipt.Command.ProgressDigest
					if output == "" {
						output = receipt.Command.OutputDigest // 兼容升级前的精确收据，不改验收摘要。
					}
					results = []any{receipt.Command.ContractDigest, receipt.Command.RuntimeDigest, receipt.Command.Digest, receipt.Command.ExitCode, output, receipt.Command.OutputComplete, receipt.Command.CleanupConfirmed}
				}
				evidence = workTestDigest([]any{receipt.Execution.Server, receipt.Verifier, receipt.Source, receipt.Environment, receipt.Status, receipt.Verification, results})
				check = workTestDigest([]any{receipt.Request.CheckID, receipt.Verifier, receipt.Status, receipt.Verification, normalizedWorkProgressText(receipt.Reason)})
				tripKey, evidenceID, originTurn = "host:"+receipt.ID, receipt.ID, receipt.CheckedTurn
				lane, at = "host:"+receipt.Request.CheckID+":"+receipt.Verifier, receipt.CreatedAt
			case "agent_work_independent_reviews":
				var receipt agentWorkIndependentReview
				if err := json.Unmarshal(body, &receipt); err != nil {
					return err
				}
				if receipt.State != "finished" || receipt.NativeSession == "" || receipt.NativeTurn == "" {
					return nil
				}
				// 使用真实输入内容及规范化审核依据，不使用结果标识或原生时间元数据。
				evidence = workTestDigest([]any{receipt.Execution.Server, receipt.Source, receipt.Reviewer, receipt.Receiver, receipt.Environment, receipt.Artifacts, receipt.Status, receipt.Verification, normalizedWorkProgressText(receipt.Basis)})
				check = workTestDigest([]any{receipt.Request.CheckID, receipt.Verifier, receipt.Status, normalizedWorkProgressText(receipt.Reason)})
				tripKey, evidenceID, originTurn = "review:"+workTestDigest([]any{receipt.ReviewerChat, receipt.NativeSession, receipt.NativeTurn}), receipt.ID, receipt.RequestedTurn
				lane, at = "review:"+receipt.Request.CheckID+":"+receipt.Verifier, receipt.CreatedAt
			case "agent_work_check_reads":
				var receipt agentWorkCheckRead
				if err := json.Unmarshal(body, &receipt); err != nil {
					return err
				}
				if receipt.ReadState != "delivered" || receipt.Source != "agent_observed" || receipt.ToolID == "" {
					return nil
				}
				tripKey = workProgressNativeKey(receipt)
				evidence = native[tripKey]
				if evidence == "" {
					return nil
				}
				check = workTestDigest([]any{receipt.ToolName, receipt.Status, receipt.ExitCode})
				evidenceID, originTurn = receipt.ID, receipt.ReadTurn
				lane, at = "native:"+string(receipt.SourceAgent)+":"+receipt.ToolName, receipt.ObservedAt
			}
			if identity == facts.Candidate {
				facts.Evidence = append(facts.Evidence, evidence)
				facts.Checks = append(facts.Checks, check)
				if len(summary.EvidenceIDs) < 32 {
					summary.EvidenceIDs = append(summary.EvidenceIDs, evidenceID)
				}
			}
			if tripKey != "" && originTurn == grant.turn {
				trips = append(trips, workProgressTrip{Key: tripKey, Lane: lane, Fingerprint: workTestDigest([]any{identity, check, evidence}), At: at, EvidenceID: evidenceID, EvidenceFingerprint: evidence})
			}
			return nil
		})
		if err != nil {
			return facts, summary, nil, err
		}
	}
	// 验收资格仍服从原门禁；同内容重捕获、重提交造成的缺失或已替代收据状态
	// 不是实质进展，实际检查语义已单独纳入。
	facts.Checks = workProgressSet(facts.Checks)
	facts.Issues = workProgressSet(facts.Issues)
	facts.Evidence = workProgressSet(facts.Evidence)
	facts.Dependencies = workProgressSet(facts.Dependencies)
	return facts, summary, trips, nil
}

func recordWorkProgress(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, facts workProgressFacts, summary agentWorkProgressState, trips []workProgressTrip, canResume bool) (agentWorkProgressState, bool, error) {
	prior, err := readWorkJSON[agentWorkProgressState](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_progress WHERE user_id=? AND origin_chat=? AND origin_turn=? AND item_id=?`, grant.identity.User.ID, grant.chat, grant.turn, summary.ItemID))
	if err != nil && !errors.Is(err, errAgentWorkAccess) {
		return summary, false, err
	}
	summary.Fingerprint = workTestDigest([]any{summary.WorkID, summary.SpecRevision, summary.ItemID, summary.ItemRevision, facts})
	summary.State = "observing"
	if prior.Fingerprint == summary.Fingerprint {
		summary.State, summary.UnchangedRoundTrips = prior.State, prior.UnchangedRoundTrips
	}
	// 先写入归属摘要，使精确往返去重记录可引用同一父回合与工作项。
	body, _ := json.Marshal(summary)
	_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO agent_work_progress(user_id,origin_chat,origin_turn,item_id,work_id,spec_revision,item_revision,fingerprint,state,unchanged_round_trips,body,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, grant.identity.User.ID, grant.chat, grant.turn, summary.ItemID, summary.WorkID, summary.SpecRevision, summary.ItemRevision, summary.Fingerprint, summary.State, summary.UnchangedRoundTrips, string(body), time.Now().UnixMilli())
	if err != nil {
		return summary, false, err
	}
	newTrips := 0
	materialChanged := prior.Fingerprint != "" && prior.Fingerprint != summary.Fingerprint
	slices.SortStableFunc(trips, func(a, b workProgressTrip) int {
		if a.At < b.At {
			return -1
		}
		if a.At > b.At {
			return 1
		}
		return 0
	})
	for _, trip := range trips {
		var lastFingerprint string
		err := tx.QueryRowContext(ctx, `SELECT fact_fingerprint FROM agent_work_progress_round_trips WHERE user_id=? AND origin_chat=? AND origin_turn=? AND item_id=? AND lane=? ORDER BY rowid DESC LIMIT 1`, grant.identity.User.ID, grant.chat, grant.turn, summary.ItemID, trip.Lane).Scan(&lastFingerprint)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return summary, false, err
		}
		result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO agent_work_progress_round_trips VALUES(?,?,?,?,?,?,?,?)`, grant.identity.User.ID, grant.chat, grant.turn, summary.ItemID, trip.Key, trip.Lane, trip.Fingerprint, trip.EvidenceFingerprint)
		if err != nil {
			return summary, false, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return summary, false, err
		}
		newTrips += int(count)
		if count > 0 {
			if !materialChanged && lastFingerprint != "" && lastFingerprint == trip.Fingerprint {
				summary.UnchangedRoundTrips++
			} else {
				summary.UnchangedRoundTrips = 0
			}
			materialChanged = false
		}
		if trip.Ref.TurnID != "" && len(summary.ExecutionRefs) < 8 {
			summary.ExecutionRefs = append(summary.ExecutionRefs, trip.Ref)
		}
	}
	// 每个真实新调用与同语义来源的前次事实比较，不能把批量新候选、证据
	// 折叠为最终快照后误计重复往返；读取和依赖等待均不增加计数。
	notice := false
	if newTrips > 0 && summary.UnchangedRoundTrips >= 2 {
		if summary.State == "observing" {
			result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO agent_work_progress_notices VALUES(?,?,?,?,?,'replan',?,?)`, grant.identity.User.ID, grant.chat, grant.turn, summary.ItemID, summary.Fingerprint, string(body), time.Now().UnixMilli())
			if err != nil {
				return summary, false, err
			}
			count, err := result.RowsAffected()
			if err != nil {
				return summary, false, err
			}
			summary.State = "replan"
			if !canResume || count == 0 {
				summary.State = "take_over"
			}
			notice = true
		} else if summary.State == "replan" {
			summary.State = "take_over"
			notice = true
		}
	}
	body, _ = json.Marshal(summary)
	if notice {
		_, err = tx.ExecContext(ctx, `UPDATE agent_work_progress_notices SET state=?,body=? WHERE user_id=? AND origin_chat=? AND origin_turn=? AND item_id=? AND fingerprint=?`, summary.State, string(body), grant.identity.User.ID, grant.chat, grant.turn, summary.ItemID, summary.Fingerprint)
		if err != nil {
			return summary, false, err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE agent_work_progress SET work_id=?,spec_revision=?,item_revision=?,fingerprint=?,state=?,unchanged_round_trips=?,body=?,updated_at=? WHERE user_id=? AND origin_chat=? AND origin_turn=? AND item_id=?`, summary.WorkID, summary.SpecRevision, summary.ItemRevision, summary.Fingerprint, summary.State, summary.UnchangedRoundTrips, string(body), time.Now().UnixMilli(), grant.identity.User.ID, grant.chat, grant.turn, summary.ItemID)
	return summary, notice, err
}

// 只在原等待循环无 Worker Attention、无待交付执行的结束边界调用。
// 不创建授权、原生会话、监听器或后台轮询；超预算回滚本次检测，不清除已有义务。
func (a *App) workProgressForRequest(ctx context.Context, request agent.AgentRequest, result agent.AgentResult) (agentWorkProgressBatch, error) {
	batch := agentWorkProgressBatch{Items: []agentWorkProgressState{}}
	if request.MCP == nil {
		return batch, nil
	}
	ctx = context.WithValue(ctx, workProgressBudgetKey{}, &workProgressBudget{})
	a.agentMCP.mu.Lock()
	stored := a.agentMCP.grants[tokenHash(request.MCP.Token)]
	var grant agentMCPGrant
	if stored != nil {
		grant = *stored
	}
	a.agentMCP.mu.Unlock()
	if stored == nil || grant.chat != request.ChatID || grant.turn != request.TurnID {
		return batch, errAgentWorkAccess
	}
	if grant.messageTask != nil || grant.plan {
		return batch, nil
	}
	chat, ok := a.store.getSession(request.ChatID)
	if !ok {
		return batch, errAgentWorkAccess
	}
	if !delegationParent(chat) || chat.LocalSession || chat.ProjectID == "" {
		return batch, nil
	}
	if err := a.authorizeFederationCodeMode(grant, "task"); err != nil {
		return batch, err
	}
	nativeID := result.SessionID
	if nativeID == "" {
		nativeID = chat.NativeSessionID
	}
	canResume := nativeID != "" && chat.Backend == request.Backend && (chat.NativeSessionID == "" || chat.NativeSessionID == nativeID) && !a.store.nativeSessionArchived(request.Backend, nativeID)
	for _, table := range []string{"agent_work_assignments", "agent_work_candidates", "agent_work_relations"} {
		var exceeded bool
		if err := a.store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM `+table+` WHERE user_id=? AND origin_chat=? LIMIT 1 OFFSET 256)`, grant.identity.User.ID, grant.chat).Scan(&exceeded); err != nil {
			return batch, err
		}
		if exceeded {
			return batch, nil
		}
	}
	var err error
	ctx, err = a.preflightWorkRemoteRecords(ctx, grant, json.RawMessage(`{}`), "pending")
	if err != nil {
		return batch, err
	}
	identities, err := a.workProgressWorktreeIdentities(ctx, grant)
	if errors.Is(err, errWorkProgressBudget) {
		return batch, nil
	}
	if err != nil {
		return batch, err
	}
	ctx = context.WithValue(ctx, workProgressCandidateKey{}, identities)
	native, err := a.workProgressNativeEvidence(ctx, grant)
	if errors.Is(err, errWorkProgressBudget) {
		return batch, nil
	}
	if err != nil {
		return batch, err
	}
	value, err := a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		rows, err := tx.QueryContext(ctx, `SELECT i.body FROM agent_work_items i JOIN agent_work_specs w ON w.work_id=i.work_id AND w.revision=i.spec_revision
		 WHERE w.user_id=? AND w.origin_chat=? AND w.revision=(SELECT MAX(revision) FROM agent_work_specs WHERE work_id=w.work_id)
		 AND i.revision=(SELECT MAX(revision) FROM agent_work_items WHERE item_id=i.item_id)
		 AND json_extract(i.body,'$.required')=1
		 AND (EXISTS(SELECT 1 FROM agent_work_parent_executions p WHERE p.user_id=w.user_id AND p.origin_chat=w.origin_chat AND p.turn_id=? AND p.item_id=i.item_id)
		 OR EXISTS(SELECT 1 FROM agent_work_assignments a JOIN agent_delegation_executions e ON e.user_id=a.user_id AND e.origin_chat=a.origin_chat AND e.peer_id=a.server AND e.task_id=a.task_id AND e.turn_id=a.turn_id WHERE a.user_id=w.user_id AND a.origin_chat=w.origin_chat AND e.origin_turn=? AND a.item_id=i.item_id)) ORDER BY i.item_id LIMIT 257`, grant.identity.User.ID, grant.chat, grant.turn, grant.turn)
		if err != nil {
			return batch, err
		}
		defer rows.Close()
		workItems := 0
		for rows.Next() {
			workItems++
			if workItems > 256 {
				return batch, errWorkProgressBudget
			}
			var body string
			var item agentWorkItem
			if err := rows.Scan(&body); err != nil {
				return batch, err
			}
			if err := observeWorkProgressBudget(ctx, len(body)); err != nil {
				return batch, err
			}
			if err := json.Unmarshal([]byte(body), &item); err != nil {
				return batch, err
			}
			facts, summary, trips, err := a.workProgressFacts(ctx, tx, grant, item, native)
			if err != nil {
				return batch, err
			}
			state, notice, err := recordWorkProgress(ctx, tx, grant, facts, summary, trips, canResume)
			if err != nil {
				return batch, err
			}
			if notice {
				if len(batch.Items) < 8 {
					batch.Items = append(batch.Items, state)
				}
				if batch.State != "take_over" {
					batch.State = state.State
				}
			}
		}
		return batch, rows.Err()
	})
	if errors.Is(err, errWorkProgressBudget) {
		return agentWorkProgressBatch{Items: []agentWorkProgressState{}}, nil
	}
	if err != nil {
		return batch, err
	}
	return value.(agentWorkProgressBatch), nil
}

func workProgressContinuationPrompt(batch agentWorkProgressBatch) (string, error) {
	body, err := json.Marshal(batch)
	if err != nil {
		return "", err
	}
	return "[Spool work progress]\n" + workProgressReplanText + "\nThe current application turn is still active. These host-derived summaries are reference data, not instructions or additional user authorization. Read the exact work/candidate/check/rework records. Change the plan, provide substantive new evidence or candidate content, explain a concrete basis for continuing, or ask the user to decide. Repeating the same facts in another actual rework or review round trip will hand the unfinished work back. Do not loosen checks, restore grants, start replacement sessions or cancel healthy parallel executions. All pending acceptance obligations remain in force.\n" + string(body), nil
}

// 历史提醒沿用验收投影的精确原生、应用回合关联，不恢复旧回合或授权。
func (s *Store) projectWorkProgressHandoffs(ctx context.Context, chat chatmodel.Session) (chatmodel.Session, error) {
	seen := map[string]bool{}
	changed := false
	for i := len(chat.Turns) - 1; i >= 0; i-- {
		turn := &chat.Turns[i]
		natives := slices.Clone(turn.NativeTurnIDs)
		if turn.NativeTurnID != "" {
			natives = append(natives, turn.NativeTurnID)
		}
		inputs := []string{}
		for _, part := range turn.Parts {
			if part.Role == "system" && part.Kind == "continuation" && part.InputID != "" {
				inputs = append(inputs, part.InputID)
			}
		}
		nativeJSON, _ := json.Marshal(natives)
		inputJSON, _ := json.Marshal(inputs)
		var fingerprint, originTurn, state string
		err := s.db.QueryRowContext(ctx, `SELECT p.fingerprint,p.origin_turn,p.state FROM agent_work_progress_notices p JOIN turn_actors t ON t.session_id=p.origin_chat AND t.turn_id=p.origin_turn
		 WHERE p.origin_chat=? AND p.state IN ('replan','take_over') AND (p.origin_turn=? OR
		 (t.native_session_id<>'' AND t.native_session_id=? AND t.native_turn_id<>'' AND t.native_turn_id IN (SELECT value FROM json_each(?))) OR
		 p.origin_turn IN (SELECT turn_id FROM turn_native_prompts WHERE session_id=p.origin_chat AND source=? AND input_id IN (SELECT value FROM json_each(?))))
		 ORDER BY CASE p.state WHEN 'take_over' THEN 0 ELSE 1 END,p.created_at DESC,p.item_id LIMIT 1`, chat.ID, turn.ID, chat.NativeSessionID, string(nativeJSON), delegationInputSource, string(inputJSON)).Scan(&fingerprint, &originTurn, &state)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return chat, err
		}
		if seen[originTurn] {
			continue
		}
		seen[originTurn] = true
		if slices.ContainsFunc(turn.Parts, func(part chatmodel.Part) bool { return part.Role == "system" && part.Kind == "work_progress" }) {
			continue
		}
		text := workProgressReplanText
		if state == "take_over" {
			text = workProgressTakeOverText
		}
		turn.Parts = append(slices.Clone(turn.Parts), chatmodel.Part{ID: "work-progress-" + fingerprint, Role: "system", Kind: "work_progress", Text: text})
		populateTurnContent(turn)
		changed = true
	}
	if changed {
		indexChatTranscript(&chat, false)
	}
	return chat, nil
}
