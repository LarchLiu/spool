package workspace

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

const workGitTreeVerifier = "git_tree_integrity"

const agentWorkHostCheckSchema = `
CREATE TABLE IF NOT EXISTS agent_work_host_checks(
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, host_check_id TEXT NOT NULL UNIQUE,
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, candidate_id TEXT NOT NULL,
 request_id TEXT NOT NULL, body TEXT NOT NULL,
 UNIQUE(user_id,origin_chat,request_id),
 FOREIGN KEY(candidate_id) REFERENCES agent_work_candidates(candidate_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_work_host_checks_candidate ON agent_work_host_checks(user_id,origin_chat,candidate_id,sequence);
`

type agentWorkHostCheckInput struct {
	CandidateID string `json:"candidate_id"`
	RequestID   string `json:"request_id"`
	CheckID     string `json:"check_id"`
}

// 只保留固定 Git 调用与输出摘要，不复制对象正文、文件名或机器绝对路径。
type workGitCheckCall struct {
	Args     []string `json:"args"`
	ExitCode *int     `json:"exit_code,omitempty"`
	Bytes    int      `json:"bytes"`
	Digest   string   `json:"output_digest"`
}

type agentWorkHostCheck struct {
	ID           string                  `json:"host_check_id"`
	Request      agentWorkHostCheckInput `json:"request"`
	WorkID       string                  `json:"work_id"`
	SpecRevision int                     `json:"spec_revision"`
	agentWorkAssignmentRef
	Execution    agentWorkExecutionRef `json:"execution"`
	Verifier     string                `json:"verifier"`
	Head         string                `json:"head"`
	Tree         string                `json:"tree"`
	Environment  string                `json:"environment"`
	Source       string                `json:"source"`
	Verification string                `json:"verification"`
	Status       string                `json:"status"`
	Reason       string                `json:"reason,omitempty"`
	Calls        []workGitCheckCall    `json:"calls"`
	State        string                `json:"state,omitempty"`
	Test         *workJSTestReceipt    `json:"test,omitempty"`
	Command      *workCommandReceipt   `json:"command,omitempty"`
	ResultRef    string                `json:"result_ref"`
	CheckedBy    string                `json:"checked_by"`
	CheckedTurn  string                `json:"checked_turn"`
	CreatedAt    int64                 `json:"created_at"`
	RemoteInputs *workRemoteInputProof `json:"remote_inputs,omitempty"`
}

type workHostCheckTarget struct {
	Candidate   agentWorkCandidate
	Target      workCandidateTarget
	Requirement agentWorkCheckRequirement
	Authority   int64
}

func (a *App) parentWorkHostCheckCapabilities(grant agentMCPGrant) []codeModeCapability {
	id := workText(128)
	return []codeModeCapability{
		a.stopWorkCommandCapability(grant),
		workCapability("verify_check", "write", "Run a frozen host_verified check on an exact immutable local git_commit or a remote git_commit whose complete raw inputs are independently verified on this source host. Remote inputs require work-verified-inputs-v1 and separate one-time human approval to download; signatures alone cannot qualify. Persist remote_inputs proof without raw content. git_tree_integrity checks scoped object hashes only, NOT tests. isolated_js_test compares frozen examples in fresh QuickJS sandboxes. isolated_project_command runs only the frozen argv in an exact already-installed local Linux image with a verified read-only candidate export, no network or image pull, disposable outputs and no host credentials. Both execution verifiers require fresh one-time human approval; no host shell, native grants, delegation or acceptance. Missing runtime, incomplete output or unconfirmed container stop cannot qualify. Stable request_id recovers the original receipt without rerunning.",
			codeModeSchema(map[string]any{"candidate_id": id, "request_id": id, "check_id": workText(64)}, "candidate_id", "request_id", "check_id"),
			func(ctx context.Context, in agentWorkHostCheckInput) (any, error) {
				return a.verifyWorkHostCheck(ctx, grant, in)
			}),
		workCapability("host_checks", "read", "Read two persisted builtin check receipts for an exact candidate under current permission. Actual fixed invocation, environment policy, exit codes and result digests remain distinct from model claims and native read receipts. Pass next as after. Reading does not rerun Git, restore grants or accept work.",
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
					return listWorkHostChecks(ctx, tx, grant, in.CandidateID, in.After)
				})
			}),
	}
}

func listWorkHostChecks(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, candidate string, after int64) (any, error) {
	rows, err := tx.QueryContext(ctx, `SELECT sequence,body FROM agent_work_host_checks WHERE user_id=? AND origin_chat=? AND candidate_id=? AND sequence>? ORDER BY sequence LIMIT 3`, grant.identity.User.ID, grant.chat, candidate, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := struct {
		Items []agentWorkHostCheck `json:"items"`
		Next  int64                `json:"next,omitempty"`
	}{Items: []agentWorkHostCheck{}}
	var sequence int64
	for rows.Next() {
		if len(page.Items) == 2 {
			page.Next = sequence
			break
		}
		var body string
		var check agentWorkHostCheck
		if err := rows.Scan(&sequence, &body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &check); err != nil {
			return nil, err
		}
		page.Items = append(page.Items, check)
	}
	return page, rows.Err()
}

func (a *App) workHostCheckTarget(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in agentWorkHostCheckInput) (workHostCheckTarget, error) {
	var out workHostCheckTarget
	candidate, err := a.readWorkEvidenceCandidate(ctx, tx, grant, in.CandidateID, true)
	if err != nil {
		return out, err
	}
	if err := a.checkRecoveryItemMutation(ctx, tx, grant, candidate.agentWorkAssignmentRef); err != nil {
		return out, err
	}
	target, err := a.checkWorkCandidateTarget(ctx, tx, grant, candidate.Request.Execution)
	if err != nil {
		return out, err
	}
	spec, err := readWorkSpec(ctx, tx, grant, candidate.WorkID, candidate.SpecRevision)
	if err != nil {
		return out, err
	}
	if candidate.Remote != nil {
		if _, err := workInput(ctx, candidate); err != nil {
			return out, err
		}
		candidate.IdentityVerified = true
	}
	for _, requirement := range spec.RequiredChecks {
		if requirement.ID != in.CheckID || !slices.Contains(requirement.Sources, "host_verified") || candidate.Request.Kind != "git_commit" || !candidate.Immutable || !candidate.IdentityVerified {
			continue
		}
		switch requirement.Verifier {
		case workGitTreeVerifier:
		case workJSTestVerifier, workCommandVerifier:
			if err := validateWorkChecks([]agentWorkCheckRequirement{requirement}); err != nil {
				return out, err
			}
			out.Authority, err = a.workCheckAuthority(ctx, tx, grant, &target, candidate)
			if err != nil {
				return out, err
			}
		default:
			continue
		}
		out.Candidate, out.Target, out.Requirement = candidate, target, requirement
		return out, nil
	}
	return out, errors.New("The exact immutable candidate needs an explicit builtin verifier allowing host_verified; labels and native output do not qualify")
}

func readWorkHostCheckRequest(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in agentWorkHostCheckInput) (agentWorkHostCheck, bool, error) {
	stored, err := readWorkJSON[agentWorkHostCheck](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_host_checks WHERE user_id=? AND origin_chat=? AND request_id=?`, grant.identity.User.ID, grant.chat, in.RequestID))
	if errors.Is(err, errAgentWorkAccess) {
		return stored, false, nil
	}
	if err != nil {
		return stored, false, err
	}
	if stored.Request != in {
		return stored, false, errors.New("Host check request ID already belongs to different inputs")
	}
	return stored, true, nil
}

func (a *App) verifyWorkHostCheck(ctx context.Context, grant agentMCPGrant, in agentWorkHostCheckInput) (any, error) {
	if !chatmodel.ValidID(in.CandidateID) || !chatmodel.ValidID(in.RequestID) || !workCheckID.MatchString(in.CheckID) {
		return nil, errAgentWorkAccess
	}
	ctx, value, err := a.prepareWorkHostCheck(ctx, grant, in)
	if err != nil {
		return nil, err
	}
	switch check := value.(type) {
	case agentWorkHostCheck:
		return check, nil
	case *workJSTestRun:
		return a.runWorkJSTest(ctx, grant, check)
	case *workCommandRun:
		return a.runWorkCommand(ctx, grant, check)
	default:
		return nil, errWorkCheckUnavailable
	}
}

func (a *App) prepareWorkHostCheck(ctx context.Context, grant agentMCPGrant, in agentWorkHostCheckInput) (context.Context, any, error) {
	// 下载确认也属于同请求的审批阶段；运行期间释放锁，重试只读持久收据。
	defer a.federationAgentLocks.lock("host-check\n" + grant.chat + "\n" + in.RequestID)()
	raw, err := json.Marshal(in)
	if err != nil {
		return ctx, nil, err
	}
	ctx, err = a.prepareWorkVerifiedInputs(ctx, grant, raw, "work.verify_check")
	if err != nil {
		return ctx, nil, err
	}
	value, err := a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		if stored, found, err := readWorkHostCheckRequest(ctx, tx, grant, in); err != nil || found {
			if err != nil {
				return nil, err
			}
			_, err := a.readWorkEvidenceCandidate(ctx, tx, grant, in.CandidateID, false)
			return stored, err
		}
		target, err := a.workHostCheckTarget(ctx, tx, grant, in)
		if err != nil {
			return nil, err
		}
		return target, checkWorkHostCheckBudget(ctx, tx, grant, in.CandidateID)
	})
	if err != nil {
		return ctx, nil, err
	}
	if target, ok := value.(workHostCheckTarget); ok && target.Requirement.Verifier == workCommandVerifier {
		run, err := a.reserveWorkCommand(ctx, grant, in, target)
		return ctx, run, err
	}
	if target, ok := value.(workHostCheckTarget); ok && target.Requirement.Verifier == workJSTestVerifier {
		run, err := a.reserveWorkJSTest(ctx, grant, in, target)
		return ctx, run, err
	}
	if target, ok := value.(workHostCheckTarget); ok {
		check, err := a.verifyWorkGitObjects(ctx, grant, in, target)
		return ctx, check, err
	}
	return ctx, value, nil
}

func (a *App) verifyWorkGitObjects(ctx context.Context, grant agentMCPGrant, in agentWorkHostCheckInput, target workHostCheckTarget) (any, error) {
	reader, allowed, boundaries, err := a.workCheckObjectReader(ctx, target.Target, target.Candidate)
	if err != nil {
		return nil, err
	}
	// 本机 Git 或本次远端内存对象的复算均不占 SQLite 事务或 live 锁。
	check := runWorkGitTreeCheckWithReader(ctx, target.Candidate, allowed, reader)
	if target.Candidate.Remote != nil {
		check.Environment = workRemoteObjectEnvironment
		check.RemoteInputs = remoteInputProof(ctx, target.Candidate)
		for i := range check.Calls {
			check.Calls[i].Args = append([]string{"source_memory_verify"}, check.Calls[i].Args[2:]...)
			check.Calls[i].ExitCode = nil
		}
		if err := a.refreshWorkVerifiedInputs(ctx, grant, target.Candidate); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	check.ID, check.Request = chatmodel.NewID(), in
	check.WorkID, check.SpecRevision = target.Candidate.WorkID, target.Candidate.SpecRevision
	check.agentWorkAssignmentRef, check.Execution = target.Candidate.agentWorkAssignmentRef, target.Candidate.Request.Execution
	check.CheckedBy, check.CheckedTurn, check.CreatedAt = grant.identity.User.ID, grant.turn, time.Now().UnixMilli()
	if check.RemoteInputs != nil {
		check.ResultRef = ""
		check.ResultRef = workTestDigest(check)
	}
	return a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		current, err := a.workHostCheckTarget(ctx, tx, grant, in)
		if err != nil {
			return nil, err
		}
		if current.Target.Project.Path != target.Target.Project.Path || current.Target.Item.Workspace != target.Target.Item.Workspace || current.Candidate.Head != check.Head || current.Candidate.Tree != check.Tree {
			return nil, errAgentWorkRevision
		}
		if stored, found, err := readWorkHostCheckRequest(ctx, tx, grant, in); err != nil || found {
			return stored, err
		}
		currentBoundaries, _, err := workHostProjectBoundaries(ctx, tx)
		if err != nil {
			return nil, err
		}
		if currentBoundaries != boundaries {
			return nil, errAgentWorkRevision
		}
		if err := checkWorkHostCheckBudget(ctx, tx, grant, in.CandidateID); err != nil {
			return nil, err
		}
		body, err := json.Marshal(check)
		if err != nil {
			return nil, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_host_checks(host_check_id,user_id,origin_chat,candidate_id,request_id,body) VALUES(?,?,?,?,?,?)`, check.ID, grant.identity.User.ID, grant.chat, in.CandidateID, in.RequestID, string(body))
		return check, err
	})
}

func checkWorkHostCheckBudget(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, candidate string) error {
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_work_host_checks WHERE user_id=? AND origin_chat=? AND candidate_id=?`, grant.identity.User.ID, grant.chat, candidate).Scan(&count); err != nil {
		return err
	}
	if count >= 32 {
		return errors.New("This candidate's host check limit has been reached")
	}
	return nil
}

// 私有路径仅用于本次读取准入，不进入调用/证据记录。
type workGitObject struct {
	Kind, ID, Path string
	Symlink        bool
	Executable     bool
}

func workHostProjectBoundaries(ctx context.Context, query interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) (string, []Project, error) {
	rows, err := query.QueryContext(ctx, `SELECT id,path FROM projects ORDER BY id LIMIT 1025`)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	h := sha256.New()
	projects := []Project{}
	for rows.Next() {
		if len(projects) >= 1024 {
			return "", nil, errors.New("Host check exceeds its project boundary budget")
		}
		var project Project
		if err := rows.Scan(&project.ID, &project.Path); err != nil {
			return "", nil, err
		}
		candidateHashField(h, []byte(project.ID))
		candidateHashField(h, []byte(project.Path))
		projects = append(projects, project)
	}
	return hex.EncodeToString(h.Sum(nil)), projects, rows.Err()
}

func reviewWorkHostArtifactFailures(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, candidate agentWorkCandidate, h hash.Hash) ([]json.RawMessage, error) {
	// 重采集同一不可变产物不解除已知失败；通过记录只匹配精确 candidate_id。
	return workReviewBodies(ctx, tx, h, "same_artifact_failed_host_checks", `SELECT h.body FROM agent_work_host_checks h
		JOIN agent_work_candidates c ON c.candidate_id=h.candidate_id
		WHERE h.user_id=? AND h.origin_chat=? AND h.candidate_id<>? AND c.user_id=h.user_id AND c.origin_chat=h.origin_chat
		AND c.item_id=? AND c.item_revision=? AND json_extract(c.body,'$.work_id')=? AND json_extract(c.body,'$.spec_revision')=?
		AND json_extract(c.body,'$.request.kind')='git_commit' AND json_extract(c.body,'$.head')=? AND json_extract(c.body,'$.tree')=?
		AND (json_extract(h.body,'$.status')='failed' OR json_extract(h.body,'$.state')='running') ORDER BY h.sequence LIMIT 1025`, 1024,
		grant.identity.User.ID, grant.chat, candidate.ID, candidate.ItemID, candidate.ItemRevision, candidate.WorkID, candidate.SpecRevision, candidate.Head, candidate.Tree)
}

func workGitObjectHash(kind string, body []byte, id string) string {
	var h hash.Hash
	if len(id) == 40 {
		h = sha1.New()
	} else {
		h = sha256.New()
	}
	fmt.Fprintf(h, "%s %d\x00", kind, len(body))
	_, _ = h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

// 解析不可变 tree 的原始对象，不读取可变工作目录、不解引用符号链接或执行过滤器。
func workGitTreeObjects(body []byte, oidBytes int) ([]workGitObject, error) {
	objects := []workGitObject{}
	for len(body) > 0 {
		space := bytes.IndexByte(body, ' ')
		zero := bytes.IndexByte(body, 0)
		if space <= 0 || zero <= space+1 || len(body)-zero-1 < oidBytes || zero-space > 4097 {
			return nil, errWorkCheckUnavailable
		}
		mode, name := string(body[:space]), string(body[space+1:zero])
		if name == "." || name == ".." || strings.Contains(name, "/") {
			return nil, errWorkCheckUnavailable
		}
		kind := "blob"
		switch mode {
		case "40000":
			kind = "tree"
		case "100644", "100755", "120000":
		default:
			return nil, errWorkCheckUnavailable // 包括 gitlink，未核实子模块不能算完整通过。
		}
		objects = append(objects, workGitObject{Kind: kind, ID: hex.EncodeToString(body[zero+1 : zero+1+oidBytes]), Path: name, Symlink: mode == "120000", Executable: mode == "100755"})
		if len(objects) > 512 {
			return nil, errWorkCheckUnavailable
		}
		body = body[zero+1+oidBytes:]
	}
	return objects, nil
}

type workGitReader func(context.Context, int, ...string) ([]byte, error)

func runWorkGitTreeCheck(ctx context.Context, directory string, candidate agentWorkCandidate, allowed func(string) bool) agentWorkHostCheck {
	return runWorkGitTreeCheckWithReader(ctx, candidate, allowed, func(ctx context.Context, limit int, args ...string) ([]byte, error) {
		return readWorkspaceGit(ctx, directory, limit, args...)
	})
}

func runWorkGitTreeCheckWithReader(ctx context.Context, candidate agentWorkCandidate, allowed func(string) bool, reader workGitReader) (check agentWorkHostCheck) {
	check = agentWorkHostCheck{Verifier: workGitTreeVerifier, Head: candidate.Head, Tree: candidate.Tree,
		Environment: "workspace_git_read_v1:no_replace:no_lazy_fetch:immutable_object_database", Source: "host_observed", Verification: "unverified", Status: "unverified", Reason: "git_objects_unavailable", Calls: []workGitCheckCall{}}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	defer func() {
		// 未核实和失败也保留真实调用摘要，不从退出成功或 PASS 文本猜测结论。
		body, _ := json.Marshal(check)
		digest := sha256.Sum256(body)
		check.ResultRef = hex.EncodeToString(digest[:])
	}()
	read := func(limit int, args ...string) ([]byte, error) {
		args = append([]string{"--no-lazy-fetch", "--no-replace-objects"}, args...)
		body, err := reader(ctx, limit, args...)
		digest := sha256.Sum256(body)
		call := workGitCheckCall{Args: args, Bytes: len(body), Digest: hex.EncodeToString(digest[:])}
		if err == nil {
			code := 0
			call.ExitCode = &code
		} else {
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				code := exit.ExitCode()
				call.ExitCode = &code
			}
		}
		check.Calls = append(check.Calls, call)
		return body, err
	}
	// Git 只提供工作目录前缀；目录映射必须从已复算 commit 的根 tree 逐级核实。
	// 旧 Git 不支持禁用惰性拉取时直接未核实。
	prefix, err := read(4096, "rev-parse", "--show-prefix")
	if err != nil {
		return check
	}
	var scope []string
	if path := strings.TrimSuffix(strings.TrimSuffix(string(prefix), "\n"), "/"); path != "" {
		scope = strings.Split(path, "/")
	}
	pending := []workGitObject{{Kind: "commit", ID: candidate.Head}}
	seen := map[workGitObject]bool{}
	total := 0
	for len(pending) > 0 {
		object := pending[0]
		pending = pending[1:]
		if object.Path != "" && !allowed(object.Path) {
			check.Reason = "git_tree_path_unavailable"
			return check
		}
		if seen[object] {
			continue
		}
		if len(seen) >= 512 || ctx.Err() != nil || total >= workCandidateBytes {
			check.Reason = "git_object_check_budget_exceeded"
			return check
		}
		seen[object] = true
		body, err := read(workCandidateBytes-total, "cat-file", object.Kind, object.ID)
		total += len(body)
		if err != nil {
			return check
		}
		if workGitObjectHash(object.Kind, body, object.ID) != object.ID {
			check.Source, check.Verification, check.Status, check.Reason = "host_verified", "verified", "failed", "git_object_hash_mismatch"
			return check
		}
		if object.Kind == "commit" {
			line, _, ok := bytes.Cut(body, []byte{'\n'})
			root, found := strings.CutPrefix(string(line), "tree ")
			if !ok || !found || !gitCommitID.MatchString(root) || len(root) != len(object.ID) || len(scope) == 0 && root != candidate.Tree {
				check.Reason = "git_candidate_scope_changed"
				return check
			}
			pending = append(pending, workGitObject{Kind: "tree", ID: root})
		}
		if object.Kind == "tree" {
			objects, err := workGitTreeObjects(body, len(object.ID)/2)
			if err != nil {
				check.Reason = "git_tree_scope_unsupported"
				return check
			}
			if len(scope) > 0 {
				var child workGitObject
				for _, entry := range objects {
					if entry.Path != scope[0] {
						continue
					}
					if child.ID != "" || entry.Kind != "tree" {
						check.Reason = "git_candidate_scope_changed"
						return check
					}
					child = entry
				}
				if child.ID == "" || len(scope) == 1 && child.ID != candidate.Tree {
					check.Reason = "git_candidate_scope_changed"
					return check
				}
				// 祖先仅校验目录元数据，不读取无关 sibling 对象；目标目录仍以相对路径准入。
				child.Path = ""
				scope = scope[1:]
				pending = append(pending, child)
				continue
			}
			if len(pending)+len(objects) > 1024 {
				check.Reason = "git_object_check_budget_exceeded"
				return check
			}
			for i := range objects {
				objects[i].Path = filepath.Join(object.Path, objects[i].Path)
			}
			pending = append(pending, objects...)
		}
	}
	check.Source, check.Verification, check.Status, check.Reason = "host_verified", "verified", "passed", ""
	return check
}
