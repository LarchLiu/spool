package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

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

func TestBusyChatQueuesLibrarySkillsBoundAndExplicit(t *testing.T) {
	t.Parallel()
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude} {
		for _, bound := range []bool{false, true} {
			name := string(backend) + "/explicit-unbound"
			if bound {
				name = string(backend) + "/project-bound"
			}
			t.Run(name, func(t *testing.T) {
				f := newQueueFixture(t, backend)
				skill := saveLibrarySkill(t, f.store)
				if bound {
					projects, _ := f.store.Projects()
					for _, project := range projects {
						if project.ID == f.chat.ProjectID {
							project.LibraryBindings = &library.Bindings{Skills: []string{skill.ID}, MCPs: []string{}}
							if _, err := f.store.SaveProject(project); err != nil {
								t.Fatal(err)
							}
						}
					}
				}
				runner := &queuedSkillSteerRunner{CLIRunner: f.app.runner.(*agent.CLIRunner)}
				f.app.runner = runner
				f.run(t, "steer-wait")
				token := "library:" + skill.ID
				first, next := "/"+token+" first task", "/"+token+"\nsecond task"
				queued := f.post(t, "messages", map[string]string{"message": first, "delivery": "queue"}, 202)
				fallback := f.post(t, "messages", map[string]string{"message": next, "delivery": "steer"}, 202)
				unchanged := f.post(t, "queue", map[string]string{"id": queued.Queued[0].ID, "action": "steer"}, 200)
				if !reflect.DeepEqual(queuedTexts(unchanged), []string{next, first}) || !reflect.DeepEqual(unchanged.Queued, fallback.Queued) || runner.steers.Load() != 0 {
					t.Fatal("Library Skill fallback removed, rewrote or steered the message")
				}
				assertOnlyInitialNativeTurn(t, f)
				f.post(t, "messages", map[string]string{"message": "finish", "delivery": "steer"}, 202)
				done := f.settled(t, 3)
				if len(done.Queued) != 0 || runner.steers.Load() != 1 {
					t.Fatal("Library Skill did not drain after the running response")
				}
				nativeName := skill.Skill.Name
				if backend == chatmodel.BackendClaude {
					nativeName = "spool-library-" + skill.ID + ":" + nativeName
				}
				assertQueuedSkillsExecuted(t, f, nativeName, "", token, []string{next, first})
			})
		}
	}
}

func TestLibraryRuntimeQueueReloadsWithoutInterruptingSteer(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

func TestLibraryChatMCPSelectionAPIAndCreation(t *testing.T) {
	t.Parallel()
	f := newQueueFixture(t, chatmodel.BackendCodex)
	bound := bindLibraryForTest(t, f.store, f.chat.ProjectID, runtimeMCPEntry("default"))[0]
	extra := saveLibraryMCP(t, f.store, "extra")
	skill := saveLibrarySkill(t, f.store)
	endpoint := "/api/chats/" + f.chat.ID + "/library-mcps"
	getCatalog := func() chatmodel.PermissionCatalog {
		t.Helper()
		w := apiRequest(f.app, "GET", "/api/permissions?project_id="+f.chat.ProjectID+"&backend=codex&chat_id="+f.chat.ID, "", f.cookie, "")
		var catalog chatmodel.PermissionCatalog
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &catalog) != nil || catalog.Library == nil {
			t.Fatal(w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "private-env") || strings.Contains(w.Body.String(), "private-body") {
			t.Fatal("catalog exposed private resources")
		}
		return catalog
	}
	if ids := getCatalog().Library.SelectedMCPIDs; !reflect.DeepEqual(ids, []string{bound.ID}) {
		t.Fatal("did not inherit project defaults", ids)
	}
	for _, body := range []string{`{"id":"` + extra.ID + `"}`, `{"id":"` + extra.ID + `","selected":null}`, `{"id":"` + extra.ID + `","selected":true,"ids":[]}`, `{"id":"` + skill.ID + `","selected":true}`} {
		if w := apiRequest(f.app, "PUT", endpoint, body, f.cookie, f.csrf); w.Code != 400 {
			t.Fatal("accepted invalid selection", body, w.Code, w.Body.String())
		}
	}
	lastUpdatedAt := f.chat.UpdatedAt
	put := func(id string, selected bool) chatmodel.LibraryMCPSelectionResponse {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"id": id, "selected": selected})
		w := apiRequest(f.app, "PUT", endpoint, string(body), f.cookie, f.csrf)
		var state chatmodel.LibraryMCPSelectionResponse
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &state) != nil || state.LibraryMCPSelection == nil {
			t.Fatal(w.Code, w.Body.String())
		}
		chat, _ := f.store.getSession(f.chat.ID)
		metadata := sessionMetadata(chat)
		if state.UpdatedAt <= lastUpdatedAt || metadata.UpdatedAt != state.UpdatedAt || !reflect.DeepEqual(metadata.LibraryMCPSelection, state.LibraryMCPSelection) {
			t.Fatal("selection response and metadata revisions differ", state, metadata)
		}
		lastUpdatedAt = state.UpdatedAt
		return state
	}
	state := put(extra.ID, true)
	if !reflect.DeepEqual(state.SelectedMCPIDs, []string{bound.ID, extra.ID}) {
		t.Fatal("did not merge defaults", state)
	}
	put(bound.ID, false)
	state = put(extra.ID, false)
	if state.LibraryMCPSelection.IDs == nil || len(state.SelectedMCPIDs) != 0 {
		t.Fatal("empty override lost", state)
	}
	chat, _ := f.store.Get(f.chat.ID)
	if chat.LibraryMCPSelection == nil || sessionMetadata(chat).LibraryMCPSelection == nil || len(getCatalog().Library.SelectedMCPIDs) != 0 {
		t.Fatal("metadata or catalog lost empty override")
	}
	w := apiRequest(f.app, "DELETE", endpoint, "", f.cookie, f.csrf)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"library_mcp_selection":null`) || !reflect.DeepEqual(getCatalog().Library.SelectedMCPIDs, []string{bound.ID}) {
		t.Fatal("reset failed", w.Code, w.Body.String())
	}
	var reset chatmodel.LibraryMCPSelectionResponse
	if err := json.Unmarshal(w.Body.Bytes(), &reset); err != nil {
		t.Fatal(err)
	}
	chat, _ = f.store.getSession(f.chat.ID)
	metadata := sessionMetadata(chat)
	if reset.UpdatedAt <= lastUpdatedAt || metadata.UpdatedAt != reset.UpdatedAt || metadata.LibraryMCPSelection != nil {
		t.Fatal("reset response and metadata revisions differ", reset, metadata)
	}
	for _, ids := range []string{"", `,"library_mcp_ids":[]`, `,"library_mcp_ids":["` + extra.ID + `"]`} {
		w = apiRequest(f.app, "POST", "/api/chats", `{"project_id":"`+f.chat.ProjectID+`","backend":"codex"`+ids+`}`, f.cookie, f.csrf)
		var created chatmodel.Session
		if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &created) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		if (created.LibraryMCPSelection == nil) != (ids == "") {
			t.Fatal("creation lost explicitness", w.Body.String())
		}
		if created.LibraryMCPSelection != nil && created.LibraryMCPSelection.IDs == nil {
			t.Fatal("creation emitted null ids")
		}
	}
	f.store.changes.publish(changeNavigation)
	if fixtureCount(t, f.request, "turn/start") != 0 {
		t.Fatal("selection created model turns")
	}
}

func TestLibraryChatMCPSelectionRevisionMonotonic(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	user := testUser(t, s, "alice")
	project := testProject(t, s, user)
	chat, err := s.CreateChat(user.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	item := saveLibraryMCP(t, s, "global")
	// A future timestamp deterministically exercises updated_at+1 rather than relying on clock resolution.
	previous := time.Now().UnixMilli() + 60000
	if _, err := s.db.Exec(`UPDATE sessions SET updated_at=? WHERE id=?`, previous, chat.ID); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"select", "select", "remove", "reset", "reset"} {
		var state chatmodel.LibraryMCPSelectionResponse
		if action == "reset" {
			state, err = s.ResetChatLibraryMCPs(chat.ID)
		} else {
			state, err = s.UpdateChatLibraryMCP(chat.ID, item.ID, action == "select")
		}
		if err != nil || state.UpdatedAt != previous+1 {
			t.Fatal("selection revision did not advance monotonically", action, state, previous, err)
		}
		loaded, ok := s.getSession(chat.ID)
		metadata := sessionMetadata(loaded)
		if !ok || metadata.UpdatedAt != state.UpdatedAt || !reflect.DeepEqual(metadata.LibraryMCPSelection, state.LibraryMCPSelection) {
			t.Fatal("committed metadata differs from response", metadata, state)
		}
		nav, err := s.UserNavigation(user.ID)
		if err != nil || len(nav.Chats) != 1 || nav.Chats[0].UpdatedAt != state.UpdatedAt || !reflect.DeepEqual(nav.Chats[0].LibraryMCPSelection, state.LibraryMCPSelection) {
			t.Fatal("navigation revision differs from response", nav, err)
		}
		previous = state.UpdatedAt
	}
	if _, err = s.UpdateChatLibraryMCP(chat.ID, chatmodel.NewID(), true); err == nil {
		t.Fatal("missing MCP selection accepted")
	}
	loaded, _ := s.getSession(chat.ID)
	if loaded.UpdatedAt != previous || loaded.LibraryMCPSelection != nil {
		t.Fatal("rejected selection mutated revision or override", loaded)
	}
	// A stale stored timestamp takes the current wall clock branch in the same transaction.
	if _, err := s.db.Exec(`UPDATE sessions SET updated_at=1 WHERE id=?`, chat.ID); err != nil {
		t.Fatal(err)
	}
	before := time.Now().UnixMilli()
	state, err := s.ResetChatLibraryMCPs(chat.ID)
	if err != nil || state.UpdatedAt < before {
		t.Fatal("selection revision did not catch up to wall time", state, err)
	}
}

func TestLibraryChatMCPAuthorizationAndBatchMetadata(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	alice := testUser(t, s, "alice")
	bob := testUser(t, s, "bob")
	testUser(t, s, "charlie")
	p := testProject(t, s, alice, bob)
	p.SharedChats = true
	p.MemberAccess = map[string]string{bob.ID: "read-only"}
	if _, err := s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	item := saveLibraryMCP(t, s, "global")
	chat, err := s.CreateChat(alice.ID, p.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, &fakeRunner{text: "done"}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	bobCookie, bobCSRF := loginRequest(t, a, "bob")
	charlieCookie, charlieCSRF := loginRequest(t, a, "charlie")
	endpoint := "/api/chats/" + chat.ID + "/library-mcps"
	body := `{"id":"` + item.ID + `","selected":true}`
	for _, call := range []struct {
		method string
		cookie *http.Cookie
		csrf   string
		code   int
	}{
		{"PUT", bobCookie, bobCSRF, 403}, {"DELETE", bobCookie, bobCSRF, 403}, {"PUT", charlieCookie, charlieCSRF, 404},
	} {
		if w := apiRequest(a, call.method, endpoint, body, call.cookie, call.csrf); w.Code != call.code {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if _, err := s.UpdateChatLibraryMCP(chat.ID, item.ID, true); err != nil {
		t.Fatal(err)
	}
	for _, read := range []func() ([]chatmodel.Session, error){
		func() ([]chatmodel.Session, error) { return s.UserSessions(alice.ID, p.ID) },
		func() ([]chatmodel.Session, error) { nav, err := s.UserNavigation(alice.ID); return nav.Chats, err },
	} {
		chats, err := read()
		if err != nil || len(chats) != 1 || chats[0].LibraryMCPSelection == nil || !reflect.DeepEqual(chats[0].LibraryMCPSelection.IDs, []string{item.ID}) {
			t.Fatal(chats, err)
		}
	}
	plugin, err := s.createProjectPluginChat(alice.ID, p.ID, chatmodel.BackendCodex, "wiki")
	if err != nil {
		t.Fatal(err)
	}
	p.MemberAccess[bob.ID] = "control"
	if _, err := s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	if w := apiRequest(a, "PUT", "/api/chats/"+plugin.ID+"/library-mcps", body, bobCookie, bobCSRF); w.Code != 404 {
		t.Fatal("shared member changed another plugin identity", w.Code, w.Body.String())
	}
	if w := apiRequest(a, "GET", "/api/permissions?project_id="+p.ID+"&backend=codex&chat_id="+plugin.ID, "", bobCookie, ""); w.Code != 404 {
		t.Fatal("plugin identity permission catalog exposed", w.Code)
	}
}

func TestLibraryChatMCPQueueAndSteerSafeBoundary(t *testing.T) {
	t.Parallel()
	f := newQueueFixture(t, chatmodel.BackendCodex)
	old := bindLibraryForTest(t, f.store, f.chat.ProjectID, runtimeMCPEntry("default"))[0]
	extra := saveLibraryMCP(t, f.store, "extra")
	f.run(t, "steer-wait")
	f.post(t, "messages", map[string]string{"message": "queued", "delivery": "queue"}, 202)
	if _, err := f.store.UpdateChatLibraryMCP(f.chat.ID, old.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.UpdateChatLibraryMCP(f.chat.ID, extra.ID, true); err != nil {
		t.Fatal(err)
	}
	if fixtureCount(t, f.request, "spawn") != 1 {
		t.Fatal("selection interrupted active turn")
	}
	f.post(t, "messages", map[string]string{"message": "finish", "delivery": "steer"}, 202)
	f.settled(t, 2)
	if fixtureCount(t, f.request, "spawn") != 2 || fixtureCount(t, f.request, "thread/resume") != 1 {
		t.Fatal("queue failed to switch at safe native boundary")
	}
	var configs []map[string]any
	for _, entry := range fixtureLog(t, f.request) {
		if entry["method"] == "thread/start" || entry["method"] == "thread/resume" {
			configs = append(configs, entry["value"].(map[string]any)["params"].(map[string]any)["config"].(map[string]any))
		}
	}
	if len(configs) != 2 || configs[0]["mcp_servers.spool_library_"+old.ID+".command"] != "fixture-mcp" || configs[1]["mcp_servers.spool_library_"+extra.ID+".command"] != "private-command" {
		t.Fatal(configs)
	}
	if _, exists := configs[1]["mcp_servers.spool_library_"+old.ID+".command"]; exists {
		t.Fatal("queue retained cancelled default")
	}
}

func TestLibraryChatFederationSkillUsesTargetLibrary(t *testing.T) {
	t.Parallel()
	runner := &fakeRunner{text: "target result"}
	f := remoteFixtureForTest(t, runner)
	source := saveLibrarySkill(t, f.a.store)
	target := saveLibrarySkill(t, f.b.store)
	body := f.call(t, "delegate", federationAgentPayload{Project: f.project, Backend: chatmodel.BackendCodex, Message: "/library:" + target.ID + " inspect", RequestID: chatmodel.NewID()})
	if !bytes.Contains(body, []byte(`"status":"completed"`)) {
		t.Fatal(string(body))
	}
	runner.mu.Lock()
	requests := append([]agent.AgentRequest{}, runner.requests...)
	runner.mu.Unlock()
	if len(requests) != 1 || len(requests[0].Library.Skills) != 1 || requests[0].Library.Skills[0].ID != target.ID {
		t.Fatal("target skill not resolved", requests)
	}
	body = f.call(t, "delegate", federationAgentPayload{Project: f.project, Backend: chatmodel.BackendCodex, Message: "/library:" + source.ID + " inspect", RequestID: chatmodel.NewID()})
	if bytes.Contains(body, []byte(`"status":"completed"`)) {
		t.Fatal("source skill leaked across servers", string(body))
	}
}

func TestLibraryChatMCPMergeRestartDisabledAndDeleted(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := testUser(t, s, "alice")
	p := testProject(t, s, u)
	bound := bindLibraryForTest(t, s, p.ID, runtimeMCPEntry("default"))[0]
	chat, err := s.CreateChat(u.ID, p.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	extra := saveLibraryMCP(t, s, "extra")
	third := saveLibraryMCP(t, s, "third")
	var wg sync.WaitGroup
	for _, id := range []string{extra.ID, third.ID} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			if _, err := s.UpdateChatLibraryMCP(chat.ID, id, true); err != nil {
				t.Error(err)
			}
		}(id)
	}
	wg.Wait()
	resources, err := s.ChatLibrary(p.ID, chat.ID, "")
	if err != nil || len(resources.MCPs) != 3 {
		t.Fatal(resources, err)
	}
	saveLibraryMCP(t, s, "unrelated")
	after, _ := s.ChatLibrary(p.ID, chat.ID, "")
	if resources.Revision != after.Revision {
		t.Fatal("unrelated resources affected runtime")
	}
	extra.Enabled = false
	if _, err := s.SaveLibraryItem(extra); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteLibraryItem(third.ID); err != nil {
		t.Fatal(err)
	}
	resources, err = s.ChatLibrary(p.ID, chat.ID, "")
	if err != nil || len(resources.MCPs) != 1 || resources.MCPs[0].ID != bound.ID {
		t.Fatal(resources, err)
	}
	catalog, _, err := s.LibraryCatalog(p.ID, chat.ID)
	if err != nil || len(catalog.SelectedMCPIDs) != 3 {
		t.Fatal(catalog, err)
	}
	foundMissing := false
	for _, item := range catalog.MCPs {
		if item.ID == third.ID {
			foundMissing = item.Name == "" && !item.Enabled
		}
	}
	if !foundMissing {
		t.Fatal("missing selected ID not cancellable")
	}
	if _, err := s.UpdateChatLibraryMCP(chat.ID, extra.ID, true); err != nil {
		t.Fatal("could not retain disabled choice", err)
	}
	if _, err := s.UpdateChatLibraryMCP(chat.ID, extra.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateChatLibraryMCP(chat.ID, extra.ID, true); err == nil {
		t.Fatal("added disabled choice")
	}
	if _, err := s.UpdateChatLibraryMCP(chat.ID, third.ID, false); err != nil {
		t.Fatal("could not remove deleted choice", err)
	}
	if _, err := s.UpdateChatLibraryMCP(chat.ID, bound.ID, false); err != nil {
		t.Fatal(err)
	}
	// A separately opened store observes persisted [] and does not restore defaults.
	reopened, err := OpenStore(s.Root())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	loaded, ok := reopened.getSession(chat.ID)
	if !ok || loaded.LibraryMCPSelection == nil || loaded.LibraryMCPSelection.IDs == nil || len(loaded.LibraryMCPSelection.IDs) != 0 {
		t.Fatal(loaded)
	}
	other, err := s.CreateChat(u.ID, p.ID, chatmodel.BackendCodex)
	if err != nil || other.LibraryMCPSelection != nil {
		t.Fatal(other, err)
	}
	resources, _ = s.ChatLibrary(p.ID, other.ID, "")
	if len(resources.MCPs) != 1 {
		t.Fatal("other chat changed")
	}
}

func TestLibraryChatSkillExplicitUnboundAndNotInvocable(t *testing.T) {
	t.Parallel()
	f := newQueueFixture(t, chatmodel.BackendCodex)
	skill := saveLibrarySkill(t, f.store)
	catalog, err := f.app.permissionCatalog(t.Context(), f.chat)
	command, found := chatmodel.FindSlashCommand(catalog.Commands, "library:"+skill.ID)
	if err != nil || !found || command.PluginID != skill.ID || command.DisplayName != skill.Name {
		t.Fatal(catalog, err)
	}
	if fixtureCount(t, f.request, "skills/extraRoots/set") != 0 {
		t.Fatal("unbound catalog injected skill roots")
	}
	f.run(t, "/library:"+skill.ID+" inspect")
	f.settled(t, 1)
	f.run(t, "ordinary followup")
	f.settled(t, 2)
	if fixtureCount(t, f.request, "skills/extraRoots/set") != 1 {
		t.Fatal("one-shot skill retained or not loaded")
	}
	for _, bad := range []string{"/library:invalid", "/library:" + skill.ID + "/oops", "/library:" + chatmodel.NewID()} {
		if _, err := f.store.ChatLibrary(f.chat.ProjectID, f.chat.ID, bad); err == nil {
			t.Fatal("unavailable token fell back", bad)
		}
	}
	skill.Skill.Files[0].Content = []byte("---\nname: example-skill\ndescription: 示例描述\nuser-invocable: false\n---\nprivate-body\n")
	skill, err = f.store.SaveLibraryItem(skill)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err = f.app.permissionCatalog(t.Context(), f.chat)
	if _, found := chatmodel.FindSlashCommand(catalog.Commands, "library:"+skill.ID); err != nil || found {
		t.Fatal("model-only skill advertised", catalog, err)
	}
	if _, err := f.store.ChatLibrary(f.chat.ProjectID, f.chat.ID, "/library:"+skill.ID); err == nil {
		t.Fatal("model-only skill invocation accepted")
	}
}

func TestLibraryChatSelectionConversionIndependent(t *testing.T) {
	for _, mode := range []string{"inherit", "empty", "selected"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("CODEX_HOME", filepath.Join(root, "codex"))
			t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "claude"))
			store := testStore(t)
			user := testUser(t, store, "alice")
			project := testProject(t, store, user)
			testAgent(t, store)
			app := NewApp(store, &historyRunner{}, "", "")
			t.Cleanup(func() { _ = app.Close() })
			chat, err := store.CreateChat(user.ID, project.ID, chatmodel.BackendCodex)
			if err != nil {
				t.Fatal(err)
			}
			item := saveLibraryMCP(t, store, "extra")
			if mode != "inherit" {
				if _, err := store.UpdateChatLibraryMCP(chat.ID, item.ID, mode == "selected"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := app.runTurn(t.Context(), chat.ID, "original", nil); err != nil {
				t.Fatal(err)
			}
			source, _ := store.Get(chat.ID)
			converted, err := store.forkChat(t.Context(), source.ID, chatmodel.BackendClaude, chatmodel.CodexOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(source.LibraryMCPSelection, converted.LibraryMCPSelection) {
				t.Fatal("conversion lost selection", source.LibraryMCPSelection, converted.LibraryMCPSelection)
			}
			if _, err := store.UpdateChatLibraryMCP(source.ID, item.ID, mode != "selected"); err != nil {
				t.Fatal(err)
			}
			loaded, _ := store.Get(converted.ID)
			if !reflect.DeepEqual(source.LibraryMCPSelection, loaded.LibraryMCPSelection) {
				t.Fatal("converted selection followed source")
			}
		})
	}
}

func TestLibraryChatSelectionNativeForkIndependent(t *testing.T) {
	for _, empty := range []bool{false, true} {
		t.Run(map[bool]string{false: "selected", true: "empty"}[empty], func(t *testing.T) {
			s, a, source := nativeClaudeForkSource(t, []string{"original"})
			item := saveLibraryMCP(t, s, "extra")
			if _, err := s.UpdateChatLibraryMCP(source.ID, item.ID, !empty); err != nil {
				t.Fatal(err)
			}
			source, _ = s.Get(source.ID)
			fork, err := a.forkNativeChat(t.Context(), source, chatmodel.CodexOptions{}, source.UserID)
			if err != nil {
				t.Fatal(err)
			}
			if fork.LibraryMCPSelection == nil || !reflect.DeepEqual(fork.LibraryMCPSelection.IDs, source.LibraryMCPSelection.IDs) {
				t.Fatal("fork lost override", fork)
			}
			if _, err := s.ResetChatLibraryMCPs(source.ID); err != nil {
				t.Fatal(err)
			}
			loaded, _ := s.Get(fork.ID)
			if loaded.LibraryMCPSelection == nil {
				t.Fatal("fork selection followed original")
			}
		})
	}
}

func TestLibraryRuntimeProjectCatalogAndPublicSummary(t *testing.T) {
	t.Parallel()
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
