package acp

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
)

// Field 用 omitzero 精确编码 partial 的 omitted、null 与 value，包括 false／空数组。
type Field[T any] struct {
	Set   bool
	Null  bool
	Value T
}

func Present[T any](v T) Field[T] { return Field[T]{Set: true, Value: v} }
func Cleared[T any]() Field[T]    { return Field[T]{Set: true, Null: true} }
func (f Field[T]) IsZero() bool   { return !f.Set }
func (f Field[T]) MarshalJSON() ([]byte, error) {
	if !f.Set || f.Null {
		return []byte("null"), nil
	}
	return json.Marshal(f.Value)
}
func (f *Field[T]) UnmarshalJSON(b []byte) error {
	*f = Field[T]{Set: true, Null: bytes.Equal(bytes.TrimSpace(b), []byte("null"))}
	if f.Null {
		return nil
	}
	return json.Unmarshal(b, &f.Value)
}

type PlanEntry struct {
	Content  string          `json:"content"`
	Priority string          `json:"priority"`
	Status   string          `json:"status"`
	Meta     json.RawMessage `json:"_meta,omitempty"`
}

// Plan 是完整替换而非 patch；Path 只供展示来源，SDK 不读取该路径。
type Plan struct {
	Type    string          `json:"type"`
	PlanID  string          `json:"planId"`
	Entries []PlanEntry     `json:"entries,omitempty"`
	Content string          `json:"content,omitempty"`
	Path    *string         `json:"path,omitempty"`
	Meta    json.RawMessage `json:"_meta,omitempty"`
}

func (p Plan) MarshalJSON() ([]byte, error) {
	m := map[string]any{"type": p.Type, "planId": p.PlanID}
	switch p.Type {
	case "items":
		entries := p.Entries
		if entries == nil {
			entries = []PlanEntry{}
		}
		m["entries"] = entries
	case "markdown":
		m["content"] = p.Content
		if p.Path != nil {
			m["path"] = p.Path
		}
	default:
		return nil, errors.New("unsupported ACP plan type")
	}
	if len(p.Meta) != 0 {
		m["_meta"] = p.Meta
	}
	return json.Marshal(m)
}

type LegacyPlanUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	Entries       []PlanEntry     `json:"entries"`
	Meta          json.RawMessage `json:"_meta,omitempty"`
}
type PlanUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	Plan          Plan            `json:"plan"`
	Meta          json.RawMessage `json:"_meta,omitempty"`
}
type PlanRemoved struct {
	SessionUpdate string          `json:"sessionUpdate"`
	PlanID        string          `json:"planId"`
	Meta          json.RawMessage `json:"_meta,omitempty"`
}

type SubagentSessionCapabilities struct {
	Cancel *Capability     `json:"cancel,omitempty"`
	Meta   json.RawMessage `json:"_meta,omitempty"`
}

// StateUpdate 保留未来 state／stopReason 的 payload，不将 idle 推断为成功。
type StateUpdate struct {
	State      string          `json:"state"`
	StopReason *StopReason     `json:"stopReason,omitempty"`
	Raw        json.RawMessage `json:"-"`
}

func (s *StateUpdate) UnmarshalJSON(b []byte) error {
	type plain StateUpdate
	var v plain
	if err := json.Unmarshal(b, &v); err != nil {
		return errors.New("invalid ACP state")
	}
	if v.State == "" {
		return errors.New("ACP state is missing")
	}
	*s = StateUpdate(v)
	s.Raw = bytes.Clone(b)
	return nil
}
func (s StateUpdate) MarshalJSON() ([]byte, error) {
	if len(s.Raw) != 0 {
		return bytes.Clone(s.Raw), nil
	}
	type plain StateUpdate
	return json.Marshal(plain(s))
}

type SubagentUpdate struct {
	SessionUpdate         string                             `json:"sessionUpdate"`
	SessionID             string                             `json:"sessionId"`
	Title                 Field[string]                      `json:"title,omitzero"`
	Description           Field[string]                      `json:"description,omitzero"`
	Capabilities          Field[SubagentSessionCapabilities] `json:"capabilities,omitzero"`
	State                 Field[StateUpdate]                 `json:"state,omitzero"`
	CWD                   Field[string]                      `json:"cwd,omitzero"`
	AdditionalDirectories Field[[]string]                    `json:"additionalDirectories,omitzero"`
	Meta                  Field[json.RawMessage]             `json:"_meta,omitzero"`
}

type SessionMessage struct {
	SessionUpdate      string                 `json:"sessionUpdate"`
	MessageID          string                 `json:"messageId"`
	SenderSessionID    Field[string]          `json:"senderSessionId,omitzero"`
	RecipientSessionID Field[string]          `json:"recipientSessionId,omitzero"`
	SenderMessageID    Field[string]          `json:"senderMessageId,omitzero"`
	RecipientMessageID Field[string]          `json:"recipientMessageId,omitzero"`
	Content            Field[[]ContentBlock]  `json:"content,omitzero"`
	Meta               Field[json.RawMessage] `json:"_meta,omitzero"`
}
type SessionMessageChunk struct {
	SessionUpdate string          `json:"sessionUpdate"`
	MessageID     string          `json:"messageId"`
	Content       ContentBlock    `json:"content"`
	Meta          json.RawMessage `json:"_meta,omitempty"`
}
type SessionInfoUpdate struct {
	SessionUpdate string                 `json:"sessionUpdate"`
	Title         Field[string]          `json:"title,omitzero"`
	UpdatedAt     Field[string]          `json:"updatedAt,omitzero"`
	Meta          Field[json.RawMessage] `json:"_meta,omitzero"`
}
type Cost struct {
	Amount   json.Number     `json:"amount"`
	Currency string          `json:"currency"`
	Meta     json.RawMessage `json:"_meta,omitempty"`
}
type UsageUpdate struct {
	SessionUpdate string          `json:"sessionUpdate,omitempty"`
	Used          uint64          `json:"used"`
	Size          uint64          `json:"size"`
	Cost          *Cost           `json:"cost,omitempty"`
	Meta          json.RawMessage `json:"_meta,omitempty"`
}
type ConfigOptionUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	ConfigOptions []ConfigOption  `json:"configOptions"`
	Meta          json.RawMessage `json:"_meta,omitempty"`
}
type AvailableCommandInput struct {
	Hint string          `json:"hint"`
	Meta json.RawMessage `json:"_meta,omitempty"`
}
type AvailableCommand struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Input       *AvailableCommandInput `json:"input,omitempty"`
	Meta        json.RawMessage        `json:"_meta,omitempty"`
}
type AvailableCommandsUpdate struct {
	SessionUpdate     string             `json:"sessionUpdate"`
	AvailableCommands []AvailableCommand `json:"availableCommands"`
	Meta              json.RawMessage    `json:"_meta,omitempty"`
}

// DecodeUpdate 保留未知变体；调用方不应从 UnknownUpdate 推断权限或完成状态。
type UnknownUpdate struct {
	Kind string
	Raw  json.RawMessage
}

func DecodeUpdate(raw json.RawMessage) (any, error) {
	var header struct {
		Kind string `json:"sessionUpdate"`
	}
	if json.Unmarshal(raw, &header) != nil || header.Kind == "" {
		return nil, errors.New("invalid ACP session update")
	}
	var v any
	switch header.Kind {
	case "agent_message_chunk", "agent_thought_chunk", "user_message_chunk":
		v = &MessageChunk{}
	case "tool_call", "tool_call_update":
		v = &ToolCall{}
	case "plan":
		v = &LegacyPlanUpdate{}
	case "plan_update":
		v = &PlanUpdate{}
	case "plan_removed":
		v = &PlanRemoved{}
	case "subagent_update":
		v = &SubagentUpdate{}
	case "session_message":
		v = &SessionMessage{}
	case "session_message_chunk":
		v = &SessionMessageChunk{}
	case "session_info_update":
		v = &SessionInfoUpdate{}
	case "usage_update":
		v = &UsageUpdate{}
	case "config_option_update":
		v = &ConfigOptionUpdate{}
	case "available_commands_update":
		v = &AvailableCommandsUpdate{}
	default:
		return UnknownUpdate{header.Kind, bytes.Clone(raw)}, nil
	}
	if json.Unmarshal(raw, v) != nil {
		return nil, errors.New("invalid ACP session update")
	}
	// required 字段的缺失不能默默变成合法零值。
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	required := []string{}
	switch header.Kind {
	case "plan":
		required = []string{"entries"}
	case "plan_update":
		required = []string{"plan"}
	case "plan_removed":
		required = []string{"planId"}
	case "subagent_update":
		required = []string{"sessionId"}
	case "session_message":
		required = []string{"messageId"}
	case "session_message_chunk":
		required = []string{"messageId", "content"}
	case "usage_update":
		required = []string{"used", "size"}
	case "config_option_update":
		required = []string{"configOptions"}
	case "available_commands_update":
		required = []string{"availableCommands"}
	}
	for _, k := range required {
		if b, ok := fields[k]; !ok || bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
			return nil, errors.New("ACP update is missing a required field")
		}
	}
	if u, ok := v.(*AvailableCommandsUpdate); ok {
		if u.AvailableCommands == nil {
			u.AvailableCommands = []AvailableCommand{}
		}
		for _, command := range u.AvailableCommands {
			if command.Name == "" {
				return nil, errors.New("invalid ACP available command")
			}
		}
	}
	if p, ok := v.(*PlanUpdate); ok {
		var f map[string]json.RawMessage
		_ = json.Unmarshal(fields["plan"], &f)
		key := "entries"
		if p.Plan.Type == "markdown" {
			key = "content"
		} else if p.Plan.Type != "items" {
			return nil, errors.New("unsupported ACP plan type")
		}
		if !ValidSessionID(p.Plan.PlanID) || len(f[key]) == 0 || bytes.Equal(bytes.TrimSpace(f[key]), []byte("null")) {
			return nil, errors.New("invalid ACP plan")
		}
		if p.Plan.Path != nil && !filepath.IsAbs(*p.Plan.Path) {
			return nil, errors.New("ACP plan source path must be absolute")
		}
	}
	return v, nil
}
