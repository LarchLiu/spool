package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

func localAgyCount(t *testing.T, directory, method string) int {
	t.Helper()
	if _, err := os.Stat(filepath.Join(directory, "fixture-log.jsonl")); errors.Is(err, os.ErrNotExist) {
		return 0
	}
	return agentfixture.Count(t, directory, method)
}

func localAgyApp(t *testing.T, count int, extraEnv ...string) (*Store, *App, User, Project, chatmodel.Session, string, agentfixture.Fixture) {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires POSIX process fixture")
	}
	fixture := agentfixture.New(t)
	s, user, project, source, path := nativeAgyStoreWithExecutable(t, count, fixture.Binary)
	profile := agent.AntigravityProfile(fixture.Binary)
	profile.Args = []string{"--spool-acp-fixture"}
	profile.Env = append([]string{"HOME=" + fixture.Directory, "SPOOL_TEST_ACP_FEATURES=1", "SPOOL_TEST_ACP_RESUME=1", "SPOOL_TEST_ACP_SESSION=" + source.NativeSessionID, `SPOOL_TEST_ACP_MESSAGE_IDS={"first":"step-13","second":"step-23"}`}, extraEnv...)
	profile.RemoveEnv = []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "DEEPSEEK_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS"}
	runner, err := agent.NewACPRunner(profile)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, agent.NewRunner(agent.NewCLIRunner(), runner), "", "")
	t.Cleanup(func() { a.Close() })
	return s, a, user, project, source, path, fixture
}

func localAgyRequest(t *testing.T, a *App, username string) func(string, string, string) *httptest.ResponseRecorder {
	t.Helper()
	cookie, csrf := loginRequest(t, a, username)
	return func(method, path, body string) *httptest.ResponseRecorder {
		r := localRequest(method, path, strings.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
}

func TestAntigravityLocalHTTPContinuesOriginalWithoutPrepare(t *testing.T) {
	// 完整结束 thinking，避免随机 MCP 凭据前缀遮蔽尾字符而干扰原生接管。
	// 固定 g 前缀覆盖原失败边界，仍使用生产脱敏和接管校验。
	const thinkingText = "thinking\n"
	s, a, user, project, source, path, fixture := localAgyApp(t, 1,
		"SPOOL_TEST_ACP_THINKING="+thinkingText, "SPOOL_TEST_PROVIDER_API_KEY=g-private-handoff-key")
	request := localAgyRequest(t, a, "agy-history-owner")
	for _, url := range []string{"/api/chats/" + source.ID, "/api/chats/" + source.ID + "/agent", "/api/permissions?project_id=" + project.ID + "&backend=acp:antigravity&chat_id=" + source.ID} {
		w := request("GET", url, "")
		if w.Code != 200 {
			t.Fatal(url, w.Code, w.Body.String())
		}
	}
	if localAgyCount(t, fixture.Directory, "session/new") != 0 || localAgyCount(t, fixture.Directory, "session/load") != 0 {
		t.Fatal("reading original history prepared an agent")
	}
	w := request("POST", "/api/chats/"+source.ID+"/messages", `{"message":"first"}`)
	if w.Code != 202 && w.Code != 200 {
		t.Fatal("original submission", w.Code, w.Body.String())
	}
	got := waitChat(t, s, source.ID)
	if got.ID != source.ID || !got.LocalSession || got.UserID != "" || got.NativeSessionID != source.NativeSessionID || len(got.Turns) != 2 || got.Turns[1].Reply != "Hello first tail\n" || got.Turns[1].UserID != user.ID {
		t.Fatal("original identity or live body lost", got)
	}
	turn := got.Turns[1]
	var thinking strings.Builder
	for _, part := range turn.Parts {
		if part.Role == "assistant" && part.Kind == "thinking" {
			thinking.WriteString(part.Text)
		}
	}
	if thinking.String() != thinkingText {
		t.Fatalf("实时 thinking 未完整保留: %q", thinking.String())
	}
	if got.AgentState == nil || !got.AgentState.Connected || got.AgentState.Status == "native_history" || len(got.AgentState.ConfigOptions) == 0 {
		t.Fatal("local projection overwrote confirmed connection configuration", got.AgentState)
	}
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(source.ID)
	if got.UserID != "" || got.NativeSessionID != source.NativeSessionID || len(got.Turns) != 2 || got.Turns[1].ID != turn.ID || !got.AgentState.Connected {
		t.Fatal("discovery overwrote continuation", got)
	}
	call := nativeAgyField(1, []byte("tool:step-13"))
	call = append(call, nativeAgyField(2, []byte("Run tests"))...)
	call = append(call, nativeAgyField(3, []byte(`{"command":"echo hello"}`))...)
	planner := append(nativeAgyField(3, []byte(thinkingText)), nativeAgyField(7, call)...)
	tool := nativeAgyField(5, nativeAgyField(4, call))
	tool = append(tool, nativeAgyField(28, nativeAgyField(4, []byte("output")))...)
	nativeSyncWrite(t, path, map[int64][]byte{10: nativeAgyStep(19, "first"), 11: nativeAgyField(20, planner), 12: append(tool, 4<<3, 3), 13: append(nativeAgyStep(20, turn.Reply), 4<<3, 3)})
	got, _ = s.Get(source.ID)
	if len(got.Turns) != 2 || got.Turns[1].ID != turn.ID || got.Turns[1].UserID != user.ID || got.Transcript.Source != "antigravity-native" {
		t.Fatalf("原生接管未保留会话归属: source=%q history=%+v turns=%d", got.Transcript.Source, got.NativeHistory, len(got.Turns))
	}
	if _, exists := s.runtimeTurn(source.ID); exists {
		t.Fatal("local native handoff retained runtime")
	}
	if localAgyCount(t, fixture.Directory, "session/new") != 0 || localAgyCount(t, fixture.Directory, "session/fork") != 0 || localAgyCount(t, fixture.Directory, "session/load")+localAgyCount(t, fixture.Directory, "session/resume") != 1 || localAgyCount(t, fixture.Directory, "session/prompt") != 1 {
		t.Fatal("original continuation created or forked provider session")
	}
	var rows int
	if err := s.db.QueryRow(`SELECT count(*) FROM sessions WHERE project_id=?`, project.ID).Scan(&rows); err != nil || rows != 1 {
		t.Fatal("created a personal chat", rows, err)
	}
	for _, action := range []string{"archive", "rewind", "delete"} {
		w = request("POST", "/api/chats/"+source.ID+"/"+action, `{}`)
		if w.Code < 400 {
			t.Fatal("original native destructive operation admitted", action, w.Body.String())
		}
	}
	assertNoStoredHistoryBodyTables(t, s)
	// Restart with only provider history and turn metadata, not live memory.
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	root := s.root
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	got, ok := reopened.Get(source.ID)
	if !ok || !got.LocalSession || got.UserID != "" || got.NativeSessionID != source.NativeSessionID || len(got.Turns) != 2 || got.Turns[1].Reply != turn.Reply || got.Turns[1].UserID != user.ID {
		t.Fatal("original native history or actor disappeared after restart", got.NativeHistory)
	}
}

func TestAntigravityLocalPrepareAndBoundConnectionOwnership(t *testing.T) {
	for _, originalFirst := range []bool{true, false} {
		t.Run(map[bool]string{true: "original-first", false: "bound-first"}[originalFirst], func(t *testing.T) {
			s, a, user, project, source, _, fixture := localAgyApp(t, 1)
			bound, err := s.bindAntigravityHistory(t.Context(), user.ID, project.ID, source.ID, source.NativeHistory.Version, nil)
			if err != nil {
				t.Fatal(err)
			}
			request := localAgyRequest(t, a, "agy-history-owner")
			first, second := source, bound
			if !originalFirst {
				first, second = bound, source
			}
			w := request("POST", "/api/chats/"+first.ID+"/agent", `{}`)
			if w.Code != 200 {
				t.Fatal("prepare existing source", w.Code, w.Body.String())
			}
			before := localAgyCount(t, fixture.Directory, "session/load")
			actions := []string{"agent", "messages"}
			if !second.LocalSession {
				actions = append(actions, "rename", "fork")
			}
			for _, action := range actions {
				body := `{}`
				if action == "messages" {
					body = `{"message":"must not interrupt"}`
				} else if action == "rename" {
					body = `{"title":"must not interrupt"}`
				}
				w = request("POST", "/api/chats/"+second.ID+"/"+action, body)
				if w.Code != 409 {
					t.Fatal("second connection admitted", action, w.Code, w.Body.String())
				}
			}
			connected, _ := s.Get(first.ID)
			if !connected.AgentState.Connected || localAgyCount(t, fixture.Directory, "session/load") != before || localAgyCount(t, fixture.Directory, "session/prompt") != 0 || localAgyCount(t, fixture.Directory, "session/new") != 0 {
				t.Fatal("second entry stopped or replaced the existing connection")
			}
			// Simulate the first owner deliberately closing its own connection;
			// the second admission must not retain a stale Connected reservation.
			stopper := a.runner.(interface {
				StopAndWait(context.Context, string) error
			})
			if err = stopper.StopAndWait(t.Context(), first.ID); err != nil {
				t.Fatal(err)
			}
			connected, _ = s.Get(first.ID)
			if connected.AgentState.Connected {
				t.Fatal("owned cleanup did not publish disconnection")
			}
			w = request("POST", "/api/chats/"+second.ID+"/agent", `{}`)
			if w.Code != 200 {
				t.Fatal("disconnected owner permanently blocked second entry", w.Code, w.Body.String())
			}
		})
	}
}

func TestAntigravityLocalActiveSourceCannotBeReplacedThroughBoundEntry(t *testing.T) {
	s, a, user, project, source, _, fixture := localAgyApp(t, 1)
	peer := testUser(t, s, "agy-continuation-peer")
	project.Members = append(project.Members, peer.ID)
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	bound, err := s.bindAntigravityHistory(t.Context(), user.ID, project.ID, source.ID, source.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	request := localAgyRequest(t, a, "agy-history-owner")
	other := localAgyRequest(t, a, "agy-continuation-peer")
	w := request("POST", "/api/chats/"+source.ID+"/messages", `{"message":"block"}`)
	if w.Code != 200 && w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	turn := waitLiveTurn(t, a, source.ID, func(turn chatmodel.Turn) bool { return strings.Contains(turn.Reply, "Hello") })
	for _, action := range []string{"agent", "messages", "fork", "rename"} {
		body := `{}`
		if action == "messages" {
			body = `{"message":"must not interrupt another user"}`
		} else if action == "rename" {
			body = `{"title":"must not interrupt another user"}`
		}
		w = other("POST", "/api/chats/"+bound.ID+"/"+action, body)
		if w.Code != 409 {
			t.Fatal("bound entry replaced another user's native run", action, w.Code, w.Body.String())
		}
	}
	got, _ := s.Get(source.ID)
	if got.Status != chatmodel.StatusRunning || len(got.Turns) != 2 || got.Turns[1].ID != turn.ID || localAgyCount(t, fixture.Directory, "session/prompt") != 1 || localAgyCount(t, fixture.Directory, "session/new") != 0 {
		t.Fatal("second admission cancelled or replaced the original run", got.Status)
	}
	body, _ := json.Marshal(map[string]string{"turn_id": turn.ID})
	w = request("POST", "/api/chats/"+source.ID+"/stop", string(body))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestAntigravityLocalAdmissionRechecksSourcesAndPermissions(t *testing.T) {
	for _, change := range []string{"project-read-only", "local-sharing", "missing", "replacement", "profile", "cwd"} {
		t.Run(change, func(t *testing.T) {
			s, a, user, project, source, path, fixture := localAgyApp(t, 1)
			request := localAgyRequest(t, a, "agy-history-owner")
			switch change {
			case "project-read-only":
				project.MemberAccess[user.ID] = "read-only"
				if _, err := s.SaveProject(project); err != nil {
					t.Fatal(err)
				}
			case "local-sharing":
				project.SharedLocalChats = false
				if _, err := s.SaveProject(project); err != nil {
					t.Fatal(err)
				}
			case "missing":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			case "replacement":
				if err := os.Rename(path, path+".old"); err != nil {
					t.Fatal(err)
				}
				nativeAgyFixture(t, os.Getenv("GEMINI_HOME"), source.NativeSessionID, project.Path, 1)
			case "profile":
				t.Setenv("GEMINI_HOME", t.TempDir())
			case "cwd":
				if _, err := s.db.Exec(`UPDATE local_sessions SET directory=? WHERE session_id=?`, t.TempDir(), source.ID); err != nil {
					t.Fatal(err)
				}
			}
			for _, action := range []string{"agent", "messages"} {
				body := `{}`
				if action == "messages" {
					body = `{"message":"must not run"}`
				}
				w := request("POST", "/api/chats/"+source.ID+"/"+action, body)
				if w.Code < 400 {
					t.Fatal("stale source admitted", action, w.Code, w.Body.String())
				}
			}
			if localAgyCount(t, fixture.Directory, "session/new") != 0 || localAgyCount(t, fixture.Directory, "session/load") != 0 || localAgyCount(t, fixture.Directory, "session/prompt") != 0 {
				t.Fatal("invalid local admission invoked provider")
			}
		})
	}
}

func TestAntigravityLocalStopAndClosePreserveOriginalSource(t *testing.T) {
	for _, action := range []string{"stop", "close"} {
		t.Run(action, func(t *testing.T) {
			s, a, _, _, source, path, fixture := localAgyApp(t, 1)
			request := localAgyRequest(t, a, "agy-history-owner")
			w := request("POST", "/api/chats/"+source.ID+"/messages", `{"message":"block"}`)
			if w.Code != 200 && w.Code != 202 {
				t.Fatal(w.Code, w.Body.String())
			}
			turn := waitLiveTurn(t, a, source.ID, func(turn chatmodel.Turn) bool { return strings.Contains(turn.Reply, "Hello") })
			if action == "stop" {
				body, _ := json.Marshal(map[string]string{"turn_id": turn.ID})
				w = request("POST", "/api/chats/"+source.ID+"/stop", string(body))
				if w.Code != 200 {
					t.Fatal(w.Code, w.Body.String())
				}
			} else {
				a.Close()
			}
			got := waitChat(t, s, source.ID)
			if got.ID != source.ID || got.UserID != "" || got.NativeSessionID != source.NativeSessionID || got.Status == chatmodel.StatusRunning {
				t.Fatal("stop changed original identity", got)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal("stop removed native history", err)
			}
			if localAgyCount(t, fixture.Directory, "session/new") != 0 {
				t.Fatal("stop replaced native session")
			}
		})
	}
}

func TestAntigravityLocalNoResumeDoesNotCreateSession(t *testing.T) {
	s, a, _, _, source, _, fixture := localAgyApp(t, 1, "SPOOL_TEST_ACP_RESUME=0")
	request := localAgyRequest(t, a, "agy-history-owner")
	w := request("POST", "/api/chats/"+source.ID+"/messages", `{"message":"first"}`)
	if w.Code != 200 && w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	got := waitChat(t, s, source.ID)
	if got.Status != chatmodel.StatusFailed || localAgyCount(t, fixture.Directory, "session/new") != 0 || localAgyCount(t, fixture.Directory, "session/prompt") != 0 {
		t.Fatal("unsupported resume fell back to new", got.Status)
	}
}

func TestAntigravityLocalInputDoesNotOpenDelegationWorkflows(t *testing.T) {
	s, _, _, chat, _ := nativeAgyStore(t, 0)
	a := &App{store: s}
	chat.OriginKind = localAgentOrigin
	input := messageInput{Message: "continue original"}
	if err := a.validateACPInput(chat, input, chatmodel.CodexOptions{}); err != nil {
		t.Fatal("external local origin was mistaken for delegation", err)
	}
	chat.Delegated = true
	if err := a.validateACPInput(chat, input, chatmodel.CodexOptions{}); err == nil {
		t.Fatal("local metadata opened an unsupported delegation workflow")
	}
}

func TestAntigravityLocalLiveSnapshotUsesBoundedNativeHandoff(t *testing.T) {
	s, _, _, chat, path := nativeAgyStore(t, 1)
	turn := nativeSyncBegin(t, s, chat, "prompt")
	event := nativeSyncEvent(chat, turn, "step-13", "answer")
	if err := s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	first, _ := s.Get(chat.ID)
	nativeSyncWrite(t, path, map[int64][]byte{10: nativeAgyStep(19, "prompt"), 13: append(nativeAgyStep(20, "answer"), 4<<3, 3)})
	event.Event.Part.Text = " tail"
	if err := s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTurn(chat.ID, turn.ID, agent.AgentResult{SessionID: chat.NativeSessionID}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(chat.ID)
	if len(got.Turns) != 2 || got.Turns[1].Reply != "answer tail" || got.NativeHistory.Status != "pending" || got.Transcript.SourceID != first.Transcript.SourceID {
		t.Fatal("local early return hid or duplicated live body", got.Turns, got.NativeHistory)
	}
	nativeSyncWrite(t, path, map[int64][]byte{13: append(nativeAgyStep(20, "answer tail"), 4<<3, 3)})
	got, _ = s.Get(chat.ID)
	if len(got.Turns) != 2 || got.Turns[1].ID != turn.ID || got.Transcript.Source != "antigravity-native" {
		t.Fatal("local native handoff missing", got.Turns)
	}
	if _, exists := s.runtimeTurn(chat.ID); exists {
		t.Fatal("native handoff kept transient")
	}
	assertNoStoredHistoryBodyTables(t, s)
}

// Authentication is rechecked by the production before-transcript callback,
// even when a request passed the initial HTTP admission.
func TestAntigravityLocalBeforeTranscriptRechecksLogin(t *testing.T) {
	s, a, user, _, source, _, _ := localAgyApp(t, 1)
	cookie, _ := loginRequest(t, a, "agy-history-owner")
	identity, err := s.authenticate(cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.checkACPSource(t.Context(), identity, source.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DELETE FROM auth_sessions WHERE user_id=?`, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.checkACPSource(t.Context(), identity, source.ID); err == nil {
		t.Fatal("revoked login admitted source")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.checkAntigravityBinding(ctx, source.ID); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled local source admitted", err)
	}
}
