package main

import (
	"testing"

	"github.com/egoist/mygo"
)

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
