package asr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDiarizationOutput(t *testing.T) {
	// The results use the CLI's OfflineSpeakerDiarizationSegment::ToString
	// format, not RTTM, JSON, or ASR's colon-delimited format.
	raw := "OfflineSpeakerDiarizationConfig(segmentation=...)\nStarted\n" +
		"0.130 -- 2.601 speaker_07\n3.240 -- 4.000 speaker_04 confidence=n/a\n" +
		"3.850 -- 5.002 speaker_07 confidence=0.589\n5.001 -- 5.030 speaker_04\n"
	turns, err := parseDiarizationOutput(raw, 5000)
	want := []SpeakerTurn{{130, 2601, 7}, {3240, 4000, 4}, {3850, 5000, 7}}
	if err != nil || !reflect.DeepEqual(turns, want) {
		t.Fatalf("turns = %v, err = %v; want %v", turns, err, want)
	}
	if empty, err := parseDiarizationOutput("OfflineSpeakerDiarizationConfig(...)\nStarted\n", 5000); err != nil || len(empty) != 0 {
		t.Fatalf("silent input should be successful: %v, %v", empty, err)
	}
	for _, malformed := range []string{"", `{"segments":[]}`, "Started\n2.000 -- 1.000 speaker_00", "Started\n-1.000 -- 1.000 speaker_00", "Started\n0.000 -- 1.000 speaker_99999999999"} {
		if _, err := parseDiarizationOutput(malformed, 5000); err == nil {
			t.Fatalf("accepted malformed output %q", malformed)
		}
	}
	var crowded strings.Builder
	crowded.WriteString("Started\n")
	for i := 0; i <= diarizationMaxClusters; i++ {
		fmt.Fprintf(&crowded, "0.000 -- 1.000 speaker_%02d\n", i)
	}
	if _, err := parseDiarizationOutput(crowded.String(), 5000); err == nil {
		t.Fatal("accepted too many clusters")
	}
}

func TestDiarizationOutputLimit(t *testing.T) {
	var out diarizationOutput
	// Hide strings.Reader's WriterTo so io.Copy takes the same ReaderFrom or
	// Write path as an exec pipe.
	r := struct{ io.Reader }{strings.NewReader(strings.Repeat("x", diarizationMaxStdout+1))}
	if _, err := io.Copy(&out, r); err == nil || !out.exceeded || out.buffer.Len() > diarizationMaxStdout {
		t.Fatalf("stdout limit not enforced: buffered=%d err=%v", out.buffer.Len(), err)
	}
}

type backgroundTestTranscriber struct {
	started chan struct{}
}

func (b backgroundTestTranscriber) Transcribe(context.Context, string, int) (Result, error) {
	return Result{Text: "interactive reply"}, nil
}

func (b backgroundTestTranscriber) TranscribeSegments(ctx context.Context, _ string, _ int) ([]Segment, error) {
	close(b.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestDiarizationLocalCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell fixture")
	}
	m := New(t.TempDir(), nil)
	write := func(path string, contents []byte, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, contents, mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{m.speechFiles().offlineBinary(), m.speechFiles().modelPath(), m.speechFiles().tokensPath()} {
		write(path, nil, 0o600)
	}
	m.SetEnabled(true)
	files := m.diarizationFiles()
	write(files.segmentation, []byte("segmentation model fixture"), 0o600)
	write(files.embedding, []byte("embedding model fixture"), 0o600)
	wav := filepath.Join(t.TempDir(), "has spaces.wav")
	write(wav, EncodePCM16WAV(make([]int16, RequiredSampleRate), RequiredSampleRate), 0o600)
	if m.DiarizationAvailable() {
		t.Fatal("diarization available without its binary")
	}
	if _, err := m.Diarize(t.Context(), wav, 1000); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing binary: %v", err)
	}
	write(files.bin, []byte(`#!/bin/sh
set -eu
[ "$#" -eq 8 ]
[ "$1" = "--segmentation.pyannote-model=""${0%/bin/*}/segmentation.onnx" ]
[ "$2" = "--embedding.model=""${0%/bin/*}/embedding.onnx" ]
[ "$3" = '--segmentation.provider=cpu' ]
[ "$4" = '--embedding.provider=cpu' ]
[ "$5" = '--segmentation.num-threads=2' ]
[ "$6" = '--embedding.num-threads=2' ]
[ "$7" = '--min-duration-off=0' ]
[ -f "$8" ]
printf '%s\n' 'OfflineSpeakerDiarizationConfig(...)' 'Started' '0.211 -- 0.920 speaker_03'
printf '%s\n' 'progress 100.00%' >&2
`), 0o700)
	if !m.DiarizationAvailable() {
		t.Fatal("opt-in assets were not recognized")
	}
	custom := backgroundTestTranscriber{started: make(chan struct{})}
	m.SetTranscriber(custom)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := m.TranscribeSegments(ctx, wav, 1000)
		finished <- err
	}()
	select {
	case <-custom.started:
	case err := <-finished:
		t.Fatalf("background transcription did not start: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := m.Diarize(ctx, wav, 1000); !errors.Is(err, ErrDiarizationDeferred) {
		t.Fatalf("diarization was not deferred for live transcription: %v", err)
	}
	if got, err := m.Transcribe(ctx, wav, 1000); err != nil || got.Text != "interactive reply" {
		t.Fatalf("interactive speech lost its reserved slot: %+v, %v", got, err)
	}
	cancel()
	if err := <-finished; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled background work did not release its slot: %v", err)
	}
	turns, err := m.Diarize(t.Context(), wav, 1000)
	if err != nil || !reflect.DeepEqual(turns, []SpeakerTurn{{211, 920, 3}}) {
		t.Fatalf("turns = %v, err = %v", turns, err)
	}
	if _, err = m.Diarize(t.Context(), wav, DiarizationMaxDurationMs+1); err == nil {
		t.Fatal("accepted an oversized timeline")
	}
	m.SetEnabled(false)
	if m.DiarizationAvailable() {
		t.Fatal("diarization available with ASR disabled")
	}

	// Hold the child until it is canceled by live transcription. When that
	// transcription starts, its slot must already be clear of the diarizer.
	m.SetEnabled(true)
	marker := wav + ".started"
	write(files.bin, []byte(`#!/bin/sh
set -eu
: > "$8.started"
while :; do :; done
`), 0o700)
	ctx, cancel = context.WithTimeout(t.Context(), 5*time.Second)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()
	workers.Go(func() {
		_, err := m.Diarize(ctx, wav, 1000)
		finished <- err
	})
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		select {
		case err := <-finished:
			t.Fatalf("diarizer exited before transcription: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	if got := m.Status(); !got.Running {
		t.Fatal("blocking diarization is not marked as running")
	}
	if _, err := m.Diarize(ctx, wav, 1000); !errors.Is(err, ErrBusy) {
		t.Fatalf("duplicate diarization admitted: %v", err)
	}
	custom = backgroundTestTranscriber{started: make(chan struct{})}
	m.SetTranscriber(custom)
	transcribed := make(chan error, 1)
	live, stopLive := context.WithCancel(ctx)
	defer stopLive()
	workers.Go(func() {
		_, err := m.TranscribeSegments(live, wav, 1000)
		transcribed <- err
	})
	select {
	case <-custom.started:
	case err := <-transcribed:
		t.Fatalf("live transcription failed: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case err := <-finished:
		if !errors.Is(err, ErrDiarizationDeferred) {
			t.Fatalf("preempted diarization = %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := m.Diarize(ctx, wav, 1000); !errors.Is(err, ErrDiarizationDeferred) {
		t.Fatalf("a new diarizer raced ahead of live transcription: %v", err)
	}
	if got, err := m.Transcribe(ctx, wav, 1000); err != nil || got.Text != "interactive reply" {
		t.Fatalf("interactive voice lost its slot after preemption: %+v, %v", got, err)
	}
	stopLive()
	if err := <-transcribed; !errors.Is(err, context.Canceled) {
		t.Fatalf("live transcription cancellation = %v", err)
	}
	write(files.bin, []byte("#!/bin/sh\nprintf '%s\\n' Started '0.211 -- 0.920 speaker_03'\n"), 0o700)
	turns, err = m.Diarize(t.Context(), wav, 1000)
	if err != nil || !reflect.DeepEqual(turns, []SpeakerTurn{{211, 920, 3}}) {
		t.Fatalf("could not resume diarization: %v, %v", turns, err)
	}
}
