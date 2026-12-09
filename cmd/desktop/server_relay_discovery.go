package main

import (
	"context"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/grandcat/zeroconf"
	"spool/relay"
)

const desktopRelayDiscoveryWindow = 5 * time.Second
const desktopRelayDiscoveryWait = time.Second

type desktopRelayDiscovery struct {
	cancel   context.CancelFunc
	ready    chan struct{}
	deadline time.Time
	once     sync.Once
}

func (d *desktopRelayDiscovery) release() { d.once.Do(func() { close(d.ready) }) }

// discoverDesktopRelayLAN reads short-lived DNS-SD advertisements. Their
// addresses are only dial candidates; Relay's pinned TLS identity authenticates
// the server before any application request is sent.
func discoverDesktopRelayLAN(parent context.Context, id string, found func([]string)) {
	resolver, err := zeroconf.NewResolver()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, desktopRelayDiscoveryWindow)
	defer cancel()
	entries := make(chan *zeroconf.ServiceEntry)
	if err := resolver.Browse(ctx, relay.ServiceType, "local.", entries); err != nil {
		cancel()
		for range entries {
		}
		return
	}
	collectDesktopRelayLAN(ctx, id, entries, found)
}

func collectDesktopRelayLAN(ctx context.Context, id string, entries <-chan *zeroconf.ServiceEntry, found func([]string)) {
	addresses := map[string]struct{}{}
	done := ctx.Done()
	for {
		select {
		case entry, ok := <-entries:
			if !ok {
				return
			}
			previous := len(addresses)
			for _, address := range desktopRelayLANAddresses(entry, id) {
				addresses[address] = struct{}{}
			}
			if len(addresses) != previous && ctx.Err() == nil {
				found(sortedRelayLANAddresses(addresses))
			}
		case <-done:
			// Keep draining until zeroconf closes the results channel. Its
			// dispatcher can be in the middle of sending a result at cancellation.
			done = nil
		}
	}
}

func desktopRelayLANAddresses(entry *zeroconf.ServiceEntry, id string) []string {
	if entry == nil || entry.Port < 1 || entry.Port > 65535 || id == "" {
		return nil
	}
	wantID := "id=" + id
	foundID := false
	for _, value := range entry.Text {
		if value == wantID {
			foundID = true
			break
		}
	}
	if !foundID {
		return nil
	}
	port := strconv.Itoa(entry.Port)
	addresses := make([]string, 0, len(entry.AddrIPv4)+len(entry.AddrIPv6))
	for _, candidate := range append(append([]net.IP(nil), entry.AddrIPv4...), entry.AddrIPv6...) {
		ip, ok := netip.AddrFromSlice(candidate)
		if !ok || !ip.IsPrivate() {
			continue
		}
		address := net.JoinHostPort(ip.Unmap().String(), port)
		if relay.ValidLANAddress(address) {
			addresses = append(addresses, address)
		}
	}
	sort.Strings(addresses)
	return compactStrings(addresses)
}

func sortedRelayLANAddresses(addresses map[string]struct{}) []string {
	result := make([]string, 0, len(addresses))
	for address := range addresses {
		result = append(result, address)
	}
	sort.Strings(result)
	if len(result) > 16 {
		result = result[:16]
	}
	return result
}

func compactStrings(values []string) []string {
	if len(values) < 2 {
		return values
	}
	result := values[:1]
	for _, value := range values[1:] {
		if value != result[len(result)-1] {
			result = append(result, value)
		}
	}
	return result
}
