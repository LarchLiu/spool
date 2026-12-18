package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// 使用真实安装包和 Spool HTTP 路由，验证客户端实际收到的命令目录。
func TestDSHInstalledCommandsHTTP(t *testing.T) {
	binary := os.Getenv("SPOOL_DSH_TEST_BIN")
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for an isolated installed HTTP check")
	}
	root := t.TempDir()
	for _, name := range []string{"home", "dsh", "xdg"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("USERPROFILE", filepath.Join(root, "home"))
	t.Setenv("DSH_HOME", filepath.Join(root, "dsh"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "xdg"))
	for _, key := range []string{"DEEPSEEK_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "DEEPSEEK_AUTH_TOKEN"} {
		t.Setenv(key, "")
	}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("命令 HTTP 检查不得调用模型")
		http.Error(w, "model calls are disabled", http.StatusForbidden)
	}))
	defer provider.Close()
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	runner := agent.NewRunner(nil, nil)
	runner.ConfigureDSH(binary, "")
	app := NewApp(s, runner, "", "")
	defer func() {
		if err := app.Close(); err != nil {
			t.Error("关闭测试服务失败", err)
		}
	}()
	cookie, csrf := loginRequest(t, app, "dsh-owner")
	server := httptest.NewServer(app)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	request := func(method, path, body string, result any) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1")
		response, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			var failure map[string]any
			_ = json.NewDecoder(response.Body).Decode(&failure)
			t.Fatalf("%s %s: status=%d response=%v", method, path, response.StatusCode, failure)
		}
		if err := json.NewDecoder(response.Body).Decode(result); err != nil {
			t.Fatal(err)
		}
	}
	path := "/api/permissions?project_id=" + chat.ProjectID + "&backend=deepseek-harness&chat_id=" + chat.ID
	var catalog struct {
		Commands      []chatmodel.SlashCommand `json:"commands"`
		CommandsReady *bool                    `json:"commands_ready"`
	}
	request("GET", path, "", &catalog)
	if catalog.CommandsReady == nil || *catalog.CommandsReady || len(catalog.Commands) != 0 {
		t.Fatal("未准备的真实会话不能发布可执行命令")
	}
	var state chatmodel.AgentState
	request("POST", "/api/chats/"+chat.ID+"/agent", `{}`, &state)
	if !state.Connected || state.Status != "ready" {
		t.Fatal("真实会话未准备就绪", state.Status)
	}
	var connected chatmodel.Session
	request("GET", "/api/chats/"+chat.ID, "", &connected)
	if connected.NativeHistory == nil || connected.NativeHistory.SourceID == "" {
		t.Fatal("客户端缺少原生来源身份")
	}
	request("GET", path, "", &catalog)
	found := false
	for _, command := range catalog.Commands {
		found = found || command.Name == "plan" && command.Kind == "control" && command.Scope == "native" && command.Builtin && command.ArgumentHint == "[off]"
	}
	if catalog.CommandsReady == nil || !*catalog.CommandsReady || !found {
		t.Fatal("真实 HTTP 目录未发布可供客户端展示的 /plan")
	}
	t.Log("真实 /permissions 已返回 ready=true、/plan [off]、native control")
	for _, line := range []string{"/plan", "/plan off"} {
		body, err := json.Marshal(map[string]string{"command": line})
		if err != nil {
			t.Fatal(err)
		}
		var result struct {
			Message   string `json:"message"`
			CommandID string `json:"command_id"`
		}
		request("POST", "/api/chats/"+chat.ID+"/commands", string(body), &result)
		if result.Message == "" || result.CommandID == "" {
			t.Fatal("真实控制缺少执行结果或原生身份")
		}
		t.Logf("真实 HTTP %s: %s", line, result.Message)
	}
	request("GET", "/api/chats/"+chat.ID, "", &connected)
	var actors int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM turn_actors WHERE session_id=?`, chat.ID).Scan(&actors); err != nil || actors != 0 || len(connected.Turns) != 0 {
		t.Fatal("原生控制不应创建模型回合", actors, err)
	}
}

type workspaceDSHCommandRunner struct {
	workspaceDSHSessionsRunner
	commandMu     sync.Mutex
	catalogReads  int
	commands      []string
	validations   []string
	prompts       []string
	catalogErr    error
	commandsReady bool
	afterCommand  func()
}

func (r *workspaceDSHCommandRunner) DSHCommands(ctx context.Context, q agent.AgentRequest) ([]chatmodel.SlashCommand, bool, error) {
	if err := q.BeforeTranscript(ctx); err != nil {
		return nil, false, err
	}
	r.commandMu.Lock()
	defer r.commandMu.Unlock()
	r.catalogReads++
	return []chatmodel.SlashCommand{{Name: "plan", Description: "Plan", Kind: "control", Builtin: true}, {Name: "summarize", Description: "Native summary", Kind: "skill", Scope: "native"}}, r.commandsReady, r.catalogErr
}

func (r *workspaceDSHCommandRunner) DSHCommand(ctx context.Context, q agent.AgentRequest, command string) (agent.DSHCommandResult, error) {
	if err := q.BeforeTranscript(ctx); err != nil {
		return agent.DSHCommandResult{}, err
	}
	if command != "/plan" && command != "/plan off" {
		return agent.DSHCommandResult{}, errors.New("unsupported command")
	}
	if q.MCP != nil || q.Prompt != "" || len(q.Library.Skills) != 0 || len(q.Library.MCPs) != 0 {
		return agent.DSHCommandResult{}, errors.New("unexpected injected configuration")
	}
	r.commandMu.Lock()
	r.commands = append(r.commands, command)
	after := r.afterCommand
	r.commandMu.Unlock()
	if after != nil {
		after()
	}
	return agent.DSHCommandResult{Text: "Native plan mode changed", CommandID: "native-command:1"}, nil
}

func (r *workspaceDSHCommandRunner) DSHValidateSkill(ctx context.Context, q agent.AgentRequest, prompt string) error {
	if err := q.BeforeTranscript(ctx); err != nil {
		return err
	}
	slash := chatmodel.ParseSlashCommand(prompt)
	if slash == nil || slash.Name != "summarize" {
		return errors.New("not a user-invocable native skill")
	}
	r.commandMu.Lock()
	r.validations = append(r.validations, prompt)
	r.commandMu.Unlock()
	return nil
}

func (r *workspaceDSHCommandRunner) Run(ctx context.Context, q agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	if err := q.BeforeTranscript(ctx); err != nil {
		return agent.AgentResult{}, err
	}
	r.commandMu.Lock()
	r.prompts = append(r.prompts, q.Prompt)
	r.commandMu.Unlock()
	for _, e := range []agent.AgentEvent{{Type: "session", SessionID: q.NativeSessionID, WorkingDirectory: q.WorkingDirectory}, {Type: "turn", TurnID: "native-skill:turn"}, {Type: "delta", Text: "native reply"}} {
		if err := emit(e); err != nil {
			return agent.AgentResult{}, err
		}
	}
	r.mu.Lock()
	r.histories[q.NativeSessionID] = agent.DSHHistory{SessionID: q.NativeSessionID, WorkingDirectory: q.WorkingDirectory, Version: "skill:1", Status: "available", Parts: []chatmodel.Part{{ID: "skill-user", Role: "user", Kind: "text", Text: q.Prompt}, {ID: "skill-reply", Role: "assistant", Kind: "text", Text: "native reply"}}, Turns: []chatmodel.Turn{{ID: "native-skill:turn", NativeTurnID: "native-skill:turn", Backend: chatmodel.BackendDSH, PartStart: 0, InputEnd: 1, PartEnd: 2, Status: chatmodel.StatusCompleted}}}
	r.mu.Unlock()
	return agent.AgentResult{SessionID: q.NativeSessionID, TurnID: "native-skill:turn", Text: "native reply"}, nil
}

func dshCommandsHarness(t *testing.T) (*Store, *App, chatmodel.Session, *workspaceDSHCommandRunner, func(string, string, string) *httptest.ResponseRecorder) {
	t.Helper()
	t.Setenv("DSH_HOME", t.TempDir())
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	if err := s.SetNativeSession(chat.ID, "native-command:session"); err != nil {
		t.Fatal(err)
	}
	chat, _ = s.getSession(chat.ID)
	directory, err := s.sessionDirectory(chat)
	if err != nil {
		t.Fatal(err)
	}
	runner := &workspaceDSHCommandRunner{workspaceDSHSessionsRunner: workspaceDSHSessionsRunner{histories: map[string]agent.DSHHistory{chat.NativeSessionID: dshSessionHistory(chat.NativeSessionID, directory)}, archived: map[string]bool{}}}
	app := NewApp(s, runner, "", "")
	s.localSources[chatmodel.BackendDSH] = agent.SessionListerFunc(runner.DSHListSessions)
	t.Cleanup(func() { _ = app.Close() })
	cookie, csrf := loginRequest(t, app, "dsh-owner")
	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := localRequest(method, path, strings.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	return s, app, chat, runner, request
}

func TestDSHCommandsDirectoryAndUnpreparedChat(t *testing.T) {
	s, _, chat, runner, request := dshCommandsHarness(t)
	path := "/api/permissions?project_id=" + chat.ProjectID + "&backend=deepseek-harness&chat_id=" + chat.ID
	w := request("GET", path, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var catalog struct {
		Backend       chatmodel.Backend          `json:"backend"`
		Modes         []chatmodel.PermissionMode `json:"modes"`
		Commands      []chatmodel.SlashCommand   `json:"commands"`
		CommandSource string                     `json:"commandSource"`
		CommandsReady *bool                      `json:"commands_ready"`
		Library       json.RawMessage            `json:"library"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &catalog); err != nil || catalog.Backend != chatmodel.BackendDSH || catalog.CommandSource != "native" || catalog.Modes == nil || len(catalog.Modes) != 0 || len(catalog.Commands) != 2 || len(catalog.Library) != 0 {
		t.Fatal(w.Body.String(), err)
	}
	if catalog.CommandsReady == nil || *catalog.CommandsReady {
		t.Fatal("missing cache was advertised as ready", w.Body.String())
	}
	if runner.prepares != 0 || runner.catalogReads != 1 || len(runner.commands) != 0 {
		t.Fatal("directory prepared or executed an agent", runner)
	}
	runner.commandsReady = true
	w = request("GET", path, "")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &catalog) != nil || catalog.CommandsReady == nil || !*catalog.CommandsReady || runner.prepares != 0 {
		t.Fatal("ready cache was not published", w.Code, w.Body.String())
	}
	unprepared, err := s.CreateChat(chat.UserID, chat.ProjectID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "&chat_id=" + unprepared.ID} {
		w = request("GET", "/api/permissions?project_id="+chat.ProjectID+"&backend=deepseek-harness"+suffix, "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"commands":[]`) || !strings.Contains(w.Body.String(), `"commands_ready":false`) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if runner.catalogReads != 2 || runner.prepares != 0 {
		t.Fatal("new chat started discovery", runner)
	}
	w = request("POST", "/api/chats/"+unprepared.ID+"/commands", `{"command":"/plan"}`)
	if w.Code != 409 || len(runner.commands) != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	other, err := s.CreateChat(chat.UserID, chat.ProjectID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	w = request("GET", "/api/permissions?project_id="+chat.ProjectID+"&backend=deepseek-harness&chat_id="+other.ID, "")
	if w.Code != 404 || runner.catalogReads != 2 {
		t.Fatal("mixed backend read", w.Code, w.Body.String())
	}
}

func TestDSHCommandsControlDoesNotCreateModelTurn(t *testing.T) {
	s, _, chat, runner, request := dshCommandsHarness(t)
	for _, command := range []string{"/plan", "/plan off"} {
		w := request("POST", "/api/chats/"+chat.ID+"/commands", `{"command":"`+command+`"}`)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var result map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || string(result["message"]) != `"Native plan mode changed"` || len(result["command_id"]) == 0 || len(result["model"]) != 0 || len(result["permission_mode"]) != 0 {
			t.Fatal(w.Body.String(), err)
		}
	}
	var actors int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM turn_actors WHERE session_id=?`, chat.ID).Scan(&actors); err != nil || actors != 0 || len(runner.prompts) != 0 || runner.prepares != 0 || len(runner.commands) != 2 {
		t.Fatal("control created a model turn", actors, err)
	}
	for _, body := range []string{`{"command":"/plan work"}`, `{"command":"/plan","model":""}`, `{"command":"/plan","config_options":{}}`, `{"command":"/plan","attachments":[]}`, `{"command":"/help"}`} {
		w := request("POST", "/api/chats/"+chat.ID+"/commands", body)
		if w.Code != 400 && w.Code != 409 || len(runner.commands) != 2 || len(runner.prompts) != 0 {
			t.Fatal(body, w.Code, w.Body.String())
		}
	}
}

func TestDSHCommandsUnknownSlashNeverCreatesTurn(t *testing.T) {
	s, _, chat, runner, request := dshCommandsHarness(t)
	for _, prompt := range []string{"/unknown details", "/plan", "/plan off", "/library:missing", "/summarize-other"} {
		body, _ := json.Marshal(map[string]string{"message": prompt})
		w := request("POST", "/api/chats/"+chat.ID+"/messages", string(body))
		if w.Code != 400 || len(runner.prompts) != 0 || len(runner.commands) != 0 {
			t.Fatal(prompt, w.Code, w.Body.String())
		}
	}
	var actors int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM turn_actors WHERE session_id=?`, chat.ID).Scan(&actors); err != nil || actors != 0 {
		t.Fatal("unknown slash was persisted", actors, err)
	}
}

func TestDSHCommandsNativeSkillKeepsOriginalPrompt(t *testing.T) {
	_, app, chat, runner, _ := dshCommandsHarness(t)
	prompt := "/summarize   preserve this user input"
	if err := app.validateDSHInput(chat, messageInput{Message: prompt, files: []uploadedAttachment{{Attachment: chatmodel.Attachment{Name: "notes.txt"}, Data: []byte("text")}}}, chatmodel.CodexOptions{}); err == nil || len(runner.validations) != 0 || len(runner.prompts) != 0 {
		t.Fatal("native Skill attachment bypassed the shared composer boundary", err)
	}
	if _, err := app.runTurn(context.Background(), chat.ID, prompt, nil); err != nil {
		t.Fatal(err)
	}
	runner.commandMu.Lock()
	defer runner.commandMu.Unlock()
	if len(runner.prompts) != 1 || runner.prompts[0] != prompt || len(runner.validations) < 2 || len(runner.commands) != 0 {
		t.Fatal("skill was rewritten or routed as control", runner.prompts, runner.validations)
	}
}

func TestDSHCommandsRejectChangedHomeAndRevokedAccess(t *testing.T) {
	t.Run("home", func(t *testing.T) {
		_, _, chat, runner, request := dshCommandsHarness(t)
		t.Setenv("DSH_HOME", t.TempDir())
		for _, operation := range []struct{ method, path, body string }{{"GET", "/api/permissions?project_id=" + chat.ProjectID + "&backend=deepseek-harness&chat_id=" + chat.ID, ""}, {"POST", "/api/chats/" + chat.ID + "/commands", `{"command":"/plan"}`}, {"POST", "/api/chats/" + chat.ID + "/messages", `{"message":"/summarize"}`}} {
			w := request(operation.method, operation.path, operation.body)
			if w.Code < 400 || len(runner.commands) != 0 || len(runner.prompts) != 0 || runner.catalogReads != 0 {
				t.Fatal(operation.path, w.Code, w.Body.String())
			}
		}
	})
	t.Run("revoked-after-write", func(t *testing.T) {
		s, _, chat, runner, request := dshCommandsHarness(t)
		runner.afterCommand = func() {
			if _, err := s.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, chat.ProjectID, chat.UserID); err != nil {
				t.Error(err)
			}
		}
		w := request("POST", "/api/chats/"+chat.ID+"/commands", `{"command":"/plan"}`)
		if w.Code != 403 || strings.Contains(w.Body.String(), "Native plan mode changed") || len(runner.commands) != 1 {
			t.Fatal("revoked result leaked or retried", w.Code, w.Body.String())
		}
	})
}

func TestDSHCommandsReadOnlyAndWorkflowBoundaries(t *testing.T) {
	for _, kind := range []string{"read-only", "automation", "project-plugin", "archived", "local"} {
		t.Run(kind, func(t *testing.T) {
			s, _, chat, runner, request := dshCommandsHarness(t)
			switch kind {
			case "read-only":
				if _, err := s.db.Exec(`UPDATE project_member_own_access SET access='read-only' WHERE project_id=? AND user_id=?`, chat.ProjectID, chat.UserID); err != nil {
					t.Fatal(err)
				}
			case "automation":
				if _, err := s.db.Exec(`INSERT INTO automation_chats(session_id,project_id) VALUES(?,?)`, chat.ID, chat.ProjectID); err != nil {
					t.Fatal(err)
				}
			case "project-plugin":
				if _, err := s.db.Exec(`INSERT INTO project_plugin_chats(session_id,plugin_id) VALUES(?,'tasks')`, chat.ID); err != nil {
					t.Fatal(err)
				}
			case "archived":
				runner.mu.Lock()
				runner.archived[chat.NativeSessionID] = true
				runner.mu.Unlock()
				if err := s.syncLocalSessionsContext(context.Background(), true); err != nil {
					t.Fatal(err)
				}
			case "local":
				project, err := s.Project(chat.ProjectID)
				if err != nil {
					t.Fatal(err)
				}
				project.SharedChats, project.SharedLocalChats, project.Members = true, true, []string{chat.UserID}
				if _, err = s.SaveProject(project); err != nil {
					t.Fatal(err)
				}
				runner.mu.Lock()
				runner.histories["external:skill-session"] = dshSessionHistory("external:skill-session", project.Path)
				runner.mu.Unlock()
				if err := s.syncLocalSessionsContext(context.Background(), true); err != nil {
					t.Fatal(err)
				}
				if err := s.db.QueryRow(`SELECT session_id FROM local_sessions l JOIN sessions s ON s.id=l.session_id WHERE s.native_session_id=? AND l.visible=1`, "external:skill-session").Scan(&chat.ID); err != nil {
					t.Fatal(err)
				}
			}
			for _, operation := range []struct{ method, path, body string }{{"GET", "/api/permissions?project_id=" + chat.ProjectID + "&backend=deepseek-harness&chat_id=" + chat.ID, ""}, {"POST", "/api/chats/" + chat.ID + "/commands", `{"command":"/plan"}`}, {"POST", "/api/chats/" + chat.ID + "/messages", `{"message":"/summarize"}`}} {
				w := request(operation.method, operation.path, operation.body)
				if w.Code < 400 || runner.catalogReads != 0 || len(runner.commands) != 0 || len(runner.prompts) != 0 {
					t.Fatal(kind, operation.path, w.Code, w.Body.String())
				}
			}
		})
	}
}

func TestDSHCommandsBusyAndUnavailableDirectory(t *testing.T) {
	t.Run("native-lease", func(t *testing.T) {
		_, app, chat, runner, request := dshCommandsHarness(t)
		release, err := app.acquireNativeSessionLease(chat)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		for _, operation := range []struct{ method, path, body string }{{"GET", "/api/permissions?project_id=" + chat.ProjectID + "&backend=deepseek-harness&chat_id=" + chat.ID, ""}, {"POST", "/api/chats/" + chat.ID + "/commands", `{"command":"/plan"}`}} {
			w := request(operation.method, operation.path, operation.body)
			if w.Code != 409 || runner.catalogReads != 0 || len(runner.commands) != 0 {
				t.Fatal(w.Code, w.Body.String())
			}
		}
	})
	t.Run("queue", func(t *testing.T) {
		_, app, chat, runner, request := dshCommandsHarness(t)
		app.queueMu.Lock()
		app.queues = map[string][]*queuedMessage{chat.ID: {{id: chatmodel.NewID(), input: messageInput{Message: "queued input"}}}}
		app.queueMu.Unlock()
		w := request("POST", "/api/chats/"+chat.ID+"/commands", `{"command":"/plan"}`)
		if w.Code != 409 || len(runner.commands) != 0 {
			t.Fatal(w.Code, w.Body.String())
		}
	})
	t.Run("directory", func(t *testing.T) {
		_, _, chat, runner, request := dshCommandsHarness(t)
		runner.catalogErr = errors.New("native directory failed")
		w := request("GET", "/api/permissions?project_id="+chat.ProjectID+"&backend=deepseek-harness&chat_id="+chat.ID, "")
		if w.Code != 503 || strings.Contains(w.Body.String(), `"commands":[]`) || len(runner.commands) != 0 {
			t.Fatal("directory failure became empty success", w.Code, w.Body.String())
		}
	})
}
