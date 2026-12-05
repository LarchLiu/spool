package asr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Segment describes recognized speech relative to the input audio.
type Segment struct {
	StartMs int
	EndMs   int
	Text    string
	Untimed bool // The helper provided text but no time within the input window.
}

// SegmentTranscriber can supply timestamps when a custom engine is installed.
type SegmentTranscriber interface {
	TranscribeSegments(context.Context, string, int) ([]Segment, error)
}

// SegmentsAvailable reports whether speech boundaries can be detected.
func (m *Manager) SegmentsAvailable() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.segmentsAvailableLocked()
}

func (m *Manager) segmentsAvailableLocked() bool {
	return m.availableLocked() && m.segmentResourcesInstalledLocked()
}

func (m *Manager) segmentResourcesInstalledLocked() bool {
	if m.transcriber != nil {
		_, ok := m.transcriber.(SegmentTranscriber)
		return ok
	}
	return m.vadResourcesInstalledLocked(m.speechFiles())
}

// TranscribeSegments uses VAD even for short audio. Silence is a successful result.
func (m *Manager) TranscribeSegments(ctx context.Context, wavPath string, durationMs int) ([]Segment, error) {
	if err := m.beginMeetingTranscription(ctx); err != nil {
		return nil, err
	}
	defer func() {
		m.mu.Lock()
		m.meetingActive = false
		m.mu.Unlock()
	}()
	return withInference(ctx, m, 0, func(ctx context.Context, config inference) ([]Segment, error) {
		if config.custom != nil {
			custom, ok := config.custom.(SegmentTranscriber)
			if !ok {
				return nil, ErrUnavailable
			}
			segments, err := custom.TranscribeSegments(ctx, wavPath, durationMs)
			if errors.Is(err, ErrEmptyTranscript) {
				return nil, nil
			}
			return segments, err
		}
		m.mu.Lock()
		files := m.speechFiles()
		available := m.vadResourcesInstalledLocked(files)
		m.mu.Unlock()
		if !available {
			return nil, ErrUnavailable
		}
		raw, err := files.runSherpa(ctx, wavPath, true)
		if err != nil {
			return nil, err
		}
		return parseTimestampedVAD(raw, durationMs)
	})
}

func (m *Manager) beginMeetingTranscription(ctx context.Context) error {
	m.mu.Lock()
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}
	if !m.segmentsAvailableLocked() {
		m.mu.Unlock()
		return ErrUnavailable
	}
	if m.meetingActive {
		m.mu.Unlock()
		return ErrBusy
	}
	// Reserve priority before canceling so another diarizer cannot jump in
	// while this call waits for the existing child to be reaped.
	m.meetingActive = true
	done := m.diarizationDone
	if done != nil {
		m.diarizationCancel(ErrDiarizationDeferred)
	}
	m.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		m.mu.Lock()
		m.meetingActive = false
		m.mu.Unlock()
		return ctx.Err()
	}
}

// The v2.0.3 CLI sends diagnostics to stderr. A successful command with
// blank stdout is silence. Unrecognized stdout is an inference error even
// if other lines are valid, so partially decoded chunks can be retried.
var timestampedVADLine = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*--\s*(\d+(?:\.\d+)?):\s*(.*)$`)

type vadJSONLine struct {
	Text    *string  `json:"text"`
	StartMs *float64 `json:"start_ms"`
	EndMs   *float64 `json:"end_ms"`
}

func parseTimestampedVAD(raw string, durationMs int) ([]Segment, error) {
	var segments []Segment
	untimed := false
	for i, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var segment Segment
		var start, end float64
		badLine := fmt.Errorf("invalid sherpa-onnx VAD result at line %d", i+1)
		switch {
		case strings.HasPrefix(line, "{"):
			var row vadJSONLine
			if err := json.Unmarshal([]byte(line), &row); err != nil || row.Text == nil || (row.StartMs == nil) != (row.EndMs == nil) {
				return nil, badLine
			}
			segment.Text = CleanTranscript(*row.Text)
			if row.StartMs == nil {
				segment.Untimed = true
			} else {
				start, end = *row.StartMs, *row.EndMs
			}
		default:
			fields := timestampedVADLine.FindStringSubmatch(line)
			if fields == nil {
				return nil, badLine
			}
			startSec, startErr := strconv.ParseFloat(fields[1], 64)
			endSec, endErr := strconv.ParseFloat(fields[2], 64)
			if startErr != nil || endErr != nil {
				return nil, badLine
			}
			start, end = startSec*1000, endSec*1000
			segment.Text = CleanTranscript(fields[3])
		}
		if !segment.Untimed {
			if start < 0 || end <= start || math.IsInf(end, 0) || start > float64(durationMs)+vadPaddingMaxMs {
				return nil, badLine
			}
			segment.StartMs = int(math.Round(start))
			segment.EndMs = int(math.Round(min(end, float64(durationMs))))
			if segment.StartMs >= durationMs {
				continue // The native VAD saw the silence appended for flushing.
			}
			if segment.EndMs <= segment.StartMs {
				return nil, badLine
			}
		}
		if segment.Text != "" {
			untimed = untimed || segment.Untimed
			segments = append(segments, segment)
		}
	}
	if untimed {
		// Legacy voice helpers emit text in order without a usable timeline.
		// Keep the entire transcript together so callers can handle it as one
		// untimed result, including when a helper mixes both formats.
		parts := make([]string, 0, len(segments))
		for _, segment := range segments {
			parts = append(parts, segment.Text)
		}
		return []Segment{{Text: strings.Join(parts, " "), Untimed: true}}, nil
	}
	return segments, nil
}
