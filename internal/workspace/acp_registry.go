package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func acpExecutable(info AgentInfo) string {
	if info.Executable != "" {
		return info.Executable
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, path := range []string{filepath.Join(home, ".local", "bin", "agy"), filepath.Join(home, ".antigravity", "bin", "agy")} {
			if stat, err := os.Stat(path); err == nil && !stat.IsDir() {
				return path
			}
		}
	}
	return "agy"
}
func acpProfiles(infos []AgentInfo) []agent.ACPProfile {
	var profiles []agent.ACPProfile
	for _, info := range infos {
		if info.Backend == chatmodel.BackendAntigravity && info.Enabled && info.Installed {
			profiles = append(profiles, agent.AntigravityProfile(acpExecutable(info)))
		}
	}
	return profiles
}
func (s *Store) acpEnabled(backend chatmodel.Backend) bool {
	if backend != chatmodel.BackendAntigravity {
		return false
	}
	infos, err := s.Agents()
	if err != nil {
		return false
	}
	for _, info := range infos {
		if info.Backend == backend {
			return info.Enabled && info.Installed
		}
	}
	return false
}
func (r *Registry) refreshACP(ctx context.Context, info AgentInfo) error {
	info.CheckedAt = time.Now().UnixMilli()
	info.Error = ""
	profile := agent.AntigravityProfile(acpExecutable(info))
	runner, err := agent.NewACPRunner(profile)
	if err != nil {
		return err
	}
	path, resolveErr := runner.Binary(info.Backend)
	_ = runner.Close()
	info.Installed = resolveErr == nil
	info.ResolvedPath = path
	info.DiscoveryState = "not_installed"
	if resolveErr == nil {
		info.DiscoveryState = "installed"
		if info.Enabled {
			profile.Executable = path
			probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			initialized, probeErr := agent.ProbeACP(probeCtx, profile, r.store.root)
			cancel()
			if probeErr == nil {
				info.Version = chatmodel.Clip(initialized.AgentInfo.Version, 240)
				info.DiscoveryState = "initialized"
				info.LastSuccessAt = time.Now().UnixMilli()
				info.Capabilities = &chatmodel.AgentCapabilities{HistoryBind: true, Commands: true, Media: initialized.AgentCapabilities.PromptCapabilities.Image, MCP: initialized.AgentCapabilities.MCPCapabilities.HTTP, LibraryMCP: initialized.AgentCapabilities.MCPCapabilities.HTTP, LibraryStdio: true, LibrarySSE: initialized.AgentCapabilities.MCPCapabilities.SSE, LibrarySkills: initialized.AgentCapabilities.MCPCapabilities.HTTP, Rename: initialized.AgentCapabilities.SessionCapabilities.Title != nil, Fork: initialized.AgentCapabilities.SessionCapabilities.UnstableFork != nil && initialized.AgentCapabilities.LoadSession}
				info.Capabilities.ForkFromReply = info.Capabilities.Fork && agent.AntigravityReplyForkSupported(initialized.AgentInfo.Version)
			} else if ctx.Err() != nil {
				return ctx.Err()
			} else {
				info.DiscoveryState = "initialization_failed"
				info.Error = "ACP initialization failed"
			}
		}
	}
	// 发现不持锁启动 CLI，提交时复核管理员的最新配置。
	r.store.agentMu.Lock()
	defer r.store.agentMu.Unlock()
	latest, err := r.store.Agents()
	if err != nil {
		return err
	}
	for _, current := range latest {
		if current.Backend == info.Backend && current.Enabled == info.Enabled && strings.TrimSpace(current.Executable) == info.Executable {
			return r.store.saveAgent(info)
		}
	}
	return nil
}
