package acp

import "encoding/json"

// Capability 的非 nil 空对象显式声明能力；nil 在 wire 上省略。
type Capability struct {
	Meta json.RawMessage `json:"_meta,omitempty"`
}

type ClientCapabilities struct {
	FS        *FileSystemCapabilities    `json:"fs,omitempty"`
	Terminal  bool                       `json:"terminal,omitempty"`
	Session   *ClientSessionCapabilities `json:"session,omitempty"`
	Subagents *Capability                `json:"subagents,omitempty"`
	Plan      *Capability                `json:"plan,omitempty"`
	Meta      json.RawMessage            `json:"_meta,omitempty"`
}

type FileSystemCapabilities struct {
	ReadTextFile  bool `json:"readTextFile,omitempty"`
	WriteTextFile bool `json:"writeTextFile,omitempty"`
}

type ClientSessionCapabilities struct {
	ConfigOptions *ConfigOptionsCapabilities `json:"configOptions,omitempty"`
	// 以下扩展来自 schema.unstable.json，必须显式装配后使用。
	UnstableCursors *Capability     `json:"cursors,omitempty"`
	UnstableRewind  *Capability     `json:"rewind,omitempty"`
	Meta            json.RawMessage `json:"_meta,omitempty"`
}

type ConfigOptionsCapabilities struct {
	Boolean *Capability     `json:"boolean,omitempty"`
	Meta    json.RawMessage `json:"_meta,omitempty"`
}

type SessionCapabilities struct {
	List            *Capability     `json:"list,omitempty"`
	Delete          *Capability     `json:"delete,omitempty"`
	Title           *Capability     `json:"title,omitempty"`
	Resume          *Capability     `json:"resume,omitempty"`
	Close           *Capability     `json:"close,omitempty"`
	UnstableFork    *Capability     `json:"fork,omitempty"`
	UnstableOptions *Capability     `json:"options,omitempty"`
	Meta            json.RawMessage `json:"_meta,omitempty"`
}

type AgentAuthCapabilities struct {
	Status *Capability     `json:"status,omitempty"`
	Logout *Capability     `json:"logout,omitempty"`
	Meta   json.RawMessage `json:"_meta,omitempty"`
}

func (c ClientCapabilities) supportsBoolean() bool {
	return c.Session != nil && c.Session.ConfigOptions != nil && c.Session.ConfigOptions.Boolean != nil
}
