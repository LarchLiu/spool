package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"spool/internal/appupdate"
)

// AdminHost is registered by the native host, never by a renderer or HTTP.
// Headless servers retain all service operations; native-only operations are
// explicitly unavailable when these callbacks are absent.
type AdminHost struct {
	DesktopSettings        bool
	Version                string
	Updates                *appupdate.Controller
	NotificationsSupported bool
	NotificationsChanged   func(bool)
	TestNotification       func(context.Context) error
	SettingsChanged        func()
	StartupGet             func(context.Context) (bool, error)
	// 宿主在 UI 线程比较 expected，再由 apply 的保护区执行系统修改。
	StartupSet func(ctx context.Context, enabled, expected bool, apply func(func() error) error) error
	generation uint64
}

func (s *Service) ConfigureAdminHost(host AdminHost) {
	s.adminHostMu.Lock()
	defer s.adminHostMu.Unlock()
	host.generation = s.adminHost.generation + 1
	s.adminHost = host
}

var errAdminRequired = errors.New("An active local administrator login is required")

func authorizeAdminQuery(ctx context.Context, query func(context.Context, string, ...any) *sql.Row, identity authIdentity) error {
	var allowed bool
	err := query(ctx, `SELECT EXISTS(SELECT 1 FROM auth_sessions a JOIN users u ON u.id=a.user_id
		JOIN user_administrators admin ON admin.user_id=u.id AND admin.enabled=1
		WHERE a.token_hash=? AND u.id=? AND a.expires_at>? AND u.disabled=0
		AND NOT EXISTS(SELECT 1 FROM federation_users WHERE user_id=u.id)
		AND NOT EXISTS(SELECT 1 FROM deleted_users WHERE user_id=u.id))`, identity.TokenHash, identity.User.ID, time.Now().UnixMilli()).Scan(&allowed)
	if err != nil || !allowed {
		return errAdminRequired
	}
	return ctx.Err()
}

func (a *App) authorizeAdmin(ctx context.Context, grant agentMCPGrant) error {
	if a.adminService == nil || grant.messageTask != nil || grant.ctx == nil || grant.ctx.Err() != nil {
		return errAdminRequired
	}
	if _, err := a.codeModeSession(grant); err != nil {
		return err
	}
	return authorizeAdminQuery(ctx, a.store.db.QueryRowContext, grant.identity)
}

type adminOperation struct {
	ID        string          `json:"id"`
	RequestID string          `json:"request_id"`
	Kind      string          `json:"kind"`
	Status    string          `json:"status"`
	Result    json.RawMessage `json:"result,omitempty"`
	CreatedAt int64           `json:"created_at"`
}

func scanAdminOperation(row interface{ Scan(...any) error }) (adminOperation, error) {
	var v adminOperation
	var result string
	err := row.Scan(&v.ID, &v.RequestID, &v.Kind, &v.Status, &result, &v.CreatedAt)
	if result != "" {
		v.Result = json.RawMessage(result)
	}
	return v, err
}

const adminOperationColumns = `id,request_id,kind,status,result,created_at`

func adminDigest(v any) string {
	body, _ := json.Marshal(v)
	hash := sha256.Sum256(body)
	return hex.EncodeToString(hash[:])
}

// URLs may contain proxy passwords or signed query parameters. Neither read
// results, approval previews nor retained operation records expose them.
func adminSafeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	return u.String()
}

func adminSafeSettings(v Settings) Settings {
	v.ProxyURL, v.RelayURL, v.PublicURL = adminSafeURL(v.ProxyURL), adminSafeURL(v.RelayURL), adminSafeURL(v.PublicURL)
	return v
}

func (s *Service) adminSettings() (map[string]any, error) {
	v, err := s.readAdminSettings(context.Background())
	if err != nil {
		return nil, err
	}
	return map[string]any{"settings": adminSafeSettings(v.Settings), "desktop": v.Desktop, "desktop_supported": s.adminHostSnapshot().DesktopSettings, "version": s.adminHostSnapshot().Version, "revision": adminDigest(v), "proxy_credentials_set": strings.Contains(v.ProxyURL, "@")}, nil
}

func (a *App) adminCodeModeCapabilities(grant agentMCPGrant) []codeModeCapability {
	if a.authorizeAdmin(grant.ctx, grant) != nil {
		return nil
	}
	str := func(max int) map[string]any { return map[string]any{"type": "string", "maxLength": max} }
	boolean := map[string]any{"type": "boolean"}
	id := map[string]any{"type": "string", "minLength": 1, "maxLength": 128}
	revision := map[string]any{"type": "string", "minLength": 64, "maxLength": 64}
	target := map[string]any{"type": "string", "enum": []string{"web", "tsnet", "relay"}}
	var caps []codeModeCapability
	read := func(name, summary string, fields map[string]any, required []string, call func(context.Context, json.RawMessage) (any, error)) {
		caps = append(caps, codeModeCapability{ID: "admin.settings." + name, Menu: "Admin / settings / 管理员 / 主机设置 / 主题 / 语言 / 网络 / 升级 / ASR / 语音识别", Access: "read", Summary: summary, InputSchema: codeModeSchema(fields, required...), Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
			if err := a.authorizeAdmin(ctx, grant); err != nil {
				return nil, err
			}
			result, err := call(ctx, raw)
			if err != nil {
				return nil, err
			}
			if err := a.authorizeAdmin(ctx, grant); err != nil {
				return nil, err
			}
			return result, nil
		}})
	}
	read("get", "Read host installed version, Desktop theme/language, runtime, proxy, HTTP, Tailscale and Relay settings and revision. Credential values are redacted. Desktop appearance applies to the host, not the requesting client. Administrator login required from Desktop, Web/PWA or Android.", nil, nil, func(ctx context.Context, raw json.RawMessage) (any, error) { return a.adminService.adminSettings() })
	read("asr.status", "Read host speech recognition status and meeting transcription repair progress, without local paths or raw installer errors.", nil, nil, func(ctx context.Context, raw json.RawMessage) (any, error) {
		return a.adminASRStatus(ctx)
	})
	read("adb.status", "Read host ADB bridge switch, installation, readiness (disabled, adb_missing, service_stopped, ready or devices_attached), and currently shared device owner, transport and host-local serial. Per-member sharing grants stay independent.", nil, nil, func(ctx context.Context, raw json.RawMessage) (any, error) { return a.adminService.adminADBStatus() })
	read("relay.devices.list", "Read paired Relay devices and pending pairing requests, with device key fingerprints (id), names and expiry. No public keys or admission credentials. Compare the device fingerprint with the phone before approving it.", nil, nil, func(ctx context.Context, raw json.RawMessage) (any, error) { return a.adminService.adminRelayDevices() })
	read("relay.pairing.get", "Read the short-lived pairing code for this administrator's previously approved invitation_id. The code stays in memory and is not saved in operation history. Share only with the device being paired; a separate device approval is still required.", map[string]any{"invitation_id": id}, []string{"invitation_id"}, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var input struct {
			InvitationID string `json:"invitation_id"`
		}
		if err := decodeCodeModeArgs(raw, &input); err != nil {
			return nil, err
		}
		return a.adminService.getAdminRelayPairing(grant.identity.User.ID, input.InvitationID)
	})
	read("status", "Read host entry, remote desktop and ADB status. No credentials or local paths. Native update and notification support is reported explicitly.", nil, nil, func(ctx context.Context, raw json.RawMessage) (any, error) { return a.adminService.adminStatus() })
	read("operations.get", "Read a previously accepted operation by ID. accepted/running are not completion. interrupted operations are never replayed automatically.", map[string]any{"id": id}, []string{"id"}, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var input struct {
			ID string `json:"id"`
		}
		if err := decodeCodeModeArgs(raw, &input); err != nil {
			return nil, err
		}
		if err := a.adminService.flushAdminOperationTerminals(ctx); err != nil {
			return nil, err
		}
		return scanAdminOperation(a.store.db.QueryRowContext(ctx, `SELECT `+adminOperationColumns+` FROM admin_operations WHERE id=? AND user_id=?`, input.ID, grant.identity.User.ID))
	})
	read("operations.list", "Recover the latest 10 host operations created by this administrator, including operations from earlier chats.", nil, nil, func(ctx context.Context, raw json.RawMessage) (any, error) {
		if err := a.adminService.flushAdminOperationTerminals(ctx); err != nil {
			return nil, err
		}
		rows, err := a.store.db.QueryContext(ctx, `SELECT `+adminOperationColumns+` FROM admin_operations WHERE user_id=? ORDER BY rowid DESC LIMIT 10`, grant.identity.User.ID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []adminOperation{}
		for rows.Next() {
			v, err := scanAdminOperation(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, rows.Err()
	})
	read("updates.get", "Read native signed updater status and automatic update policy. Installation and restart requests wait until every chat has finished.", nil, nil, func(ctx context.Context, raw json.RawMessage) (any, error) { return a.adminService.adminUpdates() })
	read("startup.get", "Read host Desktop login startup support, actual system state and a startup-specific revision. 开机自启、启动项查询。 This starts the app when the host user logs in, not the Spool service on application launch. Headless hosts report unsupported.", nil, nil, func(ctx context.Context, raw json.RawMessage) (any, error) {
		return a.adminService.adminStartup(ctx)
	})
	read("notifications.get", "Read this host Desktop notification preference and support. Browser and Android OS notification permissions belong to each client.", nil, nil, func(ctx context.Context, raw json.RawMessage) (any, error) {
		return a.adminService.adminNotifications()
	})
	write := func(name, summary string, fields map[string]any, required ...string) {
		if fields == nil {
			fields = map[string]any{}
		}
		fields["request_id"] = id
		required = append(required, "request_id")
		caps = append(caps, codeModeCapability{ID: "admin.settings." + name, Menu: "Admin / settings / 管理员 / 主机设置 / 主题 / 语言 / 网络 / 升级 / ASR / 语音识别", Access: "write", Summary: summary + " Requires originating administrator confirmation in chat. Returns an operation ID; poll admin.settings.operations.get.", InputSchema: codeModeSchema(fields, required...), Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
			return a.requestAdminOperation(ctx, grant, name, raw)
		}})
	}
	write("update", "Save only supplied host settings, including Desktop theme and language. Appearance/proxy/runtime changes apply immediately; HTTP/Tailscale/Relay entries require admin.settings.service.apply. Get revision first. Omit credential-bearing URLs; proxy credentials can be entered privately in the approval form.", map[string]any{"revision": revision, "patch": adminSettingsPatchSchema(), "proxy_credentials": boolean}, "revision", "patch")
	write("asr.request_repair", "Repair missing or broken meeting transcription resources by downloading and reinstalling the full host ASR runtime and SenseVoiceSmall and Silero VAD models. Replaces voice input resources; separate speaker diarization resources are not reinstalled. Only available for an existing installation needing repair; not initial install, uninstall or enable/disable. Read admin.settings.asr.status first.", nil)
	write("asr.install", "Install or reinstall the official host ASR runtime, SenseVoiceSmall and Silero VAD for voice input and meeting transcription. No client-provided executable or model path is accepted. Does not enable ASR automatically; call admin.settings.asr.set after success.", nil)
	write("asr.install_dialogue", "Install or update optional meeting speaker separation resources using the official host installer. Basic ASR must already be installed.", nil)
	write("asr.uninstall", "Uninstall host ASR and optional dialogue resources and disable voice input. Active transcription or installation may prevent removal.", nil)
	write("asr.set", "Enable or disable host ASR voice input. Installation is required before enabling; disabling preserves installed resources.", map[string]any{"enabled": boolean}, "enabled")
	for _, name := range []string{"service.apply", "service.cancel"} {
		write(name, "Apply or cancel the selected saved network entry only. Applying may disconnect the requesting client; tasks and durable operation status survive. Get revision first.", map[string]any{"target": target, "revision": revision}, "target", "revision")
	}
	write("web.detect_proxy", "Verify the saved public HTTPS address and detect its reverse proxy.", map[string]any{"revision": revision}, "revision")
	write("tailscale.login", "Obtain the Tailscale enrollment URL for the saved configuration. Open it manually; MCP never submits the provider login.", map[string]any{"revision": revision}, "revision")
	write("tailscale.enroll", "Enroll the saved Tailscale node. Enter the Auth Key in the private approval field, never in tool arguments. Apply the Tailscale entry after enrollment.", map[string]any{"revision": revision}, "revision")
	write("relay.register", "Register the saved Relay address. If the user supplied a registration token, pass registration_token; it is never echoed in the host approval or operation result. Otherwise the administrator can enter it in a private approval field. After success, enable relay_enabled and optionally relay_web_enabled with admin.settings.update, apply the relay entry, then read admin.settings.status for the actual public web_url.", map[string]any{"revision": revision, "name": str(128), "registration_token": str(4096)}, "revision")
	write("relay.unregister", "Unregister the saved Relay address after signed acknowledgement.", map[string]any{"revision": revision}, "revision")
	write("relay.egress", "Grant or revoke outbound access for the exact saved Relay origin. Does not authorize other origins.", map[string]any{"revision": revision, "enabled": boolean}, "revision", "enabled")
	write("relay.pairing.create", "Create a short-lived, single-device Relay pairing invitation for the currently running entry. The operation result includes invitation_id and expiry; retrieve its code with admin.settings.relay.pairing.get. Pairing still requires a separate device decision after fingerprint comparison; creating a code does not approve a phone.", nil)
	write("relay.pairing.cancel", "Cancel the exact invitation_id returned by relay.pairing.create. Does not revoke already paired devices.", map[string]any{"invitation_id": id}, "invitation_id")
	write("relay.devices.decide", "Approve or reject the exact pending pairing_request_id and device_id (fingerprint) obtained from relay.devices.list. The administrator must compare the fingerprint with the phone; device names alone are not proof of identity.", map[string]any{"pairing_request_id": id, "device_id": id, "approve": boolean}, "pairing_request_id", "device_id", "approve")
	write("relay.devices.revoke", "Revoke the exact paired device_id, disconnect its LAN/Relay sessions, and rotate admission credentials for remaining devices. Pairing again is required to restore access.", map[string]any{"device_id": id}, "device_id")
	write("remote_desktop.install", "Run the existing host remote desktop helper installer. No client-provided executable path is accepted.", nil)
	write("remote_desktop.set", "Enable or disable host remote desktop. The helper must be installed; per-member grants stay independent.", map[string]any{"enabled": boolean}, "enabled")
	write("remote_desktop.disconnect", "Disconnect all desktop views for the specified local member without changing their grant.", map[string]any{"user_id": id}, "user_id")
	write("adb.set", "Enable or disable the host ADB bridge. Disabling detaches all shared devices; per-member grants stay independent.", map[string]any{"enabled": boolean}, "enabled")
	write("updates.preferences", "Change only supplied automatic check/install/restart policy fields.", map[string]any{"automatic_checks": boolean, "automatic_installs": boolean, "check_interval_minutes": map[string]any{"type": "integer", "enum": []int{30, 60, 360, 720, 1440}}})
	write("updates.check", "Check the official signed release source in the background. Development/read-only installations report unavailable.", nil)
	write("updates.install", "Queue installation of the exact advertised version. Waits for all chats to finish; end this turn after acceptance. restart=true also requests restart when idle. Never bypasses signature checks.", map[string]any{"version": id, "restart": boolean}, "version")
	write("updates.restart", "Queue restart into the exact installed version after all chats finish. End this turn after acceptance.", map[string]any{"version": id}, "version")
	write("startup.set", "Enable or disable this host Desktop app at user login. 开机自启、启动项设置。 Read admin.settings.startup.get first and supply its startup-specific revision, not admin.settings.get's revision. Changes the OS login item, not service auto_start or client settings; no hidden-start behavior is added.", map[string]any{"enabled": boolean, "revision": revision}, "enabled", "revision")
	write("notifications.set", "Set host Desktop notifications. This does not grant browser/Android OS notification permission.", map[string]any{"enabled": boolean}, "enabled")
	write("notifications.test", "Show a test system notification on the host Desktop.", nil)
	return append(caps, a.adminLibraryCodeModeCapabilities(grant)...)
}

func adminSettingsPatchSchema() map[string]any {
	props := map[string]any{}
	for _, key := range strings.Fields("server_name host public_url web_trusted_proxies tsnet_hostname proxy_url no_proxy relay_url") {
		props[key] = map[string]any{"type": "string", "maxLength": 2048}
	}
	for _, key := range strings.Fields("web_enabled auto_start tsnet_enabled proxy_enabled use_system_proxy relay_enabled relay_web_enabled") {
		props[key] = map[string]any{"type": "boolean"}
	}
	for _, key := range strings.Fields("port tsnet_port relay_lan_port") {
		props[key] = map[string]any{"type": "integer", "minimum": 1, "maximum": 65535}
	}
	props["idle_minutes"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 10080}
	props["history_cache_mib"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 1024}
	props["theme"] = map[string]any{"type": "string", "enum": []string{"system", "light", "dark"}}
	props["language"] = map[string]any{"type": "string", "enum": []string{"system", "zh-CN", "en", "ja"}}
	schema := codeModeSchema(props)
	schema["minProperties"] = 1
	return schema
}

func applyAdminSettingsPatch(current *Settings, patch map[string]json.RawMessage) error {
	if len(patch) == 0 {
		return errors.New("Provide at least one setting")
	}
	for key := range patch {
		if _, ok := adminSettingsPatchSchema()["properties"].(map[string]any)[key]; !ok {
			return fmt.Errorf("Setting is not editable: %s", key)
		}
	}
	body, _ := json.Marshal(patch)
	if err := json.Unmarshal(body, current); err != nil {
		return err
	}
	if u, err := url.Parse(current.ProxyURL); err != nil || u.User != nil && patch["proxy_url"] != nil {
		return errors.New("Enter proxy credentials in the private approval form")
	}
	return current.Validate()
}
