package workspace

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDesktopTypographyDefaultsAndToleratesStoredDamage(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	if got, err := s.DesktopTypography(); err != nil || got != DefaultDesktopTypography() {
		t.Fatalf("missing preference: %+v, %v", got, err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM settings WHERE key=?`, desktopTypographyKey).Scan(&count); err != nil || count != 0 {
		t.Fatalf("reading default wrote a value: count=%d, %v", count, err)
	}
	for _, body := range []string{"", "{", "null", "[]", `{}`, `{"text_size":null}`, `{"text_size":17}`, `{"text_size":"future"}`, `{"text_size":"LARGE"}`, `{"text_size":"large"} {}`} {
		if _, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, desktopTypographyKey, body); err != nil {
			t.Fatal(err)
		}
		if got, err := s.DesktopTypography(); err != nil || got != DefaultDesktopTypography() {
			t.Fatalf("damage %q did not fall back: %+v, %v", body, got, err)
		}
		if err := s.SaveDesktopTypography(DesktopTypography{TextSize: "invalid"}); err == nil {
			t.Fatal("invalid active write accepted")
		}
		var unchanged string
		if err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, desktopTypographyKey).Scan(&unchanged); err != nil || unchanged != body {
			t.Fatalf("read/rejected write repaired stored data %q: %q, %v", body, unchanged, err)
		}
	}
}

func TestDesktopTypographyPersistsOnlyChoiceAndIsIndependent(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	user := testUser(t, s, "typography-user")
	for _, mode := range []string{"small", "normal", "large"} {
		choice := DesktopTypography{TextSize: mode}
		if err := s.SaveDesktopTypography(choice); err != nil {
			t.Fatal(err)
		}
		var body string
		if err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, desktopTypographyKey).Scan(&body); err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal([]byte(body), &fields); err != nil || len(fields) != 1 || fields["text_size"] != mode {
			t.Fatalf("stored more than the choice: %s, %v", body, err)
		}
		for _, invalid := range []string{"", "future", "Large", " large ", "NORMAL"} {
			if err := s.SaveDesktopTypography(DesktopTypography{TextSize: invalid}); err == nil {
				t.Fatalf("accepted %q", invalid)
			}
		}
		// 旧版整份偏好写入不能清除独立字号键。
		for _, id := range []string{"", user.ID} {
			if err := s.SaveUIPreferences(id, UIPreferences{Theme: "dark", Language: "ja"}); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.UpdateDesktopUIPreferences(func(p *UIPreferences) error { p.Theme = "light"; return nil }); err != nil {
			t.Fatal(err)
		}
		if got, err := s.DesktopTypography(); err != nil || got != choice {
			t.Fatalf("legacy/rejected write changed choice: %+v, %v", got, err)
		}
	}
	other, err := OpenStore(s.Root())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if got, err := other.DesktopTypography(); err != nil || got.TextSize != "large" {
		t.Fatalf("choice did not survive reopening: %+v, %v", got, err)
	}
	a := NewApp(s, &fakeRunner{}, "", "")
	cookie, csrf := loginRequest(t, a, user.Username)
	if w := apiRequest(a, "POST", "/api/preferences", `{"theme":"light","language":"en","text_size":"small"}`, cookie, csrf); w.Code != 400 {
		t.Fatalf("remote API accepted desktop-only field: %d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/api/preferences", "/api/me"} {
		w := apiRequest(a, "GET", path, "", cookie, csrf)
		if w.Code != 200 || strings.Contains(w.Body.String(), `"text_size":`) || strings.Contains(w.Body.String(), `"typography":`) {
			t.Fatalf("local typography leaked through %s: %d %s", path, w.Code, w.Body.String())
		}
	}
}

func TestDesktopTypographyStorageFailurePreservesChoice(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	choice := DesktopTypography{TextSize: "large"}
	if err := s.SaveDesktopTypography(choice); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER reject_typography_update BEFORE UPDATE ON settings WHEN OLD.key='ui:desktop:typography' BEGIN SELECT RAISE(FAIL, 'test typography write failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveDesktopTypography(DesktopTypography{TextSize: "small"}); err == nil {
		t.Fatal("failed SQLite save returned success")
	}
	if got, err := s.DesktopTypography(); err != nil || got != choice {
		t.Fatalf("failed SQLite save changed the choice: %+v, %v", got, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DesktopTypography(); err == nil {
		t.Fatal("database read error was treated as corrupt preference data")
	}
}
