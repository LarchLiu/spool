package workspace

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	chatmodel "spool/internal/model"
	"spool/relay"
)

type capturedAndroidPush struct {
	events   chan relay.PushMessage
	mu       sync.Mutex
	probeErr error
	probed   string
	expired  bool
}

func (p *capturedAndroidPush) Probe(_ context.Context, token string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.probed = token
	return p.probeErr
}

func (p *capturedAndroidPush) Send(ctx context.Context, event relay.PushMessage) error {
	p.mu.Lock()
	expired := p.expired
	p.mu.Unlock()
	if expired {
		return relay.ErrPushTokenExpired
	}
	select {
	case p.events <- event:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func androidPushHost(t *testing.T, sender relay.PushSender) *relay.Host {
	t.Helper()
	broker, err := relay.NewServer(relay.ServerOptions{AdminToken: strings.Repeat("a", 40), DataDir: t.TempDir(), PushSender: sender})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { broker.Close() })
	public := httptest.NewServer(broker)
	t.Cleanup(public.Close)
	_, token, err := broker.CreateRegistration("Android notifications")
	if err != nil {
		t.Fatal(err)
	}
	identity, _ := relay.NewIdentity()
	if _, err = relay.Register(t.Context(), public.URL, token, identity, public.Client()); err != nil {
		t.Fatal(err)
	}
	host, err := relay.NewHost(t.Context(), public.URL, token, identity, public.Client())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.Close() })
	return host
}
func deliverAndroidPushJob(t *testing.T, app *App, job pushJob) {
	t.Helper()
	queue := make(chan pushJob, 1)
	queue <- job
	close(queue)
	app.dispatchAndroidPush(t.Context(), queue)
}

func decryptAndroidFixture(t *testing.T, route, key, payload string) map[string]any {
	t.Helper()
	secret, err := base64.RawURLEncoding.DecodeString(key)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := aes.NewCipher(secret)
	gcm, _ := cipher.NewGCM(block)
	bytes, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || len(bytes) < gcm.NonceSize() {
		t.Fatal("bad ciphertext")
	}
	plain, err := gcm.Open(nil, bytes[:gcm.NonceSize()], bytes[gcm.NonceSize():], []byte(route))
	if err != nil {
		t.Fatal(err)
	}
	var note map[string]any
	if err = json.Unmarshal(plain, &note); err != nil {
		t.Fatal(err)
	}
	return note
}
func TestAndroidPushRevocationUsesPersistentServerIdentity(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	app := NewApp(store, &fakeRunner{}, "", "")
	t.Cleanup(func() { app.Close() })
	user := testUser(t, store, "alice")
	cookie, csrf := loginRequest(t, app, user.Username)
	identityDir := filepath.Join(store.Root(), "relay")
	assertIdentity := func(want string) {
		t.Helper()
		response := apiRequest(app, "GET", "/api/me", "", cookie, "")
		var profile struct {
			ID string `json:"push_server_id"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &profile); response.Code != 200 || err != nil || profile.ID != want {
			t.Fatalf("/api/me status=%d identity=%q, want %q (decode: %v)", response.Code, profile.ID, want, err)
		}
	}
	assertIdentity("")
	if _, err := os.Stat(filepath.Join(identityDir, "identity.json")); !os.IsNotExist(err) {
		t.Fatalf("reading identity must not create it: %v", err)
	}
	identity, err := relay.LoadIdentity(identityDir)
	if err != nil {
		t.Fatal(err)
	}
	assertIdentity(identity.ID()) // No active Relay is needed to identify the subscription store.
	const route = "test-push-cleanup"
	if _, err := store.db.Exec(`INSERT INTO android_push_subscriptions(route,user_id,token_hash,fcm_token,secret,language,updated_at) VALUES(?,?,?,?,?,?,?)`, route, user.ID, tokenHash(cookie.Value), "token", androidPushTestKey, "en", 1); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id     string
		status int
		left   int
	}{{strings.Repeat("a", 52), http.StatusConflict, 1}, {identity.ID(), http.StatusOK, 0}} {
		response := apiRequest(app, "POST", "/api/push/android/unsubscribe", `{"route":"`+route+`","expected_push_server_id":"`+tc.id+`"}`, cookie, csrf)
		var count int
		if err := store.db.QueryRow(`SELECT COUNT(*) FROM android_push_subscriptions WHERE route=?`, route).Scan(&count); err != nil || response.Code != tc.status || count != tc.left {
			t.Fatalf("unsubscribe status=%d, matching rows=%d, error=%v", response.Code, count, err)
		}
	}
}

func TestAndroidPushEncryptedCrossClientWireContract(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("../../android/app/src/test/resources/push-notification.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Route, Key, Payload string
		Note                map[string]any
	}
	if err = json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	plain := decryptAndroidFixture(t, fixture.Route, fixture.Key, fixture.Payload)
	if plain["title"] != fixture.Note["title"] || plain["id"] != fixture.Note["id"] {
		t.Fatal(plain)
	}
	payload, err := encryptAndroidPush(fixture.Route, fixture.Key, fixture.Note)
	if err != nil {
		t.Fatal(err)
	}
	if decryptAndroidFixture(t, fixture.Route, fixture.Key, payload)["title"] != fixture.Note["title"] {
		t.Fatal("encryption contract changed")
	}
}
func TestAndroidPushConfigRequiresAuthAndFollowsActiveRelay(t *testing.T) {
	t.Parallel()
	const endpoint = "/api/push/android/config"
	const pkg = "com.cloudgeek.spool.android.dev"
	const body = `{"package":"` + pkg + `"}`
	store := testStore(t)
	testUser(t, store, "alice")
	a := NewApp(store, &fakeRunner{}, "", "")
	t.Cleanup(func() { a.Close() })
	cookie, csrf := loginRequest(t, a, "alice")
	assertStatus := func(payload string, cookie *http.Cookie, csrf string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := apiRequest(a, http.MethodPost, endpoint, payload, cookie, csrf)
		if w.Code != want {
			t.Fatalf("config %d %s, want %d", w.Code, w.Body, want)
		}
		return w
	}
	assertStatus(body, nil, "", http.StatusUnauthorized)
	assertStatus(body, cookie, "", http.StatusForbidden)
	assertStatus(`{"package":"com.example/invalid"}`, cookie, csrf, http.StatusBadRequest)
	assertStatus(body, cookie, csrf, http.StatusServiceUnavailable)

	newHost := func(project string, status int) *relay.Host {
		t.Helper()
		key, err := relay.NewIdentity()
		if err != nil {
			t.Fatal(err)
		}
		credential := strings.Repeat("p", 40)
		host, err := relay.NewHost(t.Context(), "https://relay.example", credential, key, &http.Client{Transport: pushTransport(func(r *http.Request) (*http.Response, error) {
			var input map[string]string
			if r.Method != http.MethodPost || r.URL.Path != "/v1/push" || json.NewDecoder(r.Body).Decode(&input) != nil || len(input) != 1 || input["config_package"] != pkg || r.Header.Get("Authorization") != "Bearer "+credential || r.Header.Get("X-Spool-Signature") == "" {
				t.Errorf("workspace did not forward signed package lookup: %s %s %+v", r.Method, r.URL, input)
			}
			response := pushResponse(status)
			if status == http.StatusOK {
				response.Body = io.NopCloser(strings.NewReader(`{"project_id":"` + project + `","application_id":"1:4321:android:abcd","api_key":"public-key","sender_id":"4321","private_key":"must-not-forward"}`))
			}
			return response, nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { host.Close() })
		return host
	}
	for _, project := range []string{"first-project", "second-project"} {
		a.androidPushHost.Store(newHost(project, http.StatusOK))
		w := assertStatus(body, cookie, csrf, http.StatusOK)
		var config map[string]string
		if w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &config) != nil || len(config) != 4 || config["project_id"] != project || config["application_id"] != "1:4321:android:abcd" || config["api_key"] != "public-key" || config["sender_id"] != "4321" {
			t.Fatalf("unexpected config response: %s", w.Body)
		}
	}
	for _, test := range []struct{ upstream, expected int }{
		{http.StatusNotFound, http.StatusNotFound},
		{http.StatusServiceUnavailable, http.StatusServiceUnavailable},
		{http.StatusBadRequest, http.StatusServiceUnavailable}, // An old relay doesn't know this signed operation.
		{http.StatusUnauthorized, http.StatusServiceUnavailable},
	} {
		a.androidPushHost.Store(newHost("", test.upstream))
		assertStatus(body, cookie, csrf, test.expected)
	}
}

func TestAndroidPushProjectBindingRefreshAndDelivery(t *testing.T) {
	t.Parallel()
	const endpoint = "/api/push/android/subscribe"
	const header = "X-Spool-Push-Project"
	const first = "first-project"
	const second = "second-project"
	var activeProject = first
	deliveries := make(chan relay.PushMessage, 4)
	a, _, chat := androidPushDispatchFixture(t, func(r *http.Request) (*http.Response, error) {
		var msg relay.PushMessage
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			return nil, err
		}
		if msg.ProjectID != "" && msg.ProjectID != activeProject {
			return pushResponse(http.StatusPreconditionFailed), nil
		}
		if msg.Probe {
			response := pushResponse(http.StatusNoContent)
			response.Header.Set(header, activeProject)
			return response, nil
		}
		deliveries <- msg
		return pushResponse(http.StatusNoContent), nil
	})
	cookie, csrf := loginRequest(t, a, "alice")
	route := chatmodel.NewID()
	values := map[string]string{"route": route, "token": strings.Repeat("device-token", 3), "key": androidPushTestKey, "language": "en"}
	subscribe := func(project string, want int) {
		t.Helper()
		if project != "" {
			values["project_id"] = project
		} else {
			delete(values, "project_id")
		}
		body, _ := json.Marshal(values)
		if w := apiRequest(a, http.MethodPost, endpoint, string(body), cookie, csrf); w.Code != want {
			t.Fatalf("subscribe %s: %d %s, want %d", project, w.Code, w.Body, want)
		}
	}
	boundProject := func(want string) {
		t.Helper()
		var project string
		if err := a.store.db.QueryRow(`SELECT project_id FROM android_push_subscriptions WHERE route=?`, route).Scan(&project); err != nil || project != want {
			t.Fatalf("binding %q, %v, want %q", project, err, want)
		}
	}
	subscribe(first, http.StatusOK)
	boundProject(first)
	job := pushJob{eventID: "push-project-binding", chatID: chat, kind: "completed"}
	deliver := func() {
		job.queuedAt = time.Now()
		deliverAndroidPushJob(t, a, job)
	}
	deliver()
	if len(deliveries) != 1 || (<-deliveries).ProjectID != first {
		t.Fatal("delivery must carry the stored project")
	}

	activeProject = "" // A legacy relay probes successfully but cannot report its project.
	subscribe("", http.StatusOK)
	boundProject(first)
	activeProject = second
	subscribe(first, http.StatusConflict)
	boundProject(first)
	deliver()
	if len(deliveries) != 0 {
		t.Fatal("delivery bypassed its bound project after a relay switch")
	}
	boundProject(first)          // Mismatch must not delete the old registration.
	subscribe("", http.StatusOK) // A legacy APK can still re-enroll on the upgraded relay.
	boundProject(second)
	deliver()
	if len(deliveries) != 1 || (<-deliveries).ProjectID != second {
		t.Fatal("delivery did not recover after re-enrollment")
	}
}

func TestAndroidPushProjectBindingMigratesExistingStore(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	testUser(t, store, "alice")
	_, identity, err := store.login("alice", "test-password-2026")
	if err != nil {
		store.Close()
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`ALTER TABLE android_push_subscriptions DROP COLUMN project_id`); err != nil {
		store.Close()
		t.Fatal(err)
	}
	const route = "legacy-route-0001"
	const token = "legacy-device-token"
	if _, err := store.db.Exec(`INSERT INTO android_push_subscriptions VALUES(?,?,?,?,?,?,?)`, route, identity.User.ID, identity.TokenHash, token, androidPushTestKey, "en", 1); err != nil {
		store.Close()
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		store, err = OpenStore(root)
		if err != nil {
			t.Fatal(err)
		}
		var storedToken, project string
		queryErr := store.db.QueryRow(`SELECT fcm_token,project_id FROM android_push_subscriptions WHERE route=?`, route).Scan(&storedToken, &project)
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		if queryErr != nil || storedToken != token || project != "" {
			t.Fatalf("legacy subscription not preserved: token=%q, project=%q, error=%v", storedToken, project, queryErr)
		}
	}
}

func TestAndroidPushSubscriptionsAuthorizeEventsAndShareDesktopIDs(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	alice, bob := testUser(t, store, "alice"), testUser(t, store, "bob")
	project := testProject(t, store, alice, bob)
	chat, err := store.CreateChat(alice.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp(store, &fakeRunner{}, "", "")
	t.Cleanup(func() { app.Close() })
	app.androidPush.queue = make(chan pushJob, 16)
	owner, csrf := loginRequest(t, app, "alice")
	other, otherCSRF := loginRequest(t, app, "bob")
	sender := &capturedAndroidPush{events: make(chan relay.PushMessage, 16)}
	route, key := chatmodel.NewID(), base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))
	body, _ := json.Marshal(map[string]string{"route": route, "token": strings.Repeat("device-token", 3), "key": key, "language": "zh-CN"})
	subscribe := func() int {
		return apiRequest(app, "POST", "/api/push/android/subscribe", string(body), owner, csrf).Code
	}
	if code := subscribe(); code != 503 {
		t.Fatal("unconfigured push", code)
	}
	app.androidPushHost.Store(androidPushHost(t, sender))
	if w := apiRequest(app, "POST", "/api/push/android/subscribe", string(body), owner, ""); w.Code == 200 {
		t.Fatal("CSRF bypass")
	}
	for _, result := range []struct {
		err  error
		code int
	}{
		{relay.ErrPushTokenExpired, http.StatusGone},
		{errors.New("provider unavailable"), http.StatusServiceUnavailable},
		{nil, http.StatusOK},
	} {
		sender.mu.Lock()
		sender.probeErr = result.err
		sender.mu.Unlock()
		if code := subscribe(); code != result.code {
			t.Fatalf("subscribe with provider result %v: status %d, want %d", result.err, code, result.code)
		}
	}
	sender.mu.Lock()
	probed := sender.probed
	sender.mu.Unlock()
	if probed != strings.Repeat("device-token", 3) || len(sender.events) != 0 {
		t.Fatal("subscribe must validate the supplied token without sending a notification")
	}
	otherRoute := chatmodel.NewID()
	otherBody, _ := json.Marshal(map[string]string{"route": otherRoute, "token": strings.Repeat("other-token", 3), "key": key, "language": "en"})
	if w := apiRequest(app, "POST", "/api/push/android/subscribe", string(otherBody), other, otherCSRF); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	sub := store.notifications.subscribe("", false)
	defer sub.Close()
	for _, kind := range []string{"completed", "failed", "approval"} {
		job := pushJob{chatID: chat.ID, turnID: "turn-12345678", kind: kind}
		if kind == "approval" {
			job.approvalID = "approval-12345678"
			app.approvals[job.approvalID] = &pendingApproval{chatID: chat.ID, turnID: job.turnID}
		}
		app.enqueuePush(job)
		queued := <-app.androidPush.queue
		event := nextDesktopEvent(t, sub)
		deliverAndroidPushJob(t, app, queued)
		if len(sender.events) != 1 {
			t.Fatal("wrong recipient count", len(sender.events))
		}
		sent := <-sender.events
		note := decryptAndroidFixture(t, route, key, sent.Payload)
		if sent.Route != route || note["user"] != alice.ID || note["kind"] != kind || note["id"] != event.id || note["id"] != queued.eventID {
			t.Fatal(note)
		}
	}
	identity, _ := store.authenticate(owner.Value)
	view := store.notifications.subscribe(identity.TokenHash, true)
	defer view.Close()
	view.SetView(true, chat.ID)
	app.enqueuePush(pushJob{chatID: chat.ID, kind: "completed"})
	deliverAndroidPushJob(t, app, <-app.androidPush.queue)
	if len(sender.events) != 0 {
		t.Fatal("viewed session pushed")
	}
	view.SetView(false, "")
	if err := store.logout(identity.TokenHash); err != nil {
		t.Fatal(err)
	}
	app.enqueuePush(pushJob{chatID: chat.ID, kind: "failed"})
	deliverAndroidPushJob(t, app, <-app.androidPush.queue)
	if len(sender.events) != 0 {
		t.Fatal("logged out device pushed")
	}
	var count int
	store.db.QueryRow(`SELECT count(*) FROM android_push_subscriptions WHERE user_id=?`, alice.ID).Scan(&count)
	if count != 0 {
		t.Fatal("logout retained subscription")
	}
}
func TestAndroidPushInvalidTokenRemovedAndMessagesReachRecipient(t *testing.T) {
	t.Parallel()
	f := newMessagePushFixture(t)
	a := f.app
	a.androidPush.queue = make(chan pushJob, 16)
	sender := &capturedAndroidPush{events: make(chan relay.PushMessage, 16)}
	a.androidPushHost.Store(androidPushHost(t, sender))
	route, key := chatmodel.NewID(), base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("x", 32)))
	bob := f.identities["bob"]
	if _, err := a.store.db.Exec(`INSERT INTO android_push_subscriptions(route,user_id,token_hash,fcm_token,secret,language,updated_at) VALUES(?,?,?,?,?,?,?)`, route, bob.User.ID, bob.TokenHash, strings.Repeat("phone", 8), key, "en", 1); err != nil {
		t.Fatal(err)
	}
	message, code := a.publishDirectMessage(f.clients["alice"], realtimeInput{Type: "direct_message", To: bob.User.ID, Text: "hello", RequestID: chatmodel.NewID()})
	if code != "" {
		t.Fatal(code)
	}
	job := <-a.androidPush.queue
	deliverAndroidPushJob(t, a, job)
	if len(sender.events) != 1 {
		t.Fatal("missing message notification")
	}
	note := decryptAndroidFixture(t, route, key, (<-sender.events).Payload)
	if note["id"] != message.ID || note["peer"] != f.users["alice"].ID || note["kind"] != "direct_message" {
		t.Fatal(note)
	}
	sender.mu.Lock()
	sender.expired = true
	sender.mu.Unlock()
	deliverAndroidPushJob(t, a, job)
	var count int
	a.store.db.QueryRow(`SELECT count(*) FROM android_push_subscriptions WHERE route=?`, route).Scan(&count)
	if count != 0 {
		t.Fatal("invalid FCM token retained")
	}
}

const androidPushTestKey = "a2tra2tra2tra2tra2tra2tra2tra2tra2tra2tra2s"

func androidPushDispatchFixture(t *testing.T, transport pushTransport) (*App, authIdentity, string) {
	t.Helper()
	store := testStore(t)
	alice := testUser(t, store, "alice")
	project := testProject(t, store, alice)
	chat, err := store.CreateChat(alice.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	_, identity, err := store.login(alice.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	key, err := relay.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	host, err := relay.NewHost(t.Context(), "https://relay.example", strings.Repeat("a", 40), key, &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.Close() })
	a := NewApp(store, &fakeRunner{}, "", "")
	a.androidPushHost.Store(host)
	t.Cleanup(func() { a.Close() })
	return a, identity, chat.ID
}

func addAndroidPushTestRoute(t *testing.T, app *App, identity authIdentity, route string) {
	t.Helper()
	if _, err := app.store.db.Exec(`INSERT INTO android_push_subscriptions(route,user_id,token_hash,fcm_token,secret,language,updated_at) VALUES(?,?,?,?,?,?,?)`, route, identity.User.ID, identity.TokenHash, strings.Repeat("device", 6), androidPushTestKey, "en", 1); err != nil {
		t.Fatal(err)
	}
}

func androidPushRequest(t *testing.T, r *http.Request) (relay.PushMessage, map[string]any) {
	t.Helper()
	var msg relay.PushMessage
	if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
		t.Error(err)
		return msg, nil
	}
	return msg, decryptAndroidFixture(t, msg.Route, androidPushTestKey, msg.Payload)
}

func TestAndroidPushRateLimitedDeliveryDoesNotDelayOtherRoutesOrEvents(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const slow = "a-slow-route-001"
		const healthy = "b-healthy-route-001"
		const first = "event-first-001"
		const second = "event-later-001"
		type attempt struct {
			at        time.Time
			route, id string
			sentAt    int64
		}
		calls := make(chan attempt, 10)
		release := make(chan struct{})
		initial := true // The retry is scheduled only after the first response.
		a, identity, chat := androidPushDispatchFixture(t, func(r *http.Request) (*http.Response, error) {
			msg, note := androidPushRequest(t, r)
			id, _ := note["id"].(string)
			sentAt, _ := note["sent_at"].(float64)
			calls <- attempt{time.Now(), msg.Route, id, int64(sentAt)}
			if msg.Route == slow && id == first && initial {
				initial = false
				select {
				case <-r.Context().Done():
					return nil, r.Context().Err()
				case <-release:
				}
				response := pushResponse(http.StatusTooManyRequests)
				response.Header.Set("Retry-After", "10")
				return response, nil
			}
			return pushResponse(http.StatusNoContent), nil
		})
		for _, route := range []string{slow, healthy} {
			addAndroidPushTestRoute(t, a, identity, route)
		}
		assertCalls := func(want map[string]string, sentAt int64) {
			t.Helper()
			synctest.Wait()
			if len(calls) != len(want) {
				t.Fatalf("got %d calls, want %d", len(calls), len(want))
			}
			for len(calls) > 0 {
				call := <-calls
				if want[call.route] != call.id || call.sentAt != sentAt {
					t.Fatalf("unexpected attempt: %+v", call)
				}
				delete(want, call.route)
			}
		}
		at := time.Now()
		a.enqueuePush(pushJob{eventID: first, chatID: chat, kind: "completed"})
		assertCalls(map[string]string{slow: first, healthy: first}, at.UnixMilli())
		time.Sleep(time.Second)
		close(release)
		rejectedAt := time.Now()
		synctest.Wait()
		a.enqueuePush(pushJob{eventID: second, chatID: chat, kind: "failed"})
		assertCalls(map[string]string{slow: second, healthy: second}, time.Now().UnixMilli())
		time.Sleep(10*time.Second - time.Millisecond)
		assertCalls(nil, 0)
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if len(calls) != 1 {
			t.Fatalf("got %d retries after Retry-After, want one", len(calls))
		}
		call := <-calls
		if call.id != first || call.route != slow || call.sentAt != at.UnixMilli() || call.at.Before(rejectedAt.Add(10*time.Second)) {
			t.Fatalf("unexpected retry: %+v", call)
		}
	})
}

func TestAndroidPushAttemptBoundedByRemainingLifetime(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const route = "expiry-test-route"
		attempts := make(chan time.Duration, 4)
		canceled := make(chan error, 1)
		a, identity, chat := androidPushDispatchFixture(t, func(r *http.Request) (*http.Response, error) {
			_, note := androidPushRequest(t, r)
			deadline, _ := r.Context().Deadline()
			attempts <- time.Until(deadline)
			if note["id"] == "test-retry-after" {
				response := pushResponse(http.StatusTooManyRequests)
				response.Header.Set("Retry-After", "3")
				return response, nil
			}
			<-r.Context().Done()
			canceled <- r.Context().Err()
			return nil, r.Context().Err()
		})
		addAndroidPushTestRoute(t, a, identity, route)
		job := pushJob{eventID: "test-expired", chatID: chat, kind: "completed", queuedAt: time.Now().Add(-sessionNotificationLifetime)}
		deliverAndroidPushJob(t, a, job)
		if len(attempts) != 0 {
			t.Fatal("already expired delivery reached Relay")
		}
		job.eventID = "test-retry-after"
		job.queuedAt = time.Now().Add(-sessionNotificationLifetime + 2*time.Second)
		start := time.Now()
		deliverAndroidPushJob(t, a, job)
		if len(attempts) != 1 || time.Since(start) != 0 || <-attempts != 2*time.Second {
			t.Fatal("retry was not discarded when Retry-After exceeded remaining lifetime")
		}
		job.eventID = "test-in-flight"
		deliverAndroidPushJob(t, a, job)
		if len(attempts) != 1 || <-attempts != 2*time.Second || !errors.Is(<-canceled, context.DeadlineExceeded) {
			t.Fatal("request was not canceled at expiry")
		}
	})
}

func TestAndroidPushRetryRechecksApprovalAndRegistration(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"approval decided", "logout", "registration refreshed during 410"} {
		t.Run(change, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const route = "updated-device-001"
				const approval = "approval-event-001"
				calls := make(chan struct{}, androidPushAttempts)
				release := make(chan struct{})
				a, identity, chat := androidPushDispatchFixture(t, func(r *http.Request) (*http.Response, error) {
					calls <- struct{}{}
					if change == "registration refreshed during 410" {
						select {
						case <-release:
							return pushResponse(http.StatusGone), nil
						case <-r.Context().Done():
							return nil, r.Context().Err()
						}
					}
					response := pushResponse(http.StatusTooManyRequests)
					response.Header.Set("Retry-After", "2")
					return response, nil
				})
				addAndroidPushTestRoute(t, a, identity, route)
				a.approvals[approval] = &pendingApproval{chatID: chat}
				a.enqueuePush(pushJob{approvalID: approval, chatID: chat, kind: "approval"})
				synctest.Wait()
				if len(calls) != 1 {
					t.Fatalf("got %d first attempts, want one", len(calls))
				}
				switch change {
				case "approval decided":
					a.liveMu.Lock()
					a.approvals[approval].decided = true
					a.liveMu.Unlock()
				case "logout":
					if err := a.store.logout(identity.TokenHash); err != nil {
						t.Fatal(err)
					}
				case "registration refreshed during 410":
					if _, err := a.store.db.Exec(`UPDATE android_push_subscriptions SET updated_at=2 WHERE route=?`, route); err != nil {
						t.Fatal(err)
					}
					close(release)
				}
				time.Sleep(2 * time.Second)
				synctest.Wait()
				if len(calls) != 1 {
					t.Fatal("a stale delivery was retried")
				}
				if change == "registration refreshed during 410" {
					var updatedAt int
					if err := a.store.db.QueryRow(`SELECT updated_at FROM android_push_subscriptions WHERE route=?`, route).Scan(&updatedAt); err != nil || updatedAt != 2 {
						t.Fatalf("late 410 removed refreshed registration: updated_at=%d, error=%v", updatedAt, err)
					}
				}
			})
		})
	}
}

func TestAndroidPushShutdownCancelsAttemptsAndDelayedRetries(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const waiting = "waiting-device-01"
		const blocked = "blocked-device-01"
		calls := make(chan string, 5)
		ended := make(chan struct{}, 1)
		a, identity, chat := androidPushDispatchFixture(t, func(r *http.Request) (*http.Response, error) {
			msg, _ := androidPushRequest(t, r)
			calls <- msg.Route
			if msg.Route == waiting {
				response := pushResponse(http.StatusTooManyRequests)
				response.Header.Set("Retry-After", "60")
				return response, nil
			}
			<-r.Context().Done()
			ended <- struct{}{}
			return nil, r.Context().Err()
		})
		for _, route := range []string{waiting, blocked} {
			addAndroidPushTestRoute(t, a, identity, route)
		}
		a.enqueuePush(pushJob{chatID: chat, kind: "completed"})
		synctest.Wait()
		if len(calls) != 2 {
			t.Fatalf("got %d first attempts, want two", len(calls))
		}
		at := time.Now()
		a.closePush()
		if len(ended) != 1 || time.Since(at) != 0 {
			t.Fatal("closing must cancel and wait for the in-flight request immediately")
		}
		time.Sleep(time.Minute)
		if len(calls) != 2 {
			t.Fatal("a pending retry was sent after shutdown")
		}
	})
}
