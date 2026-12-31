package model

// Part is one normalized piece of a session transcript.
type Part struct {
	Replace      bool   `json:"-"` // the complete live body of a tool or of reasoning, rather than a delta
	ID           string `json:"id,omitempty"`
	NativeTurnID string `json:"-"` // original owner when native turns share a response
	Phase        string `json:"phase,omitempty"`
	Timestamp    int64  `json:"timestamp,omitempty"`
	// InputID identifies one user message inside a provider turn. UserID is
	// assigned by Spool from its authenticated sender, never by the provider.
	InputID string `json:"input_id,omitempty"`
	UserID  string `json:"user_id,omitempty"`
	// NativeInputID is the history record's input identity, before any Spool
	// attribution overlay. Live parts already contain the original user text.
	NativeInputID string `json:"-"`
	// Correlates a client's optimistic message with its accepted input.
	ClientMessageID string `json:"client_message_id,omitempty"`
	// Pending marks a steering message its model has yet to take in. It is
	// shown after the turn's output for now, and may still be withdrawn.
	Pending          bool              `json:"pending,omitempty"`
	Role             string            `json:"role"`
	Kind             string            `json:"kind"`
	TextOrigin       string            `json:"text_origin,omitempty"`
	Name             string            `json:"name,omitempty"`
	Text             string            `json:"text"`
	Cut              int               `json:"cut,omitempty"`
	Model            string            `json:"model,omitempty"`
	ImageURL         string            `json:"image_url,omitempty"`
	FilePath         string            `json:"file_path,omitempty"`
	Attachment       *Attachment       `json:"attachment,omitempty"`
	NativeAttachment *AttachmentNative `json:"-"`
	Images           []string          `json:"images,omitempty"`
	Voice            *VoiceMessage     `json:"voice,omitempty"`
	Tool             *ToolSummary      `json:"tool,omitempty"`
	// Native is what the provider itself said about a tool call. It never
	// leaves the server: clients receive it through Tool.
	Native *ToolNative `json:"-"`
}

// Assistant text origins distinguish model-generated answers from local command
// output that also projects as a visible assistant text part.
const (
	TextOriginModel        = "model"
	TextOriginLocalCommand = "local_command"
)

// Tool statuses, as either provider reports them.
const (
	ToolRunning   = "running"
	ToolCompleted = "completed"
	ToolFailed    = "failed"
	ToolDeclined  = "declined"
)

// ToolNative carries provider-structured facts beside a call's display text,
// so a summary does not have to guess them back from that text.
type ToolNative struct {
	// Kind is a display kind the provider implies (for example "web").
	Kind       string
	Path       string
	Query      string
	Status     string
	ExitCode   *int
	DurationMs int64
	// 协议包含未能投影的输出；占位文案不能作为完整检查输出的读取依据。
	OutputIncomplete bool
	// Operations are the provider's own reading of one shell command.
	Operations []ToolOperation
	Files      []ToolFile
	Task       *TaskProgress
}

// TaskProgress is a live child-task snapshot. Native history keeps the
// provider's original tool records rather than these synthetic activities.
type TaskProgress struct {
	ID string `json:"id"`
	// WorkState 是子任务会话的当前活动状态；零值保留原生任务语义。
	WorkState  string `json:"work_state,omitempty"`
	ParentID   string `json:"parent_id,omitempty"`
	AgentType  string `json:"agent_type,omitempty"`
	Background bool   `json:"background,omitempty"`
	// Prompt is what the child was asked to do.
	Prompt   string `json:"prompt,omitempty"`
	Summary  string `json:"summary,omitempty"`
	LastTool string `json:"last_tool,omitempty"`
	ToolUses int    `json:"tool_uses,omitempty"`
	Tokens   int    `json:"tokens,omitempty"`
	// StartedAt is when the child was first seen, in Unix milliseconds.
	StartedAt int64 `json:"started_at,omitempty"`
	// Steps are the child's most recent steps, oldest first. They are a
	// bounded window on its work, never its transcript.
	Steps []TaskStep `json:"steps,omitempty"`
}

// TaskStepMessage is the Kind of a step in which the child said something.
const TaskStepMessage = "message"

// TaskStep is one thing a child did: a tool call, or something it said. A
// tool step reaches clients with the display kind and target its summary
// read from Input; a message's Text is what was said.
type TaskStep struct {
	ID     string `json:"-"`
	Kind   string `json:"kind"`
	Name   string `json:"name,omitempty"`
	Path   string `json:"path,omitempty"`
	Query  string `json:"query,omitempty"`
	Text   string `json:"text,omitempty"`
	Status string `json:"status,omitempty"`
	// Input is the call's bounded input, kept for classification only.
	Input string `json:"-"`
}

// ToolSummary is enough to render a collapsed activity without its input/output.
// Ref identifies the part within an authorized chat; Version identifies its body.
type ToolSummary struct {
	Ref        string          `json:"ref,omitempty"`
	Href       string          `json:"href,omitempty"`
	Version    string          `json:"version"`
	Bytes      int             `json:"bytes"`
	Kind       string          `json:"kind"`
	Path       string          `json:"path,omitempty"`
	ImagePaths []string        `json:"image_paths,omitempty"`
	ImageCount int             `json:"image_count,omitempty"`
	ImageURLs  []string        `json:"image_urls,omitempty"`
	Query      string          `json:"query,omitempty"`
	Preview    string          `json:"preview,omitempty"`
	Stats      string          `json:"stats,omitempty"`
	Changes    *ToolChanges    `json:"changes,omitempty"`
	Operations []ToolOperation `json:"operations,omitempty"`
	// Status is absent when the provider did not report one. A call's status
	// may arrive on its use or on its result.
	Status     string        `json:"status,omitempty"`
	ExitCode   *int          `json:"exit_code,omitempty"`
	DurationMs int64         `json:"duration_ms,omitempty"`
	Files      []ToolFile    `json:"files,omitempty"`
	Task       *TaskProgress `json:"task,omitempty"`
	// Shared immutable native facts used with SourceText to detect stale summaries.
	SourceNative *ToolNative `json:"-"`
	// Shared immutable source used to detect edits to hydrated cache responses.
	SourceText string `json:"-"`
}

// ToolOperation is a display-only input summary, without invented output slices.
type ToolOperation struct {
	Kind    string `json:"kind"`
	Command string `json:"command"`
	Path    string `json:"path,omitempty"`
	Query   string `json:"query,omitempty"`
}

// ToolFile is one file of a native file change.
type ToolFile struct {
	Path      string `json:"path"`
	Kind      string `json:"kind"` // create | write | delete
	MovePath  string `json:"move_path,omitempty"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

type ToolChanges struct {
	Additions int `json:"additions"`
	Deletions int `json:"deletions"`
}

// Transcript is a session's conversation in the order it was said.
type Transcript struct {
	Parts    []Part `json:"parts"`
	Cut      bool   `json:"cut,omitempty"`
	Source   string `json:"source,omitempty"`
	SourceID string `json:"source_id,omitempty"` // opaque identity of the native history source
	Captured int    `json:"captured,omitempty"`
}

// AppendPart retains a complete normalized part for live and native history.
// A named tool call is kept even without input: its result still needs it.
func AppendPart(t *Transcript, part Part) {
	if part.Text == "" && part.ImageURL == "" && !(part.Kind == "tool_use" && part.Name != "" && part.ID != "") && !(part.Kind == "tool_result" && part.ID != "" && part.Native != nil) {
		return
	}
	t.Parts = append(t.Parts, part)
}

// AppendStreamText joins protocol deltas without trimming whitespace between them.
func AppendStreamText(t *Transcript, part Part) {
	if part.Text == "" {
		return
	}
	if len(t.Parts) > 0 {
		last := &t.Parts[len(t.Parts)-1]
		if last.ID == part.ID && last.Phase == part.Phase && last.Role == part.Role && last.Kind == part.Kind && last.TextOrigin == part.TextOrigin && last.Name == part.Name && last.Model == part.Model {
			last.Text += part.Text
			last.Cut += part.Cut
			return
		}
	}
	t.Parts = append(t.Parts, part)
}
