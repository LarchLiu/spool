package main

import (
	"context"
	"time"
)

const desktopWorkspaceStaleAfter = 60 * time.Second
const desktopWorkspaceRecoveryInterval = 15 * time.Second

// Native scheduling supervises every authenticated page, including parked views
// whose JavaScript retry timers may be throttled. It never reloads a workspace
// or treats an unauthenticated HTTP probe as proof of a healthy signed-in socket.
func (p *panel) superviseDesktopWorkspace(server desktopServer, chat *desktopServerChat, now time.Time) {
	if chat.status == "error" && now.Sub(chat.lastRetry) >= desktopWorkspaceRecoveryInterval {
		p.retryDesktopServer(server.ID)
	}
	if !chat.workspaceRecoveryDue(now) {
		return
	}
	chat.lastRecovery = now
	if chat.status == "connected" {
		p.updateDesktopServerState(server.ID, "connecting")
	}
	if chat.view != nil {
		_ = desktopServerRecover.EmitPage(chat.view.Page(), true)
	}
}

func (chat *desktopServerChat) workspaceRecoveryDue(now time.Time) bool {
	return chat.authenticated && !chat.failed && !chat.renderFailed &&
		!chat.lastHeartbeat.IsZero() && now.Sub(chat.lastHeartbeat) >= desktopWorkspaceStaleAfter &&
		(chat.lastRecovery.IsZero() || now.Sub(chat.lastRecovery) >= desktopWorkspaceRecoveryInterval)
}

func (p *panel) recordDesktopServerHeartbeat(id string, now time.Time) {
	chat := p.serverChats[id]
	if chat == nil || !chat.authenticated || chat.failed || chat.renderFailed {
		return
	}
	chat.lastHeartbeat = now
	// Only a page with an initialized socket emits these receipts. A late HTTP
	// availability probe cannot restore green or change the selected workspace.
	if chat.pageStatus == "connected" {
		p.updateDesktopServerState(id, "connected")
	}
}

// Signed-out pages and initial load failures retain native availability probes.
func (p *panel) checkDesktopServerHealth() {
	if p.quitting || p.serverNetworks == nil {
		return
	}
	now := time.Now()
	p.checkDesktopFederationHealth(now)
	for id, chat := range p.serverChats {
		server, ok := p.servers.find(id)
		if !ok || !server.Enabled || chat.rendererRecovery.blocked(now) {
			continue
		}
		if chat.authenticated && !chat.failed {
			p.superviseDesktopWorkspace(server, chat, now)
			continue
		}
		if chat.pageStatus != "login" && chat.pageStatus != "error" || chat.healthChecking || now.Sub(chat.lastHealthCheck) < 15*time.Second {
			continue
		}
		chat.lastHealthCheck = time.Now()
		if id == localDesktopServer || server.ConnectionID == localDesktopServer {
			address, err := p.service.LocalWebURL()
			if err != nil {
				p.applyDesktopServerHealth(server, chat, chat.statusRevision, false)
				continue
			}
			server.Address, server.Mode = address, "direct"
		}
		chat.healthChecking = true
		revision := chat.statusRevision
		p.serverNetworks.run(func(lifetime context.Context) {
			ctx, cancel := context.WithTimeout(lifetime, 4*time.Second)
			reachable := p.serverNetworks.reachable(ctx, server)
			cancel()
			p.window.Update(func() { p.applyDesktopServerHealth(server, chat, revision, reachable) })
		})
	}
}

func (p *panel) applyDesktopServerHealth(server desktopServer, chat *desktopServerChat, revision uint64, reachable bool) {
	chat.healthChecking = false
	current, exists := p.servers.find(server.ID)
	if p.quitting || !exists || !current.Enabled || p.serverChats[server.ID] != chat || chat.rendererRecovery.blocked(time.Now()) || chat.authenticated && !chat.failed || chat.pageStatus != "login" && chat.pageStatus != "error" || chat.statusRevision != revision {
		return
	}
	if server.ID != localDesktopServer && server.ConnectionID != localDesktopServer && desktopNetworkKey(current) != desktopNetworkKey(server) {
		return
	}
	if reachable && (chat.pageStatus == "error" || chat.failed) {
		// Reachability cannot establish the account state. Reload the bundled
		// page to validate its saved session and start the authenticated socket.
		chat.failed = true
		if p.window != nil {
			if err := p.loadDesktopServerChat(server.ID, chat.address); err != nil {
				p.recordDesktopServerState(server.ID, "error")
			}
		}
		return
	}
	chat.healthFailed = !reachable
	status := "login"
	if !reachable {
		status = "error"
	}
	p.updateDesktopServerState(server.ID, status)
}
