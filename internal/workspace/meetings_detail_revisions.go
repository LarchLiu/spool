package workspace

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
)

// Existing rows need no backfill: the initial chronological pages always include
// them. A changed row gets a new revision in the very same transaction, including
// inserts out of chronological order and late diarization of existing segments.
// Chunks are immutable; neither collection deletes individual rows (only the
// entire meeting is deleted). Keep only the latest revision of each row.
const meetingDetailRevisionSchema = `
CREATE TABLE IF NOT EXISTS project_meeting_detail_clock (
 meeting_id TEXT NOT NULL REFERENCES project_meetings(id) ON DELETE CASCADE,
 kind TEXT NOT NULL,
 revision INTEGER NOT NULL,
 PRIMARY KEY(meeting_id,kind)
);
CREATE TABLE IF NOT EXISTS project_meeting_detail_changes (
 meeting_id TEXT NOT NULL,
 kind TEXT NOT NULL,
 row_id TEXT NOT NULL,
 revision INTEGER NOT NULL,
 PRIMARY KEY(meeting_id,kind,row_id),
 FOREIGN KEY(meeting_id,kind) REFERENCES project_meeting_detail_clock(meeting_id,kind) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS project_meeting_detail_changes_revision ON project_meeting_detail_changes(meeting_id,kind,revision);
` + `
CREATE TRIGGER IF NOT EXISTS project_meeting_chunk_revision AFTER INSERT ON project_meeting_chunks BEGIN
 ` + meetingChunkRevisionSQL + `
END;
CREATE TRIGGER IF NOT EXISTS project_meeting_segment_insert_revision AFTER INSERT ON project_meeting_segments BEGIN
 ` + meetingSegmentRevisionSQL + `
END;
CREATE TRIGGER IF NOT EXISTS project_meeting_segment_update_revision AFTER UPDATE OF text,speaker,start_ms,end_ms ON project_meeting_segments
WHEN OLD.text IS NOT NEW.text OR OLD.speaker IS NOT NEW.speaker OR OLD.start_ms IS NOT NEW.start_ms OR OLD.end_ms IS NOT NEW.end_ms BEGIN
 ` + meetingSegmentRevisionSQL + `
END;
`

const meetingChunkRevisionSQL = `
 INSERT INTO project_meeting_detail_clock VALUES(NEW.meeting_id,'chunks',1)
 ON CONFLICT(meeting_id,kind) DO UPDATE SET revision=revision+1;
 INSERT INTO project_meeting_detail_changes
 SELECT NEW.meeting_id,'chunks',CAST(NEW.seq AS TEXT),revision FROM project_meeting_detail_clock
 WHERE meeting_id=NEW.meeting_id AND kind='chunks';
`

const meetingSegmentRevisionSQL = `
 INSERT INTO project_meeting_detail_clock VALUES(NEW.meeting_id,'segments',1)
 ON CONFLICT(meeting_id,kind) DO UPDATE SET revision=revision+1;
 INSERT INTO project_meeting_detail_changes
 SELECT NEW.meeting_id,'segments',NEW.id,revision FROM project_meeting_detail_clock
 WHERE meeting_id=NEW.meeting_id AND kind='segments'
 ON CONFLICT(meeting_id,kind,row_id) DO UPDATE SET revision=excluded.revision;
`

var errMeetingRevisionReset = errors.New("Meeting detail must be reloaded")

func (a *App) readMeetingDetail(w http.ResponseWriter, r *http.Request, user, projectID, id string) {
	query := r.URL.Query()
	if query.Get("metadata") != "1" && !query.Has("chunk_since") && !query.Has("segment_since") {
		detail, err := a.store.getMeeting(r.Context(), user, projectID, id)
		a.meetingDetailResponse(w, user, projectID, detail, http.StatusOK, err)
		return
	}
	chunk, segment := int64(-1), int64(-1)
	if query.Has("chunk_since") {
		var ok bool
		if chunk, ok = meetingRevision(query, "chunk_since"); !ok {
			apiError(w, http.StatusBadRequest, "Invalid meeting detail cursor")
			return
		}
	}
	if query.Has("segment_since") {
		var ok bool
		if segment, ok = meetingRevision(query, "segment_since"); !ok {
			apiError(w, http.StatusBadRequest, "Invalid meeting detail cursor")
			return
		}
	}
	detail, err := a.store.getMeetingSince(r.Context(), user, projectID, id, meetingDetailRevisions{chunk, segment})
	if errors.Is(err, errMeetingRevisionReset) {
		apiError(w, http.StatusConflict, err.Error())
		return
	}
	a.meetingDetailResponse(w, user, projectID, detail, http.StatusOK, err)
}

func (a *App) readMeetingChanges(w http.ResponseWriter, r *http.Request, user, projectID, id, kind string) bool {
	query, ctx := r.URL.Query(), r.Context()
	if !query.Has("since") && !query.Has("through") {
		return false
	}
	after, through, ok := meetingRevisionRange(query)
	if !ok {
		apiError(w, http.StatusBadRequest, "Invalid meeting detail cursor")
		return true
	}
	if kind == "chunks" {
		page, err := meetingPage(ctx, a.store, user, projectID, id, func(tx *sql.Tx, _ meetingRow) (meetingChunkPage, error) {
			return readMeetingChunkChanges(ctx, tx, id, after, through)
		})
		meetingResponse(w, page, http.StatusOK, err)
	} else {
		page, err := meetingPage(ctx, a.store, user, projectID, id, func(tx *sql.Tx, _ meetingRow) (meetingSegmentPage, error) {
			return readMeetingSegmentChanges(ctx, tx, id, after, through)
		})
		meetingResponse(w, page, http.StatusOK, err)
	}
	return true
}

type meetingDetailRevisions struct {
	ChunkRevision   int64 `json:"chunk_revision"`
	SegmentRevision int64 `json:"segment_revision"`
}

func readMeetingDetailSince(ctx context.Context, tx *sql.Tx, m meetingRow, since *meetingDetailRevisions) (meetingDetail, error) {
	detail, err := readMeetingMetadata(ctx, tx, m)
	if err != nil {
		return detail, err
	}
	err = tx.QueryRowContext(ctx, `SELECT
		COALESCE((SELECT revision FROM project_meeting_detail_clock WHERE meeting_id=? AND kind='chunks'),0),
		COALESCE((SELECT revision FROM project_meeting_detail_clock WHERE meeting_id=? AND kind='segments'),0)`, m.ID, m.ID).
		Scan(&detail.ChunkRevision, &detail.SegmentRevision)
	if err != nil {
		return detail, err
	}
	// A client ahead of this database (e.g. after a restore) must start again.
	if since != nil && (since.ChunkRevision > detail.ChunkRevision || since.SegmentRevision > detail.SegmentRevision) {
		return detail, errMeetingRevisionReset
	}
	if since == nil {
		detail.meetingChunkPage, err = readMeetingChunkPage(ctx, tx, m.ID, 0)
		if err == nil {
			detail.meetingSegmentPage, err = readMeetingSegmentPage(ctx, tx, m.ID, meetingSegmentCursor{})
		}
	} else {
		detail.Chunks, detail.Segments = []meetingChunk{}, []meetingSegment{}
		if since.ChunkRevision >= 0 && since.ChunkRevision < detail.ChunkRevision {
			detail.meetingChunkPage, err = readMeetingChunkChanges(ctx, tx, m.ID, since.ChunkRevision, detail.ChunkRevision)
		}
		if err == nil && since.SegmentRevision >= 0 && since.SegmentRevision < detail.SegmentRevision {
			detail.meetingSegmentPage, err = readMeetingSegmentChanges(ctx, tx, m.ID, since.SegmentRevision, detail.SegmentRevision)
		}
	}
	return detail, err
}

func (s *Store) getMeetingSince(ctx context.Context, user, projectID, id string, since meetingDetailRevisions) (meetingDetail, error) {
	return meetingPage(ctx, s, user, projectID, id, func(tx *sql.Tx, m meetingRow) (meetingDetail, error) {
		return readMeetingDetailSince(ctx, tx, m, &since)
	})
}

// The upper bound is the point in time advertised by the head. If an item
// changes again while a client reads pages, the newer revision will be seen
// on the next poll. The scan remains bounded even during continuous recording.
func readMeetingChunkChanges(ctx context.Context, tx *sql.Tx, id string, after, through int64) (meetingChunkPage, error) {
	page := meetingChunkPage{Chunks: []meetingChunk{}}
	rows, err := meetingRows(ctx, tx, `SELECT c.seq,c.offset_ms,c.duration_ms,d.revision FROM project_meeting_detail_changes d
		JOIN project_meeting_chunks c ON c.meeting_id=d.meeting_id AND c.seq=CAST(d.row_id AS INTEGER)
		WHERE d.meeting_id=? AND d.kind='chunks' AND d.revision>? AND d.revision<=? ORDER BY d.revision LIMIT ?`, func(r *sql.Rows) (v meetingRevisionRow[meetingChunk], err error) {
		err = r.Scan(&v.value.Seq, &v.value.OffsetMs, &v.value.DurationMs, &v.revision)
		return
	}, id, after, through, meetingChunkPageSize+1)
	page.Chunks, page.NextChunkRevision = meetingChanges(rows, meetingChunkPageSize)
	return page, err
}

func readMeetingSegmentChanges(ctx context.Context, tx *sql.Tx, id string, after, through int64) (meetingSegmentPage, error) {
	rows, err := meetingRows(ctx, tx, `SELECT s.id,s.start_ms,s.end_ms,s.text,COALESCE(s.speaker,''),d.revision FROM project_meeting_detail_changes d
		JOIN project_meeting_segments s ON s.meeting_id=d.meeting_id AND s.id=d.row_id
		WHERE d.meeting_id=? AND d.kind='segments' AND d.revision>? AND d.revision<=? ORDER BY d.revision LIMIT ?`, func(r *sql.Rows) (v meetingRevisionRow[meetingSegment], err error) {
		err = r.Scan(&v.value.ID, &v.value.StartMs, &v.value.EndMs, &v.value.Text, &v.value.Speaker, &v.revision)
		return
	}, id, after, through, meetingSegmentPageSize+1)
	segments, next := meetingChanges(rows, meetingSegmentPageSize)
	return meetingSegmentPage{Segments: segments, NextSegmentRevision: next}, err
}

type meetingRevisionRow[T any] struct {
	value    T
	revision int64
}

func meetingChanges[T any](rows []meetingRevisionRow[T], limit int) ([]T, int64) {
	var next int64
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[limit-1].revision
	}
	values := make([]T, len(rows))
	for i, row := range rows {
		values[i] = row.value
	}
	return values, next
}

func meetingRevision(query url.Values, key string) (int64, bool) {
	values := query[key]
	if len(values) != 1 || values[0] == "" {
		return 0, false
	}
	// JSON clients must be able to represent the cursor exactly.
	v, err := strconv.ParseUint(values[0], 10, 53)
	return int64(v), err == nil
}

func meetingRevisionRange(query url.Values) (after, through int64, ok bool) {
	after, a := meetingRevision(query, "since")
	through, b := meetingRevision(query, "through")
	return after, through, a && b && after <= through && !query.Has("after")
}
