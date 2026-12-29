package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os/exec"
	"reflect"
	"sync"
	"testing"

	"github.com/egoist/mygo"
	"spool/internal/workspace"
)

// 钩子包围真实 Store 更新，用于控制保存时序和观察是否发生写入。
type appearanceSaveHook struct {
	*workspace.Store
	before func()
	after  func()
}

func (s appearanceSaveHook) UpdateDesktopAppearance(group string, patch json.RawMessage) (workspace.AppearancePreferences, error) {
	if s.before != nil {
		s.before()
	}
	p, err := s.Store.UpdateDesktopAppearance(group, patch)
	if s.after != nil {
		s.after()
	}
	return p, err
}

func setDesktopAppearanceBody(t *testing.T, store *workspace.Store, body string) {
	t.Helper()
	db, err := sql.Open("sqlite", store.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO settings(key,value) VALUES('ui:desktop:appearance',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, body); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopAppearanceHostOrdersMergesDeduplicatesAndResets(t *testing.T) {
	t.Parallel()
	store := typographyStore(t)
	dispatched := make(chan func(), 1)
	var events []desktopAppearanceSnapshot
	host, err := newDesktopAppearanceHost(store, func(fn func()) { dispatched <- fn }, func(snapshot desktopAppearanceSnapshot) { events = append(events, snapshot) })
	if err != nil {
		t.Fatal(err)
	}
	if got := host.Snapshot(); got.Sequence != 1 || got.ReadOnly || !reflect.DeepEqual(got.Preferences, workspace.DefaultAppearancePreferences()) {
		t.Fatal("initial snapshot", got)
	}
	patches := []struct{ group, patch string }{
		{"reading", `{"reading_font":"serif"}`}, {"reading", `{"reading_width":"wide"}`},
		{"reading", `{"reading_width":"wide"}`}, {"reading", `{"reading_spacing":null}`},
		{"layout", `{"density":"compact"}`}, {"reading", `{"reading_spacing":"relaxed"}`},
	}
	var replies []<-chan desktopAppearanceResult
	for _, patch := range patches {
		replies = append(replies, host.enqueue(patch.group, json.RawMessage(patch.patch), false, func() error { return nil }))
	}
	if len(dispatched) != 1 {
		t.Fatal("more than one drain was scheduled")
	}
	(<-dispatched)()
	sequences := []uint64{2, 3, 3, 3, 4, 5}
	for i := len(replies) - 1; i >= 0; i-- {
		result := <-replies[i]
		if result.snapshot.Sequence != sequences[i] || (result.err != nil) != (i == 3) {
			t.Fatal("reordered/invalid response", i, result)
		}
	}
	got := host.Snapshot()
	if got.Sequence != 5 || got.Preferences.Reading != (workspace.AppearanceReading{ReadingFont: "serif", ReadingSpacing: "relaxed", ReadingWidth: "wide"}) || got.Preferences.Layout.Density != "compact" || len(events) != 4 {
		t.Fatal("late reply lost host state or duplicated events", got, events)
	}
	// 宿主提交前必须重读，同组的新字段不能覆盖别的调用方刚保存的值。
	if _, err := store.UpdateDesktopAppearance("reading", json.RawMessage(`{"reading_width":"narrow"}`)); err != nil {
		t.Fatal(err)
	}
	reply := host.enqueue("reading", json.RawMessage(`{"reading_font":"system"}`), false, func() error { return nil })
	(<-dispatched)()
	if result := <-reply; result.err != nil || result.snapshot.Sequence != 6 || result.snapshot.Preferences.Reading.ReadingWidth != "narrow" {
		t.Fatal("host did not merge current storage", result)
	}
	reply = host.enqueue("reading", nil, true, func() error { return nil })
	(<-dispatched)()
	if result := <-reply; result.err != nil || result.snapshot.Sequence != 7 || result.snapshot.Preferences.Reading != workspace.DefaultAppearancePreferences().Reading || result.snapshot.Preferences.Layout.Density != "compact" {
		t.Fatal("group reset changed unrelated state", result)
	}
	reply = host.enqueue("reading", nil, true, func() error { return nil })
	(<-dispatched)()
	if result := <-reply; result.err != nil || result.snapshot.Sequence != 7 || len(events) != 6 {
		t.Fatal("duplicate reset broadcast", result, events)
	}
	// 入队时复制 patch，调用方重用缓冲区不能改变排队请求。
	patch := json.RawMessage(`{"theme_style":"custom","custom_colors":{"base":"spool","light":{"accent":"#aabbcc"}}}`)
	reply = host.enqueue("palette", patch, false, func() error { return nil })
	for i := range patch {
		patch[i] = ' '
	}
	(<-dispatched)()
	result := <-reply
	if result.err != nil || result.snapshot.Preferences.Palette.CustomColors.Light.Accent != "#AABBCC" {
		t.Fatal("caller mutated queued patch", result)
	}
	result.snapshot.Preferences.Palette.CustomColors.Light.Accent = "#000000"
	events[len(events)-1].Preferences.Palette.CustomColors.Light.Accent = "#111111"
	copy := host.Snapshot()
	copy.Preferences.Palette.CustomColors.Base = "forest"
	if got := host.Snapshot(); got.Preferences.Palette.CustomColors.Light.Accent != "#AABBCC" || got.Preferences.Palette.CustomColors.Base != "spool" {
		t.Fatal("snapshot or publisher mutated host state", got)
	}
}

func TestDesktopAppearanceSettingsPermissionRecheckedBeforeUpdateAndReset(t *testing.T) {
	t.Parallel()
	for _, reset := range []bool{false, true} {
		for _, scenario := range []string{"private", "windows-private", "dev-private", "dev-chat", "canceled", "quitting", "failed", "no-caller", "no-current", "retired", "chat", "servers", "wiki", "external"} {
			store := typographyStore(t)
			if _, err := store.UpdateDesktopAppearance("layout", json.RawMessage(`{"density":"compact"}`)); err != nil {
				t.Fatal(err)
			}
			var drain func()
			events := 0
			host, err := newDesktopAppearanceHost(store, func(fn func()) { drain = fn }, func(desktopAppearanceSnapshot) { events++ })
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			p := &panel{}
			caller := &mygo.Page{}
			current := caller
			address := settingsPageURL
			if scenario == "dev-private" || scenario == "dev-chat" {
				p.devFrontend = &desktopDevFrontend{url: "http://127.0.0.1:1234"}
				address = p.settingsURL()
			}
			reply := host.enqueue("layout", json.RawMessage(`{"density":"comfortable"}`), reset, func() error {
				_, err := settingsUIRequest(ctx, p, caller, current, address, func() (bool, error) { return true, nil })
				return err
			})
			switch scenario {
			case "windows-private":
				address = "http://mygo.localhost/desktop.html"
			case "dev-chat":
				address = p.devFrontend.url + "/"
			case "canceled":
				cancel()
			case "quitting":
				p.quitting = true
			case "failed":
				p.settingsFailed = true
			case "no-caller":
				caller = nil
			case "no-current":
				current = nil
			case "retired":
				current = &mygo.Page{}
			case "chat":
				address = "http://127.0.0.1:8787/"
			case "servers":
				address = serverDialogURL
			case "wiki":
				address = "http://127.0.0.1:8787/wiki.html"
			case "external":
				address = "https://example.test/desktop.html"
			}
			drain()
			result := <-reply
			cancel()
			allowed := scenario == "private" || scenario == "windows-private" || scenario == "dev-private"
			if allowed != (result.err == nil) || allowed != (events == 1) {
				t.Fatal("permission outcome", scenario, reset, result, events)
			}
			choice, _, err := store.DesktopAppearance()
			if err != nil || (choice.Layout.Density != "compact") != allowed {
				t.Fatal("denied page changed storage", scenario, reset, choice, err)
			}
		}
	}
	for _, bridge := range []*desktopSettings{{}, {panel: &panel{}}} {
		if _, err := bridge.Appearance(t.Context()); err == nil {
			t.Fatal("read bridge allowed without settings page")
		}
		if _, err := bridge.UpdateAppearance(t.Context(), "reading", json.RawMessage(`{}`)); err == nil {
			t.Fatal("write bridge allowed without settings page")
		}
		if _, err := bridge.ResetAppearance(t.Context(), "reading"); err == nil {
			t.Fatal("reset bridge allowed without settings page")
		}
	}
}

func TestDesktopAppearanceInFlightSaveSurvivesWriterAndStaysOrdered(t *testing.T) {
	t.Parallel()
	store := typographyStore(t)
	entered, resume := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var once sync.Once
	wrapped := appearanceSaveHook{Store: store, before: func() { once.Do(func() { close(entered); <-resume }) }, after: cancel}
	dispatched := make(chan func(), 1)
	var events []desktopAppearanceSnapshot
	host, err := newDesktopAppearanceHost(wrapped, func(fn func()) { dispatched <- fn }, func(snapshot desktopAppearanceSnapshot) { events = append(events, snapshot) })
	if err != nil {
		t.Fatal(err)
	}
	first := host.enqueue("reading", json.RawMessage(`{"reading_font":"serif"}`), false, func() error { return ctx.Err() })
	done := make(chan struct{})
	go func() { defer close(done); (<-dispatched)() }()
	<-entered
	// 保存中读取快照以及继续入队必须可安全等待，不能越过首个提交。
	observed := make(chan desktopAppearanceSnapshot, 1)
	go func() { observed <- host.Snapshot() }()
	second := host.enqueue("reading", json.RawMessage(`{"reading_width":"wide"}`), false, func() error { return nil })
	third := host.enqueue("layout", json.RawMessage(`{"density":"compact"}`), false, func() error { return nil })
	close(resume)
	<-done
	<-observed
	if result := <-third; result.err != nil || result.snapshot.Sequence != 4 || result.snapshot.Preferences.Reading.ReadingFont != "serif" || result.snapshot.Preferences.Reading.ReadingWidth != "wide" {
		t.Fatal("newer group write lost earlier edits", result)
	}
	if result := <-second; result.err != nil || result.snapshot.Sequence != 3 {
		t.Fatal("second write reordered", result)
	}
	if result := <-first; result.err != nil || result.snapshot.Sequence != 2 || ctx.Err() == nil {
		t.Fatal("accepted save depended on writer", result)
	}
	if len(events) != 3 || events[0].Sequence != 2 || events[1].Sequence != 3 || events[2].Sequence != 4 {
		t.Fatal("publication out of order", events)
	}
}

func TestDesktopAppearanceFailedSaveAndFutureReadOnlyHost(t *testing.T) {
	t.Parallel()
	store := typographyStore(t)
	if _, err := store.UpdateDesktopAppearance("reading", json.RawMessage(`{"reading_font":"serif"}`)); err != nil {
		t.Fatal(err)
	}
	var drain func()
	events := 0
	host, err := newDesktopAppearanceHost(store, func(fn func()) { drain = fn }, func(desktopAppearanceSnapshot) { events++ })
	if err != nil {
		t.Fatal(err)
	}
	before := host.Snapshot()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, reset := range []bool{false, true} {
		reply := host.enqueue("reading", json.RawMessage(`{"reading_font":"system"}`), reset, func() error { return nil })
		drain()
		if result := <-reply; result.err == nil || !reflect.DeepEqual(result.snapshot, before) || !reflect.DeepEqual(host.Snapshot(), before) || events != 0 {
			t.Fatal("save failure changed host state", result, events)
		}
	}
	if _, err := newDesktopAppearanceHost(store, func(func()) {}, func(desktopAppearanceSnapshot) {}); err == nil {
		t.Fatal("initial read failure hidden")
	}
	reopened, err := workspace.OpenStore(store.Root())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	host.store = reopened
	reply := host.enqueue("reading", json.RawMessage(`{"reading_width":"wide"}`), false, func() error { return nil })
	drain()
	if result := <-reply; result.err != nil || result.snapshot.Sequence != 2 || result.snapshot.Preferences.Reading.ReadingFont != "serif" || events != 1 {
		t.Fatal("failed host did not recover", result, events)
	}
	setDesktopAppearanceBody(t, reopened, `{"version":2,"future":"preserve"}`)
	readonly, err := newDesktopAppearanceHost(reopened, func(fn func()) { fn() }, func(desktopAppearanceSnapshot) { t.Error("readonly host broadcast a write") })
	if err != nil || !readonly.Snapshot().ReadOnly || !reflect.DeepEqual(readonly.Snapshot().Preferences, workspace.DefaultAppearancePreferences()) {
		t.Fatal("future host did not expose readonly defaults", err)
	}
	for _, reset := range []bool{false, true} {
		result := <-readonly.enqueue("palette", json.RawMessage(`{"theme_style":"forest"}`), reset, func() error { return nil })
		if !errors.Is(result.err, workspace.ErrDesktopAppearanceReadOnly) || result.snapshot.Sequence != 1 || !result.snapshot.ReadOnly {
			t.Fatal("future write/reset accepted", result)
		}
	}
	setDesktopAppearanceBody(t, reopened, `{"version":1,"reading":{"reading_font":"serif","reading_width":null},"layout":{"density":"comfortable"}}`)
	recovered, err := newDesktopAppearanceHost(reopened, func(fn func()) { fn() }, func(desktopAppearanceSnapshot) {})
	if err != nil || recovered.Snapshot().ReadOnly || recovered.Snapshot().Preferences.Reading != (workspace.AppearanceReading{ReadingFont: "serif", ReadingSpacing: "normal", ReadingWidth: "normal"}) || recovered.Snapshot().Preferences.Layout.Density != "comfortable" {
		t.Fatal("host lost field-local recovery", recovered, err)
	}
}

type appearanceTestWindow struct {
	focus, show, restore func()
}

func (w *appearanceTestWindow) OnFocus(fn func()) func()   { w.focus = fn; return func() {} }
func (w *appearanceTestWindow) OnShow(fn func()) func()    { w.show = fn; return func() {} }
func (w *appearanceTestWindow) OnRestore(fn func()) func() { w.restore = fn; return func() {} }

func TestDesktopAppearanceReplaysOnlyManagedPresentationPages(t *testing.T) {
	t.Parallel()
	store := typographyStore(t)
	setDesktopAppearanceBody(t, store, `{"version":2,"future":"readonly"}`)
	host, err := newDesktopAppearanceHost(store, func(fn func()) { fn() }, func(desktopAppearanceSnapshot) {})
	if err != nil {
		t.Fatal(err)
	}
	base := "https://host.example.test/relay/server"
	for _, entry := range []string{"", "/", "/index.html", "/wiki.html", "/kanban.html", "/meetings.html", "/remote-desktop.html", settingsPageURL, "http://mygo.localhost/desktop.html", serverDialogURL, "http://mygo.localhost/servers.html", screenshotPageURL} {
		caller := &mygo.Page{}
		p := &panel{appearance: host}
		address := base + entry
		switch entry {
		case settingsPageURL, "http://mygo.localhost/desktop.html":
			address = entry
			// 页面身份的原生映射由已有字号测试覆盖；这里复用精确文档规则。
		case serverDialogURL, "http://mygo.localhost/servers.html", screenshotPageURL:
			address = entry
		}
		allowed := func(current string) bool { return desktopTypographyDocumentAllowed(base, current) }
		if entry == settingsPageURL || entry == "http://mygo.localhost/desktop.html" {
			allowed = settingsDocumentAllowed
		} else if entry == serverDialogURL || entry == "http://mygo.localhost/servers.html" {
			allowed = p.serverDialogDocumentAllowed
		} else if entry == screenshotPageURL {
			p.screenshotEditor = &screenshotEditorSession{ctx: t.Context(), pages: map[*mygo.Page]*screenshotExport{caller: {}}}
			allowed = func(current string) bool { return p.desktopPresentationPageAllowed(caller, current) }
		}
		page := &typographyTestPage{address: address}
		var received []desktopAppearanceSnapshot
		refresh := func() {
			deliverDesktopPresentation(host.Snapshot(), page.address, allowed, func(snapshot desktopAppearanceSnapshot) {
				received = append(received, snapshot)
			})
		}
		watchDesktopTypographyPage(page, refresh)
		window := &appearanceTestWindow{}
		watchDesktopPresentationWindow(window, refresh)
		page.navigate(address)
		page.finish()
		window.show()
		window.focus()
		window.restore()
		for _, snapshot := range received {
			if !snapshot.ReadOnly || snapshot.Sequence != 1 || !reflect.DeepEqual(snapshot.Preferences, workspace.DefaultAppearancePreferences()) {
				t.Fatal("readonly managed page missed snapshot", entry, snapshot)
			}
		}
		if len(received) != 5 {
			t.Fatal("new/reloaded/restored page missed replay", entry, received)
		}
		for _, address := range []string{"https://external.example.test/", base + "/preview.html", base + "/api/files/download", "https://host.example.test/relay/other/wiki.html", base + "/%77iki.html", "about:blank", "file:///wiki.html"} {
			page.address = address
			page.navigate(address)
			page.finish()
			if len(received) != 5 {
				t.Fatal("unmanaged page received appearance snapshot", entry, address)
			}
		}
	}
	caller := &mygo.Page{}
	ctx, cancel := context.WithCancel(t.Context())
	p := &panel{screenshotEditor: &screenshotEditorSession{ctx: ctx, token: "unchanged-token", pages: map[*mygo.Page]*screenshotExport{caller: {}}}}
	if !p.desktopPresentationPageAllowed(caller, screenshotPageURL) || p.desktopPresentationPageAllowed(&mygo.Page{}, screenshotPageURL) || p.desktopPresentationPageAllowed(caller, screenshotPageURL+"?token=unchanged-token") {
		t.Fatal("appearance widened screenshot ownership/document")
	}
	cancel()
	if p.desktopPresentationPageAllowed(caller, screenshotPageURL) || p.screenshotEditor.token != "unchanged-token" || (&panel{}).desktopPresentationPageAllowed(&mygo.Page{}, base+"/") {
		t.Fatal("appearance widened screenshot lifetime or page registration")
	}
}

func TestDesktopAppearanceRealPreloadImmutableSequencedProtocol(t *testing.T) {
	t.Parallel()
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Fatal("Bun is required for the desktop preload protocol test")
	}
	preloads, err := json.Marshal(map[string]string{"full": desktopWindowPreload, "screenshot": desktopScreenshotPreload})
	if err != nil {
		t.Fatal(err)
	}
	defaults, _ := json.Marshal(workspace.DefaultAppearancePreferences())
	script := `const preloads = ` + string(preloads) + `;
const defaults = ` + string(defaults) + `;
const results = [];
const clone = value => JSON.parse(JSON.stringify(value));
for (const platform of ["darwin", "win32", "linux"]) {
  for (const [kind, preload] of Object.entries(preloads)) {
    const page = () => {
      const listeners = new Map(), events = [];
      const window = {mygo: {platform, on: (name, fn) => listeners.set(name, fn)}, dispatchEvent: event => events.push(event)};
      const document = {documentElement: {dataset: {}, style: {setProperty() {}}}, addEventListener() {}};
      new Function("window", "document", preload)(window, document);
      return {window, events, listeners, emit: value => listeners.get("spool:appearance-preferences-changed")(value)};
    };
    const first = page();
    if (first.window.spoolDesktopAppearancePreferences !== undefined) throw Error("browser default replaced host initial value");
    const live = {preferences: clone(defaults), sequence: 2};
    live.preferences.code.code_theme = "theme";
    live.preferences.palette = {theme_style: "custom", custom_colors: {base: "forest", light: {accent: "#AABBCC"}, dark: {background: "#112233"}}, active_theme_id: "\u{20000}".repeat(128)};
    first.emit(live);
    live.preferences.palette.custom_colors.light.accent = "#000000";
    first.emit({preferences: defaults, sequence: 1});
    first.emit({preferences: defaults, sequence: 2});
    const mutations = [
      value => value.preferences.reading.reading_font = null,
      value => delete value.preferences.reading.reading_width,
      value => delete value.preferences.code,
      value => value.preferences.palette.custom_colors = null,
      value => value.preferences.palette.custom_colors.light.accent = "#ABC",
      value => value.preferences.palette.custom_colors.base = "custom",
      value => value.preferences.palette.custom_colors.dark.url = "https://example.test/",
      value => value.preferences.palette.active_theme_id = 1,
      value => value.preferences.palette.active_theme_id = "a".repeat(129),
      value => value.preferences.palette.active_theme_id = "\u{20000}".repeat(129),
      value => value.preferences.palette.active_theme_id = " ",
      value => value.preferences.palette.active_theme_id = "\uFEFF",
      value => value.preferences.palette.active_theme_id = " \uFEFF \uFEFF ",
      value => value.preferences.palette.active_theme_id = "\uFEFF\u00A0 \uFEFF",
      value => value.preferences.palette.active_theme_id = "a\u0085b",
      value => value.preferences.palette.theme_style = "future",
      value => value.preferences.code.code_theme = "system",
      value => value.preferences.layout.density = "relaxed",
      value => value.preferences.accessibility.motion = "more",
      value => value.preferences.version = 2,
      value => value.preferences.version = 0,
      value => value.preferences.version = -1,
      value => value.preferences.version = "1",
      value => value.preferences.version = null,
      value => value.preferences.sequence = 3,
      value => value.read_only = "true",
      value => value.sequence = 0,
      value => value.sequence = 3.5,
      value => value.sequence = Number.MAX_SAFE_INTEGER + 1
    ];
    const baseline = clone(first.window.spoolDesktopAppearancePreferences);
    for (const id of ["\uFEFFtheme-1\uFEFF", " \uFEFF 林 \uFEFF ", "a\uFEFFb"]) {
      const accepted = page(), value = clone(baseline);
      value.preferences.palette.active_theme_id = id;
      accepted.emit(value);
      if (accepted.window.spoolDesktopAppearancePreferences?.preferences.palette.active_theme_id !== id || accepted.events.length !== 1) throw Error("valid BOM-containing ID changed or rejected");
    }
    for (const mutation of mutations) {
      const value = clone(baseline); value.sequence = 3; mutation(value); first.emit(value);
    }
    for (const value of [null, {}, [], {preferences: [], sequence: 3}]) first.emit(value);
    try { first.window.spoolDesktopAppearancePreferences = {preferences: defaults, sequence: 100}; } catch {}
    try { first.window.spoolDesktopAppearancePreferences.preferences.palette.custom_colors.light.accent = "#111111"; } catch {}
    try { first.window.spoolDesktopAppearancePreferences.preferences.palette = {}; } catch {}
    try { delete first.window.spoolDesktopAppearancePreferences; } catch {}
    const current = first.window.spoolDesktopAppearancePreferences;
    if (current.sequence !== 2 || current.preferences.palette.custom_colors.light.accent !== "#AABBCC" || current.preferences.code.code_theme !== "theme") throw Error("snapshot writable, aliased, stale or invalid");
    for (const value of [current, current.preferences, current.preferences.palette, current.preferences.palette.custom_colors, current.preferences.palette.custom_colors.light]) {
      if (!Object.isFrozen(value)) throw Error("snapshot not deeply frozen");
    }
    const changed = first.events.filter(event => event.type === "spool:appearance-preferences-changed");
    if (changed.length !== 1 || changed[0].detail !== current) throw Error("duplicate sequence or wrong DOM detail");
    first.listeners.get("spool:typography-changed")({text_size: "large", sequence: 7});
    first.emit({preferences: defaults, sequence: 3, read_only: true});
    if (!first.window.spoolDesktopAppearancePreferences.read_only || first.window.spoolDesktopTypography.text_size !== "large" || first.window.spoolDesktopTypography.sequence !== 7) throw Error("readonly or typography isolation failed");
    const reloaded = page();
    for (let i = 0; i < 5; i++) reloaded.emit(first.window.spoolDesktopAppearancePreferences);
    if (reloaded.window.spoolDesktopAppearancePreferences.sequence !== 3 || !reloaded.window.spoolDesktopAppearancePreferences.read_only || reloaded.events.length !== 1) throw Error("initial/reload/show/focus/restore replay failed");
    if (platform === "win32" && kind === "full") {
      first.listeners.get("spool:appearance")("dark");
      first.listeners.get("spool:appearance")({theme: "light"});
      if (first.window.spoolDesktopTheme !== "dark" || first.window.spoolDesktopAppearancePreferences.sequence !== 3) throw Error("Windows string protocol changed");
    }
    if (kind === "screenshot" && ("spoolServerNavigationAck" in first.window || "spoolScreenshot" in first.window)) throw Error("appearance widened screenshot actions");
    results.push(platform + "/" + kind);
  }
}
console.log(JSON.stringify(results));`
	output, err := exec.CommandContext(t.Context(), bun, "-e", script).CombinedOutput()
	if err != nil {
		t.Fatalf("real desktop preload execution: %v\n%s", err, output)
	}
	var platforms []string
	if err := json.Unmarshal(output, &platforms); err != nil || len(platforms) != 6 {
		t.Fatalf("platform protocol results: %s, %v", output, err)
	}
}
