package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"spool/internal/library"
	"spool/internal/workspace"
)

// 本机管理输出也只提供安全摘要，避免终端或日志泄露命令参数和凭据。
type localLibrary struct {
	library.Summary
	MCP   *localLibraryMCP   `json:"mcp,omitempty"`
	Skill *localLibrarySkill `json:"skill,omitempty"`
}

type localLibraryMCP struct {
	Transport  string   `json:"transport"`
	HasCommand bool     `json:"has_command"`
	HasURL     bool     `json:"has_url"`
	ArgsCount  int      `json:"args_count"`
	EnvKeys    []string `json:"env_keys"`
	HeaderKeys []string `json:"header_keys"`
}

type localLibrarySkill struct {
	Name        string             `json:"name"`
	Description string             `json:"description,omitempty"`
	Files       []localLibraryFile `json:"files"`
}

type localLibraryFile struct {
	Path       string `json:"path"`
	Size       int    `json:"size"`
	Executable bool   `json:"executable,omitempty"`
}

func libraryJSON(e library.Entry) localLibrary {
	out := localLibrary{Summary: e.Summary()}
	if e.MCP != nil {
		m := &localLibraryMCP{Transport: e.MCP.Transport, HasCommand: e.MCP.Command != "", HasURL: e.MCP.URL != "", ArgsCount: len(e.MCP.Args), EnvKeys: []string{}, HeaderKeys: []string{}}
		for key := range e.MCP.Env {
			m.EnvKeys = append(m.EnvKeys, key)
		}
		for key := range e.MCP.Headers {
			m.HeaderKeys = append(m.HeaderKeys, key)
		}
		slices.Sort(m.EnvKeys)
		slices.Sort(m.HeaderKeys)
		out.MCP = m
	}
	if e.Skill != nil {
		s := &localLibrarySkill{Name: e.Skill.Name, Description: e.Skill.Description, Files: []localLibraryFile{}}
		for _, file := range e.Skill.Files {
			s.Files = append(s.Files, localLibraryFile{Path: file.Path, Size: len(file.Content), Executable: file.Executable})
		}
		out.Skill = s
	}
	return out
}

func libraryBindingIDs(value string) []string {
	out := []string{}
	if strings.TrimSpace(value) == "" {
		return out
	}
	for _, id := range strings.Split(value, ",") {
		out = append(out, strings.TrimSpace(id))
	}
	return out
}

func readLibraryJSON(file string, target any) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil {
		return err
	}
	if len(body) > 1<<20 {
		return fmt.Errorf("library JSON 文件超过 1 MiB 限制")
	}
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("library JSON 无效或包含未知字段")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("library JSON 必须只包含一个值")
	}
	return nil
}

func librarySelector(c *command) *string {
	ref := c.flags.String("library", "", "library 条目 ID（必填）")
	c.flags.StringVar(ref, "id", "", "--library 的别名")
	return ref
}

func addLibrary(root *command, out io.Writer) {
	c := root.add("library", "管理本机 MCP 与 Skill 库", "沿用本机 administration 租约，服务必须停止。所有输出均隐藏凭据与资源正文，导入不会执行脚本。")
	list := c.add("list", "列出安全元数据", "")
	list.run = func(_ context.Context, s *workspace.Service) error {
		items, err := s.Store.LibraryItems()
		if err != nil {
			return err
		}
		return writeJSON(out, items)
	}
	show := c.add("show", "查看条目的脱敏摘要", "只展示传输类型、凭据字段名称和资源路径/大小，不展示原文。")
	ref := librarySelector(show)
	show.validate = func() error { return required("library", *ref) }
	show.run = func(_ context.Context, s *workspace.Service) error {
		item, err := s.Store.LibraryItem(*ref)
		if err != nil {
			return err
		}
		return writeJSON(out, libraryJSON(item))
	}
	for _, action := range []string{"add", "update"} {
		n := c.add(action, "保存或更新 MCP / Skill 元数据", "MCP 可由 --mcp JSON 文件提供，或使用传输字段。--args 为 JSON 字符串数组，--env/--headers 为 JSON 对象文件；{} 清除凭据，未提供则保留。Skill 资源通过 import 完整导入。只有显式提供的 update 字段改变。")
		var ref string
		if action == "update" {
			ref = ""
			n.flags.StringVar(&ref, "library", "", "library 条目 ID（必填）")
			n.flags.StringVar(&ref, "id", "", "--library 的别名")
		}
		kind := n.flags.String("kind", "mcp", "条目类型：mcp；Skill 使用 import")
		name := n.flags.String("name", "", "条目名称（add 必填）")
		description := n.flags.String("description", "", "条目描述，显式空值清除")
		enabled := n.flags.Bool("enabled", true, "是否启用，停用后保留项目绑定")
		mcpFile := n.flags.String("mcp", "", "完整 MCP 配置 JSON 文件")
		transport := n.flags.String("transport", "", "stdio、http（Streamable HTTP）或 sse")
		command := n.flags.String("command", "", "stdio 可执行命令，不经 shell 解释")
		args := n.flags.String("args", "", "stdio 参数 JSON 字符串数组")
		env := n.flags.String("env", "", "stdio 环境变量 JSON 对象文件")
		url := n.flags.String("url", "", "Streamable HTTP／SSE 地址")
		headers := n.flags.String("headers", "", "HTTP／SSE headers JSON 对象文件")
		n.validate = func() error {
			if action == "add" {
				if *kind != "mcp" {
					return usage("Skill 资源请使用 library import")
				}
				return required("name", *name)
			}
			if err := required("library", ref); err != nil {
				return err
			}
			if n.flags.NFlag() < 2 {
				return usage("请提供至少一个要更新的 library 字段")
			}
			return nil
		}
		n.run = func(_ context.Context, s *workspace.Service) error {
			item := library.Entry{Kind: library.KindMCP, Enabled: true, MCP: &library.MCPConfig{}}
			var err error
			if action == "update" {
				item, err = s.Store.LibraryItem(ref)
				if err != nil {
					return err
				}
			}
			if changed(n, "kind") && library.Kind(*kind) != item.Kind {
				return fmt.Errorf("library 条目类型不能改变")
			}
			if changed(n, "name") {
				item.Name = *name
			}
			if changed(n, "description") {
				item.Description = *description
			}
			if changed(n, "enabled") {
				item.Enabled = *enabled
			}
			mcpChanged := false
			for _, field := range []string{"mcp", "transport", "command", "args", "env", "url", "headers"} {
				mcpChanged = mcpChanged || changed(n, field)
			}
			if item.Kind != library.KindMCP && mcpChanged {
				return fmt.Errorf("Skill 条目不能更新 MCP 字段")
			}
			if changed(n, "mcp") {
				item.MCP = &library.MCPConfig{}
				if err := readLibraryJSON(*mcpFile, item.MCP); err != nil {
					return err
				}
			}
			if item.MCP != nil {
				if changed(n, "transport") {
					item.MCP.Transport = *transport
				}
				if changed(n, "command") {
					item.MCP.Command = *command
				}
				if changed(n, "args") {
					if err := json.Unmarshal([]byte(*args), &item.MCP.Args); err != nil {
						return fmt.Errorf("--args 必须为 JSON 字符串数组")
					}
				}
				if changed(n, "env") {
					var values map[string]string
					if err := readLibraryJSON(*env, &values); err != nil {
						return err
					}
					if values == nil {
						return fmt.Errorf("--env 必须为 JSON 对象，使用 {} 清除")
					}
					item.MCP.Env = values
				}
				if changed(n, "url") {
					item.MCP.URL = *url
				}
				if changed(n, "headers") {
					var values map[string]string
					if err := readLibraryJSON(*headers, &values); err != nil {
						return err
					}
					if values == nil {
						return fmt.Errorf("--headers 必须为 JSON 对象，使用 {} 清除")
					}
					item.MCP.Headers = values
				}
			}
			item, err = s.Store.SaveLibraryItem(item)
			if err != nil {
				return err
			}
			return writeJSON(out, libraryJSON(item))
		}
	}
	imp := c.add("import", "将 Skill 复制到 Spool 管理的标准目录", "文件存于数据目录 skills/<SKILL.md frontmatter name>/SKILL.md，scripts/references 位于同一 Skill 目录；目录名不是资源 ID 或显示名称。原生 Skill 名称冲突时拒绝保存。SQLite 不保存文件正文，revision 仅作内容版本/缓存字段。导入复制，不监听来源目录。SKILL.md 必须含 name/description YAML frontmatter。拒绝链接、特殊文件和不安全路径；保留可执行位。提供 --library 可替换既有 Skill 的全部资源。")
	id := imp.flags.String("library", "", "要替换的 Skill 条目 ID，未提供则创建")
	imp.flags.StringVar(id, "id", "", "--library 的别名")
	directory := imp.flags.String("directory", "", "Skill 来源目录（必填）")
	name := imp.flags.String("name", "", "显示名称，默认使用 frontmatter name")
	description := imp.flags.String("description", "", "显示描述，默认使用 frontmatter description")
	enabled := imp.flags.Bool("enabled", true, "是否启用")
	imp.validate = func() error { return required("directory", *directory) }
	imp.run = func(_ context.Context, s *workspace.Service) error {
		item := library.Entry{Kind: library.KindSkill, Enabled: true}
		var err error
		if *id != "" {
			item, err = s.Store.LibraryItem(*id)
			if err != nil {
				return err
			}
		}
		if changed(imp, "name") {
			item.Name = *name
		}
		if changed(imp, "description") {
			item.Description = *description
		}
		if changed(imp, "enabled") {
			item.Enabled = *enabled
		}
		item, err = s.Store.ImportLibrarySkill(item, *directory)
		if err != nil {
			return err
		}
		return writeJSON(out, libraryJSON(item))
	}
	del := c.add("delete", "删除未被项目引用的条目", "归档项目的绑定同样阻止删除；请先清除相关项目绑定。")
	deleteID := librarySelector(del)
	del.validate = func() error { return required("library", *deleteID) }
	del.run = func(_ context.Context, s *workspace.Service) error {
		if err := s.Store.DeleteLibraryItem(*deleteID); err != nil {
			return err
		}
		return writeJSON(out, map[string]string{"deleted": *deleteID})
	}
}
