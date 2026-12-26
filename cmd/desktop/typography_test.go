package main

import (
	"context"
	"encoding/json"
	"os/exec"
	"reflect"
	"sync"
	"testing"

	"github.com/egoist/mygo"
	"spool/internal/workspace"
)

func typographyStore(t *testing.T) *workspace.Store {
	t.Helper()
	store, err := workspace.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func TestDesktopTypographyHostOrdersWritesAndDeduplicates(t *testing.T) {
	t.Parallel()
	store := typographyStore(t)
	dispatched := make(chan func(), 1)
	var events []desktopTypographySnapshot
	host, err := newDesktopTypographyHost(store, func(fn func()) { dispatched <- fn }, func(snapshot desktopTypographySnapshot) { events = append(events, snapshot) })
	if err != nil {
		t.Fatal(err)
	}
	if got := host.Snapshot(); got != (desktopTypographySnapshot{"normal", 1}) {
		t.Fatal("initial host snapshot", got)
	}
	modes := []string{"large", "small", "small", "invalid", "normal", "large"}
	replies := make([]<-chan desktopTypographyResult, len(modes))
	for i, mode := range modes {
		replies[i] = host.enqueue(mode, func() error { return nil })
	}
	if len(dispatched) != 1 {
		t.Fatal("intake scheduled more than one drain")
	}
	(<-dispatched)()
	want := []desktopTypographySnapshot{{"large", 2}, {"small", 3}, {"small", 3}, {"small", 3}, {"normal", 4}, {"large", 5}}
	// 最后读取旧响应，确认迟到响应不能覆盖宿主状态。
	for i := len(replies) - 1; i >= 0; i-- {
		result := <-replies[i]
		if result.snapshot != want[i] || (result.err != nil) != (modes[i] == "invalid") {
			t.Fatalf("write %d: %+v, %v", i, result.snapshot, result.err)
		}
	}
	if got := host.Snapshot(); got != want[len(want)-1] {
		t.Fatal("late reply overwrote the host", got)
	}
	if got, err := store.DesktopTypography(); err != nil || got.TextSize != "large" {
		t.Fatalf("wrong final stored choice: %+v, %v", got, err)
	}
	if !reflect.DeepEqual(events, []desktopTypographySnapshot{{"large", 2}, {"small", 3}, {"normal", 4}, {"large", 5}}) {
		t.Fatal("invalid/duplicate choice produced events", events)
	}
	// 已执行完毕的队列仍能接收并调度新任务。
	reply := host.enqueue("small", func() error { return nil })
	(<-dispatched)()
	if result := <-reply; result.err != nil || result.snapshot != (desktopTypographySnapshot{"small", 6}) {
		t.Fatal("queue did not resume", result)
	}
}

func TestDesktopTypographySettingsPermissionIsRecheckedAtExecution(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"private", "windows-private", "dev-private", "dev-chat", "canceled", "quitting", "failed", "no-caller", "no-current", "retired", "chat", "servers", "wiki", "external"} {
		t.Run(scenario, func(t *testing.T) {
			store := typographyStore(t)
			var drain func()
			events := 0
			host, err := newDesktopTypographyHost(store, func(fn func()) { drain = fn }, func(desktopTypographySnapshot) { events++ })
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p := &panel{}
			caller := &mygo.Page{}
			current := caller
			address := settingsPageURL
			if scenario == "dev-private" || scenario == "dev-chat" {
				p.devFrontend = &desktopDevFrontend{url: "http://127.0.0.1:1234"}
				address = p.settingsURL()
			}
			// 请求有效时入队，再在执行前使其失效。
			reply := host.enqueue("large", func() error {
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
			allowed := scenario == "private" || scenario == "windows-private" || scenario == "dev-private"
			if allowed != (result.err == nil) || allowed != (events == 1) {
				t.Fatalf("permission result: %+v, events=%d", result, events)
			}
			choice, err := store.DesktopTypography()
			if err != nil || (choice.TextSize == "large") != allowed {
				t.Fatalf("permission changed storage: %+v, %v", choice, err)
			}
		})
	}
	for _, bridge := range []*desktopSettings{{}, {panel: &panel{}}} {
		if _, err := bridge.Typography(t.Context()); err == nil {
			t.Fatal("read bridge allowed without a settings page")
		}
		if _, err := bridge.SetTypography(t.Context(), "large"); err == nil {
			t.Fatal("write bridge allowed without a settings page")
		}
	}
}

// 测试钩子只包围真实 Store 保存，不复制持久化逻辑。
type typographySaveHook struct {
	*workspace.Store
	before func()
	after  func()
}

func (s typographySaveHook) SaveDesktopTypography(choice workspace.DesktopTypography) error {
	if s.before != nil {
		s.before()
	}
	err := s.Store.SaveDesktopTypography(choice)
	if s.after != nil {
		s.after()
	}
	return err
}

func TestDesktopTypographyInFlightWriteCannotOvertakeOrDependOnWriter(t *testing.T) {
	t.Parallel()
	store := typographyStore(t)
	entered, resume := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var once sync.Once
	wrapped := typographySaveHook{Store: store, before: func() { once.Do(func() { close(entered); <-resume }) }, after: cancel}
	dispatched := make(chan func(), 1)
	var events []desktopTypographySnapshot
	host, err := newDesktopTypographyHost(wrapped, func(fn func()) { dispatched <- fn }, func(snapshot desktopTypographySnapshot) { events = append(events, snapshot) })
	if err != nil {
		t.Fatal(err)
	}
	first := host.enqueue("large", func() error { return ctx.Err() })
	done := make(chan struct{})
	go func() { defer close(done); (<-dispatched)() }()
	<-entered
	second := host.enqueue("small", func() error { return nil })
	third := host.enqueue("normal", func() error { return nil })
	close(resume)
	<-done
	if result := <-third; result.err != nil || result.snapshot != (desktopTypographySnapshot{"normal", 4}) {
		t.Fatal("newer write did not win", result)
	}
	if result := <-second; result.err != nil || result.snapshot != (desktopTypographySnapshot{"small", 3}) {
		t.Fatal("second write was reordered", result)
	}
	if result := <-first; result.err != nil || result.snapshot != (desktopTypographySnapshot{"large", 2}) || ctx.Err() == nil {
		t.Fatal("accepted write depended on the writer surviving", result)
	}
	if !reflect.DeepEqual(events, []desktopTypographySnapshot{{"large", 2}, {"small", 3}, {"normal", 4}}) {
		t.Fatal("publication did not follow commit order", events)
	}
}

func TestDesktopTypographyFailedSaveDoesNotBroadcastOrAdvance(t *testing.T) {
	t.Parallel()
	store := typographyStore(t)
	if err := store.SaveDesktopTypography(workspace.DesktopTypography{TextSize: "large"}); err != nil {
		t.Fatal(err)
	}
	var drain func()
	events := 0
	host, err := newDesktopTypographyHost(store, func(fn func()) { drain = fn }, func(desktopTypographySnapshot) { events++ })
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reply := host.enqueue("small", func() error { return nil })
	drain()
	if result := <-reply; result.err == nil || result.snapshot != (desktopTypographySnapshot{"large", 1}) || events != 0 || host.Snapshot() != result.snapshot {
		t.Fatal("failed save changed host state", result, events)
	}
	reopened, err := workspace.OpenStore(store.Root())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got, err := reopened.DesktopTypography(); err != nil || got.TextSize != "large" {
		t.Fatalf("failed write changed disk state: %+v, %v", got, err)
	}
	if _, err := newDesktopTypographyHost(store, func(func()) {}, func(desktopTypographySnapshot) {}); err == nil {
		t.Fatal("initial storage failure was hidden")
	}
	host.store = reopened
	reply = host.enqueue("normal", func() error { return nil })
	drain()
	if result := <-reply; result.err != nil || result.snapshot != (desktopTypographySnapshot{"normal", 2}) || events != 1 {
		t.Fatal("host did not recover after failed save", result, events)
	}
}

type typographyTestPage struct {
	address  string
	navigate func(string)
	finish   func()
	received []desktopTypographySnapshot
}

func (p *typographyTestPage) OnDidNavigate(fn func(string)) func() { p.navigate = fn; return func() {} }
func (p *typographyTestPage) OnDidFinishLoad(fn func()) func()     { p.finish = fn; return func() {} }

func TestDesktopTypographyReplaysNewReloadedAndRestoredManagedViews(t *testing.T) {
	t.Parallel()
	store := typographyStore(t)
	if err := store.SaveDesktopTypography(workspace.DesktopTypography{TextSize: "large"}); err != nil {
		t.Fatal(err)
	}
	base := "https://host.example.test/relay/server"
	entries := []string{"", "/", "/wiki.html", "/kanban.html", "/meetings.html", "/remote-desktop.html", settingsPageURL, "http://mygo.localhost/desktop.html", serverDialogURL, "http://mygo.localhost/servers.html", screenshotPageURL}
	var pages []*typographyTestPage
	var refresh []func()
	host, err := newDesktopTypographyHost(store, func(fn func()) { fn() }, func(desktopTypographySnapshot) {
		for _, fn := range refresh {
			fn()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		page := &typographyTestPage{address: base + entry}
		allowed := func(current string) bool { return desktopTypographyDocumentAllowed(base, current) }
		if entry == settingsPageURL || entry == "http://mygo.localhost/desktop.html" {
			page.address, allowed = entry, settingsDocumentAllowed
		} else if entry == serverDialogURL || entry == "http://mygo.localhost/servers.html" {
			page.address = entry
			allowed = (&panel{}).serverDialogDocumentAllowed
		} else if entry == screenshotPageURL {
			page.address = entry
			caller := &mygo.Page{}
			p := &panel{screenshotEditor: &screenshotEditorSession{ctx: t.Context(), pages: map[*mygo.Page]*screenshotExport{caller: {}}}}
			allowed = func(current string) bool { return p.desktopTypographyPageAllowed(caller, current) }
		}
		update := func() {
			deliverDesktopTypography(host.Snapshot(), page.address, allowed, func(snapshot desktopTypographySnapshot) { page.received = append(page.received, snapshot) })
		}
		watchDesktopTypographyPage(page, update)
		pages, refresh = append(pages, page), append(refresh, update)
		page.navigate(page.address)
		page.finish()
		if !reflect.DeepEqual(page.received, []desktopTypographySnapshot{{"large", 1}, {"large", 1}}) {
			t.Fatal("new view missed initial snapshot", entry, page.received)
		}
	}
	if result := <-host.enqueue("small", func() error { return nil }); result.err != nil {
		t.Fatal(result.err)
	}
	for i, page := range pages {
		if got := page.received[len(page.received)-1]; got != (desktopTypographySnapshot{"small", 2}) {
			t.Fatal("managed view missed live change", entries[i], got)
		}
		page.received = nil // 新渲染页面没有旧快照。
		page.navigate(page.address)
		page.finish()
		refresh[i]() // 恢复、显示和聚焦时回放当前宿主值，不触发写入。
		if !reflect.DeepEqual(page.received, []desktopTypographySnapshot{{"small", 2}, {"small", 2}, {"small", 2}}) {
			t.Fatal("reload/restore waited for another toggle", entries[i], page.received)
		}
	}
	for _, address := range []string{"https://external.example.test/", base + "/preview.html", base + "/api/files/download", "https://host.example.test/relay/other/wiki.html", base + "/%77iki.html", "about:blank", "file:///wiki.html", "https://user@host.example.test/relay/server/", "https://host.example.test/relay/server-extra/"} {
		calls := 0
		if deliverDesktopTypography(host.Snapshot(), address, func(current string) bool { return desktopTypographyDocumentAllowed(base, current) }, func(desktopTypographySnapshot) { calls++ }) || calls != 0 {
			t.Fatal("external/unmanaged document received a snapshot", address)
		}
	}
	if (&panel{}).desktopTypographyPageAllowed(&mygo.Page{}, base+"/") {
		t.Fatal("unregistered page was treated as managed")
	}
}

func TestDesktopTypographyScreenshotSnapshotKeepsExactPageAndEditorLifetime(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	caller := &mygo.Page{}
	p := &panel{screenshotEditor: &screenshotEditorSession{ctx: ctx, token: "unchanged-token", pages: map[*mygo.Page]*screenshotExport{caller: {}}}}
	if !p.desktopTypographyPageAllowed(caller, screenshotPageURL) {
		t.Fatal("active screenshot page missed the snapshot")
	}
	for _, address := range []string{screenshotPageURL + "?token=unchanged-token", "mygo://localhost/screenshot.html", "https://example.test/screenshot.html", "about:blank"} {
		if p.desktopTypographyPageAllowed(caller, address) {
			t.Fatal("snapshot widened screenshot document permission", address)
		}
	}
	if p.desktopTypographyPageAllowed(&mygo.Page{}, screenshotPageURL) {
		t.Fatal("snapshot widened screenshot ownership")
	}
	cancel()
	if p.desktopTypographyPageAllowed(caller, screenshotPageURL) || p.screenshotEditor.token != "unchanged-token" {
		t.Fatal("snapshot survived editor shutdown or changed its token")
	}
}

func TestDesktopTypographyPreloadReadOnlySequencedDOMProtocol(t *testing.T) {
	t.Parallel()
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Fatal("Bun is required for the desktop preload protocol test")
	}
	preload, err := json.Marshal(map[string]string{"full": desktopWindowPreload, "screenshot": desktopScreenshotPreload})
	if err != nil {
		t.Fatal(err)
	}
	script := `const preloads = ` + string(preload) + `;
const results = [];
for (const platform of ["darwin", "win32", "linux"]) {
  const page = (preload = preloads.full) => {
    const listeners = new Map(); const events = [];
    const window = {mygo: {platform, on: (name, fn) => listeners.set(name, fn)}, dispatchEvent: event => events.push(event)};
    const document = {documentElement: {dataset: {}, style: {setProperty() {}}}, addEventListener() {}};
    new Function("window", "document", preload)(window, document);
    return {window, events, emit: value => listeners.get("spool:typography-changed")(value), listeners};
  };
  const first = page();
  if (first.window.spoolDesktopTypography !== undefined) throw Error("browser/default replaced the host");
  first.emit({text_size: "large", sequence: 2});
  first.emit({text_size: "small", sequence: 1});
  first.emit({text_size: "large", sequence: 2});
  for (const value of [null, {}, {text_size: "future", sequence: 3}, {text_size: "small", sequence: 0}, {text_size: "small", sequence: 3.5}]) first.emit(value);
  try { first.window.spoolDesktopTypography = {text_size: "small", sequence: 100}; } catch {}
  try { first.window.spoolDesktopTypography.text_size = "small"; } catch {}
  if (first.window.spoolDesktopTypography.text_size !== "large" || first.window.spoolDesktopTypography.sequence !== 2) throw Error("snapshot writable or stale");
  first.emit({text_size: "small", sequence: 3});
  const changed = first.events.filter(e => e.type === "spool:typography-changed");
  if (changed.length !== 2 || changed[1].detail !== first.window.spoolDesktopTypography || !Object.isFrozen(changed[1].detail)) throw Error("wrong DOM protocol");
  const reloaded = page();
  reloaded.emit(first.window.spoolDesktopTypography);
  if (reloaded.window.spoolDesktopTypography.sequence !== 3 || reloaded.events.length !== 1) throw Error("reloaded subscriber missed replay");
  if (platform === "win32") {
    first.listeners.get("spool:appearance")("dark");
    first.listeners.get("spool:appearance")({theme: "light"});
    if (first.window.spoolDesktopTheme !== "dark") throw Error("appearance string protocol changed");
  }
  const screenshot = page(preloads.screenshot + "Object.defineProperty(window, 'spoolScreenshot', {value: {token: 'synthetic-token'}});");
  if (screenshot.window.spoolDesktop !== true || "spoolServerNavigationAck" in screenshot.window) throw Error("screenshot presentation widened navigation");
  screenshot.emit({text_size: "large", sequence: 4});
  if (screenshot.window.spoolDesktopTypography.sequence !== 4 || screenshot.window.spoolScreenshot.token !== "synthetic-token" || screenshot.events.length !== 1) throw Error("screenshot missed snapshot or changed token");
  results.push(platform);
}
console.log(JSON.stringify(results));`
	output, err := exec.CommandContext(t.Context(), bun, "-e", script).CombinedOutput()
	if err != nil {
		t.Fatalf("desktop preload behavior: %v\n%s", err, output)
	}
	var platforms []string
	if err := json.Unmarshal(output, &platforms); err != nil || !reflect.DeepEqual(platforms, []string{"darwin", "win32", "linux"}) {
		t.Fatalf("platform protocol results: %s, %v", output, err)
	}
}
