package taskflow

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"spool/internal/model"
)

type BotSelection struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}
type CreateTask struct {
	ConfigVersion int                     `json:"config_version,omitempty"`
	RequestID     string                  `json:"request_id"`
	Title         string                  `json:"title"`
	Description   string                  `json:"description"`
	Acceptance    string                  `json:"acceptance"`
	Delivery      string                  `json:"delivery"`
	Completion    string                  `json:"completion"`
	ReviewPolicy  string                  `json:"review_policy"`
	StageBots     map[string]BotSelection `json:"stage_bots"`
	Item          string                  `json:"item_id"`
	SourceVersion int                     `json:"source_version"`
	Execute       bool                    `json:"execute"`
	AutoMerge     bool                    `json:"auto_merge"`
}

func (s *Store) Create(user, project string, input CreateTask) (Task, error) {
	if !s.Access.CanCreateChat(user, project) {
		return Task{}, ErrPermission
	}
	if !model.ValidID(input.RequestID) {
		return Task{}, fmt.Errorf("A stable request_id is required")
	}
	if input.Item != "" {
		var existing string
		if s.DB.QueryRow(`SELECT task_id FROM project_task_sources WHERE project_id=? AND item_id=?`, project, input.Item).Scan(&existing) == nil {
			return s.Task(user, project, existing)
		}
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(marshal(input))))
	var oldDigest, result string
	err := s.DB.QueryRow(`SELECT digest,result FROM project_task_requests WHERE user_id=? AND request_id=? AND scope=?`, user, input.RequestID, project).Scan(&oldDigest, &result)
	if err == nil {
		if oldDigest != digest {
			return Task{}, ErrConflict
		}
		return s.Task(user, project, result)
	}
	if err != sql.ErrNoRows {
		return Task{}, err
	}
	c, err := s.Config(project)
	if err != nil {
		return Task{}, fmt.Errorf("Configure project task permissions and repository settings first")
	}
	if input.ConfigVersion > 0 && input.ConfigVersion != c.Version {
		return Task{}, ErrConflict
	}
	if input.Delivery == "" {
		input.Delivery = "merge_branch"
	}
	if input.Completion == "" {
		input.Completion = "manual"
	}
	if input.ReviewPolicy == "" {
		input.ReviewPolicy = c.ReviewPolicy
	}
	if !validText(input.Title, 640) || len(input.Description)+len(input.Acceptance) > 65536 || (input.Delivery != "merge_branch" && input.Delivery != "worktree_output") || (input.ReviewPolicy != "human" && input.ReviewPolicy != "agent") || (input.Completion != "auto" && input.Completion != "manual") {
		return Task{}, fmt.Errorf("Invalid task requirements")
	}
	if input.ReviewPolicy == "agent" && input.Delivery == "merge_branch" && (!input.AutoMerge || !s.Allowed(user, project, "review", "") || !s.Allowed(user, project, "merge", c.Target)) {
		return Task{}, fmt.Errorf("Agent review requires explicit automatic merge authorization")
	}
	spec := Spec{Version: 1, Title: input.Title, Description: input.Description, Acceptance: input.Acceptance, Delivery: input.Delivery, Completion: input.Completion, Remote: c.Remote, Upstream: c.Upstream, Target: c.Target, ReviewPolicy: input.ReviewPolicy, MaxReviewCycles: c.MaxReviewCycles, Checks: c.Checks, StageBots: map[string]Bot{}}
	spec.RunTimeoutSeconds = c.RunTimeoutSeconds
	for role, key := range map[string]string{"work": c.WorkBot, "review": c.ReviewBot, "merge": c.MergeBot} {
		if role == "review" && (spec.ReviewPolicy != "agent" || spec.Delivery != "merge_branch") || role == "merge" && spec.Delivery != "merge_branch" {
			continue
		}
		selection := input.StageBots[role]
		if selection.ID != "" {
			key = selection.ID
		}
		b, e := s.resolveBot(user, project, key, role, selection.Version)
		if e != nil {
			return Task{}, e
		}
		spec.StageBots[role] = b
	}
	if input.AutoMerge {
		spec.AutoMergeBy = user
	}
	if input.Delivery == "worktree_output" && input.Completion == "auto" {
		required := false
		for _, check := range spec.Checks {
			required = required || check.Required
		}
		if !required {
			return Task{}, fmt.Errorf("Automatic completion requires a configured required check")
		}
	}
	t := Task{ID: id(), Project: project, Owner: user, Version: 1, Status: "todo", Kind: "work", Spec: spec, Item: input.Item, SourceVersion: input.SourceVersion, Created: now(), Updated: now()}
	tx, err := s.DB.Begin()
	if err != nil {
		return t, err
	}
	defer tx.Rollback()
	if input.Item != "" {
		var body string
		var item Item
		e := tx.QueryRow(`SELECT body FROM taskflow_objects WHERE kind='item' AND id=? AND project_id=?`, input.Item, project).Scan(&body)
		if e = decode(body, &item, e); e != nil {
			return t, e
		}
		if item.ContentVersion != input.SourceVersion || item.Deleted || item.Task != "" {
			return t, ErrConflict
		}
		if !s.allowedInTransaction(user, c, "edit", "") {
			return t, ErrPermission
		}
	}
	if _, err = tx.Exec(`INSERT INTO project_tasks VALUES(?,?,?,?,?,?)`, t.ID, t.Project, t.Owner, t.Status, t.Version, marshal(t)); err != nil {
		return t, err
	}
	if _, err = tx.Exec(`INSERT INTO project_task_specs VALUES(?,?,?)`, t.ID, spec.Version, marshal(spec)); err != nil {
		return t, err
	}
	if t.Item != "" {
		if _, err = tx.Exec(`INSERT INTO project_task_sources VALUES(?,?,?)`, project, t.Item, t.ID); err != nil {
			return t, ErrConflict
		}
	}
	if err = appendAction(tx, t, "task.created", user, input); err != nil {
		return t, err
	}
	if input.Execute {
		if err = queueRun(tx, &t, "work"); err == nil {
			err = updateTask(tx, &t, "work.queued", user, nil)
		}
		if err != nil {
			return t, err
		}
	}
	if _, err = tx.Exec(`INSERT INTO project_task_requests VALUES(?,?,?,?,?)`, user, input.RequestID, project, digest, t.ID); err == nil {
		err = tx.Commit()
	}
	if err == nil {
		s.changed()
	}
	return t, err
}

func (s *Store) allowedInTransaction(user string, c ProjectConfig, action, branch string) bool {
	if user == c.Owner {
		return true
	}
	for _, g := range c.Grants {
		if g.User == user {
			if action == "edit" {
				return g.Edit
			}
			if action == "review" {
				return g.Review
			}
			if action == "merge" {
				return contains(g.Branches, branch)
			}
		}
	}
	return false
}

func queueRun(tx *sql.Tx, t *Task, kind string) error {
	if t.landingPending() {
		return ErrConflict
	}
	r := Run{ID: id(), Task: t.ID, Kind: kind, Status: "pending", SpecVersion: t.Spec.Version, Bot: t.Spec.StageBots[kind], Created: now()}
	if t.Review != nil {
		r.Review = t.Review.ID
	}
	_, err := tx.Exec(`INSERT INTO project_task_runs(id,task_id,session_id,kind,status,body) VALUES(?,?,NULL,?,?,?)`, r.ID, t.ID, r.Kind, r.Status, marshal(r))
	if err != nil {
		return err
	}
	t.Run = r.ID
	t.Kind = kind
	t.Status = "queued"
	t.Phase = "preparing"
	t.Error = ""
	return nil
}

func (s *Store) actions(user string, t Task) []string {
	out := []string{}
	if t.landingPending() {
		return out
	}
	control := user == t.Owner && s.Access.CanCreateChat(user, t.Project)
	if control {
		if t.Status != "queued" && t.Status != "running" {
			out = append(out, "revise", "change_bot")
			if t.Item != "" {
				out = append(out, "sync_source", "accept_source")
			}
		}
		switch t.Status {
		case "todo", "blocked", "failed":
			out = append(out, "continue")
		case "queued", "running":
			out = append(out, "cancel")
		case "done", "canceled":
			out = append(out, "reopen")
		}
	}
	if t.Status == "review" && t.Spec.Delivery == "worktree_output" && control {
		out = append(out, "confirm", "request_changes")
	}
	if t.Status == "review" && t.Spec.Delivery == "merge_branch" && s.Allowed(user, t.Project, "review", "") {
		out = append(out, "request_changes")
		if s.Allowed(user, t.Project, "merge", t.Spec.Target) {
			out = append(out, "approve_and_merge")
		}
	}
	if t.Kind == "review" && (t.Status == "queued" || t.Status == "running") && s.Allowed(user, t.Project, "review", "") {
		out = append(out, "take_over_review")
	}
	if t.Spec.Delivery == "merge_branch" && t.Spec.ReviewPolicy == "agent" && t.Spec.AutoMergeBy == "" && (t.Review == nil || t.Review.Kind != "integration") &&
		(t.Status == "todo" || t.Status == "review" || t.Status == "blocked") && s.Allowed(user, t.Project, "review", "") && s.Allowed(user, t.Project, "merge", t.Spec.Target) {
		out = append(out, "authorize_automation")
	}
	return out
}

type Command struct {
	RequestID string `json:"request_id,omitempty"`
	Action    string `json:"action"`
	Version   int    `json:"version"`
	Review    string `json:"review_id"`
	Commit    string `json:"commit"`
	Feedback  string `json:"feedback"`
	// Pause is explicit. Human rejection normally starts the next development
	// iteration without a second, unrelated execute action.
	Pause           bool         `json:"pause"`
	Title           string       `json:"title,omitempty"`
	Description     string       `json:"description,omitempty"`
	Acceptance      string       `json:"acceptance,omitempty"`
	SourceVersion   int          `json:"source_version,omitempty"`
	Stage           string       `json:"stage,omitempty"`
	Bot             BotSelection `json:"bot,omitempty"`
	Target          *string      `json:"target,omitempty"`
	ReviewPolicy    *string      `json:"review_policy,omitempty"`
	MaxReviewCycles *int         `json:"max_review_cycles,omitempty"`
	Completion      *string      `json:"completion,omitempty"`
}

func (s *Store) Command(user, project, key string, c Command) (Task, error) {
	t, err := s.Task(user, project, key)
	if err != nil {
		return t, err
	}
	if replay, err := s.commandReplay(user, key, c); replay || err != nil {
		return t, err
	}
	if c.Version != t.Version {
		return t, ErrConflict
	}
	if !contains(t.Available, c.Action) {
		return t, ErrPermission
	}
	if c.Action == "cancel" || c.Action == "take_over_review" {
		return t, fmt.Errorf("Stop the active execution before applying this command")
	}
	var selected Bot
	if c.Action == "change_bot" {
		if !validText(c.Feedback, 65536) {
			return t, fmt.Errorf("Explain the Bot change")
		}
		if _, ok := t.Spec.StageBots[c.Stage]; !ok {
			return t, ErrConflict
		}
		selected, err = s.resolveBot(user, project, c.Bot.ID, c.Stage, c.Bot.Version)
		if err != nil {
			return t, err
		}
	}
	if c.Action == "revise" && t.Item != "" && !s.Allowed(user, project, "edit", "") {
		return t, ErrPermission
	}
	if c.Action == "revise" {
		if c.Target != nil && (!strings.HasPrefix(*c.Target, "refs/heads/") || strings.ContainsAny(*c.Target, " ~^:?*[\\\n\r\t") || strings.Contains(*c.Target, "..")) {
			return t, fmt.Errorf("Use a full local target branch reference")
		}
		if c.ReviewPolicy != nil && *c.ReviewPolicy != "human" && *c.ReviewPolicy != "agent" {
			return t, fmt.Errorf("Invalid review policy")
		}
		if c.MaxReviewCycles != nil && (*c.MaxReviewCycles < 1 || *c.MaxReviewCycles > 100) {
			return t, fmt.Errorf("Review cycle limit must be 1–100")
		}
		if c.Completion != nil && *c.Completion != "manual" && *c.Completion != "auto" {
			return t, fmt.Errorf("Invalid completion policy")
		}
		if c.ReviewPolicy != nil && *c.ReviewPolicy == "agent" && t.Spec.StageBots["review"].ID == "" {
			cfg, e := s.Config(project)
			if e != nil {
				return t, e
			}
			selected, e = s.resolveBot(user, project, cfg.ReviewBot, "review", 0)
			if e != nil {
				return t, e
			}
		}
	}
	return s.mutate(key, c.Version, c.Action, user, func(tx *sql.Tx, t *Task) error {
		if t.landingPending() {
			return ErrConflict
		}
		if err := recordCommand(tx, user, key, c); err != nil {
			return err
		}
		if c.Action == "approve_and_merge" || c.Action == "confirm" {
			if err := checkSourceTx(tx, *t); err != nil {
				return err
			}
		}
		switch c.Action {
		case "authorize_automation":
			if err := checkSourceTx(tx, *t); err != nil {
				return err
			}
			t.Spec.AutoMergeBy = user
			t.HumanReview = false
			t.Cycles = 0
			// Authorization is recorded in the Task and action, not written over
			// the immutable requirement snapshot.
			if t.Review != nil {
				return queueRun(tx, t, "review")
			}
			return nil
		case "revise", "sync_source", "accept_source", "change_bot":
			if t.Status == "queued" || t.Status == "running" {
				return ErrConflict
			}
			if c.Action == "sync_source" || c.Action == "accept_source" {
				var item Item
				var body string
				e := tx.QueryRow(`SELECT body FROM taskflow_objects WHERE kind='item' AND id=? AND project_id=?`, t.Item, project).Scan(&body)
				if e = decode(body, &item, e); e != nil {
					return e
				}
				if item.Deleted || item.ContentVersion != c.SourceVersion {
					return ErrConflict
				}
				t.SourceVersion = item.ContentVersion
				if c.Action == "accept_source" {
					if !validText(c.Feedback, 65536) {
						return fmt.Errorf("Explain why the existing output satisfies the changed source")
					}
					return appendAction(tx, *t, "source.accepted", user, c)
				}
				t.Spec.Title, t.Spec.Description, t.Spec.Acceptance = item.Title, item.Description, item.Acceptance
			} else if c.Action == "revise" {
				if !validText(c.Title, 640) || len(c.Description)+len(c.Acceptance) > 65536 {
					return fmt.Errorf("Invalid task requirements")
				}
				t.Spec.Title, t.Spec.Description, t.Spec.Acceptance = c.Title, c.Description, c.Acceptance
				if c.Target != nil {
					t.Spec.Target = *c.Target
				}
				if c.ReviewPolicy != nil {
					t.Spec.ReviewPolicy = *c.ReviewPolicy
					if selected.ID != "" {
						t.Spec.StageBots["review"] = selected
					}
				}
				if c.MaxReviewCycles != nil {
					t.Spec.MaxReviewCycles = *c.MaxReviewCycles
				}
				if c.Completion != nil {
					if *c.Completion == "auto" {
						required := false
						for _, check := range t.Spec.Checks {
							required = required || check.Required
						}
						if !required {
							return fmt.Errorf("Automatic completion requires a configured required check")
						}
					}
					t.Spec.Completion = *c.Completion
				}
				if t.Item != "" {
					var item Item
					var body string
					e := tx.QueryRow(`SELECT body FROM taskflow_objects WHERE kind='item' AND id=? AND project_id=?`, t.Item, project).Scan(&body)
					if e = decode(body, &item, e); e != nil {
						return e
					}
					if item.Deleted || item.ContentVersion != t.SourceVersion {
						return ErrConflict
					}
					item.Title, item.Description, item.Acceptance = c.Title, c.Description, c.Acceptance
					item.ContentVersion++
					item.Version++
					item.Updated = now()
					t.SourceVersion = item.ContentVersion
					if e = saveObject(tx, "item", item.ID, project, "", item.Version, item); e != nil {
						return e
					}
				}
			} else {
				t.Spec.StageBots[c.Stage] = selected
			}
			previousReview := t.Review
			t.Spec.Version++
			t.Review, t.Merge = nil, nil
			t.HumanReview, t.Cycles = false, 0
			t.Spec.AutoMergeBy = ""
			// A changed requirement or execution identity invalidates previous
			// unattended authorization. Re-review requires a fresh human decision.
			t.HumanReview = t.Spec.ReviewPolicy == "agent"
			t.Status, t.Kind, t.Phase, t.Error = "todo", "work", "", ""
			if c.Action == "change_bot" && c.Stage != "work" && previousReview != nil {
				// Re-seal the same fixed output for the new stage configuration;
				// the old decision and automatic merge authorization do not carry.
				sealed := *previousReview
				sealed.ID, sealed.SpecVersion = id(), t.Spec.Version
				sealed.Decision, sealed.Reviewer, sealed.ApprovedBy, sealed.Feedback = "", "", "", ""
				t.Review, t.Status, t.HumanReview = &sealed, "review", true
			}
			if c.Feedback != "" {
				t.Feedback = c.Feedback
			}
			_, e := tx.Exec(`INSERT INTO project_task_specs VALUES(?,?,?)`, t.ID, t.Spec.Version, marshal(t.Spec))
			if e != nil {
				return e
			}
			kind := "requirements.changed"
			if c.Action == "change_bot" {
				kind = "stage_bot.changed"
			}
			return appendAction(tx, *t, kind, user, c)
		case "continue", "reopen":
			if t.Status == "done" || t.Status == "canceled" {
				t.Kind = "work"
				t.Review = nil
				t.Merge = nil
				t.Cycles = 0
			}
			return queueRun(tx, t, t.Kind)
		case "request_changes":
			if t.Review != nil && (c.Review != t.Review.ID || c.Commit != t.Review.Commit || t.Review.SpecVersion != t.Spec.Version) {
				return ErrConflict
			}
			if !validText(c.Feedback, 65536) {
				return fmt.Errorf("Explain the requested changes")
			}
			t.Feedback = c.Feedback
			t.Kind = "work"
			t.Merge = nil
			if t.Review != nil {
				t.Review.Decision = "request_changes"
				t.Review.Reviewer = user
				t.Review.Feedback = c.Feedback
			}
			t.Status = "todo"
			if !c.Pause {
				return queueRun(tx, t, "work")
			}
		case "approve_and_merge":
			if t.Review == nil || t.Review.ID != c.Review || t.Review.Commit != c.Commit || t.Review.SpecVersion != t.Spec.Version {
				return ErrConflict
			}
			t.Review.Decision = "approve"
			t.Review.Reviewer = user
			t.Review.ApprovedBy = user
			return queueRun(tx, t, "merge")
		case "confirm":
			t.Status = "done"
		default:
			return ErrConflict
		}
		return nil
	})
}

func commandIdentity(user, key string, c Command) (string, string, string) {
	request := c.RequestID
	if request == "" {
		request = fmt.Sprintf("%d:%s", c.Version, c.Action)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(marshal(c))))
	return request, "command:" + key, digest
}
func (s *Store) commandReplay(user, key string, c Command) (bool, error) {
	request, scope, digest := commandIdentity(user, key, c)
	var old string
	err := s.DB.QueryRow(`SELECT digest FROM project_task_requests WHERE user_id=? AND request_id=? AND scope=?`, user, request, scope).Scan(&old)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if old != digest {
		return true, ErrConflict
	}
	return true, nil
}
func recordCommand(tx *sql.Tx, user, key string, c Command) error {
	request, scope, digest := commandIdentity(user, key, c)
	_, err := tx.Exec(`INSERT INTO project_task_requests VALUES(?,?,?,?,?)`, user, request, scope, digest, key)
	if err != nil {
		return ErrConflict
	}
	return nil
}

func checkSourceTx(tx *sql.Tx, t Task) error {
	if t.Item == "" {
		return nil
	}
	var item Item
	var body string
	err := tx.QueryRow(`SELECT body FROM taskflow_objects WHERE kind='item' AND id=? AND project_id=?`, t.Item, t.Project).Scan(&body)
	if err = decode(body, &item, err); err != nil {
		return err
	}
	if item.Deleted || item.ContentVersion != t.SourceVersion {
		return fmt.Errorf("source_changed: synchronize task requirements before continuing")
	}
	return nil
}

func (s *Store) Redact(t Task, user string) Task {
	// Clone maps before redaction so execution snapshots are never mutated by a
	// client projection. The full configuration remains in restricted storage.
	body := marshal(t)
	_ = json.Unmarshal([]byte(body), &t)
	for role, b := range t.Spec.StageBots {
		if !s.CanInspectBot(user, b.ID) {
			b.Prompt = ""
		}
		t.Spec.StageBots[role] = b
	}
	return t
}
