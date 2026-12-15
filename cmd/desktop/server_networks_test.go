package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/grandcat/zeroconf"
	"spool/internal/workspace"
	"spool/relay"
)

func TestDesktopRelayFirstRequestUsesDiscoveredLAN(t *testing.T) {
	id, err := relay.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	var relayRequests atomic.Int32
	broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		relayRequests.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(broker.Close)
	cfg, err := id.TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	lan := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	lan.TLS = cfg
	lan.StartTLS()
	t.Cleanup(lan.Close)
	code, err := (relay.Pairing{Version: 2, RelayURL: broker.URL, PublicKey: id.PublicKey(), AccessToken: id.AccessToken}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	server := desktopServer{ID: "remote", Mode: "relay", Relay: code, Address: relay.Origin(id.ID()) + "/", FederationRelay: true, FederationAccount: "account"}
	networks := newDesktopServerNetworks(t.TempDir())
	t.Cleanup(networks.close)
	networks.discoverLAN = func(ctx context.Context, target string, found func([]string)) {
		if target != id.ID() {
			t.Errorf("discovered Relay ID %q, want %q", target, id.ID())
		}
		timer := time.NewTimer(50 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
			found([]string{lan.Listener.Addr().String()})
			// Keep the scan open after reporting a candidate, like production.
			<-ctx.Done()
		case <-ctx.Done():
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	// Exercise the first production request, without warming up the client or
	// waiting for discovery in the test before dialing.
	if !networks.reachable(ctx, server) || networks.relayPath(server) != "lan" {
		t.Fatal("first request did not use the discovered LAN server")
	}
	if got := relayRequests.Load(); got != 0 {
		t.Fatalf("first request contacted the unavailable Relay %d times", got)
	}
}

func TestDesktopRelayDiscoveryPublishesBeforeScanFinishes(t *testing.T) {
	id := strings.Repeat("a", 52)
	ctx, cancel := context.WithCancel(t.Context())
	entries := make(chan *zeroconf.ServiceEntry)
	published := make(chan []string, 2)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		collectDesktopRelayLAN(ctx, id, entries, func(addresses []string) { published <- addresses })
	}()
	stop := sync.OnceFunc(func() {
		cancel()
		close(entries)
		<-stopped
	})
	t.Cleanup(stop)
	send := func(entry *zeroconf.ServiceEntry) {
		t.Helper()
		select {
		case entries <- entry:
		case <-time.After(3 * time.Second):
			t.Fatal("discovery stopped consuming advertisements")
		}
	}
	for _, ip := range []string{"192.168.1.5", "192.168.1.6"} {
		send(&zeroconf.ServiceEntry{Port: 10095, Text: []string{"id=" + id}, AddrIPv4: []net.IP{net.ParseIP(ip)}})
		select {
		case addresses := <-published:
			if want := net.JoinHostPort(ip, "10095"); addresses[len(addresses)-1] != want {
				t.Fatalf("did not publish new LAN candidate %q: %v", want, addresses)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("LAN candidate was held until the scan ended")
		}
	}
	// A result already being dispatched by zeroconf must still be drained after
	// cancellation so its dispatcher can close the entries channel.
	cancel()
	send(&zeroconf.ServiceEntry{Port: 10095, Text: []string{"id=" + id}, AddrIPv4: []net.IP{net.ParseIP("192.168.1.7")}})
	stop()
	select {
	case addresses := <-published:
		t.Fatalf("published a canceled discovery result: %v", addresses)
	default:
	}
}

func TestDesktopRelayDiscoveryWaitBoundsAndCancellation(t *testing.T) {
	for _, action := range []string{"fallback", "cancel request", "close networks"} {
		t.Run(action, func(t *testing.T) {
			id, err := relay.NewIdentity()
			if err != nil {
				t.Fatal(err)
			}
			var relayRequests atomic.Int32
			broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				relayRequests.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			t.Cleanup(broker.Close)
			code, err := (relay.Pairing{Version: 2, RelayURL: broker.URL, PublicKey: id.PublicKey(), AccessToken: id.AccessToken}).Encode()
			if err != nil {
				t.Fatal(err)
			}
			server := desktopServer{ID: "remote", Mode: "relay", Relay: code, Address: relay.Origin(id.ID()) + "/", FederationRelay: true, FederationAccount: "account"}
			networks := newDesktopServerNetworks(t.TempDir())
			t.Cleanup(networks.close)
			started := make(chan struct{})
			networks.discoverLAN = func(ctx context.Context, _ string, _ func([]string)) {
				close(started)
				<-ctx.Done()
			}
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.Address+"healthz", nil)
			if err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			finished := make(chan struct{})
			begin := time.Now()
			go func() {
				defer close(finished)
				response, err := (desktopNetworkTransport{networks, server}).RoundTrip(request)
				if response != nil {
					response.Body.Close()
				}
				result <- err
			}()
			t.Cleanup(func() { cancel(); networks.close(); <-finished })
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("first request did not start discovery")
			}
			switch action {
			case "cancel request":
				cancel()
			case "close networks":
				networks.close()
			}
			select {
			case err := <-result:
				if action == "fallback" {
					if err == nil || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil || relayRequests.Load() != 1 {
						t.Fatalf("discovery did not fall back within the request deadline: %v, Relay requests %d", err, relayRequests.Load())
					}
					if elapsed := time.Since(begin); elapsed < desktopRelayDiscoveryWait {
						t.Fatalf("Relay was tried before the discovery grace period: %v", elapsed)
					}
				} else if !errors.Is(err, context.Canceled) || relayRequests.Load() != 0 {
					t.Fatalf("canceled discovery started a request: %v, Relay requests %d", err, relayRequests.Load())
				}
			case <-time.After(3 * time.Second):
				t.Fatal("discovery blocked the request")
			}
		})
	}
}

func TestDesktopRelayDiscoveryClosedBeforeWaitReturnsCancellation(t *testing.T) {
	networks := newDesktopServerNetworks(t.TempDir())
	t.Cleanup(networks.close)
	// close 会清除 discovery；请求尚未进入等待时，也必须看到网络生命周期已取消。
	networks.close()
	server := desktopServer{ID: "remote", Mode: "relay"}
	if err := networks.waitRelayDiscovery(t.Context(), server, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("closed discovery returned %v, want context.Canceled", err)
	}
}

func TestDesktopRelayDiscoveryAcceptsOnlyMatchingPrivateAdvertisement(t *testing.T) {
	entry := &zeroconf.ServiceEntry{
		Port:     10095,
		Text:     []string{"v=1", "id=" + strings.Repeat("a", 52)},
		AddrIPv4: []net.IP{net.ParseIP("192.168.1.5"), net.ParseIP("203.0.113.5")},
		AddrIPv6: []net.IP{net.ParseIP("fd00::5"), net.ParseIP("fe80::5")},
	}
	id := strings.Repeat("a", 52)
	got := desktopRelayLANAddresses(entry, id)
	want := []string{"192.168.1.5:10095", "[fd00::5]:10095"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LAN candidates = %v, want %v", got, want)
	}
	if got := desktopRelayLANAddresses(entry, strings.Repeat("b", 52)); len(got) != 0 {
		t.Fatalf("accepted another server's advertisement: %v", got)
	}
	entry.Port = 65536
	if got := desktopRelayLANAddresses(entry, id); len(got) != 0 {
		t.Fatalf("accepted an invalid listener port: %v", got)
	}
}

func TestDesktopServersUseCanonicalWorkspaceStorage(t *testing.T) {
	working, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(working, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	service, err := workspace.OpenService(relative)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	profiles, err := defaultDesktopServers().save(desktopServer{Direct: "https://home.example", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	profiles.Selected = profiles.Entries[1].ID
	path := filepath.Join(service.Store.Root(), "desktop-servers.json")
	if err := writeDesktopServers(path, profiles); err != nil {
		t.Fatal(err)
	}
	p := &panel{service: service}
	if err := p.prepareDesktopServers(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.serverNetworks.close)
	t.Cleanup(p.serverGateway.close)
	if p.servers.Selected != profiles.Selected || p.serversPath != path {
		t.Fatal("relative data directory did not restore its server profiles", p.servers, p.serversPath)
	}
	for _, mode := range []string{"tailscale", "relay"} {
		directory := p.serverNetworks.directory(profiles.Selected, mode)
		want := filepath.Join(service.Store.Root(), "desktop-connections", profiles.Selected, mode)
		if !filepath.IsAbs(directory) || directory != want {
			t.Fatalf("%s native storage = %q, want canonical absolute directory %q", mode, directory, want)
		}
	}
}

func TestDesktopServerNetworksCloseCancelsAndWaitsForOwnedWork(t *testing.T) {
	networks := newDesktopServerNetworks(t.TempDir())
	t.Cleanup(networks.close)
	started, stopped := make(chan struct{}), make(chan struct{})
	networks.run(func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		close(stopped)
	})
	<-started
	closed := make(chan struct{})
	go func() { networks.close(); close(closed) }()
	select {
	case <-closed:
		select {
		case <-stopped:
		default:
			t.Fatal("close returned before owned work stopped")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("close did not cancel owned work")
	}
	if _, err := networks.client(desktopServer{ID: "server-1234", Mode: "tailscale", Address: "https://home.example.ts.net/"}); err == nil {
		t.Fatal("closed networks started a new node")
	}
	networks.run(func(context.Context) { t.Error("closed networks accepted new work") })
}

func waitDesktopRelayDiscovery(t *testing.T, networks *desktopServerNetworks, key string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		networks.mu.Lock()
		pending := networks.discovery[key] != nil
		networks.mu.Unlock()
		if !pending {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("Relay discovery did not finish")
}

func waitDesktopRelayScanCount(t *testing.T, scans *atomic.Int32, want int32) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for scans.Load() < want && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := scans.Load(); got < want {
		t.Fatalf("Relay discovery ran %d times, want at least %d", got, want)
	}
}
