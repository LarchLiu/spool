package main

import (
	"slices"
	"testing"

	"github.com/egoist/mygo"
)

type fakeMainWindowActivation struct {
	minimized bool
	visible   bool
	calls     []string
}

func (f *fakeMainWindowActivation) IsMinimized() bool { return f.minimized }
func (f *fakeMainWindowActivation) IsVisible() bool   { return f.visible }
func (f *fakeMainWindowActivation) Restore() {
	f.calls = append(f.calls, "restore")
	f.minimized = false
	f.visible = true
}
func (f *fakeMainWindowActivation) Show() {
	f.calls = append(f.calls, "show")
	f.visible = true
}
func (f *fakeMainWindowActivation) Focus() {
	f.calls = append(f.calls, "focus")
}

func TestConfigureTrayPrimaryClickRegistersOnlyOnWindows(t *testing.T) {
	var nilTray *mygo.Tray
	configureTrayPrimaryClick(nilTray, "windows", func() {})

	for _, tc := range []struct {
		platform string
		want     int
	}{
		{"windows", 1},
		{"darwin", 0},
		{"linux", 0},
	} {
		t.Run(tc.platform, func(t *testing.T) {
			var handlers []func()
			clicks := 0
			registerTrayPrimaryClick(tc.platform, func() { clicks++ }, func(fn func()) func() {
				handlers = append(handlers, fn)
				return func() {}
			})
			if len(handlers) != tc.want {
				t.Fatalf("handlers = %d, want %d", len(handlers), tc.want)
			}
			for _, fn := range handlers {
				fn()
			}
			if clicks != tc.want {
				t.Fatalf("clicks = %d, want %d", clicks, tc.want)
			}
		})
	}

	var nilClickHandlers []func()
	registerTrayPrimaryClick("windows", nil, func(fn func()) func() {
		nilClickHandlers = append(nilClickHandlers, fn)
		return func() {}
	})
	if len(nilClickHandlers) != 0 {
		t.Fatalf("nil onClick registered %d handlers, want 0", len(nilClickHandlers))
	}
	registerTrayPrimaryClick("windows", func() {}, nil)
}

func TestPanelWindowEntryPointsRespectCaptureAndQuitGuards(t *testing.T) {
	p := &panel{
		tab:              "Chat",
		window:           new(mygo.Window),
		screenshotCancel: func() {},
	}
	// If the screenshot guard were skipped, showMainWindow would touch the zero Window.
	p.activateMainWindowIfNotCapturing()

	p.screenshotCancel = nil
	p.quitting = true
	p.showMainWindow()
	p.showControlCenter()
	if p.tab != "Chat" {
		t.Fatalf("showControlCenter while quitting changed tab to %q", p.tab)
	}
	p.showUpdates()
	if p.tab != "Chat" {
		t.Fatalf("showUpdates while quitting changed tab to %q", p.tab)
	}
}

func TestActivateMainWindowRestoresBeforeShowing(t *testing.T) {
	for _, tc := range []struct {
		name      string
		minimized bool
		visible   bool
		want      []string
	}{
		{"minimized visible window", true, true, []string{"restore", "focus"}},
		{"minimized hidden window", true, false, []string{"restore", "focus"}},
		{"tray hidden window", false, false, []string{"show", "focus"}},
		{"visible window", false, true, []string{"focus"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &fakeMainWindowActivation{minimized: tc.minimized, visible: tc.visible}
			activateMainWindow(w)
			if !slices.Equal(w.calls, tc.want) {
				t.Fatalf("calls = %v, want %v", w.calls, tc.want)
			}
		})
	}
}

func TestDesktopFocusReturnsToPresentedPage(t *testing.T) {
	chat, incoming, settings, dialog, web := new(mygo.WebView), new(mygo.WebView), new(mygo.WebView), new(mygo.WebView), new(mygo.WebView)
	for _, tc := range []struct {
		name   string
		change func(*panel)
		want   *mygo.WebView
	}{
		{"chat", func(*panel) {}, chat},
		{"incoming server is not presented", func(p *panel) { p.chatView = incoming }, chat},
		{"no presented chat", func(p *panel) { p.chatPresentedView = nil }, nil},
		{"settings", func(p *panel) { p.tab = "Service" }, settings},
		{"native settings fallback", func(p *panel) { p.tab, p.settingsFailed = "Service", true }, nil},
		{"server dialog over chat", func(p *panel) { p.serverDialogOpen = true }, dialog},
		{"server dialog over settings", func(p *panel) { p.serverDialogOpen, p.tab = true, "Service" }, dialog},
		{"preloaded dialog", func(p *panel) { p.serverDialogRequested = true }, chat},
		{"web panel retains focus", func(p *panel) { p.serverChats[localDesktopServer].webPanel.focused = true }, web},
		{"hidden web panel", func(p *panel) {
			p.serverChats[localDesktopServer].webPanel.focused = true
			p.serverChats[localDesktopServer].webPanel.request.Visible = false
		}, chat},
		{"web panel behind settings", func(p *panel) {
			p.serverChats[localDesktopServer].webPanel.focused = true
			p.tab = "Service"
		}, settings},
		{"web panel behind dialog", func(p *panel) {
			p.serverChats[localDesktopServer].webPanel.focused = true
			p.serverDialogOpen = true
		}, dialog},
		{"quitting", func(p *panel) { p.quitting = true }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &panel{
				tab: "Chat", chatView: chat, chatPresentedView: chat,
				settingsView: settings, serverDialog: dialog,
				serverChats: map[string]*desktopServerChat{localDesktopServer: {
					view: chat, webPanel: &desktopWebPanel{view: web, request: desktopWebPanelRequest{Visible: true}},
				}},
			}
			tc.change(p)
			if got := p.desktopFocusView(); got != tc.want {
				t.Fatalf("focus target = %p, want %p", got, tc.want)
			}
		})
	}
}
