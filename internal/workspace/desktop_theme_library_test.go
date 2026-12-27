package workspace

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestDesktopThemeFileStrictParser(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`{"version":1,"name":" 林间😀 ","base":"forest","light":{"accent":"#aabbcc"}}`,
		`{"version":1.0e0,"name":"林间\uD83D\uDE00","base":"forest"}`,
	} {
		theme, err := ParseThemeFile(json.RawMessage(raw))
		if err != nil || theme.Name != "林间😀" || theme.Base != "forest" {
			t.Fatalf("valid theme: %+v %v", theme, err)
		}
	}
	for _, raw := range []string{
		`null`, `[]`, `{}`, `{"version":2,"name":"x","base":"spool"}`,
		`{"version":1.0000000000000000000000001,"name":"x","base":"spool"}`,
		`{"version":1,"name":"x","base":"custom"}`,
		`{"version":1,"name":"x","name":"y","base":"spool"}`,
		`{"version":1,"name":"x","base":"spool","dark":{"accent":"#aabbcc","accent":"#123456"}}`,
		`{"version":1,"name":"x","base":"spool","css":"body{}"}`,
		`{"version":1,"name":"x","base":"spool","light":null}`,
		`{"version":1,"name":"x","base":"spool","light":{"text":"#FFFFFF00"}}`,
		`{"version":1,"name":"x","base":"spool","light":{"url":"#FFFFFF"}}`,
		`{"version":1,"name":"\nx","base":"spool"}`,
		`{"version":1,"name":"\uD800","base":"spool"}`,
		`{"version":1,"name":"\uDC00","base":"spool"}`,
		`{"version":1,"name":"x","base":"spool"} {}`,
		`{"version":1,"name":"` + strings.Repeat("x", 65) + `","base":"spool"}`,
		strings.Repeat(" ", 65536) + `{}`,
	} {
		if _, err := ParseThemeFile(json.RawMessage(raw)); err == nil {
			t.Fatalf("accepted invalid theme %q", raw)
		}
	}
}
func TestDesktopThemeLibraryRecordsRevisionsAndAtomicSelection(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	theme := json.RawMessage(`{"version":1,"name":"same","base":"forest","light":{"accent":"#aabbcc"}}`)
	_, first, err := s.CreateDesktopTheme(theme)
	if err != nil {
		t.Fatal(err)
	}
	themes, second, err := s.CreateDesktopTheme(theme)
	if err != nil || len(themes) != 2 || first.ID == second.ID || first.Revision != 1 {
		t.Fatal("same-name themes were not independent", themes, err)
	}
	themes, renamed, err := s.ChangeDesktopTheme("rename", first.ID, " renamed ", 1)
	if err != nil || renamed.ID != first.ID || renamed.Revision != 2 || renamed.Theme.Name != "renamed" {
		t.Fatal("rename", themes, renamed, err)
	}
	for _, kind := range []string{"rename", "duplicate", "remove"} {
		if _, _, err := s.ChangeDesktopTheme(kind, first.ID, "stale", 1); !errors.Is(err, ErrDesktopThemeConflict) {
			t.Fatal("stale write", kind, err)
		}
	}
	_, duplicate, err := s.ChangeDesktopTheme("duplicate", first.ID, "", 2)
	if err != nil || duplicate.ID == first.ID || duplicate.Revision != 1 || !reflect.DeepEqual(duplicate.Theme, renamed.Theme) {
		t.Fatal("duplicate", duplicate, err)
	}
	if _, err := s.UpdateDesktopAppearance("reading", json.RawMessage(`{"reading_font":"serif"}`)); err != nil {
		t.Fatal(err)
	}
	selected, err := s.ApplyDesktopSavedTheme(first.ID)
	if err != nil || selected.Palette.ThemeStyle != "custom" || selected.Palette.ActiveThemeID != first.ID || selected.Palette.CustomColors.Light.Accent != "#AABBCC" || selected.Reading.ReadingFont != "serif" {
		t.Fatal("atomic selection", selected, err)
	}
	if _, err := s.UpdateDesktopAppearance("palette", json.RawMessage(`{"custom_colors":{"base":"spool"},"active_theme_id":"forged"}`)); err == nil {
		t.Fatal("ordinary patch gained selection privileges")
	}
	before := appearanceBody(t, s)
	if _, _, err := s.ChangeDesktopTheme("remove", first.ID, "", 2); err != nil {
		t.Fatal(err)
	}
	if got := appearanceBody(t, s); got != before {
		t.Fatal("removal rewrote palette or draft", got)
	}
	if _, err := s.ApplyDesktopSavedTheme(first.ID); !errors.Is(err, ErrDesktopThemeConflict) {
		t.Fatal("selected removed theme", err)
	}
	if _, err := s.ResetDesktopAppearance("palette"); err != nil {
		t.Fatal(err)
	}
	if records, _, err := s.DesktopThemeLibrary(); err != nil || len(records) != 2 {
		t.Fatal("reset deleted library", records, err)
	}
}
func TestDesktopThemeLibraryFutureAndDamageNeverOverwrite(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	theme := json.RawMessage(`{"version":1,"name":"x","base":"spool"}`)
	for _, body := range []string{`{"version":7,"future":"keep"}`, `{"version":1,"themes":[{"id":"test","revision":1,"theme":{"version":1,"name":"x","name":"y","base":"spool"}}]}`, `{`} {
		if _, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, desktopThemeLibraryKey, body); err != nil {
			t.Fatal(err)
		}
		_, readOnly, readErr := s.DesktopThemeLibrary()
		if strings.Contains(body, `"version":7`) && (!readOnly || readErr != nil) {
			t.Fatal("future library not read-only", readOnly, readErr)
		}
		if _, _, err := s.CreateDesktopTheme(theme); err == nil {
			t.Fatal("overwrote unreadable library")
		}
		if _, err := s.ApplyDesktopSavedTheme("test"); err == nil {
			t.Fatal("selected from unreadable library")
		}
		var got string
		if err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, desktopThemeLibraryKey).Scan(&got); err != nil || got != body {
			t.Fatal("raw library changed", got, err)
		}
	}
}
func TestDesktopThemeLibraryConcurrentStoresMergeAndRejectSameRevision(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	other, err := OpenStore(s.root)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	_, first, err := s.CreateDesktopTheme(json.RawMessage(`{"version":1,"name":"one","base":"spool"}`))
	if err != nil {
		t.Fatal(err)
	}
	_, second, err := s.CreateDesktopTheme(json.RawMessage(`{"version":1,"name":"two","base":"paper"}`))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for index, item := range []*ThemeLibraryRecord{first, second} {
		wg.Add(1)
		go func(index int, item *ThemeLibraryRecord) {
			defer wg.Done()
			store := s
			if index == 1 {
				store = other
			}
			if _, _, err := store.ChangeDesktopTheme("rename", item.ID, "changed", 1); err != nil {
				t.Error(err)
			}
		}(index, item)
	}
	wg.Wait()
	records, _, err := s.DesktopThemeLibrary()
	if err != nil || len(records) != 2 || records[0].Revision != 2 || records[1].Revision != 2 {
		t.Fatal("concurrent different items lost", records, err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, store := range []*Store{s, other} {
		wg.Add(1)
		go func(store *Store) {
			defer wg.Done()
			<-start
			_, _, err := store.ChangeDesktopTheme("rename", first.ID, "race", 2)
			results <- err
		}(store)
	}
	close(start)
	wg.Wait()
	close(results)
	success, conflict := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else if errors.Is(err, ErrDesktopThemeConflict) {
			conflict++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatal("same revision was overwritten", success, conflict)
	}
}

func TestDesktopThemeLibrarySelectionDoesNotCommitDeletedAuthoritativeRecord(t *testing.T) {
	t.Parallel()
	for _, stored := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing-palette", true: "existing-palette"}[stored], func(t *testing.T) {
			t.Parallel()
			s := testStore(t)
			other, err := OpenStore(s.root)
			if err != nil {
				t.Fatal(err)
			}
			defer other.Close()
			_, record, err := s.CreateDesktopTheme(json.RawMessage(`{"version":1,"name":"saved","base":"forest"}`))
			if err != nil {
				t.Fatal(err)
			}
			if stored {
				if _, err := s.UpdateDesktopAppearance("reading", json.RawMessage(`{"reading_font":"serif"}`)); err != nil {
					t.Fatal(err)
				}
			}
			entered, resume := pauseDesktopAppearanceWrite(t, s)
			result := make(chan error, 1)
			go func() { _, err := s.ApplyDesktopSavedTheme(record.ID); result <- err }()
			<-entered
			if _, _, err := other.ChangeDesktopTheme("remove", record.ID, "", 1); err != nil {
				resume()
				t.Fatal(err)
			}
			resume()
			if err := <-result; !errors.Is(err, ErrDesktopThemeConflict) {
				t.Fatal("committed theme removed before palette save", err)
			}
			preferences, _, err := s.DesktopAppearance()
			if err != nil || preferences.Palette.ThemeStyle != "spool" || preferences.Palette.ActiveThemeID != "" {
				t.Fatal("failed selection changed original palette", preferences, err)
			}
			if stored && preferences.Reading.ReadingFont != "serif" {
				t.Fatal("selection lost unrelated preference")
			}
		})
	}
}
