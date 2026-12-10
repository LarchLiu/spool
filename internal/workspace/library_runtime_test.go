package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"spool/internal/agent"
	"spool/internal/library"
	chatmodel "spool/internal/model"
)

func bindLibraryForTest(t *testing.T, store *Store, projectID string, entries ...library.Entry) []library.Entry {
	t.Helper()
	var saved []library.Entry
	bindings := &library.Bindings{MCPs: []string{}, Skills: []string{}}
	for _, entry := range entries {
		item, err := store.SaveLibraryItem(entry)
		if err != nil {
			t.Fatal(err)
		}
		saved = append(saved, item)
		if item.Kind == library.KindMCP {
			bindings.MCPs = append(bindings.MCPs, item.ID)
		} else {
			bindings.Skills = append(bindings.Skills, item.ID)
		}
	}
	projects, err := store.Projects()
	if err != nil {
		t.Fatal(err)
	}
	for _, project := range projects {
		if project.ID == projectID {
			project.LibraryBindings = bindings
			if _, err := store.SaveProject(project); err != nil {
				t.Fatal(err)
			}
			return saved
		}
	}
	t.Fatal("项目不存在")
	return nil
}

func runtimeMCPEntry(name string) library.Entry {
	return library.Entry{Kind: library.KindMCP, Name: name, Enabled: true, MCP: &library.MCPConfig{Transport: "stdio", Command: "fixture-mcp", Env: map[string]string{"TOKEN": name + "-private"}}}
}

func TestLibraryRuntimeMessagesAndNativeControlsUseCurrentProject(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := testUser(t, s, "alice")
	p := testProject(t, s, u)
	testAgent(t, s)
	items := bindLibraryForTest(t, s, p.ID, runtimeMCPEntry("project-tools"))
	chat, err := s.CreateChat(u.ID, p.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{text: "done"}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, "alice")
	for _, call := range []struct {
		endpoint, body string
		status         int
	}{
		{"messages", `{"message":"work"}`, 202},
		{"commands", `{"command":"/plan"}`, 200},
		{"goal", `{"action":"get"}`, 200},
	} {
		w := apiRequest(a, "POST", "/api/chats/"+chat.ID+"/"+call.endpoint, call.body, cookie, csrf)
		if w.Code != call.status {
			t.Fatal(call.endpoint, w.Code, w.Body.String())
		}
		a.turns.Wait()
	}
	runner.mu.Lock()
	requests := append([]agent.AgentRequest(nil), runner.requests...)
	runner.mu.Unlock()
	if len(requests) != 3 {
		t.Fatal("执行入口未统一", len(requests))
	}
	for _, request := range requests {
		if len(request.Library.MCPs) != 1 || request.Library.MCPs[0].ID != items[0].ID || request.Library.Revision == "" || request.WorkingDirectory != p.Path {
			t.Fatal("项目 Library 未自动注入", request.Library)
		}
	}
	// 原有严格消息字段不需要新增 selector；公共 API 不能写入服务器 Library。
	if w := apiRequest(a, "POST", "/api/chats/"+chat.ID+"/messages", `{"message":"bad","library":{"mcps":[]}}`, cookie, csrf); w.Code != 400 {
		t.Fatal("消息接口接受了客户端伪造资源", w.Code)
	}
	items[0].Enabled = false
	if _, err := s.SaveLibraryItem(items[0]); err != nil {
		t.Fatal(err)
	}
	if w := apiRequest(a, "POST", "/api/chats/"+chat.ID+"/messages", `{"message":"continue"}`, cookie, csrf); w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	a.turns.Wait()
	runner.mu.Lock()
	last := runner.requests[len(runner.requests)-1]
	runner.mu.Unlock()
	if len(last.Library.MCPs) != 0 || last.Library.Revision == requests[0].Library.Revision {
		t.Fatal("停用未在下个回合生效")
	}
}

func TestLibraryRuntimeQueueReloadsWithoutInterruptingSteer(t *testing.T) {
	f := newQueueFixture(t, chatmodel.BackendCodex)
	old := bindLibraryForTest(t, f.store, f.chat.ProjectID, runtimeMCPEntry("old-tools"))[0]
	f.run(t, "steer-wait")
	f.post(t, "messages", map[string]string{"message": "next", "delivery": "queue"}, 202)
	newItem := bindLibraryForTest(t, f.store, f.chat.ProjectID, runtimeMCPEntry("new-tools"))[0]
	if fixtureCount(t, f.request, "spawn") != 1 {
		t.Fatal("修改绑定中断了正在运行的回合")
	}
	f.post(t, "messages", map[string]string{"message": "finish", "delivery": "steer"}, 202)
	f.settled(t, 2)
	if fixtureCount(t, f.request, "spawn") != 2 || fixtureCount(t, f.request, "thread/resume") != 1 {
		t.Fatal("排队消息未刷新配置或改变了原生会话")
	}
	var configs []map[string]any
	for _, entry := range fixtureLog(t, f.request) {
		if entry["method"] == "thread/start" || entry["method"] == "thread/resume" {
			configs = append(configs, entry["value"].(map[string]any)["params"].(map[string]any)["config"].(map[string]any))
		}
	}
	if len(configs) != 2 || configs[0]["mcp_servers.spool_library_"+old.ID+".command"] != "fixture-mcp" || configs[1]["mcp_servers.spool_library_"+newItem.ID+".command"] != "fixture-mcp" {
		t.Fatal("队列没有使用当前项目绑定", configs)
	}
	if _, present := configs[1]["mcp_servers.spool_library_"+old.ID+".command"]; present {
		t.Fatal("解绑资源进入后续回合")
	}
}

func TestLibraryRuntimeFederationUsesTargetServerResources(t *testing.T) {
	runner := &fakeRunner{text: "target result"}
	f := remoteFixtureForTest(t, runner)
	origin, _ := f.a.store.Get(f.origin)
	source := bindLibraryForTest(t, f.a.store, origin.ProjectID, runtimeMCPEntry("source-tools"))[0]
	target := bindLibraryForTest(t, f.b.store, f.project, runtimeMCPEntry("target-tools"))[0]
	body := f.call(t, "delegate", federationAgentPayload{Project: f.project, Backend: chatmodel.BackendCodex, Message: "Use target project", RequestID: chatmodel.NewID()})
	if !bytes.Contains(body, []byte(`"status":"completed"`)) || bytes.Contains(body, []byte("private")) {
		t.Fatal("委派结果错误或泄露私有资源", string(body))
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if len(runner.requests) != 1 || len(runner.requests[0].Library.MCPs) != 1 || runner.requests[0].Library.MCPs[0].ID != target.ID || runner.requests[0].Library.MCPs[0].ID == source.ID {
		t.Fatal("跨服委派使用了来源项目资源", runner.requests)
	}
}

func TestLibraryRuntimeAutomationIndependentFromHostGrants(t *testing.T) {
	t.Parallel()
	a, p, _, runner := issueFixture(t)
	entry := bindLibraryForTest(t, a.store, p.ID, runtimeMCPEntry("automation-tools"))[0]
	chat, err := a.store.createAutomationChat(p.Issues, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	var captured agent.AgentRequest
	runner.work = func(_ context.Context, request agent.AgentRequest) (agent.AgentResult, error) {
		captured = request
		return agent.AgentResult{SessionID: "native-session-123", Model: request.Model, Text: "done"}, nil
	}
	if _, err := a.runTurn(context.Background(), chat.ID, "automation work", nil); err != nil {
		t.Fatal(err)
	}
	if captured.MCP != nil || len(captured.Library.MCPs) != 1 || captured.Library.MCPs[0].ID != entry.ID {
		t.Fatal("自动化的宿主 grants 筛选误伤 Library", captured.Library)
	}
}

func TestLibraryRuntimeProjectCatalogAndPublicSummary(t *testing.T) {
	f := newQueueFixture(t, chatmodel.BackendCodex)
	skill := library.Entry{Kind: library.KindSkill, Name: "项目检查", Enabled: true, Skill: &library.Skill{Files: []library.File{{Path: "SKILL.md", Content: []byte("---\nname: inspect-library\ndescription: Inspect on demand\n---\nPRIVATE_SKILL_BODY\n")}}}}
	items := bindLibraryForTest(t, f.store, f.chat.ProjectID, skill, runtimeMCPEntry("project-tools"))
	w := apiRequest(f.app, "GET", "/api/permissions?project_id="+f.chat.ProjectID+"&backend=codex", "", f.cookie, "")
	var catalog chatmodel.PermissionCatalog
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &catalog) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	command, ok := chatmodel.FindSlashCommand(catalog.Commands, "library:"+items[0].ID)
	if !ok || command.Scope != "library" || strings.Contains(w.Body.String(), "PRIVATE_SKILL_BODY") || strings.Contains(w.Body.String(), "project-tools-private") {
		t.Fatal("项目目录不正确或泄露内容", w.Body.String())
	}
	w = apiRequest(f.app, "GET", "/api/projects", "", f.cookie, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"library"`) || strings.Contains(w.Body.String(), "TOKEN") || strings.Contains(w.Body.String(), "PRIVATE_SKILL_BODY") || strings.Contains(w.Body.String(), "library_bindings") {
		t.Fatal("公共 Library 摘要泄露配置", w.Body.String())
	}
}
