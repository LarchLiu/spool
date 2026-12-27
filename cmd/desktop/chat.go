package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/netip"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"spool/internal/chatwebview"
	chatmodel "spool/internal/model"
)

const desktopSettingsPath = "/__desktop/settings"
const desktopSessionChangedPath = "/__desktop/session-changed"
const desktopViewPath = "/__desktop/view"

func (p *panel) startOnLaunch() {
	if p.selectedDesktopServer() != localDesktopServer {
		p.tab = "Chat"
	}
	if !p.settings.AutoStart {
		return
	}
	if err := p.service.Start(); err != nil {
		p.message = err.Error()
		log.Printf("event=service_autostart_failed error=%q", err)
		return
	}
	p.status = p.service.Status()
	p.tab = "Chat"
}

func (p *panel) openChat() {
	if p.quitting || p.window == nil {
		return
	}
	p.selectTab("Chat")
	p.showMainWindow()
	id := p.selectedDesktopServer()
	p.chatGeneration++
	generation := p.chatGeneration
	if id != localDesktopServer {
		server, ok := p.servers.find(id)
		if !ok || p.serverGateway == nil {
			return
		}
		if err := p.loadChatView(p.serverGateway.url + desktopServerMount(server)); err != nil {
			p.chatError(err)
		}
		return
	}
	if p.service.Status().Running {
		address, err := p.service.LocalWebURL()
		if err == nil {
			err = p.loadChatView(address)
		}
		if err != nil {
			p.chatError(err)
		}
		return
	}
	p.chatStarting = true
	go func() {
		err := p.service.Start()
		var address string
		if err == nil {
			address, err = p.service.LocalWebURL()
		}
		p.window.Update(func() {
			if generation != p.chatGeneration {
				return
			}
			p.chatStarting = false
			if p.quitting {
				return
			}
			if err == nil {
				err = p.loadChatView(address)
			}
			if err != nil {
				p.chatError(err)
			}
			p.status = p.service.Status()
		})
	}()
}

func chatWebViewOptions() mygo.WebViewOptions {
	preload := desktopWindowPreload + `
Object.defineProperty(window, "spoolDesktopViewAck", {value: true});
Object.defineProperty(window, "spoolDownloadControls", {value: true});
` + desktopRemoteDesktopPreload
	return mygo.WebViewOptions{
		BackgroundColor: "light-dark(#ffffff, #242423)",
		// These are only presentation hints. They grant no native methods or API
		// privileges; login, project authorization and CSRF remain unchanged.
		Page: desktopPageOptions(preload),
	}
}

func (p *panel) loadChatView(address string) error {
	id := p.selectedDesktopServer()
	if err := p.loadDesktopServerChat(id, address); err != nil {
		return err
	}
	state := p.serverChats[id]
	p.chatView, p.chatURL, p.chatFailed, p.chatLoaded = state.view, state.address, state.failed, state.loaded
	if state.renderFailed {
		// The failed App cannot send another ready hint when this cached page
		// is selected. Its recovery screen is already usable.
		p.chatPresentedView = state.view
	}
	p.sendDesktopServers()
	p.window.Invalidate()
	if p.tab == "Chat" && p.chatPresentedView == p.chatView && !p.serverDialogOpen {
		p.chatView.Focus()
	}
	p.setDesktopNotificationFocused(p.desktopNotificationFocused())
	if id == localDesktopServer {
		p.sendSessionNotifications()
	}
	p.sendPendingNotification()
	return nil
}

// Each enabled server owns a page, including servers never selected this run.
// Loading one must not change the foreground page, selection or window focus.
func (p *panel) loadDesktopServerChat(id, address string) error {
	if p.devFrontend != nil && id == localDesktopServer {
		address = p.devFrontend.url + "/"
	}
	if p.serverChats == nil {
		p.serverChats = map[string]*desktopServerChat{}
	}
	state := p.serverChats[id]
	if state == nil {
		state = &desktopServerChat{status: "connecting", pageStatus: "connecting"}
		p.serverChats[id] = state
	}
	if state.view == nil {
		if !mygo.WebViewAvailable() {
			state.address, state.failed = address, true
			p.recordDesktopServerState(id, "error")
			return fmt.Errorf("Desktop chat requires a system WebView. Install WebView2 (Windows) or WebKitGTK (Linux), or use Open in Browser.")
		}
		options := chatWebViewOptions()
		server, _ := p.servers.find(id)
		state.session = p.desktopServerSession(server)
		state.sessionReady = p.sessionsEphemeral || state.session == mygo.DefaultSession()
		options.Page.Session = state.session
		tabs, _ := json.Marshal(p.desktopServerTabsFor(id))
		options.Page.PreloadScript += "\nwindow.spoolServers = " + string(tabs) + ";"
		view, err := chatwebview.New(p.window, options)
		if err != nil {
			state.address, state.failed = address, true
			p.recordDesktopServerState(id, "error")
			return err
		}
		state.view = view
		if id == p.selectedDesktopServer() {
			p.chatView = view
		}
		page := view.Page()
		p.trackDesktopTypographyPage(page)
		state.downloads = observeDesktopDownloads(page)
		// Keep microphone grants separate from MyGo's native bridge trust. Read
		// the chat and committed document at request time: cached views can be
		// reused after an address change, and not all navigations are vetoable.
		page.SetPermissionHandler(func(request mygo.PermissionRequest) bool {
			return !p.quitting && p.serverChats[id] == state &&
				chatMicrophoneAllowed(runtime.GOOS, state.address, state.committedAddress, request)
		})
		// Register guards before the first navigation. Never trust additional
		// origins or load external content into a privileged desktop window.
		page.OnWillNavigate(func(e *mygo.NavigateEvent) {
			if p.handleDesktopDownloadNavigation(id, state, page, e) {
				return
			}
			if chatReservedNavigation(state.address, e.URL, desktopServerHeartbeatPath) {
				e.PreventDefault()
				p.window.Update(func() {
					if !p.quitting && p.serverChats[id] == state {
						p.recordDesktopServerHeartbeat(id, time.Now())
					}
				})
				return
			}
			if failure, ok := desktopRenderErrorNavigation(state.address, e.URL); ok {
				e.PreventDefault()
				logDesktopRenderFailure("chat:"+id, failure)
				if failure.fatal {
					p.window.Update(func() {
						if p.quitting || p.serverChats[id] != state {
							return
						}
						state.renderFailed = true
						if p.chatView == view {
							p.chatPresentedView = view
							p.window.Invalidate()
							if p.tab == "Chat" && !p.serverDialogOpen {
								view.Focus()
							}
						}
					})
				}
				return
			}
			if paint, ok := desktopServerReadyNavigation(state.address, e.URL); ok {
				e.PreventDefault()
				p.window.Update(func() {
					if p.quitting || p.serverChats[id] != state {
						return
					}
					state.renderFailed = false
					// Acknowledge even an outgoing page so its notification retry
					// stops. Readiness hints can otherwise lose a navigation race
					// with the page's session/name/status notifications.
					_ = desktopServerReadyAck.EmitPage(view.Page(), paint)
					// Cached background pages still report their connection health.
					// Only presenting a page depends on the current selection token.
					p.recordDesktopServerConnection(id, paint.desktopServerConnection)
					if paint.Selection != p.desktopSelectionToken() {
						return
					}
					if p.chatView == view {
						p.chatPresentedView = view
						p.window.Invalidate()
						p.setDesktopNotificationFocused(p.desktopNotificationFocused())
						if p.tab == "Chat" && !p.serverDialogOpen {
							view.Focus()
						}
					}
				})
				return
			}
			if name, ok := desktopServerNameNavigation(state.address, e.URL); ok {
				e.PreventDefault()
				p.window.Update(func() {
					if p.serverChats[id] == state {
						p.recordDesktopServerName(id, name)
					}
				})
				return
			}
			if connection, ok := desktopServerStateNavigation(state.address, e.URL); ok {
				e.PreventDefault()
				p.window.Update(func() {
					if p.serverChats[id] != state {
						return
					}
					p.recordDesktopServerConnection(id, connection)
					_ = desktopServerStateAck.EmitPage(view.Page(), connection)
				})
				return
			}
			if chatReservedNavigation(state.address, e.URL, desktopFederationTargetsPath) {
				e.PreventDefault()
				p.window.Update(func() { p.refreshDesktopFederationTargets(id, state) })
				return
			}
			if request, reserved, ok := desktopFederationNavigation(state.address, e.URL); reserved {
				e.PreventDefault()
				if ok {
					p.window.Update(func() {
						acknowledgeDesktopServerNavigation(view.Page(), e.URL)
						if p.chatView == view && p.serverChats[id] == state {
							p.selectDesktopFederationTab(id, state, request)
						}
					})
				}
				return
			}
			// Keep the outgoing tab bar usable while its replacement renders.
			if selection, ok := desktopServerNavigation(state.address, e.URL); ok {
				e.PreventDefault()
				p.window.Update(func() {
					// Even a late retry from a retired page needs an acknowledgement;
					// it must stop without changing the foreground selection.
					acknowledgeDesktopServerNavigation(view.Page(), e.URL)
					if p.quitting || p.serverChats[id] != state || (p.chatView != view && p.chatPresentedView != view) {
						return
					}
					if selection.ID == "" {
						p.showServerDialog("")
					} else if err := p.selectDesktopServerTab(selection.ID, selection.ScrollLeft); err != nil {
						p.showServerDialog(selection.ID)
					}
				})
				return
			}
			viewHint, hasViewHint := desktopViewNavigation(state.address, e.URL)
			if hasViewHint || chatSessionChangedNavigation(state.address, e.URL) {
				e.PreventDefault()
				p.window.Update(func() {
					acknowledgeDesktopServerNavigation(view.Page(), e.URL)
					if p.quitting || p.serverChats[id] != state {
						return
					}
					sessionChanged := !hasViewHint || viewHint.sessionChanged
					if hasViewHint {
						if viewHint.revision != 0 {
							if viewHint.revision <= state.notificationViewRevision {
								return
							}
							state.notificationViewRevision = viewHint.revision
						}
						state.notificationChat = viewHint.chat
					}
					if sessionChanged {
						if id != localDesktopServer {
							// 重新读取 Cookie；只有经过验证的账号变化才清除已送达的通知。
							p.stopRemoteDesktopNotifications(state)
							p.startRemoteDesktopNotifications(id, state)
						}
						// A background page can switch accounts while a project window is open.
						p.checkDesktopMeetingLogin(id, state)
						closeDesktopProjectPlugins(state)
					}
					if id == localDesktopServer {
						if hasViewHint && p.chatView == view {
							p.notificationChat = viewHint.chat
							p.setDesktopNotificationFocused(p.desktopNotificationFocused())
						}
						if sessionChanged {
							p.refreshDesktopNotificationSession()
						}
					}
				})
				return
			}
			if p.handleDesktopMeetingNavigation(context.Background(), state.address, view.Page(), false, e) {
				return
			}
			if p.chatView != view {
				// Background pages still load their own document and accept dev
				// reloads, but cannot invoke foreground navigation actions.
				u, _ := url.Parse(e.URL)
				if !chatNavigationAllowed(state.address, e.URL) || strings.HasPrefix(u.Path, "/__desktop/") {
					e.PreventDefault()
				}
				return
			}
			if request, reserved, ok := desktopWebPanelNavigation(state.address, e.URL); reserved {
				e.PreventDefault()
				if ok {
					p.window.Update(func() {
						if p.serverChats[id] == state {
							p.updateDesktopWebPanel(state, request)
						}
					})
				}
				return
			}
			if width, ok := desktopSidebarWidthNavigation(state.address, e.URL); ok {
				e.PreventDefault()
				p.window.Update(func() {
					if p.chatView == view && !p.quitting {
						if err := p.recordDesktopSidebarWidth(width); err != nil {
							log.Printf("event=desktop_sidebar_width_failed error=%q", err)
						}
					}
				})
				return
			}
			if request, reserved, ok := screenshotNavigation(state.address, e.URL); reserved {
				e.PreventDefault()
				if ok && e.UserInitiated {
					p.window.Update(func() { p.takeScreenshot(view, request) })
				}
				return
			}
			if request, ok := projectPluginNavigation(state.address, e.URL); ok {
				e.PreventDefault()
				p.window.Update(func() { p.openProjectPlugin(id, state, request) })
				return
			}
			if chatReservedNavigation(state.address, e.URL, desktopRemoteDesktopPath) {
				e.PreventDefault()
				p.window.Update(func() { p.openRemoteDesktop(id, state) })
				return
			}
			if chatReservedNavigation(state.address, e.URL, desktopRemoteDesktopClosePath) {
				e.PreventDefault()
				p.window.Update(func() { closeDesktopRemoteDesktop(state) })
				return
			}
			if chatReservedNavigation(p.chatURL, e.URL, desktopServerConnectPath) {
				e.PreventDefault()
				p.window.Update(func() {
					if err := p.connectDesktopServer(); err != nil {
						p.showServerDialog(p.selectedDesktopServer())
					}
				})
				return
			}
			if target, ok := attachmentAccessNavigation(p.chatURL, e.URL); ok {
				e.PreventDefault()
				if e.UserInitiated && id == localDesktopServer {
					p.window.Update(func() { p.chooseAttachmentAccess(target) })
				}
				return
			}
			if chatSettingsNavigation(p.chatURL, e.URL) {
				e.PreventDefault()
				p.window.Update(func() {
					if id == localDesktopServer {
						p.showControlCenter()
					} else {
						p.showServerDialog(id)
					}
				})
				return
			}
			if chatNavigationAllowed(p.chatURL, e.URL) {
				return
			}
			e.PreventDefault()
			if e.UserInitiated {
				p.openChatLink(e.URL)
			}
		})
		page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
			p.openChatLink(req.URL)
			return nil
		})
		page.OnDidNavigate(func(address string) {
			if p.serverChats[id] == state {
				state.downloads.newDocument()
				_ = desktopDownloadScopeChanged.EmitPage(page, state.downloads.scope)
				state.notificationChat, state.notificationViewRevision = "", 0
				state.committedAddress = address
				closeDesktopWebPanel(state)
				state.renderFailed = false
				state.notificationForeground = false
			}
		})
		page.OnDidFinishLoad(func() {
			if p.serverChats[id] != state {
				return
			}
			_ = desktopDownloadScopeChanged.EmitPage(page, state.downloads.scope)
			p.sendWindowChrome(view)
			p.sendDesktopAppearance(view)
			p.sendUpdateAvailability(view)
			state.failed, state.loaded = false, true
			p.learnDesktopServerIdentity(id, state)
			p.refreshDesktopFederationTargets(id, state)
			p.sendDesktopServers()
			if p.chatView != view {
				return
			}
			p.chatFailed, p.chatLoaded = false, true
			p.setDesktopNotificationFocused(p.desktopNotificationFocused())
			if id == localDesktopServer {
				p.refreshDesktopNotificationSession()
			}
			p.sendSessionNotifications()
			p.sendPendingNotification()
			if p.tab == "Chat" && p.chatPresentedView == view && !p.serverDialogOpen {
				view.Focus()
			}
		})
		page.OnDidFailLoad(func(err *mygo.LoadError) {
			if download, ok := desktopDownloadLoadError(state.address, err); ok {
				state.downloads.finish(&mygo.Download{URL: download.URL, Err: fmt.Errorf("%s", download.Error)})
				return
			}
			if p.serverChats[id] != state {
				return
			}
			state.failed = true
			p.syncRemoteSessionForeground(p.desktopNotificationFocused())
			p.recordDesktopServerState(id, "error")
			if p.chatView == view {
				p.chatFailed = true
				p.chatError(err)
			}
		})
		page.OnRenderProcessGone(func(reason string) {
			state.downloads.newDocument()
			p.desktopChatRendererGone(id, state, reason)
		})
	}
	if state.address != address || state.failed {
		if state.address != address {
			if state.address != "" {
				p.stopRemoteDesktopNotifications(state)
				p.clearRemoteDesktopNotifications(state)
				p.invalidateDesktopMeetingLogin(id, state)
			}
			closeDesktopRemoteDesktop(state)
			closeDesktopProjectPlugins(state)
			closeDesktopWebPanel(state)
		}
		state.address, state.loaded, state.failed = address, false, false
		state.committedAddress = ""
		state.authenticated = false
		state.federationTargets = nil
		state.federationFingerprint = ""
		state.federationRevision++
		if id == p.selectedDesktopServer() {
			p.chatView, p.chatURL, p.chatFailed, p.chatLoaded = state.view, address, false, false
			p.setDesktopNotificationFocused(p.desktopNotificationFocused())
		}
		p.recordDesktopServerState(id, "connecting")
		if !state.sessionReady {
			p.prepareDesktopChatSession(id, state)
			return nil
		}
		p.startRemoteDesktopNotifications(id, state)
		if err := state.view.Page().LoadURL(address); err != nil {
			if p.chatView == state.view {
				p.chatFailed = true
			}
			state.failed = true
			p.recordDesktopServerState(id, "error")
			return err
		}
	}
	p.sendWindowChrome(state.view)
	p.sendDesktopAppearance(state.view)
	p.sendUpdateAvailability(state.view)
	p.sendDesktopServers()
	return nil
}

func (p *panel) chatContent(c *ui.Context) {
	if p.chatView != nil {
		if p.chatPresentedView != nil && p.chatPresentedView != p.chatView {
			// Both native views get a full frame. The outgoing page stays on top
			// until React has rendered the incoming shell and signalled ready.
			ui.Box(c).Fill().Children(func() {
				c.Key("incoming-chat")
				ui.WebView(c, p.chatView).Absolute().Top(0).Right(0).Bottom(0).Left(0)
				c.Key("presented-chat")
				ui.WebView(c, p.chatPresentedView).Absolute().Top(0).Right(0).Bottom(0).Left(0)
			})
			return
		}
		p.attachmentDropTarget(ui.WebView(c, p.chatView).Fill())
		return
	}
	ui.Column(c).Fill().Padding(28).Gap(16).Children(func() {
		ui.Text(c, p.tr("Chat")).Bold().FontSize(27)
		ui.Text(c, p.tr("Opening chat…")).Wrap()
		if ui.Button(c, p.tr("Settings")).Clicked() {
			p.showControlCenter()
		}
	})
}

func (p *panel) selectTab(tab string) {
	p.message = ""
	if p.tab == "Chat" && tab != "Chat" && p.screenshotCancel != nil {
		p.screenshotCancel()
	}
	if p.tab == "Service" && tab != p.tab {
		p.flushServiceSetting()
	}
	p.tab = tab
	if tab == "Appearance" {
		p.refreshStartupAsync()
	}
	p.setDesktopNotificationFocused(p.desktopNotificationFocused())
	if p.window != nil {
		if p.settingsView != nil {
			_ = settingsVisibility.EmitPage(p.settingsView.Page(), tab != "Chat")
		}
		if tab != "Chat" && p.settingsView != nil && !p.settingsFailed {
			_ = settingsSection.EmitPage(p.settingsView.Page(), tab)
		}
		p.updateWindowTitle()
		p.window.Invalidate()
	}
}

func (p *panel) showMainWindow() {
	if p.quitting || p.window == nil || p.window.IsDestroyed() {
		return
	}
	mygo.App.Dock.Show()
	activateMainWindow(p.window)
	p.restoreDesktopFocus()
}

func (p *panel) showControlCenter() {
	if p.quitting || p.window == nil {
		return
	}
	if p.tab == "Chat" {
		if p.selectedDesktopServer() == localDesktopServer {
			p.selectTab("Service")
		} else {
			p.showServerDialog(p.selectedDesktopServer())
			return
		}
	}
	p.showMainWindow()
}

func (p *panel) chatError(err error) {
	log.Printf("event=desktop_chat_failed error=%q", err)
	p.window.Update(func() {
		if p.selectedDesktopServer() == localDesktopServer {
			p.selectTab("Service")
		} else {
			p.showServerDialog(p.selectedDesktopServer())
			return
		}
		p.message = p.tr("Could not open desktop chat.") + " " + p.tr(err.Error())
		p.showControlCenter()
	})
}

func (p *panel) openChatLink(address string) {
	if !chatExternalLinkAllowed(address) {
		return
	}
	go func() {
		if err := mygo.Shell.OpenExternal(address); err != nil {
			p.chatError(err)
		}
	}()
}

func (p *panel) openBrowser() {
	address := p.service.WebURL()
	if server, ok := p.servers.find(p.selectedDesktopServer()); ok && server.ID != localDesktopServer {
		address = server.Address
		if p.serverGateway != nil && (server.Mode == "tailscale" || server.Mode == "relay") {
			address = p.serverGateway.url + desktopServerMount(server)
		}
	}
	go func() {
		if err := mygo.Shell.OpenExternal(address); err != nil {
			p.chatError(err)
		}
	}()
}

func chatMicrophoneAllowed(platform, address, committedAddress string, request mygo.PermissionRequest) bool {
	// WebKitGTK reports the top-level origin. Embedded previews must explicitly
	// deny microphone in their iframe policy; external native panels have no
	// microphone handler. Response policies add a restriction on other engines.
	if platform != "darwin" && platform != "windows" && platform != "linux" {
		return false
	}
	if len(request.Permissions) != 1 || request.Permissions[0] != mygo.PermissionMicrophone {
		return false
	}
	origin := chatPermissionOrigin(address)
	return origin != "" && origin == chatPermissionOrigin(committedAddress) && origin == chatPermissionOrigin(request.Origin)
}

// Compare browser origins (scheme, host and effective port) for microphone
// permissions only. Keep the existing navigation and bridge checks unchanged.
func chatPermissionOrigin(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.User != nil || u.Opaque != "" || u.Hostname() == "" {
		return ""
	}
	port := 0
	switch u.Scheme {
	case "http":
		port = 80
	case "https":
		port = 443
	default:
		return ""
	}
	if value := u.Port(); value != "" {
		port, err = strconv.Atoi(value)
		if err != nil || port < 1 || port > 65535 {
			return ""
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if strings.HasPrefix(u.Host, "[") {
		addr, err := netip.ParseAddr(host)
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return ""
		}
		host = addr.String()
	} else if strings.ContainsAny(host, ":%[]") {
		return ""
	}
	return u.Scheme + "://" + net.JoinHostPort(host, strconv.Itoa(port))
}

func chatNavigationAllowed(address, target string) bool {
	base, err := url.Parse(address)
	if err != nil || base.Host == "" || base.User != nil {
		return false
	}
	u, err := url.Parse(target)
	return err == nil && u.User == nil && u.Opaque == "" &&
		(u.Scheme == "http" || u.Scheme == "https") &&
		strings.EqualFold(u.Scheme, base.Scheme) && strings.EqualFold(u.Host, base.Host)
}

// This reserved same-origin link only changes native presentation. It is not
// an HTTP settings API and does not expose any administrative operations.
func chatSettingsNavigation(address, target string) bool {
	return chatReservedNavigation(address, target, desktopSettingsPath)
}

// A same-origin hint only: intercept it without loading another document or
// granting the chat access to native methods. Cookie validation stays native.
func chatSessionChangedNavigation(address, target string) bool {
	return chatReservedNavigation(address, target, desktopSessionChangedPath)
}

type desktopView struct {
	chat           string
	sessionChanged bool
	revision       uint64
}

// This hint only suppresses redundant presentation. It carries no account or
// credentials; notification authorization still uses the native cookie store.
func desktopViewNavigation(address, target string) (desktopView, bool) {
	if !chatNavigationAllowed(address, target) {
		return desktopView{}, false
	}
	u, _ := url.Parse(target)
	if u.Path != desktopViewPath || u.RawPath != "" || u.Fragment != "" {
		return desktopView{}, false
	}
	params, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(params["chat"]) != 1 {
		return desktopView{}, false
	}
	view := desktopView{chat: params.Get("chat")}
	if view.chat != "" && !chatmodel.ValidID(view.chat) {
		return desktopView{}, false
	}
	for key, values := range params {
		if len(values) != 1 {
			return desktopView{}, false
		}
		switch key {
		case "chat":
		case "session":
			if values[0] != "changed" {
				return desktopView{}, false
			}
			view.sessionChanged = true
		case "revision":
			revision, err := strconv.ParseUint(values[0], 10, 53)
			if err != nil || revision == 0 || values[0] != strconv.FormatUint(revision, 10) {
				return desktopView{}, false
			}
			view.revision = revision
		default:
			return desktopView{}, false
		}
	}
	return view, true
}

func chatReservedNavigation(address, target, path string) bool {
	if !chatNavigationAllowed(address, target) {
		return false
	}
	u, _ := url.Parse(target)
	return u.Path == path && u.RawPath == "" &&
		u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

func chatExternalLinkAllowed(address string) bool {
	u, err := url.Parse(address)
	return err == nil && u.Host != "" && u.User == nil && u.Opaque == "" &&
		(u.Scheme == "http" || u.Scheme == "https")
}
