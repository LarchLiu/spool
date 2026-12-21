package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

// 系统 HTTP 请求和设备 HTTP 请求均不携带账号 Cookie。
func (n *desktopServerNetworks) serverVersion(ctx context.Context, server desktopServer) string {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	stop := context.AfterFunc(n.ctx, cancel)
	defer stop()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(server.Address, "/")+"/api/version", nil)
	if err != nil {
		return ""
	}
	request.Header.Set("Accept", "application/json")
	var transport http.RoundTripper = http.DefaultTransport
	if server.Mode == "tailscale" || server.Mode == "relay" {
		transport = desktopNetworkTransport{n, server}
	}
	response, err := transport.RoundTrip(request)
	if err != nil {
		return ""
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return ""
	}
	var value struct {
		Version string `json:"version"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&value) != nil {
		return ""
	}
	return strings.TrimSpace(value.Version)
}

func (p *panel) serverDialogVersionTarget(id string) (desktopServer, bool) {
	if !p.serverDialogRequested || p.serverDialogID != id || id == "" || id == localDesktopServer || p.serverNetworks == nil {
		return desktopServer{}, false
	}
	snapshot := p.serverDialogSnapshot()
	return snapshot.Server, snapshot.Server.ID == id && snapshot.Active && (snapshot.Status == "connected" || snapshot.Status == "login")
}

func (s *desktopServerSettings) Version(ctx context.Context, id string) (string, error) {
	p := s.panel
	type source struct {
		server   desktopServer
		networks *desktopServerNetworks
	}
	value, err := serverDialogUI(ctx, p, func() (source, error) {
		server, ok := p.serverDialogVersionTarget(id)
		if !ok {
			return source{}, nil
		}
		return source{server, p.serverNetworks}, nil
	})
	if err != nil || value.networks == nil {
		return "", err
	}
	version := value.networks.serverVersion(ctx, value.server)
	return serverDialogUI(ctx, p, func() (string, error) {
		current, ok := p.serverDialogVersionTarget(id)
		if !ok || p.serverNetworks != value.networks || desktopNetworkKey(current) != desktopNetworkKey(value.server) {
			return "", nil
		}
		return version, nil
	})
}
