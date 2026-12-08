package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo"
	"spool/internal/asr"
)

func TestDesktopMeetingDocumentScope(t *testing.T) {
	const base = "http://127.0.0.1:8787/web/mount/"
	for _, tc := range []struct {
		path   string
		plugin bool
		want   bool
	}{
		{"meetings.html?project=project-1&account=account-1&meeting=meeting-1", true, true},
		{"meetings.html?project=project-1&account=account-1&account=account-2", true, false},
		{"meetings.html?project=project-2&account=account-1", true, false},
		{"../other/meetings.html?project=project-1&account=account-1", true, false},
		{"meetings.html?project=project-1&account=account-1", false, false},
		{"?chat=meeting-1", false, true},
	} {
		if got := desktopMeetingPageAllowed(base, base+tc.path, "project-1", "account-1", tc.plugin); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.path, got, tc.want)
		}
	}
	request := projectPluginRequest{ID: "meetings", Account: "account-1", Project: "project-1"}
	if target, ok := projectPluginChatNavigation(base, base+"?chat=chat-id-1", request); !ok || target.User != "account-1" || target.URL != "/?chat=chat-id-1" {
		t.Fatalf("chat link: %+v %v", target, ok)
	}
	if _, ok := projectPluginChatNavigation(base, "http://127.0.0.1:8787/web/other/?chat=chat-id-1", request); ok {
		t.Fatal("accepted another server's mount")
	}
}

func TestDesktopMeetingNavigation(t *testing.T) {
	const base = "http://127.0.0.1:8787/web/mount/"
	const origin = "http://127.0.0.1:8787"
	const query = "?id=request-id&account=account-1&action="
	for _, tc := range []struct {
		name, target      string
		reserved, allowed bool
	}{
		{"chat reads status", origin + desktopMeetingPath + query + "status&project=", true, true},
		{"meeting starts", origin + desktopMeetingPath + query + "start&project=project-1&title=Weekly+review", true, true},
		{"chat cannot start", origin + desktopMeetingPath + query + "start&project=", true, false},
		{"chat can discard confirmed local job", origin + desktopMeetingPath + query + "discard&project=&local_id=local-job", true, true},
		{"cannot discard without a local job", origin + desktopMeetingPath + query + "discard&project=", true, false},
		{"duplicate account", origin + desktopMeetingPath + query + "status&account=account-2", true, false},
		{"injected address", origin + desktopMeetingPath + query + "status&address=other", true, false},
		{"fragment", origin + desktopMeetingPath + query + "status#fragment", true, false},
		{"encoded path", origin + "/__desktop/%6Deeting" + query + "status", true, false},
		{"other origin", "https://example.invalid" + desktopMeetingPath + query + "status", false, false},
		{"other path", origin + "/meetings.html" + query + "status", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request, reserved, allowed := desktopMeetingNavigation(base, tc.target)
			if reserved != tc.reserved || allowed != tc.allowed {
				t.Fatalf("reserved=%v allowed=%v; want %v, %v", reserved, allowed, tc.reserved, tc.allowed)
			}
			if allowed && (request.ID != "request-id" || request.Account != "account-1") {
				t.Fatalf("incorrect request scope: %+v", request)
			}
			if allowed && request.Action == "start" && (request.Project != "project-1" || request.Title != "Weekly review") {
				t.Fatalf("incorrect start parameters: %+v", request)
			}
		})
	}
}

func TestDesktopMeetingChatStatusRecoversOriginalProject(t *testing.T) {
	const mount = "/web/recovery/"
	const meetingID = "previous-meeting"
	const cookie = "recovery-token"
	const csrf = "recovery-csrf"
	scope := desktopMeetingScope{Server: mount, Account: "original-account", Project: "original-project"}
	dir := filepath.Join(t.TempDir(), "meetings")
	factory := newDesktopMeetingTestFactory()
	config := desktopMeetingTestConfig(factory)
	wav := asr.EncodePCM16WAV(make([]int16, config.chunkSamples), desktopMeetingRate)
	desktopMeetingWriteRecoveryFixture(t, dir, "00000000-0000-0000-0000-000000000001", desktopMeetingManifest{
		Server: desktopMeetingKey(scope.Server), Account: desktopMeetingKey(scope.Account), Project: scope.Project,
		Title: "Pending recording", ID: meetingID, AckSeq: 1, AckMS: 100,
	}, map[string][]byte{"0002.wav": wav})
	var chunks, finishes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		base := mount + "api/project-plugins/" + scope.Project + "/meetings/" + meetingID
		if got := req.Header.Get("Cookie"); got != "spool_session="+cookie || req.URL.Query().Get("account") != scope.Account {
			t.Errorf("recovery did not retain the authenticated account and cookie")
		}
		if req.Method == http.MethodPost && req.Header.Get("X-CSRF-Token") != csrf {
			t.Error("recovery write lost its CSRF token")
		}
		switch {
		case req.Method == http.MethodHead && req.URL.Path == base:
		case req.Method == http.MethodPost && req.URL.Path == base+"/chunks":
			if req.URL.Query().Get("seq") != "2" || req.URL.Query().Get("offset_ms") != "100" {
				t.Errorf("unexpected recovered chunk: %s", req.URL.RawQuery)
			}
			chunks.Add(1)
		case req.Method == http.MethodPost && req.URL.Path == base+"/finish":
			finishes.Add(1)
		default:
			t.Errorf("unexpected recovery route: %s %s", req.Method, req.URL.Path)
			http.NotFound(w, req)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	r := desktopMeetingTestRecorder(t, dir, config)
	defer r.shutdown()
	base, err := url.Parse(server.URL + mount)
	if err != nil {
		t.Fatal(err)
	}
	chatScope := desktopMeetingScope{Server: scope.Server, Account: scope.Account}
	state := desktopMeetingTestSnapshot(t, r, chatScope)
	if !state.NeedsAttach || state.Project != scope.Project || state.PendingMS != 100 {
		t.Fatalf("projectless chat did not find its pending recording: %+v", state)
	}
	transport := &desktopMeetingHTTP{base: *base, cookie: &http.Cookie{Name: "spool_session", Value: cookie},
		loginCtx: t.Context(), account: chatScope.Account, csrf: csrf}
	for _, wrong := range []desktopMeetingScope{
		{Server: "/web/other/", Account: scope.Account},
		{Server: scope.Server, Account: "other-account"},
	} {
		if s := desktopMeetingTestSnapshot(t, r, wrong); s.Status != "" {
			t.Fatalf("another server or account saw a pending recording: %+v", s)
		}
	}
	if _, err := recoverDesktopMeetingForStatus(r, chatScope, transport, state); err != nil {
		t.Fatal(err)
	}
	desktopMeetingEventually(t, func() bool { return desktopMeetingTestSnapshot(t, r, chatScope).Status == "" })
	if chunks.Load() != 1 || finishes.Load() != 1 {
		t.Fatalf("recovery did not upload and finish exactly once: chunks=%d finishes=%d", chunks.Load(), finishes.Load())
	}
	if len(factory.opened) != 0 || transport.project != "" {
		t.Fatal("recovery reopened the microphone or mutated the projectless transport")
	}
}

type desktopMeetingTestRoundTripper func(*http.Request) (*http.Response, error)

func (f desktopMeetingTestRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestDesktopMeetingUploadRequestDeadlines(t *testing.T) {
	fullChunk := asr.EncodePCM16WAV(make([]int16, desktopMeetingChunkSamples), desktopMeetingRate)
	shortChunk := asr.EncodePCM16WAV(make([]int16, desktopMeetingRate/10), desktopMeetingRate)
	// A 30-second chunk over a 128 kbit/s uplink already takes about a minute.
	slowUpload := time.Duration(len(fullChunk))*8*time.Second/128_000 + 2*time.Second
	for _, tc := range []struct {
		name, kind                 string
		wav                        []byte
		latency, cancelAt, maxWait time.Duration
		direct, wantSuccess        bool
	}{
		{name: "full chunk over slow uplink", kind: "upload", wav: fullChunk, latency: slowUpload, maxWait: slowUpload, wantSuccess: true},
		{name: "response after server read budget", kind: "upload", wav: fullChunk, latency: 76 * time.Second, maxWait: 76 * time.Second, direct: true, wantSuccess: true},
		{name: "stalled full chunk", kind: "upload", wav: fullChunk, latency: 2 * time.Minute, maxWait: 90 * time.Second},
		{name: "stalled direct upload", kind: "upload", wav: fullChunk, latency: 2 * time.Minute, maxWait: 90 * time.Second, direct: true},
		{name: "stalled short chunk", kind: "upload", wav: shortChunk, latency: 2 * time.Minute, maxWait: 90 * time.Second},
		{name: "stalled authorization check", kind: "check", latency: time.Minute, maxWait: 12 * time.Second},
		{name: "logout during upload", kind: "upload", wav: fullChunk, latency: time.Minute, cancelAt: time.Second, maxWait: time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				login, logout := context.WithCancel(t.Context())
				defer logout()
				oldTransport := desktopMeetingClient.Transport
				t.Cleanup(func() { desktopMeetingClient.Transport = oldTransport })
				var requestSeen bool
				desktopMeetingClient.Transport = desktopMeetingTestRoundTripper(func(req *http.Request) (*http.Response, error) {
					requestSeen = true
					if req.Body != nil {
						defer req.Body.Close()
						n, err := io.Copy(io.Discard, req.Body)
						if err != nil || n != int64(len(tc.wav)) {
							t.Errorf("上传请求体大小 = %d，错误 = %v", n, err)
						}
					}
					delay := time.NewTimer(tc.latency)
					defer delay.Stop()
					select {
					case <-req.Context().Done():
						return nil, req.Context().Err()
					case <-delay.C:
						return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
					}
				})
				if tc.cancelAt > 0 {
					timer := time.AfterFunc(tc.cancelAt, logout)
					defer timer.Stop()
				}
				transport := &desktopMeetingHTTP{
					base:   url.URL{Scheme: "http", Host: "127.0.0.1"},
					cookie: &http.Cookie{Name: "spool_session", Value: "test-cookie"}, loginCtx: login,
					account: "account-1", project: "project-1",
				}
				start := time.Now()
				var err error
				if tc.direct {
					err = transport.Upload(t.Context(), "meeting-1", 1, 0, tc.wav)
				} else {
					req := desktopMeetingRequest{kind: tc.kind, id: "meeting-1", seq: 1, wav: tc.wav}
					_, err = req.send(t.Context(), transport)
				}
				if elapsed := time.Since(start); !requestSeen || (err == nil) != tc.wantSuccess || elapsed > tc.maxWait {
					t.Fatalf("已发送 = %v，耗时 = %v，错误 = %v，预期成功 = %v，最大等待 = %v", requestSeen, elapsed, err, tc.wantSuccess, tc.maxWait)
				}
			})
		})
	}
}

func TestDesktopMeetingTransportKeepsAuthInScope(t *testing.T) {
	const mount = "/web/server/"
	const cookieName = "spool_remote_server___Host-spool_session"
	cookies := []mygo.Cookie{
		{Name: "spool_session", Path: "/", Value: "different-account", HTTPOnly: true},
		{Name: cookieName, Path: mount, Value: "expected-token", HTTPOnly: true},
	}
	cookie, err := selectDesktopMeetingCookie(cookies, cookieName, mount)
	if err != nil || cookie.Value != "expected-token" {
		t.Fatalf("scoped cookie: %v %v", cookie, err)
	}
	if _, err := selectDesktopMeetingCookie(append(cookies, cookies[1]), cookieName, mount); !errors.Is(err, errDesktopMeetingAuthorization) {
		t.Fatal("accepted ambiguous cookies")
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("transcription upload followed redirect")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != cookieName+"=expected-token" || !strings.HasPrefix(r.URL.Path, mount+"api/") {
			t.Error("request escaped its expected mount or sent the wrong cookie")
		}
		switch strings.TrimPrefix(r.URL.Path, mount+"api/") {
		case "me":
			fmt.Fprint(w, `{"user":{"id":"account-1"},"csrf":"csrf-value"}`)
		case "project-plugins/project-1/meetings":
			if r.URL.Query().Get("account") != "account-1" || r.Header.Get("X-CSRF-Token") != "csrf-value" {
				t.Error("meeting write omitted account or CSRF")
			}
			fmt.Fprint(w, `{"id":"meeting-1"}`)
		case "project-plugins/project-1/meetings/meeting-1":
			if r.Method != http.MethodHead || r.URL.Query().Get("account") != "account-1" {
				t.Error("authorization probe should send HEAD with the bound account")
			}
			w.WriteHeader(http.StatusNoContent)
		case "project-plugins/project-1/meetings/meeting-1/chunks":
			http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL + mount)
	loginCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	transport := desktopMeetingHTTP{base: *base, cookie: cookie, loginCtx: loginCtx, account: "account-1", project: "project-1"}
	transport.csrf, err = transport.authenticate(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if id, err := transport.Create(t.Context(), "Meeting", "client-id"); err != nil || id != "meeting-1" {
		t.Fatalf("create: %q %v", id, err)
	}
	if err := transport.CheckMeeting(t.Context(), "meeting-1"); err != nil {
		t.Fatal(err)
	}
	if err := transport.Upload(t.Context(), "meeting-1", 1, 0, []byte{1, 2}); err == nil {
		t.Fatal("redirect response reported a successful upload")
	}
	transport.account = "account-2"
	if _, err := transport.authenticate(t.Context()); !errors.Is(err, errDesktopMeetingAuthorization) {
		t.Fatalf("wrong account: %v", err)
	}
	cancel()
	if err := transport.Finish(t.Context(), "meeting-1", 1, false); !errors.Is(err, errDesktopMeetingAuthorization) {
		t.Fatalf("ended login: %v", err)
	}
}

func TestDesktopKanbanChatNavigation(t *testing.T) {
	const base = "http://127.0.0.1:8787/web/mount/"
	request := projectPluginRequest{ID: "kanban", Account: "account-1", Project: "project-1"}
	for _, tc := range []struct {
		target  string
		allowed bool
	}{
		{base + "?chat=chat-id-1", true},
		{base + "?project=project-1&account=account-1&kanban_item=item-id-1", true},
		{base + "?project=project-2&account=account-1&kanban_item=item-id-1", false},
		{base + "?project=project-1&account=account-2&kanban_item=item-id-1", false},
		{base + "?project=project-1&account=account-1&kanban_item=item-id-1&kanban_item=item-id-2", false},
		{base + "?chat=chat-id-1&account=account-2", false},
		{base + "?chat=chat-id-1&chat=chat-id-2", false},
		{base + "?chat=../other", false},
		{"http://example.com/?chat=chat-id-1", false},
	} {
		target, ok := projectPluginChatNavigation(base, tc.target, request)
		if ok != tc.allowed || ok && target.User != "account-1" {
			t.Errorf("%s: %+v %v", tc.target, target, ok)
		}
	}
}
