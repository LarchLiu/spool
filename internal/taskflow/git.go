package taskflow

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Repository delegates bounded, cancellable process management to the host.
type Repository struct {
	Path          string
	Root          string
	Git           func(context.Context, string, ...string) (string, error)
	Lock          func(context.Context, string) (func(), error)
	GuardWorktree func(context.Context, string) (func(), error)
}

func (r Repository) git(ctx context.Context, directory string, args ...string) (string, error) {
	return r.Git(ctx, directory, args...)
}
func (r Repository) run(ctx context.Context, args ...string) (string, error) {
	return r.git(ctx, r.Path, args...)
}
func (r Repository) ancestor(ctx context.Context, a, b string) bool {
	_, err := r.run(ctx, "merge-base", "--is-ancestor", a, b)
	return err == nil
}
func (r Repository) commit(ctx context.Context, ref string) (string, error) {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return "", fmt.Errorf("Invalid Git reference")
	}
	return r.run(ctx, "rev-parse", "--verify", ref+"^{commit}")
}

type repositorySync struct {
	Remote   string `json:"remote"`
	Upstream string `json:"upstream"`
	Fetched  string `json:"fetched_sha"`
	Local    string `json:"local_sha"`
	Baseline string `json:"baseline,omitempty"`
	At       int64  `json:"at"`
}

// ValidateRepositoryConfig checks the settings required for Git-backed delivery.
func (s Spec) ValidateRepositoryConfig() error {
	if s.Remote == "" || strings.HasPrefix(s.Remote, "-") || !validBranchRef(s.Upstream) || !validBranchRef(s.Target) {
		return fmt.Errorf("Configure remote, full upstream and target branch references")
	}
	return nil
}

func validBranchRef(ref string) bool {
	return strings.HasPrefix(ref, "refs/heads/") && len(ref) > len("refs/heads/") &&
		!strings.ContainsAny(ref, " ~^:?*[\\\t\r\n") && !strings.Contains(ref, "..")
}

// Sync pins the exact fetched revision in a task-owned ref, avoiding FETCH_HEAD
// races and leaving all user branches and working copies untouched.
func (r Repository) Sync(ctx context.Context, t Task, run Run) (*repositorySync, error) {
	if err := t.Spec.ValidateRepositoryConfig(); err != nil {
		return nil, err
	}
	if _, err := r.run(ctx, "remote", "get-url", "--", t.Spec.Remote); err != nil {
		return nil, fmt.Errorf("Configured remote is unavailable")
	}
	if _, err := r.run(ctx, "check-ref-format", t.Spec.Upstream); err != nil {
		return nil, err
	}
	if _, err := r.run(ctx, "check-ref-format", t.Spec.Target); err != nil {
		return nil, err
	}
	pin := "refs/spool/tasks/" + t.ID + "/sync/" + run.ID
	if _, err := r.run(ctx, "fetch", "--no-tags", "--no-write-fetch-head", "--", t.Spec.Remote, t.Spec.Upstream+":"+pin); err != nil {
		return nil, fmt.Errorf("Remote synchronization failed: %w", err)
	}
	remote, err := r.commit(ctx, pin)
	if err != nil {
		return nil, err
	}
	local, err := r.commit(ctx, t.Spec.Target)
	if err != nil {
		return nil, fmt.Errorf("Local target branch is unavailable: %w", err)
	}
	data := &repositorySync{Remote: t.Spec.Remote, Upstream: t.Spec.Upstream, Fetched: remote, Local: local, At: now()}
	base := local
	if !r.ancestor(ctx, remote, local) {
		if !r.ancestor(ctx, local, remote) {
			return data, fmt.Errorf("Local and remote target histories diverged; reconcile them before continuing")
		}
		base = remote
	}
	data.Baseline = base
	return data, nil
}

func (r Repository) Prepare(ctx context.Context, t Task, run Run, base string) (string, error) {
	path := filepath.Join(r.Root, "task-worktrees", t.ID, run.Kind)
	if run.Kind == "work" {
		path = filepath.Join(r.Root, "task-worktrees", t.ID, "work")
	}
	if run.Kind == "merge" {
		path = filepath.Join(r.Root, "task-worktrees", t.ID, "merge-"+run.ID)
	}
	if run.Kind == "review" {
		path = filepath.Join(r.Root, "task-worktrees", t.ID, "review-"+run.ID)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	if _, err := os.Stat(path); err == nil {
		if run.Kind != "work" || t.Workspace != path {
			return "", fmt.Errorf("Task workspace already exists without a matching execution record")
		}
		branch, err := r.git(ctx, path, "symbolic-ref", "HEAD")
		if err != nil || branch != "refs/heads/spool/task-"+t.ID {
			return "", fmt.Errorf("Task worktree identity changed")
		}
		return path, nil
	}
	args := []string{"worktree", "add"}
	switch run.Kind {
	case "work":
		branch := "spool/task-" + t.ID
		if t.Branch != "" {
			base = t.Branch
		} else {
			args = append(args, "-b", branch)
		}
	case "review":
		base = t.Review.Commit
		args = append(args, "--detach")
	case "merge":
		if t.Review == nil {
			return "", ErrConflict
		}
		// Resume from the exact approved candidate. If the target moved, the
		// integrator must incorporate the new baseline and get a fresh review.
		if t.Review.Kind == "integration" {
			base = t.Review.Commit
		}
		args = append(args, "-b", "spool/merge-"+t.ID+"-"+run.ID)
	default:
		return "", fmt.Errorf("Invalid execution kind")
	}
	args = append(args, path, base)
	if _, err := r.run(ctx, args...); err != nil {
		return "", err
	}
	return path, nil
}

func (r Repository) VerifyOutput(ctx context.Context, t Task, run Run) (string, error) {
	state, err := r.git(ctx, run.Workspace, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return "", err
	}
	if state != "" {
		return "", fmt.Errorf("Commit all task output before submitting the result")
	}
	head, err := r.git(ctx, run.Workspace, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", err
	}
	if run.Report == nil || run.Report.Commit != head {
		return "", fmt.Errorf("Result must identify the actual committed task output SHA")
	}
	if !r.ancestor(ctx, t.Baseline, head) {
		return "", fmt.Errorf("Task output does not contain its frozen baseline")
	}
	return head, nil
}

func (r Repository) ReviewDiff(ctx context.Context, t Task) (string, error) {
	if t.Review == nil {
		return "", ErrNotFound
	}
	return r.run(ctx, "diff", "--no-ext-diff", "--no-textconv", t.Review.Base, t.Review.Commit, "--")
}

func (r Repository) LandingReady(ctx context.Context, t Task) (string, error) {
	if t.Review == nil || t.Review.Decision != "approve" || t.Merge == nil {
		return "", ErrConflict
	}
	actual, err := r.commit(ctx, t.Spec.Target)
	if err != nil {
		return "", err
	}
	if actual != t.Merge.Expected {
		return "", fmt.Errorf("Target advanced; prepare and check a new integration candidate")
	}
	source, err := r.commit(ctx, t.Branch)
	reviewedSource := t.Review.SourceCommit
	if reviewedSource == "" {
		reviewedSource = t.Review.Commit
	}
	if err != nil || source != reviewedSource {
		return "", fmt.Errorf("Task branch changed after review")
	}
	if t.Review.Kind == "integration" && !t.integrationApprovalMatches(t.Merge.Candidate) {
		return "", fmt.Errorf("Candidate or target changed after integration review; a new approval is required")
	}
	if err := r.verifyIntegration(ctx, t, t.Merge.Candidate); err != nil {
		return "", err
	}
	worktrees, err := r.run(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	path := ""
	for _, line := range strings.Split(worktrees, "\n") {
		if strings.HasPrefix(line, "worktree ") {
			path = strings.TrimPrefix(line, "worktree ")
		}
		if line == "branch "+t.Spec.Target {
			if r.GuardWorktree == nil {
				return "", fmt.Errorf("target_busy: target worktree is not managed by this host")
			}
			state, e := r.git(ctx, path, "status", "--porcelain=v1", "--untracked-files=all")
			if e != nil {
				return "", e
			}
			if state != "" {
				return "", fmt.Errorf("target_busy: target worktree has uncommitted changes")
			}
		}
	}
	return actual, nil
}

func (r Repository) verifyIntegration(ctx context.Context, t Task, candidate string) error {
	if t.Review == nil || t.Merge == nil {
		return ErrConflict
	}
	if !r.ancestor(ctx, t.Review.Commit, candidate) || !r.ancestor(ctx, t.Merge.Expected, candidate) ||
		(t.Merge.Baseline != "" && !r.ancestor(ctx, t.Merge.Baseline, candidate)) {
		return fmt.Errorf("Candidate must contain the reviewed result and synchronized target history")
	}
	return nil
}

func (r Repository) Land(ctx context.Context, t Task) error {
	occupied, err := r.targetWorktree(ctx, t.Spec.Target)
	if err != nil {
		return err
	}
	if occupied != "" {
		if r.GuardWorktree == nil {
			return fmt.Errorf("target_busy: target worktree is not managed by this host")
		}
		unlock, e := r.GuardWorktree(ctx, occupied)
		if e != nil {
			return e
		}
		defer unlock()
	}
	if _, err := r.LandingReady(ctx, t); err != nil {
		return err
	}
	if occupied != "" {
		_, err = r.git(ctx, occupied, "merge", "--ff-only", "--no-edit", t.Merge.Candidate)
	} else {
		_, err = r.run(ctx, "update-ref", "-m", "Spool task "+t.ID, t.Spec.Target, t.Merge.Candidate, t.Merge.Expected)
	}
	if err != nil {
		return err
	}
	actual, err := r.commit(ctx, t.Spec.Target)
	if err != nil {
		return err
	}
	if actual != t.Merge.Candidate {
		return fmt.Errorf("Could not verify the landed candidate")
	}
	return nil
}

func (r Repository) targetWorktree(ctx context.Context, target string) (string, error) {
	data, err := r.run(ctx, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return "", err
	}
	path := ""
	for _, field := range strings.Split(data, "\x00") {
		if strings.HasPrefix(field, "worktree ") {
			path = strings.TrimPrefix(field, "worktree ")
		}
		if field == "branch "+target {
			return path, nil
		}
	}
	return "", nil
}
