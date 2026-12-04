package workspace

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	chatmodel "spool/internal/model"
)

const (
	meetingChunkPageSize = 256
	// 转义后的 JSON 字符最多占 6 字节。即使每段文本达到 16 KiB，单页也远小于客户端响应上限。
	meetingSegmentPageSize = 128
)

type meetingChunkPage struct {
	Chunks            []meetingChunk `json:"chunks"`
	NextChunkSeq      int            `json:"next_chunk_seq,omitempty"`
	NextChunkRevision int64          `json:"next_chunk_revision,omitempty"`
}

type meetingSegmentPage struct {
	Segments            []meetingSegment `json:"segments"`
	NextSegmentCursor   string           `json:"next_segment_cursor,omitempty"`
	NextSegmentRevision int64            `json:"next_segment_revision,omitempty"`
}

type meetingSegmentCursor struct {
	start, end int
	id         string
}

func parseMeetingSegmentCursor(raw string) (meetingSegmentCursor, bool) {
	if raw == "" {
		return meetingSegmentCursor{}, true
	}
	fields := strings.SplitN(raw, ".", 3)
	if len(fields) != 3 || !chatmodel.ValidID(fields[2]) {
		return meetingSegmentCursor{}, false
	}
	start, startOK := meetingNumber(fields[0], 0, meetingMaxDurationMs-1)
	end, endOK := meetingNumber(fields[1], 1, meetingMaxDurationMs)
	return meetingSegmentCursor{start, end, fields[2]}, startOK && endOK && start < end
}

func readMeetingChunkPage(ctx context.Context, tx *sql.Tx, id string, after int) (meetingChunkPage, error) {
	chunks, err := meetingRows(ctx, tx, `SELECT seq,offset_ms,duration_ms FROM project_meeting_chunks
		WHERE meeting_id=? AND seq>? ORDER BY seq LIMIT ?`, func(r *sql.Rows) (v meetingChunk, err error) {
		err = r.Scan(&v.Seq, &v.OffsetMs, &v.DurationMs)
		return
	}, id, after, meetingChunkPageSize+1)
	page := meetingChunkPage{Chunks: chunks}
	if len(chunks) > meetingChunkPageSize {
		page.Chunks = chunks[:meetingChunkPageSize]
		page.NextChunkSeq = page.Chunks[len(page.Chunks)-1].Seq
	}
	return page, err
}

func readMeetingSegmentPage(ctx context.Context, tx *sql.Tx, id string, after meetingSegmentCursor) (meetingSegmentPage, error) {
	segments, err := meetingRows(ctx, tx, `SELECT id,start_ms,end_ms,text,COALESCE(speaker,'') FROM project_meeting_segments
		WHERE meeting_id=? AND (start_ms,end_ms,id)>(?,?,?) ORDER BY start_ms,end_ms,id LIMIT ?`, func(r *sql.Rows) (v meetingSegment, err error) {
		err = r.Scan(&v.ID, &v.StartMs, &v.EndMs, &v.Text, &v.Speaker)
		return
	}, id, after.start, after.end, after.id, meetingSegmentPageSize+1)
	page := meetingSegmentPage{Segments: segments}
	if len(segments) > meetingSegmentPageSize {
		page.Segments = segments[:meetingSegmentPageSize]
		last := page.Segments[len(page.Segments)-1]
		page.NextSegmentCursor = strconv.Itoa(last.StartMs) + "." + strconv.Itoa(last.EndMs) + "." + last.ID
	}
	return page, err
}

func meetingPage[T any](ctx context.Context, s *Store, user, projectID, id string, read func(*sql.Tx, meetingRow) (T, error)) (T, error) {
	var zero T
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	access, err := readMeetingAccess(ctx, tx, user, projectID)
	if err != nil {
		return zero, err
	}
	m, err := readMeetingRow(ctx, tx, access, projectID, id)
	if err != nil {
		return zero, err
	}
	return read(tx, m)
}
