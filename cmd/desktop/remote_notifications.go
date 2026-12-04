package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	chatmodel "spool/internal/model"
	"spool/internal/workspace"
)

const desktopRemoteNotificationsAPI = "/api/session-notifications"

// 原生订阅使用各线路的 HTTPOnly Cookie，而不是依赖后台 WebView 转发工作区事件。
// 这些状态仅由 UI 线程访问；订阅的长轮询、详情查询和退避在后台执行。
type desktopRemoteNotifications struct {
	revision    uint64
	cancel      context.CancelFunc
	fingerprint string
	seen        []string
	shown       desktopNotificationIDs
}

type desktopRemoteNotification struct {
	ID   string `json:"id"`
	User string `json:"user"`
	Chat string `json:"chat"`
	Kind string `json:"kind"`
}

func (event desktopRemoteNotification) valid() bool {
	return chatmodel.ValidID(event.ID) && chatmodel.ValidID(event.User) && chatmodel.ValidID(event.Chat) &&
		(event.Kind == "completed" || event.Kind == "failed" || event.Kind == "approval")
}

func (n *desktopRemoteNotifications) recordHandled(id string) {
	if len(n.seen) == desktopNotificationLimit {
		copy(n.seen, n.seen[1:])
		n.seen = n.seen[:len(n.seen)-1]
	}
	n.seen = append(n.seen, id)
}

func (p *panel) clearRemoteDesktopNotifications(chat *desktopServerChat) {
	chat.remoteNotifications.shown.clear(p.removeSystemNotification)
}

func (p *panel) stopRemoteDesktopNotifications(chat *desktopServerChat) {
	n := &chat.remoteNotifications
	if n.cancel != nil {
		n.cancel()
		n.cancel = nil
	}
	n.revision++
}

func (p *panel) refreshRemoteDesktopNotifications() {
	for id, chat := range p.serverChats {
		if id == localDesktopServer {
			continue
		}
		server, ok := p.servers.find(id)
		_, current := p.notificationServer(notificationTarget{Server: desktopServerMount(server)})
		if !ok || !current || !p.notificationsEnabled || !p.notificationsSupported {
			if chat.remoteNotifications.cancel != nil {
				p.stopRemoteDesktopNotifications(chat)
			}
			if !current {
				p.clearRemoteDesktopNotifications(chat)
			}
			continue
		}
		p.startRemoteDesktopNotifications(id, chat)
	}
}

func (p *panel) startRemoteDesktopNotifications(id string, chat *desktopServerChat) {
	n := &chat.remoteNotifications
	if p.quitting || !p.notificationsEnabled || !p.notificationsSupported || id == localDesktopServer ||
		p.serverChats[id] != chat || p.serverNetworks == nil || p.window == nil || !chat.sessionReady || chat.address == "" || n.cancel != nil {
		return
	}
	server, exists := p.servers.find(id)
	if !exists || !server.Enabled {
		return
	}
	if _, current := p.notificationServer(notificationTarget{Server: desktopServerMount(server)}); !current {
		return
	}
	site, store := p.desktopFederationSite(server, chat), p.desktopFederationCookies()
	ctx, cancel := context.WithCancel(p.serverNetworks.ctx)
	n.cancel = cancel
	revision := n.revision
	p.serverNetworks.run(func(context.Context) {
		defer cancel()
		// 后台等待 UI 确认，但退出或线路失效时不等待 UI，避免阻塞关闭。
		apply := func(fn func()) bool {
			done := make(chan bool, 1)
			p.window.Update(func() {
				current := ctx.Err() == nil && !p.quitting && n.revision == revision && p.serverChats[id] == chat
				if current {
					fn()
				}
				done <- current
			})
			select {
			case ok := <-done:
				return ok
			case <-ctx.Done():
				return false
			}
		}
		watchRemoteDesktopNotifications(ctx, site, store, mygo.App.Locale, func(fingerprint string, verified bool) bool {
			return apply(func() {
				if n.fingerprint != fingerprint {
					if n.fingerprint != "" && (fingerprint != "" || !chat.notificationSignedOut) {
						if fingerprint == "" {
							chat.notificationSignedOut = true
							chat.notificationChat = ""
						}
						p.clearDesktopNotificationAccount(id, chat)
					}
					n.fingerprint, n.seen = fingerprint, nil
				}
				if verified {
					chat.notificationSignedOut = false
					if chat.authenticated && chat.federationFingerprint != fingerprint {
						p.refreshDesktopFederationTargets(id, chat)
					}
				}
			})
		}, func(event desktopRemoteNotification) (skip, current bool) {
			current = apply(func() {
				skip = slices.Contains(n.seen, event.ID) || p.suppressesRemoteDesktopNotification(id, chat, event.Chat)
				if skip && !slices.Contains(n.seen, event.ID) {
					n.recordHandled(event.ID)
				}
			})
			return
		}, func(event desktopRemoteNotification, note workspace.DesktopNotification) bool {
			return apply(func() {
				if p.showRemoteDesktopNotification(id, chat, note) && n.revision == revision {
					n.recordHandled(event.ID)
				}
			})
		})
		p.window.Update(func() {
			if n.revision == revision {
				n.cancel = nil
			}
		})
	})
}

// 订阅端和详情端均使用固定的本机代理线路。HTTP 客户端不跟随重定向，
// 不会把线路 Cookie 发送到指定线路以外的地址。
func watchRemoteDesktopNotifications(ctx context.Context, site desktopFederationSite, store desktopFederationCookies, language func() string,
	account func(fingerprint string, verified bool) bool, skip func(desktopRemoteNotification) (skip, current bool), deliver func(desktopRemoteNotification, workspace.DesktopNotification) bool) {
	client := desktopFederationClient()
	defer client.CloseIdleConnections()
	var cursor, fingerprint, rejected, verified string
	var pollBackoff, detailBackoff time.Duration
	var cookieChecked bool
	for ctx.Err() == nil {
		cookies, err := site.sessions(store)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if !waitRemoteDesktopNotification(ctx, 3*time.Second) {
				return
			}
			continue
		}
		current := ""
		if len(cookies) == 1 {
			current = desktopFederationFingerprint(cookies)
		}
		if !cookieChecked || current != fingerprint {
			cookieChecked = true
			cursor, fingerprint, rejected, verified = "", current, "", ""
			pollBackoff, detailBackoff = 0, 0
			if !account(fingerprint, false) {
				return
			}
		}
		if current == "" || current == rejected {
			if !waitRemoteDesktopNotification(ctx, 3*time.Second) {
				return
			}
			continue
		}
		start := time.Now()
		events, status := pollRemoteDesktopNotifications(ctx, client, site, cookies, cursor)
		if status == http.StatusUnauthorized {
			cursor, rejected = "", fingerprint
			if !account("", false) {
				return
			}
			continue
		}
		if status != http.StatusOK {
			pollBackoff = min(30*time.Second, max(time.Second, pollBackoff*2))
			if !waitRemoteDesktopNotification(ctx, pollBackoff) {
				return
			}
			continue
		}
		pollBackoff = 0
		if verified != fingerprint {
			verified = fingerprint
			if !account(fingerprint, true) {
				return
			}
		}
		if len(events) == 0 && !waitRemoteDesktopNotification(ctx, time.Second-time.Since(start)) {
			return
		}
		for _, event := range events {
			ignore, ok := skip(event)
			if !ok {
				return
			}
			if !ignore {
				note, status := resolveRemoteDesktopNotification(ctx, client, site, store, cookies, event, language())
				if status == http.StatusUnauthorized {
					cursor, rejected = "", fingerprint
					if !account("", false) {
						return
					}
					break
				}
				if status == remoteNotificationLoginChanged {
					break // 先重新读取 Cookie；不推进旧账号的游标。
				}
				if retryRemoteNotificationStatus(status) {
					// 保留最后一个已处理事件的游标。连接不必重连，后续轮询会重放。
					detailBackoff = min(30*time.Second, max(time.Second, detailBackoff*2))
					if !waitRemoteDesktopNotification(ctx, detailBackoff) {
						return
					}
					break
				}
				if status == http.StatusOK && !deliver(event, note) {
					return
				}
			}
			detailBackoff = 0
			cursor = event.ID
		}
	}
}

func waitRemoteDesktopNotification(ctx context.Context, delay time.Duration) bool {
	if delay <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}

func pollRemoteDesktopNotifications(ctx context.Context, client *http.Client, site desktopFederationSite, cookies []mygo.Cookie, cursor string) ([]desktopRemoteNotification, int) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	path := desktopRemoteNotificationsAPI
	if cursor != "" {
		path += "?" + url.Values{"after": {cursor}}.Encode()
	}
	var batch struct {
		Events []desktopRemoteNotification `json:"events"`
	}
	status := remoteNotificationJSON(ctx, client, site, cookies, path, "", &batch)
	if status != http.StatusOK {
		return nil, status
	}
	if batch.Events == nil || len(batch.Events) > desktopNotificationLimit {
		return nil, 0
	}
	for _, event := range batch.Events {
		if !event.valid() {
			return nil, 0
		}
	}
	return batch.Events, status
}

const remoteNotificationLoginChanged = -1

func resolveRemoteDesktopNotification(ctx context.Context, client *http.Client, site desktopFederationSite, store desktopFederationCookies, cookies []mygo.Cookie, event desktopRemoteNotification, language string) (workspace.DesktopNotification, int) {
	var note workspace.DesktopNotification
	fingerprint := desktopFederationFingerprint(cookies)
	path := desktopRemoteNotificationsAPI + "/" + event.ID
	for _, delay := range []time.Duration{0, 250 * time.Millisecond, time.Second} {
		if !waitRemoteDesktopNotification(ctx, delay) {
			break
		}
		current, err := site.sessions(store)
		if ctx.Err() != nil {
			break
		}
		if err != nil || desktopFederationFingerprint(current) != fingerprint {
			return workspace.DesktopNotification{}, remoteNotificationLoginChanged
		}
		attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
		note = workspace.DesktopNotification{}
		status := remoteNotificationJSON(attempt, client, site, cookies, path, language, &note)
		cancel()
		if retryRemoteNotificationStatus(status) {
			continue
		}
		if status != http.StatusOK {
			return workspace.DesktopNotification{}, status
		}
		if note.UserID != event.User || note.ChatID != event.Chat || note.Kind != event.Kind {
			return workspace.DesktopNotification{}, http.StatusUnprocessableEntity
		}
		current, err = site.sessions(store)
		if err != nil || desktopFederationFingerprint(current) != fingerprint {
			return workspace.DesktopNotification{}, remoteNotificationLoginChanged
		}
		return note, status
	}
	return workspace.DesktopNotification{}, 0
}

func retryRemoteNotificationStatus(status int) bool {
	return status == 0 || status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= http.StatusInternalServerError
}

func remoteNotificationJSON(ctx context.Context, client *http.Client, site desktopFederationSite, cookies []mygo.Cookie, path, language string, value any) int {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(site.base, "/")+path, nil)
	if err != nil {
		return 0
	}
	if language != "" {
		req.Header.Set("X-UI-Language", language)
	}
	for _, cookie := range cookies {
		req.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
	}
	response, err := client.Do(req)
	if err != nil {
		return 0
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return response.StatusCode
	}
	const limit = 128 << 10
	body := &io.LimitedReader{R: response.Body, N: limit + 1}
	decoder := json.NewDecoder(body)
	if decoder.Decode(value) != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) || body.N == 0 {
		return 0
	}
	return http.StatusOK
}

func (p *panel) suppressesRemoteDesktopNotification(id string, chat *desktopServerChat, chatID string) bool {
	return (p.window == nil || p.window.IsVisible()) && p.desktopNotificationFocused() && p.selectedDesktopServer() == id &&
		p.tab == "Chat" && !p.serverDialogOpen && chat.loaded && !chat.failed && !chat.renderFailed &&
		chat.view == p.chatPresentedView && chat.notificationChat == chatID
}

func (p *panel) showRemoteDesktopNotification(id string, chat *desktopServerChat, note workspace.DesktopNotification) bool {
	server, exists := p.servers.find(id)
	if p.quitting || !exists || !server.Enabled || p.serverChats[id] != chat {
		return false
	}
	if !p.notificationsEnabled || !p.notificationsSupported || p.suppressesRemoteDesktopNotification(id, chat, note.ChatID) {
		return true
	}
	target := notificationTarget{URL: note.URL, User: note.UserID, Server: desktopServerMount(server)}
	if _, valid := p.notificationServer(target); !valid {
		return false
	}
	key := notificationID(target)
	if _, valid := notificationTargetFromID(key); !valid {
		return false
	}
	revision := chat.remoteNotifications.revision
	if err := p.systemNotification(mygo.NotificationOptions{ID: key, Group: key, Title: note.Title, Body: server.displayName() + " · " + note.Body}); err != nil {
		log.Print("event=desktop_notification_failed")
		return false
	}
	if chat.remoteNotifications.revision != revision || p.serverChats[id] != chat || !p.notificationsEnabled {
		p.removeSystemNotification(key)
		return false
	}
	chat.remoteNotifications.shown.add(key, p.removeSystemNotification)
	return true
}
