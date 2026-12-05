package workspace

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

const meetingChunkLease = 2 * time.Minute

var (
	errMeetingLease           = errors.New("meeting chunk lease is no longer owned by this worker")
	errMeetingInvalidSegments = errors.New("invalid meeting transcription segments")
	errMeetingInvalidAudio    = errors.New("meeting chunk audio is missing or corrupt")
)

type meetingChunkJob struct {
	MeetingID, ProjectID   string
	Seq, OffsetMs          int
	DurationMs, Attempts   int
	PreviousSpeechEndMs    int // absolute end of the latest segment from the contiguous previous chunk
	WAV, NextWAV           []byte
	audioErr               error
	lease                  string
	nextStartMs, nextEndMs int // relative to this chunk start; zero without contiguous next audio
}

// Segment starts belong to the center chunk. An end may extend into the next
// contiguous chunk. These offsets are relative to the claimed chunk's start.
type meetingSegmentInput struct {
	StartMs, EndMs int
	Text, Speaker  string
}

// claimMeetingChunk leases one pending chunk. Earlier pending chunks must be
// resolved first. Active recordings wait for the next sequence as lookahead.
// Inactive recordings process the available contiguous prefix; this may force
// a speech boundary even if uploads later resume. A finished recording can
// no longer receive missing uploads, so processing may skip sequence gaps.
func (s *Store) claimMeetingChunk(ctx context.Context) (meetingChunkJob, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return meetingChunkJob{}, err
	}
	defer tx.Rollback()
	var job meetingChunkJob
	now := time.Now()
	err = tx.QueryRowContext(ctx, `SELECT m.id,m.project_id,c.seq,c.offset_ms,c.duration_ms,c.attempts FROM project_meeting_chunks c
		JOIN project_meetings m ON m.id=c.meeting_id JOIN projects p ON p.id=m.project_id
		WHERE p.archived=0 AND c.state='pending' AND c.ready_at<=? AND (
		 (m.status='recording' AND
		  (c.seq=1 OR EXISTS(SELECT 1 FROM project_meeting_chunks WHERE meeting_id=m.id AND seq=c.seq-1)) AND
		  (m.activity_at<=? OR EXISTS(SELECT 1 FROM project_meeting_chunks WHERE meeting_id=m.id AND seq=c.seq+1))) OR
		 m.status='processing') AND NOT EXISTS(
		  SELECT 1 FROM project_meeting_chunks prior WHERE prior.meeting_id=m.id AND prior.state='pending' AND prior.seq<c.seq)
		ORDER BY c.ready_at,m.created_at,m.id,c.seq LIMIT 1`, now.UnixMilli(), now.Add(-meetingStaleAfter).UnixMilli()).
		Scan(&job.MeetingID, &job.ProjectID, &job.Seq, &job.OffsetMs, &job.DurationMs, &job.Attempts)
	if err != nil {
		return meetingChunkJob{}, err
	}
	job.lease = chatmodel.NewID()
	if _, err := tx.ExecContext(ctx, `UPDATE project_meeting_chunks SET lease=?,ready_at=? WHERE meeting_id=? AND seq=?`,
		job.lease, now.Add(meetingChunkLease).UnixMilli(), job.MeetingID, job.Seq); err != nil {
		return meetingChunkJob{}, err
	}
	ref, err := readMeetingAudioRef(ctx, tx, job.MeetingID, job.Seq)
	if err != nil {
		return meetingChunkJob{}, err
	}
	prev, err := readMeetingNeighbor(ctx, tx, job.MeetingID, job.Seq-1)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return meetingChunkJob{}, err
	}
	if err == nil && meetingCloseEnough(prev.OffsetMs+prev.DurationMs, job.OffsetMs) {
		if err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(end_ms),0) FROM project_meeting_segments WHERE meeting_id=? AND seq=?`, job.MeetingID, prev.Seq).Scan(&job.PreviousSpeechEndMs); err != nil {
			return meetingChunkJob{}, err
		}
	}
	next, err := readMeetingNeighbor(ctx, tx, job.MeetingID, job.Seq+1)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return meetingChunkJob{}, err
	}
	var nextRef meetingAudioRef
	lookahead := err == nil && meetingCloseEnough(job.OffsetMs+job.DurationMs, next.OffsetMs)
	if lookahead {
		nextRef, err = readMeetingAudioRef(ctx, tx, job.MeetingID, next.Seq)
		lookahead = err == nil
	}
	if err := tx.Commit(); err != nil {
		return meetingChunkJob{}, err
	}
	// 可阻塞的音频 I/O 不持有数据库连接。只有当前分片读取失败会影响此任务。
	job.WAV, job.audioErr = s.loadMeetingAudio(ctx, job.MeetingID, job.Seq, ref)
	if job.audioErr == nil && lookahead {
		job.NextWAV, _ = s.loadMeetingAudio(ctx, job.MeetingID, next.Seq, nextRef)
		if len(job.NextWAV) != 0 {
			job.nextStartMs = next.OffsetMs - job.OffsetMs
			job.nextEndMs = job.nextStartMs + next.DurationMs
		}
	}
	return job, nil
}

func readMeetingNeighbor(ctx context.Context, tx *sql.Tx, id string, seq int) (meetingChunk, error) {
	var c meetingChunk
	err := tx.QueryRowContext(ctx, `SELECT seq,offset_ms,duration_ms FROM project_meeting_chunks WHERE meeting_id=? AND seq=?`, id, seq).Scan(&c.Seq, &c.OffsetMs, &c.DurationMs)
	return c, err
}

func meetingCloseEnough(x, y int) bool {
	return x-y >= -meetingRoundingMs && x-y <= meetingRoundingMs
}

func (s *Store) applyMeetingChunk(ctx context.Context, job meetingChunkJob, segments []meetingSegmentInput) error {
	if len(segments) > 256 {
		return fmt.Errorf("%w: too many segments for chunk %d", errMeetingInvalidSegments, job.Seq)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := updateMeetingLease(ctx, tx, job, "done", 0, job.Attempts); err != nil {
		return err
	}
	maxEnd := max(job.DurationMs, job.nextEndMs)
	for i, segment := range segments {
		text := strings.TrimSpace(segment.Text)
		if text == "" {
			continue
		}
		end := min(segment.EndMs, maxEnd)
		if segment.StartMs < 0 || segment.StartMs >= job.DurationMs || segment.EndMs > maxEnd+meetingRoundingMs || end <= segment.StartMs || len(text) > 16*1024 {
			return fmt.Errorf("%w: chunk %d segment %d has invalid time or text", errMeetingInvalidSegments, job.Seq, i)
		}
		if segment.Speaker != "" {
			if !validMeetingKey(segment.Speaker) {
				return fmt.Errorf("%w: chunk %d segment %d has an invalid speaker", errMeetingInvalidSegments, job.Seq, i)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO project_meeting_speakers(meeting_id,id,name) VALUES(?,?,?) ON CONFLICT(meeting_id,id) DO NOTHING`,
				job.MeetingID, segment.Speaker, segment.Speaker); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO project_meeting_segments(meeting_id,id,seq,start_ms,end_ms,text,speaker) VALUES(?,?,?,?,?,?,NULLIF(?,''))`,
			job.MeetingID, chatmodel.NewID(), job.Seq, job.OffsetMs+segment.StartMs, job.OffsetMs+end, text, segment.Speaker); err != nil {
			return err
		}
	}
	if err := finalizeMeeting(ctx, tx, job.MeetingID); err != nil {
		return err
	}
	return tx.Commit()
}

// Retry scheduling and terminal failures are durable. An abandoned claim can
// be resumed when its finite lease expires, without risking a stale worker
// committing after the replacement worker has claimed it.
func (s *Store) releaseMeetingChunk(ctx context.Context, job meetingChunkJob, retryAfter time.Duration, terminal, inferenceFailed bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	state, readyAt := "pending", time.Now().Add(retryAfter).UnixMilli()
	if terminal {
		state, readyAt = "failed", 0
	}
	failures := job.Attempts
	if inferenceFailed {
		failures++
	}
	if err := updateMeetingLease(ctx, tx, job, state, readyAt, failures); err != nil {
		return err
	}
	if terminal {
		if err := finalizeMeeting(ctx, tx, job.MeetingID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func updateMeetingLease(ctx context.Context, tx *sql.Tx, job meetingChunkJob, state string, readyAt int64, attempts int) error {
	res, err := tx.ExecContext(ctx, `UPDATE project_meeting_chunks SET state=?,lease='',ready_at=?,attempts=? WHERE meeting_id=? AND seq=? AND state='pending' AND lease=? AND lease<>''`,
		state, readyAt, attempts, job.MeetingID, job.Seq, job.lease)
	if err != nil {
		return err
	}
	count, err := res.RowsAffected()
	if err == nil && count != 1 {
		err = errMeetingLease
	}
	return err
}
