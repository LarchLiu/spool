package workspace

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"spool/internal/asr"
	chatmodel "spool/internal/model"
)

func requireVoiceAccepted(t *testing.T, response *httptest.ResponseRecorder) chatmodel.Session {
	t.Helper()
	if response.Code != http.StatusAccepted {
		t.Fatalf("voice response = %d %s", response.Code, response.Body.String())
	}
	var chat chatmodel.Session
	if err := json.Unmarshal(response.Body.Bytes(), &chat); err != nil {
		t.Fatal(err)
	}
	return chat
}

func TestVoiceRetryAfterRestart(t *testing.T) {
	t.Parallel()
	for _, silent := range []bool{false, true} {
		name := "recording"
		if silent {
			name = "silent fallback"
		}
		t.Run(name, func(t *testing.T) {
			runner := &voiceCaptureRunner{}
			stub := &stubTranscriber{res: asr.Result{Text: "audio transcript"}}
			fields := map[string]string{"client_message_id": "same-voice-request"}
			if silent {
				stub.err = asr.ErrEmptyTranscript
				fields["message"] = "companion text"
			}
			store, app, _, _, chat, cookie, csrf := newVoiceTestHarness(t, runner, stub)
			wav := sampleVoiceWAV(1)
			requireVoiceAccepted(t, postMultipartMessage(t, app, chat.ID, cookie, csrf, fields, wav, nil))
			app.turns.Wait()
			if err := app.Close(); err != nil {
				t.Fatal(err)
			}

			// Reopen the same database with no transcriber and no live receipt.
			reopened, err := OpenStore(store.Root())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = reopened.Close() })
			next := NewApp(reopened, runner, "", "")
			t.Cleanup(func() { _ = next.Close() })
			got := requireVoiceAccepted(t, postMultipartMessage(t, next, chat.ID, cookie, csrf, fields, wav, nil))
			next.turns.Wait()
			if got.ID != chat.ID || len(runner.reqs) != 1 || stub.calls != 1 {
				t.Fatalf("retry changed target or repeated work: chat=%s turns=%d transcriptions=%d", got.ID, len(runner.reqs), stub.calls)
			}
		})
	}
}

func TestVoiceRetryWhileQueuedAndAfterDrain(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	runner := &voiceCaptureRunner{block: gate, started: make(chan struct{}, 1)}
	stub := &stubTranscriber{res: asr.Result{Text: "queued voice"}}
	_, app, _, _, chat, cookie, csrf := newVoiceTestHarness(t, runner, stub)
	if err := app.startTurn(chat, "running turn", chatmodel.CodexOptions{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("turn did not start")
	}
	fields := map[string]string{"client_message_id": "same-queued-voice", "delivery": "queue"}
	wav := sampleVoiceWAV(1)
	// Submit the same recording concurrently as if a timed-out client retried.
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { responses <- postMultipartMessage(t, app, chat.ID, cookie, csrf, fields, wav, nil) }()
	}
	first, retry := requireVoiceAccepted(t, <-responses), requireVoiceAccepted(t, <-responses)
	if len(first.Queued) != 1 || len(retry.Queued) != 1 || first.Queued[0].ID != retry.Queued[0].ID || first.Queued[0].Voice == nil || stub.calls != 1 {
		t.Fatalf("expected one queued recording and transcription: %+v %+v, calls=%d", first.Queued, retry.Queued, stub.calls)
	}
	close(gate)
	app.turns.Wait()
	got := requireVoiceAccepted(t, postMultipartMessage(t, app, chat.ID, cookie, csrf, fields, wav, nil))
	app.turns.Wait()
	if len(got.Queued) != 0 || len(runner.reqs) != 2 || stub.calls != 1 {
		t.Fatalf("retry requeued or ran twice: queue=%+v turns=%d transcriptions=%d", got.Queued, len(runner.reqs), stub.calls)
	}
}

func TestVoiceSubmissionDoesNotDispatchSlashCommands(t *testing.T) {
	t.Parallel()
	runner := &voiceCaptureRunner{}
	stub := &stubTranscriber{res: asr.Result{Text: "/goal generated objective"}}
	store, app, _, _, chat, cookie, csrf := newVoiceTestHarness(t, runner, stub)
	wav := sampleVoiceWAV(1)
	for _, tc := range []struct {
		caption, delivery string
	}{
		{"/goal", ""},
		{"", "queue"},
		{" /review", "steer"},
	} {
		response := postMultipartMessage(t, app, chat.ID, cookie, csrf, map[string]string{
			"message": tc.caption, "delivery": tc.delivery, "client_message_id": "reusable-after-rejection",
		}, wav, nil)
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "Send slash commands separately from voice recordings") {
			t.Fatalf("caption=%q delivery=%q: %d %s", tc.caption, tc.delivery, response.Code, response.Body.String())
		}
	}
	if stub.calls != 1 || app.turnRunning(chat.ID) {
		t.Fatalf("unexpected transcriptions or turn: transcriptions=%d", stub.calls)
	}
	var count int
	if err := store.db.QueryRow(`SELECT count(*) FROM voice_messages WHERE session_id=?`, chat.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rejected voice persisted: count=%d err=%v", count, err)
	}
	// A slash command mentioned in the middle of ordinary text stays literal.
	response := postMultipartMessage(t, app, chat.ID, cookie, csrf, map[string]string{
		"message": "The transcription says:", "client_message_id": "reusable-after-rejection",
	}, wav, nil)
	got := requireVoiceAccepted(t, response)
	if !slices.ContainsFunc(got.Transcript.Parts, func(p chatmodel.Part) bool {
		return p.Voice != nil && strings.Contains(p.Text, "\n/goal generated objective")
	}) {
		t.Fatalf("accepted voice did not keep ordinary text: %+v", got.Transcript.Parts)
	}
}
