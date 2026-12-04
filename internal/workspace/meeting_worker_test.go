package workspace

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"spool/internal/asr"
)

type meetingTimedRecognizer struct{ meetingTestRecognizer }

type meetingErrorRecognizer struct {
	meetingTestRecognizer
	err error
}

func (r *meetingErrorRecognizer) TranscribeSegments(context.Context, string, int) ([]asr.Segment, error) {
	return nil, r.err
}

func TestMeetingWorkerOnlyChargesInferenceFailures(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "meeting-worker-errors")
	project := testProject(t, s, owner)
	a := NewApp(s, nil, "", "")
	t.Cleanup(func() { _ = a.Close() })
	a.asr = asr.New(t.TempDir(), nil)
	recognizer := &meetingErrorRecognizer{}
	a.asr.SetTranscriber(recognizer)
	a.asr.SetEnabled(true)
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingProcessing, "pending")
	wav := asr.EncodePCM16WAV(make([]int16, 60*asr.RequiredSampleRate), asr.RequiredSampleRate)
	if _, err := s.db.Exec(`INSERT INTO project_meeting_audio(meeting_id,seq,wav) VALUES(?,1,?)`, id, wav); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		err      error
		cancel   bool
		failures int
		state    string
	}{
		{asr.ErrBusy, false, 0, "pending"},
		{asr.ErrUnavailable, false, 0, "pending"},
		{asr.ErrInputPreparation, false, 0, "pending"},
		{context.Canceled, true, 0, "pending"},
		{errors.New("runtime failed"), false, 1, "pending"},
		{asr.ErrBusy, false, 1, "pending"},
		{errors.New("runtime failed"), false, 2, "pending"},
		{errors.New("runtime failed"), false, 3, "pending"},
		{errors.New("runtime failed"), false, 4, "failed"},
	} {
		if _, err := s.db.Exec(`UPDATE project_meeting_chunks SET ready_at=0 WHERE meeting_id=?`, id); err != nil {
			t.Fatal(err)
		}
		job, err := s.claimMeetingChunk(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		recognizer.err = tc.err
		ctx, cancel := context.WithCancel(t.Context())
		if tc.cancel {
			cancel()
		}
		a.transcribeMeetingChunk(ctx, job)
		cancel()
		var failures int
		var state, lease string
		if err := s.db.QueryRow(`SELECT attempts,state,lease FROM project_meeting_chunks WHERE meeting_id=?`, id).Scan(&failures, &state, &lease); err != nil {
			t.Fatal(err)
		}
		if failures != tc.failures || state != tc.state || lease != "" {
			t.Fatalf("%v: got %d failures, state %q and lease %q; want %d failures and state %q", tc.err, failures, state, lease, tc.failures, tc.state)
		}
	}
}

func TestMeetingWorkerRetriesMalformedRuntimeOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell fixture")
	}
	s := testStore(t)
	owner := testUser(t, s, "meeting-worker-runtime")
	project := testProject(t, s, owner)
	a := NewApp(s, nil, "", "")
	t.Cleanup(func() { _ = a.Close() })
	root := t.TempDir()
	write := func(rel, contents string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{"bin/sherpa-onnx-offline", "models/sensevoice-small-int8/model.int8.onnx", "models/sensevoice-small-int8/tokens.txt", "models/silero_vad.onnx"} {
		write(rel, "fixture")
	}
	a.asr = asr.New(root, nil)
	a.asr.SetEnabled(true)
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingProcessing, "pending")
	wav := asr.EncodePCM16WAV(make([]int16, 60*asr.RequiredSampleRate), asr.RequiredSampleRate)
	if _, err := s.db.Exec(`INSERT INTO project_meeting_audio(meeting_id,seq,wav) VALUES(?,1,?)`, id, wav); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	for _, step := range []struct{ script, state, transcript string }{
		{`printf '%s\n' '{"text":"truncated"'`, "pending", ""},
		{`printf '%s\n' '{"text":"Recovered transcript"}'`, "done", "Recovered transcript"},
	} {
		write("bin/sherpa-onnx-vad-with-offline-asr", "#!/bin/sh\n"+step.script+"\n")
		if _, err := s.db.Exec(`UPDATE project_meeting_chunks SET ready_at=0 WHERE meeting_id=?`, id); err != nil {
			t.Fatal(err)
		}
		job, err := s.claimMeetingChunk(ctx)
		if err != nil {
			t.Fatal(err)
		}
		a.transcribeMeetingChunk(ctx, job)
		var state, lease, transcript string
		var attempts int
		if err := s.db.QueryRow(`SELECT state,lease,attempts,COALESCE((SELECT text FROM project_meeting_segments WHERE meeting_id=?),'')
			FROM project_meeting_chunks WHERE meeting_id=?`, id, id).Scan(&state, &lease, &attempts, &transcript); err != nil {
			t.Fatal(err)
		}
		if state != step.state || lease != "" || attempts != 1 || transcript != step.transcript {
			t.Fatalf("state=%s lease=%q attempts=%d transcript=%q, want state=%s and transcript=%q", state, lease, attempts, transcript, step.state, step.transcript)
		}
	}
}

func (meetingTimedRecognizer) TranscribeSegments(_ context.Context, _ string, durationMs int) ([]asr.Segment, error) {
	return []asr.Segment{{StartMs: 10, EndMs: durationMs - 10, Text: "A saved decision"}}, nil
}

func TestMeetingWorkerPublishesSegmentsWhileRecording(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "meeting-worker")
	project := testProject(t, s, owner)
	a := NewApp(s, nil, "", "")
	a.asr = asr.New(t.TempDir(), nil)
	a.asr.SetTranscriber(meetingTimedRecognizer{})
	a.asr.SetEnabled(true)
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, owner.Username)
	collection := "/api/project-plugins/" + project.ID + "/meetings"
	created := decodeMeetingHTTP[meetingDetail](t, apiRequest(a, "POST", collection,
		`{"title":"Test","device":"Desktop","client_id":"worker-local-id"}`, cookie, csrf), 201)
	path := collection + "/" + created.ID
	wav := asr.EncodePCM16WAV(make([]int16, asr.RequiredSampleRate), asr.RequiredSampleRate)
	for _, query := range []string{"seq=1&offset_ms=0", "seq=2&offset_ms=1000"} {
		r := localRequest(http.MethodPost, path+"/chunks?"+query, bytes.NewReader(wav))
		r.AddCookie(cookie)
		r.Header.Set("Content-Type", "audio/wav")
		r.Header.Set("X-CSRF-Token", csrf)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		expectMeetingHTTP(t, w, 200)
	}
	a.startMeetingWorker()
	await := func(status string) meetingDetail {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			got := decodeMeetingHTTP[meetingDetail](t, apiRequest(a, "GET", path, "", cookie, csrf), 200)
			if got.Status == status && len(got.Segments) != 0 {
				return got
			}
			if time.Now().After(deadline) {
				t.Fatalf("waiting for %s: %+v", status, got)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	detail := await(meetingRecording)
	if len(detail.Segments) != 1 || detail.Segments[0].EndMs != 1990 || detail.Segments[0].Text != "A saved decision" {
		t.Fatalf("live segments: %+v", detail.Segments)
	}
	expectMeetingHTTP(t, apiRequest(a, "POST", path+"/finish", `{"last_seq":2}`, cookie, csrf), 200)
	if got := await(meetingComplete); len(got.Segments) != 1 || got.Segments[0].ID != detail.Segments[0].ID {
		t.Fatalf("finish duplicated or changed the live transcript: %+v", got.Segments)
	}
}

func TestMeetingUntimedTranscriptionDoesNotConsumeLookahead(t *testing.T) {
	wav := asr.EncodePCM16WAV(make([]int16, asr.RequiredSampleRate), asr.RequiredSampleRate)
	job := meetingChunkJob{Seq: 2, OffsetMs: 1000, DurationMs: 1000, WAV: wav, NextWAV: wav, nextStartMs: 1000, nextEndMs: 2000, PreviousSpeechEndMs: 1250}
	var durations []int
	got, err := meetingTranscription(t.Context(), job, func(_ context.Context, _ string, durationMs int) ([]asr.Segment, error) {
		durations = append(durations, durationMs)
		if durationMs > job.DurationMs {
			return []asr.Segment{{Untimed: true, Text: "Current and next chunk"}}, nil
		}
		return []asr.Segment{{Untimed: true, Text: "Current chunk only"}}, nil
	})
	want := meetingSegmentInput{StartMs: 250, EndMs: 1000, Text: "Current chunk only"}
	if err != nil || len(got) != 1 || got[0] != want || len(durations) != 2 || durations[0] != 1750 || durations[1] != 750 {
		t.Fatalf("got %+v in windows %v, err=%v; want %+v", got, durations, err, want)
	}
}

func TestMeetingTranscriptionAlignsRoundedChunks(t *testing.T) {
	const duration = 1000
	const samplesPerMs = asr.RequiredSampleRate / 1000
	first := asr.EncodePCM16WAV(make([]int16, duration*samplesPerMs+15), asr.RequiredSampleRate)
	nextSamples := make([]int16, duration*samplesPerMs+15)
	for i := range nextSamples {
		nextSamples[i] = int16(i + 1)
	}
	next := asr.EncodePCM16WAV(nextSamples, asr.RequiredSampleRate)
	for _, start := range []int{duration - 1, duration, duration + 1} {
		job := meetingChunkJob{DurationMs: duration, WAV: first, NextWAV: next, nextStartMs: start, nextEndMs: start + duration}
		got, err := meetingTranscription(t.Context(), job, func(_ context.Context, path string, durationMs int) ([]asr.Segment, error) {
			input, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			pcm, err := meetingPCM(input, 0, durationMs)
			if err != nil {
				return nil, err
			}
			boundary := max(duration*samplesPerMs+15, start*samplesPerMs)
			want := max(0, duration*samplesPerMs+15-start*samplesPerMs) + 1
			if pcm[boundary-1] != 0 || int(pcm[boundary]) != want || durationMs != start+duration {
				t.Fatalf("start %d: samples at boundary = %d, %d; duration %d", start, pcm[boundary-1], pcm[boundary], durationMs)
			}
			return []asr.Segment{{StartMs: 5, EndMs: durationMs, Text: "Cross-boundary speech"}}, nil
		})
		if err != nil || len(got) != 1 || got[0].EndMs != start+duration {
			t.Fatalf("start %d: got %+v, %v", start, got, err)
		}
	}
}

func TestMeetingTranscriptionSpansTransportBoundary(t *testing.T) {
	wav := asr.EncodePCM16WAV(make([]int16, 30*asr.RequiredSampleRate), asr.RequiredSampleRate)
	job := meetingChunkJob{Seq: 1, DurationMs: 30_000, WAV: wav, NextWAV: wav, nextStartMs: 30_000, nextEndMs: 60_000}
	got, err := meetingTranscription(t.Context(), job, func(_ context.Context, path string, durationMs int) ([]asr.Segment, error) {
		input, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		info, err := asr.ParseWAV(input)
		if err != nil || info.DurationMs != 50_000 || durationMs != 50_000 {
			t.Fatalf("lookahead input = %+v, duration=%d, err=%v", info, durationMs, err)
		}
		return []asr.Segment{
			{StartMs: 29_000, EndMs: 31_250, Text: "<|zh|>跨分片的句子"},
			{StartMs: 32_000, EndMs: 33_000, Text: "下一句"},
		}, nil
	})
	if err != nil || len(got) != 1 || got[0] != (meetingSegmentInput{StartMs: 29_000, EndMs: 31_250, Text: "跨分片的句子"}) {
		t.Fatalf("got %+v, err=%v", got, err)
	}
	job = meetingChunkJob{Seq: 2, OffsetMs: 30_000, DurationMs: 30_000, WAV: wav, PreviousSpeechEndMs: 31_250}
	got, err = meetingTranscription(t.Context(), job, func(_ context.Context, _ string, durationMs int) ([]asr.Segment, error) {
		if durationMs != 28_750 {
			t.Fatalf("trimmed duration = %d", durationMs)
		}
		return []asr.Segment{{StartMs: 750, EndMs: 1_750, Text: "下一句"}}, nil
	})
	if err != nil || len(got) != 1 || got[0] != (meetingSegmentInput{StartMs: 2_000, EndMs: 3_000, Text: "下一句"}) {
		t.Fatalf("got %+v, err=%v", got, err)
	}
}
