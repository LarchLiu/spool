package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	chatmodel "spool/internal/model"
	"spool/internal/taskflow"
)

const meetingDraftSchema = `
CREATE TABLE IF NOT EXISTS project_meeting_drafts (
 meeting_id TEXT NOT NULL REFERENCES project_meetings(id) ON DELETE CASCADE,
 notes_chat_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
 suggestion_index INTEGER NOT NULL CHECK(suggestion_index >= 0 AND suggestion_index < 12),
 item_id TEXT NOT NULL,
 PRIMARY KEY(meeting_id,notes_chat_id,suggestion_index)
);`

var (
	errMeetingDraftChanged    = errors.New("The meeting notes changed; review the current suggestions")
	errMeetingDraftSuggestion = errors.New("Meeting suggestion is unavailable")
	errMeetingDraftUnchecked  = errors.New("meeting draft suggestion needs verification")
)

type meetingDraftInput struct {
	ChatID      string `json:"notes_chat_id"`
	Index       *int   `json:"suggestion_index"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

type meetingDraftResult struct {
	ID string `json:"id"`
}

func (a *App) meetingDraft(w http.ResponseWriter, r *http.Request, user, projectID, meetingID string) {
	if r.Method != http.MethodPost {
		meetingMethodNotAllowed(w, "POST")
		return
	}
	var input meetingDraftInput
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 400<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || decoder.Decode(new(any)) != io.EOF || !chatmodel.ValidID(input.ChatID) ||
		input.Index == nil || *input.Index < 0 || *input.Index >= 12 {
		apiError(w, http.StatusBadRequest, "Invalid meeting draft request")
		return
	}
	input.Title, input.Description = strings.TrimSpace(input.Title), strings.TrimSpace(input.Description)
	if input.Title == "" || len(input.Title) > 640 || strings.ContainsAny(input.Title, "\x00\r\n") || len(input.Description) > 65536 || strings.ContainsRune(input.Description, '\x00') {
		apiError(w, http.StatusUnprocessableEntity, "Invalid item or size limit exceeded")
		return
	}
	id, err := a.saveMeetingDraft(r.Context(), user, projectID, meetingID, input)
	switch {
	case err == nil:
		apiJSON(w, http.StatusOK, meetingDraftResult{ID: id})
	case errors.Is(err, errMeetingDraftChanged):
		apiError(w, http.StatusConflict, err.Error())
	case errors.Is(err, errMeetingDraftSuggestion):
		apiError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, taskflow.ErrPlanningItemLimit):
		apiError(w, http.StatusUnprocessableEntity, "Project item limit reached")
	case errors.Is(err, taskflow.ErrPermission):
		taskResponse(w, nil, err)
	case errors.Is(err, errMeetingNotesHistory):
		meetingNotesError(w, err)
	default:
		meetingError(w, err)
	}
}

func (a *App) saveMeetingDraft(ctx context.Context, user, projectID, meetingID string, input meetingDraftInput) (string, error) {
	// Native history reads may themselves query SQLite; never do this while
	// holding the store's single database connection in a write transaction.
	var linked string
	if err := a.store.db.QueryRowContext(ctx, `SELECT COALESCE(notes_chat_id,'') FROM project_meetings WHERE id=? AND project_id=?`, meetingID, projectID).Scan(&linked); err != nil {
		return "", err
	}
	chat, ok := a.store.readableMeetingNotesChat(user, projectID, linked)
	if !ok {
		return "", sql.ErrNoRows
	}
	if linked != input.ChatID || chat.Status != chatmodel.StatusCompleted {
		return "", errMeetingDraftChanged
	}
	id, err := a.store.commitMeetingDraft(ctx, user, projectID, meetingID, input, false)
	if !errors.Is(err, errMeetingDraftUnchecked) {
		return id, err
	}
	_, suggestions, err := a.store.readMeetingNotesResult(ctx, chat)
	if err != nil {
		return "", err
	}
	if *input.Index >= len(suggestions) {
		return "", errMeetingDraftSuggestion
	}
	return a.store.commitMeetingDraft(ctx, user, projectID, meetingID, input, true)
}

func (s *Store) commitMeetingDraft(ctx context.Context, user, projectID, meetingID string, input meetingDraftInput, checkedSuggestion bool) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	access, err := readMeetingAccess(ctx, tx, user, projectID)
	if err != nil {
		return "", err
	}
	meeting, err := readMeetingRow(ctx, tx, access, projectID, meetingID)
	if err != nil {
		return "", err
	}
	if meeting.NotesChatID != input.ChatID {
		return "", errMeetingDraftChanged
	}
	var visible bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sessions s JOIN projects p ON p.id=s.project_id
		JOIN users owner ON owner.id=s.user_id JOIN project_plugin_chats plugin ON plugin.session_id=s.id
		WHERE s.id=? AND s.project_id=? AND plugin.plugin_id=? AND s.status=? AND owner.disabled=0
		AND `+visibleSessionSQL+` AND (s.user_id=? OR p.shared_chats=1 OR EXISTS(
			SELECT 1 FROM chat_collaborators WHERE session_id=s.id AND user_id=?)))`,
		input.ChatID, projectID, meetingNotesPlugin, chatmodel.StatusCompleted, user, user).Scan(&visible)
	if err != nil {
		return "", err
	}
	if !visible {
		return "", sql.ErrNoRows
	}
	if err := taskflow.CheckPlanningDraftAccess(ctx, tx, user, projectID, access.canRecord); err != nil {
		return "", err
	}
	var itemID string
	index := *input.Index
	err = tx.QueryRowContext(ctx, `SELECT item_id FROM project_meeting_drafts WHERE meeting_id=? AND notes_chat_id=? AND suggestion_index=?`, meetingID, input.ChatID, index).Scan(&itemID)
	if err == nil {
		return itemID, nil // First confirmation wins, even if its HTTP response was lost.
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if !checkedSuggestion {
		return "", errMeetingDraftUnchecked
	}
	itemID, err = taskflow.InsertPlanningDraft(ctx, tx, projectID, input.Title, input.Description)
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO project_meeting_drafts(meeting_id,notes_chat_id,suggestion_index,item_id) VALUES(?,?,?,?)`, meetingID, input.ChatID, index, itemID); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	s.changes.publish(changeNavigation)
	return itemID, nil
}

func (s *Store) savedMeetingDrafts(ctx context.Context, meetingID, chatID string) (map[int]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT suggestion_index,item_id FROM project_meeting_drafts WHERE meeting_id=? AND notes_chat_id=?`, meetingID, chatID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	saved := map[int]string{}
	for rows.Next() {
		var index int
		var itemID string
		if err := rows.Scan(&index, &itemID); err != nil {
			return nil, err
		}
		saved[index] = itemID
	}
	return saved, rows.Err()
}
