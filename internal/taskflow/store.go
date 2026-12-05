package taskflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const Schema = `
CREATE TABLE IF NOT EXISTS taskflow_objects(kind TEXT NOT NULL,id TEXT NOT NULL,project_id TEXT NOT NULL DEFAULT '',owner_id TEXT NOT NULL DEFAULT '',version INTEGER NOT NULL,body TEXT NOT NULL,PRIMARY KEY(kind,id));
CREATE INDEX IF NOT EXISTS taskflow_objects_project ON taskflow_objects(kind,project_id,id);
CREATE TABLE IF NOT EXISTS project_tasks(id TEXT PRIMARY KEY,project_id TEXT NOT NULL REFERENCES projects(id),owner_id TEXT NOT NULL REFERENCES users(id),status TEXT NOT NULL,version INTEGER NOT NULL,body TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS project_tasks_status ON project_tasks(status,project_id,id);
CREATE TABLE IF NOT EXISTS project_task_specs(task_id TEXT NOT NULL REFERENCES project_tasks(id),version INTEGER NOT NULL,body TEXT NOT NULL,PRIMARY KEY(task_id,version));
CREATE TABLE IF NOT EXISTS project_task_runs(id TEXT PRIMARY KEY,task_id TEXT NOT NULL REFERENCES project_tasks(id),session_id TEXT UNIQUE REFERENCES sessions(id),kind TEXT NOT NULL,status TEXT NOT NULL,body TEXT NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS project_task_one_active_run ON project_task_runs(task_id) WHERE status IN ('pending','running','stopping');
CREATE TABLE IF NOT EXISTS project_task_actions(seq INTEGER PRIMARY KEY AUTOINCREMENT,id TEXT NOT NULL UNIQUE,task_id TEXT NOT NULL REFERENCES project_tasks(id),body TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS project_task_action_order ON project_task_actions(task_id,seq);
CREATE TABLE IF NOT EXISTS project_task_requests(user_id TEXT NOT NULL,request_id TEXT NOT NULL,scope TEXT NOT NULL,digest TEXT NOT NULL,result TEXT NOT NULL,PRIMARY KEY(user_id,request_id,scope));
CREATE TABLE IF NOT EXISTS project_task_sources(project_id TEXT NOT NULL REFERENCES projects(id),item_id TEXT NOT NULL UNIQUE,task_id TEXT NOT NULL UNIQUE REFERENCES project_tasks(id),PRIMARY KEY(project_id,item_id));
CREATE TABLE IF NOT EXISTS project_task_reviews(id TEXT PRIMARY KEY,task_id TEXT NOT NULL REFERENCES project_tasks(id),run_id TEXT NOT NULL REFERENCES project_task_runs(id),body TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS project_task_decisions(id TEXT PRIMARY KEY,review_id TEXT NOT NULL REFERENCES project_task_reviews(id),task_id TEXT NOT NULL REFERENCES project_tasks(id),task_version INTEGER NOT NULL,body TEXT NOT NULL);
`

type Access interface {
	CanAccessProject(user, project string) bool
	CanCreateChat(user, project string) bool
}

type Store struct {
	DB      *sql.DB
	Access  Access
	Changed func()
	// ValidateExecution checks host prerequisites before accepting a new task.
	ValidateExecution func(project string, spec Spec) error
}

// WriteAuthorization lets a scoped caller check its live permissions on the
// same snapshot as the write and serialize the final commit with revocation.
// Check must use tx, not acquire a second database connection.
type WriteAuthorization struct {
	Check  func(context.Context, *sql.Tx) error
	Commit func(func() error) error
}

func (a WriteAuthorization) commit(tx *sql.Tx) error {
	if a.Commit != nil {
		return a.Commit(tx.Commit)
	}
	return tx.Commit()
}

func (s *Store) changed() {
	if s.Changed != nil {
		s.Changed()
	}
}
func marshal(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}
func decode(body string, value any, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(body), value)
}

func (s *Store) object(kind, id string, value any) error {
	var body string
	err := s.DB.QueryRow(`SELECT body FROM taskflow_objects WHERE kind=? AND id=?`, kind, id).Scan(&body)
	return decode(body, value, err)
}

func saveObject(tx *sql.Tx, kind, id, project, owner string, version int, value any) error {
	if version == 1 {
		_, err := tx.Exec(`INSERT INTO taskflow_objects VALUES(?,?,?,?,?,?)`, kind, id, project, owner, version, marshal(value))
		return err
	}
	res, err := tx.Exec(`UPDATE taskflow_objects SET owner_id=?,version=?,body=? WHERE kind=? AND id=? AND version=?`, owner, version, marshal(value), kind, id, version-1)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return ErrConflict
	}
	return err
}

func listObjects[T any](s *Store, kind, project string) ([]T, error) {
	return queryObjects[T](s.DB, kind, project)
}

func queryObjects[T any](db interface {
	Query(string, ...any) (*sql.Rows, error)
}, kind, project string) ([]T, error) {
	rows, err := db.Query(`SELECT body FROM taskflow_objects WHERE kind=? AND (?='' OR project_id=?) ORDER BY id`, kind, project, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var body string
		var value T
		if err = rows.Scan(&body); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(body), &value); err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, rows.Err()
}

func (s *Store) Config(project string) (ProjectConfig, error) {
	var c ProjectConfig
	err := s.object("project_config", project, &c)
	if errors.Is(err, ErrNotFound) {
		err = ErrNotConfigured
	}
	return c, err
}

// Configure 仅供本机管理入口使用，可以初始化或调整管理员名单。
func (s *Store) Configure(c ProjectConfig) (ProjectConfig, error) {
	return s.configure(c, true)
}

// ConfigureAs 允许项目任务管理员维护设置，但保留本机保存的管理员名单。
func (s *Store) ConfigureAs(user string, c ProjectConfig) (ProjectConfig, error) {
	old, err := s.Config(c.Project)
	if err != nil || !old.IsAdmin(user) || !s.Access.CanAccessProject(user, c.Project) {
		return c, ErrPermission
	}
	if c.Version != old.Version {
		return c, ErrConflict
	}
	c.Owner, c.AdminIDs = old.Owner, old.AdminIDs
	return s.configure(c, false)
}

func (s *Store) configure(c ProjectConfig, requireAllAdminsActive bool) (ProjectConfig, error) {
	if c.RunTimeoutSeconds < 0 || c.RunTimeoutSeconds > 86400 {
		return c, fmt.Errorf("Run timeout must be between 0 and 86400 seconds")
	}
	admins := c.administrators()
	if len(admins) == 0 || len(admins) > 1000 {
		return c, ErrPermission
	}
	seenAdmins := map[string]bool{}
	var activeAdmins []string
	for _, admin := range admins {
		if admin == "" || seenAdmins[admin] {
			return c, ErrPermission
		}
		seenAdmins[admin] = true
		if s.Access.CanAccessProject(admin, c.Project) {
			activeAdmins = append(activeAdmins, admin)
		} else if requireAllAdminsActive {
			return c, ErrPermission
		}
	}
	if len(activeAdmins) == 0 {
		return c, ErrPermission
	}
	c.AdminIDs, c.Owner = admins, activeAdmins[0]
	if len(c.BotBindings) > 1000 {
		return c, fmt.Errorf("Project Bot binding limit reached")
	}
	bindings := map[string]bool{}
	for _, binding := range c.BotBindings {
		if bindings[binding.Bot] || len(binding.Roles) == 0 {
			return c, fmt.Errorf("Project Bot bindings require unique assistants and allowed stages")
		}
		bindings[binding.Bot] = true
		var b Bot
		if err := s.object("bot", binding.Bot, &b); err != nil {
			return c, ErrNotFound
		}
		// 项目绑定限制候选范围，不授予助手使用权；实际执行仍校验发起人。
		allowed := false
		for _, admin := range activeAdmins {
			if s.botRight(b, admin, c.Project, "use") {
				allowed = true
				break
			}
		}
		if !allowed {
			return c, ErrPermission
		}
		for _, role := range binding.Roles {
			if !contains(b.Roles, role) || (role != "work" && role != "review" && role != "merge") {
				return c, fmt.Errorf("The assistant does not support the selected project stage")
			}
		}
	}
	if c.ReviewPolicy == "" {
		c.ReviewPolicy = "human"
	}
	if c.MaxReviewCycles == 0 {
		c.MaxReviewCycles = 3
	}
	if c.MaxReviewCycles < 1 || c.MaxReviewCycles > 100 || (c.ReviewPolicy != "human" && c.ReviewPolicy != "agent") {
		return c, fmt.Errorf("Invalid review policy or cycle budget")
	}
	for _, check := range c.Checks {
		if check.ID == "" || len(check.Args) == 0 || len(check.Args) > 64 {
			return c, fmt.Errorf("Invalid check command")
		}
	}
	if len(c.Checks) > 20 || len(c.Grants) > 1000 {
		return c, fmt.Errorf("Project configuration exceeds its size budget")
	}
	seen := map[string]bool{}
	for i, g := range c.Grants {
		if seen[g.User] || !s.Access.CanAccessProject(g.User, c.Project) {
			return c, fmt.Errorf("Permission grants require unique current project members")
		}
		seen[g.User] = true
		branches := []string{}
		for _, branch := range g.Branches {
			branch = strings.TrimSpace(branch)
			if branch == "" {
				continue
			}
			if !strings.HasPrefix(branch, "refs/heads/") || strings.ContainsAny(branch, " \t\r\n*?[]~^:\\") || strings.Contains(branch, "..") {
				return c, fmt.Errorf("Merge grants require exact full branch references")
			}
			if !contains(branches, branch) {
				branches = append(branches, branch)
			}
		}
		c.Grants[i].Branches = branches
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return c, err
	}
	defer tx.Rollback()
	return s.saveConfig(tx, c)
}

// InitializeConfig 保存本机自动配置。调用方在同一个事务中校验来源并读取当前成员授权，
// 使项目路径、账号会话或成员权限的变化与首次写入有明确的先后顺序。
func (s *Store) InitializeConfig(ctx context.Context, project, admin, remote, upstream, target string, grants func(*sql.Tx) ([]Grant, error)) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	members, err := grants(tx)
	if err != nil {
		return err
	}
	if len(members) > 1000 {
		return fmt.Errorf("Project configuration exceeds its size budget")
	}
	c := ProjectConfig{
		Project: project, AdminIDs: []string{admin}, Owner: admin, Grants: members,
		Remote: remote, Upstream: upstream, Target: target, ReviewPolicy: "human", MaxReviewCycles: 3,
	}
	_, err = s.saveConfig(tx, c)
	return err
}

func (s *Store) saveConfig(tx *sql.Tx, c ProjectConfig) (ProjectConfig, error) {
	if c.Version == 0 {
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM taskflow_objects WHERE kind='project_config' AND id=?)`, c.Project).Scan(&exists); err != nil {
			return c, err
		}
		if exists {
			return c, ErrConflict
		}
		if err := initializeBacklog(tx, c.Project); err != nil {
			return c, err
		}
		if c.WorkBot == "" {
			c.WorkBot = defaultWorkBot
		}
		if c.ReviewBot == "" {
			c.ReviewBot = defaultReviewBot
		}
		if c.MergeBot == "" {
			c.MergeBot = defaultMergeBot
		}
	}
	c.Version++
	err := saveObject(tx, "project_config", c.Project, c.Project, c.Owner, c.Version, c)
	if err == nil {
		err = tx.Commit()
	}
	if err == nil {
		s.changed()
	}
	return c, err
}

func (s *Store) Allowed(user, project, action, branch string) bool {
	if !s.Access.CanAccessProject(user, project) {
		return false
	}
	c, err := s.Config(project)
	return err == nil && c.allows(user, action, branch)
}

func (c ProjectConfig) allows(user, action, branch string) bool {
	if c.IsAdmin(user) {
		return true
	}
	for _, g := range c.Grants {
		if g.User != user {
			continue
		}
		switch action {
		case "edit":
			return g.Edit
		case "review":
			return g.Review
		case "merge":
			return contains(g.Branches, branch)
		}
	}
	return false
}

func appendAction(tx *sql.Tx, t Task, kind, actor string, data any, inputs ...string) error {
	var previous string
	_ = tx.QueryRow(`SELECT id FROM project_task_actions WHERE task_id=? ORDER BY seq DESC LIMIT 1`, t.ID).Scan(&previous)
	for _, input := range inputs {
		var owner string
		if tx.QueryRow(`SELECT task_id FROM project_task_actions WHERE id=?`, input).Scan(&owner) != nil || owner != t.ID {
			return ErrConflict
		}
	}
	a := Action{ID: id(), Task: t.ID, Kind: kind, Actor: actor, Run: t.Run, SpecVersion: t.Spec.Version, CausedBy: previous, Inputs: inputs, Data: data, At: now()}
	a.SourceVersion = t.SourceVersion
	a.Target = t.Spec.Target
	if t.Review != nil {
		a.Review = t.Review.ID
		a.Commit = t.Review.Commit
	}
	if t.Merge != nil && t.Merge.Candidate != "" {
		a.Commit = t.Merge.Candidate
	}
	a.Links = []ActionLink{}
	if previous != "" {
		a.Links = append(a.Links, ActionLink{"triggered_by", previous})
	}
	dependencies := map[string][]string{"review.completed": {"work.completed"}, "approve_and_merge": {"work.completed"}, "merge.landing": {"work.completed", "review.completed", "approve_and_merge", "repository.synced", "checks.completed"}, "merge.verified": {"merge.landing"}, "run.claimed": {"request_changes", "run.interrupted"}}
	for _, dependency := range dependencies[kind] {
		var input string
		if tx.QueryRow(`SELECT id FROM project_task_actions WHERE task_id=? AND json_extract(body,'$.kind')=? ORDER BY seq DESC LIMIT 1`, t.ID, dependency).Scan(&input) == nil {
			relation := "consumes"
			if kind == "merge.verified" {
				relation = "verifies"
			}
			if kind == "run.claimed" {
				relation = "retries"
			}
			if kind == "review.completed" {
				relation = "reviews"
			}
			if kind == "approve_and_merge" {
				relation = "approves"
			}
			a.Links = append(a.Links, ActionLink{relation, input})
			a.Inputs = append(a.Inputs, input)
		}
	}
	_, err := tx.Exec(`INSERT INTO project_task_actions(id,task_id,body) VALUES(?,?,?)`, a.ID, t.ID, marshal(a))
	return err
}

func (s *Store) Task(user, project, key string) (Task, error) {
	if !s.Access.CanAccessProject(user, project) {
		return Task{}, ErrNotFound
	}
	t, err := s.task(key)
	if err == nil && t.Project != project {
		err = ErrNotFound
	}
	if err == nil {
		t.Available = s.actions(user, t)
	}
	return t, err
}
func (s *Store) TaskByID(user, key string) (Task, error) {
	t, err := s.task(key)
	if err != nil {
		return t, err
	}
	return s.Task(user, t.Project, key)
}
func (s *Store) task(key string) (Task, error) {
	var t Task
	var body string
	err := s.DB.QueryRow(`SELECT body FROM project_tasks WHERE id=?`, key).Scan(&body)
	err = decode(body, &t, err)
	return t, err
}

func (s *Store) Tasks(user, project string) ([]Task, error) {
	rows, err := s.DB.Query(`SELECT body FROM project_tasks WHERE (?='' OR project_id=?) ORDER BY id DESC`, project, project)
	if err != nil {
		return nil, err
	}
	out := []Task{}
	for rows.Next() {
		var body string
		var t Task
		if err = rows.Scan(&body); err != nil {
			break
		}
		if err = json.Unmarshal([]byte(body), &t); err != nil {
			break
		}
		out = append(out, t)
	}
	err = errors.Join(err, rows.Err())
	rows.Close()
	if err != nil {
		return nil, err
	}
	visible := []Task{}
	for _, t := range out {
		if s.Access.CanAccessProject(user, t.Project) {
			t.Available = s.actions(user, t)
			visible = append(visible, t)
		}
	}
	return visible, nil
}

func updateTask(tx *sql.Tx, t *Task, kind, actor string, data any) error {
	previous := t.Version
	t.Version++
	t.Updated = now()
	t.Available = nil
	if t.Review != nil {
		fixed := *t.Review
		fixed.Decision, fixed.Reviewer, fixed.ApprovedBy, fixed.Feedback = "", "", "", ""
		fixed.Findings = nil
		if _, err := tx.Exec(`INSERT OR IGNORE INTO project_task_reviews VALUES(?,?,?,?)`, fixed.ID, t.ID, fixed.Run, marshal(fixed)); err != nil {
			return err
		}
		if t.Review.Decision != "" {
			var last string
			_ = tx.QueryRow(`SELECT body FROM project_task_decisions WHERE review_id=? ORDER BY task_version DESC LIMIT 1`, fixed.ID).Scan(&last)
			decision := Decision{Review: fixed.ID, Actor: t.Review.Reviewer, Kind: t.Review.Decision, Feedback: t.Review.Feedback, AuthorizedBy: t.Review.ApprovedBy, Findings: t.Review.Findings}
			var old Decision
			_ = json.Unmarshal([]byte(last), &old)
			if old.Review != decision.Review || old.Actor != decision.Actor || old.Kind != decision.Kind || old.Feedback != decision.Feedback || old.AuthorizedBy != decision.AuthorizedBy || marshal(old.Findings) != marshal(decision.Findings) {
				decision.ID, decision.At = id(), now()
				if _, err := tx.Exec(`INSERT INTO project_task_decisions VALUES(?,?,?,?,?)`, decision.ID, fixed.ID, t.ID, t.Version, marshal(decision)); err != nil {
					return err
				}
			}
		}
	}
	res, err := tx.Exec(`UPDATE project_tasks SET status=?,version=?,body=? WHERE id=? AND version=?`, t.Status, t.Version, marshal(t), t.ID, previous)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	return appendAction(tx, *t, kind, actor, data)
}

func (s *Store) mutate(key string, version int, kind, actor string, change func(*sql.Tx, *Task) error) (Task, error) {
	return s.mutateContext(context.Background(), key, version, kind, actor, change)
}

func (s *Store) mutateContext(ctx context.Context, key string, version int, kind, actor string, change func(*sql.Tx, *Task) error) (Task, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback()
	var body string
	var t Task
	err = tx.QueryRow(`SELECT body FROM project_tasks WHERE id=?`, key).Scan(&body)
	if err = decode(body, &t, err); err != nil {
		return t, err
	}
	if version > 0 && version != t.Version {
		return t, ErrConflict
	}
	if err = change(tx, &t); err == nil {
		err = updateTask(tx, &t, kind, actor, nil)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err == nil {
		s.changed()
	}
	return t, err
}

func (s *Store) Runs(user, project, key string) ([]Run, error) {
	if _, err := s.Task(user, project, key); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(`SELECT body FROM project_task_runs WHERE task_id=? ORDER BY id`, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		var body string
		var r Run
		if err = rows.Scan(&body); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(body), &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) Actions(user, project, key string, after int64) ([]Action, error) {
	if _, err := s.Task(user, project, key); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(`SELECT seq,body FROM project_task_actions WHERE task_id=? AND seq>? ORDER BY seq LIMIT 100`, key, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Action{}
	for rows.Next() {
		var body string
		var a Action
		var seq int64
		if err = rows.Scan(&seq, &body); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(body), &a); err != nil {
			return nil, err
		}
		a.Sequence = seq
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) Action(user, project, key, action string) (Action, error) {
	if _, err := s.Task(user, project, key); err != nil {
		return Action{}, err
	}
	var value Action
	var body string
	var seq int64
	err := s.DB.QueryRow(`SELECT seq,body FROM project_task_actions WHERE task_id=? AND id=?`, key, action).Scan(&seq, &body)
	if err = decode(body, &value, err); err != nil {
		return Action{}, err
	}
	value.Sequence = seq
	return value, nil
}

func validText(value string, limit int) bool {
	return strings.TrimSpace(value) != "" && len(value) <= limit
}
