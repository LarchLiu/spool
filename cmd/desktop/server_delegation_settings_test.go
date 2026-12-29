package main

import (
	"context"
	"database/sql"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"spool/internal/workspace"
)

type desktopServerDelegationFixture struct {
	mu           sync.Mutex
	panel        *panel
	gateway      *desktopServerGateway
	networks     *desktopServerNetworks
	baseProfiles desktopServers
	baseCookies  []mygo.Cookie
	stores       []*workspace.Store
	users        []map[string]workspace.User
	cookies      []map[string]mygo.Cookie
	jar          *fakeFederationCookies
	requests     map[string]int
	patches      []string
	before       func(int, http.ResponseWriter, *http.Request) bool
	after        func(int, *http.Request)
}

func newDesktopServerDelegationFixture(t *testing.T) *desktopServerDelegationFixture {
	t.Helper()
	f := &desktopServerDelegationFixture{jar: &fakeFederationCookies{}, requests: map[string]int{}}
	profiles := defaultDesktopServers()
	// 两个真实 App、四个真实账号和独立数据库；网关负责 mount、Cookie 和 CSRF 转换。
	for index := range 2 {
		store, err := workspace.OpenStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		for _, name := range []string{"alice", "bob"} {
			newGatewayTestUser(t, store, name, name)
		}
		users, err := store.Users()
		if err != nil {
			t.Fatal(err)
		}
		admin := true
		if _, err := store.SaveUser(workspace.UserInput{ID: users[0].ID, Username: users[0].Username, Nickname: users[0].Nickname, Admin: &admin}); err != nil {
			t.Fatal(err)
		}
		app := workspace.NewApp(store, nil, "", "")
		t.Cleanup(func() { _ = app.Close() })
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/login" {
				app.ServeHTTP(w, r)
				return
			}
			f.mu.Lock()
			f.requests[desktopServerDelegationRequestKey(index, r.Method, r.URL.Path)]++
			before, after := f.before, f.after
			if r.Method == http.MethodPost && r.URL.Path == "/api/delegation-preferences" {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				f.patches = append(f.patches, string(body))
				r.Body = io.NopCloser(strings.NewReader(string(body)))
			}
			f.mu.Unlock()
			for _, cookie := range r.Cookies() {
				if cookie.Name != "spool_session" {
					t.Error("remote App received another mount's or the local account's cookie", cookie.Name)
				}
			}
			if len(r.Cookies()) > 1 {
				t.Error("remote App received more than its own session")
			}
			if before != nil && before(index, w, r) {
				return
			}
			app.ServeHTTP(w, r)
			if after != nil {
				after(index, r)
			}
		}))
		t.Cleanup(upstream.Close)
		profiles, err = profiles.save(desktopServer{Name: "Remote", Address: upstream.URL, Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		f.stores = append(f.stores, store)
	}
	f.gateway = newTestServerGateway(t, profiles)
	f.networks = newDesktopServerNetworks(t.TempDir())
	t.Cleanup(f.networks.close)
	f.baseProfiles = desktopServers{Entries: append([]desktopServer(nil), profiles.Entries...)}
	f.panel = &panel{servers: profiles, serverGateway: f.gateway, serverNetworks: f.networks,
		serverChats: map[string]*desktopServerChat{}, serverDialogRequested: true, serverDialogOpen: true}
	f.panel.federation.cookies = f.jar
	for _, server := range profiles.Entries[1:] {
		f.panel.serverChats[server.ID] = &desktopServerChat{address: f.gateway.url + desktopServerMount(server),
			session: mygo.NewEphemeralSession(), sessionReady: true, status: "connected", authenticated: true}
		users, cookies := map[string]workspace.User{}, map[string]mygo.Cookie{}
		for _, name := range []string{"alice", "bob"} {
			users[name], cookies[name] = loginDesktopServerDelegationUser(t, f.gateway, server, name)
		}
		if !users["alice"].Admin || users["bob"].Admin {
			t.Fatal("fixture must sign in a non-administrator distinct from the first administrator")
		}
		f.users, f.cookies = append(f.users, users), append(f.cookies, cookies)
		if err := f.jar.Set(cookies["bob"]); err != nil {
			t.Fatal(err)
		}
	}
	f.panel.serverDialogID = profiles.Entries[1].ID
	// 原生 jar 故意混入本机、其它服务器、错误路径和非 HTTPOnly Cookie。
	f.jar.items = append(f.jar.items,
		mygo.Cookie{Name: "spool_session", Value: "local-admin-secret", Path: "/", HTTPOnly: true},
		mygo.Cookie{Name: f.cookies[0]["bob"].Name, Value: "wrong-path-secret", Path: "/", HTTPOnly: true},
		mygo.Cookie{Name: f.cookies[0]["bob"].Name, Value: "renderer-secret", Path: f.cookies[0]["bob"].Path})
	f.baseCookies = append([]mygo.Cookie(nil), f.jar.items...)
	return f
}

func (f *desktopServerDelegationFixture) reset(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	f.requests = map[string]int{}
	f.patches = nil
	f.before = nil
	f.after = nil
	f.panel.servers = desktopServers{Entries: append([]desktopServer(nil), f.baseProfiles.Entries...)}
	f.panel.serverChats = map[string]*desktopServerChat{}
	for _, server := range f.panel.servers.Entries[1:] {
		f.panel.serverChats[server.ID] = &desktopServerChat{
			address: f.gateway.url + desktopServerMount(server),
			session: mygo.NewEphemeralSession(), sessionReady: true, status: "connected", authenticated: true,
		}
	}
	f.panel.serverGateway = f.gateway
	f.panel.serverNetworks = f.networks
	f.panel.serverDialogRequested = true
	f.panel.serverDialogOpen = true
	f.panel.serverDialogFailed = false
	f.panel.serverDialogID = f.panel.servers.Entries[1].ID
	f.panel.serverDialogGeneration++
	f.panel.quitting = false
	f.mu.Unlock()
	f.jar.mu.Lock()
	f.jar.unreadable = ""
	f.jar.items = append([]mygo.Cookie(nil), f.baseCookies...)
	f.jar.mu.Unlock()
	for index := range f.stores {
		for _, name := range []string{"alice", "bob"} {
			if err := f.stores[index].SaveDelegationPreferences(f.users[index][name].ID, workspace.DelegationPreferences{}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func desktopServerDelegationRequestKey(index int, method, path string) string {
	return string(rune('0'+index)) + " " + method + " " + path
}

func loginDesktopServerDelegationUser(t *testing.T, gateway *desktopServerGateway, server desktopServer, name string) (workspace.User, mygo.Cookie) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, gateway.url+desktopServerMount(server)+"api/login", strings.NewReader(`{"username":"`+name+`","password":"fixture-password"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", gateway.url)
	client := desktopFederationClient()
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body struct {
		User workspace.User `json:"user"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil || response.StatusCode != http.StatusOK || body.User.ID == "" {
		t.Fatalf("real gateway/App login failed: status=%d user=%+v err=%v", response.StatusCode, body.User, err)
	}
	for _, cookie := range response.Cookies() {
		if cookie.HttpOnly && cookie.Path == desktopServerMount(server) {
			return body.User, mygo.Cookie{Name: cookie.Name, Value: cookie.Value, Path: cookie.Path, HTTPOnly: true}
		}
	}
	t.Fatal("gateway did not return this mount's native HTTPOnly session")
	return workspace.User{}, mygo.Cookie{}
}

func (f *desktopServerDelegationFixture) source(t *testing.T) desktopServerDelegationSource {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	target, err := f.panel.serverDelegationTarget(f.panel.serverDialogID)
	if err != nil || !target.ready {
		t.Fatal("fixture target is not a connected existing remote", err)
	}
	// 无头测试只代替 UI 调度，目标复核使用生产逻辑，不模拟远端授权或账号。
	return desktopServerDelegationSource{site: target.site, cookies: f.panel.desktopFederationCookies(), lifetime: target.networks.ctx,
		authorize: func(ctx context.Context) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			return target.current(f.panel)
		}}
}

func (f *desktopServerDelegationFixture) count(index int, method, path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[desktopServerDelegationRequestKey(index, method, path)]
}

func (f *desktopServerDelegationFixture) preferences(t *testing.T, index int, name string) workspace.DelegationPreferences {
	t.Helper()
	value, err := f.stores[index].DelegationPreferences(f.users[index][name].ID)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func assertDesktopServerDelegationEmpty(t *testing.T, snapshot desktopServerDelegationSnapshot, err error) {
	t.Helper()
	if err == nil || snapshot != (desktopServerDelegationSnapshot{}) {
		t.Fatalf("invalidated or failed request returned success: %+v, %v", snapshot, err)
	}
}

func TestDesktopServerDelegationUsesOwnRemoteAccountAndPartialFalse(t *testing.T) {
	f := newDesktopServerDelegationFixture(t)
	initial := workspace.DelegationPreferences{AutoDelegate: true, AutoSend: true, ParentReview: true}
	for index := range 2 {
		if err := f.stores[index].SaveDelegationPreferences(f.users[index]["bob"].ID, initial); err != nil {
			t.Fatal(err)
		}
	}
	source := f.source(t)
	before, err := source.preferences(t.Context(), "", nil)
	if err != nil || !before.Supported || before.User == nil || *before.User != f.users[0]["bob"] || before.Preferences == nil || *before.Preferences != initial {
		t.Fatalf("read did not use the verified non-administrator on this mount: %+v, %v", before, err)
	}
	concurrent := true
	if _, err := f.stores[0].UpdateDelegationPreferences(t.Context(), before.User.ID, workspace.DelegationPreferencesChange{IncludeRemote: &concurrent}); err != nil {
		t.Fatal(err)
	}
	after, err := source.save(t.Context(), before.User.ID, json.RawMessage(`{"auto_send":false}`))
	want := initial
	want.AutoSend, want.IncludeRemote = false, true
	if err != nil || after.User == nil || *after.User != *before.User || after.Preferences == nil || *after.Preferences != want || f.preferences(t, 0, "bob") != want {
		t.Fatalf("partial false lost the latest omitted fields: %+v, %v", after, err)
	}
	if f.preferences(t, 0, "alice") != (workspace.DelegationPreferences{}) || f.preferences(t, 1, "bob") != initial || f.preferences(t, 1, "alice") != (workspace.DelegationPreferences{}) {
		t.Fatal("save changed the local/first administrator or another remote's account")
	}
	if f.count(0, "GET", "/api/me") != 2 || f.count(0, "GET", "/api/delegation-preferences") != 1 || f.count(0, "POST", "/api/delegation-preferences") != 1 || !reflect.DeepEqual(f.patches, []string{`{"auto_send":false}`}) {
		t.Fatal("save did not reverify /me or posted more than the explicit patch", f.requests, f.patches)
	}
	for _, marshal := range []func(any) ([]byte, error){json.Marshal, func(value any) ([]byte, error) { return jsonv2.Marshal(value) }} {
		encoded, err := marshal(after)
		var value map[string]json.RawMessage
		if err != nil || json.Unmarshal(encoded, &value) != nil || len(value) != 3 || string(value["supported"]) != "true" || value["user"] == nil || value["preferences"] == nil {
			t.Fatalf("snapshot JSON contract failed: %s, %v", encoded, err)
		}
		for _, secret := range []string{f.cookies[0]["bob"].Value, "local-admin-secret", "csrf", "password"} {
			if strings.Contains(string(encoded), secret) {
				t.Fatal("snapshot exposed authentication credentials")
			}
		}
		encoded, err = marshal(desktopServerDelegationSnapshot{})
		if err != nil || string(encoded) != `{"supported":false}` {
			t.Fatalf("unsupported snapshot leaked optional account fields: %s, %v", encoded, err)
		}
	}
	f.mu.Lock()
	f.panel.serverDialogID = f.panel.servers.Entries[2].ID
	f.mu.Unlock()
	other, err := f.source(t).preferences(t.Context(), "", nil)
	if err != nil || other.User == nil || *other.User != f.users[1]["bob"] || other.Preferences == nil || *other.Preferences != initial {
		t.Fatal("switching servers inherited another mount's account", err)
	}
}

func TestDesktopServerDelegationStaleAccountAndCookieChange(t *testing.T) {
	f := newDesktopServerDelegationFixture(t)
	source := f.source(t)
	for _, expected := range []string{"", "bob", "renderer-user", f.users[0]["alice"].ID, f.users[1]["bob"].ID} {
		snapshot, err := source.save(t.Context(), expected, json.RawMessage(`{"auto_delegate":true}`))
		assertDesktopServerDelegationEmpty(t, snapshot, err)
		if err.Error() != "The signed-in account changed. Reload delegation settings." {
			t.Fatal("wrong stale-account error", err)
		}
	}
	f.mu.Lock()
	f.after = func(_ int, r *http.Request) {
		if r.URL.Path == "/api/me" {
			_ = f.jar.Set(f.cookies[0]["alice"])
		}
	}
	f.mu.Unlock()
	snapshot, err := source.save(t.Context(), f.users[0]["bob"].ID, json.RawMessage(`{"auto_delegate":true}`))
	assertDesktopServerDelegationEmpty(t, snapshot, err)
	if err.Error() != "The signed-in account changed. Reload delegation settings." || f.count(0, "POST", "/api/delegation-preferences") != 0 {
		t.Fatal("cookie switch while awaiting /me reached a write", err)
	}
	f.mu.Lock()
	f.after = nil
	f.mu.Unlock()
	for _, expected := range []string{f.users[0]["bob"].ID, ""} {
		snapshot, err := source.save(t.Context(), expected, json.RawMessage(`{"auto_delegate":true}`))
		assertDesktopServerDelegationEmpty(t, snapshot, err)
	}
	reloaded, err := source.preferences(t.Context(), "", nil)
	if err != nil || reloaded.User == nil || *reloaded.User != f.users[0]["alice"] {
		t.Fatal("reload did not verify the new native account", err)
	}
	if _, err := source.save(t.Context(), reloaded.User.ID, json.RawMessage(`{"auto_delegate":true}`)); err != nil || !f.preferences(t, 0, "alice").AutoDelegate || f.preferences(t, 0, "bob").AutoDelegate {
		t.Fatal("explicit reload did not confine the save to the new account", err)
	}
}

func TestDesktopServerDelegationDialogAndRouteRecheckedAfterWaiting(t *testing.T) {
	f := newDesktopServerDelegationFixture(t)
	for _, stage := range []string{"cookie", "me", "preferences", "post"} {
		for _, scenario := range []string{"close", "close/reopen", "reload", "other server", "route", "chat", "session", "not ready", "failed", "connection error", "quitting"} {
			t.Run(stage+"/"+scenario, func(t *testing.T) {
				f.reset(t)
				source := f.source(t)
				invalidate := func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					server := &f.panel.servers.Entries[1]
					chat := f.panel.serverChats[server.ID]
					switch scenario {
					case "close":
						f.panel.hideServerDialog()
					case "close/reopen":
						f.panel.hideServerDialog()
						f.panel.requestServerDialog(server.ID)
						f.panel.serverDialogOpen = true
					case "reload":
						if !f.panel.serverDialogDocumentNavigating(f.panel.serverDialogURL()) {
							t.Error("private server settings reload was rejected")
						}
					case "other server":
						f.panel.serverDialogID = f.panel.servers.Entries[2].ID
					case "route":
						server.Address = "https://replacement.example.test/"
					case "chat":
						copy := *chat
						f.panel.serverChats[server.ID] = &copy
					case "session":
						chat.session = mygo.NewEphemeralSession()
					case "not ready":
						chat.sessionReady = false
					case "failed":
						f.panel.serverDialogFailed = true
					case "connection error":
						chat.status = "error"
					case "quitting":
						f.panel.quitting = true
					}
				}
				if stage == "cookie" {
					source.cookies = desktopServerDelegationCookieReader{read: func(address string) ([]mygo.Cookie, error) {
						invalidate()
						return f.jar.List(address)
					}}
				} else {
					f.mu.Lock()
					f.after = func(_ int, r *http.Request) {
						if stage == "me" && r.URL.Path == "/api/me" || stage == "preferences" && r.Method == "GET" && r.URL.Path == "/api/delegation-preferences" || stage == "post" && r.Method == "POST" && r.URL.Path == "/api/delegation-preferences" {
							invalidate()
						}
					}
					f.mu.Unlock()
				}
				var snapshot desktopServerDelegationSnapshot
				var err error
				if stage == "preferences" {
					snapshot, err = source.preferences(t.Context(), "", nil)
				} else {
					snapshot, err = source.save(t.Context(), f.users[0]["bob"].ID, json.RawMessage(`{"auto_send":true}`))
				}
				assertDesktopServerDelegationEmpty(t, snapshot, err)
				wantWrites := 0
				if stage == "post" {
					wantWrites = 1
				}
				if f.count(0, "POST", "/api/delegation-preferences") != wantWrites || f.preferences(t, 0, "bob").AutoSend != (stage == "post") || f.preferences(t, 0, "alice").AutoSend || f.preferences(t, 1, "bob").AutoSend {
					t.Fatal("invalidated target wrote, retried, or returned a late write as current success")
				}
			})
		}
	}
}

type desktopServerDelegationCookieReader struct {
	read func(string) ([]mygo.Cookie, error)
}

func (r desktopServerDelegationCookieReader) List(address string) ([]mygo.Cookie, error) {
	return r.read(address)
}
func (desktopServerDelegationCookieReader) Set(mygo.Cookie) error {
	return errors.New("read-only fixture")
}

func TestDesktopServerDelegationCookieWaitBeforeCommitAndAfterResult(t *testing.T) {
	f := newDesktopServerDelegationFixture(t)
	for _, readNumber := range []int32{2, 3} {
		stage := "before commit"
		if readNumber == 3 {
			stage = "after result"
		}
		for _, scenario := range []string{"account", "close", "close/reopen", "reload", "route", "cookie error"} {
			t.Run(stage+"/"+scenario, func(t *testing.T) {
				f.reset(t)
				source := f.source(t)
				var reads atomic.Int32
				source.cookies = desktopServerDelegationCookieReader{read: func(address string) ([]mygo.Cookie, error) {
					if reads.Add(1) == readNumber {
						switch scenario {
						case "account":
							_ = f.jar.Set(f.cookies[0]["alice"])
						case "close":
							f.mu.Lock()
							f.panel.serverDialogRequested = false
							f.mu.Unlock()
						case "close/reopen":
							f.mu.Lock()
							f.panel.hideServerDialog()
							f.panel.requestServerDialog(f.panel.servers.Entries[1].ID)
							f.panel.serverDialogOpen = true
							f.mu.Unlock()
						case "reload":
							f.mu.Lock()
							if !f.panel.serverDialogDocumentNavigating(f.panel.serverDialogURL()) {
								t.Error("private server settings reload was rejected")
							}
							f.mu.Unlock()
						case "route":
							f.mu.Lock()
							f.panel.servers.Entries[1].Address = "https://replacement.example.test/"
							f.mu.Unlock()
						case "cookie error":
							return nil, errors.New("native cookie secret: local-admin-secret")
						}
					}
					return f.jar.List(address)
				}}
				snapshot, err := source.save(t.Context(), f.users[0]["bob"].ID, json.RawMessage(`{"auto_send":true}`))
				assertDesktopServerDelegationEmpty(t, snapshot, err)
				if strings.Contains(err.Error(), "secret") || scenario == "account" && err.Error() != "The signed-in account changed. Reload delegation settings." {
					t.Fatal("cookie wait leaked credentials or accepted a new account", err)
				}
				wantWrites := 0
				if readNumber == 3 {
					wantWrites = 1
				}
				if f.count(0, "POST", "/api/delegation-preferences") != wantWrites || f.preferences(t, 0, "bob").AutoSend != (readNumber == 3) || f.preferences(t, 0, "alice").AutoSend || f.preferences(t, 1, "bob").AutoSend {
					t.Fatal("cookie wait sent an invalidated write or retried a submitted write")
				}
			})
		}
	}
	f.reset(t)
	source := f.source(t)
	f.after = func(_ int, r *http.Request) {
		if r.URL.Path == "/api/delegation-preferences" {
			_ = f.jar.Set(f.cookies[0]["alice"])
		}
	}
	snapshot, err := source.preferences(t.Context(), "", nil)
	assertDesktopServerDelegationEmpty(t, snapshot, err)
	if err.Error() != "The signed-in account changed. Reload delegation settings." {
		t.Fatal("late old-account read was accepted", err)
	}
}

func TestDesktopServerDelegationOldAndAnonymousNeverProbeNewEndpoint(t *testing.T) {
	shared := newDesktopServerDelegationFixture(t)
	for _, scenario := range []string{"old", "empty", "anonymous", "revoked", "disabled", "non-http-only"} {
		t.Run(scenario, func(t *testing.T) {
			var f *desktopServerDelegationFixture
			if scenario == "revoked" || scenario == "disabled" {
				f = newDesktopServerDelegationFixture(t)
			} else {
				shared.reset(t)
				f = shared
			}
			source := f.source(t)
			switch scenario {
			case "old":
				f.before = func(_ int, w http.ResponseWriter, r *http.Request) bool {
					if r.URL.Path != "/api/me" {
						return false
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"user": f.users[0]["bob"], "csrf": "old-csrf"})
					return true
				}
			case "empty", "non-http-only":
				f.jar.mu.Lock()
				f.jar.items = nil
				if scenario == "non-http-only" {
					cookie := f.cookies[0]["bob"]
					cookie.HTTPOnly = false
					f.jar.items = []mygo.Cookie{cookie}
				}
				f.jar.mu.Unlock()
			case "anonymous":
				cookie := f.cookies[0]["bob"]
				cookie.Value = "invalid-session"
				_ = f.jar.Set(cookie)
			case "revoked":
				db, err := sql.Open("sqlite", f.stores[0].DatabasePath())
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				if _, err := db.Exec(`DELETE FROM auth_sessions WHERE user_id=?`, f.users[0]["bob"].ID); err != nil {
					t.Fatal(err)
				}
			case "disabled":
				user := f.users[0]["bob"]
				if _, err := f.stores[0].SaveUser(workspace.UserInput{ID: user.ID, Username: user.Username, Nickname: user.Nickname, Disabled: true}); err != nil {
					t.Fatal(err)
				}
			}
			for _, save := range []bool{false, true} {
				var snapshot desktopServerDelegationSnapshot
				var err error
				if save {
					snapshot, err = source.save(t.Context(), f.users[0]["bob"].ID, json.RawMessage(`{"auto_send":true}`))
				} else {
					snapshot, err = source.preferences(t.Context(), "", nil)
				}
				if err != nil || snapshot != (desktopServerDelegationSnapshot{}) {
					t.Fatalf("old/anonymous response was not unsupported: %+v, %v", snapshot, err)
				}
			}
			if f.count(0, "GET", "/api/delegation-preferences") != 0 || f.count(0, "POST", "/api/delegation-preferences") != 0 || f.preferences(t, 0, "bob") != (workspace.DelegationPreferences{}) {
				t.Fatal("old/anonymous server probed the new endpoint or changed preferences")
			}
		})
	}
}

func TestDesktopServerDelegationSchemaBoundedAndFalseOnlyPatch(t *testing.T) {
	f := newDesktopServerDelegationFixture(t)
	source := f.source(t)
	for _, raw := range []string{``, `null`, `true`, `[]`, `{`, `{"auto_send":null}`, `{"auto_send":1}`, `{"auto_send":"false"}`, `{"user":"bob"}`, `{"AutoSend":true}`, `{"auto_send":true,"auto_send":false}`, `{} {}`, `{"auto_send":false} trailing`, strings.Repeat(" ", 64<<10) + `{}`} {
		snapshot, err := source.save(t.Context(), f.users[0]["bob"].ID, json.RawMessage(raw))
		assertDesktopServerDelegationEmpty(t, snapshot, err)
	}
	if f.count(0, "GET", "/api/me") != 0 || f.count(0, "POST", "/api/delegation-preferences") != 0 {
		t.Fatal("invalid patch reached authentication or network")
	}
	for _, raw := range []string{`{"auto_delegate":false}`, `{"auto_send":false}`, `{"parent_review":false}`, `{"include_remote":false}`, `{}`} {
		if snapshot, err := source.save(t.Context(), f.users[0]["bob"].ID, json.RawMessage(raw)); err != nil || snapshot.Preferences == nil || *snapshot.Preferences != (workspace.DelegationPreferences{}) {
			t.Fatalf("valid explicit false/empty patch failed: %+v, %v", snapshot, err)
		}
	}
	if !reflect.DeepEqual(f.patches, []string{`{"auto_delegate":false}`, `{"auto_send":false}`, `{"parent_review":false}`, `{"include_remote":false}`, `{}`}) {
		t.Fatal("save sent omitted/default fields", f.patches)
	}
}

func TestDesktopServerDelegationFailureAndRedirectNeverRetryOrLeakCredentials(t *testing.T) {
	f := newDesktopServerDelegationFixture(t)
	for _, scenario := range []string{"me-unreachable", "me-invalid", "me-oversized", "me-null", "missing-user", "missing-csrf", "preferences-failure", "preferences-invalid", "preferences-missing-field", "post-failure", "redirect"} {
		t.Run(scenario, func(t *testing.T) {
			f.reset(t)
			source := f.source(t)
			initial := workspace.DelegationPreferences{AutoSend: true, IncludeRemote: true}
			if err := f.stores[0].SaveDelegationPreferences(f.users[0]["bob"].ID, initial); err != nil {
				t.Fatal(err)
			}
			var redirected atomic.Int32
			other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				redirected.Add(1)
				t.Error("delegation binding followed a redirect")
			}))
			defer other.Close()
			f.before = func(_ int, w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path == "/api/me" {
					switch scenario {
					case "me-unreachable":
						w.WriteHeader(http.StatusBadGateway)
						_, _ = io.WriteString(w, "local-admin-secret csrf Cookie password")
					case "me-invalid":
						_, _ = io.WriteString(w, `{broken`)
					case "me-oversized":
						_, _ = io.WriteString(w, strings.Repeat(" ", 64<<10)+`{}`)
					case "me-null":
						_, _ = io.WriteString(w, `null`)
					case "missing-user":
						_, _ = io.WriteString(w, `{"csrf":"secret","delegation_preferences_api":true}`)
					case "missing-csrf":
						_ = json.NewEncoder(w).Encode(map[string]any{"user": f.users[0]["bob"], "delegation_preferences_api": true})
					default:
						return false
					}
					return true
				}
				if r.URL.Path == "/api/delegation-preferences" {
					switch scenario {
					case "preferences-failure", "post-failure":
						w.WriteHeader(http.StatusInternalServerError)
						_, _ = io.WriteString(w, "local-admin-secret csrf Cookie password")
					case "preferences-invalid":
						_, _ = io.WriteString(w, `{"auto_send":null}`)
					case "preferences-missing-field":
						_, _ = io.WriteString(w, `{"auto_send":false,"parent_review":false,"include_remote":false}`)
					case "redirect":
						http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
					default:
						return false
					}
					return true
				}
				return false
			}
			var snapshot desktopServerDelegationSnapshot
			var err error
			if scenario == "post-failure" || scenario == "redirect" {
				snapshot, err = source.save(t.Context(), f.users[0]["bob"].ID, json.RawMessage(`{"auto_send":false}`))
			} else {
				snapshot, err = source.preferences(t.Context(), "", nil)
			}
			assertDesktopServerDelegationEmpty(t, snapshot, err)
			if err.Error() != "The server returned an invalid response" || strings.Contains(err.Error(), "secret") || f.preferences(t, 0, "bob") != initial || redirected.Load() != 0 || f.count(0, "POST", "/api/delegation-preferences") > 1 {
				t.Fatal("failure was hidden, leaked credentials, retried, or changed preferences", err)
			}
		})
	}
}

func TestDesktopServerDelegationCookieAndTransportFailureAreErrors(t *testing.T) {
	f := newDesktopServerDelegationFixture(t)
	source := f.source(t)
	f.jar.unreadable = source.site.base
	for _, save := range []bool{false, true} {
		var snapshot desktopServerDelegationSnapshot
		var err error
		if save {
			snapshot, err = source.save(t.Context(), f.users[0]["bob"].ID, json.RawMessage(`{"auto_send":true}`))
		} else {
			snapshot, err = source.preferences(t.Context(), "", nil)
		}
		assertDesktopServerDelegationEmpty(t, snapshot, err)
		if err.Error() != "Could not load server information" {
			t.Fatal("native cookie failure became unsupported success or exposed native errors", err)
		}
	}
	f.jar.unreadable = ""
	f.gateway.close()
	for _, save := range []bool{false, true} {
		var snapshot desktopServerDelegationSnapshot
		var err error
		if save {
			snapshot, err = source.save(t.Context(), f.users[0]["bob"].ID, json.RawMessage(`{"auto_send":true}`))
		} else {
			snapshot, err = source.preferences(t.Context(), "", nil)
		}
		assertDesktopServerDelegationEmpty(t, snapshot, err)
		if err.Error() != "Could not load server information" || strings.Contains(err.Error(), source.site.base) || f.preferences(t, 0, "bob").AutoSend {
			t.Fatal("transport failure became unsupported success, leaked the URL, or changed preferences", err)
		}
	}
	f.panel.serverChats[f.panel.serverDialogID].status = "error"
	if _, err := f.panel.serverDelegationTarget(f.panel.serverDialogID); err == nil || err.Error() != "Could not load server information" {
		t.Fatal("an already-unreachable connection became unsupported success", err)
	}
}

type desktopServerDelegationCallback struct {
	mu                     sync.Mutex
	stopped, owned         bool
	started, release, done chan struct{}
	once                   sync.Once
}

func newDesktopServerDelegationCallback() *desktopServerDelegationCallback {
	return &desktopServerDelegationCallback{started: make(chan struct{}), release: make(chan struct{}), done: make(chan struct{})}
}

func (callback *desktopServerDelegationCallback) begin() bool {
	callback.mu.Lock()
	defer callback.mu.Unlock()
	if callback.stopped || callback.owned {
		return false
	}
	callback.owned = true
	close(callback.started)
	return true
}

func (callback *desktopServerDelegationCallback) unblock() {
	callback.once.Do(func() { close(callback.release) })
}

func (callback *desktopServerDelegationCallback) cleanup(t *testing.T, cancel context.CancelFunc, workerDone <-chan struct{}) {
	t.Helper()
	// 先停止接收新回调；取消后才被调度的 Cookie 子任务不能再访问夹具。
	callback.mu.Lock()
	callback.stopped = true
	owned := callback.owned
	callback.mu.Unlock()
	cancel()
	callback.unblock()
	wait := func(name string, done <-chan struct{}) {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error(name, "did not stop during cleanup")
		}
	}
	wait("worker", workerDone)
	if owned {
		wait("owned callback", callback.done)
	}
}

func TestDesktopServerDelegationCancelNetworkCookieAndLifetime(t *testing.T) {
	for _, stage := range []string{"cookie", "me", "preferences", "lifetime"} {
		t.Run(stage, func(t *testing.T) {
			f := newDesktopServerDelegationFixture(t)
			source := f.source(t)
			ctx, cancel := context.WithCancel(t.Context())
			callback := newDesktopServerDelegationCallback()
			if stage == "cookie" {
				source.cookies = desktopServerDelegationCookieReader{read: func(address string) ([]mygo.Cookie, error) {
					if !callback.begin() {
						return nil, context.Canceled
					}
					defer close(callback.done)
					<-callback.release
					return f.jar.List(address)
				}}
			} else {
				f.before = func(_ int, w http.ResponseWriter, r *http.Request) bool {
					if stage == "preferences" && r.URL.Path != "/api/delegation-preferences" {
						return false
					}
					if !callback.begin() {
						return true
					}
					defer close(callback.done)
					select {
					case <-r.Context().Done():
					case <-callback.release:
					}
					return true
				}
			}
			completed := make(chan error, 1)
			workerDone := make(chan struct{})
			t.Cleanup(func() { callback.cleanup(t, cancel, workerDone) })
			go func() {
				defer close(workerDone)
				snapshot, err := source.preferences(ctx, "", nil)
				if snapshot != (desktopServerDelegationSnapshot{}) {
					t.Error("canceled read returned account/preferences")
				}
				completed <- err
			}()
			select {
			case <-callback.started:
			case err := <-completed:
				t.Fatal("read finished before callback began", err)
			case <-time.After(5 * time.Second):
				t.Fatal("read did not begin waiting")
			}
			// Cookie/network 等待不持有面板锁，UI 目标复核仍可执行。
			if err := source.authorize(ctx); err != nil {
				t.Fatal("worker blocked the UI target gate", err)
			}
			if stage == "lifetime" {
				f.panel.serverNetworks.cancel()
			} else {
				cancel()
			}
			select {
			case err := <-completed:
				if !errors.Is(err, context.Canceled) {
					t.Fatal("read did not return cancellation", err)
				}
			case <-time.After(time.Second):
				t.Fatal("canceled read still waited for native cookies/network")
			}
			callback.unblock()
			if f.count(0, "POST", "/api/delegation-preferences") != 0 {
				t.Fatal("canceling a read triggered a write")
			}
		})
	}
}

func TestDesktopServerDelegationCancelCleanupWithoutStartedCallback(t *testing.T) {
	for _, stage := range []string{"target", "cookie callback", "cookie error", "unsupported"} {
		t.Run(stage, func(t *testing.T) {
			f := newDesktopServerDelegationFixture(t)
			source := f.source(t)
			callback := newDesktopServerDelegationCallback()
			f.before = func(_ int, w http.ResponseWriter, r *http.Request) bool {
				if !callback.begin() {
					return true
				}
				defer close(callback.done)
				<-callback.release
				return true
			}
			if stage == "cookie callback" {
				source.cookies = desktopServerDelegationCookieReader{read: func(address string) ([]mygo.Cookie, error) {
					if !callback.begin() {
						return nil, context.Canceled
					}
					defer close(callback.done)
					<-callback.release
					return f.jar.List(address)
				}}
			}
			switch stage {
			case "target", "cookie callback":
				f.panel.hideServerDialog()
			case "cookie error":
				f.jar.unreadable = source.site.base
			case "unsupported":
				f.jar.mu.Lock()
				f.jar.items = nil
				f.jar.mu.Unlock()
			}
			ctx, cancel := context.WithCancel(t.Context())
			workerDone := make(chan struct{})
			var cleanupOnce sync.Once
			cleanup := func() { cleanupOnce.Do(func() { callback.cleanup(t, cancel, workerDone) }) }
			t.Cleanup(cleanup)
			go func() {
				defer close(workerDone)
				snapshot, err := source.preferences(ctx, "", nil)
				if snapshot != (desktopServerDelegationSnapshot{}) || (err == nil) != (stage == "unsupported") {
					t.Error("unexpected early worker result", snapshot, err)
				}
			}()
			select {
			case <-workerDone:
			case <-callback.started:
				t.Fatal("early read unexpectedly reached the network callback")
			case <-time.After(5 * time.Second):
				t.Fatal("early worker did not finish")
			}
			cleanup()
			if callback.begin() {
				t.Fatal("cleanup accepted a late callback after releasing the fixture")
			}
			if f.count(0, "GET", "/api/me") != 0 || f.count(0, "POST", "/api/delegation-preferences") != 0 {
				t.Fatal("early cleanup reached HTTP or triggered a write")
			}
		})
	}
}

func TestDesktopServerDelegationMessagingStatusDoesNotGateHTTP(t *testing.T) {
	f := newDesktopServerDelegationFixture(t)
	for _, status := range []string{"connecting", "disconnected", "login"} {
		for _, signedIn := range []bool{true, false} {
			name := status + "/anonymous"
			if signedIn {
				name = status + "/signed-in"
			}
			t.Run(name, func(t *testing.T) {
				f.reset(t)
				chat := f.panel.serverChats[f.panel.serverDialogID]
				chat.status, chat.authenticated = status, false
				if !signedIn {
					cookie := f.cookies[0]["bob"]
					cookie.Value = "anonymous-session"
					_ = f.jar.Set(cookie)
				}
				source := f.source(t)
				f.after = func(_ int, r *http.Request) {
					if r.URL.Path == "/api/me" {
						f.mu.Lock()
						chat.status, chat.authenticated = "disconnected", false
						f.mu.Unlock()
					}
				}
				before, err := source.preferences(t.Context(), "", nil)
				if err != nil || before.Supported != signedIn {
					t.Fatal("HTTP capability followed messaging status instead of the native session", before, err)
				}
				after, err := source.save(t.Context(), f.users[0]["bob"].ID, json.RawMessage(`{"auto_send":true}`))
				if err != nil || after.Supported != signedIn || f.preferences(t, 0, "bob").AutoSend != signedIn {
					t.Fatal("HTTP write followed messaging status or borrowed an anonymous cookie", after, err)
				}
				wantWrites := 0
				if signedIn {
					wantWrites = 1
					if before.User == nil || after.User == nil || before.User.ID != f.users[0]["bob"].ID || after.User.ID != before.User.ID {
						t.Fatal("HTTP read/write did not verify the same remote account")
					}
				} else if before != (desktopServerDelegationSnapshot{}) || after != (desktopServerDelegationSnapshot{}) {
					t.Fatal("anonymous HTTP response exposed delegation preferences")
				}
				if f.count(0, "POST", "/api/delegation-preferences") != wantWrites || f.preferences(t, 0, "alice").AutoSend || f.preferences(t, 1, "bob").AutoSend {
					t.Fatal("HTTP write changed another remote or account")
				}
			})
		}
	}
}

func TestDesktopServerDelegationTargetRejectsPreloadedWrongLocalAndUnready(t *testing.T) {
	f := newDesktopServerDelegationFixture(t)
	server, chat := f.panel.servers.Entries[1], f.panel.serverChats[f.panel.serverDialogID]
	networks := f.panel.serverNetworks
	for _, id := range []string{"", localDesktopServer, "unknown", f.panel.servers.Entries[2].ID} {
		if _, err := f.panel.serverDelegationTarget(id); err == nil {
			t.Fatal("accepted a renderer-selected non-dialog target", id)
		}
	}
	for _, scenario := range []string{"preloaded", "closed", "disabled", "not ready", "missing session", "missing chat", "wrong mount", "missing gateway", "missing networks", "missing lifetime"} {
		t.Run(scenario, func(t *testing.T) {
			f.panel.servers.Entries[1], *chat = server, desktopServerChat{address: f.gateway.url + desktopServerMount(server), session: mygo.NewEphemeralSession(), sessionReady: true, status: "connected", authenticated: true}
			f.panel.serverDialogRequested, f.panel.serverDialogOpen, f.panel.serverGateway = true, true, f.gateway
			f.panel.serverChats[server.ID], f.panel.serverNetworks = chat, networks
			switch scenario {
			case "preloaded":
				f.panel.serverDialogOpen = false
			case "closed":
				f.panel.serverDialogRequested = false
			case "disabled":
				f.panel.servers.Entries[1].Enabled = false
			case "not ready":
				chat.sessionReady = false
			case "missing session":
				chat.session = nil
			case "missing chat":
				delete(f.panel.serverChats, server.ID)
			case "wrong mount":
				chat.address = f.gateway.url + desktopServerMount(f.panel.servers.Entries[2])
			case "missing gateway":
				f.panel.serverGateway = nil
			case "missing networks":
				f.panel.serverNetworks = nil
			case "missing lifetime":
				f.panel.serverNetworks = &desktopServerNetworks{}
			}
			if target, err := f.panel.serverDelegationTarget(server.ID); err == nil && target.ready {
				t.Fatal("unsupported target reached cookie/network work", scenario)
			}
		})
	}
	for _, bridge := range []*desktopServerSettings{{}, {panel: &panel{}}, {panel: f.panel}} {
		if snapshot, err := bridge.DelegationPreferences(t.Context(), server.ID); err == nil || snapshot != (desktopServerDelegationSnapshot{}) {
			t.Fatal("binding allowed a call without the private server settings page", err)
		}
		if snapshot, err := bridge.SaveDelegationPreferences(t.Context(), server.ID, f.users[0]["bob"].ID, json.RawMessage(`{"auto_send":true}`)); err == nil || snapshot != (desktopServerDelegationSnapshot{}) {
			t.Fatal("save binding allowed a call without the private server settings page", err)
		}
	}
}
