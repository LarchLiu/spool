package main

import (
	"encoding/json"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const desktopWebPanelPath = "/__desktop/web-panel"

// The chat owns the controls and supplies the slot's viewport fractions. The
// website is a separate, untrusted top-level page with its own cookie store.
type desktopWebPanelRequest struct {
	ID      string     `json:"id"`
	Command string     `json:"command"`
	Action  string     `json:"action"`
	URL     string     `json:"url"`
	Visible bool       `json:"visible"`
	Bounds  [4]float64 `json:"bounds"`
}

type desktopWebPanelStatus struct {
	Request string `json:"request"`
	URL     string `json:"url"`
	Failed  bool   `json:"failed"`
}

var desktopWebPanelChanged = mygo.NewEvent[desktopWebPanelStatus]("spool:web-panel")

type desktopWebPanel struct {
	view         *mygo.WebView
	focused      bool
	request      desktopWebPanelRequest
	command      string
	status       desktopWebPanelStatus
	addressTimer *time.Timer
	committed    bool
	committedURL string
}

func desktopWebPanelNavigation(address, target string) (desktopWebPanelRequest, bool, bool) {
	var request desktopWebPanelRequest
	if !chatNavigationAllowed(address, target) {
		return request, false, false
	}
	u, _ := url.Parse(target)
	if u.Path != desktopWebPanelPath {
		return request, false, false
	}
	params, err := url.ParseQuery(u.RawQuery)
	if err != nil || u.RawPath != "" || u.Fragment != "" || len(params) != 1 || len(params["state"]) != 1 ||
		len(params.Get("state")) > 16384 || json.Unmarshal([]byte(params.Get("state")), &request) != nil {
		return request, true, false
	}
	if request.ID == "" || len(request.ID) > 128 || request.Command == "" || len(request.Command) > 128 {
		return request, true, false
	}
	if request.Action == "close" {
		return request, true, request.URL == "" && !request.Visible && request.Bounds == [4]float64{}
	}
	if (request.Action != "navigate" && request.Action != "reload") || !webPanelAddressAllowed(request.URL) {
		return request, true, false
	}
	x, y, w, h := request.Bounds[0], request.Bounds[1], request.Bounds[2], request.Bounds[3]
	for _, n := range request.Bounds {
		if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > 1 {
			return request, true, false
		}
	}
	if x+w > 1.001 || y+h > 1.001 || request.Visible && (w == 0 || h == 0) {
		return request, true, false
	}
	return request, true, true
}

func webPanelAddressAllowed(address string) bool {
	if len(address) > 8192 || strings.ContainsAny(address, " \\") || !chatExternalLinkAllowed(address) {
		return false
	}
	decoded, err := url.PathUnescape(address)
	return err == nil && !strings.ContainsFunc(decoded, func(r rune) bool { return r < ' ' || r == '\x7f' })
}

func desktopWebPanelOptions() mygo.WebViewOptions {
	return mygo.WebViewOptions{
		BackgroundColor: "#ffffff",
		Page: mygo.PageOptions{
			Untrusted: true,
			Session:   mygo.NewEphemeralSession(),
			PinchZoom: true,
		},
	}
}

// Linux issues a finish for a failed load and can then commit its own error
// document with the failing URL. Keep the failure until a new attempt.
func (web *desktopWebPanel) didCommit(address string) bool {
	web.committed = false
	if !webPanelAddressAllowed(address) || web.status.Failed {
		return false
	}
	web.committedURL = address
	web.committed = true
	web.status.URL, web.status.Failed = address, false
	return true
}

func (web *desktopWebPanel) didFail(address string) {
	web.committed = false
	// Some engines report the still-visible document instead of the
	// provisional URL. Keep the requested target in that case.
	if webPanelAddressAllowed(address) && address != web.committedURL {
		web.status.URL = address
	}
	web.status.Failed = true
}

func (web *desktopWebPanel) canReload(current string) bool {
	return !web.status.Failed && web.committed && current == web.status.URL
}

func closeDesktopWebPanel(chat *desktopServerChat) {
	if web := chat.webPanel; web != nil {
		chat.webPanel = nil
		web.stopAddressUpdates()
		web.view.Destroy()
	}
}

func (p *panel) updateDesktopWebPanel(chat *desktopServerChat, request desktopWebPanelRequest) {
	if p.quitting || p.chatView != chat.view || p.tab != "Chat" {
		return
	}
	if request.Action == "close" {
		closeDesktopWebPanel(chat)
		_ = desktopWebPanelChanged.EmitPage(chat.view.Page(), desktopWebPanelStatus{Request: request.ID})
		p.window.Invalidate()
		return
	}
	web := chat.webPanel
	if web == nil {
		if !request.Visible {
			return
		}
		view, err := p.window.NewWebView(desktopWebPanelOptions())
		if err != nil {
			_ = desktopWebPanelChanged.EmitPage(chat.view.Page(), desktopWebPanelStatus{Request: request.ID, Failed: true})
			return
		}
		web = &desktopWebPanel{view: view}
		chat.webPanel = web
		page := view.Page()
		page.OnWillNavigate(func(event *mygo.NavigateEvent) {
			if !webPanelAddressAllowed(event.URL) {
				event.PreventDefault()
				return
			}
			// Allow a fresh navigation or a clicked retry, but don't clear
			// the failure on WebKitGTK's automatic error document.
			if chat.webPanel == web && web.status.Failed && (event.UserInitiated || event.URL != web.status.URL) {
				web.status.URL, web.status.Failed = event.URL, false
				p.sendDesktopWebPanel(chat)
			}
		})
		page.SetWindowOpenHandler(func(request mygo.WindowOpenRequest) *mygo.WindowOptions {
			if chat.webPanel == web && desktopWebPanelPopupAllowed(request, p.desktopWebPanelVisible(chat)) {
				p.openChatLink(request.URL)
			}
			return nil
		})
		page.OnDidNavigate(func(address string) {
			if chat.webPanel == web && web.didCommit(address) {
				p.sendDesktopWebPanel(chat)
			}
		})
		page.OnDidFailLoad(func(err *mygo.LoadError) {
			// A new address or redirect can cancel the preceding navigation.
			if chat.webPanel == web && err.Code != -999 && err.Code != -3 {
				web.didFail(err.URL)
				p.sendDesktopWebPanel(chat)
			}
		})
		page.OnRenderProcessGone(func(string) {
			if chat.webPanel == web {
				web.didFail("")
				p.sendDesktopWebPanel(chat)
			}
		})
	}
	if request.ID == web.request.ID {
		p.sendDesktopWebPanel(chat)
		return
	}
	web.request = request
	web.status.Request = request.ID
	// A cleanup hint hides the surface but must not replay the previous
	// navigation or consume a command not yet presented to the user.
	if request.Visible && request.Command != web.command {
		web.command = request.Command
		page := web.view.Page()
		address, useReload := request.URL, false
		if request.Action == "reload" {
			current := page.URL()
			web.updateAddress(current, page.IsLoading())
			useReload = web.canReload(current)
			if web.status.URL != "" {
				address = web.status.URL
			}
		}
		web.committed = false
		web.status.URL, web.status.Failed = address, false
		if useReload {
			page.Reload()
		} else if err := page.LoadURL(address); err != nil {
			web.didFail(address)
		}
	}
	if p.desktopWebPanelVisible(chat) {
		p.scheduleDesktopWebPanelAddress(chat, web)
	} else {
		web.stopAddressUpdates()
	}
	p.sendDesktopWebPanel(chat)
	p.window.Invalidate()
}

func desktopWebPanelPopupAllowed(request mygo.WindowOpenRequest, visible bool) bool {
	return visible && request.UserInitiated && webPanelAddressAllowed(request.URL)
}

func (web *desktopWebPanel) updateAddress(address string, loading bool) bool {
	if !web.committed || loading || address == web.status.URL || !webPanelAddressAllowed(address) {
		return false
	}
	web.committedURL = address
	web.status.URL = address
	return true
}

// MyGo reports document commits but not History API or fragment changes.
// Sample the system WebView's URL only while presented, with no script or
// trusted message handlers in the external page. All state stays on the UI thread.
func (p *panel) scheduleDesktopWebPanelAddress(chat *desktopServerChat, web *desktopWebPanel) {
	if web.addressTimer != nil {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(200*time.Millisecond, func() {
		mygo.RunOnMain(func() {
			if web.addressTimer != timer {
				return
			}
			web.addressTimer = nil
			if chat.webPanel != web || !p.desktopWebPanelVisible(chat) || web.view.IsDestroyed() {
				return
			}
			page := web.view.Page()
			if web.updateAddress(page.URL(), page.IsLoading()) {
				p.sendDesktopWebPanel(chat)
			}
			p.scheduleDesktopWebPanelAddress(chat, web)
		})
	})
	web.addressTimer = timer
}

func (web *desktopWebPanel) stopAddressUpdates() {
	if web.addressTimer != nil {
		web.addressTimer.Stop()
		web.addressTimer = nil
	}
}

func (p *panel) sendDesktopWebPanel(chat *desktopServerChat) {
	if chat.webPanel != nil && chat.view != nil && !chat.view.IsDestroyed() {
		_ = desktopWebPanelChanged.EmitPage(chat.view.Page(), chat.webPanel.status)
	}
}

func (p *panel) desktopWebPanelVisible(chat *desktopServerChat) bool {
	return !p.quitting && p.tab == "Chat" && !p.serverDialogOpen && !p.serverDialogRequested &&
		chat != nil && !chat.renderFailed && chat.webPanel != nil && chat.webPanel.request.Visible &&
		chat.view == p.chatView && p.chatPresentedView == p.chatView
}

func (p *panel) webPanelContent(c *ui.Context) {
	chat := p.serverChats[p.selectedDesktopServer()]
	if !p.desktopWebPanelVisible(chat) {
		return
	}
	p.scheduleDesktopWebPanelAddress(chat, chat.webPanel)
	width, height := c.Size()
	b := chat.webPanel.request.Bounds
	c.Key("web-panel-" + p.selectedDesktopServer())
	view := ui.WebView(c, chat.webPanel.view).Absolute().Left(float32(b[0])*width).Top(float32(b[1])*height).
		Size(float32(b[2])*width, float32(b[3])*height)
	// FocusWithin retains the native UI's logical focus while the application
	// is inactive, so returning to Windows also restores this separate page.
	chat.webPanel.focused = view.FocusWithin()
}
