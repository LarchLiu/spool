package workspace

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

func assertEmptyACPTransport(t *testing.T, body []byte, id string) {
	t.Helper()
	var wire struct {
		ID         string          `json:"id"`
		Turns      json.RawMessage `json:"turns"`
		Transcript struct {
			Parts json.RawMessage `json:"parts"`
		} `json:"transcript"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatal(err)
	}
	if wire.ID != id || string(wire.Turns) != "[]" || string(wire.Transcript.Parts) != "[]" {
		t.Fatalf("空聊天必须返回数组而不是 null: %s", body)
	}
}

func emptyACPTestApp(t *testing.T) (*Store, Project, *App, agentfixture.Fixture, string) {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("需要 POSIX 进程 fixture")
	}
	localSessionHomes(t)
	s := testStore(t)
	u := testUser(t, s, "empty-acp-owner")
	p := testProject(t, s, u)
	p.SharedChats, p.SharedLocalChats = true, true
	p, err := s.SaveProject(p)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	t.Setenv("GEMINI_HOME", root)
	fixture := agentfixture.New(t)
	if err := s.saveAgent(AgentInfo{Backend: chatmodel.BackendAntigravity, Enabled: true, Installed: true, Executable: fixture.Binary}); err != nil {
		t.Fatal(err)
	}
	profile := agent.AntigravityProfile(fixture.Binary)
	profile.Args = []string{"--spool-acp-fixture"}
	profile.Env = []string{"HOME=" + fixture.Directory, "SPOOL_TEST_ACP_SESSION=prepared-empty"}
	profile.RemoveEnv = []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "DEEPSEEK_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS"}
	runner, err := agent.NewACPRunner(profile)
	if err != nil {
		t.Fatal(err)
	}
	s.localSources[chatmodel.BackendAntigravity] = agent.AntigravitySessionLister{Root: root}
	a := NewApp(s, agent.NewRunner(agent.NewCLIRunner(), runner), "", "")
	t.Cleanup(func() { a.Close() })
	return s, p, a, fixture, root
}

func TestACPPreparedEmptyChatHTTPAndSSE(t *testing.T) {
	s, p, a, fixture, root := emptyACPTestApp(t)
	cookie, csrf := loginRequest(t, a, "empty-acp-owner")
	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := localRequest(method, path, strings.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	body, _ := json.Marshal(map[string]string{"project_id": p.ID, "backend": string(chatmodel.BackendAntigravity)})
	created := request("POST", "/api/chats", string(body))
	if created.Code != 201 {
		t.Fatal("创建失败", created.Code, created.Body.String())
	}
	var chat chatmodel.Session
	if err := json.Unmarshal(created.Body.Bytes(), &chat); err != nil {
		t.Fatal(err)
	}
	assertEmptyACPTransport(t, created.Body.Bytes(), chat.ID)
	prepared := request("POST", "/api/chats/"+chat.ID+"/agent", `{}`)
	if prepared.Code != 200 {
		t.Fatal("准备失败", prepared.Code, prepared.Body.String())
	}
	// CLI 完成 session/new 后产生原生零回合文件；不发送 prompt 来造正文。
	nativeAgyFixture(t, root, "prepared-empty", p.Path, 0)
	view, ok := s.Get(chat.ID)
	if !ok || view.Turns == nil || len(view.Turns) != 0 || view.NativeHistory == nil || view.NativeHistory.Status != "complete" {
		t.Fatalf("原生零回合必须是合法空聊天: %+v", view)
	}
	for _, path := range []string{"/api/chats/" + chat.ID, "/api/chats/" + chat.ID + "?tool_details=lazy", "/api/chats/" + chat.ID + "/history"} {
		got := request("GET", path, "")
		if got.Code != 200 {
			t.Fatal("读取失败", got.Code, got.Body.String())
		}
		assertEmptyACPTransport(t, got.Body.Bytes(), chat.ID)
	}
	ctx, cancel := context.WithCancel(t.Context())
	r := localRequest("GET", "/api/chats/"+chat.ID+"/events?tool_details=lazy&agent_profiles=1", nil).WithContext(ctx)
	r.AddCookie(cookie)
	stream := newStreamRecorder()
	done := make(chan struct{})
	go func() { defer close(done); a.ServeHTTP(stream, r) }()
	func() {
		defer func() { cancel(); <-done }()
		event, snapshot := readChatStreamFrame(t, stream)
		if event != "snapshot" || snapshot.ID != chat.ID || snapshot.Turns == nil || snapshot.Transcript.Parts == nil || len(snapshot.Turns) != 0 || len(snapshot.Transcript.Parts) != 0 {
			t.Fatalf("首次 SSE 空快照合同错误: %s %+v", event, snapshot)
		}
	}()
	if agentfixture.Count(t, fixture.Directory, "session/new") != 1 || agentfixture.Count(t, fixture.Directory, "session/prompt") != 0 {
		t.Fatal("打开已准备的空会话不应创建第二会话或发送 prompt")
	}
	assertNoStoredHistoryBodyTables(t, s)
}

func TestACPTransportNormalizesEmptyArrays(t *testing.T) {
	t.Parallel()
	for _, lazy := range []bool{false, true} {
		path := "/api/chats/empty"
		if lazy {
			path += "?tool_details=lazy"
		}
		chat := transportSession(httptest.NewRequest("GET", path, nil), chatmodel.Session{ID: "empty"})
		body, err := json.Marshal(chat)
		if err != nil {
			t.Fatal(err)
		}
		assertEmptyACPTransport(t, body, "empty")
	}
}
