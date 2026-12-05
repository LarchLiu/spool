package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

// 支持持久化目录的主机将新音频写入文件；BLOB 表供旧数据迁移及 Windows 使用。
const meetingSchema = `
CREATE TABLE IF NOT EXISTS project_meetings (
 id TEXT PRIMARY KEY,
 project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 owner_id TEXT NOT NULL REFERENCES users(id),
 client_id TEXT NOT NULL,
 title TEXT NOT NULL,
 device TEXT NOT NULL,
 created_at INTEGER NOT NULL,
 activity_at INTEGER NOT NULL,
 status TEXT NOT NULL DEFAULT 'recording' CHECK(status IN ('recording','processing','complete','interrupted')),
 duration_ms INTEGER NOT NULL DEFAULT 0,
 uploaded_ms INTEGER NOT NULL DEFAULT 0,
 last_seq INTEGER,
 is_interrupted INTEGER NOT NULL DEFAULT 0,
 notes_chat_id TEXT REFERENCES sessions(id) ON DELETE SET NULL,
 UNIQUE(project_id,owner_id,client_id)
);
CREATE INDEX IF NOT EXISTS project_meetings_by_project ON project_meetings(project_id,created_at DESC,id DESC);
CREATE INDEX IF NOT EXISTS project_meetings_notes ON project_meetings(notes_chat_id) WHERE notes_chat_id IS NOT NULL;
CREATE TABLE IF NOT EXISTS project_meeting_notes_inputs (
 chat_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
 source TEXT NOT NULL CHECK(source IN ('dialogue','transcript','transcript_fallback')),
 from_chat INTEGER NOT NULL DEFAULT 0,
 meeting_receiver TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS project_meeting_chunks (
 meeting_id TEXT NOT NULL REFERENCES project_meetings(id) ON DELETE CASCADE,
 seq INTEGER NOT NULL,
 offset_ms INTEGER NOT NULL,
 duration_ms INTEGER NOT NULL,
 digest BLOB NOT NULL,
 state TEXT NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','done','failed')),
 ready_at INTEGER NOT NULL DEFAULT 0,
 lease TEXT NOT NULL DEFAULT '',
 attempts INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(meeting_id,seq)
);
CREATE INDEX IF NOT EXISTS project_meeting_chunks_pending ON project_meeting_chunks(ready_at,meeting_id,seq) WHERE state='pending';
CREATE TABLE IF NOT EXISTS project_meeting_audio (
 meeting_id TEXT NOT NULL,
 seq INTEGER NOT NULL,
 wav BLOB NOT NULL,
 PRIMARY KEY(meeting_id,seq),
 FOREIGN KEY(meeting_id,seq) REFERENCES project_meeting_chunks(meeting_id,seq) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS project_meeting_speakers (
 meeting_id TEXT NOT NULL REFERENCES project_meetings(id) ON DELETE CASCADE,
 id TEXT NOT NULL,
 name TEXT NOT NULL,
 PRIMARY KEY(meeting_id,id)
);
CREATE TABLE IF NOT EXISTS project_meeting_segments (
 meeting_id TEXT NOT NULL,
 id TEXT NOT NULL,
 seq INTEGER NOT NULL,
 start_ms INTEGER NOT NULL,
 end_ms INTEGER NOT NULL,
 text TEXT NOT NULL,
 speaker TEXT,
 speaker_edited INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(meeting_id,id),
 FOREIGN KEY(meeting_id,seq) REFERENCES project_meeting_chunks(meeting_id,seq) ON DELETE CASCADE,
 FOREIGN KEY(meeting_id,speaker) REFERENCES project_meeting_speakers(meeting_id,id)
);
CREATE INDEX IF NOT EXISTS project_meeting_segments_timeline ON project_meeting_segments(meeting_id,start_ms,end_ms,id);
` + meetingDetailRevisionSchema

const (
	meetingMaxDurationMs  = 24 * 60 * 60 * 1000
	meetingMaxChunkMs     = 60 * 1000
	meetingMaxChunkBytes  = 2 * 1024 * 1024
	meetingMaxWAVOverhead = 64 * 1024
	meetingMaxSeq         = 4096
	meetingRoundingMs     = 1 // the two sides of a boundary may round samples independently
	meetingStaleAfter     = 30 * time.Minute
)

const (
	meetingRecording   = "recording"
	meetingProcessing  = "processing"
	meetingComplete    = "complete"
	meetingInterrupted = "interrupted"
)

type meetingSummary struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Device     string `json:"device"`
	CreatedAt  int64  `json:"created_at"`
	DurationMs int    `json:"duration_ms"`
	UploadedMs int    `json:"uploaded_ms"`
	CanManage  bool   `json:"can_manage"`
	Stale      bool   `json:"stale,omitempty"`
}

type meetingChunk struct {
	Seq        int `json:"seq"`
	OffsetMs   int `json:"offset_ms"`
	DurationMs int `json:"duration_ms"`
}

type meetingSegment struct {
	ID      string `json:"id"`
	StartMs int    `json:"start_ms"`
	EndMs   int    `json:"end_ms"`
	Text    string `json:"text"`
	Speaker string `json:"speaker,omitempty"`
}

type meetingDetail struct {
	meetingSummary
	meetingChunkPage
	meetingSegmentPage
	meetingDetailRevisions
	Speakers    map[string]string `json:"speakers"`
	NotesChatID string            `json:"notes_chat_id,omitempty"`
}

type meetingCollection struct {
	Meetings            []meetingSummary `json:"meetings"`
	CanRecord           bool             `json:"can_record"`
	CanManageRecordings bool             `json:"can_manage_recordings"`
}

type meetingCreate struct {
	Title    string `json:"title"`
	Device   string `json:"device"`
	ClientID string `json:"client_id"`
}

type meetingFinish struct {
	LastSeq     *int `json:"last_seq"`
	Interrupted bool `json:"interrupted"`
}

type meetingPatch struct {
	Title          *string `json:"title"`
	SpeakerID      *string `json:"speaker_id"`
	SpeakerName    *string `json:"speaker_name"`
	SegmentID      *string `json:"segment_id"`
	SegmentSpeaker *string `json:"segment_speaker"`
}

type meetingAccess struct {
	user      string
	canRecord bool
}

type meetingRow struct {
	meetingSummary
	OwnerID     string
	LastSeq     sql.NullInt64
	Interrupted bool
	NotesChatID string
}

var (
	errMeetingForbidden = errors.New("You do not have permission to manage this meeting")
	errMeetingClosed    = errors.New("This meeting has already been finished")
	errMeetingChunk     = errors.New("This meeting chunk conflicts with previously uploaded audio")
	errMeetingFinish    = errors.New("The last sequence does not match the uploaded meeting chunks")
	errMeetingSpeaker   = errors.New("This meeting speaker does not exist")
	errMeetingASR       = errors.New("Meeting transcription is not available")
)

// Recheck project membership and the own-project create permission in the
// same transaction as reads and mutations. Meeting audio is plugin data, not
// an arbitrary upload into the project directory.
func readMeetingAccess(ctx context.Context, tx *sql.Tx, user, projectID string) (meetingAccess, error) {
	access := meetingAccess{user: user}
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(own.access,'create')='create'
		FROM project_members m JOIN projects p ON p.id=m.project_id JOIN users u ON u.id=m.user_id
		LEFT JOIN project_member_own_access own ON own.project_id=p.id AND own.user_id=u.id
		WHERE p.id=? AND u.id=? AND p.archived=0 AND u.disabled=0`, projectID, user).Scan(&access.canRecord)
	return access, err
}

const meetingRowColumns = `id,title,status,device,created_at,duration_ms,uploaded_ms,owner_id,last_seq,is_interrupted,COALESCE(notes_chat_id,''),activity_at`

func scanMeeting(row interface{ Scan(...any) error }, access meetingAccess) (meetingRow, error) {
	var m meetingRow
	var activityAt int64
	err := row.Scan(&m.ID, &m.Title, &m.Status, &m.Device, &m.CreatedAt, &m.DurationMs, &m.UploadedMs, &m.OwnerID, &m.LastSeq, &m.Interrupted, &m.NotesChatID, &activityAt)
	m.CanManage = access.canRecord && m.OwnerID == access.user
	m.Stale = m.Status == meetingRecording && time.Since(time.UnixMilli(activityAt)) >= meetingStaleAfter
	return m, err
}

func readMeetingRow(ctx context.Context, tx *sql.Tx, access meetingAccess, projectID, meetingID string) (meetingRow, error) {
	return scanMeeting(tx.QueryRowContext(ctx, `SELECT `+meetingRowColumns+` FROM project_meetings WHERE project_id=? AND id=?`, projectID, meetingID), access)
}

func (s *Store) listMeetings(ctx context.Context, user, projectID string) (meetingCollection, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return meetingCollection{}, err
	}
	defer tx.Rollback()
	access, err := readMeetingAccess(ctx, tx, user, projectID)
	if err != nil {
		return meetingCollection{}, err
	}
	out := meetingCollection{Meetings: []meetingSummary{}, CanManageRecordings: access.canRecord}
	rows, err := tx.QueryContext(ctx, `SELECT `+meetingRowColumns+` FROM project_meetings WHERE project_id=? ORDER BY created_at DESC,id DESC`, projectID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		m, err := scanMeeting(rows, access)
		if err != nil {
			return out, err
		}
		out.Meetings = append(out.Meetings, m.meetingSummary)
	}
	return out, rows.Err()
}

func meetingRows[T any](ctx context.Context, tx *sql.Tx, query string, scan func(*sql.Rows) (T, error), args ...any) ([]T, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func readMeetingDetail(ctx context.Context, tx *sql.Tx, m meetingRow) (meetingDetail, error) {
	return readMeetingDetailSince(ctx, tx, m, nil)
}

func readMeetingMetadata(ctx context.Context, tx *sql.Tx, m meetingRow) (meetingDetail, error) {
	detail := meetingDetail{meetingSummary: m.meetingSummary, NotesChatID: m.NotesChatID, Speakers: map[string]string{}}
	rows, err := tx.QueryContext(ctx, `SELECT id,name FROM project_meeting_speakers WHERE meeting_id=?`, m.ID)
	if err != nil {
		return detail, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return detail, err
		}
		detail.Speakers[id] = name
	}
	return detail, rows.Err()
}

func (s *Store) getMeeting(ctx context.Context, user, projectID, id string) (meetingDetail, error) {
	return s.meetingDetailTx(ctx, user, projectID, id, nil)
}

func (s *Store) meetingDetailTx(ctx context.Context, user, projectID, id string, update func(*sql.Tx, meetingRow) error) (meetingDetail, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return meetingDetail{}, err
	}
	defer tx.Rollback()
	access, err := readMeetingAccess(ctx, tx, user, projectID)
	if err != nil {
		return meetingDetail{}, err
	}
	m, err := readMeetingRow(ctx, tx, access, projectID, id)
	if err != nil {
		return meetingDetail{}, err
	}
	if update != nil {
		if !m.CanManage {
			return meetingDetail{}, errMeetingForbidden
		}
		if err := update(tx, m); err != nil {
			return meetingDetail{}, err
		}
		m, err = readMeetingRow(ctx, tx, access, projectID, id)
		if err != nil {
			return meetingDetail{}, err
		}
	}
	detail, err := readMeetingDetail(ctx, tx, m)
	if err != nil || update == nil {
		return detail, err
	}
	return detail, tx.Commit()
}

func (s *Store) createMeeting(ctx context.Context, user, projectID string, input meetingCreate, asrAvailable bool) (meetingDetail, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return meetingDetail{}, false, err
	}
	defer tx.Rollback()
	access, err := readMeetingAccess(ctx, tx, user, projectID)
	if err != nil {
		return meetingDetail{}, false, err
	}
	if !access.canRecord {
		return meetingDetail{}, false, errMeetingForbidden
	}
	var id string
	err = tx.QueryRowContext(ctx, `SELECT id FROM project_meetings WHERE project_id=? AND owner_id=? AND client_id=?`, projectID, user, input.ClientID).Scan(&id)
	created := errors.Is(err, sql.ErrNoRows)
	if created {
		if !asrAvailable {
			return meetingDetail{}, false, errMeetingASR
		}
		id = chatmodel.NewID()
		now := time.Now().UnixMilli()
		_, err = tx.ExecContext(ctx, `INSERT INTO project_meetings(id,project_id,owner_id,client_id,title,device,created_at,activity_at)
			VALUES(?,?,?,?,?,?,?,?)`, id, projectID, user, input.ClientID, input.Title, input.Device, now, now)
	}
	if err != nil {
		return meetingDetail{}, false, err
	}
	m, err := readMeetingRow(ctx, tx, access, projectID, id)
	if err != nil {
		return meetingDetail{}, false, err
	}
	detail, err := readMeetingDetail(ctx, tx, m)
	if err != nil {
		return meetingDetail{}, false, err
	}
	return detail, created, tx.Commit()
}

func (s *Store) checkMeetingUpload(ctx context.Context, user, projectID, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	access, err := readMeetingAccess(ctx, tx, user, projectID)
	if err != nil {
		return err
	}
	m, err := readMeetingRow(ctx, tx, access, projectID, id)
	if err == nil && !m.CanManage {
		return errMeetingForbidden
	}
	return err
}

func (s *Store) addMeetingChunk(ctx context.Context, user, projectID, id string, chunk meetingChunk, wav []byte) error {
	digest := sha256.Sum256(wav)
	return s.mutateMeetingAudio(ctx, func(ctx context.Context) error {
		preflight, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		existing, err := checkMeetingChunkUpload(ctx, preflight, user, projectID, id, chunk, digest[:])
		if err != nil {
			preflight.Rollback()
			return err
		}
		if existing && externalMeetingAudio {
			var ref meetingAudioRef
			ref, err = readMeetingAudioRef(ctx, preflight, id, chunk.Seq)
			if err == nil && ref.legacy {
				// 旧 BLOB 仍是权威副本；重传可在不触碰文件系统的情况下修复它。
				defer preflight.Rollback()
				if validStoredMeetingAudio(ref.wav, ref.digest) {
					return nil
				}
				if _, err := preflight.ExecContext(ctx, `UPDATE project_meeting_audio SET wav=? WHERE meeting_id=? AND seq=?`, wav, id, chunk.Seq); err != nil {
					return err
				}
				return preflight.Commit()
			}
		}
		preflight.Rollback()
		if err != nil {
			return err
		}
		if externalMeetingAudio {
			if err := s.ensureMeetingAudioFile(ctx, id, chunk.Seq, wav, digest[:]); err != nil {
				return err
			}
		}

		// 授权、归档、结束录音可能在文件落盘期间发生变化，提交前重新校验。
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		existing, err = checkMeetingChunkUpload(ctx, tx, user, projectID, id, chunk, digest[:])
		if err != nil {
			return err
		}
		if !existing {
			if _, err := tx.ExecContext(ctx, `INSERT INTO project_meeting_chunks(meeting_id,seq,offset_ms,duration_ms,digest) VALUES(?,?,?,?,?)`, id, chunk.Seq, chunk.OffsetMs, chunk.DurationMs, digest[:]); err != nil {
				return err
			}
			endMs := chunk.OffsetMs + chunk.DurationMs
			if _, err := tx.ExecContext(ctx, `UPDATE project_meetings SET duration_ms=MAX(duration_ms,?),uploaded_ms=uploaded_ms+?,activity_at=? WHERE id=?`, endMs, chunk.DurationMs, time.Now().UnixMilli(), id); err != nil {
				return err
			}
		}
		if !externalMeetingAudio {
			// Windows 的权威副本在 SQLite。重传也可修复从其他平台恢复的外置分片。
			if _, err := tx.ExecContext(ctx, `INSERT INTO project_meeting_audio(meeting_id,seq,wav) VALUES(?,?,?)
				 ON CONFLICT(meeting_id,seq) DO UPDATE SET wav=excluded.wav WHERE wav<>excluded.wav`, id, chunk.Seq, wav); err != nil {
				return err
			}
		} else if !existing {
			if err := markExternalMeetingAudio(ctx, tx); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
}

func checkMeetingChunkUpload(ctx context.Context, tx *sql.Tx, user, projectID, id string, chunk meetingChunk, digest []byte) (bool, error) {
	m, err := readManagedMeeting(ctx, tx, user, projectID, id)
	if err != nil {
		return false, err
	}
	var prior meetingChunk
	var oldDigest []byte
	err = tx.QueryRowContext(ctx, `SELECT seq,offset_ms,duration_ms,digest FROM project_meeting_chunks WHERE meeting_id=? AND seq=?`, id, chunk.Seq).Scan(&prior.Seq, &prior.OffsetMs, &prior.DurationMs, &oldDigest)
	if err == nil {
		if prior != chunk || !bytes.Equal(digest, oldDigest) {
			return false, errMeetingChunk
		}
		return true, nil // 结束后也允许确认或修复同一分片。
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if m.LastSeq.Valid {
		return false, errMeetingClosed
	}
	endMs := chunk.OffsetMs + chunk.DurationMs
	if m.UploadedMs+chunk.DurationMs > meetingMaxDurationMs {
		return false, errMeetingChunk
	}
	// 允许乱序上传；只有相邻分片允许 1 毫秒的取整误差。
	var conflicts bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM project_meeting_chunks WHERE meeting_id=? AND (
		(seq<? AND (offset_ms>? OR offset_ms+duration_ms>?+CASE WHEN seq=? THEN 1 ELSE 0 END)) OR
		(seq>? AND (offset_ms<? OR offset_ms<?-CASE WHEN seq=? THEN 1 ELSE 0 END))))`,
		id, chunk.Seq, chunk.OffsetMs, chunk.OffsetMs, chunk.Seq-1, chunk.Seq, chunk.OffsetMs, endMs, chunk.Seq+1).Scan(&conflicts)
	if err == nil && conflicts {
		err = errMeetingChunk
	}
	return false, err
}

func (s *Store) finishMeeting(ctx context.Context, user, projectID, id string, input meetingFinish) (meetingSummary, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return meetingSummary{}, err
	}
	defer tx.Rollback()
	m, err := readManagedMeeting(ctx, tx, user, projectID, id)
	if err != nil {
		return meetingSummary{}, err
	}
	lastSeq := *input.LastSeq
	if m.LastSeq.Valid {
		if int(m.LastSeq.Int64) == lastSeq && m.Interrupted == input.Interrupted {
			return m.meetingSummary, nil
		}
		return meetingSummary{}, errMeetingClosed
	}
	var count, highest int
	err = tx.QueryRowContext(ctx, `SELECT count(*),COALESCE(MAX(seq),0) FROM project_meeting_chunks WHERE meeting_id=?`, id).Scan(&count, &highest)
	if err != nil {
		return meetingSummary{}, err
	}
	if highest > lastSeq || (!input.Interrupted && count != lastSeq) {
		return meetingSummary{}, errMeetingFinish
	}
	if _, err := tx.ExecContext(ctx, `UPDATE project_meetings SET last_seq=?,is_interrupted=?,status=? WHERE id=?`, lastSeq, input.Interrupted, meetingProcessing, id); err != nil {
		return meetingSummary{}, err
	}
	if err := finalizeMeeting(ctx, tx, id); err != nil {
		return meetingSummary{}, err
	}
	m, err = readManagedMeeting(ctx, tx, user, projectID, id)
	if err != nil {
		return meetingSummary{}, err
	}
	return m.meetingSummary, tx.Commit()
}

// This runs after finish or after a worker's terminal outcome. A failed chunk
// does not discard the audio or prevent processing later chunks.
func finalizeMeeting(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `UPDATE project_meetings SET status=CASE
		WHEN is_interrupted=1 OR EXISTS(SELECT 1 FROM project_meeting_chunks WHERE meeting_id=? AND state='failed') THEN ? ELSE ? END
		WHERE id=? AND status=? AND NOT EXISTS(SELECT 1 FROM project_meeting_chunks WHERE meeting_id=? AND state='pending')`,
		id, meetingInterrupted, meetingComplete, id, meetingProcessing, id)
	return err
}

func (s *Store) meetingAudio(ctx context.Context, user, projectID, id string, seq int) ([]byte, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	access, err := readMeetingAccess(ctx, tx, user, projectID)
	if err != nil {
		return nil, err
	}
	if _, err = readMeetingRow(ctx, tx, access, projectID, id); err != nil {
		return nil, err
	}
	ref, err := readMeetingAudioRef(ctx, tx, id, seq)
	if err != nil {
		return nil, err
	}
	tx.Rollback()
	return s.loadMeetingAudio(ctx, id, seq, ref)
}

func (s *Store) patchMeeting(ctx context.Context, user, projectID, id string, input meetingPatch) (meetingDetail, error) {
	return s.meetingDetailTx(ctx, user, projectID, id, func(tx *sql.Tx, _ meetingRow) error {
		if input.Title != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE project_meetings SET title=? WHERE id=?`, *input.Title, id); err != nil {
				return err
			}
		}
		if input.SpeakerID != nil {
			if _, err := tx.ExecContext(ctx, `INSERT INTO project_meeting_speakers(meeting_id,id,name) VALUES(?,?,?)
				ON CONFLICT(meeting_id,id) DO UPDATE SET name=excluded.name`, id, *input.SpeakerID, *input.SpeakerName); err != nil {
				return err
			}
		}
		if input.SegmentID != nil {
			speaker := *input.SegmentSpeaker
			if speaker != "" {
				var exists bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM project_meeting_speakers WHERE meeting_id=? AND id=?)`, id, speaker).Scan(&exists); err != nil {
					return err
				}
				if !exists {
					return errMeetingSpeaker
				}
			}
			res, err := tx.ExecContext(ctx, `UPDATE project_meeting_segments SET speaker=NULLIF(?,''),speaker_edited=1 WHERE meeting_id=? AND id=?`, speaker, id, *input.SegmentID)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return sql.ErrNoRows
			}
		}
		return nil
	})
}

func validMeetingLabel(label string, maxBytes int) bool {
	return len(label) > 0 && len(label) <= maxBytes && !strings.ContainsAny(label, "\x00\r\n")
}

func validMeetingKey(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, ch := range id {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_' || ch == '.') {
			return false
		}
	}
	return true
}
