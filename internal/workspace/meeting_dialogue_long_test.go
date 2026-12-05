package workspace

import (
	"context"
	"os"
	"slices"
	"testing"

	"spool/internal/asr"
	chatmodel "spool/internal/model"
)

func TestMeetingDialogueLongClustersAcrossDistantWindows(t *testing.T) {
	windows := meetingAcousticWindows(3 * meetingAcousticCoreMs)
	a := []float32{1, 0}
	b := []float32{0, 1}
	parts := [][]meetingAcousticSpeaker{
		{{Turns: []asr.SpeakerTurn{{StartMs: 2000, EndMs: 5000}}, Vector: a}},
		{{Turns: []asr.SpeakerTurn{{StartMs: windows[1].core.start + 2000, EndMs: windows[1].core.start + 5000}}, Vector: b}},
		{{Turns: []asr.SpeakerTurn{{StartMs: windows[2].core.start + 8000, EndMs: windows[2].core.start + 11_000}}, Vector: b},
			{Turns: []asr.SpeakerTurn{{StartMs: windows[2].core.start + 3000, EndMs: windows[2].core.start + 9000}}, Vector: a}},
	}
	turns, err := stitchMeetingAcoustics(t.Context(), windows, parts, 2)
	if err != nil {
		t.Fatal(err)
	}
	clusters := meetingDiarizationClusters(turns, []meetingDiarizationSpan{{0, windows[2].core.end}})
	for _, tc := range []struct{ ms, speaker int }{
		{2100, 1}, {windows[1].core.start + 2200, 2}, {windows[2].core.start + 4000, 1},
		{windows[2].core.start + 8500, -1}, {windows[2].core.start + 9500, 2},
	} {
		if got := dialogueTokenSpeaker(tc.ms, tc.ms+200, clusters); got != tc.speaker {
			t.Errorf("speaker at %d: got %d, want %d", tc.ms, got, tc.speaker)
		}
	}
}

func TestMeetingDialogueLongUsesOverlapOnce(t *testing.T) {
	boundary := meetingAcousticCoreMs
	windows := meetingAcousticWindows(boundary + 2000)
	turns := []asr.SpeakerTurn{{StartMs: boundary - 1000, EndMs: boundary + 1800}}
	parts := [][]meetingAcousticSpeaker{{{Turns: turns}}, {{Turns: turns}}}
	got, err := stitchMeetingAcoustics(t.Context(), windows, parts, 2)
	if err != nil {
		t.Fatal(err)
	}
	want := []asr.SpeakerTurn{{StartMs: boundary - 1000, EndMs: boundary}, {StartMs: boundary, EndMs: boundary + 1800}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestMeetingDialogueLongCrossTalkDoesNotOverrideVoiceMatch(t *testing.T) {
	boundary := meetingAcousticCoreMs
	duration := boundary + 30_000
	windows := meetingAcousticWindows(duration)
	overlap := asr.SpeakerTurn{StartMs: boundary - 2000, EndMs: boundary + 2000}
	a, b := []float32{1, 0}, []float32{0, 1}
	parts := [][]meetingAcousticSpeaker{
		{
			{Turns: []asr.SpeakerTurn{{StartMs: boundary - 20_000, EndMs: boundary - 18_000}, overlap}, Vector: a},
			{Turns: []asr.SpeakerTurn{overlap}, Vector: b},
		},
		{
			{Turns: []asr.SpeakerTurn{overlap, {StartMs: boundary + 18_000, EndMs: boundary + 20_000}}, Vector: b},
			{Turns: []asr.SpeakerTurn{overlap, {StartMs: boundary + 22_000, EndMs: boundary + 24_000}}, Vector: a},
		},
	}
	turns, err := stitchMeetingAcoustics(t.Context(), windows, parts, 2)
	if err != nil {
		t.Fatal(err)
	}
	clusters := meetingDiarizationClusters(turns, []meetingDiarizationSpan{{0, duration}})
	for _, tc := range []struct{ offset, speaker int }{{-19_000, 1}, {100, -1}, {19_000, 2}, {23_000, 1}} {
		start := boundary + tc.offset
		if got := dialogueTokenSpeaker(start, start+200, clusters); got != tc.speaker {
			t.Errorf("speaker at %d: got %d, want %d", start, got, tc.speaker)
		}
	}
}

func TestMeetingDialogueLongDisagreeingWindowsCannotOverrideVoiceConflict(t *testing.T) {
	boundary := meetingAcousticCoreMs
	duration := boundary + 30_000
	windows := meetingAcousticWindows(duration)
	a, b := []float32{1, 0}, []float32{0, 1}
	boundarySpeech := asr.SpeakerTurn{StartMs: boundary - 2000, EndMs: boundary + 2000}
	parts := [][]meetingAcousticSpeaker{
		{
			{Turns: []asr.SpeakerTurn{{StartMs: boundary - 20_000, EndMs: boundary - 18_000}, boundarySpeech}, Vector: a},
			{Turns: []asr.SpeakerTurn{{StartMs: boundary - 24_000, EndMs: boundary - 22_000}}, Vector: b},
		},
		{
			{Turns: []asr.SpeakerTurn{boundarySpeech, {StartMs: boundary + 18_000, EndMs: boundary + 20_000}}, Vector: b},
			{Turns: []asr.SpeakerTurn{{StartMs: boundary + 22_000, EndMs: boundary + 24_000}}, Vector: a},
		},
	}
	turns, err := stitchMeetingAcoustics(t.Context(), windows, parts, 2)
	if err != nil {
		t.Fatal(err)
	}
	clusters := meetingDiarizationClusters(turns, []meetingDiarizationSpan{{0, duration}})
	for _, tc := range []struct{ offset, speaker int }{{-23_000, 1}, {-19_000, 2}, {19_000, 1}, {23_000, 2}} {
		start := boundary + tc.offset
		if got := dialogueTokenSpeaker(start, start+200, clusters); got != tc.speaker {
			t.Errorf("speaker at %d: got %d, want %d", start, got, tc.speaker)
		}
	}
}

func TestMeetingDialogueLongRetainsShortDistinctSpeakerOverAliases(t *testing.T) {
	windows := meetingAcousticWindows(4 * meetingAcousticCoreMs)
	a, b := []float32{1, 0, 0}, []float32{0, 1, 0}
	// The dominant voice is confidently linked across two distant windows.
	// Its two other fragments cannot be linked reliably: one has no vector
	// and the other's noisy vector resembles the known voice weakly but is
	// unlike the short speaker. Its duration alone must not anchor the labels.
	parts := [][]meetingAcousticSpeaker{
		{
			{Turns: []asr.SpeakerTurn{{StartMs: 2000, EndMs: 8000}}, Vector: a},
			{Turns: []asr.SpeakerTurn{{StartMs: 4000, EndMs: 5000}}, Vector: b},
		},
		{{Turns: []asr.SpeakerTurn{{StartMs: windows[1].core.start + 2000, EndMs: windows[1].core.start + 25_000}}}},
		{{Turns: []asr.SpeakerTurn{{StartMs: windows[2].core.start + 2000, EndMs: windows[2].core.start + 25_000}}, Vector: []float32{0.4, 0, 0.9165151}}},
		{{Turns: []asr.SpeakerTurn{{StartMs: windows[3].core.start + 2000, EndMs: windows[3].core.start + 8000}}, Vector: a}},
	}
	turns, err := stitchMeetingAcoustics(t.Context(), windows, parts, 2)
	if err != nil {
		t.Fatal(err)
	}
	clusters := meetingDiarizationClusters(turns, []meetingDiarizationSpan{{0, windows[3].core.end}})
	if len(clusters) != 2 || len(clusters[1]) != 1 || clusters[1][0] != (meetingDiarizationSpan{4000, 5000}) {
		t.Fatalf("did not retain the short independent voice: %v", clusters)
	}
	for _, tc := range []struct{ ms, speaker int }{
		{3000, 1}, {4200, -1}, {windows[1].core.start + 3500, 0}, {windows[2].core.start + 3500, 0}, {windows[3].core.start + 3500, 1},
	} {
		if got := dialogueTokenSpeaker(tc.ms, tc.ms+200, clusters); got != tc.speaker {
			t.Errorf("speaker at %d: got %d, want %d", tc.ms, got, tc.speaker)
		}
	}
}

func TestMeetingDialogueAcousticMigrationDiscardsOnlyUnversionedWindows(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "dialogue-migration-owner")
	project := testProject(t, s, owner)
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", "Speech")
	if _, err := s.db.Exec(`ALTER TABLE project_meeting_dialogue_acoustics DROP COLUMN fingerprint;
	 INSERT INTO project_meeting_dialogue(meeting_id,speaker_count,status) VALUES(?,2,'pending');
	 INSERT INTO project_meeting_dialogue_acoustics(meeting_id,window_idx,payload) VALUES(?,0,'[]');
	 INSERT INTO project_meeting_dialogue_progress(meeting_id,clusters,next_window,line_count) VALUES(?,'[[[0,1000]]]',1,1)`, id, id, id); err != nil {
		t.Fatal(err)
	}
	if err := migrateMeetingDialogueSchema(s.db); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(fingerprint) FROM project_meeting_dialogue_acoustics WHERE meeting_id=?`, id).Scan(&count); err != nil || count != 0 {
		t.Fatalf("old acoustic window survived migration: %d, %v", count, err)
	}
	p, err := s.readMeetingDialogueProgress(t.Context(), id)
	if err != nil || p.nextWindow != 1 || p.lineCount != 1 || len(p.clusters) != 1 {
		t.Fatalf("migration changed completed grouping checkpoint: %+v, %v", p, err)
	}
}

func TestMeetingChatSelectionMigrationPreservesExistingRequests(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "meeting-selection-migration-owner")
	project := testProject(t, s, owner)
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", "Speech")
	chat, err := s.createProjectPluginChat(owner.ID, project.ID, chatmodel.BackendCodex, meetingNotesPlugin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`ALTER TABLE project_meeting_notes_inputs DROP COLUMN from_chat;
		ALTER TABLE project_meeting_dialogue DROP COLUMN from_chat`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO project_meeting_notes_inputs(chat_id,source) VALUES(?,'transcript')`, chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO project_meeting_dialogue(meeting_id,speaker_count,status,request_user,backend,model,reasoning_effort)
		VALUES(?,2,'pending',?,'codex','test-model','high')`, id, owner.ID); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(s.Root())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	var fromChat bool
	var source meetingNotesInput
	if err := reopened.db.QueryRow(`SELECT source,from_chat FROM project_meeting_notes_inputs WHERE chat_id=?`, chat.ID).Scan(&source, &fromChat); err != nil || fromChat || source != meetingNotesTranscript {
		t.Fatalf("existing notes selection changed: %q, from chat %t, %v", source, fromChat, err)
	}
	var status, model, effort string
	if err := reopened.db.QueryRow(`SELECT status,model,reasoning_effort,from_chat FROM project_meeting_dialogue WHERE meeting_id=?`, id).Scan(&status, &model, &effort, &fromChat); err != nil || fromChat || status != "pending" || model != "test-model" || effort != "high" {
		t.Fatalf("existing dialogue selection changed: %q %q %q, from chat %t, %v", status, model, effort, fromChat, err)
	}
}

func TestMeetingDialogueLongResumesOnlyCompatibleAcousticWindows(t *testing.T) {
	for _, change := range []string{"unchanged", "resource update", "algorithm update", "during inference"} {
		t.Run(change, func(t *testing.T) {
			testMeetingDialogueLongAcousticCheckpoints(t, change)
		})
	}
}

func testMeetingDialogueLongAcousticCheckpoints(t *testing.T, change string) {
	s := testStore(t)
	owner := testUser(t, s, "long-dialogue-owner")
	project := testProject(t, s, owner)
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", "First", "Last")
	// Use a sparse timeline to exercise offsets cheaply. Complete recording eligibility is checked by the HTTP route.
	duration := asr.LongDialogueMaxDurationMs
	if change != "unchanged" {
		duration = asr.DialogueMaxDurationMs + 10_000
	}
	last := duration - 3000
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE project_meetings SET duration_ms=? WHERE id=?`, duration, id)
	exec(`UPDATE project_meeting_chunks SET duration_ms=3000 WHERE meeting_id=?`, id)
	exec(`INSERT INTO project_meeting_chunks(meeting_id,seq,offset_ms,duration_ms,state,digest) VALUES(?,2,?,3000,'done',X'00')`, id, last)
	for seq, sample := range []int16{11, 22} {
		pcm := make([]int16, 3000*16)
		for i := range pcm {
			pcm[i] = sample
		}
		meetingAudioFixture(t, s, id, seq+1, asr.EncodePCM16WAV(pcm, asr.RequiredSampleRate), seq == 0)
	}
	exec(`UPDATE project_meeting_segments SET seq=2,start_ms=?,end_ms=? WHERE meeting_id=? AND text='Last'`, last, last+500, id)
	exec(`INSERT INTO project_meeting_dialogue(meeting_id,speaker_count,status) VALUES(?,2,'pending')`, id)
	windows := meetingAcousticWindows(duration)
	calls, embeds, firstWindowCalls := 0, 0, 0
	resources := "test-acoustics"
	split := func(_ context.Context, path string, ms, speakers int) ([]asr.SpeakerTurn, error) {
		calls++
		if speakers != 0 || ms > asr.DialogueAcousticWindowMs {
			t.Fatalf("split %d ms with count %d", ms, speakers)
		}
		if info, err := os.Stat(path); err != nil || info.Size() != int64(44+ms*meetingDiarizationPCMBytesMs) {
			t.Fatalf("window WAV %v: %v", info, err)
		}
		switch ms {
		case windows[0].audio.end:
			firstWindowCalls++
			return []asr.SpeakerTurn{{StartMs: 0, EndMs: 3000, Cluster: 70}}, nil
		case windows[len(windows)-1].audio.end - windows[len(windows)-1].audio.start:
			offset := last - windows[len(windows)-1].audio.start
			return []asr.SpeakerTurn{{StartMs: offset, EndMs: offset + 3000, Cluster: 9}}, nil
		default:
			if calls == 2 && change != "during inference" {
				return nil, asr.ErrDiarizationDeferred
			}
			return nil, nil
		}
	}
	embed := func(_ context.Context, paths []string) ([][]float32, error) {
		embeds++
		if len(paths) != 1 {
			t.Fatalf("embedding paths %v", paths)
		}
		if change == "during inference" && embeds == 1 {
			resources = "replaced-acoustics"
			return [][]float32{{0, 1}}, nil
		}
		return [][]float32{{1, 0}}, nil
	}
	recognize := func(_ context.Context, windows []asr.DialogueWindow) ([][]asr.DialogueToken, error) {
		if len(windows) != 2 {
			t.Fatalf("recognition windows %v", windows)
		}
		return [][]asr.DialogueToken{{{EndMs: 400, Text: "First draft"}}, {{EndMs: 400, Text: "Last draft"}}}, nil
	}
	for i := 0; i < 2; i++ {
		if worked, err := s.runMeetingDialoguePass(t.Context(), meetingDialogueInference{
			split: split, recognize: recognize, embed: embed,
			acousticFingerprint: func(context.Context) (string, error) { return resources, nil },
		}); !worked || err != nil {
			t.Fatalf("pass %d: worked=%t err=%v", i, worked, err)
		}
		if i == 0 {
			var checkpoint int
			want := 1
			if change == "during inference" {
				want = 0
			}
			if err := s.db.QueryRow(`SELECT COUNT(*) FROM project_meeting_dialogue_acoustics WHERE meeting_id=?`, id).Scan(&checkpoint); err != nil || checkpoint != want {
				t.Fatalf("checkpoint %d, want %d: %v", checkpoint, want, err)
			}
			switch change {
			case "resource update":
				resources = "new-acoustics"
			case "algorithm update":
				exec(`UPDATE project_meeting_dialogue_acoustics SET fingerprint='old-algorithm'||fingerprint WHERE meeting_id=?`, id)
			}
			exec(`UPDATE project_meeting_dialogue SET ready_at=0 WHERE meeting_id=?`, id)
		}
	}
	wantFirstCalls, wantEmbeds := 1, 2
	if change != "unchanged" {
		wantFirstCalls, wantEmbeds = 2, 3
	}
	if firstWindowCalls != wantFirstCalls || embeds != wantEmbeds {
		t.Fatalf("first window split %d, embeddings %d, total splits %d", firstWindowCalls, embeds, calls)
	}
	tx, err := s.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	lines, _, err := readMeetingDialoguePage(t.Context(), tx, id, 0)
	if err != nil || len(lines) != 2 || lines[0].Speaker != 1 || lines[1].Speaker != 1 || lines[1].StartMs != last {
		t.Fatalf("cross-window lines: %+v, %v", lines, err)
	}
	var checkpoint int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM project_meeting_dialogue_acoustics WHERE meeting_id=?`, id).Scan(&checkpoint); err != nil || checkpoint != 0 {
		t.Fatalf("published draft retained temporary embeddings: %d, %v", checkpoint, err)
	}
}
