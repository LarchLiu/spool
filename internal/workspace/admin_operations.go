package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"

	"spool"
	"spool/internal/asr"
	chatmodel "spool/internal/model"
)

type adminOperationInput struct {
	RequestID            string                     `json:"request_id"`
	Revision             string                     `json:"revision"`
	Patch                map[string]json.RawMessage `json:"patch"`
	ProxyCredentials     bool                       `json:"proxy_credentials"`
	RegistrationToken    string                     `json:"registration_token"`
	InvitationID         string                     `json:"invitation_id"`
	PairingRequestID     string                     `json:"pairing_request_id"`
	DeviceID             string                     `json:"device_id"`
	Approve              bool                       `json:"approve"`
	Target               string                     `json:"target"`
	Name                 string                     `json:"name"`
	Enabled              bool                       `json:"enabled"`
	UserID               string                     `json:"user_id"`
	AutomaticChecks      *bool                      `json:"automatic_checks"`
	AutomaticInstalls    *bool                      `json:"automatic_installs"`
	CheckIntervalMinutes *int                       `json:"check_interval_minutes"`
	Version              string                     `json:"version"`
	Restart              bool                       `json:"restart"`
}

type adminExecutionGuardKey struct{}

// Slow host operations preserve their own native/CLI behavior. Only calls from
// the approved administrator dispatcher carry this additional execution guard.
func checkAdminExecution(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if check, ok := ctx.Value(adminExecutionGuardKey{}).(func() error); ok {
		return check()
	}
	return nil
}

func (s *Service) adminHostSnapshot() AdminHost {
	s.adminHostMu.RLock()
	defer s.adminHostMu.RUnlock()
	host := s.adminHost
	if host.Version == "" {
		host.Version = spool.Version()
	}
	return host
}

func (s *Service) adminStatus() (any, error) {
	if !s.mu.TryLock() {
		return nil, errors.New("Host is busy; retry status")
	}
	defer s.mu.Unlock()
	var asrStatus asr.Status
	if s.asr != nil {
		asrStatus = s.asr.BaseStatus()
	}
	v := s.statusLocked(asrStatus)
	host := s.adminHostSnapshot()
	webState := "disabled"
	if s.web != nil {
		webState = "listening"
	}
	if v.WebError != "" {
		webState = "error"
	}
	// Deliberately project status: native helper paths, raw network/installer
	// diagnostics, online member lists and device serials do not enter chats.
	return map[string]any{
		"running": v.Running, "pending_changes": v.PendingChanges, "web_address": v.Address, "web_error": v.WebError != "", "web_detecting": v.WebDetecting,
		"web":            map[string]any{"enabled": s.activeSettings.WebEnabled, "state": webState, "address": v.Address, "detecting": v.WebDetecting, "error": v.WebError != ""},
		"tailscale":      map[string]any{"enabled": s.activeSettings.TSNetEnabled, "state": v.TSNet.State, "url": adminSafeURL(v.TSNet.URL), "login_url": adminSafeURL(v.TSNet.AuthURL), "error": v.TSNet.Error != ""},
		"relay":          map[string]any{"enabled": s.activeSettings.RelayEnabled, "web_enabled": s.activeSettings.RelayWebEnabled, "state": v.Relay.State, "registered": v.Relay.Registered, "registering": v.Relay.Registering, "web_url": v.Relay.WebURL, "error": v.Relay.Error != ""},
		"remote_desktop": map[string]any{"enabled": s.desktop != nil && s.desktop.Available(), "installed": v.Voxl.Installed, "installing": v.Voxl.Installing, "install_step": v.Voxl.InstallStep, "upgrade_available": v.Voxl.UpgradeAvailable, "running": v.Voxl.Running, "error": v.Voxl.Error != "", "connections": v.RemoteDesktopConnections},
		"adb":            map[string]any{"installed": v.ADB.Path != "", "shared_devices": len(v.ADB.Devices)},
		"version":        host.Version, "native_updates_supported": host.Updates != nil, "notifications_supported": host.NotificationsSupported,
		"startup_supported": adminStartupSupported(host),
	}, nil
}

func (s *Service) adminUpdates() (any, error) {
	p, err := s.Store.UpdatePreferences()
	if err != nil {
		return nil, err
	}
	host := s.adminHostSnapshot()
	result := map[string]any{"preferences": p, "supported": host.Updates != nil, "version": host.Version}
	if host.Updates != nil {
		state := host.Updates.State()
		state.Notes = ""
		if state.Error != "" {
			state.Error = "Update failed; see host update diagnostics"
		}
		result["state"] = state
	}
	return result, nil
}

func (s *Service) adminNotifications() (any, error) {
	enabled, err := s.Store.DesktopNotificationsEnabled()
	if err != nil {
		return nil, err
	}
	return map[string]any{"enabled": enabled, "supported": s.adminHostSnapshot().NotificationsSupported, "scope": "host_desktop"}, nil
}

type adminOperationRequestKey struct {
	user, request string
}

type adminOperationCall struct {
	digest string
	done   chan struct{}
	value  any
	err    error
}

func existingAdminOperation(ctx context.Context, query func(context.Context, string, ...any) *sql.Row, user, request, digest string) (adminOperation, bool, error) {
	var v adminOperation
	var savedDigest, result string
	err := query(ctx, `SELECT digest,`+adminOperationColumns+` FROM admin_operations WHERE user_id=? AND request_id=?`, user, request).Scan(&savedDigest, &v.ID, &v.RequestID, &v.Kind, &v.Status, &result, &v.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return adminOperation{}, false, nil
	}
	if err != nil {
		return adminOperation{}, false, err
	}
	if savedDigest != digest {
		return adminOperation{}, false, errors.New("request_id was already used with different arguments")
	}
	if result != "" {
		v.Result = json.RawMessage(result)
	}
	return v, true, nil
}

// 在途请求只用独立短锁合并；等待人工批准时不占用服务锁或数据库连接。
func (s *Service) beginAdminOperationCall(key adminOperationRequestKey, digest string) (*adminOperationCall, bool, error) {
	s.adminOperationsMu.Lock()
	defer s.adminOperationsMu.Unlock()
	if call := s.adminOperationCalls[key]; call != nil {
		if call.digest != digest {
			return nil, false, errors.New("request_id was already used with different arguments")
		}
		return call, false, nil
	}
	if s.adminOperationCalls == nil {
		s.adminOperationCalls = map[adminOperationRequestKey]*adminOperationCall{}
	}
	call := &adminOperationCall{digest: digest, done: make(chan struct{})}
	s.adminOperationCalls[key] = call
	return call, true, nil
}

func (s *Service) finishAdminOperationCall(key adminOperationRequestKey, call *adminOperationCall, value any, err error) {
	s.adminOperationsMu.Lock()
	defer s.adminOperationsMu.Unlock()
	call.value, call.err = value, err
	delete(s.adminOperationCalls, key)
	close(call.done)
}

func (a *App) requestAdminOperation(ctx context.Context, grant agentMCPGrant, kind string, raw json.RawMessage) (value any, resultErr error) {
	if err := a.authorizeAdmin(ctx, grant); err != nil {
		return nil, err
	}
	if !a.agentMCP.writesAllowed(grant) {
		return nil, errAgentMCPWriteRestricted
	}
	var input adminOperationInput
	if err := decodeCodeModeArgs(raw, &input); err != nil {
		return nil, err
	}
	if input.RequestID == "" {
		return nil, errors.New("request_id is required")
	}
	digest := adminDigest(struct {
		Kind  string
		Input adminOperationInput
	}{kind, input})
	s := a.adminService
	key := adminOperationRequestKey{user: grant.identity.User.ID, request: input.RequestID}
	call, owner, err := s.beginAdminOperationCall(key, digest)
	if err != nil {
		return nil, err
	}
	if !owner {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-call.done:
			if err := a.authorizeAdmin(ctx, grant); err != nil {
				return nil, err
			}
			if !a.agentMCP.writesAllowed(grant) {
				return nil, errAgentMCPWriteRestricted
			}
			return call.value, call.err
		}
	}
	defer func() { s.finishAdminOperationCall(key, call, value, resultErr) }()
	if err := s.flushAdminOperationTerminals(ctx); err != nil {
		return nil, err
	}
	if v, ok, err := existingAdminOperation(ctx, a.store.db.QueryRowContext, grant.identity.User.ID, input.RequestID, digest); err != nil || ok {
		return v, err
	}
	before, err := s.readAdminOperationSettings(ctx, kind)
	if err != nil {
		return nil, err
	}
	if kind == "startup.set" && !before.Startup.Supported {
		return nil, errors.New("Native startup is unavailable on this host")
	}
	settingsRead := "admin.settings.get"
	if kind == "startup.set" {
		settingsRead = "admin.settings.startup.get"
	}
	if input.Revision != "" && adminDigest(before) != input.Revision {
		return nil, fmt.Errorf("Settings changed; read %s and retry", settingsRead)
	}
	if kind == "update" {
		next := before
		if err := applyAdminSettingsStatePatch(&next, input.Patch); err != nil {
			return nil, err
		}
		if (input.Patch["theme"] != nil || input.Patch["language"] != nil) && !s.adminHostSnapshot().DesktopSettings {
			return nil, errors.New("Desktop appearance is unavailable on this host")
		}
	}
	if kind == "tailscale.login" {
		if err := s.checkAdminTSNetLogin(ctx, before.Settings); err != nil {
			return nil, err
		}
	}
	if kind == "asr.request_repair" {
		status, err := a.adminASRStatus(ctx)
		if err != nil {
			return nil, err
		}
		if !status.RepairAvailable {
			return nil, errors.New("Meeting transcription repair is not available; check admin.settings.asr.status")
		}
	}
	if kind == "asr.install" || kind == "asr.install_dialogue" {
		status, err := a.adminASRStatus(ctx)
		if err != nil {
			return nil, err
		}
		if !status.OnlineInstallAvailable || status.Installing || status.DialogueInstalling {
			return nil, errors.New("Online ASR installation is unavailable or already in progress; check admin.settings.asr.status")
		}
		if kind == "asr.install_dialogue" && !status.Installed {
			return nil, errors.New("Install speech recognition before installing dialogue resources.")
		}
	}
	var pairingDevice adminRelayDevice
	if kind == "relay.devices.decide" || kind == "relay.devices.revoke" {
		devices, err := s.adminRelayDevices()
		if err != nil {
			return nil, err
		}
		candidates := devices.Devices
		if kind == "relay.devices.decide" {
			candidates = devices.Pending
		}
		for _, device := range candidates {
			if device.ID == input.DeviceID && (kind != "relay.devices.decide" || device.RequestID == input.PairingRequestID) {
				pairingDevice = device
			}
		}
		if pairingDevice.ID == "" {
			return nil, errors.New("Device or pairing request changed; read admin.settings.relay.devices.list and retry")
		}
	}
	preferences, err := s.Store.UpdatePreferences()
	if err != nil {
		return nil, err
	}
	nextPreferences := preferences
	if input.AutomaticChecks != nil {
		nextPreferences.AutomaticChecks = *input.AutomaticChecks
	}
	if input.AutomaticInstalls != nil {
		nextPreferences.AutomaticInstalls = *input.AutomaticInstalls
	}
	if input.CheckIntervalMinutes != nil {
		nextPreferences.CheckIntervalMinutes = *input.CheckIntervalMinutes
	}
	if kind == "updates.preferences" {
		if input.AutomaticChecks == nil && input.AutomaticInstalls == nil && input.CheckIntervalMinutes == nil {
			return nil, errors.New("Provide at least one update preference")
		}
		if err := nextPreferences.Validate(); err != nil {
			return nil, err
		}
	}
	host := s.adminHostSnapshot()
	if strings.HasPrefix(kind, "updates.") && kind != "updates.preferences" && (host.Updates == nil || !host.Updates.State().Enabled) {
		return nil, errors.New("Signed updates are unavailable on this host")
	}
	if kind == "updates.install" || kind == "updates.restart" {
		state := host.Updates.State()
		if input.Version != state.Version || state.Checking || state.Installing || kind == "updates.restart" && !state.Installed {
			return nil, errors.New("Read admin.settings.updates.get and request the exact available version")
		}
	}
	if strings.HasPrefix(kind, "notifications.") && (!host.NotificationsSupported || host.NotificationsChanged == nil || host.TestNotification == nil) {
		return nil, errors.New("Native notifications are unavailable on this host")
	}
	preview := map[string]any{"operation": "admin.settings." + kind, "request_id": input.RequestID, "host": before.ServerName}
	if input.Revision != "" {
		preview["current_settings"] = adminSafeSettings(before.Settings)
	}
	if kind == "update" {
		next := before
		_ = applyAdminSettingsStatePatch(&next, input.Patch)
		preview["new_settings"] = adminSafeSettings(next.Settings)
		preview["current_desktop"] = before.Desktop
		preview["new_desktop"] = next.Desktop
		preview["appearance_scope"] = "host_desktop"
	}
	if kind == "startup.set" {
		preview["current_startup"] = before.Startup
		preview["new_startup"] = map[string]bool{"enabled": input.Enabled}
		preview["startup_scope"] = "host_desktop"
		preview["startup_notice"] = "Start this host Desktop app when its user logs in. This does not change service auto_start or the requesting client's settings."
	}
	if kind == "asr.request_repair" {
		preview["repair_notice"] = "Download and reinstall the host ASR runtime, SenseVoiceSmall and Silero VAD models. This replaces existing voice input resources. Separate speaker diarization resources are not reinstalled."
	}
	if kind == "asr.install" {
		preview["install_notice"] = "Download and install the host ASR runtime, SenseVoiceSmall and Silero VAD models. Existing voice input resources are replaced. Enable voice input separately after installation."
	}
	if kind == "asr.install_dialogue" {
		preview["install_notice"] = "Download and install or update optional host speaker separation resources for meeting dialogue drafts."
	}
	if kind == "asr.uninstall" {
		preview["uninstall_notice"] = "Remove installed host ASR and optional speaker separation resources. Voice input will be disabled."
	}
	if kind == "relay.pairing.create" {
		preview["pairing_notice"] = "Create a single-device invitation valid for five minutes. Compare the phone's fingerprint and approve its pending request separately before it can access Spool."
	}
	if kind == "relay.pairing.cancel" {
		preview["invitation_id"] = input.InvitationID
	}
	if kind == "relay.devices.decide" || kind == "relay.devices.revoke" {
		preview["device"] = pairingDevice
		preview["approve"] = input.Approve
		preview["device_notice"] = "Compare the device_id fingerprint with the phone. Approving allows this device to reach the Spool login over Relay and LAN; account authentication and member permissions still apply. Revoking disconnects the device."
	}
	if kind == "updates.preferences" {
		preview["before"] = preferences
		preview["after"] = nextPreferences
	}
	if input.Target != "" {
		preview["entry"] = input.Target
		preview["connection_notice"] = "Applying an entry can disconnect clients using it. Tasks continue; reconnect and inspect the operation ID."
	}
	if input.Version != "" {
		preview["version"] = input.Version
		preview["restart"] = input.Restart || kind == "updates.restart"
		preview["idle_notice"] = "The host waits for every chat to finish before installation or restart."
		preview["automatic_update_policy"] = preferences
	}
	if kind == "adb.set" || kind == "asr.set" || kind == "notifications.set" || kind == "remote_desktop.set" || kind == "relay.egress" {
		preview["enabled"] = input.Enabled
	}
	if input.UserID != "" {
		preview["user_id"] = input.UserID
	}
	if input.Name != "" {
		preview["name"] = input.Name
	}
	if kind == "remote_desktop.set" && input.Enabled {
		preview["access_notice"] = "Permitted members can control this computer full desktop beyond project permissions."
	}
	if kind == "adb.set" && input.Enabled {
		preview["access_notice"] = "Permitted members can share Android devices with this host adb for all agents."
	}
	if kind == "relay.egress" && input.Enabled {
		preview["access_notice"] = "The saved Relay origin may use this host for Google OAuth and FCM over HTTPS. Credentials stay on the Relay."
	}
	body, _ := json.MarshalIndent(preview, "", "  ")
	request := chatmodel.ApprovalRequest{Kind: "permission", Title: "Manage host settings", Detail: string(body), DetailI18n: []chatmodel.ApprovalMessage{{Key: "Host administration request: {details}", Args: map[string]string{"details": string(body)}}}}
	if kind == "asr.request_repair" {
		request.DetailI18n = append(request.DetailI18n, chatmodel.ApprovalMessage{Key: "An agent asked to repair meeting transcription by downloading and reinstalling the local ASR runtime and the SenseVoiceSmall and Silero VAD models. This replaces the existing ASR installation, including voice input resources. Separate speaker diarization resources are not reinstalled. Allow the reinstall?"})
	}
	if kind == "relay.devices.decide" {
		request.DetailI18n = append(request.DetailI18n, chatmodel.ApprovalMessage{Key: "Compare this fingerprint with the phone before allowing access."})
	}
	maxSecret := 4096
	secretField := func(name, label string, required bool) {
		request.Fields = append(request.Fields, chatmodel.ApprovalField{Name: name, Label: label, Type: "string", Required: required, Secret: true, MaxLength: &maxSecret})
	}
	if kind == "tailscale.enroll" {
		secretField("auth_key", "Tailscale Auth Key", true)
	}
	if kind == "relay.register" && input.RegistrationToken == "" {
		secretField("registration_token", "Relay registration token", false)
	}
	if kind == "update" && input.ProxyCredentials {
		secretField("proxy_username", "Proxy username", true)
		secretField("proxy_password", "Proxy password", true)
	}
	answer, err := a.requestScopedApproval(ctx, grant.chat, grant.turn, grant.identity.User.ID, request)
	if err != nil {
		return nil, err
	}
	if !answer.Allow {
		return nil, errors.New("The administrator declined the operation")
	}
	if err := a.authorizeAdmin(ctx, grant); err != nil {
		return nil, err
	}
	secrets := map[string]string{}
	for key, value := range answer.Content {
		if value, ok := value.(string); ok {
			secrets[key] = value
		}
	}
	if input.RegistrationToken != "" {
		secrets["registration_token"] = input.RegistrationToken
		input.RegistrationToken = ""
	}
	if kind == "update" && input.ProxyCredentials {
		next := before
		_ = applyAdminSettingsStatePatch(&next, input.Patch)
		u, err := url.Parse(next.ProxyURL)
		if err != nil || u.Host == "" {
			return nil, errors.New("Set a custom proxy address before supplying credentials")
		}
		u.User = url.UserPassword(secrets["proxy_username"], secrets["proxy_password"])
		encoded, _ := json.Marshal(u.String())
		input.Patch["proxy_url"] = encoded
	}
	// 在 Service 锁和单连接事务之外读取原生状态，避免 UI 与数据库互相等待。
	var confirmedStartup *adminStartupState
	if kind == "startup.set" {
		state, err := s.readAdminStartup(ctx)
		if err != nil {
			return nil, err
		}
		confirmedStartup = &state
	}
	// Reserve while holding the service lock, preventing Add/Wait races during
	// shutdown. Never wait for this lock from an MCP worker: Stop holds it while
	// waiting for MCP calls to unwind.
	if !s.mu.TryLock() {
		return nil, errors.New("Host is busy; retry with the same request_id")
	}
	defer s.mu.Unlock()
	if s.closed || s.app != a || s.updating {
		return nil, errors.New("Host is stopping or updating")
	}
	if err := s.flushAdminOperationTerminals(ctx); err != nil {
		return nil, err
	}
	tx, err := s.Store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := authorizeAdminQuery(ctx, tx.QueryRowContext, grant.identity); err != nil {
		return nil, err
	}
	// 批准期间可能已有同一请求落库；事务内先恢复它，再检查修订号和活动操作。
	if v, ok, err := existingAdminOperation(ctx, tx.QueryRowContext, grant.identity.User.ID, input.RequestID, digest); err != nil || ok {
		return v, err
	}
	if input.Revision != "" {
		current, err := readAdminSettings(tx.QueryRowContext, ctx)
		if err != nil {
			return nil, err
		}
		current.Startup = confirmedStartup
		if adminDigest(current) != input.Revision {
			return nil, fmt.Errorf("Settings changed during confirmation; read %s and retry", settingsRead)
		}
	}
	var active bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM admin_operations WHERE status IN ('accepted','running'))`).Scan(&active); err != nil {
		return nil, err
	}
	if active {
		return nil, errors.New("A host operation is still running; inspect admin.settings.operations.list before retrying")
	}
	v := adminOperation{ID: chatmodel.NewID(), RequestID: input.RequestID, Kind: kind, Status: "accepted", CreatedAt: time.Now().UnixMilli()}
	if _, err := tx.ExecContext(ctx, `INSERT INTO admin_operations(id,user_id,request_id,digest,kind,status,created_at) VALUES(?,?,?,?,?,?,?)`, v.ID, grant.identity.User.ID, v.RequestID, digest, kind, v.Status, v.CreatedAt); err != nil {
		return nil, err
	}
	if err := a.agentMCP.commitWrite(ctx, grant, tx.Commit); err != nil {
		return nil, err
	}
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		s.runAdminOperation(v, grant.identity, input, before, preferences, nextPreferences, secrets, host)
	}()
	return v, nil
}

func (s *Service) runAdminOperation(operation adminOperation, identity authIdentity, input adminOperationInput, before adminSettingsState, preferences, nextPreferences UpdatePreferences, secrets map[string]string, host AdminHost) {
	timeout := 3 * time.Minute
	if operation.Kind == "remote_desktop.install" || operation.Kind == "asr.request_repair" || operation.Kind == "asr.install" || operation.Kind == "asr.install_dialogue" {
		timeout = 20 * time.Minute
	}
	var expiresAt int64
	if err := s.Store.db.QueryRowContext(s.ctx, `SELECT expires_at FROM auth_sessions WHERE token_hash=?`, identity.TokenHash).Scan(&expiresAt); err == nil {
		if remaining := time.Until(time.UnixMilli(expiresAt)); remaining < timeout {
			timeout = remaining
		}
	}
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()
	ctx = context.WithValue(ctx, adminExecutionGuardKey{}, func() error { return authorizeAdminQuery(ctx, s.Store.db.QueryRowContext, identity) })
	// Credentials may be revoked during slow enrollment or downloads. Changes
	// are coalesced, and the monitor reads authoritative authorization each time.
	changes := s.Store.changes.subscribe()
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		defer changes.close()
		for {
			select {
			case <-ctx.Done():
				return
			case <-changes.wake:
				if changes.take()&changeAuth != 0 && authorizeAdminQuery(ctx, s.Store.db.QueryRowContext, identity) != nil {
					cancel()
					return
				}
			}
		}
	}()
	defer func() { cancel(); <-monitorDone }()
	_, err := s.Store.db.ExecContext(ctx, `UPDATE admin_operations SET status='running' WHERE id=?`, operation.ID)
	var result any
	if err == nil {
		err = authorizeAdminQuery(ctx, s.Store.db.QueryRowContext, identity)
	}
	if err == nil && input.Revision != "" {
		var current adminSettingsState
		current, err = s.readAdminOperationSettings(ctx, operation.Kind)
		if err == nil && adminDigest(current) != input.Revision {
			err = errors.New("settings_changed")
		}
	}
	if err == nil {
		result, err = s.performAdminOperation(ctx, identity, operation.Kind, input, before, preferences, nextPreferences, secrets, host)
	}
	if err == nil && host.SettingsChanged != nil {
		host.SettingsChanged()
	}
	status := "succeeded"
	if err != nil {
		status = "failed"
		code := "operation_failed"
		if errors.Is(err, errAdminRequired) {
			code = "administrator_revoked"
		}
		if ctx.Err() != nil {
			code = "canceled"
		}
		detail := "Host operation did not complete. Read admin.settings.status before retrying."
		if errors.Is(err, errAdminRequired) {
			detail = "The requesting administrator login is no longer authorized."
		}
		if strings.Contains(err.Error(), "Settings changed") || strings.Contains(err.Error(), "settings_changed") {
			code = "settings_changed"
			detail = "Settings changed during confirmation. Read admin.settings.get and retry with a new request_id."
		}
		if operation.Kind == "startup.set" {
			if code == "settings_changed" {
				detail = "Startup or host settings changed during confirmation. Read admin.settings.startup.get and retry with a new request_id."
			} else if code == "operation_failed" {
				detail = "Desktop login startup did not complete. Check the host system's login items, approve Spool if required, and use the packaged Desktop app. Read admin.settings.startup.get before retrying."
			}
		}
		// Only fixed, host-owned messages can leave the diagnostic boundary.
		// Arbitrary installer/network errors may include paths or credentials.
		for _, safe := range []string{
			"Start Spool Relay before pairing a phone.", "Pairing request expired. Scan a new code.", "Paired device not found.",
			"Meeting transcription repair is not available; check admin.settings.asr.status",
			"ASR installation failed; see host settings for details",
			"Install ASR locally before enabling voice input.",
			"Install speech recognition before installing dialogue resources.",
			"Install voxl locally before enabling remote desktop.", "Disable remote desktop before installing voxl.",
			"Register this server with the relay before enabling it.", "Register and enable the saved Relay first",
			"Relay registration was rejected. Check the token or whether automatic registration is allowed.",
			"The relay is limiting new automatic registrations from this network. Try again later or use a registration token.",
			"Could not register with the relay. Check its address and network connection.",
			"No saved registration for this relay.", "Enable embedded Tailscale before using an Auth Key.",
			"This Tailscale node is already registered. No Auth Key is required.",
			errAdminTailnetApplyRequired.Error(),
			"Read update status and check the available version before requesting an update",
			"An update request is already queued", "The requested update is not installed",
		} {
			if err.Error() == safe {
				detail = safe
				break
			}
		}
		result = map[string]any{"error": code, "detail": detail}
		log.Printf("event=admin_operation_failed id=%q kind=%q code=%q", operation.ID, operation.Kind, code)
	}
	body, marshalErr := json.Marshal(result)
	if marshalErr != nil {
		body = []byte(`{"error":"result_unavailable"}`)
	}
	// 终态与副作用分开保存；重试只更新同一操作，不重新执行已经发生的副作用。
	operation.Status, operation.Result = status, body
	s.adminOperationsMu.Lock()
	if s.adminOperationTerminals == nil {
		s.adminOperationTerminals = map[string]adminOperation{}
	}
	s.adminOperationTerminals[operation.ID] = operation
	s.adminOperationsMu.Unlock()
	if err := s.flushAdminOperationTerminals(context.Background()); err != nil {
		log.Printf("event=admin_operation_status_pending")
	}
}

const adminOperationFlushTimeout = time.Second

var errAdminOperationStatusPending = errors.New("Host operation status could not be saved; retry admin.settings.operations.get or admin.settings.operations.list")

// 终态保留在服务内存中，供读接口、新请求和关闭前恢复；所有写入都有独立的有界期限。
func (s *Service) flushAdminOperationTerminals(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, adminOperationFlushTimeout)
	defer cancel()
	s.adminOperationsMu.Lock()
	pending := make([]adminOperation, 0, len(s.adminOperationTerminals))
	for _, operation := range s.adminOperationTerminals {
		pending = append(pending, operation)
	}
	s.adminOperationsMu.Unlock()
	for _, operation := range pending {
		saved := false
		for attempt := 0; attempt < 4; attempt++ {
			result, err := s.Store.db.ExecContext(ctx, `UPDATE admin_operations SET status=?,result=? WHERE id=?`, operation.Status, string(operation.Result), operation.ID)
			if err == nil {
				var affected int64
				affected, err = result.RowsAffected()
				if err == nil && affected == 1 {
					saved = true
					break
				}
			}
			if attempt == 3 || ctx.Err() != nil {
				break
			}
			timer := time.NewTimer(time.Duration(1<<attempt) * 25 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
			case <-timer.C:
			}
		}
		if !saved {
			return errAdminOperationStatusPending
		}
		s.adminOperationsMu.Lock()
		delete(s.adminOperationTerminals, operation.ID)
		s.adminOperationsMu.Unlock()
	}
	return nil
}

func (s *Service) performAdminOperation(ctx context.Context, identity authIdentity, kind string, input adminOperationInput, before adminSettingsState, preferences, nextPreferences UpdatePreferences, secrets map[string]string, host AdminHost) (any, error) {
	var err error
	check := func() error {
		if err := authorizeAdminQuery(ctx, s.Store.db.QueryRowContext, identity); err != nil {
			return err
		}
		current, err := s.readAdminSettings(ctx)
		if err != nil {
			return err
		}
		if input.Revision != "" && adminDigest(current) != input.Revision {
			return errors.New("Settings changed during confirmation")
		}
		return nil
	}
	switch kind {
	case "update":
		err = s.updateAdminSettings(ctx, identity, input)
		if err == nil {
			return s.adminSettings()
		}
	case "asr.request_repair", "asr.install", "asr.install_dialogue":
		err = s.installAdminASR(ctx, kind)
	case "asr.set":
		err = s.setASREnabled(input.Enabled, check)
	case "asr.uninstall":
		err = s.uninstallASR(ctx, check)
	case "service.apply":
		err = s.applyServiceChanges(input.Target, check)
	case "service.cancel":
		err = s.cancelServiceChanges(input.Target, check)
	case "web.detect_proxy":
		err = s.detectWebProxy(ctx, before.PublicURL, nil)
	case "tailscale.login":
		var address string
		address, err = s.adminTSNetLoginURL(ctx, before.Settings)
		if err == nil {
			return map[string]string{"login_url": address}, nil
		}
	case "tailscale.enroll":
		err = s.RegisterTSNetAuthKey(ctx, secrets["auth_key"])
	case "relay.register":
		err = s.RegisterRelayNamed(ctx, before.RelayURL, secrets["registration_token"], input.Name)
	case "relay.unregister":
		err = s.UnregisterRelay(ctx, before.RelayURL)
	case "relay.egress":
		err = s.updateSettings(func(current *Settings) error { return check() }, func(current *Settings) error {
			if input.Enabled && (!current.RelayEnabled || s.relayRegistering || !s.relayRegisteredLocked(current.RelayURL)) {
				return errors.New("Register and enable the saved Relay first")
			}
			return current.setRelayEgress(input.Enabled)
		})
	case "relay.pairing.create":
		return s.createAdminRelayPairing(ctx, identity.User.ID)
	case "relay.pairing.cancel":
		err = s.cancelRelayInvitation(input.InvitationID, check)
	case "relay.devices.decide":
		err = s.decideRelayDevice(input.PairingRequestID, input.DeviceID, input.Approve, check)
	case "relay.devices.revoke":
		err = s.revokeRelayDevice(input.DeviceID, check)
	case "remote_desktop.install":
		err = s.InstallVoxl(ctx)
	case "remote_desktop.set":
		err = s.setRemoteDesktopEnabled(input.Enabled, check)
	case "remote_desktop.disconnect":
		err = s.disconnectRemoteDesktopUser(input.UserID, check)
	case "adb.set":
		err = s.setADBBridgeEnabled(input.Enabled, check)
	case "updates.preferences":
		s.Store.settingsMu.Lock()
		defer s.Store.settingsMu.Unlock()
		current, readErr := s.Store.UpdatePreferences()
		if readErr != nil {
			return nil, readErr
		}
		if current != preferences {
			return nil, errors.New("Update preferences changed during confirmation")
		}
		if err := authorizeAdminQuery(ctx, s.Store.db.QueryRowContext, identity); err != nil {
			return nil, err
		}
		err = s.Store.saveUpdatePreferencesLocked(nextPreferences)
	case "updates.check":
		host.Updates.Check()
		if host.Updates.State().Error != "" {
			return nil, errors.New("Update check failed")
		}
		return s.adminUpdates()
	case "updates.install", "updates.restart":
		guard := func() error { return authorizeAdminQuery(s.ctx, s.Store.db.QueryRowContext, identity) }
		err = host.Updates.RequestUpdate(input.Version, kind == "updates.install", input.Restart || kind == "updates.restart", guard)
		if err == nil {
			return map[string]any{"queued": true, "version": input.Version, "wait_for_idle": true}, nil
		}
	case "startup.set":
		return s.setAdminStartup(ctx, identity, input, before, host)
	case "notifications.set":
		if input.Enabled {
			err = host.TestNotification(ctx)
		}
		if err == nil {
			err = authorizeAdminQuery(ctx, s.Store.db.QueryRowContext, identity)
		}
		if err == nil {
			err = s.Store.SaveDesktopNotificationsEnabled(input.Enabled)
		}
		if err == nil {
			host.NotificationsChanged(input.Enabled)
		}
	case "notifications.test":
		err = host.TestNotification(ctx)
	default:
		err = fmt.Errorf("Unknown administrator operation")
	}
	return map[string]bool{"completed": err == nil}, err
}
