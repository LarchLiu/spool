package main

import (
	"context"
	"database/sql"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"spool/internal/workspace"
)

type desktopDelegationFixture struct {
	service     *workspace.Service
	source      desktopDelegationSource
	panel       *panel
	caller      *mygo.Page
	current     *mygo.Page
	address     string
	users       map[string]workspace.User
	sessions    map[string]mygo.Cookie
	cookies     []mygo.Cookie
	cookieError error
	cookieReads int
}

func newDesktopDelegationFixture(t *testing.T) *desktopDelegationFixture {
	t.Helper()
	service, err := workspace.OpenAdministration(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	settings, err := service.Store.Settings()
	if err != nil {
		t.Fatal(err)
	}
	settings.WebEnabled, settings.AutoStart = false, false
	if err := service.Store.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	// 此夹具无需发现 provider 或读取原生历史。
	agents, err := service.Store.Agents()
	if err != nil {
		t.Fatal(err)
	}
	for _, agent := range agents {
		if err := service.Store.ConfigureAgent(agent.Backend, false, ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"alice", "bob"} {
		newGatewayTestUser(t, service.Store, name, strings.ToUpper(name))
	}
	users, err := service.Store.Users()
	if err != nil {
		t.Fatal(err)
	}
	admin := true
	if _, err := service.Store.SaveUser(workspace.UserInput{ID: users[0].ID, Username: users[0].Username, Nickname: users[0].Nickname, Admin: &admin}); err != nil {
		t.Fatal(err)
	}
	if err := service.Start(); err != nil {
		t.Fatal(err)
	}
	page := &mygo.Page{}
	fixture := &desktopDelegationFixture{
		service: service, panel: &panel{service: service, chatURL: "https://remote.example.test/"},
		caller: page, current: page, address: settingsPageURL,
		users: map[string]workspace.User{}, sessions: map[string]mygo.Cookie{},
	}
	fixture.source = desktopDelegationSource{
		service: service,
		cookies: func(address string) ([]mygo.Cookie, error) {
			local, err := service.LocalWebURL()
			if err != nil || address != local || address == fixture.panel.chatURL {
				t.Errorf("cookie lookup did not use the active local service: %q, %v", address, err)
			}
			fixture.cookieReads++
			return append([]mygo.Cookie(nil), fixture.cookies...), fixture.cookieError
		},
		authorize: func() error {
			_, err := settingsUIRequest(t.Context(), fixture.panel, fixture.caller, fixture.current, fixture.address, func() (bool, error) { return true, nil })
			return err
		},
	}
	for _, name := range []string{"alice", "bob"} {
		fixture.users[name], fixture.sessions[name] = loginDesktopDelegationUser(t, service, name)
	}
	if !fixture.users["alice"].Admin || fixture.users["bob"].Admin {
		t.Fatal("fixture must contain a different first administrator and signed-in non-administrator")
	}
	fixture.cookies = []mygo.Cookie{fixture.sessions["bob"]}
	return fixture
}

func loginDesktopDelegationUser(t *testing.T, service *workspace.Service, username string) (workspace.User, mygo.Cookie) {
	t.Helper()
	address, err := service.LocalWebURL()
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequestWithContext(t.Context(), "POST", address+"/api/login", strings.NewReader(`{"username":"`+username+`","password":"fixture-password"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", address)
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var result struct {
		User workspace.User `json:"user"`
	}
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil || response.StatusCode != http.StatusOK || result.User.ID == "" {
		t.Fatalf("real App login failed: status=%d user=%+v err=%v", response.StatusCode, result.User, err)
	}
	for _, cookie := range response.Cookies() {
		if cookie.Name == "spool_session" && cookie.HttpOnly && cookie.Path == "/" && cookie.Value != "" {
			return result.User, mygo.Cookie{Name: cookie.Name, Value: cookie.Value, Path: cookie.Path, HTTPOnly: cookie.HttpOnly, Secure: cookie.Secure}
		}
	}
	t.Fatal("real App login did not issue a native HTTPOnly session cookie")
	return workspace.User{}, mygo.Cookie{}
}

func (f *desktopDelegationFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", f.service.Store.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func (f *desktopDelegationFixture) preferences(t *testing.T, username string) workspace.DelegationPreferences {
	t.Helper()
	preferences, err := f.service.Store.DelegationPreferences(f.users[username].ID)
	if err != nil {
		t.Fatal(err)
	}
	return preferences
}

func TestDesktopDelegationReadsAuthenticatedLocalAccountAndMergesPartialFalse(t *testing.T) {
	fixture := newDesktopDelegationFixture(t)
	alice := workspace.DelegationPreferences{AutoDelegate: true, IncludeRemote: true}
	bob := workspace.DelegationPreferences{AutoDelegate: true, AutoSend: true, ParentReview: true}
	for name, preferences := range map[string]workspace.DelegationPreferences{"alice": alice, "bob": bob} {
		if err := fixture.service.Store.SaveDelegationPreferences(fixture.users[name].ID, preferences); err != nil {
			t.Fatal(err)
		}
	}
	before, err := fixture.source.preferences(t.Context(), "", nil)
	if err != nil || before.User != fixture.users["bob"] || before.Preferences != bob {
		t.Fatalf("read did not use the native signed-in non-administrator: %+v, %v", before, err)
	}
	// 另一客户端在快照读取后修改本次请求省略的字段。
	concurrent := true
	if _, err := fixture.service.Store.UpdateDelegationPreferences(t.Context(), before.User.ID, workspace.DelegationPreferencesChange{IncludeRemote: &concurrent}); err != nil {
		t.Fatal(err)
	}
	bob.AutoSend, bob.IncludeRemote = false, true
	after, err := fixture.source.save(t.Context(), before.User.ID, json.RawMessage(`{"auto_send":false}`))
	if err != nil || after.User != before.User || after.Preferences != bob || fixture.preferences(t, "bob") != bob {
		t.Fatalf("partial false overwrote omitted or concurrent preferences: %+v, %v", after, err)
	}
	if fixture.preferences(t, "alice") != alice || fixture.cookieReads != 2 {
		t.Fatal("save touched the first administrator or reused a cached account")
	}
	for _, marshal := range []func(any) ([]byte, error){json.Marshal, func(value any) ([]byte, error) { return jsonv2.Marshal(value) }} {
		encoded, err := marshal(after)
		var result map[string]json.RawMessage
		if err != nil || json.Unmarshal(encoded, &result) != nil || len(result) != 2 || result["user"] == nil || result["preferences"] == nil {
			t.Fatalf("binding snapshot lost its JSON contract: %s, %v", encoded, err)
		}
		if strings.Contains(string(encoded), fixture.sessions["bob"].Value) || strings.Contains(string(encoded), "password") || strings.Contains(string(encoded), "csrf") {
			t.Fatal("snapshot exposed session or authentication secrets")
		}
	}
}

func TestDesktopDelegationRejectsSignedOutOrUnauthenticatedCookies(t *testing.T) {
	fixture := newDesktopDelegationFixture(t)
	remote := newDesktopDelegationFixture(t)
	rendererCookie := fixture.sessions["bob"]
	rendererCookie.HTTPOnly = false
	for _, test := range []struct {
		name    string
		cookies []mygo.Cookie
		err     error
	}{
		{name: "signed out"},
		{name: "cookie read failed", err: errors.New("WebKit unavailable")},
		{name: "renderer cookie", cookies: []mygo.Cookie{rendererCookie}},
		{name: "ambiguous", cookies: []mygo.Cookie{fixture.sessions["alice"], fixture.sessions["bob"]}},
		{name: "forged session", cookies: []mygo.Cookie{{Value: fixture.users["bob"].ID, HTTPOnly: true}}},
		{name: "remote session", cookies: []mygo.Cookie{remote.sessions["bob"]}},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture.cookies, fixture.cookieError = test.cookies, test.err
			for _, save := range []bool{false, true} {
				var snapshot desktopDelegationPreferencesSnapshot
				var err error
				if save {
					snapshot, err = fixture.source.save(t.Context(), fixture.users["bob"].ID, json.RawMessage(`{"auto_send":true}`))
				} else {
					snapshot, err = fixture.source.preferences(t.Context(), "", nil)
				}
				if err == nil || err.Error() != "Sign in to your workspace" || snapshot != (desktopDelegationPreferencesSnapshot{}) {
					t.Fatalf("unauthenticated cookie reached preferences: %+v, %v", snapshot, err)
				}
			}
			for _, name := range []string{"alice", "bob"} {
				if fixture.preferences(t, name) != (workspace.DelegationPreferences{}) {
					t.Fatal("unauthenticated save changed an account", name)
				}
			}
		})
	}
}

func TestDesktopDelegationReauthenticatesExpiredRevokedAndDisabledSessions(t *testing.T) {
	for _, query := range []string{
		`UPDATE auth_sessions SET expires_at=0 WHERE user_id=?`,
		`DELETE FROM auth_sessions WHERE user_id=?`,
		`UPDATE users SET disabled=1 WHERE id=?`,
	} {
		t.Run(query, func(t *testing.T) {
			fixture := newDesktopDelegationFixture(t)
			before, err := fixture.source.preferences(t.Context(), "", nil)
			if err != nil {
				t.Fatal(err)
			}
			fixture.exec(t, query, before.User.ID)
			for _, save := range []bool{false, true} {
				if save {
					_, err = fixture.source.save(t.Context(), before.User.ID, json.RawMessage(`{"auto_delegate":true}`))
				} else {
					_, err = fixture.source.preferences(t.Context(), "", nil)
				}
				if err == nil || err.Error() != "Sign in to your workspace" {
					t.Fatalf("invalidated session was reused: %v", err)
				}
			}
			if fixture.preferences(t, "bob") != (workspace.DelegationPreferences{}) || fixture.preferences(t, "alice") != (workspace.DelegationPreferences{}) {
				t.Fatal("invalidated session changed preferences")
			}
		})
	}
}

func TestDesktopDelegationSessionRevokedDuringPageRecheck(t *testing.T) {
	fixture := newDesktopDelegationFixture(t)
	authorize := fixture.source.authorize
	fixture.source.authorize = func() error {
		if err := authorize(); err != nil {
			return err
		}
		fixture.exec(t, `DELETE FROM auth_sessions WHERE user_id=?`, fixture.users["bob"].ID)
		return nil
	}
	snapshot, err := fixture.source.save(t.Context(), fixture.users["bob"].ID, json.RawMessage(`{"auto_send":true}`))
	if err == nil || err.Error() != "Sign in to your workspace" || snapshot != (desktopDelegationPreferencesSnapshot{}) {
		t.Fatalf("session revoked while waiting for the UI gate was reused: %+v, %v", snapshot, err)
	}
	if fixture.preferences(t, "bob") != (workspace.DelegationPreferences{}) || fixture.preferences(t, "alice") != (workspace.DelegationPreferences{}) {
		t.Fatal("revoked session changed preferences")
	}
}

func TestDesktopDelegationAccountChangeNeverTargetsRendererOrAnotherUser(t *testing.T) {
	fixture := newDesktopDelegationFixture(t)
	before, err := fixture.source.preferences(t.Context(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	fixture.cookies = []mygo.Cookie{fixture.sessions["alice"]}
	for _, expected := range []string{before.User.ID, "", "bob", "renderer-chosen-user"} {
		snapshot, err := fixture.source.save(t.Context(), expected, json.RawMessage(`{"auto_delegate":true}`))
		if err == nil || err.Error() != "The signed-in account changed. Reload delegation settings." || snapshot != (desktopDelegationPreferencesSnapshot{}) {
			t.Fatalf("changed native account accepted expected=%q: %+v, %v", expected, snapshot, err)
		}
	}
	if fixture.preferences(t, "bob") != (workspace.DelegationPreferences{}) || fixture.preferences(t, "alice") != (workspace.DelegationPreferences{}) {
		t.Fatal("stale UI silently changed another account")
	}
	reloaded, err := fixture.source.preferences(t.Context(), "", nil)
	if err != nil || reloaded.User != fixture.users["alice"] {
		t.Fatalf("reload did not resolve the new native login: %+v, %v", reloaded, err)
	}
	if _, err := fixture.source.save(t.Context(), reloaded.User.ID, json.RawMessage(`{"auto_delegate":true}`)); err != nil || !fixture.preferences(t, "alice").AutoDelegate || fixture.preferences(t, "bob").AutoDelegate {
		t.Fatal("explicit reload did not confine the write to the new native account", err)
	}
}

func TestDesktopDelegationPrivatePageRecheckedAfterCookieRead(t *testing.T) {
	fixture := newDesktopDelegationFixture(t)
	originalCookies := fixture.source.cookies
	for _, scenario := range []string{"chat", "remote", "stale page", "no caller", "no current", "failed", "quitting", "canceled"} {
		t.Run(scenario, func(t *testing.T) {
			for _, save := range []bool{false, true} {
				page := &mygo.Page{}
				fixture.caller, fixture.current, fixture.address = page, page, settingsPageURL
				fixture.panel.quitting, fixture.panel.settingsFailed = false, false
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				fixture.source.authorize = func() error {
					_, err := settingsUIRequest(ctx, fixture.panel, fixture.caller, fixture.current, fixture.address, func() (bool, error) { return true, nil })
					return err
				}
				if err := fixture.source.authorize(); err != nil {
					t.Fatal("initial private page validation failed", err)
				}
				fixture.source.cookies = func(address string) ([]mygo.Cookie, error) {
					switch scenario {
					case "chat":
						fixture.address = "mygo://localhost/chat.html"
					case "remote":
						fixture.address = fixture.panel.chatURL
					case "stale page":
						fixture.current = &mygo.Page{}
					case "no caller":
						fixture.caller = nil
					case "no current":
						fixture.current = nil
					case "failed":
						fixture.panel.settingsFailed = true
					case "quitting":
						fixture.panel.quitting = true
					case "canceled":
						cancel()
					}
					return originalCookies(address)
				}
				var snapshot desktopDelegationPreferencesSnapshot
				var err error
				if save {
					snapshot, err = fixture.source.save(ctx, fixture.users["bob"].ID, json.RawMessage(`{"auto_send":true}`))
				} else {
					snapshot, err = fixture.source.preferences(ctx, "", nil)
				}
				if err == nil || snapshot != (desktopDelegationPreferencesSnapshot{}) || scenario == "canceled" && !errors.Is(err, context.Canceled) {
					t.Fatalf("invalidated private page received preferences: %+v, %v", snapshot, err)
				}
				if fixture.preferences(t, "bob") != (workspace.DelegationPreferences{}) || fixture.preferences(t, "alice") != (workspace.DelegationPreferences{}) {
					t.Fatal("invalidated private page changed preferences")
				}
			}
		})
	}
}

func TestDesktopDelegationBindingsDenyCallsWithoutPrivatePage(t *testing.T) {
	for _, bridge := range []*desktopSettings{{}, {panel: &panel{}}} {
		if snapshot, err := bridge.DelegationPreferences(t.Context()); err == nil || err.Error() != "Desktop settings are unavailable." || snapshot != (desktopDelegationPreferencesSnapshot{}) {
			t.Fatalf("read allowed without a private calling page: %+v, %v", snapshot, err)
		}
		for _, patch := range []string{`{"auto_delegate":true}`, `null`} {
			if snapshot, err := bridge.SaveDelegationPreferences(t.Context(), "renderer-user", json.RawMessage(patch)); err == nil || err.Error() != "Desktop settings are unavailable." || snapshot != (desktopDelegationPreferencesSnapshot{}) {
				t.Fatalf("save allowed without a private calling page: %+v, %v", snapshot, err)
			}
		}
	}
}

func TestDesktopDelegationReturnsLocalizedErrorWhenLocalServiceStopped(t *testing.T) {
	fixture := newDesktopDelegationFixture(t)
	if err := fixture.service.Stop(); err != nil {
		t.Fatal(err)
	}
	snapshot, err := fixture.source.preferences(t.Context(), "", nil)
	if err == nil || err.Error() != "The local service is not running. Start the service first." || snapshot != (desktopDelegationPreferencesSnapshot{}) {
		t.Fatalf("stopped service returned unexpected error: %+v, %v", snapshot, err)
	}
}

func TestDesktopDelegationStrictPartialSchema(t *testing.T) {
	fixture := newDesktopDelegationFixture(t)
	for _, raw := range []string{
		``, `null`, `true`, `[]`, `1`, `"object"`, `{`, `{"auto_send":}`, `{"auto_send":null}`,
		`{"auto_delegate":1}`, `{"auto_send":"false"}`, `{"parent_review":{}}`, `{"include_remote":[]}`,
		`{"unknown":true}`, `{"AutoSend":true}`, `{"AUTO_SEND":true}`, `{"user":"bob"}`, `{"preferences":{"auto_send":true}}`,
		`{} {}`, `{} true`, `{"auto_send":false} trailing`, `{"auto_send":null,"auto_send":false}`, `{"auto_send":true,"auto_send":false}`,
	} {
		t.Run(raw, func(t *testing.T) {
			beforeReads := fixture.cookieReads
			snapshot, err := fixture.source.save(t.Context(), fixture.users["bob"].ID, json.RawMessage(raw))
			if err == nil || snapshot != (desktopDelegationPreferencesSnapshot{}) || fixture.cookieReads != beforeReads {
				t.Fatalf("invalid schema reached native authentication or storage: %q %+v, %v", raw, snapshot, err)
			}
			if fixture.preferences(t, "bob") != (workspace.DelegationPreferences{}) || fixture.preferences(t, "alice") != (workspace.DelegationPreferences{}) {
				t.Fatal("invalid schema changed preferences")
			}
		})
	}
	patch, err := decodeDesktopDelegationChange(json.RawMessage(` {"auto_delegate":false,"auto_send":true,"parent_review":false,"include_remote":true} `))
	no, yes := false, true
	want := workspace.DelegationPreferencesChange{AutoDelegate: &no, AutoSend: &yes, ParentReview: &no, IncludeRemote: &yes}
	if err != nil || !reflect.DeepEqual(patch, want) {
		t.Fatalf("strict decoder lost explicit boolean fields: %+v, %v", patch, err)
	}
	snapshot, err := fixture.source.save(t.Context(), fixture.users["bob"].ID, json.RawMessage(` {"auto_delegate":false,"auto_send":true,"parent_review":false,"include_remote":true} `))
	if err != nil || snapshot.Preferences != (workspace.DelegationPreferences{AutoSend: true, IncludeRemote: true}) {
		t.Fatalf("valid full boolean patch failed: %+v, %v", snapshot, err)
	}
	empty, err := fixture.source.save(t.Context(), snapshot.User.ID, json.RawMessage(`{}`))
	if err != nil || empty != snapshot {
		t.Fatalf("empty partial object changed preferences: %+v, %v", empty, err)
	}
}

func TestDesktopDelegationCookieWaitLeavesPageGateAvailable(t *testing.T) {
	fixture := newDesktopDelegationFixture(t)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	releaseCookies := func() { once.Do(func() { close(release) }) }
	t.Cleanup(releaseCookies)
	originalCookies := fixture.source.cookies
	fixture.source.cookies = func(address string) ([]mygo.Cookie, error) {
		close(started)
		<-release
		return originalCookies(address)
	}
	completed := make(chan error, 1)
	workerDone := make(chan struct{})
	t.Cleanup(func() {
		releaseCookies()
		<-workerDone
	})
	go func() {
		defer close(workerDone)
		_, err := fixture.source.preferences(t.Context(), "", nil)
		completed <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		releaseCookies()
		<-completed
		t.Fatal("worker did not start its cookie lookup")
	}
	// worker 等待 Cookie 时，UI 线程使用的私有页校验仍可执行，
	// 校验内部不运行原生事件循环。
	if err := fixture.source.authorize(); err != nil {
		t.Fatal("cookie wait held the private-page gate", err)
	}
	releaseCookies()
	if err := <-completed; err != nil {
		t.Fatal(err)
	}
}
