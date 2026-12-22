package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func nativeSyncChat(t *testing.T) (*Store, chatmodel.Session, string) {
	t.Helper()
	s, u, p, source, path := nativeAgyStore(t, 1)
	chat, err := s.bindAntigravityHistory(t.Context(), u.ID, p.ID, source.ID, source.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s, chat, path
}

func nativeSyncBegin(t *testing.T, s *Store, chat chatmodel.Session, prompt string) chatmodel.Turn {
	t.Helper()
	turn, err := s.BeginTurn(chat.ID, prompt)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.captureAntigravityTurn(t.Context(), chat.ID, turn.ID); err != nil {
		t.Fatal(err)
	}
	return turn
}

func nativeSyncEvent(chat chatmodel.Session, turn chatmodel.Turn, entity, text string) agent.ACPChatEvent {
	return agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: chat.NativeSessionID, SessionID: chat.NativeSessionID, Generation: "live", TurnID: turn.ID, EntityID: entity,
		Event: agent.AgentEvent{Part: &chatmodel.Part{ID: "display-" + entity, Kind: "text", Role: "assistant", Text: text}}}
}

func nativeSyncWrite(t *testing.T, path string, steps map[int64][]byte) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for index, body := range steps {
		if _, err = db.Exec(`INSERT OR REPLACE INTO steps VALUES(?,?)`, index, body); err != nil {
			t.Fatal(err)
		}
	}
}

func TestACPNativeHandoffWaitsForLatestBodyAndCompleteSnapshot(t *testing.T) {
	s, chat, path := nativeSyncChat(t)
	turn := nativeSyncBegin(t, s, chat, "prompt")
	event := nativeSyncEvent(chat, turn, "step-13", "answer")
	if err := s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	first, _ := s.Get(chat.ID)
	nativeSyncWrite(t, path, map[int64][]byte{10: nativeAgyStep(19, "prompt"), 13: append(nativeAgyStep(20, "answer"), 4<<3, 3)})
	// 已有 terminal 不表示稍后到达的实时尾部也已落盘。
	event.Event.Part.Text = " tail"
	if err := s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTurn(chat.ID, turn.ID, agent.AgentResult{SessionID: chat.NativeSessionID}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(chat.ID)
	if len(got.Turns) != 2 || got.Turns[1].Reply != "answer tail" || got.NativeHistory.Status != "pending" || got.Transcript.SourceID != first.Transcript.SourceID {
		t.Fatal("提前接管或原生追加改变实时批次来源", got.Turns, got.NativeHistory)
	}
	nativeSyncWrite(t, path, map[int64][]byte{13: append(nativeAgyStep(20, "answer tail"), 4<<3, 3), 99: {0xff}})
	got, _ = s.Get(chat.ID)
	if got.NativeHistory.Status != "partial" || got.Turns[1].Reply != "answer tail" {
		t.Fatal("部分快照释放正文或被 pending 掩盖", got.NativeHistory)
	}
	if _, ok := s.runtimeTurn(chat.ID); !ok {
		t.Fatal("部分快照释放了实时正文")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`DELETE FROM steps WHERE idx=99`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(chat.ID)
	if len(got.Turns) != 2 || got.Turns[1].ID != turn.ID || got.Turns[1].UserID != chat.UserID || got.Transcript.Source != "antigravity-native" || got.Transcript.SourceID == first.Transcript.SourceID {
		t.Fatal("完整原生正文没有原子接管", got.Turns, got.Transcript.Source)
	}
	if _, ok := s.runtimeTurn(chat.ID); ok {
		t.Fatal("接管后仍保留 runtime")
	}
	assertNoStoredHistoryBodyTables(t, s)
}

func TestACPNativeLaterConfirmedTurnStaysVisibleBehindUnmappedBatch(t *testing.T) {
	s, chat, path := nativeSyncChat(t)
	first := nativeSyncBegin(t, s, chat, "first")
	if err := s.saveACPEvent(nativeSyncEvent(chat, first, "anonymous", "first reply")); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTurn(chat.ID, first.ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	nativeSyncWrite(t, path, map[int64][]byte{10: nativeAgyStep(19, "first"), 13: append(nativeAgyStep(20, "first reply"), 4<<3, 3)})
	second := nativeSyncBegin(t, s, chat, "second")
	if err := s.saveACPEvent(nativeSyncEvent(chat, second, "step-23", "second reply")); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTurn(chat.ID, second.ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	nativeSyncWrite(t, path, map[int64][]byte{20: nativeAgyStep(19, "second"), 23: append(nativeAgyStep(20, "second reply"), 4<<3, 3)})
	got, _ := s.Get(chat.ID)
	if len(got.Turns) != 3 || got.Turns[1].ID != first.ID || got.Turns[2].ID != second.ID || got.Turns[2].Reply != "second reply" || got.NativeHistory.Status != "complete" {
		t.Fatal("较早未映射批次隐藏了已确认的后续正文", got.Turns, got.NativeHistory)
	}
	native, err := s.readHistoryContext(context.WithValue(t.Context(), antigravityNativeViewKey{}, true), got)
	if err != nil || len(native.Turns) != 3 || native.Turns[1].UserID != "" || native.Turns[2].UserID != chat.UserID {
		t.Fatal("原生独立视图错误归属或丢失回合", native.Turns, err)
	}
	s.mu.Lock()
	_, retained := s.acpMemory[chat.ID].turns[first.ID]
	s.mu.Unlock()
	if !retained {
		t.Fatal("显式读取销毁了未确认的正文")
	}
	got, _ = s.Get(chat.ID)
	if len(got.Turns) != 3 || got.Transcript.Source != "antigravity-native" || got.Turns[1].UserID != "" {
		t.Fatal("后续快照恢复了旧实时批次", got.Turns, got.Transcript.Source)
	}
}

func TestACPNativeMessageEvidenceRejectsReplayChildBackgroundAndObsoleteGeneration(t *testing.T) {
	s, chat, _ := nativeSyncChat(t)
	turn := nativeSyncBegin(t, s, chat, "prompt")
	base := nativeSyncEvent(chat, turn, "step-13", "reply")
	for _, change := range []func(*agent.ACPChatEvent){
		func(e *agent.ACPChatEvent) { e.Replay = true },
		func(e *agent.ACPChatEvent) { e.SessionID = "child" },
		func(e *agent.ACPChatEvent) { e.TurnID = "" },
		func(e *agent.ACPChatEvent) { e.EntityID = "step-013" },
	} {
		event := base
		change(&event)
		if err := s.saveACPEvent(event); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM acp_native_messages WHERE chat_id=?`, chat.ID).Scan(&count); err != nil || count != 0 {
		t.Fatal("无前台身份的事件提供了绑定证据", count, err)
	}
	// 上面的后台实体已经固定 owner；有效前台消息必须使用新的身份。
	base.EntityID, base.Event.Part.ID = "step-17", "display-step-17"
	if err := s.saveACPEvent(base); err != nil {
		t.Fatal(err)
	}
	newGeneration := base
	newGeneration.Generation, newGeneration.Event.Part = "new", nil
	if err := s.saveACPEvent(newGeneration); err != nil {
		t.Fatal(err)
	}
	base.EntityID = "step-14"
	if err := s.saveACPEvent(base); !errors.Is(err, errACPGeneration) {
		t.Fatal("过期 generation 被接纳", err)
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM acp_native_messages WHERE chat_id=?`, chat.ID).Scan(&count); err != nil || count != 1 {
		t.Fatal("过期 generation 写入了 step 证据", count, err)
	}
}

func TestACPNativeKnownMessageDoesNotMigrateToNextTurn(t *testing.T) {
	s, chat, _ := nativeSyncChat(t)
	first := nativeSyncBegin(t, s, chat, "first")
	if err := s.saveACPEvent(nativeSyncEvent(chat, first, "step-13", "first reply")); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTurn(chat.ID, first.ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	second := nativeSyncBegin(t, s, chat, "second")
	if err := s.saveACPEvent(nativeSyncEvent(chat, second, "step-13", " late")); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM acp_native_messages WHERE chat_id=? AND turn_id=?`, chat.ID, second.ID).Scan(&count); err != nil || count != 0 {
		t.Fatal("旧消息被下一回合认领", count, err)
	}
}

func TestACPNativeReadRevisionCannotReleaseNewerBody(t *testing.T) {
	s, chat, path := nativeSyncChat(t)
	turn := nativeSyncBegin(t, s, chat, "prompt")
	event := nativeSyncEvent(chat, turn, "step-13", "reply")
	if err := s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	nativeSyncWrite(t, path, map[int64][]byte{10: nativeAgyStep(19, "prompt"), 13: append(nativeAgyStep(20, "reply"), 4<<3, 3)})
	resolved, err := s.resolveAntigravitySession(t.Context(), chat)
	if err != nil {
		t.Fatal(err)
	}
	revision, generation, err := s.antigravityReadStamp(chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	history, err := s.readAntigravityLocal(t.Context(), resolved)
	if err != nil {
		t.Fatal(err)
	}
	history.liveRevision, history.liveGeneration = revision, generation
	// 在原生 I/O 与提交之间到达的 delta/Finish 必须使旧读取失效。
	event.Event.Part.Text = " tail"
	if err = s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishTurn(chat.ID, turn.ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	resolved.Turns = history.Turns
	resolved.NativeHistory = &chatmodel.NativeHistorySource{Status: history.Status}
	got, nativeView, err := s.reconcileAntigravityTransient(context.WithValue(t.Context(), antigravityNativeViewKey{}, true), resolved, history)
	if err != nil || nativeView || len(got.Turns) != 1 {
		t.Fatal("旧读取未拒绝原生替换", nativeView, got.Turns, err)
	}
	current, ok := s.runtimeTurn(chat.ID)
	if !ok || current.ID != turn.ID || current.Reply != "reply tail" {
		t.Fatal("旧读取释放了更新的实时正文", current)
	}
	var step int64
	if err := s.db.QueryRow(`SELECT turn_step FROM acp_native_turns WHERE chat_id=? AND turn_id=?`, chat.ID, turn.ID).Scan(&step); err != nil || step != -1 {
		t.Fatal("旧读取提交了身份映射", step, err)
	}
	second := nativeSyncBegin(t, s, chat, "second")
	if err := s.saveACPEvent(nativeSyncEvent(chat, second, "step-23", "second reply")); err != nil {
		t.Fatal(err)
	}
	if _, nativeView, err = s.reconcileAntigravityTransient(context.WithValue(t.Context(), antigravityNativeViewKey{}, true), resolved, history); err != nil || nativeView {
		t.Fatal("旧读取覆盖了新发送", nativeView, err)
	}
	if current, ok := s.runtimeTurn(chat.ID); !ok || current.ID != second.ID || current.Status != chatmodel.StatusRunning || current.Reply != "second reply" {
		t.Fatal("旧读取释放或覆盖了下一回合", current)
	}
}

func TestACPNativeFirstFileBirthBindsOnlyObservedStep(t *testing.T) {
	s := testStore(t)
	chat := acpStoreChat(t, s)
	if err := s.setACPState(chat.ID, "born", nil); err != nil {
		t.Fatal(err)
	}
	chat, _ = s.getSession(chat.ID)
	turn := nativeSyncBegin(t, s, chat, "prompt")
	if err := s.saveACPEvent(nativeSyncEvent(chat, turn, "step-7", "born reply")); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTurn(chat.ID, turn.ID, agent.AgentResult{}, nil, chatmodel.StatusStopped); err != nil {
		t.Fatal(err)
	}
	project, err := s.Project(chat.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	path := nativeAgyFixture(t, os.Getenv("GEMINI_HOME"), "born", project.Path, 0)
	nativeSyncWrite(t, path, map[int64][]byte{2: nativeAgyStep(19, "prompt"), 7: append(nativeAgyStep(20, "born reply"), 4<<3, 6)})
	got, ok := s.Get(chat.ID)
	if !ok || len(got.Turns) != 1 || got.Turns[0].ID != turn.ID || got.Turns[0].Status != chatmodel.StatusStopped || got.Turns[0].UserID != chat.UserID {
		t.Fatal("首次原生文件未通过实际 step 绑定", got.Turns, got.History)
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
	got, ok = reopened.Get(chat.ID)
	if !ok || len(got.Turns) != 1 || got.Turns[0].Reply != "born reply" || got.Turns[0].UserID != chat.UserID {
		t.Fatal("重开后没有只读原生历史及元信息归属", got.Turns)
	}
	assertNoStoredHistoryBodyTables(t, reopened)
}

func TestACPNativeHTTPReloadDoesNotResurrectUnmappedOverlay(t *testing.T) {
	s, chat, path := nativeSyncChat(t)
	first := nativeSyncBegin(t, s, chat, "first")
	if err := s.saveACPEvent(nativeSyncEvent(chat, first, "anonymous", "live reply")); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTurn(chat.ID, first.ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	nativeSyncWrite(t, path, map[int64][]byte{10: nativeAgyStep(19, "external"), 13: append(nativeAgyStep(20, "native reply"), 4<<3, 3)})
	before, _ := s.Get(chat.ID)
	runner := &publicACPRunner{}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { a.Close() })
	cookie, _ := loginRequest(t, a, "agy-history-owner")
	r := localRequest("GET", "/api/chats/"+chat.ID+"/history", nil)
	r.AddCookie(cookie)
	r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	var native chatmodel.Session
	if err := json.Unmarshal(w.Body.Bytes(), &native); err != nil || w.Code != 200 || len(native.Turns) != 2 || native.Transcript.Source != "antigravity-native" || native.Turns[1].ID == first.ID {
		t.Fatal("完整 HTTP 重载混入实时正文", w.Code, w.Body.String(), err)
	}
	if native.UpdatedAt <= before.UpdatedAt {
		t.Fatal("原生替换没有淘汰同一持久版本的旧实时快照", native.UpdatedAt, before.UpdatedAt)
	}
	stored, _ := s.getSession(chat.ID)
	if stored.UpdatedAt != before.UpdatedAt {
		t.Fatal("原生读取修改了持久会话活动时间")
	}
	got, _ := s.Get(chat.ID)
	if len(got.Turns) != 2 || got.Transcript.SourceID != native.Transcript.SourceID || got.Turns[1].Reply != "native reply" || sessionMetadata(got).UpdatedAt != native.UpdatedAt {
		t.Fatal("普通快照恢复了显式替换的旧正文", got.Turns)
	}
	second := nativeSyncBegin(t, s, chat, "second")
	if err := s.saveACPEvent(nativeSyncEvent(chat, second, "second-message", "second reply")); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(chat.ID)
	if len(got.Turns) != 3 || got.Turns[1].Reply != "native reply" || got.Turns[2].ID != second.ID || got.Transcript.Source != "acp-spool" || sessionMetadata(got).UpdatedAt <= native.UpdatedAt || runner.prepared != 0 {
		t.Fatal("新消息复活旧实时回合或重载启动 CLI", got.Turns, runner.prepared)
	}
}

func TestACPNativeReconcileRestoresTurnModelAndThoughtLevel(t *testing.T) {
	s, chat, path := nativeSyncChat(t)
	turn := nativeSyncBegin(t, s, chat, "prompt")
	modelEvent := agent.ACPChatEvent{
		ChatID:        chat.ID,
		TurnID:        turn.ID,
		RootSessionID: chat.NativeSessionID,
		SessionID:     chat.NativeSessionID,
		Generation:    "gen-1",
		Event:         agent.AgentEvent{Type: "model", Model: "gemini-helium", ReasoningEffort: "high"},
	}
	if err := s.saveACPEvent(modelEvent); err != nil {
		t.Fatal(err)
	}
	live, ok := s.runtimeTurn(chat.ID)
	if !ok || live.Model != "gemini-helium" || live.ReasoningEffort != "high" {
		t.Fatalf("live model event did not update running turn metadata: %+v", live)
	}
	if err := s.saveACPEvent(nativeSyncEvent(chat, turn, "step-13", "reply")); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTurn(chat.ID, turn.ID, agent.AgentResult{Model: "gemini-helium", ReasoningEffort: "high"}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	nativeSyncWrite(t, path, map[int64][]byte{10: nativeAgyStep(19, "prompt"), 13: append(nativeAgyStep(20, "reply"), 4<<3, 3)})
	got, ok := s.Get(chat.ID)
	if !ok || len(got.Turns) != 2 || got.Turns[1].ID != turn.ID || got.Turns[1].Model != "gemini-helium" || got.Turns[1].ReasoningEffort != "high" {
		t.Fatalf("native handover lost turn model/reasoning_effort: %+v", got.Turns)
	}
	// 清空内存缓存并重开 Store，确认只读原生历史仍从 acp_turn_metadata 恢复模型与思考水平。
	root := s.root
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	got, ok = reopened.Get(chat.ID)
	if !ok || len(got.Turns) != 2 || got.Turns[1].ID != turn.ID || got.Turns[1].Model != "gemini-helium" || got.Turns[1].ReasoningEffort != "high" {
		t.Fatalf("reopened native history lost turn model/reasoning_effort: %+v", got.Turns)
	}
}

func TestACPNativeBindingRequiresCanonicalUniqueConsistentSteps(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"step--1", "step-01", "step-+1", "step-1:chunk", "step-9223372036854775808", "message-1", "step-"} {
		if _, ok := antigravityMessageStep(id); ok {
			t.Fatal("非 canonical step 被接纳", id)
		}
	}
	if step, ok := antigravityMessageStep("step-9223372036854775807"); !ok || step != 9223372036854775807 {
		t.Fatal("有效 int64 step 被拒绝")
	}
	history := antigravityHistorySnapshot{AntigravityHistory: agent.AntigravityHistory{
		AntigravityHistorySource: agent.AntigravityHistorySource{SessionID: "native", Identity: "identity"},
		Steps:                    map[int64]agent.AntigravityHistoryStep{13: {TurnID: "one"}, 17: {TurnID: "one"}, 23: {TurnID: "two"}},
		TurnSteps:                map[string]int64{"one": 10, "two": 20},
	}}
	value := acpNativeTurn{native: "native", identity: "identity", before: 3, steps: []int64{13, 17}}
	for _, tc := range []struct {
		name string
		edit func(*acpNativeTurn, map[int64]int)
		want bool
	}{
		{"多消息与 idx 缺口", func(*acpNativeTurn, map[int64]int) {}, true},
		{"跨 native turn", func(v *acpNativeTurn, _ map[int64]int) { v.steps = []int64{13, 23} }, true},
		{"未成功投影", func(v *acpNativeTurn, _ map[int64]int) { v.steps = []int64{99} }, false},
		{"多个 turn 争抢", func(_ *acpNativeTurn, c map[int64]int) { c[13] = 2 }, false},
		{"边界前实体", func(v *acpNativeTurn, _ map[int64]int) { v.before = 13 }, false},
		{"来源替换", func(v *acpNativeTurn, _ map[int64]int) { v.identity = "different" }, false},
		{"没有 messageId", func(v *acpNativeTurn, _ map[int64]int) { v.steps = nil }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := value
			claims := map[int64]int{13: 1, 17: 1, 23: 1}
			tc.edit(&candidate, claims)
			_, ok := antigravityBindingTurn(candidate, history, claims)
			if ok != tc.want {
				t.Fatal("绑定证据判定错误", ok)
			}
		})
	}
}
