package relay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// PushMessage contains an end-to-end encrypted notification. The gateway never
// receives the subscription key, account, chat, title, or message body.
type PushMessage struct {
	Token     string `json:"token,omitempty"`
	Route     string `json:"route,omitempty"`
	Payload   string `json:"payload,omitempty"`
	Probe     bool   `json:"probe,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
}

type pushConfigRequest struct {
	Package string `json:"config_package"`
}

const pushProjectHeader = "X-Spool-Push-Project"

type PushSender interface {
	Send(context.Context, PushMessage) error
	// Probe validates upstream authorization and the token without sending a notification.
	Probe(context.Context, string) error
}

type firebasePushSender interface {
	pushProject() string
	androidPushConfig(string) (AndroidPushConfig, int)
}

var (
	ErrPushTokenExpired         = errors.New("push token expired")
	errPushProjectMismatch      = errors.New("push project mismatch")
	errPushProjectUnavailable   = errors.New("push project unavailable")
	errPushRegistrationInactive = errors.New("push registration no longer active")
)

type PushError struct {
	Status int
	// RetryAfter is the server's suggested wait, or zero if not provided.
	RetryAfter time.Duration
}

func (e *PushError) Error() string {
	return "relay push request failed: HTTP " + strconv.Itoa(e.Status)
}

type pushUpstreamThrottle struct{ retryAfter time.Duration }

func (*pushUpstreamThrottle) Error() string { return "push upstream rate limited" }

func writePushRateLimit(w http.ResponseWriter, retryAfter time.Duration) {
	seconds := int64(retryAfter / time.Second)
	if retryAfter%time.Second != 0 {
		seconds++
	}
	w.Header().Set("Retry-After", strconv.FormatInt(max(1, seconds), 10))
	http.Error(w, "push rate limited", http.StatusTooManyRequests)
}

func ValidPushToken(token string) bool {
	if len(token) < 16 || len(token) > 4096 {
		return false
	}
	for _, ch := range token {
		if ch <= 32 || ch >= 127 {
			return false
		}
	}
	return true
}

func pushProof(stamp, nonce string, body []byte) []byte {
	hash := sha256.Sum256(body)
	return signedProof("spool-relay-push-v1", stamp, nonce, hex.EncodeToString(hash[:]))
}

// Push uses the registered host identity, never the admission token held by
// paired phones. A relay without push support returns an ordinary HTTP error.
func (h *Host) Push(ctx context.Context, message PushMessage) error {
	return h.push(ctx, message, http.StatusNoContent, nil)
}

// ProbeAndroidPush validates the token without delivery and returns the relay's
// Firebase project when the relay advertises it. A requested project must match.
func (h *Host) ProbeAndroidPush(ctx context.Context, token, projectID string) (string, error) {
	var project string
	err := h.push(ctx, PushMessage{Token: token, Probe: true, ProjectID: projectID}, http.StatusNoContent, func(r *http.Response) error {
		project = r.Header.Get(pushProjectHeader)
		switch {
		case project == "" && projectID == "": // A legacy relay did not advertise a project.
			return nil
		case !fcmProjectPattern.MatchString(project):
			return errors.New("relay did not identify its Firebase project")
		case projectID != "" && project != projectID:
			return &PushError{Status: http.StatusPreconditionFailed}
		default:
			return nil
		}
	})
	return project, err
}

func (h *Host) AndroidPushConfig(ctx context.Context, packageName string) (AndroidPushConfig, error) {
	var config AndroidPushConfig
	err := h.push(ctx, pushConfigRequest{Package: packageName}, http.StatusOK, func(r *http.Response) error {
		const limit = 4 << 10
		body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil || len(body) > limit || json.Unmarshal(body, &config) != nil || !config.valid() {
			return errors.New("invalid Firebase Android configuration from relay")
		}
		return nil
	})
	return config, err
}

func (h *Host) push(ctx context.Context, message any, wantStatus int, readResponse func(*http.Response) error) error {
	if err := h.ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(h.ctx, cancel)
	defer stop()
	body, err := json.Marshal(message)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(h.URL, "/")+"/v1/push", bytes.NewReader(body))
	if err != nil {
		return err
	}
	stamp, nonce := strconv.FormatInt(time.Now().Unix(), 10), randomID()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+h.RegistrationToken())
	req.Header.Set("X-Spool-Key", base64.RawURLEncoding.EncodeToString(h.Identity.PublicKey()))
	req.Header.Set("X-Spool-Time", stamp)
	req.Header.Set("X-Spool-Nonce", nonce)
	req.Header.Set("X-Spool-Signature", base64.RawURLEncoding.EncodeToString(ed25519.Sign(h.Identity.PrivateKey(), pushProof(stamp, nonce, body))))
	client := h.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	copyClient := *client
	copyClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := copyClient.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != wantStatus {
		io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return &PushError{Status: response.StatusCode, RetryAfter: parsePushRetryAfter(response.Header.Get("Retry-After"), time.Now())}
	}
	if readResponse != nil {
		return readResponse(response)
	}
	return nil
}

func parsePushRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if strings.IndexFunc(value, func(r rune) bool { return r < '0' || r > '9' }) == -1 {
		const maxSeconds = (1<<63 - 1) / uint64(time.Second)
		seconds, err := strconv.ParseUint(value, 10, 64)
		if err == nil && seconds <= maxSeconds {
			return time.Duration(seconds) * time.Second
		}
		return 0
	}
	if date, err := http.ParseTime(value); err == nil && date.After(now) {
		return date.Sub(now)
	}
	return 0
}

const (
	pushRateWindow   = time.Minute
	pushProofWindow  = time.Minute
	pushDeliveryTime = 10 * time.Second
	pushProbeTime    = 5 * time.Second
)

type pushLimits struct {
	perHost, concurrent, nonces int
}

var (
	pushSendLimits   = pushLimits{perHost: 120, concurrent: 16, nonces: 10000}
	pushProbeLimits  = pushLimits{perHost: 60, concurrent: 4, nonces: 1000}
	pushConfigLimits = pushLimits{perHost: 60, concurrent: 4, nonces: 1000}
)

// The budget and in-flight requests are guarded by Server.mu, so admission
// and cancellation are atomic with changes to the registration credential.
type pushGate struct {
	deliveries pushBudget
	probes     pushBudget
	configs    pushBudget
	inFlight   map[string]map[*pushRequest]struct{} // keyed by credential digest
}

type pushRequest struct {
	cancel context.CancelCauseFunc
}

type pushBudget struct {
	nonces map[string]time.Time // expiration of accepted proofs
	rates  map[string]pushRate
	active int
}

type pushRate struct {
	until time.Time
	count int
}

// Proofs bind the full message, so a replay can only enter its original
// budget. Keep probe state entirely separate from delivery capacity.
func (b *pushBudget) reserve(limits pushLimits, registration, nonce string, expires, now time.Time) (status int, wait time.Duration) {
	if b.nonces == nil {
		b.nonces = make(map[string]time.Time)
		b.rates = make(map[string]pushRate)
	}
	var earliest time.Time
	for n, until := range b.nonces {
		if !now.Before(until) {
			delete(b.nonces, n)
		} else if earliest.IsZero() || until.Before(earliest) {
			earliest = until
		}
	}
	if _, replay := b.nonces[nonce]; replay {
		return http.StatusConflict, 0
	}
	for id, rate := range b.rates {
		if !now.Before(rate.until) {
			delete(b.rates, id)
		}
	}
	rate := b.rates[registration]
	if rate.count >= limits.perHost {
		wait = rate.until.Sub(now)
	}
	if len(b.nonces) >= limits.nonces {
		wait = max(wait, earliest.Sub(now))
	}
	if b.active >= limits.concurrent {
		wait = max(wait, time.Second)
	}
	if wait > 0 {
		return http.StatusTooManyRequests, wait
	}
	if rate.until.IsZero() {
		rate.until = now.Add(pushRateWindow)
	}
	rate.count++
	b.rates[registration] = rate
	b.nonces[nonce] = expires
	b.active++
	return 0, 0
}

// Caller holds Server.mu. Only work admitted with this credential is retired;
// ordinary metadata updates and re-enrollment with a new token do not share it.
func (s *Server) cancelRegistrationPushLocked(tokenHash string) {
	for request := range s.push.inFlight[tokenHash] {
		request.cancel(errPushRegistrationInactive)
	}
	delete(s.push.inFlight, tokenHash)
}

func (s *Server) servePush(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.Header.Get("Origin") != "" || r.URL.RawQuery != "" {
		http.Error(w, "invalid push request", http.StatusBadRequest)
		return
	}
	key, _ := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Spool-Key"))
	stamp, nonce := r.Header.Get("X-Spool-Time"), r.Header.Get("X-Spool-Nonce")
	seconds, err := strconv.ParseInt(stamp, 10, 64)
	issuedAt := time.Unix(seconds, 0)
	if err != nil || time.Since(issuedAt).Abs() > pushProofWindow || len(key) != ed25519.PublicKeySize || !validToken(nonce) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	s.mu.Lock()
	record, authorized := s.registrationForRequestLocked(r)
	current := authorized && record.ServerID == ServerID(key) && !s.closed
	s.mu.Unlock()
	if !current {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(5 * time.Second))
	_ = controller.SetWriteDeadline(time.Now().Add(15 * time.Second))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 12<<10))
	signature, _ := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Spool-Signature"))
	if err != nil || !ed25519.Verify(key, pushProof(stamp, nonce, body), signature) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		http.Error(w, "invalid push message", http.StatusBadRequest)
		return
	}
	var message PushMessage
	var configPackage string
	budget, limits, timeout := &s.push.deliveries, pushSendLimits, pushDeliveryTime
	if pkg, isConfig := fields["config_package"]; isConfig {
		if len(fields) != 1 || json.Unmarshal(pkg, &configPackage) != nil || !ValidAndroidPackage(configPackage) {
			http.Error(w, "invalid Firebase configuration request", http.StatusBadRequest)
			return
		}
		budget, limits = &s.push.configs, pushConfigLimits
	} else {
		if json.Unmarshal(body, &message) != nil || !ValidPushToken(message.Token) ||
			(message.ProjectID != "" && !fcmProjectPattern.MatchString(message.ProjectID)) ||
			(!message.Probe && (len(message.Route) < 16 || len(message.Route) > 128 || len(message.Payload) < 32 || len(message.Payload) > 3500)) {
			http.Error(w, "invalid push message", http.StatusBadRequest)
			return
		}
		if message.Probe {
			budget, limits, timeout = &s.push.probes, pushProbeLimits, pushProbeTime
		}
	}
	s.mu.Lock()
	now, expires := time.Now(), issuedAt.Add(pushProofWindow)
	// Reading and verifying the body does not hold the registration lock.
	// Recheck the exact credential before reserving and binding its work.
	latest, active := s.registrationForRequestLocked(r)
	if s.closed || !active || latest.ID != record.ID || latest.ServerID != record.ServerID || latest.TokenHash != record.TokenHash || !now.Before(expires) {
		s.mu.Unlock()
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	sender := s.opts.PushSender
	if sender == nil {
		s.mu.Unlock()
		http.Error(w, "push unavailable", http.StatusServiceUnavailable)
		return
	}
	if status, wait := budget.reserve(limits, record.ID, nonce, expires, now); status != 0 {
		s.mu.Unlock()
		if status == http.StatusTooManyRequests {
			writePushRateLimit(w, wait)
		} else {
			http.Error(w, "replayed request", status)
		}
		return
	}
	credentialCtx, revoke := context.WithCancelCause(r.Context())
	request := &pushRequest{cancel: revoke}
	if s.push.inFlight == nil {
		s.push.inFlight = make(map[string]map[*pushRequest]struct{})
	}
	if s.push.inFlight[record.TokenHash] == nil {
		s.push.inFlight[record.TokenHash] = make(map[*pushRequest]struct{})
	}
	s.push.inFlight[record.TokenHash][request] = struct{}{}
	s.mu.Unlock()
	defer func() {
		revoke(nil)
		s.mu.Lock()
		requests := s.push.inFlight[record.TokenHash]
		delete(requests, request)
		if len(requests) == 0 {
			delete(s.push.inFlight, record.TokenHash)
		}
		budget.active--
		s.mu.Unlock()
	}()
	firebase, _ := sender.(firebasePushSender)
	fcm, _ := sender.(*fcmSender)
	if configPackage != "" {
		s.serveAndroidPushConfig(w, credentialCtx, firebase, configPackage)
		return
	}
	var project string
	if firebase != nil {
		project = firebase.pushProject()
	}
	ctx, cancel := context.WithTimeout(credentialCtx, timeout)
	defer cancel()
	if err = ctx.Err(); err == nil {
		switch {
		case message.ProjectID != "" && project == "":
			err = errPushProjectUnavailable
		case message.ProjectID != "" && message.ProjectID != project:
			err = errPushProjectMismatch
		case fcm != nil:
			if message.Probe {
				message = PushMessage{Token: message.Token, Route: "spool-readiness-check", Payload: "validate-only", Probe: true}
			}
			err = fcm.request(ctx, message, message.Probe, s)
		case message.Probe:
			err = sender.Probe(ctx, message.Token)
		default:
			err = sender.Send(ctx, message)
		}
	}
	var throttled *pushUpstreamThrottle
	switch {
	case errors.Is(context.Cause(credentialCtx), errPushRegistrationInactive):
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	case errors.Is(err, ErrPushTokenExpired):
		http.Error(w, "push token expired", http.StatusGone)
	case errors.Is(err, errPushProjectMismatch):
		http.Error(w, "Firebase project mismatch", http.StatusPreconditionFailed)
	case errors.Is(err, errPushProjectUnavailable):
		http.Error(w, "Firebase project unavailable", http.StatusServiceUnavailable)
	case errors.As(err, &throttled):
		writePushRateLimit(w, throttled.retryAfter)
	case err != nil || ctx.Err() != nil:
		http.Error(w, "push upstream unavailable", http.StatusBadGateway)
	default:
		if message.Probe && project != "" {
			w.Header().Set(pushProjectHeader, project)
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) serveAndroidPushConfig(w http.ResponseWriter, ctx context.Context, firebase firebasePushSender, pkg string) {
	var config AndroidPushConfig
	var status int
	if firebase != nil {
		config, status = firebase.androidPushConfig(pkg)
	}
	switch {
	case errors.Is(context.Cause(ctx), errPushRegistrationInactive):
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	case status == http.StatusNotFound:
		http.Error(w, "Firebase Android package is not configured", http.StatusNotFound)
	case status != http.StatusOK:
		http.Error(w, "Firebase Android configuration is unavailable", http.StatusServiceUnavailable)
	default:
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(config)
	}
}
