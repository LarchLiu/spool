package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"net/http/httptest"
	"reflect"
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

func TestSettingsStartupRevalidatesCanceledOrInvalidPageBeforeSystemWrite(t *testing.T) {
	// 验证 settingsUI 在 UI 线程使用的执行边界，不模拟原生调度。
	for _, scenario := range []string{"canceled", "stopping", "failed", "no-caller", "no-current", "stale-page", "navigated", "nil-panel"} {
		t.Run(scenario, func(t *testing.T) {
			for _, enabled := range []bool{false, true} {
				item := &testDesktopLoginItem{enabled: !enabled}
				target := &panel{startup: item}
				p := target
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				caller := &mygo.Page{}
				current := caller
				address := settingsPageURL
				if accepted, err := settingsUIRequest(ctx, p, caller, current, address, func() (bool, error) { return true, nil }); err != nil || !accepted {
					t.Fatalf("initial private page validation failed: %v", err)
				}
				// 模拟请求已通过预检，但在等待修改执行时失效。
				switch scenario {
				case "canceled":
					cancel()
				case "stopping":
					p.quitting = true
				case "failed":
					p.settingsFailed = true
				case "no-caller":
					caller = nil
				case "no-current":
					current = nil
				case "stale-page":
					current = &mygo.Page{}
				case "navigated":
					address = "mygo://localhost/chat.html"
				case "nil-panel":
					p = nil
				}
				calls := 0
				applied, err := settingsUIRequest(ctx, p, caller, current, address, func() (bool, error) {
					calls++
					return true, target.setOpenAtLogin(enabled)
				})
				if err == nil || applied || scenario == "canceled" && !errors.Is(err, context.Canceled) {
					t.Fatalf("invalidated page request was not rejected: applied=%v err=%v", applied, err)
				}
				if calls != 0 || len(item.writes) != 0 || item.enabled != !enabled {
					t.Fatalf("invalidated request reached the startup setter: calls=%d writes=%v enabled=%v", calls, item.writes, item.enabled)
				}
			}
		})
	}
}

func TestSettingsStartupPrivatePageGatePreservesResultsAndNativeErrors(t *testing.T) {
	for _, address := range []string{settingsPageURL, "http://mygo.localhost/desktop.html"} {
		for _, nativeError := range []error{nil, errors.New("login item registration failed")} {
			item := &testDesktopLoginItem{err: nativeError}
			p := &panel{startup: item}
			page := &mygo.Page{}
			calls := 0
			applied, err := settingsUIRequest(t.Context(), p, page, page, address, func() (bool, error) {
				calls++
				return true, p.setOpenAtLogin(true)
			})
			if !applied || !errors.Is(err, nativeError) || calls != 1 || !reflect.DeepEqual(item.writes, []bool{true}) || item.enabled != (nativeError == nil) {
				t.Fatalf("private page gate changed startup behavior: address=%s applied=%v calls=%d writes=%v enabled=%v err=%v", address, applied, calls, item.writes, item.enabled, err)
			}
		}
	}
}

func TestSettingsBridgeRejectsCallsWithoutDesktopPage(t *testing.T) {
	for _, bridge := range []*desktopSettings{{}, {panel: &panel{}}} {
		if _, err := bridge.Snapshot(context.Background()); err == nil {
			t.Fatal("snapshot allowed without calling page")
		}
		for _, kind := range []string{"stop-service", "save-open-at-login", "save-tsnet-auth-key", "tsnet-login", "copy-tsnet-url", "install-voxl", "set-remote-desktop", "install-asr", "install-asr-dialogue", "uninstall-asr", "set-asr", "disconnect-remote-desktop", "set-adb-bridge", "set-relay-egress", "unregister-relay", "detect-web-proxy", "delete-person", "save-descriptions", "save-description-prompt", "read-library", "save-library", "import-library-skill", "delete-library"} {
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
	for _, secret := range []string{"/private/", `"members"`, `"member_access"`, `"member_own_access"`, `"member_upload"`, `"issues"`, `"executable"`, `"resolved_path"`, `"cached_models"`} {
		if strings.Contains(string(public), secret) {
			t.Fatalf("chat projection exposes %s: %s", secret, public)
		}
	}
	private, err := json.Marshal([]any{
		settingsProject{Project: project, Path: project.Path, Members: project.Members, MemberAccess: project.MemberAccess, MemberOwnAccess: project.MemberOwnAccess, MemberUpload: project.MemberUpload, Issues: project.Issues},
		settingsAgent{AgentInfo: agent, Executable: agent.Executable, ResolvedPath: agent.ResolvedPath, CachedModels: []workspace.CachedAgentModel{{Value: "model-one", Name: "First", Group: "Provider"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"path":"/private/project"`, `"members":["person"]`, `"member_access":{"person":"read-only"}`, `"member_own_access":{"person":"read-only"}`, `"member_upload":{"person":true}`, `"issues":`, `"executable":"/private/agent"`, `"resolved_path":"/private/resolved"`, `"cached_models":[{"value":"model-one","name":"First","group":"Provider"}]`} {
		if !strings.Contains(string(private), key) {
			t.Fatalf("management projection missing %s: %s", key, private)
		}
	}
}

func TestSettingsCachedModelsStayInPrivateSnapshot(t *testing.T) {
	cached := []workspace.CachedAgentModel{{Value: "cached-model", Name: "Cached"}}
	for _, scenario := range []string{"private", "chat", "no-caller", "stale-page"} {
		t.Run(scenario, func(t *testing.T) {
			p := &panel{}
			page := &mygo.Page{}
			caller, current, address := page, page, settingsPageURL
			switch scenario {
			case "chat":
				address = "mygo://localhost/chat.html"
			case "no-caller":
				caller = nil
			case "stale-page":
				current = &mygo.Page{}
			}
			calls := 0
			snapshot, err := settingsUIRequest(t.Context(), p, caller, current, address, func() (settingsSnapshot, error) {
				calls++
				return settingsSnapshot{Agents: []settingsAgent{{CachedModels: cached}}}, nil
			})
			if scenario == "private" {
				if err != nil || calls != 1 || !reflect.DeepEqual(snapshot.Agents[0].CachedModels, cached) {
					t.Fatal("private settings page did not receive Agent cached models", err)
				}
			} else if err == nil || calls != 0 || len(snapshot.Agents) != 0 {
				t.Fatal("non-settings caller reached the private snapshot", scenario, err)
			}
		})
	}
	for _, marshal := range []func(any) ([]byte, error){json.Marshal, func(value any) ([]byte, error) { return jsonv2.Marshal(value) }} {
		data, err := marshal(settingsSnapshot{Agents: []settingsAgent{{CachedModels: cached}}})
		if err != nil || !strings.Contains(string(data), `"cached_models"`) || !strings.Contains(string(data), `"value":"cached-model","name":"Cached"`) {
			t.Fatal("private snapshot lost cached model metadata", string(data), err)
		}
		for _, forbidden := range []string{`"owner_id"`, `"project_id"`, `"cwd"`, `"current_value"`, `"default"`, `"chat_id"`, `"native_session_id"`, `"credentials"`, `"group"`} {
			if strings.Contains(string(data), forbidden) {
				t.Fatal("cached model DTO includes non-model or absent metadata", forbidden, string(data))
			}
		}
		for _, models := range [][]workspace.CachedAgentModel{nil, {}} {
			data, err = marshal(settingsAgent{CachedModels: models})
			if err != nil || strings.Contains(string(data), "cached_models") {
				t.Fatal("empty cached models should be absent in legacy-compatible snapshots", string(data), err)
			}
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

func TestSettingsLibraryCredentialPatchDecodesStrictly(t *testing.T) {
	for _, raw := range []string{
		`{"kind":"save-library","credentials":{"unknown":"private-value"}}`,
		`{"kind":"save-library","credentials":{"env":{},"headers":{},"extra":true}}`,
		`{"kind":"save-library","credentials":{"headers":{"Authorization":{"value":"private-value"}}}}`,
		`{"kind":"save-library","credentials":{"env":{"TOKEN":123}}}`,
		`{"kind":"save-library","credentials":{"env":[]}}`,
		`{"kind":"save-library","credentials":{"headers":"private-value"}}`,
		`{"kind":"save-library","credentials":[]}`,
		`{"kind":"save-library","credentials":"private-value"}`,
		`{"kind":"save-library","credentials":null}`,
	} {
		for _, decode := range []func([]byte, any) error{
			json.Unmarshal,
			func(data []byte, value any) error { return jsonv2.Unmarshal(data, value) }, // MyGo IPC 的解码器。
		} {
			var command settingsCommand
			if err := decode([]byte(raw), &command); err == nil {
				t.Fatal("本机桥接受了未知字段或无效 credentials patch")
			} else if strings.Contains(err.Error(), "private-value") {
				t.Fatal("credentials 解码错误泄露了凭据值")
			}
		}
	}
	var command settingsCommand
	valid := []byte(`{"kind":"save-library","item":{"kind":"mcp"},"credentials":{"env":{"TOKEN":"","REMOVE":null},"headers":{"Authorization":"private-new","X-Remove":null}}}`)
	if err := json.Unmarshal(valid, &command); err != nil {
		t.Fatal(err)
	}
	var native settingsCommand
	if err := jsonv2.Unmarshal(valid, &native); err != nil || !reflect.DeepEqual(native, command) {
		t.Fatalf("MyGo JSON 解码器没有保留相同的 patch 语义：%v", err)
	}
	if command.Kind != "save-library" || len(command.LibraryItem) == 0 || command.Credentials == nil || len(command.Credentials.Env) != 2 || command.Credentials.Env["TOKEN"] == nil || *command.Credentials.Env["TOKEN"] != "" || command.Credentials.Env["REMOVE"] != nil || len(command.Credentials.Headers) != 2 || *command.Credentials.Headers["Authorization"] != "private-new" || command.Credentials.Headers["X-Remove"] != nil {
		t.Fatal("本机桥丢失了凭据设置、空串或删除语义")
	}
	for _, test := range []struct {
		raw     string
		present bool
	}{
		{`{"kind":"save-library"}`, false},
		{`{"kind":"save-library","credentials":{}}`, true},
	} {
		if err := json.Unmarshal([]byte(test.raw), &command); err != nil || (command.Credentials != nil) != test.present {
			t.Fatalf("本机桥混淆了省略与空 patch：%v", err)
		}
	}
	withoutPatch, err := json.Marshal(settingsCommand{Kind: "save-library"})
	if err != nil || strings.Contains(string(withoutPatch), "credentials") {
		t.Fatalf("旧请求包含了默认 credentials 字段：%v", err)
	}
}

func TestSettingsLibraryCredentialPatchUsesLatestStoreValuesAndRedactsDetails(t *testing.T) {
	t.Parallel()
	store, err := workspace.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, transport := range []string{"http", "stdio", "sse"} {
		t.Run(transport, func(t *testing.T) {
			config := library.MCPConfig{Transport: transport, URL: "https://example.test/mcp", Headers: map[string]string{"Authorization": "private-original", "X-Keep": "private-original-keep"}}
			if transport == "stdio" {
				config = library.MCPConfig{Transport: "stdio", Command: "tool", Env: map[string]string{"TOKEN": "private-original", "KEEP": "private-original-keep"}}
			}
			original, err := store.SaveLibraryItem(library.Entry{Kind: library.KindMCP, Name: transport, MCP: &config})
			if err != nil {
				t.Fatal(err)
			}
			staleDetail := libraryDetail(original, nil)
			staleDetail.Name = transport + " edited"
			// 先发生另一次保存，再从旧脱敏详情发起逐键修改。
			latest := original
			latestConfig := *original.MCP
			latest.MCP = &latestConfig
			patch := workspace.LibraryCredentialPatch{}
			value := "private-patched"
			if transport == "stdio" {
				latest.MCP.Env = map[string]string{"TOKEN": "private-latest", "KEEP": "private-latest-keep", "ADDED": "private-added"}
				patch.Env = map[string]*string{"TOKEN": &value}
			} else {
				latest.MCP.Headers = map[string]string{"Authorization": "private-latest", "X-Keep": "private-latest-keep", "X-Added": "private-added"}
				patch.Headers = map[string]*string{"authorization": &value}
			}
			latest, err = store.SaveLibraryItem(latest)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(map[string]any{"kind": "save-library", "item": staleDetail.Entry, "credentials": patch})
			if err != nil {
				t.Fatal(err)
			}
			var command settingsCommand
			if err := json.Unmarshal(raw, &command); err != nil {
				t.Fatal(err)
			}
			saved, err := saveSettingsLibraryItem(store, command)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"authorization": "private-patched", "X-Keep": "private-latest-keep", "X-Added": "private-added"}
			got := saved.MCP.Headers
			if transport == "stdio" {
				want = map[string]string{"TOKEN": "private-patched", "KEEP": "private-latest-keep", "ADDED": "private-added"}
				got = saved.MCP.Env
			}
			if !reflect.DeepEqual(got, want) || saved.Revision == latest.Revision || saved.Name != staleDetail.Name {
				t.Fatal("本机桥未在 Store 保存事务中应用 patch 或覆盖了最新凭据")
			}
			// 不带 patch 的旧保存仍保留最新完整凭据，不依赖旧详情的 revision。
			command.Credentials = nil
			unchanged, err := saveSettingsLibraryItem(store, command)
			if err != nil || unchanged.Revision != saved.Revision || !reflect.DeepEqual(unchanged.MCP, saved.MCP) {
				t.Fatalf("无 patch 的旧保存路径改变了凭据：%v", err)
			}
			project, err := store.SaveProject(workspace.Project{Name: transport, Path: t.TempDir(), LibraryBindings: &library.Bindings{MCPs: []string{saved.ID}}})
			if err != nil {
				t.Fatal(err)
			}
			detail := libraryDetail(saved, []workspace.Project{project})
			items, err := store.LibraryItems()
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal([]any{detail, settingsSnapshot{Library: items}, project})
			if err != nil || strings.Contains(string(data), "private-") || strings.Contains(string(data), `"env":`) || strings.Contains(string(data), `"headers":`) || strings.Contains(string(data), `"credentials":`) || strings.Contains(string(data), "library_bindings") {
				t.Fatalf("patch 后详情、周期快照或公共 JSON 未保持脱敏：%v", err)
			}
			if len(detail.References) != 1 || len(detail.EnvKeys)+len(detail.HeaderKeys) != 3 {
				t.Fatal("脱敏详情没有包含 patch 后的键名或引用")
			}
		})
	}
}

func TestSettingsLibraryCredentialPatchRejectsSkillAndImport(t *testing.T) {
	t.Parallel()
	store, err := workspace.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	item, err := json.Marshal(library.Entry{Kind: library.KindSkill, Name: "Skill", Skill: &library.Skill{Files: []library.File{{Path: "SKILL.md", Content: []byte("---\nname: example-skill\n---\n正文\n")}}}})
	if err != nil {
		t.Fatal(err)
	}
	secret := "private-value"
	for _, patch := range []*workspace.LibraryCredentialPatch{{}, {Env: map[string]*string{"TOKEN": &secret}}} {
		for _, kind := range []string{"save-library", "import-library-skill"} {
			if _, err := saveSettingsLibraryItem(store, settingsCommand{Kind: kind, LibraryItem: item, Credentials: patch, Path: t.TempDir()}); err == nil {
				t.Fatal("Skill 保存或导入接受了凭据 patch")
			} else if strings.Contains(err.Error(), secret) {
				t.Fatal("拒绝 Skill patch 的错误泄露了凭据值")
			}
		}
	}
	items, err := store.LibraryItems()
	if err != nil || len(items) != 0 {
		t.Fatalf("被拒绝的 Skill patch 创建了条目：%v", err)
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
