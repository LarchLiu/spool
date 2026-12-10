package agent

import (
	"context"
	"fmt"
	"time"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

const libraryMCPCheckTimeout = 10 * time.Second

func (p *agentProcess) hasLibraryMCPs() bool {
	return p.library != nil && len(p.library.servers) != 0
}

// 原生启动诊断可能包含 MCP 配置、headers 和进程环境，不能放入返回对话的错误。
func (p *agentProcess) libraryMCPStartupError(backend chatmodel.Backend, err error) error {
	if !p.hasLibraryMCPs() {
		return err
	}
	return fmt.Errorf("Could not initialize %s with bound Library MCPs; update the CLI or check their configuration and policy; no message was sent", backend.Label())
}

func libraryMCPError(backend chatmodel.Backend, entry library.Entry, reason string) error {
	return fmt.Errorf("Library MCP %q %s in %s; no message was sent", entry.Name, reason, backend.Label())
}

func waitLibraryMCP(ctx context.Context) error {
	timer := time.NewTimer(50 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Claude 的 mcp_status 返回当前进程的 pending/connected/failed 状态。
// 在同一快照中检查全部绑定，复用进程时也重新检查。
func (p *agentProcess) validateClaudeLibraryMCPs(ctx context.Context) error {
	if !p.hasLibraryMCPs() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, libraryMCPCheckTimeout)
	defer cancel()
	for {
		status, err := p.claudeControl(ctx, map[string]any{"subtype": "mcp_status"})
		rows, ok := status["mcpServers"].([]any)
		if err != nil || !ok {
			return p.libraryMCPStartupError(chatmodel.BackendClaude, err)
		}
		wanted := map[string]bool{}
		for _, name := range p.library.mcpNames {
			wanted[name] = true
		}
		servers := map[string]map[string]any{}
		for _, raw := range rows {
			row, _ := raw.(map[string]any)
			name := stringValue(row["name"])
			if !wanted[name] {
				continue
			}
			if _, duplicate := servers[name]; duplicate {
				return p.libraryMCPStartupError(chatmodel.BackendClaude, nil)
			}
			servers[name] = row
		}
		var pending *library.Entry
		for _, entry := range p.library.servers {
			name := p.library.mcpNames[entry.ID]
			row := servers[name]
			if name == "" || row == nil {
				return libraryMCPError(chatmodel.BackendClaude, entry, "was not acknowledged; update the CLI or check its policy")
			}
			switch row["status"] {
			case "connected":
			case "pending":
				value := entry
				pending = &value
			case "failed":
				return libraryMCPError(chatmodel.BackendClaude, entry, "failed to connect; check its configuration and policy")
			case "needs-auth":
				return libraryMCPError(chatmodel.BackendClaude, entry, "requires authentication")
			case "disabled":
				return libraryMCPError(chatmodel.BackendClaude, entry, "is disabled by the CLI or policy")
			default:
				return libraryMCPError(chatmodel.BackendClaude, entry, "has no verifiable native connection status; update the CLI or check its policy")
			}
		}
		if pending == nil {
			return nil
		}
		if waitLibraryMCP(ctx) != nil {
			return libraryMCPError(chatmodel.BackendClaude, *pending, "did not finish connecting; check its configuration and policy")
		}
	}
}

// Codex 的具名状态请求复用 thread 的原生 MCP 连接，不建立独立探测连接或只查配置。
// 必须提供 runtimeStatus；缺少它的旧 CLI 无法证明绑定可用。
// 空工具目录有效，但 tools/list 失败不能视为已就绪。
func (p *agentProcess) validateCodexLibraryMCPs(ctx context.Context) error {
	if !p.hasLibraryMCPs() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, libraryMCPCheckTimeout)
	defer cancel()
	for _, entry := range p.library.servers {
		name := p.library.mcpNames[entry.ID]
		if name == "" {
			return libraryMCPError(chatmodel.BackendCodex, entry, "was not registered; update the CLI or check its policy")
		}
		for {
			row, err := p.codexLibraryMCPStatus(ctx, name)
			if err != nil {
				return p.libraryMCPStartupError(chatmodel.BackendCodex, err)
			}
			if row == nil {
				return libraryMCPError(chatmodel.BackendCodex, entry, "was not acknowledged; update the CLI or check its policy")
			}
			switch row["runtimeStatus"] {
			case "connected":
				if row["toolsError"] != nil {
					return libraryMCPError(chatmodel.BackendCodex, entry, "failed to discover its tools; check its configuration and policy")
				}
			case "notStarted", "starting":
				if waitLibraryMCP(ctx) != nil {
					return libraryMCPError(chatmodel.BackendCodex, entry, "did not finish connecting; check its configuration and policy")
				}
				continue
			case "authenticationRequired":
				return libraryMCPError(chatmodel.BackendCodex, entry, "requires authentication")
			case "disabled":
				return libraryMCPError(chatmodel.BackendCodex, entry, "is disabled by the CLI or policy")
			case "failed", "cancelled":
				return libraryMCPError(chatmodel.BackendCodex, entry, "failed to connect; check its configuration and policy")
			default:
				return libraryMCPError(chatmodel.BackendCodex, entry, "has no verifiable native connection status; update the CLI or check its policy")
			}
			break
		}
	}
	return nil
}

func (p *agentProcess) codexLibraryMCPStatus(ctx context.Context, name string) (map[string]any, error) {
	params := map[string]any{"threadId": p.sessionID, "serverName": name}
	seen := map[string]bool{}
	var found map[string]any
	for {
		status, err := p.codexRPC(ctx, "mcpServerStatus/list", params)
		rows, ok := status["data"].([]any)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("invalid MCP status response")
		}
		for _, raw := range rows {
			row, _ := raw.(map[string]any)
			if row["name"] != name {
				continue
			}
			if found != nil {
				return nil, fmt.Errorf("duplicate MCP status")
			}
			found = row
		}
		if status["nextCursor"] == nil {
			return found, nil
		}
		cursor, ok := status["nextCursor"].(string)
		if !ok || cursor == "" || seen[cursor] {
			return nil, fmt.Errorf("invalid MCP status cursor")
		}
		seen[cursor] = true
		params["cursor"] = cursor
	}
}
