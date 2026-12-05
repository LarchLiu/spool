package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/internal/taskflow"
)

func (a *App) taskStore() *taskflow.Store {
	return &taskflow.Store{DB: a.store.db, Access: a.store, Changed: func() { a.store.changes.publish(changeNavigation) }}
}

func (a *App) validateTaskExecution(ctx context.Context, project string, spec taskflow.Spec, checkRefs bool) (taskflow.WorkspaceMode, error) {
	p, err := a.store.Project(project)
	if err != nil {
		return "", err
	}
	directory, err := agent.WorkingDirectory(p.Path)
	if err != nil || p.Path == "" {
		return "", fmt.Errorf("project directory is unavailable")
	}
	root, _ := gitWorkspace(directory)
	_, gitErr := readWorkspaceGit(ctx, directory, 4096, "rev-parse", "--git-common-dir")
	if err := ctx.Err(); err != nil {
		return "", err
	}
	mode := taskflow.WorkspaceGit
	if gitErr != nil {
		mode = taskflow.WorkspaceReadOnly
	}
	if spec.WorkspaceMode != "" && spec.WorkspaceMode != mode {
		return "", taskflow.ErrConflict
	}
	readOnly := mode == taskflow.WorkspaceReadOnly
	if readOnly {
		if root != "" || spec.Delivery == "merge_branch" {
			return "", fmt.Errorf("Task requires a Git repository with a configured remote")
		}
		if spec.Completion == "auto" {
			return "", fmt.Errorf("Non-Git reports require human confirmation")
		}
	} else {
		if err := spec.ValidateRepositoryConfig(); err != nil {
			return "", err
		}
		// The broad capability hint avoids a separate probe for every ref.
		// Preflight and creation verify the selected local repository settings
		// without fetching or contacting the remote.
		if checkRefs {
			if _, err := readWorkspaceGit(ctx, directory, 4096, "remote", "get-url", "--", spec.Remote); err != nil {
				return "", fmt.Errorf("Configured remote is unavailable")
			}
			if _, err := readWorkspaceGit(ctx, directory, 4096, "check-ref-format", spec.Upstream); err != nil {
				return "", fmt.Errorf("Configure remote, full upstream and target branch references")
			}
			if _, err := readWorkspaceGit(ctx, directory, 4096, "show-ref", "--verify", "--quiet", "--", spec.Target); err != nil {
				return "", fmt.Errorf("Local target branch is unavailable")
			}
		}
	}
	agents, err := a.store.Agents()
	if err != nil {
		return "", err
	}
	for _, role := range []string{"work", "review", "merge"} {
		bot, ok := spec.StageBots[role]
		if !ok {
			continue
		}
		if err := validateTaskBackend(agents, bot, readOnly || role == "review"); err != nil {
			return "", err
		}
	}
	return mode, ctx.Err()
}

func (s *Store) ConfigureProjectTasks(c taskflow.ProjectConfig) (taskflow.ProjectConfig, error) {
	return (&taskflow.Store{DB: s.db, Access: s, Changed: func() { s.changes.publish(changeNavigation) }}).Configure(c)
}

func (s *Store) ProjectTaskConfig(project string) (taskflow.ProjectConfig, error) {
	return (&taskflow.Store{DB: s.db, Access: s}).Config(project)
}

func (s *Store) ManagedBots() ([]taskflow.Bot, error) {
	return (&taskflow.Store{DB: s.db, Access: s}).ManagedBots()
}

func (s *Store) ManagedBotVersions(id string) ([]taskflow.Bot, error) {
	return (&taskflow.Store{DB: s.db, Access: s}).ManagedBotVersions(id)
}

func (s *Store) SaveManagedBot(bot taskflow.Bot, imported bool) (taskflow.Bot, error) {
	if err := s.validateTaskBot(bot); err != nil {
		return taskflow.Bot{}, err
	}
	return (&taskflow.Store{DB: s.db, Access: s, Changed: func() { s.changes.publish(changeNavigation) }}).SaveManagedBot(bot, imported)
}

func (a *App) startProjectTasks() {
	ctx, cancel := context.WithCancel(context.Background())
	a.projectTaskStop = cancel
	a.projectTaskDone = make(chan struct{})
	a.projectTasks = taskflow.NewEngine(a.taskStore(), projectTaskHost{a})
	go func() { defer close(a.projectTaskDone); a.projectTasks.Serve(ctx) }()
}

type projectTaskHost struct{ app *App }

func (h projectTaskHost) Repository(t taskflow.Task) (taskflow.Repository, error) {
	p, err := h.app.store.Project(t.Project)
	return taskflow.Repository{Path: p.Path, Root: h.app.store.Root(), Git: projectTaskGit, Lock: h.app.beginWorkspaceGit, GuardWorktree: h.guardWorktree}, err
}
func (h projectTaskHost) guardWorktree(ctx context.Context, path string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a := h.app
	a.turnMu.Lock()
	release := func() { a.turnMu.Unlock() }
	rows, err := a.store.db.Query(`SELECT id FROM sessions WHERE status='running'`)
	if err != nil {
		release()
		return nil, err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			break
		}
		ids = append(ids, id)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		release()
		return nil, err
	}
	target, _ := filepath.EvalSymlinks(path)
	managed := false
	projects, e := a.store.db.Query(`SELECT path FROM projects WHERE archived=0`)
	if e != nil {
		release()
		return nil, e
	}
	for projects.Next() {
		var candidate string
		if e = projects.Scan(&candidate); e != nil {
			break
		}
		resolved, resolveErr := filepath.EvalSymlinks(candidate)
		if resolveErr == nil && resolved == target {
			managed = true
		}
	}
	if e == nil {
		e = projects.Err()
	}
	projects.Close()
	if e != nil {
		release()
		return nil, e
	}
	if !managed {
		release()
		return nil, fmt.Errorf("target_busy: target worktree is not registered with this host")
	}
	for _, id := range ids {
		chat, ok := a.store.Get(id)
		if !ok {
			continue
		}
		directory, e := a.store.sessionDirectory(chat)
		if e != nil {
			release()
			return nil, e
		}
		resolved, _ := filepath.EvalSymlinks(directory)
		if resolved == target {
			release()
			return nil, fmt.Errorf("target_busy: a session is writing in the target worktree")
		}
	}
	return release, nil
}
func projectTaskGit(ctx context.Context, directory string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	base := []string{"-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=", "-c", "color.ui=false"}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
	cmd.Dir = directory
	configureWorkspaceGitCommand(cmd)
	cmd.WaitDelay = time.Second
	for _, value := range os.Environ() {
		if !strings.HasPrefix(value, "GIT_") {
			cmd.Env = append(cmd.Env, value)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0")
	output := &gitOperationOutput{}
	cmd.Stdout = output
	cmd.Stderr = output
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("Git operation failed: %s", output.diagnostic(err))
	}
	return strings.TrimSpace(string(output.body)), nil
}
func (h projectTaskHost) Check(ctx context.Context, directory string, check taskflow.CheckCommand) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if len(check.Args) == 0 {
		return "", fmt.Errorf("Missing check command")
	}
	cmd := exec.CommandContext(ctx, check.Args[0], check.Args[1:]...)
	cmd.Dir = directory
	configureWorkspaceGitCommand(cmd)
	cmd.WaitDelay = time.Second
	out := &gitOperationOutput{}
	cmd.Stdout = out
	cmd.Stderr = out
	err := cmd.Run()
	return string(out.body), err
}

func (h projectTaskHost) Execute(ctx context.Context, t taskflow.Task, r taskflow.Run, bind func(string, string) error) error {
	a := h.app
	if !a.store.CanCreateChat(t.Owner, t.Project) {
		return taskflow.ErrPermission
	}
	readOnly := r.Kind == "review" || t.ReadOnly
	agents, err := a.store.Agents()
	if err != nil {
		return err
	}
	if err = validateTaskBackend(agents, r.Bot, readOnly); err != nil {
		return err
	}
	options := chatmodel.CodexOptions{Model: r.Bot.Model, ReasoningEffort: r.Bot.Effort}
	chat, err := a.createProjectTaskSession(t, r)
	if err != nil {
		return err
	}
	permissions, err := a.permissionCatalog(ctx, chat)
	if err != nil {
		return err
	}
	mode := r.Bot.Permission
	if mode == "" {
		mode = permissions.Default
	}
	if err = permissions.Validate(mode); err != nil {
		return err
	}
	snapshot := taskflow.ExecutionSnapshot{User: t.Owner, Model: r.Bot.Model, Effort: r.Bot.Effort, Permission: mode, ReadOnly: r.Kind == "review" || t.ReadOnly}
	if snapshot.ReadOnly {
		snapshot.Reason = "Native Codex read-only sandbox; permission escalation denied"
	}
	if err = a.taskStore().RecordExecution(r.ID, snapshot); err != nil {
		return err
	}
	defer func() {
		if latest, ok := a.store.Get(chat.ID); ok {
			for _, turn := range latest.Turns {
				if turn.Model != "" {
					snapshot.Model = turn.Model
				}
				if turn.ReasoningEffort != "" {
					snapshot.Effort = turn.ReasoningEffort
				}
			}
			_ = a.taskStore().RecordExecution(r.ID, snapshot)
		}
	}()
	identity := authIdentity{User: User{ID: t.Owner}}
	if users, e := a.store.Users(); e == nil {
		for _, u := range users {
			if u.ID == t.Owner {
				identity.User = u
				break
			}
		}
	}
	turnCtx, cancelTurn := context.WithCancel(ctx)
	reports := &taskRunCodeModeUpload{run: r.ID}
	defer func() {
		cancelTurn()
		reports.mu.Lock()
		reports.closed = true
		reports.chunks = nil
		reports.mu.Unlock()
	}()
	turnCtx = context.WithValue(turnCtx, taskRunCodeModeUploadKey{}, reports)
	done := make(chan error, 1)
	var bindErr error
	input := messageInput{userID: t.Owner, agentIdentity: &identity, Message: taskflow.Prompt(t, r), PermissionMode: mode, agentStarted: func(turn string) {
		reports.turn = turn
		bindErr = bind(chat.ID, turn)
		if bindErr == nil {
			bindErr = a.taskStore().RecordExecution(r.ID, snapshot)
		}
		if bindErr != nil {
			cancelTurn()
		}
	}}
	if err = a.startTurnWithContext(turnCtx, chat, input, options, func(err error) { done <- err }); err != nil {
		return err
	}
	// Cancellation propagates to the bound turn; the slot remains occupied
	// until that turn has been persisted and the one-shot provider is reaped.
	err = <-done
	if bindErr != nil {
		return bindErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (a *App) createProjectTaskSession(t taskflow.Task, r taskflow.Run) (chatmodel.Session, error) {
	if !a.store.CanCreateChat(t.Owner, t.Project) {
		return chatmodel.Session{}, taskflow.ErrPermission
	}
	chat := chatmodel.Session{ID: chatmodel.NewID(), UserID: t.Owner, ProjectID: t.Project, Title: t.Spec.Title + " · " + r.Kind + " · " + r.Bot.Name, Backend: r.Bot.Backend, CreatedAt: time.Now().UnixMilli(), UpdatedAt: time.Now().UnixMilli(), Status: chatmodel.StatusReady, OriginKind: "project_task", TaskID: t.ID, SessionRole: r.Kind}
	tx, err := a.store.db.Begin()
	if err != nil {
		return chat, err
	}
	defer tx.Rollback()
	var body string
	if err = tx.QueryRow(`SELECT body FROM project_task_runs WHERE id=? AND task_id=? AND status='running' AND session_id IS NULL`, r.ID, t.ID).Scan(&body); err != nil {
		return chat, err
	}
	var current taskflow.Run
	if err = json.Unmarshal([]byte(body), &current); err != nil {
		return chat, err
	}
	if err = insertSession(tx, chat); err != nil {
		return chat, err
	}
	if _, err = tx.Exec(`INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, chat.ID, r.Workspace); err != nil {
		return chat, err
	}
	current.Session = chat.ID
	encoded, err := json.Marshal(current)
	if err != nil {
		return chat, err
	}
	if _, err = tx.Exec(`UPDATE project_task_runs SET session_id=?,body=? WHERE id=?`, chat.ID, string(encoded), r.ID); err != nil {
		return chat, err
	}
	err = a.store.notify(tx.Commit(), changeNavigation)
	return chat, err
}

func projectTaskRoute(path string) bool {
	parts := strings.Split(strings.TrimPrefix(path, "/api/projects/"), "/")
	return strings.HasPrefix(path, "/api/projects/") && len(parts) >= 2 && (parts[1] == "bots" || parts[1] == "tasks" || parts[1] == "task-sessions" || parts[1] == "task-config" || parts[1] == "task-members" || parts[1] == "task-repository" || parts[1] == "capabilities")
}
func taskResponse(w http.ResponseWriter, value any, err error) {
	if err != nil {
		status := http.StatusUnprocessableEntity
		if errors.Is(err, taskflow.ErrNotFound) {
			status = 404
		}
		if errors.Is(err, taskflow.ErrPermission) {
			status = 403
		}
		if errors.Is(err, taskflow.ErrConflict) {
			status = 409
		}
		apiError(w, status, err.Error())
		return
	}
	apiJSON(w, 200, value)
}

func (a *App) taskFlowRoute(w http.ResponseWriter, r *http.Request, identity authIdentity, path string) {
	s := a.taskStore()
	user := identity.User.ID
	if (path == "/api/bots" || strings.HasPrefix(path, "/api/bots/")) && r.Method != http.MethodGet {
		apiError(w, http.StatusForbidden, "Manage assistants in the server settings.")
		return
	}
	if path == "/api/tasks/summary" && r.Method == "GET" {
		tasks, err := s.Tasks(user, r.URL.Query().Get("project"))
		counts := map[string]int{}
		for _, t := range tasks {
			counts[t.Status]++
			if t.Status == "running" {
				counts["active"]++
			}
			if a.projectTaskAwaiting(t, user) {
				counts["awaiting_me"]++
			}
		}
		taskResponse(w, counts, err)
		return
	}
	if strings.HasPrefix(path, "/api/tasks/") {
		segments := strings.Split(strings.TrimPrefix(path, "/api/tasks/"), "/")
		t, err := s.TaskByID(user, segments[0])
		if err != nil {
			taskResponse(w, nil, taskflow.ErrNotFound)
			return
		}
		path = "/api/projects/" + t.Project + "/tasks/" + strings.Join(segments, "/")
	}
	if path == "/api/tasks" && r.Method == "GET" {
		tasks, err := s.Tasks(user, r.URL.Query().Get("project"))
		tasks = a.filterProjectTasks(tasks, r, user)
		for i := range tasks {
			tasks[i] = s.Redact(tasks[i], user)
		}
		page := taskflow.Paginate(tasks, r.URL.Query().Get("after"), 100, func(t taskflow.Task) string { return t.ID })
		taskResponse(w, page, err)
		return
	}
	if path == "/api/bots" {
		if r.Method == "GET" {
			bots, err := s.Bots(user)
			taskResponse(w, taskflow.Paginate(bots, r.URL.Query().Get("after"), 100, func(b taskflow.Bot) string { return b.ID }), err)
			return
		}
	}
	if strings.HasPrefix(path, "/api/bots/") {
		segments := strings.Split(strings.TrimPrefix(path, "/api/bots/"), "/")
		b, err := s.Bot(user, segments[0])
		if err != nil {
			taskResponse(w, nil, err)
			return
		}
		if len(segments) == 2 && segments[1] == "versions" && r.Method == "GET" {
			versions, err := s.BotVersions(user, b.ID)
			taskResponse(w, taskflow.Paginate(versions, r.URL.Query().Get("after"), 100, func(b taskflow.Bot) string { return strconv.Itoa(b.Version) }), err)
			return
		}
		if len(segments) == 2 && segments[1] == "capabilities" && r.Method == "GET" {
			rights := s.BotCapabilities(user, b.ID)
			rights["maintain"], rights["share"] = false, false
			taskResponse(w, rights, nil)
			return
		}
		if len(segments) == 2 && segments[1] == "export" && r.Method == "GET" {
			if r.URL.Query().Get("config") != "full" {
				b.Prompt = ""
			}
			b.Projects = nil
			b.AllProjects = false
			b.Grants = nil
			taskResponse(w, b, nil)
			return
		}
		if len(segments) == 1 && r.Method == "GET" {
			taskResponse(w, b, nil)
			return
		}
	}
	parts := strings.Split(strings.TrimPrefix(path, "/api/projects/"), "/")
	if len(parts) < 2 || !a.store.CanAccessProject(user, parts[0]) {
		apiError(w, 404, "Task resource is unavailable")
		return
	}
	project := parts[0]
	if len(parts) == 2 && parts[1] == "task-repository" && r.Method == http.MethodGet {
		info, err := a.store.ProjectTaskRepository(r.Context(), project, r.URL.Query().Get("remote"))
		taskResponse(w, info, err)
		return
	}
	if len(parts) == 2 && parts[1] == "task-members" && r.Method == http.MethodGet {
		members, err := a.store.projectTaskMembers(project)
		taskResponse(w, members, err)
		return
	}
	if len(parts) == 2 && parts[1] == "bots" {
		if r.Method == "GET" {
			value, err := s.ProjectBots(user, project)
			taskResponse(w, taskflow.Paginate(value, r.URL.Query().Get("after"), 100, func(b taskflow.Bot) string { return b.ID }), err)
			return
		}
		if r.Method == "PUT" {
			c, err := s.Config(project)
			if err != nil || !c.IsAdmin(user) {
				taskResponse(w, nil, taskflow.ErrPermission)
				return
			}
			var input struct {
				Version  int                   `json:"version"`
				Bindings []taskflow.BotBinding `json:"bot_bindings"`
			}
			if !decodeJSON(w, r, &input) {
				return
			}
			if input.Version != c.Version {
				taskResponse(w, nil, taskflow.ErrConflict)
				return
			}
			c.BotBindings = input.Bindings
			value, err := s.ConfigureAs(user, c)
			taskResponse(w, value, err)
			return
		}
	}
	s.ValidateExecution = func(project string, spec taskflow.Spec) error {
		_, err := a.validateTaskExecution(r.Context(), project, spec, parts[1] != "capabilities")
		return err
	}
	if len(parts) == 3 && parts[1] == "bots" && parts[2] == "resolve" && r.Method == "GET" {
		q := r.URL.Query()
		options := taskflow.ExecutionOptions{Delivery: q.Get("delivery"), ReviewPolicy: q.Get("review_policy"), Completion: q.Get("completion"), StageBots: map[string]taskflow.BotSelection{}}
		for _, role := range []string{"work", "review", "merge"} {
			version, _ := strconv.Atoi(q.Get(role + "_version"))
			options.StageBots[role] = taskflow.BotSelection{ID: q.Get(role), Version: version}
		}
		if q.Has("auto_merge") {
			authorized, err := strconv.ParseBool(q.Get("auto_merge"))
			if err != nil {
				taskResponse(w, nil, fmt.Errorf("Invalid task requirements"))
				return
			}
			options.AutoMerge = &authorized
		}
		value, err := s.ResolveBots(user, project, options)
		taskResponse(w, value, err)
		return
	}
	if parts[1] == "capabilities" && len(parts) == 2 && r.Method == "GET" {
		config, _ := s.Config(project)
		taskResponse(w, map[string]any{"can_execute": s.CanExecute(user, project), "can_edit": s.CanEditPlanning(user, project), "can_review": s.Allowed(user, project, "review", ""), "can_merge": s.Allowed(user, project, "merge", config.Target), "target": config.Target, "view_types": []string{"kanban", "table"}, "view_schema_version": 1}, nil)
		return
	}
	if parts[1] == "task-config" && len(parts) == 2 {
		if r.Method == "GET" {
			c, err := s.Config(project)
			taskResponse(w, c, err)
			return
		}
		if r.Method == "POST" {
			var c taskflow.ProjectConfig
			if !decodeJSON(w, r, &c) {
				return
			}
			c.Project = project
			value, err := s.ConfigureAs(user, c)
			taskResponse(w, value, err)
			return
		}
	}
	if len(parts) == 2 && (parts[1] == "tasks" || parts[1] == "task-sessions") {
		if r.Method == "GET" {
			tasks, err := s.Tasks(user, project)
			tasks = a.filterProjectTasks(tasks, r, user)
			for i := range tasks {
				tasks[i] = s.Redact(tasks[i], user)
			}
			taskResponse(w, taskflow.Paginate(tasks, r.URL.Query().Get("after"), 100, func(t taskflow.Task) string { return t.ID }), err)
			return
		}
		if parts[1] == "tasks" && r.Method == "POST" {
			var input taskflow.CreateTask
			if !decodeJSON(w, r, &input) {
				return
			}
			value, err := s.Create(user, project, input)
			if err == nil && a.projectTasks != nil {
				a.projectTasks.Wake()
			}
			taskResponse(w, s.Redact(value, user), err)
			return
		}
	}
	if len(parts) < 3 || parts[1] != "tasks" {
		apiError(w, 404, "Task resource is unavailable")
		return
	}
	key := parts[2]
	t, err := s.Task(user, project, key)
	if err != nil {
		taskResponse(w, nil, err)
		return
	}
	if len(parts) == 3 && r.Method == "GET" {
		taskResponse(w, s.Redact(t, user), nil)
		return
	}
	if len(parts) == 5 && parts[3] == "actions" && r.Method == "GET" {
		value, err := s.Action(user, project, key, parts[4])
		taskResponse(w, value, err)
		return
	}
	if len(parts) == 4 {
		switch parts[3] {
		case "execution":
			if r.Method == "GET" {
				var run taskflow.Run
				runs, err := s.Runs(user, project, key)
				if err != nil {
					taskResponse(w, nil, err)
					return
				}
				for _, candidate := range runs {
					if candidate.ID == t.Run {
						run = candidate
					}
				}
				if run.Session != "" {
					if chat, ok := a.accessibleChat(user, run.Session); ok {
						taskResponse(w, map[string]any{"session": transportWindow(r, a.snapshotForViewer(chat, user))}, nil)
						return
					}
				}
				taskResponse(w, map[string]any{}, nil)
				return
			}
		case "history":
			if r.Method == "GET" {
				value, err := s.History(user, project, key)
				taskResponse(w, value, err)
				return
			}
		case "actions":
			if r.Method == "GET" {
				after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
				value, err := s.Actions(user, project, key, after)
				next := ""
				if len(value) == 100 {
					next = strconv.FormatInt(value[len(value)-1].Sequence, 10)
				}
				taskResponse(w, taskflow.Page[taskflow.Action]{Items: value, Next: next}, err)
				return
			}
			if r.Method == "POST" {
				var c taskflow.Command
				if !decodeJSON(w, r, &c) {
					return
				}
				var value taskflow.Task
				var err error
				if c.Action == "cancel" || c.Action == "take_over_review" {
					if a.projectTasks == nil {
						err = fmt.Errorf("Task execution service is unavailable")
					} else {
						value, err = a.projectTasks.Interrupt(user, project, key, c)
					}
				} else {
					value, err = s.Command(user, project, key, c)
				}
				if err == nil && a.projectTasks != nil {
					a.projectTasks.Wake()
				}
				taskResponse(w, s.Redact(value, user), err)
				return
			}
		case "runs", "sessions":
			if r.Method == "GET" {
				runs, err := s.Runs(user, project, key)
				out := []taskflow.Run{}
				for _, run := range runs {
					if run.Session != "" && !a.store.CanAccessChat(user, run.Session) {
						continue
					}
					if !s.CanInspectBot(user, run.Bot.ID) {
						run.Bot.Prompt = ""
					}
					out = append(out, run)
				}
				taskResponse(w, taskflow.Paginate(out, r.URL.Query().Get("after"), 100, func(run taskflow.Run) string { return run.ID }), err)
				return
			}
		case "diff":
			if r.Method == "GET" {
				if reviewID := r.URL.Query().Get("review"); reviewID != "" {
					history, e := s.History(user, project, key)
					if e != nil {
						taskResponse(w, nil, e)
						return
					}
					t.Review = nil
					for i := range history.Reviews {
						if history.Reviews[i].ID == reviewID {
							t.Review = &history.Reviews[i]
							break
						}
					}
					if t.Review == nil {
						taskResponse(w, nil, taskflow.ErrNotFound)
						return
					}
				}
				repo, err := (projectTaskHost{a}).Repository(t)
				var diff string
				if err == nil {
					if r.URL.Query().Get("kind") == "integration" && t.Merge != nil && t.Merge.Candidate != "" {
						t.Review = &taskflow.Review{Base: t.Merge.Expected, Commit: t.Merge.Candidate}
					}
					diff, err = repo.ReviewDiff(r.Context(), t)
				}
				taskResponse(w, map[string]string{"diff": diff}, err)
				return
			}
		}
	}
	apiError(w, 404, "Task resource is unavailable")
}

func validateTaskBackend(agents []AgentInfo, b taskflow.Bot, readOnly bool) error {
	if readOnly && b.Backend != chatmodel.BackendCodex {
		return fmt.Errorf("unsupported_bot_policy: select a backend with verified read-only execution support")
	}
	if err := chatmodel.ValidatePermissionMode(b.Backend, b.Permission); err != nil {
		return err
	}
	for _, entry := range agents {
		if entry.Backend != b.Backend || !entry.Enabled || !entry.Installed {
			continue
		}
		options := chatmodel.CodexOptions{Model: b.Model, ReasoningEffort: b.Effort}
		if b.Backend == chatmodel.BackendClaude {
			if err := chatmodel.ValidateClaudeEffort(b.Effort); err != nil {
				return err
			}
			if b.Effort != "" {
				if options.Model == "" {
					options.Model = entry.Catalog.DefaultModel
					if options.Model == "" {
						options.Model = "default"
					}
				}
				if model, ok := entry.Catalog.Find(options.Model); !ok || len(model.Efforts) == 0 {
					return fmt.Errorf("This model has no adjustable reasoning level.")
				}
			}
		}
		if (b.Model != "" || b.Effort != "") && len(entry.Catalog.Models) == 0 {
			return fmt.Errorf("Refresh the backend model catalog before choosing a model")
		}
		return entry.Catalog.Validate(options)
	}
	return fmt.Errorf("Selected Bot backend is unavailable")
}

func (s *Store) validateTaskBot(b taskflow.Bot) error {
	if err := chatmodel.ValidateCodexOptions(chatmodel.CodexOptions{Model: b.Model, ReasoningEffort: b.Effort}); err != nil {
		return err
	}
	if b.Model == "" && b.Effort == "" {
		return nil
	}
	agents, err := s.Agents()
	if err != nil {
		return err
	}
	for _, entry := range agents {
		if entry.Backend != b.Backend {
			continue
		}
		if len(entry.Catalog.Models) == 0 {
			return fmt.Errorf("Refresh the backend model catalog before choosing a model")
		}
		return entry.Catalog.Validate(chatmodel.CodexOptions{Model: b.Model, ReasoningEffort: b.Effort})
	}
	return fmt.Errorf("Selected Bot backend is unavailable")
}

func (a *App) kanbanRoute(w http.ResponseWriter, r *http.Request, user, project string, parts []string) {
	s := a.taskStore()
	if len(parts) == 1 && parts[0] == "export" && r.Method == "GET" {
		value, err := s.Export(user, project)
		if err == nil && r.URL.Query().Get("format") == "markdown" {
			taskResponse(w, map[string]string{"markdown": taskflow.MarkdownExport(value)}, nil)
		} else {
			taskResponse(w, value, err)
		}
		return
	}
	if len(parts) == 0 && r.Method == "GET" {
		value, err := s.Board(user, project)
		filtered := []taskflow.Item{}
		q := r.URL.Query()
		for _, item := range value.Items {
			if q.Get("item") != "" && item.ID != q.Get("item") {
				continue
			}
			if q.Get("search") != "" && !strings.Contains(strings.ToLower(item.Title+" "+item.Description), strings.ToLower(q.Get("search"))) {
				continue
			}
			if q.Get("priority") != "" && item.Priority != q.Get("priority") {
				continue
			}
			if q.Get("assignee") != "" && item.Assignee != q.Get("assignee") {
				continue
			}
			if q.Get("collections") != "" {
				found := false
				for _, ref := range item.Collections {
					for _, filter := range strings.Split(q.Get("collections"), ",") {
						found = found || ref == filter
					}
				}
				if !found {
					continue
				}
			}
			if q.Get("awaiting_review") == "true" {
				found := false
				for _, task := range value.Tasks {
					if task.ID == item.Task && task.Status == "review" {
						for _, action := range task.Available {
							found = found || action == "approve_and_merge" || action == "confirm"
						}
					}
				}
				if !found {
					continue
				}
			}
			if q.Get("collection") != "" {
				found := false
				for _, ref := range item.Collections {
					found = found || ref == q.Get("collection")
				}
				if !found {
					continue
				}
			}
			filtered = append(filtered, item)
		}
		value.Items = filtered
		page := taskflow.Paginate(value.Items, r.URL.Query().Get("after"), 100, func(i taskflow.Item) string { return i.ID })
		value.Items = page.Items
		visibleTasks := []taskflow.Task{}
		for _, t := range value.Tasks {
			for _, i := range page.Items {
				if t.ID == i.Task {
					visibleTasks = append(visibleTasks, t)
					break
				}
			}
		}
		value.Tasks = visibleTasks
		taskResponse(w, struct {
			taskflow.Board
			Next string `json:"next_cursor"`
		}{value, page.Next}, err)
		return
	}
	if len(parts) != 1 || r.Method != "POST" {
		apiError(w, 404, "Planning resource is unavailable")
		return
	}
	switch parts[0] {
	case "extract-items":
		var input taskflow.ExtractItems
		if !decodeJSON(w, r, &input) {
			return
		}
		value, err := s.ExtractItems(user, project, input)
		taskResponse(w, value, err)
	case "copy-collection":
		var input struct {
			ID      string `json:"id"`
			Version int    `json:"version"`
		}
		if !decodeJSON(w, r, &input) {
			return
		}
		value, err := s.CopyCollection(user, project, input.ID, input.Version)
		taskResponse(w, value, err)
	case "import":
		var v taskflow.PlanningExport
		if !decodeJSONLimit(w, r, &v, 8*1024*1024) {
			return
		}
		value, err := s.Import(user, project, v)
		taskResponse(w, value, err)
	case "items":
		var v taskflow.Item
		if !decodeJSON(w, r, &v) {
			return
		}
		value, err := s.SaveItem(user, project, v)
		taskResponse(w, value, err)
	case "collections":
		var v taskflow.Collection
		if !decodeJSON(w, r, &v) {
			return
		}
		value, err := s.SaveCollection(user, project, v)
		taskResponse(w, value, err)
	case "views":
		var v taskflow.View
		if !decodeJSON(w, r, &v) {
			return
		}
		value, err := s.SaveView(user, project, v)
		taskResponse(w, value, err)
	default:
		apiError(w, 404, "Planning resource is unavailable")
	}
}

// Tool approvals remain session-owned. Query the live snapshot so both the
// counters and filtered list include a pending native approval immediately.
func (a *App) projectTaskAwaiting(t taskflow.Task, user string) bool {
	for _, action := range t.Available {
		if action == "request_changes" || action == "confirm" || action == "approve_and_merge" || action == "continue" && (t.Status == "blocked" || t.Status == "failed" || t.Feedback != "") {
			return true
		}
	}
	if t.Status != "running" || t.Owner != user || t.Run == "" {
		return false
	}
	var session string
	if a.store.db.QueryRow(`SELECT session_id FROM project_task_runs WHERE id=? AND task_id=?`, t.Run, t.ID).Scan(&session) != nil || !a.store.CanControlChat(user, session) {
		return false
	}
	chat, ok := a.store.Get(session)
	if !ok {
		return false
	}
	for _, turn := range a.snapshot(chat).Turns {
		if turn.Status == "running" && turn.PendingApproval != nil {
			return true
		}
	}
	return false
}

func (a *App) filterProjectTasks(tasks []taskflow.Task, r *http.Request, user string) []taskflow.Task {
	q := r.URL.Query()
	out := []taskflow.Task{}
	awaiting := make(map[string]bool, len(tasks))
	for _, t := range tasks {
		awaiting[t.ID] = a.projectTaskAwaiting(t, user)
		if q.Get("assignee") != "" && t.Owner != q.Get("assignee") {
			continue
		}
		status := q.Get("status")
		if status == "unfinished" && (t.Status == "done" || t.Status == "canceled") {
			continue
		}
		if status == "awaiting_me" && !awaiting[t.ID] {
			continue
		}
		if status != "" && status != "unfinished" && status != "awaiting_me" && t.Status != status {
			continue
		}
		if q.Get("search") != "" && !strings.Contains(strings.ToLower(t.Spec.Title+" "+t.ID), strings.ToLower(q.Get("search"))) {
			continue
		}
		out = append(out, t)
	}
	priority := func(t taskflow.Task) int {
		if awaiting[t.ID] {
			return 0
		}
		if t.Status == "running" {
			return 1
		}
		if t.Status == "queued" {
			return 2
		}
		return 3
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := priority(out[i]), priority(out[j])
		if a != b {
			return a < b
		}
		if out[i].Updated != out[j].Updated {
			return out[i].Updated > out[j].Updated
		}
		return out[i].ID < out[j].ID
	})
	return out
}

const (
	maxTaskReportChunks     = 16
	maxTaskReportChunkBytes = 30 << 10
	maxTaskAnswerJSONBytes  = 64 << 10 // Code Mode's host-to-guest JSON frame.
)

// One private buffer per task invocation, shared by independent execute calls
// from the same bound turn. It is not persisted as a Run result or audit action.
type taskRunCodeModeUploadKey struct{}

type taskRunCodeModeUpload struct {
	run, turn string
	mu        sync.Mutex // also protects against cleanup when the host turn exits
	closed    bool
	id        string
	chunks    []string
	bytes     int
}

func (u *taskRunCodeModeUpload) append(ctx context.Context, id string, index int, data string) (int, error) {
	if len(data) == 0 || len(data) > maxTaskReportChunkBytes {
		return 0, errors.New("Report chunks must contain 1 to 30 KiB of UTF-8 text")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return 0, context.Canceled
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if id != u.id {
		if index != 0 {
			return 0, errors.New("Start a report upload at chunk index 0")
		}
		u.id, u.chunks, u.bytes = id, nil, 0
	}
	if index >= 0 && index < len(u.chunks) && u.chunks[index] == data {
		return len(u.chunks), nil
	}
	if index != len(u.chunks) || index >= maxTaskReportChunks {
		return 0, errors.New("Append chunks in order or start over with a new upload ID")
	}
	if u.bytes+len(data) > taskflow.MaxReportBytes {
		return 0, errors.New("Report upload exceeds 256 KiB")
	}
	u.chunks = append(u.chunks, data)
	u.bytes += len(data)
	return len(u.chunks), nil
}

func (u *taskRunCodeModeUpload) assemble(id string, count int) (json.RawMessage, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if id != u.id || count < 1 || count != len(u.chunks) {
		return nil, errors.New("Report upload is missing or does not match the specified chunk count")
	}
	return json.RawMessage(strings.Join(u.chunks, "")), nil
}

func taskRunReportSchema() map[string]any {
	str := map[string]string{"type": "string"}
	return codeModeSchema(map[string]any{
		"report_id": str, "summary": str, "commit": str, "review_id": str, "decision": str, "feedback": str,
		"acceptance_results": map[string]any{"type": []string{"array", "null"}, "maxItems": 100, "items": codeModeSchema(map[string]any{
			"criterion": str, "status": map[string]any{"type": "string", "enum": []string{"passed", "partial", "unmet"}}, "detail": str,
		}, "criterion", "status", "detail")},
		"findings": map[string]any{"type": []string{"array", "null"}, "maxItems": 100, "items": codeModeSchema(map[string]any{
			"severity": map[string]any{"type": "string", "enum": []string{"critical", "major", "minor", "info"}},
			"file":     str, "line": map[string]string{"type": "integer"}, "reason": str, "suggestion": str,
		}, "severity", "reason")},
	}, "report_id", "summary")
}

func (a *App) taskRunCodeModeCapabilities(grant agentMCPGrant, role string) []codeModeCapability {
	const menu = "task_run / 任务执行"
	str := map[string]string{"type": "string"}
	uploadID := map[string]any{"type": "string", "pattern": "^[a-zA-Z0-9_][a-zA-Z0-9_-]{7,127}$"}
	report := taskRunReportSchema()
	finalize := codeModeSchema(map[string]any{
		"upload_id": uploadID, "chunk_count": map[string]any{"type": "integer", "minimum": 1, "maximum": maxTaskReportChunks},
	}, "upload_id", "chunk_count")
	reportName := "report"
	reportSummary := "Submit this Run's structured result; the host still verifies the final output. Include the committed HEAD for Git work or merge. Reuse report_id only for identical retries."
	if role == "review" {
		reportName = "review_report"
		reportSummary = "Submit this independent review Run's decision, review_id and fixed-version findings. Reuse report_id only for identical retries."
	}
	capabilities := []codeModeCapability{
		{ID: "task_run.context", Menu: menu, Access: "read", Signature: "{}", InputSchema: codeModeSchema(nil),
			Summary: "Read this Run's frozen requirements, stage, fixed review and previous feedback."},
		{ID: "task_run.question", Menu: menu, Access: "write", Signature: "{question: string}", InputSchema: codeModeSchema(map[string]any{"question": str}, "question"),
			Summary: "Ask the task owner only when a business choice or missing information blocks progress. Answers do not change the requirements or authorize merge."},
		{ID: "task_run." + reportName, Menu: menu, Access: "write", Signature: codeModeObjectSignature(report) + " | " + codeModeObjectSignature(finalize), InputSchema: map[string]any{"oneOf": []any{report, finalize}}, AllowSchemaNull: true,
			Summary: reportSummary + " For large reports stage compact JSON through task_run.report_chunk, then submit {upload_id, chunk_count} here."},
		{ID: "task_run.report_chunk", Menu: menu, Access: "write", Signature: "{upload_id: string; index: integer; data: string}", InputSchema: codeModeSchema(map[string]any{
			"upload_id": uploadID, "index": map[string]any{"type": "integer", "minimum": 0, "maximum": maxTaskReportChunks - 1},
			"data": map[string]any{"type": "string", "minLength": 1, "maxLength": maxTaskReportChunkBytes},
		}, "upload_id", "index", "data"),
			Summary: "Stage compact report JSON as ordered UTF-8 text chunks (index starts at 0, up to 16 chunks of 30 KiB each, 256 KiB total). Do not split Unicode characters. A new upload_id at index 0 replaces the unsubmitted upload for this Run. Chunks may span execute calls. Finish with the stage's report capability."},
	}
	for i := range capabilities {
		name := strings.TrimPrefix(capabilities[i].ID, "task_run.")
		capabilities[i].Call = func(ctx context.Context, raw json.RawMessage) (any, error) {
			return a.projectTaskTool(ctx, grant, name, raw)
		}
	}
	return capabilities
}

func (a *App) projectTaskTool(ctx context.Context, grant agentMCPGrant, name string, arguments json.RawMessage) (any, error) {
	store := a.taskStore()
	t, run, err := store.SessionTask(grant.chat)
	if err != nil || t.Owner != grant.identity.User.ID || run.Turn != grant.turn || t.Run != run.ID || t.Status != "running" || run.Status != "running" || t.Phase == "stopping" || !a.store.CanCreateChat(grant.identity.User.ID, t.Project) {
		return nil, taskflow.ErrPermission
	}
	if name == "context" {
		// 需求完整内容已在宿主提供的初始任务中。此处只返回有界状态，
		// 避免检查日志、其他 Bot 配置和过往产物挤占桥接空间。
		truncated := false
		clip := func(value string, budget int) string {
			text, clipped := clipCodeModeJSONText(value, budget)
			truncated = truncated || clipped
			return text
		}
		t.Spec.StageBots = nil
		t.Spec.Checks = nil
		t.Spec.Description = clip(t.Spec.Description, 16<<10)
		t.Spec.Acceptance = clip(t.Spec.Acceptance, 16<<10)
		t.Feedback, t.Error, t.Result = clip(t.Feedback, 4<<10), "", ""
		if t.Review != nil {
			view := *t.Review
			view.Summary, view.Feedback = clip(view.Summary, 4<<10), clip(view.Feedback, 4<<10)
			view.Checks, view.Findings, view.Acceptance = nil, nil, nil
			t.Review = &view
		}
		if t.Merge != nil {
			view := *t.Merge
			view.Checks = nil
			t.Merge = &view
		}
		return map[string]any{"task": t, "run_id": run.ID, "role": run.Kind, "text_truncated": truncated}, nil
	}
	if name == "question" {
		var input struct {
			Question string `json:"question"`
		}
		if err = decodeCodeModeArgs(arguments, &input); err != nil || strings.TrimSpace(input.Question) == "" || len(input.Question) > 8192 {
			return nil, fmt.Errorf("Invalid question")
		}
		if err = store.ExecutionPhase(grant.chat, grant.turn, "waiting_input"); err != nil {
			return nil, err
		}
		defer store.ExecutionPhase(grant.chat, grant.turn, "executing")
		request := chatmodel.ApprovalRequest{
			Kind: "input", Title: "Task question", Reason: input.Question,
			Fields:    []chatmodel.ApprovalField{{Name: "answer", Label: "Answer", Type: "string", Required: true}},
			Decisions: []chatmodel.ApprovalDecision{{ID: "submit", Label: "Answer", Kind: "submit"}, {ID: "cancel", Label: "Cancel", Kind: "cancel"}},
		}
		return a.requestValidatedScopedApproval(ctx, grant.chat, grant.turn, t.Owner, request, func(response chatmodel.ApprovalResponse) error {
			encoded, err := json.Marshal(response)
			if err != nil || len(encoded) > maxTaskAnswerJSONBytes {
				return errors.New("Answer exceeds 64 KiB when JSON-encoded; shorten it and try again")
			}
			return nil
		})
	}
	upload, _ := grant.ctx.Value(taskRunCodeModeUploadKey{}).(*taskRunCodeModeUpload)
	if upload != nil && (upload.run != run.ID || upload.turn != grant.turn) {
		upload = nil
	}
	if name == "report_chunk" {
		if upload == nil {
			return nil, taskflow.ErrPermission
		}
		var input struct {
			ID    string `json:"upload_id"`
			Index int    `json:"index"`
			Data  string `json:"data"`
		}
		if err := decodeCodeModeArgs(arguments, &input); err != nil {
			return nil, err
		}
		next, err := upload.append(ctx, input.ID, input.Index, input.Data)
		return map[string]int{"next_index": next}, err
	}
	if name != "report" && name != "review_report" || (name == "review_report") != (run.Kind == "review") {
		return nil, taskflow.ErrPermission
	}
	var finalize struct {
		ID    string `json:"upload_id"`
		Count int    `json:"chunk_count"`
	}
	if err := json.Unmarshal(arguments, &finalize); err != nil {
		return nil, err
	}
	if finalize.ID != "" {
		if upload == nil {
			return nil, taskflow.ErrPermission
		}
		arguments, err = upload.assemble(finalize.ID, finalize.Count)
		if err != nil {
			return nil, err
		}
		if err = validateCodeModeSchema(arguments, taskRunReportSchema(), true); err != nil {
			return nil, err
		}
	}
	var report taskflow.Report
	if err := decodeCodeModeArgs(arguments, &report); err != nil {
		return nil, err
	}
	err = store.BindRunReport(ctx, run.ID, grant.chat, grant.turn, report)
	return map[string]bool{"accepted": err == nil}, err
}
