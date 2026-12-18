package workspace

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

func configCatalogState() *chatmodel.AgentState {
	return &chatmodel.AgentState{Status: "ready", Connected: true, Capabilities: chatmodel.AgentCapabilities{Config: true}, ConfigOptions: []chatmodel.AgentConfigOption{
		{ID: "provider/model", Name: "Model", Category: "model", Type: "select", CurrentValue: "private-current", Options: []chatmodel.AgentConfigChoice{{Value: "model-one", Name: "First", Group: "Provider"}, {Value: "private-current", Name: "Second", Group: "Provider"}}},
		{ID: "speed", Name: "Speed", Category: "speed", Type: "boolean", CurrentValue: false},
		{ID: "thought_level", Name: "Thinking", Category: "thought_level", Type: "select", CurrentValue: "high", Options: []chatmodel.AgentConfigChoice{{Value: "low", Name: "Low"}, {Value: "high", Name: "High"}}},
		{ID: "permission", Name: "Permission", Description: "Tool approval policy", Category: "permission", Type: "select", CurrentValue: "ask", Options: []chatmodel.AgentConfigChoice{{Value: "ask", Name: "Ask"}, {Value: "allow", Name: "Allow"}}},
		{ID: "mode", Name: "Mode", Category: "mode", Type: "select", CurrentValue: "review", Options: []chatmodel.AgentConfigChoice{{Value: "review", Name: "Review"}, {Value: "execute", Name: "Execute"}}},
	}}
}

func assertACPConfigCandidate(t *testing.T, got agentConfigCatalog, state *chatmodel.AgentState) {
	t.Helper()
	want := append([]chatmodel.AgentConfigOption(nil), state.ConfigOptions...)
	for i := range want {
		want[i].CurrentValue = nil
	}
	if got.Source != "candidate" || got.Scope == "" || !reflect.DeepEqual(got.ConfigOptions, want) {
		t.Fatalf("候选未完整保留 schema 或泄露了当前选择: got=%+v want=%+v", got, want)
	}
}

func TestACPConfigurationCatalogScopeAndReadOnly(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	chat := acpMetadataChat(t, s)
	state := configCatalogState()
	if err := s.setACPState(chat.ID, "catalog-root", state); err != nil {
		t.Fatal(err)
	}
	runner := &publicACPRunner{}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { a.Close() })
	cookie, _ := loginRequest(t, a, "acp-owner")
	request := func(path string, profiles bool) *httptest.ResponseRecorder {
		r := localRequest("GET", path, nil)
		r.AddCookie(cookie)
		if profiles {
			r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	base := "/api/agents/config?project_id=" + chat.ProjectID + "&backend=" + string(chat.Backend)
	if old := request(base, false); old.Code != 409 {
		t.Fatal("缺失协商标识被接受", old.Code)
	}
	read := func(path, source string) agentConfigCatalog {
		t.Helper()
		w := request(path, true)
		var result agentConfigCatalog
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Source != source {
			t.Fatal("目录响应错误", w.Code, w.Body.String())
		}
		return result
	}
	current := read(base+"&chat_id="+chat.ID, "confirmed")
	if !reflect.DeepEqual(current.ConfigOptions, state.ConfigOptions) || current.ConfigOptions[1].CurrentValue != false {
		t.Fatal("已确认配置丢失 false", current)
	}
	candidate := read(base, "candidate")
	assertACPConfigCandidate(t, candidate, state)
	other := testUser(t, s, "catalog-other")
	project, _ := s.Project(chat.ProjectID)
	project.SharedChats = true
	project.Members = []string{chat.UserID, other.ID}
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	otherResult, err := s.acpConfigurationCatalog(other.ID, chatmodel.Session{ProjectID: project.ID, Backend: chat.Backend})
	if err != nil {
		t.Fatal(err)
	}
	assertACPConfigCandidate(t, otherResult, state)
	otherCookie, _ := loginRequest(t, a, "catalog-other")
	// 可用的 schema 与来源聊天可见性无关；无权控制目标仍不能取确认值。
	otherRequest := func(path string) *httptest.ResponseRecorder {
		r := localRequest("GET", path, nil)
		r.AddCookie(otherCookie)
		r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	project.SharedChats = false
	project.MemberOwnAccess = map[string]string{other.ID: "read-only"}
	if _, err = s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	if w := otherRequest(base); w.Code != 404 {
		t.Fatal("无创建权限仍可读取草稿目录", w.Code, w.Body.String())
	}
	if w := otherRequest(base + "&chat_id=" + chat.ID); w.Code != 404 {
		t.Fatal("无控制权限仍可读取聊天确认值", w.Code, w.Body.String())
	}
	otherProject := testProject(t, s, other)
	if w := request(strings.ReplaceAll(base, chat.ProjectID, otherProject.ID), true); w.Code != 404 {
		t.Fatal("不可见项目被接受", w.Code, w.Body.String())
	}
	if w := request(base+"&chat_id=missing", true); w.Code != 404 {
		t.Fatal("不存在的 chat 被接受", w.Code)
	}
	if err := s.saveAgent(AgentInfo{Backend: chat.Backend, Enabled: true, Installed: true, Version: "new-version"}); err != nil {
		t.Fatal(err)
	}
	read(base, "unavailable")
	read(base+"&chat_id="+chat.ID, "unavailable")
	if runner.prepared != 0 || runner.text != "" {
		t.Fatal("目录读取运行了 Agent")
	}
	assertNoStoredHistoryBodyTables(t, s)
}

func TestACPConfigurationCatalogCrossProjectSharedSchemaAndRefresh(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	source := acpMetadataChat(t, s)
	state := configCatalogState()
	state.Error = "private-source-error"
	state.ConfigOptions[0].CurrentValue = "private-source-selection"
	if err := s.setACPState(source.ID, "private-source-root", state); err != nil {
		t.Fatal(err)
	}
	user := testUser(t, s, "catalog-target-owner")
	project := testProject(t, s, user)
	target, err := s.CreateChat(user.ID, project.ID, source.Backend)
	if err != nil {
		t.Fatal(err)
	}
	if s.CanAccessChat(user.ID, source.ID) || s.CanAccessProject(user.ID, source.ProjectID) {
		t.Fatal("fixture 意外授予了来源访问权限")
	}
	runner := &publicACPRunner{}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { a.Close() })
	cookie, _ := loginRequest(t, a, user.Username)
	read := func(chatID string, want *chatmodel.AgentState) agentConfigCatalog {
		t.Helper()
		path := "/api/agents/config?project_id=" + project.ID + "&backend=" + string(target.Backend)
		if chatID != "" {
			path += "&chat_id=" + chatID
		}
		r := localRequest("GET", path, nil)
		r.AddCookie(cookie)
		r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		var got agentConfigCatalog
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatal("跨项目目录读取失败", w.Code, w.Body.String())
		}
		assertACPConfigCandidate(t, got, want)
		if got.Scope != s.acpConfigFingerprint(target) || got.Scope == s.acpConfigFingerprint(source) {
			t.Fatal("候选 scope 不是目标执行作用域", got)
		}
		for _, forbidden := range []string{source.ID, source.ProjectID, source.UserID, project.Path, "private-source-root", state.Error, "private-source-selection"} {
			if strings.Contains(w.Body.String(), forbidden) {
				t.Fatal("共享 schema 泄露来源状态", forbidden, w.Body.String())
			}
		}
		return got
	}
	before := read("", state)
	read(target.ID, state)
	fresh := configCatalogState()
	fresh.ConfigOptions[0].Options = []chatmodel.AgentConfigChoice{{Value: "fresh-model", Name: "Fresh model"}}
	fresh.ConfigOptions[2].Options = []chatmodel.AgentConfigChoice{{Value: "fresh-thought", Name: "Fresh thought"}}
	fresh.ConfigOptions[3].Options = []chatmodel.AgentConfigChoice{{Value: "fresh-permission", Name: "Fresh permission"}}
	fresh.ConfigOptions[4].Options = []chatmodel.AgentConfigChoice{{Value: "fresh-mode", Name: "Fresh mode"}}
	if err = s.setACPState(source.ID, "private-source-root", fresh); err != nil {
		t.Fatal(err)
	}
	if after := read("", fresh); after.Scope != before.Scope {
		t.Fatal("来源目录更新不应改变目标 scope", before.Scope, after.Scope)
	}
	if _, err = s.db.Exec(`INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, target.ID, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if moved := read(target.ID, fresh); moved.Scope == before.Scope {
		t.Fatal("目标 cwd 变化未更新 scope", moved)
	}
	// 缓存回退不保存目标状态或重新标记来源指纹。
	if _, err = s.db.Exec(`PRAGMA query_only=ON`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.db.Exec(`PRAGMA query_only=OFF`) })
	got, err := s.acpConfigurationCatalog(user.ID, target)
	if err != nil {
		t.Fatal(err)
	}
	assertACPConfigCandidate(t, got, fresh)
	var count int
	if err = s.db.QueryRow(`SELECT count(*) FROM acp_chat_state WHERE chat_id=?`, target.ID).Scan(&count); err != nil || count != 0 {
		t.Fatal("只读候选创建了目标会话状态", count, err)
	}
	if runner.prepared != 0 || runner.text != "" {
		t.Fatal("共享配置目录运行了 Agent")
	}
}

func TestACPConfigurationCatalogPriorityAndWholeSnapshot(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	current := acpMetadataChat(t, s)
	user := testUser(t, s, "catalog-scope-owner")
	project, err := s.Project(current.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	project.Members = []string{current.UserID, user.ID}
	if _, err = s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	create := func(projectID, directory, name string, updated int) chatmodel.Session {
		t.Helper()
		chat, err := s.CreateChat(user.ID, projectID, current.Backend)
		if err != nil {
			t.Fatal(err)
		}
		if directory != "" {
			if _, err = s.db.Exec(`INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, chat.ID, directory); err != nil {
				t.Fatal(err)
			}
		}
		state := configCatalogState()
		state.ConfigOptions[0].Options = []chatmodel.AgentConfigChoice{{Value: name, Name: name}}
		// 不同快照可包含不同配置项，回退不能补齐另一份旧目录。
		if name == "workspace-model" {
			state.ConfigOptions = state.ConfigOptions[:3]
		}
		if err = s.setACPState(chat.ID, "catalog-root", state); err != nil {
			t.Fatal(err)
		}
		if _, err = s.db.Exec(`UPDATE sessions SET updated_at=? WHERE id=?`, updated, chat.ID); err != nil {
			t.Fatal(err)
		}
		return chat
	}
	confirmed := configCatalogState()
	if err = s.setACPState(current.ID, "catalog-root", confirmed); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`UPDATE sessions SET updated_at=1 WHERE id=?`, current.ID); err != nil {
		t.Fatal(err)
	}
	same := create(project.ID, "", "same-scope-model", 2)
	workspace := create(project.ID, t.TempDir(), "workspace-model", 3)
	otherProject := testProject(t, s, user)
	create(otherProject.ID, "", "global-model", 4)
	invalid := create(otherProject.ID, "", "invalid-model", 6)
	if _, err = s.db.Exec(`UPDATE acp_chat_state SET body='{' WHERE chat_id=?`, invalid.ID); err != nil {
		t.Fatal(err)
	}
	read := func(target chatmodel.Session) agentConfigCatalog {
		t.Helper()
		got, err := s.acpConfigurationCatalog(current.UserID, target)
		if err != nil || got.Scope != s.acpConfigFingerprint(target) {
			t.Fatal("目录读取失败或目标 scope 错误", got, err)
		}
		return got
	}
	got := read(current)
	if got.Source != "confirmed" || !reflect.DeepEqual(got.ConfigOptions, confirmed.ConfigOptions) {
		t.Fatal("较新候选覆盖了当前聊天确认值", got)
	}
	want := configCatalogState()
	want.ConfigOptions[0].Options = []chatmodel.AgentConfigChoice{{Value: "same-scope-model", Name: "same-scope-model"}}
	assertACPConfigCandidate(t, read(chatmodel.Session{ProjectID: project.ID, Backend: current.Backend}), want)
	// 来源不必可见，同 scope 的 schema 仍优于较新的全局缓存。
	if s.CanAccessChat(current.UserID, same.ID) {
		t.Fatal("fixture 意外共享了来源聊天")
	}
	if _, err = s.db.Exec(`DELETE FROM acp_config_scope WHERE chat_id IN (?,?)`, current.ID, same.ID); err != nil {
		t.Fatal(err)
	}
	want.ConfigOptions[0].Options = []chatmodel.AgentConfigChoice{{Value: "global-model", Name: "global-model"}}
	assertACPConfigCandidate(t, read(current), want)
	if _, err = s.db.Exec(`UPDATE sessions SET updated_at=5 WHERE id=?`, workspace.ID); err != nil {
		t.Fatal(err)
	}
	want.ConfigOptions[0].Options = []chatmodel.AgentConfigChoice{{Value: "workspace-model", Name: "workspace-model"}}
	want.ConfigOptions = want.ConfigOptions[:3]
	assertACPConfigCandidate(t, read(current), want)
	// 真实目标会话一旦返回配置，重新成为权威，不继承来源选择。
	if err = s.setACPState(current.ID, "catalog-root", confirmed); err != nil {
		t.Fatal(err)
	}
	if got = read(current); got.Source != "confirmed" || !reflect.DeepEqual(got.ConfigOptions, confirmed.ConfigOptions) {
		t.Fatal("真实目标配置未替换候选", got)
	}
}

func TestACPConfigurationCatalogScansPastInvalidSources(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	source := acpMetadataChat(t, s)
	projectA, err := s.Project(source.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	owner := User{ID: source.UserID}
	projectB := testProject(t, s, owner)
	targetProject := testProject(t, s, owner)
	target := chatmodel.Session{ProjectID: targetProject.ID, Backend: source.Backend}
	create := func(projectID string) chatmodel.Session {
		t.Helper()
		chat, err := s.CreateChat(source.UserID, projectID, source.Backend)
		if err != nil {
			t.Fatal(err)
		}
		return chat
	}
	save := func(chat chatmodel.Session, state *chatmodel.AgentState, updated int) {
		t.Helper()
		if err := s.setACPState(chat.ID, "catalog-root", state); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`UPDATE sessions SET updated_at=? WHERE id=?`, updated, chat.ID); err != nil {
			t.Fatal(err)
		}
	}
	stateA := configCatalogState()
	stateA.ConfigOptions[0].Options = []chatmodel.AgentConfigChoice{{Value: "stale-model", Name: "Stale model"}}
	for i := 0; i < 65; i++ {
		chat := source
		if i > 0 {
			chat = create(projectA.ID)
		}
		save(chat, stateA, i+3)
	}
	stateB := configCatalogState()
	stateB.ConfigOptions[0].Options = []chatmodel.AgentConfigChoice{{Value: "fallback-model", Name: "Fallback model"}}
	valid := create(projectB.ID)
	save(valid, stateB, 1)
	corrupt := create(projectB.ID)
	save(corrupt, stateA, 2)
	if _, err = s.db.Exec(`UPDATE acp_chat_state SET body='{' WHERE chat_id=?`, corrupt.ID); err != nil {
		t.Fatal(err)
	}
	targetFP := s.acpConfigFingerprint(target)
	if targetFP == "" || targetFP == s.acpConfigFingerprint(source) || targetFP == s.acpConfigFingerprint(valid) {
		t.Fatal("fixture 的来源必须均为跨目标作用域，避免同 scope 的 CASE 优先级绕过 65 条较新记录")
	}
	// A 的 65 份正文与 generation 均有效，只有项目目录变化使已保存指纹失效。
	if _, err = s.db.Exec(`UPDATE projects SET path=? WHERE id=?`, t.TempDir(), projectA.ID); err != nil {
		t.Fatal(err)
	}
	read := func(want *chatmodel.AgentState) {
		t.Helper()
		got, err := s.acpConfigurationCatalog(source.UserID, target)
		if err != nil || got.Scope != targetFP {
			t.Fatal("目录读取失败或返回了来源 scope", got, err)
		}
		if want != nil {
			assertACPConfigCandidate(t, got, want)
		} else if got.Source != "unavailable" || len(got.ConfigOptions) != 0 {
			t.Fatal("失效来源仍返回候选配置", got)
		}
	}
	// 无 LIMIT 扫过 A，再跳过 B 同作用域的坏正文，取更早的整份 schema 并清空所有当前值。
	read(stateB)
	// 相同路径的文件系统变化必须在下一次请求重新校验，成功与空失败指纹都不能跨请求缓存。
	if err = os.Remove(projectB.Path); err != nil {
		t.Fatal(err)
	}
	read(nil)
	if err = os.Mkdir(projectB.Path, 0700); err != nil {
		t.Fatal(err)
	}
	read(stateB)
}

func TestACPConfigurationCatalogPublicScopeRevisions(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	chat := acpMetadataChat(t, s)
	if err := s.setACPState(chat.ID, "catalog-root", configCatalogState()); err != nil {
		t.Fatal(err)
	}
	draft := chatmodel.Session{ProjectID: chat.ProjectID, Backend: chat.Backend}
	before, err := s.acpConfigurationCatalog(chat.UserID, draft)
	if err != nil || before.Scope == "" {
		t.Fatal("目录缺少安全作用域", before, err)
	}
	// 尚未创建聊天的项目允许管理员移动目录；已有聊天只改变自身执行目录。
	project := testProject(t, s, testUser(t, s, "directory-owner"))
	originalProject, err := s.Project(project.ID)
	if err != nil {
		t.Fatal(err)
	}
	oldRevision := originalProject.DirectoryRevision
	project.Path = t.TempDir()
	if _, err = s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	projects, err := s.Projects()
	if err != nil {
		t.Fatal(err)
	}
	var publicProject Project
	for _, value := range projects {
		if value.ID == project.ID {
			publicProject = value
		}
	}
	if publicProject.DirectoryRevision == "" || publicProject.DirectoryRevision == oldRevision {
		t.Fatal("项目目录修订未变化", publicProject)
	}
	if _, err = s.db.Exec(`INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, chat.ID, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	after, err := s.acpConfigurationCatalog(chat.UserID, chat)
	if err != nil || after.Scope == before.Scope || after.Source != "unavailable" {
		t.Fatal("目录移动未使配置作用域失效", after, err)
	}
	info := AgentInfo{Backend: chat.Backend, Version: "v1", Executable: "/private/old/agy", ResolvedPath: "/private/old/agy", Enabled: true, Installed: true}
	if err = s.saveAgent(info); err != nil {
		t.Fatal(err)
	}
	readAgent := func() AgentInfo {
		t.Helper()
		agents, err := s.Agents()
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range agents {
			if value.Backend == chat.Backend {
				return value
			}
		}
		t.Fatal("缺少 Agent")
		return AgentInfo{}
	}
	original := readAgent()
	info.Executable, info.ResolvedPath = "/private/new/agy", "/private/new/agy"
	if err = s.saveAgent(info); err != nil {
		t.Fatal(err)
	}
	changed := readAgent()
	if original.ConfigRevision == "" || changed.ConfigRevision == original.ConfigRevision || changed.Version != original.Version {
		t.Fatal("相同版本更换 profile 未刷新安全修订", original.ConfigRevision, changed.ConfigRevision)
	}
	body, err := json.Marshal(struct {
		Project Project
		Agent   AgentInfo
		Catalog agentConfigCatalog
	}{publicProject, changed, after})
	if err != nil || strings.Contains(string(body), project.Path) || strings.Contains(string(body), "/private/new/agy") || strings.Contains(string(body), "private-current") {
		t.Fatal("安全修订泄露宿主路径或选择", string(body), err)
	}
}

func TestACPConfigurationCatalogRejectsOldConnectionAndMovedDirectory(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	chat := acpMetadataChat(t, s)
	state := &agent.ACPStateSnapshot{Connected: true, Capabilities: chatmodel.AgentCapabilities{Config: true}, ConfigOptions: []acp.ConfigOption{{ID: "speed", Name: "Speed", Type: "boolean", CurrentValue: acp.BooleanValue(false)}}}
	event := agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: "catalog-root", SessionID: "catalog-root", Generation: "catalog-generation", State: state}
	if err := s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	draft := chatmodel.Session{ProjectID: chat.ProjectID, Backend: chat.Backend}
	result, err := s.acpConfigurationCatalog(chat.UserID, draft)
	if err != nil || result.Source != "candidate" {
		t.Fatal("真实 observer 未保存目录作用域", result, err)
	}
	if err = s.saveAgent(AgentInfo{Backend: chat.Backend, Enabled: true, Installed: true, Version: "different-version"}); err != nil {
		t.Fatal(err)
	}
	// 原 generation 的后台 update 不能把旧目录重新归属到新 profile／版本。
	if err = s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	result, err = s.acpConfigurationCatalog(chat.UserID, draft)
	if err != nil || result.Source != "unavailable" {
		t.Fatal("旧连接把目录重新标为新版本", result, err)
	}
	event.Generation = "fresh-generation"
	if err = s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	result, err = s.acpConfigurationCatalog(chat.UserID, draft)
	if err != nil || result.Source != "candidate" {
		t.Fatal("新连接真实配置未刷新", result, err)
	}
	if _, err = s.db.Exec(`INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, chat.ID, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	result, err = s.acpConfigurationCatalog(chat.UserID, draft)
	if err != nil || result.Source != "unavailable" {
		t.Fatal("移动 cwd 后陈旧目录仍可借用", result, err)
	}
}

func TestACPConfigurationCatalogCrossScopeInvalidation(t *testing.T) {
	for _, change := range []string{"version", "profile", "provider-home", "disabled", "uninstalled", "project-cwd", "workspace-cwd", "local-cwd", "missing-cwd", "file-cwd", "symlink-cwd", "generation", "invalid-json", "no-options", "no-config"} {
		t.Run(change, func(t *testing.T) {
			s := testStore(t)
			source := acpMetadataChat(t, s)
			info := AgentInfo{Backend: source.Backend, Enabled: true, Installed: true, Version: "v1", Executable: filepath.Join(t.TempDir(), "agy")}
			if err := s.saveAgent(info); err != nil {
				t.Fatal(err)
			}
			project, err := s.Project(source.ProjectID)
			if err != nil {
				t.Fatal(err)
			}
			directory := project.Path
			if change == "symlink-cwd" {
				directory = filepath.Join(t.TempDir(), "source-cwd")
				if err = os.Symlink(project.Path, directory); err != nil {
					t.Fatal(err)
				}
			}
			if change == "local-cwd" {
				_, err = s.db.Exec(`INSERT INTO local_sessions(session_id,directory) VALUES(?,?)`, source.ID, directory)
			} else if change == "symlink-cwd" {
				_, err = s.db.Exec(`INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, source.ID, directory)
			}
			if err != nil {
				t.Fatal(err)
			}
			user := testUser(t, s, "catalog-target")
			targetProject := testProject(t, s, user)
			target := chatmodel.Session{ProjectID: targetProject.ID, Backend: source.Backend}
			event := agent.ACPChatEvent{ChatID: source.ID, RootSessionID: "source-root", SessionID: "source-root", Generation: "source-generation", State: &agent.ACPStateSnapshot{Connected: true, Capabilities: chatmodel.AgentCapabilities{Config: true}, ConfigOptions: []acp.ConfigOption{
				{ID: "model", Category: "model", Type: "select", CurrentValue: acp.SelectValue("model-one"), Options: &acp.SelectOptions{Values: []acp.SelectOption{{Value: "model-one", Name: "First"}}}},
				{ID: "permission", Category: "permission", Type: "select", CurrentValue: acp.SelectValue("ask"), Options: &acp.SelectOptions{Values: []acp.SelectOption{{Value: "ask", Name: "Ask"}}}},
			}}}
			if err = s.saveACPEvent(event); err != nil {
				t.Fatal(err)
			}
			read := func(source string) {
				t.Helper()
				got, err := s.acpConfigurationCatalog(user.ID, target)
				if err != nil || got.Source != source || got.Scope != s.acpConfigFingerprint(target) {
					t.Fatal("跨作用域缓存失效状态错误", got, err)
				}
				if source == "candidate" {
					assertACPConfigCandidate(t, got, agent.PublicAgentState(event.State))
				} else if len(got.ConfigOptions) != 0 {
					t.Fatal("失效后仍返回旧配置", got)
				}
			}
			read("candidate")
			refresh := true
			switch change {
			case "version":
				info.Version = "v2"
			case "profile":
				info.Executable = filepath.Join(t.TempDir(), "new-agy")
			case "provider-home":
				t.Setenv("GEMINI_HOME", t.TempDir())
			case "disabled":
				info.Enabled, refresh = false, false
			case "uninstalled":
				info.Installed, refresh = false, false
			case "project-cwd":
				_, err = s.db.Exec(`UPDATE projects SET path=? WHERE id=?`, t.TempDir(), project.ID)
			case "workspace-cwd":
				_, err = s.db.Exec(`INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, source.ID, t.TempDir())
			case "local-cwd":
				_, err = s.db.Exec(`UPDATE local_sessions SET directory='' WHERE session_id=?`, source.ID)
				refresh = false
			case "missing-cwd", "file-cwd":
				err = os.Remove(directory)
				if err == nil && change == "file-cwd" {
					err = os.WriteFile(directory, []byte("not a directory"), 0600)
				}
				refresh = false
			case "symlink-cwd":
				err = os.Remove(directory)
				if err == nil {
					err = os.Symlink(t.TempDir(), directory)
				}
			case "generation":
				_, err = s.db.Exec(`UPDATE acp_chat_state SET generation='different-generation' WHERE chat_id=?`, source.ID)
				refresh = false
			case "invalid-json":
				_, err = s.db.Exec(`UPDATE acp_chat_state SET body='{' WHERE chat_id=?`, source.ID)
				refresh = false
			case "no-options", "no-config":
				state := agent.PublicAgentState(event.State)
				if change == "no-options" {
					state.ConfigOptions = nil
				} else {
					state.Capabilities.Config = false
				}
				var body []byte
				body, err = json.Marshal(state)
				if err == nil {
					_, err = s.db.Exec(`UPDATE acp_chat_state SET body=? WHERE chat_id=?`, string(body), source.ID)
				}
				refresh = false
			}
			if err != nil {
				t.Fatal(err)
			}
			if err = s.saveAgent(info); err != nil {
				t.Fatal(err)
			}
			read("unavailable")
			if refresh {
				// 旧 observer 不能为管理员的新配置或移动后的 cwd 重新认证缓存。
				if err = s.saveACPEvent(event); err != nil {
					t.Fatal(err)
				}
				read("unavailable")
				event.Generation = "new-generation"
				if err = s.saveACPEvent(event); err != nil {
					t.Fatal(err)
				}
				read("candidate")
			}
		})
	}
}

func TestACPConfigurationCatalogRejectsGenerationMismatch(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	chat := acpMetadataChat(t, s)
	if err := s.saveAgent(AgentInfo{Backend: chat.Backend, Enabled: true, Installed: true, Version: "v1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.setACPState(chat.ID, "root-1", cachedModelState("gen-1-model")); err != nil {
		t.Fatal(err)
	}
	// 模拟 acp_chat_state 被新连接代 G2 更新但 acp_config_scope 仍指向旧代 G1。
	body, err := json.Marshal(cachedModelState("gen-2-model"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`UPDATE acp_chat_state SET generation='gen-2',body=? WHERE chat_id=?`, string(body), chat.ID); err != nil {
		t.Fatal(err)
	}
	draft := chatmodel.Session{ProjectID: chat.ProjectID, Backend: chat.Backend}
	result, err := s.acpConfigurationCatalog(chat.UserID, draft)
	if err != nil || result.Source != "unavailable" || len(result.ConfigOptions) != 0 {
		t.Fatalf("旧作用域指纹错误返回了新连接代正文: %+v err=%v", result, err)
	}
}

func cachedModelState(value string) *chatmodel.AgentState {
	return &chatmodel.AgentState{Status: "ready", Connected: true, Error: "private-state-error", Capabilities: chatmodel.AgentCapabilities{Config: true}, ConfigOptions: []chatmodel.AgentConfigOption{
		{ID: "provider/models", Name: "Model", Description: "private-description", Category: "model", Type: "select", CurrentValue: "private-current-selection", Options: []chatmodel.AgentConfigChoice{{Value: value, Name: "Display " + value, Group: "Provider"}}},
	}}
}

func TestAgentCachedModelsForHostSessionDirectoryBranches(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name                                      string
		localRow, workspaceRow, change, directory string
	}{
		{"ordinary-project", "-", "-", "", "project"},
		{"ordinary-workspace", "-", "workspace", "", "workspace"},
		{"local-directory", "local", "workspace", "", "local"},
		{"local-without-workspace", "local", "-", "", "local"},
		{"local-ignores-empty-workspace", "local", "", "", "local"},
		{"local-empty-ignores-fallbacks", "project", "workspace", "empty-local", "-"},
		{"local-explicit-empty-directory", "", "workspace", "", "-"},
		{"ordinary-explicit-empty-workspace", "-", "-", "empty-workspace", "-"},
		{"ordinary-initial-empty-workspace", "-", "", "", "-"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := testStore(t)
			chat := acpMetadataChat(t, s)
			project, err := s.Project(chat.ProjectID)
			if err != nil {
				t.Fatal(err)
			}
			directories := map[string]string{"project": project.Path, "workspace": t.TempDir(), "local": t.TempDir()}
			if test.localRow != "-" {
				if _, err = s.db.Exec(`INSERT INTO local_sessions(session_id,directory) VALUES(?,?)`, chat.ID, directories[test.localRow]); err != nil {
					t.Fatal(err)
				}
			}
			if test.workspaceRow != "-" {
				if _, err = s.db.Exec(`INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, chat.ID, directories[test.workspaceRow]); err != nil {
					t.Fatal(err)
				}
			}
			if err = s.setACPState(chat.ID, "cached-root", cachedModelState("directory-model")); err != nil {
				t.Fatal(err)
			}
			// 保存真实作用域后清空来源，不能借其它表重新验证旧目录。
			switch test.change {
			case "empty-local":
				_, err = s.db.Exec(`UPDATE local_sessions SET directory='' WHERE session_id=?`, chat.ID)
			case "empty-workspace":
				_, err = s.db.Exec(`INSERT INTO session_workspaces(session_id,directory) VALUES(?,'')`, chat.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			// LocalSession 是行存在性的投影，不是独立的 sessions 列。
			chat, ok := s.getSession(chat.ID)
			if !ok || chat.LocalSession != (test.localRow != "-") {
				t.Fatal("fixture 未匹配正式本地会话标记", chat, ok)
			}
			directory, directoryErr := s.sessionDirectory(chat)
			if directoryErr != nil || directory != directories[test.directory] {
				t.Fatal("fixture 未匹配正式会话目录语义", directory, directoryErr)
			}
			if _, err = s.db.Exec(`PRAGMA query_only=ON`); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _, _ = s.db.Exec(`PRAGMA query_only=OFF`) })
			want := map[chatmodel.Backend][]CachedAgentModel{}
			if test.directory != "-" {
				want[chat.Backend] = []CachedAgentModel{{Value: "directory-model", Name: "Display directory-model", Group: "Provider"}}
			}
			got, err := s.AgentCachedModelsForHost()
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatal("缓存目录投影未遵守 local/workspace/project 分支或只读合同", got, want, err)
			}
		})
	}
}

func TestAgentCachedModelsForHostEmptyValuesAndCatalogFallback(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		choices  []chatmodel.AgentConfigChoice
		fallback bool
		want     []CachedAgentModel
	}{
		{
			name: "empty-values-filtered-and-order-preserved",
			choices: []chatmodel.AgentConfigChoice{
				{Name: "Empty first"},
				{Value: "second-model", Group: "Provider"},
				{Value: "first-model", Name: "First"},
				{Value: "second-model", Name: "Duplicate"},
				{Name: "Empty last"},
			},
			want: []CachedAgentModel{{Value: "second-model", Group: "Provider"}, {Value: "first-model", Name: "First"}},
		},
		{
			name:     "all-empty-use-next-catalog",
			choices:  []chatmodel.AgentConfigChoice{{Name: "Empty first"}, {Name: "Empty second"}},
			fallback: true,
			want:     []CachedAgentModel{{Value: "fallback-model", Name: "Display fallback-model", Group: "Provider"}},
		},
		{
			name:    "all-empty-without-valid-catalog",
			choices: []chatmodel.AgentConfigChoice{{Name: "Empty first"}, {Name: "Empty second"}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := testStore(t)
			chat := acpMetadataChat(t, s)
			if test.fallback {
				if err := s.setACPState(chat.ID, "fallback-root", cachedModelState("fallback-model")); err != nil {
					t.Fatal(err)
				}
				if _, err := s.db.Exec(`UPDATE sessions SET updated_at=1 WHERE id=?`, chat.ID); err != nil {
					t.Fatal(err)
				}
			}
			latest, err := s.CreateChat(chat.UserID, chat.ProjectID, chat.Backend)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.db.Exec(`INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, latest.ID, t.TempDir()); err != nil {
				t.Fatal(err)
			}
			state := cachedModelState("")
			state.ConfigOptions[0].Options = test.choices
			if err = s.setACPState(latest.ID, "latest-root", state); err != nil {
				t.Fatal(err)
			}
			if _, err = s.db.Exec(`UPDATE sessions SET updated_at=2 WHERE id=?`, latest.ID); err != nil {
				t.Fatal(err)
			}
			if _, err = s.db.Exec(`PRAGMA query_only=ON`); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _, _ = s.db.Exec(`PRAGMA query_only=OFF`) })
			want := map[chatmodel.Backend][]CachedAgentModel{}
			if len(test.want) > 0 {
				want[chat.Backend] = test.want
			}
			got, err := s.AgentCachedModelsForHost()
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatal("只读模型目录未过滤空 ID、保序去重或继续寻找有效目录", got, want, err)
			}
		})
	}
}

func TestAgentCachedModelsForHostLatestAcrossProjectsDeduplicatedAndReadOnly(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	chat := acpMetadataChat(t, s)
	if err := s.saveAgent(AgentInfo{Backend: chat.Backend, Enabled: true, Installed: true, Executable: filepath.Join(t.TempDir(), "agy")}); err != nil {
		t.Fatal(err)
	}
	if empty, err := s.AgentCachedModelsForHost(); err != nil || len(empty) != 0 {
		t.Fatal("未发现缓存不应生成目录", empty, err)
	}
	project, err := s.Project(chat.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	other := testUser(t, s, "cached-model-other")
	project.Members = []string{chat.UserID, other.ID}
	if _, err = s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	otherProject := testProject(t, s, User{ID: chat.UserID})
	workspaceDir := t.TempDir()
	sequence := int64(1)
	create := func(owner, projectID, directory string, state *chatmodel.AgentState) chatmodel.Session {
		t.Helper()
		value, err := s.CreateChat(owner, projectID, chat.Backend)
		if err != nil {
			t.Fatal(err)
		}
		if directory != "" {
			if _, err = s.db.Exec(`INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, value.ID, directory); err != nil {
				t.Fatal(err)
			}
		}
		if err = s.setACPState(value.ID, "private-native-root", state); err != nil {
			t.Fatal(err)
		}
		sequence++
		if _, err = s.db.Exec(`UPDATE sessions SET updated_at=? WHERE id=?`, sequence, value.ID); err != nil {
			t.Fatal(err)
		}
		return value
	}
	if err = s.setACPState(chat.ID, "private-native-root", cachedModelState("old-model")); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`UPDATE sessions SET updated_at=? WHERE id=?`, sequence, chat.ID); err != nil {
		t.Fatal(err)
	}
	latest := cachedModelState("latest-model")
	latest.ConfigOptions = append([]chatmodel.AgentConfigOption{{ID: "model", Type: "select", Category: "other", Options: []chatmodel.AgentConfigChoice{{Value: "wrong-fallback", Name: "Legacy"}}}}, latest.ConfigOptions...)
	create(chat.UserID, chat.ProjectID, "", latest)
	// 相同 cwd 的别名仍需校验，但 Agent 列表不合并不同时间的目录。
	alias := filepath.Join(t.TempDir(), "project-alias")
	if err = os.Symlink(project.Path, alias); err != nil {
		t.Fatal(err)
	}
	create(chat.UserID, chat.ProjectID, alias, latest)
	create(chat.UserID, chat.ProjectID, "", &chatmodel.AgentState{Status: "ready", Connected: true, Capabilities: chatmodel.AgentCapabilities{Config: true}, ConfigOptions: []chatmodel.AgentConfigOption{{ID: "permission", Category: "permission", Type: "select", Options: []chatmodel.AgentConfigChoice{{Value: "private-permission", Name: "Permission"}}}}})
	corrupt := create(chat.UserID, chat.ProjectID, "", latest)
	if _, err = s.db.Exec(`UPDATE acp_chat_state SET body='{' WHERE chat_id=?`, corrupt.ID); err != nil {
		t.Fatal(err)
	}
	create(other.ID, chat.ProjectID, "", cachedModelState("other-owner-model"))
	create(chat.UserID, otherProject.ID, "", cachedModelState("other-project-model"))
	shared := cachedModelState("workspace-model")
	shared.ConfigOptions[0].Options = append(shared.ConfigOptions[0].Options,
		chatmodel.AgentConfigChoice{Value: "workspace-model", Name: "Duplicate"},
		chatmodel.AgentConfigChoice{Value: "second-model", Name: "Second"})
	shared.ConfigOptions = append([]chatmodel.AgentConfigOption{latest.ConfigOptions[0]}, shared.ConfigOptions...)
	create(chat.UserID, chat.ProjectID, workspaceDir, shared)
	want := []CachedAgentModel{
		{Value: "workspace-model", Name: "Display workspace-model", Group: "Provider"},
		{Value: "second-model", Name: "Second"},
	}
	var agentBefore string
	if err = s.db.QueryRow(`SELECT body FROM agents WHERE backend=?`, chat.Backend).Scan(&agentBefore); err != nil {
		t.Fatal(err)
	}
	// 只读期间，任何写入（包括新增缓存）都会触发 SQLite 错误。
	if _, err = s.db.Exec(`PRAGMA query_only=ON`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = s.db.Exec(`PRAGMA query_only=OFF`) }()
	got, err := s.AgentCachedModelsForHost()
	if err != nil || len(got) != 1 || !reflect.DeepEqual(got[chat.Backend], want) {
		t.Fatal("宿主模型列表未取最新有效目录并按真实模型 ID 去重", got, want, err)
	}
	again, err := s.AgentCachedModelsForHost()
	if err != nil || !reflect.DeepEqual(got, again) {
		t.Fatal("缓存投影不稳定", again, err)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"private-", "old-model", "latest-model", "other-owner-model", "other-project-model", "wrong-fallback", `"owner_id"`, `"project_id"`, `"cwd"`, `"current_value"`, `"default"`, `"chat_id"`, `"native_session_id"`, `"fingerprint"`, `"body"`, `"credentials"`} {
		if strings.Contains(string(data), forbidden) {
			t.Fatal("宿主目录泄露选择或非模型元信息", forbidden, string(data))
		}
	}
	var agentAfter string
	if err = s.db.QueryRow(`SELECT body FROM agents WHERE backend=?`, chat.Backend).Scan(&agentAfter); err != nil || agentBefore != agentAfter {
		t.Fatal("缓存读取改写了全局 Agent", err)
	}
	if _, err = s.db.Exec(`PRAGMA query_only=OFF`); err != nil {
		t.Fatal(err)
	}
	// 下一次真实会话返回目录后，Agent 列表替换旧缓存，不按项目累计旧模型。
	fresh, err := s.CreateChat(chat.UserID, otherProject.ID, chat.Backend)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.setACPState(fresh.ID, "fresh-native-root", cachedModelState("refreshed-model")); err != nil {
		t.Fatal(err)
	}
	refreshed, err := s.AgentCachedModelsForHost()
	if err != nil || !reflect.DeepEqual(refreshed[chat.Backend], []CachedAgentModel{{Value: "refreshed-model", Name: "Display refreshed-model", Group: "Provider"}}) {
		t.Fatal("新会话的真实目录未更新 Agent 级缓存", refreshed, err)
	}
	runner := &publicACPRunner{}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { a.Close() })
	cookie, _ := loginRequest(t, a, "acp-owner")
	r := localRequest("GET", "/api/agents", nil)
	r.AddCookie(cookie)
	r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 200 || strings.Contains(w.Body.String(), "cached_models") || strings.Contains(w.Body.String(), "latest-model") || strings.Contains(w.Body.String(), "workspace-model") || strings.Contains(w.Body.String(), "refreshed-model") {
		t.Fatal("普通 agents API 包含私有缓存", w.Code, w.Body.String())
	}
	if runner.prepared != 0 || runner.text != "" {
		t.Fatal("只读目录运行了 Agent")
	}
	assertNoStoredHistoryBodyTables(t, s)
}

func TestAgentCachedModelsForHostExactLegacyModelFallback(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	chat := acpMetadataChat(t, s)
	if err := s.saveAgent(AgentInfo{Backend: chat.Backend, Enabled: true, Installed: true, Executable: filepath.Join(t.TempDir(), "agy")}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, id, category, kind string
		available                bool
	}{
		{"missing-category", "model", "", "select", true},
		{"other-category", "model", "other", "select", true},
		{"wrong-category", "model", "permission", "select", false},
		{"name-is-not-identity", "vendor-model", "other", "select", false},
		{"non-select", "model", "model", "boolean", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := cachedModelState(test.name)
			state.ConfigOptions[0].ID, state.ConfigOptions[0].Category, state.ConfigOptions[0].Type = test.id, test.category, test.kind
			if err := s.setACPState(chat.ID, "cached-root", state); err != nil {
				t.Fatal(err)
			}
			got, err := s.AgentCachedModelsForHost()
			if err != nil || (len(got[chat.Backend]) == 1) != test.available {
				t.Fatal("模型目录错误猜测 legacy identity/category/type", got, err)
			}
		})
	}
}

func TestAgentCachedModelsForHostRejectsChangedScopeAndOldConnection(t *testing.T) {
	for _, change := range []string{"version", "profile", "provider-home", "project-cwd", "workspace-cwd"} {
		t.Run(change, func(t *testing.T) {
			s := testStore(t)
			chat := acpMetadataChat(t, s)
			info := AgentInfo{Backend: chat.Backend, Enabled: true, Installed: true, Version: "v1", Executable: filepath.Join(t.TempDir(), "agy")}
			if err := s.saveAgent(info); err != nil {
				t.Fatal(err)
			}
			event := agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: "cached-root", SessionID: "cached-root", Generation: "old-generation", State: &agent.ACPStateSnapshot{Connected: true, Capabilities: chatmodel.AgentCapabilities{Config: true}, ConfigOptions: []acp.ConfigOption{{ID: "model", Category: "model", Type: "select", CurrentValue: acp.SelectValue("private-current"), Options: &acp.SelectOptions{Values: []acp.SelectOption{{Value: "cached-model", Name: "Cached"}}}}}}}
			if err := s.saveACPEvent(event); err != nil {
				t.Fatal(err)
			}
			read := func(available bool) {
				t.Helper()
				got, err := s.AgentCachedModelsForHost()
				if err != nil || (len(got[chat.Backend]) == 1) != available {
					t.Fatal("当前 scope 缓存状态错误", got, err)
				}
			}
			read(true)
			switch change {
			case "version":
				info.Version = "v2"
			case "profile":
				info.Executable = filepath.Join(t.TempDir(), "another-agy")
			case "provider-home":
				t.Setenv("GEMINI_HOME", t.TempDir())
			case "project-cwd":
				// Model a legacy directory move; normal project saves reject it.
				if _, err := s.db.Exec(`UPDATE projects SET path=? WHERE id=?`, t.TempDir(), chat.ProjectID); err != nil {
					t.Fatal(err)
				}
			case "workspace-cwd":
				if _, err := s.db.Exec(`INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, chat.ID, t.TempDir()); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.saveAgent(info); err != nil {
				t.Fatal(err)
			}
			read(false)
			if err := s.saveACPEvent(event); err != nil {
				t.Fatal(err)
			}
			read(false) // An old connection must not relabel its catalog.
			event.Generation = "new-generation"
			if err := s.saveACPEvent(event); err != nil {
				t.Fatal(err)
			}
			read(true)
			info.Enabled = false
			if err := s.saveAgent(info); err != nil {
				t.Fatal(err)
			}
			read(false)
		})
	}
}
