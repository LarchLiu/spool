package workspace

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestACPPublicRejectsBackendConversionAndPersistsClientID(t *testing.T) {
	s := testStore(t)
	acpChat := acpStoreChat(t, s)
	native, err := s.CreateChat(acpChat.UserID, acpChat.ProjectID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, &publicACPRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, "acp-owner")
	request := func(chat, body string, profiles bool) *httptest.ResponseRecorder {
		r := localRequest("POST", "/api/chats/"+chat+"/messages", strings.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		if profiles {
			r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	for _, profiles := range []bool{false, true} {
		if w := request(native.ID, `{"backend":"acp:antigravity","message":"no conversion"}`, profiles); w.Code != 409 {
			t.Fatal("native-to-ACP conversion accepted", w.Code, w.Body.String())
		}
	}
	if w := request(acpChat.ID, `{"backend":"codex","message":"no conversion"}`, true); w.Code != 409 {
		t.Fatal("ACP-to-native conversion accepted", w.Code, w.Body.String())
	}
	if _, err = s.createFork(t.Context(), native.ID, chatmodel.BackendAntigravity, chatmodel.CodexOptions{}, native.UserID); err == nil {
		t.Fatal("Store bypassed native conversion guard")
	}
	clientID := chatmodel.NewID()
	body, _ := json.Marshal(map[string]string{"message": "client input", "client_message_id": clientID})
	w := request(acpChat.ID, string(body), true)
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		got, ok := s.Get(acpChat.ID)
		if ok && len(got.Turns) == 1 && got.Turns[0].Status != chatmodel.StatusRunning {
			if got.Transcript.Parts[0].ClientMessageID != clientID {
				t.Fatal("accepted ID lost in canonical history", got.Transcript.Parts[0])
			}
			break
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("submitted message did not finish")
		}
	}
}

func TestACPStreamPreservesCanonicalLateReplacementsAndForeground(t *testing.T) {
	s := testStore(t)
	chat := acpStoreChat(t, s)
	runner := &publicACPRunner{}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, _ := loginRequest(t, a, "acp-owner")
	identity, err := s.authenticate(cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.installACPChat(chat.ID, identity); err != nil {
		t.Fatal(err)
	}
	runner.muACP.Lock()
	hook := runner.hooks[chat.ID].OnEvent
	runner.muACP.Unlock()
	emit := func(turn, entity, text string, replace bool) {
		t.Helper()
		part := &chatmodel.Part{ID: entity, Role: "assistant", Kind: "text", Text: text, Replace: replace}
		if err := hook(t.Context(), agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: "root", SessionID: "root", Generation: "generation", TurnID: turn, EntityID: entity, Event: agent.AgentEvent{Type: "delta", Part: part}}); err != nil {
			t.Fatal(err)
		}
	}
	old, err := s.BeginTurn(chat.ID, "old prompt")
	if err != nil {
		t.Fatal(err)
	}
	emit(old.ID, "old-reply", "original", false)
	if err := s.FinishTurn(chat.ID, old.ID, agent.AgentResult{SessionID: "root"}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	stale, _ := s.Get(chat.ID)
	current, err := s.BeginTurn(chat.ID, "current prompt")
	if err != nil {
		t.Fatal(err)
	}
	a.liveMu.Lock()
	a.live[chat.ID] = current
	a.liveBase[chat.ID] = stale.Transcript
	a.liveTurns[chat.ID] = stale.Turns
	a.liveMu.Unlock()
	emit(current.ID, "current-reply", "current output", false)
	ctx, cancel := context.WithCancel(t.Context())
	request := localRequest("GET", "/api/chats/"+chat.ID+"/events", nil).WithContext(ctx)
	request.AddCookie(cookie)
	request.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
	stream := newStreamRecorder()
	done := make(chan struct{})
	go func() { defer close(done); a.ServeHTTP(stream, request) }()
	defer func() { cancel(); <-done }()
	if event, value := readChatStreamFrame(t, stream); event != "snapshot" || len(value.Turns) != 2 {
		t.Fatal("missing canonical stream snapshot", event, value)
	}
	backgroundText := strings.Repeat("background output ", historyPageBytes/10)
	readRevision := func(wantOld, wantCurrent string, turns int) {
		t.Helper()
		latest, _ := s.Get(chat.ID)
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case chunk := <-stream.writes:
				frame := string(chunk)
				if !strings.HasPrefix(frame, "event: turn\n") {
					continue
				}
				_, data, _ := strings.Cut(frame, "data: ")
				var value struct {
					chatmodel.Session
					Turn chatmodel.Turn `json:"turn"`
				}
				if err := json.Unmarshal([]byte(strings.TrimSpace(data)), &value); err != nil {
					t.Fatal(err)
				}
				if value.UpdatedAt < latest.UpdatedAt {
					continue
				}
				if value.Transcript.Source != "antigravity-native" || value.Status != chatmodel.StatusRunning || value.Turn.ID != current.ID || len(value.Turns) != turns {
					t.Fatalf("history or foreground identity lost: source=%q status=%q foreground=%q want=%q turns=%d want=%d", value.Transcript.Source, value.Status, value.Turn.ID, current.ID, len(value.Turns), turns)
				}
				byID := map[string]chatmodel.Turn{}
				for _, turn := range value.Turns {
					byID[turn.ID] = turn
					if turn.PartStart < 0 || turn.PartEnd > len(value.Transcript.Parts) || turn.InputEnd < turn.PartStart || turn.InputEnd > turn.PartEnd {
						t.Fatal("invalid canonical part boundaries", turn)
					}
				}
				reply := func(id string) string {
					turn := byID[id]
					var text strings.Builder
					for _, part := range value.Transcript.Parts[turn.PartStart:turn.PartEnd] {
						if part.Role == "assistant" && part.Kind == "text" {
							text.WriteString(part.Text)
						}
					}
					return text.String()
				}
				if reply(old.ID) != wantOld || reply(current.ID) != wantCurrent {
					t.Fatalf("late delta or replacement was overwritten: old=%q current=%q", chatmodel.Clip(reply(old.ID), 256), chatmodel.Clip(reply(current.ID), 256))
				}
				if turns == 3 && (value.Turns[2].Status != chatmodel.StatusReady || reply(value.Turns[2].ID) != backgroundText) {
					t.Fatal("background turn acquired foreground running state or lost its canonical body")
				}
				return
			case <-deadline.C:
				t.Fatal("missing canonical revision")
			}
		}
	}
	emit("", "old-reply", " late", false)
	readRevision("original late", "current output", 2)
	// 大于 native transport window 的后台尾回合不能遮蔽前台或已补载旧回合。
	emit("", "background-reply", backgroundText, false)
	readRevision("original late", "current output", 3)
	emit("", "old-reply", " after background", false)
	readRevision("original late after background", "current output", 3)
	emit("", "old-reply", "short", true)
	readRevision("short", "current output", 3)
	emit("", "old-reply", "", true)
	readRevision("", "current output", 3)
	emit(current.ID, "current-reply", "short", true)
	readRevision("", "short", 3)
	emit(current.ID, "current-reply", "", true)
	readRevision("", "", 3)
	latest, _ := s.Get(chat.ID)
	if window := historyWindow(latest); len(window.Turns) != 1 {
		t.Fatal("fixture did not exceed the ordinary history window", len(window.Turns))
	}
	// 重连的首个 snapshot 也必须完整；普通 GET/history 仍使用原有分页。
	reconnectCtx, stopReconnect := context.WithCancel(t.Context())
	reconnected := newStreamRecorder()
	reconnectDone := make(chan struct{})
	go func() { defer close(reconnectDone); a.ServeHTTP(reconnected, request.Clone(reconnectCtx)) }()
	defer func() { stopReconnect(); <-reconnectDone }()
	if event, value := readChatStreamFrame(t, reconnected); event != "snapshot" || len(value.Turns) != 3 || value.Turns[1].ID != current.ID || value.Turns[1].Status != chatmodel.StatusRunning {
		t.Fatal("large ACP snapshot lost actual foreground or older canonical turns", event, len(value.Turns))
	}
}

func TestACPHistoryPersistsTaskDetailsAndForegroundAudit(t *testing.T) {
	s := testStore(t)
	chat := acpStoreChat(t, s)
	turn, err := s.BeginTurn(chat.ID, "input")
	if err != nil {
		t.Fatal(err)
	}
	native := &chatmodel.ToolNative{Task: &chatmodel.TaskProgress{ID: "child", ParentID: "root", Steps: []chatmodel.TaskStep{{ID: "step", Kind: "execute", Input: `{"command":"bun test"}`}}}}
	e := agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: "root", SessionID: "root", Generation: "generation", TurnID: turn.ID, EntityID: "task", Event: agent.AgentEvent{Part: &chatmodel.Part{ID: "task", Role: "assistant", Kind: "tool_use", Native: native}}}
	if err = s.saveACPEvent(e); err != nil {
		t.Fatal(err)
	}
	if _, err = s.recordTurnAction(chat.ID, turn.ID, chat.UserID, "approve", "approval-id", "Only public title"); err != nil {
		t.Fatal(err)
	}
	if err = s.saveACPEvent(e); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishTurn(chat.ID, turn.ID, agent.AgentResult{SessionID: "root"}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	live, found := s.Get(chat.ID)
	if !found || len(live.Turns) != 1 || len(live.Turns[0].Actions) != 1 || len(live.Turns[0].Parts) != 2 {
		t.Fatal("live task or audit missing", live)
	}
	part := live.Turns[0].Parts[1]
	if part.Native == nil || part.Native.Task.Steps[0].ID != "step" || part.Native.Task.Steps[0].Input != `{"command":"bun test"}` {
		t.Fatal("private task details lost in live projection", part)
	}
	path := s.root
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	got, ok := reopened.Get(chat.ID)
	if !ok || len(got.Turns) != 0 || got.History == nil || got.History.Error == "" {
		t.Fatal("non-native task body restored after restart", got)
	}
	var approval, summary string
	if err = reopened.db.QueryRow(`SELECT approval_id,summary FROM turn_actions WHERE session_id=? AND turn_id=?`, chat.ID, turn.ID).Scan(&approval, &summary); err != nil || approval != "approval-id" || summary != "Only public title" {
		t.Fatal("foreground audit metadata missing", approval, summary, err)
	}
	assertNoStoredHistoryBodyTables(t, reopened)
}
