package taskflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
	"spool/internal/model"
)

type testAccess struct{ revoked bool }

func (a *testAccess) CanAccessProject(user, project string) bool {
	return !a.revoked && (user == "owner" || user == "member" || user == "reader") && project == "project"
}
func (a *testAccess) CanCreateChat(user, project string) bool {
	return a.CanAccessProject(user, project) && user != "reader"
}

type fixture struct {
	s      *Store
	repo   Repository
	access *testAccess
	remote string
}

func gitTest(t *testing.T, path string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = path
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.test", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.test", "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, out, err)
	}
	return strings.TrimSpace(string(out))
}
func newFixture(t *testing.T) fixture {
	t.Helper()
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	os.MkdirAll(remote, 0700)
	gitTest(t, remote, "init", "--bare", "--initial-branch=dev")
	path := filepath.Join(root, "project")
	os.MkdirAll(path, 0700)
	gitTest(t, path, "init", "--initial-branch=dev")
	os.WriteFile(filepath.Join(path, "base.txt"), []byte("base\n"), 0600)
	gitTest(t, path, "add", ".")
	gitTest(t, path, "commit", "-m", "base")
	gitTest(t, path, "remote", "add", "origin", remote)
	gitTest(t, path, "push", "-u", "origin", "dev")
	gitTest(t, path, "checkout", "-b", "user-work")
	db, err := sql.Open("sqlite", filepath.Join(root, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(`PRAGMA foreign_keys=ON;CREATE TABLE users(id TEXT PRIMARY KEY);INSERT INTO users VALUES('owner'),('member'),('reader');CREATE TABLE projects(id TEXT PRIMARY KEY);INSERT INTO projects VALUES('project');CREATE TABLE sessions(id TEXT PRIMARY KEY);` + Schema)
	if err != nil {
		t.Fatal(err)
	}
	access := &testAccess{}
	s := &Store{DB: db, Access: access}
	if err := s.InitializeDefaultBots(); err != nil {
		t.Fatal(err)
	}
	_, err = s.Configure(ProjectConfig{Project: "project", Owner: "owner", Remote: "origin", Upstream: "refs/heads/dev", Target: "refs/heads/dev", ReviewPolicy: "human", MaxReviewCycles: 3, Grants: []Grant{{User: "member", Edit: true}}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.SaveBot("owner", Bot{Name: "Developer", Backend: model.BackendCodex, Permission: "ask", Prompt: "private prompt", Roles: []string{"work", "review", "merge"}, Projects: []string{"project"}})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Config("project")
	c.WorkBot = b.ID
	c.ReviewBot = b.ID
	c.MergeBot = b.ID
	c.Checks = []CheckCommand{{ID: "check", Args: []string{"check"}, Required: true}}
	if _, err = s.Configure(c); err != nil {
		t.Fatal(err)
	}
	repo := Repository{Path: path, Root: root, Git: func(ctx context.Context, directory string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = directory
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.test", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.test", "GIT_TERMINAL_PROMPT=0")
		out, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("%s: %w", out, err)
		}
		return strings.TrimSpace(string(out)), nil
	}, Lock: func(context.Context, string) (func(), error) { return func() {}, nil }}
	return fixture{s, repo, access, remote}
}

type loopHost struct {
	f                fixture
	t                *testing.T
	work             int
	reviews          int
	reject           int
	missing          bool
	checkFail        bool
	feedback         string
	checkHook        func() error
	integrationHuman bool
	mergeHook        func(Task, Run) error
	merges           int
}

func (h *loopHost) Repository(Task) (Repository, error) { return h.f.repo, nil }
func (h *loopHost) Check(context.Context, string, CheckCommand) (string, error) {
	if h.checkFail {
		return "failed", errors.New("check failed")
	}
	if h.checkHook != nil {
		if err := h.checkHook(); err != nil {
			return "failed", err
		}
	}
	return "passed", nil
}
func (h *loopHost) Execute(ctx context.Context, t Task, r Run, bind func(string, string) error) error {
	session := id()
	_, err := h.f.s.DB.Exec(`INSERT INTO sessions VALUES(?)`, session)
	if err != nil {
		return err
	}
	if err = bind(session, "turn-"+r.ID); err != nil {
		return err
	}
	if h.missing {
		return nil
	}
	report := Report{ID: id(), Summary: "stage complete"}
	switch r.Kind {
	case "work":
		h.work++
		h.feedback = t.Feedback
		if err = os.WriteFile(filepath.Join(r.Workspace, "result.txt"), []byte(fmt.Sprintf("iteration %d\n", h.work)), 0600); err != nil {
			return err
		}
		gitTest(h.t, r.Workspace, "add", ".")
		gitTest(h.t, r.Workspace, "commit", "-m", "task output")
		report.Commit = gitTest(h.t, r.Workspace, "rev-parse", "HEAD")
	case "review":
		h.reviews++
		report.Review = t.Review.ID
		report.Decision = "approve"
		if h.reviews <= h.reject {
			report.Decision = "request_changes"
			report.Feedback = "Cover the missing regression case"
		}
	case "merge":
		h.merges++
		gitTest(h.t, r.Workspace, "merge", "--no-edit", t.Review.Commit)
		if h.mergeHook != nil {
			if err := h.mergeHook(t, r); err != nil {
				return err
			}
		}
		report.Commit = gitTest(h.t, r.Workspace, "rev-parse", "HEAD")
		if h.integrationHuman && h.merges == 1 {
			report.Decision = "needs_human"
			report.Feedback = "Business decision required"
		}
	}
	return h.f.s.BindReport(session, "turn-"+r.ID, report)
}
func createFixtureTask(t *testing.T, f fixture, user, policy string) Task {
	t.Helper()
	task, err := f.s.Create(user, "project", CreateTask{RequestID: id(), Title: "Fix behavior", Acceptance: "Works correctly", Execute: true, ReviewPolicy: policy, AutoMerge: policy == "agent"})
	if err != nil {
		t.Fatal(err)
	}
	return task
}
func readTask(t *testing.T, f fixture, key string) Task {
	t.Helper()
	value, err := f.s.Task("owner", "project", key)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestAgentReviewLoopLandsOnlyAfterPassing(t *testing.T) {
	f := newFixture(t)
	host := &loopHost{f: f, t: t, reject: 1}
	engine := NewEngine(f.s, host)
	task := createFixtureTask(t, f, "owner", "agent")
	original := gitTest(t, f.repo.Path, "rev-parse", "refs/heads/dev")
	for i := 0; i < 4; i++ {
		engine.run(context.Background(), task.ID)
		value := readTask(t, f, task.ID)
		if value.Status != "queued" {
			t.Fatalf("stage %d: %+v", i, value)
		}
		if gitTest(t, f.repo.Path, "rev-parse", "refs/heads/dev") != original {
			t.Fatal("target moved before approved integration")
		}
	}
	engine.run(context.Background(), task.ID)
	value := readTask(t, f, task.ID)
	if value.Status != "done" || value.Merge == nil || !value.Merge.Landed || host.work != 2 || host.reviews != 2 {
		t.Fatalf("loop failed: %+v", value)
	}
	if host.feedback != "Cover the missing regression case" {
		t.Fatal("feedback did not reach development")
	}
	runs, err := f.s.Runs("owner", "project", task.ID)
	if err != nil || len(runs) != 5 {
		t.Fatalf("runs %d: %v", len(runs), err)
	}
	sessions := map[string]bool{}
	for _, r := range runs {
		if sessions[r.Session] || r.Session == "" {
			t.Fatal("stages shared or lost sessions")
		}
		sessions[r.Session] = true
		if r.Status != "completed" {
			t.Fatal(r.Status)
		}
	}
	actions, _ := f.s.Actions("owner", "project", task.ID, 0)
	if len(actions) < 10 {
		t.Fatal("missing action chain")
	}
	for i, a := range actions {
		if i > 0 && a.CausedBy != actions[i-1].ID {
			t.Fatal("broken causal chain")
		}
	}
}

func TestHumanRejectionAutomaticallyContinuesSameTask(t *testing.T) {
	f := newFixture(t)
	host := &loopHost{f: f, t: t}
	engine := NewEngine(f.s, host)
	task := createFixtureTask(t, f, "member", "human")
	engine.run(context.Background(), task.ID)
	task = readTask(t, f, task.ID)
	if task.Status != "review" {
		t.Fatalf("%+v", task)
	}
	first := task.Review.Commit
	if _, err := f.s.Command("member", "project", task.ID, Command{Action: "approve_and_merge", Version: task.Version, Review: task.Review.ID, Commit: first}); !errors.Is(err, ErrPermission) {
		t.Fatalf("member self-approved: %v", err)
	}
	task, err := f.s.Command("owner", "project", task.ID, Command{Action: "request_changes", Version: task.Version, Review: task.Review.ID, Commit: first, Feedback: "Fix the error handling"})
	if err != nil || task.Status != "queued" {
		t.Fatalf("rejection: %+v %v", task, err)
	}
	engine.run(context.Background(), task.ID)
	task = readTask(t, f, task.ID)
	if task.Status != "review" || task.Review.Commit == first || host.feedback != "Fix the error handling" {
		t.Fatalf("revision not reviewed: %+v", task)
	}
	task, err = f.s.Command("owner", "project", task.ID, Command{Action: "approve_and_merge", Version: task.Version, Review: task.Review.ID, Commit: task.Review.Commit})
	if err != nil {
		t.Fatal(err)
	}
	engine.run(context.Background(), task.ID)
	if value := readTask(t, f, task.ID); value.Status != "done" {
		t.Fatalf("%+v", value)
	}
}

func TestReviewBudgetAndMissingResultNeverAutoComplete(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprint(missing), func(t *testing.T) {
			f := newFixture(t)
			host := &loopHost{f: f, t: t, reject: 10, missing: missing}
			engine := NewEngine(f.s, host)
			task := createFixtureTask(t, f, "owner", "agent")
			for i := 0; i < 6; i++ {
				engine.run(context.Background(), task.ID)
				if readTask(t, f, task.ID).Status != "queued" {
					break
				}
			}
			value := readTask(t, f, task.ID)
			if missing {
				if value.Status != "blocked" || !strings.Contains(value.Error, "missing_result") {
					t.Fatalf("%+v", value)
				}
			} else if value.Status != "review" || !value.HumanReview || value.Cycles != 3 {
				t.Fatalf("%+v", value)
			}
		})
	}
}

func TestBotVersionsAndTaskCreationIdempotency(t *testing.T) {
	f := newFixture(t)
	c, _ := f.s.Config("project")
	before, _ := f.s.Bot("owner", c.WorkBot)
	input := CreateTask{RequestID: id(), Title: "Task", ReviewPolicy: "human"}
	first, err := f.s.Create("member", "project", input)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.s.Create("member", "project", input)
	if err != nil || first.ID != second.ID {
		t.Fatal("duplicate task", err)
	}
	before.Name = "Updated"
	before.Prompt = "new prompt"
	updated, err := f.s.SaveBot("owner", before)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Version != 2 {
		t.Fatal("version did not advance")
	}
	frozen := readTask(t, f, first.ID)
	if frozen.Spec.StageBots["work"].Name == "Updated" {
		t.Fatal("history was rewritten")
	}
	redacted := f.s.Redact(frozen, "reader")
	if redacted.Spec.StageBots["work"].Prompt != "" {
		t.Fatal("private prompt leaked")
	}
	input.Title = "Different"
	if _, err = f.s.Create("member", "project", input); !errors.Is(err, ErrConflict) {
		t.Fatalf("idempotency mismatch accepted: %v", err)
	}
}

func TestRemoteSynchronizationAndTaskIsolation(t *testing.T) {
	f := newFixture(t)
	other := filepath.Join(t.TempDir(), "other")
	gitTest(t, filepath.Dir(other), "clone", f.remote, other)
	os.WriteFile(filepath.Join(other, "remote.txt"), []byte("latest"), 0600)
	gitTest(t, other, "add", ".")
	gitTest(t, other, "commit", "-m", "remote update")
	gitTest(t, other, "push", "origin", "dev")
	latest := gitTest(t, other, "rev-parse", "HEAD")
	host := &loopHost{f: f, t: t}
	engine := NewEngine(f.s, host)
	one := createFixtureTask(t, f, "owner", "human")
	two := createFixtureTask(t, f, "owner", "human")
	engine.run(context.Background(), one.ID)
	engine.run(context.Background(), two.ID)
	a, b := readTask(t, f, one.ID), readTask(t, f, two.ID)
	if a.Baseline != latest || b.Baseline != latest || a.Workspace == b.Workspace || a.Workspace == f.repo.Path {
		t.Fatal("stale or shared workspace", a.Baseline, b.Baseline, a.Workspace, b.Workspace)
	}
	if _, err := os.Stat(filepath.Join(f.repo.Path, "result.txt")); !os.IsNotExist(err) {
		t.Fatal("main workspace changed")
	}
}

func TestReviewHistorySurvivesRevisionAndSourceChanges(t *testing.T) {
	f := newFixture(t)
	c, _ := f.s.SaveCollection("owner", "project", Collection{Name: "Delivery"})
	item, err := f.s.SaveItem("owner", "project", Item{Title: "Source", Status: "ready", Collections: []string{c.ID}})
	if err != nil {
		t.Fatal(err)
	}
	task, err := f.s.Create("owner", "project", CreateTask{RequestID: id(), Title: item.Title, Item: item.ID, SourceVersion: item.ContentVersion, Execute: true})
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(f.s, &loopHost{f: f, t: t})
	engine.run(context.Background(), task.ID)
	task = readTask(t, f, task.ID)
	review := *task.Review
	item.Description = "New acceptance scope"
	item, err = f.s.SaveItem("owner", "project", item)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.Command("owner", "project", task.ID, Command{Action: "approve_and_merge", Version: task.Version, Review: review.ID, Commit: review.Commit}); err == nil {
		t.Fatal("approved stale source")
	}
	task, err = f.s.Command("owner", "project", task.ID, Command{Action: "sync_source", Version: task.Version, SourceVersion: item.ContentVersion})
	if err != nil {
		t.Fatal(err)
	}
	if task.Spec.Version != 2 || task.Review != nil || task.SourceVersion != item.ContentVersion || task.Spec.Description != item.Description {
		t.Fatalf("revision: %+v", task)
	}
	history, err := f.s.History("owner", "project", task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(history.Specs) != 2 || len(history.Reviews) != 1 || history.Reviews[0].Commit != review.Commit {
		t.Fatalf("lost history: %+v", history)
	}
	c.Deleted = true
	if _, err = f.s.SaveCollection("owner", "project", c); err != nil {
		t.Fatal(err)
	}
	board, err := f.s.Board("owner", "project")
	if err != nil {
		t.Fatal(err)
	}
	if len(board.Items[0].Collections) != 0 || board.Items[0].Task != task.ID {
		t.Fatalf("deleted collection lost task: %+v", board)
	}
}

func TestCancelQueuedTaskDoesNotCancelOtherTaskInProject(t *testing.T) {
	f := newFixture(t)
	engine := NewEngine(f.s, &loopHost{f: f, t: t})
	task := createFixtureTask(t, f, "owner", "human")
	canceled := false
	engine.active[task.Project] = activeExecution{task: "another-task", cancel: func() { canceled = true }}
	if _, err := engine.Interrupt("owner", "project", task.ID, Command{Action: "cancel", Version: task.Version}); err != nil {
		t.Fatal(err)
	}
	if canceled {
		t.Fatal("canceled another task")
	}
	if got := readTask(t, f, task.ID); got.Status != "canceled" {
		t.Fatalf("queued cancellation: %+v", got)
	}
}

type dirtyCheckHost struct{ *loopHost }

func (h dirtyCheckHost) Check(ctx context.Context, path string, c CheckCommand) (string, error) {
	return "generated files", os.WriteFile(filepath.Join(path, "unchecked.txt"), []byte("dirty"), 0600)
}
func TestChecksCannotChangeApprovedOutput(t *testing.T) {
	f := newFixture(t)
	task := createFixtureTask(t, f, "owner", "human")
	engine := NewEngine(f.s, dirtyCheckHost{&loopHost{f: f, t: t}})
	engine.run(context.Background(), task.ID)
	got := readTask(t, f, task.ID)
	if got.Status != "blocked" || got.Review != nil {
		t.Fatalf("dirty checks accepted: %+v", got)
	}
	runs, _ := f.s.Runs("owner", "project", task.ID)
	if len(runs) != 1 || len(runs[0].Checks) != 1 {
		t.Fatal("lost check evidence")
	}
}

func TestChecksCannotCompleteOutputAfterPlanningAcceptanceChanges(t *testing.T) {
	for _, delivery := range []string{"merge_branch", "worktree_output", "integration_review"} {
		t.Run(delivery, func(t *testing.T) {
			f := newFixture(t)
			item, err := f.s.SaveItem("owner", "project", Item{Title: "Deliver change", Acceptance: "Original requirement", Status: "ready"})
			if err != nil {
				t.Fatal(err)
			}
			input := CreateTask{RequestID: id(), Title: item.Title, Acceptance: item.Acceptance, Item: item.ID, SourceVersion: item.ContentVersion, Execute: true}
			if delivery == "worktree_output" {
				input.Delivery, input.Completion = delivery, "auto"
			}
			task, err := f.s.Create("owner", "project", input)
			if err != nil {
				t.Fatal(err)
			}
			host := &loopHost{f: f, t: t, integrationHuman: delivery == "integration_review"}
			engine := NewEngine(f.s, host)
			var previousReview string
			if delivery == "integration_review" {
				engine.run(t.Context(), task.ID)
				task = approveFixtureReview(t, f, task.ID)
				previousReview = task.Review.ID
			}
			target := gitTest(t, f.repo.Path, "rev-parse", task.Spec.Target)
			host.checkHook = func() error {
				item.Acceptance = "Acceptance changed during checks"
				_, err := f.s.SaveItem("owner", "project", item)
				return err
			}
			engine.run(t.Context(), task.ID)
			task = readTask(t, f, task.ID)
			if task.Status != "blocked" || !strings.Contains(task.Error, "source_changed") || gitTest(t, f.repo.Path, "rev-parse", task.Spec.Target) != target {
				t.Fatalf("stale output was accepted: %+v", task)
			}
			if (previousReview == "" && task.Review != nil) || (previousReview != "" && (task.Review == nil || task.Review.ID != previousReview)) {
				t.Fatalf("stale output replaced the review: %+v", task.Review)
			}
			r, err := f.s.run(task.Run)
			if err != nil || r.Status != "failed" || len(r.Checks) != 1 || !r.Checks[0].Passed {
				t.Fatalf("lost evidence from passing check: %+v (%v)", r, err)
			}
		})
	}
}

func TestLandingRejectsChangedTaskBranchAndOccupiedTarget(t *testing.T) {
	f := newFixture(t)
	task := createFixtureTask(t, f, "owner", "human")
	host := &loopHost{f: f, t: t}
	engine := NewEngine(f.s, host)
	engine.run(context.Background(), task.ID)
	task = readTask(t, f, task.ID)
	task, err := f.s.Command("owner", "project", task.ID, Command{Action: "approve_and_merge", Version: task.Version, Review: task.Review.ID, Commit: task.Review.Commit})
	if err != nil {
		t.Fatal(err)
	}
	before := gitTest(t, f.repo.Path, "rev-parse", "refs/heads/dev")
	gitTest(t, task.Workspace, "commit", "--allow-empty", "-m", "unreviewed")
	engine.run(context.Background(), task.ID)
	task = readTask(t, f, task.ID)
	if task.Status != "blocked" || gitTest(t, f.repo.Path, "rev-parse", "refs/heads/dev") != before {
		t.Fatalf("landed changed source: %+v", task)
	}
}

func TestReadOnlyNonGitReportRequiresHumanConfirmation(t *testing.T) {
	f := newFixture(t)
	f.repo.Path = t.TempDir()
	c, _ := f.s.Config("project")
	c.Checks = nil
	if _, err := f.s.Configure(c); err != nil {
		t.Fatal(err)
	}
	task, err := f.s.Create("owner", "project", CreateTask{RequestID: id(), Title: "Analyze a non-Git project", Delivery: "worktree_output", Execute: true})
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(f.s, readOnlyHost{f: f})
	engine.run(context.Background(), task.ID)
	task = readTask(t, f, task.ID)
	if task.Status != "review" || !task.ReadOnly || task.Result == "" {
		t.Fatalf("read-only report: %+v", task)
	}
	if _, err = f.s.Command("owner", "project", task.ID, Command{Action: "confirm", Version: task.Version}); err != nil {
		t.Fatal(err)
	}
}

func TestApprovedReadOnlyReportDoesNotRunInNewGitRepository(t *testing.T) {
	f := newFixture(t)
	card, err := f.s.SaveItem("owner", "project", Item{Title: "Summarize", Description: "Investigate the project", Acceptance: "Write a report"})
	if err != nil {
		t.Fatal(err)
	}
	config, err := f.s.Config("project")
	if err != nil {
		t.Fatal(err)
	}
	auth := WriteAuthorization{Check: func(context.Context, *sql.Tx) error { return nil }}
	task, err := f.s.CreateFromPlanningItem(t.Context(), "owner", "project", CreateTask{
		RequestID: id(), Item: card.ID, ConfigVersion: config.Version, Delivery: "worktree_output", Completion: "manual", Execute: true,
	}, card.Version, WorkspaceReadOnly, auth)
	if err != nil {
		t.Fatal(err)
	}
	// The host now sees a Git repository at the path of the previously
	// approved read-only report. Do not create a writable worktree or run a Bot.
	engine := NewEngine(f.s, readOnlyHost{f: f})
	engine.run(t.Context(), task.ID)
	task = readTask(t, f, task.ID)
	run, err := f.s.run(task.Run)
	if err != nil || run.Status != "failed" || run.Workspace != "" || run.Report != nil || !strings.Contains(task.Error, "approved task delivery") {
		t.Fatalf("changed repository mode was not blocked: %+v (%v), task %+v", run, err, task)
	}
}

func TestRunDeadlineUsesOnlyPositiveProjectAndBotLimits(t *testing.T) {
	f := newFixture(t)
	f.repo.Path = t.TempDir() // A read-only report does not need a Git worktree.
	for _, tc := range []struct {
		name               string
		project, bot, want int
	}{
		{name: "unlimited by default"},
		{name: "project limit only", project: 30, want: 30},
		{name: "bot limit only", bot: 20, want: 20},
		{name: "shorter project limit", project: 30, bot: 60, want: 30},
		{name: "shorter bot limit", project: 30, bot: 20, want: 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, err := f.s.Config("project")
			if err != nil {
				t.Fatal(err)
			}
			config.RunTimeoutSeconds = tc.project
			if _, err := f.s.Configure(config); err != nil {
				t.Fatal(err)
			}
			bot, err := f.s.Bot("owner", config.WorkBot)
			if err != nil {
				t.Fatal(err)
			}
			bot.TimeoutSeconds = tc.bot
			if _, err := f.s.SaveBot("owner", bot); err != nil {
				t.Fatal(err)
			}
			task, err := f.s.Create("owner", "project", CreateTask{RequestID: id(), Title: "Check the run deadline", Delivery: "worktree_output", Execute: true})
			if err != nil {
				t.Fatal(err)
			}
			if task.Spec.RunTimeoutSeconds != tc.project || task.Spec.StageBots["work"].TimeoutSeconds != tc.bot {
				t.Fatalf("task did not freeze the configured limits: %+v", task.Spec)
			}
			host := deadlineHost{readOnlyHost: readOnlyHost{f: f}, check: func(ctx context.Context) {
				deadline, hasDeadline := ctx.Deadline()
				if tc.want == 0 {
					if hasDeadline {
						t.Errorf("an unlimited run inherited an unexpected deadline: %v", deadline)
					}
					return
				}
				want := time.Duration(tc.want) * time.Second
				if left := time.Until(deadline); !hasDeadline || left <= want-5*time.Second || left > want {
					t.Errorf("run deadline = %v from now (set=%v), want near %v", left, hasDeadline, want)
				}
			}}
			NewEngine(f.s, host).run(context.Background(), task.ID)
			if completed := readTask(t, f, task.ID); completed.Status != "review" {
				t.Fatalf("expected the report to reach review, got %s: %s", completed.Status, completed.Error)
			}
		})
	}
}

type deadlineHost struct {
	readOnlyHost
	check func(context.Context)
}

func (h deadlineHost) Execute(ctx context.Context, t Task, r Run, bind func(string, string) error) error {
	h.check(ctx)
	return h.readOnlyHost.Execute(ctx, t, r, bind)
}

type readOnlyHost struct{ f fixture }

func (h readOnlyHost) Repository(Task) (Repository, error) { return h.f.repo, nil }
func (h readOnlyHost) Check(context.Context, string, CheckCommand) (string, error) {
	return "", fmt.Errorf("must not execute a writable check")
}
func (h readOnlyHost) Execute(ctx context.Context, t Task, r Run, bind func(string, string) error) error {
	if !t.ReadOnly {
		return fmt.Errorf("read-only policy missing")
	}
	session := id()
	if _, err := h.f.s.DB.Exec(`INSERT INTO sessions VALUES(?)`, session); err != nil {
		return err
	}
	if err := bind(session, "turn"); err != nil {
		return err
	}
	return h.f.s.BindReport(session, "turn", Report{ID: id(), Summary: "Analysis report"})
}

func TestPlanningNewItemsOnlyStartInDraftOrReady(t *testing.T) {
	f := newFixture(t)
	for _, status := range []string{"running", "review", "done", "canceled"} {
		if _, err := f.s.SaveItem("owner", "project", Item{Title: "Invalid initial state", Status: status}); err == nil {
			t.Fatalf("created a new item in %q", status)
		}
	}
	board, err := f.s.Board("owner", "project")
	if err != nil || len(board.Items) != 0 {
		t.Fatalf("rejected items were persisted: %+v %v", board.Items, err)
	}
	for _, status := range []string{"", "draft", "ready"} {
		item, err := f.s.SaveItem("owner", "project", Item{Title: "Planned work", Status: status})
		want := status
		if want == "" {
			want = "draft"
		}
		if err != nil || item.Status != want {
			t.Fatalf("create %q: %+v %v", status, item, err)
		}
		item.Status = "done"
		item, err = f.s.SaveItem("owner", "project", item)
		if err != nil || item.Status != "done" {
			t.Fatalf("could not complete existing planning item: %+v %v", item, err)
		}
	}
}

func TestPlanningImportRebuildsReferencesAndClearsExecution(t *testing.T) {
	f := newFixture(t)
	input := PlanningExport{Schema: 1, Collections: []Collection{{ID: "collection-a", Name: "First"}, {ID: "collection-b", Name: "Second"}}, Items: []Item{{ID: "item-a", Title: "Shared item", Collections: []string{"collection-a", "collection-b"}, Task: "foreign-task", Status: "running"}}, Views: []View{{ID: "view-a", Name: "Board", Type: "kanban", SchemaVersion: 1, Collections: []string{"collection-a"}, Order: []string{"item-a"}}}}
	got, err := f.s.Import("owner", "project", input)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 1 || got.Items[0].ID == "item-a" || got.Items[0].Task != "" || got.Items[0].Status != "draft" || got.Items[0].Collections[1] != got.Collections[1].ID || got.Views[0].Order[0] != got.Items[0].ID {
		t.Fatalf("import linkage: %+v", got)
	}
	input.Items[0].Collections = []string{"missing"}
	if _, err = f.s.Import("owner", "project", input); err == nil {
		t.Fatal("imported foreign reference")
	}
	board, _ := f.s.Board("owner", "project")
	if len(board.Collections) != 3 || len(board.Items) != 1 {
		t.Fatal("partial import survived rollback")
	}
}

func TestLandingInCleanOccupiedTargetUpdatesIndexAndFiles(t *testing.T) {
	f := newFixture(t)
	task := createFixtureTask(t, f, "owner", "human")
	host := &loopHost{f: f, t: t}
	engine := NewEngine(f.s, host)
	engine.run(context.Background(), task.ID)
	task = readTask(t, f, task.ID)
	task, err := f.s.Command("owner", "project", task.ID, Command{Action: "approve_and_merge", Version: task.Version, Review: task.Review.ID, Commit: task.Review.Commit})
	if err != nil {
		t.Fatal(err)
	}
	gitTest(t, f.repo.Path, "checkout", "dev")
	guarded := false
	f.repo.GuardWorktree = func(context.Context, string) (func(), error) { guarded = true; return func() {}, nil }
	host.f = f
	engine.run(context.Background(), task.ID)
	task = readTask(t, f, task.ID)
	if !guarded || task.Status != "done" || gitTest(t, f.repo.Path, "status", "--porcelain") != "" {
		t.Fatalf("occupied target: %+v", task)
	}
	if _, err = os.Stat(filepath.Join(f.repo.Path, "result.txt")); err != nil {
		t.Fatal("landed ref without updating files")
	}
}

func TestIntegrationCandidateRequiresNewApprovalAndKeepsSource(t *testing.T) {
	f := newFixture(t)
	host := &loopHost{f: f, t: t, integrationHuman: true}
	engine := NewEngine(f.s, host)
	task := createFixtureTask(t, f, "owner", "human")
	engine.run(context.Background(), task.ID)
	task = readTask(t, f, task.ID)
	source := task.Review.Commit
	task, err := f.s.Command("owner", "project", task.ID, Command{Action: "approve_and_merge", Version: task.Version, Review: task.Review.ID, Commit: source})
	if err != nil {
		t.Fatal(err)
	}
	original := gitTest(t, f.repo.Path, "rev-parse", "refs/heads/dev")
	engine.run(context.Background(), task.ID)
	task = readTask(t, f, task.ID)
	if task.Status != "review" || task.Review.Kind != "integration" || task.Review.SourceCommit != source || gitTest(t, f.repo.Path, "rev-parse", "refs/heads/dev") != original {
		t.Fatalf("candidate was not held: %+v", task)
	}
	task, err = f.s.Command("owner", "project", task.ID, Command{Action: "approve_and_merge", Version: task.Version, Review: task.Review.ID, Commit: task.Review.Commit})
	if err != nil {
		t.Fatal(err)
	}
	engine.run(context.Background(), task.ID)
	task = readTask(t, f, task.ID)
	if task.Status != "done" || gitTest(t, f.repo.Path, "rev-parse", task.Branch) != source || host.work != 1 || host.merges != 2 {
		t.Fatalf("candidate approval did not land: %+v", task)
	}
	history, err := f.s.History("owner", "project", task.ID)
	if err != nil || len(history.Reviews) != 2 || len(history.Decisions) != 2 {
		t.Fatalf("lost review chain: %+v %v", history, err)
	}
}

func TestChangedIntegrationCandidateNeedsNewApproval(t *testing.T) {
	for _, targetAdvanced := range []bool{false, true} {
		t.Run(fmt.Sprintf("target_advanced_%t", targetAdvanced), func(t *testing.T) {
			f := newFixture(t)
			ctx := t.Context()
			host := &loopHost{f: f, t: t, integrationHuman: true}
			engine := NewEngine(f.s, host)
			task := createFixtureTask(t, f, "owner", "human")
			engine.run(ctx, task.ID)
			task = approveFixtureReview(t, f, task.ID)
			engine.run(ctx, task.ID)
			task = readTask(t, f, task.ID)
			if task.Status != "review" || task.Review.Kind != "integration" {
				t.Fatalf("first integration candidate not sealed: %+v", task)
			}
			approved := *task.Review
			target := gitTest(t, f.repo.Path, "rev-parse", task.Spec.Target)
			var nextTarget string
			if targetAdvanced {
				gitTest(t, f.repo.Path, "checkout", "dev")
				if err := os.WriteFile(filepath.Join(f.repo.Path, "upstream.txt"), []byte("new target content\n"), 0600); err != nil {
					t.Fatal(err)
				}
				gitTest(t, f.repo.Path, "add", "upstream.txt")
				gitTest(t, f.repo.Path, "commit", "-m", "target advanced")
				nextTarget = gitTest(t, f.repo.Path, "rev-parse", "HEAD")
				gitTest(t, f.repo.Path, "checkout", "user-work")
				target = nextTarget
			}
			task = approveFixtureReview(t, f, task.ID)
			host.mergeHook = func(current Task, r Run) error {
				if head := gitTest(t, r.Workspace, "rev-parse", "HEAD"); head != approved.Commit {
					t.Fatalf("integration resumed from %s, want approved candidate %s", head, approved.Commit)
				}
				if targetAdvanced {
					gitTest(t, r.Workspace, "merge", "--no-edit", current.Merge.Baseline)
				}
				if err := os.WriteFile(filepath.Join(r.Workspace, "extra.txt"), []byte("unapproved until re-reviewed\n"), 0600); err != nil {
					return err
				}
				gitTest(t, r.Workspace, "add", "extra.txt")
				gitTest(t, r.Workspace, "commit", "-m", "extra changes")
				return nil
			}
			engine.run(ctx, task.ID)
			task = readTask(t, f, task.ID)
			if task.Status != "review" || task.Review.Kind != "integration" || task.Review.Commit == approved.Commit || task.Review.Decision != "" || task.Review.ApprovedBy != "" || task.Review.SourceCommit != approved.SourceCommit {
				t.Fatalf("changed candidate did not require a new approval: %+v", task)
			}
			if actual := gitTest(t, f.repo.Path, "rev-parse", task.Spec.Target); actual != target {
				t.Fatalf("unapproved candidate advanced target to %s", actual)
			}
			wantBase := approved.Commit
			if targetAdvanced {
				wantBase = nextTarget
			}
			if task.Review.Base != wantBase || task.Review.Target != target {
				t.Fatalf("wrong integration review comparison: %+v", task.Review)
			}
			diff, err := f.repo.ReviewDiff(ctx, task)
			if err != nil || !strings.Contains(diff, "extra.txt") || strings.Contains(diff, "result.txt") != targetAdvanced || strings.Contains(diff, "upstream.txt") {
				t.Fatalf("wrong diff against %s: %q (%v)", wantBase, diff, err)
			}
			if _, err := f.s.Command("owner", "project", task.ID, Command{Action: "approve_and_merge", Version: task.Version, Review: approved.ID, Commit: approved.Commit}); !errors.Is(err, ErrConflict) {
				t.Fatalf("old approval was accepted: %v", err)
			}
			// Agent review policy can be active with no unattended authorization,
			// for example after the merge Bot was changed and output re-sealed.
			_, err = f.s.mutate(task.ID, task.Version, "test.clear_automation", "host", func(tx *sql.Tx, current *Task) error {
				current.Spec.ReviewPolicy, current.Spec.AutoMergeBy = "agent", ""
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			task = readTask(t, f, task.ID)
			if _, err := f.s.Command("owner", "project", task.ID, Command{Action: "authorize_automation", Version: task.Version}); !errors.Is(err, ErrPermission) {
				t.Fatalf("automation bypassed human integration approval: %v", err)
			}
			candidate := task.Review.Commit
			task = approveFixtureReview(t, f, task.ID)
			host.mergeHook = nil
			engine.run(ctx, task.ID)
			task = readTask(t, f, task.ID)
			if task.Status != "done" || gitTest(t, f.repo.Path, "rev-parse", task.Spec.Target) != candidate {
				t.Fatalf("did not land the exact newly approved candidate: %+v", task)
			}
		})
	}
}

func approveFixtureReview(t *testing.T, f fixture, key string) Task {
	t.Helper()
	task := readTask(t, f, key)
	if task.Review == nil {
		t.Fatalf("missing review: %+v", task)
	}
	task, err := f.s.Command("owner", "project", task.ID, Command{Action: "approve_and_merge", Version: task.Version, Review: task.Review.ID, Commit: task.Review.Commit})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func TestLandingRecoveryVerifiesRefWithoutReexecution(t *testing.T) {
	f := newFixture(t)
	host := &loopHost{f: f, t: t}
	engine := NewEngine(f.s, host)
	task := createFixtureTask(t, f, "owner", "agent")
	for i := 0; i < 3; i++ {
		engine.run(context.Background(), task.ID)
	}
	task = readTask(t, f, task.ID)
	if task.Status != "done" {
		t.Fatalf("%+v", task)
	}
	_, err := f.s.mutate(task.ID, 0, "test.crash", "host", func(tx *sql.Tx, current *Task) error {
		current.Status = "running"
		current.Phase = "landing"
		current.Merge.Landing = true
		current.Merge.Landed = false
		run, _ := json.Marshal(Run{ID: current.Run, Task: current.ID, Kind: "merge", Status: "running"})
		_, e := tx.Exec(`UPDATE project_task_runs SET status='running',body=? WHERE id=?`, string(run), current.Run)
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	engine.recover(context.Background())
	task = readTask(t, f, task.ID)
	if task.Status != "done" || !task.Merge.Landed || host.merges != 1 {
		t.Fatalf("recovery repeated execution: %+v", task)
	}
}

func TestLandingFailureRecoversWithoutRepeatingGitWrite(t *testing.T) {
	for _, mode := range []string{"verification", "database", "unwritten"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			ctx := t.Context()
			host := &loopHost{f: f, t: t}
			engine := NewEngine(f.s, host)
			task := createFixtureTask(t, f, "owner", "human")
			engine.run(ctx, task.ID)
			task = approveFixtureReview(t, f, task.ID)
			original := gitTest(t, f.repo.Path, "rev-parse", task.Spec.Target)
			if mode == "database" {
				if _, err := f.s.DB.Exec(`CREATE TRIGGER reject_landing_summary BEFORE UPDATE ON project_tasks WHEN OLD.status='running' AND NEW.status='done' BEGIN SELECT RAISE(ABORT, 'cannot save landing summary'); END`); err != nil {
					t.Fatal(err)
				}
			}
			writes := 0
			unreadable := false
			git := f.repo.Git
			host.f.repo.Git = func(ctx context.Context, path string, args ...string) (string, error) {
				if args[0] == "update-ref" {
					writes++
					if mode == "unwritten" {
						return "", errors.New("cannot lock target ref")
					}
					unreadable = mode == "verification"
				}
				if unreadable && args[0] == "rev-parse" && args[len(args)-1] == task.Spec.Target+"^{commit}" {
					return "", errors.New("target temporarily unreadable")
				}
				return git(ctx, path, args...)
			}
			engine.run(ctx, task.ID)
			task = readTask(t, f, task.ID)
			actual := gitTest(t, f.repo.Path, "rev-parse", task.Spec.Target)
			if writes != 1 || task.Status != "blocked" || task.Phase != "landing" || !task.landingPending() || len(task.Available) != 0 {
				t.Fatalf("landing failure lost its journal or exposed retry: %+v (Git writes=%d)", task, writes)
			}
			if _, err := f.s.Command("owner", "project", task.ID, Command{Action: "continue", Version: task.Version}); !errors.Is(err, ErrPermission) {
				t.Fatalf("retry allowed before reconciling: %v", err)
			}
			switch mode {
			case "verification":
				engine.recoverLandings(ctx)
				if got := readTask(t, f, task.ID); !got.landingPending() || len(got.Available) != 0 {
					t.Fatalf("unreadable ref released an unverified attempt: %+v", got)
				}
				unreadable = false
				// A later external fast-forward still contains the landed candidate.
				tree := gitTest(t, f.repo.Path, "rev-parse", actual+"^{tree}")
				advanced := gitTest(t, f.repo.Path, "commit-tree", tree, "-p", actual, "-m", "external fast-forward")
				gitTest(t, f.repo.Path, "update-ref", task.Spec.Target, advanced, actual)
				actual = advanced
				engine.recoverLandings(ctx) // live reconciliation
			case "database":
				if _, err := f.s.DB.Exec(`DROP TRIGGER reject_landing_summary`); err != nil {
					t.Fatal(err)
				}
				// Upgrade compatibility: old failure handling left this combination.
				_, err := f.s.mutate(task.ID, 0, "test.legacy_failure", "host", func(tx *sql.Tx, current *Task) error {
					current.Phase = ""
					r, err := loadRun(tx, current.Run)
					if err != nil {
						return err
					}
					r.Status, r.Error = "failed", "legacy failure"
					return saveRun(tx, r)
				})
				if err != nil {
					t.Fatal(err)
				}
				engine = NewEngine(f.s, host)
				engine.recover(ctx) // startup reconciliation
			case "unwritten":
				// An unrelated target tip cannot prove either outcome.
				tree := gitTest(t, f.repo.Path, "rev-parse", original+"^{tree}")
				unrelated := gitTest(t, f.repo.Path, "commit-tree", tree, "-p", original, "-m", "other target change")
				gitTest(t, f.repo.Path, "update-ref", task.Spec.Target, unrelated, original)
				engine.recoverLandings(ctx)
				if got := readTask(t, f, task.ID); !got.landingPending() || len(got.Available) != 0 {
					t.Fatalf("unrelated tip released an unverified attempt: %+v", got)
				}
				gitTest(t, f.repo.Path, "update-ref", task.Spec.Target, original, unrelated)
				engine.recoverLandings(ctx)
			}
			engine.recoverLandings(ctx) // Reconciliation is idempotent.
			task = readTask(t, f, task.ID)
			run, err := f.s.run(task.Run)
			if err != nil || task.landingPending() || run.Merge == nil || run.Merge.Landing || writes != 1 || host.merges != 1 || gitTest(t, f.repo.Path, "rev-parse", task.Spec.Target) != actual {
				t.Fatalf("invalid recovery or repeated Git write: task=%+v run=%+v writes=%d err=%v", task, run, writes, err)
			}
			if mode == "unwritten" {
				if actual != original || task.Status != "blocked" || !contains(task.Available, "continue") || run.Status != "failed" {
					t.Fatalf("unchanged target did not permit explicit retry: task=%+v run=%+v", task, run)
				}
			} else if actual == original || task.Status != "done" || task.Error != "" || run.Status != "completed" || run.Error != "" || !run.Merge.Landed {
				t.Fatalf("landed candidate not recovered: task=%+v run=%+v", task, run)
			}
		})
	}
}

func TestChangingStageBotResealsOutputAndRevokesApproval(t *testing.T) {
	f := newFixture(t)
	host := &loopHost{f: f, t: t}
	engine := NewEngine(f.s, host)
	task := createFixtureTask(t, f, "owner", "human")
	engine.run(context.Background(), task.ID)
	task = readTask(t, f, task.ID)
	old := *task.Review
	bot, err := f.s.SaveBot("owner", Bot{Name: "Another integrator", Backend: model.BackendCodex, Permission: "ask", Roles: []string{"merge"}})
	if err != nil {
		t.Fatal(err)
	}
	task, err = f.s.Command("owner", "project", task.ID, Command{Action: "change_bot", Version: task.Version, Stage: "merge", Bot: BotSelection{ID: bot.ID, Version: bot.Version}, Feedback: "Use the specialist"})
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != "review" || task.Review.ID == old.ID || task.Review.Commit != old.Commit || task.Review.SpecVersion != 2 || task.Review.ApprovedBy != "" || task.Spec.AutoMergeBy != "" {
		t.Fatalf("output was not re-sealed: %+v", task)
	}
	if _, err = f.s.Command("owner", "project", task.ID, Command{Action: "approve_and_merge", Version: task.Version, Review: old.ID, Commit: old.Commit}); !errors.Is(err, ErrConflict) {
		t.Fatal("old review authorized merge", err)
	}
}

func TestProjectBotBindingsRestrictStagesWithoutChangingSharedBot(t *testing.T) {
	f := newFixture(t)
	c, _ := f.s.Config("project")
	b, _ := f.s.Bot("owner", c.WorkBot)
	c.BotBindings = []BotBinding{{Bot: b.ID, Roles: []string{"work"}}}
	var err error
	c, err = f.s.Configure(c)
	if err != nil {
		t.Fatal(err)
	}
	bots, err := f.s.ProjectBots("member", "project")
	if err != nil || len(bots) != 1 || len(bots[0].Roles) != 1 || bots[0].Roles[0] != "work" {
		t.Fatalf("stage projection: %+v %v", bots, err)
	}
	if _, err = f.s.ResolveBots("member", "project", ExecutionOptions{Delivery: "merge_branch", ReviewPolicy: "human"}); err == nil {
		t.Fatal("unbound merge stage accepted")
	}
	resolution, err := f.s.ResolveBots("member", "project", ExecutionOptions{Delivery: "worktree_output", ReviewPolicy: "human"})
	if err != nil || resolution.Bots["work"].ID != b.ID {
		t.Fatal("bound development unavailable", err)
	}
	task, err := f.s.Create("member", "project", CreateTask{RequestID: model.NewID(), Title: "Report", Delivery: "worktree_output"})
	if err != nil {
		t.Fatal(err)
	}
	c.BotBindings = []BotBinding{}
	if _, err = f.s.Configure(c); err != nil {
		t.Fatal(err)
	}
	if err = f.s.frozenBotAvailable(task, "work"); err == nil {
		t.Fatal("revoked project binding retained execution")
	}
	unchanged, _ := f.s.Bot("owner", b.ID)
	if unchanged.Version != b.Version || len(unchanged.Roles) != 3 {
		t.Fatal("project binding changed shared Bot")
	}
}

func TestPlanningCopyOnlyCopiesReferencesAndPrivateViews(t *testing.T) {
	f := newFixture(t)
	board, _ := f.s.Board("owner", "project")
	source := board.Collections[0]
	item, err := f.s.SaveItem("owner", "project", Item{Title: "Shared work", Collections: []string{source.ID}})
	if err != nil {
		t.Fatal(err)
	}
	copy, err := f.s.CopyCollection("owner", "project", source.ID, source.Version)
	if err != nil {
		t.Fatal(err)
	}
	board, _ = f.s.Board("owner", "project")
	if len(board.Items) != 1 || !contains(board.Items[0].Collections, copy.ID) || board.Items[0].ContentVersion != item.ContentVersion {
		t.Fatalf("copy changed requirements: %+v", board)
	}
	view, err := f.s.SaveView("owner", "project", View{Name: "My table", SchemaVersion: 1, Type: "table", Group: "priority", Sort: "title", Columns: []string{"title", "priority"}, Order: []string{item.ID}})
	if err != nil {
		t.Fatal(err)
	}
	other, _ := f.s.Board("member", "project")
	if len(other.Views) != 0 {
		t.Fatal("private view leaked")
	}
	view.Deleted = true
	if _, err = f.s.SaveView("owner", "project", view); err != nil {
		t.Fatal(err)
	}
	board, _ = f.s.Board("owner", "project")
	if len(board.Views) != 0 {
		t.Fatal("deleted view survived")
	}
}

func TestPlanningCopyPreservesStoredStateOfTaskItems(t *testing.T) {
	f := newFixture(t)
	board, err := f.s.Board("owner", "project")
	if err != nil {
		t.Fatal(err)
	}
	source := board.Collections[0]
	engine := NewEngine(f.s, &loopHost{f: f, t: t})
	items := map[string]Item{}
	for _, status := range []string{"running", "review"} {
		item, err := f.s.SaveItem("owner", "project", Item{Title: status, Status: "ready", Collections: []string{source.ID}})
		if err != nil {
			t.Fatal(err)
		}
		task, err := f.s.Create("owner", "project", CreateTask{RequestID: id(), Title: item.Title, Item: item.ID, SourceVersion: item.ContentVersion, Execute: true})
		if err != nil {
			t.Fatal(err)
		}
		if status == "review" {
			engine.run(t.Context(), task.ID)
		}
		items[item.ID] = item
	}
	copied, err := f.s.CopyCollection("owner", "project", source.ID, source.Version)
	if err != nil {
		t.Fatal(err)
	}
	board, err = f.s.Board("owner", "project")
	if err != nil || len(board.Items) != len(items) {
		t.Fatalf("board: %+v (%v)", board, err)
	}
	for _, projected := range board.Items {
		before := items[projected.ID]
		if projected.Status != before.Title || projected.Task == "" || !contains(projected.Collections, copied.ID) {
			t.Fatalf("lost projected task or membership: %+v", projected)
		}
		projected.Acceptance = "Edit a copied item's requirements"
		saved, err := f.s.SaveItem("owner", "project", projected)
		if err != nil || saved.Status != before.Status || saved.Task != "" || saved.ContentVersion != before.ContentVersion+1 {
			t.Fatalf("copy persisted execution fields: %+v (%v)", saved, err)
		}
	}
}

func TestBotGrantsSeparateUseInspectionMaintenanceAndSharing(t *testing.T) {
	f := newFixture(t)
	b, err := f.s.SaveBot("owner", Bot{Name: "Private specialist", Backend: model.BackendCodex, Permission: "ask", Prompt: "restricted", Roles: []string{"work"}, Grants: []BotGrant{{User: "member", Use: true}}})
	if err != nil {
		t.Fatal(err)
	}
	visible, err := f.s.Bot("member", b.ID)
	if err != nil || visible.Prompt != "" {
		t.Fatal("use grant disclosed prompt", err)
	}
	visible.Name = "overwrite"
	if _, err = f.s.SaveBot("member", visible); !errors.Is(err, ErrPermission) {
		t.Fatal("use grant allowed maintenance", err)
	}
	b.Grants[0].Inspect = true
	b.Grants[0].Maintain = true
	b, err = f.s.SaveBot("owner", b)
	if err != nil {
		t.Fatal(err)
	}
	visible, err = f.s.Bot("member", b.ID)
	if err != nil || visible.Prompt != "restricted" {
		t.Fatal("inspect grant failed", err)
	}
	visible.Name = "Maintained specialist"
	visible, err = f.s.SaveBot("member", visible)
	if err != nil || visible.Owner != "owner" || visible.UpdatedBy != "member" || visible.UpdatedAt == 0 {
		t.Fatal("maintenance changed ownership", err)
	}
	visible.Grants = append(visible.Grants, BotGrant{User: "reader", Use: true})
	if _, err = f.s.SaveBot("member", visible); !errors.Is(err, ErrPermission) {
		t.Fatal("maintainer widened grants", err)
	}
	versions, err := f.s.BotVersions("member", b.ID)
	if err != nil || len(versions) != 3 {
		t.Fatal("version history", err, len(versions))
	}
	imported, err := f.s.ImportBot("member", b)
	if err != nil || imported.ID == b.ID || !imported.Disabled || len(imported.Grants) != 0 || len(imported.Projects) != 0 {
		t.Fatal("import retained authority", err)
	}
}

type revocationHost struct {
	loopHost
	started chan struct{}
}

func (h *revocationHost) Execute(ctx context.Context, t Task, r Run, bind func(string, string) error) error {
	session := id()
	if _, err := h.f.s.DB.Exec(`INSERT INTO sessions VALUES(?)`, session); err != nil {
		return err
	}
	if err := bind(session, "active-turn"); err != nil {
		return err
	}
	close(h.started)
	<-ctx.Done()
	return ctx.Err()
}
func TestActiveBotRevocationStopsRunAndRejectsLateReport(t *testing.T) {
	f := newFixture(t)
	host := &revocationHost{loopHost: loopHost{f: f, t: t}, started: make(chan struct{})}
	engine := NewEngine(f.s, host)
	task := createFixtureTask(t, f, "owner", "human")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	engine.dispatch(ctx)
	select {
	case <-host.started:
	case <-time.After(5 * time.Second):
		t.Fatal("run did not start")
	}
	active := readTask(t, f, task.ID)
	runs, _ := f.s.Runs("owner", "project", task.ID)
	bot, err := f.s.Bot("owner", active.Spec.StageBots["work"].ID)
	if err != nil {
		t.Fatal(err)
	}
	bot.Disabled = true
	if _, err = f.s.SaveBot("owner", bot); err != nil {
		t.Fatal(err)
	}
	engine.dispatch(ctx)
	stopped := make(chan struct{})
	go func() { engine.workers.Wait(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("revocation did not stop execution")
	}
	task = readTask(t, f, task.ID)
	if task.Status != "blocked" || task.Workspace == "" {
		t.Fatalf("lost revoked task: %+v", task)
	}
	if err = f.s.BindReport(runs[0].Session, "active-turn", Report{ID: id(), Summary: "late output"}); err == nil {
		t.Fatal("late report survived revocation")
	}
}

func TestChecklistExtractionIsExplicitAtomicAndIdempotent(t *testing.T) {
	f := newFixture(t)
	board, _ := f.s.Board("owner", "project")
	input := ExtractItems{RequestID: id(), Collection: board.Collections[0].ID, Markdown: "- [ ] First requirement\n- [x] Second requirement\nPlain text"}
	first, err := f.s.ExtractItems("owner", "project", input)
	if err != nil || len(first) != 2 {
		t.Fatal(first, err)
	}
	second, err := f.s.ExtractItems("owner", "project", input)
	if err != nil || second[0].ID != first[0].ID {
		t.Fatal("extraction repeated", err)
	}
	input.Markdown = "- [ ] Changed"
	if _, err = f.s.ExtractItems("owner", "project", input); !errors.Is(err, ErrConflict) {
		t.Fatal("idempotency mismatch", err)
	}
	board, _ = f.s.Board("owner", "project")
	tasks, _ := f.s.Tasks("owner", "project")
	if len(board.Items) != 2 || len(tasks) != 0 || board.Items[0].Status != "draft" || board.Items[1].Status != "draft" {
		t.Fatal("checklist started execution or marked completion")
	}
}
