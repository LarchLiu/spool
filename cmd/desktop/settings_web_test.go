package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"spool"
	"spool/internal/library"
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
	for _, patch := range []string{`null`, `{}`, `[]`, `{"port":null}`, `{"port":"9000"}`, `{"asr_enabled":false}`, `{"relay_egress_enabled":true}`, `{"relay_egress_origin":"https://relay.example.test"}`, `{"web_detected_proxy":"192.0.2.3"}`, `{"PORT":9000}`} {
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
		for _, kind := range []string{"stop-service", "save-tsnet-auth-key", "tsnet-login", "copy-tsnet-url", "install-voxl", "set-remote-desktop", "install-asr", "install-asr-dialogue", "uninstall-asr", "set-asr", "disconnect-remote-desktop", "set-adb-bridge", "set-relay-egress", "unregister-relay", "detect-web-proxy", "delete-person", "save-descriptions", "save-description-prompt", "read-library", "save-library", "import-library-skill", "delete-library"} {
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

func TestSettingsLibraryDetailsRedactCredentialsAndListReferences(t *testing.T) {
	entry := library.Entry{ID: "mcp-one", Kind: library.KindMCP, Name: "Tools", MCP: &library.MCPConfig{Transport: "stdio", Command: "/local/server", Env: map[string]string{"TOKEN": "private-token"}, Headers: map[string]string{"Authorization": "private-header"}}}
	detail := libraryDetail(entry, []workspace.Project{
		{ID: "project-one", Name: "First", Library: []library.Summary{entry.Summary()}},
		{ID: "project-two", Name: "Second"},
	})
	data, err := json.Marshal(detail)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private-token", "private-header", `"env":`, `"headers":`} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("详情泄露凭据：%s", data)
		}
	}
	for _, expected := range []string{`"env_keys":["TOKEN"]`, `"header_keys":["Authorization"]`, `"references":[{"id":"project-one","name":"First"}]`} {
		if !strings.Contains(string(data), expected) {
			t.Fatalf("详情缺少元数据 %s：%s", expected, data)
		}
	}
	if entry.MCP.Env["TOKEN"] != "private-token" || entry.MCP.Headers["Authorization"] != "private-header" {
		t.Fatal("脱敏修改了原条目")
	}
	snapshot, err := json.Marshal(settingsSnapshot{Library: []library.Summary{entry.Summary()}})
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"library_detail", "/local/server", "private-token", "private-header"} {
		if strings.Contains(string(snapshot), private) {
			t.Fatalf("周期快照包含详情：%s", snapshot)
		}
	}
}

func TestSettingsLibrarySaveLeavesCredentialPreservationToStoreAndKeepsSkillResources(t *testing.T) {
	previous := library.Entry{ID: "mcp", MCP: &library.MCPConfig{Env: map[string]string{"TOKEN": "secret"}, Headers: map[string]string{"Authorization": "secret-header"}}}
	for _, test := range []struct {
		raw                string
		env, headers       int
		envNil, headersNil bool
	}{
		{`{"id":"mcp","kind":"mcp","mcp":{"transport":"stdio","command":"new"}}`, 0, 0, true, true},
		{`{"id":"mcp","kind":"mcp","mcp":{"transport":"stdio","command":"new","env":{},"headers":{}}}`, 0, 0, false, false},
		{`{"id":"mcp","kind":"mcp","mcp":{"transport":"http","url":"https://example.test/mcp","env":{"NEW":"value"}}}`, 1, 0, false, true},
	} {
		entry, err := decodeSettingsLibraryItem(json.RawMessage(test.raw), &previous)
		if err != nil || len(entry.MCP.Env) != test.env || len(entry.MCP.Headers) != test.headers || (entry.MCP.Env == nil) != test.envNil || (entry.MCP.Headers == nil) != test.headersNil {
			t.Fatalf("凭据字段的省略与清除语义丢失：%+v, %v", entry, err)
		}
	}
	old := library.Entry{Skill: &library.Skill{Files: []library.File{{Path: "SKILL.md", Content: []byte("old")}, {Path: "scripts/run.sh", Content: []byte("script"), Executable: true}}}}
	entry, err := decodeSettingsLibraryItem(json.RawMessage(`{"kind":"skill","skill":{"name":"test","files":[{"path":"SKILL.md","content":"bmV3"}]}}`), &old)
	if err != nil || len(entry.Skill.Files) != 2 || string(entry.Skill.Files[0].Content) != "new" || entry.Skill.Files[1].Path != "scripts/run.sh" || !entry.Skill.Files[1].Executable {
		t.Fatalf("Skill 正文编辑丢失资源：%+v, %v", entry, err)
	}
	if _, err := decodeSettingsLibraryItem(json.RawMessage(`{"kind":"mcp","mcp":{"transport":"stdio","unknown":true}}`), nil); err == nil {
		t.Fatal("接受了未知 MCP 字段")
	}
}

func TestSettingsLibrarySkillDisplayMetadataDoesNotOverrideNativeMetadata(t *testing.T) {
	entry := library.Entry{Kind: library.KindSkill, Name: "项目检查", Description: "资源库显示说明", Enabled: true, Skill: &library.Skill{Files: []library.File{
		{Path: "SKILL.md", Content: []byte("---\nname: inspect-library\ndescription: Inspect project files\n---\n\n检查项目。\n")},
		{Path: "scripts/check.sh", Content: []byte("exit 0\n"), Executable: true},
	}}}
	raw, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeSettingsLibraryItem(raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := library.NormalizeEntry(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Name != "项目检查" || saved.Description != "资源库显示说明" || saved.Skill.Name != "inspect-library" || saved.Skill.Description != "Inspect project files" || len(saved.Skill.Files) != 2 || !saved.Skill.Files[1].Executable {
		t.Fatalf("显示元数据覆盖了原生 Skill 或丢失资源：%+v", saved)
	}
}

func TestSettingsLibraryProjectBindingsArePrivateAndExplicit(t *testing.T) {
	bindings := &library.Bindings{MCPs: []string{}, Skills: []string{}}
	public, err := json.Marshal(workspace.Project{ID: "project", LibraryBindings: bindings})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(public), "library_bindings") {
		t.Fatal("公开项目包含私有绑定字段")
	}
	for _, raw := range []string{`{"project":{"id":"project"}}`, `{"project":{"id":"project","library_bindings":{"mcps":[],"skills":[]}}}`} {
		var command settingsCommand
		if err := json.Unmarshal([]byte(raw), &command); err != nil {
			t.Fatal(err)
		}
		if (command.Project.LibraryBindings != nil) != strings.Contains(raw, "library_bindings") {
			t.Fatal("省略与显式清空无法区分")
		}
	}
	private, err := json.Marshal(settingsProject{LibraryBindings: bindings})
	if err != nil || !strings.Contains(string(private), `"library_bindings":{"mcps":[],"skills":[]}`) {
		t.Fatalf("本机设置缺少显式绑定：%s, %v", private, err)
	}
	if !settingsTabAllowed("Library") {
		t.Fatal("资源库页面未注册")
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
