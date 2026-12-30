package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestDSHHistoryRevisionStream(t *testing.T) {
	for _, empty := range []bool{false, true} {
		t.Run(map[bool]string{false: "turn", true: "empty-snapshot"}[empty], func(t *testing.T) {
			store := testStore(t)
			chat := dshWorkspaceChat(t, store)
			runner := &workspaceDSHRunner{}
			app := NewApp(store, runner, "", "")
			t.Cleanup(func() { app.Close() })
			if _, err := app.runTurn(t.Context(), chat.ID, "initial prompt", nil); err != nil {
				t.Fatal(err)
			}
			cookie, _ := loginRequest(t, app, "dsh-owner")
			ctx, cancel := context.WithCancel(t.Context())
			request := localRequest("GET", "/api/chats/"+chat.ID+"/events?dsh_native=1&agent_profiles=1", nil).WithContext(ctx)
			request.AddCookie(cookie)
			stream, done := newStreamRecorder(), make(chan struct{})
			go func() { defer close(done); app.ServeHTTP(stream, request) }()
			defer func() { cancel(); <-done }()
			event, initial := readChatStreamFrame(t, stream)
			if event != "snapshot" || initial.NativeHistory == nil || initial.NativeHistory.Version != "header:1" {
				t.Fatalf("initial native version missing: %s %+v", event, initial.NativeHistory)
			}
			runner.dshMu.Lock()
			runner.history.Version = "header:2"
			if empty {
				runner.history.Turns, runner.history.Parts = []chatmodel.Turn{}, []chatmodel.Part{}
			} else {
				runner.history.Parts = ownedParts(runner.history.Parts)
				runner.history.Parts[1].Text = "short replacement"
			}
			runner.dshMu.Unlock()
			if err := store.touchSession(chat.ID); err != nil {
				t.Fatal(err)
			}
			for range 4 {
				event, revised := readChatStreamFrame(t, stream)
				if event == "metadata" {
					continue
				}
				want := "turn"
				if empty {
					want = "snapshot"
				}
				if event != want || revised.NativeHistory == nil || revised.NativeHistory.Version != "header:2" || revised.Transcript.SourceID != initial.Transcript.SourceID {
					t.Fatalf("missing authoritative revision: %s %+v", event, revised)
				}
				if empty && (len(revised.Turns) != 0 || len(revised.Transcript.Parts) != 0) {
					t.Fatalf("empty replacement revived history: %+v", revised)
				}
				if !empty && revised.Transcript.Parts[len(revised.Transcript.Parts)-1].Text != "short replacement" {
					t.Fatalf("old body survived: %+v", revised.Transcript)
				}
				return
			}
			t.Fatal("revision body was not sent")
		})
	}
}

func TestLiveToolProjectionReplayIsIdempotent(t *testing.T) {
	t.Parallel()
	call := chatmodel.Part{ID: "call", Role: "assistant", Kind: "tool_use", Name: "read", Text: `{"path":"file.go"}`, Replace: true,
		Native: &chatmodel.ToolNative{Status: chatmodel.ToolCompleted}}
	result := chatmodel.Part{ID: "call", Role: "tool", Kind: "tool_result", Text: "complete result", Images: []string{"data:image/png;base64,AA=="}, Replace: true,
		Native: &chatmodel.ToolNative{Status: chatmodel.ToolCompleted}}
	turn := chatmodel.Turn{}
	for range 3 {
		for _, part := range []chatmodel.Part{call, result} {
			if !updateTurnTool(&turn, part) {
				appendTurnPart(&turn, part)
			}
		}
	}
	if len(turn.Parts) != 2 || turn.Parts[0].Text != call.Text || turn.Parts[1].Text != result.Text || len(turn.Parts[1].Images) != 1 {
		t.Fatalf("complete replay lost arguments or duplicated results: %+v", turn.Parts)
	}
	before := ownedParts(turn.Parts)
	if updateTurnTool(&turn, chatmodel.Part{ID: "call", Role: "user", Kind: "tool_use", Text: "wrong role", Replace: true}) || !reflect.DeepEqual(before, turn.Parts) {
		t.Fatal("tool update crossed role identity")
	}
	if !updateTurnTool(&turn, chatmodel.Part{ID: "call", Kind: "tool_use", Native: &chatmodel.ToolNative{Status: chatmodel.ToolFailed}}) || turn.Parts[0].Text != call.Text {
		t.Fatal("legacy partial call completion lost its arguments")
	}
}

type dshHistoryIdentityRunner struct{ *workspaceDSHRunner }

func (r *dshHistoryIdentityRunner) Run(ctx context.Context, q agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	for _, event := range r.events {
		if event.History == nil {
			continue
		}
		for i := range event.History.Parts {
			if event.History.Parts[i].ID == "input" {
				event.History.Parts[i].ClientMessageID = "spool-" + q.TurnID
			}
		}
	}
	return r.workspaceDSHRunner.Run(ctx, q, emit)
}

func TestDSHHistoryReplacementRebasesLiveSnapshot(t *testing.T) {
	store := testStore(t)
	chat := dshWorkspaceChat(t, store)
	runner := &dshHistoryIdentityRunner{workspaceDSHRunner: &workspaceDSHRunner{}}
	app := NewApp(store, runner, "", "")
	t.Cleanup(func() { app.Close() })
	directory, err := store.sessionDirectory(chat)
	if err != nil {
		t.Fatal(err)
	}
	parts := []chatmodel.Part{{ID: "historic", Role: "assistant", Kind: "text", Text: "revised history"},
		{ID: "input", Role: "user", Kind: "text", Text: "prompt"}, {ID: "answer", Role: "assistant", Kind: "text", Text: "short"}}
	history := agent.DSHHistory{SessionID: "session:opaque/one", WorkingDirectory: directory, Version: "header:9", Status: "available", Parts: parts,
		Turns: []chatmodel.Turn{{ID: "older", PartStart: 0, InputEnd: 0, PartEnd: 1, Status: chatmodel.StatusCompleted},
			{ID: "dsh:turn/one", PartStart: 1, InputEnd: 2, PartEnd: 3, Status: chatmodel.StatusRunning}}}
	runner.events = []agent.AgentEvent{{Type: "history", TurnID: "dsh:turn/one", History: &history},
		{Type: "part", Part: &chatmodel.Part{ID: "answer", Role: "assistant", Kind: "text", Text: "short", Replace: true}}}
	replacements := 0
	_, err = app.runTurn(t.Context(), chat.ID, "prompt", func(event agent.AgentEvent) error {
		if event.Type != "history" && event.Type != "part" {
			return nil
		}
		meta, _ := store.getSession(chat.ID)
		// A fresh read can still describe the previous native surface. The
		// in-memory body must retain the matching runner revision.
		meta.Transcript = chatmodel.Transcript{SourceID: "stale", Parts: []chatmodel.Part{{Text: "obsolete"}}}
		meta.NativeHistory = &chatmodel.NativeHistorySource{Version: "header:1"}
		snapshot := app.snapshot(meta)
		if snapshot.NativeHistory == nil || snapshot.NativeHistory.Version != history.Version || snapshot.History != nil || len(snapshot.Turns) != 2 || len(snapshot.Transcript.Parts) != 3 || snapshot.Transcript.Parts[0].Text != "revised history" || snapshot.Transcript.Parts[2].Text != "short" {
			t.Fatalf("live projection did not replace its historical baseline: %+v", snapshot)
		}
		live := snapshot.Turns[1]
		if live.NativeTurnID != "dsh:turn/one" || live.Status != chatmodel.StatusRunning || live.PartStart != 1 || live.InputEnd != 2 || live.PartEnd != 3 || live.ID == "dsh:turn/one" {
			t.Fatalf("local running identity or ranges changed: %+v", live)
		}
		replacements++
		return nil
	})
	if err != nil || replacements != 2 {
		t.Fatalf("replacement execution: %d %v", replacements, err)
	}
}

type dshBridgeShutdownRunner struct {
	workspaceDSHRunner
	beforeFailure func()
}

func (r *dshBridgeShutdownRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	if request.NativeSessionID != "" {
		// 测试 runner 不模拟工具桥接，只验证后续正常输入和原生历史。
		request.MCP = nil
		return r.workspaceDSHRunner.Run(ctx, request, emit)
	}
	state, err := r.DSHPrepare(ctx, request)
	if err != nil {
		return agent.AgentResult{}, err
	}
	if err := emit(agent.AgentEvent{Type: "session", SessionID: state.NativeSessionID, WorkingDirectory: request.WorkingDirectory, AgentState: state}); err != nil {
		return agent.AgentResult{}, err
	}
	if r.beforeFailure != nil {
		r.beforeFailure()
	}
	return agent.AgentResult{SessionID: state.NativeSessionID, AgentState: state, DSHInputNotSubmitted: true},
		&agent.DSHMCPBridgeError{Code: "bridge_disposed", Message: "DSH MCP bridge is shutting down"}
}

func dshFirstMessageHTTP(t *testing.T, app *App) func(string, string, string, int) chatmodel.Session {
	t.Helper()
	cookie, csrf := loginRequest(t, app, "dsh-owner")
	return func(method, path, body string, status int) chatmodel.Session {
		t.Helper()
		r := localRequest(method, path, strings.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: status=%d body=%s", method, path, w.Code, w.Body)
		}
		var chat chatmodel.Session
		if err := json.NewDecoder(w.Body).Decode(&chat); err != nil {
			t.Fatal(err)
		}
		return chat
	}
}

func sendDSHFirstMessage(t *testing.T, app *App, projectID string, request func(string, string, string, int) chatmodel.Session) chatmodel.Session {
	t.Helper()
	chat := request(http.MethodPost, "/api/chats", `{"project_id":"`+projectID+`","backend":"deepseek-harness"}`, http.StatusCreated)
	path := "/api/chats/" + chat.ID
	request(http.MethodPost, path+"/messages", `{"message":"first prompt","backend":"deepseek-harness"}`, http.StatusAccepted)
	app.turns.Wait()
	chat = request(http.MethodGet, path, "", http.StatusOK)
	if chat.NativeHistory == nil || chat.NativeHistory.Status != "available" {
		t.Fatalf("未能读取首发后的原生历史：%+v", chat.NativeHistory)
	}
	return chat
}

func TestDSHInstalledFirstMessageHTTP(t *testing.T) {
	binary := os.Getenv("SPOOL_DSH_TEST_BIN")
	if binary == "" {
		t.Skip("设置 SPOOL_DSH_TEST_BIN 以验证真实 DSH 首发")
	}
	intelligentUIAgentPrivateEnvironment(t)
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var payload struct{ Messages, Tools json.RawMessage }
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		// DSH 首发还会独立请求会话标题，只有对话请求携带工具。
		if len(payload.Tools) == 0 {
			intelligentUIWriteMessages(w, "deepseek-flash", "title", "", nil, "Test title")
			return
		}
		if !strings.Contains(string(payload.Tools), "spool_code_mode") || !strings.Contains(string(payload.Messages), "first prompt") {
			t.Error("模型没有收到首条输入或已授权的 Code Mode 工具")
		}
		calls.Add(1)
		intelligentUIWriteMessages(w, "deepseek-flash", "msg-1", "", nil, "first reply")
	}))
	t.Cleanup(provider.Close)
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")
	store := testStore(t)
	seed := dshWorkspaceChat(t, store)
	settings := DefaultSettings()
	settings.DSHMCPBridgeEnabled = true
	if err := store.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	runner := agent.NewRunner(nil, nil)
	runner.ConfigureDSH(binary, "")
	runner.ConfigureDSHMCPBridge(true)
	app := NewApp(store, runner, "", "")
	t.Cleanup(func() { app.Close() })
	chat := sendDSHFirstMessage(t, app, seed.ProjectID, dshFirstMessageHTTP(t, app))
	parts := chat.Transcript.Parts
	if calls.Load() != 1 || chat.Status != chatmodel.StatusCompleted || len(chat.Turns) != 1 || len(parts) != 2 ||
		parts[0].Role != "user" || parts[0].Text != "first prompt" || parts[1].Role != "assistant" || parts[1].Text != "first reply" {
		t.Fatalf("首发应只提交一次并返回原生回复：calls=%d status=%s turns=%+v parts=%+v", calls.Load(), chat.Status, chat.Turns, parts)
	}
}

func TestDSHFirstMessageRemainsVisibleWhenBridgeShutsDown(t *testing.T) {
	store := testStore(t)
	seed := dshWorkspaceChat(t, store)
	app := NewApp(store, &dshBridgeShutdownRunner{}, "", "")
	t.Cleanup(func() { app.Close() })
	request := dshFirstMessageHTTP(t, app)
	chat := sendDSHFirstMessage(t, app, seed.ProjectID, request)
	path := "/api/chats/" + chat.ID
	if chat.Status != chatmodel.StatusFailed || len(chat.Turns) != 1 || !strings.Contains(chat.Turns[0].Error, "bridge_disposed") ||
		chat.Turns[0].PartStart != 0 || chat.Turns[0].InputEnd != 1 || chat.Turns[0].PartEnd != 1 ||
		len(chat.Transcript.Parts) != 1 || chat.Transcript.Parts[0].Role != "user" || chat.Transcript.Parts[0].Text != "first prompt" {
		t.Fatalf("首条发送失败应保留用户气泡和原因：status=%s turns=%+v parts=%+v", chat.Status, chat.Turns, chat.Transcript.Parts)
	}
	stored, _ := store.Get(chat.ID)
	if len(stored.Transcript.Parts) != 0 {
		t.Fatalf("原生历史不应记录未提交的消息：%+v", stored.Transcript.Parts)
	}
	request(http.MethodPost, path+"/messages", `{"message":"second prompt","backend":"deepseek-harness"}`, http.StatusAccepted)
	app.turns.Wait()
	chat = request(http.MethodGet, path, "", http.StatusOK)
	if chat.Status != chatmodel.StatusCompleted || len(chat.Turns) != 1 || len(chat.Transcript.Parts) != 2 ||
		chat.Transcript.Parts[0].Text != "second prompt" || chat.Transcript.Parts[1].Text != "native reply" {
		t.Fatalf("第二条消息应正常完成，不应重发第一条：status=%s turns=%d parts=%+v", chat.Status, len(chat.Turns), chat.Transcript.Parts)
	}
}

func TestDSHFirstMessageFailureStreamSettlementIsAtomic(t *testing.T) {
	store := testStore(t)
	chat := dshWorkspaceChat(t, store)
	ready, finish := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(finish) }) }
	runner := &dshBridgeShutdownRunner{beforeFailure: func() { close(ready); <-finish }}
	app := NewApp(store, runner, "", "")
	t.Cleanup(func() { release(); app.Close() })
	cookie, _ := loginRequest(t, app, "dsh-owner")
	ctx, cancel := context.WithCancel(t.Context())
	request := localRequest("GET", "/api/chats/"+chat.ID+"/events?dsh_native=1&agent_profiles=1", nil).WithContext(ctx)
	request.AddCookie(cookie)
	stream, streamDone := newStreamRecorder(), make(chan struct{})
	go func() { defer close(streamDone); app.ServeHTTP(stream, request) }()
	defer func() { cancel(); <-streamDone }()
	if event, initial := readChatStreamFrame(t, stream); event != "snapshot" || len(initial.Transcript.Parts) != 0 {
		t.Fatalf("首帧应为空历史：%s %+v", event, initial.Transcript)
	}
	runDone := make(chan error, 1)
	go func() { _, err := app.runTurn(t.Context(), chat.ID, "first prompt", nil); runDone <- err }()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("首发准备没有完成")
	}
	for {
		event, running := readChatStreamFrame(t, stream)
		if event == "turn" && running.Status == chatmodel.StatusRunning {
			break
		}
	}
	// 暂停终态通知，确定性地覆盖 SQLite 已提交而 FinishTurn 尚未返回的窗口。
	store.changes.mu.Lock()
	locked := true
	defer func() {
		if locked {
			store.changes.mu.Unlock()
		}
	}()
	release()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		metadata, ok := store.getSession(chat.ID)
		if ok && metadata.Status == chatmodel.StatusFailed {
			break
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatal("首发终态未提交")
		}
	}
	// Running SSE 已启用帧计时器；旧实现会在此读到没有失败输入的终态。
	unlocked := make(chan struct{})
	time.AfterFunc(150*time.Millisecond, func() { store.changes.mu.Unlock(); close(unlocked) })
	locked = false
	defer func() { <-unlocked }()
	for {
		event, settled := readChatStreamFrame(t, stream)
		if event == "metadata" || settled.Status != chatmodel.StatusFailed {
			continue
		}
		if event != "turn" || len(settled.Transcript.Parts) != 1 || settled.Transcript.Parts[0].Text != "first prompt" {
			t.Fatalf("终态帧必须同时保留失败输入：%s %+v", event, settled)
		}
		break
	}
	if err := <-runDone; err == nil {
		t.Fatal("首发不应成功")
	}
}

func TestDSHUnsubmittedSnapshotRefreshesFirstBinding(t *testing.T) {
	store := testStore(t)
	seed := dshWorkspaceChat(t, store)
	app := NewApp(store, &dshBridgeShutdownRunner{}, "", "")
	t.Cleanup(func() { app.Close() })
	chat := sendDSHFirstMessage(t, app, seed.ProjectID, dshFirstMessageHTTP(t, app))
	// GET 在首发绑定之前取得元数据，原生读取完成时回合已经失败。
	stale := chatmodel.Session{ID: chat.ID, Backend: chatmodel.BackendDSH, Status: chatmodel.StatusRunning}
	got := app.snapshotForViewer(stale, chat.UserID)
	if got.CanControl == nil || !*got.CanControl || got.CanEdit == nil || !*got.CanEdit || got.CanStop == nil || !*got.CanStop {
		t.Fatalf("重读后的查看者能力缺失：%+v", got)
	}
	if got.Status != chatmodel.StatusFailed || got.UpdatedAt < chat.UpdatedAt || len(got.Transcript.Parts) != 1 || got.Transcript.Parts[0].Text != "first prompt" {
		t.Fatalf("在途快照必须重读首发绑定并保留失败输入：%+v", got)
	}
}

func TestDSHUnsubmittedOverlayKeepsAttemptSource(t *testing.T) {
	store := testStore(t)
	t.Setenv("DSH_HOME", t.TempDir())
	chat := chatmodel.Session{ID: "chat", NativeSessionID: "native", Backend: chatmodel.BackendDSH, UpdatedAt: 2, Status: chatmodel.StatusFailed}
	environment := store.dshSourceEnvironment()
	originalSource := store.dshHistorySourceID(chat.ID, chat.NativeSessionID)
	t.Setenv("DSH_HOME", t.TempDir())
	changedSource := store.dshHistorySourceID(chat.ID, chat.NativeSessionID)
	source := store.dshUnsubmittedSource(chat, agent.AgentResult{SessionID: chat.NativeSessionID}, environment)
	finished := completedTurn{dshUnsubmittedSource: &source, turn: chatmodel.Turn{ID: "failed", Status: chatmodel.StatusFailed,
		FinishedAt: 1, InputEnd: 1, Parts: []chatmodel.Part{{Role: "user", Kind: "text", Text: "first prompt"}}}}
	chat.NativeHistory = &chatmodel.NativeHistorySource{SourceID: changedSource, Status: "available"}
	if got, used := mergeCompletedTurn(chat, finished); used || len(got.Transcript.Parts) != 0 {
		t.Fatalf("失败输入不能叠加到变更后的来源：used=%v parts=%+v", used, got.Transcript.Parts)
	}
	chat.NativeHistory.SourceID = originalSource
	if got, used := mergeCompletedTurn(chat, finished); !used || len(got.Transcript.Parts) != 1 || got.Transcript.Parts[0].Text != "first prompt" {
		t.Fatalf("同一来源应保留失败输入：used=%v parts=%+v", used, got.Transcript.Parts)
	}
}

func TestDSHUnsubmittedOverlayRespectsNativeBoundary(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*chatmodel.Session, *completedTurn)
		want   bool
	}{
		{"same history", func(*chatmodel.Session, *completedTurn) {}, true},
		{"stale metadata", func(chat *chatmodel.Session, _ *completedTurn) {
			chat.UpdatedAt, chat.Status = 1, chatmodel.StatusRunning
		}, true},
		{"changed stale source", func(chat *chatmodel.Session, _ *completedTurn) {
			chat.UpdatedAt = 1
			chat.NativeHistory.SourceID = "other-source"
		}, false},
		{"title revision", func(chat *chatmodel.Session, _ *completedTurn) { chat.NativeHistory.Version = "header:2" }, true},
		{"new native input", func(chat *chatmodel.Session, _ *completedTurn) {
			chat.Transcript.Parts = append(chat.Transcript.Parts, chatmodel.Part{Role: "user", Kind: "text", Text: "new input"})
		}, false},
		{"replaced native tail", func(chat *chatmodel.Session, _ *completedTurn) { chat.Turns[0].NativeTurnID = "native-b" }, false},
		{"advanced journal", func(chat *chatmodel.Session, finished *completedTurn) {
			finished.nativeHistory = &chatmodel.NativeHistorySource{SourceID: "source", DSHState: &chatmodel.DSHHistoryState{Cursor: 1}}
			chat.NativeHistory.DSHState = &chatmodel.DSHHistoryState{Cursor: 2}
		}, false},
		{"new local lifecycle", func(chat *chatmodel.Session, _ *completedTurn) {
			chat.UpdatedAt, chat.Status = 3, chatmodel.StatusCompleted
		}, false},
		{"empty first history", func(chat *chatmodel.Session, finished *completedTurn) {
			chat.Transcript.Parts, chat.Turns = nil, nil
			finished.turn.PartStart, finished.turn.InputEnd, finished.dshUnsubmittedTail = 0, 1, ""
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "source"
			finished := completedTurn{dshUnsubmittedSource: &source, dshUnsubmittedTail: "native-a", turn: chatmodel.Turn{
				ID: "failed", Status: chatmodel.StatusFailed, FinishedAt: 2, PartStart: 2, InputEnd: 3,
				Parts: []chatmodel.Part{{Role: "user", Kind: "text", Text: "failed input"}},
			}}
			chat := chatmodel.Session{Backend: chatmodel.BackendDSH, NativeSessionID: "native", UpdatedAt: 2, Status: chatmodel.StatusFailed,
				NativeHistory: &chatmodel.NativeHistorySource{SourceID: source, Version: "header:1", Status: "available"},
				Transcript:    chatmodel.Transcript{Parts: []chatmodel.Part{{Role: "user", Kind: "text", Text: "previous input"}, {Role: "assistant", Kind: "text", Text: "previous reply"}}},
				Turns:         []chatmodel.Turn{{ID: "local-a", NativeTurnID: "native-a", Status: chatmodel.StatusCompleted, InputEnd: 1, PartEnd: 2}},
			}
			tc.change(&chat, &finished)
			before := len(chat.Transcript.Parts)
			got, used := mergeCompletedTurn(chat, finished)
			if used != tc.want {
				t.Fatalf("失败输入与原生边界不一致：used=%v want=%v chat=%+v", used, tc.want, got)
			}
			if used && (got.Status != chatmodel.StatusFailed || got.UpdatedAt < finished.turn.FinishedAt || len(got.Transcript.Parts) != before+1 || got.Transcript.Parts[before].Text != "failed input") {
				t.Fatalf("未提交失败输入没有正确结算：%+v", got)
			}
			if !used && !reflect.DeepEqual(chat, got) {
				t.Fatalf("过时失败修改了原生快照：before=%+v after=%+v", chat, got)
			}
		})
	}
}

func TestDSHHistoryRevisionRetiresCompletedOverlay(t *testing.T) {
	t.Parallel()
	live := chatmodel.Turn{ID: "local", Status: chatmodel.StatusCompleted, PartStart: 0, InputEnd: 1, PartEnd: 2,
		Prompt: "prompt", Reply: "long previous reply", Parts: []chatmodel.Part{{Role: "user", Kind: "text", Text: "prompt"}, {Role: "assistant", Kind: "text", Text: "long previous reply"}}}
	origin := &chatmodel.NativeHistorySource{SourceID: "stable", Version: "header:1", Status: "available"}
	native := chatmodel.Session{Backend: chatmodel.BackendDSH, NativeHistory: &chatmodel.NativeHistorySource{SourceID: "stable", Version: "header:2", Status: "available"},
		Turns:      []chatmodel.Turn{{ID: "local", Status: chatmodel.StatusCompleted, PartStart: 0, InputEnd: 1, PartEnd: 2, Prompt: "prompt", Reply: "short"}},
		Transcript: chatmodel.Transcript{Parts: []chatmodel.Part{{Role: "user", Kind: "text", Text: "prompt"}, {Role: "assistant", Kind: "text", Text: "short"}}}}
	got, used := mergeCompletedTurn(native, completedTurn{turn: live, spans: 1, nativeHistory: origin})
	if used || !reflect.DeepEqual(got, native) {
		t.Fatal("completed overlay restored the retired native version")
	}
	native.NativeHistory = origin
	if got, used := mergeCompletedTurn(native, completedTurn{turn: live, spans: 1, nativeHistory: origin}); !used || got.Transcript.Parts[1].Text != live.Reply {
		t.Fatal("same revision lost the bridge to its final native write")
	}
}
