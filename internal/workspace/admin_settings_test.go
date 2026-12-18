package workspace

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	chatmodel "spool/internal/model"
	"spool/internal/testutil/voxlfixture"
)

func TestAdminSettingsNamespaceAndRemoteAppearance(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	var refreshed atomic.Int32
	f.service.ConfigureAdminHost(AdminHost{DesktopSettings: true, Version: "1.2.3-test", SettingsChanged: func() { refreshed.Add(1) }})
	if err := f.service.Store.SaveUIPreferences(f.user.ID, UIPreferences{"light", "ja"}); err != nil {
		t.Fatal(err)
	}
	caps, err := f.app.codeModeCapabilities(f.grant)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, cap := range caps {
		if strings.HasPrefix(cap.ID, "admin.") && !strings.HasPrefix(cap.ID, "admin.settings.") {
			t.Fatalf("management capability outside settings: %s", cap.ID)
		}
		seen[cap.ID] = true
	}
	for _, name := range []string{"get", "update", "startup.get", "startup.set", "asr.status", "asr.request_repair", "tailscale.login", "updates.check", "notifications.set", "operations.list"} {
		if !seen["admin.settings."+name] {
			t.Fatalf("missing unified settings capability: %s", name)
		}
	}
	for _, old := range []string{"settings.get", "settings.update", "asr.status", "asr.request_repair", "admin.settings_get", "admin.status"} {
		if _, err := f.app.callCodeModeCapability(t.Context(), f.grant, old, json.RawMessage(`{}`)); err == nil {
			t.Fatalf("legacy capability remains callable: %s", old)
		}
	}
	read, err := f.call(t.Context(), "get", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	result := read.(map[string]any)
	if result["version"] != "1.2.3-test" || result["desktop_supported"] != true || result["desktop"] != DefaultUIPreferences() {
		t.Fatalf("host version/appearance missing: %+v", result)
	}
	args := map[string]any{"request_id": "appearance", "revision": result["revision"], "patch": map[string]any{"theme": "dark", "language": "zh-CN", "idle_minutes": 24, "history_cache_mib": 96, "host": "0.0.0.0"}}
	value, err := f.execute(t, "update", args, func(p *chatmodel.ApprovalRequest) approvalInput {
		for _, want := range []string{"current_desktop", "new_desktop", "dark", "zh-CN", "host_desktop"} {
			if !strings.Contains(p.Detail, want) {
				t.Fatalf("approval missing %s: %s", want, p.Detail)
			}
		}
		return approvalInput{Allow: true}
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if operation := f.wait(t, adminOperationID(t, value)); operation.Status != "succeeded" {
		t.Fatalf("remote appearance failed: %+v", operation)
	}
	if got, err := f.service.Store.UIPreferences(""); err != nil || got != (UIPreferences{"dark", "zh-CN"}) || refreshed.Load() != 1 {
		t.Fatalf("host appearance not saved/refreshed: %+v %v", got, err)
	}
	if got, err := f.service.Store.UIPreferences(f.user.ID); err != nil || got != (UIPreferences{"light", "ja"}) {
		t.Fatalf("remote client's preferences changed: %+v %v", got, err)
	}
	settings, _ := f.service.Store.Settings()
	if settings.IdleMinutes != 24 || settings.HistoryCacheMiB != 96 || f.service.runner.IdleTimeout != 24*time.Minute || !f.service.Status().RestartRequired || f.service.app != f.app {
		t.Fatalf("runtime or pending network settings changed incorrectly: %+v", settings)
	}
	// Native ingress grants use the same administrator rule as remote clients.
	ordinary := testUser(t, f.service.Store, "ordinary-native")
	project := testProject(t, f.service.Store, ordinary)
	chat, err := f.service.Store.CreateChat(ordinary.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	_, identity, err := f.service.Store.login(ordinary.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	identity.privateDesktopIngress = true
	grant := agentMCPGrant{identity: identity, chat: chat.ID, ctx: t.Context()}
	if caps := f.app.adminCodeModeCapabilities(grant); len(caps) != 0 {
		t.Fatal("native ordinary member discovered host settings")
	}
	if _, err := f.app.callCodeModeCapability(t.Context(), grant, "admin.settings.get", json.RawMessage(`{}`)); err == nil {
		t.Fatal("native ingress bypassed the administrator requirement")
	}
}

func TestAdminSettingsAppearanceRevisionAndAtomicSave(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	read, _ := f.service.adminSettings()
	if _, err := f.call(t.Context(), "update", map[string]any{"request_id": "headless", "revision": read["revision"], "patch": map[string]any{"theme": "dark"}}); err == nil {
		t.Fatal("headless host advertised a usable Desktop appearance write")
	}
	f.service.ConfigureAdminHost(AdminHost{DesktopSettings: true})
	before, _ := f.service.Store.Settings()
	args := map[string]any{"request_id": "stale-appearance", "revision": read["revision"], "patch": map[string]any{"theme": "dark", "idle_minutes": 34}}
	_, err := f.execute(t, "update", args, func(*chatmodel.ApprovalRequest) approvalInput {
		if err := f.service.Store.SaveUIPreferences("", UIPreferences{"light", "ja"}); err != nil {
			t.Fatal(err)
		}
		return approvalInput{Allow: true}
	}, false)
	if err == nil {
		t.Fatal("manual appearance edit was overwritten by a stale approval")
	}
	if settings, _ := f.service.Store.Settings(); settings.IdleMinutes != before.IdleMinutes {
		t.Fatal("rejected appearance approval partially saved runtime settings")
	}
	read, _ = f.service.adminSettings()
	// A storage failure saving appearance must also roll back service settings.
	if _, err := f.service.Store.db.Exec(`CREATE TRIGGER fail_desktop_save BEFORE INSERT ON settings WHEN NEW.key='ui:desktop' BEGIN SELECT RAISE(ABORT,'fixture write failure'); END`); err != nil {
		t.Fatal(err)
	}
	args["request_id"], args["revision"] = "storage-failure", read["revision"]
	value, err := f.execute(t, "update", args, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }, false)
	if err != nil {
		t.Fatal(err)
	}
	if operation := f.wait(t, adminOperationID(t, value)); operation.Status != "failed" {
		t.Fatalf("storage failure did not fail the operation: %+v", operation)
	}
	if settings, _ := f.service.Store.Settings(); settings != before || f.service.runner.IdleTimeout != time.Duration(before.IdleMinutes)*time.Minute {
		t.Fatal("failed appearance transaction changed persisted or running configuration")
	}
	if got, _ := f.service.Store.UIPreferences(""); got != (UIPreferences{"light", "ja"}) {
		t.Fatal("failed transaction changed appearance")
	}
	if _, err := f.service.Store.db.Exec(`DROP TRIGGER fail_desktop_save`); err != nil {
		t.Fatal(err)
	}
	args["request_id"] = "plan-during-approval"
	_, err = f.execute(t, "update", args, func(*chatmodel.ApprovalRequest) approvalInput {
		f.app.restrictAgentMCPWrites(f.m.config, f.grant.turn)
		return approvalInput{Allow: true}
	}, false)
	if err == nil {
		t.Fatal("entering plan mode during approval still reserved a settings write")
	}
	var operations int
	if err := f.service.Store.db.QueryRow(`SELECT count(*) FROM admin_operations`).Scan(&operations); err != nil || operations != 1 {
		t.Fatalf("restricted write reserved an operation: %d %v", operations, err)
	}
}

func TestAdminSettingsASRRepairUsesChatApprovalAndCancelsOnRevocation(t *testing.T) {
	f, started := newAdminASRDownloadFixture(t)
	if _, err := f.call(t.Context(), "asr.request_repair", map[string]any{"request_id": "initial-install"}); err == nil {
		t.Fatal("repair accepted an initial installation")
	}
	prepareAdminASRRepair(t, f)
	value, err := f.call(t.Context(), "asr.status", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	status := value.(asrCodeModeStatus)
	if !status.Installed || !status.RepairAvailable || status.MeetingTranscriptionInstalled {
		t.Fatalf("unexpected repair status: %+v", status)
	}
	_, err = f.execute(t, "asr.request_repair", map[string]any{"request_id": "decline-repair"}, func(p *chatmodel.ApprovalRequest) approvalInput {
		for _, want := range []string{"SenseVoiceSmall", "Silero VAD", "voice input", "speaker diarization"} {
			if !strings.Contains(p.Detail, want) {
				t.Fatalf("repair approval missing replacement scope %s", want)
			}
		}
		return approvalInput{}
	}, false)
	if err == nil || f.app.asr.BaseStatus().Installing {
		t.Fatal("declined repair started installing")
	}
	value, err = f.execute(t, "asr.request_repair", map[string]any{"request_id": "repair"}, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }, true)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("approved repair did not reach the production installer")
	}
	valueStatus, err := f.call(t.Context(), "asr.status", map[string]any{})
	if err != nil || !valueStatus.(asrCodeModeStatus).Installing {
		t.Fatalf("remote repair progress missing: %+v %v", valueStatus, err)
	}
	if err := f.service.Store.logout(f.grant.identity.TokenHash); err != nil {
		t.Fatal(err)
	}
	operation := f.wait(t, adminOperationID(t, value))
	if operation.Status != "failed" || !strings.Contains(string(operation.Result), "canceled") || strings.Contains(string(operation.Result), "private") || f.app.asr.BaseStatus().Installing {
		t.Fatalf("revoked repair was not canceled/redacted: %+v", operation)
	}
	if _, err := f.call(t.Context(), "asr.status", map[string]any{}); err == nil {
		t.Fatal("revoked login read repair status")
	}
	if !f.app.asr.BaseStatus().Installed {
		t.Fatal("canceled repair removed the existing installation")
	}
}

func prepareAdminASRRepair(t *testing.T, f adminCodeModeFixture) {
	t.Helper()
	if !f.app.asr.DialogueOnlineInstallAvailable() {
		t.Skip("this platform has no online ASR packages")
	}
	binary := "sherpa-onnx-offline"
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	for _, name := range []string{filepath.Join("bin", binary), "models/sensevoice-small-int8/model.int8.onnx", "models/sensevoice-small-int8/tokens.txt"} {
		path := filepath.Join(f.service.Store.Root(), "asr", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("synthetic"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAdminSettingsASRSwitchesAndUninstall(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	approve := func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }
	value, err := f.execute(t, "asr.set", map[string]any{"request_id": "enable-uninstalled", "enabled": true}, approve, false)
	if err != nil {
		t.Fatal(err)
	}
	if operation := f.wait(t, adminOperationID(t, value)); operation.Status != "failed" || f.app.asr.Enabled() {
		t.Fatal("ASR enabled before installing its resources")
	}
	prepareAdminASRRepair(t, f)

	for i, enabled := range []bool{true, false, true} {
		value, err := f.execute(t, "asr.set", map[string]any{"request_id": "asr-switch-" + string(rune('a'+i)), "enabled": enabled}, approve, false)
		if err != nil {
			t.Fatal(err)
		}
		if operation := f.wait(t, adminOperationID(t, value)); operation.Status != "succeeded" {
			t.Fatalf("ASR switch failed: %+v", operation)
		}
		settings, _ := f.service.Store.Settings()
		if settings.ASREnabled != enabled || f.app.asr.Enabled() != enabled || f.service.activeSettings.ASREnabled != enabled || !f.app.asr.BaseStatus().Installed {
			t.Fatalf("ASR switch did not preserve installation and apply its value: %+v", settings)
		}
	}
	value, err = f.execute(t, "asr.uninstall", map[string]any{"request_id": "asr-uninstall"}, approve, false)
	if err != nil {
		t.Fatal(err)
	}
	if operation := f.wait(t, adminOperationID(t, value)); operation.Status != "succeeded" || f.app.asr.BaseStatus().Installed || f.app.asr.Enabled() {
		t.Fatalf("ASR uninstall did not remove and disable resources: %+v", operation)
	}
}

func newAdminASRDownloadFixture(t *testing.T) (adminCodeModeFixture, <-chan struct{}) {
	t.Helper()
	// Intercept only the ASR download. No production service or model is used.
	started := make(chan struct{})
	var once sync.Once
	download := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-r.Context().Done()
	}))
	t.Cleanup(download.Close)
	original := http.DefaultTransport
	transport := original.(*http.Transport).Clone()
	pool := x509.NewCertPool()
	pool.AddCert(download.Certificate())
	transport.TLSClientConfig = &tls.Config{RootCAs: pool, ServerName: download.Certificate().DNSNames[0]}
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == "github.com:443" {
			address = download.Listener.Addr().String()
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = original; transport.CloseIdleConnections() })
	return newAdminCodeModeFixture(t), started
}

func TestAdminSettingsASRInstallCancellation(t *testing.T) {
	for _, kind := range []string{"asr.install", "asr.install_dialogue"} {
		t.Run(kind, func(t *testing.T) {
			f, started := newAdminASRDownloadFixture(t)
			if kind == "asr.install_dialogue" {
				prepareAdminASRRepair(t, f)
			}
			if !f.app.asr.DialogueOnlineInstallAvailable() {
				t.Skip("no online packages on this platform")
			}
			value, err := f.execute(t, kind, map[string]any{"request_id": kind}, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }, false)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("installation did not reach the production installer")
			}
			admin := false
			if _, err := f.service.Store.SaveUser(UserInput{ID: f.user.ID, Username: f.user.Username, Nickname: f.user.Nickname, Admin: &admin}); err != nil {
				t.Fatal(err)
			}
			if operation := f.wait(t, adminOperationID(t, value)); operation.Status != "failed" || f.app.asr.BaseStatus().Installing || f.app.asr.BaseStatus().DialogueInstalling {
				t.Fatalf("revoked installation did not release its worker: %+v", operation)
			}
		})
	}
}

func TestAdminSettingsVoxlSwitches(t *testing.T) {
	f := newAdminCodeModeFixture(t)
	approve := func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }
	value, err := f.execute(t, "remote_desktop.set", map[string]any{"request_id": "enable-without-helper", "enabled": true}, approve, false)
	if err != nil {
		t.Fatal(err)
	}
	if operation := f.wait(t, adminOperationID(t, value)); operation.Status != "failed" {
		t.Fatal("remote desktop enabled without its helper")
	}
	voxlfixture.Install(t, f.service.desktop.Status().Directory)
	value, err = f.execute(t, "remote_desktop.install", map[string]any{"request_id": "install-existing-helper"}, approve, false)
	if err != nil {
		t.Fatal(err)
	}
	if operation := f.wait(t, adminOperationID(t, value)); operation.Status != "succeeded" {
		t.Fatalf("installed helper was not recognized: %+v", operation)
	}
	for i, enabled := range []bool{true, false} {
		value, err := f.execute(t, "remote_desktop.set", map[string]any{"request_id": "desktop-switch-" + string(rune('a'+i)), "enabled": enabled}, approve, false)
		if err != nil {
			t.Fatal(err)
		}
		if operation := f.wait(t, adminOperationID(t, value)); operation.Status != "succeeded" {
			t.Fatalf("desktop switch failed: %+v", operation)
		}
		settings, _ := f.service.Store.Settings()
		if settings.RemoteDesktopEnabled != enabled || !f.service.desktop.Status().Installed {
			t.Fatal("remote desktop switch did not preserve the helper and apply its value")
		}
	}
}
