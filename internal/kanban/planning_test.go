package kanban

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

type planningAccess struct{}

func (planningAccess) CanAccessProject(user, project string) bool {
	return (user == "owner" || user == "viewer") && (project == "project" || project == "other")
}
func (planningAccess) CanCreateChat(user, project string) bool {
	return user == "owner" && (project == "project" || project == "other")
}

func newPlanningStore(t *testing.T) *Store {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(Schema); err != nil {
		t.Fatal(err)
	}
	return &Store{DB: db, Access: planningAccess{}}
}

func TestPlanningCollectionsViewsAndTransfer(t *testing.T) {
	s := newPlanningStore(t)
	collection, err := s.SaveCollection("owner", "project", Collection{Name: "Release"})
	if err != nil {
		t.Fatal(err)
	}
	card, err := s.SaveThread("owner", "project", Thread{Title: "Ship release", Status: "ready", Collections: []string{collection.ID}, Assignee: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	copy, err := s.CopyCollection("owner", "project", collection.ID, collection.Version)
	if err != nil {
		t.Fatal(err)
	}
	board, err := s.Board("viewer", "project")
	if err != nil || len(board.Items) != 1 || len(board.Items[0].Collections) != 2 || board.CanEdit || !contains(board.Items[0].Collections, copy.ID) {
		t.Fatalf("collection copy duplicated or lost the card: %+v, %v", board, err)
	}
	if _, err := s.SaveThread("viewer", "project", Thread{Title: "Forbidden"}); !errors.Is(err, ErrPermission) {
		t.Fatalf("viewer write = %v", err)
	}
	if _, err := s.SaveView("viewer", "project", View{Name: "My table", Type: "table", SchemaVersion: 1, Columns: []string{"title", "status"}, Collections: []string{collection.ID}, Order: []string{card.ID}}); err != nil {
		t.Fatal(err)
	}
	ownerBoard, err := s.Board("owner", "project")
	if err != nil || len(ownerBoard.Views) != 0 {
		t.Fatalf("personal view leaked to another member: %+v, %v", ownerBoard, err)
	}
	export, err := s.Export("viewer", "project")
	if err != nil || len(export.Views) != 1 {
		t.Fatalf("export = %+v, %v", export, err)
	}
	payload, err := json.Marshal(export)
	if err != nil {
		t.Fatal(err)
	}
	var input PlanningExport
	decoder := json.NewDecoder(strings.NewReader(string(payload)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		t.Fatal(err)
	}
	imported, err := s.Import("owner", "project", input)
	if err != nil || len(imported.Items) != 1 || len(imported.Collections) != 2 || len(imported.Views) != 1 {
		t.Fatalf("current export import = %+v, %v", imported, err)
	}
	if imported.Items[0].ID == card.ID || imported.Items[0].Status != "draft" || imported.Items[0].Assignee != "" || len(imported.Views[0].Columns) != 2 || imported.Views[0].Order[0] != imported.Items[0].ID || imported.Items[0].Collections[0] == collection.ID {
		t.Fatalf("import did not remap planning identities: %+v", imported)
	}
	page, err := s.PlanningThreadsPage(t.Context(), "owner", "project", "", "", 1)
	if err != nil || len(page.Items) != 1 || page.Next == "" {
		t.Fatalf("first page = %+v, %v", page, err)
	}
	next, err := s.PlanningThreadsPage(t.Context(), "owner", "project", page.Next, "", 1)
	if err != nil || len(next.Items) != 1 || next.Next != "" || next.Items[0].ID == page.Items[0].ID {
		t.Fatalf("next page = %+v, %v", next, err)
	}
}

func TestPlanningImportValidatesCurrentFormat(t *testing.T) {
	for _, payload := range []string{
		`{"schema_version":1,"items":[{"id":"card","title":"Card","task_id":"link"}]}`,
		`{"schema_version":1,"unknown":true}`,
	} {
		var input PlanningExport
		decoder := json.NewDecoder(strings.NewReader(payload))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err == nil {
			t.Fatalf("accepted an unknown field in %s", payload)
		}
	}
	s := newPlanningStore(t)
	if _, err := s.Import("owner", "project", PlanningExport{Schema: 1, Views: []View{{
		Name: "Table", Type: "table", SchemaVersion: 1, Columns: []string{"title", "task"},
	}}}); err == nil {
		t.Fatal("accepted an unsupported view column")
	}
}

func insertMeetingDraft(t *testing.T, s *Store) (string, error) {
	t.Helper()
	ctx := t.Context()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	key, err := InsertPlanningDraft(ctx, tx, "project", "Meeting follow-up", "Write the summary")
	if err != nil {
		return "", err
	}
	return key, tx.Commit()
}

func saveCodeModeThread(t *testing.T, s *Store) (Thread, error) {
	t.Helper()
	return s.SaveThreadContext(t.Context(), "owner", "project", Thread{Title: "Code Mode card"}, WriteAuthorization{
		Check: func(context.Context, *sql.Tx) error { return nil },
	})
}

func TestPlanningCardsEncodeEmptyLists(t *testing.T) {
	s := newPlanningStore(t)
	meeting, err := insertMeetingDraft(t, s)
	if err != nil {
		t.Fatal(err)
	}
	codeMode, err := saveCodeModeThread(t, s)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := s.SaveCollection("owner", "project", Collection{Name: "Release"})
	if err != nil {
		t.Fatal(err)
	}
	labeled, err := s.SaveThread("owner", "project", Thread{Title: "Manual card", Labels: []string{"urgent"}, Collections: []string{collection.ID}})
	if err != nil {
		t.Fatal(err)
	}

	checkLists := func(t *testing.T, cards map[string]map[string]json.RawMessage) {
		t.Helper()
		for _, key := range []string{meeting, codeMode.ID} {
			if string(cards[key]["labels"]) != "[]" || string(cards[key]["collections"]) != "[]" {
				t.Fatalf("non-array card lists: %s", cards[key])
			}
		}
		if string(cards[labeled.ID]["labels"]) != `["urgent"]` || string(cards[labeled.ID]["collections"]) != `["`+collection.ID+`"]` {
			t.Fatalf("populated lists did not round trip: %s", cards[labeled.ID])
		}
	}
	for _, read := range []struct {
		name string
		read func() (any, error)
	}{
		{"board", func() (any, error) { return s.Board("viewer", "project") }},
		{"page", func() (any, error) { return s.PlanningThreadsPage(t.Context(), "viewer", "project", "", "", 10) }},
		{"export", func() (any, error) { return s.Export("viewer", "project") }},
	} {
		t.Run(read.name, func(t *testing.T) {
			value, err := read.read()
			if err != nil {
				t.Fatal(err)
			}
			body, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			var response struct {
				Items []map[string]json.RawMessage `json:"items"`
			}
			if err := json.Unmarshal(body, &response); err != nil {
				t.Fatal(err)
			}
			cards := map[string]map[string]json.RawMessage{}
			for _, card := range response.Items {
				var key string
				if err := json.Unmarshal(card["id"], &key); err != nil {
					t.Fatal(err)
				}
				cards[key] = card
			}
			checkLists(t, cards)
		})
	}
}

func TestDeletingCollectionUpdatesPersonalViews(t *testing.T) {
	s := newPlanningStore(t)
	makeCollection := func(name string) Collection {
		t.Helper()
		c, err := s.SaveCollection("owner", "project", Collection{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	removed, first, second := makeCollection("Removed"), makeCollection("First"), makeCollection("Second")
	card, err := s.SaveThread("owner", "project", Thread{Title: "Card", Collections: []string{removed.ID, second.ID}})
	if err != nil {
		t.Fatal(err)
	}
	makeView := func(user, project string, refs []string) View {
		t.Helper()
		v, err := s.SaveView(user, project, View{
			Name: "My table", Type: "table", SchemaVersion: 1, Collections: refs,
			Search: "card", Priority: "P2", Order: []string{card.ID}, Columns: []string{"title"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	owner := makeView("owner", "project", []string{second.ID, removed.ID, first.ID, removed.ID})
	viewer := makeView("viewer", "project", []string{removed.ID})
	unchanged := makeView("viewer", "project", []string{first.ID})
	other := makeView("viewer", "other", []string{})
	deleted := makeView("owner", "project", []string{removed.ID})
	deleted.Deleted = true
	deleted, err = s.SaveView("owner", "project", deleted)
	if err != nil {
		t.Fatal(err)
	}

	removed.Deleted = true
	if _, err := s.SaveCollection("owner", "project", removed); err != nil {
		t.Fatal(err)
	}
	readViews := func(user, project string) map[string]View {
		t.Helper()
		board, err := s.Board(user, project)
		if err != nil {
			t.Fatal(err)
		}
		views := map[string]View{}
		for _, v := range board.Views {
			views[v.ID] = v
		}
		return views
	}
	got := readViews("owner", "project")[owner.ID]
	if !slices.Equal(got.Collections, []string{second.ID, first.ID}) || got.Version != owner.Version+1 || got.Search != owner.Search || got.Priority != owner.Priority || !slices.Equal(got.Order, owner.Order) {
		t.Fatalf("owner view = %+v", got)
	}
	viewerViews := readViews("viewer", "project")
	got = viewerViews[viewer.ID]
	if got.Collections == nil || len(got.Collections) != 0 || got.Version != viewer.Version+1 {
		t.Fatalf("viewer view did not clear its sole filter: %+v", got)
	}
	if viewerViews[unchanged.ID].Version != unchanged.Version || readViews("viewer", "other")[other.ID].Version != other.Version {
		t.Fatal("an unaffected view was modified")
	}
	// Restoring a deleted view at its new version must not require a stale filter.
	deleted.Deleted = false
	deleted.Collections = []string{}
	if _, err := s.SaveView("owner", "project", deleted); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale deleted view was not updated: %v", err)
	}
	deleted.Version++
	if _, err := s.SaveView("owner", "project", deleted); err != nil {
		t.Fatal(err)
	}
	owner.Collections = []string{first.ID}
	if _, err := s.SaveView("owner", "project", owner); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale edit overwrote collection cleanup: %v", err)
	}
	card, err = s.PlanningThread(t.Context(), "owner", "project", card.ID)
	if err != nil || !slices.Equal(card.Collections, []string{second.ID}) || card.Version != 2 || card.ContentVersion != 1 {
		t.Fatalf("card references = %+v, %v", card, err)
	}

	for _, user := range []string{"owner", "viewer"} {
		export, err := s.Export(user, "project")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Import("owner", "other", export); err != nil {
			t.Fatalf("%s export could not be imported after collection deletion: %v", user, err)
		}
	}
}

func TestSaveViewConcurrentWithCollectionDeletion(t *testing.T) {
	s := newPlanningStore(t)
	for range 20 {
		collection, err := s.SaveCollection("owner", "project", Collection{Name: "To be deleted"})
		if err != nil {
			t.Fatal(err)
		}
		collection.Deleted = true
		start := make(chan struct{})
		deleted := make(chan error, 1)
		go func() {
			<-start
			_, err := s.SaveCollection("owner", "project", collection)
			deleted <- err
		}()
		close(start)
		view, saveErr := s.SaveView("viewer", "project", View{
			Name: "Personal view", Type: "kanban", SchemaVersion: 1, Collections: []string{collection.ID},
		})
		if err := <-deleted; err != nil {
			t.Fatal(err)
		}
		if saveErr != nil && !errors.Is(saveErr, ErrNotFound) {
			t.Fatal(saveErr)
		}
		board, err := s.Board("viewer", "project")
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, v := range board.Views {
			if v.ID == view.ID {
				found = true
				if len(v.Collections) != 0 || v.Version != view.Version+1 {
					t.Fatalf("concurrently saved view kept a deleted collection: %+v", v)
				}
			}
		}
		if found != (saveErr == nil) {
			t.Fatalf("save result %v did not match stored view %q", saveErr, view.ID)
		}
	}
}

func TestPlanningThreadCapacityAcrossCreationPaths(t *testing.T) {
	s := newPlanningStore(t)
	// Seed a nearly full board with archived threads. They still count unless deleted.
	if _, err := s.DB.Exec(`WITH RECURSIVE cards(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM cards WHERE n<?)
		INSERT INTO kanban_objects (kind,id,project_id,owner_id,version,body)
		SELECT 'item','seed-'||n,'project','',1,json_object('id','seed-'||n,'project_id','project','version',1,
			'content_version',1,'title','Seed card','status','draft','archived',json('true')) FROM cards`, maxPlanningThreads-1); err != nil {
		t.Fatal(err)
	}
	tombstone, err := s.SaveThread("owner", "project", Thread{Title: "Soft deleted", Deleted: true})
	if err != nil {
		t.Fatal(err)
	}
	paths := []struct {
		name   string
		create func(t *testing.T) (Thread, error)
	}{
		{"manual", func(t *testing.T) (Thread, error) {
			return s.SaveThread("owner", "project", Thread{Title: "Manual card"})
		}},
		{"Code Mode", func(t *testing.T) (Thread, error) { return saveCodeModeThread(t, s) }},
		{"meeting", func(t *testing.T) (Thread, error) {
			key, err := insertMeetingDraft(t, s)
			if err != nil {
				return Thread{}, err
			}
			return s.PlanningThread(t.Context(), "owner", "project", key)
		}},
		{"checklist", func(t *testing.T) (Thread, error) {
			items, err := s.ExtractThreads("owner", "project", ExtractThreads{RequestID: id(), Markdown: "- [ ] Follow-up"})
			if err != nil {
				return Thread{}, err
			}
			return items[0], nil
		}},
		{"import", func(t *testing.T) (Thread, error) {
			out, err := s.Import("owner", "project", PlanningExport{Schema: 1, Items: []Thread{{ID: "card", Title: "Imported", Deleted: true}}})
			if err != nil {
				return Thread{}, err
			}
			return out.Items[0], nil
		}},
	}
	for _, path := range paths {
		t.Run(path.name, func(t *testing.T) {
			created, err := path.create(t)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := path.create(t); !errors.Is(err, ErrPlanningThreadLimit) {
				t.Fatalf("creation at capacity = %v", err)
			}
			restore := tombstone
			restore.Deleted = false
			if _, err := s.SaveThread("owner", "project", restore); !errors.Is(err, ErrPlanningThreadLimit) {
				t.Fatalf("restoration at capacity = %v", err)
			}
			created.Title = "Edit at capacity"
			created, err = s.SaveThread("owner", "project", created)
			if err != nil {
				t.Fatal(err)
			}
			created.Deleted = true
			if _, err := s.SaveThread("owner", "project", created); err != nil {
				t.Fatal(err)
			}
			restore, err = s.SaveThread("owner", "project", restore)
			if err != nil {
				t.Fatal(err)
			}
			restore.Deleted = true
			tombstone, err = s.SaveThread("owner", "project", restore)
			if err != nil {
				t.Fatal(err)
			}
		})
	}
	if _, err := s.ExtractThreads("owner", "project", ExtractThreads{RequestID: id(), Markdown: "- [ ] One\n- [ ] Two"}); !errors.Is(err, ErrPlanningThreadLimit) {
		t.Fatalf("checklist batch exceeding available capacity = %v", err)
	}
	if _, err := s.Import("owner", "project", PlanningExport{Schema: 1, Items: []Thread{{ID: "one", Title: "One"}, {ID: "two", Title: "Two"}}}); !errors.Is(err, ErrPlanningThreadLimit) {
		t.Fatalf("import batch exceeding available capacity = %v", err)
	}
	board, err := s.Board("viewer", "project")
	if err != nil || len(board.Items) != maxPlanningThreads-1 {
		t.Fatalf("visible cards after rejected batches = %d, %v", len(board.Items), err)
	}
}
