package workspace

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"slices"

	"spool/internal/asr"
)

const meetingDiarizationPCMBytesMs = asr.RequiredSampleRate * (asr.RequiredBitsPerSample / 8) / 1000

type meetingDiarizationSpan struct{ start, end int }

func setMeetingWAVSize(header []byte, pcmBytes int) {
	binary.LittleEndian.PutUint32(header[4:8], uint32(pcmBytes+36))
	binary.LittleEndian.PutUint32(header[40:44], uint32(pcmBytes))
}

func (s *Store) writeMeetingDiarizationWAV(ctx context.Context, id string, durationMs int, file *os.File) ([]meetingDiarizationSpan, error) {
	return s.writeMeetingAudioRange(ctx, id, meetingDiarizationSpan{0, durationMs}, file)
}

// 返回相对于窗口起点的覆盖区间，每次只从数据库读取一块音频。
func (s *Store) writeMeetingAudioRange(ctx context.Context, id string, window meetingDiarizationSpan, file *os.File) ([]meetingDiarizationSpan, error) {
	durationMs := window.end - window.start
	if window.start < 0 || durationMs <= 0 || durationMs > asr.DialogueMaxDurationMs {
		return nil, errors.New("invalid meeting audio window")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT seq,offset_ms FROM project_meeting_chunks
	 WHERE meeting_id=? AND offset_ms>=? AND offset_ms<? ORDER BY seq`, id, max(0, window.start-meetingMaxChunkMs-meetingRoundingMs), window.end)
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
	header := asr.EncodePCM16WAV(nil, asr.RequiredSampleRate)
	pcmBytes := durationMs * meetingDiarizationPCMBytesMs
	setMeetingWAVSize(header, pcmBytes)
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
		if chunk.OffsetMs < 0 || chunk.OffsetMs >= window.end {
			return nil, errors.New("invalid diarization chunk offset")
		}
		var wav []byte
		err := s.db.QueryRowContext(ctx, `SELECT wav FROM project_meeting_audio WHERE meeting_id=? AND seq=?`, id, chunk.Seq).Scan(&wav)
		if err != nil {
			return nil, err
		}
		info, err := asr.ParseWAV(wav)
		if err != nil {
			return nil, err
		}
		offset := (chunk.OffsetMs - window.start) * meetingDiarizationPCMBytesMs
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
