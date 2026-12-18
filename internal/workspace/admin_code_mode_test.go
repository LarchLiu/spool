package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spool/internal/appupdate"
	chatmodel "spool/internal/model"
	"spool/internal/tailnet"
	"spool/relay"
)

type adminCodeModeFixture struct {
	service *Service
	app     *App
	user    User
	grant   agentMCPGrant
	m       federationCodeModeFixture
}

func newAdminCodeModeFixture(t *testing.T) adminCodeModeFixture {
	t.Helper()
	s, _ := settingsService(t)
	u := testUser(t, s.Store, "administrator")
	p := testProject(t, s.Store, u)
	chat, err := s.Store.CreateChat(u.ID, p.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	_, identity, err := s.Store.login(u.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	m := newFederationCodeModeFixture(t, remoteFixture{a: s.app, origin: chat.ID, identity: identity})
	s.app.agentMCP.mu.Lock()
	grant := *s.app.agentMCP.grants[tokenHash(m.config.Token)]
	grant.steers = nil
	s.app.agentMCP.mu.Unlock()
	return adminCodeModeFixture{s, s.app, u, grant, m}
}

func (f adminCodeModeFixture) call(ctx context.Context, name string, args any) (any, error) {
	body, _ := json.Marshal(args)
	return f.app.callCodeModeCapability(ctx, f.grant, "admin.settings."+name, body)
}

func (f adminCodeModeFixture) execute(t *testing.T, name string, args any, decide func(*chatmodel.ApprovalRequest) approvalInput, transport bool) (any, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	type result struct {
		v   any
		err error
	}
	done := make(chan result, 1)
	go func() {
		if !transport {
			v, err := f.call(ctx, name, args)
			done <- result{v, err}
			return
		}
		body, _ := json.Marshal(args)
		code := `return await api.call("admin.settings.` + name + `",` + string(body) + `);`
		res := f.m.rpc(ctx, f.m.config.Token, "tools/call", map[string]any{"name": "execute", "arguments": map[string]string{"code": code}})
		var response federationCodeModeResponse
		if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil {
			done <- result{nil, err}
			return
		}
		if response.Result.IsError {
			done <- result{nil, errors.New(response.Result.Content[0].Text)}
			return
		}
		var value any
		err := json.Unmarshal(response.Result.Structured.Result, &value)
		done <- result{value, err}
	}()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	answered := false
	for {
		select {
		case result := <-done:
			if decide != nil && !answered {
				t.Fatalf("operation completed before confirmation: %v", result.err)
			}
			return result.v, result.err
		case <-ctx.Done():
			t.Fatal("administrator operation timed out")
			return nil, ctx.Err()
		case <-ticker.C:
			if answered {
				continue
			}
			f.app.liveMu.Lock()
			pending := f.app.live[f.grant.chat].PendingApproval
			f.app.liveMu.Unlock()
			if pending == nil {
				continue
			}
			if decide == nil {
				t.Fatal("unexpected confirmation")
			}
			input := decide(pending)
			input.ID, input.TurnID = pending.ID, f.grant.turn
			chat, _ := f.app.store.getSession(f.grant.chat)
			status, err := f.app.resolveChatApproval(chat, f.user.ID, input)
			if err != nil {
				cancel()
				<-done
				return nil, fmt.Errorf("approval: %d %w", status, err)
			}
			answered = true
		}
	}
}

func adminOperationID(t *testing.T, value any) string {
	t.Helper()
	body, _ := json.Marshal(value)
	var v adminOperation
	if err := json.Unmarshal(body, &v); err != nil || v.ID == "" {
		t.Fatalf("invalid operation: %s %v", body, err)
	}
	return v.ID
}

func (f adminCodeModeFixture) wait(t *testing.T, id string) adminOperation {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		v, err := scanAdminOperation(f.app.store.db.QueryRow(`SELECT `+adminOperationColumns+` FROM admin_operations WHERE id=?`, id))
		if err != nil {
			t.Fatal(err)
		}
		if v.Status != "accepted" && v.Status != "running" {
			return v
		}
		select {
		case <-deadline.C:
			t.Fatalf("operation did not complete: %+v", v)
		case <-tick.C:
		}
	}
}

func TestAdminCodeModeRemoteSettingsAndIdempotency(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	if f.grant.identity.privateDesktopIngress {
		t.Fatal("test must use a remote-client login")
	}
	read, err := f.call(t.Context(), "get", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	revision := read.(map[string]any)["revision"].(string)
	args := map[string]any{"request_id": "runtime-settings", "revision": revision, "patch": map[string]any{"idle_minutes": 27, "history_cache_mib": 96, "host": "0.0.0.0"}}
	approve := func(p *chatmodel.ApprovalRequest) approvalInput {
		if p.Title != "Manage host settings" || !strings.Contains(p.Detail, "27") {
			t.Fatalf("missing reviewable preview: %+v", p)
		}
		return approvalInput{Allow: true}
	}
	value, err := f.execute(t, "update", args, approve, true)
	if err != nil {
		t.Fatal(err)
	}
	id := adminOperationID(t, value)
	if operation := f.wait(t, id); operation.Status != "succeeded" {
		t.Fatalf("settings failed: %+v", operation)
	}
	saved, _ := f.service.Store.Settings()
	if saved.IdleMinutes != 27 || saved.HistoryCacheMiB != 96 || saved.Host != "0.0.0.0" || f.service.runner.IdleTimeout != 27*time.Minute || f.service.Store.historyCache.maxBytes != 96<<20 {
		t.Fatalf("runtime changes were not applied: %+v", saved)
	}
	if !f.service.Status().RestartRequired {
		t.Fatal("network change did not remain pending")
	}
	value, err = f.call(t.Context(), "update", args)
	if err != nil || adminOperationID(t, value) != id {
		t.Fatalf("retry not idempotent: %v", err)
	}
	args["patch"] = map[string]any{"idle_minutes": 28}
	if _, err := f.call(t.Context(), "update", args); err == nil {
		t.Fatal("request ID accepted different content")
	}
	read, err = f.call(t.Context(), "get", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	value, err = f.execute(t, "service.cancel", map[string]any{"request_id": "cancel-web", "target": "web", "revision": read.(map[string]any)["revision"]}, approve, false)
	if err != nil {
		t.Fatal(err)
	}
	if operation := f.wait(t, adminOperationID(t, value)); operation.Status != "succeeded" {
		t.Fatalf("cancel failed: %+v", operation)
	}
	saved, _ = f.service.Store.Settings()
	if saved.Host != "127.0.0.1" || saved.IdleMinutes != 27 {
		t.Fatalf("cancel changed unrelated fields: %+v", saved)
	}
}

func TestAdminCodeModeAuthorizationAndApprovalBoundaries(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	for _, tc := range []struct {
		name string
		args any
	}{
		{"update", map[string]any{"request_id": "bad", "revision": strings.Repeat("0", 64), "patch": map[string]any{"port": 0}}},
		{"adb.set", map[string]any{"request_id": "bad", "enabled": true, "unknown": true}},
		{"updates.preferences", map[string]any{"request_id": "bad", "check_interval_minutes": 31}},
	} {
		if _, err := f.call(t.Context(), tc.name, tc.args); err == nil {
			t.Fatalf("invalid request accepted: %s", tc.name)
		}
	}
	args := map[string]any{"request_id": "denied", "enabled": false}
	if _, err := f.execute(t, "adb.set", args, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{} }, false); err == nil {
		t.Fatal("denied operation ran")
	}
	var count int
	_ = f.service.Store.db.QueryRow(`SELECT count(*) FROM admin_operations`).Scan(&count)
	if count != 0 {
		t.Fatal("denied operation reserved background work")
	}
	// A shared controller cannot answer the requesting administrator's prompt.
	other := testUser(t, f.service.Store, "ordinary")
	project, _ := f.service.Store.Project(func() string { chat, _ := f.service.Store.getSession(f.grant.chat); return chat.ProjectID }())
	project.SharedChats = true
	project.Members = []string{f.user.ID, other.ID}
	project.MemberAccess = map[string]string{other.ID: "control"}
	if _, err := f.service.Store.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	_, err := f.execute(t, "adb.set", map[string]any{"request_id": "private-approval", "enabled": false}, func(p *chatmodel.ApprovalRequest) approvalInput {
		chat, _ := f.service.Store.getSession(f.grant.chat)
		status, err := f.app.resolveChatApproval(chat, other.ID, approvalInput{ID: p.ID, TurnID: f.grant.turn, Allow: true})
		if status != 403 || err == nil {
			t.Fatalf("other member approved: %d %v", status, err)
		}
		return approvalInput{Allow: true}
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	var id string
	_ = f.service.Store.db.QueryRow(`SELECT id FROM admin_operations`).Scan(&id)
	if operation := f.wait(t, id); operation.Status != "succeeded" {
		t.Fatalf("ADB switch failed: %+v", operation)
	}
	_, otherIdentity, err := f.service.Store.login(other.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	otherGrant := f.grant
	otherGrant.identity = otherIdentity
	otherGrant.token = ""
	if len(f.app.adminCodeModeCapabilities(otherGrant)) != 0 {
		t.Fatal("ordinary member discovered host administration")
	}
	f.app.restrictAgentMCPWrites(f.m.config, f.grant.turn)
	if _, err := f.call(t.Context(), "adb.set", map[string]any{"request_id": "plan", "enabled": false}); err == nil {
		t.Fatal("plan mode offered write")
	}
	if _, err := f.call(t.Context(), "status", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Store.db.Exec(`UPDATE user_administrators SET enabled=0 WHERE user_id=?`, f.user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.call(t.Context(), "get", map[string]any{}); err == nil {
		t.Fatal("stale grant retained administrator access")
	}
}

func TestAdminCodeModeStaleConfirmationAndSecrets(t *testing.T) {
	f := newAdminCodeModeFixture(t)
	read, _ := f.service.adminSettings()
	revision := read["revision"]
	args := map[string]any{"request_id": "stale", "revision": revision, "patch": map[string]any{"idle_minutes": 37}}
	_, err := f.execute(t, "update", args, func(*chatmodel.ApprovalRequest) approvalInput {
		if err := f.service.UpdateSettings(func(v *Settings) error { v.ServerName = "Changed"; return nil }); err != nil {
			t.Fatal(err)
		}
		return approvalInput{Allow: true}
	}, false)
	if err == nil {
		t.Fatal("stale approval overwrote current settings")
	}
	read, _ = f.service.adminSettings()
	value, err := f.execute(t, "update", map[string]any{"request_id": "secret-proxy", "revision": read["revision"], "patch": map[string]any{"proxy_url": "http://127.0.0.1:9", "use_system_proxy": false, "proxy_enabled": false}, "proxy_credentials": true}, func(p *chatmodel.ApprovalRequest) approvalInput {
		if len(p.Fields) != 2 || !p.Fields[0].Secret || !p.Fields[1].Secret {
			t.Fatalf("no secret fields: %+v", p.Fields)
		}
		return approvalInput{Allow: true, Content: map[string]any{"proxy_username": "private-user", "proxy_password": "private-password"}}
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	operation := f.wait(t, adminOperationID(t, value))
	if operation.Status != "succeeded" {
		t.Fatalf("proxy save failed: %+v", operation)
	}
	settings, _ := f.service.Store.Settings()
	if !strings.Contains(settings.ProxyURL, "private-password") {
		t.Fatal("secret was not stored")
	}
	read, _ = f.service.adminSettings()
	safe, _ := json.Marshal(read)
	for _, body := range []string{string(safe), string(operation.Result)} {
		if strings.Contains(body, "private-password") || strings.Contains(body, "private-user") {
			t.Fatalf("credentials leaked: %s", body)
		}
	}
	rows, err := f.service.Store.db.Query(`SELECT summary FROM turn_actions`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var summary string
		_ = rows.Scan(&summary)
		if strings.Contains(summary, "private-") {
			t.Fatal("secret leaked into audit")
		}
	}
}

func TestAdminCodeModeApplyPreservesAppAndRejectsRevokedApproval(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	if err := f.service.UpdateSettings(func(v *Settings) error { v.WebEnabled = false; return nil }); err != nil {
		t.Fatal(err)
	}
	read, _ := f.service.adminSettings()
	value, err := f.execute(t, "service.apply", map[string]any{"request_id": "apply-web", "revision": read["revision"], "target": "web"}, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }, false)
	if err != nil {
		t.Fatal(err)
	}
	if operation := f.wait(t, adminOperationID(t, value)); operation.Status != "succeeded" {
		t.Fatalf("apply failed: %+v", operation)
	}
	if f.service.app != f.app || f.service.Status().Address != "" {
		t.Fatal("entry change replaced the App or did not stop Web")
	}
	if _, err := f.call(t.Context(), "operations.get", map[string]any{"id": adminOperationID(t, value)}); err != nil {
		t.Fatal("operation could not be recovered after entry stopped", err)
	}
	_, err = f.execute(t, "adb.set", map[string]any{"request_id": "revoke-pending", "enabled": false}, func(*chatmodel.ApprovalRequest) approvalInput {
		if _, err := f.service.Store.db.Exec(`UPDATE user_administrators SET enabled=0 WHERE user_id=?`, f.user.ID); err != nil {
			t.Fatal(err)
		}
		return approvalInput{Allow: true}
	}, false)
	if err == nil {
		t.Fatal("administrator revocation during approval was ignored")
	}
}

// Keep the ordinary HTTP client contract: new management operations are MCP
// capabilities, not a new unprotected settings endpoint.
func TestAdminCodeModeHasNoHTTPManagementFallback(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	for _, path := range []string{"/api/admin/settings", "/api/admin/updates"} {
		r := localRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, r)
		if w.Code == http.StatusOK {
			t.Fatal("unprotected administration route", path)
		}
	}
}

func TestAdminCodeModeNativePoliciesAndNotificationScope(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	if _, err := f.call(t.Context(), "updates.check", map[string]any{"request_id": "unsupported"}); err == nil {
		t.Fatal("headless updater did not report unavailable")
	}
	if _, err := f.call(t.Context(), "notifications.set", map[string]any{"request_id": "unsupported-notifications", "enabled": true}); err == nil {
		t.Fatal("headless notifications did not report unavailable")
	}
	var notifications atomic.Int32
	f.service.ConfigureAdminHost(AdminHost{Version: "1.2.3", NotificationsSupported: true, NotificationsChanged: func(enabled bool) {
		if enabled {
			notifications.Add(1)
		}
	}, TestNotification: func(context.Context) error { return nil }})
	approve := func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"notifications.set", map[string]any{"request_id": "notifications", "enabled": true}},
		{"updates.preferences", map[string]any{"request_id": "update-policy", "automatic_checks": false, "check_interval_minutes": 30}},
	} {
		value, err := f.execute(t, tc.name, tc.args, approve, false)
		if err != nil {
			t.Fatal(err)
		}
		if operation := f.wait(t, adminOperationID(t, value)); operation.Status != "succeeded" {
			t.Fatalf("native operation failed: %+v", operation)
		}
	}
	if enabled, err := f.service.Store.DesktopNotificationsEnabled(); err != nil || !enabled || notifications.Load() != 1 {
		t.Fatalf("notification preference not applied: %v %v", enabled, err)
	}
	if prefs, err := f.service.Store.UpdatePreferences(); err != nil || prefs.AutomaticChecks || prefs.CheckIntervalMinutes != 30 || prefs.AutomaticInstalls {
		t.Fatalf("policy patch overwrote other fields: %+v %v", prefs, err)
	}
	value, err := f.call(t.Context(), "notifications.get", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if value.(map[string]any)["scope"] != "host_desktop" {
		t.Fatal("notification scope missing")
	}
}

func TestAdminCodeModeQueuedUpgradeWaitsForRequestingChat(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	var installed atomic.Int32
	c := appupdate.New(appupdate.Options{Enabled: true, Events: f.service.UpdateEvents(), Preferences: func() (appupdate.Preferences, error) { return appupdate.Preferences{}, nil }, Check: func(context.Context) (*appupdate.Release, error) {
		return &appupdate.Release{Version: "2.0.0", Install: func(context.Context, func(int64, int64)) error { installed.Add(1); return nil }}, nil
	}, Acquire: f.service.AcquireUpdate})
	t.Cleanup(c.Close)
	c.Check()
	c.Start()
	f.service.ConfigureAdminHost(AdminHost{Updates: c, Version: "1.0.0"})
	f.app.turnMu.Lock()
	f.app.runningTurns++
	f.app.turnMu.Unlock()
	value, err := f.execute(t, "updates.install", map[string]any{"request_id": "install", "version": "2.0.0"}, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }, false)
	if err != nil {
		t.Fatal(err)
	}
	if operation := f.wait(t, adminOperationID(t, value)); operation.Status != "succeeded" || !strings.Contains(string(operation.Result), `"queued":true`) {
		t.Fatalf("update not queued: %+v", operation)
	}
	if installed.Load() != 0 {
		t.Fatal("installation ran during its requesting chat")
	}
	f.app.finishWork()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for !c.State().Installed {
		select {
		case <-deadline.C:
			t.Fatalf("update did not resume on idle: %+v", c.State())
		case <-ticker.C:
		}
	}
	if installed.Load() != 1 {
		t.Fatal("queued update ran more than once")
	}
}

func TestAdminCodeModeShutdownCancelsOwnedBackgroundWork(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	started := make(chan struct{})
	f.service.ConfigureAdminHost(AdminHost{NotificationsSupported: true, NotificationsChanged: func(bool) {}, TestNotification: func(ctx context.Context) error { close(started); <-ctx.Done(); return ctx.Err() }})
	value, err := f.execute(t, "notifications.test", map[string]any{"request_id": "slow-native"}, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }, false)
	if err != nil {
		t.Fatal(err)
	}
	id := adminOperationID(t, value)
	<-started
	f.m.release()
	root := f.service.Store.Root()
	closed := make(chan error, 1)
	go func() { closed <- f.service.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown deadlocked with administrator background work")
	}
	store, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	operation, err := scanAdminOperation(store.db.QueryRow(`SELECT `+adminOperationColumns+` FROM admin_operations WHERE id=?`, id))
	if err != nil || operation.Status != "failed" || !strings.Contains(string(operation.Result), "canceled") {
		t.Fatalf("shutdown did not retain terminal status: %+v %v", operation, err)
	}
}

func TestAdminCodeModeRoleRevocationCancelsSlowOperation(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	started := make(chan struct{})
	f.service.ConfigureAdminHost(AdminHost{NotificationsSupported: true, NotificationsChanged: func(bool) {}, TestNotification: func(ctx context.Context) error { close(started); <-ctx.Done(); return ctx.Err() }})
	value, err := f.execute(t, "notifications.set", map[string]any{"request_id": "revoke-background", "enabled": true}, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }, false)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	admin := false
	if _, err := f.service.Store.SaveUser(UserInput{ID: f.user.ID, Username: f.user.Username, Nickname: f.user.Nickname, Admin: &admin}); err != nil {
		t.Fatal(err)
	}
	operation := f.wait(t, adminOperationID(t, value))
	if operation.Status != "failed" {
		t.Fatalf("revoked background operation completed: %+v", operation)
	}
	if enabled, err := f.service.Store.DesktopNotificationsEnabled(); err != nil || enabled {
		t.Fatalf("revoked operation saved preference: %v %v", enabled, err)
	}
}

func TestAdminCodeModeTailscaleEnrollmentUsesPrivateField(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	if err := f.service.UpdateSettings(func(v *Settings) error { v.TSNetEnabled = true; return nil }); err != nil {
		t.Fatal(err)
	}
	key := testTailnetAuthKey()
	received := make(chan string, 1)
	f.service.enrollTailnet = func(ctx context.Context, root string, options tailnet.Options, report func(tailnet.Status)) error {
		received <- options.AuthKey
		return nil
	}
	settings, _ := f.service.adminSettings()
	value, err := f.execute(t, "tailscale.enroll", map[string]any{"request_id": "enroll", "revision": settings["revision"]}, func(p *chatmodel.ApprovalRequest) approvalInput {
		if len(p.Fields) != 1 || !p.Fields[0].Secret || p.Fields[0].Name != "auth_key" || strings.Contains(p.Detail, key) {
			t.Fatalf("invalid Auth Key disclosure: %+v", p)
		}
		return approvalInput{Allow: true, Content: map[string]any{"auth_key": key}}
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	operation := f.wait(t, adminOperationID(t, value))
	if operation.Status != "succeeded" {
		t.Fatalf("enrollment failed: %+v", operation)
	}
	select {
	case got := <-received:
		if got != key {
			t.Fatal("wrong Auth Key")
		}
	default:
		t.Fatal("enrollment was not called")
	}
	if strings.Contains(string(operation.Result), key) {
		t.Fatal("Auth Key leaked into operation result")
	}
	if status := f.service.Status(); status.TSNet.State != "Registered" || f.service.app != f.app {
		t.Fatalf("enrollment restarted or failed: %+v", status.TSNet)
	}
}

func TestAdminCodeModeRelayRegistrationAndEgress(t *testing.T) {
	t.Setenv("SPOOL_RELAY_REGISTRATION_TOKEN", "")
	f := newAdminCodeModeFixture(t)
	broker, token := testRelayBroker(t)
	public := httptest.NewServer(broker)
	t.Cleanup(public.Close)
	port := reserveRelayPort(t, f.service)
	if err := f.service.UpdateSettings(func(v *Settings) error { v.RelayURL = public.URL; v.RelayLANPort = port; return nil }); err != nil {
		t.Fatal(err)
	}
	invoke := func(name, request string, extra map[string]any, decide func(*chatmodel.ApprovalRequest) approvalInput) {
		t.Helper()
		settings, err := f.service.adminSettings()
		if err != nil {
			t.Fatal(err)
		}
		args := map[string]any{"request_id": request, "revision": settings["revision"]}
		for key, v := range extra {
			args[key] = v
		}
		value, err := f.execute(t, name, args, decide, false)
		if err != nil {
			t.Fatal(err)
		}
		operation := f.wait(t, adminOperationID(t, value))
		if operation.Status != "succeeded" {
			t.Fatalf("%s failed: %+v", name, operation)
		}
		if strings.Contains(string(operation.Result), token) {
			t.Fatalf("%s leaked registration token", name)
		}
	}
	approve := func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }
	invoke("relay.register", "register", nil, func(p *chatmodel.ApprovalRequest) approvalInput {
		if len(p.Fields) != 1 || !p.Fields[0].Secret || strings.Contains(p.Detail, token) {
			t.Fatalf("invalid Relay credential disclosure: %+v", p)
		}
		return approvalInput{Allow: true, Content: map[string]any{"registration_token": token}}
	})
	if !f.service.Status().Relay.Registered {
		t.Fatal("Relay not registered")
	}
	invoke("update", "enable", map[string]any{"patch": map[string]any{"relay_enabled": true}}, approve)
	invoke("service.apply", "apply", map[string]any{"target": "relay"}, approve)
	waitTailnet(t, f.service, func(status ServiceStatus) bool { return status.Relay.State == "connected" })
	invoke("relay.egress", "egress", map[string]any{"enabled": true}, approve)
	saved, _ := f.service.Store.Settings()
	if saved.RelayEgressOrigin != public.URL {
		t.Fatalf("wrong authorized origin: %q", saved.RelayEgressOrigin)
	}
	invoke("relay.unregister", "unregister", nil, approve)
	if f.service.Status().Relay.Registered || f.service.app != f.app {
		t.Fatal("unregister retained registration or replaced the App")
	}
}

func TestAdminSettingsRelayPublicAccessFromSuppliedToken(t *testing.T) {
	t.Setenv("SPOOL_RELAY_REGISTRATION_TOKEN", "")
	f := newAdminCodeModeFixture(t)
	broker, public := relayWebPublicServer(t, relay.ServerOptions{})
	_, token, err := broker.CreateRegistration("natural language registration")
	if err != nil {
		t.Fatal(err)
	}
	invoke := func(name, request string, extra map[string]any) adminOperation {
		t.Helper()
		settings, err := f.service.adminSettings()
		if err != nil {
			t.Fatal(err)
		}
		args := map[string]any{"request_id": request, "revision": settings["revision"]}
		for key, value := range extra {
			args[key] = value
		}
		value, err := f.execute(t, name, args, func(p *chatmodel.ApprovalRequest) approvalInput {
			if strings.Contains(p.Detail, token) || len(p.Fields) != 0 {
				t.Fatal("provided token was echoed or required entering it a second time")
			}
			return approvalInput{Allow: true}
		}, true)
		if err != nil {
			t.Fatal(err)
		}
		operation := f.wait(t, adminOperationID(t, value))
		if operation.Status != "succeeded" || strings.Contains(string(operation.Result), token) {
			t.Fatalf("%s failed or disclosed the token: %+v; relay: %+v", name, operation, f.service.Status().Relay)
		}
		return operation
	}
	invoke("update", "set-address", map[string]any{"patch": map[string]any{"relay_url": public.URL, "relay_lan_port": reserveRelayPort(t, f.service)}})
	registered := invoke("relay.register", "register-provided-token", map[string]any{"registration_token": token})
	settings, _ := f.service.adminSettings()
	value, err := f.call(t.Context(), "relay.register", map[string]any{"request_id": "register-provided-token", "revision": settings["revision"], "registration_token": token})
	if err != nil || adminOperationID(t, value) != registered.ID {
		t.Fatalf("provided credential retry was not idempotent: %v", err)
	}
	invoke("update", "enable-public-access", map[string]any{"patch": map[string]any{"relay_enabled": true, "relay_web_enabled": true}})
	invoke("service.apply", "apply-public-access", map[string]any{"target": "relay"})
	waitTailnet(t, f.service, func(status ServiceStatus) bool { return status.Relay.State == "connected" && status.Relay.WebURL != "" })
	value, err = f.call(t.Context(), "status", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	address := value.(map[string]any)["relay"].(map[string]any)["web_url"].(string)
	if !strings.HasPrefix(address, "https://") || !strings.Contains(address, ".web.relay.localhost:") {
		t.Fatalf("no actual Relay public URL: %q", address)
	}
	response, err := public.Client().Get(strings.TrimSuffix(address, "/") + "/api/me")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("returned public URL does not route to authenticated Spool: %d", response.StatusCode)
	}
	invoke("update", "disable-public-access", map[string]any{"patch": map[string]any{"relay_web_enabled": false}})
	invoke("service.apply", "apply-private-relay", map[string]any{"target": "relay"})
	waitTailnet(t, f.service, func(status ServiceStatus) bool { return status.Relay.State == "connected" && status.Relay.WebURL == "" })
	rows, err := f.service.Store.db.Query(`SELECT summary FROM turn_actions`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var summary string
		if err := rows.Scan(&summary); err != nil || strings.Contains(summary, token) {
			t.Fatal("provided token leaked into host audit")
		}
	}
}
