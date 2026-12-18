package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestNativeCommandEndpointIsAuthorizedAndDoesNotCreateTurns(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	alice, bob := testUser(t, s, "alice"), testUser(t, s, "bob")
	p := testProject(t, s, alice, bob)
	testAgent(t, s)
	chat, _ := s.CreateChat(alice.ID, p.ID, chatmodel.BackendCodex)
	runner := &fakeRunner{text: "native output"}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, "alice")
	bobCookie, bobCSRF := loginRequest(t, a, "bob")
	path := "/api/chats/" + chat.ID + "/commands"
	for _, tt := range []struct {
		command string
		code    int
	}{{"/unknown", 400}, {"/review", 400}, {"/goal", 400}, {"/plan work", 400}} {
		if w := apiRequest(a, "POST", path, `{"command":"`+tt.command+`"}`, cookie, csrf); w.Code != tt.code {
			t.Fatalf("%s: %d %s", tt.command, w.Code, w.Body.String())
		}
	}
	if w := apiRequest(a, "POST", path, `{"command":"/plan"}`, nil, ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := apiRequest(a, "POST", path, `{"command":"/plan"}`, cookie, "wrong"); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := apiRequest(a, "POST", path, `{"command":"/plan"}`, bobCookie, bobCSRF); w.Code != 404 {
		t.Fatal(w.Code)
	}
	w := apiRequest(a, "POST", path, `{"command":"/plan","model":"chosen-model","reasoning_effort":"high","permission_mode":"ask"}`, cookie, csrf)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "native output") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	saved, _ := s.Get(chat.ID)
	if len(saved.Turns) != 0 || saved.NativeSessionID != "native-session-123" || saved.Model != "chosen-model" || saved.ReasoningEffort != "high" || saved.UpdatedAt != chat.UpdatedAt {
		t.Fatalf("control changed history or lost settings: %#v", saved)
	}
	if len(runner.requests) != 1 || runner.requests[0].Prompt != "/plan" {
		t.Fatal(runner.requests)
	}
	if _, err := s.BeginTurn(chat.ID, "running"); err != nil {
		t.Fatal(err)
	}
	if w := apiRequest(a, "POST", path, `{"command":"/plan"}`, cookie, csrf); w.Code != 409 {
		t.Fatal(w.Code)
	}
}

func TestCodexFirstMessageReusesThreadAndMCPAfterNativePlanCommand(t *testing.T) {
	localSessionHomes(t)
	s := testStore(t)
	u := testUser(t, s, "alice")
	fixture := newAgentFixture(t, chatmodel.BackendCodex)
	p, err := s.SaveProject(Project{Name: "Example", Path: fixture.WorkingDirectory, Members: []string{u.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.saveAgent(AgentInfo{Backend: chatmodel.BackendCodex, Enabled: true, Installed: true, Executable: fixture.Binary, Catalog: fixtureCatalog()}); err != nil {
		t.Fatal(err)
	}
	runner := newTestRunner(t)
	runner.ConfigureBinaries(agentBinaries(mustAgents(t, s)))
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	chat, err := s.CreateChat(u.ID, p.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	cookie, csrf := loginRequest(t, a, "alice")
	path := "/api/chats/" + chat.ID
	if w := apiRequest(a, "POST", path+"/commands", `{"command":"/plan"}`, cookie, csrf); w.Code != 200 {
		t.Fatalf("plan command: %d %s", w.Code, w.Body.String())
	}
	if w := apiRequest(a, "POST", path+"/messages", `{"message":"Plan the test changes"}`, cookie, csrf); w.Code != 202 {
		t.Fatalf("first message: %d %s", w.Code, w.Body.String())
	}
	a.turns.Wait()
	turn, ok := s.runtimeTurn(chat.ID)
	if !ok || turn.Status != chatmodel.StatusCompleted {
		t.Fatalf("first message did not finish: %+v", turn)
	}
	var threadID string
	var threadStarts, turnStarts, resumes int
	var planConfigured bool
	for _, entry := range fixtureLog(t, fixture) {
		value, _ := entry["value"].(map[string]any)
		params, _ := value["params"].(map[string]any)
		switch entry["method"] {
		case "thread/start":
			threadStarts++
			config, _ := params["config"].(map[string]any)
			if url, _ := config["mcp_servers.spool.url"].(string); !strings.HasPrefix(url, "http://127.0.0.1:") {
				t.Fatal("native thread did not start with Spool MCP")
			}
		case "thread/resume":
			resumes++
		case "thread/settings/update":
			if mode, _ := params["collaborationMode"].(map[string]any); mode["mode"] == "plan" {
				threadID, _ = params["threadId"].(string)
				planConfigured = true
			}
		case "turn/start":
			turnStarts++
			if !planConfigured || threadID == "" || params["threadId"] != threadID {
				t.Fatal("first message did not start in the planned native thread")
			}
		}
	}
	if threadStarts != 1 || turnStarts != 1 || resumes != 0 {
		t.Fatalf("unexpected protocol calls: thread/start=%d turn/start=%d thread/resume=%d", threadStarts, turnStarts, resumes)
	}
}

func TestNativeCommandBlocksTurnsAndShutdownCancelsCommand(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := testUser(t, s, "alice")
	p := testProject(t, s, u)
	testAgent(t, s)
	chat, _ := s.CreateChat(u.ID, p.ID, chatmodel.BackendCodex)
	runner := &gatedRunner{started: make(chan struct{}), release: make(chan struct{})}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, "alice")
	path := "/api/chats/" + chat.ID
	finished := make(chan int, 1)
	go func() {
		finished <- apiRequest(a, "POST", path+"/commands", `{"command":"/plan"}`, cookie, csrf).Code
	}()
	select {
	case <-runner.started:
	case <-time.After(5 * time.Second):
		t.Fatal("command did not start")
	}
	for _, endpoint := range []string{"commands", "messages", "goal"} {
		payload := map[string]string{"commands": `{"command":"/plan"}`, "messages": `{"message":"work"}`, "goal": `{"action":"clear"}`}[endpoint]
		if w := apiRequest(a, "POST", path+"/"+endpoint, payload, cookie, csrf); w.Code != 409 {
			t.Fatalf("overlapping %s: %d %s", endpoint, w.Code, w.Body.String())
		}
	}
	closed := make(chan error, 1)
	go func() { closed <- a.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not cancel command")
	}
	if code := <-finished; code != 409 {
		t.Fatal(code)
	}
	saved, _ := s.Get(chat.ID)
	if len(saved.Turns) != 0 {
		t.Fatal("command created a conversation turn")
	}
}

func TestBusyChatRejectsUnavailableAndClientSlashCommands(t *testing.T) {
	t.Parallel()
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude} {
		t.Run(string(backend), func(t *testing.T) {
			f := newQueueFixture(t, backend)
			writeQueuedNativeSkills(t, f, map[string]any{"name": "disabled", "path": filepath.Join(f.request.WorkingDirectory, "disabled", "SKILL.md"), "enabled": false})
			disabled := saveLibrarySkill(t, f.store)
			disabled.Enabled = false
			if _, err := f.store.SaveLibraryItem(disabled); err != nil {
				t.Fatal(err)
			}
			modelOnly := diskSkillEntry("model-only", "private-body")
			modelOnly.Skill.Files[0].Content = []byte("---\nname: model-only\ndescription: Model-only Skill\nuser-invocable: false\n---\nprivate-body\n")
			modelOnly, err := f.store.SaveLibraryItem(modelOnly)
			if err != nil {
				t.Fatal(err)
			}
			mcp := saveLibraryMCP(t, f.store, "not-a-skill")
			f.run(t, "steer-wait")
			for _, prompt := range []string{
				"/mcps", "/clear", "/rename title", "/unknown", "/tidy", "/skill:missing:abc", "/disabled",
				"/library:invalid", "/library:" + disabled.ID + "/oops", "/library:" + chatmodel.NewID(),
				"/library:" + disabled.ID, "/library:" + modelOnly.ID, "/library:" + mcp.ID,
			} {
				for _, delivery := range []string{"queue", "steer"} {
					f.post(t, "messages", map[string]string{"message": prompt, "delivery": delivery}, 409)
				}
				if queued, err := f.app.queueWhileRunning(f.chat, messageInput{Message: prompt}, chatmodel.CodexOptions{}, false); !queued || err == nil {
					t.Fatalf("internal queue accepted unavailable command %q: queued=%v err=%v", prompt, queued, err)
				}
				// 内部恢复的队列项也不能绕过斜杠命令保护。
				f.app.restoreQueued(f.chat.ID, &queuedMessage{id: "protected-command", input: messageInput{Message: prompt}})
				f.post(t, "queue", map[string]string{"id": "protected-command", "action": "steer"}, 409)
				entry := f.app.takeQueued(f.chat.ID, "protected-command")
				if entry == nil || entry.input.Message != prompt {
					t.Fatal("failed queue action lost the protected command")
				}
			}
			file := uploadedAttachment{Attachment: chatmodel.Attachment{Name: "note.txt", MediaType: "text/plain"}, Data: []byte("test")}
			if w := uploadRequest(t, f.app, f.chat.ID, f.cookie, f.csrf, map[string]string{"message": "/goal objective", "delivery": "queue"}, file); w.Code != 400 {
				t.Fatalf("goal attachment protection: %d %s", w.Code, w.Body.String())
			}
			if _, err := f.app.queueWhileRunning(f.chat, messageInput{Message: "/goal objective", files: []uploadedAttachment{file}}, chatmodel.CodexOptions{}, false); err == nil {
				t.Fatal("internal queue bypassed goal attachment validation")
			}
			if len(f.snapshot().Queued) != 0 {
				t.Fatal("unavailable slash commands entered the queue")
			}
			assertOnlyInitialNativeTurn(t, f)
		})
	}
}

type queuedSkillCatalogRunner struct {
	*fakeRunner
	commands []chatmodel.SlashCommand
}

func (r *queuedSkillCatalogRunner) PermissionModes(ctx context.Context, backend chatmodel.Backend, directory string) (chatmodel.PermissionCatalog, error) {
	catalog, err := r.fakeRunner.PermissionModes(ctx, backend, directory)
	catalog.Commands = r.commands
	return catalog, err
}

func TestQueuedCommandClassificationUsesCatalogKindsAndAliases(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := testUser(t, s, "alice")
	p := testProject(t, s, u)
	testAgent(t, s)
	chat, _ := s.CreateChat(u.ID, p.ID, chatmodel.BackendCodex)
	forgedLibrary := "library:" + chatmodel.NewID()
	runner := &queuedSkillCatalogRunner{fakeRunner: &fakeRunner{}, commands: []chatmodel.SlashCommand{
		{Name: "repo:check", Kind: "skill", Aliases: []string{"check", "review"}},
		{Name: "review", Kind: "control"},
		{Name: "simplify", Kind: "prompt", Aliases: []string{"tidy"}},
		{Name: "mcps", Kind: "client"},
		{Name: "clear", Kind: "client"},
		{Name: "plan", Kind: "control", Aliases: []string{"think"}},
		{Name: "untyped"},
		{Name: forgedLibrary, Kind: "skill"},
	}}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	for _, test := range []struct {
		prompt string
		want   bool
	}{
		{"/repo:check verify", true}, {"/check verify", true}, {"/review main", true},
		{"/simplify", true}, {"/tidy", true}, {"/think task", true}, {"/plan", true},
		{"/mcps", false}, {"/clear", false}, {"/untyped", false},
		{"/skill:guessed:123", false}, {"/" + forgedLibrary, false},
	} {
		_, err := a.queuedSlashCommand(t.Context(), chat, test.prompt)
		if got := err == nil; got != test.want {
			t.Fatalf("%q: available=%v, want %v", test.prompt, got, test.want)
		}
	}
}

func TestQueuedMCPCommandClassificationUsesRealCatalogKind(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := testUser(t, s, "alice")
	p := testProject(t, s, u)
	testAgent(t, s)
	chat, _ := s.CreateChat(u.ID, p.ID, chatmodel.BackendCodex)
	runner := &queuedSkillCatalogRunner{fakeRunner: &fakeRunner{}}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	for _, kind := range []string{"", "client", "skill", "prompt", "control"} {
		t.Run(kind, func(t *testing.T) {
			runner.commands = nil
			if kind != "" {
				runner.commands = []chatmodel.SlashCommand{{Name: "mcps", Kind: kind, Aliases: []string{"native-mcps"}}}
			}
			for _, prompt := range []string{"/mcps", "/mcps inspect", "/native-mcps inspect"} {
				command, err := a.queuedSlashCommand(t.Context(), chat, prompt)
				want := kind == "skill" || kind == "prompt" || kind == "control"
				if (err == nil) != want || want && (command.Name != "mcps" || command.Kind != kind) {
					t.Fatalf("%q kind=%q: command=%+v err=%v", prompt, kind, command, err)
				}
			}
		})
	}
}

func TestBusyChatSkillDeliveryKeepsAuthorizationAndAttachmentProtection(t *testing.T) {
	t.Parallel()
	f := newQueueFixture(t, chatmodel.BackendCodex)
	writeQueuedNativeSkills(t, f, map[string]any{"name": "inspect", "path": filepath.Join(f.request.WorkingDirectory, "inspect", "SKILL.md"), "enabled": true})
	f.run(t, "steer-wait")
	testUser(t, f.store, "bob")
	otherCookie, otherCSRF := loginRequest(t, f.app, "bob")
	path := "/api/chats/" + f.chat.ID
	payload := `{"message":"/inspect verify","delivery":"queue"}`
	for _, request := range []struct {
		cookie *http.Cookie
		csrf   string
		code   int
	}{{nil, "", 401}, {f.cookie, "wrong", 403}, {otherCookie, otherCSRF, 404}} {
		if w := apiRequest(f.app, "POST", path+"/messages", payload, request.cookie, request.csrf); w.Code != request.code {
			t.Fatalf("Skill admission bypassed auth: %d %s", w.Code, w.Body.String())
		}
	}
	for _, field := range []string{`"kind":"skill"`, `"library":{"skills":[]}`, `"available":true`} {
		if w := apiRequest(f.app, "POST", path+"/messages", `{"message":"/unknown","delivery":"queue",`+field+`}`, f.cookie, f.csrf); w.Code != 400 {
			t.Fatalf("client-supplied Skill authorization was accepted: %d %s", w.Code, w.Body.String())
		}
	}
	file := uploadedAttachment{Attachment: chatmodel.Attachment{Name: "note.txt", MediaType: "text/plain"}, Data: []byte("test")}
	for _, delivery := range []string{"queue", "steer"} {
		if w := uploadRequest(t, f.app, f.chat.ID, f.cookie, f.csrf, map[string]string{"message": "/inspect verify", "delivery": delivery}, file); w.Code != 409 {
			t.Fatalf("Skill attachment protection: %d %s", w.Code, w.Body.String())
		}
	}
	queued := f.post(t, "messages", map[string]string{"message": "/inspect verify", "delivery": "queue"}, 202)
	if len(queued.Queued) != 1 {
		t.Fatal("authorized Skill did not queue")
	}
	if w := apiRequest(f.app, "POST", path+"/queue", `{"id":"`+queued.Queued[0].ID+`","action":"steer"}`, otherCookie, otherCSRF); w.Code != 404 {
		t.Fatalf("queued Skill bypassed chat control authorization: %d", w.Code)
	}
	if len(f.snapshot().Queued) != 1 {
		t.Fatal("unauthorized queue action removed the Skill")
	}
	assertOnlyInitialNativeTurn(t, f)
}

func TestBusyChatSkillCatalogFailureFailsClosed(t *testing.T) {
	t.Parallel()
	f := newQueueFixture(t, chatmodel.BackendCodex)
	writeQueuedNativeSkills(t, f, map[string]any{"name": "inspect", "path": filepath.Join(f.request.WorkingDirectory, "inspect", "SKILL.md"), "enabled": true})
	skill := saveLibrarySkill(t, f.store)
	f.run(t, "steer-wait")
	if err := os.WriteFile(filepath.Join(f.request.WorkingDirectory, "fixture-config-error"), []byte("private-discovery-diagnostic"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, prompt := range []string{"/inspect work", "/library:" + skill.ID + " work"} {
		for _, delivery := range []string{"queue", "steer"} {
			f.post(t, "messages", map[string]string{"message": prompt, "delivery": delivery}, 409)
		}
		f.app.restoreQueued(f.chat.ID, &queuedMessage{id: "unavailable", input: messageInput{Message: prompt}})
		f.post(t, "queue", map[string]string{"id": "unavailable", "action": "steer"}, 409)
		if entry := f.app.takeQueued(f.chat.ID, "unavailable"); entry == nil || entry.input.Message != prompt {
			t.Fatal("catalog failure lost a queued Skill")
		}
	}
	assertOnlyInitialNativeTurn(t, f)
}

func TestNativeForkCreatesIndependentSessionWithoutInference(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u, other := testUser(t, s, "alice"), testUser(t, s, "bob")
	p := testProject(t, s, u, other)
	fixture := newAgentFixture(t, chatmodel.BackendCodex)
	if err := s.saveAgent(AgentInfo{Backend: chatmodel.BackendCodex, Enabled: true, Installed: true, Executable: fixture.Binary}); err != nil {
		t.Fatal(err)
	}
	runner := newTestRunner(t)
	runner.ConfigureBinaries(agentBinaries(mustAgents(t, s)))
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	chat, _ := s.CreateChat(u.ID, p.ID, chatmodel.BackendCodex)
	if err := s.SetNativeSession(chat.ID, "native-session-123"); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := loginRequest(t, a, "alice")
	bobCookie, bobCSRF := loginRequest(t, a, "bob")
	path, payload := "/api/chats/"+chat.ID+"/fork", `{"backend":"codex","model":"other-model"}`
	if w := apiRequest(a, "POST", path, payload, bobCookie, bobCSRF); w.Code != 404 {
		t.Fatal(w.Code)
	}
	w := apiRequest(a, "POST", path, payload, cookie, csrf)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	var created chatmodel.Session
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	fork, ok := s.Get(created.ID)
	if !ok || fork.ID == chat.ID || fork.NativeSessionID == "" || fork.NativeSessionID == "native-session-123" || fork.Model != "other-model" || fork.ProjectID != p.ID || len(fork.Turns) != 0 {
		t.Fatalf("invalid fork: %#v", fork)
	}
	source, _ := s.Get(chat.ID)
	if source.NativeSessionID != "native-session-123" || source.Model != chat.Model || source.UpdatedAt != chat.UpdatedAt {
		t.Fatal("fork modified source")
	}
	if fixtureCount(t, fixture, "thread/fork") != 1 || fixtureCount(t, fixture, "turn/start") != 0 {
		t.Fatal("fork started inference")
	}
}

func TestNativeCommandModelAndPlanSettingsPersist(t *testing.T) {
	t.Parallel()
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude} {
		t.Run(string(backend), func(t *testing.T) {
			s := testStore(t)
			u := testUser(t, s, "alice")
			p := testProject(t, s, u)
			fixture := newAgentFixture(t, backend)
			if err := s.saveAgent(AgentInfo{Backend: backend, Enabled: true, Installed: true, Executable: fixture.Binary}); err != nil {
				t.Fatal(err)
			}
			// The fixture launcher changes into its private project before running.
			runner := newTestRunner(t)
			runner.ConfigureBinaries(agentBinaries(mustAgents(t, s)))
			a := NewApp(s, runner, "", "")
			t.Cleanup(func() { _ = a.Close() })
			chat, _ := s.CreateChat(u.ID, p.ID, backend)
			cookie, csrf := loginRequest(t, a, "alice")
			path := "/api/chats/" + chat.ID + "/commands"
			command := `{"command":"/plan","model":"other-model"}`
			if backend == chatmodel.BackendClaude {
				command = `{"command":"/model other-model"}`
			}
			if w := apiRequest(a, "POST", path, command, cookie, csrf); w.Code != 200 {
				t.Fatalf("model: %d %s", w.Code, w.Body.String())
			}
			saved, _ := s.Get(chat.ID)
			if saved.Model != "other-model" || len(saved.Turns) != 0 {
				t.Fatal(saved)
			}
			if w := apiRequest(a, "POST", path, `{"command":"/plan"}`, cookie, csrf); w.Code != 200 {
				t.Fatalf("plan: %d %s", w.Code, w.Body.String())
			}
			saved, _ = s.Get(chat.ID)
			if backend == chatmodel.BackendClaude && saved.PermissionMode != "plan" {
				t.Fatal(saved.PermissionMode)
			}
			if fixtureCount(t, fixture, "turn/start") != 0 {
				t.Fatal("control started inference")
			}
		})
	}
}

func mustAgents(t *testing.T, s *Store) []AgentInfo {
	t.Helper()
	agents, err := s.Agents()
	if err != nil {
		t.Fatal(err)
	}
	return agents
}
