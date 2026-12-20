package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"spool/internal/asr"
	chatmodel "spool/internal/model"
)

const meetingDialogueSchema = `
CREATE TABLE IF NOT EXISTS project_meeting_dialogue (
 meeting_id TEXT PRIMARY KEY REFERENCES project_meetings(id) ON DELETE CASCADE,
 speaker_count INTEGER NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('pending','running','complete','failed')),
 lease TEXT NOT NULL DEFAULT '',
 ready_at INTEGER NOT NULL DEFAULT 0,
 attempts INTEGER NOT NULL DEFAULT 0,
 revision INTEGER NOT NULL DEFAULT 0,
 request_user TEXT NOT NULL DEFAULT '',
 backend TEXT NOT NULL DEFAULT '',
 model TEXT NOT NULL DEFAULT '',
 reasoning_effort TEXT NOT NULL DEFAULT '',
 review_pending INTEGER NOT NULL DEFAULT 0,
 detected_speaker_count INTEGER NOT NULL DEFAULT 0,
 stalled_since INTEGER NOT NULL DEFAULT 0,
 request_names TEXT NOT NULL DEFAULT '',
 from_chat INTEGER NOT NULL DEFAULT 0,
 meeting_receiver TEXT NOT NULL DEFAULT '',
 config_options TEXT NOT NULL DEFAULT '{}',
 config_fingerprint TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS project_meeting_dialogue_lines (
 meeting_id TEXT NOT NULL REFERENCES project_meeting_dialogue(meeting_id) ON DELETE CASCADE,
 idx INTEGER NOT NULL,
 start_ms INTEGER NOT NULL,
 end_ms INTEGER NOT NULL,
 text TEXT NOT NULL,
 speaker INTEGER NOT NULL,
 corrected_speaker INTEGER,
 PRIMARY KEY (meeting_id,idx)
);
CREATE TABLE IF NOT EXISTS project_meeting_dialogue_names (
 meeting_id TEXT PRIMARY KEY REFERENCES project_meeting_dialogue(meeting_id) ON DELETE CASCADE,
 names TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS project_meeting_dialogue_progress (
 meeting_id TEXT PRIMARY KEY REFERENCES project_meeting_dialogue(meeting_id) ON DELETE CASCADE,
 clusters TEXT NOT NULL,
 next_window INTEGER NOT NULL DEFAULT 0,
 line_count INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS project_meeting_dialogue_acoustics (
 meeting_id TEXT NOT NULL REFERENCES project_meeting_dialogue(meeting_id) ON DELETE CASCADE,
 window_idx INTEGER NOT NULL,
 fingerprint TEXT NOT NULL DEFAULT '',
 payload TEXT NOT NULL,
 PRIMARY KEY(meeting_id,window_idx)
);`

func migrateMeetingDialogueSchema(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, column := range []struct{ name, definition string }{
		{"detected_speaker_count", "INTEGER NOT NULL DEFAULT 0"},
		{"request_names", "TEXT NOT NULL DEFAULT ''"},
		{"stalled_since", "INTEGER NOT NULL DEFAULT 0"},
		{"from_chat", "INTEGER NOT NULL DEFAULT 0"},
		{"meeting_receiver", "TEXT NOT NULL DEFAULT ''"},
		{"config_options", "TEXT NOT NULL DEFAULT '{}'"},
		{"config_fingerprint", "TEXT NOT NULL DEFAULT ''"},
	} {
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('project_meeting_dialogue') WHERE name=?)`, column.name).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		if _, err := tx.Exec(`ALTER TABLE project_meeting_dialogue ADD COLUMN ` + column.name + ` ` + column.definition); err != nil {
			return err
		}
		if column.name == "request_names" {
			if _, err := tx.Exec(`UPDATE project_meeting_dialogue SET request_names=COALESCE((SELECT names FROM project_meeting_dialogue_names n WHERE n.meeting_id=project_meeting_dialogue.meeting_id),'[]')`); err != nil {
				return err
			}
		}
		if column.name == "stalled_since" {
			// 旧版没有续约，重启后直接回收原来长达 41 分钟的租约。
			if _, err := tx.Exec(`UPDATE project_meeting_dialogue SET status='pending',lease='',ready_at=0 WHERE status='running'`); err != nil {
				return err
			}
		}
	}
	var hasFingerprint bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('project_meeting_dialogue_acoustics') WHERE name='fingerprint')`).Scan(&hasFingerprint); err != nil {
		return err
	}
	if !hasFingerprint {
		// Old acoustic vectors have no provenance; they cannot be compared with new ones.
		if _, err := tx.Exec(`ALTER TABLE project_meeting_dialogue_acoustics ADD COLUMN fingerprint TEXT NOT NULL DEFAULT '';
		 DELETE FROM project_meeting_dialogue_acoustics`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const (
	meetingDialoguePassTimeout = asr.DialogueTimeout + 15*time.Minute
	meetingDialogueAttempts    = 3
	meetingDialoguePageSize    = 100
	meetingDialogueMaxWindows  = 10000
	meetingDialogueMaxLines    = 10000
	meetingDialogueNameLimit   = 80
	meetingDialogueBodyLimit   = 16 * 1024
)

var (
	errMeetingDialogueUnavailable = errors.New("Dialogue generation is unavailable for this recording")
	errMeetingDialogueConflict    = errors.New("A dialogue was already requested with different settings or speaker names")
	errMeetingDialogueNames       = errors.New("Invalid dialogue speaker names")
	errMeetingDialogueLease       = errors.New("meeting dialogue is no longer eligible or leased by this worker")
)

type meetingDialogueLine struct {
	ID              int    `json:"id"`
	StartMs         int    `json:"start_ms"`
	EndMs           int    `json:"end_ms"`
	Text            string `json:"text"`
	Speaker         int    `json:"speaker"`
	OriginalSpeaker int    `json:"original_speaker"`
}

type meetingDialogueView struct {
	Status              string                        `json:"status"`
	CanGenerate         bool                          `json:"can_generate"`
	CanEditSpeakerNames bool                          `json:"can_edit_speaker_names"`
	MaxSpeakers         int                           `json:"max_speakers"`
	MaxDurationMs       int                           `json:"max_duration_ms"`
	SpeakerCount        int                           `json:"speaker_count,omitempty"`
	RequestedSpeakers   int                           `json:"requested_speaker_count,omitempty"`
	DetectedSpeakers    int                           `json:"detected_speaker_count,omitempty"`
	SpeakerNames        []string                      `json:"speaker_names,omitempty"`
	Revision            int                           `json:"revision"`
	Segments            []meetingDialogueLine         `json:"segments"`
	Next                int                           `json:"next,omitempty"`
	Backend             chatmodel.Backend             `json:"backend,omitempty"`
	Model               string                        `json:"model,omitempty"`
	ReasoningEffort     string                        `json:"reasoning_effort,omitempty"`
	ConfigOptions       chatmodel.AgentConfigSettings `json:"config_options,omitempty"`
}

type meetingDialogueRequest struct {
	SpeakerCount      int                           `json:"speaker_count"`
	SpeakerNames      []string                      `json:"speaker_names"`
	Backend           chatmodel.Backend             `json:"backend"`
	Model             string                        `json:"model"`
	ReasoningEffort   string                        `json:"reasoning_effort"`
	ConfigOptions     chatmodel.AgentConfigSettings `json:"config_options,omitempty"`
	configFingerprint string
	approval          *meetingChatApproval
}

func canGenerateMeetingDialogue(m meetingRow) bool {
	return m.CanManage && m.Status == meetingComplete && !m.Interrupted && m.LastSeq.Valid &&
		m.LastSeq.Int64 > 0 && m.DurationMs > 0 && m.DurationMs <= asr.LongDialogueMaxDurationMs
}

// Compute the capability outside database transactions: the initial check can
// start the local ASR helper to probe its runtime.
func (a *App) meetingDialogueCapability(ctx context.Context) (available bool, durationLimit int) {
	durationLimit = asr.DialogueMaxDurationMs
	if a.asr != nil {
		var long bool
		available, long = a.asr.DialogueCapabilitiesContext(ctx)
		if long {
			durationLimit = asr.LongDialogueMaxDurationMs
		}
	}
	return available, durationLimit
}

func (a *App) meetingDialogue(w http.ResponseWriter, r *http.Request, user, projectID, id string) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		after := 0
		if raw := r.URL.Query().Get("after"); raw != "" {
			var ok bool
			after, ok = meetingNumber(raw, 0, meetingDialogueMaxLines)
			if !ok {
				apiError(w, http.StatusBadRequest, "Invalid dialogue cursor")
				return
			}
		}
		available, limit := a.meetingDialogueCapability(ctx)
		result, err := meetingPage(ctx, a.store, user, projectID, id, func(tx *sql.Tx, m meetingRow) (meetingDialogueView, error) {
			out := meetingDialogueView{Status: "idle", CanGenerate: canGenerateMeetingDialogue(m) && m.DurationMs <= limit && available,
				MaxSpeakers: asr.DialogueMaxSpeakers, MaxDurationMs: limit, Segments: []meetingDialogueLine{}}
			var names, config string
			err := tx.QueryRowContext(ctx, `SELECT d.status,d.speaker_count,d.detected_speaker_count,d.revision,COALESCE(n.names,'[]'),d.backend,d.model,d.reasoning_effort,d.config_options FROM project_meeting_dialogue d
			 LEFT JOIN project_meeting_dialogue_names n ON n.meeting_id=d.meeting_id WHERE d.meeting_id=?`, id).
				Scan(&out.Status, &out.RequestedSpeakers, &out.DetectedSpeakers, &out.Revision, &names, &out.Backend, &out.Model, &out.ReasoningEffort, &config)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return out, err
			}
			out.CanGenerate = out.CanGenerate && (out.Status == "idle" || out.Status == "failed")
			if out.CanGenerate {
				out.CanGenerate, err = meetingDialogueRecordingReady(ctx, tx, m)
				if err != nil {
					return out, err
				}
			}
			if out.Status == "idle" {
				return out, nil
			}
			out.ConfigOptions, err = decodeMeetingConfigQuery(config)
			if err != nil {
				return out, err
			}
			out.SpeakerCount = out.RequestedSpeakers
			if out.DetectedSpeakers > 0 {
				out.SpeakerCount = out.DetectedSpeakers
			}
			if err := json.Unmarshal([]byte(names), &out.SpeakerNames); err != nil {
				return out, err
			}
			if out.Status != "complete" {
				return out, nil
			}
			out.CanEditSpeakerNames = m.CanManage
			out.Segments, out.Next, err = readMeetingDialoguePage(ctx, tx, id, after)
			return out, err
		})
		meetingResponse(w, result, http.StatusOK, err)
	case http.MethodPost:
		body, ok := decodeMeetingDialogueRequest(w, r)
		if !ok || body.SpeakerCount < 1 || body.SpeakerCount > asr.DialogueMaxSpeakers || !body.Backend.Valid() {
			apiError(w, http.StatusBadRequest, "Invalid dialogue speaker count or Agent selection")
			return
		}
		status, err := a.queueMeetingDialogue(ctx, user, projectID, id, body)
		if errors.Is(err, errMeetingNotesSelection) || errors.Is(err, errMeetingNotesAgent) {
			meetingNotesError(w, err)
		} else {
			meetingDialogueResponse(w, map[string]string{"status": status}, http.StatusAccepted, err)
		}
	case http.MethodPatch:
		var body struct {
			SpeakerNames []string `json:"speaker_names"`
		}
		if !decodeJSONLimit(w, r, &body, meetingDialogueBodyLimit) {
			return
		}
		names, err := a.store.renameMeetingDialogueSpeakers(ctx, user, projectID, id, body.SpeakerNames)
		meetingDialogueResponse(w, map[string][]string{"speaker_names": names}, http.StatusOK, err)
	default:
		meetingMethodNotAllowed(w, "GET, POST, PATCH")
	}
}

func meetingDialogueResponse(w http.ResponseWriter, payload any, status int, err error) {
	switch {
	case errors.Is(err, errMeetingDialogueUnavailable), errors.Is(err, errMeetingDialogueConflict):
		apiError(w, http.StatusConflict, err.Error())
	case errors.Is(err, errMeetingDialogueNames):
		apiError(w, http.StatusBadRequest, err.Error())
	default:
		meetingResponse(w, payload, status, err)
	}
}

func meetingDialogueRecordingReady(ctx context.Context, tx *sql.Tx, m meetingRow) (bool, error) {
	complete, err := meetingHasCompleteRecording(ctx, tx, m)
	if err != nil || !complete {
		return false, err
	}
	var speech bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM project_meeting_segments WHERE meeting_id=?)`, m.ID).Scan(&speech)
	return speech, err
}

func meetingDialogueNames(names []string, count int) ([]string, error) {
	if len(names) != 0 && len(names) != count {
		return nil, errMeetingDialogueNames
	}
	out := make([]string, count)
	for i, name := range names {
		name = strings.TrimSpace(name)
		if utf8.RuneCountInString(name) > meetingDialogueNameLimit || strings.ContainsFunc(name, unicode.IsControl) {
			return nil, errMeetingDialogueNames
		}
		out[i] = name
	}
	return out, nil
}

func saveMeetingDialogueNames(ctx context.Context, tx *sql.Tx, id string, names []string) error {
	encoded, err := json.Marshal(names)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO project_meeting_dialogue_names(meeting_id,names) VALUES(?,?)
	 ON CONFLICT(meeting_id) DO UPDATE SET names=excluded.names`, id, string(encoded))
	return err
}

func (s *Store) renameMeetingDialogueSpeakers(ctx context.Context, user, projectID, id string, names []string) ([]string, error) {
	if names == nil {
		return nil, errMeetingDialogueNames
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := readManagedMeeting(ctx, tx, user, projectID, id); err != nil {
		return nil, err
	}
	var count int
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(detected_speaker_count,0),speaker_count) FROM project_meeting_dialogue WHERE meeting_id=? AND status='complete'`, id).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errMeetingDialogueUnavailable
	}
	if err != nil {
		return nil, err
	}
	names, err = meetingDialogueNames(names, count)
	if err != nil {
		return nil, err
	}
	// 名称不参与 Agent 校对快照，也不改变段落版本或校对租约。
	if err := saveMeetingDialogueNames(ctx, tx, id, names); err != nil {
		return nil, err
	}
	return names, tx.Commit()
}

func (a *App) queueMeetingDialogue(ctx context.Context, user, projectID, id string, body meetingDialogueRequest) (string, error) {
	options, err := normalizeMeetingOptions(body.Backend, chatmodel.CodexOptions{Model: body.Model, ReasoningEffort: body.ReasoningEffort, ConfigOptions: body.ConfigOptions})
	if err != nil {
		return "", err
	}
	body.ConfigOptions = options.ConfigOptions
	available, limit := a.meetingDialogueCapability(ctx)
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	m, err := readManagedMeeting(ctx, tx, user, projectID, id)
	if err != nil {
		return "", err
	}
	if err := body.approval.check(ctx, tx, projectID, m); err != nil {
		return "", err
	}
	names, err := meetingDialogueNames(body.SpeakerNames, body.SpeakerCount)
	if err != nil {
		return "", err
	}
	encodedNames, err := json.Marshal(names)
	if err != nil {
		return "", err
	}
	status, err := meetingDialogueRequestState(ctx, tx, m, user, body, names)
	if err != nil || status != "" {
		return status, err
	}
	fromChat := body.approval != nil
	if err := a.checkMeetingDialogueReady(ctx, tx, projectID, m, &body, available, limit, fromChat); err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO project_meeting_dialogue(meeting_id,speaker_count,status,request_user,backend,model,reasoning_effort,request_names,from_chat,meeting_receiver,config_options,config_fingerprint)
	 VALUES(?,?,'pending',?,?,?,?,?,?,?,?,?) ON CONFLICT(meeting_id) DO UPDATE SET speaker_count=excluded.speaker_count,status='pending',lease='',ready_at=0,attempts=0,
	 request_user=excluded.request_user,backend=excluded.backend,model=excluded.model,reasoning_effort=excluded.reasoning_effort,
	 review_pending=0,detected_speaker_count=0,stalled_since=0,request_names=excluded.request_names,from_chat=excluded.from_chat,meeting_receiver=excluded.meeting_receiver,
		 config_options=excluded.config_options,config_fingerprint=excluded.config_fingerprint`,
		id, body.SpeakerCount, user, body.Backend, body.Model, body.ReasoningEffort, string(encodedNames), fromChat, body.approval.receiver(), meetingConfigJSON(body.ConfigOptions), body.configFingerprint)
	if err != nil {
		return "", err
	}
	if err := saveMeetingDialogueNames(ctx, tx, id, names); err != nil {
		return "", err
	}
	return "pending", body.approval.commit(ctx, tx)
}

func meetingDialogueRequestState(ctx context.Context, tx *sql.Tx, m meetingRow, user string, body meetingDialogueRequest, names []string) (string, error) {
	var status, existingUser, backend, model, effort, existingNames, config string
	var count int
	err := tx.QueryRowContext(ctx, `SELECT status,speaker_count,request_user,backend,model,reasoning_effort,request_names,config_options FROM project_meeting_dialogue WHERE meeting_id=?`, m.ID).
		Scan(&status, &count, &existingUser, &backend, &model, &effort, &existingNames, &config)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if err == nil && status != "failed" {
		var requestedNames []string
		if existingNames != "" {
			if err := json.Unmarshal([]byte(existingNames), &requestedNames); err != nil {
				return "", err
			}
		}
		if len(requestedNames) == 0 {
			requestedNames = make([]string, count)
		}
		saved, err := decodeMeetingConfigQuery(config)
		if err != nil {
			return "", err
		}
		if count == body.SpeakerCount && existingUser == user && backend == string(body.Backend) && model == body.Model && effort == body.ReasoningEffort && slices.Equal(names, requestedNames) && meetingConfigsEqual(saved, body.ConfigOptions) {
			return status, nil
		}
		return "", errMeetingDialogueConflict
	}
	return "", nil
}

func (a *App) checkMeetingDialogueReady(ctx context.Context, tx *sql.Tx, project string, m meetingRow, body *meetingDialogueRequest, available bool, limit int, fromChat bool) error {
	if !canGenerateMeetingDialogue(m) || m.DurationMs > limit || !available {
		return errMeetingDialogueUnavailable
	}
	ready, err := meetingDialogueRecordingReady(ctx, tx, m)
	if err != nil {
		return err
	}
	if !ready {
		return errMeetingDialogueUnavailable
	}
	info, _, err := a.meetingNotesAgent(ctx, tx, body.Backend)
	if err != nil {
		return err
	}
	options := chatmodel.CodexOptions{Model: body.Model, ReasoningEffort: body.ReasoningEffort, ConfigOptions: body.ConfigOptions}
	if err := validateMeetingSelection(info, options, fromChat); err != nil {
		return err
	}
	if body.Backend == chatmodel.BackendDSH {
		request, err := a.prepareMeetingDialogueDSH(ctx, tx, meetingDialogueReviewJob{
			id: m.ID, project: project, user: m.OwnerID, backend: body.Backend, options: options, fromChat: fromChat})
		if err != nil {
			return err
		}
		body.configFingerprint = request.DSHWorkflowExpectedFingerprint
		return preflightDSHWorkflow(ctx, a.runner, request)
	}
	return nil
}

func readMeetingDialoguePage(ctx context.Context, tx *sql.Tx, id string, after int) ([]meetingDialogueLine, int, error) {
	rows, err := meetingRows(ctx, tx, `SELECT idx,start_ms,end_ms,text,COALESCE(corrected_speaker,speaker),speaker
	 FROM project_meeting_dialogue_lines WHERE meeting_id=? AND idx>? ORDER BY idx LIMIT ?`,
		func(r *sql.Rows) (v meetingDialogueLine, err error) {
			err = r.Scan(&v.ID, &v.StartMs, &v.EndMs, &v.Text, &v.Speaker, &v.OriginalSpeaker)
			return
		}, id, after, meetingDialoguePageSize+1)
	if err != nil {
		return nil, 0, err
	}
	next := 0
	if len(rows) > meetingDialoguePageSize {
		rows = rows[:meetingDialoguePageSize]
		next = rows[len(rows)-1].ID
	}
	if rows == nil {
		rows = []meetingDialogueLine{}
	}
	return rows, next, nil
}
