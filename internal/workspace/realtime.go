package workspace

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"

	"spool/internal/i18n"
	chatmodel "spool/internal/model"
)

type realtimeInput struct {
	Type         string   `json:"type"`
	CSRF         string   `json:"csrf,omitempty"`
	Visible      bool     `json:"visible"`
	Focused      bool     `json:"focused"`
	Chat         string   `json:"chat,omitempty"`
	ReadChat     string   `json:"read_chat,omitempty"`
	ReadEvent    string   `json:"read_event,omitempty"`
	ExplicitRead bool     `json:"explicit_read,omitempty"`
	RequestID    string   `json:"request_id,omitempty"`
	To           string   `json:"to,omitempty"`
	Text         string   `json:"text,omitempty"`
	Name         string   `json:"name,omitempty"`
	Members      []string `json:"members,omitempty"`
}

func (a *App) realtimeConnectSources(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if web, ok := r.Context().Value(webRequestKey{}).(webRequest); ok {
		if u, err := url.Parse(web.origin); err == nil {
			scheme = u.Scheme
		}
	}
	sources := "'self'"
	for _, origin := range []string{scheme + "://" + r.Host, a.publicURL()} {
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || strings.IndexFunc(u.Host, func(c rune) bool {
			return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune(".-:[]", c))
		}) >= 0 {
			continue
		}
		if u.Scheme == "http" {
			u.Scheme = "ws"
		} else if u.Scheme == "https" {
			u.Scheme = "wss"
		} else {
			continue
		}
		// WebKit does not consistently include ws(s) in CSP 'self'. Explicitly
		// allow only this page's host and the configured public proxy origin.
		sources += " " + u.Scheme + "://" + u.Host
	}
	return sources
}

func (a *App) realtimeStream(w http.ResponseWriter, r *http.Request, identity authIdentity) {
	if r.Header.Get("Origin") == "" || !a.sameOrigin(r) {
		apiError(w, http.StatusForbidden, "请求来源或 CSRF 校验失败")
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
	// The app's exact-origin check also supports PublicURL behind a proxy that
	// rewrites Host. Never replace it with permissive origin host patterns.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(32 * 1024)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	// Hijacked connections are not closed by http.Server.Close.
	go func() {
		select {
		case <-a.shutdown:
			cancel()
			conn.CloseNow()
		case <-ctx.Done():
			conn.CloseNow()
		}
	}()
	helloCtx, helloCancel := context.WithTimeout(ctx, 5*time.Second)
	var hello realtimeInput
	err = readRealtime(helloCtx, conn, &hello)
	helloCancel()
	if err != nil {
		return
	}
	if hello.Type != "hello" || len(hello.CSRF) != len(identity.CSRF) || subtle.ConstantTimeCompare([]byte(hello.CSRF), []byte(identity.CSRF)) != 1 {
		_ = conn.Close(websocket.StatusPolicyViolation, "invalid credentials")
		return
	}
	sub := a.store.changes.subscribe()
	defer sub.close()
	client := chatmodel.NewID()
	defer a.presence.Disconnect(identity.User.ID, client)
	a.presence.Touch(identity, client, hello.Visible)
	direct := a.directMessages.subscribe(identity.User.ID)
	defer a.directMessages.unsubscribe(direct)
	notifications := a.store.notifications.subscribe(identity.TokenHash, hello.ExplicitRead)
	defer notifications.Close()
	notifications.SetView(hello.Focused && hello.Visible, hello.Chat)
	messageTokens, messageRefill := 10.0, time.Now()
	last := make(map[string][]byte)
	var profileIDs string
	var profilesLoaded, profilesDirty bool
	send := func(kind string, value any) error {
		data, err := json.Marshal(value)
		if err != nil || bytes.Equal(last[kind], data) {
			return err
		}
		payload, err := json.Marshal(struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		}{kind, data})
		if err != nil {
			return err
		}
		writeCtx, done := context.WithTimeout(ctx, 5*time.Second)
		defer done()
		if err = conn.Write(writeCtx, websocket.MessageText, payload); err == nil {
			last[kind] = data
		}
		return err
	}
	syncState := func(changes changeKind) bool {
		// Revalidate before every snapshot, not just at connection time. This
		// prevents revoked sessions from receiving subsequent change events.
		current, err := a.identity(r)
		if err != nil {
			a.presence.Remove(identity.TokenHash)
			_ = conn.Close(websocket.StatusPolicyViolation, "session expired")
			return false
		}
		if changes&(changeRemoteDesktop|changeAuth) != 0 {
			if send("desktop", map[string]bool{"available": a.remoteDesktopAvailable(current)}) != nil {
				return false
			}
		}
		if changes&(changeADBBridge|changeAuth) != 0 {
			if send("adb_pairings", a.adbPairingSnapshot(current)) != nil {
				return false
			}
		}
		if changes&changeASR != 0 {
			if send("asr", a.asrCapability()) != nil {
				return false
			}
		}
		if changes&changeServer != 0 {
			settings, err := a.store.Settings()
			if err != nil || send("server", map[string]string{"server_name": settings.ServerName}) != nil {
				return false
			}
		}
		if changes&changeFederationTargets != 0 {
			targets, err := a.store.federationTargets(current)
			if err != nil || send("federation_targets", targets) != nil {
				return false
			}
		}
		var people []PresenceUser
		if changes&(changeNavigation|changeProfiles|changePresence) != 0 || profilesDirty {
			people = a.presence.List(a.store)
			ids := realtimeProfileIDs(people)
			// heartbeat 仍校验身份和在线状态，但相同成员不重复查询历史操作者。
			if !profilesLoaded || profilesDirty || changes&(changeNavigation|changeProfiles) != 0 || ids != profileIDs {
				profiles, err := a.store.userProfiles(current.User.ID, people)
				if err != nil || send("profiles", profiles) != nil {
					return false
				}
				profileIDs, profilesLoaded, profilesDirty = ids, true, false
			}
		}
		if changes&changeNavigation != 0 {
			navigation, err := a.store.UserNavigation(identity.User.ID)
			if err != nil || send("navigation", navigationForClient(r, navigation)) != nil {
				return false
			}
		}
		if changes&changeAgents != 0 {
			agents, err := a.store.Agents()
			if err != nil {
				return false
			}
			for i := range agents {
				if agents[i].Error != "" {
					agents[i].Error = i18n.Translate(w.Header().Get("Content-Language"), "Model discovery failed. The last successful list is retained. Contact your administrator.")
				}
			}
			if send("agents", agentsForClient(r, agents)) != nil {
				return false
			}
		}
		if changes&changePresence != 0 {
			presence := make([]struct {
				ID      string `json:"id"`
				State   string `json:"state"`
				Devices int    `json:"devices"`
			}, len(people))
			for i, person := range people {
				presence[i].ID, presence[i].State, presence[i].Devices = person.ID, person.State, person.Devices
			}
			return send("presence", presence) == nil
		}
		return true
	}
	syncGroups := func() bool {
		return syncState(changeAuth) && send("chat_groups", a.directMessages.groupsFor(identity.User.ID)) == nil
	}
	sendSessionNotification := func(event DesktopNotificationEvent) bool {
		if !syncState(changeAuth) {
			return false
		}
		if notifications.hasRead(event.id) || !event.authorized(identity.User.ID) {
			return true
		}
		return send("session_notification", struct {
			ID     string `json:"id"`
			Chat   string `json:"chat"`
			User   string `json:"user"`
			Kind   string `json:"kind"`
			SentAt int64  `json:"sent_at"`
		}{event.id, event.job.chatID, identity.User.ID, event.job.kind, event.job.queuedAt.UnixMilli()}) == nil
	}
	const initialChanges = changeNavigation | changeAgents | changePresence | changeRemoteDesktop | changeServer | changeFederationTargets | changeASR | changeADBBridge
	if !syncState(initialChanges) || !syncGroups() || send("ready", true) != nil {
		return
	}
	for _, event := range notifications.takeReplay(identity.User.ID) {
		if !sendSessionNotification(event) {
			return
		}
	}
	incoming := make(chan realtimeInput)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for {
			readCtx, done := context.WithTimeout(ctx, a.realtimeTimeout)
			var input realtimeInput
			err := readRealtime(readCtx, conn, &input)
			done()
			if err != nil {
				return
			}
			select {
			case incoming <- input:
			case <-ctx.Done():
				return
			}
		}
	}()
	// Wait for the reader before returning so shutdown never leaves a goroutine
	// accessing app state after the owning service closes its store.
	defer func() { cancel(); conn.CloseNow(); <-readDone }()
	ticker := time.NewTicker(a.realtimePing)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-readDone:
			return
		case <-direct.done:
			return
		case event := <-notifications.Events():
			if !sendSessionNotification(event) {
				return
			}
		case <-direct.groups:
			if !syncGroups() {
				return
			}
		case message := <-direct.messages:
			if !syncState(changeAuth) || send(message.eventType(), message) != nil {
				return
			}
		case <-sub.wake:
			changes := sub.take()
			// 真实授权通知必须刷新；heartbeat 的 changeAuth 仅用于身份校验。
			if changes&(changeAuth|changeNavigation|changeProfiles) != 0 {
				profilesDirty = true
			}
			if !syncState(changes) {
				return
			}
		case input := <-incoming:
			if input.Type != "pong" && input.Type != "visibility" && input.Type != "refresh" && input.Type != "view" && input.Type != "direct_message" && input.Type != "group_message" && input.Type != "group_create" && input.Type != "group_invite" {
				_ = conn.Close(websocket.StatusPolicyViolation, "invalid message")
				return
			}
			current, err := a.identity(r)
			if err != nil {
				a.presence.Remove(identity.TokenHash)
				_ = conn.Close(websocket.StatusPolicyViolation, "session expired")
				return
			}
			// Acknowledge an individual badge without changing the view. Desktop
			// tabs can come to the foreground without opening a conversation.
			if input.Type == "view" && (input.ReadChat != "" || input.ReadEvent != "") {
				// Ignore old chat-only receipts: the event they meant to dismiss
				// may no longer be the latest one in that conversation.
				if chatmodel.ValidID(input.ReadChat) && chatmodel.ValidID(input.ReadEvent) {
					notifications.markRead(input.ReadChat, input.ReadEvent)
				}
				continue
			}
			a.presence.Touch(current, client, input.Visible)
			notifications.SetView(input.Focused && input.Visible, input.Chat)
			if input.Type == "direct_message" || input.Type == "group_message" || input.Type == "group_create" || input.Type == "group_invite" {
				now := time.Now()
				messageTokens = min(10, messageTokens+now.Sub(messageRefill).Seconds()*5)
				messageRefill = now
				var message directMessage
				var group peopleChatGroup
				code := "rate_limited"
				if messageTokens >= 1 {
					messageTokens--
					if input.Type == "group_create" || input.Type == "group_invite" {
						group, code = a.changePeopleChatGroup(direct, input)
					} else {
						message, code = a.publishDirectMessage(direct, input)
					}
				}
				if code != "" {
					// Errors are per request, not deduplicated state snapshots.
					delete(last, "direct_message_error")
					if send("direct_message_error", directMessageError{input.RequestID, code}) != nil {
						return
					}
				} else if group.ID != "" {
					if !syncGroups() || send("group_result", struct {
						RequestID string          `json:"request_id"`
						Group     peopleChatGroup `json:"group"`
					}{input.RequestID, group}) != nil {
						return
					}
				} else if send(message.eventType(), message) != nil {
					return
				}
			}
			if input.Type == "refresh" && !syncState(initialChanges) {
				return
			}
		case <-ticker.C:
			if !syncState(changeAuth | changePresence) {
				return
			}
			// Application-level ping/pong also lets browsers detect a stalled
			// connection; the browser API hides protocol-level control frames.
			delete(last, "ping")
			if send("ping", true) != nil {
				return
			}
		}
	}
}

func realtimeProfileIDs(people []PresenceUser) string {
	ids := make([]string, len(people))
	for i, person := range people {
		ids[i] = person.ID
	}
	slices.Sort(ids)
	return strings.Join(slices.Compact(ids), "\x00")
}

func readRealtime(ctx context.Context, conn *websocket.Conn, input *realtimeInput) error {
	kind, data, err := conn.Read(ctx)
	if err != nil {
		return err
	}
	if kind != websocket.MessageText {
		return websocket.CloseError{Code: websocket.StatusUnsupportedData, Reason: "text messages required"}
	}
	return json.Unmarshal(data, input)
}
