package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"spool/internal/asr"
)

func meetingAudioFixture(t *testing.T, s *Store, id string, seq int, wav []byte, legacy bool) {
	t.Helper()
	digest := sha256.Sum256(wav)
	if _, err := s.db.Exec(`UPDATE project_meeting_chunks SET digest=? WHERE meeting_id=? AND seq=?`, digest[:], id, seq); err != nil {
		t.Fatal(err)
	}
	if legacy || !externalMeetingAudio {
		if _, err := s.db.Exec(`INSERT INTO project_meeting_audio(meeting_id,seq,wav) VALUES(?,?,?)`, id, seq, wav); err != nil {
			t.Fatal(err)
		}
	} else if err := s.ensureMeetingAudioFile(t.Context(), id, seq, wav, digest[:]); err != nil {
		t.Fatal(err)
	}
}

func requireExternalMeetingAudio(t *testing.T) {
	t.Helper()
	if !externalMeetingAudio {
		t.Skip("host stores WAV in SQLite")
	}
}

func TestMeetingAudioUploadPublishesOnlyAcceptedBytes(t *testing.T) {
	requireExternalMeetingAudio(t)
	s := testStore(t)
	owner := testUser(t, s, "audio-uploader")
	project := testProject(t, s, owner)
	ctx := t.Context()
	m, _, err := s.createMeeting(ctx, owner.ID, project.ID, meetingCreate{Title: "Audio fixture", Device: "Desktop", ClientID: "local"}, true)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(s.Root(), meetingAudioDir)
	if err := os.WriteFile(root, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	chunk := meetingChunk{Seq: 1, OffsetMs: 0, DurationMs: 100}
	wav := asr.EncodePCM16WAV(make([]int16, 1600), asr.RequiredSampleRate)
	add := func(p []byte) error { return s.addMeetingChunk(ctx, owner.ID, project.ID, m.ID, chunk, p) }
	if err := add(wav); err == nil {
		t.Fatal("upload succeeded without audio storage")
	}
	got, err := s.getMeeting(ctx, owner.ID, project.ID, m.ID)
	if err != nil || got.UploadedMs != 0 || len(got.Chunks) != 0 {
		t.Fatalf("failed upload exposed an index or advanced duration: %+v, %v", got, err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	other := bytes.Clone(wav)
	other[len(other)-1] = 1
	// 两个上传竞争同一序号时，后台清理既不能删除获胜文件，也不能让另一个覆盖它。
	result := make([]error, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, data := range [][]byte{wav, other} {
		wg.Go(func() { <-start; result[i] = add(data) })
	}
	wg.Go(func() {
		<-start
		if err := s.sweepMeetingAudio(ctx); err != nil {
			t.Error(err)
		}
	})
	close(start)
	wg.Wait()
	switch {
	case result[0] == nil && errors.Is(result[1], errMeetingChunk):
	case result[1] == nil && errors.Is(result[0], errMeetingChunk):
		wav = other
	default:
		t.Fatalf("unexpected upload results: %v", result)
	}
	if err := add(wav); err != nil {
		t.Fatalf("identical retry: %v", err)
	}
	if got, err := s.meetingAudio(ctx, owner.ID, project.ID, m.ID, 1); err != nil || !bytes.Equal(got, wav) {
		t.Fatalf("accepted bytes not available for playback: %v", err)
	}
	path := filepath.Join(root, m.ID, "1.wav")
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, wav) {
		t.Fatalf("accepted audio not on disk: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("audio file is not private: %v %v", info, err)
		}
	}
	if _, err := s.migrateNextMeetingAudio(ctx, 0); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("new upload created a legacy BLOB: %v", err)
	}
}

func TestMeetingAudioMigratesWithoutASRAndSurvivesRestart(t *testing.T) {
	requireExternalMeetingAudio(t)
	s := testStore(t)
	owner := testUser(t, s, "audio-migration-owner")
	project := testProject(t, s, owner)
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", "Original transcript")
	wav := asr.EncodePCM16WAV(make([]int16, 1600), asr.RequiredSampleRate)
	meetingAudioFixture(t, s, id, 1, wav, true)
	root := filepath.Join(s.Root(), meetingAudioDir)
	if err := os.WriteFile(root, []byte("unusable storage"), 0600); err != nil {
		t.Fatal(err)
	}
	if row, err := s.migrateNextMeetingAudio(t.Context(), 0); row <= 0 || err == nil {
		t.Fatalf("migration unexpectedly succeeded: %d, %v", row, err)
	}
	if got, err := s.meetingAudio(t.Context(), owner.ID, project.ID, id, 1); err != nil || !bytes.Equal(got, wav) {
		t.Fatalf("failed migration damaged legacy playback: %v", err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	// 模拟上次进程在文件重命名后、数据库提交前退出。
	partial := bytes.Clone(wav)
	partial[len(partial)-1] = 1
	digest := sha256.Sum256(partial)
	if err := s.ensureMeetingAudioFile(t.Context(), id, 1, partial, digest[:]); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(filepath.Dir(root))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if got, err := reopened.meetingAudio(t.Context(), owner.ID, project.ID, id, 1); err != nil || !bytes.Equal(got, wav) {
		t.Fatalf("reopening preferred a file without a committed migration: %v", err)
	}
	a := NewApp(reopened, nil, "", "")
	t.Cleanup(func() { _ = a.Close() })
	a.startMeetingWorker()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var legacy int
		if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM project_meeting_audio WHERE meeting_id=?`, id).Scan(&legacy); err != nil {
			t.Fatal(err)
		}
		if legacy == 0 {
			break
		}
		if !time.Now().Before(deadline) {
			t.Fatal("background migration did not complete without ASR")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cookie, csrf := loginRequest(t, a, owner.Username)
	path := "/api/project-plugins/" + project.ID + "/meetings/" + id + "/audio/1"
	response := apiRequest(a, http.MethodGet, path, "", cookie, csrf)
	expectMeetingHTTP(t, response, http.StatusOK)
	if !bytes.Equal(response.Body.Bytes(), wav) {
		t.Fatal("migrated WAV bytes changed")
	}
}

func TestMeetingAudioRetryRepairsWithoutCountingTwice(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "audio-retry")
	project := testProject(t, s, owner)
	id := seedMeetingWorkerChunks(t, s, owner.ID, project.ID, 1)
	ctx := t.Context()
	wav := asr.EncodePCM16WAV(make([]int16, asr.RequiredSampleRate), asr.RequiredSampleRate)
	chunk := meetingChunk{Seq: 1, DurationMs: 1000}
	a := NewApp(s, nil, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, owner.Username)
	url := "/api/project-plugins/" + project.ID + "/meetings/" + id + "/audio/"
	path := filepath.Join(s.Root(), meetingAudioDir, id, "1.wav")
	if externalMeetingAudio {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	} else if _, err := s.db.Exec(`UPDATE project_meeting_audio SET wav=X'00' WHERE meeting_id=? AND seq=1`, id); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		res := apiRequest(a, method, url+"1", "", cookie, csrf)
		expectMeetingHTTP(t, res, http.StatusGone)
		if res.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("a repairable audio error must not be cached")
		}
	}
	expectMeetingHTTP(t, apiRequest(a, http.MethodGet, url+"2", "", cookie, csrf), http.StatusNotFound)
	wrong := bytes.Clone(wav)
	wrong[len(wrong)-1] = 1
	if err := s.addMeetingChunk(ctx, owner.ID, project.ID, id, chunk, wrong); !errors.Is(err, errMeetingChunk) {
		t.Fatalf("conflicting retry: %v", err)
	}
	if err := s.addMeetingChunk(ctx, owner.ID, project.ID, id, chunk, wav); err != nil {
		t.Fatal(err)
	}
	res := apiRequest(a, http.MethodGet, url+"1", "", cookie, csrf)
	expectMeetingHTTP(t, res, http.StatusOK)
	if !bytes.Equal(res.Body.Bytes(), wav) {
		t.Fatal("successful retry did not restore playback")
	}
	detail, err := s.getMeeting(ctx, owner.ID, project.ID, id)
	if err != nil || detail.UploadedMs != 1000 || len(detail.Chunks) != 1 {
		t.Fatalf("repair changed the index or duration: %+v, %v", detail, err)
	}
	version := "2"
	if externalMeetingAudio {
		version = externalMeetingAudioSchema
	}
	var got string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key='schema_version'`).Scan(&got); err != nil || got != version {
		t.Fatalf("database format = %q, want %q: %v", got, version, err)
	}
}

func TestMeetingAudioMigrationSkipsMalformedRowAndReusesDurableWAV(t *testing.T) {
	requireExternalMeetingAudio(t)
	s := testStore(t)
	owner := testUser(t, s, "audio-bad-legacy-row")
	project := testProject(t, s, owner)
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", "Speech")
	wav := asr.EncodePCM16WAV(make([]int16, 1600), asr.RequiredSampleRate)
	digest := sha256.Sum256(wav)
	// SQLite 的弱类型允许历史 seq 无法扫描为 Go int。
	if _, err := s.db.Exec(`INSERT INTO project_meeting_chunks(meeting_id,seq,offset_ms,duration_ms,digest) VALUES(?,'invalid',0,100,?)`, id, digest[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO project_meeting_audio(meeting_id,seq,wav) VALUES(?,'invalid',?)`, id, wav); err != nil {
		t.Fatal(err)
	}
	meetingAudioFixture(t, s, id, 1, wav, true)
	if err := s.ensureMeetingAudioFile(t.Context(), id, 1, wav, digest[:]); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.Root(), meetingAudioDir, id, "1.wav")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.migrateNextMeetingAudio(t.Context(), 0)
	if row <= 0 || !errors.Is(err, errMeetingInvalidAudio) {
		t.Fatalf("bad row did not advance the cursor: row=%d, err=%v", row, err)
	}
	if next, err := s.migrateNextMeetingAudio(t.Context(), row); next <= row || err != nil {
		t.Fatalf("later healthy row was not migrated: row=%d, err=%v", next, err)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("migration replaced an already durable WAV: %v", err)
	}
	var version string
	var remaining int
	if err := s.db.QueryRow(`SELECT value,(SELECT COUNT(*) FROM project_meeting_audio) FROM meta WHERE key='schema_version'`).Scan(&version, &remaining); err != nil || version != externalMeetingAudioSchema || remaining != 1 {
		t.Fatalf("version=%s, remaining BLOBs=%d, err=%v", version, remaining, err)
	}
}

func TestMeetingAudioCanceledIOLeavesDBAvailableAndRetainsWriteLock(t *testing.T) {
	s := testStore(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered, unblock, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- s.mutateMeetingAudio(ctx, func(context.Context) error {
			close(entered)
			<-unblock // 模拟不响应取消的文件系统调用。
			close(finished)
			return nil
		})
	}()
	t.Cleanup(func() {
		close(unblock)
		select {
		case s.meetingAudioWrites <- struct{}{}:
			<-s.meetingAudioWrites // I/O 已退出，锁文件句柄也已关闭。
		case <-time.After(time.Second):
			t.Error("simulated I/O did not exit")
		}
	})
	select {
	case <-entered:
	case err := <-result:
		t.Fatalf("could not enter simulated I/O: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("did not enter simulated I/O")
	}
	check, stopCheck := context.WithTimeout(t.Context(), time.Second)
	defer stopCheck()
	var one int
	if err := s.db.QueryRowContext(check, `SELECT 1`).Scan(&one); err != nil || one != 1 {
		t.Fatalf("audio I/O blocked SQLite: %v", err)
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled audio caller: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled caller kept waiting for filesystem I/O")
	}
	select {
	case <-finished:
		t.Fatal("the storage operation unexpectedly stopped")
	default:
	}
	// 用独立句柄验证另一服务实例也无法提前取得发布锁。
	lock, err := os.OpenFile(s.DatabasePath()+".meeting-audio.lock", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := lockMeetingAudio(lock); err == nil {
		t.Fatal("canceling the caller released the publication lock while I/O was in progress")
	}
}

func TestMeetingAudioCleanupRemovesOnlyUnreferencedOwnedFiles(t *testing.T) {
	requireExternalMeetingAudio(t)
	s := testStore(t)
	owner := testUser(t, s, "audio-cleanup-owner")
	project := testProject(t, s, owner)
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", "Speech")
	wav := asr.EncodePCM16WAV(make([]int16, 1600), asr.RequiredSampleRate)
	meetingAudioFixture(t, s, id, 1, wav, false)
	digest := sha256.Sum256(wav)
	if err := s.ensureMeetingAudioFile(t.Context(), id, 2, wav, digest[:]); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.Root(), meetingAudioDir, id)
	temp := meetingAudioTempPrefix + id
	for _, name := range []string{temp, "local-backup.wav", "002.wav"} {
		if err := os.WriteFile(filepath.Join(dir, name), wav, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.sweepMeetingAudio(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"2.wav", temp} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("orphan %s was not removed: %v", name, err)
		}
	}
	for _, name := range []string{"1.wav", "local-backup.wav", "002.wav"} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !bytes.Equal(got, wav) {
			t.Fatalf("cleanup touched retained file %s: %v", name, err)
		}
	}
}
