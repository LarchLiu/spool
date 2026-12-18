package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestNativePinLastAccountUnpinsRegardlessOfNativeOrigin(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	owner := testUser(t, s, "owner")
	p := testProject(t, s, owner)
	chat, _ := titleSessionFixture(t, s, chatmodel.BackendCodex, owner.ID, p.ID)
	source := useNativePinRegressionSource(s, agent.LocalSession{ID: chat.NativeSessionID, Directory: p.Path})
	refreshNativePinRegression(t, s)
	pin := changeNativePinRegression(t, s, owner, nativePinRegressionEdit(chat.ID, true))
	if !slices.Equal(pin.Pinned, []string{chat.ID}) || source.writes != 1 || !source.sessions[0].Pinned {
		t.Fatalf("initial pin did not reach Codex: %+v, writes=%d", pin, source.writes)
	}
	refreshNativePinRegression(t, s)

	// Codex removes and re-adds the thread before Spool can observe its absence.
	for _, pinned := range []bool{false, true} {
		if moved, err := source.SetSessionPinned(t.Context(), chat.NativeSessionID, pinned); err != nil || !moved {
			t.Fatalf("simulate external pin=%t: moved=%t err=%v", pinned, moved, err)
		}
	}
	refreshNativePinRegression(t, s)
	got := changeNativePinRegression(t, s, owner, nativePinRegressionEdit(chat.ID, false))
	if len(got.Pinned) != 0 || got.Revision <= pin.Revision || source.writes != 4 || source.sessions[0].Pinned {
		t.Fatalf("last account did not unpin the re-added native pin: %+v, writes=%d, native=%t", got, source.writes, source.sessions[0].Pinned)
	}
}

func TestNativePinRegressionLateAccountMigrationDoesNotReplay(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                   string
		importBeforeAccessLoss bool
	}{
		{"access restored with existing preference", true},
		{"first import after access restored", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t)
			alice, bob := testUser(t, s, "alice"), testUser(t, s, "bob")
			p := testProject(t, s, alice, bob)
			p.SharedChats = true
			saveNativePinRegressionProject(t, s, p)
			chat, _ := titleSessionFixture(t, s, chatmodel.BackendCodex, alice.ID, p.ID)
			source := useNativePinRegressionSource(s, agent.LocalSession{ID: chat.NativeSessionID, Directory: p.Path})
			initial := SidebarPreferenceChange{Initial: &SidebarPreferences{Pinned: []string{chat.ID}}}
			changeNativePinRegression(t, s, alice, initial)
			if tc.importBeforeAccessLoss {
				changeNativePinRegression(t, s, bob, initial)
			}
			p.SharedChats = false
			saveNativePinRegressionProject(t, s, p)
			refreshNativePinRegression(t, s)
			s.runNativePinMigrations(t.Context())
			if source.writes != 1 || !source.sessions[0].Pinned {
				t.Fatalf("Alice's preference was not migrated: writes=%d", source.writes)
			}

			source.sessions[0].Pinned = false // external unpin
			refreshNativePinRegression(t, s)
			if got := nativePinRegressionNavigation(t, s, bob).Sidebar; len(got.Pinned) != 0 || len(got.InactiveNativePins) != 0 {
				t.Fatalf("Bob saw preferences for an inaccessible chat: %+v", got)
			}
			if !tc.importBeforeAccessLoss {
				// A later import may arrive after a restart, when the in-memory catalogue is gone.
				reopened, err := OpenStore(s.Root())
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = reopened.Close() })
				reopened.localSources = s.localSources
				s = reopened
			}
			p.SharedChats = true
			saveNativePinRegressionProject(t, s, p)
			if !tc.importBeforeAccessLoss {
				changeNativePinRegression(t, s, bob, initial)
			}
			refreshNativePinRegression(t, s)
			s.runNativePinMigrations(t.Context())
			for _, user := range []User{alice, bob} {
				got := nativePinRegressionNavigation(t, s, user).Sidebar
				if len(got.Pinned) != 0 || !slices.Equal(got.InactiveNativePins, []string{chat.ID}) || source.writes != 1 || source.sessions[0].Pinned {
					t.Fatalf("migration replayed the removed pin or lost %s's choice: %+v, writes=%d", user.Username, got, source.writes)
				}
			}
			source.sessions[0].Pinned = true // external repin
			refreshNativePinRegression(t, s)
			for _, user := range []User{alice, bob} {
				got := nativePinRegressionNavigation(t, s, user).Sidebar
				if !slices.Equal(got.Pinned, []string{chat.ID}) || len(got.InactiveNativePins) != 0 {
					t.Fatalf("external repin did not restore %s's choice: %+v", user.Username, got)
				}
			}
		})
	}
}

func TestNativePinRegressionClearInactiveSelectionViaAPI(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	owner := testUser(t, s, "owner")
	p := testProject(t, s, owner)
	chat, _ := titleSessionFixture(t, s, chatmodel.BackendCodex, owner.ID, p.ID)
	row := agent.LocalSession{ID: chat.NativeSessionID, Directory: p.Path}
	source := useNativePinRegressionSource(s, row)
	changeNativePinRegression(t, s, owner, nativePinRegressionEdit(chat.ID, true))
	source.sessions = nil // a complete scan cannot find the thread, but the Spool chat still exists
	refreshNativePinRegression(t, s)

	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, owner.Username)
	w := apiRequest(a, "GET", "/api/navigation", "", cookie, csrf)
	var nav struct {
		Sidebar struct {
			Pinned   []string `json:"pinned"`
			Inactive []string `json:"inactive_native_pins"`
			Revision int64    `json:"revision"`
		} `json:"sidebar"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &nav) != nil || len(nav.Sidebar.Pinned) != 0 || !slices.Equal(nav.Sidebar.Inactive, []string{chat.ID}) {
		t.Fatalf("inactive preference missing from API navigation: %d %s", w.Code, w.Body.String())
	}
	w = apiRequest(a, "POST", "/api/sidebar-preferences", fmt.Sprintf(`{"chat_id":%q,"pinned":false}`, chat.ID), cookie, csrf)
	var got SidebarPreferences
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Pinned) != 0 || len(got.InactiveNativePins) != 0 || got.Revision <= nav.Sidebar.Revision || source.writes != 1 {
		t.Fatalf("inactive selection not removed without an RPC: %d %s, previous revision=%d, writes=%d", w.Code, w.Body.String(), nav.Sidebar.Revision, source.writes)
	}
	row.Pinned = true
	source.sessions = []agent.LocalSession{row}
	refreshNativePinRegression(t, s)
	if got := nativePinRegressionNavigation(t, s, owner).Sidebar; len(got.Pinned) != 0 || len(got.InactiveNativePins) != 0 {
		t.Fatalf("external repin restored the cleared selection: %+v", got)
	}
}

func TestNativePinRegressionReadOnlyUnpinWinsOverInFlightMigration(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	alice, bob := testUser(t, s, "alice"), testUser(t, s, "bob")
	p := testProject(t, s, alice, bob)
	p.SharedChats = true
	saveNativePinRegressionProject(t, s, p)
	chat, _ := titleSessionFixture(t, s, chatmodel.BackendCodex, alice.ID, p.ID)
	source := useNativePinRegressionSource(s, agent.LocalSession{ID: chat.NativeSessionID, Directory: p.Path})
	initial := changeNativePinRegression(t, s, bob, SidebarPreferenceChange{Initial: &SidebarPreferences{Pinned: []string{chat.ID}}})
	refreshNativePinRegression(t, s)
	duringNativePinRegressionRPC(t, source, chat.NativeSessionID, func(ctx context.Context) error {
		s.runNativePinMigrations(ctx)
		return nil
	}, func(ctx context.Context) error {
		p.MemberAccess[bob.ID] = "read-only"
		if _, err := s.SaveProject(p); err != nil {
			return err
		}
		if !s.CanAccessChat(bob.ID, chat.ID) || s.CanControlChat(bob.ID, chat.ID) {
			return errors.New("Bob did not become read-only")
		}
		got, err := s.changeSidebarPreferencesContext(ctx, bob.ID, nativePinRegressionEdit(chat.ID, false))
		if err != nil || len(got.Pinned) != 0 || len(got.InactiveNativePins) != 0 || got.Revision <= initial.Revision {
			return fmt.Errorf("read-only unpin did not clear the selection: %+v, err=%v", got, err)
		}
		return nil
	})
	got := nativePinRegressionNavigation(t, s, bob).Sidebar
	if len(got.Pinned) != 0 || len(got.InactiveNativePins) != 0 || source.writes != 1 || !source.sessions[0].Pinned {
		t.Fatalf("late RPC completion restored the cleared selection or changed the native pin: %+v, writes=%d", got, source.writes)
	}
}

func TestNativePinRegressionInFlightRebindKeepsPersonalSelection(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	owner := testUser(t, s, "owner")
	p := testProject(t, s, owner)
	chat, _ := titleSessionFixture(t, s, chatmodel.BackendCodex, owner.ID, p.ID)
	const replacement = "replacement-thread"
	source := useNativePinRegressionSource(s, agent.LocalSession{ID: chat.NativeSessionID, Directory: p.Path}, agent.LocalSession{ID: replacement, Directory: p.Path})
	refreshNativePinRegression(t, s)
	duringNativePinRegressionRPC(t, source, chat.NativeSessionID, func(ctx context.Context) error {
		_, err := s.changeSidebarPreferencesContext(ctx, owner.ID, nativePinRegressionEdit(chat.ID, true))
		return err
	}, func(context.Context) error {
		return s.SetNativeSession(chat.ID, replacement)
	})
	refreshNativePinRegression(t, s)
	s.runNativePinMigrations(t.Context())
	got := nativePinRegressionNavigation(t, s, owner).Sidebar
	if !slices.Equal(got.Pinned, []string{chat.ID}) || len(got.InactiveNativePins) != 0 || source.writes != 1 || !source.sessions[0].Pinned || source.sessions[1].Pinned {
		t.Fatalf("rebind lost the personal pin or wrote to the replacement: %+v, writes=%d", got, source.writes)
	}
}

func TestNativePinRegressionLocalRemapKeepsAccountSelection(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	alice, bob := testUser(t, s, "alice"), testUser(t, s, "bob")
	oldProject, newProject := testProject(t, s, alice, bob), testProject(t, s, alice, bob)
	for _, p := range []Project{oldProject, newProject} {
		p.SharedChats, p.SharedLocalChats = true, true
		saveNativePinRegressionProject(t, s, p)
	}
	source := useNativePinRegressionSource(s, agent.LocalSession{ID: "local-thread", Directory: oldProject.Path})
	onlyChat := func(project Project) string {
		t.Helper()
		nav := nativePinRegressionNavigation(t, s, alice)
		if len(nav.Chats) != 1 || !nav.Chats[0].LocalSession || nav.Chats[0].ProjectID != project.ID {
			t.Fatalf("expected one local chat mapped to project %s: %+v", project.ID, nav.Chats)
		}
		return nav.Chats[0].ID
	}
	oldID := onlyChat(oldProject)
	before := changeNativePinRegression(t, s, alice, nativePinRegressionEdit(oldID, true))
	if !slices.Equal(before.Pinned, []string{oldID}) || source.writes != 1 {
		t.Fatalf("local pin did not reach Codex: %+v, writes=%d", before, source.writes)
	}
	source.sessions[0].Directory = newProject.Path
	refreshNativePinRegression(t, s)
	newID := onlyChat(newProject)
	got := nativePinRegressionNavigation(t, s, alice).Sidebar
	peer := nativePinRegressionNavigation(t, s, bob).Sidebar
	if newID == oldID || !slices.Equal(got.Pinned, []string{newID}) || len(got.InactiveNativePins) != 0 || got.Revision <= before.Revision || len(peer.Pinned) != 0 {
		t.Fatalf("remapped pin did not follow Alice's chat only: old=%s new=%s Alice=%+v Bob=%+v", oldID, newID, got, peer)
	}
	cleared := changeNativePinRegression(t, s, alice, nativePinRegressionEdit(newID, false))
	if len(cleared.Pinned) != 0 || cleared.Revision <= got.Revision || source.writes != 2 || source.sessions[0].Pinned {
		t.Fatalf("last unpin via remapped ID did not clear Codex and the account selection: %+v, writes=%d", cleared, source.writes)
	}
	// A stale record on the original local ID must not reappear if it maps back.
	source.sessions[0].Directory = oldProject.Path
	refreshNativePinRegression(t, s)
	if got := nativePinRegressionNavigation(t, s, alice).Sidebar; len(got.Pinned) != 0 || len(got.InactiveNativePins) != 0 {
		t.Fatalf("the original local ID restored a cleared selection: %+v", got)
	}
}

func TestNativePinRegressionFailedThreadIsAttemptedOncePerMigrationPass(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	alice, bob := testUser(t, s, "alice"), testUser(t, s, "bob")
	p := testProject(t, s, alice, bob)
	p.SharedChats = true
	saveNativePinRegressionProject(t, s, p)
	chat, _ := titleSessionFixture(t, s, chatmodel.BackendCodex, alice.ID, p.ID)
	source := useNativePinRegressionSource(s, agent.LocalSession{ID: chat.NativeSessionID, Directory: p.Path})
	source.err = errors.New("temporary native pin failure")
	for _, user := range []User{alice, bob} {
		changeNativePinRegression(t, s, user, SidebarPreferenceChange{Initial: &SidebarPreferences{Pinned: []string{chat.ID}}})
	}
	refreshNativePinRegression(t, s)
	s.runNativePinMigrations(t.Context())
	if source.writes != 1 || source.sessions[0].Pinned {
		t.Fatalf("failed shared thread did not get exactly one attempt: writes=%d", source.writes)
	}
	// The next background cycle first confirms that the failed RPC did not pin it.
	source.err = nil
	refreshNativePinRegression(t, s)
	s.runNativePinMigrations(t.Context())
	if source.writes != 2 || !source.sessions[0].Pinned {
		t.Fatalf("next pass did not retry the failed thread once: writes=%d", source.writes)
	}
	for _, user := range []User{alice, bob} {
		if got := nativePinRegressionNavigation(t, s, user).Sidebar; !slices.Equal(got.Pinned, []string{chat.ID}) {
			t.Fatalf("retry lost %s's selection: %+v", user.Username, got)
		}
	}
}

func useNativePinRegressionSource(s *Store, sessions ...agent.LocalSession) *nativePinSource {
	source := &nativePinSource{sessions: sessions}
	s.localSources = map[chatmodel.Backend]agent.SessionLister{chatmodel.BackendCodex: source}
	return source
}

func nativePinRegressionEdit(id string, pinned bool) SidebarPreferenceChange {
	return SidebarPreferenceChange{ChatID: id, Pinned: &pinned}
}

func changeNativePinRegression(t *testing.T, s *Store, user User, change SidebarPreferenceChange) SidebarPreferences {
	t.Helper()
	got, err := s.ChangeSidebarPreferences(user.ID, change)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func refreshNativePinRegression(t *testing.T, s *Store) {
	t.Helper()
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
}

func nativePinRegressionNavigation(t *testing.T, s *Store, user User) Navigation {
	t.Helper()
	nav, err := s.UserNavigation(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	return nav
}

func saveNativePinRegressionProject(t *testing.T, s *Store, p Project) {
	t.Helper()
	if _, err := s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
}

func duringNativePinRegressionRPC(t *testing.T, source *nativePinSource, thread string, call, edit func(context.Context) error) {
	t.Helper()
	entered, release := make(chan struct{}), make(chan struct{})
	source.writeID, source.writeEntered, source.writeRelease = thread, entered, release
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	var callErr error
	go func() {
		defer close(done)
		callErr = call(ctx)
	}()
	defer func() { cancel(); <-done }()
	select {
	case <-entered:
	case <-done:
		t.Fatalf("native write returned before reaching Codex: %v", callErr)
	case <-time.After(3 * time.Second):
		t.Fatal("native write did not reach Codex")
	}

	edited := make(chan struct{})
	var editErr error
	go func() {
		defer close(edited)
		editErr = edit(ctx)
	}()
	defer func() { cancel(); <-edited }()
	select {
	case <-edited:
		if editErr != nil {
			t.Fatal(editErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("workspace edit waited for the blocked Codex RPC")
	}
	close(release)
	select {
	case <-done:
		if callErr != nil {
			t.Fatal(callErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("native write did not finish after releasing Codex")
	}
}
