package workspace

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"spool/internal/agent"
	"spool/internal/kanban"
	chatmodel "spool/internal/model"
)

func TestKanbanOnlyExplicitSelectionsInjectContext(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := testUser(t, s, "kanban-explicit")
	p := testProject(t, s, u)
	testAgent(t, s)
	runner := &historyRunner{}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	first, err := a.kanbanStore().SaveThread(u.ID, p.ID, kanban.Thread{Title: "Explicitly chosen"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.kanbanStore().SaveThread(u.ID, p.ID, kanban.Thread{Title: "Never selected"})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateChat(u.ID, p.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	cookie, csrf := loginRequest(t, a, u.Username)
	const message = "Explain #1, #2 and #999 as literal strings."
	for index, ids := range [][]string{nil, {first.ID}, nil} {
		body, _ := json.Marshal(map[string]any{"message": message, "kanban_item_ids": ids})
		response := apiRequest(a, "POST", "/api/chats/"+chat.ID+"/messages", string(body), cookie, csrf)
		if response.Code != 202 {
			t.Fatalf("send %d: %d %s", index, response.Code, response.Body.String())
		}
		a.turns.Wait()
		stored, _ := s.getSession(chat.ID)
		want := []string(nil)
		if index > 0 {
			want = []string{first.ID}
		}
		if !slices.Equal(stored.KanbanThreadIDs, want) {
			t.Fatalf("send %d inferred references: %v", index, stored.KanbanThreadIDs)
		}
	}
	runner.mu.Lock()
	requests := append([]agent.AgentRequest(nil), runner.requests...)
	runner.mu.Unlock()
	if len(requests) != 3 {
		t.Fatalf("requests: %d", len(requests))
	}
	for index, request := range requests {
		if request.Prompt != message || strings.Contains(request.SystemPrompt, second.ID) || strings.Contains(request.SystemPrompt, first.ID) != (index > 0) {
			t.Fatalf("send %d has unexpected prompt or context: %+v", index, request)
		}
	}
	// An explicit selection must still belong to the conversation's project.
	other := testProject(t, s, u)
	foreign, err := a.kanbanStore().SaveThread(u.ID, other.ID, kanban.Thread{Title: "Other project"})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"message": "Review", "kanban_item_ids": []string{foreign.ID}})
	if response := apiRequest(a, "POST", "/api/chats/"+chat.ID+"/messages", string(body), cookie, csrf); response.Code != 422 {
		t.Fatalf("cross-project selection accepted: %d %s", response.Code, response.Body.String())
	}
}

func TestKanbanLiteralNumbersInBusyMessages(t *testing.T) {
	t.Parallel()
	for _, delivery := range []string{"queue", "steer"} {
		t.Run(delivery, func(t *testing.T) {
			f := newQueueFixture(t, chatmodel.BackendCodex)
			if _, err := f.app.kanbanStore().SaveThread(f.chat.UserID, f.chat.ProjectID, kanban.Thread{Title: "Unselected requirement"}); err != nil {
				t.Fatal(err)
			}
			f.run(t, "steer-wait")
			f.post(t, "messages", map[string]string{"message": "Please use #1 and #999 as strings", "delivery": delivery}, 202)
			turns := 1
			if delivery == "queue" {
				f.post(t, "messages", map[string]string{"message": "Finish", "delivery": "steer"}, 202)
				turns = 2
			}
			f.settled(t, turns)
			chat, _ := f.store.getSession(f.chat.ID)
			if len(chat.KanbanThreadIDs) != 0 {
				t.Fatalf("literal numbers created links: %v", chat.KanbanThreadIDs)
			}
			var receipts int
			if err := f.store.db.QueryRow(`SELECT count(*) FROM kanban_steer_contexts WHERE session_id=?`, chat.ID).Scan(&receipts); err != nil || receipts != 0 {
				t.Fatalf("literal numbers injected steering context: %d %v", receipts, err)
			}
		})
	}
}

func TestMultipartKanbanSelections(t *testing.T) {
	t.Parallel()
	for _, selection := range []string{`["selected"]`, `[]`, `"selected"`} {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		_ = form.WriteField("message", "Use #12 as a string")
		_ = form.WriteField("kanban_item_ids", selection)
		_ = form.Close()
		request := localRequest("POST", "/", &body)
		request.Header.Set("Content-Type", form.FormDataContentType())
		response := httptest.NewRecorder()
		input, valid := readMessageInput(response, request)
		if selection == `"selected"` {
			if valid || response.Code != 400 {
				t.Fatal("malformed selection accepted")
			}
		} else if !valid || input.Message != "Use #12 as a string" || len(input.KanbanThreadIDs) != strings.Count(selection, "selected") {
			t.Fatalf("selection was not preserved: %+v %v", input, valid)
		}
	}
}
