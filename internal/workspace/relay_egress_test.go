package workspace

import (
	"encoding/json"
	"net"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func activateRelayForEgressTest(t *testing.T, s *Service, settings Settings, address, token string) Settings {
	t.Helper()
	settings.RelayURL, settings.RelayLANPort = address, reserveRelayPort(t, s)
	if err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterRelay(t.Context(), address, token); err != nil {
		t.Fatal(err)
	}
	settings.RelayEnabled = true
	if err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyServiceChanges("relay"); err != nil {
		t.Fatal(err)
	}
	waitTailnet(t, s, func(status ServiceStatus) bool { return status.Relay.State == "connected" })
	return settings
}

func requireRelayEgressOrigin(t *testing.T, s *Service, want string) {
	t.Helper()
	settings, err := s.Store.Settings()
	if err != nil || settings.RelayEgressOrigin != want {
		t.Fatalf("saved authorization = %q, want %q (read error: %v)", settings.RelayEgressOrigin, want, err)
	}
}

func TestRelayEgressConsentAppliesWithoutRestartAndRevokesImmediately(t *testing.T) {
	t.Setenv("SPOOL_RELAY_REGISTRATION_TOKEN", "")
	_, public, token := relayWebBroker(t)
	s, settings := settingsService(t)
	settings = activateRelayForEgressTest(t, s, settings, public.URL, token)
	host, app, runner := s.relay.host, s.app, s.runner
	if host.EgressEnabled() {
		t.Fatal("egress consent defaulted on")
	}
	// A stale click for another origin is rejected; equivalent casing and a
	// trailing slash still describe the same origin shown to the user.
	equivalent := strings.Replace(public.URL, "relay.localhost", "RELAY.LOCALHOST", 1) + "/"
	if err := s.SetRelayEgress("https://other.example.test", true); err == nil || host.EgressEnabled() {
		t.Fatal("stale consent applied to the saved origin", err)
	}
	for _, enabled := range []bool{true, false, true} {
		if err := s.SetRelayEgress(equivalent, enabled); err != nil {
			t.Fatal(err)
		}
		if host.EgressEnabled() != enabled || s.relay.host != host || s.app != app || s.runner != runner {
			t.Fatal("consent did not apply immediately or restarted the service")
		}
		if s.Status().RestartRequired {
			t.Fatal("consent requires an ingress restart")
		}
	}
	requireRelayEgressOrigin(t, s, public.URL)
	settings.RelayURL = equivalent
	if err := s.SaveSettings(settings); err != nil || !host.EgressEnabled() {
		t.Fatal("equivalent address or legacy full settings lost authorization", err)
	}
	requireRelayEgressOrigin(t, s, public.URL)
	settings.RelayEnabled = false
	if err := s.SaveSettings(settings); err != nil || host.EgressEnabled() {
		t.Fatal("disabling relay left egress active", err)
	}
	if err := s.SetRelayEgress(equivalent, false); err != nil {
		t.Fatal("consent could not be revoked while disabled", err)
	}
	if err := s.CancelServiceChanges("relay"); err != nil || host.EgressEnabled() {
		t.Fatal("cancelling the disable restored revoked consent", err)
	}
	requireRelayEgressOrigin(t, s, "")
	address, _ := s.LocalWebURL()
	requireServiceHealth(t, address)
}

func TestRelayEgressUsesUpdatedNetworkPolicy(t *testing.T) {
	t.Setenv("SPOOL_RELAY_REGISTRATION_TOKEN", "")
	broker, token := testRelayBroker(t)
	public := httptest.NewServer(broker)
	t.Cleanup(public.Close)
	s, settings := settingsService(t)
	activateRelayForEgressTest(t, s, settings, public.URL, token)
	host := s.relay.host
	const proxyAddress = "http://127.0.0.1:8889"
	if err := s.UpdateSettingsWithRelayEgress(func(next *Settings) error {
		next.ProxyEnabled, next.UseSystemProxy = true, false
		next.ProxyURL, next.NoProxy = proxyAddress, "localhost"
		return nil
	}, true); err != nil {
		t.Fatal(err)
	}
	if !host.EgressEnabled() || host.EgressProxy == nil {
		t.Fatal("authorization did not enable egress with the host proxy resolver")
	}
	proxy, err := host.EgressProxy(&url.URL{Scheme: "https", Host: "fcm.googleapis.com"})
	if err != nil || proxy == nil || proxy.String() != proxyAddress {
		t.Fatal("host did not resolve through the newly applied network policy", proxy, err)
	}
}

func TestRelayEgressRollbackUsesLatestSavedAuthorization(t *testing.T) {
	for _, changeOrigin := range []bool{false, true} {
		name := "same origin with revocation"
		if changeOrigin {
			name = "different origin with new consent"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("SPOOL_RELAY_REGISTRATION_TOKEN", "")
			firstBroker, firstToken := testRelayBroker(t)
			first := httptest.NewServer(firstBroker)
			t.Cleanup(first.Close)
			secondBroker, secondToken := testRelayBroker(t)
			second := httptest.NewServer(secondBroker)
			t.Cleanup(second.Close)
			s, settings := settingsService(t)
			settings = activateRelayForEgressTest(t, s, settings, first.URL, firstToken)
			if err := s.SetRelayEgress(first.URL, true); err != nil {
				t.Fatal(err)
			}
			if err := s.Restart(); err != nil {
				t.Fatal(err)
			}
			old := s.relay.host
			if !old.EgressEnabled() {
				t.Fatal("startup did not apply persisted consent")
			}
			wantSaved := ""
			if changeOrigin {
				settings.RelayEnabled, settings.RelayURL = false, second.URL
				if err := s.SaveSettings(settings); err != nil || old.EgressEnabled() {
					t.Fatal("changing the origin left the old host authorized", err)
				}
				requireRelayEgressOrigin(t, s, "")
				if err := s.RegisterRelay(t.Context(), second.URL, secondToken); err != nil {
					t.Fatal(err)
				}
				settings.RelayEnabled = true
				if err := s.SaveSettings(settings); err != nil {
					t.Fatal(err)
				}
				if err := s.SetRelayEgress(second.URL, true); err != nil || old.EgressEnabled() {
					t.Fatal("granting the new origin authorized the old host", err)
				}
				wantSaved = second.URL
			} else if err := s.SetRelayEgress(first.URL, false); err != nil || old.EgressEnabled() {
				t.Fatal("revocation failed", err)
			}
			conflict, err := net.Listen("tcp", ":0")
			if err != nil {
				t.Fatal(err)
			}
			defer conflict.Close()
			settings.RelayLANPort = conflict.Addr().(*net.TCPAddr).Port
			if err := s.SaveSettings(settings); err != nil {
				t.Fatal(err)
			}
			if err := s.ApplyServiceChanges("relay"); err == nil || !strings.Contains(err.Error(), "listen for secure LAN connections") {
				t.Fatal("expected an apply error from the port conflict", err)
			}
			if s.relay == nil || s.relay.host == old || s.relay.host.URL != first.URL || s.relay.host.EgressEnabled() {
				t.Fatal("rollback did not restore the old listener with egress disabled")
			}
			requireRelayEgressOrigin(t, s, wantSaved)
			if err := s.CancelServiceChanges("relay"); err != nil || s.relay.host.EgressEnabled() {
				t.Fatal("cancelling the pending listener restored the old consent", err)
			}
			requireRelayEgressOrigin(t, s, "")
			address, _ := s.LocalWebURL()
			requireServiceHealth(t, address)
		})
	}
}

func TestRelayEgressRequiresDedicatedConsent(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	const origin = "https://relay.example.test"
	_, err := store.db.Exec(`INSERT INTO settings(key,value) VALUES('server',?)`, `{"relay_url":"https://relay.example.test","relay_enabled":true,"relay_egress_enabled":true}`)
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{Store: store, networkProxyReady: true, networkProxy: DefaultSettings().proxyOptions()}
	settings, err := store.Settings()
	if err != nil || settings.allowsRelayEgress(origin) || settings.RelayEgressOrigin != "" {
		t.Fatal("legacy boolean was treated as authorization", settings, err)
	}
	settings.RelayEgressOrigin = origin
	for _, save := range []func() error{
		func() error { return store.SaveSettings(settings) },
		func() error { return s.SaveSettings(settings) },
		func() error {
			return s.UpdateSettings(func(v *Settings) error { v.RelayEgressOrigin = origin; return nil })
		},
	} {
		if err := save(); err != nil {
			t.Fatal(err)
		}
		requireRelayEgressOrigin(t, s, "")
	}
	data, err := json.Marshal(DefaultSettings())
	if err != nil || strings.Contains(string(data), "relay_egress") {
		t.Fatal("default settings include optional egress authorization", string(data), err)
	}
}
