package workspace

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"spool/internal/kanban"
	chatmodel "spool/internal/model"
)

func TestQueuedDeletedKanbanReferenceDoesNotBlockLaterMessages(t *testing.T) {
	t.Parallel()
	f := newQueueFixture(t, chatmodel.BackendCodex)
	board := f.app.kanbanStore()
	thread, err := board.SaveThread(f.chat.UserID, f.chat.ProjectID, kanban.Thread{Title: "Temporary card"})
	if err != nil {
		t.Fatal(err)
	}
	f.run(t, "steer-wait")
	queued := f.post(t, "messages", map[string]any{"message": "Use #1", "delivery": "queue", "kanban_item_ids": []string{thread.ID}}, http.StatusAccepted)
	id := queued.Queued[0].ID
	if !slices.Equal(queued.Queued[0].KanbanThreadIDs, []string{thread.ID}) {
		t.Fatalf("queue lost explicit selections: %+v", queued.Queued)
	}
	if draft, ok := f.app.queuedDraft(f.chat.ID, id); !ok || len(draft.KanbanThreads) != 1 || draft.KanbanThreads[0].ID != thread.ID {
		t.Fatalf("editing the queued draft lost its selection: %+v", draft)
	}
	f.post(t, "messages", map[string]string{"message": "Run the next message", "delivery": "queue"}, http.StatusAccepted)
	thread.Deleted = true
	if _, err := board.SaveThread(f.chat.UserID, f.chat.ProjectID, thread); err != nil {
		t.Fatal(err)
	}
	f.post(t, "messages", map[string]string{"message": "Finish", "delivery": "steer"}, http.StatusAccepted)
	done := f.settled(t, 2)
	if !slices.Contains(messageTexts(done), "user:Run the next message") {
		t.Fatalf("the valid message did not start: %q", messageTexts(done))
	}
	if len(done.Queued) != 1 || done.Queued[0].ID != id || !strings.Contains(done.Queued[0].SendError, "#1") {
		t.Fatalf("failed entry is not visible: %+v", done.Queued)
	}
	f.post(t, "queue", map[string]string{"id": id, "action": "draft"}, http.StatusOK)
	edited := f.post(t, "queue", map[string]string{"id": id, "action": "edit"}, http.StatusOK)
	if len(edited.Queued) != 0 {
		t.Fatalf("failed entry could not be edited: %+v", edited.Queued)
	}
}

func TestKanbanSteeringReservesCapacityUntilConsumption(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	owner := testUser(t, s, "kanban-steer-reservation")
	project := testProject(t, s, owner)
	board := &kanban.Store{DB: s.db, Access: s}
	items := make([]kanban.Thread, maxChatKanbanThreads+2)
	for i := range items {
		thread, err := board.SaveThread(owner.ID, project.ID, kanban.Thread{Title: fmt.Sprintf("Requirement %d", i+1)})
		if err != nil {
			t.Fatal(err)
		}
		items[i] = thread
	}
	chat, err := s.CreateChat(owner.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	var refs, ids []string
	for _, thread := range items[:maxChatKanbanThreads-1] {
		refs = append(refs, fmt.Sprintf("#%d", thread.Number))
		ids = append(ids, thread.ID)
	}
	turn, err := s.beginSubmittedTurn(t.Context(), chat.ID, chat.Backend, messageInput{Message: strings.Join(refs, " "), KanbanThreadIDs: ids, kanbanReferences: true})
	if err != nil {
		t.Fatal(err)
	}
	reserve := func(id string, number int) (string, error) {
		message := messageInput{Message: fmt.Sprintf("Use #%d", number), KanbanThreadIDs: []string{items[number-1].ID}, kanbanReferences: true}
		return s.recordSteeringInput(t.Context(), chat, turn.ID, id, owner.ID, steeringParts(message, nil, 1), message)
	}
	if prefix, err := reserve("first", 20); err != nil || !strings.Contains(prefix, items[19].ID) {
		t.Fatalf("missing reserved context: %q, %v", prefix, err)
	}
	if _, err := reserve("duplicate", 20); err != nil {
		t.Fatalf("the same card should use only one slot: %v", err)
	}
	if _, err := reserve("second", 21); !errors.Is(err, errKanbanReferenceLimit) {
		t.Fatalf("overlapping inputs reserved the same slot: %v", err)
	}
	chat, _ = s.getSession(chat.ID)
	if len(chat.KanbanThreadIDs) != 19 {
		t.Fatalf("unconsumed input created links: %v", chat.KanbanThreadIDs)
	}
	if err := s.settleInputActor(chat.ID, "first", "", false, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := reserve("second", 21); !errors.Is(err, errKanbanReferenceLimit) {
		t.Fatalf("rejecting one duplicate released the remaining reservation: %v", err)
	}
	if err := s.settleInputActor(chat.ID, "duplicate", "", false, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := reserve("second", 21); err != nil {
		t.Fatalf("rejection did not release the slot: %v", err)
	}
	if err := s.settleInputActor(chat.ID, "second", "native-second", true, 1); err != nil {
		t.Fatal(err)
	}
	chat, _ = s.getSession(chat.ID)
	if len(chat.KanbanThreadIDs) != 20 || !slices.Contains(chat.KanbanThreadIDs, items[20].ID) {
		t.Fatalf("consumption did not commit the reserved item: %v", chat.KanbanThreadIDs)
	}
	items[0].Deleted = true
	if _, err := board.SaveThread(owner.ID, project.ID, items[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := reserve("replace-deleted", 22); err != nil {
		t.Fatalf("deleting a linked card did not free a slot: %v", err)
	}
	if err := s.settleInputActor(chat.ID, "replace-deleted", "native-replacement", true, 1); err != nil {
		t.Fatal(err)
	}
	chat, _ = s.getSession(chat.ID)
	if len(chat.KanbanThreadIDs) != 20 || slices.Contains(chat.KanbanThreadIDs, items[0].ID) || !slices.Contains(chat.KanbanThreadIDs, items[21].ID) {
		t.Fatalf("deleted card was not replaced: %v", chat.KanbanThreadIDs)
	}
}
