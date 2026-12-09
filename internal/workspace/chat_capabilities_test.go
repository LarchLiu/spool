package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	chatmodel "spool/internal/model"
)

func assertChatCapabilities(t *testing.T, chat chatmodel.Session, control, edit, stop bool) {
	t.Helper()
	if chat.CanControl == nil || *chat.CanControl != control || chat.CanEdit == nil || *chat.CanEdit != edit || chat.CanStop == nil || *chat.CanStop != stop {
		t.Fatalf("chat %s capabilities: can_control=%v can_edit=%v can_stop=%v; want %t/%t/%t", chat.ID, chat.CanControl, chat.CanEdit, chat.CanStop, control, edit, stop)
	}
}

func TestMeetingNotesChatCapabilities(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	owner, viewer, outsider := testUser(t, s, "owner"), testUser(t, s, "viewer"), testUser(t, s, "outsider")
	project := testProject(t, s, owner, viewer)
	project.SharedChats = true
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	ordinary, err := s.CreateChat(owner.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	notes, err := s.createProjectPluginChat(owner.ID, project.ID, chatmodel.BackendCodex, meetingNotesPlugin)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	turn, err := s.beginTurnBy(notes.ID, "transcript", notes.Backend, "", nil, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	ownerCookie, ownerCSRF := loginRequest(t, a, owner.Username)
	viewerCookie, viewerCSRF := loginRequest(t, a, viewer.Username)
	outsiderCookie, outsiderCSRF := loginRequest(t, a, outsider.Username)
	path := "/api/chats/" + notes.ID
	stopBody := `{"turn_id":"` + turn.ID + `"}`
	decode := func(code int, body []byte) chatmodel.Session {
		t.Helper()
		var chat chatmodel.Session
		if code != http.StatusOK || json.Unmarshal(body, &chat) != nil {
			t.Fatalf("expected chat JSON: %d %s", code, body)
		}
		return chat
	}
	w := apiRequest(a, "GET", path, "", ownerCookie, "")
	assertChatCapabilities(t, decode(w.Code, w.Body.Bytes()), false, false, true)
	w = apiRequest(a, "GET", path, "", viewerCookie, "")
	assertChatCapabilities(t, decode(w.Code, w.Body.Bytes()), false, false, false)
	w = apiRequest(a, "GET", "/api/chats/"+ordinary.ID, "", viewerCookie, "")
	assertChatCapabilities(t, decode(w.Code, w.Body.Bytes()), true, true, true)

	for _, listPath := range []string{"/api/chats?project_id=" + project.ID, "/api/navigation"} {
		w := apiRequest(a, "GET", listPath, "", viewerCookie, "")
		var chats []chatmodel.Session
		var err error
		if strings.HasSuffix(listPath, "/navigation") {
			var nav Navigation
			err = json.Unmarshal(w.Body.Bytes(), &nav)
			chats = nav.Chats
		} else {
			err = json.Unmarshal(w.Body.Bytes(), &chats)
		}
		if w.Code != http.StatusOK || err != nil || len(chats) != 1 || chats[0].ID != ordinary.ID {
			t.Fatalf("notes must not enter the ordinary chat lists: %d %s", w.Code, w.Body.String())
		}
		assertChatCapabilities(t, chats[0], true, true, true)
	}
	for _, action := range []string{"messages", "upload", "queue", "approvals", "rename", "fork", "delete"} {
		if w := apiRequest(a, "POST", path+"/"+action, `{}`, ownerCookie, ownerCSRF); w.Code != http.StatusConflict {
			t.Fatalf("owner could edit notes via %s: %d %s", action, w.Code, w.Body.String())
		}
	}
	if w := apiRequest(a, "POST", path+"/stop", stopBody, viewerCookie, viewerCSRF); w.Code != http.StatusConflict {
		t.Fatalf("a member with shared-chat control must not stop another member's notes: %d %s", w.Code, w.Body.String())
	}
	if w := apiRequest(a, "POST", path+"/stop", stopBody, outsiderCookie, outsiderCSRF); w.Code != http.StatusNotFound {
		t.Fatalf("non-member saw the notes chat: %d %s", w.Code, w.Body.String())
	}

	ctx, cancel := context.WithCancel(context.Background())
	request := localRequest("GET", path+"/events", nil).WithContext(ctx)
	request.AddCookie(ownerCookie)
	stream, done := newStreamRecorder(), make(chan struct{})
	go func() { defer close(done); a.ServeHTTP(stream, request) }()
	defer func() { cancel(); <-done }()
	if event, value := readChatStreamFrame(t, stream); event != "snapshot" || value.ID != notes.ID {
		t.Fatalf("missing notes SSE snapshot: %s %s", event, value.ID)
	} else {
		assertChatCapabilities(t, value, false, false, true)
	}
	setOwnAccess := func(access string, canStop bool) {
		t.Helper()
		project.MemberOwnAccess[owner.ID] = access
		if _, err := s.SaveProject(project); err != nil {
			t.Fatal(err)
		}
		event, value := readChatStreamFrame(t, stream)
		if event != "metadata" || value.ID != notes.ID {
			t.Fatalf("expected notes capability metadata, got %s %s", event, value.ID)
		}
		assertChatCapabilities(t, value, false, false, canStop)
	}
	setOwnAccess("read-only", false)
	if w := apiRequest(a, "POST", path+"/stop", stopBody, ownerCookie, ownerCSRF); w.Code != http.StatusNotFound {
		t.Fatalf("revoked owner could still stop: %d %s", w.Code, w.Body.String())
	}
	setOwnAccess("create", true)
	for range 2 {
		w := apiRequest(a, "POST", path+"/stop", stopBody, ownerCookie, ownerCSRF)
		stopped := decode(w.Code, w.Body.Bytes())
		if stopped.Status != chatmodel.StatusStopped {
			t.Fatalf("notes turn did not stop: %s", w.Body.String())
		}
		assertChatCapabilities(t, stopped, false, false, true)
	}
}
