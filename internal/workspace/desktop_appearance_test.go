package workspace

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"modernc.org/sqlite"
)

func appearanceBody(t *testing.T, s *Store) string {
	t.Helper()
	var body string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, desktopAppearanceKey).Scan(&body); err != nil {
		t.Fatal(err)
	}
	return body
}

func putAppearanceBody(t *testing.T, s *Store, body string) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, desktopAppearanceKey, body); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopAppearanceDefaultsAndFieldDamage(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	defaults := DefaultAppearancePreferences()
	if got, readOnly, err := s.DesktopAppearance(); err != nil || readOnly || !reflect.DeepEqual(got, defaults) {
		t.Fatalf("missing preferences: %+v, %v, %v", got, readOnly, err)
	}
	if _, err := s.UpdateDesktopAppearance("reading", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResetDesktopAppearance("palette"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM settings WHERE key=?`, desktopAppearanceKey).Scan(&count); err != nil || count != 0 {
		t.Fatalf("default read/no-op wrote storage: %d, %v", count, err)
	}
	for _, body := range []string{"", "{", "null", "[]", `{}`, `{"reading":null}`, `{"layout":[]}`, `{"code":{"code_size":"future","code_theme":false}}`, `{"version":1} {}`} {
		putAppearanceBody(t, s, body)
		if got, readOnly, err := s.DesktopAppearance(); err != nil || readOnly || !reflect.DeepEqual(got, defaults) {
			t.Fatalf("damage %q: %+v, %v, %v", body, got, readOnly, err)
		}
		if got := appearanceBody(t, s); got != body {
			t.Fatalf("read repaired %q: %q", body, got)
		}
	}
	body := `{"version":1,"palette":{"theme_style":"forest","custom_colors":{"base":"future","light":{"accent":"#aabbcc","background":"url(x)","text":"#010203","border":null},"dark":{"muted":"#aBcDeF"}}},"reading":{"reading_font":"serif","reading_spacing":3,"reading_width":"wide","unknown":"x"},"code":{"code_size":"larger","code_theme":"theme"},"layout":{"density":"compact","bubble_style":"future","corner_style":"rounded"},"accessibility":{"contrast":"more","motion":null,"transparency":"reduce"},"derived":"ignored"}`
	putAppearanceBody(t, s, body)
	want := defaults
	want.Palette = AppearancePalette{ThemeStyle: "forest", CustomColors: &AppearanceCustomColors{Base: "spool", Light: &AppearanceColorOverrides{Accent: "#AABBCC", Text: "#010203"}, Dark: &AppearanceColorOverrides{Muted: "#ABCDEF"}}}
	want.Reading = AppearanceReading{"serif", "normal", "wide"}
	want.Code = AppearanceCode{"larger", "theme"}
	want.Layout = AppearanceLayout{"compact", "auto", "rounded"}
	want.Accessibility = AppearanceAccessibility{"more", "system", "reduce"}
	if got, readOnly, err := s.DesktopAppearance(); err != nil || readOnly || !reflect.DeepEqual(got, want) {
		t.Fatalf("damage was not field-local: %+v, %v, %v", got, readOnly, err)
	}
	if got := appearanceBody(t, s); got != body {
		t.Fatal("read rewrote damaged data", got)
	}
	// 只编辑另一个字段仍保留所有可恢复选择，且不存派生字段。
	got, err := s.UpdateDesktopAppearance("reading", json.RawMessage(`{"reading_spacing":"relaxed"}`))
	want.Reading.ReadingSpacing = "relaxed"
	if err != nil || !reflect.DeepEqual(got, want) || strings.Contains(appearanceBody(t, s), "derived") {
		t.Fatalf("update lost recovered fields: %+v, %v", got, err)
	}
}

func TestDesktopAppearanceStoredColorsAndIDOrder(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	for _, base := range []struct{ raw, expected string }{
		{"", "spool"}, {`"base":"future",`, "spool"}, {`"base":null,`, "spool"}, {`"base":17,`, "spool"}, {`"base":"forest",`, "forest"},
	} {
		colors := `{` + base.raw + `"light":{"accent":"invalid","background":"#aabbcc","text":"#112233"},"dark":{"accent":"#abcdef","border":"invalid"}}`
		for _, palette := range []string{
			`{"theme_style":"custom","active_theme_id":"saved-theme","custom_colors":` + colors + `}`,
			`{"custom_colors":` + colors + `,"active_theme_id":"saved-theme","theme_style":"custom"}`,
		} {
			body := `{"version":1,"palette":` + palette + `}`
			putAppearanceBody(t, s, body)
			got, readOnly, err := s.DesktopAppearance()
			want := DefaultAppearancePreferences()
			want.Palette = AppearancePalette{ThemeStyle: "custom", ActiveThemeID: "saved-theme", CustomColors: &AppearanceCustomColors{
				Base: base.expected, Light: &AppearanceColorOverrides{Background: "#AABBCC", Text: "#112233"},
				Dark: &AppearanceColorOverrides{Accent: "#ABCDEF"},
			}}
			if err != nil || readOnly || !reflect.DeepEqual(got, want) {
				t.Fatalf("stored colors/ID order or field-local recovery: %s => %+v, %v, %v", body, got, readOnly, err)
			}
			if appearanceBody(t, s) != body {
				t.Fatal("recovering stored colors repaired original data")
			}
		}
	}
}

func TestDesktopAppearanceFutureVersionIsNeverOverwritten(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	for _, body := range []string{`{"version":2,"reading":{"reading_font":"serif"},"future":{"data":true}}`, `{"version":99,"palette":{"theme_style":"forest"}}`, `{"version":1e100}`, `{"version":1e999}`, `{"version":1.5}`, `{"version":0}`, `{"version":-1}`, `{"version":"1"}`, `{"version":"future"}`, `{"version":null}`, `{"version":false}`, `{"version":{}}`, `{"version":[]}`} {
		putAppearanceBody(t, s, body)
		if got, readOnly, err := s.DesktopAppearance(); err != nil || !readOnly || !reflect.DeepEqual(got, DefaultAppearancePreferences()) {
			t.Fatalf("future snapshot: %+v, %v, %v", got, readOnly, err)
		}
		for group := range appearanceGroups {
			if _, err := s.UpdateDesktopAppearance(group, json.RawMessage(`{}`)); !errors.Is(err, ErrDesktopAppearanceReadOnly) {
				t.Fatal("future update was not rejected", group, err)
			}
			if _, err := s.ResetDesktopAppearance(group); !errors.Is(err, ErrDesktopAppearanceReadOnly) {
				t.Fatal("future reset was not rejected", group, err)
			}
		}
		if got := appearanceBody(t, s); got != body {
			t.Fatal("future version was overwritten", got)
		}
	}
}

func TestDesktopAppearanceVersionAndThemeIDContract(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	for _, version := range []string{"", `"version":1,`, `"version":1.0,`, `"version":1e0,`} {
		body := `{` + version + `"reading":{"reading_font":"serif"}}`
		putAppearanceBody(t, s, body)
		got, readOnly, err := s.DesktopAppearance()
		if err != nil || readOnly || got.Version != 1 || got.Reading.ReadingFont != "serif" || appearanceBody(t, s) != body {
			t.Fatal("compatible numeric or missing version", body, got, readOnly, err)
		}
	}
	for _, id := range []string{"theme-1", "\uFEFFtheme-1\uFEFF", " \uFEFF 林 \uFEFF ", "a\uFEFFb", strings.Repeat("a", 128), strings.Repeat("林", 128), strings.Repeat("\U00020000", 128)} {
		patch, _ := json.Marshal(map[string]string{"active_theme_id": id})
		got, err := s.UpdateDesktopAppearance("palette", patch)
		if err != nil || got.Palette.ActiveThemeID != id {
			t.Fatal("valid Unicode ID rejected", got, err)
		}
		reloaded, readOnly, err := s.DesktopAppearance()
		if err != nil || readOnly || reloaded.Palette.ActiveThemeID != id {
			t.Fatal("valid ID content changed after persistence", reloaded, readOnly, err)
		}
	}
	for _, id := range []string{"", "\uFEFF", " \uFEFF \uFEFF ", "\uFEFF\u00A0 \uFEFF", " \t", "a\nb", "a\u0085b", strings.Repeat("a", 129), strings.Repeat("\U00020000", 129)} {
		before := appearanceBody(t, s)
		patch, _ := json.Marshal(map[string]string{"active_theme_id": id})
		if _, err := s.UpdateDesktopAppearance("palette", patch); err == nil || appearanceBody(t, s) != before {
			t.Fatal("invalid ID accepted or wrote storage", err)
		}
		stored := DefaultAppearancePreferences()
		stored.Palette = AppearancePalette{ThemeStyle: "custom", ActiveThemeID: id, CustomColors: &AppearanceCustomColors{Base: "forest", Dark: &AppearanceColorOverrides{Accent: "#AABBCC"}}}
		raw, _ := json.Marshal(stored)
		putAppearanceBody(t, s, string(raw))
		got, readOnly, err := s.DesktopAppearance()
		stored.Palette.ActiveThemeID = ""
		if err != nil || readOnly || !reflect.DeepEqual(got, stored) || appearanceBody(t, s) != string(raw) {
			t.Fatal("damaged ID changed colors or rewrote storage", got, readOnly, err)
		}
	}
}

func TestDesktopAppearanceStrictPatchAndPaletteClearing(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	initial, err := s.UpdateDesktopAppearance("palette", json.RawMessage(`{"theme_style":"custom","custom_colors":{"base":"forest","light":{"accent":"#aabbcc"},"dark":{"background":"#112233"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if initial.Palette.CustomColors.Light.Accent != "#AABBCC" {
		t.Fatal("color was not canonicalized", initial)
	}
	invalid := []struct{ group, patch string }{
		{"unknown", `{}`}, {"reading", `null`}, {"reading", `[]`}, {"reading", `"{}"`}, {"reading", `{`}, {"reading", `{} {}`},
		{"reading", `{"theme":"dark"}`}, {"reading", `{"reading_font":null}`}, {"reading", `{"reading_font":false}`},
		{"reading", `{"reading_font":"future"}`}, {"reading", `{"reading_font":"system","reading_font":"serif"}`},
		{"reading", `{"reading_spacing":"large"}`}, {"reading", `{"reading_width":"relaxed"}`},
		{"code", `{"code_size":"large"}`}, {"code", `{"code_theme":"system"}`},
		{"layout", `{"density":"relaxed"}`}, {"layout", `{"bubble_style":"custom"}`}, {"layout", `{"corner_style":"small"}`},
		{"accessibility", `{"contrast":"normal"}`}, {"accessibility", `{"motion":"more"}`}, {"accessibility", `{"transparency":null}`},
		{"palette", `{"theme_style":null}`}, {"palette", `{"theme_style":"future"}`}, {"palette", `{"active_theme_id":17}`},
		{"palette", `{"active_theme_id":""}`}, {"palette", `{"active_theme_id":"a\nb"}`},
		{"palette", `{"custom_colors":{}}`}, {"palette", `{"custom_colors":{"light":{"accent":"#112233"}}}`},
		{"palette", `{"custom_colors":{"base":"custom"}}`}, {"palette", `{"custom_colors":{"base":null}}`},
		{"palette", `{"custom_colors":{"light":null}}`}, {"palette", `{"custom_colors":{"light":{"accent":null}}}`},
		{"palette", `{"custom_colors":{"light":{"accent":"#ABC"}}}`}, {"palette", `{"custom_colors":{"light":{"accent":"#11223344"}}}`},
		{"palette", `{"custom_colors":{"dark":{"accent":"red"}}}`}, {"palette", `{"custom_colors":{"dark":{"accent":"#GGGGGG"}}}`},
		{"palette", `{"custom_colors":{"light":{"url":"https://example.test/"}}}`}, {"palette", `{"custom_colors":{"script":"x"}}`},
		{"palette", `{"custom_colors":{"light":{"text":"#010203","text":"#112233"}}}`},
		{"palette", `{"custom_colors":null,"active_theme_id":"theme-1"}`}, {"palette", `{"custom_colors":{},"active_theme_id":"theme-1"}`},
		{"palette", `{"sequence":4}`}, {"palette", `{"version":2}`},
	}
	body := appearanceBody(t, s)
	for _, item := range invalid {
		if _, err := s.UpdateDesktopAppearance(item.group, json.RawMessage(item.patch)); err == nil {
			t.Fatalf("accepted invalid %s %s", item.group, item.patch)
		}
		if got := appearanceBody(t, s); got != body {
			t.Fatalf("rejected patch wrote storage: %s %s", item.group, item.patch)
		}
	}
	if _, err := s.ResetDesktopAppearance("all"); err == nil || appearanceBody(t, s) != body {
		t.Fatal("unknown reset accepted or wrote storage", err)
	}
	if _, err := s.UpdateDesktopAppearance("palette", json.RawMessage(`{"active_theme_id":"theme-1"}`)); err != nil {
		t.Fatal(err)
	}
	got, err := s.UpdateDesktopAppearance("palette", json.RawMessage(`{"theme_style":"paper"}`))
	if err != nil || !reflect.DeepEqual(got.Palette.CustomColors, initial.Palette.CustomColors) || got.Palette.ActiveThemeID != "theme-1" {
		t.Fatalf("builtin switch lost custom state: %+v, %v", got, err)
	}
	got, err = s.UpdateDesktopAppearance("palette", json.RawMessage(`{"custom_colors":{"base":"forest","light":{"accent":"#aabbcc","background":"#ffffff"},"dark":{"background":"#112233"}}}`))
	if err != nil || got.Palette.ActiveThemeID != "" || got.Palette.CustomColors.Light.Accent != "#AABBCC" || got.Palette.CustomColors.Dark.Background != "#112233" || got.Palette.CustomColors.Base != "forest" {
		t.Fatalf("custom colors commit lost colors or kept ID: %+v, %v", got, err)
	}
	got, err = s.UpdateDesktopAppearance("palette", json.RawMessage(`{"custom_colors":{"base":"forest","light":{"background":"#ffffff"}}}`))
	if err != nil || got.Palette.CustomColors.Light.Accent != "" || got.Palette.CustomColors.Dark != nil || got.Palette.ThemeStyle != "paper" {
		t.Fatalf("omitted roles/variant did not clear old overrides: %+v, %v", got, err)
	}
	got, err = s.UpdateDesktopAppearance("palette", json.RawMessage(`{"custom_colors":null,"active_theme_id":null}`))
	if err != nil || got.Palette.CustomColors != nil || got.Palette.ActiveThemeID != "" || got.Palette.ThemeStyle != "paper" {
		t.Fatalf("null did not clear only overrides: %+v, %v", got, err)
	}
	if _, err := s.UpdateDesktopAppearance("palette", json.RawMessage(`{"active_theme_id":"theme-2"}`)); err != nil {
		t.Fatal(err)
	}
	got, err = s.UpdateDesktopAppearance("palette", json.RawMessage(`{"active_theme_id":null}`))
	if err != nil || got.Palette.ActiveThemeID != "" {
		t.Fatalf("ID clear: %+v, %v", got, err)
	}
	if _, err := s.UpdateDesktopAppearance("palette", json.RawMessage(`{"active_theme_id":"theme-3"}`)); err != nil {
		t.Fatal(err)
	}
	got, err = s.UpdateDesktopAppearance("palette", json.RawMessage(`{"custom_colors":{"base":"paper"},"active_theme_id":null}`))
	wantColors := &AppearanceCustomColors{Base: "paper"}
	if err != nil || got.Palette.ActiveThemeID != "" || !reflect.DeepEqual(got.Palette.CustomColors, wantColors) || got.Palette.ThemeStyle != "paper" {
		t.Fatalf("explicit ID clear conflicted with custom colors: %+v, %v", got, err)
	}
}

func TestDesktopAppearanceGroupsMergeResetAndIndependentStorage(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	if err := s.SaveDesktopTypography(DesktopTypography{TextSize: "large"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveUIPreferences("", UIPreferences{Theme: "dark", Language: "ja"}); err != nil {
		t.Fatal(err)
	}
	patches := map[string]string{
		"palette": `{"theme_style":"mist"}`, "reading": `{"reading_font":"serif","reading_spacing":"relaxed","reading_width":"narrow"}`,
		"code": `{"code_size":"smaller","code_theme":"theme"}`, "layout": `{"density":"comfortable","bubble_style":"tinted","corner_style":"subtle"}`,
		"accessibility": `{"contrast":"more","motion":"reduce","transparency":"reduce"}`,
	}
	for group, patch := range patches {
		if _, err := s.UpdateDesktopAppearance(group, json.RawMessage(patch)); err != nil {
			t.Fatal(group, err)
		}
	}
	// 两个调用方并发编辑同组，锁内重读保留互不重叠的字段。
	var wg sync.WaitGroup
	for _, patch := range []string{`{"reading_font":"system"}`, `{"reading_width":"wide"}`} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.UpdateDesktopAppearance("reading", json.RawMessage(patch)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	before, _, err := s.DesktopAppearance()
	if err != nil || before.Reading != (AppearanceReading{"system", "relaxed", "wide"}) {
		t.Fatalf("same-group merge: %+v, %v", before, err)
	}
	other, err := OpenStore(s.Root())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if got, readOnly, err := other.DesktopAppearance(); err != nil || readOnly || !reflect.DeepEqual(got, before) {
		t.Fatalf("reopened storage: %+v, %v, %v", got, readOnly, err)
	}
	if _, err := other.UpdateDesktopAppearance("reading", json.RawMessage(`{"reading_font":"serif"}`)); err != nil {
		t.Fatal(err)
	}
	got, err := s.UpdateDesktopAppearance("reading", json.RawMessage(`{"reading_width":"normal"}`))
	if err != nil || got.Reading != (AppearanceReading{"serif", "relaxed", "normal"}) {
		t.Fatalf("re-read lost another handle's edit: %+v, %v", got, err)
	}
	body := appearanceBody(t, s)
	if _, err := s.db.Exec(`CREATE TRIGGER reject_appearance_noop BEFORE UPDATE ON settings WHEN OLD.key='ui:desktop:appearance' BEGIN SELECT RAISE(FAIL, 'unexpected no-op write'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateDesktopAppearance("reading", json.RawMessage(`{"reading_font":"serif"}`)); err != nil || appearanceBody(t, s) != body {
		t.Fatal("duplicate patch wrote storage", err)
	}
	if _, err := s.db.Exec(`DROP TRIGGER reject_appearance_noop`); err != nil {
		t.Fatal(err)
	}
	for group := range patches {
		previous, _, _ := s.DesktopAppearance()
		got, err := s.ResetDesktopAppearance(group)
		if err != nil {
			t.Fatal(err)
		}
		prevRaw, _ := json.Marshal(previous)
		wantFields, _ := appearanceObject(prevRaw)
		defaults, _ := json.Marshal(DefaultAppearancePreferences())
		defaultFields, _ := appearanceObject(defaults)
		wantFields[group] = defaultFields[group]
		wantRaw, _ := json.Marshal(wantFields)
		var want AppearancePreferences
		_ = json.Unmarshal(wantRaw, &want)
		if !reflect.DeepEqual(got, want) {
			t.Fatal("reset changed other groups", group, got, want)
		}
	}
	if got, err := s.DesktopTypography(); err != nil || got.TextSize != "large" {
		t.Fatal("appearance changed typography", got, err)
	}
	if got, err := s.UIPreferences(""); err != nil || got.Theme != "dark" || got.Language != "ja" {
		t.Fatal("appearance changed theme/language", got, err)
	}
	if _, err := s.UpdateDesktopAppearance("layout", json.RawMessage(`{"density":"compact"}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveDesktopTypography(DesktopTypography{TextSize: "small"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveUIPreferences("", UIPreferences{Theme: "light", Language: "en"}); err != nil {
		t.Fatal(err)
	}
	if got, _, err := s.DesktopAppearance(); err != nil || got.Layout.Density != "compact" {
		t.Fatal("legacy writes changed appearance", got, err)
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(appearanceBody(t, s)), &fields); err != nil || len(fields) != 6 || fields["version"] != float64(1) {
		t.Fatal("storage contract contains non-preference values", fields, err)
	}
	user := testUser(t, s, "appearance-user")
	a := NewApp(s, &fakeRunner{}, "", "")
	cookie, csrf := loginRequest(t, a, user.Username)
	if w := apiRequest(a, "POST", "/api/preferences", `{"theme":"light","language":"en","palette":{"theme_style":"paper"}}`, cookie, csrf); w.Code != 400 {
		t.Fatal("remote API accepted local appearance", w.Code, w.Body.String())
	}
	for _, path := range []string{"/api/preferences", "/api/me"} {
		w := apiRequest(a, "GET", path, "", cookie, csrf)
		if w.Code != 200 || strings.Contains(w.Body.String(), `"palette":`) || strings.Contains(w.Body.String(), `"appearance":`) {
			t.Fatal("appearance leaked through remote API", path, w.Code, w.Body.String())
		}
	}
}

// 在 Store 已读取快照、首次外观写入即将交给 SQLite 时暂停。
// 所有 SQL 仍在真实共享数据库上执行；包装器使用 database/sql
// 正常的预处理语句回退路径。
type appearanceWriteBarrierDriver struct {
	driver.Driver
	entered chan struct{}
	resume  chan struct{}
	once    sync.Once
}

func (d *appearanceWriteBarrierDriver) Open(name string) (driver.Conn, error) {
	conn, err := d.Driver.Open(name)
	if err != nil {
		return nil, err
	}
	return &appearanceWriteBarrierConn{Conn: conn, barrier: d}, nil
}

type appearanceWriteBarrierConn struct {
	driver.Conn
	barrier *appearanceWriteBarrierDriver
}

func (c *appearanceWriteBarrierConn) Prepare(query string) (driver.Stmt, error) {
	stmt, err := c.Conn.Prepare(query)
	if err != nil {
		return nil, err
	}
	query = strings.ToUpper(strings.TrimSpace(query))
	write := strings.Contains(query, "SETTINGS") && (strings.HasPrefix(query, "INSERT") || strings.HasPrefix(query, "UPDATE"))
	return &appearanceWriteBarrierStmt{Stmt: stmt, barrier: c.barrier, write: write}, nil
}

type appearanceWriteBarrierStmt struct {
	driver.Stmt
	barrier *appearanceWriteBarrierDriver
	write   bool
}

func (s *appearanceWriteBarrierStmt) Exec(args []driver.Value) (driver.Result, error) {
	if s.write {
		for _, arg := range args {
			if key, ok := arg.(string); ok && key == desktopAppearanceKey {
				s.barrier.once.Do(func() {
					close(s.barrier.entered)
					<-s.barrier.resume
				})
				break
			}
		}
	}
	return s.Stmt.Exec(args)
}

func pauseDesktopAppearanceWrite(t *testing.T, store *Store) (<-chan struct{}, func()) {
	t.Helper()
	barrier := &appearanceWriteBarrierDriver{Driver: &sqlite.Driver{}, entered: make(chan struct{}), resume: make(chan struct{})}
	resume := sync.OnceFunc(func() { close(barrier.resume) })
	t.Cleanup(resume)
	name := fmt.Sprintf("desktop-appearance-%p", barrier)
	sql.Register(name, barrier)
	db, err := sql.Open(name, store.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	// 保持 OpenStore 的连接设置；数据库已启用 WAL。
	if _, err := db.Exec(`PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000; PRAGMA synchronous=FULL`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := store.db.Close(); err != nil {
		db.Close()
		t.Fatal(err)
	}
	store.db = db
	return barrier.entered, resume
}

func TestDesktopAppearanceConcurrentStoresMerge(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"missing", "stored", "reset", "same-group", "future-version"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			stores := make([]*Store, 2)
			for i := range stores {
				var err error
				stores[i], err = OpenStore(root)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { stores[i].Close() })
			}
			want := DefaultAppearancePreferences()
			if scenario != "missing" {
				// 加入可恢复的损坏字段与非规范 JSON，确保比较使用
				// 原始存储内容，而不是规范化后的快照。
				putAppearanceBody(t, stores[0], `{ "version": 1, "layout": {"density":"compact","corner_style":null}, "reading":{"reading_font":"serif"} }`)
				want.Layout.Density = "compact"
				want.Reading.ReadingFont = "serif"
			}
			group, patch := "palette", `{"theme_style":"mist"}`
			otherGroup, otherPatch := "reading", `{"reading_width":"wide"}`
			switch scenario {
			case "reset":
				group = "reading"
				otherGroup, otherPatch = "palette", patch
				want.Reading = DefaultAppearancePreferences().Reading
				want.Palette.ThemeStyle = "mist"
			case "same-group":
				group, patch = "reading", `{"reading_spacing":"relaxed"}`
				want.Reading.ReadingSpacing = "relaxed"
				want.Reading.ReadingWidth = "wide"
			default:
				want.Palette.ThemeStyle = "mist"
				want.Reading.ReadingWidth = "wide"
			}
			entered, resume := pauseDesktopAppearanceWrite(t, stores[0])
			type result struct {
				preferences AppearancePreferences
				err         error
			}
			results := make(chan result, 1)
			var wg sync.WaitGroup
			wg.Add(1)
			t.Cleanup(func() { resume(); wg.Wait() })
			go func() {
				defer wg.Done()
				var got AppearancePreferences
				var err error
				if scenario == "reset" {
					got, err = stores[0].ResetDesktopAppearance(group)
				} else {
					got, err = stores[0].UpdateDesktopAppearance(group, json.RawMessage(patch))
				}
				results <- result{got, err}
			}()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("first Store did not reach its appearance write")
			}
			// 首个 Store 仍持有旧快照时，让另一个 OpenStore 先提交，
			// 确定性触发插入或更新冲突，不依赖 goroutine 调度
			// 或反复压力测试。
			const futureBody = `{"version":2,"future":{"data":true}}`
			if scenario == "future-version" {
				putAppearanceBody(t, stores[1], futureBody)
			} else if _, err := stores[1].UpdateDesktopAppearance(otherGroup, json.RawMessage(otherPatch)); err != nil {
				t.Fatal(err)
			}
			resume()
			first := <-results
			if scenario == "future-version" {
				if !errors.Is(first.err, ErrDesktopAppearanceReadOnly) || !reflect.DeepEqual(first.preferences, DefaultAppearancePreferences()) {
					t.Fatal("conflicting save ignored the new read-only version", first)
				}
				for _, store := range stores {
					if got, readOnly, err := store.DesktopAppearance(); err != nil || !readOnly || !reflect.DeepEqual(got, DefaultAppearancePreferences()) || appearanceBody(t, store) != futureBody {
						t.Fatalf("conflicting save overwrote future version: %+v, %v, %v", got, readOnly, err)
					}
				}
				return
			}
			if first.err != nil || !reflect.DeepEqual(first.preferences, want) {
				t.Fatalf("conflicting save did not re-read and merge: %+v, %v; want %+v", first.preferences, first.err, want)
			}
			for _, store := range stores {
				if got, readOnly, err := store.DesktopAppearance(); err != nil || readOnly || !reflect.DeepEqual(got, want) {
					t.Fatalf("concurrent save lost another Store's group/field: %+v, %v, %v; want %+v", got, readOnly, err, want)
				}
			}
		})
	}
}

func TestDesktopAppearanceDocumentedEnumsAndNullRules(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	for _, field := range []struct {
		group, key string
		choices    []string
	}{
		{"palette", "theme_style", []string{"spool", "paper", "mist", "forest", "graphite", "custom"}},
		{"reading", "reading_font", []string{"system", "serif"}},
		{"reading", "reading_spacing", []string{"compact", "normal", "relaxed"}},
		{"reading", "reading_width", []string{"narrow", "normal", "wide"}},
		{"code", "code_size", []string{"smaller", "inherit", "larger"}},
		{"code", "code_theme", []string{"auto", "theme", "light", "dark"}},
		{"layout", "density", []string{"compact", "normal", "comfortable"}},
		{"layout", "bubble_style", []string{"auto", "neutral", "tinted"}},
		{"layout", "corner_style", []string{"subtle", "normal", "rounded"}},
		{"accessibility", "contrast", []string{"system", "more"}},
		{"accessibility", "motion", []string{"system", "reduce"}},
		{"accessibility", "transparency", []string{"system", "reduce"}},
	} {
		for _, choice := range field.choices {
			patch, _ := json.Marshal(map[string]string{field.key: choice})
			got, err := s.UpdateDesktopAppearance(field.group, patch)
			if err != nil {
				t.Fatal("documented choice rejected", field, choice, err)
			}
			raw, _ := json.Marshal(got)
			var root map[string]json.RawMessage
			_ = json.Unmarshal(raw, &root)
			var group map[string]json.RawMessage
			_ = json.Unmarshal(root[field.group], &group)
			var observed string
			_ = json.Unmarshal(group[field.key], &observed)
			if observed != choice {
				t.Fatal("documented choice changed", field, choice, observed)
			}
		}
		body := appearanceBody(t, s)
		patch, _ := json.Marshal(map[string]any{field.key: nil})
		if _, err := s.UpdateDesktopAppearance(field.group, patch); err == nil || appearanceBody(t, s) != body {
			t.Fatal("null accepted or wrote storage", field, err)
		}
	}
	for _, base := range []string{"spool", "paper", "mist", "forest", "graphite"} {
		patch, _ := json.Marshal(map[string]any{"custom_colors": map[string]any{"base": base, "light": map[string]string{
			"accent": "#112233", "background": "#223344", "sidebar": "#334455", "elevated": "#445566",
			"input": "#556677", "text": "#667788", "muted": "#778899", "border": "#8899aa",
		}}})
		got, err := s.UpdateDesktopAppearance("palette", patch)
		if err != nil || got.Palette.CustomColors.Base != base || got.Palette.CustomColors.Light.Border != "#8899AA" {
			t.Fatal("documented colors rejected", base, got, err)
		}
	}
}

func TestDesktopAppearanceStorageFailurePreservesChoice(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	before, err := s.UpdateDesktopAppearance("layout", json.RawMessage(`{"density":"compact"}`))
	if err != nil {
		t.Fatal(err)
	}
	body := appearanceBody(t, s)
	if _, err := s.db.Exec(`CREATE TRIGGER reject_appearance_update BEFORE UPDATE ON settings WHEN OLD.key='ui:desktop:appearance' BEGIN SELECT RAISE(FAIL, 'test appearance write failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateDesktopAppearance("layout", json.RawMessage(`{"density":"comfortable"}`)); err == nil {
		t.Fatal("failed save returned success")
	}
	if _, err := s.ResetDesktopAppearance("layout"); err == nil {
		t.Fatal("failed reset returned success")
	}
	if got, _, err := s.DesktopAppearance(); err != nil || !reflect.DeepEqual(got, before) || appearanceBody(t, s) != body {
		t.Fatal("failed write changed storage", got, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.DesktopAppearance(); err == nil {
		t.Fatal("read failure treated as damaged preferences")
	}
}
