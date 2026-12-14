package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"spool/internal/library"
	"spool/internal/workspace"
)

func libraryCLIFile(t *testing.T, content string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(file, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestLibraryCLIManagementBindingsAndRedaction(t *testing.T) {
	root := t.TempDir()
	mcpFile := libraryCLIFile(t, `{"transport":"stdio","command":"private-command","args":["private-arg"],"env":{"API_KEY":"private-env"}}`)
	out := cliOK(t, root, "library", "add", "--name", "本机 MCP", "--mcp", mcpFile)
	mcp := decode[localLibrary](t, out)
	if mcp.ID == "" || mcp.MCP == nil || !mcp.MCP.HasCommand || mcp.MCP.ArgsCount != 1 || !reflect.DeepEqual(mcp.MCP.EnvKeys, []string{"API_KEY"}) {
		t.Fatalf("MCP 摘要无效：%s", out)
	}
	for _, private := range []string{"private-command", "private-arg", "private-env"} {
		if strings.Contains(out, private) || strings.Contains(cliOK(t, root, "library", "show", "--library", mcp.ID), private) || strings.Contains(cliOK(t, root, "library", "list"), private) {
			t.Fatalf("本机输出泄露凭据：%s", private)
		}
	}
	directory := t.TempDir()
	markdown := "---\nname: example-skill\ndescription: 示例描述\n---\nprivate-skill-body\n"
	if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), []byte(markdown), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "run.sh"), []byte("#!/bin/sh\nexit 9\n"), 0700); err != nil {
		t.Fatal(err)
	}
	skillOut := cliOK(t, root, "library", "import", "--directory", directory)
	skill := decode[localLibrary](t, skillOut)
	if skill.Kind != library.KindSkill || skill.Name != "example-skill" || skill.Skill == nil || len(skill.Skill.Files) != 2 || !skill.Skill.Files[1].Executable || strings.Contains(skillOut, "private-skill-body") {
		t.Fatalf("Skill 快照摘要无效：%s", skillOut)
	}
	project := decode[localProject](t, cliOK(t, root, "project", "add", "--name", "项目", "--directory", t.TempDir(), "--mcps", mcp.ID+","+mcp.ID, "--skills", skill.ID))
	if len(project.Library) != 2 || !reflect.DeepEqual(project.LibraryBindings, &library.Bindings{MCPs: []string{mcp.ID}, Skills: []string{skill.ID}}) {
		t.Fatalf("项目绑定无效：%#v", project)
	}
	project = decode[localProject](t, cliOK(t, root, "project", "update", "--project", project.ID, "--name", "改名项目"))
	if len(project.LibraryBindings.MCPs) != 1 || len(project.LibraryBindings.Skills) != 1 {
		t.Fatal("未提供 flags 丢失绑定")
	}
	project = decode[localProject](t, cliOK(t, root, "project", "update", "--project", project.ID, "--mcps="))
	if len(project.LibraryBindings.MCPs) != 0 || len(project.LibraryBindings.Skills) != 1 {
		t.Fatal("显式空 MCP 未清除，或影响 Skill 绑定")
	}
	cliOK(t, root, "project", "archive", "--project", project.ID)
	if _, err := invoke(t, root, "library", "delete", "--library", skill.ID); err == nil || !strings.Contains(err.Error(), "改名项目") {
		t.Fatalf("归档引用未阻止删除：%v", err)
	}
	cliOK(t, root, "project", "update", "--project", project.ID, "--skills=")
	cliOK(t, root, "library", "delete", "--library", skill.ID)
	cliOK(t, root, "library", "update", "--library", mcp.ID, "--name", "保留凭据")
	service, err := workspace.OpenAdministration(root)
	if err != nil {
		t.Fatal(err)
	}
	item, err := service.Store.LibraryItem(mcp.ID)
	service.Close()
	if err != nil || item.MCP.Env["API_KEY"] != "private-env" {
		t.Fatalf("更新元数据丢失凭据：%v", err)
	}
	oldRevision := item.Revision
	cliOK(t, root, "library", "update", "--library", mcp.ID, "--env", libraryCLIFile(t, `{}`))
	service, err = workspace.OpenAdministration(root)
	if err != nil {
		t.Fatal(err)
	}
	item, err = service.Store.LibraryItem(mcp.ID)
	service.Close()
	if err != nil || len(item.MCP.Env) != 0 || item.Revision == oldRevision {
		t.Fatalf("显式空对象未清除凭据：%#v %v", item, err)
	}
	cliOK(t, root, "library", "update", "--library", mcp.ID, "--enabled=false")
	cliOK(t, root, "library", "delete", "--id", mcp.ID)
	if items := decode[[]library.Summary](t, cliOK(t, root, "library", "list")); len(items) != 0 {
		t.Fatal("删除后库不为空")
	}
}

func TestLibraryCLIRejectsInvalidConfigAndHonorsLease(t *testing.T) {
	root := t.TempDir()
	for _, config := range []string{
		`{"transport":"sse","url":"https://example.test/mcp","command":"mixed-transport"}`,
		`{"transport":"http","url":"https://example.test/mcp","unknown":"private-secret"}`,
		`{"transport":"stdio","command":"tool","headers":{"Authorization":"private-secret"}}`,
		`{"transport":"stdio","command":"tool"} {}`,
	} {
		if _, err := invoke(t, root, "library", "add", "--name", "无效", "--mcp", libraryCLIFile(t, config)); err == nil {
			t.Fatal("无效配置被 CLI 保存")
		} else if strings.Contains(err.Error(), "private-secret") {
			t.Fatalf("错误信息泄露凭据：%v", err)
		}
	}
	mcp := decode[localLibrary](t, cliOK(t, root, "library", "add", "--name", "MCP", "--transport", "stdio", "--command", "tool", "--args", `["one","two"]`))
	if _, err := invoke(t, root, "library", "update", "--library", mcp.ID, "--env", libraryCLIFile(t, `null`)); err == nil {
		t.Fatal("null env 应拒绝而不是静默保留")
	}
	if _, err := invoke(t, root, "project", "add", "--name", "项目", "--directory", t.TempDir(), "--skills", mcp.ID); err == nil {
		t.Fatal("CLI 保存了错误类型绑定")
	}
	service, err := workspace.OpenService(root)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	for _, args := range [][]string{
		{"library", "list"}, {"library", "show", "--library", mcp.ID},
		{"library", "delete", "--library", mcp.ID},
	} {
		if _, err := invoke(t, root, args...); err == nil {
			t.Fatalf("CLI 未遵守本机租约：%v", args)
		}
	}
}

func TestLibraryCLISSEPreservesTransportAndCredentials(t *testing.T) {
	root := t.TempDir()
	item := decode[localLibrary](t, cliOK(t, root, "library", "add", "--name", "Legacy MCP", "--transport", "sse", "--url", "https://example.test/events?token=private-url", "--headers", libraryCLIFile(t, `{"X-Credential":"private-header"}`)))
	out := cliOK(t, root, "library", "show", "--library", item.ID)
	got := decode[localLibrary](t, out)
	if got.MCP == nil || got.MCP.Transport != "sse" || !got.MCP.HasURL || strings.Contains(out, "private-url") || strings.Contains(out, "private-header") {
		t.Fatal("SSE transport 丢失或摘要泄露凭据", out)
	}
	service, err := workspace.OpenAdministration(root)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	stored, err := service.Store.LibraryItem(item.ID)
	if err != nil || stored.MCP.Transport != "sse" || stored.MCP.Headers["X-Credential"] != "private-header" {
		t.Fatal(stored, err)
	}
}

func TestLibraryCLIHTTPHeadersAndSkillReimport(t *testing.T) {
	root := t.TempDir()
	item := decode[localLibrary](t, cliOK(t, root, "library", "add", "--name", "HTTP", "--transport", "http", "--url", "https://example.test/mcp?token=private-url", "--headers", libraryCLIFile(t, `{"Authorization":"private-header"}`)))
	out := cliOK(t, root, "library", "show", "--library", item.ID)
	if strings.Contains(out, "private-header") || strings.Contains(out, "private-url") || !strings.Contains(out, "Authorization") {
		t.Fatalf("HTTP 摘要泄露凭据或缺少字段摘要：%s", out)
	}
	cliOK(t, root, "library", "update", "--library", item.ID, "--headers", libraryCLIFile(t, `{}`))
	updated := decode[localLibrary](t, cliOK(t, root, "library", "show", "--library", item.ID))
	if len(updated.MCP.HeaderKeys) != 0 || updated.Revision == item.Revision {
		t.Fatal("headers 空对象未清除或未推进版本")
	}
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), []byte("---\nname: skill\ndescription: 描述\n---\n旧内容\n"), 0600); err != nil {
		t.Fatal(err)
	}
	skill := decode[localLibrary](t, cliOK(t, root, "library", "import", "--directory", directory, "--enabled=false"))
	if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), []byte("---\nname: skill\ndescription: 描述\n---\n新内容\n"), 0600); err != nil {
		t.Fatal(err)
	}
	skillNew := decode[localLibrary](t, cliOK(t, root, "library", "import", "--library", skill.ID, "--directory", directory))
	if skillNew.ID != skill.ID || skillNew.Revision == skill.Revision || skillNew.Enabled {
		t.Fatal("重导入未完整替换快照或未保留启用状态")
	}
	cliOK(t, root, "library", "update", "--library", skill.ID, "--name", "新的显示名称")
	cleared := decode[localLibrary](t, cliOK(t, root, "library", "update", "--library", skill.ID, "--description="))
	if cleared.Description != "" || cleared.Skill.Description != "描述" {
		t.Fatal("显式空描述未清除显示元数据，或破坏原始 Skill frontmatter")
	}
}
