package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"testing"

	"spool/internal/agent"
	"spool/internal/kanban"
	chatmodel "spool/internal/model"
)

func TestKanbanChatsListingDoesNotDiscoverNativeSessions(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	owner := testUser(t, s, "kanban-indexed")
	p := testProject(t, s, owner)
	p.SharedChats, p.SharedLocalChats = true, true
	if _, err := s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	thread, err := a.kanbanStore().SaveThread(owner.ID, p.ID, kanban.Thread{Title: "Indexed lookup"})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateKanbanChat(owner.ID, p.ID, chatmodel.BackendCodex, thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	s.localSources = map[chatmodel.Backend]agent.SessionLister{
		chatmodel.BackendCodex: agent.SessionListerFunc(func(context.Context, agent.ListSessionsOptions) ([]agent.LocalSession, error) {
			calls++
			return nil, nil
		}),
	}
	for range 2 {
		w := httptest.NewRecorder()
		a.kanbanThreadChats(w, localRequest("GET", "/", nil), owner.ID, p.ID, thread.ID)
		var page kanban.Page[chatmodel.Session]
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != 200 || len(page.Items) != 1 || page.Items[0].ID != chat.ID {
			t.Fatalf("related listing: %d %s (%v)", w.Code, w.Body.String(), err)
		}
	}
	if calls != 0 {
		t.Fatalf("metadata lookup started provider discovery %d times", calls)
	}
}

func TestKanbanChatsListingVisibilityAndCapabilities(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	owner, viewer, disabled := testUser(t, s, "kanban-author"), testUser(t, s, "kanban-reader"), testUser(t, s, "kanban-disabled")
	p := testProject(t, s, owner, viewer, disabled)
	p.MemberOwnAccess = map[string]string{viewer.ID: "read-only"}
	p.MemberAccess = map[string]string{viewer.ID: "read-only"}
	if _, err := s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	board := &kanban.Store{DB: s.db, Access: s}
	thread, err := board.SaveThread(owner.ID, p.ID, kanban.Thread{Title: "Visibility"})
	if err != nil {
		t.Fatal(err)
	}
	create := func(user string) chatmodel.Session {
		t.Helper()
		chat, err := s.CreateKanbanChat(user, p.ID, chatmodel.BackendCodex, thread.ID)
		if err != nil {
			t.Fatal(err)
		}
		return chat
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Create before applying the viewer's read-only policy to their own chat.
	own := create(owner.ID)
	collaborative := create(owner.ID)
	exec(`INSERT INTO chat_collaborators VALUES(?,?)`, collaborative.ID, viewer.ID)
	exec(`UPDATE sessions SET user_id=? WHERE id=?`, viewer.ID, own.ID)
	shared := create(owner.ID)
	plugin := create(owner.ID)
	exec(`INSERT INTO project_plugin_chats VALUES(?,'kanban')`, plugin.ID)
	delegated := create(owner.ID)
	exec(`INSERT INTO local_delegation_chats VALUES(?,?,?)`, delegated.ID, own.ID, owner.ID)
	inactive := create(disabled.ID)
	exec(`UPDATE users SET disabled=1 WHERE id=?`, disabled.ID)
	archived := create(owner.ID)
	exec(`UPDATE sessions SET native_session_id='archived-native' WHERE id=?`, archived.ID)
	s.nativeMu.Lock()
	s.nativeSessions = map[string]agent.LocalSession{"codex:archived-native": {Archived: true}}
	s.nativeMu.Unlock()
	local := create(owner.ID)
	exec(`UPDATE sessions SET user_id=NULL,native_session_id='shared-native' WHERE id=?`, local.ID)
	exec(`INSERT INTO local_sessions VALUES(?,1,?)`, local.ID, p.Path)
	stale := create(owner.ID)
	exec(`INSERT INTO local_sessions VALUES(?,0,?)`, stale.ID, p.Path)
	unrelated, err := s.CreateChat(owner.ID, p.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	for _, sharing := range []struct{ project, local bool }{{false, false}, {true, false}, {true, true}} {
		p.SharedChats, p.SharedLocalChats = sharing.project, sharing.local
		if _, err := s.SaveProject(p); err != nil {
			t.Fatal(err)
		}
		page, err := s.kanbanChatsPage(context.Background(), viewer.ID, p.ID, thread.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		want := []string{own.ID, collaborative.ID}
		if sharing.project {
			want = append(want, shared.ID)
		}
		if sharing.local {
			want = append(want, local.ID)
		}
		var got []string
		for _, chat := range page.Items {
			got = append(got, chat.ID)
			control := chat.ID == collaborative.ID
			participants := 1
			if chat.LocalSession {
				participants = 0
			}
			if chat.NativeSessionID != "" || !slices.Contains(chat.KanbanThreadIDs, thread.ID) || len(chat.Participants) != participants || chat.CanControl == nil || *chat.CanControl != control || chat.CanEdit == nil || *chat.CanEdit != control {
				t.Fatalf("incorrect metadata/capabilities: %+v", chat)
			}
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("sharing=%+v: got %v want %v (disabled=%s)", sharing, got, want, inactive.ID)
		}
		for _, cursor := range []string{unrelated.ID, plugin.ID, delegated.ID, archived.ID, stale.ID, "missing"} {
			page, err := s.kanbanChatsPage(context.Background(), viewer.ID, p.ID, thread.ID, cursor)
			if err != nil || len(page.Items) != 0 || page.Next != "" {
				t.Fatalf("unavailable cursor returned chats: %+v %v", page, err)
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.kanbanChatsPage(ctx, owner.ID, p.ID, thread.ID, ""); err == nil {
		t.Fatal("canceled request returned a successful page")
	}
}

func TestKanbanChatsListingPagination(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := testUser(t, s, "kanban-paged")
	p := testProject(t, s, u)
	// Bulk fixture writes keep the pagination test independent of chat creation.
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i := range 205 {
		id := fmt.Sprintf("related-%03d", i)
		if _, err := tx.Exec(`INSERT INTO sessions(id,user_id,project_id,title,backend,status,created_at,updated_at) VALUES(?,?,?,?,'codex','ready',1,?)`, id, u.ID, p.ID, id, i/2); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO kanban_item_chats VALUES(?,'paged',?)`, p.ID, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var chats []chatmodel.Session
	after := ""
	for _, size := range []int{100, 100, 5} {
		page, err := s.kanbanChatsPage(context.Background(), u.ID, p.ID, "paged", after)
		if err != nil || len(page.Items) != size {
			t.Fatalf("page: %d want %d, %v", len(page.Items), size, err)
		}
		if size == 100 && page.Next != page.Items[99].ID || size == 5 && page.Next != "" {
			t.Fatalf("wrong next cursor: %q", page.Next)
		}
		chats = append(chats, page.Items...)
		after = page.Next
	}
	seen := map[string]bool{}
	for i, chat := range chats {
		if seen[chat.ID] {
			t.Fatalf("duplicate chat across pages: %s", chat.ID)
		}
		seen[chat.ID] = true
		if i > 0 && (chat.UpdatedAt > chats[i-1].UpdatedAt || chat.UpdatedAt == chats[i-1].UpdatedAt && chat.ID < chats[i-1].ID) {
			t.Fatal("chat ordering changed across pages")
		}
	}
}

// Compare a project-wide listing with an indexed thread lookup for the same three
// linked chats. Provider discovery is idle, isolating database/projection cost.
func BenchmarkKanbanChatsListing(b *testing.B) {
	for _, count := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprintf("project-%d", count), func(b *testing.B) {
			s, err := openTestStore(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = s.Close() })
			for _, query := range []string{
				`INSERT INTO users VALUES('owner','owner','owner','',0,1)`,
				`INSERT INTO projects VALUES('project','project','/fixture',0,0,1)`,
				`INSERT INTO project_members VALUES('project','owner')`,
				fmt.Sprintf(`WITH RECURSIVE n(v) AS (VALUES(1) UNION ALL SELECT v+1 FROM n WHERE v<%d)
				INSERT INTO sessions(id,user_id,project_id,title,backend,status,created_at,updated_at)
				SELECT printf('chat-%%06d',v),'owner','project','Chat','codex','ready',1,v FROM n`, count),
				`INSERT INTO kanban_item_chats SELECT 'project','item',id FROM sessions ORDER BY id LIMIT 3`,
			} {
				if _, err := s.db.Exec(query); err != nil {
					b.Fatal(err)
				}
			}
			b.Run("project-list-and-filter", func(b *testing.B) {
				for b.Loop() {
					chats, err := s.UserSessions("owner", "project")
					if err != nil {
						b.Fatal(err)
					}
					found := 0
					for _, chat := range chats {
						if slices.Contains(chat.KanbanThreadIDs, "item") {
							s.setChatCapabilities(&chat, "owner")
							found++
						}
					}
					if found != 3 {
						b.Fatalf("related chats: %d", found)
					}
				}
			})
			b.Run("related-index", func(b *testing.B) {
				for b.Loop() {
					page, err := s.kanbanChatsPage(context.Background(), "owner", "project", "item", "")
					if err != nil || len(page.Items) != 3 {
						b.Fatalf("related chats: %d %v", len(page.Items), err)
					}
				}
			})
		})
	}
}
