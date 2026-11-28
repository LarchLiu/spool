package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"spool"
)

// Load the shipped React sidebar in a real system WebView. API responses and
// the website are synthetic, and --release-smoke owns all native app data.
func (p *panel) smokeWebPanelOnly(report string, result chan<- error) {
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()
	err := p.probeDesktopWebPanel(ctx, report)
	if err == nil {
		body, _ := json.Marshal(map[string]any{
			"scope": "web-panel", "native": true, "frame_denied_site_loaded": true,
			"development_frontend": p.devFrontend != nil,
			"storage_available":    true, "chat_cookie_isolated": true, "native_calls_denied": true,
			"project_switch_preserves_page": true, "modal_hides_page": true, "refresh_reloads": true,
			"menu_backdrop_hides_page":      true,
			"same_document_address_updates": true, "refresh_retries_failed_address": true,
			"close_destroys_page": true, "reopen_after_close_starts_fresh": true,
			"external_url": os.Getenv("SPOOL_WEB_PANEL_EXTERNAL_URL"),
		})
		err = os.WriteFile(report, body, 0o600)
	}
	result <- err
	mygo.App.Quit()
}

func (p *panel) probeDesktopWebPanel(ctx context.Context, report string) error {
	var chat *desktopServerChat
	if err := p.rendererSmokeUI(ctx, func() error {
		chat = p.serverChats[localDesktopServer]
		if chat == nil || chat.view == nil {
			return fmt.Errorf("missing chat WebView")
		}
		p.window.SetSize(1200, 800)
		return nil
	}); err != nil {
		return err
	}
	html, err := fs.ReadFile(spool.Frontend(), "frontend/index.html")
	if err != nil {
		return err
	}
	if p.devFrontend != nil {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, chat.address, nil)
		if err != nil {
			return err
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			return err
		}
		html, err = io.ReadAll(io.LimitReader(response.Body, 2<<20))
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK {
			return fmt.Errorf("development frontend: HTTP %d (%v)", response.StatusCode, err)
		}
	}
	fixture := `<script>
window.WebSocket = class extends EventTarget { readyState = 0; send() {} close() {} };
document.cookie = 'spool_web_panel_probe=chat-only; path=/';
const originalFetch = window.fetch.bind(window);
window.fetch = async (input, options) => {
 const path = new URL(typeof input === 'string' ? input : input.url, location.href).pathname;
 if (!path.startsWith('/api/')) return originalFetch(input, options);
 let data = [];
 if (path === '/api/me') data = {user:{id:'fixture',nickname:'Fixture'},csrf:'fixture'};
 else if (path === '/api/version') data = {version:'fixture'};
 else if (path === '/api/navigation') data = {projects:[],chats:[]};
 else if (path === '/api/profiles') data = {revision:1,people:[]};
 return Response.json(data);
};
</script>`
	chat.view.Page().LoadHTML(strings.Replace(string(html), "<head>", "<head>"+fixture, 1), chat.address)
	page := chat.view.Page()
	if err := waitChatScript(ctx, page, `return !!document.querySelector('.file-sidebar .lucide-globe');`); err != nil {
		return fmt.Errorf("sidebar: %w", err)
	}
	// The unattached fixture can have requestAnimationFrame paused. Once the
	// DOM is ready, send the usual presentation hint, as in the attachment probe.
	if _, err := page.EvalContext(ctx, `location.assign('/__desktop/server-ready?' + new URLSearchParams({state:'connected',selection:window.spoolServers.selection,authenticated:'true'}));`); err != nil {
		return err
	}
	if err := p.waitDesktopServerUI(ctx, func() bool { return p.chatPresentedView == chat.view }); err != nil {
		return fmt.Errorf("chat fixture presentation: %w", err)
	}
	var allowRetry atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/retry" && !allowRetry.Load() {
			// A real navigation failure without relying on external DNS or ports.
			conn, _, err := http.NewResponseController(w).Hijack()
			if err == nil {
				conn.Close()
				return
			}
		}
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		_, _ = w.Write([]byte(`<!doctype html><style>body{font:18px system-ui;padding:24px;background:#f5f9fc;color:#183248}input{font:inherit;width:90%}</style>
<h1>Independent website</h1><p>This page refuses iframe embedding.</p><input id="note" placeholder="Page note"><p id="result"></p><script>
localStorage.setItem('visits', String(Number(localStorage.getItem('visits') || 0)+1));
window.cookieIsolated = !document.cookie.includes('spool_web_panel_probe');
window.nativeDenied = false;
(async () => {
 try { await mygo.call('DesktopSettings.Snapshot'); } catch { window.nativeDenied = true; }
 document.querySelector('#result').textContent = 'Storage available; workspace isolated';
})();
</script>`))
	}))
	defer upstream.Close()
	if _, err := page.EvalContext(ctx, `document.querySelector('.file-sidebar .lucide-globe').closest('button').click();`); err != nil {
		return err
	}
	if err := waitChatScript(ctx, page, `return !!document.querySelector('.web-panel-address input');`); err != nil {
		return err
	}
	goTo := func(address string) error {
		encoded, _ := json.Marshal(address)
		_, err := page.EvalContext(ctx, fmt.Sprintf(`const input = document.querySelector('.web-panel-address input');
Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(input, %s);
input.dispatchEvent(new Event('input', {bubbles:true}));`, encoded))
		if err != nil {
			return err
		}
		_, err = page.EvalContext(ctx, `document.querySelector('.web-panel-address').requestSubmit();`)
		return err
	}
	if err := goTo(upstream.URL); err != nil {
		return err
	}
	if err := waitChatScript(ctx, page, `return !!document.querySelector('.web-panel-native-slot') && !document.querySelector('.web-panel').hidden;`); err != nil {
		return fmt.Errorf("desktop bridge and active web slot: %w", err)
	}
	var website *mygo.WebView
	var presentation string
	if err := p.waitDesktopServerUI(ctx, func() bool {
		if chat.webPanel == nil || !chat.webPanel.request.Visible || p.chatPresentedView != chat.view {
			presentation = fmt.Sprintf("created=%t presented=%t foreground=%t", chat.webPanel != nil, p.chatPresentedView == chat.view, p.chatView == chat.view)
			return false
		}
		website = chat.webPanel.view
		return true
	}); err != nil {
		return fmt.Errorf("native panel presentation (%s): %w", presentation, err)
	}
	if err := waitChatScript(ctx, website.Page(), `return window.nativeDenied && window.cookieIsolated && localStorage.getItem('visits') === '1' && !!document.querySelector('#note');`); err != nil {
		return fmt.Errorf("website isolation: %w", err)
	}
	if _, err := website.Page().EvalContext(ctx, `document.querySelector('#note').value = 'Preserved website state';`); err != nil {
		return err
	}
	if _, err := page.EvalContext(ctx, `document.querySelector('.web-panel .file-sidebar-actions button').click();`); err != nil {
		return err
	}
	if err := p.waitDesktopServerUI(ctx, func() bool { return chat.webPanel != nil && !chat.webPanel.request.Visible }); err != nil {
		return fmt.Errorf("Project switch: %w", err)
	}
	if _, err := page.EvalContext(ctx, `document.querySelector('.file-sidebar .file-workspace-panel .lucide-globe').closest('button').click();`); err != nil {
		return err
	}
	if err := p.waitDesktopServerUI(ctx, func() bool { return chat.webPanel != nil && chat.webPanel.request.Visible }); err != nil {
		return fmt.Errorf("Web switch: %w", err)
	}
	if err := waitChatScript(ctx, website.Page(), `return document.querySelector('#note')?.value === 'Preserved website state' && localStorage.getItem('visits') === '1';`); err != nil {
		return fmt.Errorf("retained website: %w", err)
	}
	if _, err := page.EvalContext(ctx, `document.querySelector('.web-panel .lucide-panel-right-close').closest('button').click();`); err != nil {
		return err
	}
	if err := p.waitDesktopServerUI(ctx, func() bool { return !chat.webPanel.request.Visible }); err != nil {
		return fmt.Errorf("sidebar collapsed: %w", err)
	}
	if _, err := page.EvalContext(ctx, `document.querySelector('.workspace .lucide-panel-right-open').closest('button').click();`); err != nil {
		return err
	}
	if err := p.waitDesktopServerUI(ctx, func() bool { return chat.webPanel.request.Visible }); err != nil {
		return fmt.Errorf("sidebar reopened: %w", err)
	}
	if err := p.rendererSmokeUI(ctx, func() error {
		p.recordDesktopServerState(localDesktopServer, "disconnected")
		if chat.webPanel == nil || chat.webPanel.view != website {
			return fmt.Errorf("a chat connection interruption destroyed the independent website")
		}
		p.recordDesktopServerState(localDesktopServer, "connected")
		return nil
	}); err != nil {
		return err
	}
	if err := waitChatScript(ctx, page, `return document.querySelector('.web-panel-native-slot').getBoundingClientRect().left > 100;`); err != nil {
		return fmt.Errorf("wide mode: %w", err)
	}
	if _, err := page.EvalContext(ctx, `
		const backdrop = document.createElement('div'); backdrop.className = 'chat-menu-backdrop';
		const menu = document.createElement('div'); menu.id = 'web-panel-probe-menu'; menu.role = 'menu';
		menu.style.cssText = 'position:fixed; top:0; left:0; width:80px; height:80px';
		backdrop.onclick = () => { backdrop.remove(); menu.remove(); };
		document.body.append(backdrop, menu);`); err != nil {
		return err
	}
	if err := p.waitDesktopServerUI(ctx, func() bool { return !chat.webPanel.request.Visible }); err != nil {
		return fmt.Errorf("chat menu backdrop hides website despite the menu being outside the panel: %w", err)
	}
	if _, err := page.EvalContext(ctx, `document.querySelector('.chat-menu-backdrop').click();`); err != nil {
		return err
	}
	if err := p.waitDesktopServerUI(ctx, func() bool { return chat.webPanel.request.Visible }); err != nil {
		return fmt.Errorf("chat menu dismissed: %w", err)
	}
	if _, err := page.EvalContext(ctx, `const dialog=document.createElement('dialog');dialog.id='web-panel-probe-dialog';dialog.textContent='Modal';document.body.append(dialog);dialog.showModal();`); err != nil {
		return err
	}
	if err := p.waitDesktopServerUI(ctx, func() bool { return !chat.webPanel.request.Visible }); err != nil {
		return fmt.Errorf("modal hides website: %w", err)
	}
	if _, err := page.EvalContext(ctx, `document.querySelector('#web-panel-probe-dialog').remove();`); err != nil {
		return err
	}
	if err := p.waitDesktopServerUI(ctx, func() bool { return chat.webPanel.request.Visible }); err != nil {
		return fmt.Errorf("modal closed: %w", err)
	}
	checkAddress := func(address string) error {
		encoded, _ := json.Marshal(address)
		return waitChatScript(ctx, page, fmt.Sprintf(`return document.querySelector('.web-panel-address input').value === %s && document.querySelector('.web-panel-address a').href === %s;`, encoded, encoded))
	}
	if _, err := website.Page().EvalContext(ctx, `history.pushState(null, '', '/route'); location.hash = 'details';`); err != nil {
		return err
	}
	if err := checkAddress(upstream.URL + "/route#details"); err != nil {
		return fmt.Errorf("same-document navigation: %w", err)
	}
	refresh := func() error {
		_, err := page.EvalContext(ctx, `document.querySelector('.web-panel .lucide-refresh-cw').closest('button').click();`)
		return err
	}
	if err := refresh(); err != nil {
		return err
	}
	if err := waitChatScript(ctx, website.Page(), `return location.pathname === '/route' && location.hash === '#details' && document.querySelector('#note')?.value === '' && localStorage.getItem('visits') === '2';`); err != nil {
		return fmt.Errorf("refresh current URL: %w", err)
	}
	if err := goTo(upstream.URL + "/retry"); err != nil {
		return err
	}
	if err := waitChatScript(ctx, page, `return !!document.querySelector('.web-panel .file-panel-notice[role=alert]') && document.querySelector('.web-panel-address input').getAttribute('aria-invalid') === 'false';`); err != nil {
		return fmt.Errorf("failed address shows a load error: %w", err)
	}
	if err := checkAddress(upstream.URL + "/retry"); err != nil {
		return fmt.Errorf("failed address stays in the address bar: %w", err)
	}
	allowRetry.Store(true)
	if err := refresh(); err != nil {
		return err
	}
	if err := waitChatScript(ctx, website.Page(), `return location.pathname === '/retry' && !!document.querySelector('#note');`); err != nil {
		return fmt.Errorf("refresh failed URL: %w", err)
	}
	if err := waitChatScript(ctx, page, `return !document.querySelector('.web-panel [role=alert]');`); err != nil {
		return fmt.Errorf("successful retry clears the failure: %w", err)
	}
	image, err := website.CapturePage()
	if err != nil {
		return err
	}
	if len(image) > 0 {
		if err := os.WriteFile(report+"-website.png", image, 0o600); err != nil {
			return err
		}
	}
	if external := os.Getenv("SPOOL_WEB_PANEL_EXTERNAL_URL"); external != "" {
		if !webPanelAddressAllowed(external) {
			return fmt.Errorf("invalid external probe URL")
		}
		if err := goTo(external); err != nil {
			return err
		}
		if err := waitChatScript(ctx, website.Page(), `return location.protocol === 'https:' && document.body?.innerText.trim().length > 100;`); err != nil {
			return fmt.Errorf("external website: %w", err)
		}
		committed, err := website.Page().EvalContext(ctx, `return location.href;`)
		if err != nil {
			return err
		}
		encoded, _ := json.Marshal(committed)
		if err := waitChatScript(ctx, page, fmt.Sprintf(`return document.querySelector('.web-panel-address input').value === %s && document.querySelector('.web-panel-address a').href === %s;`, encoded, encoded)); err != nil {
			return fmt.Errorf("committed address: %w", err)
		}
		image, err := website.CapturePage()
		if err != nil {
			return err
		}
		if len(image) > 0 {
			if err := os.WriteFile(report+"-external.png", image, 0o600); err != nil {
				return err
			}
		}
	}
	closePage := func() error {
		_, err := page.EvalContext(ctx, `document.querySelector('.web-panel-address .lucide-x').closest('button').click();`)
		return err
	}
	if err := closePage(); err != nil {
		return err
	}
	if err := p.waitDesktopServerUI(ctx, func() bool { return chat.webPanel == nil && website.IsDestroyed() }); err != nil {
		return fmt.Errorf("close destroys website: %w", err)
	}
	if err := waitChatScript(ctx, page, `return !document.querySelector('.web-panel').hidden && !document.querySelector('.web-panel-native-slot') && document.querySelector('.web-panel-address input').value === '';`); err != nil {
		return fmt.Errorf("close clears page and address: %w", err)
	}
	if err := goTo(upstream.URL); err != nil {
		return err
	}
	var reopened *mygo.WebView
	if err := p.waitDesktopServerUI(ctx, func() bool {
		if chat.webPanel == nil || !chat.webPanel.request.Visible || chat.webPanel.view == website {
			return false
		}
		reopened = chat.webPanel.view
		return true
	}); err != nil {
		return fmt.Errorf("new website after closing: %w", err)
	}
	if err := waitChatScript(ctx, reopened.Page(), `return document.querySelector('#note')?.value === '' && localStorage.getItem('visits') === '1';`); err != nil {
		return fmt.Errorf("new website has a fresh session: %w", err)
	}
	if err := closePage(); err != nil {
		return err
	}
	if err := p.waitDesktopServerUI(ctx, func() bool { return chat.webPanel == nil && reopened.IsDestroyed() }); err != nil {
		return fmt.Errorf("close reopened website: %w", err)
	}
	return nil
}
