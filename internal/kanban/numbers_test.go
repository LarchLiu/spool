package kanban

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
)

func TestKanbanNumbersAcrossCreationPaths(t *testing.T) {
	s := newPlanningStore(t)
	first, err := s.SaveThread("owner", "project", Thread{Title: "First", Number: 999})
	if err != nil || first.Number != 1 {
		t.Fatalf("first: %+v %v", first, err)
	}
	other, err := s.SaveThread("owner", "other", Thread{Title: "Other"})
	if err != nil || other.Number != 1 {
		t.Fatalf("project scope: %+v %v", other, err)
	}
	first.Number = 777
	first.Deleted = true
	first, err = s.SaveThread("owner", "project", first)
	if err != nil || first.Number != 1 {
		t.Fatalf("immutable number: %+v %v", first, err)
	}
	extracted, err := s.ExtractThreads("owner", "project", ExtractThreads{RequestID: "one", Markdown: "- [ ] Second\n- [x] Third"})
	if err != nil || len(extracted) != 2 || extracted[0].Number != 2 || extracted[1].Number != 3 {
		t.Fatalf("extract/no reuse: %+v %v", extracted, err)
	}
	repeated, err := s.ExtractThreads("owner", "project", ExtractThreads{RequestID: "one", Markdown: "- [ ] Second\n- [x] Third"})
	if err != nil || repeated[0].Number != 2 {
		t.Fatalf("idempotence: %+v %v", repeated, err)
	}
	imported, err := s.Import("owner", "project", PlanningExport{Schema: 1, Items: []Thread{{ID: "import", Number: 1234, Title: "Imported"}}})
	if err != nil || len(imported.Items) != 1 || imported.Items[0].Number != 4 {
		t.Fatalf("import: %+v %v", imported, err)
	}
	tx, err := s.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	id, err := InsertPlanningDraft(context.Background(), tx, "project", "Meeting draft", "Requirement")
	if err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	draft, err := s.PlanningThread(t.Context(), "owner", "project", id)
	if err != nil || draft.Number != 5 {
		t.Fatalf("draft: %+v %v", draft, err)
	}
	// Parallel writers retain distinct numbers even when they share a project.
	var wg sync.WaitGroup
	numbers := make(chan int, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			thread, err := s.SaveThread("owner", "project", Thread{Title: "Concurrent"})
			if err != nil {
				t.Error(err)
				return
			}
			numbers <- thread.Number
		}()
	}
	wg.Wait()
	close(numbers)
	seen := map[int]bool{}
	for number := range numbers {
		if number < 6 || number > 13 || seen[number] {
			t.Fatalf("duplicate/out of range: %d", number)
		}
		seen[number] = true
	}
	if len(seen) != 8 {
		t.Fatalf("got %d numbers", len(seen))
	}
}

func TestKanbanNumberBackfillIsStable(t *testing.T) {
	s := newPlanningStore(t)
	for _, id := range []string{"b", "a"} {
		body, _ := json.Marshal(Thread{ID: id, Project: "project", Title: id, Deleted: id == "a", Number: 999})
		if _, err := s.DB.Exec(`INSERT INTO kanban_objects(kind,id,project_id,owner_id,version,body) VALUES('item',?,'project','',1,?)`, id, string(body)); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := InitializeNumbers(s.DB); err != nil {
			t.Fatal(err)
		}
	}
	var number int
	for i, id := range []string{"a", "b"} {
		if err := s.DB.QueryRow(`SELECT json_extract(body,'$.number') FROM kanban_objects WHERE id=?`, id).Scan(&number); err != nil || number != i+1 {
			t.Fatalf("backfill %s: %d %v", id, number, err)
		}
	}
	thread, err := s.SaveThread("owner", "project", Thread{Title: "After migration"})
	if err != nil || thread.Number != 3 {
		t.Fatalf("post backfill: %+v %v", thread, err)
	}
}
