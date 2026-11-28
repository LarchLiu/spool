package main

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/egoist/mygo"
)

func TestDesktopWebPanelHint(t *testing.T) {
	const origin = "http://127.0.0.1:8787"
	request := desktopWebPanelRequest{ID: "request-1", Command: "navigate-1", Action: "navigate", URL: "https://www.baidu.com/", Visible: true, Bounds: [4]float64{.7, .15, .3, .85}}
	target := func(r desktopWebPanelRequest) string {
		data, _ := json.Marshal(r)
		return origin + desktopWebPanelPath + "?" + url.Values{"state": {string(data)}}.Encode()
	}
	if got, reserved, ok := desktopWebPanelNavigation(origin, target(request)); !reserved || !ok || got != request {
		t.Fatalf("valid panel request: %+v, %v, %v", got, reserved, ok)
	}
	for _, mutate := range []func(*desktopWebPanelRequest){
		func(r *desktopWebPanelRequest) { r.URL = "file:///etc/passwd" },
		func(r *desktopWebPanelRequest) { r.URL = "javascript:alert(1)" },
		func(r *desktopWebPanelRequest) { r.URL = "https://user:password@example.com/" },
		func(r *desktopWebPanelRequest) { r.URL = "https://example.com/\\foo" },
		func(r *desktopWebPanelRequest) { r.Bounds[0] = -.1 },
		func(r *desktopWebPanelRequest) { r.Bounds[2] = .8 },
		func(r *desktopWebPanelRequest) { r.Bounds[3] = 0 },
		func(r *desktopWebPanelRequest) { r.ID = "" },
		func(r *desktopWebPanelRequest) { r.Action = "evaluate" },
	} {
		invalid := request
		mutate(&invalid)
		if _, reserved, ok := desktopWebPanelNavigation(origin, target(invalid)); !reserved || ok {
			t.Errorf("invalid panel request accepted: %+v", invalid)
		}
	}
	for _, suffix := range []string{"&state={}", "#fragment", "&extra=1"} {
		if _, reserved, ok := desktopWebPanelNavigation(origin, target(request)+suffix); !reserved || ok {
			t.Errorf("malformed request accepted: %s", suffix)
		}
	}
	if _, reserved, ok := desktopWebPanelNavigation("https://foreign.test", target(request)); reserved || ok {
		t.Fatal("foreign page controlled the panel")
	}
	request.Visible = false
	request.Bounds = [4]float64{}
	if _, _, ok := desktopWebPanelNavigation(origin, target(request)); !ok {
		t.Fatal("cannot hide a collapsed panel")
	}
}

func TestDesktopWebPanelRejectsUnusableURL(t *testing.T) {
	const root = "https://example.org/"
	for _, address := range []string{root + "?q=hello%0Aworld", root + "#%7F", root + "?q=%zz", root + strings.Repeat("a", 8193-len(root))} {
		if webPanelAddressAllowed(address) {
			t.Errorf("accepted invalid address (%d bytes): %.100s", len(address), address)
		}
	}
	for _, address := range []string{root + "?q=hello%20world%250A#details", root + strings.Repeat("a", 8192-len(root))} {
		if !webPanelAddressAllowed(address) {
			t.Errorf("rejected valid address (%d bytes): %.100s", len(address), address)
		}
	}
}

func TestDesktopWebPanelCloseHint(t *testing.T) {
	const origin = "http://127.0.0.1:8787"
	request := desktopWebPanelRequest{ID: "close-1", Command: "page-2", Action: "close"}
	accepted := func(r desktopWebPanelRequest) bool {
		data, _ := json.Marshal(r)
		target := origin + desktopWebPanelPath + "?" + url.Values{"state": {string(data)}}.Encode()
		got, reserved, ok := desktopWebPanelNavigation(origin, target)
		return reserved && ok && got == r
	}
	if !accepted(request) {
		t.Fatal("closing an unloaded page must not require a URL or viewport")
	}
	for _, mutate := range []func(*desktopWebPanelRequest){
		func(r *desktopWebPanelRequest) { r.Visible = true },
		func(r *desktopWebPanelRequest) { r.URL = "https://example.org/" },
		func(r *desktopWebPanelRequest) { r.Bounds[2] = .5 },
		func(r *desktopWebPanelRequest) { r.ID = "" },
		func(r *desktopWebPanelRequest) { r.Command = "" },
	} {
		invalid := request
		mutate(&invalid)
		if accepted(invalid) {
			t.Errorf("invalid close accepted: %+v", invalid)
		}
	}
}

func TestDesktopWebPanelPopupPolicy(t *testing.T) {
	request := mygo.WindowOpenRequest{URL: "https://example.org/"}
	if desktopWebPanelPopupAllowed(request, true) {
		t.Fatal("script popup would launch an external browser")
	}
	request.UserInitiated = true
	if !desktopWebPanelPopupAllowed(request, true) || desktopWebPanelPopupAllowed(request, false) {
		t.Fatal("clicked popup must only open from the visible panel")
	}
	request.URL = "file:///etc/passwd"
	if desktopWebPanelPopupAllowed(request, true) {
		t.Fatal("a gesture must not bypass URL validation")
	}
}

func TestDesktopWebPanelFailedNavigationKeepsRetryTarget(t *testing.T) {
	const oldPage, failedPage = "https://example.org/old", "https://example.org/unreachable"
	web := desktopWebPanel{}
	web.didCommit(oldPage)
	// Submitting another URL does not guarantee it will replace the document.
	web.status.URL, web.committed = failedPage, false
	web.didFail(oldPage)
	// An engine may keep the old document or commit its own error document.
	if web.updateAddress(oldPage, false) || web.didCommit(failedPage) || web.canReload(oldPage) || web.canReload(failedPage) ||
		web.status.URL != failedPage || !web.status.Failed {
		t.Fatalf("failed address was replaced or treated as loaded: %+v", web.status)
	}
	web.status.Failed = false // A new explicit attempt starts.
	if !web.didCommit(failedPage) || !web.canReload(failedPage) {
		t.Fatal("a successful retry did not restore normal reload behavior")
	}
}

func TestDesktopWebPanelAddressTracksSameDocumentNavigation(t *testing.T) {
	const original, changed = "https://example.org/", "https://example.org/route#fragment"
	web := desktopWebPanel{}
	web.didCommit(original)
	if web.updateAddress(changed, true) || web.status.URL != original {
		t.Fatal("provisional URL replaced the committed address")
	}
	if !web.updateAddress(changed, false) || web.status.URL != changed || !web.canReload(changed) {
		t.Fatal("same-document URL must appear in the address bar and be reloadable")
	}
}

func TestDesktopWebPanelUsesIsolatedUntrustedPage(t *testing.T) {
	options := desktopWebPanelOptions()
	page := options.Page
	if !page.Untrusted || page.Session == nil || page.Session == mygo.DefaultSession() || !page.Session.IsEphemeral() ||
		len(page.TrustedOrigins) != 0 || page.PreloadScript != "" || options.URL != "" {
		t.Fatal("external website must start without app privileges or the chat's cookies")
	}
	if desktopWebPanelOptions().Page.Session == page.Session {
		t.Fatal("different server panels shared a browsing session")
	}
}
