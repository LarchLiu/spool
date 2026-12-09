package relay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

type testPushSender struct {
	mu       sync.Mutex
	messages []PushMessage
	probes   []string
	send     func(context.Context, PushMessage) error
	probe    func(context.Context, string) error
}

func (p *testPushSender) Send(ctx context.Context, m PushMessage) error {
	p.mu.Lock()
	p.messages = append(p.messages, m)
	p.mu.Unlock()
	if p.send != nil {
		return p.send(ctx, m)
	}
	return nil
}

func (p *testPushSender) Probe(ctx context.Context, token string) error {
	p.mu.Lock()
	p.probes = append(p.probes, token)
	p.mu.Unlock()
	if p.probe != nil {
		return p.probe(ctx, token)
	}
	return nil
}

func pushTestMessage() PushMessage {
	return PushMessage{Token: strings.Repeat("t", 32), Route: randomID(), Payload: strings.Repeat("e", 64)}
}

func requirePushStatus(t *testing.T, got error, status int) *PushError {
	t.Helper()
	var pushErr *PushError
	if !errors.As(got, &pushErr) || pushErr.Status != status {
		t.Fatalf("got %v, want HTTP %d", got, status)
	}
	return pushErr
}
func pushTestHost(t *testing.T, sender PushSender) (*Server, *Host, Registration) {
	t.Helper()
	return pushTestHostWithLimit(t, sender, 0)
}

func pushTestHostWithLimit(t *testing.T, sender PushSender, perHost int) (*Server, *Host, Registration) {
	t.Helper()
	broker, err := NewServer(ServerOptions{AdminToken: testAdminToken, DataDir: t.TempDir(), PushSender: sender, AllowUnregisteredHosts: true, MaxConnectionsPerHost: perHost})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { broker.Close() })
	public := httptest.NewServer(broker)
	t.Cleanup(public.Close)
	record, token, err := broker.CreateRegistration("push test")
	if err != nil {
		t.Fatal(err)
	}
	id, _ := NewIdentity()
	if _, err = Register(t.Context(), public.URL, token, id, public.Client()); err != nil {
		t.Fatal(err)
	}
	host, err := NewHost(t.Context(), public.URL, token, id, public.Client())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.Close() })
	return broker, host, record
}
func signedPushRequest(t *testing.T, h *Host, m any, stamp string) *http.Request {
	t.Helper()
	body, _ := json.Marshal(m)
	nonce := randomID()
	r := httptest.NewRequest(http.MethodPost, "/v1/push", bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+h.RegistrationToken())
	r.Header.Set("X-Spool-Key", base64.RawURLEncoding.EncodeToString(h.Identity.PublicKey()))
	r.Header.Set("X-Spool-Time", stamp)
	r.Header.Set("X-Spool-Nonce", nonce)
	r.Header.Set("X-Spool-Signature", base64.RawURLEncoding.EncodeToString(ed25519.Sign(h.Identity.PrivateKey(), pushProof(stamp, nonce, body))))
	return r
}
func TestPushGatewayAuthenticatesHostRejectsReplayAndRevocation(t *testing.T) {
	sender := &testPushSender{}
	broker, h, record := pushTestHost(t, sender)
	message := pushTestMessage()
	if err := h.Push(t.Context(), PushMessage{Probe: true, Token: message.Token}); err != nil {
		t.Fatal(err)
	}
	if err := h.Push(t.Context(), message); err != nil {
		t.Fatal(err)
	}
	request := signedPushRequest(t, h, message, strconv.FormatInt(time.Now().Unix(), 10))
	body, _ := io.ReadAll(request.Body)
	request.Body = io.NopCloser(bytes.NewReader(body))
	run := func(r *http.Request, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		broker.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d: %s, want %d", w.Code, w.Body, want)
		}
	}
	run(request, 204)
	request.Body = io.NopCloser(bytes.NewReader(body))
	run(request, 409)
	stale := signedPushRequest(t, h, message, strconv.FormatInt(time.Now().Add(-2*time.Minute).Unix(), 10))
	run(stale, 401)
	forged := signedPushRequest(t, h, message, strconv.FormatInt(time.Now().Unix(), 10))
	forged.Body = io.NopCloser(strings.NewReader(`{"probe":true}`))
	run(forged, 401)
	foreign, _ := NewIdentity()
	impostor, _ := NewHost(t.Context(), h.URL, h.RegistrationToken(), foreign, h.HTTPClient)
	t.Cleanup(func() { impostor.Close() })
	var denied *PushError
	if err := impostor.Push(t.Context(), message); !errors.As(err, &denied) || denied.Status != 401 {
		t.Fatal("foreign identity accepted", err)
	}
	if err := broker.RevokeRegistration(record.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.Push(t.Context(), message); !errors.As(err, &denied) || denied.Status != 401 {
		t.Fatal("revoked host accepted", err)
	}
	sender.mu.Lock()
	defer sender.mu.Unlock()
	if len(sender.messages) != 2 || len(sender.probes) != 1 || sender.probes[0] != message.Token {
		t.Fatalf("got %d deliveries and %d probes", len(sender.messages), len(sender.probes))
	}
}

func TestPushGatewayAndroidConfig(t *testing.T) {
	const release = "com.cloudgeek.spool.android"
	const dev = release + ".dev"
	sender := newPushFCMTestSender(t, func(r *http.Request) (*http.Response, error) {
		t.Errorf("config discovery or a mismatched project reached Google: %s", r.URL)
		return nil, errors.New("unexpected upstream request")
	}, androidClientConfig)
	broker, h, record := pushTestHost(t, sender)
	for pkg, want := range map[string]AndroidPushConfig{
		release: {"1:1234:android:aabb", "release-key", "spool-example", "1234"},
		dev:     {"1:1234:android:ccdd", "dev-key", "spool-example", "1234"},
	} {
		got, err := h.AndroidPushConfig(t.Context(), pkg)
		if got != want || err != nil {
			t.Fatalf("config for %s = %+v, error %v, want %+v", pkg, got, err, want)
		}
	}
	requirePushStatus(t, configError(t, h, release+".unlisted"), http.StatusNotFound)
	_, legacy, _ := pushTestHost(t, &fcmSender{project: "spool-example"})
	requirePushStatus(t, configError(t, legacy, release), http.StatusServiceUnavailable)
	_, disabled, _ := pushTestHost(t, nil)
	requirePushStatus(t, configError(t, disabled, release), http.StatusServiceUnavailable)
	message := pushTestMessage()
	message.ProjectID = "other-project"
	requirePushStatus(t, h.Push(t.Context(), message), http.StatusPreconditionFailed)
	_, err := h.ProbeAndroidPush(t.Context(), message.Token, message.ProjectID)
	requirePushStatus(t, err, http.StatusPreconditionFailed)

	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	request := func(body any) *http.Request { return signedPushRequest(t, h, body, stamp) }
	run := func(r *http.Request, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		broker.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d: %s, want %d", w.Code, w.Body, want)
		}
		return w
	}
	configRequest := pushConfigRequest{Package: release}
	peer := request(configRequest)
	peer.Header.Set("Authorization", "Bearer "+h.AccessToken())
	run(peer, http.StatusUnauthorized)
	unsigned := request(configRequest)
	unsigned.Header.Del("X-Spool-Signature")
	run(unsigned, http.StatusUnauthorized)
	forged := request(configRequest)
	forged.Body = io.NopCloser(strings.NewReader(`{"config_package":"` + dev + `"}`))
	run(forged, http.StatusUnauthorized)
	run(request(map[string]any{"config_package": release, "probe": false}), http.StatusBadRequest)
	run(request(map[string]any{"config_package": nil, "token": message.Token, "probe": true}), http.StatusBadRequest)

	signed := request(configRequest)
	body, _ := io.ReadAll(signed.Body)
	signed.Body = io.NopCloser(bytes.NewReader(body))
	w := run(signed, http.StatusOK)
	var fields map[string]string
	if json.Unmarshal(w.Body.Bytes(), &fields) != nil || len(fields) != 4 || fields["application_id"] != "1:1234:android:aabb" || fields["api_key"] != "release-key" || fields["project_id"] != "spool-example" || fields["sender_id"] != "1234" {
		t.Fatalf("unexpected config response %s", w.Body)
	}
	signed.Body = io.NopCloser(bytes.NewReader(body))
	run(signed, http.StatusConflict)
	if err := broker.RevokeRegistration(record.ID); err != nil {
		t.Fatal(err)
	}
	requirePushStatus(t, configError(t, h, release), http.StatusUnauthorized)
}

func configError(t *testing.T, h *Host, pkg string) error {
	t.Helper()
	_, err := h.AndroidPushConfig(t.Context(), pkg)
	return err
}

func TestPushGatewayUnavailableAndExpiredToken(t *testing.T) {
	m := pushTestMessage()
	probe := PushMessage{Probe: true, Token: m.Token}
	_, disabled, _ := pushTestHost(t, nil)
	requirePushStatus(t, disabled.Push(t.Context(), probe), http.StatusServiceUnavailable)
	requirePushStatus(t, disabled.Push(t.Context(), PushMessage{Probe: true}), http.StatusBadRequest)

	sender := &testPushSender{
		send:  func(context.Context, PushMessage) error { return ErrPushTokenExpired },
		probe: func(context.Context, string) error { return ErrPushTokenExpired },
	}
	_, h, _ := pushTestHost(t, sender)
	requirePushStatus(t, h.Push(t.Context(), m), http.StatusGone)
	requirePushStatus(t, h.Push(t.Context(), probe), http.StatusGone)
}

func TestPushGatewayProbeBudgetDoesNotConsumeDeliveryBudget(t *testing.T) {
	_, h, _ := pushTestHost(t, &testPushSender{})
	m := pushTestMessage()
	probe := PushMessage{Probe: true, Token: m.Token}
	for range pushProbeLimits.perHost {
		if err := h.Push(t.Context(), probe); err != nil {
			t.Fatal(err)
		}
	}
	for _, policy := range []struct {
		message PushMessage
		limit   int
	}{{probe, 0}, {m, pushSendLimits.perHost}} {
		for range policy.limit {
			if err := h.Push(t.Context(), policy.message); err != nil {
				t.Fatal(err)
			}
		}
		err := requirePushStatus(t, h.Push(t.Context(), policy.message), http.StatusTooManyRequests)
		if err.RetryAfter < time.Second || err.RetryAfter > pushRateWindow || err.RetryAfter%time.Second != 0 {
			t.Fatal("invalid Retry-After", err.RetryAfter)
		}
	}
}

func TestPushGatewayConcurrentProbesDoNotOccupyDeliverySlots(t *testing.T) {
	started := make(chan struct{}, pushProbeLimits.concurrent)
	ctx, cancel := context.WithCancel(t.Context())
	var probes sync.WaitGroup
	defer func() { cancel(); probes.Wait() }()
	sender := &testPushSender{probe: func(ctx context.Context, _ string) error {
		started <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}}
	_, h, _ := pushTestHost(t, sender)
	m := pushTestMessage()
	probe := PushMessage{Probe: true, Token: m.Token}
	for range cap(started) {
		probes.Go(func() { _ = h.Push(ctx, probe) })
	}
	for range cap(started) {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("probe did not start")
		}
	}
	err := requirePushStatus(t, h.Push(t.Context(), probe), http.StatusTooManyRequests)
	if err.RetryAfter != time.Second {
		t.Fatal("invalid concurrency Retry-After", err.RetryAfter)
	}
	if err := h.Push(t.Context(), m); err != nil {
		t.Fatal(err)
	}
}

func TestPushRetryAfter(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for value, want := range map[string]time.Duration{
		"12": 12 * time.Second,
		now.Add(time.Minute).Format(http.TimeFormat):  time.Minute,
		now.Add(-time.Minute).Format(http.TimeFormat): 0,
		"-1": 0, "+1": 0, "1.5": 0, "18446744073709551615": 0, "": 0, "invalid": 0,
	} {
		if got := parsePushRetryAfter(value, now); got != want {
			t.Errorf("Retry-After %q: got %s, want %s", value, got, want)
		}
	}
}

type pausedPushBody struct {
	io.ReadCloser
	reading chan struct{}
	resume  chan struct{}
}

func (b *pausedPushBody) Read(p []byte) (int, error) {
	select {
	case <-b.reading:
	default:
		close(b.reading)
	}
	<-b.resume
	return b.ReadCloser.Read(p)
}

func TestPushGatewayRechecksCredentialAfterReadingSignedBody(t *testing.T) {
	broker, h, record := pushTestHost(t, &testPushSender{})
	request := signedPushRequest(t, h, pushTestMessage(), strconv.FormatInt(time.Now().Unix(), 10))
	body := &pausedPushBody{ReadCloser: request.Body, reading: make(chan struct{}), resume: make(chan struct{})}
	request.Body = body
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		broker.ServeHTTP(w, request)
	}()
	defer func() { close(body.resume); <-done }()
	select {
	case <-body.reading:
	case <-time.After(2 * time.Second):
		t.Fatal("push did not start reading the body")
	}
	if err := broker.RevokeRegistration(record.ID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("stale request got HTTP %d, want 401", w.Code)
		}
	})
}

func TestPushGatewayCancelsOnlyWorkAdmittedWithRetiredCredential(t *testing.T) {
	for _, action := range []string{"revoke", "purge", "unregister", "replace", "rotate", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			started := make(chan context.Context, 1)
			m := pushTestMessage()
			probe := PushMessage{Probe: true, Token: m.Token}
			sender := &testPushSender{
				send: func(ctx context.Context, msg PushMessage) error {
					if msg.Route != m.Route {
						return nil
					}
					started <- ctx
					<-ctx.Done()
					return ctx.Err()
				},
				probe: func(ctx context.Context, token string) error {
					if token != probe.Token {
						return nil
					}
					started <- ctx
					<-ctx.Done()
					return ctx.Err()
				},
			}
			broker, h, record := pushTestHost(t, sender)
			message := m
			if action == "unregister" {
				message = probe
			}
			done := make(chan error, 1)
			go func() { done <- h.Push(ctx, message) }()
			var active context.Context
			select {
			case active = <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("upstream request did not start")
			}
			// Metadata-only edits must not retire the credential or cancel sends.
			if err := broker.setWebBlocked(record.ID, true); err != nil || active.Err() != nil {
				t.Fatal("Web metadata edit affected an active push", err, active.Err())
			}
			var token string
			var err error
			switch action {
			case "revoke":
				err = broker.RevokeRegistration(record.ID)
			case "purge":
				_, err = broker.PurgeRegistrations([]string{record.ID})
				if err == nil {
					token, err = Register(ctx, h.URL, "", h.Identity, h.HTTPClient)
				}
			case "unregister":
				err = Unregister(ctx, h.URL, h.RegistrationToken(), h.Identity, h.HTTPClient)
			case "replace":
				_, token, err = broker.CreateRegistration("replacement")
				if err == nil {
					token, err = Register(ctx, h.URL, token, h.Identity, h.HTTPClient)
				}
			case "rotate":
				token, err = Register(ctx, h.URL, "", h.Identity, h.HTTPClient)
			case "shutdown":
				err = broker.Close()
			}
			if err != nil {
				t.Fatal(err)
			}
			if active.Err() != context.Canceled {
				t.Fatal("retired credential did not cancel upstream request", active.Err())
			}
			select {
			case err := <-done:
				requirePushStatus(t, err, http.StatusUnauthorized)
			case <-time.After(2 * time.Second):
				t.Fatal("canceled request did not exit")
			}
			if token != "" {
				current, err := NewHost(ctx, h.URL, token, h.Identity, h.HTTPClient)
				if err != nil {
					t.Fatal(err)
				}
				defer current.Close()
				if err := current.Push(ctx, pushTestMessage()); err != nil {
					t.Fatal("replacement credential was affected by previous cancellation", err)
				}
			}
		})
	}
}

type pushRoundTrip func(*http.Request) (*http.Response, error)

func (f pushRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestFCMDataEnvelopeAndInvalidToken(t *testing.T) {
	f := &fcmSender{project: "spool-example", lifetime: t.Context(), token: &oauth2.Token{AccessToken: "mock-access"}}
	f.client = &http.Client{Transport: pushRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://fcm.googleapis.com/v1/projects/spool-example/messages:send" {
			t.Fatal(r.URL)
		}
		var body struct {
			ValidateOnly bool `json:"validate_only"`
			Message      struct {
				Token   string
				Data    map[string]string
				Android map[string]string
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.ValidateOnly || body.Message.Token != "phone-token" || body.Message.Data["payload"] != "encrypted" || body.Message.Data["route"] != "opaque-route" || body.Message.Android["ttl"] != "300s" || body.Message.Android["priority"] != "HIGH" {
			t.Fatalf("bad envelope: %+v", body)
		}
		return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(`{"error":{"details":[{"errorCode":"UNREGISTERED"}]}}`)), Header: http.Header{}}, nil
	})}
	if err := f.Send(t.Context(), PushMessage{Token: "phone-token", Route: "opaque-route", Payload: "encrypted"}); !errors.Is(err, ErrPushTokenExpired) {
		t.Fatal(err)
	}
	if _, err := NewFCMSender(t.Context(), []byte(`{"project_id":"spool-example","private_key":"invalid"}`)); err == nil {
		t.Fatal("bad credentials accepted")
	}
}

const androidClientConfig = `{
  "project_info":{"project_id":"spool-example","project_number":"1234"},
  "private_key":"must-not-expose",
  "client":[
    {"client_info":{"mobilesdk_app_id":"1:1234:android:aabb","android_client_info":{"package_name":"com.cloudgeek.spool.android"}},"api_key":[{"current_key":"release-key"}]},
    {"client_info":{"mobilesdk_app_id":"1:1234:android:ccdd","android_client_info":{"package_name":"com.cloudgeek.spool.android.dev"}},"api_key":[{"current_key":"dev-key"}]}
  ]
}`

func TestFCMAndroidClientConfigRejectsIncompatibleEntries(t *testing.T) {
	for _, tc := range []struct{ name, data, project string }{
		{"wrong project", androidClientConfig, "other-project"},
		{"wrong app sender", strings.Replace(androidClientConfig, "1:1234:android:aabb", "1:5678:android:aabb", 1), "spool-example"},
		{"duplicate package", strings.Replace(androidClientConfig, ".android.dev", ".android", 1), "spool-example"},
		{"missing API key", strings.Replace(androidClientConfig, "release-key", "", 1), "spool-example"},
		{"malformed JSON", "{", "spool-example"},
		{"no Android clients", `{"project_info":{"project_id":"spool-example","project_number":"1234"}}`, "spool-example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if cfg, err := parseFCMClientConfigs([]byte(tc.data), tc.project); err == nil || cfg != nil {
				t.Fatalf("invalid configuration accepted: %+v, %v", cfg, err)
			}
		})
	}
}

func newPushFCMTestSender(t *testing.T, transport pushRoundTrip, clientConfig ...string) *fcmSender {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	credentials, err := json.Marshal(map[string]string{
		"type":         "service_account",
		"client_email": "spool@example.invalid",
		"project_id":   "spool-example",
		"private_key":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
	})
	if err != nil {
		t.Fatal(err)
	}
	var sender PushSender
	if len(clientConfig) != 0 {
		sender, err = NewFCMSenderWithClientConfig(t.Context(), credentials, []byte(clientConfig[0]))
	} else {
		sender, err = NewFCMSender(t.Context(), credentials)
	}
	if err != nil {
		t.Fatal(err)
	}
	f := sender.(*fcmSender)
	f.client.Transport = transport
	return f
}

func TestPushGatewayFCMProbeDoesNotReportReadyUntilUpstreamAccepts(t *testing.T) {
	for _, tc := range []struct {
		name       string
		oauthCode  int
		fcmCode    int
		response   string
		wantStatus int
	}{
		{"revoked signing key", http.StatusBadRequest, 0, `{"error":"invalid_grant"}`, http.StatusBadGateway},
		{"no FCM permission", http.StatusOK, http.StatusForbidden, `{"error":{"status":"PERMISSION_DENIED"}}`, http.StatusBadGateway},
		{"wrong FCM project", http.StatusOK, http.StatusForbidden, `{"error":{"details":[{"errorCode":"SENDER_ID_MISMATCH"}]}}`, http.StatusPreconditionFailed},
		{"expired token", http.StatusOK, http.StatusNotFound, `{"error":{"details":[{"errorCode":"UNREGISTERED"}]}}`, http.StatusGone},
		{"ready", http.StatusOK, http.StatusOK, `{}`, http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := pushTestMessage()
			f := newPushFCMTestSender(t, func(r *http.Request) (*http.Response, error) {
				status, body := tc.fcmCode, tc.response
				switch r.URL.String() {
				case "https://oauth2.googleapis.com/token":
					status = tc.oauthCode
					if status == http.StatusOK {
						body = `{"access_token":"mock-access","token_type":"Bearer","expires_in":3600}`
					}
				case "https://fcm.googleapis.com/v1/projects/spool-example/messages:send":
					var envelope struct {
						ValidateOnly bool `json:"validate_only"`
						Message      struct {
							Token string `json:"token"`
						} `json:"message"`
					}
					if err := json.NewDecoder(r.Body).Decode(&envelope); err != nil || status == 0 || !envelope.ValidateOnly || envelope.Message.Token != m.Token || r.Header.Get("Authorization") != "Bearer mock-access" {
						t.Errorf("unexpected FCM validation request: %+v (%v)", envelope, err)
						return nil, errors.New("bad FCM request")
					}
				default:
					t.Error("unexpected URL", r.URL)
					return nil, errors.New("unexpected URL")
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
			})
			_, h, _ := pushTestHost(t, f)
			project, err := h.ProbeAndroidPush(t.Context(), m.Token, "")
			if tc.wantStatus == http.StatusNoContent {
				if err != nil || project != "spool-example" {
					t.Fatalf("probe did not identify the validated project: %q, %v", project, err)
				}
			} else {
				requirePushStatus(t, err, tc.wantStatus)
			}
		})
	}
}

func TestPushGatewayPreservesFCMThrottle(t *testing.T) {
	for _, tc := range []struct {
		header string
		wait   time.Duration
	}{{"75", 75 * time.Second}, {"", time.Minute}} {
		t.Run("RetryAfter="+tc.header, func(t *testing.T) {
			f := &fcmSender{project: "spool-example", lifetime: t.Context(), token: &oauth2.Token{AccessToken: "mock-access"}}
			f.client = &http.Client{Transport: pushRoundTrip(func(r *http.Request) (*http.Response, error) {
				header := http.Header{}
				header.Set("Retry-After", tc.header)
				return &http.Response{StatusCode: http.StatusTooManyRequests, Header: header, Body: http.NoBody}, nil
			})}
			_, h, _ := pushTestHost(t, f)
			m := pushTestMessage()
			for _, message := range []PushMessage{m, {Probe: true, Token: m.Token}} {
				err := requirePushStatus(t, h.Push(t.Context(), message), http.StatusTooManyRequests)
				if err.RetryAfter != tc.wait {
					t.Fatalf("got Retry-After %s, want %s", err.RetryAfter, tc.wait)
				}
			}
		})
	}
}

func TestPushGatewayCancelsFCMOAuthRefresh(t *testing.T) {
	refresh := make(chan context.Context, 1)
	f := newPushFCMTestSender(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "oauth2.googleapis.com" {
			t.Error("unexpected FCM request before authentication")
			return nil, errors.New("unexpected URL")
		}
		refresh <- r.Context()
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	broker, h, record := pushTestHost(t, f)
	done := make(chan error, 1)
	go func() { done <- h.Push(t.Context(), pushTestMessage()) }()
	var authCtx context.Context
	select {
	case authCtx = <-refresh:
	case <-time.After(2 * time.Second):
		t.Fatal("OAuth request did not start")
	}
	if err := broker.RevokeRegistration(record.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-authCtx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("revoked credential left OAuth request running")
	}
	select {
	case err := <-done:
		requirePushStatus(t, err, http.StatusUnauthorized)
	case <-time.After(2 * time.Second):
		t.Fatal("revoked request did not exit")
	}
}
