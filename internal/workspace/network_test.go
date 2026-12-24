package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"spool/internal/netproxy"
	"spool/internal/tailnet"
)

func TestLocalOperationsCanRepairInvalidProxySettings(t *testing.T) {
	for name, open := range map[string]func(string) (*Service, error){"runtime": OpenService, "administration": OpenAdministration} {
		for _, disable := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/disable=%t", name, disable), func(t *testing.T) {
				store := testStore(t)
				// Simulate a saved policy which can no longer be prepared at startup.
				if _, err := store.db.Exec(`INSERT INTO settings VALUES('server','{"web_enabled":false,"proxy_url":"http://proxy.invalid:0"}')`); err != nil {
					t.Fatal(err)
				}
				service, err := open(store.Root())
				if err != nil {
					t.Fatal("saved proxy blocked local operations", err)
				}
				t.Cleanup(func() { _ = service.Close() })
				if err := service.Start(); err != nil {
					t.Fatal("saved proxy blocked local service startup", err)
				}
				response, err := http.Get("http://" + service.localAddress + "/")
				if err != nil {
					t.Fatal("saved proxy blocked the local UI", err)
				}
				response.Body.Close()
				target, _ := url.Parse("https://proxy-test.invalid")
				if proxy, err := netproxy.Resolve(target); err == nil || proxy != nil {
					t.Fatal("configuration recovery bypassed the failed proxy policy", proxy, err)
				}
				if _, err := netproxy.Environment(nil); err == nil {
					t.Fatal("network subprocesses bypassed the failed proxy policy")
				}
				settings, err := service.Store.Settings()
				if err != nil {
					t.Fatal(err)
				}
				settings.ProxyURL = "http://proxy.example:8889"
				settings.ProxyEnabled = !disable
				settings.NoProxy = "internal.example"
				if err := service.SaveSettings(settings); err != nil {
					t.Fatal("could not repair saved proxy", err)
				}
				if saved, err := service.Store.Settings(); err != nil || saved != settings {
					t.Fatal("proxy repair did not persist", saved, err)
				}
				proxy, err := netproxy.Resolve(target)
				if err != nil || disable && proxy != nil || !disable && (proxy == nil || proxy.String() != settings.ProxyURL) {
					t.Fatal("proxy repair did not restore the global policy", proxy, err)
				}
				if err := service.Close(); err != nil {
					t.Fatal(err)
				}
				service, err = OpenAdministration(store.Root())
				if err != nil {
					t.Fatal("repaired policy still blocked normal administration", err)
				}
			})
		}
	}
}

func TestSystemProxyWatcherRefreshesAfterProxyStartsAndSettingsChange(t *testing.T) {
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy", "REQUEST_METHOD"} {
		t.Setenv(key, "")
	}
	previous, err := netproxy.Prepare(context.Background(), netproxy.Options{})
	if err != nil {
		t.Fatal(err)
	}
	netproxy.Activate(previous)
	t.Cleanup(func() { netproxy.Activate(previous) })

	service := &Service{
		networkProxy:      netproxy.Options{Enabled: true, UseSystemProxy: true},
		networkProxyReady: true,
	}
	service.refreshSystemProxy(context.Background(), func(context.Context, netproxy.Options) (*netproxy.Policy, error) {
		return nil, fmt.Errorf("temporary system proxy discovery failure")
	})
	service.mu.Lock()
	ready, message := service.networkProxyReady, service.networkProxyError
	service.mu.Unlock()
	if !ready || message == "" {
		t.Fatal("transient discovery failure invalidated the active policy", ready, message)
	}
	proxyURL := "http://127.0.0.1:8889"
	policy, err := netproxy.Prepare(context.Background(), netproxy.Options{Enabled: true, ProxyURL: proxyURL})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	prepare := func(_ context.Context, options netproxy.Options) (*netproxy.Policy, error) {
		calls++
		if options != (netproxy.Options{Enabled: true, UseSystemProxy: true}) {
			return nil, fmt.Errorf("unexpected proxy mode: %+v", options)
		}
		if calls == 1 {
			return nil, fmt.Errorf("proxy not started")
		}
		return policy, nil
	}
	watch := func(ctx context.Context, notify func()) error {
		notify()
		notify()
		<-ctx.Done()
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	service.workers.Add(1)
	go func() {
		defer service.workers.Done()
		service.watchSystemProxyWith(ctx, watch, prepare)
		close(done)
	}()
	t.Cleanup(func() { cancel(); <-done })

	target, _ := url.Parse("https://push.example")
	deadline := time.Now().Add(time.Second)
	for {
		proxy, err := netproxy.Resolve(target)
		if err == nil && proxy != nil && proxy.String() == proxyURL {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("watcher did not apply the recovered system proxy", proxy, err)
		}
		time.Sleep(time.Millisecond)
	}
	service.mu.Lock()
	ready, message = service.networkProxyReady, service.networkProxyError
	service.mu.Unlock()
	if !ready || message != "" {
		t.Fatal("watcher did not recover proxy status", ready, message)
	}
}

func TestSystemProxyRefreshRejectsUnsupportedConfigurationAndRecovers(t *testing.T) {
	direct, err := netproxy.Prepare(t.Context(), netproxy.Options{})
	if err != nil {
		t.Fatal(err)
	}
	netproxy.Activate(direct)
	t.Cleanup(func() { netproxy.Activate(direct) })
	service := &Service{networkProxy: netproxy.Options{Enabled: true, UseSystemProxy: true}, networkProxyReady: true}
	unsupported := fmt.Errorf("%w: PAC is not supported", netproxy.ErrSystemProxyConfig)
	service.refreshSystemProxy(t.Context(), func(context.Context, netproxy.Options) (*netproxy.Policy, error) { return nil, unsupported })
	target, _ := url.Parse("https://push.example")
	if _, err := netproxy.Resolve(target); !errors.Is(err, netproxy.ErrSystemProxyConfig) {
		t.Fatal("unsupported system mode silently retained direct access", err)
	}
	if service.networkProxyReady {
		t.Fatal("unsupported policy was marked ready")
	}
	service.refreshSystemProxy(t.Context(), func(context.Context, netproxy.Options) (*netproxy.Policy, error) { return direct, nil })
	if proxy, err := netproxy.Resolve(target); err != nil || proxy != nil || !service.networkProxyReady {
		t.Fatal("watcher did not recover after supported settings returned", proxy, err)
	}
}

func TestSystemProxyWatcherOnlyRefreshesForEventsAndActiveSystemMode(t *testing.T) {
	service := &Service{}
	events := make(chan struct{})
	processed := make(chan struct{})
	prepared := make(chan struct{}, 1)
	watch := func(ctx context.Context, notify func()) error {
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-events:
				notify()
				processed <- struct{}{}
			}
		}
	}
	prepare := func(context.Context, netproxy.Options) (*netproxy.Policy, error) {
		prepared <- struct{}{}
		return nil, fmt.Errorf("temporary discovery failure")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); service.watchSystemProxyWith(ctx, watch, prepare) }()
	t.Cleanup(func() { cancel(); <-done })
	for _, options := range []netproxy.Options{{}, {Enabled: true, ProxyURL: "http://custom:8889"}, {Enabled: true, UseSystemProxy: true}, {}} {
		service.mu.Lock()
		service.networkProxy = options
		service.mu.Unlock()
		events <- struct{}{}
		<-processed
		select {
		case <-prepared:
			if !options.UseSystemProxy {
				t.Fatal("inactive system mode performed discovery")
			}
		default:
			if options.UseSystemProxy {
				t.Fatal("system proxy event was not handled")
			}
		}
	}
}

func TestSystemProxyWatcherReestablishesFailedSubscription(t *testing.T) {
	service := &Service{}
	attempts := 0
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	watch := func(context.Context, func()) error {
		attempts++
		if attempts == 1 {
			return fmt.Errorf("temporary subscription failure")
		}
		return nil
	}
	service.watchSystemProxyWith(ctx, watch, nil)
	if attempts != 2 {
		t.Fatalf("subscription attempts = %d; want 2", attempts)
	}
}

func TestSystemProxyRefreshDiscardsStaleSnapshotWithoutHoldingServiceLock(t *testing.T) {
	service := &Service{networkProxy: netproxy.Options{Enabled: true, UseSystemProxy: true}}
	started, resume, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		service.refreshSystemProxy(context.Background(), func(context.Context, netproxy.Options) (*netproxy.Policy, error) {
			close(started)
			<-resume
			return nil, fmt.Errorf("stale discovery failure")
		})
	}()
	<-started
	service.mu.Lock()
	service.networkProxyRevision++
	service.networkProxyError = "current status"
	service.mu.Unlock()
	close(resume)
	<-done
	if service.networkProxyError != "current status" {
		t.Fatal("stale snapshot replaced current proxy status", service.networkProxyError)
	}
}

func TestRuntimeAndAdministrationApplyValidProxy(t *testing.T) {
	for _, open := range []func(string) (*Service, error){OpenService, OpenAdministration} {
		store := testStore(t)
		settings := DefaultSettings()
		settings.ProxyURL = "http://proxy.example:8889"
		settings.NoProxy = "internal.example"
		if err := store.SaveSettings(settings); err != nil {
			t.Fatal(err)
		}
		service, err := open(store.Root())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = service.Close() })
		target, _ := url.Parse("https://proxy-test.invalid")
		if proxy, err := netproxy.Resolve(target); err != nil || proxy == nil || proxy.String() != settings.ProxyURL {
			t.Fatal("valid saved proxy was not applied globally", proxy, err)
		}
		target, _ = url.Parse("https://internal.example")
		if proxy, err := netproxy.Resolve(target); err != nil || proxy != nil {
			t.Fatal("saved proxy bypass rules did not apply", proxy, err)
		}
	}
}

func TestCustomProxySavesAndAppliesWithoutInterruptingService(t *testing.T) {
	service, settings := settingsService(t)
	app, runner := service.app, service.runner
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "spool-custom-proxy.invalid" {
			t.Errorf("unexpected proxy target %q", r.URL.Host)
		}
		_, _ = io.WriteString(w, "custom proxy reached")
	}))
	t.Cleanup(proxy.Close)
	t.Cleanup(http.DefaultClient.CloseIdleConnections)
	settings.ProxyURL, settings.NoProxy = "  "+proxy.URL+"  ", "  internal.example,192.168.0.0/16  "
	if err := service.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	saved, err := service.Store.Settings()
	if err != nil || saved.ProxyURL != proxy.URL || saved.NoProxy != strings.TrimSpace(settings.NoProxy) {
		t.Fatal("custom proxy settings did not persist or trim whitespace", saved, err)
	}
	response, err := http.Get("http://spool-custom-proxy.invalid/check")
	if err != nil {
		t.Fatal("saved proxy did not apply immediately", err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || string(body) != "custom proxy reached" {
		t.Fatal(string(body), err)
	}
	for _, target := range []string{"https://internal.example", "https://192.168.1.2", "http://127.0.0.1:8787"} {
		u, _ := url.Parse(target)
		if proxy, err := netproxy.Resolve(u); err != nil || proxy != nil {
			t.Fatal("proxy bypass did not apply", proxy, err)
		}
	}
	settings.ProxyURL = "http://user:private-password@proxy.invalid/unsupported-path"
	if err := service.SaveSettings(settings); err == nil || strings.Contains(err.Error(), "private-password") {
		t.Fatal("invalid proxy accepted or error disclosed credentials", err)
	}
	if current, _ := service.Store.Settings(); current != saved {
		t.Fatal("invalid proxy changed persisted settings")
	}
	if status := service.Status(); status.RestartRequired || !status.Running || service.app != app || service.runner != runner {
		t.Fatal("proxy save interrupted the HTTP service", status)
	}
	settings = saved
	settings.ProxyEnabled = false
	if err := service.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	target, _ := url.Parse("https://spool-custom-proxy.invalid")
	if proxy, err := netproxy.Resolve(target); err != nil || proxy != nil {
		t.Fatal("master switch did not force direct connections", proxy, err)
	}
	disabled, err := service.Store.Settings()
	if err != nil || disabled.ProxyEnabled || disabled.ProxyURL != saved.ProxyURL || disabled.NoProxy != saved.NoProxy {
		t.Fatal("disabling proxy discarded custom values", disabled, err)
	}
	settings.ProxyEnabled = true
	if err := service.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	if proxy, err := netproxy.Resolve(target); err != nil || proxy == nil || proxy.String() != saved.ProxyURL {
		t.Fatal("re-enabling proxy did not restore the saved URL", proxy, err)
	}
	settings.ProxyURL, settings.NoProxy = "", ""
	if err := service.SaveSettings(settings); err != nil {
		t.Fatal("custom proxy settings could not be cleared", err)
	}
}

func TestProxyChangesOnlyMarkActiveTailnetForExplicitRestart(t *testing.T) {
	service, settings := settingsService(t)
	connection := newTestTailnetConnection(t)
	settings = enableTestTailnet(t, service, settings, func(context.Context, string, tailnet.Options, func(tailnet.Status)) (tailnetConnection, error) {
		return connection, nil
	})
	waitTailnet(t, service, func(status ServiceStatus) bool { return status.TSNet.URL != "" })
	app := service.app
	for _, next := range []Settings{
		func() Settings { next := settings; next.ProxyEnabled = false; return next }(),
		func() Settings { next := settings; next.ProxyURL = "http://127.0.0.1:8889"; return next }(),
		func() Settings { next := settings; next.NoProxy = "internal.example"; return next }(),
	} {
		if err := service.SaveSettings(next); err != nil {
			t.Fatal(err)
		}
		if status := service.Status(); !status.RestartRequired || status.TSNet.URL == "" || service.app != app {
			t.Fatal("proxy edit did not mark tailnet for restart or interrupted it", status)
		}
		if err := service.SaveSettings(settings); err != nil {
			t.Fatal(err)
		}
		if service.Status().RestartRequired {
			t.Fatal("reverting proxy changes did not clear the restart notice")
		}
	}
	settings.ProxyEnabled = false
	if err := service.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	connection = newTestTailnetConnection(t)
	if err := service.Restart(); err != nil {
		t.Fatal(err)
	}
	waitTailnet(t, service, func(status ServiceStatus) bool { return status.TSNet.URL != "" })
	settings.ProxyURL, settings.NoProxy = "http://127.0.0.1:9999", "internal.example"
	settings.UseSystemProxy = true
	if err := service.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	if service.Status().RestartRequired {
		t.Fatal("editing inactive proxy settings requested a tailnet restart")
	}
}

func TestProxySettingsMigrateAndPersistModes(t *testing.T) {
	store := testStore(t)
	// Older settings have no master switch; preserve their environment behavior.
	if _, err := store.db.Exec(`INSERT INTO settings VALUES('server','{"use_system_proxy":true}')`); err != nil {
		t.Fatal(err)
	}
	settings, err := store.Settings()
	if err != nil || !settings.ProxyEnabled || !settings.UseSystemProxy {
		t.Fatal("older settings lost proxy behavior", settings, err)
	}
	settings.ProxyEnabled = false
	settings.ProxyURL, settings.NoProxy = "http://user:secret@proxy.example:8889", "internal.example"
	if err := store.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Settings()
	if err != nil || saved != settings {
		t.Fatal("proxy settings did not round trip", err)
	}
	if options := saved.proxyOptions(); options != (netproxy.Options{}) {
		t.Fatal("disabled settings leaked an active proxy option")
	}
	saved.ProxyEnabled = true
	if options := saved.proxyOptions(); options != (netproxy.Options{Enabled: true, UseSystemProxy: true}) {
		t.Fatal("system mode did not ignore the saved custom fields")
	}
}
