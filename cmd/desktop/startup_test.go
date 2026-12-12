package main

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"spool/internal/workspace"
)

type testDesktopLoginItem struct {
	enabled bool
	blocked bool
	err     error
	writes  []bool
}

func (item *testDesktopLoginItem) OpenAtLogin() bool { return item.enabled }

func (item *testDesktopLoginItem) SetOpenAtLogin(enabled bool) error {
	item.writes = append(item.writes, enabled)
	if item.err != nil {
		return item.err
	}
	if !item.blocked {
		item.enabled = enabled
	}
	return nil
}

func TestDesktopOpenAtLoginUsesSystemStateWithoutChangingServiceAutoStart(t *testing.T) {
	item := &testDesktopLoginItem{}
	p := &panel{startup: item, settings: workspace.DefaultSettings()}
	for _, enabled := range []bool{true, false} {
		if err := p.setOpenAtLogin(enabled); err != nil {
			t.Fatal(err)
		}
		if p.loginItem().OpenAtLogin() != enabled || !p.settings.AutoStart {
			t.Fatal("login startup did not change independently of service startup")
		}
	}
	if !reflect.DeepEqual(item.writes, []bool{true, false}) {
		t.Fatalf("unexpected system writes: %v", item.writes)
	}
	item.enabled = true
	if !p.loginItem().OpenAtLogin() || len(item.writes) != 2 {
		t.Fatal("reading an external system change must not rewrite it")
	}
}

func TestDesktopOpenAtLoginRepeatedRequestsDoNotRewriteSystemState(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		item := &testDesktopLoginItem{enabled: !enabled}
		p := &panel{startup: item, settings: workspace.DefaultSettings()}
		if err := p.setOpenAtLogin(enabled); err != nil {
			t.Fatal(err)
		}
		// 原生登录项接口可能拒绝重复注册或移除，已生效的请求应直接成功。
		item.err = errors.New("duplicate login item request")
		for range 2 {
			if err := p.setOpenAtLogin(enabled); err != nil {
				t.Fatalf("repeating an applied startup setting reached the native setter: %v", err)
			}
		}
		if !reflect.DeepEqual(item.writes, []bool{enabled}) || item.enabled != enabled || !p.settings.AutoStart {
			t.Fatalf("repeated request changed native or service startup: writes=%v enabled=%v autoStart=%v", item.writes, item.enabled, p.settings.AutoStart)
		}
	}
}

func TestDesktopOpenAtLoginPreservesNativeErrors(t *testing.T) {
	for _, message := range []string{
		"login item registration failed",
		"mygo: allow Spool to open at login in System Settings > General > Login Items",
		"mygo: starting at login needs an app bundle",
	} {
		t.Run(message, func(t *testing.T) {
			want := errors.New(message)
			item := &testDesktopLoginItem{err: want}
			p := &panel{startup: item}
			if err := p.setOpenAtLogin(true); !errors.Is(err, want) {
				t.Fatalf("native error lost: %v", err)
			}
			if item.enabled {
				t.Fatal("a failed registration must not report enabled")
			}
		})
	}
}

func TestDesktopOpenAtLoginRejectsUnappliedSystemChanges(t *testing.T) {
	for _, current := range []bool{true, false} {
		item := &testDesktopLoginItem{enabled: current, blocked: true}
		p := &panel{startup: item}
		if err := p.setOpenAtLogin(!current); err == nil || !strings.Contains(err.Error(), "system did not apply") {
			t.Fatalf("system rejection was reported as saved: %v", err)
		}
		if p.loginItem().OpenAtLogin() != current {
			t.Fatal("a rejected change altered the reported state")
		}
	}
}

func TestDesktopOpenAtLoginCommandRequiresPrivateSettingsPage(t *testing.T) {
	item := &testDesktopLoginItem{}
	bridge := &desktopSettings{panel: &panel{startup: item}}
	for _, enabled := range []bool{false, true} {
		if _, err := bridge.Execute(context.Background(), settingsCommand{Kind: "save-open-at-login", Enabled: enabled}); err == nil {
			t.Fatal("login startup was changed without the private settings page")
		}
	}
	if len(item.writes) != 0 {
		t.Fatalf("unauthorized call reached the OS: %v", item.writes)
	}
}

func TestDesktopOpenAtLoginDTOIncludesExplicitDisabledState(t *testing.T) {
	data, err := json.Marshal(settingsSnapshot{Settings: workspace.DefaultSettings()})
	if err != nil {
		t.Fatal(err)
	}
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal(data, &snapshot); err != nil {
		t.Fatal(err)
	}
	if string(snapshot["open_at_login"]) != "false" {
		t.Fatalf("disabled login startup was omitted: %s", snapshot["open_at_login"])
	}
	for _, enabled := range []bool{false, true} {
		data, err := json.Marshal(settingsCommand{Kind: "save-open-at-login", Enabled: enabled})
		if err != nil {
			t.Fatal(err)
		}
		var decoded settingsCommand
		if err := json.Unmarshal(data, &decoded); err != nil || decoded.Kind != "save-open-at-login" || decoded.Enabled != enabled {
			t.Fatalf("login startup command did not round-trip: %+v, %v", decoded, err)
		}
	}
}

func TestDesktopGeneralSectionLabelKeepsAppearanceContent(t *testing.T) {
	for _, locale := range []struct{ language, general string }{{"en", "General"}, {"zh-CN", "通用"}, {"ja", "一般"}} {
		p := &panel{preferences: workspace.UIPreferences{Language: locale.language}}
		if label := p.tr(settingsSectionLabel("Appearance")); label != locale.general {
			t.Fatalf("Desktop section label mismatch for %s: %s", locale.language, label)
		}
		if label := p.tr("Appearance"); label == locale.general {
			t.Fatal("the shared appearance translation was changed")
		}
	}
	if settingsSectionLabel("Network") != "Network" || settingsSectionLabel("About") != "About" {
		t.Fatal("unrelated Desktop section labels changed")
	}
}

func TestNativeAppearanceShowsCurrentLoginStartupState(t *testing.T) {
	item := &testDesktopLoginItem{}
	p := &panel{startup: item, preferences: workspace.UIPreferences{Theme: "system", Language: "en"}}
	view := ui.NewTester(p.appearanceView, 600, 500)
	for _, enabled := range []bool{false, true, false} {
		item.enabled = enabled
		view.Frame()
		info, ok := view.AccessByRole(ui.RoleCheckBox, "Open at login")
		if !ok || info.Checked != enabled || info.Disabled {
			t.Fatalf("native startup setting disagrees with system: %+v, found=%v", info, ok)
		}
	}
	p.busy = true
	view.Frame()
	info, ok := view.AccessByRole(ui.RoleCheckBox, "Open at login")
	if !ok || !info.Disabled || len(item.writes) != 0 {
		t.Fatal("busy native setting must be disabled without system writes")
	}
}
