package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDesktopServerVersionUsesSelectedServerAndTreatsFailuresAsUnavailable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/version" {
			t.Errorf("request path = %q, want /api/version", r.URL.Path)
		}
		if r.Header.Get("Cookie") != "" {
			t.Error("version request unexpectedly included account cookies")
		}
		_, _ = w.Write([]byte(`{"version":" 1.2.3 "}`))
	}))
	defer server.Close()

	networks := newDesktopServerNetworks(t.TempDir())
	defer networks.close()
	profile := desktopServer{ID: "remote", Mode: "direct", Address: server.URL + "/", Enabled: true}
	if got := networks.serverVersion(context.Background(), profile); got != "1.2.3" {
		t.Fatalf("server version = %q, want 1.2.3", got)
	}

	profile.Address = "::invalid::"
	if got := networks.serverVersion(context.Background(), profile); got != "" {
		t.Fatalf("invalid server version = %q, want unavailable", got)
	}
}

func TestDesktopServerVersionTargetRequiresCurrentConnectedDialog(t *testing.T) {
	profile := desktopServer{ID: "remote", Mode: "direct", Address: "https://server.example", Enabled: true}
	networks := newDesktopServerNetworks(t.TempDir())
	defer networks.close()
	chat := &desktopServerChat{status: "connected"}
	p := &panel{
		servers:        desktopServers{Entries: []desktopServer{profile}},
		serverDialogID: profile.ID, serverDialogRequested: true,
		serverNetworks: networks, serverChats: map[string]*desktopServerChat{profile.ID: chat},
	}
	if _, ok := p.serverDialogVersionTarget(profile.ID); !ok {
		t.Fatal("connected current dialog was rejected")
	}
	if _, ok := p.serverDialogVersionTarget("other"); ok {
		t.Fatal("different dialog server was accepted")
	}
	p.serverDialogRequested = false
	if _, ok := p.serverDialogVersionTarget(profile.ID); ok {
		t.Fatal("hidden dialog was accepted")
	}
	p.serverDialogRequested = true
	chat.status = "connecting"
	if _, ok := p.serverDialogVersionTarget(profile.ID); ok {
		t.Fatal("connecting server was accepted")
	}
}
