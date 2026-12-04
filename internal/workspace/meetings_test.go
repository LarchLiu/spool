package workspace

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"spool/internal/asr"
)

func expectMeetingHTTP(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("meeting request: got %d, want %d: %s", w.Code, status, w.Body.String())
	}
}

func decodeMeetingHTTP[T any](t *testing.T, w *httptest.ResponseRecorder, status int) T {
	t.Helper()
	expectMeetingHTTP(t, w, status)
	var value T
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

type meetingTestRecognizer struct{}

func (meetingTestRecognizer) Transcribe(_ context.Context, _ string, _ int) (asr.Result, error) {
	return asr.Result{}, nil
}
func (meetingTestRecognizer) TranscribeSegments(_ context.Context, _ string, _ int) ([]asr.Segment, error) {
	return nil, nil
}

func TestProjectMeetingsHTTPAuthorizationAndContract(t *testing.T) {
	s := testStore(t)
	owner, reader := testUser(t, s, "meeting-owner"), testUser(t, s, "meeting-reader")
	member, outsider := testUser(t, s, "meeting-member"), testUser(t, s, "meeting-outsider")
	project := testProject(t, s, owner, reader, member)
	project.MemberOwnAccess[reader.ID] = "read-only"
	project, err := s.SaveProject(project)
	if err != nil {
		t.Fatal(err)
	}
	otherProject := testProject(t, s, owner, outsider)
	a := NewApp(s, nil, "", "")
	t.Cleanup(func() { a.Close() })
	a.asr = asr.New(t.TempDir(), nil)
	a.asr.SetTranscriber(meetingTestRecognizer{})
	ownerCookie, csrf := loginRequest(t, a, owner.Username)
	readerCookie, readerCSRF := loginRequest(t, a, reader.Username)
	memberCookie, memberCSRF := loginRequest(t, a, member.Username)
	outsiderCookie, outsiderCSRF := loginRequest(t, a, outsider.Username)
	collection := "/api/project-plugins/" + project.ID + "/meetings"
	do := func(method, path, body string) *httptest.ResponseRecorder {
		return apiRequest(a, method, path, body, ownerCookie, csrf)
	}
	profile := decodeMeetingHTTP[struct {
		MeetingsAPI bool `json:"meetings_api"`
	}](t, apiRequest(a, "GET", "/api/me", "", outsiderCookie, outsiderCSRF), 200)
	if !profile.MeetingsAPI {
		t.Fatal("meeting API capability must not depend on ASR or project membership")
	}
	start := `{"title":" Daily sync ","device":"Android","client_id":"local-session"}`
	expectMeetingHTTP(t, do("POST", collection, start), 503)
	if got := decodeMeetingHTTP[meetingCollection](t, do("GET", collection, ""), 200); got.CanRecord || !got.CanManageRecordings || got.Meetings == nil || len(got.Meetings) != 0 {
		t.Fatalf("capture unavailable: %+v", got)
	}
	a.asr.SetEnabled(true)
	expectMeetingHTTP(t, apiRequest(a, "GET", collection, "", nil, ""), 401)
	expectMeetingHTTP(t, apiRequest(a, "GET", collection, "", outsiderCookie, outsiderCSRF), 404)
	expectMeetingHTTP(t, apiRequest(a, "GET", collection+"?account="+reader.ID, "", ownerCookie, csrf), 403)
	expectMeetingHTTP(t, apiRequest(a, "POST", collection, start, ownerCookie, ""), 403)
	expectMeetingHTTP(t, apiRequest(a, "POST", collection, start, readerCookie, readerCSRF), 403)
	expectMeetingHTTP(t, do("POST", collection, `{"title":"x","device":"Desktop"}`), 400)
	created := decodeMeetingHTTP[meetingDetail](t, do("POST", collection, start), 201)
	if created.Title != "Daily sync" || created.Device != "Android" || created.Status != meetingRecording || !created.CanManage || created.CreatedAt <= 0 || created.Segments == nil || created.Chunks == nil || created.Speakers == nil {
		t.Fatalf("created: %+v", created)
	}
	if got := decodeMeetingHTTP[meetingCollection](t, do("GET", collection, ""), 200); !got.CanRecord || len(got.Meetings) != 1 || got.Meetings[0].ID != created.ID || !got.Meetings[0].CanManage {
		t.Fatalf("owner collection: %+v", got)
	}
	if got := decodeMeetingHTTP[meetingCollection](t, apiRequest(a, "GET", collection, "", readerCookie, readerCSRF), 200); got.CanRecord || got.CanManageRecordings || len(got.Meetings) != 1 || got.Meetings[0].CanManage {
		t.Fatalf("reader collection: %+v", got)
	}
	memberMeeting := decodeMeetingHTTP[meetingDetail](t, apiRequest(a, "POST", collection, start, memberCookie, memberCSRF), 201)
	if memberMeeting.ID == created.ID {
		t.Fatal("client IDs are not scoped to owner")
	}
	a.asr.SetEnabled(false)
	if got := decodeMeetingHTTP[meetingCollection](t, do("GET", collection, ""), 200); got.CanRecord || !got.CanManageRecordings {
		t.Fatalf("disabling ASR must not revoke existing recording access: %+v", got)
	}
	retry := decodeMeetingHTTP[meetingDetail](t, do("POST", collection, start), 200)
	if retry.ID != created.ID || !retry.CanManage {
		t.Fatalf("creation retry: %+v", retry)
	}
	path := collection + "/" + created.ID
	expectMeetingHTTP(t, do("HEAD", path, ""), 204)
	expectMeetingHTTP(t, apiRequest(a, "HEAD", path, "", memberCookie, memberCSRF), 403)
	if _, err := s.db.Exec(`UPDATE project_meetings SET activity_at=? WHERE id=?`, time.Now().Add(-meetingStaleAfter-time.Minute).UnixMilli(), created.ID); err != nil {
		t.Fatal(err)
	}
	if got := decodeMeetingHTTP[meetingDetail](t, do("GET", path, ""), 200); !got.Stale || got.Status != meetingRecording {
		t.Fatalf("stale recording became terminal: %+v", got)
	}
	expectMeetingHTTP(t, apiRequest(a, "GET", "/api/project-plugins/"+otherProject.ID+"/meetings/"+created.ID, "", ownerCookie, csrf), 404)
	expectMeetingHTTP(t, apiRequest(a, "PATCH", path, `{"title":"other"}`, memberCookie, memberCSRF), 403)
	expectMeetingHTTP(t, apiRequest(a, "POST", path+"/finish", `{"last_seq":0}`, memberCookie, memberCSRF), 403)
	expectMeetingHTTP(t, do("POST", path+"/finish", `{"last_seq":1}`), 409)
	expectMeetingHTTP(t, do("POST", path+"/finish", `{}`), 400)
	wav := asr.EncodePCM16WAV(make([]int16, 1600), asr.RequiredSampleRate)
	upload := func(path string, body []byte, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
		r := localRequest(http.MethodPost, path, bytes.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("Content-Type", "audio/wav")
		r.Header.Set("X-CSRF-Token", csrf)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	chunkPath := path + "/chunks?seq=1&offset_ms=0"
	expectMeetingHTTP(t, upload(chunkPath, wav, memberCookie, memberCSRF), 403)
	expectMeetingHTTP(t, upload(path+"/chunks?seq=0&offset_ms=0", wav, ownerCookie, csrf), 400)
	expectMeetingHTTP(t, upload(chunkPath, []byte("not WAV"), ownerCookie, csrf), 400)
	padded := append(bytes.Clone(wav), make([]byte, meetingMaxWAVOverhead)...)
	expectMeetingHTTP(t, upload(chunkPath, padded, ownerCookie, csrf), 400)
	expectMeetingHTTP(t, upload(chunkPath, make([]byte, meetingMaxChunkBytes+1), ownerCookie, csrf), 413)
	ack := decodeMeetingHTTP[meetingChunk](t, upload(chunkPath, wav, ownerCookie, csrf), 200)
	if ack != (meetingChunk{Seq: 1, OffsetMs: 0, DurationMs: 100}) {
		t.Fatalf("bad upload ack: %+v", ack)
	}
	if got := decodeMeetingHTTP[meetingDetail](t, do("GET", path, ""), 200); got.Stale || !got.CanManage || got.DurationMs != 100 || got.UploadedMs != 100 {
		t.Fatalf("late authorized upload: %+v", got)
	}
	wrong := bytes.Clone(wav)
	wrong[len(wrong)-1] = 1
	expectMeetingHTTP(t, upload(chunkPath, wrong, ownerCookie, csrf), 409)
	finish := decodeMeetingHTTP[meetingSummary](t, do("POST", path+"/finish", `{"last_seq":1}`), 200)
	if finish.Status != meetingProcessing {
		t.Fatalf("finish before transcription: %+v", finish)
	}
	expectMeetingHTTP(t, upload(chunkPath, wav, ownerCookie, csrf), 200)
	expectMeetingHTTP(t, upload(path+"/chunks?seq=2&offset_ms=100", wav, ownerCookie, csrf), 409)
	expectMeetingHTTP(t, do("POST", path+"/finish", `{"last_seq":1,"interrupted":true}`), 409)
	if got := decodeMeetingHTTP[meetingSummary](t, do("POST", path+"/finish", `{"last_seq":1}`), 200); got.UploadedMs != 100 {
		t.Fatalf("duplicate upload inflated duration: %+v", got)
	}
	job, err := s.claimMeetingChunk(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.applyMeetingChunk(t.Context(), job, []meetingSegmentInput{{StartMs: 20, EndMs: 60, Text: "Decision"}}); err != nil {
		t.Fatal(err)
	}
	audioPath := path + "/audio/1"
	expectMeetingHTTP(t, apiRequest(a, "GET", audioPath, "", nil, ""), 401)
	expectMeetingHTTP(t, apiRequest(a, "GET", audioPath, "", outsiderCookie, outsiderCSRF), 404)
	audio := apiRequest(a, "GET", audioPath, "", readerCookie, readerCSRF)
	if audio.Code != 200 || audio.Header().Get("Content-Type") != "audio/wav" || audio.Header().Get("Cache-Control") != "no-store" || !bytes.Equal(audio.Body.Bytes(), wav) {
		t.Fatalf("member WAV: status %d, headers %v, size %d", audio.Code, audio.Header(), audio.Body.Len())
	}
	r := localRequest("GET", audioPath, nil)
	r.AddCookie(readerCookie)
	r.Header.Set("Range", "bytes=3-7")
	rangeResponse := httptest.NewRecorder()
	a.ServeHTTP(rangeResponse, r)
	if rangeResponse.Code != 206 || !bytes.Equal(rangeResponse.Body.Bytes(), wav[3:8]) {
		t.Fatalf("audio range: %d %q", rangeResponse.Code, rangeResponse.Body.Bytes())
	}
	detail := decodeMeetingHTTP[meetingDetail](t, do("GET", path, ""), 200)
	if detail.Status != meetingComplete || len(detail.Segments) != 1 || detail.Segments[0].StartMs != 20 {
		t.Fatalf("completed: %+v", detail)
	}
	segmentID := detail.Segments[0].ID
	newSpeaker := fmt.Sprintf(`{"title":"Edited","speaker_id":"a1b2c3d4-bbbb-cccc-dddd-eeeeeeeeeeee","speaker_name":"Ada","segment_id":%q,"segment_speaker":"a1b2c3d4-bbbb-cccc-dddd-eeeeeeeeeeee"}`, segmentID)
	patched := decodeMeetingHTTP[meetingDetail](t, do("PATCH", path, newSpeaker), 200)
	if patched.Title != "Edited" || patched.Speakers[patched.Segments[0].Speaker] != "Ada" {
		t.Fatalf("edited: %+v", patched)
	}
	expectMeetingHTTP(t, do("PATCH", path, fmt.Sprintf(`{"title":"Rollback","segment_id":%q,"segment_speaker":"unknown"}`, segmentID)), 400)
	cleared := decodeMeetingHTTP[meetingDetail](t, do("PATCH", path, fmt.Sprintf(`{"segment_id":%q,"segment_speaker":""}`, segmentID)), 200)
	if cleared.Segments[0].Speaker != "" || cleared.Title != "Edited" {
		t.Fatalf("clear or rollback: %+v", cleared)
	}
	var speakerEdited bool
	if err := s.db.QueryRow(`SELECT speaker_edited FROM project_meeting_segments WHERE meeting_id=? AND id=?`, created.ID, segmentID).Scan(&speakerEdited); err != nil || !speakerEdited {
		t.Fatalf("explicit clear leaves no override: speaker_edited=%v err=%v", speakerEdited, err)
	}
	project.MemberOwnAccess[owner.ID] = "read-only"
	project.Members = []string{owner.ID, member.ID}
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	expectMeetingHTTP(t, apiRequest(a, "GET", audioPath, "", readerCookie, readerCSRF), 404)
	expectMeetingHTTP(t, upload(chunkPath, wav, ownerCookie, csrf), 403)
	if got := decodeMeetingHTTP[meetingDetail](t, do("GET", path, ""), 200); got.CanManage {
		t.Fatalf("revoked recording control still present: %+v", got)
	}
}

type meetingInterruptedBody struct{ err error }

func (b meetingInterruptedBody) Read([]byte) (int, error) { return 0, b.err }

func TestProjectMeetingUploadRetriesInterruptedBodies(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "meeting-interrupted-upload")
	project := testProject(t, s, owner)
	m, _, err := s.createMeeting(t.Context(), owner.ID, project.ID, meetingCreate{Title: "Retry", Device: "Desktop", ClientID: "retry"}, true)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, nil, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, owner.Username)
	path := "/api/project-plugins/" + project.ID + "/meetings/" + m.ID
	upload := func(body io.Reader) *httptest.ResponseRecorder {
		r := localRequest(http.MethodPost, path+"/chunks?seq=1&offset_ms=0", body)
		r.AddCookie(cookie)
		r.Header.Set("Content-Type", "audio/wav")
		r.Header.Set("X-CSRF-Token", csrf)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	wav := asr.EncodePCM16WAV(make([]int16, 1600), asr.RequiredSampleRate)
	partial := wav[:len(wav)/2]
	for _, err := range []error{os.ErrDeadlineExceeded, io.ErrUnexpectedEOF, context.Canceled} {
		expectMeetingHTTP(t, upload(io.MultiReader(bytes.NewReader(partial), meetingInterruptedBody{err})), http.StatusRequestTimeout)
	}
	// A fully read but invalid file is still rejected. Unknown-length
	// streaming requests are bounded by the same byte limit as sized ones.
	expectMeetingHTTP(t, upload(bytes.NewReader(partial)), http.StatusBadRequest)
	expectMeetingHTTP(t, upload(io.LimitReader(bytes.NewReader(make([]byte, meetingMaxChunkBytes+1)), meetingMaxChunkBytes+1)), http.StatusRequestEntityTooLarge)
	expectMeetingHTTP(t, apiRequest(a, "GET", path+"/audio/1", "", cookie, csrf), http.StatusNotFound)

	// Exercise a real connection: the authorized WAV can finish after the
	// ingress's shorter read deadline without changing that deadline globally.
	const ingressTimeout = 100 * time.Millisecond
	server := httptest.NewUnstartedServer(a)
	server.Config.ReadTimeout = ingressTimeout
	server.Start()
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+path+"/chunks?seq=1&offset_ms=0", reader)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	req.Header.Set("Content-Type", "audio/wav")
	req.Header.Set("X-CSRF-Token", csrf)
	go func() {
		defer writer.Close()
		// Sending a prefix lets net/http begin reading the body before the pause.
		if _, err := writer.Write(partial); err != nil {
			return
		}
		select {
		case <-time.After(3 * ingressTimeout):
			_, _ = writer.Write(wav[len(partial):])
		case <-ctx.Done():
		}
	}()
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("slow retry: %s", resp.Status)
	}
	ack := decodeMeetingHTTP[meetingChunk](t, upload(bytes.NewReader(wav)), http.StatusOK)
	if ack != (meetingChunk{Seq: 1, DurationMs: 100}) {
		t.Fatalf("retry ACK: %+v", ack)
	}
}

func TestProjectMeetingsStaleTailStillAcceptsUploads(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "meeting-stale")
	project := testProject(t, s, owner)
	ctx := t.Context()
	m, _, err := s.createMeeting(ctx, owner.ID, project.ID, meetingCreate{Title: "Stale", Device: "Desktop", ClientID: "stale"}, true)
	if err != nil {
		t.Fatal(err)
	}
	wav := asr.EncodePCM16WAV(make([]int16, 1600), asr.RequiredSampleRate)
	add := func(seq int) {
		t.Helper()
		if err := s.addMeetingChunk(ctx, owner.ID, project.ID, m.ID, meetingChunk{Seq: seq, OffsetMs: 100 * (seq - 1), DurationMs: 100}, wav); err != nil {
			t.Fatal(err)
		}
	}
	add(1)
	add(3)
	if _, err := s.claimMeetingChunk(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("active recording should wait for lookahead: %v", err)
	}
	if _, err := s.db.Exec(`UPDATE project_meetings SET activity_at=? WHERE id=?`, time.Now().Add(-meetingStaleAfter-time.Minute).UnixMilli(), m.ID); err != nil {
		t.Fatal(err)
	}
	job, err := s.claimMeetingChunk(ctx)
	if err != nil || job.Seq != 1 || len(job.NextWAV) != 0 {
		t.Fatalf("stale prefix must process without skipping a missing sequence: seq=%d next=%d err=%v", job.Seq, len(job.NextWAV), err)
	}
	if err := s.applyMeetingChunk(ctx, job, []meetingSegmentInput{{StartMs: 10, EndMs: 95, Text: "Tail"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.claimMeetingChunk(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("stale recording processed past a missing chunk: %v", err)
	}
	add(2)
	got, err := s.getMeeting(ctx, owner.ID, project.ID, m.ID)
	if err != nil || got.Status != meetingRecording || got.Stale || len(got.Segments) != 1 || got.UploadedMs != 300 {
		t.Fatalf("late upload after stale transcription: %+v err=%v", got, err)
	}
	job, err = s.claimMeetingChunk(ctx)
	if err != nil || job.Seq != 2 || len(job.NextWAV) == 0 {
		t.Fatalf("late upload should be claimed next: seq=%d next=%d err=%v", job.Seq, len(job.NextWAV), err)
	}
}

func TestProjectMeetingsDurableOrderedProcessing(t *testing.T) {
	root := t.TempDir()
	s, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	owner := testUser(t, s, "meeting-durable")
	project := testProject(t, s, owner)
	ctx := t.Context()
	meeting, _, err := s.createMeeting(ctx, owner.ID, project.ID, meetingCreate{Title: "Durable", Device: "Desktop", ClientID: "durable"}, true)
	if err != nil {
		t.Fatal(err)
	}
	wav := asr.EncodePCM16WAV(make([]int16, 1600), asr.RequiredSampleRate)
	add := func(seq, offset int) error {
		return s.addMeetingChunk(ctx, owner.ID, project.ID, meeting.ID, meetingChunk{Seq: seq, OffsetMs: offset, DurationMs: 100}, wav)
	}
	if err := add(2, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := s.claimMeetingChunk(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("out-of-order claim: %v", err)
	}
	if err := add(1, 0); err != nil {
		t.Fatal(err)
	}
	if err := add(3, 170); !errors.Is(err, errMeetingChunk) {
		t.Fatalf("overlapping chunk: %v", err)
	}
	// Leave a sequence gap, as after an interrupted upload.
	if err := add(4, 300); err != nil {
		t.Fatal(err)
	}
	first, err := s.claimMeetingChunk(ctx)
	if err != nil || first.Seq != 1 || first.Attempts != 0 || first.PreviousSpeechEndMs != 0 || !bytes.Equal(first.NextWAV, wav) {
		t.Fatalf("first claim: seq=%d attempts=%d previousSpeechEnd=%d next=%d err=%v", first.Seq, first.Attempts, first.PreviousSpeechEndMs, len(first.NextWAV), err)
	}
	if _, err := s.claimMeetingChunk(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("later chunk bypassed a lease: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	s = reopened
	if _, err := s.claimMeetingChunk(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("lease did not survive reopen: %v", err)
	}
	if _, err := s.db.Exec(`UPDATE project_meeting_chunks SET ready_at=0 WHERE meeting_id=? AND seq=1`, meeting.ID); err != nil {
		t.Fatal(err)
	}
	recovered, err := s.claimMeetingChunk(ctx)
	if err != nil || recovered.Attempts != 0 || recovered.Seq != 1 || !bytes.Equal(recovered.WAV, wav) {
		t.Fatalf("recovered: seq=%d attempt=%d err=%v", recovered.Seq, recovered.Attempts, err)
	}
	if err := s.applyMeetingChunk(ctx, first, nil); !errors.Is(err, errMeetingLease) {
		t.Fatalf("lease fencing: %v", err)
	}
	segments := []meetingSegmentInput{{StartMs: 30, EndMs: 150, Text: "cross-boundary"}}
	invalid := append(segments, meetingSegmentInput{StartMs: 50, EndMs: 400, Text: "outside audio"})
	if err := s.applyMeetingChunk(ctx, recovered, invalid); !errors.Is(err, errMeetingInvalidSegments) {
		t.Fatalf("invalid segments accepted: %v", err)
	}
	if err := s.applyMeetingChunk(ctx, recovered, segments); err != nil {
		t.Fatal(err)
	}
	if _, err := s.claimMeetingChunk(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("worker treated gap as next audio before finish: %v", err)
	}
	last := 4
	if _, err := s.finishMeeting(ctx, owner.ID, project.ID, meeting.ID, meetingFinish{LastSeq: &last}); !errors.Is(err, errMeetingFinish) {
		t.Fatalf("ordinary finish accepted gap: %v", err)
	}
	if got, err := s.finishMeeting(ctx, owner.ID, project.ID, meeting.ID, meetingFinish{LastSeq: &last, Interrupted: true}); err != nil || got.Status != meetingProcessing {
		t.Fatalf("interrupted processing: %+v err=%v", got, err)
	}
	second, err := s.claimMeetingChunk(ctx)
	if err != nil || second.Seq != 2 || second.PreviousSpeechEndMs != 150 || len(second.NextWAV) != 0 {
		t.Fatalf("second claim: seq=%d previousSpeechEnd=%d next=%d err=%v", second.Seq, second.PreviousSpeechEndMs, len(second.NextWAV), err)
	}
	if err := s.releaseMeetingChunk(ctx, second, time.Hour, false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.claimMeetingChunk(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("retry delay let later chunk bypass: %v", err)
	}
	if _, err := s.db.Exec(`UPDATE project_meeting_chunks SET ready_at=0 WHERE meeting_id=? AND seq=2`, meeting.ID); err != nil {
		t.Fatal(err)
	}
	second, err = s.claimMeetingChunk(ctx)
	if err != nil || second.Seq != 2 || second.Attempts != 1 {
		t.Fatalf("second retry: seq=%d attempt=%d err=%v", second.Seq, second.Attempts, err)
	}
	if err := s.releaseMeetingChunk(ctx, second, 0, true, true); err != nil {
		t.Fatal(err)
	}
	fourth, err := s.claimMeetingChunk(ctx)
	if err != nil || fourth.Seq != 4 || fourth.PreviousSpeechEndMs != 0 {
		t.Fatalf("gap claim: seq=%d previousSpeechEnd=%d err=%v", fourth.Seq, fourth.PreviousSpeechEndMs, err)
	}
	if err := s.applyMeetingChunk(ctx, fourth, nil); err != nil {
		t.Fatal(err)
	}
	got, err := s.getMeeting(ctx, owner.ID, project.ID, meeting.ID)
	if err != nil || got.Status != meetingInterrupted || got.DurationMs != 400 || got.UploadedMs != 300 || len(got.Chunks) != 3 || len(got.Segments) != 1 || got.Segments[0].EndMs != 150 {
		t.Fatalf("reopened data: %+v err=%v", got, err)
	}
	if audio, err := s.meetingAudio(ctx, owner.ID, project.ID, meeting.ID, 2); err != nil || !bytes.Equal(audio, wav) {
		t.Fatalf("failed transcription lost audio: err=%v", err)
	}
	if _, err := s.db.Exec(`DELETE FROM project_meetings WHERE id=?`, meeting.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"project_meeting_audio", "project_meeting_chunks", "project_meeting_segments"} {
		var n int
		if err := s.db.QueryRow(`SELECT count(*) FROM `+table+` WHERE meeting_id=?`, meeting.ID).Scan(&n); err != nil || n != 0 {
			t.Fatalf("child data persisted in %s: %d err=%v", table, n, err)
		}
	}
}
