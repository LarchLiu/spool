package library

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLibraryMCPValidation(t *testing.T) {
	t.Parallel()
	for _, config := range []MCPConfig{
		{Transport: "stdio", Command: "tool", Args: []string{"--flag", "a b"}, Env: map[string]string{"API_KEY": "secret"}},
		{Transport: "http", URL: "https://example.test/mcp", Headers: map[string]string{"Authorization": "Bearer secret"}},
		{Transport: "http", URL: "http://127.0.0.1:9000/mcp"},
		{Transport: "sse", URL: "https://example.test/events", Headers: map[string]string{"X-Credential": "secret"}},
	} {
		if err := ValidateMCP(config); err != nil {
			t.Fatal(err)
		}
	}
	for _, config := range []MCPConfig{
		{}, {Transport: "sse", URL: "https://example.test/mcp", Command: "tool"},
		{Transport: "stdio"}, {Transport: "stdio", Command: "tool\nsecond"},
		{Transport: "stdio", Command: "tool", URL: "https://example.test/mcp"},
		{Transport: "stdio", Command: "tool", Headers: map[string]string{"Authorization": "secret"}},
		{Transport: "stdio", Command: "tool", Env: map[string]string{"BAD=KEY": "secret"}},
		{Transport: "stdio", Command: "tool", Args: []string{"bad\x00arg"}},
		{Transport: "http", URL: "file:///tmp/mcp"},
		{Transport: "http", URL: "https://secret@example.test/mcp"},
		{Transport: "http", URL: "https://example.test/mcp#secret"},
		{Transport: "http", URL: "https://example.test/mcp", Command: "tool"},
		{Transport: "http", URL: "https://example.test/mcp", Env: map[string]string{"KEY": "secret"}},
		{Transport: "http", URL: "https://example.test/mcp", Headers: map[string]string{"Bad Header": "secret"}},
		{Transport: "http", URL: "https://example.test/mcp", Headers: map[string]string{"Authorization": "secret\r\nX-Test: value"}},
		{Transport: "http", URL: "https://example.test/mcp", Headers: map[string]string{"Authorization": "secret", "authorization": "another"}},
	} {
		if err := ValidateMCP(config); err == nil {
			t.Fatalf("无效 MCP 配置通过校验：%#v", config)
		} else if strings.Contains(err.Error(), "secret") {
			t.Fatalf("错误信息泄露凭据：%v", err)
		}
	}
}

func librarySkillFixture(description string) Skill {
	return Skill{Files: []File{{Path: "SKILL.md", Content: []byte("---\nname: example-skill\ndescription: " + description + "\n---\n正文\n")}}}
}

func TestLibraryEntryRevisionAndSummary(t *testing.T) {
	t.Parallel()
	entry, err := NormalizeEntry(Entry{ID: "test", Kind: KindMCP, Name: "Example", Enabled: true, MCP: &MCPConfig{Transport: "stdio", Command: "tool", Env: map[string]string{"API_KEY": "one"}}})
	if err != nil {
		t.Fatal(err)
	}
	original := entry.Revision
	entry.MCP.Env["API_KEY"] = "two"
	entry, err = NormalizeEntry(entry)
	if err != nil || entry.Revision == original {
		t.Fatalf("敏感字段未改变版本：%v", err)
	}
	if entry.Summary().Revision != entry.Revision || strings.Contains(entry.Revision, "two") {
		t.Fatal("摘要或版本无效")
	}
	for _, invalid := range []Entry{
		{Kind: KindMCP, Name: "x"},
		{Kind: KindSkill, Name: "x"},
		{Kind: "unknown", Name: "x"},
		{Kind: KindMCP, Name: "x", MCP: entry.MCP, Skill: &Skill{}},
	} {
		if _, err := NormalizeEntry(invalid); err == nil {
			t.Fatal("无效条目通过校验")
		}
	}
}

func TestLibrarySkillFrontmatterAndSnapshot(t *testing.T) {
	t.Parallel()
	skill := librarySkillFixture("|\n  第一行\n  第二行")
	skill.Files = append(skill.Files, File{Path: "scripts/run.sh", Content: []byte("#!/bin/sh\nexit 9\n"), Executable: true})
	normalized, err := NormalizeSkill(skill)
	if err != nil {
		t.Fatal(err)
	}
	if normalized.Name != "example-skill" || normalized.Description != "第一行\n第二行" || !normalized.Files[1].Executable {
		t.Fatalf("frontmatter 或执行位丢失：%#v", normalized)
	}
	skill.Files[0].Content[0] = 'x'
	if normalized.Files[0].Content[0] != '-' {
		t.Fatal("快照仍引用调用者可变资源")
	}
	directory := t.TempDir()
	for _, file := range normalized.Files {
		p := filepath.Join(directory, filepath.FromSlash(file.Path))
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0600)
		if file.Executable {
			mode = 0700
		}
		if err := os.WriteFile(p, file.Content, mode); err != nil {
			t.Fatal(err)
		}
	}
	imported, err := ImportSkill(directory)
	if err != nil || !reflect.DeepEqual(imported, normalized) {
		t.Fatalf("导入快照不一致：%#v %v", imported, err)
	}
}

func TestLibrarySkillRejectsUnsafeSnapshots(t *testing.T) {
	t.Parallel()
	for _, markdown := range []string{
		"# 缺少 frontmatter", "---\nname: example\n---\n正文", "---\nname: UpperCase\ndescription: 描述\n---", "---\nname: x\ndescription: 12\n---", "---\nname: x\nname: y\ndescription: 描述\n---", "---\nname: x\ndescription: [描述]\n---", "---\nname: x\ndescription: 描述", "---\nname: x\ndescription: [\n---",
	} {
		if _, err := NormalizeSkill(Skill{Files: []File{{Path: "SKILL.md", Content: []byte(markdown)}}}); err == nil {
			t.Fatalf("无效 frontmatter 通过校验：%q", markdown)
		}
	}
	for _, name := range []string{"../outside", "/absolute", "a/../b", "a\\b", "a:b", "NUL.txt", "trailing.", " space", "a//b", "a\x00b", "a*", "a?", "a|b", "a<b", `a"b`} {
		skill := librarySkillFixture("描述")
		skill.Files = append(skill.Files, File{Path: name})
		if _, err := NormalizeSkill(skill); err == nil {
			t.Fatalf("不安全路径通过校验：%q", name)
		}
	}
	for _, extra := range [][]File{
		{{Path: "skill.md"}}, {{Path: "resource"}, {Path: "resource/child"}},
		{{Path: "huge", Content: make([]byte, MaxSkillBytes+1)}},
	} {
		skill := librarySkillFixture("描述")
		skill.Files = append(skill.Files, extra...)
		if _, err := NormalizeSkill(skill); err == nil {
			t.Fatal("无效快照通过校验")
		}
	}
	skill := librarySkillFixture("描述")
	skill.Files[0].Content = append(skill.Files[0].Content, make([]byte, MaxSkillMarkdownBytes)...)
	if _, err := NormalizeSkill(skill); err == nil {
		t.Fatal("过大 SKILL.md 通过校验")
	}
	skill = librarySkillFixture("描述")
	for i := 0; i < MaxSkillFiles; i++ {
		skill.Files = append(skill.Files, File{Path: "f" + strings.Repeat("x", i+1)})
	}
	if _, err := NormalizeSkill(skill); err == nil {
		t.Fatal("文件数量超过限制仍通过校验")
	}
}

func TestLibrarySkillImportRejectsLinks(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	skill := librarySkillFixture("描述")
	if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), skill.Files[0].Content, 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{outside, "SKILL.md", t.TempDir()} {
		link := filepath.Join(directory, "link")
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("无法创建测试链接：%v", err)
		}
		if _, err := ImportSkill(directory); err == nil {
			t.Fatal("导入接受了符号链接")
		}
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "linked-root")
	if err := os.Symlink(directory, link); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{link, link + string(filepath.Separator), link + string(filepath.Separator) + ".", ""} {
		if _, err := ImportSkill(source); err == nil {
			t.Fatal("导入接受了根目录链接或空目录")
		}
	}
}
