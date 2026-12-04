package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"spool/internal/workspace"
)

func TestDesktopNotificationCookieWaitLeavesUIAvailable(t *testing.T) {
	var reader desktopNotificationReader
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	releaseLookup := func() { once.Do(func() { close(release) }) }
	t.Cleanup(releaseLookup)
	posted := make(chan func(), 1)
	applied := make(chan desktopNotificationSession, 1)
	want := desktopNotificationSession{"synthetic-token", "synthetic-account"}

	// Model a UI callback. A slow cookie store must not hold this callback
	// open or start pumping native events inside an active resize operation.
	uiReturned := make(chan struct{})
	go func() {
		reader.read(func() desktopNotificationSession {
			close(started)
			<-release
			return want
		}, func(fn func()) { posted <- fn }, func(session desktopNotificationSession) { applied <- session })
		close(uiReturned)
	}()
	select {
	case <-uiReturned:
	case <-time.After(time.Second):
		releaseLookup()
		<-uiReturned
		t.Fatal("waiting for WebKit cookies held the UI callback open")
	}
	<-started
	if reader.read(func() desktopNotificationSession {
		t.Error("an overlapping poll started a second cookie lookup")
		return desktopNotificationSession{}
	}, func(func()) {}, func(desktopNotificationSession) {}) {
		t.Fatal("a cookie lookup already in progress must coalesce later polls")
	}
	releaseLookup()
	var apply func()
	select {
	case apply = <-posted:
	case <-time.After(time.Second):
		t.Fatal("cookie result was not returned to the UI")
	}
	select {
	case <-applied:
		t.Fatal("the worker applied notification state before UI dispatch")
	default:
	}
	apply()
	if got := <-applied; got != want {
		t.Fatalf("session = %+v, want %+v", got, want)
	}
	if !reader.read(func() desktopNotificationSession { return desktopNotificationSession{} }, func(fn func()) { posted <- fn }, func(desktopNotificationSession) {}) {
		t.Fatal("the next poll was not accepted after the previous one completed")
	}
	select {
	case apply = <-posted:
		apply()
	case <-time.After(time.Second):
		t.Fatal("the next cookie lookup did not complete")
	}
}

func TestDesktopNotificationSessionRequiresOneAuthenticatedHTTPOnlyCookie(t *testing.T) {
	for _, test := range []struct {
		name    string
		cookies []mygo.Cookie
		err     error
		account string
		want    desktopNotificationSession
	}{
		{name: "signed out"},
		{name: "cookie read failed", err: errors.New("unavailable")},
		{name: "renderer cookie", cookies: []mygo.Cookie{{Value: "token"}}, account: "person"},
		{name: "ambiguous sessions", cookies: []mygo.Cookie{{Value: "one", HTTPOnly: true}, {Value: "two", HTTPOnly: true}}, account: "person"},
		{name: "expired session", cookies: []mygo.Cookie{{Value: "token", HTTPOnly: true}}},
		{name: "authenticated", cookies: []mygo.Cookie{{Value: "token", HTTPOnly: true}}, account: "person", want: desktopNotificationSession{"token", "person"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := lookupDesktopNotificationSession("http://127.0.0.1:1234", func(address string) ([]mygo.Cookie, error) {
				if address != "http://127.0.0.1:1234" {
					t.Fatal("cookie lookup changed the service origin")
				}
				return test.cookies, test.err
			}, func(token string) string {
				if len(test.cookies) != 1 || !test.cookies[0].HTTPOnly || token != test.cookies[0].Value {
					t.Fatal("an ambiguous or non-HTTPOnly cookie reached authentication")
				}
				return test.account
			})
			if got != test.want {
				t.Fatalf("session = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestDesktopNotificationReadCompletionDoesNothingAfterQuit(t *testing.T) {
	want := sha256.Sum256([]byte("previous-session"))
	p := &panel{quitting: true, notificationSession: want, notificationClear: func() { t.Fatal("late cookie result changed OS notifications during shutdown") }}
	p.applyDesktopNotificationSession(desktopNotificationSession{"synthetic-token", "synthetic-account"})
	if p.notificationSession != want {
		t.Fatal("late cookie result changed UI state during shutdown")
	}
}

func TestDesktopTaskProjectRefreshPreservesNotificationsUntilSessionChanges(t *testing.T) {
	identity := desktopNotificationSession{"old-token", "old-account"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store, err := workspace.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	events := (&workspace.Service{Store: store}).SubscribeDesktopNotifications()
	defer events.Close()
	clears := 0
	p := &panel{
		notificationEvents: events, notificationSession: sha256.Sum256([]byte(identity.token)),
		notificationReader: desktopNotificationReader{pending: true}, notificationRemove: func(string) { clears++ },
		localNotificationIDs: desktopNotificationIDs{"local-note"},
		taskProjectContext:   ctx, taskProjectCancel: cancel,
	}
	p.refreshDesktopTaskProject("saved-project")
	p.applyDesktopNotificationSession(identity)
	if clears != 0 || ctx.Err() != nil || len(p.taskProjectRefresh) != 1 {
		t.Fatal("saving a project changed the current notification or task session")
	}
	p.refreshDesktopNotificationSession()
	if clears != 1 || !errors.Is(ctx.Err(), context.Canceled) || p.taskProjectContext != nil {
		t.Fatal("a session refresh did not cancel previous task initialization")
	}
}

func TestLocalDesktopNotificationRefreshPreservesRemotePopups(t *testing.T) {
	store, err := workspace.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	events := (&workspace.Service{Store: store}).SubscribeDesktopNotifications()
	defer events.Close()
	for _, reload := range []bool{true, false} {
		remote := &desktopServerChat{remoteNotifications: desktopRemoteNotifications{shown: desktopNotificationIDs{"remote-note"}}}
		p := &panel{
			serverChats:        map[string]*desktopServerChat{"remote-route": remote},
			notificationEvents: events, notificationReader: desktopNotificationReader{pending: true},
			notificationSession:  sha256.Sum256([]byte("previous-token")),
			localNotificationIDs: desktopNotificationIDs{"local-note"},
			notificationClear:    func() { t.Fatal("local session refresh cleared every server") },
		}
		var removed []string
		p.notificationRemove = func(id string) { removed = append(removed, id) }
		if reload {
			p.refreshDesktopNotificationSession()
		} else {
			p.applyDesktopNotificationSession(desktopNotificationSession{"new-token", "new-account"})
		}
		if len(removed) != 1 || removed[0] != "local-note" || len(remote.remoteNotifications.shown) != 1 {
			t.Fatalf("unexpected notification cleanup: removed=%v, remote=%v", removed, remote.remoteNotifications.shown)
		}
		p.clearRemoteDesktopNotifications(remote)
		if len(removed) != 2 || removed[1] != "remote-note" {
			t.Fatalf("the remote route lost track of its popup: %v", removed)
		}
	}
}

func TestNativeNotificationIDsOnlyContainAccountScopedLocalTargets(t *testing.T) {
	for _, target := range []notificationTarget{
		{URL: "/?chat=chat-12345678", User: "user-12345678"},
		{URL: "/?inbox=group-12345678&recipient=user-12345678", User: "user-12345678"},
		{URL: "/?inbox=online-room&recipient=user-12345678", User: "user-12345678"},
	} {
		id := notificationID(target)
		parsed, ok := notificationTargetFromID(id)
		if !ok || parsed != target || id != notificationID(target) {
			t.Fatalf("native notification did not retain its stable target: %+v %v", parsed, ok)
		}
	}
	for _, target := range []notificationTarget{
		{URL: "https://evil.test/?chat=chat-12345678", User: "user-12345678"},
		{URL: "//evil.test/?chat=chat-12345678", User: "user-12345678"},
		{URL: "/?chat=chat-12345678#fragment", User: "user-12345678"},
		{URL: "/api/me?chat=chat-12345678", User: "user-12345678"},
		{URL: "/?chat=chat-12345678&chat=other-chat-123", User: "user-12345678"},
		{URL: "/?chat=chat-12345678&admin=true", User: "user-12345678"},
		{URL: "/?chat=short", User: "user-12345678"},
		{URL: "/?chat=chat-12345678", User: "invalid"},
		{URL: "/?inbox=online-room&recipient=other-user-123", User: "user-12345678"},
		{URL: "/?inbox=user-12345678&recipient=user-12345678", User: "user-12345678"},
	} {
		if _, ok := notificationTargetFromID(notificationID(target)); ok {
			t.Errorf("unsafe native notification target accepted: %+v", target)
		}
	}
	for _, id := range []string{"", "spool-notification-test", "spool-native-invalid", "spool-native-e30"} {
		if _, ok := notificationTargetFromID(id); ok {
			t.Fatal("invalid native ID accepted")
		}
	}
}

func TestDesktopNotificationLaunchSelectsExactRouteAndClosesServerDialog(t *testing.T) {
	profiles, err := defaultDesktopServers().save(desktopServer{Address: "https://work.example/", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	server := profiles.Entries[1]
	p := &panel{servers: profiles, serversPath: filepath.Join(t.TempDir(), "profiles.json"), notificationClear: func() {}}
	target := notificationTarget{URL: "/?chat=chat-12345678", User: "user-12345678", Server: desktopServerMount(server)}
	p.openSystemNotification(notificationID(target)) // The app has no window yet.
	p.clearSystemNotifications()                     // macOS startup reconciliation must not discard the click.
	if p.pendingNotification == nil || *p.pendingNotification != target || p.selectedDesktopServer() != localDesktopServer {
		t.Fatal("launch click was not retained separately from the OS notification list")
	}
	p.serverDialogOpen, p.serverDialogRequested = true, true
	if err := p.activatePendingNotification(func(id, alias string) error {
		if id != server.ID || alias != "" || p.serverDialogOpen || p.serverDialogRequested {
			t.Fatalf("click selected %q/%q or left the server dialog open", id, alias)
		}
		return p.selectDesktopServerEntry(id, nil, alias)
	}); err != nil {
		t.Fatal(err)
	}
	restored, err := readDesktopServers(p.serversPath)
	if err != nil || restored.Selected != server.ID || p.selectedDesktopServer() != server.ID {
		t.Fatalf("launch did not select and persist the clicked route: got %q (%v)", restored.Selected, err)
	}
}

func TestDesktopNotificationTrustedLaunchWaitsForSourceFingerprint(t *testing.T) {
	for _, tc := range []struct {
		name        string
		fingerprint string
		signedOut   bool
		wantOpen    bool
	}{
		{name: "matching", fingerprint: "source-account", wantOpen: true},
		{name: "different", fingerprint: "another-account"},
		{name: "signed out", signedOut: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profiles := defaultDesktopServers()
			server := desktopServer{ID: "trusted-12345678", Address: "https://trusted.example/", Enabled: true,
				FederationSource: localDesktopServer, FederationTarget: testFederationTarget, FederationAccount: "source-account"}
			profiles.Entries = append(profiles.Entries, server)
			p := &panel{servers: profiles, serverChats: map[string]*desktopServerChat{}}
			target := notificationTarget{URL: "/?chat=chat-12345678", User: "user-12345678", Server: desktopServerMount(server)}
			p.openSystemNotification(notificationID(target))
			if p.pendingNotification == nil || *p.pendingNotification != target {
				t.Fatal("trusted launch click was lost before the source page starts")
			}
			source := &desktopServerChat{authenticated: true}
			p.serverChats[localDesktopServer] = source
			p.serverDialogRequested = true
			opened := false
			open := func(id, alias string) error {
				if id != server.ID || alias != desktopFederationTabKey(localDesktopServer, testFederationTarget) || p.serverDialogRequested {
					t.Fatalf("wrong trusted route/alias or dialog state: %q/%q", id, alias)
				}
				opened = true
				return nil
			}
			if err := p.activatePendingNotification(open); err != nil || opened || p.pendingNotification == nil || p.serverDialogRequested {
				t.Fatal("trusted click must dismiss the dialog without opening an unverified route")
			}
			source.federationFingerprint, source.notificationSignedOut = tc.fingerprint, tc.signedOut
			if err := p.activatePendingNotification(open); err != nil || opened != tc.wantOpen || (p.pendingNotification != nil) != tc.wantOpen {
				t.Fatalf("once account status is known, opened=%v, pending=%v, error=%v", opened, p.pendingNotification != nil, err)
			}
		})
	}
}

func TestDesktopNotificationTrustedLaunchRejectsUnauthorizedSourceCookie(t *testing.T) {
	p := newFederationPanel(t)
	fixture := p.useSource(t, "https://b.example")
	fixture.targetsStatus = http.StatusUnauthorized
	trusted := desktopServer{ID: "trusted-12345678", Address: "https://trusted.example/", Enabled: true,
		FederationSource: p.source.ID, FederationTarget: testFederationTarget,
		FederationAccount: desktopFederationFingerprint(p.store.items)}
	p.servers.Entries = append(p.servers.Entries, trusted)
	target := notificationTarget{URL: "/?chat=chat-12345678", User: "user-12345678", Server: desktopServerMount(trusted)}
	p.openSystemNotification(notificationID(target))
	if p.pendingNotification == nil {
		t.Fatal("trusted launch should wait for native source verification")
	}
	p.refreshDesktopFederationTargets(p.source.ID, p.sourceChat)
	if len(p.jobs) != 1 {
		t.Fatalf("expected one source verification job, got %d", len(p.jobs))
	}
	p.jobs[0](t.Context())()
	if _, authorized := p.notificationServer(target); authorized || p.pendingNotification != nil || p.selectedDesktopServer() != p.source.ID {
		t.Fatal("an unauthorized source cookie did not invalidate the stored click")
	}
}

func TestDesktopNotificationAcknowledgedSignOutClearsOnlyAffectedAccounts(t *testing.T) {
	for _, tc := range []struct {
		name        string
		id          string
		wantRemoved []string
	}{
		{name: "remote route after renderer reload", id: "ordinary-12345678", wantRemoved: []string{"ordinary-note"}},
		{name: "local trusted source", id: localDesktopServer, wantRemoved: []string{"local-note", "trusted-note"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ordinary := desktopServer{ID: "ordinary-12345678", Address: "https://ordinary.example/", Enabled: true}
			trusted := desktopServer{ID: "trusted-12345678", Address: "https://trusted.example/", Enabled: true,
				FederationSource: localDesktopServer, FederationTarget: testFederationTarget, FederationAccount: "source-account"}
			ordinaryCtx, cancelOrdinary := context.WithCancel(t.Context())
			trustedCtx, cancelTrusted := context.WithCancel(t.Context())
			defer cancelOrdinary()
			defer cancelTrusted()
			profiles := defaultDesktopServers()
			profiles.Entries = append(profiles.Entries, ordinary, trusted)
			var removed []string
			p := &panel{
				servers: profiles,
				serverChats: map[string]*desktopServerChat{
					localDesktopServer: {authenticated: true, federationFingerprint: trusted.FederationAccount},
					ordinary.ID:        {notificationAuthenticated: true, notificationChat: "old-chat", remoteNotifications: desktopRemoteNotifications{shown: desktopNotificationIDs{"ordinary-note"}, cancel: cancelOrdinary}},
					trusted.ID:         {remoteNotifications: desktopRemoteNotifications{shown: desktopNotificationIDs{"trusted-note"}, cancel: cancelTrusted}},
				},
				notificationSession: sha256.Sum256([]byte("old-token")), notificationChat: "old-chat",
				localNotificationIDs: desktopNotificationIDs{"local-note"},
				sessionNotifications: []sessionNotification{{User: "user-12345678", Chat: "chat-12345678"}},
				notificationRemove:   func(id string) { removed = append(removed, id) },
			}
			pendingRoute := ordinary
			if tc.id == localDesktopServer {
				pendingRoute = trusted
			}
			p.openSystemNotification(notificationID(notificationTarget{URL: "/?chat=chat-12345678", User: "user-12345678", Server: desktopServerMount(pendingRoute)}))
			before := p.notificationRevision
			p.recordDesktopServerConnection(tc.id, desktopServerConnection{State: "login"})
			if p.pendingNotification != nil || !slices.Equal(removed, tc.wantRemoved) {
				t.Fatalf("sign-out left pending or removed notifications from wrong routes: pending=%v, removed=%v", p.pendingNotification != nil, removed)
			}
			if tc.id == localDesktopServer {
				if ordinaryCtx.Err() != nil || trustedCtx.Err() == nil || p.notificationRevision == before || p.notificationSession != [32]byte{} || len(p.sessionNotifications) != 0 {
					t.Fatal("source sign-out failed to invalidate local identity and dependent worker only")
				}
			} else if ordinaryCtx.Err() == nil || trustedCtx.Err() != nil || p.notificationRevision != before || p.serverChats[ordinary.ID].notificationChat != "" {
				t.Fatal("remote sign-out failed to invalidate only the signed-out route")
			}
		})
	}
}

func TestDesktopNotificationPreferenceAppliesAfterAuthorizedCommit(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	watcher, stop := context.WithCancel(t.Context())
	defer stop()
	store, err := workspace.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SaveDesktopNotificationsEnabled(true); err != nil {
		t.Fatal(err)
	}
	id := "remote-12345678"
	clears := 0
	p := &panel{
		notificationsEnabled: true, notificationsSupported: true,
		servers:           desktopServers{Entries: []desktopServer{{ID: id, Enabled: true}}},
		serverChats:       map[string]*desktopServerChat{id: {remoteNotifications: desktopRemoteNotifications{cancel: stop, shown: desktopNotificationIDs{"remote-note"}}}},
		notificationClear: func() { clears++ }, localNotificationIDs: desktopNotificationIDs{"local-note"},
	}
	commit := func(enabled bool) error {
		cancel() // The authorized renderer disappeared before the commit finished.
		return store.SaveDesktopNotificationsEnabled(enabled)
	}
	var apply func()
	if err := saveDesktopNotificationPreference(false, commit, func(fn func()) { apply = fn }, p.applyDesktopNotificationsPreference); err != nil || apply == nil {
		t.Fatalf("a committed setting was not posted to the UI: %v", err)
	}
	if ctx.Err() == nil || !p.notificationsEnabled || clears != 0 {
		t.Fatal("test did not cancel the caller before UI apply")
	}
	if enabled, err := store.DesktopNotificationsEnabled(); err != nil || enabled {
		t.Fatalf("database not committed before UI apply: enabled=%v, err=%v", enabled, err)
	}
	apply()
	if p.notificationsEnabled || clears != 1 || watcher.Err() == nil || len(p.localNotificationIDs) != 0 || len(p.serverChats[id].remoteNotifications.shown) != 0 {
		t.Fatal("cancelled caller prevented the committed preference from stopping and clearing notifications")
	}
	want := errors.New("commit failed")
	if err := saveDesktopNotificationPreference(true, func(bool) error { return want }, func(func()) { t.Fatal("failed commit dispatched a UI change") }, p.applyDesktopNotificationsPreference); !errors.Is(err, want) {
		t.Fatalf("commit failure was lost: %v", err)
	}
}

func TestSystemNotificationTestsHandleSupportAndPermissionFailures(t *testing.T) {
	for _, test := range []struct {
		supported bool
		showErr   error
		want      string
	}{
		{false, nil, "System notifications are unavailable. On macOS, use the packaged desktop app."},
		{true, mygo.ErrNotificationsDenied, "System notifications are blocked. Allow Spool in your system notification settings."},
		{true, errors.New("private native detail"), "Could not show system notification"},
		{true, nil, ""},
	} {
		called := false
		err := showSystemTest(test.supported, mygo.NotificationOptions{Title: "Test"}, func(opts mygo.NotificationOptions) error {
			called = true
			if opts.Title != "Test" {
				t.Fatal("test notification changed options")
			}
			return test.showErr
		})
		if called != test.supported || err == nil && test.want != "" || err != nil && err.Error() != test.want {
			t.Fatalf("system notification error not safely mapped: %v", err)
		}
	}
}

func TestDesktopNotificationFocusDefaultsToNativeAndSupportsIsolatedProbes(t *testing.T) {
	p := &panel{}
	if p.desktopNotificationFocused() {
		t.Fatal("a missing native window must not suppress notifications")
	}
	// Smoke runs must be able to exercise both policies even when a CI desktop
	// refuses foreground activation. No override is installed in normal startup.
	focused := false
	p.notificationFocused = func() bool { return focused }
	for _, focused = range []bool{true, false, true} {
		if got := p.desktopNotificationFocused(); got != focused {
			t.Fatalf("notification focus = %v, want %v", got, focused)
		}
	}
	p.notificationFocused = nil
	if p.desktopNotificationFocused() {
		t.Fatal("clearing the probe override did not restore native focus lookup")
	}
	p.setDesktopNotificationFocused(false) // Safe before a subscription is installed.
}

func TestDesktopNotificationPresentationFollowsViewedSession(t *testing.T) {
	for _, test := range []struct {
		name, tab, viewed, notified string
		server                      string
		read                        string
		focused, loaded, failed     bool
		suppressed                  bool
	}{
		{name: "current foreground session", tab: "Chat", viewed: "chat-current", notified: "chat-current", read: "chat-current", focused: true, loaded: true, suppressed: true},
		{name: "other foreground session", tab: "Chat", viewed: "chat-current", notified: "chat-other", read: "chat-current", focused: true, loaded: true},
		{name: "current background session", tab: "Chat", viewed: "chat-current", notified: "chat-current", loaded: true},
		{name: "settings foreground", tab: "Service", viewed: "chat-current", notified: "chat-current", focused: true, loaded: true},
		{name: "unloaded renderer", tab: "Chat", viewed: "chat-current", notified: "chat-current", focused: true},
		{name: "failed renderer", tab: "Chat", viewed: "chat-current", notified: "chat-current", focused: true, loaded: true, failed: true},
		{name: "foreground message", tab: "Chat", viewed: "chat-current", read: "chat-current", focused: true, loaded: true, suppressed: true},
		{name: "background message", tab: "Chat", viewed: "chat-current", loaded: true},
		{name: "remote server foreground", server: "remote-1234", tab: "Chat", viewed: "chat-current", notified: "chat-current", focused: true, loaded: true},
		{name: "remote server foreground message", server: "remote-1234", tab: "Chat", viewed: "chat-current", focused: true, loaded: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := &panel{tab: test.tab, chatLoaded: test.loaded, chatFailed: test.failed, notificationChat: test.viewed, notificationFocused: func() bool { return test.focused }}
			p.servers.Selected = test.server
			if got := p.viewedDesktopNotificationChat(test.focused); got != test.read {
				t.Fatalf("read session = %q, want %q", got, test.read)
			}
			for _, kind := range []string{"completed", "failed", "approval"} {
				if got := p.suppressDesktopNotification(workspace.DesktopNotification{ChatID: test.notified, Kind: kind}); got != test.suppressed {
					t.Fatalf("%s suppressed = %v, want %v", kind, got, test.suppressed)
				}
			}
		})
	}
}
