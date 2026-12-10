package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

func TestLibraryClaudeMCPOptionalFieldsHaveNativeTypes(t *testing.T) {
	for _, populated := range []bool{false, true} {
		t.Run(map[bool]string{false: "未配置", true: "已配置"}[populated], func(t *testing.T) {
			stdio := &library.MCPConfig{Transport: "stdio", Command: "tool"}
			http := &library.MCPConfig{Transport: "http", URL: "https://example.invalid/mcp"}
			if populated {
				stdio.Args, stdio.Env = []string{"--read"}, map[string]string{"TOKEN": "test-only"}
				http.Headers = map[string]string{"Authorization": "test-only"}
			}
			value := &agentLibrary{mcpNames: map[string]string{}, servers: []library.Entry{
				{ID: "stdio", MCP: stdio}, {ID: "http", MCP: http},
			}}
			path, cleanup, err := claudeLibraryMCPConfig(MCPServer{}, value)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(cleanup)
			body, err := os.ReadFile(path)
			var result struct {
				Servers map[string]map[string]any `json:"mcpServers"`
			}
			if err != nil || json.Unmarshal(body, &result) != nil || len(result.Servers) != 2 {
				t.Fatal("MCP 配置无效", err)
			}
			for _, server := range result.Servers {
				fields := []string{"headers"}
				if server["type"] == "stdio" {
					fields = []string{"args", "env"}
				}
				for _, field := range fields {
					value, exists := server[field]
					if exists != populated || exists && value == nil {
						t.Fatalf("可选字段 %s 的存在性或类型错误", field)
					}
					if !exists {
						continue
					}
					if field == "args" {
						if _, ok := value.([]any); !ok {
							t.Fatal("args 不是数组")
						}
					} else if _, ok := value.(map[string]any); !ok {
						t.Fatal("凭据字段不是对象")
					}
				}
			}
		})
	}
}

func TestLibraryRuntimeKeyUsesPublishedRevisionWithoutBodyAllocations(t *testing.T) {
	request := AgentRequest{Library: library.Runtime{Revision: "one", Skills: []library.Entry{{
		ID: "skill", Revision: "entry-one", Skill: &library.Skill{Files: []library.File{{Path: "asset.bin", Content: make([]byte, library.MaxSkillBytes)}}},
	}}}}
	if key := libraryRuntimeKey(request); key != "one" {
		t.Fatal("未使用已发布版本", key)
	}
	if allocations := testing.AllocsPerRun(10, func() { _ = libraryRuntimeKey(request) }); allocations != 0 {
		t.Fatal("读取运行时版本不应分配正文副本", allocations)
	}
	request.Library.Revision = "two"
	if libraryRuntimeKey(request) != "two" {
		t.Fatal("运行时版本没有使缓存失效")
	}
	request.Library.Revision = ""
	first := libraryRuntimeKey(request)
	request.Library.Skills[0].Revision = "entry-two"
	if first == libraryRuntimeKey(request) {
		t.Fatal("缺少运行时版本时未使用条目身份与版本")
	}
	request.SummaryOnly = true
	if libraryRuntimeKey(request) != "" {
		t.Fatal("摘要请求未隔离资源版本")
	}
}

func TestLibrarySkillCanonicalPathMatchesNativeDiscovery(t *testing.T) {
	request := newAgentFixture(t, chatmodel.BackendCodex)
	entry := testLibrarySkill(t)
	root := t.TempDir()
	real := filepath.Join(root, "real")
	alias := filepath.Join(root, "alias")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, alias); err != nil {
		t.Skip("当前平台不支持测试符号链接", err)
	}
	path := filepath.Join(real, "SKILL.md")
	if err := os.WriteFile(path, entry.Skill.Files[0].Content, 0600); err != nil {
		t.Fatal(err)
	}
	aliasPath := filepath.Join(alias, "SKILL.md")
	if canonicalLibraryPath(path) != canonicalLibraryPath(aliasPath) {
		t.Fatal("等价物理路径未统一")
	}
	writeFixtureSkills(t, request, []any{fixtureSkill(entry.Skill.Name, aliasPath, "user")})
	ctx, cancel := context.WithCancel(t.Context())
	process, err := startAgentProcess(ctx, request)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	defer func() { cancel(); <-process.done }()
	if err := process.initializeCodex(ctx); err != nil {
		t.Fatal(err)
	}
	process.library = &agentLibrary{skills: map[string]library.Entry{canonicalLibraryPath(path): entry}}
	skills, err := process.codexSkills(ctx, request.WorkingDirectory)
	if err != nil || len(skills) != 1 || skills[0].command.Name != libraryToken(entry.ID) {
		t.Fatal("原生返回链接路径时丢失 Library 技能身份", skills, err)
	}
}

func TestLibrarySkillMaterializationRefusesOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "asset.txt")
	if err := writeLibrarySkillFile(path, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeLibrarySkillFile(path, []byte("second"), 0600); !os.IsExist(err) {
		t.Fatal("物化覆盖了已有资源", err)
	}
	body, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(body, []byte("first")) {
		t.Fatal("拒绝覆盖后原文件已改变", err)
	}
}

func TestLibraryClaudeMenuSurvivesUnsupportedOptionalDialog(t *testing.T) {
	request := newAgentFixture(t, chatmodel.BackendClaude)
	entry := testLibrarySkill(t)
	request.Library = library.Runtime{Revision: entry.Revision, Skills: []library.Entry{entry}}
	if err := os.WriteFile(filepath.Join(request.WorkingDirectory, "unsupported-skills-dialog"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	runner := newTestRunner(t)
	runner.ConfigureBinaries(map[chatmodel.Backend]string{request.Backend: request.Binary})
	catalog, err := runner.PermissionModesWithLibrary(t.Context(), request.Backend, request.WorkingDirectory, "project", request.Library)
	command, ok := chatmodel.FindSlashCommand(catalog.Commands, libraryToken(entry.ID))
	if err != nil || !ok || command.Kind != "skill" || command.Scope != "library" || command.DisplayName != entry.Name || command.PluginID != entry.ID {
		t.Fatal("可选探测失败后已加载技能从菜单消失", catalog.Commands, err)
	}
	if fixtureCount(t, request, "user") != 0 {
		t.Fatal("菜单发现触发了推理")
	}
	request.Prompt = "/" + libraryToken(entry.ID) + " inspect"
	runFixture(t, runner, request)
	if fixtureCount(t, request, "user") != 1 {
		t.Fatal("缺少对话框元数据影响了原生执行")
	}
}

func TestLibraryClaudeMenuRequiresNativeAdvertisementAndUserInvocable(t *testing.T) {
	entry := testLibrarySkill(t)
	native := libraryPlugin(entry.ID) + ":" + entry.Skill.Name
	process := &agentProcess{library: &agentLibrary{
		skills:      map[string]library.Entry{"path": entry},
		claudeNames: map[string]string{libraryToken(entry.ID): native},
	}}
	initialization := map[string]any{"commands": []any{map[string]any{"name": native, "argumentHint": "[target]"}}}
	commands := process.libraryClaudeCommands(nil, initialization)
	if len(commands) != 1 || commands[0].ArgumentHint != "[target]" || commands[0].Description != entry.Skill.Description {
		t.Fatal("库内元数据或原生参数提示丢失", commands)
	}
	if commands := process.libraryClaudeCommands(nil, nil); len(commands) != 0 {
		t.Fatal("未广告的技能进入菜单", commands)
	}
	entry.Skill.Files[0].Content = []byte(strings.Replace(string(entry.Skill.Files[0].Content), "---\nFULL", "user-invocable: false\n---\nFULL", 1))
	process.library.skills["path"] = entry
	if commands := process.libraryClaudeCommands(nil, initialization); len(commands) != 0 {
		t.Fatal("model-only 技能进入用户菜单", commands)
	}
}
