package main

import (
	"context"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"spool/internal/workspace"
	"spool/relay"
)

const smokeRelayInlineScript = `
	const toggle = document.querySelector('[role="switch"][aria-label="启用 Spool 中继"]');
	const status = document.querySelector('[aria-label="中继状态"]');
	const measure = node => {
		if (!node) return null;
		const {left, right, top, bottom, width, height} = node.getBoundingClientRect();
		return {left, right, top, bottom, width, height};
	};
	const statusBounds = measure(status);
	const toggleBounds = measure(toggle);
	const text = status?.textContent ?? '';
	const checks = {
		idle: smokeSettingsReady('Service'),
		visible: !!statusBounds && !!toggleBounds && statusBounds.width > 0 && statusBounds.height > 0 && toggleBounds.width > 0 && toggleBounds.height > 0,
		connected: text.includes('已连接'),
		sameRow: !!status && !!toggle && !!status.closest('.settings-row') && status.closest('.settings-row') === toggle.closest('.settings-row'),
		leftOfToggle: !!statusBounds && !!toggleBounds && statusBounds.right <= toggleBounds.left,
		registrationGone: !document.querySelector('input[aria-label="中继注册令牌"]'),
	};
	return {ready: Object.values(checks).every(Boolean), checks, text, statusBounds, toggleBounds,
		visibility: document.visibilityState, language: document.documentElement.lang};
`

// 连接期间只读取本地状态，避免反复构建完整管理快照；
// 连接后仍验证真实 bridge 和 React 呈现。
func waitSmokeRelayConnected(ctx context.Context, status func() workspace.RelayStatus) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	state := ""
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("relay did not connect: %w (last state %q)", err, state)
		}
		state = status().State
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("relay did not connect: %w (last state %q)", err, state)
		}
		if state == "connected" {
			return nil
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return fmt.Errorf("relay did not connect: %w (last state %q)", ctx.Err(), state)
		}
	}
}

// Exercise the actual Desktop settings page, its native bridge and persisted
// settings. The release smoke owns an isolated data directory; no public relay
// is contacted and the screenshot contains neither credentials nor a QR code.
func (p *panel) probeRelaySettings(ctx context.Context, view *mygo.WebView, report string) error {
	settings, err := p.service.Store.Settings()
	if err != nil {
		return err
	}
	preferences, err := p.service.Store.UIPreferences("")
	if err != nil {
		return err
	}
	if err := p.smokePresentation(ctx, workspace.UIPreferences{Theme: "light", Language: "zh-CN"}); err != nil {
		return err
	}
	focused := make(chan struct{})
	p.window.Update(func() { p.showMainWindow(); view.Focus(); close(focused) })
	select {
	case <-focused:
	case <-ctx.Done():
		return ctx.Err()
	}
	page := view.Page()
	readyContext, readyCancel := context.WithTimeout(ctx, 5*time.Second)
	err = waitChatChecks(readyContext, page, `
		const checks = {
			language: document.documentElement.lang === 'zh-CN',
			controls: smokeSettingsReady('Service'),
			address: !!document.querySelector('input[aria-label="中继 HTTPS 地址"]'),
		};
		return {ready: Object.values(checks).every(Boolean), checks, focused: document.hasFocus(), visibility: document.visibilityState};
	`)
	readyCancel()
	if err != nil {
		return err
	}
	if _, err := page.EvalContext(ctx, `
		document.querySelector('[data-service-tab="relay"]').click();
		await new Promise(resolve => setTimeout(resolve, 0));
		const input = document.querySelector('input[aria-label="中继 HTTPS 地址"]');
		input.focus();
		Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(input, 'https://relay.example.com');
		input.dispatchEvent(new Event('input', {bubbles: true}));
		await new Promise(resolve => setTimeout(resolve, 0));
		smokeBlurInput(input);
	`); err != nil {
		return err
	}
	if err := waitChatScript(ctx, page, `
		const snapshot = await mygo.call('DesktopSettings.Snapshot');
		return snapshot.settings.relay_url === 'https://relay.example.com' && !snapshot.settings.relay_enabled && smokeSettingsReady('Service');
	`); err != nil {
		return fmt.Errorf("address blur autosave: %w", err)
	}
	if stored, err := p.service.Store.Settings(); err != nil || stored.RelayURL != "https://relay.example.com" {
		return fmt.Errorf("relay URL was not persisted: %v", err)
	}
	if _, err := page.EvalContext(ctx, `
		const input = document.querySelector('input[aria-label="中继 HTTPS 地址"]');
		const group = input.closest('.settings-group');
		group.scrollIntoView({block: 'start', behavior: 'instant'});
		document.querySelector('.settings-main').scrollBy(0, -72);
		await new Promise(resolve => setTimeout(resolve, 250));
		const bounds = input.getBoundingClientRect();
		if (bounds.top < 0 || bounds.bottom > innerHeight || bounds.right > innerWidth) throw new Error('relay address is outside the viewport');
		const registration = document.querySelector('input[aria-label="中继注册令牌"]');
		const toggle = document.querySelector('[role="switch"][aria-label="启用 Spool 中继"]');
		if (!registration || !toggle?.disabled || toggle.getAttribute('aria-checked') !== 'false') throw new Error('unregistered relay switch is not locked');
		if (!group.querySelector('.settings-card').firstElementChild.contains(toggle)) throw new Error('relay switch must stay first');
		if (!input.closest('[role="group"]').contains(registration)) throw new Error('registration must be inside relay address group');
		const buttons = registration.closest('[role="group"]').querySelectorAll('button');
		if (buttons.length !== 1 || buttons[0].textContent !== '注册') throw new Error('registration must have one action');
		const pairingButton = document.querySelector('button.settings-relay-disclosure[aria-label="设备配对"]');
		if (pairingButton?.closest('.settings-group') !== group) throw new Error('phone pairing must belong to relay settings');
	`); err != nil {
		return err
	}
	image, err := view.CapturePage()
	if err != nil {
		return err
	}
	if err := os.WriteFile(report+"-relay-settings.png", image, 0600); err != nil {
		return err
	}
	// Exercise registration against a disposable loopback relay through the real
	// private bridge. Enrollment must leave ingress off until explicitly enabled.
	broker, err := relay.NewServer(relay.ServerOptions{AdminToken: strings.Repeat("s", 32), DataDir: filepath.Join(p.service.Store.Root(), "smoke-relay"), AllowUnregisteredHosts: true})
	if err != nil {
		return err
	}
	public := httptest.NewServer(broker)
	defer func() { broker.Close(); public.Close() }()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	local := settings
	local.RelayURL = public.URL
	local.RelayLANPort = listener.Addr().(*net.TCPAddr).Port
	local.RelayEnabled = false
	listener.Close()
	if err := smokeSettingsCommand(ctx, page, settingsCommand{Kind: "save-settings", Settings: local}); err != nil {
		return err
	}
	if err := waitChatScript(ctx, page, fmt.Sprintf(`return document.querySelector('input[aria-label="中继 HTTPS 地址"]').value === %q && smokeSettingsReady('Service');`, public.URL)); err != nil {
		return err
	}
	if _, err := page.EvalContext(ctx, `document.querySelector('input[aria-label="中继注册令牌"]').closest('[role="group"]').querySelector('button').click();`); err != nil {
		return err
	}
	if err := waitChatScript(ctx, page, `
		const snapshot = await mygo.call('DesktopSettings.Snapshot');
		const toggle = document.querySelector('[role="switch"][aria-label="启用 Spool 中继"]');
		return snapshot.status.Relay.Registered && snapshot.status.Relay.RegistrationTokenSet && !snapshot.settings.relay_enabled &&
			!document.querySelector('input[aria-label="中继注册令牌"]') && !toggle.disabled && toggle.getAttribute('aria-checked') === 'false';
	`); err != nil {
		return fmt.Errorf("relay registration: %w", err)
	}
	if _, err := page.EvalContext(ctx, `document.querySelector('[role="switch"][aria-label="启用 Spool 中继"]').click();`); err != nil {
		return err
	}
	if err := waitChatScript(ctx, page, `return (await mygo.call('DesktopSettings.Snapshot')).settings.relay_enabled && smokeSettingsReady('Service');`); err != nil {
		return err
	}
	if err := smokeSettingsCommand(ctx, page, settingsCommand{Kind: "apply-service-changes", Target: "relay"}); err != nil {
		return err
	}
	if err := waitSmokeRelayConnected(ctx, func() workspace.RelayStatus { return p.service.Status().Relay }); err != nil {
		return err
	}
	if err := waitChatChecks(ctx, page, `
		const snapshot = await mygo.call('DesktopSettings.Snapshot');
		const state = snapshot.status.Relay.State;
		return {ready: state === 'connected', state};
	`); err != nil {
		return fmt.Errorf("relay bridge status: %w", err)
	}
	// 之前的 apply 可能在 Relay 仍连接中时刷新 React；
	// 连接后再显式刷新，不依赖被遮挡 WebView 的周期轮询。
	if err := settingsSection.EmitPage(page, "Service"); err != nil {
		return fmt.Errorf("relay connected refresh: %w", err)
	}
	if err := waitChatChecks(ctx, page, smokeRelayInlineScript); err != nil {
		return fmt.Errorf("relay inline status: %w", err)
	}
	image, err = view.CapturePage()
	if err != nil {
		return err
	}
	if err := os.WriteFile(report+"-relay-connected.png", image, 0600); err != nil {
		return err
	}
	if err := smokeSettingsCommand(ctx, page, settingsCommand{Kind: "save-settings", Settings: settings}); err != nil {
		return err
	}
	if err := smokeSettingsCommand(ctx, page, settingsCommand{Kind: "apply-service-changes", Target: "relay"}); err != nil {
		return err
	}
	if err := p.smokePresentation(ctx, preferences); err != nil {
		return err
	}
	_, err = page.EvalContext(ctx, `document.querySelector('[data-service-tab="web"]').click(); document.querySelector('.settings-main').scrollTo(0, 0);`)
	return err
}
