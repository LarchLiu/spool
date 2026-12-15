package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"spool/android/transport/spoolnet"
)

// Reuse Android's pinned tsnet dialer, relay pairing, device trust and admission
// rotation. Each desktop profile owns separate node and device directories.
type desktopServerNetworks struct {
	mu          sync.Mutex
	root        string
	closed      bool
	clients     map[string]*spoolnet.Client
	discovery   map[string]*desktopRelayDiscovery
	discoverLAN func(context.Context, string, func([]string))
	revision    atomic.Uint64
	ctx         context.Context
	cancel      context.CancelFunc
	workers     sync.WaitGroup
}

func newDesktopServerNetworks(root string) *desktopServerNetworks {
	ctx, cancel := context.WithCancel(context.Background())
	return &desktopServerNetworks{root: root, ctx: ctx, cancel: cancel, discoverLAN: discoverDesktopRelayLAN}
}

func (n *desktopServerNetworks) run(fn func(context.Context)) {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return
	}
	n.workers.Add(1)
	n.mu.Unlock()
	go func() { defer n.workers.Done(); fn(n.ctx) }()
}

func desktopNetworkKey(server desktopServer) string {
	key := server.connectionID() + "\x00" + server.Mode + "\x00" + server.Address + "\x00" + server.Relay
	if server.FederationRelay {
		key += "\x00federation-relay\x00" + server.FederationAccount
	}
	return key
}

func (server desktopServer) connectionID() string {
	if server.ConnectionID != "" {
		return server.ConnectionID
	}
	return server.ID
}

func (n *desktopServerNetworks) directory(id, mode string) string {
	return filepath.Join(n.root, id, mode)
}

func (n *desktopServerNetworks) client(server desktopServer) (*spoolnet.Client, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return nil, errors.New("server connections are closed")
	}
	key := desktopNetworkKey(server)
	if client := n.clients[key]; client != nil {
		return client, nil
	}
	for previous, client := range n.clients {
		if strings.HasPrefix(previous, server.connectionID()+"\x00"+server.Mode+"\x00") {
			n.cancelRelayDiscoveryLocked(previous)
			_ = client.Close()
			delete(n.clients, previous)
		}
	}
	var client *spoolnet.Client
	var err error
	switch server.Mode {
	case "tailscale":
		client, err = spoolnet.NewClientForDevice(n.directory(server.connectionID(), "tailscale"), server.Address, "Desktop")
	case "relay":
		if server.FederationRelay {
			client, err = spoolnet.NewFederationRelayClient(filepath.Join(n.directory(server.ID, "federation-relay"), server.FederationAccount), server.Relay)
		} else {
			client, err = spoolnet.NewRelayClient(n.directory(server.connectionID(), "relay"), server.Relay)
		}
	default:
		return nil, errors.New("native transport is only used for Tailscale and Relay")
	}
	if err != nil {
		return nil, err
	}
	if n.clients == nil {
		n.clients = make(map[string]*spoolnet.Client)
	}
	n.clients[key] = client
	if server.Mode == "relay" {
		n.startRelayDiscoveryLocked(key, desktopRelayServerID(server), client)
	}
	return client, nil
}

func (n *desktopServerNetworks) startRelayDiscoveryLocked(key, id string, client *spoolnet.Client) {
	if id == "" || n.closed || client == nil || n.discoverLAN == nil {
		return
	}
	n.cancelRelayDiscoveryLocked(key)
	ctx, cancel := context.WithCancel(n.ctx)
	run := &desktopRelayDiscovery{cancel: cancel, ready: make(chan struct{}), deadline: time.Now().Add(desktopRelayDiscoveryWait)}
	if n.discovery == nil {
		n.discovery = make(map[string]*desktopRelayDiscovery)
	}
	n.discovery[key] = run
	n.workers.Add(1)
	discover := n.discoverLAN
	go func() {
		defer n.workers.Done()
		defer cancel()
		defer run.release()
		discover(ctx, id, func(addresses []string) {
			n.mu.Lock()
			defer n.mu.Unlock()
			if !n.closed && n.clients[key] == client && n.discovery[key] == run && ctx.Err() == nil && len(addresses) != 0 {
				if err := client.SetLANAddresses(strings.Join(addresses, ",")); err == nil {
					run.release()
				}
			}
		})
		n.mu.Lock()
		if n.discovery[key] == run {
			delete(n.discovery, key)
		}
		n.mu.Unlock()
	}()
}

func (n *desktopServerNetworks) cancelRelayDiscoveryLocked(key string) {
	if run := n.discovery[key]; run != nil {
		run.cancel()
		run.release()
		delete(n.discovery, key)
	}
}

// Give a new scan a bounded chance to supply LAN candidates before the first
// request dials. All concurrent requests share the scan's deadline, and later
// discoveries can still update future connections without replaying a request.
func (n *desktopServerNetworks) waitRelayDiscovery(ctx context.Context, server desktopServer, client *spoolnet.Client) error {
	n.mu.Lock()
	key := desktopNetworkKey(server)
	run := n.discovery[key]
	current := n.clients[key] == client
	n.mu.Unlock()
	// 关闭时会清除 discovery，不能在缺少扫描记录时跳过生命周期取消。
	if err := n.ctx.Err(); err != nil {
		return err
	}
	if run == nil || !current {
		return ctx.Err()
	}
	timer := time.NewTimer(max(time.Until(run.deadline), 0))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-n.ctx.Done():
		return n.ctx.Err()
	case <-run.ready:
	case <-timer.C:
	}
	if err := n.ctx.Err(); err != nil {
		return err
	}
	return ctx.Err()
}

// Read the existing Relay dialer's verified path without starting a connection
// or probing the network from the UI thread. Relay ConnectionInfo is local-only.
func (n *desktopServerNetworks) relayPath(server desktopServer) string {
	if n == nil || server.Mode != "relay" {
		return ""
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	client := n.clients[desktopNetworkKey(server)]
	if n.closed || client == nil {
		return ""
	}
	value, err := client.ConnectionInfo()
	var info struct {
		Path string `json:"path"`
	}
	if err != nil || json.Unmarshal([]byte(value), &info) != nil || info.Path != "lan" && info.Path != "relay" {
		return ""
	}
	return info.Path
}

func (n *desktopServerNetworks) retain(profiles desktopServers, revision uint64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed || revision != n.revision.Load() {
		return
	}
	keep := map[string]bool{}
	for _, server := range profiles.Entries {
		if server.Enabled {
			for _, mode := range []string{"direct", "tailscale", "relay"} {
				connection := server.connection(mode)
				if connection.Address != "" {
					keep[desktopNetworkKey(connection)] = true
				}
			}
		}
	}
	for key, client := range n.clients {
		if !keep[key] {
			n.cancelRelayDiscoveryLocked(key)
			_ = client.Close()
			delete(n.clients, key)
		}
	}
}

func (n *desktopServerNetworks) update(profiles desktopServers) {
	revision := n.revision.Add(1)
	n.run(func(context.Context) { n.retain(profiles, revision) })
}

func (n *desktopServerNetworks) networkChanged(server desktopServer) {
	n.run(func(context.Context) {
		n.mu.Lock()
		key := desktopNetworkKey(server)
		client := n.clients[key]
		if client != nil && server.Mode == "relay" {
			n.cancelRelayDiscoveryLocked(key)
			_ = client.SetLANAddresses("")
			n.startRelayDiscoveryLocked(key, desktopRelayServerID(server), client)
		}
		n.mu.Unlock()
		if client != nil {
			client.NetworkChanged()
		}
	})
}

func (n *desktopServerNetworks) close() {
	n.mu.Lock()
	n.closed = true
	if n.cancel != nil {
		n.cancel()
	}
	for key, client := range n.clients {
		n.cancelRelayDiscoveryLocked(key)
		_ = client.Close()
		delete(n.clients, key)
	}
	n.mu.Unlock()
	n.workers.Wait()
}

type desktopNetworkTransport struct {
	networks *desktopServerNetworks
	server   desktopServer
}

func (t desktopNetworkTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	client, err := t.networks.client(t.server)
	if err != nil {
		return nil, err
	}
	if t.server.Mode == "relay" {
		if err := t.networks.waitRelayDiscovery(r.Context(), t.server, client); err != nil {
			return nil, err
		}
	}
	return client.RoundTrip(r)
}

func (n *desktopServerNetworks) reachable(ctx context.Context, server desktopServer) bool {
	request, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(server.Address, "/")+"/healthz", nil)
	if err != nil {
		return false
	}
	var transport http.RoundTripper = http.DefaultTransport
	if server.Mode == "tailscale" || server.Mode == "relay" {
		transport = desktopNetworkTransport{n, server}
	}
	response, err := transport.RoundTrip(request)
	if err != nil {
		return false
	}
	response.Body.Close()
	return response.StatusCode == http.StatusOK
}
