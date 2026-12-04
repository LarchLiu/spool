package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/internal/workspace"
)

// Persist the profiles before the desktop reads them. No remote is selected by
// this probe: startup itself must create their pages and restore a real session.
type desktopServerStartupProbe struct {
	upstreams    []*httptest.Server
	profiles     []desktopServer
	requests     [4]atomic.Int32
	online       atomic.Bool
	socketOnline atomic.Bool
	sockets      sync.Map
	socketTries  atomic.Int32
	token        string
	seedError    error
	recoveryOnly bool
	remoteStore  *workspace.Store
	remoteApp    *workspace.App
	csrf         string
	viewed       string
	background   string
	release      chan struct{}
}

type startupProbeRunner struct{ release <-chan struct{} }

func (startupProbeRunner) Binary(chatmodel.Backend) (string, error) { return "/fixture-agent", nil }

func (r startupProbeRunner) Run(ctx context.Context, req agent.AgentRequest, _ func(agent.AgentEvent) error) (agent.AgentResult, error) {
	if req.Prompt == "Finish after switching servers" {
		select {
		case <-r.release:
		case <-ctx.Done():
			return agent.AgentResult{}, ctx.Err()
		}
	}
	return agent.AgentResult{Text: "Finished"}, nil
}

func prepareDesktopServerStartupProbe(p *panel) (_ *desktopServerStartupProbe, err error) {
	probe := &desktopServerStartupProbe{release: make(chan struct{}, 1)}
	defer func() {
		if err != nil {
			probe.close()
		}
	}()
	if probe.remoteStore, err = workspace.OpenStore(filepath.Join(p.service.Store.Root(), "remote-fixture")); err != nil {
		return nil, err
	}
	user, err := probe.remoteStore.SaveUser(workspace.UserInput{Username: "startup-probe", Nickname: "Startup account", Password: "startup-probe-password"})
	if err != nil {
		return nil, err
	}
	project, err := probe.remoteStore.SaveProject(workspace.Project{Name: "Background notifications", Path: probe.remoteStore.Root(), Members: []string{user.ID}})
	if err != nil {
		return nil, err
	}
	for _, id := range []*string{&probe.background, &probe.viewed} {
		chat, err := probe.remoteStore.CreateChat(user.ID, project.ID, chatmodel.BackendCodex)
		if err != nil {
			return nil, err
		}
		*id = chat.ID
	}
	db, err := sql.Open("sqlite", probe.remoteStore.DatabasePath())
	if err != nil {
		return nil, err
	}
	if _, err = db.Exec(`INSERT INTO agents VALUES('codex','{"backend":"codex","enabled":true,"installed":true}')`); err == nil {
		_, err = db.Exec(`UPDATE sessions SET title = CASE WHEN id=? THEN 'Background completion' ELSE 'Watching conversation' END,
			updated_at = CASE WHEN id=? THEN updated_at-2 ELSE updated_at END`, probe.background, probe.background)
	}
	_ = db.Close()
	if err != nil {
		return nil, err
	}
	probe.remoteApp = workspace.NewApp(probe.remoteStore, startupProbeRunner{probe.release}, "", "")
	remote := httptest.NewServer(probe.remoteApp)
	probe.upstreams = append(probe.upstreams, remote)
	if err = p.service.Start(); err != nil {
		return nil, err
	}
	request, _ := http.NewRequest("POST", remote.URL+"/api/login", strings.NewReader(`{"username":"startup-probe","password":"startup-probe-password"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", remote.URL)
	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	var login struct{ CSRF string }
	err = json.NewDecoder(response.Body).Decode(&login)
	response.Body.Close()
	for _, cookie := range response.Cookies() {
		if cookie.Name == "spool_session" {
			probe.token = cookie.Value
		}
	}
	if err != nil || response.StatusCode != http.StatusOK || probe.token == "" || login.CSRF == "" {
		return nil, fmt.Errorf("startup fixture login failed: HTTP %d", response.StatusCode)
	}
	probe.csrf = login.CSRF
	target, _ := url.Parse(remote.URL)
	profiles := defaultDesktopServers()
	for index, name := range []string{"Signed in at startup", "Signed out at startup", "Offline at startup", "Disabled at startup"} {
		proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Host = target.Host
			if r.In.Header.Get("Origin") != "" {
				r.Out.Header.Set("Origin", target.Scheme+"://"+target.Host)
			}
		}}
		upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			probe.requests[index].Add(1)
			if index == 0 && r.URL.Path == "/api/events" {
				probe.socketTries.Add(1)
				if !probe.socketOnline.Load() {
					http.Error(w, "startup fixture socket unavailable", http.StatusServiceUnavailable)
					return
				}
			}
			if index == 2 && !probe.online.Load() {
				http.Error(w, "startup fixture offline", http.StatusServiceUnavailable)
				return
			}
			proxy.ServeHTTP(w, r)
		}))
		if index == 0 {
			upstream.Config.ConnState = func(conn net.Conn, state http.ConnState) {
				if state == http.StateHijacked {
					probe.sockets.Store(conn, true)
				}
			}
		}
		upstream.Start()
		probe.upstreams = append(probe.upstreams, upstream)
		profiles, err = profiles.save(desktopServer{Name: name, Direct: upstream.URL, Enabled: index != 3})
		if err != nil {
			return nil, err
		}
	}
	probe.profiles = profiles.Entries[1:]
	err = writeDesktopServers(filepath.Join(p.service.Store.Root(), "desktop-servers.json"), profiles)
	return probe, err
}

func (probe *desktopServerStartupProbe) close() {
	probe.dropSockets()
	if probe.remoteApp != nil {
		_ = probe.remoteApp.Close()
	}
	for _, upstream := range probe.upstreams {
		upstream.CloseClientConnections()
		upstream.Close()
	}
	if probe.remoteStore != nil {
		_ = probe.remoteStore.Close()
	}
}

func (probe *desktopServerStartupProbe) dropSockets() {
	probe.sockets.Range(func(key, _ any) bool {
		probe.sockets.Delete(key)
		_ = key.(net.Conn).Close()
		return true
	})
}

func (probe *desktopServerStartupProbe) restoreSession(p *panel) {
	server := probe.profiles[0]
	mount := desktopServerMount(server)
	target, _ := url.Parse(p.serverGateway.url)
	probe.seedError = mygo.Cookies.Set(mygo.Cookie{
		Name:  "spool_remote_" + strings.TrimSuffix(strings.TrimPrefix(mount, "/web/"), "/") + "_spool_session",
		Value: probe.token, Domain: target.Hostname(), Path: mount,
		HTTPOnly: true, Expires: time.Now().Add(time.Hour),
	})
}

func (probe *desktopServerStartupProbe) run(p *panel, report string, result chan<- error) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	err := probe.seedError
	if err == nil {
		err = p.waitDesktopServerUI(ctx, func() bool {
			for index, status := range []string{"error", "login", "error"} {
				chat := p.serverChats[probe.profiles[index].ID]
				if chat == nil || chat.status != status || !chat.loaded || index == 0 && !chat.authenticated {
					return false
				}
			}
			return true
		})
	}
	if err == nil {
		err = probe.verifySessionMigration(ctx, p)
	}
	if err == nil {
		verified := make(chan error, 1)
		p.window.Update(func() {
			server := probe.profiles[0]
			chat := p.serverChats[server.ID]
			chat.lastHealthCheck = time.Time{}
			p.checkDesktopServerHealth()
			p.applyDesktopServerHealth(server, chat, chat.statusRevision, true)
			if chat.failed || !chat.loaded || chat.healthChecking || !chat.lastHealthCheck.IsZero() || !chat.authenticated || chat.status != "error" {
				verified <- fmt.Errorf("healthy HTTP reloaded the first failed authenticated socket")
				return
			}
			verified <- nil
		})
		select {
		case err = <-verified:
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	if err == nil {
		probe.socketOnline.Store(true)
		err = p.waitDesktopServerUI(ctx, func() bool {
			return p.serverChats[probe.profiles[0].ID].status == "connected"
		})
	}
	if err == nil {
		probe.online.Store(true)
		err = p.waitDesktopServerUI(ctx, func() bool {
			chat := p.serverChats[probe.profiles[2].ID]
			return chat != nil && chat.status == "login"
		})
	}
	if err == nil {
		verified := make(chan error, 1)
		p.window.Update(func() {
			if p.selectedDesktopServer() != localDesktopServer || p.chatView != p.serverChats[localDesktopServer].view || p.serverChats[probe.profiles[3].ID] != nil || probe.requests[3].Load() != 0 {
				verified <- fmt.Errorf("startup changed selection or connected a disabled server")
				return
			}
			for _, server := range probe.profiles[:3] {
				chat := p.serverChats[server.ID]
				if chat.view == p.chatPresentedView || p.desktopServerTabsFor(server.ID).Selected != server.ID {
					verified <- fmt.Errorf("background server lost its identity or replaced the foreground")
					return
				}
			}
			verified <- nil
		})
		select {
		case err = <-verified:
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	if probe.recoveryOnly {
		if err == nil {
			err = probe.verifyBackgroundRecovery(ctx, p)
		}
		if err == nil {
			body, _ := json.Marshal(map[string]any{"scope": "server-recovery", "native": true, "background_socket_native_recovery": true, "retry_timers_throttled": true, "selection_preserved": true, "session_preserved": true, "page_state_preserved": true, "disabled_requests": probe.requests[3].Load()})
			err = os.WriteFile(report, body, 0600)
		}
		result <- err
		mygo.App.Quit()
		return
	}
	if err == nil {
		for _, inBackground := range []bool{true, false} {
			if err = probe.verifyCompletion(ctx, p, inBackground); err != nil {
				break
			}
		}
	}
	if err == nil {
		for _, hideWindow := range []bool{false, true} {
			if err = probe.verifyBackgroundCompletion(ctx, p, hideWindow); err != nil {
				break
			}
		}
	}
	if err == nil {
		body, _ := json.Marshal(map[string]any{"scope": "server-startup", "native": true, "dev_frontend": p.devFrontend != nil, "saved_profiles": true, "background_signed_in": true, "background_signed_out": true, "first_socket_retry_preserved": true, "startup_failure_recovery": true, "disabled_requests": probe.requests[3].Load(), "selection_preserved": true, "cookie_migration": true, "session_isolation": persistentDesktopSessions(), "remote_session_completion": true, "remote_native_notification": true, "native_notification_before_window_restore": true, "remote_notification_click": true, "completion_retained_on_server_switch": true, "completion_retained_on_window_hide": true})
		err = os.WriteFile(report, body, 0600)
	}
	if err != nil {
		p.window.Update(func() {
			for _, server := range p.desktopServerTabs().Entries {
				fmt.Fprintf(os.Stderr, "startup probe server=%s status=%s\n", server.ID, server.Status)
			}
		})
	}
	result <- err
	mygo.App.Quit()
}

func (probe *desktopServerStartupProbe) verifyBackgroundRecovery(parent context.Context, p *panel) error {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	id := probe.profiles[0].ID
	var chat *desktopServerChat
	if err := p.rendererSmokeUI(ctx, func() error {
		chat = p.serverChats[id]
		if chat.view == p.chatPresentedView || p.selectedDesktopServer() != localDesktopServer {
			return fmt.Errorf("recovery fixture was not in a background server tab")
		}
		return nil
	}); err != nil {
		return err
	}
	page := chat.view.Page()
	// Simulate a parked page whose retry timers are throttled. After this one
	// setup evaluation, observe only native state until recovery has completed.
	if _, err := page.EvalContext(ctx, `
		window.probeRecoveryMarker = 'retained';
		window.probeOriginalTimeout = window.setTimeout;
		window.setTimeout = (callback, delay, ...args) => window.probeOriginalTimeout(callback,
			delay >= 500 && delay <= 36000 ? 60000 : delay, ...args);
	`); err != nil {
		return err
	}
	defer page.EvalContext(parent, `window.setTimeout = window.probeOriginalTimeout; delete window.probeOriginalTimeout;`)
	tries := probe.socketTries.Load()
	probe.dropSockets()
	if err := p.waitDesktopServerUI(ctx, func() bool { return chat.status == "error" }); err != nil {
		return fmt.Errorf("background socket did not report its interruption: %w", err)
	}
	if err := p.rendererSmokeUI(ctx, func() error {
		chat.lastHeartbeat = time.Now().Add(-desktopWorkspaceStaleAfter)
		chat.lastRecovery = time.Time{}
		p.checkDesktopServerHealth()
		return nil
	}); err != nil {
		return err
	}
	if err := p.waitDesktopServerUI(ctx, func() bool {
		return chat.status == "connected" && probe.socketTries.Load() > tries && time.Since(chat.lastHeartbeat) < time.Second
	}); err != nil {
		return fmt.Errorf("native supervision did not recover the unselected socket with throttled timers: %w", err)
	}
	if err := p.rendererSmokeUI(ctx, func() error {
		if p.serverChats[id] != chat || chat.view == p.chatPresentedView || p.selectedDesktopServer() != localDesktopServer || chat.failed || !chat.authenticated {
			return fmt.Errorf("background recovery changed the page, session or selected workspace")
		}
		return nil
	}); err != nil {
		return err
	}
	marker, err := page.EvalContext(ctx, `window.probeRecoveryMarker === 'retained'`)
	if err != nil || marker != true {
		return fmt.Errorf("background recovery discarded the page's in-memory state: %v %v", marker, err)
	}
	return nil
}

const startupBackgroundBadge = `!![...document.querySelectorAll('.nav-chat')].find(row => row.querySelector('.nav-chat-title')?.textContent === 'Background completion' && row.querySelector('.session-notification-icon[data-status="completed"]'))`
const startupOpenBackground = `[...document.querySelectorAll('.nav-chat-open')].find(row => row.querySelector('.nav-chat-title')?.textContent === 'Background completion').click()`

func (probe *desktopServerStartupProbe) verifyBackgroundCompletion(parent context.Context, p *panel, hideWindow bool) error {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	id := probe.profiles[0].ID
	if err := p.waitDesktopServerUI(ctx, func() bool {
		return p.selectedDesktopServer() == id && p.chatPresentedView == p.serverChats[id].view
	}); err != nil {
		return fmt.Errorf("remote fixture was not presented before testing background completion: %w", err)
	}
	var page *mygo.Page
	shown := make(chan mygo.NotificationOptions, 8)
	var oldEnabled, oldSupported bool
	var oldShow func(mygo.NotificationOptions) error
	if err := p.rendererSmokeUI(ctx, func() error {
		page = p.serverChats[id].view.Page()
		oldEnabled, oldSupported, oldShow = p.notificationsEnabled, p.notificationsSupported, p.notificationShow
		p.notificationsEnabled, p.notificationsSupported = true, true
		p.notificationShow = func(note mygo.NotificationOptions) error {
			select {
			case shown <- note:
			default:
			}
			return nil
		}
		p.refreshRemoteDesktopNotifications()
		// Native focus can be denied by the test machine. Drive the same
		// notification policy with actual visibility for the isolated window.
		p.notificationFocused = p.window.IsVisible
		p.setDesktopNotificationFocused(p.window.IsVisible())
		return nil
	}); err != nil {
		return err
	}
	defer p.window.Update(func() {
		p.notificationFocused = nil
		p.notificationsEnabled, p.notificationsSupported, p.notificationShow = oldEnabled, oldSupported, oldShow
		p.refreshRemoteDesktopNotifications()
	})
	if _, err := page.EvalContext(ctx, startupOpenBackground+`; window.probeWorkspaceCompletions = window.probeWorkspaceReconnects = 0;`); err != nil {
		return err
	}
	if err := waitChatScript(ctx, page, fmt.Sprintf(`return window.probeWorkspaceView?.focused === true && window.probeWorkspaceView.chat === %q && !(%s);`, probe.background, startupBackgroundBadge)); err != nil {
		diagnosticCtx, cancel := context.WithTimeout(parent, 2*time.Second)
		defer cancel()
		detail, _ := page.EvalContext(diagnosticCtx, `return JSON.stringify({
			foreground: window.spoolSessionForeground, view: window.probeWorkspaceView,
			selected: document.querySelector('.nav-chat-open[aria-current="page"] .nav-chat-title')?.textContent,
			badge: `+startupBackgroundBadge+`
		});`)
		return fmt.Errorf("could not prepare the foreground conversation (window will hide: %v): %w; rendered state: %v", hideWindow, err, detail)
	}
	if err := probe.startTurn(ctx, "Finish after switching servers"); err != nil {
		return err
	}
	if err := p.rendererSmokeUI(ctx, func() error {
		if hideWindow {
			p.window.Hide()
			return nil
		}
		return p.selectDesktopServer(localDesktopServer)
	}); err != nil {
		return err
	}
	if err := p.waitDesktopServerUI(ctx, func() bool {
		if hideWindow {
			return !p.window.IsVisible()
		}
		return p.chatPresentedView == p.serverChats[localDesktopServer].view
	}); err != nil {
		return err
	}
	if !hideWindow {
		if err := waitChatScript(ctx, page, `return window.spoolSessionForeground === false && window.probeWorkspaceView?.focused === false;`); err != nil {
			return fmt.Errorf("parked server page did not report its background view: %w", err)
		}
	}
	notifications := (&workspace.Service{Store: probe.remoteStore}).SubscribeDesktopNotifications()
	defer notifications.Close()
	probe.release <- struct{}{}
	select {
	case <-notifications.Events():
	case <-ctx.Done():
		return fmt.Errorf("task did not finish while the page was in the background: %w", ctx.Err())
	}
	// 必须在恢复窗口或切回服务器前检测原生弹窗；这一步不调用 WebView。
	for found := false; !found; {
		select {
		case note := <-shown:
			target, valid := notificationTargetFromID(note.ID)
			found = valid && target.Server == desktopServerMount(probe.profiles[0]) && target.URL == "/?chat="+probe.background
		case <-ctx.Done():
			return fmt.Errorf("no native popup while the remote conversation was hidden (window hidden: %v): %w", hideWindow, ctx.Err())
		}
	}
	// WebKit 可以延迟网页徽标更新；停放的服务器标签应继续实时接收 WebSocket。
	if !hideWindow {
		if err := waitChatScript(ctx, page, `return window.probeWorkspaceCompletions === 1 && window.probeWorkspaceReconnects === 0;`); err != nil {
			return fmt.Errorf("parked server page did not receive the live completion: %w", err)
		}
	}
	if err := p.rendererSmokeUI(ctx, func() error {
		if hideWindow {
			p.showMainWindow()
			return nil
		}
		return p.selectDesktopServer(id)
	}); err != nil {
		return err
	}
	if err := p.waitDesktopServerUI(ctx, func() bool { return p.chatPresentedView == p.serverChats[id].view }); err != nil {
		return err
	}
	if err := waitChatScript(ctx, page, `return `+startupBackgroundBadge+`;`); err != nil {
		diagnosticCtx, cancel := context.WithTimeout(parent, 2*time.Second)
		defer cancel()
		detail, _ := page.EvalContext(diagnosticCtx, `return JSON.stringify({
			foreground: window.spoolSessionForeground, view: window.probeWorkspaceView,
			completions: window.probeWorkspaceCompletions, reconnects: window.probeWorkspaceReconnects,
			rows: [...document.querySelectorAll('.nav-chat')].map(row => ({
				title: row.querySelector('.nav-chat-title')?.textContent, selected: row.querySelector('.nav-chat-open')?.getAttribute('aria-current'),
				badge: row.querySelector('.session-notification-icon')?.getAttribute('data-status')
			}))
		});`)
		return fmt.Errorf("background completion not visible after returning (window hidden: %v): %w; rendered state: %v", hideWindow, err, detail)
	}
	if _, err := page.EvalContext(ctx, startupOpenBackground+`;`); err != nil {
		return err
	}
	return waitChatScript(ctx, page, `return !(`+startupBackgroundBadge+`);`)
}

func (probe *desktopServerStartupProbe) verifyCompletion(parent context.Context, p *panel, inBackground bool) error {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	var view *mygo.WebView
	shown := make(chan mygo.NotificationOptions, 8)
	var oldEnabled, oldSupported bool
	var oldShow func(mygo.NotificationOptions) error
	id := probe.profiles[0].ID
	if err := p.rendererSmokeUI(ctx, func() error {
		view = p.serverChats[id].view
		if inBackground {
			oldEnabled, oldSupported, oldShow = p.notificationsEnabled, p.notificationsSupported, p.notificationShow
			p.notificationsEnabled, p.notificationsSupported = true, true
			p.notificationShow = func(note mygo.NotificationOptions) error {
				select {
				case shown <- note:
				default:
				}
				return nil
			}
			p.refreshRemoteDesktopNotifications()
		}
		return nil
	}); err != nil {
		return err
	}
	if inBackground {
		defer p.window.Update(func() {
			p.notificationsEnabled, p.notificationsSupported, p.notificationShow = oldEnabled, oldSupported, oldShow
			p.refreshRemoteDesktopNotifications()
		})
	}
	page := view.Page()
	var nativeNote mygo.NotificationOptions
	const marker = startupBackgroundBadge
	const viewingChat = `document.querySelector('.nav-chat-open[aria-current="page"] .nav-chat-title')?.textContent === 'Watching conversation'`
	if !inBackground {
		// Mark the first completion read, then return to the other chat before
		// starting a new turn in the same session with the remote tab visible.
		if _, err := page.EvalContext(ctx, `for (const title of ['Background completion', 'Watching conversation']) [...document.querySelectorAll('.nav-chat-open')].find(row => row.querySelector('.nav-chat-title')?.textContent === title)?.click();`); err != nil {
			return err
		}
	}
	precondition := `return ` + viewingChat
	if !inBackground {
		precondition += ` && !(` + marker + `)`
	}
	if err := waitChatScript(ctx, page, precondition+`;`); err != nil {
		return err
	}
	if inBackground {
		if _, err := page.EvalContext(ctx, `
			window.probeWorkspaceCompletions = 0;
			window.probeWorkspaceReconnects = 0;
			const data = Object.getOwnPropertyDescriptor(MessageEvent.prototype, 'data');
			Object.defineProperty(MessageEvent.prototype, 'data', {...data, get() {
				const value = data.get.call(this);
				if (this.currentTarget instanceof WebSocket) {
					try {
						const event = JSON.parse(value);
						if (event.type === 'ready') window.probeWorkspaceReconnects++;
						if (event.type === 'session_notification' && event.data.kind === 'completed') window.probeWorkspaceCompletions++;
					} catch {}
				}
				return value;
			}});
			const send = WebSocket.prototype.send;
			WebSocket.prototype.send = function(value) {
				const result = send.call(this, value);
				if (this.url.endsWith('/api/events')) {
					try { window.probeWorkspaceView = JSON.parse(value); } catch {}
				}
				return result;
			};
		`); err != nil {
			return err
		}
	}
	notifications := (&workspace.Service{Store: probe.remoteStore}).SubscribeDesktopNotifications()
	defer notifications.Close()
	if err := probe.startTurn(ctx, "Background completion"); err != nil {
		return err
	}
	select {
	case <-notifications.Events():
	case <-ctx.Done():
		return fmt.Errorf("remote fixture task did not publish a completion: %w", ctx.Err())
	}
	if inBackground {
		if err := waitChatScript(ctx, page, `return window.probeWorkspaceCompletions === 1;`); err != nil {
			return fmt.Errorf("connected background WebView did not receive the completion frame: %w", err)
		}
		select {
		case nativeNote = <-shown:
			target, valid := notificationTargetFromID(nativeNote.ID)
			if !valid || target.Server != desktopServerMount(probe.profiles[0]) || target.URL != "/?chat="+probe.background {
				return fmt.Errorf("remote native notification lost its server or conversation")
			}
		case <-ctx.Done():
			return fmt.Errorf("background remote completion did not reach native notifications: %w", ctx.Err())
		}
		if err := p.rendererSmokeUI(ctx, func() error { return p.selectDesktopServer(id) }); err != nil {
			return err
		}
	}
	if err := waitChatScript(ctx, page, `return `+marker+`;`); err != nil {
		diagnosticCtx, cancel := context.WithTimeout(parent, 2*time.Second)
		defer cancel()
		detail, _ := page.EvalContext(diagnosticCtx, `return JSON.stringify({
			selected: window.spoolServers?.selected, focused: document.hasFocus(),
			completions: window.probeWorkspaceCompletions, reconnects: window.probeWorkspaceReconnects,
			rows: [...document.querySelectorAll('.nav-chat')].map(row => ({
				title: row.querySelector('.nav-chat-title')?.textContent, selected: row.querySelector('.nav-chat-open')?.getAttribute('aria-current'),
				badge: row.querySelector('.session-notification-icon')?.getAttribute('data-status')
			}))
		});`)
		return fmt.Errorf("remote completion (server initially in background %v): %w; rendered state: %v", inBackground, err, detail)
	}
	if inBackground {
		if err := p.waitDesktopServerUI(ctx, func() bool { return p.chatPresentedView == view }); err != nil {
			diagnostic, cancel := context.WithTimeout(parent, 2*time.Second)
			defer cancel()
			var selection string
			_ = p.rendererSmokeUI(diagnostic, func() error {
				selection = p.desktopSelectionToken()
				return nil
			})
			value, _ := page.EvalContext(diagnostic, `return JSON.stringify({selection: window.spoolServers?.selection, visibility: document.visibilityState, frames: await new Promise(resolve => { setTimeout(() => resolve(false), 250); requestAnimationFrame(() => resolve(true)); })});`)
			return fmt.Errorf("remote tab was not presented after selection: %w; native selection: %s, page: %v", err, selection, value)
		}
		if err := p.rendererSmokeUI(ctx, func() error { return p.selectDesktopServer(localDesktopServer) }); err != nil {
			return err
		}
		if err := p.waitDesktopServerUI(ctx, func() bool { return p.chatPresentedView == p.serverChats[localDesktopServer].view }); err != nil {
			return fmt.Errorf("local tab was not presented before clicking the remote notification: %w", err)
		}
		// 从本地标签模拟点击，验证来源服务器选择及页面内的账号隔离路由。
		if err := p.rendererSmokeUI(ctx, func() error {
			p.openSystemNotification(nativeNote.ID)
			return nil
		}); err != nil {
			return err
		}
		if err := p.waitDesktopServerUI(ctx, func() bool { return p.selectedDesktopServer() == id && p.chatPresentedView == view }); err != nil {
			return fmt.Errorf("remote tab was not presented after clicking its notification: %w", err)
		}
		return waitChatScript(ctx, page, `return window.probeWorkspaceReconnects === 0 && !(`+marker+`) && document.querySelector('.nav-chat-open[aria-current="page"] .nav-chat-title')?.textContent === 'Background completion';`)
	}
	return nil
}

func (probe *desktopServerStartupProbe) startTurn(ctx context.Context, prompt string) error {
	upstream := probe.upstreams[0].URL
	body, _ := json.Marshal(map[string]string{"message": prompt})
	request, _ := http.NewRequestWithContext(ctx, http.MethodPost, upstream+"/api/chats/"+probe.background+"/messages", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", upstream)
	request.Header.Set("X-CSRF-Token", probe.csrf)
	request.AddCookie(&http.Cookie{Name: "spool_session", Value: probe.token})
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		return fmt.Errorf("remote fixture task returned HTTP %d", response.StatusCode)
	}
	return nil
}

func (probe *desktopServerStartupProbe) verifySessionMigration(ctx context.Context, p *panel) error {
	if !persistentDesktopSessions() {
		return nil
	}
	var first, second *desktopServerChat
	if err := p.rendererSmokeUI(ctx, func() error {
		first, second = p.serverChats[probe.profiles[0].ID], p.serverChats[probe.profiles[1].ID]
		if first.session == second.session || first.session == mygo.DefaultSession() || second.session == mygo.DefaultSession() || p.serverChats[localDesktopServer].session != mygo.DefaultSession() {
			return fmt.Errorf("server sessions lost account isolation")
		}
		return nil
	}); err != nil {
		return err
	}
	filter := mygo.CookieFilter{URL: first.address, Path: desktopServerMount(probe.profiles[0])}
	legacy, err := mygo.Cookies.List(filter)
	if err != nil {
		return err
	}
	for _, cookie := range legacy {
		if strings.HasSuffix(cookie.Name, "spool_session") {
			return fmt.Errorf("migrated login remained in the default cookie store")
		}
	}
	current, err := first.session.Cookies.List(filter)
	if err != nil {
		return err
	}
	matched := false
	for _, cookie := range current {
		matched = matched || cookie.Value == probe.token && cookie.HTTPOnly
	}
	if !matched {
		return fmt.Errorf("existing login was not migrated into its native session")
	}
	// Both pages use the same gateway origin. The same unprefixed key must be
	// isolated by the native data store, independently of our path namespacing.
	if _, err := first.view.Page().EvalContext(ctx, `localStorage.setItem('spool-session-smoke', 'first');`); err != nil {
		return err
	}
	defer first.view.Page().EvalContext(ctx, `localStorage.removeItem('spool-session-smoke');`)
	value, err := second.view.Page().EvalContext(ctx, `localStorage.getItem('spool-session-smoke') === null`)
	if err != nil || value != true {
		return fmt.Errorf("native sessions shared localStorage: %v %v", value, err)
	}
	return nil
}
