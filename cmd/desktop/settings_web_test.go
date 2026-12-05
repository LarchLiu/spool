package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"spool"
	"spool/internal/workspace"
)

func TestDesktopVersionPrefersPackageAndFallsBackToBuildMetadata(t *testing.T) {
	previous := mygo.App.Version()
	t.Cleanup(func() { mygo.App.SetVersion(previous) })
	mygo.App.SetVersion("v9.8.7")
	if desktopVersion() != "9.8.7" {
		t.Fatal("packaged version was not used")
	}
	mygo.App.SetVersion("")
	if version := desktopVersion(); version != spool.Version() || version == "" || version == "development" {
		t.Fatalf("unpackaged desktop has no current version: %q", version)
	}
}

func TestSettingsCommandPatchesOnlyExplicitFields(t *testing.T) {
	var command settingsCommand
	if err := json.Unmarshal([]byte(`{"kind":"save-settings","settings_patch":{"auto_start":false,"no_proxy":""}}`), &command); err != nil {
		t.Fatal(err)
	}
	settings := workspace.DefaultSettings()
	settings.HistoryCacheMiB, settings.IdleMinutes, settings.NoProxy = 128, 23, "internal.example"
	settings.ASREnabled = true
	expected := settings
	expected.AutoStart, expected.NoProxy = false, ""
	if err := applySettingsPatch(command.SettingsPatch, &settings, editableServiceSetting); err != nil || settings != expected {
		t.Fatalf("explicit false and empty values did not merge: %+v, %v", settings, err)
	}
	for _, patch := range []string{`null`, `{}`, `[]`, `{"port":null}`, `{"port":"9000"}`, `{"asr_enabled":false}`, `{"web_detected_proxy":"192.0.2.3"}`, `{"PORT":9000}`} {
		if err := applySettingsPatch(json.RawMessage(patch), &settings, editableServiceSetting); err == nil {
			t.Errorf("accepted invalid patch: %s", patch)
		}
	}
	var legacy settingsCommand
	if err := json.Unmarshal([]byte(`{"kind":"save-settings","settings":{"port":9000}}`), &legacy); err != nil || len(legacy.SettingsPatch) != 0 || legacy.Settings.Port != 9000 {
		t.Fatalf("could not decode legacy full settings: %+v, %v", legacy, err)
	}
}

func TestSettingsOnlyAllowsExactPrivateDocument(t *testing.T) {
	for _, address := range []string{settingsPageURL, "http://mygo.localhost/desktop.html"} {
		if !settingsDocumentAllowed(address) {
			t.Errorf("private document denied: %s", address)
		}
	}
	for _, address := range []string{
		"", "about:blank", "file:///desktop.html", "http://localhost:8787/desktop.html", "http://127.0.0.1:8787/desktop.html",
		"https://mygo.localhost/desktop.html", "mygo://localhost/", "mygo://localhost/desktop.html/", "mygo://localhost:80/desktop.html",
		"mygo://user@localhost/desktop.html", "mygo://evil.example/desktop.html", "mygo://localhost/%64esktop.html",
		settingsPageURL + "?", settingsPageURL + "?admin=true", settingsPageURL + "#", settingsPageURL + "#settings",
		"javascript:alert(1)", "data:text/html,hello",
	} {
		if settingsDocumentAllowed(address) {
			t.Errorf("non-private document accepted: %s", address)
		}
	}
}

func TestSettingsBridgeRejectsCallsWithoutDesktopPage(t *testing.T) {
	for _, bridge := range []*desktopSettings{{}, {panel: &panel{}}} {
		if _, err := bridge.Snapshot(context.Background()); err == nil {
			t.Fatal("snapshot allowed without calling page")
		}
		if _, err := bridge.BotVersions(context.Background(), "bot"); err == nil {
			t.Fatal("bot configuration exposed without private desktop page")
		}
		if _, err := bridge.TaskRepository(context.Background(), "project", "origin"); err == nil {
			t.Fatal("repository exposed without private desktop page")
		}
		for _, kind := range []string{"stop-service", "save-tsnet-auth-key", "tsnet-login", "copy-tsnet-url", "install-voxl", "set-remote-desktop", "install-asr", "install-asr-dialogue", "uninstall-asr", "set-asr", "disconnect-remote-desktop", "set-adb-bridge", "unregister-relay", "detect-web-proxy", "delete-person", "save-descriptions", "save-description-prompt", "save-bot", "import-bot"} {
			if _, err := bridge.Execute(context.Background(), settingsCommand{Kind: kind}); err == nil {
				t.Fatal("mutation allowed without calling page", kind)
			}
		}
		if _, err := bridge.ChoosePath(context.Background(), "directory", ""); err == nil {
			t.Fatal("dialog allowed without calling page")
		}
		if _, err := bridge.SummarizeDescriptions(context.Background(), workspace.DescriptionRequest{}); err == nil {
			t.Fatal("summary generation allowed without calling page")
		}
		if _, err := bridge.CancelDescriptionSummary(context.Background(), "request"); err == nil {
			t.Fatal("summary cancellation allowed without calling page")
		}
		if _, err := bridge.ReleaseNotes(context.Background()); err == nil {
			t.Fatal("release history allowed without calling page")
		}
		if _, err := bridge.TSNetLogin(context.Background()); err == nil {
			t.Fatal("login request allowed without calling page")
		}
		if _, err := bridge.TSNetRegister(context.Background(), rand.Text()); err == nil {
			t.Fatal("key registration allowed without calling page")
		}
		if _, err := bridge.SetFederationTrustUsers(context.Background(), "target", true, nil); err == nil {
			t.Fatal("federation allowlist changed without the private settings page")
		}
		if _, err := bridge.SetFederationTrustProjects(context.Background(), "target", nil); err == nil {
			t.Fatal("federation default projects changed without the private settings page")
		}
		if _, err := bridge.UpdateFederationTrustReturnRoute(context.Background(), "target", "https", "https://peer.example.test"); err == nil {
			t.Fatal("federation return route changed without the private settings page")
		}
		if _, err := bridge.FederationTrust(context.Background(), "revoke", "target"); err == nil {
			t.Fatal("federation authorization revoked without the private settings page")
		}
		if _, err := bridge.FederationTrust(context.Background(), "withdraw", "target"); err == nil {
			t.Fatal("outgoing federation trust revoked without the private settings page")
		}
		if _, err := bridge.RelayPairing(context.Background()); err == nil {
			t.Fatal("pairing secret exposed without private desktop page")
		}
		if _, err := bridge.AddressQRCode(context.Background(), "https://spool.example.test"); err == nil {
			t.Fatal("address QR code allowed without private desktop page")
		}
		if _, err := bridge.CancelWebProxyDetection(context.Background(), "old-job"); err == nil {
			t.Fatal("probe cancellation allowed without private desktop page")
		}
		if _, err := bridge.RelayDevices(context.Background()); err == nil {
			t.Fatal("devices exposed without private desktop page")
		}
		if _, err := bridge.DecideRelayDevice(context.Background(), "request", true); err == nil {
			t.Fatal("device approved without private desktop page")
		}
		if _, err := bridge.RevokeRelayDevice(context.Background(), "device"); err == nil {
			t.Fatal("device revoked without private desktop page")
		}
		if _, err := bridge.CancelRelayPairing(context.Background(), "code"); err == nil {
			t.Fatal("invitation canceled without private desktop page")
		}
		if _, err := bridge.RegisterRelay(context.Background(), "https://relay.example.com", strings.Repeat("r", 32), "home"); err == nil {
			t.Fatal("relay credential changed without private desktop page")
		}
		for _, kind := range []string{"copy-tsnet-url", "copy-relay-web-url", "copy-relay-pairing-code"} {
			if _, err := bridge.Action(context.Background(), settingsCommand{Kind: kind}); err == nil {
				t.Fatal("clipboard action allowed without calling page", kind)
			}
		}
	}
}

func TestSettingsActionIsSeparateFromMutationReloads(t *testing.T) {
	for _, kind := range []string{"navigate", "open-chat", "open-browser", "show-file", "copy-tsnet-url", "copy-relay-web-url", "copy-relay-pairing-code"} {
		if !settingsActionAllowed(kind) {
			t.Fatal("missing action", kind)
		}
	}
	for _, kind := range []string{"save-settings", "save-person", "restart-service", "restart-update", "unknown"} {
		if settingsActionAllowed(kind) {
			t.Fatal("mutation classified as UI action", kind)
		}
	}
	data, err := os.ReadFile("settings_web.go")
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	start := strings.Index(source, "func (s *desktopSettings) Action(")
	end := strings.Index(source, "func (s *desktopSettings) Execute(")
	if start < 0 || end < start {
		t.Fatal("missing independent actions method")
	}
	action := source[start:end]
	for _, forbidden := range []string{"s.mu.", "p.load()", "applyPresentation()", "s.Snapshot("} {
		if strings.Contains(action, forbidden) {
			t.Fatal("lightweight action causes full refresh or locks settings", forbidden)
		}
	}
	if !strings.Contains(action, "settingsUI(") {
		t.Fatal("missing caller-page authorization")
	}
}

func TestManagementDTOsDoNotChangeChatAPIProjection(t *testing.T) {
	project := workspace.Project{ID: "project", Name: "Demo", Path: "/private/project", Members: []string{"person"}, MemberAccess: map[string]string{"person": "read-only"}, MemberOwnAccess: map[string]string{"person": "read-only"}, MemberUpload: map[string]bool{"person": true}, Issues: workspace.IssuesAutomation{Enabled: true}}
	agent := workspace.AgentInfo{Executable: "/private/agent", ResolvedPath: "/private/resolved"}
	public, err := json.Marshal([]any{project, agent})
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"/private/", `"members"`, `"member_access"`, `"member_own_access"`, `"member_upload"`, `"issues"`, `"executable"`, `"resolved_path"`} {
		if strings.Contains(string(public), secret) {
			t.Fatalf("chat projection exposes %s: %s", secret, public)
		}
	}
	private, err := json.Marshal([]any{
		settingsProject{Project: project, Path: project.Path, Members: project.Members, MemberAccess: project.MemberAccess, MemberOwnAccess: project.MemberOwnAccess, MemberUpload: project.MemberUpload, Issues: project.Issues},
		settingsAgent{AgentInfo: agent, Executable: agent.Executable, ResolvedPath: agent.ResolvedPath},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"path":"/private/project"`, `"members":["person"]`, `"member_access":{"person":"read-only"}`, `"member_own_access":{"person":"read-only"}`, `"member_upload":{"person":true}`, `"issues":`, `"executable":"/private/agent"`, `"resolved_path":"/private/resolved"`} {
		if !strings.Contains(string(private), key) {
			t.Fatalf("management projection missing %s: %s", key, private)
		}
	}
}

func TestSettingsCommandDecodesPrivateProjectFields(t *testing.T) {
	var command settingsCommand
	err := json.Unmarshal([]byte(`{"kind":"save-project","project":{"id":"one","name":"Project","path":"/tmp/project","members":["person"],"member_access":{"person":"read-only"},"member_own_access":{"person":"read-only"},"member_upload":{"person":true},"shared_chats":true,"issues":{"enabled":true,"interval_minutes":60,"backend":"codex","user_id":"person","assignee_ids":["person"],"labels":["bug"]}}}`), &command)
	if err != nil {
		t.Fatal(err)
	}
	if command.Project.ID != "one" || command.Project.Path != "/tmp/project" || !command.Project.SharedChats || command.Project.MemberAccess["person"] != "read-only" || command.Project.MemberOwnAccess["person"] != "read-only" || !command.Project.MemberUpload["person"] || len(command.Project.Members) != 1 || !command.Project.Issues.Enabled {
		t.Fatalf("lost management fields: %+v", command)
	}
}

func TestSettingsAssetsForbidRemoteContentAndHTTPAdminFallback(t *testing.T) {
	handler, err := settingsAssets()
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest("GET", settingsPageURL, nil))
	policy := response.Header().Get("Content-Security-Policy")
	for _, directive := range []string{"script-src 'self'", "connect-src 'none'", "frame-src 'none'", "object-src 'none'", "form-action 'none'"} {
		if !strings.Contains(policy, directive) {
			t.Errorf("CSP lacks %s: %s", directive, policy)
		}
	}
	if response.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("missing nosniff")
	}
}

func TestSettingsSectionsAreAllowlisted(t *testing.T) {
	for _, section := range []string{"Service", "Server trust", "People", "Projects", "Agents", "Assistants", "Online", "Network", "Appearance", "About"} {
		if !settingsTabAllowed(section) {
			t.Fatal(section)
		}
	}
	for _, section := range []string{"Chat", "", "service", "javascript:alert(1)"} {
		if settingsTabAllowed(section) {
			t.Fatal(section)
		}
	}
}

func TestSettingsLoginUsesAnIndependentWorkerWithoutMutationLock(t *testing.T) {
	source, err := os.ReadFile("settings_web.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)
	start := strings.Index(text, "func (s *desktopSettings) TSNetLogin(")
	end := strings.Index(text, "func (s *desktopSettings) Execute(")
	if start < 0 || end < start {
		t.Fatal("missing independent login method")
	}
	login := text[start:end]
	if strings.Contains(login, "s.mu.") || strings.Contains(login, "s.Snapshot(") {
		t.Fatal("login locks settings mutations or returns a stale full snapshot")
	}
	if !strings.Contains(login, "settingsUI(") || !strings.Contains(login, "s.loginMu.TryLock()") {
		t.Fatal("login lost its page authorization or duplicate-request guard")
	}
}
