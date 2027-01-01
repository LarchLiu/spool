package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

const agentWorkCandidateSchema = `
CREATE TABLE IF NOT EXISTS agent_work_candidates(
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, candidate_id TEXT NOT NULL UNIQUE,
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, item_id TEXT NOT NULL, item_revision INTEGER NOT NULL,
 request_id TEXT NOT NULL, body TEXT NOT NULL,
 UNIQUE(user_id,origin_chat,request_id),
 FOREIGN KEY(origin_chat) REFERENCES sessions(id) ON DELETE CASCADE,
 FOREIGN KEY(item_id,item_revision) REFERENCES agent_work_items(item_id,revision) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_work_candidates_item ON agent_work_candidates(user_id,origin_chat,item_id,item_revision,sequence);
`

const workCandidateBytes = 16 << 20

var errWorkCandidateUnavailable = errors.New("Candidate identity could not be captured completely within the authorized workspace and size limits")

type agentWorkCandidateInput struct {
	Execution agentWorkExecutionRef `json:"execution"`
	RequestID string                `json:"request_id"`
	Kind      string                `json:"kind"`
	Commit    string                `json:"commit,omitempty"`
	Paths     []string              `json:"paths,omitempty"`
}

type agentWorkCandidate struct {
	agentWorkAssignmentRef
	ID               string                     `json:"candidate_id"`
	WorkID           string                     `json:"work_id"`
	SpecRevision     int                        `json:"spec_revision"`
	Request          agentWorkCandidateInput    `json:"request"`
	Head             string                     `json:"head,omitempty"`
	Tree             string                     `json:"tree,omitempty"`
	Digest           string                     `json:"digest,omitempty"`
	FileCount        int                        `json:"file_count"`
	IdentityVerified bool                       `json:"identity_verified"`
	Immutable        bool                       `json:"immutable"`
	Verification     string                     `json:"verification"`
	Reason           string                     `json:"reason"`
	Source           string                     `json:"source"`
	CreatedAt        int64                      `json:"created_at"`
	Remote           *workRemoteCandidateOrigin `json:"remote,omitempty"`
}

func (in *agentWorkCandidateInput) validate() error {
	in.Execution.normalize()
	if !chatmodel.ValidID(in.RequestID) || !slices.Contains([]string{"git_commit", "git_worktree", "files"}, in.Kind) ||
		in.Kind == "git_commit" && (!gitCommitID.MatchString(in.Commit) || len(in.Commit) != 40 && len(in.Commit) != 64) ||
		in.Kind != "git_commit" && in.Commit != "" || in.Kind != "files" && len(in.Paths) != 0 ||
		in.Kind == "files" && (len(in.Paths) == 0 || len(in.Paths) > 16) {
		return errors.New("Candidate needs an exact execution, request ID and either a full commit ID, Git workspace or at most sixteen relative file paths")
	}
	in.Execution.Conversation = ""
	in.Paths = slices.Clone(in.Paths)
	slices.Sort(in.Paths)
	for i, path := range in.Paths {
		if !filepath.IsLocal(path) || path == "." || filepath.Clean(filepath.FromSlash(path)) != filepath.FromSlash(path) || !validWorkText(256, path) ||
			strings.ContainsAny(path, "\r\n") || i > 0 && path == in.Paths[i-1] {
			return errWorkCandidateUnavailable
		}
	}
	return nil
}

func (a *App) parentWorkCandidateCapabilities(grant agentMCPGrant) []codeModeCapability {
	id, revision := workText(128), workInteger(1, 1<<30)
	return []codeModeCapability{
		workCapability("capture_candidate", "write", "Capture a complete bounded candidate identity for an exact owned structured execution. git_commit requires a full immutable commit ID; git_worktree includes HEAD, index and tracked/untracked non-ignored files; files hashes explicitly named relative artifacts. Does not run checks or accept work. Mutable snapshots are always unverified: matching digests do not prove coordinated or unchanged execution. Remote capture requires work-candidates-v1 and supports only exact git_commit identities; the original signed capture remains unverified on this host. Ordinary acceptance additionally requires independent source-host raw input verification and passing checks, not the signature alone. Every remote access rechecks current scope and task permission, without restarting the Worker.",
			codeModeSchema(map[string]any{"execution": workExecutionSchema(), "request_id": id,
				"kind": map[string]any{"type": "string", "enum": []string{"git_commit", "git_worktree", "files"}}, "commit": workText(64),
				"paths": map[string]any{"type": "array", "maxItems": 16, "items": workText(256)}}, "execution", "request_id", "kind"),
			func(ctx context.Context, in agentWorkCandidateInput) (any, error) {
				return a.captureWorkCandidate(ctx, grant, in)
			}),
		workCapability("candidates", "read", "Read two durable candidate identity records for an exact item revision. Records do not assert tests passed or work was accepted. Pass next as after; reading does not access files, restart an execution or restore old grants.",
			codeModeSchema(map[string]any{"item_id": id, "item_revision": revision, "after": workInteger(1, 1<<53-1)}, "item_id", "item_revision"),
			func(ctx context.Context, in struct {
				agentWorkAssignmentRef
				After int64 `json:"after"`
			}) (any, error) {
				return a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
					if _, err := readWorkItem(ctx, tx, grant, in.agentWorkAssignmentRef); err != nil {
						return nil, err
					}
					rows, err := tx.QueryContext(ctx, `SELECT sequence,body FROM agent_work_candidates WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=? AND sequence>? ORDER BY sequence LIMIT 3`,
						grant.identity.User.ID, grant.chat, in.ItemID, in.ItemRevision, in.After)
					if err != nil {
						return nil, err
					}
					defer rows.Close()
					page := struct {
						Items []agentWorkCandidate `json:"items"`
						Next  int64                `json:"next,omitempty"`
					}{Items: []agentWorkCandidate{}}
					var sequence int64
					for rows.Next() {
						if len(page.Items) == 2 {
							page.Next = sequence
							break
						}
						var body string
						var candidate agentWorkCandidate
						if err := rows.Scan(&sequence, &body); err != nil {
							return nil, err
						}
						if err := json.Unmarshal([]byte(body), &candidate); err != nil {
							return nil, err
						}
						page.Items = append(page.Items, candidate)
					}
					if err := rows.Err(); err != nil {
						return nil, err
					}
					if err := rows.Close(); err != nil {
						return nil, err
					}
					for _, candidate := range page.Items {
						if candidate.Request.Execution.Server != localAgentServer {
							if _, err := a.readWorkEvidenceCandidate(ctx, tx, grant, candidate.ID, false); err != nil {
								return nil, err
							}
							continue
						}
						item, _, _, err := a.ownedWorkExecution(ctx, tx, grant, candidate.Request.Execution)
						if err != nil || item.agentWorkAssignmentRef != candidate.agentWorkAssignmentRef {
							return nil, errAgentWorkAccess
						}
						var accessible bool
						if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM projects p JOIN project_members m ON m.project_id=p.id WHERE p.id=? AND m.user_id=? AND p.archived=0)`, item.Project, grant.identity.User.ID).Scan(&accessible); err != nil {
							return nil, err
						}
						if !accessible {
							return nil, errAgentWorkAccess
						}
					}
					return page, nil
				})
			}),
	}
}

type workCandidateTarget struct {
	Item    agentWorkItem
	Project Project
}

func (a *App) checkWorkCandidateTarget(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, ref agentWorkExecutionRef) (workCandidateTarget, error) {
	var target workCandidateTarget
	item, _, _, err := a.ownedWorkExecution(ctx, tx, grant, ref)
	if err != nil {
		return target, err
	}
	if err := (&approvedAgentWork{item: item}).checkCurrent(ctx, tx); err != nil {
		return target, err
	}
	target.Item = item
	target.Project.ID = item.Project
	if item.Server != localAgentServer {
		proof, err := a.checkWorkRemoteProofTx(ctx, tx, grant, ref)
		if err != nil || proof.Item != item.agentWorkAssignmentRef || proof.WorkID != item.WorkID || proof.SpecRevision != item.SpecRevision {
			return target, errAgentWorkAccess
		}
		target.Project.Path = proof.Origin.ScopeDigest
		return target, nil
	}
	err = tx.QueryRowContext(ctx, `SELECT p.path FROM projects p JOIN project_members m ON m.project_id=p.id WHERE p.id=? AND m.user_id=? AND p.archived=0`,
		item.Project, grant.identity.User.ID).Scan(&target.Project.Path)
	if errors.Is(err, sql.ErrNoRows) {
		err = errAgentWorkAccess
	}
	return target, err
}

func readWorkCandidateRequest(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in agentWorkCandidateInput) (agentWorkCandidate, bool, error) {
	candidate, err := readWorkJSON[agentWorkCandidate](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_candidates WHERE user_id=? AND origin_chat=? AND request_id=?`, grant.identity.User.ID, grant.chat, in.RequestID))
	if errors.Is(err, errAgentWorkAccess) {
		return candidate, false, nil
	}
	if err != nil {
		return candidate, false, err
	}
	before, _ := json.Marshal(candidate.Request)
	after, _ := json.Marshal(in)
	if string(before) != string(after) {
		return candidate, false, errors.New("Candidate request ID already belongs to different inputs")
	}
	return candidate, true, nil
}

func (a *App) captureWorkCandidate(ctx context.Context, grant agentMCPGrant, in agentWorkCandidateInput) (any, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	if in.Execution.Server != localAgentServer {
		return a.captureRemoteWorkCandidate(ctx, grant, in)
	}
	var prior agentWorkCandidate
	var found bool
	value, err := a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
		target, err := a.checkWorkCandidateTarget(ctx, tx, grant, in.Execution)
		if err != nil {
			return nil, err
		}
		prior, found, err = readWorkCandidateRequest(ctx, tx, grant, in)
		if err != nil || found {
			return target, err
		}
		return target, a.checkRecoveryItemMutation(ctx, tx, grant, target.Item.agentWorkAssignmentRef)
	})
	if err != nil {
		return nil, err
	}
	if found {
		// 重试只读取原事实，不把当前目录内容覆盖到旧候选上。
		return a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
			if _, err := a.checkWorkCandidateTarget(ctx, tx, grant, in.Execution); err != nil {
				return nil, err
			}
			return prior, nil
		})
	}
	target := value.(workCandidateTarget)
	workspace, err := a.store.resolveDelegationWorkspace(ctx, target.Project, target.Item.Workspace)
	if err != nil {
		return nil, err
	}
	// 文件/Git I/O 不持有 SQLite 事务或运行锁；完成后重验授权及所有绑定。
	candidate, err := a.observeWorkCandidate(ctx, workspace.Directory, target.Project.ID, in)
	if err != nil {
		return nil, err
	}
	return a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		current, err := a.checkWorkCandidateTarget(ctx, tx, grant, in.Execution)
		if err != nil {
			return nil, err
		}
		if current.Project.Path != target.Project.Path || current.Item.agentWorkAssignmentRef != target.Item.agentWorkAssignmentRef || current.Item.SpecRevision != target.Item.SpecRevision {
			return nil, errAgentWorkRevision
		}
		if stored, found, err := readWorkCandidateRequest(ctx, tx, grant, in); err != nil || found {
			return stored, err
		}
		if err := a.checkRecoveryItemMutation(ctx, tx, grant, current.Item.agentWorkAssignmentRef); err != nil {
			return nil, err
		}
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_work_candidates WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=?`,
			grant.identity.User.ID, grant.chat, current.Item.ItemID, current.Item.ItemRevision).Scan(&count); err != nil {
			return nil, err
		}
		if count >= 32 {
			return nil, errors.New("This work item revision's candidate limit has been reached")
		}
		candidate.ID, candidate.agentWorkAssignmentRef = chatmodel.NewID(), current.Item.agentWorkAssignmentRef
		candidate.WorkID, candidate.SpecRevision = current.Item.WorkID, current.Item.SpecRevision
		body, err := json.Marshal(candidate)
		if err != nil {
			return nil, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_candidates(candidate_id,user_id,origin_chat,item_id,item_revision,request_id,body) VALUES(?,?,?,?,?,?,?)`,
			candidate.ID, grant.identity.User.ID, grant.chat, candidate.ItemID, candidate.ItemRevision, in.RequestID, string(body))
		return candidate, err
	})
}

func candidateHashField(h hash.Hash, value []byte) {
	fmt.Fprintf(h, "%d:", len(value))
	_, _ = h.Write(value)
}

func (a *App) observeWorkCandidate(ctx context.Context, directory, project string, in agentWorkCandidateInput) (agentWorkCandidate, error) {
	candidate := agentWorkCandidate{Request: in, Verification: "unverified", Source: "host_observed", Reason: "write_coordination_unavailable", CreatedAt: time.Now().UnixMilli()}
	if err := ctx.Err(); err != nil {
		return candidate, err
	}
	if in.Kind == "git_commit" {
		commit, err := readWorkspaceGit(ctx, directory, 256, "--no-lazy-fetch", "--no-replace-objects", "rev-parse", "--verify", "--end-of-options", in.Commit+"^{commit}")
		if err != nil || strings.TrimSpace(string(commit)) != in.Commit {
			return candidate, errWorkCandidateUnavailable
		}
		prefix, err := readWorkspaceGit(ctx, directory, 4096, "rev-parse", "--show-prefix")
		if err != nil {
			return candidate, errWorkCandidateUnavailable
		}
		treeRef := in.Commit + "^{tree}"
		if path := strings.TrimSuffix(strings.TrimSuffix(string(prefix), "\n"), "/"); path != "" {
			treeRef = in.Commit + ":" + path
		}
		tree, err := readWorkspaceGit(ctx, directory, 256, "--no-lazy-fetch", "--no-replace-objects", "rev-parse", "--verify", "--end-of-options", treeRef)
		if err != nil || !gitCommitID.MatchString(strings.TrimSpace(string(tree))) {
			return candidate, errWorkCandidateUnavailable
		}
		kind, err := readWorkspaceGit(ctx, directory, 32, "--no-lazy-fetch", "--no-replace-objects", "cat-file", "-t", strings.TrimSpace(string(tree)))
		if err != nil || strings.TrimSpace(string(kind)) != "tree" {
			return candidate, errWorkCandidateUnavailable
		}
		candidate.Head, candidate.Tree = in.Commit, strings.TrimSpace(string(tree))
		candidate.IdentityVerified, candidate.Immutable, candidate.Reason = true, true, "checks_not_bound"
		return candidate, nil
	}
	paths := in.Paths
	h := sha256.New()
	candidateHashField(h, []byte(in.Kind))
	if in.Kind == "git_worktree" {
		head, err := readWorkspaceGit(ctx, directory, 256, "--no-lazy-fetch", "--no-replace-objects", "rev-parse", "--verify", "HEAD^{commit}")
		if err != nil || !gitCommitID.MatchString(strings.TrimSpace(string(head))) {
			return candidate, errWorkCandidateUnavailable
		}
		candidate.Head = strings.TrimSpace(string(head))
		index, err := readWorkspaceGit(ctx, directory, 256<<10, "ls-files", "--stage", "-z")
		if err != nil {
			return candidate, errWorkCandidateUnavailable
		}
		files, err := readWorkspaceGit(ctx, directory, 256<<10, "ls-files", "--cached", "--others", "--exclude-standard", "-z")
		if err != nil {
			return candidate, errWorkCandidateUnavailable
		}
		paths = strings.Split(strings.TrimSuffix(string(files), "\x00"), "\x00")
		if len(files) == 0 {
			paths = nil
		}
		slices.Sort(paths)
		paths = slices.Compact(paths)
		candidateHashField(h, []byte(candidate.Head))
		candidateHashField(h, index)
	}
	if len(paths) > 512 {
		return candidate, errWorkCandidateUnavailable
	}
	projects, err := a.store.Projects()
	if err != nil {
		return candidate, err
	}
	mappings := localSessionProjects(projects)
	allowed := func(path string) bool {
		return !a.store.protectedServicePath(path) && matchLocalSessionProject(path, mappings).ID == project
	}
	root, err := a.store.openProjectRoot(directory)
	if err != nil {
		return candidate, errWorkCandidateUnavailable
	}
	defer root.Close()
	var total int64
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return candidate, err
		}
		if !validWorkText(4096, path) || !workspaceGitPath(directory, path, allowed) {
			return candidate, errWorkCandidateUnavailable
		}
		candidateHashField(h, []byte(path))
		info, err := root.Lstat(path)
		if errors.Is(err, os.ErrNotExist) && in.Kind == "git_worktree" {
			candidateHashField(h, []byte("deleted"))
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > workCandidateBytes-total {
			return candidate, errWorkCandidateUnavailable
		}
		file, err := root.Open(path)
		if err != nil {
			return candidate, errWorkCandidateUnavailable
		}
		opened, err := file.Stat()
		if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) || a.store.checkOpenProjectPath(filepath.Join(directory, path), opened) != nil {
			file.Close()
			return candidate, errWorkCandidateUnavailable
		}
		content := sha256.New()
		n, copyErr := io.Copy(content, io.LimitReader(file, workCandidateBytes-total+1))
		closeErr := file.Close()
		if copyErr != nil || closeErr != nil || n > workCandidateBytes-total || !workspaceGitPath(directory, path, allowed) {
			return candidate, errWorkCandidateUnavailable
		}
		total += n
		candidateHashField(h, []byte(fmt.Sprintf("%o:%d", opened.Mode().Perm(), n)))
		candidateHashField(h, content.Sum(nil))
	}
	candidate.Digest, candidate.FileCount = hex.EncodeToString(h.Sum(nil)), len(paths)
	return candidate, ctx.Err()
}
