package workspace

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"spool/internal/asr"
)

func TestMeetingDiarizationWAVKeepsOffsetsAndClipsClustersToRecordedAudio(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "diarization-owner")
	project := testProject(t, s, owner)
	ctx := t.Context()
	m, _, err := s.createMeeting(ctx, owner.ID, project.ID, meetingCreate{Title: "Diarization", Device: "Desktop", ClientID: "local"}, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, chunk := range []struct{ seq, offset, sample int }{{1, 0, 42}, {3, 300, 73}} {
		pcm := make([]int16, 1600)
		for i := range pcm {
			pcm[i] = int16(chunk.sample)
		}
		if err := s.addMeetingChunk(ctx, owner.ID, project.ID, m.ID, meetingChunk{Seq: chunk.seq, OffsetMs: chunk.offset, DurationMs: 100}, asr.EncodePCM16WAV(pcm, asr.RequiredSampleRate)); err != nil {
			t.Fatal(err)
		}
	}
	file, err := os.Create(filepath.Join(t.TempDir(), "complete.wav"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	coverage, err := s.writeMeetingDiarizationWAV(ctx, m.ID, 400, file)
	if err != nil || !slices.Equal(coverage, []meetingDiarizationSpan{{0, 100}, {300, 400}}) {
		t.Fatalf("recorded intervals: %v, %v", coverage, err)
	}
	wav, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	info, err := asr.ParseWAV(wav)
	if err != nil || info.DurationMs != 400 {
		t.Fatalf("WAV: %+v, %v", info, err)
	}
	for at, want := range map[int]uint16{0: 42, 99: 42, 100: 0, 200: 0, 299: 0, 300: 73, 399: 73} {
		offset := info.DataOffset + at*meetingDiarizationPCMBytesMs
		if got := binary.LittleEndian.Uint16(wav[offset:]); got != want {
			t.Errorf("sample at %d ms = %d, want %d", at, got, want)
		}
	}
	clusters := meetingDiarizationClusters([]asr.SpeakerTurn{
		{StartMs: 300, EndMs: 400, Cluster: 2},
		{StartMs: 0, EndMs: 100, Cluster: 57},
		{StartMs: 90, EndMs: 105, Cluster: 57},
		{StartMs: 110, EndMs: 290, Cluster: 1},
	}, coverage)
	if len(clusters) != 2 || !slices.Equal(clusters[0], coverage[:1]) || !slices.Equal(clusters[1], coverage[1:]) {
		t.Fatalf("clusters must follow the first recorded turn: %v", clusters)
	}
}
