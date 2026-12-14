// Package acp 提供 ACP v1 协议子集、双向 JSON-RPC 连接和通用客户端。
// Agent 进程、业务授权和事件投影由调用方管理。
package acp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
)

const (
	// ProtocolVersion 是 initialize 握手使用的 ACP wire 协议版本，不是 schema 版本。
	ProtocolVersion = 1
	// SchemaVersion 是当前已实现 ACP 子集所对齐的 schema 发布版本。
	// 它不表示 SDK 已实现该 schema 的全部能力。
	SchemaVersion = "1.38.0"
	// SDKVersion 跟随实现时的 schema 基线，便于对应上游协议更新。
	SDKVersion = SchemaVersion
)

// RPCError 保留结构化协议错误，不把完整原始消息复制到诊断。
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("ACP RPC error %d: %s", e.Code, e.Message) }

const (
	InvalidRequest = -32600
	MethodNotFound = -32601
	InvalidParams  = -32602
	InternalError  = -32603
	// AuthRequired 是 ACP 会话建立／认证状态的标准认证门控错误。
	AuthRequired = -32000
)

type Implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Title   string `json:"title,omitempty"`
}

type InitializeParams struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities ClientCapabilities `json:"clientCapabilities"`
	ClientInfo         Implementation     `json:"clientInfo"`
}

type PromptCapabilities struct {
	Image           bool `json:"image"`
	Audio           bool `json:"audio"`
	EmbeddedContext bool `json:"embeddedContext"`
}

type AgentCapabilities struct {
	SessionCapabilities SessionCapabilities   `json:"sessionCapabilities,omitempty"`
	Auth                AgentAuthCapabilities `json:"auth,omitempty"`
	UnstableQuota       *Capability           `json:"quota,omitempty"`
	LoadSession         bool                  `json:"loadSession"`
	PromptCapabilities  PromptCapabilities    `json:"promptCapabilities"`
	MCPCapabilities     struct {
		HTTP bool `json:"http"`
		SSE  bool `json:"sse"`
	} `json:"mcpCapabilities"`
	Meta json.RawMessage `json:"_meta,omitempty"`
}

type InitializeResult struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	AgentInfo         Implementation    `json:"agentInfo"`
	AuthMethods       []json.RawMessage `json:"authMethods"`
	Meta              json.RawMessage   `json:"_meta,omitempty"`
}

type HTTPHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type EnvVariable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// MCPServer 是 stdio／HTTP／SSE union。空 Type 选择 stdio，wire 不带 type；
// HTTP／SSE 分别使用 "http"／"sse"。不得混用不同 transport 的字段。
// Command 是可执行文件路径，Args 和 Env 保持独立参数，不拼接 shell 命令。
type MCPServer struct {
	Type    string        `json:"type,omitempty"`
	Name    string        `json:"name"`
	URL     string        `json:"url,omitempty"`
	Headers []HTTPHeader  `json:"headers,omitempty"`
	Command string        `json:"command,omitempty"`
	Args    []string      `json:"args,omitempty"`
	Env     []EnvVariable `json:"env,omitempty"`
}

// HTTPMCPServer 保留旧 HTTP 字面量和 []HTTPMCPServer 调用的源码兼容性。
type HTTPMCPServer = MCPServer

func (s MCPServer) validate() error {
	if s.Name == "" {
		return fmt.Errorf("ACP MCP server is missing name")
	}
	switch s.Type {
	case "":
		if s.Command == "" || s.URL != "" || s.Headers != nil {
			return fmt.Errorf("invalid ACP stdio MCP fields")
		}
		for _, v := range s.Env {
			if v.Name == "" {
				return fmt.Errorf("invalid ACP MCP environment variable")
			}
		}
	case "http", "sse":
		if s.URL == "" || s.Command != "" || s.Args != nil || s.Env != nil {
			return fmt.Errorf("invalid ACP HTTP/SSE MCP fields")
		}
		for _, h := range s.Headers {
			if h.Name == "" {
				return fmt.Errorf("invalid ACP MCP header")
			}
		}
	default:
		return fmt.Errorf("unknown ACP MCP transport")
	}
	return nil
}

func (s MCPServer) MarshalJSON() ([]byte, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	if s.Type == "" {
		args, env := s.Args, s.Env
		if args == nil {
			args = []string{}
		}
		if env == nil {
			env = []EnvVariable{}
		}
		return json.Marshal(struct {
			Name    string        `json:"name"`
			Command string        `json:"command"`
			Args    []string      `json:"args"`
			Env     []EnvVariable `json:"env"`
		}{s.Name, s.Command, args, env})
	}
	headers := s.Headers
	if headers == nil {
		headers = []HTTPHeader{}
	}
	return json.Marshal(struct {
		Type    string       `json:"type"`
		Name    string       `json:"name"`
		URL     string       `json:"url"`
		Headers []HTTPHeader `json:"headers"`
	}{s.Type, s.Name, s.URL, headers})
}

func (s *MCPServer) UnmarshalJSON(raw []byte) error {
	type plain MCPServer
	var p plain
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil || json.Unmarshal(raw, &p) != nil {
		return fmt.Errorf("invalid ACP MCP server")
	}
	required, forbidden := []string{"name", "command", "args", "env"}, []string{"type", "url", "headers"}
	arrays := []string{"args", "env"}
	if _, typed := fields["type"]; typed {
		if p.Type != "http" && p.Type != "sse" {
			return fmt.Errorf("unknown ACP MCP transport")
		}
		required, forbidden = []string{"type", "name", "url", "headers"}, []string{"command", "args", "env"}
		arrays = []string{"headers"}
	}
	if err := requireMCPFields(fields, required...); err != nil {
		return err
	}
	for _, name := range forbidden {
		if _, exists := fields[name]; exists {
			return fmt.Errorf("mixed ACP MCP transport fields")
		}
	}
	for _, name := range arrays {
		var items []json.RawMessage
		if json.Unmarshal(fields[name], &items) != nil {
			return fmt.Errorf("invalid ACP MCP array")
		}
		for _, item := range items {
			if bytes.Equal(bytes.TrimSpace(item), []byte("null")) {
				return fmt.Errorf("invalid ACP MCP array item")
			}
			if name != "args" {
				var pair map[string]json.RawMessage
				if json.Unmarshal(item, &pair) != nil {
					return fmt.Errorf("invalid ACP MCP name/value pair")
				}
				if err := requireMCPFields(pair, "name", "value"); err != nil {
					return err
				}
			}
		}
	}
	candidate := MCPServer(p)
	if err := candidate.validate(); err != nil {
		return err
	}
	*s = candidate
	return nil
}

func requireMCPFields(fields map[string]json.RawMessage, names ...string) error {
	for _, name := range names {
		if raw, exists := fields[name]; !exists || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fmt.Errorf("missing or null ACP MCP field")
		}
	}
	return nil
}

type NewSessionParams struct {
	CWD        string      `json:"cwd"`
	MCPServers []MCPServer `json:"mcpServers"`
}

type NewSessionResult struct {
	SessionID     string            `json:"sessionId"`
	ConfigOptions []json.RawMessage `json:"configOptions,omitempty"`
	Modes         json.RawMessage   `json:"modes,omitempty"`
	Models        json.RawMessage   `json:"models,omitempty"`
	Meta          json.RawMessage   `json:"_meta,omitempty"`
}

type EmbeddedResource struct {
	URI      string  `json:"uri"`
	MIMEType string  `json:"mimeType,omitempty"`
	Text     *string `json:"text,omitempty"`
	Blob     *string `json:"blob,omitempty"`
}

type ContentBlock struct {
	Type        string            `json:"type"`
	Text        string            `json:"text,omitempty"`
	Data        string            `json:"data,omitempty"`
	MIMEType    string            `json:"mimeType,omitempty"`
	URI         string            `json:"uri,omitempty"`
	Name        string            `json:"name,omitempty"`
	Title       string            `json:"title,omitempty"`
	Description string            `json:"description,omitempty"`
	Size        *int64            `json:"size,omitempty"`
	Resource    *EmbeddedResource `json:"resource,omitempty"`
	// Raw 保留媒体／资源与未来内容；SDK 不读取资源或执行 payload。
	Raw json.RawMessage `json:"-"`
}

func TextBlock(text string) ContentBlock {
	return ContentBlock{Type: "text", Text: text}
}

func ImageBlock(mimeType, base64Data, uri string) ContentBlock {
	return ContentBlock{Type: "image", MIMEType: mimeType, Data: base64Data, URI: uri}
}

func AudioBlock(mimeType, base64Data string) ContentBlock {
	return ContentBlock{Type: "audio", MIMEType: mimeType, Data: base64Data}
}

func ResourceLinkBlock(uri, name, mimeType string, size int64) ContentBlock {
	block := ContentBlock{Type: "resource_link", URI: uri, Name: name, MIMEType: mimeType}
	if size >= 0 {
		v := size
		block.Size = &v
	}
	return block
}

func TextResourceBlock(uri, mimeType, text string) ContentBlock {
	value := text
	return ContentBlock{Type: "resource", Resource: &EmbeddedResource{URI: uri, MIMEType: mimeType, Text: &value}}
}

func BlobResourceBlock(uri, mimeType, base64Blob string) ContentBlock {
	value := base64Blob
	return ContentBlock{Type: "resource", Resource: &EmbeddedResource{URI: uri, MIMEType: mimeType, Blob: &value}}
}

// Validate 校验标准出站内容块字段；错误不回显媒体／二进制 payload。
func (b ContentBlock) Validate() error {
	if len(b.Raw) != 0 {
		return fmt.Errorf("outbound ACP content block must not carry Raw payload")
	}
	switch b.Type {
	case "text":
		return nil
	case "image", "audio":
		if b.MIMEType == "" || b.Data == "" {
			return fmt.Errorf("invalid ACP %s content block", b.Type)
		}
		if _, err := base64.StdEncoding.DecodeString(b.Data); err != nil {
			return fmt.Errorf("invalid ACP %s base64 data", b.Type)
		}
		return nil
	case "resource_link":
		if b.URI == "" || b.Name == "" || b.Size != nil && *b.Size < 0 {
			return fmt.Errorf("invalid ACP resource_link content block")
		}
		return nil
	case "resource":
		if b.Resource == nil || b.Resource.URI == "" {
			return fmt.Errorf("invalid ACP resource content block")
		}
		hasText, hasBlob := b.Resource.Text != nil, b.Resource.Blob != nil
		if hasText == hasBlob {
			return fmt.Errorf("invalid ACP embedded resource payload")
		}
		if hasBlob {
			if *b.Resource.Blob == "" {
				return fmt.Errorf("invalid ACP embedded resource payload")
			}
			if _, err := base64.StdEncoding.DecodeString(*b.Resource.Blob); err != nil {
				return fmt.Errorf("invalid ACP embedded resource base64 blob")
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported ACP content block type")
	}
}

func (b *ContentBlock) UnmarshalJSON(raw []byte) error {
	type plain ContentBlock
	var p plain
	if err := json.Unmarshal(raw, &p); err != nil || p.Type == "" {
		return fmt.Errorf("invalid ACP content block")
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	if p.Type == "text" {
		var text string
		if len(fields["text"]) == 0 || string(fields["text"]) == "null" || json.Unmarshal(fields["text"], &text) != nil {
			return fmt.Errorf("invalid ACP text content")
		}
	}
	*b = ContentBlock(p)
	if b.Type != "text" || len(fields) > 2 {
		b.Raw = append(json.RawMessage(nil), raw...)
	}
	return nil
}

func (b ContentBlock) MarshalJSON() ([]byte, error) {
	if len(b.Raw) != 0 {
		return append([]byte(nil), b.Raw...), nil
	}
	if b.Type == "text" {
		return json.Marshal(struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}{b.Type, b.Text})
	}
	type plain ContentBlock
	return json.Marshal(plain(b))
}

type PromptParams struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
}

type CancelParams struct {
	SessionID string `json:"sessionId"`
}

type StopReason string

const (
	EndTurn         StopReason = "end_turn"
	MaxTokens       StopReason = "max_tokens"
	MaxTurnRequests StopReason = "max_turn_requests"
	Refusal         StopReason = "refusal"
	Cancelled       StopReason = "cancelled"
)

type PromptResult struct {
	StopReason StopReason      `json:"stopReason"`
	Meta       json.RawMessage `json:"_meta,omitempty"`
}

// StopError 保留输出限制、拒绝与未知原因，避免误判为成功回合。
// 具体终态与取消错误映射由调用方决定。
type StopError struct{ Reason StopReason }

func (e *StopError) Error() string { return "ACP prompt stopped: " + string(e.Reason) }

type SessionUpdate struct {
	SessionID string          `json:"sessionId"`
	Update    json.RawMessage `json:"update"`
}

type MessageChunk struct {
	SessionUpdate string       `json:"sessionUpdate"`
	MessageID     string       `json:"messageId,omitempty"`
	Content       ContentBlock `json:"content"`
}

type Location struct {
	Path string  `json:"path"`
	Line *uint32 `json:"line,omitempty"`
}

type ToolContent struct {
	Type       string        `json:"type"`
	Content    *ContentBlock `json:"content,omitempty"`
	Path       string        `json:"path,omitempty"`
	OldText    *string       `json:"oldText,omitempty"`
	NewText    string        `json:"newText,omitempty"`
	TerminalID string        `json:"terminalId,omitempty"`
	SessionID  string        `json:"sessionId,omitempty"`
}

func (c ToolContent) MarshalJSON() ([]byte, error) {
	type plain ToolContent
	if c.Type == "diff" {
		// 空 newText 表示删除文本，diff schema 仍要求保留该字段。
		return json.Marshal(struct {
			plain
			NewText string `json:"newText"`
		}{plain(c), c.NewText})
	}
	return json.Marshal(plain(c))
}

// 指针区分省略的部分更新与显式替换，包括空 content/location 列表。
// null raw input/output 表示保留原值。
type ToolCall struct {
	SessionUpdate string          `json:"sessionUpdate,omitempty"`
	ToolCallID    string          `json:"toolCallId"`
	Title         *string         `json:"title,omitempty"`
	Kind          *string         `json:"kind,omitempty"`
	Status        *string         `json:"status,omitempty"`
	Content       *[]ToolContent  `json:"content,omitempty"`
	Locations     *[]Location     `json:"locations,omitempty"`
	RawInput      json.RawMessage `json:"rawInput,omitempty"`
	RawOutput     json.RawMessage `json:"rawOutput,omitempty"`
	Meta          json.RawMessage `json:"_meta,omitempty"`
}

type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

type PermissionParams struct {
	SessionID string             `json:"sessionId"`
	ToolCall  ToolCall           `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
}

type PermissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

type PermissionResult struct {
	Outcome PermissionOutcome `json:"outcome"`
}

func CancelledPermission() PermissionResult {
	return PermissionResult{Outcome: PermissionOutcome{Outcome: "cancelled"}}
}
