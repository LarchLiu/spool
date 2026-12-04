package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"spool/internal/workspace"
)

func TestRemoteDesktopNotificationDedupStaysBounded(t *testing.T) {
	var state desktopRemoteNotifications
	for i := range desktopNotificationLimit + 2 {
		state.recordHandled(fmt.Sprintf("event-%08d", i))
	}
	if len(state.seen) != desktopNotificationLimit || state.seen[0] != "event-00000002" {
		t.Fatal("wrong notification dedup history:", state.seen)
	}
}

func TestRemoteDesktopNotificationSubscriptionRetriesWithoutRenderer(t *testing.T) {
	const mount = "/web/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/"
	const name = "spool_remote_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa_spool_session"
	store := &fakeFederationCookies{items: []mygo.Cookie{{Name: name, Value: "first-login", Path: mount, HTTPOnly: true}}}
	event := desktopRemoteNotification{ID: "event-12345678", User: "user-12345678", Chat: "chat-12345678", Kind: "completed"}
	want := workspace.DesktopNotification{Title: "Task succeeded", Body: "Open Spool", URL: "/?chat=" + event.Chat, UserID: event.User, ChatID: event.Chat, Kind: event.Kind}
	var attempts, polls atomic.Int32
	advanced := make(chan struct{}, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cookie, err := r.Cookie(name); err != nil || cookie.Value != "first-login" {
			t.Error("notification request used the wrong login")
		}
		switch r.URL.Path {
		case mount + "api/session-notifications":
			if after := r.URL.Query().Get("after"); after == event.ID {
				advanced <- struct{}{}
				<-r.Context().Done()
				return
			} else if after != "" {
				t.Error("unexpected poll cursor", after)
			}
			polls.Add(1)
			json.NewEncoder(w).Encode(map[string]any{"events": []desktopRemoteNotification{event}})
		case mount + "api/session-notifications/" + event.ID:
			if r.Header.Get("X-UI-Language") != "zh-CN" {
				t.Error("missing notification locale")
			}
			if attempts.Add(1) <= 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			json.NewEncoder(w).Encode(want)
		default:
			t.Error("unexpected request path", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	site := desktopFederationSite{base: upstream.URL + mount, prefix: "spool_remote_" + strings.Repeat("a", 52) + "_"}
	delivered := make(chan workspace.DesktopNotification, 1)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		watchRemoteDesktopNotifications(ctx, site, store, func() string { return "zh-CN" }, func(string, bool) bool { return true }, func(desktopRemoteNotification) (bool, bool) { return false, true }, func(_ desktopRemoteNotification, note workspace.DesktopNotification) bool {
			delivered <- note
			return true
		})
	}()
	select {
	case note := <-delivered:
		if note != want || attempts.Load() != 4 || polls.Load() != 2 {
			t.Fatalf("delivery = %+v, %d detail attempts, %d polls", note, attempts.Load(), polls.Load())
		}
	case <-ctx.Done():
		t.Fatal("a temporary detail failure dropped the notification")
	}
	select {
	case <-advanced:
	case <-ctx.Done():
		t.Fatal("successful delivery did not advance the cursor")
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("route cancellation did not stop its long poll")
	}
}

func TestRemoteDesktopNotificationResolutionChecksLoginAgainAfterNetwork(t *testing.T) {
	const mount = "/web/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/"
	const name = "spool_remote_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa_spool_session"
	store := &fakeFederationCookies{items: []mygo.Cookie{{Name: name, Value: "first-login", Path: mount, HTTPOnly: true}}}
	want := workspace.DesktopNotification{Title: "Task succeeded", Body: "Open Spool", URL: "/?chat=chat-12345678", UserID: "user-12345678", ChatID: "chat-12345678", Kind: "completed"}
	var change atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(name)
		if err != nil || cookie.Value != "first-login" || r.URL.Path != mount+"api/session-notifications/event-12345678" || r.Header.Get("X-UI-Language") != "zh-CN" {
			t.Error("notification lookup changed the route, login, event or locale")
		}
		if change.Load() {
			store.Set(mygo.Cookie{Name: name, Value: "second-login", Path: mount, HTTPOnly: true})
		}
		json.NewEncoder(w).Encode(want)
	}))
	defer upstream.Close()
	site := desktopFederationSite{base: upstream.URL + mount, prefix: "spool_remote_" + strings.Repeat("a", 52) + "_"}
	client := desktopFederationClient()
	defer client.CloseIdleConnections()
	cookies, _ := site.sessions(store)
	event := desktopRemoteNotification{ID: "event-12345678", User: want.UserID, Chat: want.ChatID, Kind: want.Kind}
	if note, status := resolveRemoteDesktopNotification(t.Context(), client, site, store, cookies, event, "zh-CN"); status != http.StatusOK || note != want {
		t.Fatalf("resolution = %+v %d", note, status)
	}
	event.User = "other-user-12345678"
	if _, status := resolveRemoteDesktopNotification(t.Context(), client, site, store, cookies, event, "zh-CN"); status == http.StatusOK {
		t.Fatal("a different account notification was accepted")
	}
	event.User = want.UserID
	change.Store(true)
	if _, status := resolveRemoteDesktopNotification(t.Context(), client, site, store, cookies, event, "zh-CN"); status != remoteNotificationLoginChanged {
		t.Fatal("a late old-login response was accepted after an account switch")
	}
}

func TestRemoteDesktopNotificationsPresentForAllServerRoutesAndScopeClicks(t *testing.T) {
	for _, mode := range []string{"direct", "tailscale", "relay", "trusted"} {
		t.Run(mode, func(t *testing.T) {
			server := desktopServer{ID: "remote-12345678", Name: "Work", Address: "https://work.example", Mode: mode, Enabled: true}
			chat := &desktopServerChat{loaded: true, authenticated: true, notificationChat: "chat-12345678"}
			p := &panel{servers: desktopServers{Entries: []desktopServer{server}}, serverChats: map[string]*desktopServerChat{server.ID: chat}, tab: "Chat", notificationsEnabled: true, notificationsSupported: true}
			if mode == "trusted" {
				server.Mode, server.FederationSource, server.FederationTarget, server.FederationAccount = "direct", "source-12345678", testFederationTarget, "source-account"
				p.servers.Entries[0] = server
				p.servers.Entries = append(p.servers.Entries, desktopServer{ID: server.FederationSource, Enabled: true})
				p.serverChats[server.FederationSource] = &desktopServerChat{authenticated: true, federationFingerprint: server.FederationAccount}
			}
			focused := true
			p.notificationFocused = func() bool { return focused }
			var shown []mygo.NotificationOptions
			p.notificationShow = func(note mygo.NotificationOptions) error { shown = append(shown, note); return nil }
			note := workspace.DesktopNotification{Title: "Task", Body: "Open Spool", URL: "/?chat=chat-12345678", UserID: "user-12345678", ChatID: "chat-12345678"}
			for _, kind := range []string{"completed", "failed", "approval"} {
				note.Kind = kind
				p.showRemoteDesktopNotification(server.ID, chat, note)
			}
			if len(shown) != 3 || !strings.Contains(shown[0].Body, "Work") {
				t.Fatal("background server states did not show native notifications")
			}
			target, valid := notificationTargetFromID(shown[0].ID)
			if !valid || target.Server != desktopServerMount(server) || target.URL != note.URL || target.User != note.UserID {
				t.Fatal("notification lost its route/account/session", target)
			}
			p.openSystemNotification(shown[0].ID) // Buffers until a native window is available.
			if p.pendingNotification == nil || *p.pendingNotification != target {
				t.Fatal("remote notification click was discarded")
			}
			p.servers.Selected = server.ID
			p.showRemoteDesktopNotification(server.ID, chat, note)
			if len(shown) != 3 {
				t.Fatal("the viewed foreground session notified")
			}
			chat.notificationChat = "other-chat-12345678"
			p.showRemoteDesktopNotification(server.ID, chat, note)
			focused = false
			chat.notificationChat = note.ChatID
			p.showRemoteDesktopNotification(server.ID, chat, note)
			if len(shown) != 5 {
				t.Fatal("other sessions or hidden windows did not notify")
			}
			var removed []string
			p.notificationRemove = func(id string) { removed = append(removed, id) }
			p.clearRemoteDesktopNotifications(chat)
			if len(removed) != 1 || removed[0] != shown[0].ID || len(chat.remoteNotifications.shown) != 0 {
				t.Fatal("clearing a route did not remove only its own consolidated notification")
			}
			p.notificationsEnabled = false
			p.showRemoteDesktopNotification(server.ID, chat, note)
			if len(shown) != 5 {
				t.Fatal("disabled system notifications showed a popup")
			}
			p.servers.Entries[0].Address = "https://replacement.example"
			if _, valid := p.notificationServer(target); valid {
				t.Fatal("old notification targeted a replacement route")
			}
			p.servers.Entries[0] = server
			p.servers.Entries[0].Enabled = false
			if _, valid := p.notificationServer(target); valid {
				t.Fatal("old notification reopened a disabled server")
			}
			if mode == "trusted" {
				p.servers.Entries[0] = server
				p.serverChats[server.FederationSource].federationFingerprint = "another-account"
				if _, valid := p.notificationServer(target); valid {
					t.Fatal("old notification crossed a trusted source account switch")
				}
			}
		})
	}
}
