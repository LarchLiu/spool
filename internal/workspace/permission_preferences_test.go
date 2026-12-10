package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type preferencePermissionRunner struct {
	fakeRunner
	unavailable string
	fail        bool
	probes      int
}

func TestFullAccessPreferencePersistsAndUnavailablePolicyBlocksSavingAndSending(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := testUser(t, s, "alice")
	p := testProject(t, s, u)
	testAgent(t, s)
	chat, _ := s.CreateChat(u.ID, p.ID, chatmodel.BackendCodex)
	runner := &preferencePermissionRunner{}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, u.Username)
	path := "/api/permissions?project_id=" + p.ID + "&backend=codex"
	w := apiRequest(a, "POST", path, `{"mode":"fullAccess"}`, cookie, csrf)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, suffix := range []string{"", "&chat_id=" + chat.ID} {
		w = apiRequest(a, "GET", path+suffix, "", cookie, csrf)
		var catalog chatmodel.PermissionCatalog
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &catalog) != nil || catalog.Current != "fullAccess" || catalog.Policy != "never" || catalog.Sandbox != "danger-full-access" {
			t.Fatalf("full access was not saved or described correctly: %d %s", w.Code, w.Body.String())
		}
	}
	w = apiRequest(a, "POST", "/api/chats/"+chat.ID+"/messages", `{"message":"Explicit full access","permission_mode":"fullAccess"}`, cookie, csrf)
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	saved := waitChat(t, s, chat.ID)
	runner.mu.Lock()
	ranWithFullAccess := len(runner.requests) == 1 && runner.requests[0].PermissionMode == "fullAccess"
	runner.mu.Unlock()
	if !ranWithFullAccess || saved.PermissionMode != "fullAccess" {
		t.Fatal("full access did not reach the runner and saved chat")
	}
	runner.unavailable = "fullAccess"
	for _, target := range []struct{ path, body string }{
		{path, `{"mode":"fullAccess"}`},
		{"/api/chats/" + chat.ID + "/messages", `{"message":"Blocked","permission_mode":"fullAccess"}`},
	} {
		if w := apiRequest(a, "POST", target.path, target.body, cookie, csrf); w.Code != 400 {
			t.Fatal("unavailable full access was accepted", w.Code, w.Body.String())
		}
	}
	w = apiRequest(a, "POST", path, `{"mode":"ask"}`, cookie, csrf)
	var restored chatmodel.PermissionCatalog
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &restored) != nil || restored.Current != "ask" || restored.Sandbox != "workspace-write" || restored.Policy != "on-request" {
		t.Fatal("switching back did not restore sandbox metadata", w.Code, w.Body.String())
	}
}

func (r *preferencePermissionRunner) PermissionModes(ctx context.Context, backend chatmodel.Backend, directory string) (chatmodel.PermissionCatalog, error) {
	r.probes++
	if r.fail {
		return chatmodel.PermissionCatalog{}, errors.New("discovery failed")
	}
	catalog, err := r.fakeRunner.PermissionModes(ctx, backend, directory)
	for i := range catalog.Modes {
		if catalog.Modes[i].ID == r.unavailable {
			catalog.Modes[i].Available = false
		}
	}
	return catalog, err
}

func TestProjectPermissionChoiceAppliesAcrossChatsUsersAndRestarts(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	alice, bob := testUser(t, s, "alice"), testUser(t, s, "bob")
	p, other := testProject(t, s, alice, bob), testProject(t, s, alice)
	testAgent(t, s)
	if err := s.saveAgent(AgentInfo{Backend: chatmodel.BackendClaude, Enabled: true, Installed: true, Catalog: fixtureCatalog()}); err != nil {
		t.Fatal(err)
	}
	old, _ := s.CreateChat(alice.ID, p.ID, chatmodel.BackendCodex)
	turn, err := s.BeginTurn(old.ID, "Original mode")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTurn(old.ID, turn.ID, agent.AgentResult{Text: "Done"}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	runner := &preferencePermissionRunner{}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, alice.Username)
	bc, bs := loginRequest(t, a, bob.Username)
	path := "/api/permissions?project_id=" + p.ID + "&backend=codex"
	read := func(path string, cookie *http.Cookie, csrf, want string) {
		t.Helper()
		w := apiRequest(a, "GET", path, "", cookie, csrf)
		var catalog chatmodel.PermissionCatalog
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &catalog) != nil || catalog.Current != want {
			t.Fatalf("catalog: want %s: %d %s", want, w.Code, w.Body.String())
		}
	}
	read(path, cookie, csrf, "ask")
	// A menu choice is persisted before sending any message, including from an old chat.
	w := apiRequest(a, "POST", path+"&chat_id="+old.ID, `{"mode":"auto"}`, cookie, csrf)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	newChat, _ := s.CreateChat(alice.ID, p.ID, chatmodel.BackendCodex)
	for _, suffix := range []string{"", "&chat_id=" + old.ID, "&chat_id=" + newChat.ID} {
		read(path+suffix, cookie, csrf, "auto")
	}
	read(path, bc, bs, "auto")
	read("/api/permissions?project_id="+other.ID+"&backend=codex", cookie, csrf, "ask")
	read("/api/permissions?project_id="+p.ID+"&backend=claude", cookie, csrf, "acceptEdits")
	if w := apiRequest(a, "POST", "/api/permissions?project_id="+p.ID+"&backend=claude", `{"mode":"plan"}`, cookie, csrf); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	read(path, cookie, csrf, "auto")
	read("/api/permissions?project_id="+p.ID+"&backend=claude", cookie, csrf, "plan")
	// Sending an older chat's explicit mode must not replace the latest menu choice.
	if w := apiRequest(a, "POST", "/api/chats/"+old.ID+"/messages", `{"message":"Continue","permission_mode":"ask"}`, cookie, csrf); w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	waitChat(t, s, old.ID)
	read(path+"&chat_id="+old.ID, cookie, csrf, "auto")
	if w := apiRequest(a, "POST", path, `{"mode":"ask"}`, bc, bs); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	read(path+"&chat_id="+newChat.ID, cookie, csrf, "ask")
	reopened, err := OpenStore(s.Root())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	for backend, want := range map[chatmodel.Backend]string{chatmodel.BackendCodex: "ask", chatmodel.BackendClaude: "plan"} {
		mode, err := reopened.projectPermissionMode(p.ID, backend)
		if err != nil || mode != want {
			t.Fatalf("persisted %s: %q %v", backend, mode, err)
		}
	}
}

func TestNativePermissionTransitionsPreserveProjectDefaults(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		preference    string
		requested     string
		reported      string
		newPreference string
	}{
		{name: "unset_default_enters_plan", requested: "acceptEdits", reported: "plan"},
		{name: "accept_edits_enters_plan", preference: "acceptEdits", requested: "acceptEdits", reported: "plan"},
		{name: "manual_enters_plan", preference: "manual", requested: "manual", reported: "plan"},
		{name: "explicit_plan_exits_plan", preference: "plan", requested: "plan", reported: "acceptEdits"},
		{name: "user_changes_default_during_turn", preference: "acceptEdits", requested: "acceptEdits", reported: "plan", newPreference: "manual"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := testStore(t)
			u := testUser(t, s, "alice")
			p := testProject(t, s, u)
			if err := s.saveAgent(AgentInfo{Backend: chatmodel.BackendClaude, Enabled: true, Installed: true, Catalog: fixtureCatalog()}); err != nil {
				t.Fatal(err)
			}
			a := NewApp(s, &fakeRunner{}, "", "")
			t.Cleanup(func() { _ = a.Close() })
			cookie, csrf := loginRequest(t, a, u.Username)
			path := "/api/permissions?project_id=" + p.ID + "&backend=claude"
			choose := func(mode string) {
				t.Helper()
				if w := apiRequest(a, "POST", path, `{"mode":"`+mode+`"}`, cookie, csrf); w.Code != 200 {
					t.Fatal(w.Code, w.Body.String())
				}
			}
			if tc.preference != "" {
				choose(tc.preference)
			}
			chat, err := s.CreateChat(u.ID, p.ID, chatmodel.BackendClaude)
			if err != nil {
				t.Fatal(err)
			}
			turn, err := s.beginTurnWithInput(chat.ID, "Native permission transition", chatmodel.BackendClaude, tc.requested, nil)
			if err != nil {
				t.Fatal(err)
			}
			wantPreference := tc.preference
			if tc.newPreference != "" {
				choose(tc.newPreference)
				wantPreference = tc.newPreference
			}
			if err := s.FinishTurn(chat.ID, turn.ID, agent.AgentResult{PermissionMode: tc.reported}, nil, chatmodel.StatusCompleted); err != nil {
				t.Fatal(err)
			}
			if mode, err := s.projectPermissionMode(p.ID, chatmodel.BackendClaude); err != nil || mode != wantPreference {
				t.Fatalf("project preference: want %q, got %q (%v)", wantPreference, mode, err)
			}
			saved, ok := s.Get(chat.ID)
			if !ok || saved.PermissionMode != tc.reported {
				t.Fatalf("chat mode: want %q, got %q", tc.reported, saved.PermissionMode)
			}
			// 临时模式仍属于当前会话，省略权限的后续消息继续沿用它。
			next, err := s.beginTurnWithInput(chat.ID, "Continue this chat", chatmodel.BackendClaude, "", nil)
			if err != nil || next.PermissionMode != tc.reported {
				t.Fatalf("continued chat mode: want %q, got %q (%v)", tc.reported, next.PermissionMode, err)
			}
			if err := s.FinishTurn(chat.ID, next.ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
				t.Fatal(err)
			}
			newChat, err := s.CreateChat(u.ID, p.ID, chatmodel.BackendClaude)
			if err != nil {
				t.Fatal(err)
			}
			wantDefault := wantPreference
			if wantDefault == "" {
				wantDefault = chatmodel.DefaultPermissionMode(chatmodel.BackendClaude)
			}
			// 各客户端的新聊天都通过该接口获取项目默认权限。
			w := apiRequest(a, "GET", path+"&chat_id="+newChat.ID, "", cookie, csrf)
			var catalog chatmodel.PermissionCatalog
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &catalog) != nil || catalog.Current != wantDefault || catalog.Default != wantDefault {
				t.Fatalf("new chat default: want %q: %d %s", wantDefault, w.Code, w.Body.String())
			}
		})
	}
}

func TestProjectPermissionChoicePreservesDiscoveryAndAccessChecks(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	alice, bob := testUser(t, s, "alice"), testUser(t, s, "bob")
	p, private := testProject(t, s, alice, bob), testProject(t, s, alice)
	testAgent(t, s)
	chat, _ := s.CreateChat(alice.ID, p.ID, chatmodel.BackendCodex)
	runner := &preferencePermissionRunner{}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, alice.Username)
	bc, bs := loginRequest(t, a, bob.Username)
	path := "/api/permissions?project_id=" + p.ID + "&backend=codex"
	for _, request := range []struct {
		path, body string
		cookie     *http.Cookie
		csrf       string
		status     int
	}{
		{path, `{"mode":"auto"}`, cookie, "bad", 403},
		{path, `{"mode":"auto"}`, nil, "", 401},
		{path, `{"mode":"bypassPermissions"}`, cookie, csrf, 400},
		{path, `{"mode":""}`, cookie, csrf, 400},
		{path, `{"mode":"auto","project_id":"other"}`, cookie, csrf, 400},
		{path + "&chat_id=" + chat.ID, `{"mode":"auto"}`, bc, bs, 404},
		{"/api/permissions?project_id=" + private.ID + "&backend=codex", `{"mode":"auto"}`, bc, bs, 404},
	} {
		if w := apiRequest(a, "POST", request.path, request.body, request.cookie, request.csrf); w.Code != request.status {
			t.Fatalf("invalid save: want %d: %d %s", request.status, w.Code, w.Body.String())
		}
	}
	p.MemberOwnAccess = map[string]string{bob.ID: "read-only"}
	if _, err := s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	if w := apiRequest(a, "POST", path, `{"mode":"auto"}`, bc, bs); w.Code != 404 {
		t.Fatal("read-only user changed preference", w.Code, w.Body.String())
	}
	if mode, _ := s.projectPermissionMode(p.ID, chatmodel.BackendCodex); mode != "" {
		t.Fatal("rejected save created a preference")
	}
	if w := apiRequest(a, "POST", path, `{"mode":"auto"}`, cookie, csrf); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	runner.unavailable = "auto"
	before := runner.probes
	w := apiRequest(a, "GET", path, "", cookie, csrf)
	var catalog chatmodel.PermissionCatalog
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &catalog) != nil || catalog.Current != "auto" || catalog.Default != "auto" || catalog.Validate("auto") == nil || runner.probes != before+1 {
		t.Fatalf("saved mode bypassed discovery: %d %s", w.Code, w.Body.String())
	}
	for _, target := range []struct{ path, body string }{
		{path, `{"mode":"auto"}`},
		{"/api/chats/" + chat.ID + "/messages", `{"message":"Blocked","permission_mode":"auto"}`},
	} {
		if w := apiRequest(a, "POST", target.path, target.body, cookie, csrf); w.Code != 400 {
			t.Fatal("unavailable mode accepted", w.Code, w.Body.String())
		}
	}
	runner.fail = true
	for _, method := range []string{"GET", "POST"} {
		if w := apiRequest(a, method, path, `{"mode":"ask"}`, cookie, csrf); w.Code != 503 {
			t.Fatal("saved mode bypassed discovery failure", w.Code, w.Body.String())
		}
	}
	if mode, _ := s.projectPermissionMode(p.ID, chatmodel.BackendCodex); mode != "auto" {
		t.Fatal("failed save replaced preference")
	}
	if len(runner.requests) != 0 {
		t.Fatal("choosing permissions or rejected messages invoked the agent")
	}
}
