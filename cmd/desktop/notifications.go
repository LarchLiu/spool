package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/url"
	"slices"
	"strings"

	"github.com/egoist/mygo"

	chatmodel "spool/internal/model"
	"spool/internal/workspace"
)

type notificationTarget struct {
	URL  string `json:"url"`
	User string `json:"user"`
	// 本地通知留空；远端通知使用对应配置的精确线路挂载路径。
	Server string `json:"server,omitempty"`
}

var desktopNotificationOpen = mygo.NewEvent[notificationTarget]("spool:notification-open")

type sessionNotification struct {
	Chat   string `json:"chat"`
	User   string `json:"user"`
	Kind   string `json:"kind"`
	SentAt int64  `json:"sent_at,omitempty"`
}

var desktopSessionNotification = mygo.NewEvent[sessionNotification]("spool:session-notification")
var desktopSessionView = mygo.NewEvent[string]("spool:session-view")
var desktopSessionForeground = mygo.NewEvent[bool]("spool:session-foreground")

func notificationID(target notificationTarget) string {
	body, _ := json.Marshal(target)
	return "spool-native-" + base64.RawURLEncoding.EncodeToString(body)
}

func notificationTargetFromID(id string) (notificationTarget, bool) {
	var target notificationTarget
	if !strings.HasPrefix(id, "spool-native-") || len(id) > 1024 {
		return target, false
	}
	body, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(id, "spool-native-"))
	if err != nil || json.Unmarshal(body, &target) != nil || !chatmodel.ValidID(target.User) || !validNotificationServer(target.Server) {
		return notificationTarget{}, false
	}
	u, err := url.Parse(target.URL)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Path != "/" || u.RawPath != "" || u.Fragment != "" {
		return notificationTarget{}, false
	}
	params, err := url.ParseQuery(u.RawQuery)
	chat, inbox := params.Get("chat"), params.Get("inbox")
	valid := err == nil && len(params["chat"]) == 1 && len(params) == 1 && chatmodel.ValidID(chat)
	valid = valid || err == nil && len(params) == 2 && len(params["inbox"]) == 1 && len(params["recipient"]) == 1 && chatmodel.ValidID(inbox) && inbox != target.User && params.Get("recipient") == target.User
	return target, valid
}

func (p *panel) systemNotification(opts mygo.NotificationOptions) error {
	if p.notificationShow != nil {
		return p.notificationShow(opts)
	}
	return mygo.NewNotification(opts).Show()
}

const desktopNotificationLimit = 128

type desktopNotificationIDs []string

func (ids *desktopNotificationIDs) add(id string, remove func(string)) {
	if slices.Contains(*ids, id) {
		return
	}
	if len(*ids) == desktopNotificationLimit {
		remove((*ids)[0])
		copy(*ids, (*ids)[1:])
		*ids = (*ids)[:len(*ids)-1]
	}
	*ids = append(*ids, id)
}

func (ids *desktopNotificationIDs) clear(remove func(string)) {
	shown := *ids
	*ids = nil
	for _, id := range shown {
		remove(id)
	}
}

func (p *panel) clearSystemNotifications() {
	p.localNotificationIDs = nil
	for _, chat := range p.serverChats {
		chat.remoteNotifications.shown = nil
	}
	if p.notificationClear != nil {
		p.notificationClear()
		return
	}
	mygo.ClearNotifications()
}

func (p *panel) removeSystemNotification(id string) {
	if p.notificationRemove != nil {
		p.notificationRemove(id)
		return
	}
	mygo.NewNotification(mygo.NotificationOptions{ID: id}).Close()
}

func desktopSessionCookies(address string) ([]mygo.Cookie, error) {
	return mygo.Cookies.List(mygo.CookieFilter{URL: address, Name: "spool_session", Path: "/"})
}

func (p *panel) desktopSessionCookies(address string) ([]mygo.Cookie, error) {
	if p.notificationCookies != nil {
		return p.notificationCookies(address)
	}
	return desktopSessionCookies(address)
}

type desktopNotificationSession struct{ token, account string }

// pending and apply belong to the UI thread. Only the copied lookup runs on a
// worker: waiting for WebKit cookies on the UI thread pumps a nested native
// event loop, which can consume events from an ongoing window resize.
type desktopNotificationReader struct{ pending bool }

func (r *desktopNotificationReader) read(lookup func() desktopNotificationSession, dispatch func(func()), apply func(desktopNotificationSession)) bool {
	if r.pending {
		return false
	}
	r.pending = true
	go func() {
		session := lookup()
		dispatch(func() {
			r.pending = false
			apply(session)
		})
	}()
	return true
}

func lookupDesktopNotificationSession(address string, cookies func(string) ([]mygo.Cookie, error), account func(string) string) desktopNotificationSession {
	values, err := cookies(address)
	if err != nil || len(values) != 1 || !values[0].HTTPOnly {
		return desktopNotificationSession{}
	}
	token := values[0].Value
	user := account(token)
	if user == "" {
		return desktopNotificationSession{}
	}
	return desktopNotificationSession{token, user}
}

func (p *panel) desktopNotificationFocused() bool {
	if p.notificationFocused != nil {
		return p.notificationFocused()
	}
	return p.window != nil && p.window.IsFocused()
}

func (p *panel) setDesktopNotificationFocused(focused bool) {
	if p.notificationFocused != nil {
		focused = p.notificationFocused()
	}
	chat := p.viewedDesktopNotificationChat(focused)
	if p.notificationEvents != nil {
		p.notificationEvents.SetView(focused && p.selectedDesktopServer() == localDesktopServer, chat)
	}
	if !p.quitting && p.selectedDesktopServer() == localDesktopServer && p.chatView != nil && p.chatLoaded && !p.chatFailed {
		_ = desktopSessionView.EmitPage(p.chatView.Page(), chat)
	}
	p.syncRemoteSessionForeground(focused)
}

func (p *panel) syncRemoteSessionForeground(focused bool) {
	if p.quitting {
		return
	}
	for id, chat := range p.serverChats {
		if id == localDesktopServer || chat.view == nil || !chat.loaded {
			continue
		}
		foreground := focused && p.tab == "Chat" && !p.serverDialogOpen && !chat.failed && !chat.renderFailed &&
			id == p.selectedDesktopServer() && chat.view == p.chatPresentedView
		if foreground != chat.notificationForeground && desktopSessionForeground.EmitPage(chat.view.Page(), foreground) == nil {
			chat.notificationForeground = foreground
		}
	}
}

func (p *panel) viewedDesktopNotificationChat(focused bool) string {
	if focused && p.selectedDesktopServer() == localDesktopServer && p.tab == "Chat" && p.chatLoaded && !p.chatFailed {
		return p.notificationChat
	}
	return ""
}

func (p *panel) suppressDesktopNotification(note workspace.DesktopNotification) bool {
	if !p.desktopNotificationFocused() || p.selectedDesktopServer() != localDesktopServer {
		return false
	}
	return note.ChatID == "" || note.ChatID == p.viewedDesktopNotificationChat(true)
}

func showSystemTest(supported bool, opts mygo.NotificationOptions, show func(mygo.NotificationOptions) error) error {
	if !supported {
		return errors.New("System notifications are unavailable. On macOS, use the packaged desktop app.")
	}
	err := show(opts)
	if errors.Is(err, mygo.ErrNotificationsDenied) {
		return errors.New("System notifications are blocked. Allow Spool in your system notification settings.")
	}
	if err != nil {
		log.Print("event=desktop_notification_failed")
		return errors.New("Could not show system notification")
	}
	return nil
}

func (p *panel) testSystemNotification(ctx context.Context) error {
	type configuration struct {
		supported bool
		opts      mygo.NotificationOptions
		show      func(mygo.NotificationOptions) error
	}
	c, err := settingsUI(ctx, p, func() (configuration, error) {
		show := p.notificationShow
		if show == nil {
			show = func(opts mygo.NotificationOptions) error { return mygo.NewNotification(opts).Show() }
		}
		return configuration{p.notificationsSupported, mygo.NotificationOptions{ID: "spool-notification-test", Title: p.tr("Spool - Test notification"), Body: p.tr("System notifications are working on this desktop.")}, show}, nil
	})
	if err != nil {
		return err
	}
	return showSystemTest(c.supported, c.opts, c.show)
}

func (p *panel) watchDesktopNotifications(done <-chan struct{}) {
	ready, dispatch := p.notificationEvents.Ready(), p.window.Update
	go func() {
		for {
			select {
			case <-done:
				return
			case _, open := <-ready:
				if !open {
					return
				}
				dispatch(func() {
					// Focus may have discarded the event before UI dispatch.
					if len(p.notificationEvents.Events()) != 0 {
						p.processDesktopNotifications()
					}
				})
			}
		}
	}()
}

func (p *panel) refreshDesktopNotificationSession() {
	if p.quitting {
		return
	}
	p.resetDesktopNotificationSession()
	p.notificationRefresh = true
	p.processDesktopNotifications()
}

func (p *panel) resetDesktopNotificationSession() {
	// 使先前的 Cookie 查询和仍在等待系统显示的弹窗失效。
	p.notificationRevision++
	if p.service != nil {
		p.service.SetDesktopCodeModeSession("")
	}
	p.cancelDesktopTaskProjects()
	p.notificationSession = [32]byte{}
	p.localNotificationIDs.clear(p.removeSystemNotification)
}

func (p *panel) applyDesktopNotificationsPreference(enabled bool) {
	changed := p.notificationsEnabled != enabled
	p.notificationsEnabled = enabled
	p.refreshRemoteDesktopNotifications()
	if !enabled {
		p.clearSystemNotifications()
	}
	if changed {
		p.refreshDesktopNotificationSession()
	}
}

func (p *panel) invalidateDesktopNotificationSignOut(id string, chat *desktopServerChat) {
	chat.notificationSignedOut = true
	chat.notificationChat = ""
	p.stopRemoteDesktopNotifications(chat)
	p.clearDesktopNotificationAccount(id, chat)
}

// 原生凭据检查可以清理旧账号，同时保留订阅以检测同一线路的后续登录。
func (p *panel) clearDesktopNotificationAccount(id string, chat *desktopServerChat) {
	chat.federationRevision++
	chat.federationFingerprint = ""
	chat.federationTargets = nil
	if id == localDesktopServer {
		p.notificationChat = ""
		p.notificationRefresh = false
		p.sessionNotifications = nil
		p.taskProjectRefresh = nil
		p.resetDesktopNotificationSession()
		p.setDesktopNotificationFocused(p.desktopNotificationFocused())
	}
	p.clearRemoteDesktopNotifications(chat)
	for _, profile := range p.servers.Entries {
		if profile.FederationSource == id && profile.FederationTarget != "" {
			if dependent := p.serverChats[profile.ID]; dependent != nil {
				p.stopRemoteDesktopNotifications(dependent)
				p.clearRemoteDesktopNotifications(dependent)
			}
		}
	}
	p.discardPendingNotificationForServer(id)
}

func (p *panel) discardPendingNotificationForServer(id string) {
	pending := p.pendingNotification
	if pending == nil {
		return
	}
	if pending.Server == "" {
		if id == localDesktopServer {
			p.pendingNotification = nil
		}
		return
	}
	for _, server := range p.servers.Entries {
		if (server.ID == id || server.FederationSource == id) && desktopServerMount(server) == pending.Server {
			p.pendingNotification = nil
			return
		}
	}
}

func (p *panel) refreshDesktopTaskProject(project string) {
	if p.quitting || project == "" {
		return
	}
	if p.taskProjectRefresh == nil {
		p.taskProjectRefresh = make(map[string]struct{})
	}
	p.taskProjectRefresh[project] = struct{}{}
	p.processDesktopNotifications()
}

func (p *panel) cancelDesktopTaskProjects() {
	if p.taskProjectCancel != nil {
		p.taskProjectCancel()
		p.taskProjectCancel = nil
		p.taskProjectContext = nil
	}
}

func (p *panel) initializeDesktopTaskProjects(identity desktopNotificationSession, all bool, projects map[string]struct{}) {
	if identity.account == "" || p.serverNetworks == nil || (!all && len(projects) == 0) {
		return
	}
	if p.taskProjectContext == nil {
		p.taskProjectContext, p.taskProjectCancel = context.WithCancel(p.serverNetworks.ctx)
	}
	ctx := p.taskProjectContext
	p.serverNetworks.run(func(context.Context) {
		initialize := func(project string) {
			if err := p.service.InitializeDesktopTaskProjects(ctx, identity.token, project); err != nil && ctx.Err() == nil {
				log.Printf("event=desktop_task_config_init_failed error=%q", err)
			}
		}
		if all {
			initialize("")
			return
		}
		for project := range projects {
			if ctx.Err() != nil {
				return
			}
			initialize(project)
		}
	})
}

func (p *panel) processDesktopNotifications() {
	if p.quitting || p.notificationEvents == nil {
		return
	}
	if p.notificationReader.pending {
		return
	}
	refreshTaskProjects := p.notificationRefresh
	p.notificationRefresh = false
	p.setDesktopNotificationFocused(p.desktopNotificationFocused())
	address, err := p.service.LocalWebURL()
	if err == nil {
		cookies := p.notificationCookies
		if cookies == nil {
			cookies = desktopSessionCookies
		}
		account := p.service.DesktopNotificationAccount
		revision := p.notificationRevision
		p.notificationReader.read(func() desktopNotificationSession {
			return lookupDesktopNotificationSession(address, cookies, account)
		}, p.window.Update, func(identity desktopNotificationSession) {
			if p.quitting {
				return
			}
			if revision == p.notificationRevision {
				previousSession := p.notificationSession
				p.applyDesktopNotificationSession(identity)
				// 显示系统弹窗时可能同时处理 UI 事件，包括退出登录。
				if !p.quitting && revision == p.notificationRevision {
					projects := p.taskProjectRefresh
					p.taskProjectRefresh = nil
					p.initializeDesktopTaskProjects(identity, refreshTaskProjects || previousSession != p.notificationSession, projects)
				}
			}
			if p.notificationRefresh || len(p.taskProjectRefresh) != 0 || len(p.notificationEvents.Events()) != 0 {
				p.processDesktopNotifications()
			}
		})
		return
	}
	p.taskProjectRefresh = nil
	p.applyDesktopNotificationSession(desktopNotificationSession{})
	if len(p.notificationEvents.Events()) != 0 {
		p.processDesktopNotifications()
	}
}

func (p *panel) applyDesktopNotificationSession(identity desktopNotificationSession) {
	if p.quitting {
		return
	}
	token, account := identity.token, identity.account
	if p.service != nil {
		p.service.SetDesktopCodeModeSession(token)
	}
	var session [32]byte
	if account != "" {
		session = sha256.Sum256([]byte(token))
	}
	if session != p.notificationSession {
		p.cancelDesktopTaskProjects()
		p.sessionNotifications = nil
		p.localNotificationIDs.clear(p.removeSystemNotification)
		p.notificationSession = session
	}
	revision := p.notificationRevision
	for range 16 {
		if p.quitting || p.notificationRevision != revision || p.notificationSession != session {
			return
		}
		select {
		case event, open := <-p.notificationEvents.Events():
			if !open {
				return
			}
			if account == "" {
				continue
			}
			note, allowed := event.Resolve(token, mygo.App.Locale())
			if !allowed || p.suppressDesktopNotification(note) {
				continue
			}
			if note.ChatID != "" {
				p.sessionNotifications = append(p.sessionNotifications, sessionNotification{note.ChatID, note.UserID, note.Kind, note.SentAt})
				if len(p.sessionNotifications) > 128 {
					p.sessionNotifications = p.sessionNotifications[len(p.sessionNotifications)-128:]
				}
				p.sendSessionNotifications()
			}
			// Session indicators remain useful when OS notifications are disabled,
			// unsupported or denied. These preferences only control the OS popup.
			if !p.notificationsEnabled || !p.notificationsSupported {
				continue
			}
			id := notificationID(notificationTarget{URL: note.URL, User: note.UserID})
			if err := p.systemNotification(mygo.NotificationOptions{ID: id, Group: id, Title: note.Title, Body: note.Body}); err != nil {
				// 不记录账号名、登录 Cookie 或通知内容。
				log.Print("event=desktop_notification_failed")
			} else if p.notificationRevision != revision || p.notificationSession != session || !p.notificationsEnabled {
				if !slices.Contains(p.localNotificationIDs, id) {
					p.removeSystemNotification(id)
				}
			} else {
				p.localNotificationIDs.add(id, p.removeSystemNotification)
			}
		default:
			return
		}
	}
}

func (p *panel) sendSessionNotifications() {
	if p.quitting || p.selectedDesktopServer() != localDesktopServer || p.chatView == nil || !p.chatLoaded || p.chatFailed {
		return
	}
	for len(p.sessionNotifications) > 0 {
		if desktopSessionNotification.EmitPage(p.chatView.Page(), p.sessionNotifications[0]) != nil {
			return
		}
		p.sessionNotifications = p.sessionNotifications[1:]
	}
	p.sessionNotifications = nil
}

func (p *panel) openSystemNotification(id string) {
	target, valid := notificationTargetFromID(id)
	if !valid || p.quitting {
		return
	}
	if server, _ := p.notificationRoute(target); server.ID == "" {
		return
	}
	p.pendingNotification = &target
	p.resumePendingNotification()
}

func (p *panel) resumePendingTrustedNotification(source string) {
	if pending := p.pendingNotification; pending != nil && pending.Server != "" {
		for _, server := range p.servers.Entries {
			if server.FederationSource == source && server.FederationTarget != "" && desktopServerMount(server) == pending.Server {
				p.resumePendingNotification()
				return
			}
		}
	}
}

func (p *panel) resumePendingNotification() {
	if p.window == nil || p.quitting {
		return
	}
	if err := p.activatePendingNotification(func(server, alias string) error {
		if p.selectedDesktopServer() == server && p.federation.selectedTab == alias {
			p.openChat() // Also presents a hidden window and delivers to a loaded page.
			return nil
		}
		return p.selectDesktopServerEntry(server, nil, alias)
	}); err != nil {
		p.chatError(err)
	}
	if p.pendingNotification != nil {
		if _, ready := p.notificationRoute(*p.pendingNotification); !ready {
			p.showMainWindow()
		}
	}
}

func (p *panel) activatePendingNotification(open func(server, alias string) error) error {
	pending := p.pendingNotification
	if pending == nil {
		return nil
	}
	server, ready := p.notificationRoute(*pending)
	if server.ID == "" {
		p.pendingNotification = nil
		return nil
	}
	if p.serverDialogRequested || p.serverDialogOpen {
		p.hideServerDialog()
	}
	if !ready {
		return nil
	}
	alias := ""
	if server.FederationTarget != "" {
		alias = desktopFederationTabKey(server.FederationSource, server.FederationTarget)
	}
	err := open(server.ID, alias)
	if err != nil && p.pendingNotification == pending {
		p.pendingNotification = nil
	}
	return err
}

func (p *panel) sendPendingNotification() {
	pending := p.pendingNotification
	if pending == nil || p.quitting || p.chatView == nil || p.chatFailed || !p.chatLoaded || p.tab != "Chat" || p.serverDialogOpen || p.serverDialogRequested {
		return
	}
	server, ready := p.notificationRoute(*pending)
	if server.ID == "" {
		p.pendingNotification = nil
		return
	}
	if !ready || p.selectedDesktopServer() != server.ID {
		return
	}
	if desktopNotificationOpen.EmitPage(p.chatView.Page(), *pending) == nil && p.pendingNotification == pending {
		p.pendingNotification = nil
	}
}

func validNotificationServer(server string) bool {
	return server == "" || len(server) == 58 && strings.HasPrefix(server, "/web/") && strings.HasSuffix(server, "/") && validDesktopFederationID(server[5:57])
}

func (p *panel) notificationServer(target notificationTarget) (string, bool) {
	if server, ready := p.notificationRoute(target); ready {
		return server.ID, true
	}
	return "", false
}

// 来源账号未加载时可以识别已启用的互信线路，但必须等原生 Cookie 验证完成，
// 才能在启动时选中该线路或显示该线路的新通知。
func (p *panel) notificationRoute(target notificationTarget) (desktopServer, bool) {
	if target.Server == "" {
		return desktopServer{ID: localDesktopServer}, true
	}
	for _, server := range p.servers.Entries {
		if server.ID == localDesktopServer || !server.Enabled || desktopServerMount(server) != target.Server {
			continue
		}
		if server.FederationTarget == "" {
			return server, true
		}
		if profile, ok := p.servers.find(server.FederationSource); !ok || !profile.Enabled {
			break
		}
		source := p.serverChats[server.FederationSource]
		if source != nil {
			if source.notificationSignedOut || (!source.authenticated && source.pageStatus == "login") {
				break
			}
			if source.authenticated && !source.failed && source.federationFingerprint != "" {
				if source.federationFingerprint != server.FederationAccount {
					break
				}
				return server, true
			}
		}
		return server, false
	}
	return desktopServer{}, false
}
