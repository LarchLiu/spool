package workspace

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"time"

	chatmodel "spool/internal/model"
	"spool/relay"
)

const (
	androidPushEventLimit   = 128
	androidPushPendingLimit = 128 // Separate budgets for fresh attempts and retries.
	androidPushRouteLimit   = 16  // One stalled device cannot fill either backlog.
	androidPushFreshWorkers = 4
	androidPushRetryWorkers = 2
	androidPushAttempts     = 3
	androidPushTimeout      = 12 * time.Second
)

func migrateAndroidPushSchema(db *sql.DB) error {
	var exists bool
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('android_push_subscriptions') WHERE name='project_id')`).Scan(&exists); err != nil || exists {
		return err
	}
	// Legacy tokens have no recorded project until a new validate-only probe.
	_, err := db.Exec(`ALTER TABLE android_push_subscriptions ADD COLUMN project_id TEXT NOT NULL DEFAULT ''`)
	return err
}

// Separate workers keep an unavailable mobile gateway from delaying Web Push.
func (a *App) enqueueAndroidPush(job pushJob) {
	if a.androidPushHost.Load() == nil {
		return
	}
	var subscribed bool
	if a.store.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM android_push_subscriptions)`).Scan(&subscribed) != nil || !subscribed {
		return
	}
	p := &a.androidPush
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	if p.queue == nil {
		p.queue, p.done = make(chan pushJob, androidPushEventLimit), make(chan struct{})
		ctx, cancel := context.WithCancel(context.Background())
		p.cancel = cancel
		go func(queue <-chan pushJob, done chan<- struct{}) {
			defer close(done)
			a.dispatchAndroidPush(ctx, queue)
		}(p.queue, p.done)
	}
	select {
	case p.queue <- job:
	default:
		log.Print("event=android_push_queue_full")
	}
}

func (a *App) androidPushConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input struct {
		Package string `json:"package"`
	}
	if !decodeJSONLimit(w, r, &input, 1024) {
		return
	}
	if !relay.ValidAndroidPackage(input.Package) {
		apiError(w, http.StatusBadRequest, "Invalid Android package name")
		return
	}
	host := a.androidPushHost.Load()
	if host == nil {
		apiError(w, http.StatusServiceUnavailable, "Relay push is not configured")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	config, err := host.AndroidPushConfig(ctx, input.Package)
	if host != a.androidPushHost.Load() {
		apiError(w, http.StatusServiceUnavailable, "Active relay changed; retry Firebase configuration discovery")
		return
	}
	if err != nil {
		var failure *relay.PushError
		if errors.As(err, &failure) && failure.Status == http.StatusNotFound {
			apiError(w, http.StatusNotFound, "The active relay has no Firebase configuration for this Android package")
		} else {
			apiError(w, http.StatusServiceUnavailable, "Firebase configuration is unavailable on the active relay")
		}
		return
	}
	apiJSON(w, http.StatusOK, struct {
		relay.AndroidPushConfig
		ServerID string `json:"push_server_id,omitempty"`
	}{config, a.pushServerID()})
}

func (a *App) pushServerID() string {
	id, err := relay.ReadIdentity(filepath.Join(a.store.Root(), "relay"))
	if err != nil {
		return ""
	}
	return id.ID()
}

func (a *App) androidPushRoute(w http.ResponseWriter, r *http.Request, identity authIdentity, path string) {
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	switch path {
	case "/api/push/android/config":
		a.androidPushConfig(w, r)
		return
	case "/api/push/android/subscribe", "/api/push/android/unsubscribe":
	default:
		http.NotFound(w, r)
		return
	}
	var input struct {
		Route, Token, Key, Language string
		ProjectID                   string `json:"project_id"`
		ExpectedPushServerID        string `json:"expected_push_server_id"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if !chatmodel.ValidID(input.Route) {
		apiError(w, 400, "Invalid notification route")
		return
	}
	if input.ExpectedPushServerID != "" && input.ExpectedPushServerID != a.pushServerID() {
		apiError(w, http.StatusConflict, "Notification server identity changed")
		return
	}
	if path == "/api/push/android/unsubscribe" {
		_, err := a.store.db.Exec(`DELETE FROM android_push_subscriptions WHERE route=? AND user_id=?`, input.Route, identity.User.ID)
		if err != nil {
			apiError(w, 500, "Could not remove notification subscription")
			return
		}
		apiJSON(w, 200, map[string]bool{"subscribed": false})
		return
	}
	key, err := base64.RawURLEncoding.DecodeString(input.Key)
	if err != nil || len(key) != 32 || !relay.ValidPushToken(input.Token) || (input.ProjectID != "" && !relay.ValidFirebaseProject(input.ProjectID)) || (input.Language != "en" && input.Language != "zh-CN" && input.Language != "ja") {
		apiError(w, 400, "Invalid notification subscription")
		return
	}
	host := a.androidPushHost.Load()
	if host == nil {
		apiError(w, 503, "Relay push is not configured")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	projectID, err := host.ProbeAndroidPush(ctx, input.Token, input.ProjectID)
	if err != nil {
		var failure *relay.PushError
		if errors.As(err, &failure) {
			switch failure.Status {
			case http.StatusGone:
				apiError(w, http.StatusGone, "Notification token is no longer registered")
				return
			case http.StatusPreconditionFailed:
				apiError(w, http.StatusConflict, "Notification token or project does not match the active relay's Firebase project")
				return
			}
		}
		apiError(w, http.StatusServiceUnavailable, "Relay push is unavailable")
		return
	}
	a.store.mu.Lock()
	defer a.store.mu.Unlock()
	if host != a.androidPushHost.Load() {
		apiError(w, http.StatusServiceUnavailable, "Active relay changed; retry notification setup")
		return
	}
	var count int
	var owner string
	a.store.db.QueryRow(`SELECT user_id FROM android_push_subscriptions WHERE route=?`, input.Route).Scan(&owner)
	if owner != "" && owner != identity.User.ID {
		apiError(w, 409, "Notification route belongs to another account")
		return
	}
	if err := a.store.db.QueryRow(`SELECT count(*) FROM android_push_subscriptions WHERE user_id=? AND route<>?`, identity.User.ID, input.Route).Scan(&count); err != nil || count >= 20 {
		apiError(w, 409, "Too many notification devices")
		return
	}
	// A legacy relay may not identify its project. In that case a refresh
	// must not clear a known binding established by an upgraded relay.
	_, err = a.store.db.Exec(`INSERT INTO android_push_subscriptions(route,user_id,token_hash,fcm_token,secret,language,updated_at,project_id)
		VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(route) DO UPDATE SET user_id=excluded.user_id,token_hash=excluded.token_hash,
		fcm_token=excluded.fcm_token,secret=excluded.secret,language=excluded.language,updated_at=excluded.updated_at,
		project_id=COALESCE(NULLIF(excluded.project_id,''),android_push_subscriptions.project_id)`,
		input.Route, identity.User.ID, identity.TokenHash, input.Token, input.Key, input.Language, time.Now().UnixMilli(), projectID)
	if err != nil {
		apiError(w, 500, "Could not save notification subscription")
		return
	}
	apiJSON(w, 200, map[string]bool{"subscribed": true})
}

func encryptAndroidPush(route, secret string, value any) (string, error) {
	key, err := base64.RawURLEncoding.DecodeString(secret)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	plain, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(gcm.Seal(nonce, nonce, plain, []byte(route))), nil
}

type androidPushSubscription struct{ route, user, auth, token, secret, language, projectID string }

type androidPushDelivery struct {
	job     pushJob
	sub     androidPushSubscription
	host    *relay.Host
	attempt int
	readyAt time.Time
}

func (delivery androidPushDelivery) deadline() time.Time {
	return delivery.job.queuedAt.Add(sessionNotificationLifetime)
}

type androidPushLane struct {
	pending []androidPushDelivery
	active  map[string]bool
}

func (lane *androidPushLane) offer(delivery androidPushDelivery) bool {
	if len(lane.pending) >= androidPushPendingLimit {
		return false
	}
	count := 0
	for _, next := range lane.pending {
		if next.sub.route == delivery.sub.route {
			count++
		}
	}
	if count >= androidPushRouteLimit {
		return false
	}
	lane.pending = append(lane.pending, delivery)
	return true
}

// Only actual sends take worker slots. A separate, bounded retry lane keeps
// all first-attempt slots available even during a prolonged Relay failure.
func (a *App) dispatchAndroidPush(ctx context.Context, queue <-chan pushJob) {
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()
	timer := time.NewTimer(0)
	timer.Stop()
	defer timer.Stop()
	fresh := androidPushLane{active: make(map[string]bool)}
	retries := androidPushLane{active: make(map[string]bool)}
	type result struct {
		delivery androidPushDelivery
		delay    time.Duration
	}
	finished := make(chan result, androidPushFreshWorkers+androidPushRetryWorkers)
	for ctx.Err() == nil {
		select {
		case <-a.shutdown:
			return
		default:
		}
		now := time.Now()
		var wake time.Time
		start := func(lane *androidPushLane, limit int) {
			lane.pending = slices.DeleteFunc(lane.pending, func(delivery androidPushDelivery) bool {
				return !now.Before(delivery.deadline())
			})
			for i := 0; len(lane.active) < limit && i < len(lane.pending); {
				delivery := lane.pending[i]
				if lane.active[delivery.sub.route] {
					i++
					continue
				}
				if now.Before(delivery.readyAt) {
					if wake.IsZero() || delivery.readyAt.Before(wake) {
						wake = delivery.readyAt
					}
					i++
					continue
				}
				lane.pending = slices.Delete(lane.pending, i, i+1)
				lane.active[delivery.sub.route] = true
				workers.Go(func() {
					finished <- result{delivery, a.attemptAndroidPush(ctx, delivery)}
				})
			}
		}
		start(&fresh, androidPushFreshWorkers)
		start(&retries, androidPushRetryWorkers)
		if queue == nil && len(fresh.active)+len(retries.active)+len(fresh.pending)+len(retries.pending) == 0 {
			return
		}
		var ready <-chan time.Time
		if !wake.IsZero() {
			timer.Reset(time.Until(wake))
			ready = timer.C
		}
		select {
		case <-ctx.Done():
			return
		case <-a.shutdown:
			return
		case job, ok := <-queue:
			if !ok {
				queue = nil
				break
			}
			overflow := false
			a.androidPushFanout(ctx, job, func(delivery androidPushDelivery) bool {
				accepted := fresh.offer(delivery)
				overflow = overflow || !accepted
				// Stop on the first overflow after the whole lane fills.
				return accepted || len(fresh.pending) < androidPushPendingLimit
			})
			if overflow {
				log.Print("event=android_push_delivery_queue_full")
			}
		case res := <-finished:
			delivery := res.delivery
			lane := &fresh
			if delivery.attempt != 0 {
				lane = &retries
			}
			delete(lane.active, delivery.sub.route)
			if res.delay > 0 && delivery.attempt+1 < androidPushAttempts {
				delivery.attempt++
				delivery.readyAt = time.Now().Add(res.delay)
				if delivery.readyAt.Before(delivery.deadline()) && !retries.offer(delivery) {
					log.Print("event=android_push_retry_queue_full")
				}
			}
		case <-ready:
		}
		timer.Stop()
	}
}

func (a *App) androidPushFanout(ctx context.Context, job pushJob, offer func(androidPushDelivery) bool) {
	host := a.androidPushHost.Load()
	ctx, cancel := context.WithDeadline(ctx, job.queuedAt.Add(sessionNotificationLifetime))
	defer cancel()
	if host == nil || ctx.Err() != nil || !a.pushJobCurrent(job) {
		return
	}
	query := `SELECT p.route,p.user_id,p.token_hash,p.fcm_token,p.secret,p.language,p.project_id
		FROM android_push_subscriptions p JOIN auth_sessions s ON s.token_hash=p.token_hash AND s.user_id=p.user_id
		JOIN users u ON u.id=p.user_id WHERE s.expires_at>? AND u.disabled=0`
	args := []any{time.Now().UnixMilli()}
	if job.isMessage() {
		if len(job.recipients) == 0 {
			return
		}
		recipients, _ := json.Marshal(job.recipients)
		query += ` AND p.user_id IN (SELECT value FROM json_each(?))`
		args = append(args, string(recipients))
	} else {
		query += ` AND EXISTS(SELECT 1 FROM sessions s WHERE s.id=? AND (s.user_id=p.user_id
			OR EXISTS(SELECT 1 FROM chat_collaborators WHERE session_id=s.id AND user_id=p.user_id)
			OR EXISTS(SELECT 1 FROM turn_actors WHERE session_id=s.id AND turn_id=? AND user_id=p.user_id)))`
		args = append(args, job.chatID, job.turnID)
	}
	rows, err := a.store.db.QueryContext(ctx, query, args...)
	if err != nil {
		return
	}
	defer rows.Close()
	// Do not hold the single SQLite connection while checking access or sending.
	// The scheduler only adds bounded work here; workers run after rows close.
	for rows.Next() {
		var sub androidPushSubscription
		if rows.Scan(&sub.route, &sub.user, &sub.auth, &sub.token, &sub.secret, &sub.language, &sub.projectID) != nil {
			return
		}
		if !offer(androidPushDelivery{job: job, sub: sub, host: host}) {
			return
		}
	}
}

// Run one attempt, returning a retry delay only for a transient failure. FCM
// delivery is unordered: the original event ID and sent_at let Android dedupe
// and reject older state for a chat even if it arrives after a newer notice.
func (a *App) attemptAndroidPush(ctx context.Context, delivery androidPushDelivery) time.Duration {
	job, sub, host := delivery.job, delivery.sub, delivery.host
	ctx, cancel := context.WithDeadline(ctx, delivery.deadline())
	defer cancel()
	if ctx.Err() != nil || host != a.androidPushHost.Load() || !a.pushJobCurrent(job) {
		return 0
	}
	var storedTitle, peer, sender string
	if job.chatID != "" {
		a.store.db.QueryRowContext(ctx, `SELECT title FROM sessions WHERE id=?`, job.chatID).Scan(&storedTitle)
	}
	title, body := a.pushNotificationTextWithTitle(sub.language, job, storedTitle)
	if job.isMessage() {
		a.store.db.QueryRowContext(ctx, `SELECT nickname FROM users WHERE id=?`, job.messageFrom).Scan(&sender)
		sender = pushDisplayName(sender)
		peer = job.messageFrom
		if job.kind == "group_message" {
			peer = job.messageTo
		}
	}
	payload, err := encryptAndroidPush(sub.route, sub.secret, map[string]any{"id": job.eventID, "user": sub.user, "chat": job.chatID, "kind": job.kind, "title": title, "body": body, "peer": peer, "sender": sender, "sent_at": job.queuedAt.UnixMilli()})
	if err != nil {
		return 0
	}
	// Check the exact subscription and the same auth-session criteria as
	// authenticateHash, including revocation of federated sessions.
	now := time.Now()
	var updatedAt int64
	err = a.store.db.QueryRowContext(ctx, `SELECT p.updated_at FROM android_push_subscriptions p
		JOIN auth_sessions a ON a.token_hash=p.token_hash AND a.user_id=p.user_id JOIN users u ON u.id=a.user_id`+
		authSessionFederationJoins+` WHERE `+validAuthSessionSQL+` AND p.route=? AND p.user_id=? AND p.fcm_token=? AND p.secret=? AND p.language=? AND p.project_id=?`,
		sub.auth, now.UnixMilli(), now.Add(-federationOffline).UnixMilli(), sub.route, sub.user, sub.token, sub.secret, sub.language, sub.projectID).Scan(&updatedAt)
	if err != nil || ctx.Err() != nil || !a.desktopNotificationRecipient(sub.user, job) ||
		host != a.androidPushHost.Load() || !a.pushJobCurrent(job) || a.store.notifications.suppressesWebPush(sub.auth, job) ||
		ctx.Err() != nil || !time.Now().Before(delivery.deadline()) {
		return 0
	}
	attemptCtx, stop := context.WithTimeout(ctx, androidPushTimeout)
	err = host.Push(attemptCtx, relay.PushMessage{Token: sub.token, Route: sub.route, Payload: payload, ProjectID: sub.projectID})
	stop()
	if err == nil || ctx.Err() != nil || host != a.androidPushHost.Load() {
		return 0
	}
	var failure *relay.PushError
	if errors.As(err, &failure) {
		switch {
		case failure.Status == http.StatusGone:
			// A late 410 must not delete a registration changed during delivery.
			a.store.db.ExecContext(ctx, `DELETE FROM android_push_subscriptions WHERE route=? AND user_id=? AND token_hash=? AND fcm_token=? AND secret=? AND language=? AND project_id=? AND updated_at=?`,
				sub.route, sub.user, sub.auth, sub.token, sub.secret, sub.language, sub.projectID, updatedAt)
			return 0
		case failure.Status == http.StatusTooManyRequests:
			if failure.RetryAfter > 0 {
				return failure.RetryAfter
			}
		case failure.Status < 500:
			return 0
		}
	}
	return time.Duration(1<<delivery.attempt) * time.Second
}
