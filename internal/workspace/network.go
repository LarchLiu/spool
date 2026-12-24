package workspace

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"spool/internal/netproxy"
)

func (s *Service) watchSystemProxy(ctx context.Context) {
	defer s.workers.Done()
	s.watchSystemProxyWith(ctx, netproxy.WatchSystemProxy, netproxy.Prepare)
}

func (s *Service) watchSystemProxyWith(ctx context.Context, watch func(context.Context, func()) error, prepare func(context.Context, netproxy.Options) (*netproxy.Policy, error)) {
	retry := time.Second
	for ctx.Err() == nil {
		err := watch(ctx, func() { s.refreshSystemProxy(ctx, prepare) })
		if ctx.Err() != nil || err == nil {
			return
		}
		log.Printf("event=system_proxy_watch_failed retry=%s error=%q", retry, err)
		// 只在订阅中断后退避重建；正常期间不定时读取设置或探测代理端口。
		timer := time.NewTimer(retry)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		retry = min(2*retry, 30*time.Second)
	}
}

func (s *Service) refreshSystemProxy(ctx context.Context, prepare func(context.Context, netproxy.Options) (*netproxy.Policy, error)) {
	s.mu.Lock()
	if s.closed || s.networkProxy != (netproxy.Options{Enabled: true, UseSystemProxy: true}) {
		s.mu.Unlock()
		return
	}
	options, revision := s.networkProxy, s.networkProxyRevision
	s.mu.Unlock()

	// 系统发现可能等待 OS 工具数秒；读取期间释放服务锁，并在重新加锁后丢弃过期结果。
	policy, err := prepare(ctx, options)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.networkProxyRevision != revision || s.networkProxy != options {
		return
	}
	if err != nil {
		message := err.Error()
		if message != s.networkProxyError {
			log.Printf("event=system_proxy_refresh_failed error=%q", err)
			s.networkProxyError = message
		}
		if errors.Is(err, netproxy.ErrSystemProxyConfig) {
			// 已确认的配置错误必须失败关闭，不能保留旧直连策略绕过新配置。
			netproxy.Reject(err)
			s.networkProxyReady = false
			s.networkProxyRevision++
		}
		return
	}
	if s.networkProxyError != "" {
		log.Printf("event=system_proxy_refresh_recovered")
		s.networkProxyError = ""
	}
	s.networkProxyReady = true
	if netproxy.ActivateIfChanged(policy) {
		s.networkProxyRevision++
		log.Printf("event=system_proxy_refreshed")
	}
}

func (s Settings) proxyOptions() netproxy.Options {
	// Inactive custom values stay saved without affecting the live policy or
	// requesting a Tailscale restart until their mode is selected again.
	if !s.ProxyEnabled {
		return netproxy.Options{}
	}
	if s.UseSystemProxy {
		return netproxy.Options{Enabled: true, UseSystemProxy: true}
	}
	return netproxy.Options{Enabled: true, ProxyURL: strings.TrimSpace(s.ProxyURL), NoProxy: strings.TrimSpace(s.NoProxy)}
}

// SaveSettings applies runtime settings and the app-wide network policy after a
// successful save. It never restarts the service or interrupts active tasks.
// Embedded Tailscale connections pick up proxy changes when their own pending
// changes are applied.
func (s *Service) SaveSettings(settings Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveSettingsLocked(settings)
}

// UpdateSettings applies an edit to the current settings under the service lock.
// General edits cannot grant or revoke egress for an unchanged Relay origin.
func (s *Service) UpdateSettings(edit func(*Settings) error) error {
	return s.updateSettings(edit, nil)
}

// UpdateSettingsWithRelayEgress applies local CLI flags and explicit consent
// together. The consent applies to the final selected origin.
func (s *Service) UpdateSettingsWithRelayEgress(edit func(*Settings) error, enabled bool) error {
	return s.updateSettings(edit, func(next *Settings) error {
		return next.setRelayEgress(enabled)
	})
}

// SetRelayEgress is the Desktop consent operation. Compare the origin the user
// saw with the current saved selection before making any changes.
func (s *Service) SetRelayEgress(address string, enabled bool) error {
	return s.updateSettings(nil, func(next *Settings) error {
		if origin := relayOrigin(address); origin == "" || origin != relayOrigin(next.RelayURL) {
			return fmt.Errorf("The Relay address changed. Check the saved address and try again.")
		}
		if enabled && (!next.RelayEnabled || s.relayRegistering || !s.relayRegisteredLocked(next.RelayURL)) {
			return fmt.Errorf("Register and enable this Relay before allowing outbound access.")
		}
		return next.setRelayEgress(enabled)
	})
}

func (next *Settings) setRelayEgress(enabled bool) error {
	next.RelayEgressOrigin = ""
	if enabled {
		next.RelayEgressOrigin = relayOrigin(next.RelayURL)
		if next.RelayEgressOrigin == "" {
			return fmt.Errorf("a valid relay origin is required to allow outbound access")
		}
	}
	return nil
}

func (s *Service) updateSettings(edit, consent func(*Settings) error) error {
	return s.updateSettingsWithOptions(edit, consent, saveSettingsOptions{relayEgressSet: consent != nil})
}

func (s *Service) updateSettingsWithOptions(edit, consent func(*Settings) error, opts saveSettingsOptions) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("service is closed")
	}
	previous, err := s.Store.Settings()
	if err != nil {
		return err
	}
	next := previous
	if edit != nil {
		if err := edit(&next); err != nil {
			return err
		}
	}
	if consent != nil {
		if err := consent(&next); err != nil {
			return err
		}
		opts.relayEgressSet = true
	}
	return s.saveSettingsAgainstLocked(next, previous, opts)
}

func (s *Service) saveSettingsLocked(settings Settings) error {
	previous, err := s.Store.Settings()
	if err != nil {
		return err
	}
	return s.saveSettingsAgainstLocked(settings, previous, saveSettingsOptions{})
}

func (s *Service) saveSettingsAgainstLocked(settings, previous Settings, opts saveSettingsOptions) error {
	return s.saveSettingsUsingLocked(settings, previous, func(next Settings) error {
		return s.Store.saveSettings(next, opts)
	})
}

// persist may atomically save host appearance alongside service configuration.
// The caller owns Service.mu; ordinary callers retain Store's normal save path.
func (s *Service) saveSettingsUsingLocked(settings, previous Settings, persist func(Settings) error) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	// Detection owns its verified peer independently of manual CIDRs. A stale
	// settings form must not restore an old automatically detected address.
	settings.WebDetectedProxy, settings.WebDetectedOrigin = previous.WebDetectedProxy, previous.WebDetectedOrigin
	if s.relayRegistering && (settings.RelayURL != previous.RelayURL || settings.RelayEnabled != previous.RelayEnabled || settings.RelayLANPort != previous.RelayLANPort || settings.RelayWebEnabled != previous.RelayWebEnabled) {
		return fmt.Errorf("Relay registration is unavailable or already in progress.")
	}
	if settings.RelayEnabled && (!previous.RelayEnabled || relayOrigin(previous.RelayURL) != relayOrigin(settings.RelayURL)) && !s.relayRegisteredLocked(settings.RelayURL) {
		return fmt.Errorf("Register this server with the relay before enabling it.")
	}
	var policy *netproxy.Policy
	var proxyErr error
	options := settings.proxyOptions()
	apply := !s.networkProxyReady || options != s.networkProxy
	if apply {
		policy, proxyErr = netproxy.Prepare(s.ctx, options)
	}
	if err := persist(settings); err != nil {
		return err
	}
	// Probe exactly what was persisted, including Store normalization such as
	// removing a trailing slash from the public origin.
	settings, err := s.Store.Settings()
	if err != nil {
		return err
	}
	if apply {
		// Install (or reject) the new proxy policy before granting egress.
		s.activateNetworkPolicyLocked(options, policy, proxyErr)
		s.networkProxyRevision++
	}
	s.applyRuntimeSettingsLocked(settings)
	if s.tailnet != nil && s.tailnet.enrolling && !sameTailnetSettings(s.tailnet.settings, settings) {
		s.tailnet.cancel()
		s.tailnet = nil
	}
	if !sameWebProxySettings(settings, previous) {
		s.startWebProxyPreflightLocked(settings)
	}
	return nil
}

func (s *Service) applyNetworkSettingsLocked(settings Settings) {
	options := settings.proxyOptions()
	policy, err := netproxy.Prepare(s.ctx, options)
	s.activateNetworkPolicyLocked(options, policy, err)
	s.networkProxyRevision++
}

func (s *Service) activateNetworkPolicyLocked(options netproxy.Options, policy *netproxy.Policy, err error) {
	s.networkProxy = options
	s.networkProxyReady = err == nil
	if err != nil {
		netproxy.Reject(err)
		log.Printf("event=proxy_settings_unavailable error=%q", err)
		return
	}
	netproxy.Activate(policy)
}
