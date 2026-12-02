package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type nativePinSource struct {
	mu           sync.Mutex
	sessions     []agent.LocalSession
	writes       int
	err          error
	failID       string
	listErr      error
	pinErr       error
	noRecent     bool
	entered      chan struct{}
	release      <-chan struct{}
	writeID      string
	writeEntered chan struct{}
	writeRelease <-chan struct{}
}

func (s *nativePinSource) ListSessions(context.Context, agent.ListSessionsOptions) ([]agent.LocalSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listErr != nil || s.noRecent {
		return nil, s.listErr
	}
	var recent []agent.LocalSession
	for _, session := range s.sessions {
		if !session.Archived {
			recent = append(recent, session)
		}
	}
	return recent, nil
}

func (s *nativePinSource) ListArchivedSessions(context.Context) ([]agent.LocalSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var archived []agent.LocalSession
	for _, session := range s.sessions {
		if session.Archived {
			archived = append(archived, session)
		}
	}
	return archived, nil
}

func (s *nativePinSource) ListPinnedSessions(ctx context.Context) ([]agent.LocalSession, error) {
	s.mu.Lock()
	var pinned []agent.LocalSession
	for _, session := range s.sessions {
		if session.Pinned && !session.Archived {
			pinned = append(pinned, session)
		}
	}
	entered, release, err := s.entered, s.release, s.pinErr
	s.entered = nil
	s.mu.Unlock()
	if entered != nil {
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return pinned, err
}

func (s *nativePinSource) SetSessionPinned(ctx context.Context, id string, pinned bool) (bool, error) {
	if id == s.writeID {
		close(s.writeEntered)
		select {
		case <-s.writeRelease:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	if s.err != nil && (s.failID == "" || s.failID == id) {
		return false, s.err
	}
	for i := range s.sessions {
		session := s.sessions[i]
		if session.ID == id {
			if session.Pinned == pinned {
				return false, nil
			}
			session.Pinned = pinned
			if pinned {
				s.sessions = append([]agent.LocalSession{session}, slices.Delete(s.sessions, i, i+1)...)
			} else {
				s.sessions[i] = session
			}
			return true, nil
		}
	}
	return false, errors.New("thread missing")
}

func TestNativePinsMigrateOnceAndFollowExternalChanges(t *testing.T) {
	s := testStore(t)
	owner, other := testUser(t, s, "owner"), testUser(t, s, "other")
	p := testProject(t, s, owner, other)
	chat, _ := titleSessionFixture(t, s, chatmodel.BackendCodex, owner.ID, p.ID)
	claude, _ := s.CreateChat(owner.ID, p.ID, chatmodel.BackendClaude)
	// Existing account pins predate native pin support.
	if _, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?)`, sidebarPreferenceKey(owner.ID), `{"pinned":["`+chat.ID+`","`+claude.ID+`"],"revision":4}`); err != nil {
		t.Fatal(err)
	}
	source := &nativePinSource{sessions: []agent.LocalSession{{ID: chat.NativeSessionID, Backend: chat.Backend, Path: chat.NativeSessionPath, Directory: p.Path, PinsKnown: true}}}
	s.localSources = map[chatmodel.Backend]agent.SessionLister{chatmodel.BackendCodex: source}
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	s.runNativePinMigrations(t.Context())
	if source.writes != 1 || !source.sessions[0].Pinned {
		t.Fatal("legacy pin was not migrated natively")
	}
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	if source.writes != 1 {
		t.Fatal("migration repeated")
	}
	// A later native unpin wins, without removing Claude's account pin.
	source.sessions[0].Pinned = false
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	got, _ := s.sidebarPreferences(owner.ID)
	if !slices.Equal(got.Pinned, []string{claude.ID}) || got.Revision != 5 || source.writes != 1 {
		t.Fatalf("native unpin did not win: %+v writes=%d", got, source.writes)
	}
	// A native pin is projected only to accounts authorized for this chat.
	source.sessions[0].Pinned = true
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	got, _ = s.sidebarPreferences(owner.ID)
	private, _ := s.sidebarPreferences(other.ID)
	if !slices.Contains(got.Pinned, chat.ID) || len(private.Pinned) != 0 {
		t.Fatal("native pin projection lost authorization")
	}
	p.SharedChats = true
	if _, err := s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	shared, _ := s.sidebarPreferences(other.ID)
	if !slices.Equal(shared.Pinned, []string{chat.ID}) {
		t.Fatal("authorized accounts did not receive the native pin")
	}
}

func TestNativePinRefreshDoesNotBlockWritesOrOverwriteThem(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "owner")
	p := testProject(t, s, owner)
	chat, _ := titleSessionFixture(t, s, chatmodel.BackendCodex, owner.ID, p.ID)
	entered, release := make(chan struct{}), make(chan struct{})
	source := &nativePinSource{sessions: []agent.LocalSession{{ID: chat.NativeSessionID, Backend: chat.Backend, Directory: p.Path, PinsKnown: true}}, entered: entered, release: release}
	s.localSources = map[chatmodel.Backend]agent.SessionLister{chat.Backend: source}
	refreshed := make(chan error, 1)
	go func() { refreshed <- s.syncLocalSessions(true) }()
	<-entered // discovery has captured the old, unpinned snapshot
	written := make(chan error, 1)
	requested := make(chan struct{})
	go func() {
		close(requested)
		on := true
		_, err := s.ChangeSidebarPreferences(owner.ID, SidebarPreferenceChange{ChatID: chat.ID, Pinned: &on})
		written <- err
	}()
	<-requested
	select {
	case err := <-written:
		close(release)
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("native write waited for the unrelated discovery RPC")
	}
	if err := <-refreshed; err != nil {
		t.Fatal(err)
	}
	got, _ := s.sidebarPreferences(owner.ID)
	s.nativeMu.RLock()
	pinned := s.nativeSessions["codex:"+chat.NativeSessionID].Pinned
	s.nativeMu.RUnlock()
	if !pinned || !source.sessions[0].Pinned || !slices.Contains(got.Pinned, chat.ID) {
		t.Fatal("an in-flight catalogue refresh overwrote a native pin")
	}
}

func TestNativePinWriteFailureRollsBackAndDraftMigrates(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "owner")
	p := testProject(t, s, owner)
	chat, _ := s.CreateChat(owner.ID, p.ID, chatmodel.BackendCodex)
	on, off := true, false
	if _, err := s.ChangeSidebarPreferences(owner.ID, SidebarPreferenceChange{ChatID: chat.ID, Pinned: &on}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetNativeSession(chat.ID, "draft-native"); err != nil {
		t.Fatal(err)
	}
	source := &nativePinSource{sessions: []agent.LocalSession{{ID: "draft-native", Backend: chatmodel.BackendCodex, Directory: p.Path, PinsKnown: true}}}
	s.localSources = map[chatmodel.Backend]agent.SessionLister{chatmodel.BackendCodex: source}
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	s.runNativePinMigrations(t.Context())
	if !source.sessions[0].Pinned {
		t.Fatal("draft pin was not migrated after its first turn")
	}
	source.listErr = errors.New("temporary catalogue outage")
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	retained, _ := s.sidebarPreferences(owner.ID)
	if !slices.Contains(retained.Pinned, chat.ID) {
		t.Fatal("a retained pre-migration catalogue undid the native pin")
	}
	source.listErr = nil
	source.err = errors.New("private native failure")
	if _, err := s.ChangeSidebarPreferences(owner.ID, SidebarPreferenceChange{ChatID: chat.ID, Pinned: &off}); err == nil {
		t.Fatal("native failure hidden")
	}
	got, _ := s.sidebarPreferences(owner.ID)
	if !slices.Contains(got.Pinned, chat.ID) || got.Revision != 1 {
		t.Fatalf("failed write changed visible pins: %+v", got)
	}
	source.err = nil
	if _, err := s.ChangeSidebarPreferences(owner.ID, SidebarPreferenceChange{ChatID: chat.ID, Pinned: &off}); err != nil {
		t.Fatal(err)
	}
	if source.sessions[0].Pinned {
		t.Fatal("unpin did not reach the provider")
	}
}

func TestNativePinnedLocalChatStaysVisibleOutsideRecentWindow(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "owner")
	p := testProject(t, s, owner)
	p.SharedChats, p.SharedLocalChats = true, true
	if _, err := s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	source := &nativePinSource{}
	for i := 0; i < localSessionLimit+1; i++ {
		source.sessions = append(source.sessions, agent.LocalSession{ID: fmt.Sprintf("thread-%d", i), Backend: chatmodel.BackendCodex, Directory: p.Path, PinsKnown: true, Pinned: i == localSessionLimit, UpdatedAt: int64(localSessionLimit + 1 - i)})
	}
	s.localSources = map[chatmodel.Backend]agent.SessionLister{chatmodel.BackendCodex: source}
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	nav, err := s.UserNavigation(owner.ID)
	if err != nil || len(nav.Chats) != localSessionLimit+1 || len(nav.Sidebar.Pinned) != 1 {
		t.Fatalf("old native pin missing on first refresh: chats=%d sidebar=%+v err=%v", len(nav.Chats), nav.Sidebar, err)
	}
	// The old thread has now disappeared from both the recent window and
	// the complete pinned listing. A failed pin listing is not that signal.
	source.sessions[localSessionLimit].Pinned = false
	source.sessions = source.sessions[:localSessionLimit]
	source.pinErr = errors.New("pinned section temporarily unavailable")
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	nav, err = s.UserNavigation(owner.ID)
	if err != nil || len(nav.Chats) != localSessionLimit+1 || len(nav.Sidebar.Pinned) != 1 {
		t.Fatalf("failed list removed known pin: chats=%d sidebar=%+v err=%v", len(nav.Chats), nav.Sidebar, err)
	}
	source.pinErr = nil
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	nav, err = s.UserNavigation(owner.ID)
	if err != nil || len(nav.Chats) != localSessionLimit || len(nav.Sidebar.Pinned) != 0 || source.writes != 0 {
		t.Fatalf("native unpin was not respected: chats=%d sidebar=%+v err=%v", len(nav.Chats), nav.Sidebar, err)
	}
}

func TestNativePinReadOnlyPersonalAndPluginExcluded(t *testing.T) {
	s := testStore(t)
	owner, viewer := testUser(t, s, "owner"), testUser(t, s, "viewer")
	p := testProject(t, s, owner, viewer)
	p.SharedChats = true
	p.MemberAccess = map[string]string{viewer.ID: "read-only"}
	if _, err := s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	chat, _ := titleSessionFixture(t, s, chatmodel.BackendCodex, owner.ID, p.ID)
	plugin, err := s.createProjectPluginChat(owner.ID, p.ID, chatmodel.BackendCodex, "wiki")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetNativeSession(plugin.ID, "plugin-native"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?)`, sidebarPreferenceKey(viewer.ID), fmt.Sprintf(`{"pinned":[%q],"revision":4,"personal_override":null}`, chat.ID)); err != nil {
		t.Fatal(err)
	}
	source := &nativePinSource{sessions: []agent.LocalSession{
		{ID: chat.NativeSessionID, Directory: p.Path}, {ID: "plugin-native", Directory: p.Path, Pinned: true},
	}}
	s.localSources = map[chatmodel.Backend]agent.SessionLister{chat.Backend: source}
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	s.runNativePinMigrations(t.Context())
	viewerPins, err := s.sidebarPreferences(viewer.ID)
	if err != nil || !slices.Equal(viewerPins.Pinned, []string{chat.ID}) || source.writes != 0 {
		t.Fatalf("read-only migration changed native state: %+v writes=%d err=%v", viewerPins, source.writes, err)
	}
	on, off := true, false
	if _, err := s.ChangeSidebarPreferences(owner.ID, SidebarPreferenceChange{ChatID: plugin.ID, Pinned: &on}); !errors.Is(err, errSidebarChatAccess) {
		t.Fatalf("plugin pin accepted: %v", err)
	}
	if _, err := s.ChangeSidebarPreferences(owner.ID, SidebarPreferenceChange{ChatID: chat.ID, Pinned: &on}); err != nil {
		t.Fatal(err)
	}
	if viewerPins, err = s.ChangeSidebarPreferences(viewer.ID, SidebarPreferenceChange{ChatID: chat.ID, Pinned: &off}); err != nil || len(viewerPins.Pinned) != 0 {
		t.Fatalf("read-only unpin was not personal: %+v %v", viewerPins, err)
	}
	nav, err := s.UserNavigation(owner.ID)
	if err != nil || !slices.Equal(nav.Sidebar.Pinned, []string{chat.ID}) || source.writes != 1 {
		t.Fatalf("viewer or plugin affected owner's pins: %+v writes=%d err=%v", nav.Sidebar, source.writes, err)
	}
	if _, err := s.ChangeSidebarPreferences(owner.ID, SidebarPreferenceChange{ChatID: chat.ID, Pinned: &off}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChangeSidebarPreferences(viewer.ID, SidebarPreferenceChange{ChatID: chat.ID, Pinned: &on}); err != nil || source.writes != 2 {
		t.Fatalf("read-only pin made a native write: writes=%d err=%v", source.writes, err)
	}
}

func TestNativePinDiscoveryFailureDoesNotLoseRecentOrArchiveUpdates(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "owner")
	p := testProject(t, s, owner)
	p.SharedChats, p.SharedLocalChats = true, true
	if _, err := s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	chat, _ := titleSessionFixture(t, s, chatmodel.BackendCodex, owner.ID, p.ID)
	source := &nativePinSource{sessions: []agent.LocalSession{{ID: chat.NativeSessionID, Directory: p.Path}}}
	s.localSources = map[chatmodel.Backend]agent.SessionLister{chat.Backend: source}
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	source.pinErr = errors.New("pin query offline")
	source.sessions[0].Archived = true
	source.sessions = append(source.sessions, agent.LocalSession{ID: "other-native", Title: "Fresh local", Directory: p.Path})
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	nav, err := s.UserNavigation(owner.ID)
	if err != nil || len(nav.Chats) != 1 || nav.Chats[0].Title != "Fresh local" || !s.localIndex.ListingSucceeded(chat.Backend) {
		t.Fatalf("pin failure poisoned discovery: chats=%+v err=%v", nav.Chats, err)
	}
}

func TestNativePinImportMergesRevisionsAndRetriesEachThread(t *testing.T) {
	s := testStore(t)
	owner, other := testUser(t, s, "owner"), testUser(t, s, "other")
	p := testProject(t, s, owner, other)
	newPin := func(thread string) chatmodel.Session {
		t.Helper()
		chat, err := s.CreateChat(owner.ID, p.ID, chatmodel.BackendCodex)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetNativeSession(chat.ID, thread); err != nil {
			t.Fatal(err)
		}
		return chat
	}
	first, second, imported := newPin("thread-first"), newPin("thread-second"), newPin("thread-imported")
	claude, _ := s.CreateChat(owner.ID, p.ID, chatmodel.BackendClaude)
	source := &nativePinSource{sessions: []agent.LocalSession{
		{ID: "thread-first", Directory: p.Path}, {ID: "thread-second", Directory: p.Path}, {ID: "thread-imported", Directory: p.Path, Pinned: true},
	}, failID: "thread-first", err: errors.New("provider temporary failure"), noRecent: true}
	s.localSources = map[chatmodel.Backend]agent.SessionLister{chatmodel.BackendCodex: source}
	if _, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?)`, sidebarPreferenceKey(other.ID), `malformed`); err != nil {
		t.Fatal(err)
	}
	nav, err := s.UserNavigation(owner.ID)
	if err != nil || nav.Sidebar.Revision == 0 || !nav.Sidebar.LegacyImportPending || !slices.Equal(nav.Sidebar.Pinned, []string{imported.ID}) {
		t.Fatalf("projection closed legacy import: %+v %v", nav.Sidebar, err)
	}
	got, err := s.ChangeSidebarPreferences(owner.ID, SidebarPreferenceChange{Initial: &SidebarPreferences{Pinned: []string{first.ID, second.ID, claude.ID, imported.ID}}})
	if err != nil || got.LegacyImportPending || !slices.Equal(got.Pinned, []string{imported.ID, first.ID, second.ID, claude.ID}) || source.writes != 0 {
		t.Fatalf("import should be an account-only transaction: %+v writes=%d err=%v", got, source.writes, err)
	}
	s.runNativePinMigrations(t.Context())
	got, err = s.sidebarPreferences(owner.ID)
	if err != nil || !slices.Equal(got.Pinned, []string{second.ID, imported.ID, first.ID, claude.ID}) || source.writes != 2 {
		t.Fatalf("one failed thread blocked another: %+v writes=%d err=%v", got, source.writes, err)
	}
	source.err = nil
	s.runNativePinMigrations(t.Context())
	got, err = s.sidebarPreferences(owner.ID)
	if err != nil || !slices.Equal(got.Pinned, []string{first.ID, second.ID, imported.ID, claude.ID}) || source.writes != 3 {
		t.Fatalf("failed thread did not retry independently: %+v writes=%d err=%v", got, source.writes, err)
	}
	source.sessions[0], source.sessions[2] = source.sessions[2], source.sessions[0]
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	nav, err = s.UserNavigation(owner.ID)
	if err != nil || !slices.Equal(nav.Sidebar.Pinned, []string{imported.ID, second.ID, first.ID, claude.ID}) || nav.Sidebar.Revision <= got.Revision {
		t.Fatalf("external native order not projected: %+v %v", nav.Sidebar, err)
	}
}

func TestNativePinLargePersonalListCanShrink(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "owner")
	p := testProject(t, s, owner)
	chat, _ := s.CreateChat(owner.ID, p.ID, chatmodel.BackendClaude)
	var ids []string
	for i := 0; i <= sidebarPersonalPinLimit; i++ {
		ids = append(ids, fmt.Sprintf("personal-%d", i))
	}
	ids = append(ids, chat.ID)
	seed, err := json.Marshal(SidebarPreferences{Pinned: ids, Revision: 3})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?)`, sidebarPreferenceKey(owner.ID), string(seed)); err != nil {
		t.Fatal(err)
	}
	on, off := true, false
	if _, err := s.ChangeSidebarPreferences(owner.ID, SidebarPreferenceChange{ChatID: chat.ID, Pinned: &off}); err != nil {
		t.Fatalf("unpin above the cap was rejected: %v", err)
	}
	record, err := readSidebarRecord(t.Context(), s.db, owner.ID)
	if err != nil || len(record.Account) != sidebarPersonalPinLimit+1 || slices.Contains(record.Account, chat.ID) {
		t.Fatalf("oversized preferences were not shrunk: count=%d err=%v", len(record.Account), err)
	}
	if _, err := s.ChangeSidebarPreferences(owner.ID, SidebarPreferenceChange{ChatID: chat.ID, Pinned: &on}); err == nil {
		t.Fatal("a new personal pin above the cap was allowed")
	}
	native := &nativePinSource{sessions: []agent.LocalSession{{ID: "uncapped-native", Directory: p.Path}}}
	s.localSources = map[chatmodel.Backend]agent.SessionLister{chatmodel.BackendCodex: native}
	codex, _ := s.CreateChat(owner.ID, p.ID, chatmodel.BackendCodex)
	if err := s.SetNativeSession(codex.ID, "uncapped-native"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ChangeSidebarPreferences(owner.ID, SidebarPreferenceChange{ChatID: codex.ID, Pinned: &on}); err != nil || !slices.Contains(got.Pinned, codex.ID) {
		t.Fatalf("personal cap incorrectly gated native pin: %v", err)
	}
}

func TestNativePinSectionQueueDoesNotBlockNavigationOrPersonalEdits(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "owner")
	p := testProject(t, s, owner)
	first, _ := s.CreateChat(owner.ID, p.ID, chatmodel.BackendCodex)
	second, _ := s.CreateChat(owner.ID, p.ID, chatmodel.BackendCodex)
	personal, _ := s.CreateChat(owner.ID, p.ID, chatmodel.BackendClaude)
	for id, thread := range map[string]string{first.ID: "thread-first", second.ID: "thread-second"} {
		if err := s.SetNativeSession(id, thread); err != nil {
			t.Fatal(err)
		}
	}
	entered, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	source := &nativePinSource{
		sessions: []agent.LocalSession{{ID: "thread-first", Directory: p.Path}, {ID: "thread-second", Directory: p.Path}},
		writeID:  "thread-first", writeEntered: entered, writeRelease: release,
	}
	s.localSources = map[chatmodel.Backend]agent.SessionLister{chatmodel.BackendCodex: source}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	on := true
	written := make(chan error, 1)
	go func() {
		_, err := s.changeSidebarPreferencesContext(ctx, owner.ID, SidebarPreferenceChange{ChatID: first.ID, Pinned: &on})
		written <- err
	}()
	select {
	case <-entered:
	case err := <-written:
		t.Fatalf("native pin did not reach provider: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("first native pin did not start")
	}
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := s.changeSidebarPreferencesContext(short, owner.ID, SidebarPreferenceChange{ChatID: second.ID, Pinned: &on}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("competing native write did not cancel while queued: %v", err)
	}
	personalResult := make(chan error, 1)
	go func() {
		_, err := s.ChangeSidebarPreferences(owner.ID, SidebarPreferenceChange{ChatID: personal.ID, Pinned: &on})
		if err == nil {
			_, err = s.UserNavigation(owner.ID)
		}
		personalResult <- err
	}()
	select {
	case err := <-personalResult:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("personal edit or navigation waited for the native queue")
	}
	stop()
	if err := <-written; !errors.Is(err, context.Canceled) {
		t.Fatalf("first pin was not cancelled: %v", err)
	}
}

func TestNativePinConfirmedEvenIfSQLiteProjectionFails(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "owner")
	p := testProject(t, s, owner)
	chat, _ := titleSessionFixture(t, s, chatmodel.BackendCodex, owner.ID, p.ID)
	source := &nativePinSource{sessions: []agent.LocalSession{{ID: chat.NativeSessionID, Directory: p.Path}}}
	s.localSources = map[chatmodel.Backend]agent.SessionLister{chat.Backend: source}
	if _, err := s.db.Exec(`CREATE TRIGGER deny_pin_projection BEFORE INSERT ON settings WHEN NEW.key LIKE 'sidebar:user:%' BEGIN SELECT RAISE(FAIL,'test projection failure'); END`); err != nil {
		t.Fatal(err)
	}
	on := true
	if _, err := s.ChangeSidebarPreferences(owner.ID, SidebarPreferenceChange{ChatID: chat.ID, Pinned: &on}); !errors.Is(err, errNativePinProjection) || !source.sessions[0].Pinned {
		t.Fatalf("successful native pin was reported as an ordinary failure: %v", err)
	}
	if _, err := s.db.Exec(`DROP TRIGGER deny_pin_projection`); err != nil {
		t.Fatal(err)
	}
	nav, err := s.UserNavigation(owner.ID)
	if err != nil || !slices.Equal(nav.Sidebar.Pinned, []string{chat.ID}) || source.writes != 1 {
		t.Fatalf("projection did not recover from confirmed native result: %+v writes=%d err=%v", nav.Sidebar, source.writes, err)
	}
}
