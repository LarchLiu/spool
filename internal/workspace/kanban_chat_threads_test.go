package workspace

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"spool/internal/agent"
	"spool/internal/kanban"
	chatmodel "spool/internal/model"
)

func TestKanbanThreadDraftReadDoesNotCreateSessionOrAssociation(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	owner, reader, outsider := testUser(t, s, "draft-owner"), testUser(t, s, "draft-reader"), testUser(t, s, "draft-outsider")
	project := testProject(t, s, owner, reader)
	project.MemberAccess = map[string]string{reader.ID: "read-only"}
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	thread, err := a.kanbanStore().SaveThread(owner.ID, project.ID, kanban.Thread{Title: "Draft requirement", Description: "Current details"})
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "/api/project-plugins/" + project.ID + "/kanban/items/" + thread.ID
	for _, user := range []User{owner, reader} {
		cookie, csrf := loginRequest(t, a, user.Username)
		response := apiRequest(a, "GET", endpoint, "", cookie, csrf)
		var loaded kanban.Thread
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &loaded) != nil || loaded.ID != thread.ID || loaded.Number != thread.Number || loaded.Description != thread.Description {
			t.Fatalf("draft context: %d %s", response.Code, response.Body.String())
		}
	}
	cookie, csrf := loginRequest(t, a, outsider.Username)
	if response := apiRequest(a, "GET", endpoint, "", cookie, csrf); response.Code != 403 && response.Code != 404 {
		t.Fatalf("private item leaked: %d %s", response.Code, response.Body.String())
	}
	var sessions, links int
	if err := s.db.QueryRow(`SELECT (SELECT count(*) FROM sessions),(SELECT count(*) FROM kanban_item_chats)`).Scan(&sessions, &links); err != nil || sessions != 0 || links != 0 {
		t.Fatalf("reading a draft persisted a chat: sessions=%d links=%d err=%v", sessions, links, err)
	}
}

func TestKanbanChatStreamClearsDeletedLink(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	user := testUser(t, s, "kanban-link-deletion")
	project := testProject(t, s, user)
	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	board := a.kanbanStore()
	thread, err := board.SaveThread(user.ID, project.ID, kanban.Thread{Title: "Delete this requirement"})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateChat(user.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	// Use a real submitted turn rather than assuming a newly created thread chat
	// exposes the association before its first send.
	turn, err := s.beginSubmittedTurn(t.Context(), chat.ID, chat.Backend, messageInput{
		Message: "Discuss this requirement", KanbanThreadIDs: []string{thread.ID}, kanbanReferences: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTurn(chat.ID, turn.ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	cookie, _ := loginRequest(t, a, user.Username)
	ctx, cancel := context.WithCancel(t.Context())
	request := localRequest("GET", "/api/chats/"+chat.ID+"/events", nil).WithContext(ctx)
	request.AddCookie(cookie)
	stream := newStreamRecorder()
	done := make(chan struct{})
	go func() { defer close(done); a.ServeHTTP(stream, request) }()
	defer func() { cancel(); <-done }()
	event, initial := readChatStreamFrame(t, stream)
	if event != "snapshot" || !slices.Equal(initial.KanbanThreadIDs, []string{thread.ID}) {
		t.Fatalf("expected a linked chat snapshot: %s %+v", event, initial)
	}
	thread.Deleted = true
	if _, err := board.SaveThread(user.ID, project.ID, thread); err != nil {
		t.Fatal(err)
	}
	event, update := readChatStreamFrame(t, stream)
	if event != "metadata" || update.UpdatedAt <= initial.UpdatedAt || update.KanbanThreadIDs == nil || len(update.KanbanThreadIDs) != 0 {
		t.Fatalf("deleting the last item must advance the revision and send an explicit empty list: %s %+v", event, update)
	}
}

func TestKanbanChatItemsUsesCurrentLinksWithoutNativeHistory(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	owner, viewer := testUser(t, s, "kanban-context-owner"), testUser(t, s, "kanban-context-reader")
	p := testProject(t, s, owner, viewer)
	p.SharedChats = true
	p.MemberAccess = map[string]string{viewer.ID: "read-only"}
	if _, err := s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	board := a.kanbanStore()
	thread, err := board.SaveThread(owner.ID, p.ID, kanban.Thread{Title: "Current requirement"})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateKanbanChat(owner.ID, p.ID, chatmodel.BackendCodex, thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "native.jsonl")
	appendNativeTurns(t, path, 0, 1, 0)
	if err := s.SetNativeSessionPath(chat.ID, "native-context-fixture", path); err != nil {
		t.Fatal(err)
	}
	indexes, reads := countNativeHistoryReads(s)
	discoveries := 0
	s.localSources = map[chatmodel.Backend]agent.SessionLister{chatmodel.BackendCodex: agent.SessionListerFunc(func(context.Context, agent.ListSessionsOptions) ([]agent.LocalSession, error) {
		discoveries++
		return nil, nil
	})}
	cookie, csrf := loginRequest(t, a, viewer.Username)
	endpoint := "/api/chats/" + chat.ID + "/kanban-items"
	for _, title := range []string{"Current requirement", "Updated title"} {
		thread.Title, thread.Status, thread.Archived = title, "done", true
		thread, err = board.SaveThread(owner.ID, p.ID, thread)
		if err != nil {
			t.Fatal(err)
		}
		response := apiRequest(a, "GET", endpoint, "", cookie, csrf)
		var page struct {
			Items []kanban.Thread `json:"items"`
		}
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &page) != nil || len(page.Items) != 1 || page.Items[0].ID != thread.ID || page.Items[0].Number != 1 || page.Items[0].Title != title {
			t.Fatalf("current conversation context: %d %s", response.Code, response.Body.String())
		}
	}
	if indexes.Load() != 0 || reads.Load() != 0 || discoveries != 0 {
		t.Fatalf("metadata read hydrated or discovered native sessions: indexes=%d reads=%d discovery=%d", indexes.Load(), reads.Load(), discoveries)
	}
	outsider := testUser(t, s, "kanban-context-outsider")
	otherCookie, otherCSRF := loginRequest(t, a, outsider.Username)
	if response := apiRequest(a, "GET", endpoint, "", otherCookie, otherCSRF); response.Code != 404 {
		t.Fatalf("conversation context leaked: %d %s", response.Code, response.Body.String())
	}
	p.SharedChats = false
	if _, err := s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	if response := apiRequest(a, "GET", endpoint, "", cookie, csrf); response.Code != 404 {
		t.Fatalf("project membership exposed a private conversation: %d %s", response.Code, response.Body.String())
	}
	cookie, csrf = loginRequest(t, a, owner.Username)
	thread.Deleted = true
	if _, err := board.SaveThread(owner.ID, p.ID, thread); err != nil {
		t.Fatal(err)
	}
	response := apiRequest(a, "GET", endpoint, "", cookie, csrf)
	var empty struct {
		Items []kanban.Thread `json:"items"`
	}
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &empty) != nil || empty.Items == nil || len(empty.Items) != 0 {
		t.Fatalf("deleted item is still shown: %d %s", response.Code, response.Body.String())
	}
}
