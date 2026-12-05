// Package taskflow owns project tasks independently of planning views and agent
// transports. A task survives every development/review/merge iteration.
package taskflow

import (
	"encoding/json"
	"errors"
	"time"

	"spool/internal/avatar"
	"spool/internal/model"
)

var (
	ErrNotFound       = errors.New("Task resource is unavailable")
	ErrConflict       = errors.New("The resource changed; refresh before retrying")
	ErrPermission     = errors.New("Permission is required for this action")
	ErrNotConfigured  = errors.New("Ask a server administrator to configure task settings for this project first.")
	ErrBotUnavailable = errors.New("Choose an available assistant for this project and stage.")
)

type Bot struct {
	ID             string        `json:"id"`
	Owner          string        `json:"owner_id"`
	Version        int           `json:"version"`
	UpdatedBy      string        `json:"updated_by,omitempty"`
	UpdatedAt      int64         `json:"updated_at,omitempty"`
	Name           string        `json:"name"`
	Description    string        `json:"description"`
	AvatarConfig   avatar.Config `json:"avatar_config"`
	Prompt         string        `json:"system_prompt,omitempty"`
	Backend        model.Backend `json:"backend"`
	Model          string        `json:"model"`
	Effort         string        `json:"reasoning_effort"`
	Permission     string        `json:"permission_mode"`
	TimeoutSeconds int           `json:"timeout_seconds,omitempty"`
	Roles          []string      `json:"roles"`
	AllProjects    bool          `json:"all_projects"`
	Projects       []string      `json:"projects"`
	Grants         []BotGrant    `json:"grants"`
	Disabled       bool          `json:"disabled"`
	Archived       bool          `json:"archived"`
	Deleted        bool          `json:"deleted"`
}
type BotGrant struct {
	User     string `json:"user_id,omitempty"`
	Project  string `json:"project_id,omitempty"`
	Use      bool   `json:"use"`
	Inspect  bool   `json:"inspect_config"`
	Maintain bool   `json:"maintain"`
	Share    bool   `json:"share"`
}

type Grant struct {
	User     string   `json:"user_id"`
	Edit     bool     `json:"edit"`
	Review   bool     `json:"review"`
	Branches []string `json:"branches"`
}

// 本机 Server 管理员指定任务管理员；项目成员资格和执行权限仍分别校验。
type ProjectConfig struct {
	BotBindings       []BotBinding   `json:"bot_bindings"`
	RunTimeoutSeconds int            `json:"run_timeout_seconds,omitempty"`
	Project           string         `json:"project_id"`
	Version           int            `json:"version"`
	AdminIDs          []string       `json:"admin_ids"` // 缺失或 null 时读取旧 owner_id。
	Owner             string         `json:"owner_id"`  // 兼容单管理员配置和旧客户端。
	Remote            string         `json:"remote"`
	Upstream          string         `json:"upstream"`
	Target            string         `json:"target"`
	WorkBot           string         `json:"work_bot"`
	ReviewBot         string         `json:"review_bot"`
	MergeBot          string         `json:"merge_bot"`
	ReviewPolicy      string         `json:"review_policy"`
	MaxReviewCycles   int            `json:"max_review_cycles"`
	Checks            []CheckCommand `json:"checks"`
	Grants            []Grant        `json:"grants"`
}

// MarshalJSON keeps the HTTP representation when Desktop IPC encodes with
// encoding/json/v2. In particular, nil bindings permit all authorized bots,
// while an empty list permits none; nil administrators use the legacy owner.
func (c ProjectConfig) MarshalJSON() ([]byte, error) {
	type config ProjectConfig
	return json.Marshal(config(c))
}

func (c ProjectConfig) administrators() []string {
	if c.AdminIDs == nil && c.Owner != "" {
		return []string{c.Owner}
	}
	return c.AdminIDs
}

func (c ProjectConfig) IsAdmin(user string) bool {
	return user != "" && contains(c.administrators(), user)
}

// A nil list permits all otherwise-authorized Bots for compatibility. An
// explicit list restricts this project without changing shared Bot grants.
type BotBinding struct {
	Bot   string   `json:"bot_id"`
	Roles []string `json:"roles"`
}

type CheckCommand struct {
	ID       string   `json:"id"`
	Args     []string `json:"args"`
	Required bool     `json:"required"`
}

type WorkspaceMode string

const (
	WorkspaceGit      WorkspaceMode = "git"
	WorkspaceReadOnly WorkspaceMode = "read_only"
)

type Spec struct {
	// WorkspaceMode is pinned by the Code Mode start approval. Older tasks and
	// tasks created directly in the UI still resolve it at execution time.
	WorkspaceMode     WorkspaceMode  `json:"workspace_mode,omitempty"`
	RunTimeoutSeconds int            `json:"run_timeout_seconds,omitempty"`
	Version           int            `json:"version"`
	Title             string         `json:"title"`
	Description       string         `json:"description"`
	Acceptance        string         `json:"acceptance"`
	Delivery          string         `json:"delivery"`
	Completion        string         `json:"completion"`
	Remote            string         `json:"remote"`
	Upstream          string         `json:"upstream"`
	Target            string         `json:"target"`
	ReviewPolicy      string         `json:"review_policy"`
	MaxReviewCycles   int            `json:"max_review_cycles"`
	StageBots         map[string]Bot `json:"stage_bots"`
	Checks            []CheckCommand `json:"checks"`
	AutoMergeBy       string         `json:"auto_merge_by,omitempty"`
}

type Task struct {
	ID            string   `json:"id"`
	Project       string   `json:"project_id"`
	Owner         string   `json:"owner_id"`
	Version       int      `json:"version"`
	Status        string   `json:"status"`
	Kind          string   `json:"execution_kind"`
	Phase         string   `json:"phase"`
	Spec          Spec     `json:"spec"`
	Item          string   `json:"item_id,omitempty"`
	SourceVersion int      `json:"source_version,omitempty"`
	Run           string   `json:"run_id,omitempty"`
	Workspace     string   `json:"workspace,omitempty"`
	ReadOnly      bool     `json:"read_only"`
	Branch        string   `json:"branch,omitempty"`
	Baseline      string   `json:"baseline,omitempty"`
	Review        *Review  `json:"review,omitempty"`
	Cycles        int      `json:"review_cycles"`
	HumanReview   bool     `json:"human_review"`
	StopAction    string   `json:"stop_action,omitempty"`
	Feedback      string   `json:"feedback,omitempty"`
	Error         string   `json:"error,omitempty"`
	Result        string   `json:"result,omitempty"`
	Merge         *Merge   `json:"merge,omitempty"`
	Created       int64    `json:"created_at"`
	Updated       int64    `json:"updated_at"`
	Available     []string `json:"available_actions"`
}

func (t Task) landingPending() bool { return t.Merge != nil && t.Merge.Landing }

func (t Task) integrationApprovalMatches(candidate string) bool {
	return t.Review.Commit == candidate && t.Review.Target == t.Merge.Expected &&
		t.Review.TargetBaseline != "" && t.Review.TargetBaseline == t.Merge.Baseline
}

type Check struct {
	ID       string `json:"id"`
	Commit   string `json:"commit"`
	Passed   bool   `json:"passed"`
	Required bool   `json:"required"`
	Output   string `json:"output"`
}

type Review struct {
	ID             string             `json:"id"`
	Run            string             `json:"output_run_id"`
	Kind           string             `json:"kind,omitempty"`
	SourceCommit   string             `json:"source_commit,omitempty"`
	SpecVersion    int                `json:"spec_version"`
	Commit         string             `json:"commit"`
	Target         string             `json:"target_sha"`
	TargetBaseline string             `json:"target_baseline_sha,omitempty"`
	Base           string             `json:"base_sha"`
	Summary        string             `json:"summary"`
	Checks         []Check            `json:"checks"`
	Decision       string             `json:"decision,omitempty"`
	Reviewer       string             `json:"reviewer,omitempty"`
	ApprovedBy     string             `json:"approved_by,omitempty"`
	Feedback       string             `json:"feedback,omitempty"`
	Findings       []Finding          `json:"findings"`
	Acceptance     []AcceptanceResult `json:"acceptance_results"`
}

type Merge struct {
	Workspace string  `json:"workspace"`
	Baseline  string  `json:"baseline_sha,omitempty"`
	Expected  string  `json:"expected_sha"`
	Candidate string  `json:"candidate_sha"`
	Checks    []Check `json:"checks"`
	Landing   bool    `json:"landing"`
	Landed    bool    `json:"landed"`
}

type Run struct {
	ID          string             `json:"id"`
	Task        string             `json:"task_id"`
	Kind        string             `json:"kind"`
	Status      string             `json:"status"`
	SpecVersion int                `json:"spec_version"`
	Session     string             `json:"session_id"`
	Turn        string             `json:"turn_id"`
	Workspace   string             `json:"workspace"`
	Bot         Bot                `json:"bot"`
	Execution   *ExecutionSnapshot `json:"execution,omitempty"`
	Review      string             `json:"review_id,omitempty"`
	Merge       *Merge             `json:"integration,omitempty"`
	Report      *Report            `json:"report,omitempty"`
	Checks      []Check            `json:"checks"`
	Error       string             `json:"error,omitempty"`
	Created     int64              `json:"created_at"`
	Finished    int64              `json:"finished_at,omitempty"`
}

// ExecutionSnapshot records the adapter's resolved configuration separately
// from the immutable Bot preference. Stage restrictions are enforced by the
// adapter, not by the Bot prompt.
type ExecutionSnapshot struct {
	User       string `json:"user_id"`
	Model      string `json:"model"`
	Effort     string `json:"reasoning_effort"`
	Permission string `json:"permission_mode"`
	ReadOnly   bool   `json:"read_only"`
	Reason     string `json:"policy_reason,omitempty"`
}

// MaxReportBytes is the storage limit of a JSON-encoded Report.
const MaxReportBytes = 256 << 10

// Report is accepted only through an active Run capability; text in a chat is
// never parsed as a task completion or review decision.
type Report struct {
	ID         string             `json:"report_id"`
	Summary    string             `json:"summary"`
	Commit     string             `json:"commit,omitempty"`
	Review     string             `json:"review_id,omitempty"`
	Decision   string             `json:"decision,omitempty"`
	Feedback   string             `json:"feedback,omitempty"`
	Acceptance []AcceptanceResult `json:"acceptance_results"`
	Findings   []Finding          `json:"findings"`
}

type AcceptanceResult struct {
	Criterion string `json:"criterion"`
	Status    string `json:"status"`
	Detail    string `json:"detail"`
}
type Finding struct {
	Severity   string `json:"severity"`
	File       string `json:"file,omitempty"`
	Line       int    `json:"line,omitempty"`
	Reason     string `json:"reason"`
	Suggestion string `json:"suggestion,omitempty"`
}

type Action struct {
	ID            string       `json:"id"`
	Task          string       `json:"task_id"`
	Sequence      int64        `json:"sequence"`
	Kind          string       `json:"kind"`
	Actor         string       `json:"actor_id"`
	Run           string       `json:"run_id,omitempty"`
	SpecVersion   int          `json:"spec_version"`
	CausedBy      string       `json:"caused_by_action_id,omitempty"`
	Inputs        []string     `json:"input_action_ids"`
	Links         []ActionLink `json:"links"`
	Review        string       `json:"review_id,omitempty"`
	Commit        string       `json:"commit,omitempty"`
	Target        string       `json:"target,omitempty"`
	SourceVersion int          `json:"source_version,omitempty"`
	Data          any          `json:"data,omitempty"`
	At            int64        `json:"created_at"`
}

type ActionLink struct {
	Kind   string `json:"kind"`
	Action string `json:"action_id"`
}

type Item struct {
	ID             string   `json:"id"`
	Project        string   `json:"project_id"`
	Version        int      `json:"version"`
	ContentVersion int      `json:"content_version"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Acceptance     string   `json:"acceptance"`
	Status         string   `json:"status"`
	Priority       string   `json:"priority"`
	Assignee       string   `json:"assignee"`
	Labels         []string `json:"labels"`
	Collections    []string `json:"collections"`
	Task           string   `json:"task_id,omitempty"`
	Archived       bool     `json:"archived"`
	Deleted        bool     `json:"deleted"`
	Updated        int64    `json:"updated_at"`
}

type Collection struct {
	ID          string   `json:"id"`
	Project     string   `json:"project_id"`
	Version     int      `json:"version"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Deleted     bool     `json:"deleted"`
	Order       []string `json:"order"`
}

type View struct {
	ID            string   `json:"id"`
	Project       string   `json:"project_id"`
	Owner         string   `json:"owner_id"`
	Version       int      `json:"version"`
	SchemaVersion int      `json:"schema_version"`
	Name          string   `json:"name"`
	Type          string   `json:"type"`
	Collections   []string `json:"collections"`
	Search        string   `json:"search"`
	Assignee      string   `json:"assignee"`
	Priority      string   `json:"priority"`
	Order         []string `json:"order"`
	Group         string   `json:"group_by"`
	Sort          string   `json:"sort_by"`
	Descending    bool     `json:"descending"`
	Columns       []string `json:"columns"`
	Deleted       bool     `json:"deleted"`
}

func now() int64 { return time.Now().UnixMilli() }
func id() string { return model.NewID() }
func contains(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}
