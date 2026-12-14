package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

// Library 属于 Spool 的运行时资源，不是 Agent 的持久设置。
type agentLibrary struct {
	servers     []library.Entry
	mcpNames    map[string]string
	roots       []string
	plugins     []string
	skills      map[string]library.Entry
	claudeNames map[string]string
	headerEnv   []string
	headerNames map[string]map[string]string
	codexReady  bool
}

func requestLibrary(request AgentRequest) library.Runtime {
	if request.SummaryOnly || request.NotesOnly {
		return library.Runtime{}
	}
	return request.Library
}

func libraryRuntimeKey(request AgentRequest) string {
	value := requestLibrary(request)
	if value.Revision == "" && len(value.MCPs) == 0 && len(value.Skills) == 0 {
		return ""
	}
	// Runtime.Revision 已覆盖完整资源内容；缓存键不能再次编码 Skill 正文。
	if value.Revision != "" {
		return value.Revision
	}
	versions := make([]library.Summary, 0, len(value.MCPs)+len(value.Skills))
	for _, entries := range [][]library.Entry{value.MCPs, value.Skills} {
		for _, entry := range entries {
			versions = append(versions, entry.Summary())
		}
	}
	body, _ := json.Marshal(versions)
	return fmt.Sprintf("%x", sha256.Sum256(body))
}

func validateLibrarySkillRequest(request AgentRequest) error {
	id, err := chatmodel.ParseLibrarySkillCommand(request.Prompt)
	if err != nil || id == "" {
		return err
	}
	for _, entry := range requestLibrary(request).Skills {
		if entry.ID == id && entry.Kind == library.KindSkill && entry.Enabled && entry.Skill != nil && library.UserInvocable(*entry.Skill) {
			return nil
		}
	}
	return fmt.Errorf("Library Skill is unavailable or not user-invocable (no prompt fallback)")
}

func libraryToken(id string) string  { return "library:" + id }
func libraryPlugin(id string) string { return "spool-library-" + id }

func prepareAgentLibrary(ctx context.Context, request AgentRequest) (*agentLibrary, func(), error) {
	runtime := requestLibrary(request)
	if len(runtime.MCPs) == 0 && len(runtime.Skills) == 0 {
		return nil, func() {}, nil
	}
	if err := library.ValidateRuntimeSize(runtime); err != nil {
		return nil, nil, err
	}
	value := &agentLibrary{skills: map[string]library.Entry{}, claudeNames: map[string]string{}, headerNames: map[string]map[string]string{}, mcpNames: map[string]string{}}
	seen := map[string]bool{}
	for _, entry := range runtime.MCPs {
		if !chatmodel.ValidID(entry.ID) || entry.Kind != library.KindMCP || !entry.Enabled || entry.MCP == nil || seen[entry.ID] {
			return nil, nil, fmt.Errorf("Invalid Library MCP resource")
		}
		seen[entry.ID] = true
		if err := library.ValidateMCP(*entry.MCP); err != nil {
			return nil, nil, err
		}
		if request.Backend == chatmodel.BackendCodex && entry.MCP.Transport == "sse" {
			return nil, nil, fmt.Errorf("Codex Library MCP does not support SSE; no message was sent")
		}
		value.servers = append(value.servers, entry)
		if request.Backend == chatmodel.BackendCodex && len(entry.MCP.Headers) != 0 {
			names := map[string]string{}
			for header, secret := range entry.MCP.Headers {
				name := "SPOOL_LIBRARY_" + strings.ReplaceAll(newUUID(), "-", "")
				value.headerEnv = append(value.headerEnv, name+"="+secret)
				names[header] = name
			}
			value.headerNames[entry.ID] = names
		}
	}
	if len(runtime.Skills) == 0 {
		return value, func() {}, nil
	}
	root, err := claudePromptScratchDir()
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(root) }
	failed := true
	defer func() {
		if failed {
			cleanup()
		}
	}()
	for _, entry := range runtime.Skills {
		if !chatmodel.ValidID(entry.ID) || entry.Kind != library.KindSkill || !entry.Enabled || entry.Skill == nil || seen[entry.ID] {
			return nil, nil, fmt.Errorf("Invalid Library Skill resource")
		}
		seen[entry.ID] = true
		normalized, err := library.NormalizeEntry(entry)
		if err != nil {
			return nil, nil, err
		}
		entry = normalized
		name := entry.Skill.Name
		plugin := filepath.Join(root, entry.ID)
		directory := filepath.Join(plugin, "skills", name)
		if err := os.MkdirAll(directory, 0700); err != nil {
			return nil, nil, err
		}
		for _, file := range entry.Skill.Files {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			path := filepath.Join(directory, filepath.FromSlash(file.Path))
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				return nil, nil, err
			}
			mode := os.FileMode(0600)
			if file.Executable {
				mode = 0700
			}
			if err := writeLibrarySkillFile(path, file.Content, mode); err != nil {
				return nil, nil, err
			}
		}
		manifest, _ := json.Marshal(map[string]string{"name": libraryPlugin(entry.ID), "version": "1.0.0", "description": entry.Description})
		if err := os.MkdirAll(filepath.Join(plugin, ".claude-plugin"), 0700); err != nil {
			return nil, nil, err
		}
		if err := os.WriteFile(filepath.Join(plugin, ".claude-plugin", "plugin.json"), manifest, 0600); err != nil {
			return nil, nil, err
		}
		directory, err = filepath.EvalSymlinks(directory)
		if err != nil {
			return nil, nil, err
		}
		value.plugins = append(value.plugins, plugin)
		value.roots = append(value.roots, directory)
		value.skills[canonicalLibraryPath(filepath.Join(directory, "SKILL.md"))] = entry
		value.claudeNames[libraryToken(entry.ID)] = libraryPlugin(entry.ID) + ":" + name
	}
	failed = false
	return value, cleanup, nil
}

// 物化目录必须拒绝覆盖，即使目标文件系统还存在其他等价路径规则。
func writeLibrarySkillFile(path string, content []byte, mode os.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(content)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func canonicalLibraryPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(path)
}

func (p *agentProcess) initializeLibrarySkills(ctx context.Context) error {
	value := p.library
	if value == nil || len(value.roots) == 0 || value.codexReady {
		return nil
	}
	// 原生技能仍使用原来的搜索路径；额外 roots 只属于这个 Chat 的进程。
	baseline, err := p.codexSkills(ctx, p.cmd.Dir)
	if err != nil {
		return err
	}
	names := map[string]bool{}
	for _, skill := range baseline {
		names[skill.name] = true
	}
	for _, entry := range value.skills {
		if names[entry.Skill.Name] {
			return fmt.Errorf("Library Skill %q conflicts with an existing Skill; rename it before binding", entry.Name)
		}
		names[entry.Skill.Name] = true
	}
	// 参数来自目标 Codex 的 SkillsExtraRootsSetParams schema，而非推测。
	if _, err := p.codexRPC(ctx, "skills/extraRoots/set", map[string]any{"extraRoots": value.roots}); err != nil {
		return fmt.Errorf("Library Skills require Codex extra-roots support; update the CLI or check its policy")
	}
	discovered, err := p.codexSkills(ctx, p.cmd.Dir)
	if err != nil {
		return err
	}
	found := map[string]bool{}
	for _, skill := range discovered {
		found[canonicalLibraryPath(skill.path)] = true
	}
	for path, entry := range value.skills {
		if !found[path] {
			return fmt.Errorf("Library Skill %q is unavailable with this Codex version or policy", entry.Name)
		}
	}
	value.codexReady = true
	return nil
}

func (p *agentProcess) libraryClaudeCommands(commands []chatmodel.SlashCommand, initialization map[string]any) []chatmodel.SlashCommand {
	if p.library == nil {
		return commands
	}
	entries := map[string]library.Entry{}
	for _, entry := range p.library.skills {
		entries[p.library.claudeNames[libraryToken(entry.ID)]] = entry
	}
	out := make([]chatmodel.SlashCommand, 0, len(commands)+len(entries))
	for _, command := range commands {
		if _, bound := entries[command.Name]; !bound {
			out = append(out, command)
		}
	}
	// initialize 确认可执行性；库内元数据不依赖可选的 get_skills_dialog。
	for _, command := range claudeCommands(initialization) {
		entry, bound := entries[command.Name]
		if !bound || entry.Skill == nil || !library.UserInvocable(*entry.Skill) {
			continue
		}
		command.Name, command.Scope, command.Kind, command.Aliases = libraryToken(entry.ID), "library", "skill", nil
		command.DisplayName, command.PluginID, command.Builtin = entry.Name, entry.ID, false
		command.Description = entry.Description
		if command.Description == "" {
			command.Description = entry.Skill.Description
		}
		out = append(out, command)
	}
	slices.SortFunc(out, func(a, b chatmodel.SlashCommand) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func (p *agentProcess) validateClaudeLibrary(ctx context.Context, initialization map[string]any) error {
	if p.library == nil || len(p.library.claudeNames) == 0 {
		return nil
	}
	found := map[string]bool{}
	for _, command := range claudeCommands(initialization) {
		found[command.Name] = true
	}
	missing := false
	for _, native := range p.library.claudeNames {
		missing = missing || !found[native]
	}
	if missing {
		// model-only Skill 可以没有 slash 命令，但必须能由原生目录确认。
		dialog, err := p.claudeControl(ctx, map[string]any{"subtype": "get_skills_dialog"})
		if err == nil {
			rows, _ := dialog["skills"].([]any)
			for _, raw := range rows {
				row, _ := raw.(map[string]any)
				if row["state"] != "off" && row["state"] != "disabled" {
					found[stringValue(row["display_name"])], found[stringValue(row["name"])] = true, true
				}
			}
		}
	}
	for _, native := range p.library.claudeNames {
		if !found[native] {
			return fmt.Errorf("Library Skills are unavailable with this Claude Code version or policy; update the CLI")
		}
	}
	return nil
}

func (p *agentProcess) codexLibraryOverrides(ctx context.Context, directory string) (map[string]any, error) {
	overrides := map[string]any{}
	if p.library == nil || len(p.library.servers) == 0 {
		return overrides, nil
	}
	result, err := p.codexRPC(ctx, "config/read", map[string]any{"includeLayers": false, "cwd": directory})
	if err != nil {
		return nil, fmt.Errorf("Could not inspect existing MCP configuration")
	}
	config, ok := result["config"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("Could not inspect existing MCP configuration")
	}
	servers, ok := config["mcp_servers"].(map[string]any)
	if !ok && config["mcp_servers"] != nil {
		return nil, fmt.Errorf("Could not inspect existing MCP configuration")
	}
	used := map[string]bool{}
	for name := range servers {
		used[name] = true
	}
	for _, entry := range p.library.servers {
		base := "spool_library_" + entry.ID
		name := base
		for suffix := 2; used[name]; suffix++ {
			name = fmt.Sprintf("%s_%d", base, suffix)
		}
		used[name] = true
		p.library.mcpNames[entry.ID] = name
		prefix, mcp := "mcp_servers."+name+".", entry.MCP
		overrides[prefix+"enabled"] = true
		if mcp.Transport == "stdio" {
			overrides[prefix+"command"] = mcp.Command
			if len(mcp.Args) != 0 {
				overrides[prefix+"args"] = mcp.Args
			}
			if len(mcp.Env) != 0 {
				overrides[prefix+"env"] = mcp.Env
			}
		} else {
			overrides[prefix+"url"] = mcp.URL
			if names := p.library.headerNames[entry.ID]; len(names) != 0 {
				overrides[prefix+"env_http_headers"] = names
			}
		}
	}
	return overrides, nil
}

func claudeLibraryMCPConfig(application MCPServer, value *agentLibrary) (string, func(), error) {
	servers := map[string]any{}
	if application != (MCPServer{}) {
		servers["spool_code_mode_"+strings.ReplaceAll(newUUID(), "-", "")] = map[string]any{"type": "http", "url": application.URL, "headers": map[string]string{"Authorization": "Bearer " + application.Token}}
	}
	for _, entry := range value.servers {
		mcp := entry.MCP
		config := map[string]any{"type": mcp.Transport}
		if mcp.Transport == "stdio" {
			config["command"] = mcp.Command
			if len(mcp.Args) != 0 {
				config["args"] = mcp.Args
			}
			if len(mcp.Env) != 0 {
				config["env"] = mcp.Env
			}
		} else {
			config["url"] = mcp.URL
			if len(mcp.Headers) != 0 {
				config["headers"] = mcp.Headers
			}
		}
		// Claude 采用不可预测的独立名称，避免覆盖任何已有服务器。
		name := "spool_library_" + entry.ID + "_" + strings.ReplaceAll(newUUID(), "-", "")
		value.mcpNames[entry.ID] = name
		servers[name] = config
	}
	root, err := claudePromptScratchDir()
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(root) }
	body, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err == nil {
		err = os.WriteFile(filepath.Join(root, "mcp.json"), body, 0600)
	}
	if err != nil {
		cleanup()
		return "", nil, err
	}
	return filepath.Join(root, "mcp.json"), cleanup, nil
}
