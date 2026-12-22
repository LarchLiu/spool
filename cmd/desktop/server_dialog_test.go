package main

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spool/relay"
)

func TestDesktopServerDialogReportsActualRelayPath(t *testing.T) {
	id, err := relay.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	broker, err := relay.NewServer(relay.ServerOptions{AdminToken: strings.Repeat("a", 32), DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { broker.Close() })
	public := httptest.NewServer(broker)
	t.Cleanup(public.Close)
	_, token, err := broker.CreateRegistration("Desktop path test")
	if err != nil {
		t.Fatal(err)
	}
	host, err := relay.NewHost(t.Context(), public.URL, token, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	host.OnStatus = func(status string) {
		if status == "connected" {
			select {
			case ready <- struct{}{}:
			default:
			}
		}
	}
	cfg, err := id.TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	lan := httptest.NewUnstartedServer(handler)
	lan.TLS = cfg
	lan.StartTLS()
	t.Cleanup(lan.Close)
	app := &http.Server{Handler: handler}
	served, stopped := make(chan struct{}), make(chan struct{})
	go func() { defer close(served); _ = app.Serve(tls.NewListener(host, cfg)) }()
	go func() { defer close(stopped); host.Run() }()
	t.Cleanup(func() {
		host.Close()
		app.Close()
		<-served
		<-stopped
		host.Wait()
	})
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("test relay did not connect")
	}
	code, err := (relay.Pairing{Version: 2, RelayURL: public.URL, PublicKey: id.PublicKey(), AccessToken: id.AccessToken}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	server := desktopServer{ID: "remote", Mode: "relay", Relay: code, Address: relay.Origin(id.ID()) + "/", Enabled: true, FederationRelay: true, FederationAccount: "account"}
	networks := newDesktopServerNetworks(t.TempDir())
	t.Cleanup(networks.close)
	var scans atomic.Int32
	networks.discoverLAN = func(_ context.Context, target string, found func([]string)) {
		if target != id.ID() {
			t.Errorf("discovered Relay ID %q, want %q", target, id.ID())
		}
		if scans.Add(1) == 1 {
			found([]string{lan.Listener.Addr().String()})
		}
	}
	chat := &desktopServerChat{status: "connected"}
	p := &panel{
		servers: desktopServers{Entries: []desktopServer{server}}, serverDialogID: server.ID,
		serverNetworks: networks, serverChats: map[string]*desktopServerChat{server.ID: chat},
	}
	if got := p.serverDialogSnapshot(); got.RelayPath != "" || len(networks.clients) != 0 {
		t.Fatal("reading the dialog started a transport", got)
	}
	if _, err := networks.client(server); err != nil {
		t.Fatal(err)
	}
	waitDesktopRelayDiscovery(t, networks, desktopNetworkKey(server))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if !networks.reachable(ctx, server) || p.serverDialogSnapshot().RelayPath != "lan" {
		t.Fatal("dialog did not report the verified LAN connection")
	}
	lan.Close()
	networks.networkChanged(server)
	waitDesktopRelayScanCount(t, &scans, 2)
	waitDesktopRelayDiscovery(t, networks, desktopNetworkKey(server))
	if got := p.serverDialogSnapshot().RelayPath; got != "" {
		t.Fatal("network change retained an old path", got)
	}
	if !networks.reachable(ctx, server) || p.serverDialogSnapshot().RelayPath != "relay" {
		t.Fatal("dialog did not report the relay fallback")
	}
	for _, status := range []string{"connecting", "error", "disconnected", "login", "connected"} {
		chat.status = status
		want := ""
		if status == "login" || status == "connected" {
			want = "relay"
		}
		if got := p.serverDialogSnapshot().RelayPath; got != want {
			t.Errorf("%s path = %q, want %q", status, got, want)
		}
	}
	for _, change := range []struct {
		name string
		edit func()
	}{
		{"disabled", func() { p.servers.Entries[0].Enabled = false }},
		{"failed", func() { chat.failed = true }},
		{"different connection", func() { p.servers.Entries[0].ConnectionID = "other" }},
		{"different account", func() { p.servers.Entries[0].FederationAccount = "other" }},
		{"different mode", func() { p.servers.Entries[0].Mode = "direct" }},
	} {
		p.servers.Entries[0], chat.failed = server, false
		change.edit()
		if got := p.serverDialogSnapshot().RelayPath; got != "" {
			t.Errorf("%s retained the previous route's path: %q", change.name, got)
		}
	}
	p.servers.Entries[0] = server
	networks.close()
	if got := p.serverDialogSnapshot().RelayPath; got != "" {
		t.Fatal("closed networks retained an old path", got)
	}
}

func TestDesktopServerDialogOpeningAndReloadInvalidateDelegationTarget(t *testing.T) {
	f := newDesktopServerDelegationFixture(t)
	p := f.panel
	id := p.serverDialogID
	target, err := p.serverDelegationTarget(id)
	if err != nil || !target.ready {
		t.Fatal("fixture target is not ready", err)
	}
	generation := p.serverDialogGeneration
	p.hideServerDialog()
	if p.serverDialogGeneration <= generation || p.serverDialogRequested || p.serverDialogOpen {
		t.Fatal("closing the dialog retained its opening")
	}
	generation = p.serverDialogGeneration
	p.requestServerDialog(id)
	p.serverDialogOpen = true
	if p.serverDialogGeneration <= generation || target.current(p) == nil {
		t.Fatal("same-server reopen reauthorized the previous opening")
	}
	target, err = p.serverDelegationTarget(id)
	if err != nil || target.current(p) != nil {
		t.Fatal("new opening did not authorize its own target", err)
	}
	generation = p.serverDialogGeneration
	if p.serverDialogDocumentNavigating("https://untrusted.example.test/servers.html") || p.serverDialogGeneration != generation || target.current(p) != nil {
		t.Fatal("a blocked external navigation changed the private opening")
	}
	if !p.serverDialogDocumentNavigating(p.serverDialogURL()) || p.serverDialogGeneration <= generation || target.current(p) == nil {
		t.Fatal("reloading the same private page retained an old delegation target")
	}
}
