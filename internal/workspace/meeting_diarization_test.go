package workspace

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"os"
	"testing"
	"time"

	"spool/internal/asr"
)

func TestMeetingDiarizationPreservesTimelineAndSpeakerEdits(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "diarization-owner")
	project := testProject(t, s, owner)
	ctx := t.Context()
	recording, _, err := s.createMeeting(ctx, owner.ID, project.ID, meetingCreate{Title: "Diarization", Device: "Desktop", ClientID: "local"}, true)
	if err != nil {
		t.Fatal(err)
	}
	upload := func(seq, offset int, sample int16) {
		t.Helper()
		pcm := make([]int16, 1600)
		for i := range pcm {
			pcm[i] = sample
		}
		if err := s.addMeetingChunk(ctx, owner.ID, project.ID, recording.ID, meetingChunk{Seq: seq, OffsetMs: offset, DurationMs: 100}, asr.EncodePCM16WAV(pcm, asr.RequiredSampleRate)); err != nil {
			t.Fatal(err)
		}
	}
	upload(1, 0, 42)
	upload(3, 300, 73)
	last := 3
	if _, err := s.finishMeeting(ctx, owner.ID, project.ID, recording.ID, meetingFinish{LastSeq: &last, Interrupted: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.claimMeetingDiarization(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("claimed a processing meeting: %v", err)
	}
	for _, segments := range [][]meetingSegmentInput{
		{{StartMs: 10, EndMs: 30, Text: "first"}, {StartMs: 40, EndMs: 55, Text: "cleared"}, {StartMs: 70, EndMs: 95, Text: "assigned"}},
		{{StartMs: 20, EndMs: 80, Text: "second"}},
	} {
		job, err := s.claimMeetingChunk(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.applyMeetingChunk(ctx, job, segments); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := s.getMeeting(ctx, owner.ID, project.ID, recording.ID)
	if err != nil || snapshot.Status != meetingInterrupted || len(snapshot.Segments) != 4 {
		t.Fatalf("fixture after transcription: %+v, %v", snapshot, err)
	}
	// Expired claims are reclaimed but cannot apply even while a new worker
	// owns the same meeting.
	stale, err := s.claimMeetingDiarization(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE project_meeting_diarization SET ready_at=0 WHERE meeting_id=?`, recording.ID); err != nil {
		t.Fatal(err)
	}
	var scratch string
	infer := func(ctx context.Context, wavPath string, durationMs int) ([]asr.SpeakerTurn, error) {
		scratch = wavPath
		if err := s.applyMeetingDiarization(ctx, stale, nil); !errors.Is(err, errMeetingDiarizationLease) {
			t.Fatalf("stale worker published after reclaim: %v", err)
		}
		if _, err := s.claimMeetingDiarization(ctx); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("another diarization job got the active slot: %v", err)
		}
		wav, err := os.ReadFile(wavPath)
		if err != nil {
			t.Fatal(err)
		}
		info, err := asr.ParseWAV(wav)
		if err != nil || durationMs != 400 || info.DurationMs != durationMs {
			t.Fatalf("WAV = %+v, duration = %d, err = %v", info, durationMs, err)
		}
		for at, want := range map[int]uint16{0: 42, 99: 42, 100: 0, 200: 0, 299: 0, 300: 73, 399: 73} {
			offset := info.DataOffset + at*meetingDiarizationPCMBytesMs
			if got := binary.LittleEndian.Uint16(wav[offset:]); got != want {
				t.Fatalf("sample at %d ms = %d, want %d", at, got, want)
			}
		}
		// Apply a rename and both kinds of manual assignment while inference
		// holds the job. Neither can be replaced by the result.
		label := "Renamed label"
		cluster := "diarization-1"
		manual, empty := "manual", ""
		if _, err := s.patchMeeting(ctx, owner.ID, project.ID, recording.ID,
			meetingPatch{SpeakerID: &cluster, SpeakerName: &label, SegmentID: &snapshot.Segments[1].ID, SegmentSpeaker: &empty}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.patchMeeting(ctx, owner.ID, project.ID, recording.ID,
			meetingPatch{SpeakerID: &manual, SpeakerName: &manual, SegmentID: &snapshot.Segments[2].ID, SegmentSpeaker: &manual}); err != nil {
			t.Fatal(err)
		}
		return []asr.SpeakerTurn{{StartMs: 300, EndMs: 400, Cluster: 2}, {StartMs: 0, EndMs: 100, Cluster: 57}, {StartMs: 110, EndMs: 290, Cluster: 1}}, nil
	}
	if err := s.runMeetingDiarization(ctx, infer); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Fatalf("scratch WAV still exists: %v", err)
	}
	resolved, err := s.getMeeting(ctx, owner.ID, project.ID, recording.ID)
	if err != nil || len(resolved.Segments) != len(snapshot.Segments) {
		t.Fatalf("resolved meeting: %+v, %v", resolved, err)
	}
	want := []string{"diarization-1", "", "manual", "diarization-2"}
	for i, seg := range resolved.Segments {
		if seg.Speaker != want[i] {
			t.Fatalf("segment %d = %+v, want speaker %q", i, seg, want[i])
		}
		seg.Speaker = ""
		if seg != snapshot.Segments[i] {
			t.Fatalf("raw transcript changed: got %+v want %+v", seg, snapshot.Segments[i])
		}
	}
	if len(resolved.Speakers) != 3 || resolved.Speakers[want[0]] != "Renamed label" || resolved.Speakers[want[3]] != "Speaker 2" {
		t.Fatalf("speaker labels = %+v", resolved.Speakers)
	}
	// Force an additional unlabeled segment to distinguish durable completion
	// from the ordinary lack of eligible segments in this fixture.
	if _, err := s.db.Exec(`UPDATE project_meeting_segments SET speaker=NULL WHERE meeting_id=? AND id=?`, recording.ID, snapshot.Segments[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.runMeetingDiarization(ctx, func(context.Context, string, int) ([]asr.SpeakerTurn, error) {
		t.Fatal("re-ran a completed meeting")
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMeetingDiarizationReleasesDeferredAndCanceledJobs(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "diarization-deferred")
	project := testProject(t, s, owner)
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", "Unlabeled speech")
	wav := asr.EncodePCM16WAV(make([]int16, asr.RequiredSampleRate), asr.RequiredSampleRate)
	if _, err := s.db.Exec(`UPDATE project_meetings SET duration_ms=1000 WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO project_meeting_audio(meeting_id,seq,wav) VALUES(?,1,?)`, id, wav); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE project_meeting_segments SET speaker=NULL WHERE meeting_id=?`, id); err != nil {
		t.Fatal(err)
	}
	for _, shutdown := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		var scratch string
		err := s.runMeetingDiarization(ctx, func(callCtx context.Context, path string, _ int) ([]asr.SpeakerTurn, error) {
			scratch = path
			if shutdown {
				cancel()
				return nil, callCtx.Err()
			}
			return nil, asr.ErrDiarizationDeferred
		})
		cancel()
		if err != nil || scratch == "" {
			t.Fatalf("deferred pass did not release cleanly: shutdown=%t, scratch=%q, err=%v", shutdown, scratch, err)
		}
		if _, err := os.Stat(scratch); !os.IsNotExist(err) {
			t.Fatalf("scratch WAV was not removed: %v", err)
		}
		var lease string
		var readyAt int64
		var failures, complete int
		if err := s.db.QueryRow(`SELECT lease,ready_at,failures,complete FROM project_meeting_diarization WHERE meeting_id=?`, id).
			Scan(&lease, &readyAt, &failures, &complete); err != nil {
			t.Fatal(err)
		}
		if lease != "" || failures != 0 || complete != 0 || (readyAt > time.Now().UnixMilli()) == shutdown {
			t.Fatalf("shutdown=%t: lease=%q ready_at=%d failures=%d complete=%d", shutdown, lease, readyAt, failures, complete)
		}
		if _, err := s.db.Exec(`UPDATE project_meeting_diarization SET ready_at=0 WHERE meeting_id=?`, id); err != nil {
			t.Fatal(err)
		}
	}
	resumed := false
	if err := s.runMeetingDiarization(t.Context(), func(context.Context, string, int) ([]asr.SpeakerTurn, error) {
		resumed = true
		return nil, nil
	}); err != nil || !resumed {
		t.Fatalf("deferred job did not resume: %t, %v", resumed, err)
	}
}

func TestMeetingDiarizationProjection(t *testing.T) {
	clusters := meetingDiarizationClusters([]asr.SpeakerTurn{
		{StartMs: 250, EndMs: 450, Cluster: 4},
		{StartMs: 0, EndMs: 400, Cluster: 9},
		{StartMs: 20, EndMs: 40, Cluster: 9},
	}, []meetingDiarizationSpan{{0, 100}, {300, 450}})
	for _, tc := range []struct {
		span meetingDiarizationSpan
		want int
	}{
		{meetingDiarizationSpan{0, 80}, 1},
		{meetingDiarizationSpan{120, 270}, 0}, // no recorded coverage
		{meetingDiarizationSpan{300, 380}, 0}, // tied speakers
		{meetingDiarizationSpan{320, 450}, 2},
	} {
		if got := meetingDiarizationSpeaker(tc.span, clusters); got != tc.want {
			t.Errorf("speaker at %+v = %d, want %d", tc.span, got, tc.want)
		}
	}
}
