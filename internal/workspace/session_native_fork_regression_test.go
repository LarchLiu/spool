package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func nativeForkRegressionSource(t *testing.T, backend chatmodel.Backend) (*Store, *App, chatmodel.Session, agent.AgentRequest) {
	t.Helper()
	localSessionHomes(t)
	store := testStore(t)
	user := testUser(t, store, "fork-regression")
	project := testProject(t, store, user)
	fixture := newAgentFixture(t, backend)
	if err := store.saveAgent(AgentInfo{Backend: backend, Enabled: true, Installed: true, Executable: fixture.Binary, Catalog: fixtureCatalog()}); err != nil {
		t.Fatal(err)
	}
	runner := newTestRunner(t)
	runner.ConfigureBinaries(agentBinaries(mustAgents(t, store)))
	app := NewApp(store, runner, "", "")
	t.Cleanup(func() { _ = app.Close() })
	chat, err := store.CreateChat(user.ID, project.ID, backend)
	if err != nil {
		t.Fatal(err)
	}
	writer := &historyRunner{}
	request := agent.AgentRequest{Backend: backend, WorkingDirectory: project.Path, NativeSessionID: "11111111-1111-4111-8111-111111111111", Prompt: "Recovered reply"}
	if _, err := writer.Run(t.Context(), request, func(agent.AgentEvent) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := store.SetNativeSession(chat.ID, request.NativeSessionID); err != nil {
		t.Fatal(err)
	}
	chat, _ = store.Get(chat.ID)
	return store, app, chat, fixture
}

func TestNativeForkRecoveredReplyWithoutCompletion(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude} {
		t.Run(string(backend), func(t *testing.T) {
			store, app, source, fixture := nativeForkRegressionSource(t, backend)
			before, err := os.ReadFile(source.NativeSessionPath)
			if err != nil {
				t.Fatal(err)
			}
			var records bytes.Buffer
			for _, line := range bytes.Split(before, []byte("\n")) {
				if len(line) == 0 {
					continue
				}
				var record map[string]any
				if err := json.Unmarshal(line, &record); err != nil {
					t.Fatal(err)
				}
				if payload, ok := record["payload"].(map[string]any); ok {
					if payload["type"] == "task_complete" {
						continue
					}
					if payload["role"] == "assistant" {
						payload["phase"] = "final_answer"
					}
				}
				if message, ok := record["message"].(map[string]any); ok && record["type"] == "assistant" {
					delete(message, "stop_reason")
				}
				if err := json.NewEncoder(&records).Encode(record); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(source.NativeSessionPath, records.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := store.db.Exec(`UPDATE sessions SET status=? WHERE id=?`, chatmodel.StatusRunning, source.ID); err != nil {
				t.Fatal(err)
			}
			if err := app.Close(); err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := OpenStore(store.Root())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = reopened.Close() })
			if err := reopened.SetInterrupted(); err != nil {
				t.Fatal(err)
			}
			runner := newTestRunner(t)
			runner.ConfigureBinaries(agentBinaries(mustAgents(t, reopened)))
			app = NewApp(reopened, runner, "", "")
			t.Cleanup(func() { _ = app.Close() })
			chat, ok := reopened.Get(source.ID)
			if !ok || chat.Status != chatmodel.StatusInterrupted || len(chat.Turns) != 1 || chat.Turns[0].Status == chatmodel.StatusRunning || chat.Turns[0].Reply == "" {
				t.Fatalf("回复必须在恢复后显示为非运行状态：%+v", chat)
			}
			if backend == chatmodel.BackendCodex && chat.Turns[0].Status != chatmodel.StatusInterrupted {
				t.Fatal("Codex 未落盘完成标记的回复应显示为中断")
			}
			fork, err := app.forkNativeChat(t.Context(), chat, chatmodel.CodexOptions{}, chat.UserID, chat.Turns[0].ID)
			if err != nil {
				t.Fatal("已恢复的回复必须允许分叉", err)
			}
			if fork.ID == chat.ID || fork.NativeSessionID == chat.NativeSessionID {
				t.Fatal("分叉必须创建独立会话")
			}
			if backend == chatmodel.BackendClaude && (len(fork.Turns) != 1 || fork.Turns[0].Reply != chat.Turns[0].Reply) {
				t.Fatalf("分叉丢失已落盘回复：%+v", fork.Turns)
			}
			if backend == chatmodel.BackendCodex && (fixtureCount(t, fixture, "thread/fork") != 1 || fixtureCount(t, fixture, "turn/start") != 0) {
				t.Fatal("恢复后的分叉不能启动推理")
			}
			after, err := os.ReadFile(source.NativeSessionPath)
			if err != nil || !bytes.Equal(after, records.Bytes()) {
				t.Fatal("分叉改写了中断的源转录", err)
			}
		})
	}
}

func TestNativeForkDoesNotReplaceActiveTurnControl(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude} {
		t.Run(string(backend), func(t *testing.T) {
			_, app, chat, fixture := nativeForkRegressionSource(t, backend)
			app.turnMu.Lock()
			_, control := app.registerTurn(t.Context(), chat.ID, chatmodel.NewID())
			app.turnMu.Unlock()
			defer app.releaseTurn(chat.ID, control)
			if _, err := app.forkNativeChat(t.Context(), chat, chatmodel.CodexOptions{}, chat.UserID, chat.Turns[0].ID); err == nil {
				t.Fatal("不能分叉仍有真实运行请求的聊天")
			}
			app.turnMu.Lock()
			unchanged := app.activeTurns[chat.ID] == control && app.runningTurns == 1
			app.turnMu.Unlock()
			if !unchanged {
				t.Fatal("分叉替换了运行请求")
			}
			if backend == chatmodel.BackendCodex && fixtureCount(t, fixture, "thread/fork") != 0 {
				t.Fatal("运行期间调用了原生分叉")
			}
		})
	}
}

func TestCodexNativeForkUsesAPIBoundary(t *testing.T) {
	for _, tc := range []struct {
		name       string
		count, at  int
		unreadable bool
		attributed bool
	}{
		{name: "paged", count: 150, at: 5},
		{name: "unreadable-newest", count: 2, at: 1, unreadable: true},
		{name: "unreadable-paged", count: 150, at: 5, unreadable: true},
		{name: "unreadable-attributed-page", count: 150, at: 5, unreadable: true, attributed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, app, source, fixture := nativeForkRegressionSource(t, chatmodel.BackendCodex)
			before, err := os.ReadFile(source.NativeSessionPath)
			if err != nil {
				t.Fatal(err)
			}
			fake := &fakeCodexHistory{count: tc.count}
			store.codexHistory.close()
			store.codexHistory.reader, store.codexHistory.binary = fake, fixture.Binary
			if tc.unreadable {
				if err := os.Chmod(source.NativeSessionPath, 0000); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(source.NativeSessionPath, 0600) })
				file, err := store.openNativeTranscript(t.Context(), source, true)
				if file != nil {
					_ = file.Close()
				}
				if !errors.Is(err, os.ErrPermission) {
					t.Skipf("当前环境未产生文件读取权限错误：%v", err)
				}
			}
			chat, ok := store.Get(source.ID)
			if !ok || !readNatively(chat) || len(chat.Turns) == 0 {
				t.Fatalf("原生 API 应保持可读：%+v", chat.History)
			}
			cookie, csrf := loginRequest(t, app, "fork-regression")
			path := "/api/chats/" + chat.ID + "/fork"
			for _, invalid := range []string{"unknown-turn", historyTurnID("other-chat", "turn-001")} {
				payload, _ := json.Marshal(map[string]string{"backend": "codex", "turn_id": invalid})
				response := apiRequest(app, "POST", path, string(payload), cookie, csrf)
				if response.Code != 409 || fixtureCount(t, fixture, "thread/fork") != 0 {
					t.Fatalf("无效边界必须在原生分叉前拒绝：%d %s", response.Code, response.Body.String())
				}
			}
			native := fmt.Sprintf("turn-%03d", tc.at)
			turnID := historyTurnID(chat.ID, native)
			if tc.attributed {
				turnID = chatmodel.NewID()
				if _, err := store.db.Exec(`INSERT INTO turn_actors(session_id,turn_id,user_id,native_session_id,native_turn_id,started_at) VALUES(?,?,?,?,?,0)`, chat.ID, turnID, chat.UserID, chat.NativeSessionID, native); err != nil {
					t.Fatal(err)
				}
				foreign := chatmodel.NewID()
				if _, err := store.db.Exec(`INSERT INTO turn_actors(session_id,turn_id,user_id,native_session_id,native_turn_id,started_at) VALUES(?,?,?,?,?,0)`, chat.ID, foreign, chat.UserID, "another-native-session", native); err != nil {
					t.Fatal(err)
				}
				payload, _ := json.Marshal(map[string]string{"backend": "codex", "turn_id": foreign})
				if response := apiRequest(app, "POST", path, string(payload), cookie, csrf); response.Code != 409 {
					t.Fatal("不能借用另一个原生会话的归属映射", response.Code)
				}
			}
			payload, _ := json.Marshal(map[string]string{"backend": "codex", "turn_id": turnID})
			response := apiRequest(app, "POST", path, string(payload), cookie, csrf)
			if response.Code != 201 {
				t.Fatal(response.Code, response.Body.String())
			}
			if fixtureCount(t, fixture, "thread/fork") != 1 || fixtureCount(t, fixture, "turn/start") != 0 {
				t.Fatal("API 历史边界分叉必须只调用无推理的原生操作")
			}
			for _, entry := range fixtureLog(t, fixture) {
				if entry["method"] == "thread/fork" {
					params := entry["value"].(map[string]any)["params"].(map[string]any)
					if params["threadId"] != chat.NativeSessionID || params["lastTurnId"] != native {
						t.Fatalf("原生分叉的会话或轮次错误：%+v", params)
					}
				}
			}
			if err := os.Chmod(source.NativeSessionPath, 0600); err != nil {
				t.Fatal(err)
			}
			after, err := os.ReadFile(source.NativeSessionPath)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("API 分叉改写了源 rollout", err)
			}
		})
	}
}
