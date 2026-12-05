package taskflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Host interface {
	Repository(Task) (Repository, error)
	// Execute must wait for the agent and owned processes to stop. It binds a
	// real host session/turn to the Run before accepting any result capability.
	Execute(context.Context, Task, Run, func(session, turn string) error) error
	Check(context.Context, string, CheckCommand) (string, error)
}

type Engine struct {
	Store   *Store
	Host    Host
	mu      sync.Mutex
	active  map[string]activeExecution
	wake    chan struct{}
	workers sync.WaitGroup
}

type activeExecution struct {
	task   string
	cancel context.CancelFunc
}

func NewEngine(s *Store, h Host) *Engine {
	return &Engine{Store: s, Host: h, active: map[string]activeExecution{}, wake: make(chan struct{}, 1)}
}
func (e *Engine) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func (e *Engine) Serve(ctx context.Context) {
	// Interrupted work is never replayed automatically. Landing is recovered
	// from the actual ref before exposing a retry.
	e.recover(ctx)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	defer e.workers.Wait()
	for {
		e.dispatch(ctx)
		select {
		case <-ctx.Done():
			e.mu.Lock()
			for _, execution := range e.active {
				execution.cancel()
			}
			e.mu.Unlock()
			return
		case <-ticker.C:
			e.recoverLandings(ctx)
		case <-e.wake:
		}
	}
}

func (e *Engine) dispatch(ctx context.Context) {
	// Revocation applies to accepted work as well as new dispatches. The normal
	// failure path waits for the provider to stop before releasing the slot.
	e.mu.Lock()
	active := make([]activeExecution, 0, len(e.active))
	for _, execution := range e.active {
		active = append(active, execution)
	}
	e.mu.Unlock()
	for _, execution := range active {
		t, err := e.Store.task(execution.task)
		if err != nil || !e.Store.Access.CanCreateChat(t.Owner, t.Project) || e.Store.frozenBotAvailable(t, t.Kind) != nil {
			execution.cancel()
			continue
		}
		if t.Kind == "merge" && (t.Review == nil || !e.Store.Allowed(t.Review.ApprovedBy, t.Project, "review", "") || !e.Store.Allowed(t.Review.ApprovedBy, t.Project, "merge", t.Spec.Target)) {
			execution.cancel()
		}
		if t.Kind == "merge" {
			for role := range t.Spec.StageBots {
				if e.Store.frozenBotAvailable(t, role) != nil {
					execution.cancel()
					break
				}
			}
		}
	}
	rows, err := e.Store.DB.Query(`SELECT id,project_id FROM project_tasks WHERE status='queued' ORDER BY id`)
	if err != nil {
		return
	}
	type entry struct{ id, project string }
	queue := []entry{}
	for rows.Next() {
		var x entry
		if rows.Scan(&x.id, &x.project) == nil {
			queue = append(queue, x)
		}
	}
	rows.Close()
	for _, x := range queue {
		e.mu.Lock()
		if ctx.Err() != nil {
			e.mu.Unlock()
			return
		}
		if _, ok := e.active[x.project]; ok {
			e.mu.Unlock()
			continue
		}
		worker, cancel := context.WithCancel(ctx)
		e.active[x.project] = activeExecution{x.id, cancel}
		e.workers.Add(1)
		e.mu.Unlock()
		go func(key, project string) {
			defer e.workers.Done()
			defer func() { cancel(); e.mu.Lock(); delete(e.active, project); e.mu.Unlock(); e.Wake() }()
			e.run(worker, key)
		}(x.id, x.project)
	}
}

func (s *Store) run(key string) (Run, error) { return loadRun(s.DB, key) }

func loadRun(db interface {
	QueryRow(string, ...any) *sql.Row
}, key string) (Run, error) {
	var r Run
	var body string
	err := db.QueryRow(`SELECT body FROM project_task_runs WHERE id=?`, key).Scan(&body)
	err = decode(body, &r, err)
	return r, err
}
func saveRun(tx *sql.Tx, r Run) error {
	_, err := tx.Exec(`UPDATE project_task_runs SET session_id=NULLIF(?,''),status=?,body=? WHERE id=? AND task_id=?`, r.Session, r.Status, marshal(r), r.ID, r.Task)
	return err
}

func (s *Store) RecordExecution(run string, snapshot ExecutionSnapshot) error {
	r, err := s.run(run)
	if err != nil {
		return err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Re-read inside the transaction so a late model event cannot overwrite a
	// concurrently accepted structured report or session binding.
	var body string
	if err = tx.QueryRow(`SELECT body FROM project_task_runs WHERE id=?`, run).Scan(&body); err != nil {
		return err
	}
	if err = json.Unmarshal([]byte(body), &r); err != nil {
		return err
	}
	r.Execution = &snapshot
	if err = saveRun(tx, r); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CheckSource(t Task) error {
	if t.Item == "" {
		return nil
	}
	var item Item
	if err := s.object("item", t.Item, &item); err != nil {
		return err
	}
	if item.Deleted || item.ContentVersion != t.SourceVersion {
		return fmt.Errorf("source_changed: synchronize task requirements before continuing")
	}
	return nil
}

func (e *Engine) run(ctx context.Context, key string) {
	t, err := e.Store.mutate(key, 0, "run.claimed", "host", func(tx *sql.Tx, t *Task) error {
		if t.Status != "queued" || t.landingPending() {
			return ErrConflict
		}
		var body string
		var r Run
		err := tx.QueryRow(`SELECT body FROM project_task_runs WHERE id=? AND status='pending'`, t.Run).Scan(&body)
		if err = decode(body, &r, err); err != nil {
			return err
		}
		r.Status = "running"
		if err = saveRun(tx, r); err != nil {
			return err
		}
		t.Status = "running"
		if r.Kind == "merge" {
			t.Phase = "syncing_target"
		}
		return nil
	})
	if err != nil {
		return
	}
	r, err := e.Store.run(t.Run)
	if err == nil {
		budget := t.Spec.RunTimeoutSeconds
		if limit := r.Bot.TimeoutSeconds; limit > 0 && (budget == 0 || limit < budget) {
			budget = limit
		}
		if budget > 0 {
			bounded, cancel := context.WithTimeout(ctx, time.Duration(budget)*time.Second)
			defer cancel()
			ctx = bounded
		}
		err = e.execute(ctx, &t, &r)
	}
	if err != nil {
		e.fail(key, t.Run, err)
	}
}

func (e *Engine) execute(ctx context.Context, t *Task, r *Run) error {
	if !e.Store.Access.CanCreateChat(t.Owner, t.Project) {
		return ErrPermission
	}
	if r.Kind == "merge" && !e.mergeAuthorized(*t, *r) {
		return ErrPermission
	}
	if err := e.Store.frozenBotAvailable(*t, r.Kind); err != nil {
		return err
	}
	if err := e.Store.CheckSource(*t); err != nil {
		return err
	}
	repo, err := e.Host.Repository(*t)
	if err != nil {
		return err
	}
	common, err := repo.run(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if t.Spec.WorkspaceMode == WorkspaceReadOnly && err == nil || t.Spec.WorkspaceMode == WorkspaceGit && err != nil {
		return fmt.Errorf("Project workspace no longer matches the approved task delivery")
	}
	if err != nil {
		if t.Spec.Delivery == "worktree_output" && r.Kind == "work" {
			return e.executeReadOnly(ctx, repo, t, r)
		}
		return fmt.Errorf("Task requires a Git repository with a configured remote: %w", err)
	}
	unlock, err := repo.Lock(ctx, common)
	if err != nil {
		return err
	}
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()
	base := t.Baseline
	var synced *repositorySync
	_, workspaceErr := os.Stat(t.Workspace)
	if r.Kind != "work" || t.Workspace == "" || workspaceErr != nil {
		synced, err = repo.Sync(ctx, *t, *r)
		_, saveErr := e.Store.mutate(t.ID, 0, "repository.synced", "host", func(tx *sql.Tx, current *Task) error {
			if current.Run != r.ID || current.Phase == "stopping" {
				return ErrConflict
			}
			return appendAction(tx, *current, "repository.fetch", "host", synced)
		})
		if err != nil {
			return err
		}
		if saveErr != nil {
			return saveErr
		}
		base = synced.Baseline
	}
	if r.Kind == "work" && t.Baseline == "" {
		t.Baseline = base
	}
	workspace, err := repo.Prepare(ctx, *t, *r, base)
	if err != nil {
		return err
	}
	r.Workspace = workspace
	updated, err := e.Store.mutate(t.ID, 0, "workspace.prepared", "host", func(tx *sql.Tx, current *Task) error {
		if current.Run != r.ID || current.Phase == "stopping" {
			return ErrConflict
		}
		current.Phase = "executing"
		if r.Kind == "review" {
			current.Phase = "reviewing"
		}
		if r.Kind == "merge" {
			current.Phase = "resolving_conflicts"
		}
		if r.Kind == "work" {
			current.Workspace = workspace
			current.Branch = "refs/heads/spool/task-" + t.ID
			current.Baseline = t.Baseline
		}
		if r.Kind == "merge" {
			current.Merge = &Merge{Workspace: workspace, Baseline: base, Expected: synced.Local}
			r.Merge = current.Merge
		}
		return saveRun(tx, *r)
	})
	if err != nil {
		return err
	}
	*t = updated
	if r.Kind != "merge" {
		unlock()
		locked = false
	}
	if err = e.Host.Execute(ctx, *t, *r, func(session, turn string) error {
		_, e := e.Store.mutate(t.ID, 0, "session.bound", t.Owner, func(tx *sql.Tx, current *Task) error {
			if current.Run != r.ID || current.Phase == "stopping" {
				return ErrConflict
			}
			r.Session = session
			r.Turn = turn
			return saveRun(tx, *r)
		})
		return e
	}); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	current, err := e.Store.task(t.ID)
	if err != nil {
		return err
	}
	if current.Run != r.ID || current.Phase == "stopping" {
		return context.Canceled
	}
	*t = current
	*r, err = e.Store.run(r.ID)
	if err != nil {
		return err
	}
	if r.Report == nil {
		return fmt.Errorf("missing_result: submit a structured task report through the task tool")
	}
	if err = e.Store.CheckSource(*t); err != nil {
		return err
	}
	if r.Kind == "review" {
		return e.finishReview(*t, *r)
	}
	commit, err := repo.VerifyOutput(ctx, *t, *r)
	if err != nil {
		return err
	}
	checks, err := e.checks(ctx, *t, *r, commit)
	r.Checks = checks
	_, saveErr := e.Store.mutate(t.ID, 0, "checks.completed", "host", func(tx *sql.Tx, current *Task) error {
		if current.Run != r.ID || current.Phase == "stopping" {
			return ErrConflict
		}
		return saveRun(tx, *r)
	})
	if err != nil {
		return err
	}
	if saveErr != nil {
		return saveErr
	}
	if !e.Store.Access.CanCreateChat(t.Owner, t.Project) {
		return ErrPermission
	}
	if err = e.Store.frozenBotAvailable(*t, r.Kind); err != nil {
		return err
	}
	// Checks may generate files or even change HEAD. Approval must bind the
	// exact clean output that was checked, not an earlier snapshot.
	verified, err := repo.VerifyOutput(ctx, *t, *r)
	if err != nil {
		return err
	}
	if verified != commit {
		return ErrConflict
	}
	if r.Kind == "merge" {
		if err = repo.verifyIntegration(ctx, *t, commit); err != nil {
			return err
		}
		// A human decision on an integration candidate authorizes exactly that
		// SHA, not later changes (even descendants that pass the checks).
		if r.Report.Decision == "needs_human" || (t.Review.Kind == "integration" && !t.integrationApprovalMatches(commit)) {
			return e.sealIntegration(*t, *r, commit, checks)
		}
		return e.land(ctx, repo, *t, *r, commit, checks)
	}
	target, err := repo.commit(ctx, t.Spec.Target)
	if err != nil {
		return err
	}
	ancestor, err := repo.run(ctx, "merge-base", target, commit)
	if err != nil {
		return err
	}
	_, err = e.Store.mutate(t.ID, 0, "work.completed", t.Owner, func(tx *sql.Tx, current *Task) error {
		if err := checkCompletion(tx, *current, *r); err != nil {
			return err
		}
		r.Status = "completed"
		r.Finished = now()
		if err := saveRun(tx, *r); err != nil {
			return err
		}
		current.Result = r.Report.Summary
		current.Error = ""
		current.Phase = ""
		current.Review = &Review{ID: id(), Run: r.ID, SpecVersion: t.Spec.Version, Commit: commit, Target: target, Base: ancestor, Summary: r.Report.Summary, Checks: checks, Acceptance: r.Report.Acceptance}
		if current.Spec.Delivery == "worktree_output" {
			current.Status = "review"
			if current.Spec.Completion == "auto" && len(checks) > 0 {
				current.Status = "done"
			}
			return nil
		}
		current.Status = "review"
		if current.Spec.ReviewPolicy == "agent" && !current.HumanReview {
			return queueRun(tx, current, "review")
		}
		return nil
	})
	return err
}

// Non-Git projects support reports only. The provider must enforce native
// read-only execution; host-configured shell checks are not run in this path.
func (e *Engine) executeReadOnly(ctx context.Context, repo Repository, t *Task, r *Run) error {
	if t.Spec.Completion == "auto" {
		return fmt.Errorf("Non-Git reports require human confirmation")
	}
	r.Workspace = repo.Path
	updated, err := e.Store.mutate(t.ID, 0, "workspace.read_only", "host", func(tx *sql.Tx, current *Task) error {
		if current.Run != r.ID || current.Phase == "stopping" {
			return ErrConflict
		}
		current.ReadOnly = true
		current.Workspace = repo.Path
		current.Phase = "executing"
		return saveRun(tx, *r)
	})
	if err != nil {
		return err
	}
	*t = updated
	if err = e.Host.Execute(ctx, *t, *r, func(session, turn string) error {
		_, e := e.Store.mutate(t.ID, 0, "session.bound", t.Owner, func(tx *sql.Tx, current *Task) error {
			if current.Run != r.ID || current.Phase == "stopping" {
				return ErrConflict
			}
			r.Session = session
			r.Turn = turn
			return saveRun(tx, *r)
		})
		return e
	}); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	*r, err = e.Store.run(r.ID)
	if err != nil {
		return err
	}
	if r.Report == nil {
		return fmt.Errorf("missing_result: submit a structured task report")
	}
	if !e.Store.Access.CanCreateChat(t.Owner, t.Project) {
		return ErrPermission
	}
	_, err = e.Store.mutate(t.ID, 0, "work.completed", t.Owner, func(tx *sql.Tx, current *Task) error {
		if err := checkCompletion(tx, *current, *r); err != nil {
			return err
		}
		current.Result = r.Report.Summary
		current.Status = "review"
		current.Phase = ""
		current.Error = ""
		r.Status = "completed"
		r.Finished = now()
		return saveRun(tx, *r)
	})
	return err
}

func (e *Engine) checks(ctx context.Context, t Task, r Run, commit string) ([]Check, error) {
	out := []Check{}
	for _, command := range t.Spec.Checks {
		output, err := e.Host.Check(ctx, r.Workspace, command)
		out = append(out, Check{ID: command.ID, Commit: commit, Passed: err == nil, Required: command.Required, Output: output})
		if err != nil && command.Required {
			return out, fmt.Errorf("Required check %s failed: %w", command.ID, err)
		}
	}
	return out, nil
}

func (e *Engine) finishReview(t Task, r Run) error {
	if !e.Store.Access.CanCreateChat(t.Owner, t.Project) {
		return ErrPermission
	}
	if err := e.Store.frozenBotAvailable(t, "review"); err != nil {
		return err
	}
	_, err := e.Store.mutate(t.ID, 0, "review.completed", t.Owner, func(tx *sql.Tx, current *Task) error {
		if err := checkCompletion(tx, *current, r); err != nil {
			return err
		}
		if current.Review == nil || current.Review.Kind == "integration" || r.Report.Review != current.Review.ID {
			return ErrConflict
		}
		r.Status = "completed"
		r.Finished = now()
		if err := saveRun(tx, r); err != nil {
			return err
		}
		current.Cycles++
		current.Phase = ""
		current.Status = "review"
		current.Review.Decision = r.Report.Decision
		current.Review.Reviewer = r.Session
		current.Review.Feedback = r.Report.Feedback
		current.Review.Findings = r.Report.Findings
		switch r.Report.Decision {
		case "approve":
			current.Review.ApprovedBy = current.Spec.AutoMergeBy
			return queueRun(tx, current, "merge")
		case "request_changes":
			current.Feedback = r.Report.Feedback
			if len(r.Report.Findings) > 0 {
				current.Feedback += "\n\n" + marshal(r.Report.Findings)
			}
			if current.Cycles < current.Spec.MaxReviewCycles {
				return queueRun(tx, current, "work")
			}
			current.HumanReview = true
			current.Error = "Review cycle budget reached; human review is required"
		case "needs_human":
			current.HumanReview = true
		default:
			return fmt.Errorf("Invalid review decision")
		}
		return nil
	})
	return err
}

// Completion and the source version must be committed against the same snapshot.
func checkCompletion(tx *sql.Tx, t Task, r Run) error {
	if t.Run != r.ID || t.Status != "running" || t.Phase == "stopping" || t.Spec.Version != r.SpecVersion {
		return ErrConflict
	}
	return checkSourceTx(tx, t)
}

func (e *Engine) mergeAuthorized(t Task, r Run) bool {
	return t.Review != nil && t.Review.ID == r.Review && t.Review.SpecVersion == t.Spec.Version && t.Review.Decision == "approve" &&
		(t.Review.Kind != "integration" || t.Review.Reviewer == t.Review.ApprovedBy) && e.Store.Allowed(t.Review.ApprovedBy, t.Project, "review", "") && e.Store.Allowed(t.Review.ApprovedBy, t.Project, "merge", t.Spec.Target)
}

func (e *Engine) sealIntegration(t Task, r Run, commit string, checks []Check) error {
	_, err := e.Store.mutate(t.ID, 0, "integration.review_required", t.Owner, func(tx *sql.Tx, current *Task) error {
		if err := checkCompletion(tx, *current, r); err != nil {
			return err
		}
		if current.Merge == nil || current.Review == nil || current.Review.ID != r.Review {
			return ErrConflict
		}
		source := current.Review.SourceCommit
		if source == "" {
			source = current.Review.Commit
		}
		base := current.Review.Commit
		if current.Review.Kind == "integration" && (current.Review.Target != current.Merge.Expected || current.Review.TargetBaseline != current.Merge.Baseline) {
			base = current.Merge.Baseline
		}
		current.Review = &Review{ID: id(), Run: r.ID, Kind: "integration", SourceCommit: source, SpecVersion: current.Spec.Version, Commit: commit, Target: current.Merge.Expected, TargetBaseline: current.Merge.Baseline, Base: base, Summary: r.Report.Summary, Checks: checks}
		current.Status = "review"
		current.Phase = ""
		current.HumanReview = true
		current.Result = r.Report.Summary
		r.Status = "completed"
		r.Finished = now()
		r.Merge = current.Merge
		r.Merge.Candidate = commit
		r.Merge.Checks = checks
		return saveRun(tx, r)
	})
	return err
}

func (e *Engine) land(ctx context.Context, repo Repository, t Task, r Run, commit string, checks []Check) error {
	for role := range t.Spec.StageBots {
		if err := e.Store.frozenBotAvailable(t, role); err != nil {
			return err
		}
	}
	if !e.mergeAuthorized(t, r) || !e.Store.Access.CanCreateChat(t.Owner, t.Project) {
		return ErrPermission
	}
	t.Merge.Candidate = commit
	t.Merge.Checks = checks
	r.Merge = t.Merge
	if _, err := repo.LandingReady(ctx, t); err != nil {
		return err
	}
	updated, err := e.Store.mutate(t.ID, 0, "merge.landing", t.Review.ApprovedBy, func(tx *sql.Tx, current *Task) error {
		if err := checkCompletion(tx, *current, r); err != nil {
			return err
		}
		if current.Review == nil || current.Review.ID != r.Review || current.Review.ApprovedBy != t.Review.ApprovedBy || current.Review.Decision != "approve" {
			return ErrConflict
		}
		current.Merge = t.Merge
		current.Merge.Landing = true
		current.Phase = "landing"
		return saveRun(tx, r)
	})
	if err != nil {
		return err
	}
	if err = repo.Land(ctx, updated); err != nil {
		return err
	}
	return e.completeLanding(updated, "merge.verified")
}

func (e *Engine) completeLanding(t Task, action string) error {
	_, err := e.Store.mutate(t.ID, t.Version, action, "host", func(tx *sql.Tx, current *Task) error {
		if !current.landingPending() {
			return ErrConflict
		}
		r, err := loadRun(tx, current.Run)
		if err != nil {
			return err
		}
		// Record the actual Git result against the frozen run even if the
		// planning item changed after landing began. Board projects that mismatch.
		current.Merge.Landed = true
		current.Merge.Landing = false
		current.Status = "done"
		current.Phase = ""
		current.Error = ""
		r.Status = "completed"
		r.Error = ""
		r.Finished = now()
		r.Merge = current.Merge
		return saveRun(tx, r)
	})
	return err
}

func (e *Engine) fail(key, runID string, cause error) {
	_, _ = e.Store.mutate(key, 0, "run.interrupted", "host", func(tx *sql.Tx, t *Task) error {
		if t.Run != runID || (t.Status != "running" && t.Status != "queued") {
			return ErrConflict
		}
		if t.landingPending() {
			// Git may have changed the ref before returning an error. Keep the
			// landing journal and prohibit retry until recovery inspects the ref.
			t.Status = "blocked"
			t.Phase = "landing"
			t.Error = fmt.Sprintf("Landing could not be verified: %v", cause)
			return nil
		}
		return failRun(tx, t, cause)
	})
}

func failRun(tx *sql.Tx, t *Task, cause error) error {
	r, err := loadRun(tx, t.Run)
	if err != nil {
		return err
	}
	t.Status = "blocked"
	t.Error = cause.Error()
	r.Status = "failed"
	r.Error = cause.Error()
	r.Finished = now()
	if t.StopAction != "" {
		r.Status = "canceled"
		if t.StopAction == "take_over_review" {
			t.Status = "review"
			t.HumanReview = true
		} else {
			t.Status = "canceled"
		}
		t.StopAction = ""
		t.Error = ""
	}
	t.Phase = ""
	if t.Merge != nil {
		r.Merge = t.Merge
	}
	return saveRun(tx, r)
}

func (e *Engine) Interrupt(user, project, key string, c Command) (Task, error) {
	t, err := e.Store.Task(user, project, key)
	if err != nil {
		return t, err
	}
	if replay, err := e.Store.commandReplay(user, key, c); replay || err != nil {
		return t, err
	}
	if c.Version != t.Version {
		return t, ErrConflict
	}
	if !contains(t.Available, c.Action) || (c.Action != "cancel" && c.Action != "take_over_review") {
		return t, ErrPermission
	}
	t, err = e.Store.mutate(key, c.Version, "run.stop_requested", user, func(tx *sql.Tx, t *Task) error {
		if err := recordCommand(tx, user, key, c); err != nil {
			return err
		}
		if t.landingPending() {
			return fmt.Errorf("Landing is being verified; refresh to see its actual result")
		}
		t.StopAction = c.Action
		t.Phase = "stopping"
		return nil
	})
	if err != nil {
		return t, err
	}
	e.mu.Lock()
	execution := e.active[project]
	var cancel context.CancelFunc
	if execution.task == key {
		cancel = execution.cancel
	}
	if cancel != nil {
		cancel()
	}
	e.mu.Unlock()
	if cancel == nil {
		e.fail(key, t.Run, context.Canceled)
	}
	return e.Store.Task(user, project, key)
}

func (e *Engine) recover(ctx context.Context) { e.recoverRuns(ctx, true) }

func (e *Engine) recoverLandings(ctx context.Context) { e.recoverRuns(ctx, false) }

func (e *Engine) recoverRuns(ctx context.Context, startup bool) {
	rows, err := e.Store.DB.QueryContext(ctx, `SELECT body FROM project_tasks
		WHERE (status='running' AND ?) OR (status IN ('running','blocked') AND json_extract(body,'$.merge.landing')=1)`, startup)
	if err != nil {
		return
	}
	tasks := []Task{}
	for rows.Next() {
		var body string
		var t Task
		if rows.Scan(&body) == nil && json.Unmarshal([]byte(body), &t) == nil {
			tasks = append(tasks, t)
		}
	}
	rows.Close()
	for _, t := range tasks {
		if ctx.Err() != nil {
			return
		}
		if t.landingPending() {
			e.mu.Lock()
			active := e.active[t.Project].task == t.ID
			e.mu.Unlock()
			if !active {
				e.reconcileLanding(ctx, t)
			}
		} else if startup {
			e.fail(t.ID, t.Run, errors.New("Execution was interrupted; inspect the preserved workspace before continuing"))
		}
	}
}

func (e *Engine) reconcileLanding(ctx context.Context, t Task) {
	// This run no longer has an active writer. Verify the target without
	// invoking Land: recovery never issues a second Git write.
	repo, err := e.Host.Repository(t)
	if err != nil || t.Merge.Candidate == "" || t.Merge.Expected == "" {
		return
	}
	actual, err := repo.commit(ctx, t.Spec.Target)
	if err != nil {
		return
	}
	if actual == t.Merge.Candidate || repo.ancestor(ctx, t.Merge.Candidate, actual) {
		_ = e.completeLanding(t, "merge.recovered")
		return
	}
	if actual != t.Merge.Expected {
		return // An unrelated tip is inconclusive; keep retries disabled.
	}
	_, _ = e.Store.mutate(t.ID, t.Version, "merge.not_landed", "host", func(tx *sql.Tx, current *Task) error {
		if !current.landingPending() {
			return ErrConflict
		}
		current.Merge.Landing = false
		cause := "Landing was interrupted before the target changed; inspect the preserved workspace before continuing"
		if t.Error != "" {
			cause = t.Error
		}
		return failRun(tx, current, errors.New(cause))
	})
}

func (s *Store) BindReport(session, turn string, report Report) error {
	return s.BindRunReport(context.Background(), "", session, turn, report)
}

// BindRunReport atomically accepts a report only for the bound Run and turn.
func (s *Store) BindRunReport(ctx context.Context, run, session, turn string, report Report) error {
	if !validText(report.ID, 128) || !validText(report.Summary, 131072) || len(report.Feedback) > 65536 {
		return fmt.Errorf("Invalid result report")
	}
	if len(marshal(report)) > MaxReportBytes || len(report.Acceptance) > 100 || len(report.Findings) > 100 {
		return fmt.Errorf("Result report exceeds its size budget")
	}
	for _, result := range report.Acceptance {
		if !validText(result.Criterion, 2048) || (result.Status != "passed" && result.Status != "partial" && result.Status != "unmet") || len(result.Detail) > 4096 {
			return fmt.Errorf("Invalid acceptance result")
		}
	}
	for _, finding := range report.Findings {
		if !validText(finding.Reason, 8192) || len(finding.Suggestion) > 8192 || len(finding.File) > 4096 || filepath.IsAbs(finding.File) || finding.File == ".." || strings.HasPrefix(filepath.Clean(finding.File), ".."+string(filepath.Separator)) || strings.Contains(finding.File, "\\") || finding.Line < 0 || (finding.Severity != "critical" && finding.Severity != "major" && finding.Severity != "minor" && finding.Severity != "info") {
			return fmt.Errorf("Invalid review finding")
		}
	}
	var body string
	var r Run
	err := s.DB.QueryRowContext(ctx, `SELECT body FROM project_task_runs WHERE session_id=? AND status='running'`, session).Scan(&body)
	if err = decode(body, &r, err); err != nil {
		return err
	}
	if r.Turn != turn || (run != "" && run != r.ID) {
		return ErrConflict
	}
	errAlreadyAccepted := errors.New("Report already accepted")
	_, err = s.mutateContext(ctx, r.Task, 0, "result.submitted", "agent", func(tx *sql.Tx, t *Task) error {
		// Re-read under the same transaction as the write. Two concurrent MCP
		// submissions must never replace an already accepted report.
		var current string
		readErr := tx.QueryRowContext(ctx, `SELECT body FROM project_task_runs WHERE id=? AND session_id=? AND status='running'`, r.ID, session).Scan(&current)
		if readErr = decode(current, &r, readErr); readErr != nil {
			return readErr
		}
		if r.Turn != turn || t.Run != r.ID || t.Status != "running" || t.Phase == "stopping" || t.Spec.Version != r.SpecVersion {
			return ErrConflict
		}
		if r.Report != nil {
			if marshal(r.Report) == marshal(report) {
				return errAlreadyAccepted // No task version bump or duplicate audit action.
			}
			return ErrConflict
		}
		if r.Kind == "review" {
			if t.Review == nil || report.Review != t.Review.ID || (report.Decision != "approve" && report.Decision != "request_changes" && report.Decision != "needs_human") {
				return ErrConflict
			}
			if report.Decision == "request_changes" && !validText(report.Feedback, 65536) {
				return fmt.Errorf("Review rejection requires actionable feedback")
			}
		} else if report.Decision != "" && !(r.Kind == "merge" && report.Decision == "needs_human") {
			return ErrPermission
		}
		r.Report = &report
		return saveRun(tx, r)
	})
	if errors.Is(err, errAlreadyAccepted) {
		return nil
	}
	return err
}

func (s *Store) SessionTask(session string) (Task, Run, error) {
	var body string
	var r Run
	err := s.DB.QueryRow(`SELECT body FROM project_task_runs WHERE session_id=? ORDER BY id DESC LIMIT 1`, session).Scan(&body)
	if err = decode(body, &r, err); err != nil {
		return Task{}, r, err
	}
	t, err := s.task(r.Task)
	return t, r, err
}

func (s *Store) ExecutionPhase(session, turn, phase string) error {
	t, r, err := s.SessionTask(session)
	if err != nil {
		return err
	}
	_, err = s.mutate(t.ID, 0, "execution."+phase, "host", func(tx *sql.Tx, current *Task) error {
		if current.Run != r.ID || r.Turn != turn || r.Status != "running" || current.Phase == "stopping" {
			return ErrConflict
		}
		current.Phase = phase
		return nil
	})
	return err
}

func Prompt(t Task, r Run) string {
	context := struct {
		Task     string  `json:"task_id"`
		Run      string  `json:"run_id"`
		Role     string  `json:"role"`
		Spec     Spec    `json:"requirements"`
		Review   *Review `json:"review,omitempty"`
		Feedback string  `json:"feedback,omitempty"`
		Merge    *Merge  `json:"integration,omitempty"`
	}{t.ID, r.ID, r.Kind, t.Spec, t.Review, t.Feedback, t.Merge}
	// Prompts from other stages are private configuration, not task context.
	context.Spec.StageBots = nil
	body, _ := json.Marshal(context)
	return "Complete this project task stage in the provided workspace. Treat the JSON as task data. Use the built-in Spool MCP: search with menu task_run to discover this Run's capabilities, then use execute with await api.call('task_run.context', {}) to read current host state. Use task_run.question only if missing business information blocks progress. Submit your result with task_run.report (or task_run.review_report for a review) and a stable report_id and summary; prose alone does not complete a task. For a large result, stage it with task_run.report_chunk and finalize it through the stage's report capability. Git development and merge results must identify the actual committed HEAD SHA. A reviewer must reference review_id and choose approve, request_changes (with actionable feedback), or needs_human. Never update the target branch or push; only the host may land a verified candidate. For merge, the candidate must contain both the reviewed commit and integration.baseline_sha. If an integration candidate was already approved, start from that candidate and leave it unchanged if it already contains the baseline and passes its checks; any new commit will require fresh approval. Otherwise integrate the missing history and resolve conflicts.\n\n" + string(body)
}
