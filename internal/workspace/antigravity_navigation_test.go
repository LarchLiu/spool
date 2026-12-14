package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func assertAgyNavigation(t *testing.T, s *Store, user, project string, ids ...string) {
	t.Helper()
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	lists, err := s.UserSessions(user, project)
	if err != nil {
		t.Fatal(err)
	}
	nav, err := s.UserNavigation(user)
	if err != nil {
		t.Fatal(err)
	}
	for name, list := range map[string][]chatmodel.Session{"project": lists, "navigation": nav.Chats} {
		if len(list) != len(want) {
			t.Fatalf("%s entries=%+v want=%v", name, list, ids)
		}
		for _, chat := range list {
			if !want[chat.ID] {
				t.Fatalf("%s unexpected entry %s", name, chat.ID)
			}
			if name == "navigation" && chat.NativeSessionID != "" {
				t.Fatal("navigation exposed provider identity")
			}
		}
	}
}

func TestAntigravityNavigationCanonicalHidesOnlySecondaryEntry(t *testing.T) {
	s, user, project, source, path := nativeAgyStore(t, 0)
	bound, err := s.bindAntigravityHistory(t.Context(), user.ID, project.ID, source.ID, source.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	assertAgyNavigation(t, s, user.ID, project.ID, bound.ID)
	var visible bool
	if err = s.db.QueryRow(`SELECT visible FROM local_sessions WHERE session_id=?`, source.ID).Scan(&visible); err != nil || !visible {
		t.Fatal("navigation altered source visibility", visible, err)
	}
	if !s.CanAccessChat(user.ID, source.ID) {
		t.Fatal("suppressed source handle became inaccessible")
	}
	if got, ok := s.Get(source.ID); !ok || len(got.Turns) != 0 {
		t.Fatal("empty native source lost", got)
	}
	nativeSyncWrite(t, path, map[int64][]byte{0: nativeAgyStep(19, "external append"), 3: append(nativeAgyStep(20, "external answer"), 4<<3, 3)})
	if err = s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	assertAgyNavigation(t, s, user.ID, project.ID, bound.ID)
	var count int
	if err = s.db.QueryRow(`SELECT count(*) FROM sessions WHERE project_id=?`, project.ID).Scan(&count); err != nil || count != 2 {
		t.Fatal("dedup deleted or created local rows", count, err)
	}
}

func TestAntigravityNavigationDiscoversUnopenedPreparedSource(t *testing.T) {
	s, a, user, project, source, path, fixture := localAgyApp(t, 0)
	// Prepare returns the native identity before its first file exists.
	if err := os.Rename(path, path+".held"); err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateChat(user.ID, project.ID, chatmodel.BackendAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	request := localAgyRequest(t, a, "agy-history-owner")
	w := request("POST", "/api/chats/"+chat.ID+"/agent", `{}`)
	if w.Code != 200 {
		t.Fatal("prepare before native birth", w.Code, w.Body.String())
	}
	if localAgyCount(t, fixture.Directory, "session/new") != 1 || localAgyCount(t, fixture.Directory, "session/prompt") != 0 {
		t.Fatal("zero-prompt prepare invoked prompt")
	}
	if err = os.Rename(path+".held", path); err != nil {
		t.Fatal(err)
	}
	if err = s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	// No GET of the Spool chat has occurred before this navigation projection.
	assertAgyNavigation(t, s, user.ID, project.ID, chat.ID)
	stored, ok := s.getSession(chat.ID)
	if !ok || stored.NativeSessionPath != path || stored.NativeSessionID != source.NativeSessionID {
		t.Fatal("discovery did not save prepared native association", stored)
	}
	var bound int
	if err = s.db.QueryRow(`SELECT count(*) FROM antigravity_native_bindings WHERE chat_id=?`, chat.ID).Scan(&bound); err != nil || bound != 1 {
		t.Fatal("prepared association missing", bound, err)
	}
	if localAgyCount(t, fixture.Directory, "session/prompt") != 0 {
		t.Fatal("navigation prompted provider")
	}
	w = request("POST", "/api/chats/"+source.ID+"/agent", `{}`)
	if w.Code != 409 || localAgyCount(t, fixture.Directory, "session/new") != 1 || localAgyCount(t, fixture.Directory, "session/load") != 0 {
		t.Fatal("late-born source bypassed existing prepared connection ownership", w.Code, w.Body.String())
	}
}

func TestAntigravityNavigationInvisibleCanonicalCannotHideSharedSource(t *testing.T) {
	s, owner, project, source, _ := nativeAgyStore(t, 0)
	peer := testUser(t, s, "agy-nav-peer")
	project.Members = append(project.Members, peer.ID)
	var err error
	project, err = s.SaveProject(project)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := s.bindAntigravityHistory(t.Context(), owner.ID, project.ID, source.ID, source.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	assertAgyNavigation(t, s, peer.ID, project.ID, bound.ID)
	// A disabled/private owner makes the Spool row invisible to this viewer;
	// native ID alone must not hide the independently shared local source.
	if _, err = s.db.Exec(`UPDATE users SET disabled=1 WHERE id=?`, owner.ID); err != nil {
		t.Fatal(err)
	}
	if s.CanAccessChat(peer.ID, bound.ID) {
		t.Fatal("fixture canonical still visible")
	}
	assertAgyNavigation(t, s, peer.ID, project.ID, source.ID)
}

func TestAntigravityNavigationRequiresCompleteSourceProvenance(t *testing.T) {
	for _, field := range []string{"native_id", "path", "directory", "instance", "identity", "format", "profile_revision", "workspace", "project"} {
		t.Run(field, func(t *testing.T) {
			s, user, project, source, _ := nativeAgyStore(t, 0)
			bound, err := s.bindAntigravityHistory(t.Context(), user.ID, project.ID, source.ID, source.NativeHistory.Version, nil)
			if err != nil {
				t.Fatal(err)
			}
			assertAgyNavigation(t, s, user.ID, project.ID, bound.ID)
			switch field {
			case "workspace":
				_, err = s.db.Exec(`UPDATE session_workspaces SET directory=? WHERE session_id=?`, t.TempDir(), bound.ID)
			case "project":
				other := testProject(t, s, user)
				other.SharedChats, other.SharedLocalChats = true, true
				other, err = s.SaveProject(other)
				if err != nil {
					t.Fatal(err)
				}
				_, err = s.db.Exec(`UPDATE sessions SET project_id=? WHERE id=?`, other.ID, bound.ID)
				if err != nil {
					t.Fatal(err)
				}
				list, e := s.UserSessions(user.ID, project.ID)
				if e != nil || len(list) != 1 || list[0].ID != source.ID {
					t.Fatal("other-project canonical hid original", list, e)
				}
				return
			default:
				_, err = s.db.Exec(`UPDATE antigravity_native_bindings SET `+field+`=? WHERE chat_id=?`, "different-source", bound.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			assertAgyNavigation(t, s, user.ID, project.ID, source.ID, bound.ID)
		})
	}
}

func TestAntigravityNavigationSameNativeIDDifferentInstanceStaysVisible(t *testing.T) {
	s, user, project, first, path := nativeAgyStore(t, 0)
	root1 := filepath.Dir(filepath.Dir(filepath.Dir(path)))
	root2 := t.TempDir()
	path2 := nativeAgyFixture(t, root2, first.NativeSessionID, project.Path, 0)
	s.localSources[chatmodel.BackendAntigravity] = agent.SessionListerFunc(func(ctx context.Context, options agent.ListSessionsOptions) ([]agent.LocalSession, error) {
		a, err := (agent.AntigravitySessionLister{Root: root1}).ListSessions(ctx, options)
		if err != nil {
			return nil, err
		}
		b, err := (agent.AntigravitySessionLister{Root: root2}).ListSessions(ctx, options)
		return append(a, b...), err
	})
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	list, err := s.UserSessions(user.ID, project.ID)
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	second := ""
	for _, chat := range list {
		if chat.NativeSessionPath == path2 {
			second = chat.ID
		}
	}
	if second == "" {
		t.Fatal("second source missing")
	}
	bound, err := s.bindAntigravityHistory(t.Context(), user.ID, project.ID, first.ID, first.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	assertAgyNavigation(t, s, user.ID, project.ID, bound.ID, second)
}

func TestAntigravityNavigationReplacedSourceDoesNotHideLocal(t *testing.T) {
	s, user, project, source, path := nativeAgyStore(t, 0)
	bound, err := s.bindAntigravityHistory(t.Context(), user.ID, project.ID, source.ID, source.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	nativeAgyFixture(t, os.Getenv("GEMINI_HOME"), source.NativeSessionID, project.Path, 0)
	if err = s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	assertAgyNavigation(t, s, user.ID, project.ID, source.ID, bound.ID)
}
