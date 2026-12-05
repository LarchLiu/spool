package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"spool/internal/asr"
	chatmodel "spool/internal/model"
)

const (
	meetingDialogueLeaseTTL     = 45 * time.Second
	meetingDialogueLeaseRenewal = 15 * time.Second
	meetingDialogueMaxStall     = 10 * time.Minute
)

type meetingDialogueJob struct {
	id, lease                      string
	durationMs, speakers, attempts int
}

func (s *Store) claimMeetingDialogue(ctx context.Context) (meetingDialogueJob, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return meetingDialogueJob{}, err
	}
	defer tx.Rollback()
	now := time.Now()
	var job meetingDialogueJob
	err = tx.QueryRowContext(ctx, `SELECT m.id,m.duration_ms,d.speaker_count,d.attempts FROM project_meeting_dialogue d
	 JOIN project_meetings m ON m.id=d.meeting_id JOIN projects p ON p.id=m.project_id
	 WHERE p.archived=0 AND m.status='complete' AND d.status IN ('pending','running') AND d.ready_at<=?
	 AND NOT EXISTS(SELECT 1 FROM project_meeting_dialogue x WHERE x.status='running' AND x.ready_at>?)
	 ORDER BY d.ready_at,m.created_at,m.id LIMIT 1`, now.UnixMilli(), now.UnixMilli()).Scan(&job.id, &job.durationMs, &job.speakers, &job.attempts)
	if err != nil {
		return job, err
	}
	job.lease = chatmodel.NewID()
	_, err = tx.ExecContext(ctx, `UPDATE project_meeting_dialogue SET status='running',lease=?,ready_at=? WHERE meeting_id=?`,
		job.lease, now.Add(meetingDialogueLeaseTTL).UnixMilli(), job.id)
	if err != nil {
		return job, err
	}
	return job, tx.Commit()
}

// 所有生成写入都受同一租约保护。上一个进程持有的租约失效后，即使推理刚返回也不能发布。
const activeMeetingDialogueLease = ` WHERE meeting_id=? AND status='running' AND lease=? AND ready_at>?
 AND EXISTS(SELECT 1 FROM project_meetings m JOIN projects p ON p.id=m.project_id
 WHERE m.id=project_meeting_dialogue.meeting_id AND m.status='complete' AND p.archived=0)`

func meetingDialogueLeaseResult(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errMeetingDialogueLease
	}
	return nil
}

func (s *Store) renewMeetingDialogue(ctx context.Context, job meetingDialogueJob) error {
	now := time.Now()
	return meetingDialogueLeaseResult(s.db.ExecContext(ctx, `UPDATE project_meeting_dialogue SET ready_at=?`+activeMeetingDialogueLease,
		now.Add(meetingDialogueLeaseTTL).UnixMilli(), job.id, job.lease, now.UnixMilli()))
}

var (
	errMeetingDialogueAcousticsUnavailable   = errors.New("meeting dialogue acoustic resources are unavailable")
	errMeetingDialogueRecognitionUnavailable = errors.New("meeting dialogue recognition resources are temporarily unavailable")
)

type meetingDialogueInference struct {
	split                dialogueSplitter
	recognize            func(context.Context, []asr.DialogueWindow) ([][]asr.DialogueToken, error)
	embed                dialogueEmbedder
	acousticFingerprint  func(context.Context) (string, error)
	checkAcoustics       func(long bool) error
	recognitionAvailable func() bool
}

func (a *App) runMeetingDialogue(ctx context.Context) (bool, error) {
	if a.asr == nil {
		return false, nil
	}
	return a.store.runMeetingDialoguePass(ctx, meetingDialogueInference{
		split:                a.asr.DiarizeDialogue,
		recognize:            a.asr.TranscribeDialogueBatch,
		embed:                a.asr.SpeakerEmbeddings,
		acousticFingerprint:  a.asr.DialogueAcousticFingerprint,
		recognitionAvailable: a.asr.DialogueRecognitionAvailable,
		checkAcoustics: func(long bool) error {
			if long {
				if a.asr.SpeakerEmbeddingsAvailable() {
					return nil
				}
			} else if a.asr.DiarizationAvailable() {
				return nil
			}
			status := a.asr.BaseStatus()
			if status.Installing || status.DialogueInstalling {
				return asr.ErrUnavailable
			}
			return errMeetingDialogueAcousticsUnavailable
		},
	})
}

func (s *Store) runMeetingDialogue(ctx context.Context, split dialogueSplitter, recognize func(context.Context, []asr.DialogueWindow) ([][]asr.DialogueToken, error)) (bool, error) {
	return s.runMeetingDialoguePass(ctx, meetingDialogueInference{split: split, recognize: recognize})
}

func (s *Store) runMeetingDialoguePass(ctx context.Context, inference meetingDialogueInference) (bool, error) {
	job, err := s.claimMeetingDialogue(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	timeout := meetingDialoguePassTimeout
	if job.durationMs > asr.DialogueMaxDurationMs {
		timeout = 2 * time.Hour
	}
	pass, cancel := context.WithTimeout(ctx, timeout)
	done := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(meetingDialogueLeaseRenewal)
		defer ticker.Stop()
		for {
			select {
			case <-pass.Done():
				done <- nil
				return
			case <-ticker.C:
				if err := s.renewMeetingDialogue(pass, job); err != nil {
					if pass.Err() != nil {
						err = nil
					}
					cancel()
					done <- err
					return
				}
			}
		}
	}()
	detected, err := s.buildMeetingDialogue(pass, job, inference)
	if err == nil {
		err = s.saveMeetingDialogue(pass, job, detected)
	}
	cancel()
	leaseErr := <-done
	if err == nil {
		return true, nil
	}
	cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer stop()
	releaseErr := s.releaseMeetingDialogue(cleanup, job, err, ctx.Err() != nil || leaseErr != nil)
	if ctx.Err() != nil || errors.Is(err, asr.ErrDiarizationDeferred) || errors.Is(err, asr.ErrBusy) || errors.Is(err, asr.ErrUnavailable) ||
		errors.Is(err, errMeetingDialogueAcousticsUnavailable) || errors.Is(err, errMeetingDialogueRecognitionUnavailable) {
		err = nil
	}
	return true, errors.Join(err, leaseErr, releaseErr)
}

func (s *Store) releaseMeetingDialogue(ctx context.Context, job meetingDialogueJob, failure error, stopping bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var stalled int64
	if err := tx.QueryRowContext(ctx, `SELECT stalled_since FROM project_meeting_dialogue WHERE meeting_id=? AND lease=?`, job.id, job.lease).Scan(&stalled); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	now := time.Now()
	status, delay := "pending", time.Minute
	switch {
	case stopping, errors.Is(failure, errMeetingDialogueLease):
		delay = 0
	case errors.Is(failure, errMeetingDialogueAcousticsUnavailable):
		status, delay = "failed", 0
	case errors.Is(failure, errMeetingDialogueRecognitionUnavailable):
		// Keep the final speaker groups and any recognized batches. Resource
		// downtime is not contention and must not consume the stall budget.
		stalled, delay = 0, meetingDiarizationPollInterval
	case errors.Is(failure, asr.ErrDiarizationDeferred), errors.Is(failure, asr.ErrBusy), errors.Is(failure, asr.ErrUnavailable):
		delay = meetingDiarizationPollInterval
		if stalled == 0 {
			stalled = now.UnixMilli()
		} else if now.Sub(time.UnixMilli(stalled)) >= meetingDialogueMaxStall {
			status = "failed"
		}
	default:
		job.attempts++
		if job.attempts >= meetingDialogueAttempts {
			status = "failed"
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE project_meeting_dialogue SET status=?,lease='',ready_at=?,attempts=?,stalled_since=? WHERE meeting_id=? AND lease=?`,
		status, now.Add(delay).UnixMilli(), job.attempts, stalled, job.id, job.lease); err != nil {
		return err
	}
	if status == "failed" {
		if err := clearMeetingDialogueProgress(ctx, tx, job.id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func clearMeetingDialogueProgress(ctx context.Context, tx *sql.Tx, id string) error {
	if err := clearMeetingAcousticProgress(ctx, tx, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM project_meeting_dialogue_progress WHERE meeting_id=?`, id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM project_meeting_dialogue_lines WHERE meeting_id=?`, id)
	return err
}

type meetingDialogueProgress struct {
	clusters              [][]meetingDiarizationSpan
	nextWindow, lineCount int
}

func (s *Store) readMeetingDialogueProgress(ctx context.Context, id string) (p meetingDialogueProgress, err error) {
	var encoded string
	err = s.db.QueryRowContext(ctx, `SELECT clusters,next_window,line_count FROM project_meeting_dialogue_progress WHERE meeting_id=?`, id).
		Scan(&encoded, &p.nextWindow, &p.lineCount)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	var clusters [][][2]int
	if err := json.Unmarshal([]byte(encoded), &clusters); err != nil {
		return p, err
	}
	for _, cluster := range clusters {
		spans := make([]meetingDiarizationSpan, 0, len(cluster))
		for _, span := range cluster {
			spans = append(spans, meetingDiarizationSpan{span[0], span[1]})
		}
		p.clusters = append(p.clusters, spans)
	}
	return p, nil
}

func (s *Store) saveMeetingDialogueClusters(ctx context.Context, job meetingDialogueJob, clusters [][]meetingDiarizationSpan) error {
	encodedClusters := make([][][2]int, 0, len(clusters))
	for _, spans := range clusters {
		cluster := make([][2]int, 0, len(spans))
		for _, span := range spans {
			cluster = append(cluster, [2]int{span.start, span.end})
		}
		encodedClusters = append(encodedClusters, cluster)
	}
	encoded, err := json.Marshal(encodedClusters)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := markMeetingDialogueProgress(ctx, tx, job); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO project_meeting_dialogue_progress(meeting_id,clusters) VALUES(?,?)`, job.id, string(encoded)); err != nil {
		return err
	}
	if err := clearMeetingAcousticProgress(ctx, tx, job.id); err != nil {
		return err
	}
	return tx.Commit()
}

func markMeetingDialogueProgress(ctx context.Context, tx *sql.Tx, job meetingDialogueJob) error {
	return meetingDialogueLeaseResult(tx.ExecContext(ctx, `UPDATE project_meeting_dialogue SET stalled_since=0`+activeMeetingDialogueLease,
		job.id, job.lease, time.Now().UnixMilli()))
}

func (s *Store) saveMeetingDialogueBatch(ctx context.Context, job meetingDialogueJob, p meetingDialogueProgress, next int, lines []meetingDialogueLine) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := markMeetingDialogueProgress(ctx, tx, job); err != nil {
		return err
	}
	if err := meetingDialogueLeaseResult(tx.ExecContext(ctx, `UPDATE project_meeting_dialogue_progress SET next_window=?,line_count=?
	 WHERE meeting_id=? AND next_window=?`, next, p.lineCount+len(lines), job.id, p.nextWindow)); err != nil {
		return err
	}
	// 正在生成的行仅作为检查点。读取、校对和纪要都要等 complete 才能看到它们。
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO project_meeting_dialogue_lines(meeting_id,idx,start_ms,end_ms,text,speaker) VALUES(?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i, line := range lines {
		if _, err := stmt.ExecContext(ctx, job.id, p.lineCount+i+1, line.StartMs, line.EndMs, line.Text, line.Speaker); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) meetingDialogueWindows(ctx context.Context, job meetingDialogueJob) ([]meetingDiarizationSpan, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT start_ms,end_ms FROM project_meeting_segments WHERE meeting_id=? ORDER BY start_ms,end_ms,id LIMIT ?`, job.id, meetingDialogueMaxWindows+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var spans []meetingDiarizationSpan
	for n := 0; rows.Next(); n++ {
		var span meetingDiarizationSpan
		if err := rows.Scan(&span.start, &span.end); err != nil {
			return nil, err
		}
		if n >= meetingDialogueMaxWindows {
			return nil, errors.New("too many dialogue transcription windows")
		}
		if len(spans) > 0 {
			span.start = max(span.start, spans[len(spans)-1].end)
		}
		span.end = min(span.end, job.durationMs)
		for span.end > span.start {
			if len(spans) >= meetingDialogueMaxWindows {
				return nil, errors.New("too many dialogue transcription windows")
			}
			end := min(span.end, span.start+60_000)
			spans = append(spans, meetingDiarizationSpan{span.start, end})
			span.start = end
		}
	}
	return spans, rows.Err()
}

func (s *Store) buildMeetingDialogue(ctx context.Context, job meetingDialogueJob, inference meetingDialogueInference) (int, error) {
	p, err := s.readMeetingDialogueProgress(ctx, job.id)
	if err != nil {
		return 0, err
	}
	needsAcoustics := len(p.clusters) == 0
	long := job.durationMs > asr.DialogueMaxDurationMs
	if needsAcoustics && inference.checkAcoustics != nil {
		if err := inference.checkAcoustics(long); err != nil {
			return 0, err
		}
	}
	spans, err := s.meetingDialogueWindows(ctx, job)
	if err != nil {
		return 0, err
	}
	if len(spans) == 0 || p.nextWindow > len(spans) {
		return 0, errors.New("missing dialogue transcription windows")
	}
	if p.nextWindow == len(spans) {
		return len(p.clusters), nil
	}
	if inference.recognitionAvailable != nil && !inference.recognitionAvailable() {
		return 0, errMeetingDialogueRecognitionUnavailable
	}
	dir, err := os.MkdirTemp("", "spool-meeting-dialogue-*")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	var wav *os.File
	if needsAcoustics {
		if long {
			p.clusters, err = s.buildMeetingLongClusters(ctx, job, dir, inference)
		} else {
			wav, err = os.Create(filepath.Join(dir, "meeting.wav"))
			if err != nil {
				return 0, err
			}
			defer wav.Close()
			coverage, err := s.writeMeetingDiarizationWAV(ctx, job.id, job.durationMs, wav)
			if err != nil {
				return 0, err
			}
			turns, err := inference.split(ctx, wav.Name(), job.durationMs, job.speakers)
			if err != nil {
				return 0, err
			}
			p.clusters = meetingDiarizationClusters(turns, coverage)
		}
		if err != nil {
			return 0, err
		}
		if len(p.clusters) == 0 || len(p.clusters) > job.speakers {
			return 0, errors.New("invalid dialogue speaker clusters")
		}
		if err := s.saveMeetingDialogueClusters(ctx, job, p.clusters); err != nil {
			return 0, err
		}
	}
	for p.nextWindow < len(spans) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		// SenseVoice 会填充批内的短窗口，用最长窗口估算批内资源占用。
		end, maxWindow := p.nextWindow, 0
		for end < len(spans) && end-p.nextWindow < asr.DialogueBatchSize {
			maxWindow = max(maxWindow, spans[end].end-spans[end].start)
			if maxWindow*(end-p.nextWindow+1) > 180_000 {
				break
			}
			end++
		}
		batch := spans[p.nextWindow:end]
		windows, err := s.writeMeetingDialogueWindows(ctx, job.id, dir, wav, batch)
		if err != nil {
			return 0, err
		}
		output, err := inference.recognize(ctx, windows)
		if err != nil {
			// An operator can remove the executable or model after inference
			// starts; a subprocess failure in that case is still an outage.
			if errors.Is(err, asr.ErrUnavailable) || (inference.recognitionAvailable != nil && !inference.recognitionAvailable()) {
				return 0, errMeetingDialogueRecognitionUnavailable
			}
			return 0, err
		}
		lines, err := dialogueLinesFromBatch(batch, output, p.clusters)
		if err != nil {
			return 0, err
		}
		if p.lineCount+len(lines) > meetingDialogueMaxLines {
			return 0, errors.New("too many dialogue lines")
		}
		if err := s.saveMeetingDialogueBatch(ctx, job, p, end, lines); err != nil {
			return 0, err
		}
		p.nextWindow, p.lineCount = end, p.lineCount+len(lines)
	}
	return len(p.clusters), nil
}

func (s *Store) writeMeetingDialogueWindows(ctx context.Context, id, dir string, wav *os.File, spans []meetingDiarizationSpan) ([]asr.DialogueWindow, error) {
	windows := make([]asr.DialogueWindow, 0, len(spans))
	for i, span := range spans {
		duration := span.end - span.start
		file := filepath.Join(dir, fmt.Sprintf("window-%d.wav", i))
		if wav == nil {
			if err := s.writeMeetingDialogueWindow(ctx, id, file, span); err != nil {
				return nil, err
			}
		} else {
			pcm := make([]byte, duration*meetingDiarizationPCMBytesMs)
			if _, err := wav.ReadAt(pcm, int64(44+span.start*meetingDiarizationPCMBytesMs)); err != nil {
				return nil, err
			}
			header := asr.EncodePCM16WAV(nil, asr.RequiredSampleRate)
			setMeetingWAVSize(header, len(pcm))
			if err := os.WriteFile(file, append(header, pcm...), 0o600); err != nil {
				return nil, err
			}
		}
		windows = append(windows, asr.DialogueWindow{Path: file, DurationMs: duration})
	}
	return windows, nil
}

func (s *Store) writeMeetingDialogueWindow(ctx context.Context, id, path string, span meetingDiarizationSpan) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = s.writeMeetingAudioRange(ctx, id, span, file)
	return errors.Join(err, file.Close())
}

func dialogueLinesFromBatch(batch []meetingDiarizationSpan, output [][]asr.DialogueToken, clusters [][]meetingDiarizationSpan) ([]meetingDialogueLine, error) {
	if len(output) != len(batch) {
		return nil, errors.New("incomplete dialogue transcription")
	}
	var lines []meetingDialogueLine
	for i, tokens := range output {
		if !asr.HasDialogueText(tokens) {
			return nil, errors.New("missing text in dialogue transcription window")
		}
		// 独立解码的窗口不共享词元边界，分别成行以免把接缝两侧的词拼起来。
		var windowLines []meetingDialogueLine
		for _, token := range tokens {
			start, end := batch[i].start+token.StartMs, batch[i].start+token.EndMs
			if token.StartMs < 0 || end <= start || end > batch[i].end {
				return nil, errors.New("dialogue timestamp outside recording")
			}
			windowLines = appendMeetingDialogueToken(windowLines, start, end, token.Text, dialogueTokenSpeaker(start, end, clusters))
			if len(lines)+len(windowLines) > meetingDialogueMaxLines {
				return nil, errors.New("too many dialogue lines")
			}
		}
		for _, line := range windowLines {
			line.Text = strings.TrimSpace(line.Text)
			if line.Text != "" {
				lines = append(lines, line)
			}
		}
	}
	return lines, nil
}

func dialogueTokenSpeaker(start, end int, clusters [][]meetingDiarizationSpan) int {
	mid := start + (end-start)/2
	active, best, bestOverlap := 0, 0, 0
	for id, spans := range clusters {
		i := sort.Search(len(spans), func(i int) bool { return spans[i].end > start })
		overlap := 0
		for ; i < len(spans) && spans[i].start < end; i++ {
			v := spans[i]
			if v.start <= mid && mid < v.end {
				active++
			}
			overlap += min(end, v.end) - max(start, v.start)
		}
		if overlap > bestOverlap {
			best, bestOverlap = id+1, overlap
		} else if overlap > 0 && overlap == bestOverlap {
			best = -1
		}
	}
	if active > 1 {
		return -1
	}
	return best
}

func appendMeetingDialogueToken(lines []meetingDialogueLine, start, end int, text string, speaker int) []meetingDialogueLine {
	if len(lines) > 0 {
		last := &lines[len(lines)-1]
		if last.Speaker == speaker && start-last.EndMs < 850 && end-last.StartMs <= 15000 && len(last.Text)+len(text) <= 2048 {
			last.EndMs = max(last.EndMs, end)
			last.Text += text
			return lines
		}
	}
	return append(lines, meetingDialogueLine{StartMs: start, EndMs: end, Text: text, Speaker: speaker, OriginalSpeaker: speaker})
}

func (s *Store) saveMeetingDialogue(ctx context.Context, job meetingDialogueJob, detected int) error {
	if detected < 1 || detected > job.speakers {
		return errors.New("invalid detected dialogue speaker count")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := meetingDialogueLeaseResult(tx.ExecContext(ctx, `UPDATE project_meeting_dialogue SET status='complete',lease='',ready_at=0,stalled_since=0,
	 revision=revision+1,review_pending=1,detected_speaker_count=?`+activeMeetingDialogueLease+
		` AND EXISTS(SELECT 1 FROM project_meeting_dialogue_progress WHERE meeting_id=? AND line_count>0)`,
		detected, job.id, job.lease, time.Now().UnixMilli(), job.id)); err != nil {
		return err
	}
	if detected < job.speakers {
		var encoded string
		err := tx.QueryRowContext(ctx, `SELECT names FROM project_meeting_dialogue_names WHERE meeting_id=?`, job.id).Scan(&encoded)
		if err == nil {
			var names []string
			if err := json.Unmarshal([]byte(encoded), &names); err != nil {
				return err
			}
			if len(names) > detected {
				if err := saveMeetingDialogueNames(ctx, tx, job.id, names[:detected]); err != nil {
					return err
				}
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM project_meeting_dialogue_progress WHERE meeting_id=?`, job.id); err != nil {
		return err
	}
	return tx.Commit()
}
