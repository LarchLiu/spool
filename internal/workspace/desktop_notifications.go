package workspace

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	chatmodel "spool/internal/model"
)

// The native host resolves notifications with its HTTPOnly session cookie.
// Web session indicators use the same events through an authenticated socket;
// neither path trusts a renderer-provided user ID.
type DesktopNotification struct {
	Title  string `json:"title"`
	Body   string `json:"body"`
	URL    string `json:"url"`
	UserID string `json:"user"`
	ChatID string `json:"chat"`
	Kind   string `json:"kind"`
	SentAt int64  `json:"sent_at,omitempty"`
}

type DesktopNotificationEvent struct {
	app *App
	job pushJob
	id  string
}

type notificationHub struct {
	mu       sync.Mutex
	subs     map[*DesktopNotificationSubscription]struct{}
	retained []*retainedSessionNotification // publication order, oldest first
	pollWake chan struct{}                  // closed on the next retained publication
}

// Keep a bounded set of session events across socket gaps. The latest event
// visible to one account may not be the latest event visible to another.
// Read receipts belong to one event and one authenticated login.
type retainedSessionNotification struct {
	event DesktopNotificationEvent
	read  map[string]notificationReadSource
}

type notificationReadSource uint8

const (
	notificationReadView notificationReadSource = iota + 1
	notificationReadExplicit
)

const (
	sessionNotificationLifetime = 5 * time.Minute
	sessionNotificationLimit    = 128
	sessionNotificationPollWait = 20 * time.Second
)

type DesktopNotificationSubscription struct {
	hub          *notificationHub
	events       chan DesktopNotificationEvent
	ready        chan struct{}
	replay       []*retainedSessionNotification
	focused      bool
	chatID       string
	webToken     string
	explicitRead bool
	viewAt       time.Time
}

func (s *Service) SubscribeDesktopNotifications() *DesktopNotificationSubscription {
	return s.Store.notifications.subscribe("", false)
}

func (s *Service) DesktopNotificationAccount(token string) string {
	if token == "" || len(token) > 128 {
		return ""
	}
	identity, err := s.Store.authenticate(token)
	if err != nil {
		return ""
	}
	return identity.User.ID
}

func (h *notificationHub) subscribe(webToken string, explicitRead bool) *DesktopNotificationSubscription {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs == nil {
		h.subs = map[*DesktopNotificationSubscription]struct{}{}
	}
	s := &DesktopNotificationSubscription{hub: h, events: make(chan DesktopNotificationEvent, sessionNotificationLimit), ready: make(chan struct{}, 1), webToken: webToken, explicitRead: explicitRead}
	h.subs[s] = struct{}{}
	if webToken != "" {
		h.pruneSessions()
		for _, retained := range h.retained {
			if retained.read[webToken] == 0 {
				s.replay = append(s.replay, retained)
			}
		}
	}
	return s
}

func (s *DesktopNotificationSubscription) takeReplay(user string) []DesktopNotificationEvent {
	s.hub.mu.Lock()
	var pending []DesktopNotificationEvent
	for _, retained := range s.replay {
		if retained.read[s.webToken] == 0 {
			pending = append(pending, retained.event)
		}
	}
	s.replay = nil
	s.hub.mu.Unlock()

	// Coalesce after checking this recipient's access. For example, a newer
	// approval must not hide a completion from a read-only participant.
	seen := make(map[string]bool)
	var replay []DesktopNotificationEvent
	for i := len(pending) - 1; i >= 0; i-- {
		event := pending[i]
		if chat := event.job.chatID; !seen[chat] && event.authorized(user) {
			seen[chat] = true
			replay = append(replay, event)
		}
	}
	slices.Reverse(replay)
	return replay
}

func (s *DesktopNotificationSubscription) markRead(chatID, eventID string) {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	for i, retained := range s.hub.retained {
		if retained.event.id == eventID && retained.event.job.chatID == chatID {
			s.markThroughLocked(chatID, s.hub.retained[:i+1], notificationReadExplicit)
			return
		}
	}
}

func (s *DesktopNotificationSubscription) markThroughLocked(chatID string, events []*retainedSessionNotification, source notificationReadSource) {
	if chatID == "" || s.webToken == "" {
		return
	}
	for _, retained := range events {
		if retained.event.job.chatID == chatID {
			retained.markRead(s.webToken, source)
		}
	}
}

func (n *retainedSessionNotification) markRead(token string, source notificationReadSource) {
	if n == nil || token == "" {
		return
	}
	if n.read == nil {
		n.read = make(map[string]notificationReadSource)
	}
	n.read[token] = max(n.read[token], source)
}

func (s *DesktopNotificationSubscription) hasRead(eventID string) bool {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	for _, retained := range s.hub.retained {
		if retained.event.id == eventID {
			return retained.read[s.webToken] != 0
		}
	}
	return false
}

// Called under mu only on publication or subscription. Expired read receipts
// disappear with their event, and a busy server retains a bounded snapshot.
func (h *notificationHub) pruneSessions() {
	h.retained = slices.DeleteFunc(h.retained, func(retained *retainedSessionNotification) bool {
		return time.Since(retained.event.job.queuedAt) > sessionNotificationLifetime
	})
	if excess := len(h.retained) - sessionNotificationLimit; excess > 0 {
		h.retained = slices.Delete(h.retained, 0, excess)
	}
}

func (s *DesktopNotificationSubscription) Events() <-chan DesktopNotificationEvent { return s.events }

// Ready wakes the native host when events arrive. Wakes coalesce; the host must
// drain Events before waiting again. It closes with the subscription.
func (s *DesktopNotificationSubscription) Ready() <-chan struct{} { return s.ready }

// SetView suppresses the session being read in the foreground. Other sessions
// still notify, while message notifications retain their background-only policy.
// A client with explicit reads keeps events published while it was in the
// background, even when the same conversation is visible again.
func (s *DesktopNotificationSubscription) SetView(focused bool, chatID string) {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	if _, open := s.hub.subs[s]; !open {
		return
	}
	s.focused, s.chatID = focused, chatID
	s.viewAt = time.Now()
	if focused && !s.explicitRead {
		s.markThroughLocked(chatID, s.hub.retained, notificationReadView)
		var pending []DesktopNotificationEvent
		for {
			select {
			case event := <-s.events:
				if !s.suppresses(event.job) {
					pending = append(pending, event)
				}
			default:
				for _, event := range pending {
					s.events <- event
				}
				return
			}
		}
	}
}

func (s *DesktopNotificationSubscription) suppresses(job pushJob) bool {
	return s.focused && (job.isMessage() || job.chatID != "" && job.chatID == s.chatID)
}

func (s *DesktopNotificationSubscription) Close() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	if _, ok := s.hub.subs[s]; ok {
		delete(s.hub.subs, s)
		close(s.events)
		close(s.ready)
	}
}

// A focused view suppresses pushes for its browser auth session only. Other
// devices remain independent. Expire stale focus hints if a browser suspends
// without a blur event.
func (h *notificationHub) suppressesWebPush(token string, job pushJob) bool {
	if job.chatID == "" || job.isMessage() {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.subs {
		if sub.webToken == token && sub.focused && sub.chatID == job.chatID && time.Since(sub.viewAt) < 45*time.Second {
			return true
		}
	}
	return false
}

func (h *notificationHub) publish(a *App, job pushJob) {
	h.mu.Lock()
	defer h.mu.Unlock()
	event := DesktopNotificationEvent{app: a, job: job}
	var retained *retainedSessionNotification
	if job.chatID != "" && (job.kind == "completed" || job.kind == "failed" || job.kind == "approval" || job.kind == "work_recovery") {
		event.id = job.eventID
		if event.id == "" {
			event.id = chatmodel.NewID()
		}
		retained = &retainedSessionNotification{event: event}
		h.retained = append(h.retained, retained)
		h.pruneSessions()
		if h.pollWake != nil {
			close(h.pollWake)
			h.pollWake = nil
		}
	}
	if len(h.subs) == 0 {
		return
	}
	if job.isMessage() {
		enabled, err := a.store.DesktopNotificationsEnabled()
		if err != nil || !enabled {
			return
		}
	}
	for sub := range h.subs {
		if job.isMessage() && sub.webToken != "" {
			continue // Workspace sockets deliver messages through their own stream.
		}
		if sub.suppresses(job) {
			retained.markRead(sub.webToken, notificationReadView)
			continue
		}
		select {
		case sub.events <- event:
			select {
			case sub.ready <- struct{}{}:
			default:
			}
		default: // Best effort; never block message or task execution on native UI.
		}
	}
}

func (s *Store) DesktopNotificationsEnabled() (bool, error) {
	var value string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key='desktop:notifications'`).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return value == "true", err
}

func (s *Store) SaveDesktopNotificationsEnabled(enabled bool) error {
	value := "false"
	if enabled {
		value = "true"
	}
	_, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES('desktop:notifications',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, value)
	return err
}

func (event DesktopNotificationEvent) Resolve(token, language string) (DesktopNotification, bool) {
	a, job := event.app, event.job
	if a == nil || token == "" || len(token) > 128 {
		return DesktopNotification{}, false
	}
	if job.isMessage() {
		enabled, err := a.store.DesktopNotificationsEnabled()
		if err != nil || !enabled {
			return DesktopNotification{}, false
		}
	}
	identity, err := a.store.authenticate(token)
	if err != nil || !event.authorized(identity.User.ID) {
		return DesktopNotification{}, false
	}
	return event.notification(identity.User.ID, language), true
}

type sessionNotificationRef struct {
	ID   string `json:"id"`
	Chat string `json:"chat"`
	User string `json:"user"`
	Kind string `json:"kind"`
}

// 同时读取事件快照和唤醒信号，避免在读取与等待之间遗漏发布。
// 轮询不创建工作区在线状态或视图，也不更改已读回执。
func (h *notificationHub) pollSnapshot(token, after string) (events []DesktopNotificationEvent, latest string, replay bool, wake <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pruneSessions()
	start := slices.IndexFunc(h.retained, func(n *retainedSessionNotification) bool { return n.event.id == after }) + 1
	replay = start == 0
	latest = after
	for _, n := range h.retained[start:] {
		latest = n.event.id
		// 隐藏的渲染器可能在报告失焦前暂停，其旧焦点提示不得消费独立原生端的事件。
		if n.read[token] != notificationReadExplicit {
			events = append(events, n.event)
		}
	}
	if h.pollWake == nil {
		h.pollWake = make(chan struct{})
	}
	return events, latest, replay, h.pollWake
}

func (h *notificationHub) nativeUnreadEvent(token, id string) DesktopNotificationEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, n := range h.retained {
		if n.event.id == id && n.read[token] != notificationReadExplicit {
			return n.event
		}
	}
	return DesktopNotificationEvent{}
}

func (a *App) pollSessionNotifications(w http.ResponseWriter, r *http.Request, identity authIdentity, wait time.Duration) {
	after := r.URL.Query().Get("after")
	if after != "" && !chatmodel.ValidID(after) {
		apiError(w, http.StatusBadRequest, "Invalid notification cursor")
		return
	}
	a.turnMu.Lock()
	if a.closing {
		a.turnMu.Unlock()
		apiError(w, http.StatusServiceUnavailable, "agent service is stopping")
		return
	}
	a.streams.Add(1)
	a.turnMu.Unlock()
	defer a.streams.Done()

	changes := a.store.changes.subscribe()
	defer changes.close()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	h := &a.store.notifications
	respond := func(events []sessionNotificationRef) {
		select {
		case <-r.Context().Done():
			return
		case <-a.shutdown:
			apiError(w, http.StatusServiceUnavailable, "agent service is stopping")
			return
		default:
		}
		if !a.sessionNotificationLoginCurrent(w, r, identity) {
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Second))
		apiJSON(w, http.StatusOK, struct {
			Events []sessionNotificationRef `json:"events"`
		}{events})
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-a.shutdown:
			apiError(w, http.StatusServiceUnavailable, "agent service is stopping")
			return
		default:
		}

		pending, latest, replay, wake := h.pollSnapshot(identity.TokenHash, after)
		after = latest // Includes filtered events, but only authorized IDs leave the server.
		if replay {
			// 和 WebSocket 重放一致：每个会话只选当前用户能看到的最新未读事件。
			slices.Reverse(pending)
		}
		var seen map[string]bool
		if replay {
			seen = make(map[string]bool)
		}
		events := make([]sessionNotificationRef, 0, len(pending))
		for _, event := range pending {
			if r.Context().Err() != nil {
				return
			}
			chat := event.job.chatID
			if seen[chat] || !event.authorized(identity.User.ID) || h.nativeUnreadEvent(identity.TokenHash, event.id).app == nil {
				continue
			}
			events = append(events, sessionNotificationRef{event.id, chat, identity.User.ID, event.job.kind})
			if replay {
				seen[chat] = true
			}
		}
		if len(events) != 0 {
			if replay {
				slices.Reverse(events)
			}
			respond(events)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-a.shutdown:
			apiError(w, http.StatusServiceUnavailable, "agent service is stopping")
			return
		case <-timer.C:
			respond(events)
			return
		case <-wake:
		case <-changes.wake:
			if changes.take()&changeAuth != 0 && !a.sessionNotificationLoginCurrent(w, r, identity) {
				return
			}
		}
	}
}

func (a *App) sessionNotificationLoginCurrent(w http.ResponseWriter, r *http.Request, identity authIdentity) bool {
	current, err := a.identity(r)
	if err != nil || current.TokenHash != identity.TokenHash || current.User.ID != identity.User.ID {
		apiError(w, http.StatusUnauthorized, "请先登录")
		return false
	}
	return true
}

// 轮询端仅向详情接口传递事件 ID。详情内容与接收人由该线路的 HTTPOnly 登录态重新验证。
func (a *App) sessionNotification(w http.ResponseWriter, r *http.Request, identity authIdentity, eventID string) {
	var event DesktopNotificationEvent
	if chatmodel.ValidID(eventID) {
		event = a.store.notifications.nativeUnreadEvent(identity.TokenHash, eventID)
	}
	if !event.authorized(identity.User.ID) {
		apiError(w, http.StatusNotFound, "会话不存在")
		return
	}
	// 远端通知只需要 SQLite 中的标题，不读取供应商历史，避免该请求被卡住。
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	var storedTitle string
	err := a.store.db.QueryRowContext(ctx, `SELECT title FROM sessions WHERE id=?`, event.job.chatID).Scan(&storedTitle)
	if errors.Is(err, sql.ErrNoRows) {
		apiError(w, http.StatusNotFound, "会话不存在")
		return
	}
	if err != nil {
		apiError(w, http.StatusServiceUnavailable, "Could not load notification")
		return
	}
	if !a.sessionNotificationLoginCurrent(w, r, identity) {
		return
	}
	if a.store.notifications.nativeUnreadEvent(identity.TokenHash, eventID).app == nil || !event.authorized(identity.User.ID) {
		apiError(w, http.StatusNotFound, "会话不存在")
		return
	}
	title, body := a.pushNotificationTextWithTitle(w.Header().Get("Content-Language"), event.job, storedTitle)
	apiJSON(w, http.StatusOK, event.notificationWithText(identity.User.ID, title, body))
}

func (event DesktopNotificationEvent) notification(user, language string) DesktopNotification {
	title, body := event.app.pushNotificationText(language, event.job)
	return event.notificationWithText(user, title, body)
}

func (event DesktopNotificationEvent) notificationWithText(user, title, body string) DesktopNotification {
	job := event.job
	target := "/?" + url.Values{"chat": {job.chatID}}.Encode()
	if job.isMessage() {
		peer := job.messageFrom
		if job.kind == "group_message" {
			peer = job.messageTo
		}
		target = "/?" + url.Values{"inbox": {peer}, "recipient": {user}}.Encode()
	}
	note := DesktopNotification{Title: title, Body: body, URL: target, UserID: user, SentAt: job.queuedAt.UnixMilli()}
	if !job.isMessage() {
		note.ChatID, note.Kind = job.chatID, job.kind
	}
	return note
}

func (event DesktopNotificationEvent) authorized(user string) bool {
	a, job := event.app, event.job
	if a == nil || time.Since(job.queuedAt) > sessionNotificationLifetime || !a.pushJobCurrent(job) {
		return false
	}
	select {
	case <-a.shutdown:
		return false
	default:
	}
	return a.desktopNotificationRecipient(user, job)
}

func (a *App) desktopNotificationRecipient(user string, job pushJob) bool {
	if !a.canReceivePush(user, job) {
		return false
	}
	if job.isMessage() {
		var senderEnabled bool
		err := a.store.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM users WHERE id=? AND disabled=0)`, job.messageFrom).Scan(&senderEnabled)
		return err == nil && senderEnabled && slices.Contains(job.recipients, user)
	}
	var participant bool
	err := a.store.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sessions s WHERE s.id=? AND (s.user_id=? OR EXISTS(SELECT 1 FROM chat_collaborators WHERE session_id=s.id AND user_id=?) OR EXISTS(SELECT 1 FROM turn_actors WHERE session_id=s.id AND turn_id=? AND user_id=?)))`, job.chatID, user, user, job.turnID, user).Scan(&participant)
	return err == nil && participant
}
