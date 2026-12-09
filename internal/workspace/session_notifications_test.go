package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestSessionNotificationResolutionRevalidatesRecipientAndUnreadEvent(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	alice, bob := testUser(t, s, "alice"), testUser(t, s, "bob")
	project := testProject(t, s, alice, bob)
	chat, err := s.CreateChat(alice.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { a.Close() })
	owner, _ := loginRequest(t, a, "alice")
	other, _ := loginRequest(t, a, "bob")
	sub := (&Service{Store: s}).SubscribeDesktopNotifications()
	t.Cleanup(sub.Close)
	resolve := func(id string, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		r := localRequest(http.MethodGet, "/api/session-notifications/"+id, nil)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		r.Header.Set("X-UI-Language", "zh-CN")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	for _, kind := range []string{"completed", "failed", "approval"} {
		job := pushJob{chatID: chat.ID, kind: kind, turnID: "turn-12345678"}
		if kind == "approval" {
			job.approvalID = "approval-12345678"
			a.approvals[job.approvalID] = &pendingApproval{chatID: chat.ID, turnID: job.turnID}
		}
		a.enqueuePush(job)
		event := nextDesktopEvent(t, sub)
		w := resolve(event.id, owner)
		var note DesktopNotification
		want, _ := event.Resolve(owner.Value, "zh-CN")
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &note) != nil || note != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s resolution: %d %s, want %+v", kind, w.Code, w.Body.String(), want)
		}
		if w := resolve(event.id, nil); w.Code != http.StatusUnauthorized {
			t.Fatal("unauthenticated notification resolved", w.Code)
		}
		if w := resolve(event.id, other); w.Code != http.StatusNotFound {
			t.Fatal("a project-only member received the owner's event", w.Code)
		}
		identity, err := s.authenticate(owner.Value)
		if err != nil {
			t.Fatal(err)
		}
		reader := s.notifications.subscribe(identity.TokenHash, true)
		reader.markRead(chat.ID, event.id)
		reader.Close()
		if w := resolve(event.id, owner); w.Code != http.StatusNotFound {
			t.Fatal("a read notification resolved", w.Code)
		}
	}
	if w := resolve(chatmodel.NewID(), owner); w.Code != http.StatusNotFound {
		t.Fatal("unknown event resolved", w.Code)
	}
	a.enqueuePush(pushJob{chatID: chat.ID, kind: "completed"})
	event := nextDesktopEvent(t, sub)
	if _, err := s.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, project.ID, alice.ID); err != nil {
		t.Fatal(err)
	}
	if w := resolve(event.id, owner); w.Code != http.StatusNotFound {
		t.Fatal("revoked project access still resolved", w.Code)
	}
}

func TestSessionNotificationResolutionRejectsExpiredAndDecidedEvents(t *testing.T) {
	t.Parallel()
	a, _, owner, project, cookie, _ := realtimeFixture(t)
	chat, _ := a.store.CreateChat(owner.ID, project.ID, chatmodel.BackendCodex)
	sub := (&Service{Store: a.store}).SubscribeDesktopNotifications()
	t.Cleanup(sub.Close)
	job := pushJob{chatID: chat.ID, turnID: "turn-12345678", approvalID: "approval-12345678", kind: "approval"}
	a.approvals[job.approvalID] = &pendingApproval{chatID: chat.ID, turnID: job.turnID}
	a.enqueuePush(job)
	event := nextDesktopEvent(t, sub)
	a.approvals[job.approvalID].decided = true
	if w := apiRequest(a, "GET", "/api/session-notifications/"+event.id, "", cookie, ""); w.Code != http.StatusNotFound {
		t.Fatal("decided approval resolved", w.Code)
	}
	a.enqueuePush(pushJob{chatID: chat.ID, kind: "completed"})
	event = nextDesktopEvent(t, sub)
	a.store.notifications.mu.Lock()
	for _, retained := range a.store.notifications.retained {
		retained.event.job.queuedAt = time.Now().Add(-sessionNotificationLifetime - time.Second)
	}
	a.store.notifications.mu.Unlock()
	if w := apiRequest(a, "GET", "/api/session-notifications/"+event.id, "", cookie, ""); w.Code != http.StatusNotFound {
		t.Fatal("expired notification resolved", w.Code)
	}
}

func TestSessionNotificationDetailUsesStoredTitleWithoutHydration(t *testing.T) {
	t.Parallel()
	a, _, owner, project, cookie, _ := realtimeFixture(t)
	chat, rename := titleSessionFixture(t, a.store, chatmodel.BackendCodex, owner.ID, project.ID)
	if _, err := a.store.db.Exec(`UPDATE sessions SET title=? WHERE id=?`, "Saved task title", chat.ID); err != nil {
		t.Fatal(err)
	}
	rename("Unsynced native title")
	indexes, reads := countNativeHistoryReads(a.store)
	sub := (&Service{Store: a.store}).SubscribeDesktopNotifications()
	t.Cleanup(sub.Close)
	a.enqueuePush(pushJob{chatID: chat.ID, kind: "completed"})
	event := nextDesktopEvent(t, sub)
	r := localRequest(http.MethodGet, "/api/session-notifications/"+event.id, nil)
	r.AddCookie(cookie)
	r.Header.Set("X-UI-Language", "en")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	var note DesktopNotification
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &note) != nil || note.Title != "Spool - Task succeeded: Saved task title" {
		t.Fatalf("detail did not use the stored title: %d %s", w.Code, w.Body.String())
	}
	if indexes.Load() != 0 || reads.Load() != 0 {
		t.Fatal("notification detail hydrated the native transcript")
	}
}

func TestSessionNotificationPollReplaysAuthorizedUnreadEvents(t *testing.T) {
	t.Parallel()
	a, _, alice, project, cookie, _ := realtimeFixture(t)
	s := a.store
	bob := testUser(t, s, "bob")
	project.Members = append(project.Members, bob.ID)
	project.SharedChats = true
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	otherLogin, _ := loginRequest(t, a, "alice")
	chat, _ := s.CreateChat(alice.ID, project.ID, chatmodel.BackendCodex)
	otherChat, _ := s.CreateChat(bob.ID, project.ID, chatmodel.BackendCodex)
	otherProject := testProject(t, s, alice)
	lastChat, _ := s.CreateChat(alice.ID, otherProject.ID, chatmodel.BackendCodex)
	sub := (&Service{Store: s}).SubscribeDesktopNotifications()
	t.Cleanup(sub.Close)
	publish := func(chat, kind string) sessionNotificationRef {
		t.Helper()
		a.enqueuePush(pushJob{chatID: chat, kind: kind})
		return sessionNotificationRef{nextDesktopEvent(t, sub).id, chat, alice.ID, kind}
	}
	if w := apiRequest(a, http.MethodGet, "/api/session-notifications", "", nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatal("unauthenticated poll", w.Code)
	}
	if w := apiRequest(a, http.MethodGet, "/api/session-notifications?after=!", "", cookie, ""); w.Code != http.StatusBadRequest {
		t.Fatal("invalid poll cursor accepted", w.Code)
	}
	first := publish(chat.ID, "failed")
	publish(otherChat.ID, "completed") // A project-only member cannot receive it.
	second := publish(chat.ID, "completed")
	third := publish(lastChat.ID, "failed")
	expect := func(after string, cookie *http.Cookie, want ...sessionNotificationRef) {
		t.Helper()
		w := apiRequest(a, http.MethodGet, "/api/session-notifications?after="+after, "", cookie, "")
		checkSessionNotificationPoll(t, w, want...)
	}
	expect("", cookie, second, third)
	expect("", cookie, second, third) // Fetch/retry is read-only and IDs stay stable.
	expect(chatmodel.NewID(), cookie, second, third)
	expect(first.ID, cookie, second, third)

	fourth := publish(chat.ID, "completed")
	fifth := publish(chat.ID, "failed")
	expect(third.ID, cookie, fourth, fifth) // Known cursors return later live events, in order.
	identity, _ := s.authenticate(cookie.Value)
	reader := s.notifications.subscribe(identity.TokenHash, true)
	reader.markRead(chat.ID, fifth.ID)
	reader.Close()
	expect("", cookie, third)
	expect("", otherLogin, third, fifth) // Receipts belong only to the signed-in session.
	if _, err := s.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, otherProject.ID, alice.ID); err != nil {
		t.Fatal(err)
	}
	sixth := publish(chat.ID, "failed")
	expect("", cookie, sixth) // Revoked project access is checked on every fetch.
}

func TestSessionNotificationPollIgnoresWorkspaceFocusButHonorsExplicitRead(t *testing.T) {
	t.Parallel()
	a, server, alice, project, cookie, csrf := realtimeFixture(t)
	chat, _ := a.store.CreateChat(alice.ID, project.ID, chatmodel.BackendCodex)
	other, _ := a.store.CreateChat(alice.ID, project.ID, chatmodel.BackendCodex)
	conn := realtimeConnectWithHello(t, server, cookie, realtimeInput{Type: "hello", CSRF: csrf, ExplicitRead: true, Visible: true, Focused: true, Chat: chat.ID})
	realtimeReady(t, conn)
	waitNotificationView(t, a, cookie.Value, chat.ID, true)
	sub := (&Service{Store: a.store}).SubscribeDesktopNotifications()
	t.Cleanup(sub.Close)
	a.enqueuePush(pushJob{chatID: chat.ID, kind: "completed"}) // The suspended page still looks focused.
	event := nextDesktopEvent(t, sub)
	checkSessionNotificationPoll(t, apiRequest(a, http.MethodGet, "/api/session-notifications", "", cookie, ""), sessionNotificationRef{event.id, chat.ID, alice.ID, "completed"})
	if w := apiRequest(a, http.MethodGet, "/api/session-notifications/"+event.id, "", cookie, ""); w.Code != http.StatusOK {
		t.Fatalf("a workspace view hint hid native detail: %d %s", w.Code, w.Body.String())
	}
	a.enqueuePush(pushJob{chatID: other.ID, kind: "failed"}) // A later socket event is the sentinel.
	otherEvent := nextDesktopEvent(t, sub)
	frame := realtimeUntil(t, conn, func(m realtimeMessage) bool { return m.Type == "session_notification" })
	var ref sessionNotificationRef
	if err := json.Unmarshal(frame.Data, &ref); err != nil || ref.ID != otherEvent.id {
		t.Fatalf("workspace socket unexpectedly replayed a foreground event: %s", frame.Data)
	}
	realtimeWrite(t, conn, realtimeInput{Type: "view", ReadChat: chat.ID, ReadEvent: event.id})
	realtimeWrite(t, conn, realtimeInput{Type: "view", Visible: true, Focused: true, Chat: other.ID})
	waitNotificationView(t, a, cookie.Value, other.ID, true) // Prior read was processed.
	checkSessionNotificationPoll(t, apiRequest(a, http.MethodGet, "/api/session-notifications", "", cookie, ""), sessionNotificationRef{otherEvent.id, other.ID, alice.ID, "failed"})
	if w := apiRequest(a, http.MethodGet, "/api/session-notifications/"+event.id, "", cookie, ""); w.Code != http.StatusNotFound {
		t.Fatal("explicit read did not dismiss native detail", w.Code)
	}
}

func checkSessionNotificationPoll(t *testing.T, w *httptest.ResponseRecorder, want ...sessionNotificationRef) {
	t.Helper()
	var response struct {
		Events []sessionNotificationRef `json:"events"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Events == nil || !slices.Equal(response.Events, want) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("poll = %d %s, want %+v", w.Code, w.Body.String(), want)
	}
}

func TestSessionNotificationPollWakesWithoutWorkspacePresence(t *testing.T) {
	t.Parallel()
	a, _, alice, project, cookie, _ := realtimeFixture(t)
	chat, _ := a.store.CreateChat(alice.ID, project.ID, chatmodel.BackendCodex)
	other := testUser(t, a.store, "bob")
	otherProject := testProject(t, a.store, other)
	otherChat, _ := a.store.CreateChat(other.ID, otherProject.ID, chatmodel.BackendCodex)
	sub := (&Service{Store: a.store}).SubscribeDesktopNotifications()
	t.Cleanup(sub.Close)
	done, cancel := startWaitingSessionNotificationPoll(t, a, cookie, "")
	defer cancel()
	a.enqueuePush(pushJob{chatID: otherChat.ID, kind: "failed"})
	a.enqueuePush(pushJob{chatID: chat.ID, kind: "completed"})
	_ = nextDesktopEvent(t, sub)
	event := nextDesktopEvent(t, sub)
	checkSessionNotificationPoll(t, waitSessionNotificationPoll(t, done), sessionNotificationRef{event.id, chat.ID, alice.ID, "completed"})
	if people := a.presence.List(a.store); len(people) != 0 {
		t.Fatalf("native poll changed workspace presence: %+v", people)
	}
}

func TestSessionNotificationPollRevalidatesLoginWhileWaiting(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"revoked", "expired"} {
		t.Run(reason, func(t *testing.T) {
			a, _, alice, project, cookie, csrf := realtimeFixture(t)
			chat, _ := a.store.CreateChat(alice.ID, project.ID, chatmodel.BackendCodex)
			done, cancel := startWaitingSessionNotificationPoll(t, a, cookie, "")
			defer cancel()
			if reason == "revoked" {
				if w := apiRequest(a, http.MethodPost, "/api/logout", "", cookie, csrf); w.Code != http.StatusOK {
					t.Fatalf("logout = %d %s", w.Code, w.Body.String())
				}
			} else {
				if _, err := a.store.db.Exec(`UPDATE auth_sessions SET expires_at=? WHERE token_hash=?`, time.Now().Add(-time.Minute).UnixMilli(), tokenHash(cookie.Value)); err != nil {
					t.Fatal(err)
				}
				a.enqueuePush(pushJob{chatID: chat.ID, kind: "completed"})
			}
			if w := waitSessionNotificationPoll(t, done); w.Code != http.StatusUnauthorized {
				t.Fatalf("%s login poll = %d %s", reason, w.Code, w.Body.String())
			}
		})
	}
}

func TestSessionNotificationPollIdleCancellationAndShutdown(t *testing.T) {
	t.Parallel()
	a, _, _, _, cookie, _ := realtimeFixture(t)
	r := localRequest(http.MethodGet, "/api/session-notifications", nil)
	r.AddCookie(cookie)
	identity, err := a.identity(r)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	w.Header().Set("Cache-Control", "no-store") // Set by ServeHTTP on every API request.
	a.pollSessionNotifications(w, r, identity, time.Millisecond)
	checkSessionNotificationPoll(t, w)

	done, cancel := startWaitingSessionNotificationPoll(t, a, cookie, "")
	cancel()
	if w := waitSessionNotificationPoll(t, done); w.Body.Len() != 0 {
		t.Fatalf("canceled request wrote a response: %s", w.Body.String())
	}
	done, cancel = startWaitingSessionNotificationPoll(t, a, cookie, "")
	defer cancel()
	a.Close()
	if w := waitSessionNotificationPoll(t, done); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("stopping server poll = %d %s", w.Code, w.Body.String())
	}
}

func startWaitingSessionNotificationPoll(t *testing.T, a *App, cookie *http.Cookie, after string) (<-chan *httptest.ResponseRecorder, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := localRequest(http.MethodGet, "/api/session-notifications?after="+after, nil).WithContext(ctx)
	r.AddCookie(cookie)
	h := &a.store.notifications
	// These tests start one request at a time. Reset the idle wake so a new
	// channel signals that this request registered its snapshot.
	h.mu.Lock()
	h.pollWake = nil
	h.mu.Unlock()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		done <- w
	}()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		h.mu.Lock()
		ready := h.pollWake != nil
		h.mu.Unlock()
		if ready {
			return done, cancel
		}
	}
	t.Fatal("request did not start waiting for notifications")
	return nil, cancel
}

func waitSessionNotificationPoll(t *testing.T, done <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case w := <-done:
		return w
	case <-time.After(3 * time.Second):
		t.Fatal("notification poll did not finish promptly")
		return nil
	}
}
