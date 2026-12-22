package model

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// AgentCapabilities 是宿主已接线的能力，不是 Agent 广告能力或用户授权。
type AgentCapabilities struct {
	Config                  bool `json:"config"`
	ConfigCatalog           bool `json:"config_catalog,omitempty"`
	Resume                  bool `json:"resume"`
	Rename                  bool `json:"rename"`
	Archive                 bool `json:"archive,omitempty"`
	Delete                  bool `json:"delete"`
	MCP                     bool `json:"mcp"`
	Media                   bool `json:"media"`
	Steering                bool `json:"steering"`
	Fork                    bool `json:"fork"`
	ForkFromReply           bool `json:"fork_from_reply,omitempty"`
	LibraryMCP              bool `json:"library_mcp,omitempty"`
	LibraryStdio            bool `json:"library_stdio,omitempty"`
	LibrarySSE              bool `json:"library_sse,omitempty"`
	LibrarySkills           bool `json:"library_skills,omitempty"`
	HistoryBind             bool `json:"history_bind,omitempty"`
	Commands                bool `json:"commands,omitempty"`
	NativeSkills            bool `json:"native_skills,omitempty"`
	CommandCatalogWhileBusy bool `json:"command_catalog_while_busy,omitempty"`
}

// AgentConfigOption 发布可编辑字段的公共投影，不包含 provider 私有元数据。
type AgentConfigOption struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	Description  string              `json:"description,omitempty"`
	Category     string              `json:"category,omitempty"`
	Type         string              `json:"type"`
	CurrentValue any                 `json:"current_value"`
	Options      []AgentConfigChoice `json:"options,omitempty"`
}

type AgentConfigChoice struct {
	Value string `json:"value"`
	Name  string `json:"name"`
	Group string `json:"group,omitempty"`
}

// AgentState 属于聊天，空的选项快照必须清除客户端的旧配置。
type AgentState struct {
	NativeSessionID  string              `json:"-"` // host-only binding; never exposed to clients
	Status           string              `json:"status"`
	Connected        bool                `json:"connected"`
	Cleanup          string              `json:"cleanup,omitempty"`
	Capabilities     AgentCapabilities   `json:"capabilities"`
	ConfigOptions    []AgentConfigOption `json:"config_options"`
	CommandsRevision string              `json:"commands_revision,omitempty"`
	Error            string              `json:"error,omitempty"`
	PendingApproval  *ApprovalRequest    `json:"pending_approval,omitempty"`
}

// AgentConfigSettings 保留 false；客户端仅在实际使用配置时发送该字段。
type AgentConfigSettings map[string]json.RawMessage

// ValidateAgentConfigOptions 仅检查输入边界，当前配置允许值由 runner 重新核对。
func ValidateAgentConfigOptions(options CodexOptions) error {
	if len(options.Model) > 4096 || len(options.ReasoningEffort) > 4096 || !utf8.ValidString(options.Model) || !utf8.ValidString(options.ReasoningEffort) || strings.ContainsAny(options.Model+options.ReasoningEffort, "\x00\r\n") || len(options.ConfigOptions) > 64 {
		return fmt.Errorf("Invalid Agent configuration")
	}
	bytes := 0
	for id, raw := range options.ConfigOptions {
		bytes += len(id) + len(raw)
		if id == "" || len(id) > 4096 || !utf8.ValidString(id) || strings.ContainsAny(id, "\x00\r\n") || len(raw) > 8192 || bytes > 65536 {
			return fmt.Errorf("Invalid Agent configuration")
		}
		var value any
		if json.Unmarshal(raw, &value) != nil {
			return fmt.Errorf("Invalid Agent configuration")
		}
		switch v := value.(type) {
		case string:
			if !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
				return fmt.Errorf("Invalid Agent configuration")
			}
		case bool:
		default:
			return fmt.Errorf("Agent configuration requires a string or boolean")
		}
	}
	return nil
}
