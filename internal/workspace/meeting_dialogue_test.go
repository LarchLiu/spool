package workspace

import (
	"context"
	"database/sql"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"spool/internal/asr"
	chatmodel "spool/internal/model"
)

func TestMeetingDialogueSplitsOriginalSegmentWithoutEditingIt(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "dialogue-owner")
	p := testProject(t, s, owner)
	ctx := t.Context()
	m, _, err := s.createMeeting(ctx, owner.ID, p.ID, meetingCreate{Title: "Dialogue", Device: "Desktop", ClientID: "local"}, true)
	if err != nil {
		t.Fatal(err)
	}
	for seq := 1; seq <= 2; seq++ {
		pcm := make([]int16, 16_000)
		pcm[0] = int16(seq)
		if err := s.addMeetingChunk(ctx, owner.ID, p.ID, m.ID, meetingChunk{Seq: seq, OffsetMs: (seq - 1) * 1000, DurationMs: 1000}, asr.EncodePCM16WAV(pcm, asr.RequiredSampleRate)); err != nil {
			t.Fatal(err)
		}
	}
	last := 2
	if _, err := s.finishMeeting(ctx, owner.ID, p.ID, m.ID, meetingFinish{LastSeq: &last}); err != nil {
		t.Fatal(err)
	}
	for seq := 1; seq <= 2; seq++ {
		job, err := s.claimMeetingChunk(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var segments []meetingSegmentInput
		if seq == 1 {
			segments = []meetingSegmentInput{{StartMs: 450, EndMs: 1700, Text: "请回答好的"}}
		}
		if err := s.applyMeetingChunk(ctx, job, segments); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO project_meeting_dialogue(meeting_id,speaker_count,status,request_user,backend) VALUES(?,2,'pending',?,'codex')`, m.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	var temp []string
	split := func(_ context.Context, file string, duration, speakers int) ([]asr.SpeakerTurn, error) {
		temp = append(temp, file)
		if duration != 2000 || speakers != 2 {
			t.Fatalf("duration=%d speakers=%d", duration, speakers)
		}
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		info, err := asr.ParseWAV(b)
		if err != nil || info.DurationMs != 2000 {
			t.Fatalf("full assembly: %+v %v", info, err)
		}
		return []asr.SpeakerTurn{{StartMs: 400, EndMs: 1100, Cluster: 31}, {StartMs: 1050, EndMs: 1800, Cluster: 13}}, nil
	}
	recognize := func(_ context.Context, windows []asr.DialogueWindow) ([][]asr.DialogueToken, error) {
		if len(windows) != 1 || windows[0].DurationMs != 1250 {
			t.Fatalf("windows: %+v", windows)
		}
		temp = append(temp, windows[0].Path)
		return [][]asr.DialogueToken{{
			{StartMs: 0, EndMs: 150, Text: "请回答"},
			{StartMs: 615, EndMs: 635, Text: "嗯"},
			{StartMs: 680, EndMs: 800, Text: "好的"},
		}}, nil
	}
	worked, err := s.runMeetingDialogue(ctx, split, recognize)
	if !worked || err != nil {
		t.Fatalf("worked=%v err=%v", worked, err)
	}
	for _, file := range temp {
		if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("leaked scratch: %v", err)
		}
	}
	var status string
	var revision, pending int
	if err := s.db.QueryRow(`SELECT status,revision,review_pending FROM project_meeting_dialogue WHERE meeting_id=?`, m.ID).Scan(&status, &revision, &pending); err != nil || status != "complete" || revision != 1 || pending != 1 {
		t.Fatalf("job %s %d %d %v", status, revision, pending, err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	lines, after, err := readMeetingDialoguePage(ctx, tx, m.ID, 0)
	_ = tx.Rollback()
	if err != nil || after != 0 || len(lines) != 3 || lines[0].Speaker != 1 || lines[1].Speaker != -1 || lines[2].Speaker != 2 || lines[2].StartMs != 1130 {
		t.Fatalf("lines %+v, cursor %d, %v", lines, after, err)
	}
	before, err := s.getMeeting(ctx, owner.ID, p.ID, m.ID)
	if err != nil || len(before.Segments) != 1 || before.Segments[0].Text != "请回答好的" || before.Segments[0].Speaker != "" {
		t.Fatalf("original transcript changed: %+v %v", before, err)
	}
}

func TestMeetingDialogueSpeakerNamesHTTP(t *testing.T) {
	s := testStore(t)
	owner, reader := testUser(t, s, "dialogue-name-owner"), testUser(t, s, "dialogue-name-reader")
	project := testProject(t, s, owner, reader)
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", "Original transcript")
	if _, err := s.db.Exec(`UPDATE project_meetings SET duration_ms=60000,uploaded_ms=60000 WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if err := s.saveAgent(AgentInfo{Backend: chatmodel.BackendCodex, Enabled: true, Installed: true}); err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, &meetingNotesRunner{}, "", "")
	t.Cleanup(func() { a.Close() })
	root := t.TempDir()
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	for _, name := range []string{
		"bin/sherpa-onnx-offline" + exe, "bin/sherpa-onnx-offline-speaker-diarization" + exe,
		"models/sensevoice-small-int8/model.int8.onnx", "models/sensevoice-small-int8/tokens.txt",
		"models/diarization/segmentation.onnx", "models/diarization/embedding.onnx",
	} {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a.asr = asr.New(root, nil)
	a.asr.SetEnabled(true)
	if !a.asr.Status().DialogueInstalled {
		t.Fatal("complete local installation is not reported")
	}
	ownerCookie, ownerCSRF := loginRequest(t, a, owner.Username)
	readerCookie, readerCSRF := loginRequest(t, a, reader.Username)
	path := "/api/project-plugins/" + project.ID + "/meetings/" + id + "/dialogue"
	request := func(method, body string) *httptest.ResponseRecorder {
		return apiRequest(a, method, path, body, ownerCookie, ownerCSRF)
	}
	// 一处重叠 1 ms 加一处缺失 2 ms，不能按时长净差判断。
	if _, err := s.db.Exec(`INSERT INTO project_meeting_chunks(meeting_id,seq,offset_ms,duration_ms,digest,state)
	 VALUES(?,2,59999,1000,?,'done'),(?,3,61001,1000,?,'done')`, id, []byte{}, id, []byte{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE project_meetings SET duration_ms=62001,uploaded_ms=62000,last_seq=3 WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if gap := decodeMeetingHTTP[meetingDialogueView](t, request("GET", ""), 200); gap.CanGenerate {
		t.Fatalf("recording with a missing interval is eligible: %+v", gap)
	}
	expectMeetingHTTP(t, request("POST", `{"speaker_count":2,"backend":"codex"}`), 409)
	// 两处合法的取整空隙可以各有 1 ms。
	if _, err := s.db.Exec(`UPDATE project_meeting_chunks SET offset_ms=CASE seq WHEN 2 THEN 60001 ELSE 61002 END WHERE meeting_id=? AND seq>1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE project_meetings SET duration_ms=62002 WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if idle := decodeMeetingHTTP[meetingDialogueView](t, request("GET", ""), 200); !idle.CanGenerate || idle.CanEditSpeakerNames || idle.Status != "idle" {
		t.Fatalf("idle: %+v", idle)
	}
	expectMeetingHTTP(t, request("PATCH", `{"speaker_names":["A","B"]}`), 409)
	expectMeetingHTTP(t, request("POST", `{"speaker_count":2,"backend":"codex","speaker_names":["仅一个"]}`), 400)
	const originalRequest = `{"speaker_count":2,"backend":"codex","speaker_names":[" 主持人 ","嘉宾"]}`
	if _, err := s.db.Exec(`UPDATE project_meetings SET duration_ms=? WHERE id=?`, 90*60*1000, id); err != nil {
		t.Fatal(err)
	}
	if long := decodeMeetingHTTP[meetingDialogueView](t, request("GET", ""), 200); long.CanGenerate || long.MaxDurationMs != asr.DialogueMaxDurationMs {
		t.Fatalf("long dialogue advertised without a usable helper: %+v", long)
	}
	expectMeetingHTTP(t, request("POST", originalRequest), 409)
	if _, err := s.db.Exec(`UPDATE project_meetings SET duration_ms=62002 WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	expectMeetingHTTP(t, request("POST", originalRequest), 202)
	expectMeetingHTTP(t, request("POST", `{"speaker_count":2,"backend":"codex","speaker_names":["主持人","嘉宾"]}`), 202)
	expectMeetingHTTP(t, request("POST", `{"speaker_count":2,"backend":"codex","speaker_names":["嘉宾","主持人"]}`), 409)
	if pending := decodeMeetingHTTP[meetingDialogueView](t, request("GET", ""), 200); pending.Status != "pending" || pending.CanGenerate ||
		!slices.Equal(pending.SpeakerNames, []string{"主持人", "嘉宾"}) {
		t.Fatalf("pending: %+v", pending)
	}
	job, err := s.claimMeetingDialogue(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.saveMeetingDialogueClusters(t.Context(), job, [][]meetingDiarizationSpan{{{0, 60_000}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.saveMeetingDialogueBatch(t.Context(), job, meetingDialogueProgress{}, 1, []meetingDialogueLine{{StartMs: 1000, EndMs: 1100, Text: "Draft", Speaker: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := s.saveMeetingDialogue(t.Context(), job, 1); err != nil {
		t.Fatal(err)
	}
	before := decodeMeetingHTTP[meetingDialogueView](t, request("GET", ""), 200)
	if !before.CanEditSpeakerNames || before.Status != "complete" || len(before.Segments) != 1 ||
		before.RequestedSpeakers != 2 || before.DetectedSpeakers != 1 || before.SpeakerCount != 1 ||
		!slices.Equal(before.SpeakerNames, []string{"主持人"}) {
		t.Fatalf("complete: %+v", before)
	}
	expectMeetingHTTP(t, request("PATCH", `{"speaker_names":["嘉宾","主持人"]}`), 400)
	body := `{"speaker_names":["嘉宾"]}`
	expectMeetingHTTP(t, apiRequest(a, "PATCH", path, body, readerCookie, readerCSRF), 403)
	expectMeetingHTTP(t, apiRequest(a, "PATCH", path, body, ownerCookie, ""), 403)
	expectMeetingHTTP(t, request("PATCH", `{}`), 400)
	expectMeetingHTTP(t, request("PATCH", `{"speaker_names":["`+strings.Repeat("𠀀", 81)+`"]}`), 400)
	expectMeetingHTTP(t, request("PATCH", `{"speaker_names":["主持\t人"]}`), 400)
	renamed := decodeMeetingHTTP[map[string][]string](t, request("PATCH", body), 200)
	expectMeetingHTTP(t, request("POST", originalRequest), 202)
	observer := decodeMeetingHTTP[meetingDialogueView](t, apiRequest(a, "GET", path, "", readerCookie, readerCSRF), 200)
	if !slices.Equal(renamed["speaker_names"], []string{"嘉宾"}) || !slices.Equal(observer.SpeakerNames, renamed["speaker_names"]) ||
		observer.CanEditSpeakerNames || observer.Revision != before.Revision || !slices.Equal(observer.Segments, before.Segments) {
		t.Fatalf("renaming changed the draft or visibility: %+v, %+v", renamed, observer)
	}
	original, err := s.getMeeting(t.Context(), owner.ID, project.ID, id)
	if err != nil || len(original.Segments) != 1 || original.Segments[0].Speaker != "one" || original.Speakers["one"] != "A <speaker>" {
		t.Fatalf("original: %+v, %v", original, err)
	}
}

func TestMeetingDialogueStopsQueuedGenerationWhenASRIsUnavailable(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "dialogue-asr-owner")
	project := testProject(t, s, owner)
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", "Original transcript")
	if _, err := s.db.Exec(`INSERT INTO project_meeting_dialogue(meeting_id,speaker_count,status) VALUES(?,2,'pending')`, id); err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, nil, "", "")
	t.Cleanup(func() { a.Close() })
	a.asr = asr.New(t.TempDir(), nil)
	worked, err := a.runMeetingDialogue(t.Context())
	if !worked || err != nil {
		t.Fatalf("queued generation was not resolved: worked=%t err=%v", worked, err)
	}
	path := "/api/project-plugins/" + project.ID + "/meetings/" + id + "/dialogue"
	cookie, csrf := loginRequest(t, a, owner.Username)
	failed := decodeMeetingHTTP[meetingDialogueView](t, apiRequest(a, "GET", path, "", cookie, csrf), 200)
	if failed.Status != "failed" || failed.CanGenerate {
		t.Fatalf("unavailable generation should be marked failed without advertising retry: %+v", failed)
	}
}

func TestMeetingDialogueLongRecognitionSurvivesUnavailableResources(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "dialogue-recognition-owner")
	project := testProject(t, s, owner)
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", "First", "Second")
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE project_meetings SET duration_ms=? WHERE id=?`, asr.DialogueMaxDurationMs+1000, id)
	exec(`INSERT INTO project_meeting_audio(meeting_id,seq,wav) VALUES(?,1,?)`, id, asr.EncodePCM16WAV(make([]int16, 3000*16), asr.RequiredSampleRate))
	exec(`INSERT INTO project_meeting_dialogue(meeting_id,speaker_count,status) VALUES(?,2,'pending')`, id)
	ctx := t.Context()
	job, err := s.claimMeetingDialogue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.saveMeetingDialogueClusters(ctx, job, [][]meetingDiarizationSpan{{{0, 3000}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.saveMeetingDialogueBatch(ctx, job, meetingDialogueProgress{}, 1, []meetingDialogueLine{{StartMs: 1000, EndMs: 1400, Text: "Already recognized", Speaker: 1}}); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE project_meeting_dialogue SET ready_at=0,stalled_since=? WHERE meeting_id=?`, time.Now().Add(-meetingDialogueMaxStall-time.Minute).UnixMilli(), id)
	a := NewApp(s, nil, "", "")
	t.Cleanup(func() { a.Close() })
	a.asr = asr.New(t.TempDir(), nil)
	a.asr.SetEnabled(true)
	if worked, err := a.runMeetingDialogue(ctx); !worked || err != nil {
		t.Fatalf("outage pass: worked=%t, err=%v", worked, err)
	}

	assertPendingCheckpoint := func() {
		t.Helper()
		p, err := s.readMeetingDialogueProgress(ctx, id)
		if err != nil || len(p.clusters) != 1 || p.nextWindow != 1 || p.lineCount != 1 {
			t.Fatalf("recognition checkpoint after outage: %+v, %v", p, err)
		}
		var status, lease, first string
		var attempts int
		if err := s.db.QueryRow(`SELECT status,lease,attempts,(SELECT text FROM project_meeting_dialogue_lines WHERE meeting_id=? AND idx=1)
		 FROM project_meeting_dialogue WHERE meeting_id=?`, id, id).Scan(&status, &lease, &attempts, &first); err != nil ||
			status != "pending" || lease != "" || attempts != 0 || first != "Already recognized" {
			t.Fatalf("outage state: %s %q %d %q, %v", status, lease, attempts, first, err)
		}
	}
	assertPendingCheckpoint()

	// The restored recognizer can proceed without either acoustic resource.
	// An in-flight loss and worker shutdown must also preserve the same checkpoint.
	for _, mode := range []string{"disappeared", "subprocess failure during outage", "shutdown", "restored"} {
		exec(`UPDATE project_meeting_dialogue SET ready_at=0 WHERE meeting_id=?`, id)
		run, cancel := context.WithCancel(ctx)
		available := true
		worked, err := s.runMeetingDialoguePass(run, meetingDialogueInference{
			recognitionAvailable: func() bool { return available },
			checkAcoustics: func(bool) error {
				t.Fatal("recognition-only pass checked acoustic capability")
				return errMeetingDialogueAcousticsUnavailable
			},
			recognize: func(_ context.Context, windows []asr.DialogueWindow) ([][]asr.DialogueToken, error) {
				if len(windows) != 1 {
					t.Fatalf("recognition-only pass requested %d windows", len(windows))
				}
				switch mode {
				case "disappeared":
					return nil, asr.ErrUnavailable
				case "subprocess failure during outage":
					available = false
					return nil, errors.New("recognizer could not open its model")
				case "shutdown":
					cancel()
					return nil, run.Err()
				default:
					return [][]asr.DialogueToken{{{EndMs: 400, Text: "Recovered"}}}, nil
				}
			},
		})
		cancel()
		if !worked || err != nil {
			t.Fatalf("%s pass: worked=%t, err=%v", mode, worked, err)
		}
		if mode != "restored" {
			assertPendingCheckpoint()
		}
	}
	var status, text string
	if err := s.db.QueryRow(`SELECT status,(SELECT text FROM project_meeting_dialogue_lines WHERE meeting_id=? AND idx=2)
	 FROM project_meeting_dialogue WHERE meeting_id=?`, id, id).Scan(&status, &text); err != nil || status != "complete" || text != "Recovered" {
		t.Fatalf("restored recognition: %s %q, %v", status, text, err)
	}
}

func TestMeetingDialogueResumesCompletedBatchesAndKeepsWindowBoundaries(t *testing.T) {
	root := t.TempDir()
	s, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s != nil {
			_ = s.Close()
		}
	})
	owner := testUser(t, s, "dialogue-resume-owner")
	project := testProject(t, s, owner)
	const duration = 9_000
	segments := make([]string, asr.DialogueBatchSize+1)
	for i := range segments {
		segments[i] = "Original speech"
	}
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", segments...)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE project_meetings SET duration_ms=?,uploaded_ms=? WHERE id=?`, duration, duration, id)
	exec(`UPDATE project_meeting_chunks SET duration_ms=? WHERE meeting_id=?`, duration, id)
	exec(`UPDATE project_meeting_segments SET start_ms=start_ms-1000,end_ms=end_ms-1000 WHERE meeting_id=?`, id)
	exec(`INSERT INTO project_meeting_audio(meeting_id,seq,wav) VALUES(?,1,?)`, id, asr.EncodePCM16WAV(make([]int16, duration*16), asr.RequiredSampleRate))
	exec(`INSERT INTO project_meeting_dialogue(meeting_id,speaker_count,status) VALUES(?,2,'pending')`, id)
	splits, calls := 0, 0
	split := func(context.Context, string, int, int) ([]asr.SpeakerTurn, error) {
		splits++
		return []asr.SpeakerTurn{{StartMs: 0, EndMs: duration, Cluster: 7}}, nil
	}
	recognize := func(_ context.Context, windows []asr.DialogueWindow) ([][]asr.DialogueToken, error) {
		calls++
		if calls == 2 {
			return nil, asr.ErrDiarizationDeferred
		}
		if got := len(windows); calls == 1 && got != asr.DialogueBatchSize || calls == 3 && got != 1 || calls > 3 {
			t.Fatalf("recognition call %d has %d windows", calls, got)
		}
		out := make([][]asr.DialogueToken, len(windows))
		for i := range out {
			text := "week"
			if i == 0 && calls == 1 {
				text = "last"
			}
			out[i] = []asr.DialogueToken{{StartMs: 0, EndMs: 400, Text: text}}
		}
		return out, nil
	}
	run := func() {
		t.Helper()
		if worked, err := s.runMeetingDialogue(t.Context(), split, recognize); !worked || err != nil {
			t.Fatalf("worked=%v err=%v", worked, err)
		}
	}
	run()
	var status string
	var count int
	if err := s.db.QueryRow(`SELECT status,attempts FROM project_meeting_dialogue WHERE meeting_id=?`, id).Scan(&status, &count); err != nil || status != "pending" || count != 0 {
		t.Fatalf("preempted job: %s %d %v", status, count, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE project_meeting_dialogue SET ready_at=0 WHERE meeting_id=?`, id)
	run()
	if splits != 1 || calls != 3 {
		t.Fatalf("splits=%d recognition calls=%d", splits, calls)
	}
	if err := s.db.QueryRow(`SELECT status,detected_speaker_count FROM project_meeting_dialogue WHERE meeting_id=?`, id).Scan(&status, &count); err != nil || status != "complete" || count != 1 {
		t.Fatalf("resumed job: %s %d %v", status, count, err)
	}
	tx, err := s.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	lines, _, err := readMeetingDialoguePage(t.Context(), tx, id, 0)
	if err != nil || len(lines) != 9 || lines[0].Text != "last" || lines[1].Text != "week" || lines[8].StartMs != 8000 || lines[8].ID != 9 {
		t.Fatalf("resumed lines: %+v, %v", lines, err)
	}
}

func TestMeetingDialogueRenewsAndRecoversLeaseThenFailsOnPersistentPreemption(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "dialogue-lease-owner")
	project := testProject(t, s, owner)
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", "Speech")
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO project_meeting_dialogue(meeting_id,speaker_count,status) VALUES(?,2,'pending')`, id)
	first, err := s.claimMeetingDialogue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE project_meeting_dialogue SET ready_at=? WHERE meeting_id=?`, time.Now().Add(5*time.Second).UnixMilli(), id)
	if err := s.renewMeetingDialogue(ctx, first); err != nil {
		t.Fatal(err)
	}
	var expires int64
	if err := s.db.QueryRow(`SELECT ready_at FROM project_meeting_dialogue WHERE meeting_id=?`, id).Scan(&expires); err != nil ||
		time.Until(time.UnixMilli(expires)) < 30*time.Second || time.Until(time.UnixMilli(expires)) > time.Minute {
		t.Fatalf("renewed lease expires at %v, %v", time.UnixMilli(expires), err)
	}
	other := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", "Other speech")
	exec(`INSERT INTO project_meeting_dialogue(meeting_id,speaker_count,status) VALUES(?,2,'pending')`, other)
	if _, err := s.claimMeetingDialogue(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("active lease failed to prevent parallel work: %v", err)
	}
	exec(`UPDATE project_meeting_dialogue SET ready_at=1 WHERE meeting_id=?`, id)
	if err := s.renewMeetingDialogue(ctx, first); !errors.Is(err, errMeetingDialogueLease) {
		t.Fatalf("expired lease was renewed: %v", err)
	}
	next, err := s.claimMeetingDialogue(ctx)
	if err != nil || next.id != other {
		t.Fatalf("abandoned lease blocked other work: %+v, %v", next, err)
	}
	if err := s.saveMeetingDialogueClusters(ctx, next, [][]meetingDiarizationSpan{{{0, 1000}}}); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE project_meeting_dialogue SET stalled_since=? WHERE meeting_id=?`, time.Now().Add(-meetingDialogueMaxStall-time.Second).UnixMilli(), other)
	if err := s.releaseMeetingDialogue(ctx, next, asr.ErrDiarizationDeferred, false); err != nil {
		t.Fatal(err)
	}
	var status string
	var checkpoint bool
	if err := s.db.QueryRow(`SELECT status,EXISTS(SELECT 1 FROM project_meeting_dialogue_progress WHERE meeting_id=?) FROM project_meeting_dialogue WHERE meeting_id=?`, other, other).
		Scan(&status, &checkpoint); err != nil || status != "failed" || checkpoint {
		t.Fatalf("stalled job: %s checkpoint=%t err=%v", status, checkpoint, err)
	}
}

func TestMeetingDialogueDurationLimitIsIndependentOfLegacyLabels(t *testing.T) {
	m := meetingRow{}
	m.CanManage, m.Status = true, meetingComplete
	m.LastSeq.Valid, m.LastSeq.Int64 = true, 62
	m.DurationMs, m.UploadedMs = 1838900, 1838900
	if !canGenerateMeetingDialogue(m) || m.DurationMs <= asr.DiarizationMaxDurationMs {
		t.Fatal("30:38 recording does not qualify")
	}
	for _, change := range []func(*meetingRow){
		func(m *meetingRow) { m.DurationMs = asr.LongDialogueMaxDurationMs + 1 },
		func(m *meetingRow) { m.Interrupted = true },
		func(m *meetingRow) { m.CanManage = false },
	} {
		copy := m
		change(&copy)
		if canGenerateMeetingDialogue(copy) {
			t.Errorf("invalid recording accepted: %+v", copy)
		}
	}
	line := appendMeetingDialogueToken(nil, 0, 100, strings.Repeat("x", 2048), 1)
	if got := appendMeetingDialogueToken(line, 100, 200, "x", 1); len(got) != 2 {
		t.Fatal("dialogue lines exceed the page text bound")
	}
}
