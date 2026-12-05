package taskflow

import (
	"fmt"
	"sort"

	"spool/internal/avatar"
	"spool/internal/model"
)

func (s *Store) Bot(user, key string) (Bot, error) {
	var b Bot
	err := s.object("bot", key, &b)
	if err != nil {
		return b, err
	}
	if b.Owner != user {
		allowed := false
		for _, p := range b.Projects {
			if s.Access.CanAccessProject(user, p) {
				allowed = true
				break
			}
		}
		allowed = allowed || s.botRight(b, user, "", "use") || s.botRight(b, user, "", "inspect") || s.botRight(b, user, "", "maintain") || s.botRight(b, user, "", "share")
		if !allowed || b.Deleted {
			return Bot{}, ErrNotFound
		}
		if !s.botRight(b, user, "", "inspect") {
			b.Prompt = ""
		}
	}
	return normalizeBot(b), nil
}
func normalizeBot(b Bot) Bot {
	if b.Projects == nil {
		b.Projects = []string{}
	}
	if b.Roles == nil {
		b.Roles = []string{}
	}
	if b.Grants == nil {
		b.Grants = []BotGrant{}
	}
	return b
}

func (s *Store) Bots(user string) ([]Bot, error) {
	all, err := listObjects[Bot](s, "bot", "")
	if err != nil {
		return nil, err
	}
	out := []Bot{}
	for _, b := range all {
		b = normalizeBot(b)
		if b.Deleted {
			continue
		}
		if b.Owner == user {
			out = append(out, b)
			continue
		}
		if s.botRight(b, user, "", "use") || s.botRight(b, user, "", "inspect") || s.botRight(b, user, "", "maintain") || s.botRight(b, user, "", "share") {
			if !s.botRight(b, user, "", "inspect") {
				b.Prompt = ""
			}
			out = append(out, b)
			continue
		}
		for _, p := range b.Projects {
			if s.Access.CanAccessProject(user, p) {
				b.Prompt = ""
				out = append(out, b)
				break
			}
		}
	}
	return out, nil
}

// Administrative Bot access is only exposed by the host's private settings
// bridge. It never borrows a workspace member's identity or credentials.
const BotAdministrator = "server"

const (
	defaultWorkBot   = "builtin-developer"
	defaultReviewBot = "builtin-reviewer"
	defaultMergeBot  = "builtin-integrator"
)

// InitializeDefaultBots seeds the server library before any project exists.
// Stable IDs and insert-only writes preserve edits, versions and tombstones
// across restarts. Project defaults reference these same identities.
func (s *Store) InitializeDefaultBots() error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, b := range []Bot{
		{ID: defaultWorkBot, Name: "Developer", Roles: []string{"work"}, Prompt: "Implement the frozen task requirements. Validate and commit the result. Use structured task reporting."},
		{ID: defaultReviewBot, Name: "Reviewer", Roles: []string{"review"}, Prompt: "Review the fixed task output independently against the requirements. Report actionable findings and an explicit decision. Never modify code."},
		{ID: defaultMergeBot, Name: "Integrator", Roles: []string{"merge"}, Prompt: "Integrate the approved task output with the target baseline. Resolve conflicts, run required checks and commit a candidate. The host alone updates the target branch."},
	} {
		b.Owner, b.UpdatedBy, b.UpdatedAt = BotAdministrator, BotAdministrator, now()
		b.Version, b.Backend, b.Permission = 1, model.BackendCodex, "ask"
		b.AllProjects, b.AvatarConfig = true, avatar.Config{Style: "bottts"}
		b = normalizeBot(b)
		result, err := tx.Exec(`INSERT OR IGNORE INTO taskflow_objects(kind,id,project_id,owner_id,version,body) VALUES('bot',?,'',?,1,?)`, b.ID, b.Owner, marshal(b))
		if err != nil {
			return err
		}
		inserted, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if inserted != 0 {
			if err = saveObject(tx, "bot_version", b.ID+":1", "", b.Owner, 1, b); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *Store) ManagedBots() ([]Bot, error) {
	all, err := listObjects[Bot](s, "bot", "")
	if err != nil {
		return nil, err
	}
	out := []Bot{}
	for _, b := range all {
		if !b.Deleted {
			out = append(out, normalizeBot(b))
		}
	}
	return out, nil
}

func (s *Store) ManagedBotVersions(key string) ([]Bot, error) {
	var current Bot
	if err := s.object("bot", key, &current); err != nil {
		return nil, err
	}
	return s.botVersions(key, true)
}

func (s *Store) SaveManagedBot(b Bot, imported bool) (Bot, error) {
	if imported {
		b.ID, b.Owner, b.Version = "", "", 0
		b.AllProjects = false
		b.Projects, b.Grants = nil, nil
		b.Disabled, b.Archived, b.Deleted = true, false, false
	}
	return s.saveBot(BotAdministrator, b, true)
}

func (s *Store) ProjectBots(user, project string) ([]Bot, error) {
	if !s.Access.CanAccessProject(user, project) {
		return nil, ErrNotFound
	}
	bots, err := s.Bots(user)
	if err != nil {
		return nil, err
	}
	out := []Bot{}
	for _, b := range bots {
		if b.Disabled || b.Archived || !s.botRight(b, user, project, "use") {
			continue
		}
		roles := []string{}
		for _, role := range b.Roles {
			if s.projectBotAllowed(project, b.ID, role) && (role != "review" || b.Backend == model.BackendCodex) {
				roles = append(roles, role)
			}
		}
		if len(roles) == 0 {
			continue
		}
		b.Roles = roles
		out = append(out, b)
	}
	return out, nil
}

func (s *Store) BotVersions(user, key string) ([]Bot, error) {
	current, err := s.Bot(user, key)
	if err != nil {
		return nil, err
	}
	return s.botVersions(key, s.botRight(current, user, "", "inspect"))
}

func (s *Store) botVersions(key string, inspect bool) ([]Bot, error) {
	all, err := listObjects[Bot](s, "bot_version", "")
	if err != nil {
		return nil, err
	}
	out := []Bot{}
	for _, b := range all {
		if b.ID != key {
			continue
		}
		if !inspect {
			b.Prompt = ""
		}
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

// ImportBot carries configuration only. New identity, private scope and disabled
// state make an imported file incapable of granting execution or project access.
func (s *Store) ImportBot(user string, b Bot) (Bot, error) {
	b.ID, b.Owner = "", user
	b.Version = 0
	b.AllProjects = false
	b.Projects = nil
	b.Grants = nil
	b.Disabled = true
	b.Archived = false
	b.Deleted = false
	return s.SaveBot(user, b)
}

func (s *Store) SaveBot(user string, b Bot) (Bot, error) {
	return s.saveBot(user, b, false)
}

func (s *Store) saveBot(user string, b Bot, administrator bool) (Bot, error) {
	b = normalizeBot(b)
	if b.AllProjects && !administrator {
		return b, ErrPermission
	}
	if b.ID == "" && b.AvatarConfig == (avatar.Config{}) {
		b.AvatarConfig = avatar.Config{Style: "bottts"}
	}
	if b.TimeoutSeconds < 0 || b.TimeoutSeconds > 86400 {
		return b, fmt.Errorf("Bot timeout must be between 0 and 86400 seconds")
	}
	var prior Bot
	if b.ID != "" {
		_ = s.object("bot", b.ID, &prior)
	}
	if !validText(b.Name, 320) || len(b.Prompt) > 65536 || len(b.Description) > 4096 || !b.Backend.Valid() {
		return b, fmt.Errorf("Enter a name, supported backend and a prompt of at most 64 KiB")
	}
	if err := model.ValidatePermissionMode(b.Backend, b.Permission); err != nil {
		return b, err
	}
	for _, role := range b.Roles {
		if role != "work" && role != "review" && role != "merge" {
			return b, fmt.Errorf("Invalid Bot stage")
		}
	}
	for _, p := range b.Projects {
		var count int
		if err := s.DB.QueryRow(`SELECT count(*) FROM projects WHERE id=?`, p).Scan(&count); err != nil || count != 1 {
			return b, ErrNotFound
		}
		if !administrator && !contains(prior.Projects, p) && !s.Allowed(user, p, "edit", "") {
			return b, ErrPermission
		}
	}
	if len(b.Grants) > 1000 {
		return b, fmt.Errorf("Bot grant limit reached")
	}
	for _, g := range b.Grants {
		if (g.User == "") == (g.Project == "") {
			return b, fmt.Errorf("Each Bot grant needs one user or project")
		}
		if g.Project != "" {
			var count int
			if err := s.DB.QueryRow(`SELECT count(*) FROM projects WHERE id=?`, g.Project).Scan(&count); err != nil || count != 1 {
				return b, ErrNotFound
			}
		}
		if g.Project != "" && !administrator && marshal(prior.Grants) != marshal(b.Grants) && !s.Allowed(user, g.Project, "edit", "") {
			return b, ErrPermission
		}
		if g.User != "" {
			var count int
			if err := s.DB.QueryRow(`SELECT count(*) FROM users WHERE id=?`, g.User).Scan(&count); err != nil || count != 1 {
				return b, ErrNotFound
			}
		}
		if g.Maintain && !g.Inspect {
			return b, fmt.Errorf("Maintainers require configuration access")
		}
	}
	if err := b.AvatarConfig.ValidateBot(); err != nil {
		return b, err
	}
	if b.ID == "" {
		b.ID = id()
		b.Owner = user
		b.Version = 0
	} else {
		old := prior
		var e error
		if administrator {
			e = s.object("bot", b.ID, &old)
		} else {
			old, e = s.Bot(user, b.ID)
		}
		if e != nil {
			return b, e
		}
		if !administrator && !s.botRight(old, user, "", "maintain") {
			if !s.botRight(old, user, "", "share") {
				return b, ErrPermission
			}
			// A sharing-only maintainer can change authorization metadata, while
			// preserving all restricted configuration bytes from storage.
			preserved := prior
			preserved.Grants = b.Grants
			preserved.Projects = b.Projects
			preserved.Version = b.Version
			b = preserved
		}
		if !administrator && !s.botRight(old, user, "", "share") && (marshal(old.Projects) != marshal(b.Projects) || marshal(old.Grants) != marshal(b.Grants)) {
			return b, ErrPermission
		}
		if old.Version != b.Version {
			return b, ErrConflict
		}
		b.Owner = old.Owner
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return b, err
	}
	defer tx.Rollback()
	b.Version++
	b.UpdatedBy, b.UpdatedAt = user, now()
	if err = saveObject(tx, "bot", b.ID, "", b.Owner, b.Version, b); err == nil {
		err = saveObject(tx, "bot_version", fmt.Sprintf("%s:%d", b.ID, b.Version), "", b.Owner, 1, b)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err == nil {
		s.changed()
	}
	if !administrator && !s.botRight(b, user, "", "inspect") {
		b.Prompt = ""
	}
	return normalizeBot(b), err
}

func (s *Store) resolveBot(user, project, key, role string, version int) (Bot, error) {
	var b Bot
	err := s.object("bot", key, &b)
	if err == ErrNotFound {
		return b, ErrBotUnavailable
	}
	if err != nil {
		return b, err
	}
	if b.Deleted || b.Disabled || b.Archived || !contains(b.Roles, role) || !s.botRight(b, user, project, "use") || !s.projectBotAllowed(project, key, role) {
		return b, ErrBotUnavailable
	}
	if role == "review" && b.Backend != model.BackendCodex {
		return b, fmt.Errorf("unsupported_bot_policy: select a backend with verified read-only review support")
	}
	if version > 0 && version != b.Version {
		return b, ErrConflict
	}
	return b, nil
}

func (s *Store) frozenBotAvailable(t Task, kind string) error {
	b := t.Spec.StageBots[kind]
	var current Bot
	if err := s.object("bot", b.ID, &current); err != nil {
		return err
	}
	if current.Disabled || current.Deleted || !s.botRight(current, t.Owner, t.Project, "use") || !s.projectBotAllowed(t.Project, b.ID, kind) {
		return fmt.Errorf("Bot was disabled or its project access was revoked")
	}
	return nil
}

func (s *Store) projectBotAllowed(project, bot, role string) bool {
	c, err := s.Config(project)
	if err != nil {
		return false
	}
	if c.BotBindings == nil {
		return true
	}
	for _, binding := range c.BotBindings {
		if binding.Bot == bot && contains(binding.Roles, role) {
			return true
		}
	}
	return false
}

func (s *Store) botRight(b Bot, user, project, right string) bool {
	if b.Owner == user {
		return true
	}
	if right == "use" {
		if b.AllProjects {
			if project != "" {
				return s.Access.CanAccessProject(user, project)
			}
			var exists bool
			if s.DB.QueryRow(`SELECT EXISTS(SELECT 1 FROM users WHERE id=?)`, user).Scan(&exists) == nil && exists {
				return true
			}
		}
		for _, p := range b.Projects {
			if (project == "" || project == p) && s.Access.CanAccessProject(user, p) {
				return true
			}
		}
	}
	for _, g := range b.Grants {
		matches := g.User != "" && g.User == user || g.Project != "" && (project == "" || project == g.Project) && s.Access.CanAccessProject(user, g.Project)
		if !matches {
			continue
		}
		if right == "use" && g.Use || right == "inspect" && g.Inspect || right == "maintain" && g.Maintain || right == "share" && g.Share {
			return true
		}
	}
	return false
}
func (s *Store) BotCapabilities(user, key string) map[string]bool {
	var b Bot
	if s.object("bot", key, &b) != nil {
		return map[string]bool{}
	}
	return map[string]bool{"use": s.botRight(b, user, "", "use"), "inspect_config": s.botRight(b, user, "", "inspect"), "maintain": s.botRight(b, user, "", "maintain"), "share": s.botRight(b, user, "", "share")}
}
func (s *Store) CanInspectBot(user, key string) bool {
	var b Bot
	return s.object("bot", key, &b) == nil && s.botRight(b, user, "", "inspect")
}

type BotResolution struct {
	ConfigVersion int               `json:"config_version"`
	Target        string            `json:"target"`
	Bots          map[string]Bot    `json:"stage_bots"`
	Effective     map[string]string `json:"effective_permissions"`
}

type ExecutionOptions struct {
	ConfigVersion int
	Delivery      string
	Completion    string
	ReviewPolicy  string
	WorkspaceMode WorkspaceMode
	StageBots     map[string]BotSelection
	// Nil permits legacy preflight callers to ask about a potential agent
	// review. Creation always supplies the user's explicit choice.
	AutoMerge *bool
}

func (s *Store) ResolveBots(user, project string, options ExecutionOptions) (BotResolution, error) {
	c, spec, err := s.prepareExecution(user, project, options)
	if err != nil {
		return BotResolution{}, err
	}
	out := BotResolution{ConfigVersion: c.Version, Target: spec.Target, Bots: spec.StageBots, Effective: map[string]string{}}
	for role, b := range out.Bots {
		if !s.CanInspectBot(user, b.ID) {
			b.Prompt = ""
		}
		out.Bots[role] = b
		out.Effective[role] = b.Permission
		if role == "review" {
			out.Effective[role] = "readOnly"
		}
	}
	return out, nil
}

// CanExecute reports if the defaults can start at least one kind of task.
// Explicit stage choices and policies are checked by the creation preflight.
func (s *Store) CanExecute(user, project string) bool {
	// A manual report uses only the development Bot. Git-backed reports
	// share repository prerequisites with merge delivery, which needs more Bots.
	_, _, err := s.prepareExecution(user, project, ExecutionOptions{Delivery: "worktree_output", ReviewPolicy: "human"})
	return err == nil
}

func (s *Store) prepareExecution(user, project string, options ExecutionOptions) (ProjectConfig, Spec, error) {
	if !s.Access.CanCreateChat(user, project) {
		return ProjectConfig{}, Spec{}, ErrPermission
	}
	c, err := s.Config(project)
	if err != nil {
		return c, Spec{}, err
	}
	if options.ConfigVersion > 0 && options.ConfigVersion != c.Version {
		return c, Spec{}, ErrConflict
	}
	if options.Delivery == "" {
		options.Delivery = "merge_branch"
	}
	if options.Completion == "" {
		options.Completion = "manual"
	}
	if options.ReviewPolicy == "" {
		options.ReviewPolicy = c.ReviewPolicy
	}
	spec := Spec{Version: 1, Delivery: options.Delivery, Completion: options.Completion, WorkspaceMode: options.WorkspaceMode, Remote: c.Remote,
		Upstream: c.Upstream, Target: c.Target, ReviewPolicy: options.ReviewPolicy, MaxReviewCycles: c.MaxReviewCycles,
		Checks: c.Checks, RunTimeoutSeconds: c.RunTimeoutSeconds, StageBots: map[string]Bot{}}
	if (spec.Delivery != "merge_branch" && spec.Delivery != "worktree_output") || (spec.ReviewPolicy != "human" && spec.ReviewPolicy != "agent") || (spec.Completion != "auto" && spec.Completion != "manual") {
		return c, spec, fmt.Errorf("Invalid task requirements")
	}
	if spec.Delivery == "merge_branch" && spec.ReviewPolicy == "agent" &&
		(options.AutoMerge != nil && !*options.AutoMerge || !c.allows(user, "review", "") || !c.allows(user, "merge", c.Target)) {
		return c, spec, fmt.Errorf("Agent review requires explicit automatic merge authorization")
	}
	if options.AutoMerge != nil && *options.AutoMerge {
		spec.AutoMergeBy = user
	}
	if spec.Delivery == "worktree_output" && spec.Completion == "auto" {
		required := false
		for _, check := range spec.Checks {
			required = required || check.Required
		}
		if !required {
			return c, spec, fmt.Errorf("Automatic completion requires a configured required check")
		}
	}
	if spec.Delivery == "merge_branch" {
		if err := spec.ValidateRepositoryConfig(); err != nil {
			return c, spec, err
		}
	}
	for _, stage := range []struct{ role, bot string }{{"work", c.WorkBot}, {"review", c.ReviewBot}, {"merge", c.MergeBot}} {
		if stage.role == "review" && spec.ReviewPolicy != "agent" || stage.role != "work" && spec.Delivery != "merge_branch" {
			continue
		}
		selection := options.StageBots[stage.role]
		if selection.ID == "" {
			selection.ID = stage.bot
		}
		b, err := s.resolveBot(user, project, selection.ID, stage.role, selection.Version)
		if err != nil {
			return c, spec, err
		}
		spec.StageBots[stage.role] = b
	}
	if s.ValidateExecution != nil {
		err = s.ValidateExecution(project, spec)
	}
	return c, spec, err
}
