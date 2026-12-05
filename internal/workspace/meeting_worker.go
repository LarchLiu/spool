package workspace

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"log"
	"os"
	"sync"
	"time"

	"spool/internal/asr"
)

const (
	meetingSpeechLookaheadMs       = 20_000
	meetingASRFailureLimit         = 4
	meetingChunkRetryDelay         = 5 * time.Second
	meetingAudioRetryDelay         = 30 * time.Second
	meetingDiarizationPollInterval = 15 * time.Second
)

func (a *App) startMeetingWorker() {
	if !externalMeetingAudio && a.asr == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.meetingStop, a.meetingDone = cancel, make(chan struct{})
	go func() {
		defer close(a.meetingDone)
		var workers sync.WaitGroup
		if externalMeetingAudio {
			workers.Go(func() { a.store.maintainMeetingAudio(ctx) })
		}
		if a.asr == nil {
			workers.Wait()
			return
		}
		workers.Go(func() { a.runMeetingTranscription(ctx) })
		workers.Go(func() {
			ticker := time.NewTicker(meetingDiarizationPollInterval)
			defer ticker.Stop()
			for ctx.Err() == nil {
				if _, err := a.runMeetingDialogue(ctx); err != nil && ctx.Err() == nil {
					log.Print("event=meeting_dialogue_failed")
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		})
		workers.Go(func() {
			ticker := time.NewTicker(meetingDiarizationPollInterval)
			defer ticker.Stop()
			for ctx.Err() == nil {
				if _, err := a.runPendingMeetingDialogueReview(ctx); err != nil && ctx.Err() == nil {
					log.Print("event=meeting_dialogue_review_failed")
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		})
		workers.Wait()
	}()
}

func (a *App) runMeetingTranscription(ctx context.Context) {
	for ctx.Err() == nil {
		if a.asr.SegmentsAvailable() {
			job, err := a.store.claimMeetingChunk(ctx)
			switch {
			case err == nil:
				a.transcribeMeetingChunk(ctx, job)
				continue
			case errors.Is(err, sql.ErrNoRows), ctx.Err() != nil:
			default:
				log.Print("event=meeting_chunk_claim_failed")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (a *App) transcribeMeetingChunk(ctx context.Context, job meetingChunkJob) {
	var segments []meetingSegmentInput
	err := job.audioErr
	if err == nil {
		segments, err = meetingTranscription(ctx, job, a.asr.TranscribeSegments)
	}
	inferenceFailed, invalidAudio := false, false
	switch {
	case err == nil:
		if err = a.store.applyMeetingChunk(ctx, job, segments); err == nil || errors.Is(err, errMeetingLease) {
			return
		}
		// 无效结果来自识别器；数据库写入错误不能计入识别失败。
		inferenceFailed = errors.Is(err, errMeetingInvalidSegments)
		if !inferenceFailed && ctx.Err() == nil {
			log.Print("event=meeting_transcription_save_failed")
		}
	case errors.Is(err, errMeetingInvalidAudio):
		invalidAudio = true
	case errors.Is(err, errMeetingAudioUnavailable):
		if ctx.Err() == nil {
			log.Printf("event=meeting_transcription_audio_unavailable reason=%s", meetingAudioFailureKind(err))
		}
	case errors.Is(err, asr.ErrBusy), errors.Is(err, asr.ErrUnavailable):
	case errors.Is(err, asr.ErrInputPreparation):
		if ctx.Err() == nil {
			log.Print("event=meeting_transcription_prepare_failed")
		}
	default:
		inferenceFailed = true
	}
	delay := meetingChunkRetryDelay
	if ctx.Err() != nil {
		inferenceFailed, delay = false, 0
	} else if errors.Is(job.audioErr, errMeetingAudioUnavailable) {
		delay = meetingAudioRetryDelay
	} else if inferenceFailed {
		delay = time.Duration(1<<min(job.Attempts+1, 6)) * time.Second
	}
	terminal := invalidAudio || inferenceFailed && job.Attempts+1 >= meetingASRFailureLimit
	if invalidAudio {
		log.Print("event=meeting_transcription_audio_invalid")
	} else if terminal {
		log.Print("event=meeting_transcription_failed")
	}
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := a.store.releaseMeetingChunk(releaseCtx, job, delay, terminal, inferenceFailed); err != nil && !errors.Is(err, errMeetingLease) {
		log.Print("event=meeting_chunk_release_failed")
	}
}

func meetingTranscription(ctx context.Context, job meetingChunkJob, recognize func(context.Context, string, int) ([]asr.Segment, error)) ([]meetingSegmentInput, error) {
	// 前一段可以延伸到这个分片，因此跳过已转写的语音，避免重复。
	trimMs := min(job.DurationMs, max(0, job.PreviousSpeechEndMs-job.OffsetMs))
	pcm, err := meetingPCM(job.WAV, trimMs, job.DurationMs)
	if err != nil {
		return nil, errors.Join(errMeetingInvalidAudio, err)
	}
	if trimMs == job.DurationMs {
		return []meetingSegmentInput{}, nil
	}
	// 后继分片可以延伸当前句子，但必须对齐服务端记录的采样时间轴。
	// 丢弃重叠的后继采样，并用静音填补取整产生的空隙。
	var next []int16
	if len(job.NextWAV) != 0 {
		// Invalid optional lookahead must not fail the current chunk. The
		// next chunk will be marked failed when its own lease is processed.
		next, _ = meetingPCM(job.NextWAV, 0, meetingSpeechLookaheadMs)
	}
	if len(next) == 0 {
		job.NextWAV, job.nextStartMs, job.nextEndMs = nil, 0, 0
	} else {
		nextStart := (job.nextStartMs - trimMs) * (asr.RequiredSampleRate / 1000)
		switch {
		case nextStart > len(pcm):
			pcm = append(pcm, make([]int16, nextStart-len(pcm))...)
		case nextStart < len(pcm):
			next = next[min(len(next), len(pcm)-nextStart):]
		}
		pcm = append(pcm, next...)
	}
	if len(pcm) == 0 {
		return []meetingSegmentInput{}, nil
	}
	file, err := os.CreateTemp("", "spool-meeting-asr-*.wav")
	if err != nil {
		return nil, errors.Join(asr.ErrInputPreparation, err)
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(asr.EncodePCM16WAV(pcm, asr.RequiredSampleRate))
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return nil, errors.Join(asr.ErrInputPreparation, err)
	}
	durationMs := max(1, len(pcm)*1000/asr.RequiredSampleRate)
	found, err := recognize(ctx, file.Name(), durationMs)
	if err != nil {
		return nil, err
	}
	if len(found) == 1 && found[0].Untimed {
		// A legacy text-only helper cannot tell where lookahead belongs.
		// Recognize only the unconsumed portion of this chunk in that case.
		if len(job.NextWAV) != 0 {
			job.NextWAV, job.nextStartMs, job.nextEndMs = nil, 0, 0
			return meetingTranscription(ctx, job, recognize)
		}
		if text := asr.CleanTranscript(found[0].Text); text != "" {
			return []meetingSegmentInput{{StartMs: trimMs, EndMs: job.DurationMs, Text: text}}, nil
		}
		return nil, nil
	}
	segments := make([]meetingSegmentInput, 0, len(found))
	for _, piece := range found {
		start := trimMs + max(0, piece.StartMs)
		end := min(max(job.DurationMs, job.nextEndMs), trimMs+min(durationMs, piece.EndMs))
		text := asr.CleanTranscript(piece.Text)
		if start < job.DurationMs && end > start && text != "" {
			segments = append(segments, meetingSegmentInput{StartMs: start, EndMs: end, Text: text})
		}
	}
	return segments, nil
}

func meetingPCM(wav []byte, startMs, endMs int) ([]int16, error) {
	info, err := asr.ParseWAV(wav)
	if err != nil {
		return nil, err
	}
	samples := info.DataSize / 2
	start := min(samples, startMs*(asr.RequiredSampleRate/1000))
	end := samples
	if endMs < info.DurationMs {
		end = min(end, endMs*(asr.RequiredSampleRate/1000))
	}
	pcm := make([]int16, max(0, end-start))
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(wav[info.DataOffset+(start+i)*2:]))
	}
	return pcm, nil
}
