package relay

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func waitEgress(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("egress state did not settle")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func runEgressHost(t *testing.T, broker *Server, enabled bool, dial func(context.Context, string, string) (net.Conn, error)) *Host {
	t.Helper()
	public := httptest.NewServer(broker)
	t.Cleanup(public.Close)
	_, token, err := broker.CreateRegistration("outbound server")
	if err != nil {
		t.Fatal(err)
	}
	id, err := NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	h, err := NewHost(t.Context(), public.URL, token, id, public.Client())
	if err != nil {
		t.Fatal(err)
	}
	h.egressDial = dial
	h.SetEgressEnabled(enabled)
	ready := make(chan struct{}, 1)
	h.OnStatus = func(state string) {
		if state == "connected" {
			select {
			case ready <- struct{}{}:
			default:
			}
		}
	}
	done := make(chan struct{})
	go func() { h.Run(); h.Wait(); close(done) }()
	t.Cleanup(func() {
		h.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("egress host did not stop")
		}
	})
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("egress host did not register")
	}
	return h
}

func selectEgress(t *testing.T, broker *Server, id string, status int) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"fcm_egress_server": id})
	response := adminRequest(t, broker, "PUT", "/v1/settings", testAdminToken, string(body))
	if response.Code != status {
		t.Fatalf("select egress: HTTP %d: %s, want %d", response.Code, response.Body, status)
	}
}

func hostAllowsEgress(broker *Server, h *Host) bool {
	broker.mu.Lock()
	defer broker.mu.Unlock()
	connected := broker.hosts[h.Identity.ID()]
	return connected != nil && connected.egress
}

func TestEgressRequiresLocalConsentAndPersistsSelection(t *testing.T) {
	broker := testBroker(t)
	h := runEgressHost(t, broker, false, nil)
	if h.EgressEnabled() || hostAllowsEgress(broker, h) {
		t.Fatal("egress was enabled by default")
	}
	selectEgress(t, broker, h.Identity.ID(), 400)
	selectEgress(t, broker, ServerID([]byte("unknown")), 400)
	h.SetEgressEnabled(true)
	waitEgress(t, func() bool { return hostAllowsEgress(broker, h) })
	selectEgress(t, broker, h.Identity.ID(), 200)
	// Saving unrelated settings must preserve the selected route.
	response := adminRequest(t, broker, "PUT", "/v1/settings", testAdminToken, `{"trusted_proxies":[]}`)
	if response.Code != 200 || broker.settingsStatus().FCMEgressServer != h.Identity.ID() {
		t.Fatal("unrelated settings cleared egress", response.Body)
	}
	reloaded, err := NewServer(broker.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	status := reloaded.settingsStatus()
	if status.FCMEgressServer != h.Identity.ID() || len(status.EgressServers) != 1 || status.EgressServers[0].Connected || status.EgressServers[0].Allowed {
		t.Fatalf("invalid offline persisted state: %+v", status)
	}
	h.SetEgressEnabled(false)
	waitEgress(t, func() bool { return !hostAllowsEgress(broker, h) })
	if broker.settingsStatus().FCMEgressServer != h.Identity.ID() {
		t.Fatal("revocation silently changed the configured route")
	}
	selectEgress(t, broker, "", 200)
	selectEgress(t, broker, h.Identity.ID(), 400)
}

func TestEgressConsentIsBoundToRegistrationProof(t *testing.T) {
	id, _ := NewIdentity()
	args := []string{randomID(), randomID(), "", ""}
	plain := hostRegistrationProof(args[0], args[1], args[2], args[3], 0)
	allowed := hostRegistrationProof(args[0], args[1], args[2], args[3], 0, true)
	if ed25519.Verify(id.PublicKey(), allowed, ed25519.Sign(id.PrivateKey(), plain)) ||
		ed25519.Verify(id.PublicKey(), plain, ed25519.Sign(id.PrivateKey(), allowed)) {
		t.Fatal("egress opt-in could be added or removed without the signing key")
	}
}

func TestEgressHostOmitsCapabilityForLegacyRelay(t *testing.T) {
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := accept(w, r)
		if err != nil {
			return
		}
		defer c.CloseNow()
		challenge := randomID()
		if writeControl(r.Context(), c, controlMessage{Type: "challenge", Challenge: challenge}) != nil {
			return
		}
		_, data, err := c.Read(r.Context())
		if err != nil {
			t.Error(err)
			return
		}
		var fields map[string]json.RawMessage
		var m controlMessage
		if json.Unmarshal(data, &fields) != nil || json.Unmarshal(data, &m) != nil {
			t.Error("invalid registration")
			return
		}
		if _, present := fields["egress"]; present {
			t.Error("new capability leaked to a legacy relay")
		}
		if !ed25519.Verify(m.PublicKey, hostRegistrationProof(challenge, m.AccessToken, m.WebOrigin, m.Name, m.WebVersion), m.Signature) {
			t.Error("legacy signature changed")
		}
		_ = writeControl(r.Context(), c, controlMessage{Type: "ready"})
		_, _, _ = c.Read(r.Context())
	}))
	defer public.Close()
	id, _ := NewIdentity()
	h, err := NewHost(t.Context(), public.URL, randomID(), id, public.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	h.SetEgressEnabled(true)
	c, _, err := h.handshake("/v1/host")
	if err != nil {
		t.Fatal(err)
	}
	c.CloseNow()
}

func TestEgressDialFailureAndDisabledHostRejectPromptly(t *testing.T) {
	broker := testBroker(t)
	h := runEgressHost(t, broker, true, func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("Google network unavailable")
	})
	selectEgress(t, broker, h.Identity.ID(), 200)
	broker.mu.Lock()
	connected := broker.hosts[h.Identity.ID()]
	broker.mu.Unlock()
	started := time.Now()
	conn := openTestEgress(t, broker, connected, "oauth2.googleapis.com:443")
	if err := tls.Client(conn, &tls.Config{ServerName: "oauth2.googleapis.com"}).HandshakeContext(t.Context()); err == nil {
		t.Fatal("upstream dial failure returned a usable stream")
	}
	conn.Close()
	if time.Since(started) > handshakeTimeout/2 {
		t.Fatal("dial refusal waited for join timeout")
	}
	h.SetEgressEnabled(false)
	waitEgress(t, func() bool { return !hostAllowsEgress(broker, h) })
	// Send a connection request despite the relay-side policy to verify that
	// revocation is independently enforced by the host, before any TCP dial.
	p := currentTestEgressPair(t, broker, connected)
	connected.open <- controlMessage{Type: "egress_open", ID: p.id, Secret: p.secret, Target: "fcm.googleapis.com:443"}
	select {
	case <-p.ctx.Done():
	case socket := <-p.data:
		socket.CloseNow()
		t.Fatal("disabled host accepted an egress stream")
	case <-time.After(2 * time.Second):
		t.Fatal("disabled host did not reject promptly")
	}
	broker.releasePair(p)
	waitForConnections(t, broker, 0)
}

func TestEgressRestrictsDestinationsBeforeDial(t *testing.T) {
	broker := testBroker(t)
	var dials atomic.Int32
	h := runEgressHost(t, broker, true, func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("unexpected network access")
	})
	selectEgress(t, broker, h.Identity.ID(), 200)
	broker.mu.Lock()
	remote := broker.hosts[h.Identity.ID()]
	broker.mu.Unlock()
	for _, address := range []string{"127.0.0.1:443", "169.254.169.254:80", "google.com:443", "fcm.googleapis.com:80", "fcm.googleapis.com.evil:443", "oauth2.googleapis.com:444"} {
		if conn, err := broker.dialEgress(t.Context(), broker.egressRoute, remote, address); err == nil {
			conn.Close()
			t.Fatal("relay permitted destination", address)
		}
		// Bypass the relay-side helper to exercise the independent host guard.
		p := currentTestEgressPair(t, broker, remote)
		remote.open <- controlMessage{Type: "egress_open", ID: p.id, Secret: p.secret, Target: address}
		select {
		case <-p.ctx.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("host did not reject destination", address)
		}
		broker.releasePair(p)
	}
	if dials.Load() != 0 {
		t.Fatal("a rejected destination reached the dialer")
	}
}

func currentTestEgressPair(t *testing.T, broker *Server, h *registeredHost) *relayPair {
	t.Helper()
	broker.mu.Lock()
	defer broker.mu.Unlock()
	pair := broker.reservePairLocked(h, broker.egressRoute)
	t.Cleanup(func() { broker.releasePair(pair) })
	return pair
}

func openTestEgress(t *testing.T, broker *Server, h *registeredHost, target string) net.Conn {
	t.Helper()
	broker.mu.Lock()
	route := broker.egressRoute
	broker.mu.Unlock()
	conn, err := broker.dialEgress(t.Context(), route, h, target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func startTestEgressTLS(t *testing.T, conn net.Conn, host string) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = tls.Client(conn, &tls.Config{ServerName: host}).HandshakeContext(t.Context())
	}()
	t.Cleanup(func() { conn.Close(); <-done })
}

// A real TLS destination whose certificate covers the production hostnames.
// Only the host's fixture dialer remaps these names to loopback; relay-side
// hostname and CA checks remain enabled throughout.
func googleEgressFixture(t *testing.T, handler http.Handler) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fcm.googleapis.com"}, DNSNames: []string{"fcm.googleapis.com", "oauth2.googleapis.com"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	pool := x509.NewCertPool()
	cert, _ := x509.ParseCertificate(der)
	pool.AddCert(cert)
	return server, pool
}

type egressCaptureConn struct {
	net.Conn
	capture func([]byte)
}

func (c egressCaptureConn) Write(data []byte) (int, error) {
	c.capture(data)
	return c.Conn.Write(data)
}

func TestFCMEgressCarriesOAuthSubscriptionProbeAndEncryptedDelivery(t *testing.T) {
	var mu sync.Mutex
	var targets []string
	var wire bytes.Buffer
	var oauthCalls, probes, deliveries atomic.Int32
	upstream, roots := googleEgressFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Host {
		case "oauth2.googleapis.com":
			oauthCalls.Add(1)
			if r.URL.Path != "/token" || r.ParseForm() != nil || r.Form.Get("assertion") == "" {
				t.Error("invalid OAuth request")
			}
			io.WriteString(w, `{"access_token":"fixture-private-oauth-token","token_type":"Bearer","expires_in":3600}`)
		case "fcm.googleapis.com":
			if r.Header.Get("Authorization") != "Bearer fixture-private-oauth-token" {
				t.Error("missing OAuth token at Google TLS endpoint")
			}
			var body struct {
				ValidateOnly bool `json:"validate_only"`
				Message      struct {
					Token string            `json:"token"`
					Data  map[string]string `json:"data"`
				} `json:"message"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Message.Token != strings.Repeat("t", 32) {
				t.Error("invalid FCM envelope")
			}
			if body.ValidateOnly {
				probes.Add(1)
			} else {
				deliveries.Add(1)
				if body.Message.Data["payload"] != strings.Repeat("e", 64) {
					t.Error("encrypted payload changed")
				}
			}
			io.WriteString(w, `{"name":"projects/spool-example/messages/fixture"}`)
		default:
			t.Error("unexpected TLS hostname", r.Host)
		}
	}))
	sender := newPushFCMTestSender(t, nil, androidClientConfig)
	var direct atomic.Int32
	sender.client.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, DialContext: func(context.Context, string, string) (net.Conn, error) {
		direct.Add(1)
		return nil, errors.New("relay cannot reach Google")
	}}
	broker, source, _ := pushTestHostWithLimit(t, sender, 1)
	h := runEgressHost(t, broker, true, func(ctx context.Context, network, address string) (net.Conn, error) {
		mu.Lock()
		targets = append(targets, address)
		mu.Unlock()
		conn, err := (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
		if err != nil {
			return nil, err
		}
		return egressCaptureConn{Conn: conn, capture: func(data []byte) { mu.Lock(); defer mu.Unlock(); wire.Write(data) }}, nil
	})
	selectEgress(t, broker, h.Identity.ID(), 200)
	config, err := source.AndroidPushConfig(t.Context(), "com.cloudgeek.spool.android")
	if err != nil || config.ProjectID != "spool-example" {
		t.Fatal("Android configuration discovery failed", config, err)
	}
	project, err := source.ProbeAndroidPush(t.Context(), strings.Repeat("t", 32), config.ProjectID)
	if err != nil || project != config.ProjectID {
		t.Fatal("Android subscription probe failed", project, err)
	}
	if err := source.Push(t.Context(), pushTestMessage()); err != nil {
		t.Fatal("FCM delivery failed", err)
	}
	waitForConnections(t, broker, 0)
	if err := broker.traffic.flush(); err != nil {
		t.Fatal(err)
	}
	totals, err := broker.traffic.readDay(time.Now().UTC().Format(time.DateOnly))
	if err != nil || totals[h.Identity.ID()] != (trafficTotals{}) {
		t.Fatalf("FCM outbound traffic entered native/Web usage: %v, %v", totals, err)
	}
	if oauthCalls.Load() != 1 || probes.Load() != 1 || deliveries.Load() != 1 || direct.Load() != 0 {
		t.Fatalf("OAuth/probe/delivery/direct = %d/%d/%d/%d", oauthCalls.Load(), probes.Load(), deliveries.Load(), direct.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(targets, ",") != "oauth2.googleapis.com:443,fcm.googleapis.com:443,fcm.googleapis.com:443" {
		t.Fatal("wrong outbound targets", targets)
	}
	for _, secret := range []string{"PRIVATE KEY", "fixture-private-oauth-token", strings.Repeat("t", 32), strings.Repeat("e", 64), "spool@example.invalid"} {
		if bytes.Contains(wire.Bytes(), []byte(secret)) {
			t.Fatal("forwarding host saw plaintext credential or payload")
		}
	}
}

func TestFCMEgressKeepsTLSVerificationAndDoesNotFallBack(t *testing.T) {
	upstream, _ := googleEgressFixture(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("untrusted endpoint received HTTP") }))
	sender := newPushFCMTestSender(t, nil)
	var direct atomic.Int32
	sender.client.Transport = &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		direct.Add(1)
		return nil, errors.New("relay offline")
	}}
	broker, source, _ := pushTestHost(t, sender)
	h := runEgressHost(t, broker, true, func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
	})
	selectEgress(t, broker, h.Identity.ID(), 200)
	requirePushStatus(t, source.Push(t.Context(), pushTestMessage()), 502)
	h.SetEgressEnabled(false)
	waitEgress(t, func() bool { return !hostAllowsEgress(broker, h) })
	requirePushStatus(t, source.Push(t.Context(), pushTestMessage()), 502)
	h.Close()
	waitEgress(t, func() bool { broker.mu.Lock(); defer broker.mu.Unlock(); return broker.hosts[h.Identity.ID()] == nil })
	requirePushStatus(t, source.Push(t.Context(), pushTestMessage()), 502)
	if direct.Load() != 0 {
		t.Fatal("unavailable selected server fell back to direct access")
	}
	selectEgress(t, broker, "", 200)
	requirePushStatus(t, source.Push(t.Context(), pushTestMessage()), 502)
	if direct.Load() != 1 {
		t.Fatal("clearing selection did not restore direct access")
	}
}

func TestEgressDoesNotDialWithoutMatchingTLSHello(t *testing.T) {
	broker := testBroker(t)
	var dials atomic.Int32
	h := runEgressHost(t, broker, true, func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("no external I/O in test")
	})
	selectEgress(t, broker, h.Identity.ID(), 200)
	broker.mu.Lock()
	connected := broker.hosts[h.Identity.ID()]
	broker.mu.Unlock()
	conn := openTestEgress(t, broker, connected, "fcm.googleapis.com:443")
	client := tls.Client(conn, &tls.Config{ServerName: "oauth2.googleapis.com"})
	if err := client.HandshakeContext(t.Context()); err == nil || dials.Load() != 0 {
		t.Fatalf("mismatched SNI: handshake=%v dials=%d", err, dials.Load())
	}
}

func TestEgressRouteChangeDiscardsQueuedOpen(t *testing.T) {
	broker := testBroker(t)
	h := runEgressHost(t, broker, true, nil)
	selectEgress(t, broker, h.Identity.ID(), 200)
	broker.mu.Lock()
	connected := broker.hosts[h.Identity.ID()]
	broker.mu.Unlock()
	p := currentTestEgressPair(t, broker, connected)
	queued := controlMessage{Type: "egress_open", ID: p.id, Secret: p.secret, Target: "fcm.googleapis.com:443"}
	if !broker.egressOpenCurrent(connected, queued) {
		t.Fatal("valid egress open skipped")
	}
	selectEgress(t, broker, "", 200)
	selectEgress(t, broker, h.Identity.ID(), 200)
	if broker.egressOpenCurrent(connected, queued) || p.ctx.Err() == nil {
		t.Fatal("queued request from a retired route was accepted")
	}
}

func TestEgressRouteChangeCancelsPendingUpstreamDial(t *testing.T) {
	broker := testBroker(t)
	started, canceled := make(chan struct{}), make(chan struct{})
	h := runEgressHost(t, broker, true, func(ctx context.Context, _, _ string) (net.Conn, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return nil, ctx.Err()
	})
	selectEgress(t, broker, h.Identity.ID(), 200)
	broker.mu.Lock()
	connected := broker.hosts[h.Identity.ID()]
	broker.mu.Unlock()
	conn := openTestEgress(t, broker, connected, "fcm.googleapis.com:443")
	startTestEgressTLS(t, conn, "fcm.googleapis.com")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("host did not start upstream dial")
	}
	selectEgress(t, broker, "", 200)
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("host dial continued after its route was retired")
	}
	waitForConnections(t, broker, 0)
}

func TestFCMStaleDirectOperationCannotStartAnotherDial(t *testing.T) {
	broker := testBroker(t)
	host := runEgressHost(t, broker, true, nil)
	var dials atomic.Int32
	base := &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("no external I/O in test")
	}}}
	_, direct, _, closeDirect, err := broker.fcmRequestClient(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDirect()
	selectEgress(t, broker, host.Identity.ID(), 200)
	selectEgress(t, broker, "", 200)
	// Go 的后台拨号可以没有 HTTP 请求的取消信号。即使配置恢复为
	// 同一个值，旧传输也必须独立拒绝新的连接。
	conn, err := direct.Transport.(*http.Transport).DialContext(t.Context(), "tcp", "fcm.googleapis.com:443")
	if conn != nil {
		conn.Close()
	}
	if !errors.Is(err, context.Canceled) || dials.Load() != 0 {
		t.Fatalf("retired transport reached its dialer: %v, dials=%d", err, dials.Load())
	}
}

func TestFCMDirectOperationRetiredDuringOAuthAndSenderNotRebound(t *testing.T) {
	sender := newPushFCMTestSender(t, nil)
	var directCalls atomic.Int32
	started := make(chan struct{})
	// 保留可注入的直接传输，让请求在旧路线的 OAuth 阶段停住。
	sender.client.Transport = pushRoundTrip(func(r *http.Request) (*http.Response, error) {
		if directCalls.Add(1) == 1 {
			close(started)
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		body := `{"name":"projects/spool-example/messages/fixture"}`
		if r.URL.Hostname() == "oauth2.googleapis.com" {
			body = `{"access_token":"fixture","token_type":"Bearer","expires_in":3600}`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	first, source, _ := pushTestHost(t, sender)
	h := runEgressHost(t, first, true, nil)
	result := make(chan error, 1)
	go func() { result <- source.Push(t.Context(), pushTestMessage()) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("direct OAuth request did not start")
	}
	selectEgress(t, first, h.Identity.ID(), 200)
	select {
	case err := <-result:
		requirePushStatus(t, err, 502)
	case <-time.After(2 * time.Second):
		t.Fatal("old direct OAuth request was not canceled")
	}
	_, otherSource, _ := pushTestHost(t, sender)
	if err := otherSource.Push(t.Context(), pushTestMessage()); err != nil {
		t.Fatal("second Relay did not use its own direct route", err)
	}
	requirePushStatus(t, source.Push(t.Context(), pushTestMessage()), 502)
	if got := directCalls.Load(); got != 3 {
		t.Fatalf("direct calls = %d; first Relay did not keep its selected route", got)
	}
}

func TestEgressRevocationAndRouteChangeCloseExistingStreams(t *testing.T) {
	for _, action := range []string{"local revoke", "direct route", "host disconnect", "registration revoke", "relay shutdown"} {
		t.Run(action, func(t *testing.T) {
			broker := testBroker(t)
			remoteClosed := make(chan struct{}, 1)
			dialed := make(chan struct{})
			h := runEgressHost(t, broker, true, func(context.Context, string, string) (net.Conn, error) {
				close(dialed)
				a, b := net.Pipe()
				go func() { defer b.Close(); _, _ = io.Copy(io.Discard, b); remoteClosed <- struct{}{} }()
				return a, nil
			})
			selectEgress(t, broker, h.Identity.ID(), 200)
			broker.mu.Lock()
			connected := broker.hosts[h.Identity.ID()]
			broker.mu.Unlock()
			conn := openTestEgress(t, broker, connected, "fcm.googleapis.com:443")
			startTestEgressTLS(t, conn, "fcm.googleapis.com")
			select {
			case <-dialed:
			case <-time.After(3 * time.Second):
				t.Fatal("host did not start the validated outbound dial")
			}
			switch action {
			case "local revoke":
				h.SetEgressEnabled(false)
			case "direct route":
				selectEgress(t, broker, "", 200)
			case "host disconnect":
				h.Close()
			case "registration revoke":
				if err := broker.RevokeRegistration(connected.registrationID); err != nil {
					t.Fatal(err)
				}
			case "relay shutdown":
				broker.Close()
			}
			select {
			case <-remoteClosed:
			case <-time.After(3 * time.Second):
				t.Fatal("revocation left the outbound socket open")
			}
			waitForConnections(t, broker, 0)
			waitEgress(t, func() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.reserved == 0 })
		})
	}
}
