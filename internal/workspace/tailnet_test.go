package workspace

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spool/internal/tailnet"
)

func testTailnetAuthKey() string {
	// Generate fixtures at runtime so source scanners cannot mistake them for leaked keys.
	return tsNetAuthKeyPrefix + rand.Text()
}

type testTailnetConnection struct {
	listener net.Listener
	closing  func()
}

func (c *testTailnetConnection) Listener() net.Listener { return c.listener }
func (c *testTailnetConnection) Origin() string         { return "https://spool.example.ts.net" }
func (c *testTailnetConnection) Close() error {
	if c.closing != nil {
		c.closing()
	}
	return c.listener.Close()
}

func newTestTailnetConnection(t *testing.T) *testTailnetConnection {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return &testTailnetConnection{listener: listener}
}

func waitTailnet(t *testing.T, service *Service, match func(ServiceStatus) bool) ServiceStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if status := service.Status(); match(status) {
			return status
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for tailnet status", service.Status())
	return ServiceStatus{}
}

func enableTestTailnet(t *testing.T, service *Service, settings Settings, open tailnetOpener) Settings {
	t.Helper()
	// Reserve a fresh Web listener before Stop releases the current port.
	// Tailnet setup must not race other listeners for that port on restart.
	settings.Port = reserveServicePort(t, service, settings.Host)
	if err := service.Stop(); err != nil {
		t.Fatal(err)
	}
	service.openTailnet = open
	settings.TSNetEnabled = true
	if err := service.Store.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	if err := service.Start(); err != nil {
		t.Fatal(err)
	}
	return settings
}

func TestTailnetEnrollmentDoesNotBlockLocalServiceAndStopCancelsIt(t *testing.T) {
	t.Parallel()
	service, settings := settingsService(t)
	canceled := make(chan struct{})
	enableTestTailnet(t, service, settings, func(ctx context.Context, _ string, options tailnet.Options, report func(tailnet.Status)) (tailnetConnection, error) {
		if options.Hostname != "spool-server" || options.Port != 443 || options.AuthKey != "" {
			t.Error("unexpected enrollment options", options.Hostname, options.Port)
		}
		report(tailnet.Status{State: "NeedsLogin", AuthURL: "https://login.tailscale.com/a/test"})
		<-ctx.Done()
		close(canceled)
		return nil, ctx.Err()
	})
	status := waitTailnet(t, service, func(s ServiceStatus) bool { return s.TSNet.State == "NeedsLogin" })
	if !status.Running || status.RestartRequired || status.TSNet.AuthURL == "" {
		t.Fatal("pending enrollment stopped the service", status)
	}
	local, err := service.LocalWebURL()
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: time.Second}
	t.Cleanup(client.CloseIdleConnections)
	response, err := client.Get(local + "/healthz")
	if err != nil {
		t.Fatal("enrollment blocked local HTTP", err)
	}
	response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatal(response.Status)
	}
	if err := service.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("stop did not cancel enrollment")
	}
	if status := service.Status(); status.Running || status.TSNet.State != "Stopped" || status.TSNet.AuthURL != "" {
		t.Fatal("stopped service retained a login URL", status)
	}
}

func TestTailnetAuthKeyIsMemoryOnlyAndConsumedAfterEnrollment(t *testing.T) {
	t.Parallel()
	service, settings := settingsService(t)
	const publicOrigin = "https://chat.example.test"
	settings.PublicURL = publicOrigin
	if err := service.Store.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	key := testTailnetAuthKey()
	if err := service.SetTSNetAuthKey("  " + key + "\n"); err != nil {
		t.Fatal(err)
	}
	connection := newTestTailnetConnection(t)
	allowEnrollment := make(chan struct{})
	defer close(allowEnrollment)
	passed := make(chan string, 1)
	settings = enableTestTailnet(t, service, settings, func(ctx context.Context, _ string, options tailnet.Options, report func(tailnet.Status)) (tailnetConnection, error) {
		passed <- options.AuthKey
		report(tailnet.Status{State: "NeedsMachineAuth"})
		select {
		case <-allowEnrollment:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return connection, nil
	})
	status := waitTailnet(t, service, func(s ServiceStatus) bool { return s.TSNet.State == "NeedsMachineAuth" })
	if !status.TSNetAuthKeySet || status.RestartRequired {
		t.Fatal("staged key was not applied to this runtime", status)
	}
	if got := <-passed; got != key {
		t.Fatal("enrollment did not receive the staged key")
	}
	body, err := json.Marshal(status)
	if err != nil || strings.Contains(string(body), key) {
		t.Fatal("status disclosed the enrollment key", err)
	}
	var stored string
	if err := service.Store.db.QueryRow(`SELECT value FROM settings WHERE key='server'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, key) || strings.Contains(stored, "auth_key") {
		t.Fatal("settings persisted the enrollment key")
	}
	// An unrelated autosave may finish while enrollment is still pending.
	settings.IdleMinutes++
	if err := service.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	allowEnrollment <- struct{}{}
	status = waitTailnet(t, service, func(s ServiceStatus) bool { return s.TSNet.URL != "" })
	if status.TSNetAuthKeySet || status.RestartRequired || service.runner.IdleTimeout != time.Duration(settings.IdleMinutes)*time.Minute {
		t.Fatal("enrollment did not consume the key or lost the immediately applied idle change", status)
	}
	saved, err := service.Store.Settings()
	if err != nil || saved.PublicURL != publicOrigin || saved.IdleMinutes != settings.IdleMinutes || status.TSNet.URL != connection.Origin() || service.WebURL() != publicOrigin {
		t.Fatal("enrollment replaced the configured PWA origin instead of publishing its own address", saved, status, err)
	}
	// Other settings saves must retain the independent PWA origin.
	settings.HistoryCacheMiB++
	if err := service.Store.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	saved, _ = service.Store.Settings()
	if saved.PublicURL != publicOrigin {
		t.Fatal("unrelated settings save changed the configured PWA origin")
	}
	saved.TSNetEnabled = false
	if err := service.Store.SaveSettings(saved); err != nil {
		t.Fatal(err)
	}
	saved, _ = service.Store.Settings()
	if saved.PublicURL != publicOrigin {
		t.Fatal("disabling tsnet cleared the configured PWA origin")
	}
}

func TestTailnetPublicOriginChangesApplyOnExplicitRestart(t *testing.T) {
	service, settings := settingsService(t)
	settings.PublicURL = "https://chat.example.test"
	var connections []*testTailnetConnection
	settings = enableTestTailnet(t, service, settings, func(context.Context, string, tailnet.Options, func(tailnet.Status)) (tailnetConnection, error) {
		connection := newTestTailnetConnection(t)
		connections = append(connections, connection)
		return connection, nil
	})
	status := waitTailnet(t, service, func(status ServiceStatus) bool { return status.TSNet.URL != "" })
	if status.RestartRequired || service.WebURL() != settings.PublicURL {
		t.Fatal("connecting tailnet changed the public origin or requires another restart", status)
	}
	app := service.app
	settings.PublicURL = "https://pwa.example.test"
	if err := service.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	if status := service.Status(); !status.RestartRequired || status.TSNet.URL == "" || service.app != app || service.WebURL() != app.settings.PublicURL {
		t.Fatal("editing the public origin interrupted the active dual ingress", status)
	}
	if err := service.Restart(); err != nil {
		t.Fatal(err)
	}
	status = waitTailnet(t, service, func(status ServiceStatus) bool { return status.TSNet.URL != "" })
	if status.RestartRequired || service.WebURL() != settings.PublicURL || service.app.publicURL() != settings.PublicURL {
		t.Fatal("restart did not apply the independent public origin", status)
	}
	settings.TSNetEnabled = false
	if err := service.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	if err := service.Restart(); err != nil {
		t.Fatal(err)
	}
	saved, err := service.Store.Settings()
	status = service.Status()
	if err != nil || !status.Running || status.RestartRequired || status.TSNet.State != "Disabled" || status.TSNet.URL != "" || saved.PublicURL != settings.PublicURL || service.WebURL() != settings.PublicURL {
		t.Fatal("disabling tailnet failed to preserve the PWA entrance", saved, status, err)
	}
	for _, connection := range connections {
		conn, err := net.DialTimeout("tcp", connection.Listener().Addr().String(), time.Second)
		if err == nil {
			conn.Close()
			t.Fatal("disabling tailnet left its ingress open")
		}
	}
}

func TestTailnetRestartClosesOldNodeBeforeOpeningNewNode(t *testing.T) {
	service, settings := settingsService(t)
	first, second := newTestTailnetConnection(t), newTestTailnetConnection(t)
	closing, allowClose := make(chan struct{}), make(chan struct{})
	// Registered after service cleanup, so a failed assertion cannot deadlock Close.
	t.Cleanup(func() { close(allowClose) })
	first.closing = func() { close(closing); <-allowClose }
	var opens atomic.Int32
	enableTestTailnet(t, service, settings, func(context.Context, string, tailnet.Options, func(tailnet.Status)) (tailnetConnection, error) {
		if opens.Add(1) == 1 {
			return first, nil
		}
		return second, nil
	})
	status := waitTailnet(t, service, func(s ServiceStatus) bool { return s.TSNet.URL != "" })
	if status.RestartRequired || service.WebURL() != first.Origin() {
		t.Fatal("automatically assigned origin caused a false restart notice", status)
	}
	app := service.app
	if err := service.SetTSNetAuthKey(testTailnetAuthKey()); err != nil {
		t.Fatal(err)
	}
	if !service.Status().RestartRequired || service.app != app || opens.Load() != 1 {
		t.Fatal("staging a key interrupted the active service or failed to mark restart")
	}
	if err := service.Restart(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closing:
	case <-time.After(3 * time.Second):
		t.Fatal("restart did not close the old node")
	}
	if opens.Load() != 1 {
		t.Fatal("two nodes opened the same state directory concurrently")
	}
	allowClose <- struct{}{}
	status = waitTailnet(t, service, func(s ServiceStatus) bool { return s.TSNet.URL != "" })
	if status.RestartRequired || status.TSNetAuthKeySet || opens.Load() != 2 {
		t.Fatal("replacement node did not apply the staged key", status)
	}
}

func TestTailnetAuthKeyFailureIsRedactedAndCanBeCleared(t *testing.T) {
	service, settings := settingsService(t)
	key := testTailnetAuthKey()
	envKey := testTailnetAuthKey()
	t.Setenv("TS_AUTHKEY", envKey)
	if err := service.SetTSNetAuthKey(key); err != nil {
		t.Fatal(err)
	}
	enableTestTailnet(t, service, settings, func(context.Context, string, tailnet.Options, func(tailnet.Status)) (tailnetConnection, error) {
		return nil, fmt.Errorf("rejected %s and %s", key, envKey)
	})
	status := waitTailnet(t, service, func(s ServiceStatus) bool { return s.TSNet.State == "Error" })
	if !status.Running || !status.TSNetAuthKeySet || strings.Contains(status.TSNet.Error, key) || strings.Contains(status.TSNet.Error, envKey) || !strings.Contains(status.TSNet.Error, "[redacted]") {
		t.Fatal("failed enrollment leaked credentials or stopped local service")
	}
	if err := service.SetTSNetAuthKey(""); err != nil {
		t.Fatal(err)
	}
	if status := service.Status(); status.TSNetAuthKeySet || !status.RestartRequired {
		t.Fatal("clearing a failed key was not staged for explicit restart", status)
	}
}

func TestTailnetAuthKeyValidationDoesNotEchoInput(t *testing.T) {
	t.Parallel()
	service, _ := settingsService(t)
	for _, key := range []string{tsNetAuthKeyPrefix, "not-an-auth-key", testTailnetAuthKey() + "\nbreak", tsNetAuthKeyPrefix + strings.Repeat("s", 512)} {
		err := service.SetTSNetAuthKey(key)
		if err == nil || strings.Contains(err.Error(), key) || service.Status().TSNetAuthKeySet {
			t.Fatal("invalid key was accepted or disclosed")
		}
	}
}

func TestTailnetLegacySettingsDefaultToDisabled(t *testing.T) {
	t.Parallel()
	service, _ := settingsService(t)
	_, err := service.Store.db.Exec(`UPDATE settings SET value='{"host":"127.0.0.1","port":8787,"idle_minutes":15,"history_cache_mib":64,"auto_start":true}' WHERE key='server'`)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := service.Store.Settings()
	if err != nil || settings.TSNetEnabled || settings.TSNetHostname != "spool-server" || settings.TSNetPort != 443 {
		t.Fatal("legacy settings did not inherit safe defaults", settings, err)
	}
}

func TestTailnetLoginRequestCanGenerateMissingLinkAndIsCanceledOnStop(t *testing.T) {
	t.Parallel()
	service, settings := settingsService(t)
	enableTestTailnet(t, service, settings, func(ctx context.Context, _ string, _ tailnet.Options, report func(tailnet.Status)) (tailnetConnection, error) {
		report(tailnet.Status{State: "NeedsLogin"})
		<-ctx.Done()
		return nil, ctx.Err()
	})
	waitTailnet(t, service, func(s ServiceStatus) bool { return s.TSNet.State == "NeedsLogin" })
	service.mu.Lock()
	runtime := service.tailnet
	service.mu.Unlock()
	const address = "https://login.tailscale.com/a/test"
	runtime.setLogin(func(context.Context) (string, error) { return address, nil })
	if got, err := service.TSNetLoginURL(context.Background()); err != nil || got != address {
		t.Fatal("could not request a link while enrollment was pending", err)
	}
	started := make(chan struct{})
	runtime.setLogin(func(ctx context.Context) (string, error) {
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	})
	done := make(chan error, 1)
	go func() { _, err := service.TSNetLoginURL(context.Background()); done <- err }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("login request was not started")
	}
	saved := make(chan error, 1)
	go func() {
		next, err := service.Store.Settings()
		if err == nil {
			next.HistoryCacheMiB++
			err = service.SaveSettings(next)
		}
		saved <- err
	}()
	select {
	case err := <-saved:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("pending login request blocked unrelated settings saves")
	}
	if err := service.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "stopped") {
			t.Fatal("stopped node's login request was not canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("login request blocked service shutdown")
	}
}

func TestTailnetLoginRequestValidatesLinksAndReportsTimeout(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runtime := &tailnetRuntime{ctx: ctx, cancel: cancel, status: tailnet.Status{State: "NeedsLogin"}}
	service := &Service{tailnet: runtime}
	const address = "https://login.tailscale.com/a/test"
	runtime.report(tailnet.Status{State: "NeedsLogin", AuthURL: address})
	if got, err := service.TSNetLoginURL(ctx); err != nil || got != address {
		t.Fatal("existing link was not returned", err)
	}
	runtime.report(tailnet.Status{State: "NeedsLogin"})
	runtime.setLogin(func(context.Context) (string, error) { return "https://evil.example/a/test", nil })
	if got, err := service.TSNetLoginURL(ctx); got != "" || err == nil || !strings.Contains(err.Error(), "invalid login link") {
		t.Fatal("untrusted login URL accepted", err)
	}
	runtime.setLogin(func(ctx context.Context) (string, error) { <-ctx.Done(); return "", ctx.Err() })
	deadline, stop := context.WithTimeout(ctx, 30*time.Millisecond)
	defer stop()
	if got, err := service.TSNetLoginURL(deadline); got != "" || err == nil || !strings.Contains(err.Error(), "Check network access") {
		t.Fatal("missing link did not produce an actionable timeout", err)
	}
	if _, err := (&Service{}).TSNetLoginURL(ctx); err == nil {
		t.Fatal("stopped service accepted a login request")
	}
}

type testTailnetLoginConnection struct {
	login func(context.Context) (string, error)
	close func()
}

type testTailnetOutboundConnection struct {
	*testTailnetLoginConnection
	dial func(context.Context, string, string) (net.Conn, error)
}

func (c *testTailnetOutboundConnection) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return c.dial(ctx, network, address)
}

func (c *testTailnetLoginConnection) ReauthenticateURL(ctx context.Context) (string, error) {
	return c.login(ctx)
}
func (c *testTailnetLoginConnection) Close() error { c.close(); return nil }

func TestTailnetDisabledLoginPreservesOffStateAndActivatesExplicitly(t *testing.T) {
	t.Parallel()
	service, settings := settingsService(t)
	app, runner, web := service.app, service.runner, service.web
	closed := make(chan struct{})
	reports := make(chan func(tailnet.Status), 1)
	var opens, logins atomic.Int32
	const address = "https://login.tailscale.com/a/another-account"
	service.openTailnetLogin = func(ctx context.Context, root string, options tailnet.Options, report func(tailnet.Status)) (tailnetLoginConnection, error) {
		opens.Add(1)
		if root != service.Store.Root() || options.AuthKey != "" {
			t.Error("login did not use the existing node state")
		}
		reports <- report
		return &testTailnetLoginConnection{login: func(context.Context) (string, error) {
			logins.Add(1)
			return address, nil
		}, close: func() { close(closed) }}, nil
	}
	if got, err := service.TSNetLoginURL(context.Background()); err != nil || got != address {
		t.Fatal("disabled entry could not log in", got, err)
	}
	report := <-reports
	report(tailnet.Status{State: "Running", URL: "https://old.example.ts.net"})
	if status := service.Status(); status.TSNet.State != "Registered" || status.TSNet.URL != "" || status.RestartRequired {
		t.Fatal("login published an entry or staged unwanted changes", status)
	}
	saved, _ := service.Store.Settings()
	if saved.TSNetEnabled || service.tailnet.ingress != nil || service.app != app || service.runner != runner || service.web != web {
		t.Fatal("login enabled Tailscale or replaced the running service")
	}
	if got, err := service.TSNetLoginURL(context.Background()); err != nil || got != address || opens.Load() != 1 || logins.Load() != 2 {
		t.Fatal("registered node could not request another account", got, err)
	}
	connection := newTestTailnetConnection(t)
	service.openTailnet = func(context.Context, string, tailnet.Options, func(tailnet.Status)) (tailnetConnection, error) {
		return connection, nil
	}
	settings.TSNetEnabled = true
	if err := service.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	if service.Status().TSNet.URL != "" || !service.Status().RestartRequired {
		t.Fatal("saving enablement automatically published the entry")
	}
	if err := service.ApplyServiceChanges("tsnet"); err != nil {
		t.Fatal(err)
	}
	waitTailnet(t, service, func(status ServiceStatus) bool { return status.TSNet.State == "Running" })
	select {
	case <-closed:
	default:
		t.Fatal("activation opened a second node before closing the login node")
	}
	if service.app != app || service.runner != runner || service.web != web {
		t.Fatal("activation replaced unrelated service state")
	}
}

func TestFederationTailnetLoginEnablesOutboundWithoutPublishingHTTPS(t *testing.T) {
	t.Parallel()
	for _, running := range []bool{true, false} {
		t.Run(fmt.Sprint(running), func(t *testing.T) {
			service, settings := settingsService(t)
			if !running {
				if err := service.Stop(); err != nil {
					t.Fatal(err)
				}
			}
			dials := make(chan string, 1)
			closed := make(chan struct{})
			const link = "https://login.tailscale.com/a/trust-test"
			service.openTailnetLogin = func(_ context.Context, _ string, _ tailnet.Options, report func(tailnet.Status)) (tailnetLoginConnection, error) {
				return &testTailnetOutboundConnection{
					testTailnetLoginConnection: &testTailnetLoginConnection{
						login: func(context.Context) (string, error) {
							report(tailnet.Status{State: "Running"})
							return link, nil
						},
						close: func() { close(closed) },
					},
					dial: func(_ context.Context, _, address string) (net.Conn, error) {
						dials <- address
						return nil, fmt.Errorf("test dial finished")
					},
				}, nil
			}
			if got, err := service.TSNetLoginURL(t.Context()); err != nil || got != link {
				t.Fatalf("could not request local node login: %v", err)
			}
			status := waitTailnet(t, service, func(s ServiceStatus) bool { return s.TSNet.State == "Registered" })
			if !status.TSNetOutboundReady || status.TSNet.URL != "" || status.Running != running || settings.TSNetEnabled {
				t.Fatal("federation login did not enable outbound-only dialing")
			}
			preview := func() {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				if _, err := service.PreviewFederationTrust(ctx, "tailscale", "https://peer.example.ts.net"); err == nil {
					t.Fatal("preview unexpectedly succeeded")
				}
				select {
				case got := <-dials:
					if got != "peer.example.ts.net:443" {
						t.Fatalf("dialed a different peer: %q", got)
					}
				default:
					t.Fatal("preview did not use the login node for the outbound connection")
				}
			}
			preview()
			if !running {
				if err := service.Start(); err != nil {
					t.Fatal(err)
				}
				preview()
			}
			if err := service.Stop(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("the outbound node did not close when the service stopped")
			}
		})
	}
}

func TestFederationOutboundTailnetRestartsForSavedRoutes(t *testing.T) {
	service, settings := settingsService(t)
	if settings.TSNetEnabled || service.Status().TSNetOutboundReady {
		t.Fatal("outbound node started without a configured route")
	}
	peer, err := testStore(t).FederationIdentity()
	if err != nil {
		t.Fatal(err)
	}
	peer.Transport, peer.Address = "tailscale", "https://peer.example.ts.net"
	if _, err := service.Store.requestFederationTrust(peer); err != nil {
		t.Fatal(err)
	}
	var opens, closes, logins, dials atomic.Int32
	service.openTailnetLogin = func(_ context.Context, _ string, _ tailnet.Options, report func(tailnet.Status)) (tailnetLoginConnection, error) {
		opens.Add(1)
		report(tailnet.Status{State: "Running", URL: "https://local.example.ts.net"})
		return &testTailnetOutboundConnection{
			testTailnetLoginConnection: &testTailnetLoginConnection{
				login: func(context.Context) (string, error) {
					logins.Add(1)
					return "", fmt.Errorf("unexpected interactive login")
				},
				close: func() { closes.Add(1) },
			},
			dial: func(_ context.Context, _, _ string) (net.Conn, error) {
				dials.Add(1)
				return nil, fmt.Errorf("test dial finished")
			},
		}, nil
	}
	for attempt := int32(1); attempt <= 2; attempt++ {
		if err := service.Restart(); err != nil {
			t.Fatal(err)
		}
		status := waitTailnet(t, service, func(s ServiceStatus) bool { return s.TSNetOutboundReady })
		if status.TSNet.State != "Registered" || status.TSNet.URL != "" || status.RestartRequired {
			t.Fatalf("outbound restart published or staged an ingress: %+v", status.TSNet)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		_, err := service.PreviewFederationTrust(ctx, "tailscale", peer.Address)
		cancel()
		if err == nil || opens.Load() != attempt || closes.Load() != attempt-1 || logins.Load() != 0 || dials.Load() != attempt {
			t.Fatalf("outbound node was not restored cleanly: opens=%d closes=%d logins=%d dials=%d err=%v", opens.Load(), closes.Load(), logins.Load(), dials.Load(), err)
		}
	}
}

func TestTailnetDisabledLoginIsCanceledOnStop(t *testing.T) {
	t.Parallel()
	service, _ := settingsService(t)
	started, closed := make(chan struct{}), make(chan struct{})
	service.openTailnetLogin = func(context.Context, string, tailnet.Options, func(tailnet.Status)) (tailnetLoginConnection, error) {
		return &testTailnetLoginConnection{login: func(ctx context.Context) (string, error) {
			close(started)
			<-ctx.Done()
			return "", ctx.Err()
		}, close: func() { close(closed) }}, nil
	}
	done := make(chan error, 1)
	go func() { _, err := service.TSNetLoginURL(context.Background()); done <- err }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("disabled login did not start")
	}
	if err := service.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "stopped") {
			t.Fatal("stopped login was not canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("login blocked service shutdown")
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("stopped login node was not closed")
	}
}

func TestTailnetAuthKeyRegistersImmediatelyWithoutRestartingLocalService(t *testing.T) {
	service, settings := settingsService(t)
	settings.TSNetEnabled = true
	if err := service.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	app, runner := service.app, service.runner
	key := testTailnetAuthKey()
	started, finish := make(chan struct{}), make(chan struct{})
	service.enrollTailnet = func(ctx context.Context, root string, options tailnet.Options, report func(tailnet.Status)) error {
		if root != service.Store.Root() || options.AuthKey != key {
			t.Error("wrong enrollment state or key")
		}
		close(started)
		select {
		case <-finish:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	done := make(chan error, 1)
	go func() { done <- service.RegisterTSNetAuthKey(context.Background(), "  "+key+"\n") }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("button did not start enrollment immediately")
	}
	if status := service.Status(); !status.Running || status.TSNet.State != "Registering" || status.TSNetAuthKeySet {
		t.Fatal("registration staged credentials or stopped the local service", status)
	}
	settings.HistoryCacheMiB++
	if err := service.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	if err := service.RegisterTSNetAuthKey(context.Background(), key); err == nil || !strings.Contains(err.Error(), "already in progress") {
		t.Fatal("duplicate enrollment was accepted", err)
	}
	close(finish)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("enrollment did not finish")
	}
	status := service.Status()
	if status.TSNet.State != "Registered" || !status.RestartRequired || !status.Running || status.TSNet.URL != "" || service.app != app || service.runner != runner {
		t.Fatal("registration activated an ingress or restarted active tasks", status)
	}
	stored, err := service.Store.Settings()
	if err != nil || stored.PublicURL != "" || stored.HistoryCacheMiB != settings.HistoryCacheMiB {
		t.Fatal("registration overwrote settings", err)
	}
	encoded, _ := json.Marshal([]any{stored, status})
	if strings.Contains(string(encoded), key) || status.TSNetAuthKeySet {
		t.Fatal("registration retained the Auth Key")
	}
	connection := newTestTailnetConnection(t)
	service.openTailnet = func(ctx context.Context, _ string, options tailnet.Options, report func(tailnet.Status)) (tailnetConnection, error) {
		if options.AuthKey != "" {
			t.Error("activation reused the consumed key instead of the saved identity")
		}
		return connection, nil
	}
	if err := service.Restart(); err != nil {
		t.Fatal(err)
	}
	status = waitTailnet(t, service, func(status ServiceStatus) bool { return status.TSNet.URL != "" })
	if status.RestartRequired || status.TSNet.State != "Running" {
		t.Fatal("explicit activation did not clear the restart notice", status)
	}
}

func TestTailnetImmediateRegistrationFailureIsRedactedAndCanRetry(t *testing.T) {
	t.Parallel()
	service, settings := settingsService(t)
	settings.TSNetEnabled = true
	if err := service.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	app := service.app
	key := testTailnetAuthKey()
	service.enrollTailnet = func(context.Context, string, tailnet.Options, func(tailnet.Status)) error {
		return fmt.Errorf("rejected %s", key)
	}
	err := service.RegisterTSNetAuthKey(context.Background(), key)
	if err == nil || strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), "[redacted]") {
		t.Fatal("failed registration disclosed credentials", err)
	}
	if status := service.Status(); !status.Running || status.TSNetAuthKeySet || status.TSNet.State != "Error" || strings.Contains(status.TSNet.Error, key) || service.app != app {
		t.Fatal("failed registration interrupted local tasks or retained key", status)
	}
	service.enrollTailnet = func(context.Context, string, tailnet.Options, func(tailnet.Status)) error { return nil }
	if err := service.RegisterTSNetAuthKey(context.Background(), key); err != nil {
		t.Fatal("failed registration could not retry", err)
	}
}

func TestTailnetImmediateRegistrationCancelsWhenDisabled(t *testing.T) {
	t.Parallel()
	service, settings := settingsService(t)
	settings.TSNetEnabled = true
	if err := service.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	service.enrollTailnet = func(ctx context.Context, _ string, _ tailnet.Options, _ func(tailnet.Status)) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	done := make(chan error, 1)
	key := testTailnetAuthKey()
	go func() { done <- service.RegisterTSNetAuthKey(context.Background(), key) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("registration did not start")
	}
	settings.TSNetEnabled = false
	if err := service.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "canceled") {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("disabling Tailscale did not cancel enrollment")
	}
	if status := service.Status(); !status.Running || status.TSNet.State != "Disabled" {
		t.Fatal("canceled enrollment changed active local service", status)
	}
}
