package workspace

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"spool/internal/library"
)

func saveLibraryMCP(t *testing.T, store *Store, name string) library.Entry {
	t.Helper()
	item, err := store.SaveLibraryItem(library.Entry{Kind: library.KindMCP, Name: name, Enabled: true, MCP: &library.MCPConfig{Transport: "stdio", Command: "private-command", Args: []string{"private-arg"}, Env: map[string]string{"API_KEY": "private-env"}}})
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func saveLibrarySkill(t *testing.T, store *Store) library.Entry {
	t.Helper()
	item, err := store.SaveLibraryItem(library.Entry{Kind: library.KindSkill, Enabled: true, Skill: &library.Skill{Files: []library.File{
		{Path: "SKILL.md", Content: []byte("---\nname: example-skill\ndescription: 示例描述\n---\nprivate-body\n")},
		{Path: "scripts/run.sh", Content: []byte("#!/bin/sh\nexit 7\n"), Executable: true},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func TestLibraryStoreMetadataSecretsAndRevision(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	sub := store.changes.subscribe()
	defer sub.close()
	mcp := saveLibraryMCP(t, store, "MCP")
	skill := saveLibrarySkill(t, store)
	if sub.take()&changeNavigation == 0 {
		t.Fatal("保存 library 未发布导航变更")
	}
	items, err := store.LibraryItems()
	if err != nil || len(items) != 2 {
		t.Fatalf("元数据读取失败：%#v %v", items, err)
	}
	body, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"private-command", "private-arg", "private-env", "private-body", "scripts/run.sh", "API_KEY"} {
		if bytes.Contains(body, []byte(private)) {
			t.Fatalf("摘要泄露私有配置：%s", private)
		}
	}
	oldRevision := mcp.Revision
	mcp.MCP = &library.MCPConfig{Transport: "stdio", Command: "private-command", Args: []string{"private-arg"}}
	mcp, err = store.SaveLibraryItem(mcp)
	if err != nil || mcp.MCP.Env["API_KEY"] != "private-env" || mcp.Revision != oldRevision {
		t.Fatalf("nil env 未保留旧值或版本不稳定：%#v %v", mcp, err)
	}
	mcp.MCP.Env = map[string]string{"API_KEY": "new-private-env"}
	mcp, err = store.SaveLibraryItem(mcp)
	if err != nil || mcp.Revision == oldRevision {
		t.Fatalf("凭据修改未推进版本：%v", err)
	}
	oldRevision = mcp.Revision
	mcp.MCP.Env = map[string]string{}
	mcp, err = store.SaveLibraryItem(mcp)
	if err != nil || len(mcp.MCP.Env) != 0 || mcp.Revision == oldRevision {
		t.Fatalf("空 map 未清除凭据：%#v %v", mcp, err)
	}
	remote, err := store.SaveLibraryItem(library.Entry{Kind: library.KindMCP, Name: "HTTP", MCP: &library.MCPConfig{Transport: "http", URL: "https://example.test/mcp", Headers: map[string]string{"Authorization": "private-header"}}})
	if err != nil {
		t.Fatal(err)
	}
	remote.MCP.Headers = nil
	remote, err = store.SaveLibraryItem(remote)
	if err != nil || remote.MCP.Headers["Authorization"] != "private-header" {
		t.Fatalf("nil headers 未保留旧值：%v", err)
	}
	oldRevision = remote.Revision
	remote.MCP.Headers = map[string]string{}
	remote, err = store.SaveLibraryItem(remote)
	if err != nil || len(remote.MCP.Headers) != 0 || remote.Revision == oldRevision {
		t.Fatalf("空 headers 未清除凭据：%v", err)
	}
	got, err := store.LibraryItem(skill.ID)
	if err != nil || !reflect.DeepEqual(got, skill) {
		t.Fatalf("Skill 完整快照未持久化：%#v %v", got, err)
	}
	got.Kind = library.KindMCP
	got.Skill = nil
	got.MCP = &library.MCPConfig{Transport: "stdio", Command: "tool"}
	if _, err := store.SaveLibraryItem(got); err == nil {
		t.Fatal("条目类型被修改")
	}
	if err := store.DeleteLibraryItem(skill.ID); err != nil {
		t.Fatal(err)
	}
	if sub.take()&changeNavigation == 0 {
		t.Fatal("删除 library 未发布导航变更")
	}
	if _, err := store.LibraryItem(skill.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("删除后仍可读取：%v", err)
	}
}

func TestLibraryProjectBindingsRuntimeAndDeletion(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	for _, unbound := range []string{"", "missing-project"} {
		runtime, err := store.ProjectLibrary(unbound)
		if err != nil || runtime.Revision != "" || len(runtime.MCPs)+len(runtime.Skills) != 0 {
			t.Fatalf("未绑定项目必须返回空 runtime：%#v %v", runtime, err)
		}
	}
	first := saveLibraryMCP(t, store, "Z first")
	second := saveLibraryMCP(t, store, "A second")
	skill := saveLibrarySkill(t, store)
	project, err := store.SaveProject(Project{Name: "项目", Path: t.TempDir(), LibraryBindings: &library.Bindings{MCPs: []string{first.ID, second.ID, first.ID}, Skills: []string{skill.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	wantBindings := &library.Bindings{MCPs: []string{first.ID, second.ID}, Skills: []string{skill.ID}}
	if !reflect.DeepEqual(project.LibraryBindings, wantBindings) || len(project.Library) != 3 {
		t.Fatalf("绑定未去重或摘要未保存：%#v", project)
	}
	for _, read := range []func() (Project, error){
		func() (Project, error) { return store.Project(project.ID) },
		func() (Project, error) {
			projects, err := store.Projects()
			if err != nil {
				return Project{}, err
			}
			return projects[0], nil
		},
	} {
		got, err := read()
		if err != nil || !reflect.DeepEqual(got.LibraryBindings, wantBindings) || len(got.Library) != 3 {
			t.Fatalf("项目读取不包含绑定摘要：%#v %v", got, err)
		}
		public, _ := json.Marshal(got)
		if bytes.Contains(public, []byte("library_bindings")) || bytes.Contains(public, []byte("private-")) {
			t.Fatal("公共项目 JSON 泄露私有 library 配置")
		}
	}
	runtime, err := store.ProjectLibrary(project.ID)
	if err != nil || len(runtime.MCPs) != 2 || len(runtime.Skills) != 1 || runtime.Revision == "" || runtime.MCPs[0].ID != first.ID || runtime.MCPs[1].ID != second.ID {
		t.Fatalf("运行快照顺序或内容无效：%#v %v", runtime, err)
	}
	oldRevision := runtime.Revision
	second.Enabled = false
	second, err = store.SaveLibraryItem(second)
	if err != nil {
		t.Fatal(err)
	}
	runtime, err = store.ProjectLibrary(project.ID)
	if err != nil || len(runtime.MCPs) != 1 || runtime.Revision == oldRevision {
		t.Fatalf("停用未排除条目或推进版本：%#v %v", runtime, err)
	}
	oldRevision = runtime.Revision
	second.MCP.Env["API_KEY"] = "disabled-changed"
	if _, err = store.SaveLibraryItem(second); err != nil {
		t.Fatal(err)
	}
	runtime, err = store.ProjectLibrary(project.ID)
	if err != nil || runtime.Revision == oldRevision {
		t.Fatal("停用条目修改未推进运行版本")
	}
	oldRevision = runtime.Revision
	project.LibraryBindings = &library.Bindings{MCPs: []string{second.ID, first.ID}, Skills: []string{skill.ID}}
	project, err = store.SaveProject(project)
	if err != nil {
		t.Fatal(err)
	}
	runtime, err = store.ProjectLibrary(project.ID)
	if err != nil || runtime.Revision == oldRevision {
		t.Fatal("绑定顺序修改未推进运行版本")
	}
	project.LibraryBindings = nil
	project.Name = "归档项目"
	project.Archived = true
	project, err = store.SaveProject(project)
	if err != nil || len(project.LibraryBindings.MCPs) != 2 {
		t.Fatalf("未提供绑定未保留：%#v %v", project, err)
	}
	if err := store.DeleteLibraryItem(first.ID); err == nil || !strings.Contains(err.Error(), project.Name) || !strings.Contains(err.Error(), project.ID) {
		t.Fatalf("删除没有说明归档关联项目：%v", err)
	}
	project.LibraryBindings = &library.Bindings{MCPs: []string{"missing"}}
	project.Name = "不应保存"
	if _, err := store.SaveProject(project); err == nil {
		t.Fatal("不存在的引用被保存")
	}
	project.LibraryBindings = &library.Bindings{MCPs: []string{skill.ID}}
	if _, err := store.SaveProject(project); err == nil {
		t.Fatal("错误类型的引用被保存")
	}
	project, err = store.Project(project.ID)
	if err != nil || project.Name != "归档项目" || len(project.LibraryBindings.MCPs) != 2 {
		t.Fatalf("无效引用破坏事务原子性：%#v %v", project, err)
	}
	project.LibraryBindings = &library.Bindings{}
	project, err = store.SaveProject(project)
	if err != nil || len(project.Library) != 0 {
		t.Fatalf("显式空绑定未清除：%#v %v", project, err)
	}
	runtime, err = store.ProjectLibrary(project.ID)
	if err != nil || len(runtime.MCPs) != 0 || len(runtime.Skills) != 0 || runtime.Revision != "" {
		t.Fatalf("无绑定 runtime 应为空：%#v %v", runtime, err)
	}
	if err := store.DeleteLibraryItem(first.ID); err != nil {
		t.Fatal(err)
	}
}

func TestLibrarySkillImportPersistsIndependentSnapshot(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	directory := t.TempDir()
	markdown := []byte("---\nname: imported-skill\ndescription: 导入描述\n---\n正文\n")
	if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), markdown, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "run.sh"), []byte("#!/bin/sh\nexit 7\n"), 0700); err != nil {
		t.Fatal(err)
	}
	item, err := store.ImportLibrarySkill(library.Entry{Enabled: true}, directory)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(directory, "run.sh")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := store.LibraryItem(item.ID)
	if err != nil || !bytes.Equal(got.Skill.Files[0].Content, markdown) || !got.Skill.Files[1].Executable {
		t.Fatalf("来源变化影响已保存快照：%#v %v", got, err)
	}
	if _, err := store.ImportLibrarySkill(item, directory); err == nil {
		t.Fatal("无效来源覆盖了既有快照")
	}
	got, err = store.LibraryItem(item.ID)
	if err != nil || got.Revision != item.Revision {
		t.Fatal("失败导入改变了既有快照")
	}
	root := store.Root()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err = reopened.LibraryItem(item.ID)
	if err != nil || !reflect.DeepEqual(got, item) {
		t.Fatalf("重启丢失快照：%#v %v", got, err)
	}
}

func TestLibrarySchemaUpgradePreservesProjects(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.SaveProject(Project{Name: "旧项目", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`DROP TABLE project_library_bindings; DROP TABLE library_items`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	got, err := store.Project(project.ID)
	if err != nil || got.Name != project.Name || got.LibraryBindings == nil || len(got.Library) != 0 {
		t.Fatalf("schema 升级丢失旧项目：%#v %v", got, err)
	}
	if _, err := store.LibraryItems(); err != nil {
		t.Fatal(err)
	}
}
