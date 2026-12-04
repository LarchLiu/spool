package workspace

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"time"

	"spool/internal/asr"
	chatmodel "spool/internal/model"
)

const meetingDiarizationSchema = `
CREATE TABLE IF NOT EXISTS project_meeting_diarization (
 meeting_id TEXT PRIMARY KEY REFERENCES project_meetings(id) ON DELETE CASCADE,
 lease TEXT NOT NULL DEFAULT '',
 ready_at INTEGER NOT NULL DEFAULT 0,
 failures INTEGER NOT NULL DEFAULT 0,
 complete INTEGER NOT NULL DEFAULT 0
);
`

const (
	meetingDiarizationPassTimeout = asr.DiarizationTimeout + 2*time.Minute
	meetingDiarizationLease       = meetingDiarizationPassTimeout + time.Minute
	meetingDiarizationSegments    = 10000
	meetingDiarizationFailures    = 3
	meetingDiarizationPCMBytesMs  = asr.RequiredSampleRate * (asr.RequiredBitsPerSample / 8) / 1000
)

var errMeetingDiarizationLease = errors.New("meeting diarization is no longer eligible or leased by this worker")

type meetingDiarizationJob struct {
	id, lease  string
	durationMs int
	failures   int
}

// RunMeetingDiarization performs at most one post-meeting job. It does nothing
// when the local runtime/models are not configured or no meeting is eligible.
// The caller owns scheduling and cancellation through the App lifecycle.
func (a *App) RunMeetingDiarization(ctx context.Context) error {
	if a.asr == nil || !a.asr.DiarizationAvailable() {
		return nil
	}
	return a.store.runMeetingDiarization(ctx, a.asr.Diarize)
}

func (s *Store) runMeetingDiarization(ctx context.Context, infer func(context.Context, string, int) ([]asr.SpeakerTurn, error)) error {
	pass, cancel := context.WithTimeout(ctx, meetingDiarizationPassTimeout)
	defer cancel()
	job, err := s.claimMeetingDiarization(pass)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	inferenceFailed, err := s.diarizeMeeting(pass, job, infer)
	if err == nil {
		return nil
	}
	// 只将实际的推理错误计入失败次数；退出时仍使用独立的短上下文释放租约。
	release, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer stop()
	failures := job.failures
	delay := time.Minute
	switch {
	case ctx.Err() != nil, errors.Is(err, errMeetingDiarizationLease):
		delay, err = 0, nil
	case errors.Is(err, asr.ErrDiarizationDeferred):
		delay, err = meetingDiarizationPollInterval, nil
	case errors.Is(err, asr.ErrBusy), errors.Is(err, asr.ErrUnavailable):
		err = nil
	case inferenceFailed && !errors.Is(err, asr.ErrInputPreparation):
		failures++
		delay = 5 * time.Minute
	}
	return errors.Join(err, s.releaseMeetingDiarization(release, job, failures, delay))
}

func (s *Store) claimMeetingDiarization(ctx context.Context) (meetingDiarizationJob, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return meetingDiarizationJob{}, err
	}
	defer tx.Rollback()
	now := time.Now()
	var job meetingDiarizationJob
	err = tx.QueryRowContext(ctx, `SELECT m.id,m.duration_ms,COALESCE(d.failures,0) FROM project_meetings m
		JOIN projects p ON p.id=m.project_id LEFT JOIN project_meeting_diarization d ON d.meeting_id=m.id
		WHERE p.archived=0 AND m.status IN ('complete','interrupted') AND m.last_seq IS NOT NULL
		AND m.duration_ms BETWEEN 1 AND ? AND COALESCE(d.ready_at,0)<=?
		AND COALESCE(d.complete,0)=0 AND COALESCE(d.failures,0)<?
		AND NOT EXISTS(SELECT 1 FROM project_meeting_diarization active WHERE active.lease<>'' AND active.ready_at>?)
		AND EXISTS(SELECT 1 FROM project_meeting_segments g WHERE g.meeting_id=m.id AND g.speaker IS NULL AND g.speaker_edited=0)
		ORDER BY m.created_at,m.id LIMIT 1`, asr.DiarizationMaxDurationMs, now.UnixMilli(), meetingDiarizationFailures, now.UnixMilli()).
		Scan(&job.id, &job.durationMs, &job.failures)
	if err != nil {
		return meetingDiarizationJob{}, err
	}
	job.lease = chatmodel.NewID()
	_, err = tx.ExecContext(ctx, `INSERT INTO project_meeting_diarization(meeting_id,lease,ready_at) VALUES(?,?,?)
		ON CONFLICT(meeting_id) DO UPDATE SET lease=excluded.lease,ready_at=excluded.ready_at`,
		job.id, job.lease, now.Add(meetingDiarizationLease).UnixMilli())
	if err != nil {
		return meetingDiarizationJob{}, err
	}
	return job, tx.Commit()
}

func (s *Store) releaseMeetingDiarization(ctx context.Context, job meetingDiarizationJob, failures int, delay time.Duration) error {
	_, err := s.db.ExecContext(ctx, `UPDATE project_meeting_diarization SET lease='',ready_at=?,failures=? WHERE meeting_id=? AND lease=?`,
		time.Now().Add(delay).UnixMilli(), failures, job.id, job.lease)
	return err
}

func (s *Store) diarizeMeeting(ctx context.Context, job meetingDiarizationJob, infer func(context.Context, string, int) ([]asr.SpeakerTurn, error)) (inferenceFailed bool, err error) {
	file, err := os.CreateTemp("", "spool-meeting-diarization-*.wav")
	if err != nil {
		return false, err
	}
	defer os.Remove(file.Name())
	coverage, err := s.writeMeetingDiarizationWAV(ctx, job, file)
	if err = errors.Join(err, file.Close()); err != nil {
		return false, err
	}
	turns, err := infer(ctx, file.Name(), job.durationMs)
	if err != nil {
		return true, err
	}
	return false, s.applyMeetingDiarization(ctx, job, meetingDiarizationClusters(turns, coverage))
}

type meetingDiarizationSpan struct{ start, end int }

func (s *Store) writeMeetingDiarizationWAV(ctx context.Context, job meetingDiarizationJob, file *os.File) ([]meetingDiarizationSpan, error) {
	// Terminal audio is immutable. Read only the chunk index first, then one
	// BLOB at a time so no transaction (or whole meeting) is kept in memory.
	rows, err := s.db.QueryContext(ctx, `SELECT seq,offset_ms FROM project_meeting_chunks WHERE meeting_id=? ORDER BY seq`, job.id)
	if err != nil {
		return nil, err
	}
	var chunks []meetingChunk
	for rows.Next() {
		var v meetingChunk
		if err := rows.Scan(&v.Seq, &v.OffsetMs); err != nil {
			rows.Close()
			return nil, err
		}
		chunks = append(chunks, v)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if job.durationMs <= 0 || job.durationMs > asr.DiarizationMaxDurationMs {
		return nil, errors.New("invalid meeting diarization duration")
	}
	header := asr.EncodePCM16WAV(nil, asr.RequiredSampleRate)
	pcmBytes := job.durationMs * meetingDiarizationPCMBytesMs
	binary.LittleEndian.PutUint32(header[4:8], uint32(pcmBytes+36))
	binary.LittleEndian.PutUint32(header[40:44], uint32(pcmBytes))
	if _, err := file.WriteAt(header, 0); err != nil {
		return nil, err
	}
	// Unwritten regions read back as silence. Offsets never slide together
	// across an upload gap; the label projection also masks these regions.
	if err := file.Truncate(int64(len(header) + pcmBytes)); err != nil {
		return nil, err
	}
	var coverage []meetingDiarizationSpan
	writtenEnd := 0
	for _, chunk := range chunks {
		if chunk.OffsetMs < 0 || chunk.OffsetMs >= job.durationMs {
			return nil, errors.New("invalid diarization chunk offset")
		}
		var wav []byte
		err := s.db.QueryRowContext(ctx, `SELECT wav FROM project_meeting_audio WHERE meeting_id=? AND seq=?`, job.id, chunk.Seq).Scan(&wav)
		if err != nil {
			return nil, err
		}
		info, err := asr.ParseWAV(wav)
		if err != nil {
			return nil, err
		}
		offset := chunk.OffsetMs * meetingDiarizationPCMBytesMs
		// Independently rounded chunk boundaries may overlap by a sample or
		// millisecond. Keep earlier audio and trim only the overlap.
		start, end := max(writtenEnd, offset), min(pcmBytes, offset+info.DataSize)
		if start >= end {
			continue
		}
		if _, err := file.WriteAt(wav[info.DataOffset+start-offset:info.DataOffset+end-offset], int64(len(header)+start)); err != nil {
			return nil, err
		}
		writtenEnd = end
		coverage = appendMeetingDiarizationSpan(coverage, meetingDiarizationSpan{
			start / meetingDiarizationPCMBytesMs, end / meetingDiarizationPCMBytesMs,
		})
	}
	return coverage, nil
}

func appendMeetingDiarizationSpan(spans []meetingDiarizationSpan, v meetingDiarizationSpan) []meetingDiarizationSpan {
	if v.end <= v.start {
		return spans
	}
	if n := len(spans); n != 0 && v.start <= spans[n-1].end {
		spans[n-1].end = max(spans[n-1].end, v.end)
		return spans
	}
	return append(spans, v)
}

// Reindex the model's anonymous clusters by first recorded turn. Union a
// cluster's overlapping turns, but never bridge silence or missing audio.
func meetingDiarizationClusters(turns []asr.SpeakerTurn, coverage []meetingDiarizationSpan) [][]meetingDiarizationSpan {
	slices.SortFunc(turns, func(a, b asr.SpeakerTurn) int { return cmp.Compare(a.StartMs, b.StartMs) })
	byCluster := map[int][]meetingDiarizationSpan{}
	for _, turn := range turns {
		byCluster[turn.Cluster] = appendMeetingDiarizationSpan(byCluster[turn.Cluster], meetingDiarizationSpan{turn.StartMs, turn.EndMs})
	}
	// Both lists are ordered nonoverlapping spans. Use a linear intersection
	// per cluster, rather than walking every gap for each overlapping turn.
	type recordedCluster struct {
		modelID int
		spans   []meetingDiarizationSpan
	}
	var recorded []recordedCluster
	for id, spans := range byCluster {
		var clipped []meetingDiarizationSpan
		for i, j := 0, 0; i < len(spans) && j < len(coverage); {
			x, y := spans[i], coverage[j]
			clipped = appendMeetingDiarizationSpan(clipped, meetingDiarizationSpan{max(x.start, y.start), min(x.end, y.end)})
			if x.end <= y.end {
				i++
			} else {
				j++
			}
		}
		if len(clipped) != 0 {
			recorded = append(recorded, recordedCluster{id, clipped})
		}
	}
	slices.SortFunc(recorded, func(a, b recordedCluster) int {
		return cmp.Or(cmp.Compare(a.spans[0].start, b.spans[0].start), cmp.Compare(a.spans[0].end, b.spans[0].end), cmp.Compare(a.modelID, b.modelID))
	})
	clusters := make([][]meetingDiarizationSpan, 0, len(recorded))
	for _, cluster := range recorded {
		clusters = append(clusters, cluster.spans)
	}
	return clusters
}

// Give a transcript segment the cluster with greatest total overlap, leaving
// ties and uncovered speech unlabeled instead of inventing a speaker.
func meetingDiarizationSpeaker(segment meetingDiarizationSpan, clusters [][]meetingDiarizationSpan) int {
	best, bestOverlap := 0, 0
	for n, spans := range clusters {
		i := sort.Search(len(spans), func(i int) bool { return spans[i].end > segment.start })
		overlap := 0
		for ; i < len(spans) && spans[i].start < segment.end; i++ {
			overlap += min(segment.end, spans[i].end) - max(segment.start, spans[i].start)
		}
		switch {
		case overlap > bestOverlap:
			best, bestOverlap = n+1, overlap
		case overlap == bestOverlap:
			best = 0
		}
	}
	return best
}

func (s *Store) applyMeetingDiarization(ctx context.Context, job meetingDiarizationJob, clusters [][]meetingDiarizationSpan) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE project_meeting_diarization SET complete=1,lease='',ready_at=0
		WHERE meeting_id=? AND lease=? AND ready_at>? AND EXISTS(
		SELECT 1 FROM project_meetings m JOIN projects p ON p.id=m.project_id
		WHERE m.id=? AND p.archived=0 AND m.status IN ('complete','interrupted') AND m.last_seq IS NOT NULL)`,
		job.id, job.lease, time.Now().UnixMilli(), job.id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errMeetingDiarizationLease
	}
	if len(clusters) == 0 {
		return tx.Commit()
	}
	type assignment struct {
		segment string
		speaker int
	}
	var assignments []assignment
	rows, err := tx.QueryContext(ctx, `SELECT id,start_ms,end_ms FROM project_meeting_segments
		WHERE meeting_id=? AND speaker IS NULL AND speaker_edited=0 LIMIT ?`, job.id, meetingDiarizationSegments+1)
	if err != nil {
		return err
	}
	for n := 0; rows.Next(); n++ {
		if n == meetingDiarizationSegments {
			rows.Close()
			return tx.Commit() // Bound per-meeting work; keep the transcript as-is.
		}
		var id string
		var span meetingDiarizationSpan
		if err := rows.Scan(&id, &span.start, &span.end); err != nil {
			rows.Close()
			return err
		}
		if speaker := meetingDiarizationSpeaker(span, clusters); speaker != 0 {
			assignments = append(assignments, assignment{id, speaker})
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	ids := make(map[int]string)
	for _, v := range assignments {
		id, ok := ids[v.speaker]
		if !ok {
			id = fmt.Sprintf("diarization-%d", v.speaker)
			name := fmt.Sprintf("Speaker %d", v.speaker)
			if _, err := tx.ExecContext(ctx, `INSERT INTO project_meeting_speakers(meeting_id,id,name) VALUES(?,?,?)
				ON CONFLICT(meeting_id,id) DO NOTHING`, job.id, id, name); err != nil {
				return err
			}
			ids[v.speaker] = id
		}
		if _, err := tx.ExecContext(ctx, `UPDATE project_meeting_segments SET speaker=?
			WHERE meeting_id=? AND id=? AND speaker IS NULL AND speaker_edited=0`, id, job.id, v.segment); err != nil {
			return err
		}
	}
	return tx.Commit()
}
