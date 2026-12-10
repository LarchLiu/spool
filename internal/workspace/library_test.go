package workspace

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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

func libraryTestCredential(value string) *string { return &value }

func libraryItemWithoutCredentials(item library.Entry) library.Entry {
	if item.MCP != nil {
		config := *item.MCP
		config.Env, config.Headers = nil, nil
		item.MCP = &config
	}
	return item
}

func TestLibraryCredentialPatchPreservesLatestCredentials(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	for _, test := range []struct {
		name   string
		config library.MCPConfig
		patch  LibraryCredentialPatch
		latest map[string]string
		want   map[string]string
	}{
		{
			name:   "headers",
			config: library.MCPConfig{Transport: "http", URL: "https://example.test/mcp", Headers: map[string]string{"Authorization": "private-old", "X-Keep": "private-old-keep"}},
			patch:  LibraryCredentialPatch{Headers: map[string]*string{"Authorization": libraryTestCredential("private-patched")}},
			latest: map[string]string{"Authorization": "private-latest", "X-Keep": "private-latest-keep", "X-Added": "private-added"},
			want:   map[string]string{"Authorization": "private-patched", "X-Keep": "private-latest-keep", "X-Added": "private-added"},
		},
		{
			name:   "env",
			config: library.MCPConfig{Transport: "stdio", Command: "tool", Env: map[string]string{"TOKEN": "private-old", "KEEP": "private-old-keep"}},
			patch:  LibraryCredentialPatch{Env: map[string]*string{"TOKEN": libraryTestCredential("private-patched")}},
			latest: map[string]string{"TOKEN": "private-latest", "KEEP": "private-latest-keep", "ADDED": "private-added"},
			want:   map[string]string{"TOKEN": "private-patched", "KEEP": "private-latest-keep", "ADDED": "private-added"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			original, err := store.SaveLibraryItem(library.Entry{Kind: library.KindMCP, Name: test.name, MCP: &test.config})
			if err != nil {
				t.Fatal(err)
			}
			stale := libraryItemWithoutCredentials(original)
			latest := original
			config := *original.MCP
			latest.MCP = &config
			if test.name == "env" {
				latest.MCP.Env = test.latest
			} else {
				latest.MCP.Headers = test.latest
			}
			latest, err = store.SaveLibraryItem(latest)
			if err != nil {
				t.Fatal(err)
			}
			stale.Name += " edited"
			saved, err := store.SaveLibraryItemWithCredentials(stale, test.patch)
			if err != nil {
				t.Fatal(err)
			}
			got := saved.MCP.Headers
			if test.name == "env" {
				got = saved.MCP.Env
			}
			if !reflect.DeepEqual(got, test.want) || saved.Revision == latest.Revision || saved.Name != stale.Name {
				t.Fatal("逐键修改未保留事务内的最新其他凭据或未更新版本")
			}
			if stale.MCP.Env != nil || stale.MCP.Headers != nil {
				t.Fatal("保存修改了调用者的脱敏配置")
			}
			persisted, err := store.LibraryItem(saved.ID)
			if err != nil || !reflect.DeepEqual(persisted, saved) {
				t.Fatalf("patch 快照未完整持久化：%v", err)
			}
			project, err := store.SaveProject(Project{Name: test.name, Path: t.TempDir(), LibraryBindings: &library.Bindings{MCPs: []string{saved.ID}}})
			if err != nil {
				t.Fatal(err)
			}
			items, err := store.LibraryItems()
			if err != nil {
				t.Fatal(err)
			}
			public, err := json.Marshal([]any{items, project})
			if err != nil || bytes.Contains(public, []byte("private-")) || bytes.Contains(public, []byte("library_bindings")) || bytes.Contains(public, []byte(`"credentials"`)) {
				t.Fatalf("patch 后公共 JSON 泄露凭据或私有契约：%v", err)
			}
		})
	}
}

func TestLibraryCredentialPatchKeySemantics(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	remote, err := store.SaveLibraryItem(library.Entry{Kind: library.KindMCP, Name: "HTTP", MCP: &library.MCPConfig{Transport: "http", URL: "https://example.test/mcp", Headers: map[string]string{"Authorization": "private-old", "X-Keep": "private-keep"}}})
	if err != nil {
		t.Fatal(err)
	}
	remote, err = store.SaveLibraryItemWithCredentials(libraryItemWithoutCredentials(remote), LibraryCredentialPatch{Headers: map[string]*string{"authorization": libraryTestCredential("private-new")}})
	if err != nil || !reflect.DeepEqual(remote.MCP.Headers, map[string]string{"authorization": "private-new", "X-Keep": "private-keep"}) {
		t.Fatalf("header 更新没有移除旧大小写别名：%v", err)
	}
	remote, err = store.SaveLibraryItemWithCredentials(libraryItemWithoutCredentials(remote), LibraryCredentialPatch{Headers: map[string]*string{"AUTHORIZATION": nil, "Missing": nil, "x-keep": libraryTestCredential("")}})
	if err != nil || !reflect.DeepEqual(remote.MCP.Headers, map[string]string{"x-keep": ""}) {
		t.Fatalf("header 删除或显式空串语义错误：%v", err)
	}
	revision := remote.Revision
	remote, err = store.SaveLibraryItemWithCredentials(libraryItemWithoutCredentials(remote), LibraryCredentialPatch{})
	if err != nil || remote.Revision != revision || !reflect.DeepEqual(remote.MCP.Headers, map[string]string{"x-keep": ""}) {
		t.Fatalf("空 patch 修改了凭据或版本：%v", err)
	}
	local, err := store.SaveLibraryItem(library.Entry{Kind: library.KindMCP, Name: "stdio", MCP: &library.MCPConfig{Transport: "stdio", Command: "tool", Env: map[string]string{"TOKEN": "private-upper", "token": "private-lower", "KEEP": "private-keep"}}})
	if err != nil {
		t.Fatal(err)
	}
	local, err = store.SaveLibraryItemWithCredentials(libraryItemWithoutCredentials(local), LibraryCredentialPatch{Env: map[string]*string{"TOKEN": nil, "token": libraryTestCredential(""), "NEW": libraryTestCredential("private-new"), "Missing": nil}})
	if err != nil || !reflect.DeepEqual(local.MCP.Env, map[string]string{"token": "", "KEEP": "private-keep", "NEW": "private-new"}) {
		t.Fatalf("env 没有区分大小写、删除或保留空串：%v", err)
	}
}

func TestLibraryCredentialPatchCreatesEntries(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	for _, test := range []struct {
		name   string
		config library.MCPConfig
		patch  LibraryCredentialPatch
	}{
		{"stdio", library.MCPConfig{Transport: "stdio", Command: "tool", Headers: map[string]string{}}, LibraryCredentialPatch{Env: map[string]*string{"TOKEN": libraryTestCredential("private-new"), "EMPTY": libraryTestCredential(""), "Missing": nil}}},
		{"http", library.MCPConfig{Transport: "http", URL: "https://example.test/mcp", Env: map[string]string{}}, LibraryCredentialPatch{Headers: map[string]*string{"Authorization": libraryTestCredential("private-new"), "X-Empty": libraryTestCredential(""), "Missing": nil}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			saved, err := store.SaveLibraryItemWithCredentials(library.Entry{Kind: library.KindMCP, Name: test.name, MCP: &test.config}, test.patch)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"TOKEN": "private-new", "EMPTY": ""}
			got := saved.MCP.Env
			if test.name == "http" {
				want = map[string]string{"Authorization": "private-new", "X-Empty": ""}
				got = saved.MCP.Headers
			}
			if saved.ID == "" || saved.Revision == "" || !reflect.DeepEqual(got, want) {
				t.Fatal("新条目未应用凭据 patch，或错误拒绝了另一个 map 的显式清空")
			}
		})
	}
}

func TestLibraryCredentialPatchValidationRollsBack(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	local := saveLibraryMCP(t, store, "stdio")
	remote, err := store.SaveLibraryItem(library.Entry{Kind: library.KindMCP, Name: "HTTP", MCP: &library.MCPConfig{Transport: "http", URL: "https://example.test/mcp", Headers: map[string]string{"Authorization": "private-original", "X-Keep": "private-keep"}}})
	if err != nil {
		t.Fatal(err)
	}
	skill := saveLibrarySkill(t, store)
	env, headers := map[string]string{}, map[string]string{}
	envDeletes, headerDeletes := map[string]*string{}, map[string]*string{}
	for i := 0; i < 257; i++ {
		key := fmt.Sprintf("KEY_%d", i)
		envDeletes[key] = nil
		if i < 256 {
			env[key] = "private-existing"
		}
	}
	for i := 0; i < 129; i++ {
		key := fmt.Sprintf("X-Key-%d", i)
		headerDeletes[key] = nil
		if i < 128 {
			headers[key] = "private-existing"
		}
	}
	fullEnv, err := store.SaveLibraryItem(library.Entry{Kind: library.KindMCP, Name: "Full env", MCP: &library.MCPConfig{Transport: "stdio", Command: "tool", Env: env}})
	if err != nil {
		t.Fatal(err)
	}
	fullHeaders, err := store.SaveLibraryItem(library.Entry{Kind: library.KindMCP, Name: "Full headers", MCP: &library.MCPConfig{Transport: "http", URL: "https://example.test/mcp", Headers: headers}})
	if err != nil {
		t.Fatal(err)
	}
	sub := store.changes.subscribe()
	defer sub.close()
	for _, test := range []struct {
		name    string
		old     library.Entry
		patch   LibraryCredentialPatch
		env     map[string]string
		headers map[string]string
	}{
		{name: "env deletion name", old: local, patch: LibraryCredentialPatch{Env: map[string]*string{"BAD=KEY": nil}}},
		{name: "env empty deletion name", old: local, patch: LibraryCredentialPatch{Env: map[string]*string{"": nil}}},
		{name: "header deletion name", old: remote, patch: LibraryCredentialPatch{Headers: map[string]*string{"Bad Header": nil}}},
		{name: "header empty deletion name", old: remote, patch: LibraryCredentialPatch{Headers: map[string]*string{"": nil}}},
		{name: "header update delete collision", old: remote, patch: LibraryCredentialPatch{Headers: map[string]*string{"Authorization": libraryTestCredential("private-collision"), "authorization": nil}}},
		{name: "header deletion collision", old: remote, patch: LibraryCredentialPatch{Headers: map[string]*string{"Authorization": nil, "AUTHORIZATION": nil}}},
		{name: "env NUL", old: local, patch: LibraryCredentialPatch{Env: map[string]*string{"TOKEN": libraryTestCredential("private-invalid\x00")}}},
		{name: "env invalid UTF8", old: local, patch: LibraryCredentialPatch{Env: map[string]*string{"TOKEN": libraryTestCredential("private-invalid\xff")}}},
		{name: "env value size", old: local, patch: LibraryCredentialPatch{Env: map[string]*string{"TOKEN": libraryTestCredential("private-" + strings.Repeat("x", 32768))}}},
		{name: "header control", old: remote, patch: LibraryCredentialPatch{Headers: map[string]*string{"Authorization": libraryTestCredential("private-invalid\n")}}},
		{name: "header invalid UTF8", old: remote, patch: LibraryCredentialPatch{Headers: map[string]*string{"Authorization": libraryTestCredential("private-invalid\xff")}}},
		{name: "header value size", old: remote, patch: LibraryCredentialPatch{Headers: map[string]*string{"Authorization": libraryTestCredential("private-" + strings.Repeat("x", 32768))}}},
		{name: "env deletion count", old: local, patch: LibraryCredentialPatch{Env: envDeletes}},
		{name: "header deletion count", old: remote, patch: LibraryCredentialPatch{Headers: headerDeletes}},
		{name: "final env count", old: fullEnv, patch: LibraryCredentialPatch{Env: map[string]*string{"NEW": libraryTestCredential("private-new")}}},
		{name: "final header count", old: fullHeaders, patch: LibraryCredentialPatch{Headers: map[string]*string{"X-New": libraryTestCredential("private-new")}}},
		{name: "env incompatible transport", old: remote, patch: LibraryCredentialPatch{Env: map[string]*string{"TOKEN": libraryTestCredential("private-new")}}},
		{name: "header incompatible transport", old: local, patch: LibraryCredentialPatch{Headers: map[string]*string{"Authorization": libraryTestCredential("private-new")}}},
		{name: "env full map conflict", old: local, env: map[string]string{"OTHER": "private-full"}, patch: LibraryCredentialPatch{Env: map[string]*string{"TOKEN": nil}}},
		{name: "env clear conflict", old: local, env: map[string]string{}, patch: LibraryCredentialPatch{Env: map[string]*string{"TOKEN": libraryTestCredential("private-new")}}},
		{name: "header full map conflict", old: remote, headers: map[string]string{"X-Other": "private-full"}, patch: LibraryCredentialPatch{Headers: map[string]*string{"Authorization": nil}}},
		{name: "header clear conflict", old: remote, headers: map[string]string{}, patch: LibraryCredentialPatch{Headers: map[string]*string{"Authorization": libraryTestCredential("private-new")}}},
		{name: "skill patch", old: skill, patch: LibraryCredentialPatch{Env: map[string]*string{"TOKEN": libraryTestCredential("private-new")}}},
		{name: "skill empty patch", old: skill},
	} {
		t.Run(test.name, func(t *testing.T) {
			entry := libraryItemWithoutCredentials(test.old)
			entry.Name = "不应保存"
			if entry.MCP != nil {
				entry.MCP.Env, entry.MCP.Headers = test.env, test.headers
			}
			if _, err := store.SaveLibraryItemWithCredentials(entry, test.patch); err == nil {
				t.Fatal("接受了无效凭据 patch")
			} else if strings.Contains(err.Error(), "private-") {
				t.Fatal("验证错误回显了凭据值")
			}
			got, err := store.LibraryItem(entry.ID)
			if err != nil || !reflect.DeepEqual(got, test.old) || got.Revision != test.old.Revision {
				t.Fatalf("失败 patch 改变了条目或 revision：%v", err)
			}
			if sub.take() != 0 {
				t.Fatal("失败 patch 发布了变更")
			}
		})
	}
}

func TestLibraryLegacyCredentialMapReplacement(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	for _, transport := range []string{"stdio", "http"} {
		t.Run(transport, func(t *testing.T) {
			config := library.MCPConfig{Transport: transport, Command: "tool", Env: map[string]string{"TOKEN": "private-old", "KEEP": "private-keep"}}
			if transport == "http" {
				config = library.MCPConfig{Transport: transport, URL: "https://example.test/mcp", Headers: map[string]string{"TOKEN": "private-old", "KEEP": "private-keep"}}
			}
			item, err := store.SaveLibraryItem(library.Entry{Kind: library.KindMCP, Name: transport, MCP: &config})
			if err != nil {
				t.Fatal(err)
			}
			item, err = store.SaveLibraryItem(libraryItemWithoutCredentials(item))
			if err != nil {
				t.Fatal(err)
			}
			for _, replacement := range []map[string]string{{"TOKEN": "private-replaced"}, {}} {
				if transport == "stdio" {
					item.MCP.Env = replacement
				} else {
					item.MCP.Headers = replacement
				}
				item, err = store.SaveLibraryItem(item)
				if err != nil {
					t.Fatal(err)
				}
				got := item.MCP.Env
				if transport == "http" {
					got = item.MCP.Headers
				}
				if !reflect.DeepEqual(got, replacement) {
					t.Fatal("旧入口非 nil map 未保持全量替换或显式清空语义")
				}
			}
		})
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
