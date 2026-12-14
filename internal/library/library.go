// Package library 定义项目可绑定的 MCP 配置与不可变 Skill 快照。
package library

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Kind string

const (
	KindMCP   Kind = "mcp"
	KindSkill Kind = "skill"
)

type MCPConfig struct {
	Transport string            `json:"transport"`
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
}

type File struct {
	Path       string `json:"path"`
	Content    []byte `json:"content"`
	Executable bool   `json:"executable,omitempty"`
}

type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Files       []File `json:"files"`
}

type Entry struct {
	ID          string     `json:"id"`
	Kind        Kind       `json:"kind"`
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	Enabled     bool       `json:"enabled"`
	Revision    string     `json:"revision"`
	MCP         *MCPConfig `json:"mcp,omitempty"`
	Skill       *Skill     `json:"skill,omitempty"`
}

type Summary struct {
	ID          string `json:"id"`
	Kind        Kind   `json:"kind"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Enabled     bool   `json:"enabled"`
	Revision    string `json:"revision"`
	Transport   string `json:"transport,omitempty"`
}

type Bindings struct {
	MCPs   []string `json:"mcps"`
	Skills []string `json:"skills"`
}

// 单次运行时对已存储 JSON 和未编码资源内容分别施加同一上限。
const MaxRuntimeBytes = 64 << 20

const MaxRuntimeEntries = 512

type Runtime struct {
	Revision string
	MCPs     []Entry
	Skills   []Entry
}

// ValidateRuntimeSize 在规范化和物化复制前限制总量，不重新序列化资源正文。
func ValidateRuntimeSize(runtime Runtime) error {
	if len(runtime.MCPs)+len(runtime.Skills) > MaxRuntimeEntries {
		return fmt.Errorf("Library runtime has too many resources")
	}
	remaining := MaxRuntimeBytes
	add := func(size int) error {
		if size > remaining {
			return fmt.Errorf("Library runtime exceeds the 64 MiB resource limit")
		}
		remaining -= size
		return nil
	}
	for _, entries := range [][]Entry{runtime.MCPs, runtime.Skills} {
		for _, entry := range entries {
			if err := add(len(entry.ID) + len(entry.Name) + len(entry.Description) + len(entry.Revision)); err != nil {
				return err
			}
			if mcp := entry.MCP; mcp != nil {
				if err := add(len(mcp.Transport) + len(mcp.Command) + len(mcp.URL)); err != nil {
					return err
				}
				for _, arg := range mcp.Args {
					if err := add(len(arg)); err != nil {
						return err
					}
				}
				for _, values := range []map[string]string{mcp.Env, mcp.Headers} {
					for key, value := range values {
						if err := add(len(key) + len(value)); err != nil {
							return err
						}
					}
				}
			}
			if skill := entry.Skill; skill != nil {
				if err := add(len(skill.Name) + len(skill.Description)); err != nil {
					return err
				}
				for _, file := range skill.Files {
					if err := add(len(file.Path) + len(file.Content)); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func (e Entry) Summary() Summary {
	result := Summary{ID: e.ID, Kind: e.Kind, Name: e.Name, Description: e.Description, Enabled: e.Enabled, Revision: e.Revision}
	if e.Kind == KindMCP && e.MCP != nil {
		result.Transport = e.MCP.Transport
	}
	return result
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var headerName = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

// ValidateMCP 拒绝不同传输类型之间混用字段，错误信息不回显凭据。
func ValidateMCP(c MCPConfig) error {
	if len(c.Command) > 4096 || len(c.URL) > 8192 || len(c.Args) > 256 || len(c.Env) > 256 || len(c.Headers) > 128 {
		return fmt.Errorf("MCP 配置超过大小限制")
	}
	switch c.Transport {
	case "stdio":
		if strings.TrimSpace(c.Command) == "" || hasControl(c.Command) {
			return fmt.Errorf("stdio MCP 必须提供有效 command")
		}
		if c.URL != "" || len(c.Headers) != 0 {
			return fmt.Errorf("stdio MCP 不允许 URL 或 headers")
		}
	case "http", "sse":
		if c.Command != "" || len(c.Args) != 0 || len(c.Env) != 0 {
			return fmt.Errorf("远程 MCP 不允许 command、args 或 env")
		}
		u, err := url.Parse(c.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" || hasControl(c.URL) {
			return fmt.Errorf("远程 MCP 必须提供不含用户信息或片段的 HTTP(S) URL")
		}
		if _, err = http.NewRequest(http.MethodPost, c.URL, nil); err != nil {
			return fmt.Errorf("远程 MCP URL 无效")
		}
	default:
		return fmt.Errorf("MCP transport 必须为 stdio、http（Streamable HTTP）或 sse")
	}
	for _, arg := range c.Args {
		if len(arg) > 32768 || strings.ContainsRune(arg, 0) || !utf8.ValidString(arg) {
			return fmt.Errorf("MCP args 无效或超过大小限制")
		}
	}
	for key, value := range c.Env {
		if !envName.MatchString(key) || len(value) > 32768 || strings.ContainsRune(value, 0) || !utf8.ValidString(value) {
			return fmt.Errorf("MCP env 无效或超过大小限制")
		}
	}
	seenHeaders := map[string]bool{}
	for key, value := range c.Headers {
		canonical := strings.ToLower(key)
		if !headerName.MatchString(key) || len(value) > 32768 || hasControl(value) || seenHeaders[canonical] {
			return fmt.Errorf("MCP headers 无效、重复或超过大小限制")
		}
		seenHeaders[canonical] = true
	}
	return nil
}

func hasControl(s string) bool {
	return !utf8.ValidString(s) || strings.IndexFunc(s, unicode.IsControl) >= 0
}

// NormalizeEntry 校验完整条目并以全部内容计算版本，版本包含敏感字段但不泄露原文。
func NormalizeEntry(e Entry) (Entry, error) {
	e.Name = strings.TrimSpace(e.Name)
	e.Description = strings.TrimSpace(e.Description)
	if e.ID != "" && (len(e.ID) > 128 || hasControl(e.ID) || strings.ContainsAny(e.ID, "/\\")) {
		return e, fmt.Errorf("library ID 无效")
	}
	switch e.Kind {
	case KindMCP:
		if e.MCP == nil || e.Skill != nil {
			return e, fmt.Errorf("MCP 条目必须且只能提供 mcp 配置")
		}
		if err := ValidateMCP(*e.MCP); err != nil {
			return e, err
		}
	case KindSkill:
		if e.Skill == nil || e.MCP != nil {
			return e, fmt.Errorf("Skill 条目必须且只能提供 skill 快照")
		}
		skill, err := NormalizeSkill(*e.Skill)
		if err != nil {
			return e, err
		}
		e.Skill = &skill
		if e.Name == "" {
			e.Name = skill.Name
		}
	default:
		return e, fmt.Errorf("library kind 必须为 mcp 或 skill")
	}
	if e.Name == "" || len(e.Name) > 120 || hasControl(e.Name) {
		return e, fmt.Errorf("library 名称必填且最多 120 字节")
	}
	if len(e.Description) > 4096 || !utf8.ValidString(e.Description) || strings.ContainsRune(e.Description, 0) {
		return e, fmt.Errorf("library 描述无效或超过 4096 字节")
	}
	e.Revision = ""
	body, err := json.Marshal(e)
	if err != nil {
		return e, err
	}
	digest := sha256.Sum256(body)
	e.Revision = hex.EncodeToString(digest[:])
	return e, nil
}
