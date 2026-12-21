package main

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"spool/internal/workspace"
)

type testDesktopLoginItem struct {
	mu      sync.Mutex
	enabled bool
	blocked bool
	err     error
	partial bool
	reads   int
	writes  []bool
	onRead  func()
}

func (item *testDesktopLoginItem) OpenAtLogin() bool {
	item.mu.Lock()
	item.reads++
	enabled := item.enabled
	hook := item.onRead
	item.mu.Unlock()
	if hook != nil {
		hook()
	}
	return enabled
}

func (item *testDesktopLoginItem) SetOpenAtLogin(enabled bool) error {
	item.mu.Lock()
	defer item.mu.Unlock()
	item.writes = append(item.writes, enabled)
	if item.err != nil {
		if item.partial {
			item.enabled = enabled
		}
		return item.err
	}
	if !item.blocked {
		item.enabled = enabled
	}
	return nil
}

func (item *testDesktopLoginItem) setEnabled(enabled bool) {
	item.mu.Lock()
	item.enabled = enabled
	item.mu.Unlock()
}

func (item *testDesktopLoginItem) readCount() int {
	item.mu.Lock()
	defer item.mu.Unlock()
	return item.reads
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
	notified := make(chan bool, 4)
	release := make(chan struct{})
	var gateMu sync.Mutex
	gated := true
	item := &testDesktopLoginItem{
		onRead: func() {
			gateMu.Lock()
			wait := gated
			gated = false
			gateMu.Unlock()
			if wait {
				<-release
			}
		},
	}
	p := &panel{
		startup:      item,
		preferences:  workspace.UIPreferences{Theme: "system", Language: "en"},
		startupState: desktopStartupState{notify: func(enabled bool) { notified <- enabled }},
	}
	view := ui.NewTester(p.appearanceView, 600, 500)
	// First frame before cache finishes loading disables only the checkbox and triggers one async refresh.
	view.Frame()
	info, ok := view.AccessByRole(ui.RoleCheckBox, "Open at login")
	if !ok || info.Checked || !info.Disabled {
		t.Fatalf("unloaded native startup setting should wait for async load: %+v, found=%v", info, ok)
	}
	close(release)
	select {
	case got := <-notified:
		if got {
			t.Fatal("initial login startup state was unexpectedly enabled")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("initial async startup refresh did not finish")
	}
	// Repeated frames reuse cached state instead of querying the OS on every frame.
	readsAfterInitial := item.readCount()
	for range 5 {
		view.Frame()
		info, ok := view.AccessByRole(ui.RoleCheckBox, "Open at login")
		if !ok || info.Checked || info.Disabled {
			t.Fatalf("cached native startup setting mismatch: %+v, found=%v", info, ok)
		}
	}
	if item.readCount() != readsAfterInitial {
		t.Fatalf("rendering appearance frames re-queried OS startup: before=%d after=%d", readsAfterInitial, item.readCount())
	}
	for _, enabled := range []bool{true, false} {
		item.setEnabled(enabled)
		p.selectTab("Appearance")
		select {
		case got := <-notified:
			if got != enabled {
				t.Fatalf("async refresh reported %v, want %v", got, enabled)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("appearance tab refresh did not update startup state")
		}
		view.Frame()
		info, ok := view.AccessByRole(ui.RoleCheckBox, "Open at login")
		if !ok || info.Checked != enabled || info.Disabled {
			t.Fatalf("native startup setting disagrees with system: %+v, found=%v", info, ok)
		}
	}
	p.busy = true
	view.Frame()
	info, ok = view.AccessByRole(ui.RoleCheckBox, "Open at login")
	if !ok || !info.Disabled || len(item.writes) != 0 {
		t.Fatal("busy native setting must be disabled without system writes")
	}
}

func TestDesktopStartupSnapshotSkipsOSQueriesAndCoalescesAppearanceRefresh(t *testing.T) {
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	notified := make(chan bool, 2)
	item := &testDesktopLoginItem{
		enabled: true,
		onRead: func() {
			started <- struct{}{}
			<-release
		},
	}
	p := &panel{
		startup:      item,
		startupState: desktopStartupState{notify: func(enabled bool) { notified <- enabled }},
	}
	if enabled, loading := p.startupSnapshot(); enabled || !loading {
		t.Fatalf("unloaded startup snapshot = (%v, %v), want (false, true)", enabled, loading)
	}
	for _, tab := range []string{"Service", "People", "Projects", "Library", "Agents", "Online", "Network", "About"} {
		p.selectTab(tab)
		_, _ = p.startupSnapshot()
	}
	if item.readCount() != 0 {
		t.Fatalf("non-Appearance tabs queried OS login startup %d times", item.readCount())
	}
	// Entering Appearance starts a single background probe even if triggered repeatedly while in flight.
	p.selectTab("Appearance")
	<-started
	p.refreshStartupAsync()
	p.selectTab("Appearance")
	if item.readCount() != 1 {
		t.Fatalf("concurrent refreshes were not coalesced: reads=%d", item.readCount())
	}
	close(release)
	select {
	case got := <-notified:
		if !got {
			t.Fatal("expected enabled=true from async refresh")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("async startup refresh did not notify")
	}
	for range 5 {
		if enabled, loading := p.startupSnapshot(); !enabled || loading {
			t.Fatalf("cached startup snapshot = (%v, %v), want (true, false)", enabled, loading)
		}
	}
	if item.readCount() != 1 {
		t.Fatalf("reading cached startup snapshot triggered extra OS queries: reads=%d", item.readCount())
	}
}

func TestDesktopStartupCoalescesReadersAndSerializesWrites(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	item := &testDesktopLoginItem{onRead: func() {
		once.Do(func() { close(started); <-release })
	}}
	p := &panel{startup: item}
	read := p.beginStartupRead(item)
	<-started
	if again := p.beginStartupRead(item); again != read {
		t.Fatal("concurrent readers did not share a single system query")
	}
	writeDone := make(chan error, 1)
	go func() { writeDone <- p.setOpenAtLogin(true) }()
	if item.readCount() != 1 {
		t.Fatal("write overtook the blocked system read")
	}
	close(release)
	select {
	case err := <-writeDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("serialized write did not finish")
	}
	<-read.done
	if enabled, loading := p.startupSnapshot(); !enabled || loading {
		t.Fatalf("old read overwrote newer write: enabled=%v loading=%v", enabled, loading)
	}
	item.setEnabled(false)
	next := p.beginStartupRead(item)
	<-next.done
	if enabled, loading := p.startupSnapshot(); enabled || loading {
		t.Fatalf("new system state did not refresh cache: enabled=%v loading=%v", enabled, loading)
	}
}

func TestDesktopStartupNotificationReadsLatestStateWhenDelivered(t *testing.T) {
	p := &panel{}
	p.commitStartupState(false)
	// 模拟旧通知排队期间，新写入已更新缓存；旧通知送达时仍必须读取新值。
	delayed := func() bool {
		var result bool
		p.deliverStartupState(func(enabled bool) { result = enabled })
		return result
	}
	p.commitStartupState(true)
	if !delayed() {
		t.Fatal("delayed notification delivered a captured stale value")
	}
}

func TestDesktopStartupSetterErrorReadsBackPartialSystemChange(t *testing.T) {
	want := errors.New("second native step failed")
	item := &testDesktopLoginItem{enabled: true, partial: true, err: want}
	p := &panel{startup: item}
	if err := p.setOpenAtLogin(false); !errors.Is(err, want) {
		t.Fatalf("native failure was lost: %v", err)
	}
	if enabled, loading := p.startupSnapshot(); enabled || loading {
		t.Fatalf("partial setter cached the old enabled state: enabled=%v loading=%v", enabled, loading)
	}
}

func TestDesktopSettingsStartupRevalidatesAfterSlowRead(t *testing.T) {
	for _, scenario := range []string{"canceled", "stopping", "stale-page"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p := &panel{}
			pageValid := true
			item := &testDesktopLoginItem{onRead: func() {
				switch scenario {
				case "canceled":
					cancel()
				case "stopping":
					p.quittingAtomic.Store(true)
				case "stale-page":
					pageValid = false
				}
			}}
			err := p.setSettingsOpenAtLogin(ctx, item, true, func(run func() error) error {
				if !pageValid {
					return errors.New("only the desktop settings page")
				}
				return run()
			})
			if err == nil || len(item.writes) != 0 {
				t.Fatalf("invalidated request reached native setter: writes=%v err=%v", item.writes, err)
			}
		})
	}
}

func TestDesktopSettingsStartupCanceledWhileQueuedDoesNotReadOrWrite(t *testing.T) {
	p := &panel{}
	item := &testDesktopLoginItem{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p.startupState.opMu.Lock()
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		done <- p.setSettingsOpenAtLogin(ctx, item, true, func(run func() error) error { return run() })
	}()
	<-started
	cancel()
	p.startupState.opMu.Unlock()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || item.readCount() != 0 || len(item.writes) != 0 {
			t.Fatalf("canceled queued request reached native calls: reads=%d writes=%v err=%v", item.readCount(), item.writes, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled queued startup operation did not finish")
	}
}

func TestDesktopStartupMainThreadBackendDispatchesBeforeOperationLock(t *testing.T) {
	p := &panel{}
	item := mainThreadLoginItem{&testDesktopLoginItem{}}
	dispatched := false
	guarded := false
	err := p.withStartupItemOn(t.Context(), item, func(run func() error) error {
		dispatched = true
		if !p.startupState.opMu.TryLock() {
			t.Fatal("worker held operation lock while waiting for UI")
		}
		p.startupState.opMu.Unlock()
		return run()
	}, func() error {
		guarded = true
		if !dispatched {
			t.Fatal("guard ran before UI dispatch")
		}
		return nil
	})
	if err != nil || !guarded {
		t.Fatalf("guarded main-thread call failed: %v", err)
	}
	p.startupState.opMu.Lock()
	defer p.startupState.opMu.Unlock()
	err = p.withStartupItemOn(t.Context(), item, func(run func() error) error { return run() }, func() error {
		t.Fatal("busy UI callback entered guarded operation")
		return nil
	})
	if err == nil {
		t.Fatal("UI waited for busy operation lock instead of rejecting")
	}
}
