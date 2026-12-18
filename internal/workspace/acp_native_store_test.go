package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func assertNoStoredHistoryBodyTables(t *testing.T, s *Store) {
	t.Helper()
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('acp_turns','acp_entities','history_search_documents','history_search_fts')`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("fresh store created an ACP body/FTS table", count)
	}
}

func TestACPNewStoreUsesMetadataAndBoundedTransientHistory(t *testing.T) {
	s := testStore(t)
	chat := acpStoreChat(t, s)
	assertNoStoredHistoryBodyTables(t, s)
	turn, err := s.BeginTurn(chat.ID, "private prompt must remain transient")
	if err != nil {
		t.Fatal(err)
	}
	event := agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: "opaque:/root", SessionID: "opaque:/root", Generation: "one", TurnID: turn.ID, EntityID: "message", Event: agent.AgentEvent{Part: &chatmodel.Part{ID: "reply", Role: "assistant", Kind: "text", Text: "private reply"}}}
	if err = s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishTurn(chat.ID, turn.ID, agent.AgentResult{SessionID: event.RootSessionID}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Get(chat.ID)
	if !ok || len(got.Turns) != 1 || got.Turns[0].Prompt != turn.Prompt || got.Turns[0].Reply != "private reply" {
		t.Fatal("live turn was lost", got)
	}
	var count int
	if err = s.db.QueryRow(`SELECT count(*) FROM acp_turn_metadata WHERE chat_id=? AND id=? AND status='completed'`, chat.ID, turn.ID).Scan(&count); err != nil || count != 1 {
		t.Fatal("terminal metadata missing", err)
	}
	assertNoStoredHistoryBodyTables(t, s)
	root := s.root
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	got, ok = reopened.Get(chat.ID)
	if !ok || len(got.Turns) != 0 || got.NativeHistory == nil || got.NativeHistory.Status != "unavailable" || got.History == nil || got.History.Error == "" {
		t.Fatal("restart restored a private body or hid missing native history", got)
	}
	assertNoStoredHistoryBodyTables(t, reopened)
}

func TestACPConfirmedNativeStepReplacesLiveTurnWithoutTextGuessing(t *testing.T) {
	s, u, p, source, path := nativeAgyStore(t, 1)
	view, _ := s.Get(source.ID)
	chat, err := s.bindAntigravityHistory(t.Context(), u.ID, p.ID, source.ID, view.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.BeginTurn(chat.ID, "same user prompt")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.captureAntigravityTurn(t.Context(), chat.ID, turn.ID); err != nil {
		t.Fatal(err)
	}
	e := agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: source.NativeSessionID, SessionID: source.NativeSessionID, Generation: "live", TurnID: turn.ID, EntityID: "step-13", Event: agent.AgentEvent{Part: &chatmodel.Part{ID: "message-live", Role: "assistant", Kind: "text", Text: "native final answer"}}}
	if err = s.saveACPEvent(e); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO steps VALUES(10,?)`, nativeAgyStep(19, "same user prompt")); err == nil {
		_, err = db.Exec(`INSERT INTO steps VALUES(13,?)`, nativeAgyStep(20, "native final answer"))
	}
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	// 通过真实 wire messageId 写入身份依据，不直接修改 turn_step。
	got, _ := s.Get(chat.ID)
	if len(got.Turns) != 2 || got.Turns[1].ID != turn.ID || got.Turns[1].Status != chatmodel.StatusRunning {
		t.Fatal("running native/live turn duplicated or misattributed", got.Turns)
	}
	if err = s.FinishTurn(chat.ID, turn.ID, agent.AgentResult{SessionID: source.NativeSessionID}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(chat.ID)
	if got.NativeHistory.Status != "pending" {
		t.Fatal("nonempty native reply without terminal status released the live turn", got.NativeHistory)
	}
	if _, ok := s.runtimeTurn(chat.ID); !ok {
		t.Fatal("unconfirmed native completion released runtime")
	}
	db, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`UPDATE steps SET step_payload=? WHERE idx=13`, append(nativeAgyStep(20, "native final answer"), 4<<3, 3))
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(chat.ID)
	if len(got.Turns) != 2 || got.Turns[1].ID != turn.ID || got.Turns[1].Reply != "native final answer" || got.Turns[1].UserID != u.ID {
		t.Fatal("native step failed to replace transient history", got.Turns)
	}
	if _, ok := s.runtimeTurn(chat.ID); ok {
		t.Fatal("confirmed terminal body retained in runtime")
	}
	var step int64
	if err = s.db.QueryRow(`SELECT turn_step FROM acp_native_turns WHERE chat_id=? AND turn_id=?`, chat.ID, turn.ID).Scan(&step); err != nil || step != 10 {
		t.Fatal("native identity boundary lost", step, err)
	}
	assertNoStoredHistoryBodyTables(t, s)
}

func TestACPNativeUnconfirmedStepDoesNotAcquireActorOrReplaceLiveTurn(t *testing.T) {
	s, u, p, source, path := nativeAgyStore(t, 1)
	view, _ := s.Get(source.ID)
	chat, err := s.bindAntigravityHistory(t.Context(), u.ID, p.ID, source.ID, view.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.BeginTurn(chat.ID, "same user prompt")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.captureAntigravityTurn(t.Context(), chat.ID, turn.ID); err != nil {
		t.Fatal(err)
	}
	event := agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: source.NativeSessionID, SessionID: source.NativeSessionID, Generation: "live", TurnID: turn.ID, EntityID: "live", Event: agent.AgentEvent{Part: &chatmodel.Part{ID: "live", Role: "assistant", Kind: "text", Text: "live answer"}}}
	if err = s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO steps VALUES(10,?)`, nativeAgyStep(19, "same user prompt")); err == nil {
		_, err = db.Exec(`INSERT INTO steps VALUES(13,?)`, append(nativeAgyStep(20, "external answer"), 4<<3, 3))
	}
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err = s.FinishTurn(chat.ID, turn.ID, agent.AgentResult{SessionID: source.NativeSessionID}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(chat.ID)
	if len(got.Turns) != 2 || got.NativeHistory.Status != "complete" || got.Transcript.Source != "acp-spool" {
		t.Fatal("unmapped native tail duplicated the runtime or blocked basic chat", len(got.Turns), got.NativeHistory)
	}
	native, err := s.readHistoryContext(context.WithValue(t.Context(), antigravityNativeViewKey{}, true), got)
	if err != nil || len(native.Turns) != 2 || native.Turns[1].Reply != "external answer" || native.Turns[1].UserID != "" || native.Transcript.Source != "antigravity-native" {
		t.Fatal("explicit native view mixed or attributed the runtime", native.Turns, err)
	}
	for _, candidate := range got.Turns {
		if candidate.Reply == "external answer" && candidate.UserID != "" {
			t.Fatal("external CLI output acquired a Spool actor", candidate.UserID)
		}
		if candidate.ID == turn.ID && candidate.Reply != "live answer" {
			t.Fatal("unconfirmed output replaced the live turn", candidate.Reply)
		}
	}
	var step int64
	if err = s.db.QueryRow(`SELECT turn_step FROM acp_native_turns WHERE chat_id=? AND turn_id=?`, chat.ID, turn.ID).Scan(&step); err != nil || step != -1 {
		t.Fatal("unique native step was guessed", step, err)
	}
	if _, ok := s.runtimeTurn(chat.ID); !ok {
		t.Fatal("unconfirmed native output released runtime")
	}
}

func TestACPNativeCaptureAfterPrepareRequiresExistingBinding(t *testing.T) {
	for _, root := range []string{"opaque:/root", "new-native-root"} {
		t.Run(root, func(t *testing.T) {
			s := testStore(t)
			chat := acpStoreChat(t, s)
			if err := s.setACPState(chat.ID, root, nil); err != nil {
				t.Fatal(err)
			}
			turn, err := s.BeginTurn(chat.ID, "input")
			if err != nil {
				t.Fatal(err)
			}
			if err = s.captureAntigravityTurn(t.Context(), chat.ID, turn.ID); err != nil {
				t.Fatal("unbound prepared session could not run", err)
			}
		})
	}
	s, u, p, source, path := nativeAgyStore(t, 1)
	view, _ := s.Get(source.ID)
	chat, err := s.bindAntigravityHistory(t.Context(), u.ID, p.ID, source.ID, view.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.BeginTurn(chat.ID, "input")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = s.captureAntigravityTurn(t.Context(), chat.ID, turn.ID); err == nil {
		t.Fatal("missing bound native source was accepted")
	}
}

func TestACPMemoryBoundsChildBodiesAndReleasesOnClose(t *testing.T) {
	s := testStore(t)
	chat := acpStoreChat(t, s)
	if _, err := s.BeginTurn(chat.ID, "input"); err != nil {
		t.Fatal(err)
	}
	event := agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: "root", SessionID: "child", Generation: "one", EntityID: "first", Event: agent.AgentEvent{Part: &chatmodel.Part{ID: "first", Role: "assistant", Kind: "text", Text: strings.Repeat("a", 5<<20)}}}
	if err := s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	event.EntityID, event.Event.Part.ID, event.Event.Part.Text = "second", "second", strings.Repeat("b", 4<<20)
	if err := s.saveACPEvent(event); err == nil {
		t.Fatal("aggregate child bodies exceeded the memory limit")
	}
	event.EntityID, event.Event.Part.ID, event.Event.Part.Text, event.Event.Part.Replace = "first", "first", "", true
	if err := s.saveACPEvent(event); err != nil {
		t.Fatal("replacement failed to reclaim memory", err)
	}
	event.EntityID, event.Event.Part.ID, event.Event.Part.Text = "second", "second", strings.Repeat("b", 4<<20)
	if err := s.saveACPEvent(event); err != nil {
		t.Fatal("replacement did not reclaim entity bytes", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if len(s.acpMemory) != 0 || len(s.runtimeTurns) != 0 {
		t.Fatal("closed store retained live bodies")
	}
}

func TestACPSchemaUpgradeDropsLegacyBodyTables(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	s, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟 v1 旧库中的历史 acp_turns 与 acp_entities 表及数据。
	if _, err = s.db.Exec(`
		CREATE TABLE acp_turns(chat_id TEXT NOT NULL,id TEXT NOT NULL,started_at INTEGER NOT NULL,status TEXT NOT NULL,finished_at INTEGER NOT NULL DEFAULT 0,body TEXT NOT NULL,PRIMARY KEY(chat_id,id));
		CREATE TABLE acp_entities(chat_id TEXT NOT NULL,session_id TEXT NOT NULL,entity_id TEXT NOT NULL,kind TEXT NOT NULL,role TEXT NOT NULL,part_id TEXT NOT NULL,turn_id TEXT NOT NULL,generation TEXT NOT NULL,body TEXT NOT NULL,PRIMARY KEY(chat_id,session_id,entity_id,kind,role));
		INSERT INTO acp_turns VALUES('legacy-chat','t1',1,'completed',2,'{"prompt":"old secret"}');
		INSERT INTO acp_entities VALUES('legacy-chat','s1','e1','text','assistant','p1','t1','g1','{"text":"old body"}');
		INSERT OR REPLACE INTO meta(key,value) VALUES('acp_schema_version','1');
	`); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	assertNoStoredHistoryBodyTables(t, reopened)
	var version string
	if err = reopened.db.QueryRow(`SELECT value FROM meta WHERE key='acp_schema_version'`).Scan(&version); err != nil || version != "2" {
		t.Fatalf("acp_schema_version=%q err=%v", version, err)
	}
}

func TestAntigravityPreparedChatWithoutNativeFileIsPending(t *testing.T) {
	s := testStore(t)
	chat := acpStoreChat(t, s)
	if err := s.setACPState(chat.ID, "prepared-without-db", &chatmodel.AgentState{Status: "ready", Connected: true}); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Get(chat.ID)
	if !ok {
		t.Fatal("prepared chat missing")
	}
	if got.History != nil {
		t.Fatalf("prepared chat without native .db should not set History.Error: %+v", got.History)
	}
	if got.NativeHistory == nil || got.NativeHistory.Status != "pending" {
		t.Fatalf("prepared chat without native .db should be pending: %+v", got.NativeHistory)
	}
	if _, err := s.readAntigravityHistory(t.Context(), got); err != nil {
		t.Fatalf("readAntigravityHistory should allow prepared chat before first turn: %v", err)
	}
}

func TestAntigravityFirstTurnAllowsUnindexedNativeConversation(t *testing.T) {
	root := t.TempDir()
	s := testStore(t)
	chat := acpStoreChat(t, s)
	t.Setenv("GEMINI_HOME", root)
	t.Setenv("HOME", t.TempDir())
	project, err := s.Project(chat.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	nativeID := "first-turn-unindexed"
	parent := filepath.Join(root, "antigravity-cli", "conversations")
	if err := os.MkdirAll(parent, 0700); err != nil {
		t.Fatal(err)
	}
	convPath := filepath.Join(parent, nativeID+".db")
	convDB, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: convPath}).String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = convDB.Exec(`CREATE TABLE steps(idx INTEGER PRIMARY KEY,step_payload BLOB)`); err != nil {
		_ = convDB.Close()
		t.Fatal(err)
	}
	if err = convDB.Close(); err != nil {
		t.Fatal(err)
	}
	// 模拟选择模型时先创建了 conversations/<id>.db，但 conversation_summaries.db 尚未登记该会话。
	if err = s.setACPState(chat.ID, nativeID, &chatmodel.AgentState{Status: "ready", Connected: true}); err != nil {
		t.Fatal(err)
	}
	turn, err := s.BeginTurn(chat.ID, "hello after model switch")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.captureAntigravityTurn(t.Context(), chat.ID, turn.ID); err != nil {
		t.Fatalf("unbound first turn should tolerate unindexed native db: %v", err)
	}
	got, ok := s.Get(chat.ID)
	if !ok {
		t.Fatal("chat missing")
	}
	if got.History != nil {
		t.Fatalf("running first turn should not report History.Error: %+v", got.History)
	}
	if got.NativeHistory == nil || got.NativeHistory.Status != "pending" {
		t.Fatalf("running first turn should stay pending: %+v", got.NativeHistory)
	}
	if len(got.Turns) != 1 || got.Turns[0].ID != turn.ID {
		t.Fatalf("running first turn lost transient view: %+v", got.Turns)
	}
	// 首轮若在原生库未入索引时就结束：即使 runtimeTurns 仍保留已结束回合，Get 必须报 unavailable，且第二轮捕获必须 fail-closed。
	if err = s.FinishTurn(chat.ID, turn.ID, agent.AgentResult{SessionID: nativeID}, nil, chatmodel.StatusFailed); err != nil {
		t.Fatal(err)
	}
	got, ok = s.Get(chat.ID)
	if !ok || got.NativeHistory == nil || got.NativeHistory.Status != "unavailable" || got.History == nil || got.History.Error == "" {
		t.Fatalf("finished unindexed first turn should be unavailable even while cached in runtimeTurns: %+v %+v", got.NativeHistory, got.History)
	}
	turnAfterFail, err := s.BeginTurn(chat.ID, "retry without summary")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.captureAntigravityTurn(t.Context(), chat.ID, turnAfterFail.ID); err == nil {
		t.Fatal("second turn accepted unindexed native db after prior finished turn")
	}
	// 摘要写入正确目录并完成回合后应可绑定；一旦绑定，若摘要缺失则后续捕获仍必须 fail-closed。
	summaryPath := filepath.Join(root, "antigravity-cli", "conversation_summaries.db")
	summaryDB, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: summaryPath}).String())
	if err != nil {
		t.Fatal(err)
	}
	uris, _ := json.Marshal([]string{(&url.URL{Scheme: "file", Path: project.Path}).String()})
	if _, err = summaryDB.Exec(`CREATE TABLE conversation_summaries(conversation_id TEXT,title TEXT,workspace_uris TEXT); INSERT INTO conversation_summaries VALUES(?,?,?)`, nativeID, "First turn", string(uris)); err != nil {
		_ = summaryDB.Close()
		t.Fatal(err)
	}
	if err = summaryDB.Close(); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishTurn(chat.ID, turnAfterFail.ID, agent.AgentResult{SessionID: nativeID}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	got, ok = s.Get(chat.ID)
	if !ok || got.NativeHistory == nil || got.NativeHistory.Status != "complete" {
		t.Fatalf("completed turn should bind verified native db: %+v", got.NativeHistory)
	}
	if err = os.Remove(summaryPath); err != nil {
		t.Fatal(err)
	}
	turn2, err := s.BeginTurn(chat.ID, "second prompt")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.captureAntigravityTurn(t.Context(), chat.ID, turn2.ID); err == nil {
		t.Fatal("bound chat accepted native db after summary verification disappeared")
	}
}

func TestAntigravityWrongDirectoryFailsClosedAndUnavailableKeepsSourceID(t *testing.T) {
	// 1. 跨项目目录不匹配不得被未绑定会话误判为 pending。
	root := t.TempDir()
	s := testStore(t)
	chat := acpStoreChat(t, s)
	t.Setenv("GEMINI_HOME", root)
	t.Setenv("HOME", t.TempDir())
	nativeAgyFixture(t, root, "other-project-native", t.TempDir(), 1)
	if err := s.setACPState(chat.ID, "other-project-native", &chatmodel.AgentState{Status: "ready", Connected: true}); err != nil {
		t.Fatal(err)
	}
	turn, err := s.BeginTurn(chat.ID, "cross project prompt")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.captureAntigravityTurn(t.Context(), chat.ID, turn.ID); err == nil {
		t.Fatal("unbound chat accepted native db belonging to another project directory")
	}
	got, ok := s.Get(chat.ID)
	if !ok || got.NativeHistory == nil || got.NativeHistory.Status != "unavailable" {
		t.Fatalf("directory mismatch should report unavailable, got %+v", got.NativeHistory)
	}

	// 2. 通过 bindAntigravityHistory 绑定的会话在底层文件消失变为 unavailable 时必须保留原始 SourceID。
	bs, u, p, source, path := nativeAgyStore(t, 1)
	view, _ := bs.Get(source.ID)
	boundChat, err := bs.bindAntigravityHistory(t.Context(), u.ID, p.ID, source.ID, view.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	if boundChat.ID == source.ID {
		t.Fatal("expected bound chat ID to differ from source ID")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	broken, ok := bs.Get(boundChat.ID)
	if !ok || broken.NativeHistory == nil || broken.NativeHistory.Status != "unavailable" || broken.NativeHistory.SourceID != source.ID {
		t.Fatalf("unavailable bound chat lost source_id: got=%+v want=%q", broken.NativeHistory, source.ID)
	}
}

func TestAntigravityHistoryPreservesConfirmedRenamedTitle(t *testing.T) {
	s, u, p, source, _ := nativeAgyStore(t, 1)
	view, _ := s.Get(source.ID)
	chat, err := s.bindAntigravityHistory(t.Context(), u.ID, p.ID, source.ID, view.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`UPDATE sessions SET title=? WHERE id=?`, "Renamed ACP title", chat.ID); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Get(chat.ID)
	if !ok || got.Title != "Renamed ACP title" {
		t.Fatalf("native summary overwrote renamed title: got=%q", got.Title)
	}
	var stored string
	if err = s.db.QueryRow(`SELECT title FROM sessions WHERE id=?`, chat.ID).Scan(&stored); err != nil || stored != "Renamed ACP title" {
		t.Fatalf("sessions.title regressed in DB: stored=%q err=%v", stored, err)
	}
}
