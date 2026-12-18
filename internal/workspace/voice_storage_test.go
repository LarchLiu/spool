package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spool/internal/asr"
	chatmodel "spool/internal/model"
)

func TestVoiceStorageCleanupFailureKeepsTextChatAndRecovers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "claude"))
	root := filepath.Join(home, "spool")
	setup, err := OpenAdministration(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = setup.Close() })
	store := setup.Store
	settings := DefaultSettings()
	settings.WebEnabled = false
	settings.ASREnabled = true
	if err := store.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	owner := testUser(t, store, "alice")
	project := testProject(t, store, owner)
	fixture := newAgentFixture(t, chatmodel.BackendCodex)
	if err := store.saveAgent(AgentInfo{Backend: chatmodel.BackendCodex, Enabled: true, Installed: true, Executable: fixture.Binary, Catalog: fixtureCatalog()}); err != nil {
		t.Fatal(err)
	}
	chat, err := store.CreateChat(owner.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	wav := sampleVoiceWAV(1)
	queued := saveVoiceFixture(t, store, chat.ID, owner.ID, storedVoiceRecord{}, wav)
	bound := saveVoiceFixture(t, store, chat.ID, owner.ID, storedVoiceRecord{turnID: "bound-turn", inputID: "unacknowledged"}, wav)
	if _, err := store.db.Exec(`INSERT INTO voice_submission_receipts(source_chat_id,user_id,client_message_id,target_chat_id,voice_id,turn_id) VALUES
		(?,?, 'queued-voice', ?, ?, ''), (?,?,'queued-text',?,NULL,''), (?,?,'submitted-text',?,NULL,'bound-turn')`,
		chat.ID, owner.ID, chat.ID, queued, chat.ID, owner.ID, chat.ID, chat.ID, owner.ID, chat.ID); err != nil {
		t.Fatal(err)
	}
	if err := setup.Close(); err != nil {
		t.Fatal(err)
	}

	// A symlink was rejected by the old startup sweep. It must still be
	// rejected for playback and cleanup, without rejecting the service itself.
	voiceDir := store.voiceRoot()
	moved := filepath.Join(home, "moved-voice")
	if err := os.Rename(voiceDir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, voiceDir); err != nil {
		t.Fatal(err)
	}
	service, err := OpenAdministration(root)
	if err != nil {
		t.Fatalf("voice filesystem failure prevented startup: %v", err)
	}
	t.Cleanup(func() { _ = service.Close() })
	transcriber := &stubTranscriber{res: asr.Result{Text: "voice transcript"}}
	service.asr.SetTranscriber(transcriber)
	if err := service.Start(); err != nil {
		t.Fatal(err)
	}
	if status := service.Status(); !status.Running || status.Error != "" || !status.ASR.StorageUnavailable || status.ASR.Error == "" {
		t.Fatalf("expected voice-scoped warning on a running service: %+v", status)
	}
	if saved, err := service.Store.Settings(); err != nil || !saved.ASREnabled {
		t.Fatalf("voice storage warning changed the saved setting: %+v (%v)", saved, err)
	}
	cookie, csrf := loginRequest(t, service.app, owner.Username)
	get := func(path string) *httptest.ResponseRecorder {
		r := localRequest(http.MethodGet, path, nil)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		service.app.ServeHTTP(w, r)
		return w
	}
	getCapability := func() ASRCapability {
		t.Helper()
		w := get("/api/asr")
		var capability ASRCapability
		if err := json.Unmarshal(w.Body.Bytes(), &capability); w.Code != http.StatusOK || err != nil {
			t.Fatalf("ASR capability: status=%d body=%s err=%v", w.Code, w.Body, err)
		}
		return capability
	}
	if cap := getCapability(); !cap.Enabled || !cap.Installed || cap.Ready {
		t.Fatalf("expected configured and installed ASR to be unavailable: %+v", cap)
	}
	if w := postMultipartMessage(t, service.app, chat.ID, cookie, csrf, nil, wav, nil); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"asr_unavailable"`) {
		t.Fatalf("voice upload while degraded: %d %s", w.Code, w.Body)
	}
	transcriber.mu.Lock()
	calls := transcriber.calls
	transcriber.mu.Unlock()
	if calls != 0 {
		t.Fatalf("transcription ran while recording storage was unavailable: calls=%d", calls)
	}
	if w := apiRequest(service.app, http.MethodPost, "/api/chats/"+chat.ID+"/messages", `{"message":"text still works"}`, cookie, csrf); w.Code != http.StatusAccepted {
		t.Fatalf("text message while voice storage was degraded: %d %s", w.Code, w.Body)
	}
	if got := waitChat(t, service.Store, chat.ID); got.Status != chatmodel.StatusCompleted {
		t.Fatalf("text turn while voice storage was degraded: %s", got.Status)
	}
	if w := get(voiceURL(chat.ID, bound)); w.Code != http.StatusNotFound {
		t.Fatalf("playback followed the voice directory symlink: %d", w.Code)
	}
	var queuedRows, boundRows, receipts int
	if err := service.Store.db.QueryRow(`SELECT
		(SELECT count(*) FROM voice_messages WHERE id=?),
		(SELECT count(*) FROM voice_messages WHERE id=?),
		(SELECT count(*) FROM voice_submission_receipts WHERE client_message_id IN ('queued-voice','queued-text'))`, queued, bound).
		Scan(&queuedRows, &boundRows, &receipts); err != nil || queuedRows != 0 || boundRows != 1 || receipts != 0 {
		t.Fatalf("database cleanup did not isolate stale voice: queued=%d bound=%d stale receipts=%d err=%v", queuedRows, boundRows, receipts, err)
	}
	if err := service.Store.db.QueryRow(`SELECT count(*) FROM voice_submission_receipts WHERE client_message_id='submitted-text'`).Scan(&receipts); err != nil || receipts != 1 {
		t.Fatalf("submitted text fallback receipt was lost: count=%d err=%v", receipts, err)
	}
	if err := service.Restart(); err != nil {
		t.Fatalf("voice filesystem failure prevented restart: %v", err)
	}
	if _, err := os.Stat(filepath.Join(moved, chat.ID, queued+".wav")); err != nil {
		t.Fatalf("cleanup followed the voice directory symlink: %v", err)
	}

	if err := os.Remove(voiceDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(moved, voiceDir); err != nil {
		t.Fatal(err)
	}
	if err := service.Restart(); err != nil {
		t.Fatal(err)
	}
	if cap := getCapability(); !cap.Enabled || !cap.Installed || !cap.Ready {
		t.Fatalf("voice capability did not recover on restart: %+v", cap)
	}
	if status := service.ASRStatus(); status.Error != "" {
		t.Fatalf("voice storage warning did not clear: %s", status.Error)
	}
	if w := get(voiceURL(chat.ID, bound)); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), wav) {
		t.Fatalf("bound recording was not preserved: status=%d bytes=%d", w.Code, w.Body.Len())
	}
	if _, err := os.Stat(filepath.Join(voiceDir, chat.ID, queued+".wav")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan was not reclaimed once storage recovered: %v", err)
	}
}

func TestVoiceStorageCleanupRejectsInvalidLeaseAndDatabaseFailure(t *testing.T) {
	t.Parallel()
	service, err := OpenAdministration(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	store := service.Store
	owner := testUser(t, store, "alice")
	project := testProject(t, store, owner)
	chat, err := store.CreateChat(owner.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	queued := saveVoiceFixture(t, store, chat.ID, owner.ID, storedVoiceRecord{}, sampleVoiceWAV(1))
	queuedFile := filepath.Join(store.voiceRoot(), chat.ID, queued+".wav")
	if filesErr, dbErr := store.reclaimQueuedVoice("wrong-owner"); filesErr != nil || !errors.Is(dbErr, errVoiceReclaimLeaseLost) {
		t.Fatalf("wrong lease did not fail closed: file err=%v db err=%v", filesErr, dbErr)
	}
	if _, err := os.Stat(queuedFile); err != nil {
		t.Fatalf("sweep modified the file without its lease: %v", err)
	}
	if _, err := store.db.Exec(`CREATE TRIGGER reject_voice_reclaim BEFORE DELETE ON voice_messages
		BEGIN SELECT RAISE(ABORT, 'test voice database failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	if fresh, err := OpenAdministration(store.Root()); err == nil || !strings.Contains(err.Error(), "test voice database failure") {
		if fresh != nil {
			_ = fresh.Close()
		}
		t.Fatalf("database failure should prevent startup: %v", err)
	}
	if _, err := os.Stat(queuedFile); err != nil {
		t.Fatalf("failed database recovery modified the file: %v", err)
	}
	inspect, err := OpenStore(store.Root())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inspect.Close() })
	var remaining, active int
	if err := inspect.db.QueryRow(`SELECT
		(SELECT count(*) FROM voice_messages WHERE id=?),
		(SELECT count(*) FROM runtime_lease WHERE expires_at>=?)`, queued, time.Now().UnixMilli()).Scan(&remaining, &active); err != nil || remaining != 1 || active != 0 {
		t.Fatalf("failed startup removed queued metadata or retained its lease: count=%d active=%d err=%v", remaining, active, err)
	}
}
