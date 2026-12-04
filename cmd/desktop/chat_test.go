package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"spool/internal/workspace"
)

func TestLaunchShowsChatOnlyAfterBackgroundServiceStarts(t *testing.T) {
	for _, tc := range []struct {
		name      string
		autoStart bool
		blocked   bool
	}{
		{"normal launch", true, false},
		{"auto-start disabled", false, false},
		{"service port occupied", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, err := workspace.OpenService(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = service.Close() })
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = listener.Close() })
			settings := workspace.DefaultSettings()
			settings.AutoStart = tc.autoStart
			settings.Port = listener.Addr().(*net.TCPAddr).Port
			if !tc.blocked {
				_ = listener.Close()
			}
			if err := service.Store.SaveSettings(settings); err != nil {
				t.Fatal(err)
			}
			p := &panel{service: service, settings: settings, tab: "Service"}
			p.startOnLaunch()
			wantRunning := tc.autoStart && !tc.blocked
			if service.Status().Running != wantRunning {
				t.Fatal("opening chat changed background service startup", service.Status())
			}
			wantTab := "Service"
			if wantRunning {
				wantTab = "Chat"
			}
			if p.tab != wantTab {
				t.Fatalf("initial tab = %q, want %q", p.tab, wantTab)
			}
			if tc.blocked && p.message == "" {
				t.Fatal("startup failure was not exposed in settings")
			}
		})
	}
}

func TestChatNavigationStaysOnExactServiceOrigin(t *testing.T) {
	for _, tc := range []struct {
		target string
		allow  bool
	}{
		{"http://127.0.0.1:8787/", true},
		{"http://127.0.0.1:8787/#turn", true},
		{"http://127.0.0.1:8787/api/chats/one/attachments/two", true},
		{"http://127.0.0.1:8788/", false},
		{"http://localhost:8787/", false},
		{"https://127.0.0.1:8787/", false},
		{"http://127.0.0.1:8787.evil.example/", false},
		{"http://127.0.0.1:8787@evil.example/", false},
		{"http://user@127.0.0.1:8787/", false},
		{"https://github.com/owner/repo/pull/1", false},
		{"file:///etc/passwd", false},
		{"javascript:alert(1)", false},
		{"data:text/html,hello", false},
		{"about:blank", false},
		{"/", false},
		{"%", false},
	} {
		if got := chatNavigationAllowed("http://127.0.0.1:8787", tc.target); got != tc.allow {
			t.Errorf("navigation %q = %v, want %v", tc.target, got, tc.allow)
		}
	}
	if !chatNavigationAllowed("http://[::1]:8787", "http://[::1]:8787/#turn") {
		t.Fatal("IPv6 loopback navigation rejected")
	}
	if chatNavigationAllowed("", "http://127.0.0.1:8787") {
		t.Fatal("navigation allowed before the service origin was set")
	}
}

func TestChatMicrophonePermissionKinds(t *testing.T) {
	const address = "http://127.0.0.1:8787"
	for _, platform := range []string{"darwin", "windows", "linux", "unsupported"} {
		t.Run(platform, func(t *testing.T) {
			for _, tc := range []struct {
				name  string
				kinds []mygo.Permission
			}{
				{"microphone", []mygo.Permission{mygo.PermissionMicrophone}},
				{"camera", []mygo.Permission{mygo.PermissionCamera}},
				{"camera and microphone", []mygo.Permission{mygo.PermissionCamera, mygo.PermissionMicrophone}},
				{"geolocation", []mygo.Permission{mygo.PermissionGeolocation}},
				{"notifications", []mygo.Permission{mygo.PermissionNotifications}},
				{"unknown", []mygo.Permission{"other"}},
				{"empty", nil},
			} {
				t.Run(tc.name, func(t *testing.T) {
					request := mygo.PermissionRequest{Origin: address, Permissions: tc.kinds}
					want := tc.name == "microphone" && platform != "unsupported"
					if got := chatMicrophoneAllowed(platform, address, address+"/", request); got != want {
						t.Errorf("permission allowed = %v, want %v", got, want)
					}
				})
			}
		})
	}
}

func TestChatMicrophonePermissionOrigins(t *testing.T) {
	const local = "http://127.0.0.1:8787"
	const gateway = "http://127.0.0.1:54123"
	const profile = gateway + "/web/server/"
	for _, tc := range []struct {
		name, configured, document, requester string
		want                                  bool
	}{
		{"local", local, local + "/", local, true},
		{"configured profile via gateway", profile, profile + "?chat=one#latest", gateway, true},
		{"HTTPS default port", "https://CHAT.example:443/", "https://chat.example/", "https://chat.example", true},
		{"IPv6 loopback", "http://[0:0:0:0:0:0:0:1]:8787", "http://[::1]:8787/", "http://[::1]:8787", true},
		{"unconfigured page", "", local, local, false},
		{"not committed", local, "", local, false},
		{"configured address changed", profile, local, local, false},
		{"new origin before commit", profile, local, gateway, false},
		{"stale request after commit", profile, profile, local, false},
		{"cross-origin navigation", profile, "https://other.example/", gateway, false},
		{"cross-origin frame", profile, profile, "https://other.example", false},
		{"profile upstream is not WebView origin", profile, profile, "https://chat.example", false},
		{"different port", local, local, "http://127.0.0.1:8788", false},
		{"different scheme", local, local, "https://127.0.0.1:8787", false},
		{"loopback alias", local, local, "http://localhost:8787", false},
		{"deceptive suffix", local, local, "http://127.0.0.1.evil.example:8787", false},
		{"credentials", local, local, "http://user@127.0.0.1:8787", false},
		{"opaque", local, local, "null", false},
		{"file", "file:///chat", "file:///chat", "file:///chat", false},
		{"custom scheme", "spool://localhost/", "spool://localhost/", "spool://localhost", false},
		{"malformed port", "https://chat.example:", "https://chat.example", "https://chat.example", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := mygo.PermissionRequest{Origin: tc.requester, Permissions: []mygo.Permission{mygo.PermissionMicrophone}}
			for _, platform := range []string{"darwin", "windows", "linux"} {
				if got := chatMicrophoneAllowed(platform, tc.configured, tc.document, request); got != tc.want {
					t.Errorf("%s permission allowed = %v, want %v", platform, got, tc.want)
				}
			}
		})
	}
}

func TestChatExternalLinksOnlyOpenWebURLs(t *testing.T) {
	for _, address := range []string{"http://example.com/", "https://github.com/owner/repo/pull/1", "http://[::1]:8787/"} {
		if !chatExternalLinkAllowed(address) {
			t.Errorf("Web link %q rejected", address)
		}
	}
	for _, address := range []string{"", "/api/chats/one", "//evil.example", "file:///tmp/a", "javascript:alert(1)", "data:text/html,hello", "mailto:a@example.com", "mygo://localhost/", "https://user:secret@example.com/", "https:", "%"} {
		if chatExternalLinkAllowed(address) {
			t.Errorf("unsafe external link %q allowed", address)
		}
	}
}

func TestChatSettingsLinkOnlyInterceptsExactLocalDestination(t *testing.T) {
	for _, tc := range []struct {
		target string
		allow  bool
	}{
		{"http://127.0.0.1:8787/__desktop/settings", true},
		{"http://127.0.0.1:8788/__desktop/settings", false},
		{"https://127.0.0.1:8787/__desktop/settings", false},
		{"http://localhost:8787/__desktop/settings", false},
		{"http://user@127.0.0.1:8787/__desktop/settings", false},
		{"https://example.com/__desktop/settings", false},
		{"http://127.0.0.1:8787/__desktop/settings/", false},
		{"http://127.0.0.1:8787/__desktop/settings?", false},
		{"http://127.0.0.1:8787/__desktop/settings?tab=People", false},
		{"http://127.0.0.1:8787/__desktop/settings#People", false},
		{"http://127.0.0.1:8787/__desktop/%73ettings", false},
		{"http://127.0.0.1:8787/api/settings", false},
		{"/__desktop/settings", false},
		{"javascript:alert(1)", false},
		{"%", false},
	} {
		if got := chatSettingsNavigation("http://127.0.0.1:8787", tc.target); got != tc.allow {
			t.Errorf("settings navigation %q = %v, want %v", tc.target, got, tc.allow)
		}
	}
	if !chatSettingsNavigation("http://[::1]:8787", "http://[::1]:8787/__desktop/settings") {
		t.Fatal("IPv6 settings navigation rejected")
	}
	if chatSettingsNavigation("", "http://127.0.0.1:8787/__desktop/settings") {
		t.Fatal("settings navigation allowed before service origin was set")
	}
}

func TestChatWebViewUsesPreloadWithoutNativePrivileges(t *testing.T) {
	opts := chatWebViewOptions()
	if opts.URL != "" {
		t.Fatal("navigation must wait until the embedded page guards are installed")
	}
	if len(opts.Page.TrustedOrigins) != 0 || opts.Page.PreloadScript == "" {
		t.Fatal("desktop hint must not grant access to bound native methods")
	}
}

func TestChatSessionChangeHintOnlyInterceptsExactLocalDestination(t *testing.T) {
	const origin = "http://127.0.0.1:8787"
	for _, tc := range []struct {
		target string
		allow  bool
	}{
		{origin + desktopSessionChangedPath, true},
		{"http://127.0.0.1:8788" + desktopSessionChangedPath, false},
		{"http://localhost:8787" + desktopSessionChangedPath, false},
		{"https://evil.test" + desktopSessionChangedPath, false},
		{origin + desktopSessionChangedPath + "?user=user-12345678", false},
		{origin + desktopSessionChangedPath + "#fragment", false},
		{origin + desktopSessionChangedPath + "/", false},
		{origin + "/__desktop/%73ession-changed", false},
		{origin + desktopSettingsPath, false},
	} {
		if got := chatSessionChangedNavigation(origin, tc.target); got != tc.allow {
			t.Errorf("session hint %q = %v, want %v", tc.target, got, tc.allow)
		}
	}
}

func TestDesktopViewedSessionHintValidatesOriginAndPresentationFields(t *testing.T) {
	const origin = "http://127.0.0.1:8787"
	for _, test := range []struct {
		target, chat string
		changed, ok  bool
		revision     uint64
	}{
		{target: origin + desktopViewPath + "?chat=&session=changed&revision=9007199254740991", changed: true, ok: true, revision: 9007199254740991},
		{target: origin + desktopViewPath + "?chat=&revision=1", ok: true, revision: 1},
		{target: origin + desktopViewPath + "?chat=&revision=0"},
		{target: origin + desktopViewPath + "?chat=&revision=9007199254740992"},
		{target: origin + desktopViewPath + "?chat=&revision=1&revision=2"},
		{target: origin + desktopViewPath + "?chat=", ok: true},
		{target: origin + desktopViewPath + "?chat=chat-12345678", chat: "chat-12345678", ok: true},
		{target: origin + desktopViewPath + "?chat=chat-12345678&session=changed", chat: "chat-12345678", changed: true, ok: true},
		{target: origin + desktopViewPath + "?chat=&session=changed", changed: true, ok: true},
		{target: "https://evil.test" + desktopViewPath + "?chat=chat-12345678"},
		{target: "http://127.0.0.1:8788" + desktopViewPath + "?chat=chat-12345678"},
		{target: origin + desktopViewPath + "?chat=short"},
		{target: origin + desktopViewPath + "?chat=chat-12345678&chat=chat-87654321"},
		{target: origin + desktopViewPath + "?chat=chat-12345678&user=user-12345678"},
		{target: origin + desktopViewPath + "?chat=chat-12345678&session=changed&user=user-12345678"},
		{target: origin + desktopViewPath + "?chat=chat-12345678&session=changed&session=changed"},
		{target: origin + desktopViewPath + "?chat=chat-12345678&session=unknown"},
		{target: origin + desktopViewPath + "?chat=chat-12345678#fragment"},
		{target: origin + "/__desktop/%76iew?chat=chat-12345678"},
		{target: origin + desktopViewPath + "?session=changed"},
	} {
		view, ok := desktopViewNavigation(origin, test.target)
		if ok != test.ok || view.chat != test.chat || view.sessionChanged != test.changed || view.revision != test.revision {
			t.Errorf("view hint %q = %+v, %v", test.target, view, ok)
		}
	}
}

func TestChatEmbedsInMainWindowInsteadOfOpeningAnotherWindow(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "chat.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	embedded := false
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		method, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if method.Sel.Name == "NewWindow" {
			t.Error("chat must not create a top-level window")
		}
		if method.Sel.Name == "NewWebView" {
			embedded = true
		}
		if receiver, ok := method.X.(*ast.Ident); ok && receiver.Name == "chatwebview" && method.Sel.Name == "New" {
			embedded = true
		}
		return true
	})
	if !embedded {
		t.Fatal("chat does not create an embedded WebView")
	}
}

func TestSelectingNativeTabDoesNotResetChatState(t *testing.T) {
	p := &panel{tab: "Chat", chatURL: "http://127.0.0.1:8787", chatStarting: true, message: "previous message"}
	p.selectTab("Service")
	if p.tab != "Service" || p.message != "" || p.chatURL != "http://127.0.0.1:8787" || !p.chatStarting {
		t.Fatalf("tab switch reset chat state: %+v", p)
	}
}

func TestChatLayoutReplacesNativeSidebar(t *testing.T) {
	p := &panel{tab: "Chat", settingsView: &mygo.WebView{}, preferences: workspace.UIPreferences{Language: "en"}}
	view := ui.NewTester(p.view, 1000, 720)
	if !view.HasText("Opening chat…") || !view.HasText("Settings") {
		t.Fatal("chat startup did not retain its status and settings action")
	}
	for _, text := range []string{"Control Center", "People", "Projects", "Agents"} {
		if view.HasText(text) {
			t.Fatal("chat startup showed the native settings sidebar", text)
		}
	}
	if view.WebViewAt(10, 10) != nil || view.Image().RGBAAt(10, 10).A != 255 {
		t.Fatal("preloaded settings must stay covered while chat is opening")
	}
	p.chatView = &mygo.WebView{}
	view.Frame()
	if view.WebViewAt(10, 10) != p.chatView {
		t.Fatal("preloaded settings intercepted the chat WebView")
	}
}
