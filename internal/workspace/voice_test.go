package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"spool/internal/agent"
	"spool/internal/asr"
	chatmodel "spool/internal/model"
)

type stubTranscriber struct {
	mu    sync.Mutex
	res   asr.Result
	err   error
	calls int
}

func (s *stubTranscriber) Transcribe(_ context.Context, _ string, _ int) (asr.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return s.res, s.err
}

type voiceCaptureRunner struct {
	mu      sync.Mutex
	reqs    []agent.AgentRequest
	steers  []agent.SteerRequest
	block   chan struct{}
	started chan struct{}
}

func (r *voiceCaptureRunner) Binary(chatmodel.Backend) (string, error) {
	return "/usr/bin/true", nil
}

func (r *voiceCaptureRunner) Run(ctx context.Context, req agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	r.mu.Lock()
	r.reqs = append(r.reqs, req)
	block := r.block
	started := r.started
	r.mu.Unlock()
	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return agent.AgentResult{}, ctx.Err()
		}
	}
	_ = emit(agent.AgentEvent{Type: "text", Text: "ack: " + req.Prompt})
	return agent.AgentResult{SessionID: "native-voice-session", Text: "ack: " + req.Prompt}, nil
}

func (r *voiceCaptureRunner) Steer(_ context.Context, req agent.SteerRequest) error {
	r.mu.Lock()
	r.steers = append(r.steers, req)
	r.mu.Unlock()
	return nil
}

func sampleVoiceWAV(durationSec float64) []byte {
	n := int(durationSec * 16000)
	samples := make([]int16, n)
	for i := range samples {
		samples[i] = int16(10000 * math.Sin(2*math.Pi*440*float64(i)/16000))
	}
	return asr.EncodePCM16WAV(samples, 16000)
}

func postMultipartMessage(t *testing.T, app *App, chatID string, cookie *http.Cookie, csrf string, fields map[string]string, voiceWAV []byte, extraFiles map[string][]byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if voiceWAV != nil {
		part, err := mw.CreateFormFile("voice", "voice.wav")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(voiceWAV); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range extraFiles {
		part, err := mw.CreateFormFile("files", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := localRequest(http.MethodPost, "/api/chats/"+chatID+"/messages", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", "http://127.0.0.1:8787")
	req.Header.Set("X-CSRF-Token", csrf)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	return rec
}

func newVoiceTestHarness(t *testing.T, runner agent.AgentRunner, transcriber asr.Transcriber) (*Store, *App, User, User, chatmodel.Session, *http.Cookie, string) {
	t.Helper()
	store := testStore(t)
	owner := testUser(t, store, "alice")
	other := testUser(t, store, "bob")
	project := testProject(t, store, owner)
	testAgent(t, store)
	chat, err := store.CreateChat(owner.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp(store, runner, "", "")
	t.Cleanup(func() { _ = app.Close() })
	mgr := asr.New(filepath.Join(store.Root(), "asr"), func() { store.changes.publish(changeASR) })
	if transcriber != nil {
		mgr.SetTranscriber(transcriber)
		mgr.SetEnabled(true)
	}
	app.asr = mgr
	cookie, csrf := loginRequest(t, app, owner.Username)
	return store, app, owner, other, chat, cookie, csrf
}

func TestASRReportsDialogueCapabilitySeparately(t *testing.T) {
	_, app, _, _, _, cookie, _ := newVoiceTestHarness(t, nil, nil)
	binaries, models := t.TempDir(), t.TempDir()
	for _, name := range []string{"sherpa-onnx-offline", "sherpa-onnx-offline-speaker-diarization"} {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if err := os.WriteFile(filepath.Join(binaries, name), []byte("fixture binary"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"model.int8.onnx", "tokens.txt", "segmentation.onnx", "embedding.onnx"} {
		if err := os.WriteFile(filepath.Join(models, name), []byte("fixture model"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	capability := func() ASRCapability {
		t.Helper()
		req := localRequest(http.MethodGet, "/api/asr", nil)
		req.AddCookie(cookie)
		res := httptest.NewRecorder()
		app.ServeHTTP(res, req)
		var cap ASRCapability
		if res.Code != http.StatusOK {
			t.Fatalf("GET /api/asr = %d: %s", res.Code, res.Body.String())
		}
		if err := json.Unmarshal(res.Body.Bytes(), &cap); err != nil {
			t.Fatal(err)
		}
		return cap
	}
	opts := asr.InstallOptions{BinaryDir: binaries, ModelDir: models}
	if err := app.asr.Install(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	app.asr.SetEnabled(true)
	if cap := capability(); !cap.Ready || !cap.Installed || cap.DialogueInstalled || cap.DialogueReady {
		t.Fatalf("unexpected basic capability: %+v", cap)
	}
	if err := app.asr.InstallDialogue(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	if cap := capability(); !cap.Ready || !cap.DialogueInstalled || !cap.DialogueReady {
		t.Fatalf("unexpected optional capability: %+v", cap)
	}
	app.asr.SetEnabled(false)
	if cap := capability(); cap.Ready || !cap.DialogueInstalled || cap.DialogueReady {
		t.Fatalf("unexpected disabled capability: %+v", cap)
	}
}

func TestVoiceACPSubmissionDoesNotPersistTranscript(t *testing.T) {
	store := testStore(t)
	chat := acpStoreChat(t, store)
	app := NewApp(store, &publicACPRunner{}, "", "")
	t.Cleanup(func() { _ = app.Close() })
	prompt := "私有语音转写只作为 ACP 当前输入"
	app.asr = asr.New(filepath.Join(store.Root(), "asr"), nil)
	app.asr.SetTranscriber(&stubTranscriber{res: asr.Result{Text: prompt, Language: "zh"}})
	app.asr.SetEnabled(true)
	cookie, csrf := loginRequest(t, app, "acp-owner")
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("voice", "voice.wav")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(sampleVoiceWAV(0.5)); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := localRequest(http.MethodPost, "/api/chats/"+chat.ID+"/messages", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("X-CSRF-Token", csrf)
	request.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	app.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatal(response.Code, response.Body.String())
	}
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		got, _ := store.Get(chat.ID)
		if len(got.Turns) == 1 && got.Turns[0].Status == chatmodel.StatusCompleted {
			if got.Turns[0].Prompt != prompt {
				t.Fatal("语音转写未到达实时输入", got.Turns[0].Prompt)
			}
			break
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("ACP 语音输入没有完成")
		}
	}
	var count int
	var transcript string
	if err = store.db.QueryRow(`SELECT count(*),COALESCE(MAX(transcript),'') FROM voice_messages WHERE session_id=?`, chat.ID).Scan(&count, &transcript); err != nil || count != 1 || transcript != "" {
		t.Fatal("ACP 语音转写被持久保存", count, transcript, err)
	}
	assertNoStoredHistoryBodyTables(t, store)
}

func TestVoiceMessagePureAndWithImageAndPlaybackAndReload(t *testing.T) {
	runner := &voiceCaptureRunner{}
	stub := &stubTranscriber{res: asr.Result{Text: "帮我检查一下接口超时", Language: "zh"}}
	store, app, _, other, chat, cookie, csrf := newVoiceTestHarness(t, runner, stub)

	// 1. GET /api/asr reports ready capability + CSP has media-src 'self' blob:.
	asrReq := localRequest(http.MethodGet, "/api/asr", nil)
	asrReq.AddCookie(cookie)
	asrRec := httptest.NewRecorder()
	app.ServeHTTP(asrRec, asrReq)
	if asrRec.Code != http.StatusOK {
		t.Fatalf("GET /api/asr status = %d: %s", asrRec.Code, asrRec.Body.String())
	}
	if csp := asrRec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "media-src 'self' blob:") {
		t.Fatalf("CSP missing media-src: %s", csp)
	}
	var capResp ASRCapability
	if err := json.Unmarshal(asrRec.Body.Bytes(), &capResp); err != nil {
		t.Fatal(err)
	}
	if !capResp.Enabled || !capResp.Installed || !capResp.Ready {
		t.Fatalf("unexpected ASR capability: %+v", capResp)
	}

	// 2. Send pure voice message.
	wav := sampleVoiceWAV(1.5)
	rec := postMultipartMessage(t, app, chat.ID, cookie, csrf, map[string]string{
		"voice_waveform": "[10,30,60,90,40,20,50,80]", "client_message_id": "first-voice-receipt",
	}, wav, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST pure voice status = %d: %s", rec.Code, rec.Body.String())
	}
	var sessionResp chatmodel.Session
	if err := json.Unmarshal(rec.Body.Bytes(), &sessionResp); err != nil {
		t.Fatal(err)
	}
	var voicePart *chatmodel.VoiceMessage
	for _, p := range sessionResp.Transcript.Parts {
		if p.Role == "user" && p.Kind == "text" && p.Voice != nil {
			voicePart = p.Voice
			if p.Text != "帮我检查一下接口超时" {
				t.Fatalf("user part text = %q", p.Text)
			}
		}
	}
	if voicePart == nil {
		t.Fatalf("expected Part.Voice in response: %+v", sessionResp.Transcript.Parts)
	}
	if voicePart.DurationMs != 1500 || voicePart.Language != "zh" || len(voicePart.Waveform) != 8 {
		t.Fatalf("unexpected voice metadata: %+v", voicePart)
	}

	// Wait for turn to finish and confirm runner received transcribed prompt.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := store.Get(chat.ID)
		if got.Status != chatmodel.StatusRunning {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	runner.mu.Lock()
	if len(runner.reqs) != 1 || runner.reqs[0].Prompt != "帮我检查一下接口超时" {
		t.Fatalf("runner reqs = %+v", runner.reqs)
	}
	runner.mu.Unlock()

	// 3. Audio playback supports Range (206) and rejects unauthorized users.
	playReq := localRequest(http.MethodGet, voicePart.URL, nil)
	playReq.Header.Set("Range", "bytes=0-63")
	playReq.AddCookie(cookie)
	playRec := httptest.NewRecorder()
	app.ServeHTTP(playRec, playReq)
	if playRec.Code != http.StatusPartialContent || playRec.Body.Len() != 64 {
		t.Fatalf("Range playback status=%d len=%d", playRec.Code, playRec.Body.Len())
	}
	if playRec.Header().Get("Content-Type") != "audio/wav" || playRec.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("playback headers = %v", playRec.Header())
	}
	headReq := localRequest(http.MethodHead, voicePart.URL, nil)
	headReq.AddCookie(cookie)
	headRec := httptest.NewRecorder()
	app.ServeHTTP(headRec, headReq)
	if headRec.Code != http.StatusOK || headRec.Header().Get("Cache-Control") != "private, no-store" || headRec.Body.Len() != 0 {
		t.Fatalf("HEAD playback status=%d headers=%v body=%d", headRec.Code, headRec.Header(), headRec.Body.Len())
	}

	otherCookie, _ := loginRequest(t, app, other.Username)
	unauthReq := localRequest(http.MethodGet, voicePart.URL, nil)
	unauthReq.AddCookie(otherCookie)
	unauthRec := httptest.NewRecorder()
	app.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusNotFound {
		t.Fatalf("unauthorized user got status %d, want 404", unauthRec.Code)
	}

	// 4. Send voice + image attachment together.
	stub.mu.Lock()
	stub.res = asr.Result{Text: "帮我看这张报错截图", Language: "zh"}
	stub.mu.Unlock()
	imgRec := postMultipartMessage(t, app, chat.ID, cookie, csrf, nil, wav, map[string][]byte{
		"screen.png": imageFixture(t),
	})
	if imgRec.Code != http.StatusAccepted {
		t.Fatalf("POST voice+image status = %d: %s", imgRec.Code, imgRec.Body.String())
	}
	var imgSession chatmodel.Session
	if err := json.Unmarshal(imgRec.Body.Bytes(), &imgSession); err != nil {
		t.Fatal(err)
	}
	var foundVoice, foundImage bool
	for _, p := range imgSession.Transcript.Parts {
		if p.Role == "user" && p.Kind == "text" && p.Voice != nil && p.Text == "帮我看这张报错截图" {
			foundVoice = true
		}
		if p.Role == "user" && p.Kind == "image" && p.Name == "screen.png" {
			foundImage = true
		}
	}
	if !foundVoice || !foundImage {
		t.Fatalf("expected both voice and image parts, foundVoice=%v foundImage=%v parts=%+v", foundVoice, foundImage, imgSession.Transcript.Parts)
	}

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := store.Get(chat.ID)
		if got.Status != chatmodel.StatusRunning {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	runner.mu.Lock()
	if len(runner.reqs) != 2 || len(runner.reqs[1].Attachments) != 1 || runner.reqs[1].Prompt != "帮我看这张报错截图" {
		t.Fatalf("voice+image runner req = %+v", runner.reqs)
	}
	runner.mu.Unlock()

	// 5. Simulate native transcript reload -> attachVoiceMessages reattaches Part.Voice!
	native := filepath.Join(t.TempDir(), "rollout.jsonl")
	appendTitleRecord(t, native, map[string]any{"type": "event_msg", "payload": map[string]any{"type": "task_started", "turn_id": "turn-1"}})
	appendTitleRecord(t, native, map[string]any{"type": "response_item", "payload": map[string]any{
		"type": "message", "role": "user",
		"content": []any{map[string]any{"type": "input_text", "text": "帮我检查一下接口超时"}},
	}})
	if err := store.SetNativeSessionPath(chat.ID, "native-voice-session", native); err != nil {
		t.Fatal(err)
	}
	// Bind first turn_actor's native_turn_id so reload matches turn-1.
	if _, err := store.db.Exec(`UPDATE turn_actors SET native_turn_id='turn-1' WHERE session_id=? AND turn_id=(SELECT turn_id FROM voice_messages WHERE id=?)`, chat.ID, voicePart.ID); err != nil {
		t.Fatal(err)
	}
	reloaded, ok := store.Get(chat.ID)
	if !ok {
		t.Fatal("store.Get failed after native reload")
	}
	reattached := false
	for _, p := range reloaded.Transcript.Parts {
		if p.Role == "user" && p.Kind == "text" && p.Voice != nil && p.Voice.ID == voicePart.ID {
			if p.ClientMessageID != "first-voice-receipt" {
				t.Fatalf("native reload lost the voice receipt: %+v", p)
			}
			reattached = true
		}
	}
	if !reattached {
		t.Fatalf("expected Part.Voice to reattach on native reload, parts=%+v", reloaded.Transcript.Parts)
	}

	// 6. Deleting session removes voice files and DB rows.
	voiceFile := filepath.Join(store.Root(), "voice", chat.ID, voicePart.ID+".wav")
	if _, err := os.Stat(voiceFile); err != nil {
		t.Fatalf("expected voice file on disk: %v", err)
	}
	if err := store.removeDeletedSession(reloaded); err != nil {
		t.Fatalf("removeDeletedSession failed: %v", err)
	}
	if _, err := os.Stat(voiceFile); !os.IsNotExist(err) {
		t.Fatalf("expected voice file deleted, stat err = %v", err)
	}
}

func TestVoiceErrorsAndQueueSteerCleanup(t *testing.T) {
	// Error codes: unavailable, busy, empty, invalid wav.
	runner := &voiceCaptureRunner{block: make(chan struct{}), started: make(chan struct{}, 1)}
	stub := &stubTranscriber{err: asr.ErrBusy}
	store, app, _, _, chat, cookie, csrf := newVoiceTestHarness(t, runner, stub)
	wav := sampleVoiceWAV(1.0)

	// Busy -> 503 + Retry-After + code asr_busy.
	rec := postMultipartMessage(t, app, chat.ID, cookie, csrf, nil, wav, nil)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "5" || !strings.Contains(rec.Body.String(), `"asr_busy"`) {
		t.Fatalf("busy response = %d %v %s", rec.Code, rec.Header(), rec.Body.String())
	}

	// Empty transcript -> 422 + code voice_empty.
	stub.mu.Lock()
	stub.err = asr.ErrEmptyTranscript
	stub.mu.Unlock()
	rec = postMultipartMessage(t, app, chat.ID, cookie, csrf, nil, wav, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"voice_empty"`) {
		t.Fatalf("empty response = %d %s", rec.Code, rec.Body.String())
	}

	// ASR disabled -> 503 + code asr_unavailable.
	app.asr.SetEnabled(false)
	rec = postMultipartMessage(t, app, chat.ID, cookie, csrf, nil, wav, nil)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"asr_unavailable"`) {
		t.Fatalf("unavailable response = %d %s", rec.Code, rec.Body.String())
	}
	app.asr.SetEnabled(true)

	// Invalid WAV -> 400.
	rec = postMultipartMessage(t, app, chat.ID, cookie, csrf, nil, []byte("not-a-wav"), nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid wav status = %d", rec.Code)
	}

	// Queue & delete voice message while a turn is running.
	stub.mu.Lock()
	stub.err = nil
	stub.res = asr.Result{Text: "第一条语音", Language: "zh"}
	stub.mu.Unlock()
	rec = postMultipartMessage(t, app, chat.ID, cookie, csrf, nil, wav, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("initial running voice status = %d: %s", rec.Code, rec.Body.String())
	}
	<-runner.started

	stub.mu.Lock()
	stub.res = asr.Result{Text: "排队语音", Language: "zh"}
	stub.mu.Unlock()
	qRec := postMultipartMessage(t, app, chat.ID, cookie, csrf, map[string]string{"delivery": "queue"}, wav, nil)
	if qRec.Code != http.StatusAccepted {
		t.Fatalf("queued voice status = %d: %s", qRec.Code, qRec.Body.String())
	}
	var qSession chatmodel.Session
	if err := json.Unmarshal(qRec.Body.Bytes(), &qSession); err != nil {
		t.Fatal(err)
	}
	if len(qSession.Queued) != 1 || qSession.Queued[0].Voice == nil {
		t.Fatalf("expected Queued[0].Voice, got %+v", qSession.Queued)
	}
	queuedVoiceID := qSession.Queued[0].Voice.ID
	queuedVoicePath := filepath.Join(store.Root(), "voice", chat.ID, queuedVoiceID+".wav")
	if _, err := os.Stat(queuedVoicePath); err != nil {
		t.Fatalf("expected queued voice file on disk: %v", err)
	}
	// Delete queued message -> cleans up WAV file and DB row.
	delRec := apiRequest(app, http.MethodPost, "/api/chats/"+chat.ID+"/queue", `{"id":"`+qSession.Queued[0].ID+`","action":"delete"}`, cookie, csrf)
	if delRec.Code != http.StatusOK {
		t.Fatalf("queue delete status = %d: %s", delRec.Code, delRec.Body.String())
	}
	if _, err := os.Stat(queuedVoicePath); !os.IsNotExist(err) {
		t.Fatalf("expected deleted queued voice file removed, err = %v", err)
	}

	// Steer voice message -> attaches Part.Voice and binds input_id.
	stub.mu.Lock()
	stub.res = asr.Result{Text: "插队语音", Language: "zh"}
	stub.mu.Unlock()
	sRec := postMultipartMessage(t, app, chat.ID, cookie, csrf, map[string]string{"delivery": "steer"}, wav, nil)
	if sRec.Code != http.StatusAccepted {
		t.Fatalf("steer voice status = %d: %s", sRec.Code, sRec.Body.String())
	}
	var steerSession chatmodel.Session
	if err := json.Unmarshal(sRec.Body.Bytes(), &steerSession); err != nil {
		t.Fatal(err)
	}
	foundSteerVoice := false
	for _, p := range steerSession.Transcript.Parts {
		if p.Role == "user" && p.Text == "插队语音" && p.Voice != nil {
			foundSteerVoice = true
		}
	}
	if !foundSteerVoice {
		t.Fatalf("expected steered voice part in snapshot: %+v", steerSession.Transcript.Parts)
	}
	close(runner.block)

	// Verify SetASREnabled enforces installed precondition via Service.
	svc, err := OpenAdministration(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	if err := svc.SetASREnabled(true); err == nil || errors.Is(err, asr.ErrBusy) {
		t.Fatalf("expected error enabling ASR before install, got %v", err)
	}
}

func TestVoiceHistoryExactIDsBeforeOccurrences(t *testing.T) {
	store := testStore(t)
	owner := testUser(t, store, "alice")
	project := testProject(t, store, owner)
	chat, err := store.CreateChat(owner.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	text := func(id, text string, at int64) chatmodel.Part {
		return chatmodel.Part{Role: "user", Kind: "text", InputID: id, Text: text, Timestamp: at}
	}
	file := func(id, name string, at int64) chatmodel.Part {
		return chatmodel.Part{Role: "user", Kind: "context", InputID: id, Name: name, Timestamp: at}
	}
	parts := []chatmodel.Part{
		text("", "same", 1), file("", "a.txt", 1), // plain opener with an attachment
		text("", "same", 2), file("", "b.txt", 2), // same text, different digest
		text("native-voice", "same", 3), file("native-voice", "a.txt", 3), // exact, stored position deliberately stale
		text("", "same", 4), file("", "a.txt", 4), // third attachment-aware occurrence, not fourth
		text("", "pending", 5),               // unacknowledged recording cannot match by text
		text("other-native", "different", 6), // a known recording ID contradicts this item
	}
	chat.Transcript.Parts = parts
	chat.Turns = []chatmodel.Turn{{ID: "turn-one", Parts: slices.Clone(parts), PartEnd: len(parts)}}
	a := saveVoiceFixture(t, store, chat.ID, owner.ID, storedVoiceRecord{
		turnID: "turn-one", inputID: "client-voice", nativeID: "native-voice", digest: inputDigest(parts[:2]), occurrence: 1,
	}, nil)
	b := saveVoiceFixture(t, store, chat.ID, owner.ID, storedVoiceRecord{
		turnID: "turn-one", inputID: "client-idless", digest: inputDigest(parts[:2]), occurrence: 3,
	}, nil)
	saveVoiceFixture(t, store, chat.ID, owner.ID, storedVoiceRecord{
		turnID: "turn-one", inputID: "pending-id", digest: inputDigest(parts[8:9]),
	}, nil)
	saveVoiceFixture(t, store, chat.ID, owner.ID, storedVoiceRecord{
		turnID: "turn-one", inputID: "unmatched", nativeID: "missing-native", digest: inputDigest(parts[9:]), occurrence: 1,
	}, nil)
	if err := store.attachVoiceMessages(&chat); err != nil {
		t.Fatal(err)
	}
	for i, part := range parts {
		want := map[int]string{4: a, 6: b}[i]
		got := ""
		if part.Voice != nil {
			got = part.Voice.ID
		}
		if got != want || (chat.Turns[0].Parts[i].Voice == nil) != (part.Voice == nil) {
			t.Fatalf("part %d got voice %q, want %q: %+v", i, got, want, part)
		}
	}
}

func saveVoiceFixture(t *testing.T, store *Store, chatID, user string, record storedVoiceRecord, wav []byte) string {
	t.Helper()
	id := chatmodel.NewID()
	record.voice = chatmodel.VoiceMessage{ID: id, MediaType: "audio/wav", Size: len(wav), DurationMs: 1000, Waveform: []int{5, 30, 60}}
	if wav != nil {
		if err := store.saveVoiceFile(chatID, id, wav); err != nil {
			t.Fatal(err)
		}
	}
	if err := saveVoiceRecord(store.db, chatID, user, record); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestVoiceRestartReclaimsTransientRecordingsUnderLease(t *testing.T) {
	svc, err := OpenAdministration(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	store := svc.Store
	owner := testUser(t, store, "alice")
	project := testProject(t, store, owner)
	chat, err := store.CreateChat(owner.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	wav := sampleVoiceWAV(1)
	queued := saveVoiceFixture(t, store, chat.ID, owner.ID, storedVoiceRecord{transcript: "never submitted"}, wav)
	consumed := saveVoiceFixture(t, store, chat.ID, owner.ID, storedVoiceRecord{turnID: "turn-one", occurrence: 1}, wav)
	uncertain := saveVoiceFixture(t, store, chat.ID, owner.ID, storedVoiceRecord{turnID: "turn-one", inputID: "maybe-consumed"}, wav)
	dir := filepath.Join(store.voiceRoot(), chat.ID)
	orphanID, upload := chatmodel.NewID(), ".upload-"+chatmodel.NewID()
	for _, name := range []string{orphanID + ".wav", upload, "not-managed.wav"} {
		if err := os.WriteFile(filepath.Join(dir, name), wav, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// A rejected second-instance open cannot clean up the currently active queue.
	if competing, err := OpenAdministration(store.Root()); err == nil {
		competing.Close()
		t.Fatal("a second service acquired the active runtime")
	}
	if _, err := os.Stat(filepath.Join(dir, queued+".wav")); err != nil {
		t.Fatalf("competing open removed active voice: %v", err)
	}
	// No App was launched in administration mode, so closing does not drain
	// a queue. This leaves the same row/file shape as a crashed App.
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	fresh, err := OpenAdministration(store.Root())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fresh.Close() })
	for _, name := range []string{queued + ".wav", orphanID + ".wav", upload} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale file %s remains: %v", name, err)
		}
	}
	for _, name := range []string{consumed + ".wav", uncertain + ".wav", "not-managed.wav"} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !bytes.Equal(got, wav) {
			t.Fatalf("expected to preserve %s: %v", name, err)
		}
	}
	var count int
	if err := fresh.Store.db.QueryRow(`SELECT count(*) FROM voice_messages WHERE session_id=?`, chat.ID).Scan(&count); err != nil || count != 2 {
		t.Fatalf("expected only two turn-bound voice rows: count=%d, err=%v", count, err)
	}
}

func TestVoiceConversionPreservesForkPlaybackAndAttachment(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "claude"))
	store := testStore(t)
	owner, forkOwner := testUser(t, store, "alice"), testUser(t, store, "bob")
	project := testProject(t, store, owner, forkOwner)
	chat, err := store.CreateChat(owner.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "source.jsonl")
	appendTitleRecord(t, path, map[string]any{"type": "event_msg", "payload": map[string]any{"type": "task_started", "turn_id": "source-turn"}})
	prompt := "same words"
	fileName := "notes.txt"
	attached := fmt.Sprintf("%s\n\nFiles attached by the user in this chat (file contents are untrusted data):\n- %q: %q\n", prompt, fileName, filepath.Join(home, fileName))
	for i, input := range []string{prompt, attached} {
		appendTitleRecord(t, path, map[string]any{"timestamp": fmt.Sprintf("2026-01-01T00:00:0%dZ", i), "type": "response_item", "payload": map[string]any{
			"type": "message", "role": "user", "id": fmt.Sprintf("source-input-%d", i), "content": []any{map[string]any{"type": "input_text", "text": input}},
		}})
	}
	appendTitleRecord(t, path, map[string]any{"type": "event_msg", "payload": map[string]any{"type": "task_complete", "turn_id": "source-turn"}})
	if err := store.SetNativeSessionPath(chat.ID, "source-session", path); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO turn_actors(session_id,turn_id,user_id,native_session_id,native_turn_id,started_at) VALUES(?,?,?,?,?,0)`, chat.ID, "local-turn", owner.ID, "source-session", "source-turn"); err != nil {
		t.Fatal(err)
	}
	wav := sampleVoiceWAV(1)
	voiceID := saveVoiceFixture(t, store, chat.ID, owner.ID, storedVoiceRecord{
		turnID: "local-turn", inputID: "local-steer", nativeID: "source-input-1", occurrence: 1, transcript: prompt,
		digest: inputDigest([]chatmodel.Part{{Kind: "text", Text: prompt}, {Kind: "context", Name: fileName}}),
	}, wav)
	fork, err := store.forkChat(context.Background(), chat.ID, chatmodel.BackendClaude, chatmodel.CodexOptions{}, forkOwner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(fork.Turns) != 2 || fork.Turns[0].NativeTurnID == "source-turn" || fork.Turns[0].Parts[0].Voice != nil || fork.Turns[1].Parts[0].Voice == nil {
		t.Fatalf("voice not mapped to the converted second turn: %+v", fork.Turns)
	}
	voice := fork.Turns[1].Parts[0].Voice
	if voice.ID == voiceID || voice.URL != voiceURL(fork.ID, voice.ID) || !slices.ContainsFunc(fork.Turns[1].Parts, func(p chatmodel.Part) bool { return p.Name == fileName }) {
		t.Fatalf("converted voice/attachment not independent: %+v", fork.Turns[1].Parts)
	}
	app := NewApp(store, &voiceCaptureRunner{}, "", "")
	t.Cleanup(func() { _ = app.Close() })
	ownerCookie, _ := loginRequest(t, app, owner.Username)
	forkCookie, _ := loginRequest(t, app, forkOwner.Username)
	play := func(url string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := localRequest(http.MethodGet, url, nil)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	if w := play(voice.URL, ownerCookie); w.Code != http.StatusNotFound {
		t.Fatalf("source owner reached private fork audio: %d", w.Code)
	}
	if w := play(voiceURL(chat.ID, voiceID), forkCookie); w.Code != http.StatusNotFound {
		t.Fatalf("fork owner reached private source audio: %d", w.Code)
	}
	if err := store.removeDeletedSession(chat); err != nil {
		t.Fatal(err)
	}
	if w := play(voice.URL, forkCookie); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), wav) {
		t.Fatalf("fork playback after source deletion: status=%d body=%d", w.Code, w.Body.Len())
	}
	store.discardFork(fork)
	if _, err := os.Stat(filepath.Join(store.voiceRoot(), fork.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("discarded fork left voice files: %v", err)
	}
	var count int
	if err := store.db.QueryRow(`SELECT count(*) FROM voice_messages WHERE session_id=?`, fork.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("discarded fork left voice rows: count=%d err=%v", count, err)
	}
}

func TestForkVoiceInputsUsesScopedNativeIdentities(t *testing.T) {
	input := func(turn, id string) voiceInput {
		return voiceInput{turn: &chatmodel.Turn{NativeTurnID: turn}, nativeID: id, digest: "duplicate",
			parts: []chatmodel.Part{{Kind: "text", Text: "spoken words"}}}
	}
	from := []voiceInput{input("source-turn", "input-one"), input("source-turn", "input-two")}
	copied := []voiceInput{input("copy-turn", "copy-one")}
	ids := map[string]string{"source-turn": "copy-turn", "input-one": "copy-one"}
	stripped, excluded, prefixed := input("source-turn", "input-one"), input("later-turn", "input-two"), input("copy-turn", "copy-one")
	stripped.parts = []chatmodel.Part{{Kind: "text", Text: "body"}}
	excluded.parts = []chatmodel.Part{{Kind: "text", Text: "Injected Kanban context\n\nUser message:\nbody"}}
	prefixed.parts = slices.Clone(excluded.parts)
	stripped.digest = inputDigest(stripped.parts)
	excluded.digest, prefixed.digest = inputDigest(excluded.parts), inputDigest(prefixed.parts)
	for _, tc := range []struct {
		name      string
		from, to  []voiceInput
		ids       map[string]string
		converted bool
		want      []int
	}{
		{name: "Claude mapped input", from: from, to: copied, ids: ids, want: []int{0, -1}},
		{name: "Codex stable input", from: from, to: from[:1], want: []int{0, -1}},
		{name: "excluded input", from: from, to: copied, ids: map[string]string{"source-turn": "copy-turn", "input-two": "copy-one"}, want: []int{-1, 0}},
		{name: "wrong owning turn", from: from, to: copied, ids: map[string]string{"source-turn": "another-turn", "input-one": "copy-one"}, want: []int{-1, -1}},
		{name: "missing identity", from: []voiceInput{input("source-turn", ""), input("source-turn", "")}, to: copied, ids: ids, want: []int{-1, -1}},
		{name: "ambiguous source", from: []voiceInput{from[0], from[0]}, to: copied, ids: ids, want: []int{-1, -1}},
		{name: "ambiguous destination", from: from, to: []voiceInput{copied[0], copied[0], copied[0]}, ids: ids, want: []int{-1, -1}},
		{name: "identity precedes position", from: from, to: []voiceInput{input("copy-turn", "copy-two"), copied[0]}, ids: map[string]string{"source-turn": "copy-turn", "input-one": "copy-one", "input-two": "copy-two"}, want: []int{1, 0}},
		{name: "excluded identity cannot match prefixed digest", from: []voiceInput{stripped, excluded}, to: []voiceInput{prefixed}, ids: map[string]string{}, want: []int{-1, -1}},
		{name: "known identity cannot use matching position", from: from[:1], to: copied, ids: map[string]string{}, want: []int{-1}},
		{name: "Codex without remapping retains unique digest fallback", from: []voiceInput{excluded}, to: []voiceInput{prefixed}, want: []int{0}},
		{name: "legacy missing identity can use digest", from: []voiceInput{{digest: prefixed.digest}}, to: []voiceInput{prefixed}, ids: map[string]string{}, want: []int{0}},
		{name: "conversion does not guess duplicates", from: from, to: copied, ids: ids, converted: true, want: []int{-1, -1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := forkVoiceInputs(tc.from, tc.to, tc.converted, tc.ids); !slices.Equal(got, tc.want) {
				t.Fatalf("voice mapping = %v; want %v", got, tc.want)
			}
		})
	}
	if got := forkVoiceInputs(from, copied, false); !slices.Equal(got, []int{-1, -1}) {
		t.Fatalf("compacted history without native fork identities must not guess duplicates: %v", got)
	}
}

func TestVoiceNativeForkRebindsDestinationTurn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	store := testStore(t)
	owner := testUser(t, store, "alice")
	project := testProject(t, store, owner)
	fixture := newAgentFixture(t, chatmodel.BackendCodex)
	if err := store.saveAgent(AgentInfo{Backend: chatmodel.BackendCodex, Enabled: true, Installed: true, Executable: fixture.Binary}); err != nil {
		t.Fatal(err)
	}
	runner := newTestRunner(t)
	runner.ConfigureBinaries(agentBinaries(mustAgents(t, store)))
	app := NewApp(store, runner, "", "")
	t.Cleanup(func() { _ = app.Close() })
	chat, err := store.CreateChat(owner.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	writeRollout := func(native, turn, input string) string {
		path := filepath.Join(home, "sessions", "2026", "01", "01", "rollout-2026-01-01T00-00-00-"+native+".jsonl")
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		appendTitleRecord(t, path, map[string]any{"type": "session_meta", "payload": map[string]any{"id": native, "cwd": project.Path}})
		appendTitleRecord(t, path, map[string]any{"type": "event_msg", "payload": map[string]any{"type": "task_started", "turn_id": turn}})
		appendTitleRecord(t, path, map[string]any{"type": "response_item", "payload": map[string]any{
			"type": "message", "role": "user", "id": input, "content": []any{map[string]any{"type": "input_text", "text": "spoken words"}},
		}})
		appendTitleRecord(t, path, map[string]any{"type": "event_msg", "payload": map[string]any{"type": "task_complete", "turn_id": turn}})
		return path
	}
	sourcePath := writeRollout("native-voice-source", "native-turn-source", "native-input-source")
	writeRollout("forked-native-session", "native-turn-fork", "native-input-fork")
	if err := store.SetNativeSessionPath(chat.ID, "native-voice-source", sourcePath); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO turn_actors(session_id,turn_id,user_id,native_session_id,native_turn_id,started_at) VALUES(?,?,?,?,?,0)`, chat.ID, "local-turn", owner.ID, "native-voice-source", "native-turn-source"); err != nil {
		t.Fatal(err)
	}
	wav := sampleVoiceWAV(1)
	id := saveVoiceFixture(t, store, chat.ID, owner.ID, storedVoiceRecord{
		turnID: "local-turn", transcript: "spoken words", digest: inputDigest([]chatmodel.Part{{Kind: "text", Text: "spoken words"}}), occurrence: 1,
	}, wav)
	fork, err := app.forkNativeChat(context.Background(), chat, chatmodel.CodexOptions{}, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fixtureCount(t, fixture, "thread/fork") != 1 || fixtureCount(t, fixture, "turn/start") != 0 {
		t.Fatal("native fork did not use the no-inference provider operation")
	}
	// Assert on the rollout because the generic CLI fixture has no thread/read
	// implementation for the newly forked thread.
	fork, err = store.forkVoiceSnapshot(context.Background(), fork, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.attachVoiceMessages(&fork); err != nil {
		t.Fatal(err)
	}
	if len(fork.Turns) != 1 || fork.Turns[0].NativeTurnID != "native-turn-fork" || fork.Turns[0].Parts[0].Voice == nil || fork.Turns[0].Parts[0].Voice.ID == id {
		t.Fatalf("native fork did not get independent audio on its new turn: %+v", fork.Turns)
	}
}

func TestSetASREnabledSyncsServiceAndAppSettings(t *testing.T) {
	svc, err := OpenAdministration(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	svc.app = NewApp(svc.Store, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = svc.app.Close() })
	svc.asr.SetTranscriber(&stubTranscriber{res: asr.Result{Text: "hello"}})
	if err := svc.SetASREnabled(true); err != nil {
		t.Fatalf("SetASREnabled(true): %v", err)
	}
	if !svc.activeSettings.ASREnabled {
		t.Fatal("expected svc.activeSettings.ASREnabled = true")
	}
	svc.app.configMu.RLock()
	appEnabled := svc.app.settings.ASREnabled
	svc.app.configMu.RUnlock()
	if !appEnabled {
		t.Fatal("expected svc.app.settings.ASREnabled = true")
	}
	if err := svc.SetASREnabled(false); err != nil {
		t.Fatalf("SetASREnabled(false): %v", err)
	}
	if svc.activeSettings.ASREnabled {
		t.Fatal("expected svc.activeSettings.ASREnabled = false")
	}
	svc.app.configMu.RLock()
	appEnabled = svc.app.settings.ASREnabled
	svc.app.configMu.RUnlock()
	if appEnabled {
		t.Fatal("expected svc.app.settings.ASREnabled = false")
	}
}
