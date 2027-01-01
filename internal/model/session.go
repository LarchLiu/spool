package model

import "strings"

type Backend string

const SpoolBotID = "spool-bot"

const (
	BackendCodex       Backend = "codex"
	BackendClaude      Backend = "claude"
	BackendDSH         Backend = "deepseek-harness"
	BackendAntigravity Backend = "acp:antigravity"
)

func (b Backend) Native() bool { return b == BackendCodex || b == BackendClaude }
func (b Backend) IsACP() bool {
	id, ok := strings.CutPrefix(string(b), "acp:")
	if !ok || id == "" || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// HasAgentConfig 表示使用通用动态配置契约的后端。
func (b Backend) HasAgentConfig() bool { return b.IsACP() || b == BackendDSH }
func (b Backend) Valid() bool          { return b.Native() || b.HasAgentConfig() }

func (b Backend) Label() string {
	switch b {
	case BackendCodex:
		return "Codex"
	case BackendClaude:
		return "Claude Code"
	case BackendAntigravity:
		return "Antigravity"
	case BackendDSH:
		return "DeepSeek Harness"
	default:
		return string(b)
	}
}

type SessionStatus string

const (
	StatusReady       SessionStatus = "ready"
	StatusRunning     SessionStatus = "running"
	StatusCompleted   SessionStatus = "completed"
	StatusFailed      SessionStatus = "failed"
	StatusStopped     SessionStatus = "stopped"
	StatusInterrupted SessionStatus = "interrupted"
)

type Turn struct {
	NativeHistory    bool                `json:"-"`
	ForkMessageID    string              `json:"-"`                   // verified Agent-specific fork anchor, never a client-supplied ID
	ForkMode         string              `json:"fork_mode,omitempty"` // ACP: reply or session; absent means unavailable
	SourceOffset     int64               `json:"-"`
	SourcePath       string              `json:"-"`
	SourceAnchor     string              `json:"-"`
	UserID           string              `json:"user_id,omitempty"`
	ActorKind        string              `json:"actor_kind,omitempty"`
	MandateID        string              `json:"mandate_id,omitempty"`
	MandateVersion   int                 `json:"mandate_version,omitempty"`
	MandateAttemptID string              `json:"mandate_attempt_id,omitempty"`
	Actions          []TurnAction        `json:"actions,omitempty"`
	ID               string              `json:"id"`
	NativeTurnID     string              `json:"native_turn_id,omitempty"`
	NativeTurnIDs    []string            `json:"-"` // same-thread internal turns belonging to this response
	NativePromptID   string              `json:"native_prompt_id,omitempty"`
	Backend          Backend             `json:"backend,omitempty"`
	PartStart        int                 `json:"part_start"`
	InputEnd         int                 `json:"input_end"`
	PartEnd          int                 `json:"part_end"`
	StartedAt        int64               `json:"started_at"`
	FinishedAt       int64               `json:"finished_at,omitempty"`
	Status           SessionStatus       `json:"status"`
	Compacting       bool                `json:"compacting,omitempty"`
	Model            string              `json:"model,omitempty"`
	RequestedModel   string              `json:"requested_model,omitempty"`
	ConfigOptions    AgentConfigSettings `json:"-"`
	MeetingReceiver  string              `json:"-"` // verified live Codex inference endpoint; not a chat preference
	ReasoningEffort  string              `json:"reasoning_effort,omitempty"`
	Error            string              `json:"error,omitempty"`
	PermissionMode   string              `json:"permission_mode,omitempty"`
	Attachments      []Attachment        `json:"attachments,omitempty"`
	PendingApproval  *ApprovalRequest    `json:"pending_approval,omitempty"`
	ApprovalWaiting  bool                `json:"approval_waiting,omitempty"`
	Prompt           string              `json:"-"`
	Reply            string              `json:"-"`
	Activities       []string            `json:"-"`
	Parts            []Part              `json:"-"`
}

type TurnAction struct {
	ID         string  `json:"id"`
	UserID     string  `json:"user_id"`
	Kind       string  `json:"kind"`
	ApprovalID string  `json:"approval_id,omitempty"`
	Summary    string  `json:"summary,omitempty"`
	Source     string  `json:"source,omitempty"`
	Agent      Backend `json:"agent,omitempty"`
	CreatedAt  int64   `json:"created_at"`
}

// Mutable display names and avatars travel separately from chat history.
type ChatParticipant struct {
	ID string `json:"id"`
}

// LibraryMCPSelection replaces project MCP defaults when present, including an empty list.
type LibraryMCPSelection struct {
	IDs []string `json:"ids"`
}

// DSHHistoryState is internal journal evidence, never a transcript body or API field.
type DSHHistoryState struct {
	SessionID string
	Cursor    int64
	// ReplacedTurns records the last validated replacement of visible owner parts.
	ReplacedTurns map[string]int64
}

// NativeHistorySource 标识只读来源，不向客户端暴露宿主路径。
type NativeHistorySource struct {
	DSHState     *DSHHistoryState `json:"-"`
	SourceID     string           `json:"source_id"`
	Version      string           `json:"version"`
	Status       string           `json:"status"`
	SkippedSteps int              `json:"skipped_steps,omitempty"`
}

type Session struct {
	NativeHistory       *NativeHistorySource `json:"native_history,omitempty"`
	AgentState          *AgentState          `json:"agent_state,omitempty"`
	LibraryMCPSelection *LibraryMCPSelection `json:"library_mcp_selection"`
	KanbanThreadIDs     []string             `json:"kanban_item_ids,omitempty"`
	OriginKind          string               `json:"origin_kind"`
	Delegated           bool                 `json:"-"`
	LocalSession        bool                 `json:"local_session,omitempty"`
	Archived            *bool                `json:"archived,omitempty"` // DSH 原生目录的完整归档状态，不单独持久化。
	CanControl          *bool                `json:"can_control,omitempty"`
	CanEdit             *bool                `json:"can_edit,omitempty"`
	CanStop             *bool                `json:"can_stop,omitempty"`
	CanDelete           *bool                `json:"can_delete,omitempty"`
	Participants        []ChatParticipant    `json:"participants,omitempty"`
	History             *HistoryState        `json:"history,omitempty"`
	AutomationChat      bool                 `json:"automation_chat,omitempty"`
	ProjectPlugin       string               `json:"project_plugin,omitempty"`
	CollaboratorIDs     []string             `json:"collaborator_ids,omitempty"`
	Artifacts           []Artifact           `json:"artifacts,omitempty"`
	UserID              string               `json:"user_id"`
	ProjectID           string               `json:"project_id"`
	ID                  string               `json:"id"`
	Title               string               `json:"title"`
	Backend             Backend              `json:"backend"`
	NativeSessionID     string               `json:"native_session_id,omitempty"`
	NativeSessionPath   string               `json:"-"`
	Model               string               `json:"model,omitempty"`
	ReasoningEffort     string               `json:"reasoning_effort,omitempty"`
	PermissionMode      string               `json:"permission_mode,omitempty"`
	CreatedAt           int64                `json:"created_at"`
	UpdatedAt           int64                `json:"updated_at"`
	// 仅用于客户端快照排序；不能替代持久 UpdatedAt 的提交检查。
	SnapshotUpdatedAt int64         `json:"-"`
	Status            SessionStatus `json:"status"`
	Transcript        Transcript    `json:"transcript"`
	Turns             []Turn        `json:"turns"`
	// Messages waiting for the running turn to end, oldest first.
	Queued []QueuedMessage `json:"queued_messages,omitempty"`
	// 进程内原生控制反馈，不属于模型回合或提供方历史。
	CommandResults   []CommandResult   `json:"command_results"`
	CommandOperation *CommandOperation `json:"command_operation"`
}

// CommandOperation 是进程内维护操作，不属于模型回合或原生历史。
type CommandOperation struct {
	Kind      string `json:"kind,omitempty"`
	ID        string `json:"id"`
	Command   string `json:"command"`
	Status    string `json:"status"`
	StartedAt int64  `json:"started_at"`
}

type CommandResult struct {
	Kind            string `json:"kind,omitempty"`
	Status          string `json:"status,omitempty"`
	HistoryStatus   string `json:"history_status,omitempty"`
	ID              string `json:"id"`
	ClientMessageID string `json:"client_message_id,omitempty"`
	Command         string `json:"command"`
	Message         string `json:"message"`
	CreatedAt       int64  `json:"created_at"`
}

type QueuedMessage struct {
	KanbanThreadIDs []string      `json:"kanban_item_ids,omitempty"`
	ID              string        `json:"id"`
	ClientMessageID string        `json:"client_message_id,omitempty"`
	UserID          string        `json:"user_id,omitempty"`
	Message         string        `json:"message"`
	Attachments     []string      `json:"attachments,omitempty"`
	Voice           *VoiceMessage `json:"voice,omitempty"`
	CreatedAt       int64         `json:"created_at"`
	SendError       string        `json:"send_error,omitempty"`
}

type HistoryState struct {
	Native  bool   `json:"-"`
	Before  string `json:"before,omitempty"`
	HasMore bool   `json:"has_more"`
	Error   string `json:"error,omitempty"`
}

type Artifact struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}
