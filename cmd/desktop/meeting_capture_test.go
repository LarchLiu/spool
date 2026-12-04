package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"spool/internal/asr"
)

var desktopMeetingTestScope = desktopMeetingScope{Server: "https://test.example/profile-key", Account: "account-key", Project: "project-key"}

type desktopMeetingTestMic struct {
	samples chan []int16
	errs    chan error
	closed  chan struct{}
	tail    []int16
}

func (m *desktopMeetingTestMic) Samples() <-chan []int16 { return m.samples }
func (m *desktopMeetingTestMic) Errors() <-chan error    { return m.errs }
func (m *desktopMeetingTestMic) Close() {
	if len(m.tail) > 0 {
		m.samples <- m.tail
	}
	close(m.samples)
	close(m.errs)
	close(m.closed)
}

type desktopMeetingTestFactory struct{ opened chan *desktopMeetingTestMic }

func newDesktopMeetingTestFactory() desktopMeetingTestFactory {
	return desktopMeetingTestFactory{opened: make(chan *desktopMeetingTestMic, 8)}
}

func (f desktopMeetingTestFactory) open(context.Context) (desktopMeetingMic, error) {
	m := &desktopMeetingTestMic{samples: make(chan []int16, 8), errs: make(chan error, 1), closed: make(chan struct{})}
	f.opened <- m
	return m, nil
}

type desktopMeetingTestTransport struct {
	check  func(context.Context, string) error
	create func(context.Context, string, string) (string, error)
	upload func(context.Context, string, int, int64, []byte) error
	finish func(context.Context, string, int, bool) error
}

func (s *desktopMeetingTestTransport) Check(ctx context.Context) error {
	return s.CheckMeeting(ctx, "")
}
func (s *desktopMeetingTestTransport) CheckMeeting(ctx context.Context, id string) error {
	if s.check != nil {
		return s.check(ctx, id)
	}
	return nil
}
func (s *desktopMeetingTestTransport) Create(ctx context.Context, title, client string) (string, error) {
	if s.create != nil {
		return s.create(ctx, title, client)
	}
	return "recording-id", nil
}
func (s *desktopMeetingTestTransport) Upload(ctx context.Context, id string, seq int, offset int64, wav []byte) error {
	if s.upload != nil {
		return s.upload(ctx, id, seq, offset, wav)
	}
	return nil
}
func (s *desktopMeetingTestTransport) Finish(ctx context.Context, id string, seq int, interrupted bool) error {
	if s.finish != nil {
		return s.finish(ctx, id, seq, interrupted)
	}
	return nil
}

func desktopMeetingTestConfig(f desktopMeetingTestFactory) desktopMeetingConfig {
	c := desktopMeetingDefaults()
	c.openMic = f.open
	c.chunkSamples = desktopMeetingRate / 10
	c.retryMin = 5 * time.Millisecond
	c.retryMax = 20 * time.Millisecond
	c.checkInterval = 25 * time.Millisecond
	return c
}

func desktopMeetingTestRecorder(t *testing.T, dir string, config desktopMeetingConfig) *desktopMeetingRecorder {
	t.Helper()
	r, err := newDesktopMeetingRecorderWithConfig(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.shutdown)
	return r
}

func desktopMeetingEventually(t *testing.T, ok func() bool) {
	t.Helper()
	until := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(until) {
			t.Fatal("meeting recorder condition timed out")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func desktopMeetingReceive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("meeting recorder event timed out")
	}
	var zero T
	return zero
}

func desktopMeetingTestSnapshot(t *testing.T, r *desktopMeetingRecorder, scope desktopMeetingScope) desktopMeetingState {
	t.Helper()
	v, err := r.snapshot(scope)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestDesktopMeetingReportsNativeCaptureErrorAtEOF(t *testing.T) {
	want := errors.New("microphone disconnected")
	// Both channels are ready once the source fails and finishes publishing.
	for range 32 {
		mic := &desktopMeetingTestMic{samples: make(chan []int16), errs: make(chan error, 1), closed: make(chan struct{})}
		mic.errs <- want
		mic.Close()
		if err := (&desktopMeetingRecorder{}).collectPCM(t.Context(), nil, mic); !errors.Is(err, want) {
			t.Fatalf("capture error = %v, want native error %v", err, want)
		}
	}
}

func TestDesktopMeetingTreatsCaptureEOFOnCancellationAsNormalStop(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	mic := &desktopMeetingTestMic{samples: make(chan []int16), errs: make(chan error, 1), closed: make(chan struct{})}
	mic.Close()
	for range 32 {
		if err := (&desktopMeetingRecorder{}).collectPCM(ctx, nil, mic); err != nil {
			t.Fatalf("normal stop was marked interrupted: %v", err)
		}
	}
}

func TestDesktopMeetingStartupCancellationClosesLateMicrophone(t *testing.T) {
	for _, action := range []string{"start", "resume"} {
		t.Run(action, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "meetings")
			factory := newDesktopMeetingTestFactory()
			config := desktopMeetingTestConfig(factory)
			opening := make(chan context.Context, 1)
			returnDevice := make(chan struct{})
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(returnDevice) }) }
			var opened int
			config.openMic = func(ctx context.Context) (desktopMeetingMic, error) {
				opened++
				if action == "start" || opened > 1 {
					opening <- ctx
					<-returnDevice // 原生调用可以在请求取消后才返回句柄。
				}
				return factory.open(ctx)
			}
			r := desktopMeetingTestRecorder(t, dir, config)
			t.Cleanup(release)
			scope := desktopMeetingTestScope
			var creations atomic.Int32
			tr := &desktopMeetingTestTransport{create: func(context.Context, string, string) (string, error) {
				creations.Add(1)
				return "recording-id", nil
			}}
			if action == "resume" {
				if _, err := r.start(t.Context(), scope, tr, "Resume test"); err != nil {
					t.Fatal(err)
				}
				mic := desktopMeetingReceive(t, factory.opened)
				mic.samples <- make([]int16, config.chunkSamples)
				if _, err := r.action(t.Context(), scope, "pause"); err != nil {
					t.Fatal(err)
				}
				desktopMeetingEventually(t, func() bool { return desktopMeetingTestSnapshot(t, r, scope).UploadedMS == 100 })
			}
			request, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				if action == "start" {
					_, err := r.start(request, scope, tr, "Canceled start")
					done <- err
				} else {
					_, err := r.action(request, scope, "resume")
					done <- err
				}
			}()
			deviceCtx := desktopMeetingReceive(t, opening)
			if s := desktopMeetingTestSnapshot(t, r, scope); s.Status != "starting" || len(s.Waveform) != 0 {
				t.Fatalf("opening microphone exposed an active recording: %+v", s)
			}
			cancel()
			desktopMeetingReceive(t, deviceCtx.Done())
			release()
			if err := desktopMeetingReceive(t, done); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled %s = %v", action, err)
			}
			mic := desktopMeetingReceive(t, factory.opened)
			desktopMeetingReceive(t, mic.closed)
			state := desktopMeetingTestSnapshot(t, r, scope)
			if action == "start" {
				if state.Status != "" || creations.Load() != 0 {
					t.Fatalf("canceled start published a meeting: %+v (creates=%d)", state, creations.Load())
				}
				if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].IsDir() {
					t.Fatalf("canceled start left a recording directory: %v, %v", entries, err)
				}
			} else if state.Status != "paused" || state.ID != "recording-id" || state.ElapsedMS != 100 || creations.Load() != 1 {
				t.Fatalf("canceled resume did not preserve the paused meeting: %+v", state)
			}
		})
	}
}

func TestDesktopMeetingKeepsMicrophoneAfterStartupRequestEnds(t *testing.T) {
	factory := newDesktopMeetingTestFactory()
	r := desktopMeetingTestRecorder(t, filepath.Join(t.TempDir(), "meetings"), desktopMeetingTestConfig(factory))
	scope := desktopMeetingTestScope
	request, cancel := context.WithCancel(t.Context())
	defer cancel()
	if s, err := r.start(request, scope, &desktopMeetingTestTransport{}, "Window can close"); err != nil || s.Status != "recording" {
		t.Fatalf("start = %+v, %v", s, err)
	}
	mic := desktopMeetingReceive(t, factory.opened)
	cancel()
	select {
	case mic.samples <- make([]int16, desktopMeetingRate/10):
	default:
		t.Fatal("microphone did not accept samples")
	}
	desktopMeetingEventually(t, func() bool {
		s := desktopMeetingTestSnapshot(t, r, scope)
		return s.Status == "recording" && s.UploadedMS == 100
	})
	if _, err := r.action(t.Context(), scope, "stop"); err != nil {
		t.Fatal(err)
	}
	desktopMeetingReceive(t, mic.closed)
}

func TestDesktopMeetingCaptureChunksPauseResumeAndRetry(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "meetings")
	factory := newDesktopMeetingTestFactory()
	config := desktopMeetingTestConfig(factory)
	config.chunkSamples = desktopMeetingChunkSamples
	r := desktopMeetingTestRecorder(t, dir, config)
	scope := desktopMeetingTestScope
	type attempt struct {
		id         string
		seq        int
		offset, ms int64
		first      int16
	}
	attempts := make(chan attempt, 8)
	finished := make(chan int, 1)
	var tries atomic.Int32
	tr := &desktopMeetingTestTransport{upload: func(_ context.Context, id string, seq int, offset int64, wav []byte) error {
		ms, err := desktopMeetingWAVDuration(wav)
		if err != nil {
			t.Error(err)
			return err
		}
		var staged bool
		err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, readErr error) error {
			if readErr != nil {
				return readErr
			}
			if d.Name() == (desktopMeetingChunk{seq: seq}).filename() {
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				staged = string(data) == string(wav)
			}
			return nil
		})
		if err != nil || !staged {
			t.Errorf("upload was not staged: staged=%v err=%v", staged, err)
		}
		attempts <- attempt{id, seq, offset, ms, int16(binary.LittleEndian.Uint16(wav[44:]))}
		if tries.Add(1) == 1 {
			return errors.New("temporary upload failure")
		}
		return nil
	}, finish: func(_ context.Context, id string, seq int, interrupted bool) error {
		if id != "recording-id" || interrupted {
			t.Errorf("invalid normal finish: id=%s interrupted=%v", id, interrupted)
		}
		finished <- seq
		return nil
	}}
	if s, err := r.start(t.Context(), scope, tr, "Planning"); err != nil || s.Status != "recording" {
		t.Fatalf("start = %+v, %v", s, err)
	}
	m := desktopMeetingReceive(t, factory.opened)
	pcm := make([]int16, config.chunkSamples+desktopMeetingRate/2)
	pcm[0] = -123
	pcm[config.chunkSamples] = 456
	m.samples <- pcm
	for range 2 {
		a := desktopMeetingReceive(t, attempts)
		if a != (attempt{"recording-id", 1, 0, 30000, -123}) {
			t.Fatalf("unexpected first chunk or retry: %+v", a)
		}
	}
	desktopMeetingEventually(t, func() bool { return desktopMeetingTestSnapshot(t, r, scope).ElapsedMS == 30500 })
	if s, err := r.action(t.Context(), scope, "pause"); err != nil || s.Status != "paused" {
		t.Fatalf("pause = %+v, %v", s, err)
	}
	desktopMeetingReceive(t, m.closed)
	if a := desktopMeetingReceive(t, attempts); a != (attempt{"recording-id", 2, 30000, 500, 456}) {
		t.Fatalf("pause tail = %+v", a)
	}
	if s, err := r.action(t.Context(), scope, "resume"); err != nil || s.ID != "recording-id" || s.Status != "recording" {
		t.Fatalf("resume = %+v, %v", s, err)
	}
	resumed := desktopMeetingReceive(t, factory.opened)
	tail := make([]int16, desktopMeetingRate/4)
	tail[0] = 789
	resumed.tail = tail
	if _, err := r.action(t.Context(), scope, "stop"); err != nil {
		t.Fatal(err)
	}
	if a := desktopMeetingReceive(t, attempts); a != (attempt{"recording-id", 3, 30500, 250, 789}) {
		t.Fatalf("stop tail = %+v", a)
	}
	if last := desktopMeetingReceive(t, finished); last != 3 {
		t.Fatalf("finish last_seq = %d", last)
	}
	desktopMeetingEventually(t, func() bool { return desktopMeetingTestSnapshot(t, r, scope).Status == "" })
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != ".lock" {
		t.Fatalf("finished spool not removed: %v, %v", entries, err)
	}
}

func TestDesktopMeetingRecoveryKeepsBindingAndSequence(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "meetings")
	factory := newDesktopMeetingTestFactory()
	config := desktopMeetingTestConfig(factory)
	r := desktopMeetingTestRecorder(t, dir, config)
	scope := desktopMeetingTestScope
	clientIDs := make(chan string, 2)
	tr := &desktopMeetingTestTransport{create: func(_ context.Context, title, clientID string) (string, error) {
		clientIDs <- clientID
		return "recording-id", nil
	}, upload: func(ctx context.Context, id string, seq int, offset int64, wav []byte) error {
		if seq == 1 {
			return nil
		}
		<-ctx.Done()
		return ctx.Err()
	}}
	if _, err := r.start(t.Context(), scope, tr, "Recovery"); err != nil {
		t.Fatal(err)
	}
	m := desktopMeetingReceive(t, factory.opened)
	m.samples <- make([]int16, config.chunkSamples*2+config.chunkSamples/2)
	desktopMeetingEventually(t, func() bool {
		s := desktopMeetingTestSnapshot(t, r, scope)
		return s.ElapsedMS == 250 && s.UploadedMS == 100
	})
	if other, err := newDesktopMeetingRecorderWithConfig(dir, config); err == nil {
		other.shutdown()
		t.Fatal("a second process recorder must not acquire the live spool")
	} else if !strings.Contains(err.Error(), "cannot acquire meeting spool lock") {
		t.Fatalf("unexpected error when taking the live spool lock: %v", err)
	}
	r.shutdown()
	recovered := desktopMeetingTestRecorder(t, dir, config)
	s := desktopMeetingTestSnapshot(t, recovered, desktopMeetingScope{Server: scope.Server, Account: scope.Account})
	if s.Status != "stopping" || !s.NeedsAttach || s.Project != scope.Project || s.PendingMS != 150 {
		t.Fatalf("recovered = %+v", s)
	}
	for _, other := range []desktopMeetingScope{
		{Server: scope.Server + "/different", Account: scope.Account, Project: scope.Project},
		{Server: scope.Server, Account: "different", Project: scope.Project},
		{Server: scope.Server, Account: scope.Account, Project: "different"},
	} {
		if s := desktopMeetingTestSnapshot(t, recovered, other); s.Status != "" {
			t.Fatalf("state leaked to %+v: %+v", other, s)
		}
		if s, err := recovered.attach(other, tr, true); err != nil || s.Status != "" {
			t.Fatalf("wrong attachment = %+v, %v", s, err)
		}
	}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasSuffix(path, ".json") {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.Contains(string(data), scope.Server) || strings.Contains(string(data), scope.Account) {
				t.Error("binding identity was persisted in cleartext")
			}
		}
		if os.PathSeparator == '/' {
			info, err := d.Info()
			if err != nil {
				return err
			}
			if info.Mode().Perm()&0077 != 0 {
				t.Errorf("spool entry not private: %s", path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var uploads [][2]int64
	finished := make(chan bool, 1)
	tr2 := &desktopMeetingTestTransport{create: func(_ context.Context, title, clientID string) (string, error) {
		t.Error("already acknowledged create was replayed")
		return "recording-id", nil
	}, upload: func(_ context.Context, id string, seq int, offset int64, _ []byte) error {
		if id != "recording-id" {
			t.Errorf("wrong meeting ID %q", id)
		}
		mu.Lock()
		uploads = append(uploads, [2]int64{int64(seq), offset})
		mu.Unlock()
		return nil
	}, finish: func(_ context.Context, id string, seq int, interrupted bool) error {
		if id != "recording-id" || seq != 3 {
			t.Errorf("invalid recovered finish %s/%d", id, seq)
		}
		finished <- interrupted
		return nil
	}}
	if _, err := recovered.attach(scope, tr2, true); err != nil {
		t.Fatal(err)
	}
	if !desktopMeetingReceive(t, finished) {
		t.Fatal("shutdown must finish as interrupted after restart")
	}
	mu.Lock()
	if len(uploads) != 2 || uploads[0] != [2]int64{2, 100} || uploads[1] != [2]int64{3, 200} {
		t.Errorf("recovered timeline = %v", uploads)
	}
	mu.Unlock()
	if len(factory.opened) != 0 {
		t.Fatal("recovery reopened the microphone")
	}
	if len(clientIDs) != 1 {
		t.Fatal("wrong-scope attach or recovery repeated create")
	}
}

func TestDesktopMeetingRejectsInvalidSpoolRoot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "meetings")
	if err := os.WriteFile(dir, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if r, err := newDesktopMeetingRecorderWithConfig(dir, desktopMeetingDefaults()); err == nil {
		r.shutdown()
		t.Fatal("an invalid spool root did not fail recorder startup")
	}
}

func TestDesktopMeetingRecoveryIsolatesCorruptSpoolAndKeepsBudget(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "meetings")
	factory := newDesktopMeetingTestFactory()
	config := desktopMeetingTestConfig(factory)
	healthyScope := desktopMeetingTestScope
	badScope, newScope := healthyScope, healthyScope
	badScope.Account = "bad-spool-account"
	newScope.Account = "new-recording-account"
	wav := asr.EncodePCM16WAV(make([]int16, config.chunkSamples), desktopMeetingRate)
	// A recovered recording can itself exceed the new capture budget. It must
	// still drain, but must prevent new capture until its WAVs are acknowledged.
	config.spoolLimit = int64(len(wav))
	healthy := desktopMeetingWriteRecoveryFixture(t, dir, "00000000-0000-0000-0000-000000000001", desktopMeetingManifest{
		Server: desktopMeetingKey(healthyScope.Server), Account: desktopMeetingKey(healthyScope.Account),
		Project: healthyScope.Project, Title: "Legacy stopping", ID: "healthy", Stopping: true,
	}, map[string][]byte{"0001.wav": wav, "0002.wav": wav})
	// A gap after a valid chunk caught the old incremental accounting bug.
	badFiles := map[string][]byte{"0001.wav": wav, "0003.wav": wav, "0003.wav.tmp": []byte("temporary audio")}
	bad := desktopMeetingWriteRecoveryFixture(t, dir, "00000000-0000-0000-0000-000000000002", desktopMeetingManifest{
		Server: desktopMeetingKey(badScope.Server), Account: desktopMeetingKey(badScope.Account),
		Project: badScope.Project, Title: "Corrupt sequence", ID: "bad", Stopping: true,
	}, badFiles)

	var report bytes.Buffer
	r := func() *desktopMeetingRecorder {
		oldOutput := log.Writer()
		log.SetOutput(&report)
		defer log.SetOutput(oldOutput)
		return desktopMeetingTestRecorder(t, dir, config)
	}()
	if output := report.String(); strings.Contains(output, filepath.Base(bad)) {
		t.Fatalf("recoverable missing chunk was not published to the account: %s", output)
	}
	if s := desktopMeetingTestSnapshot(t, r, healthyScope); !s.NeedsAttach || s.PendingMS != 200 {
		t.Fatalf("valid spool was not recovered: %+v", s)
	}
	badState, err := r.attach(badScope, &desktopMeetingTestTransport{}, true)
	if err != nil || !badState.CanDiscard || badState.CanRetry || badState.NeedsAttach {
		t.Fatalf("corrupt spool should be offered for discard only: %+v, %v", badState, err)
	}
	if _, err := r.start(t.Context(), newScope, &desktopMeetingTestTransport{}, "New capture"); !errors.Is(err, errDesktopMeetingLimit) {
		t.Fatalf("start with an over-budget backlog: %v", err)
	}
	finished := make(chan bool, 1)
	tr := &desktopMeetingTestTransport{finish: func(_ context.Context, id string, seq int, interrupted bool) error {
		if id != "healthy" || seq != 2 {
			t.Errorf("healthy finish = %s/%d", id, seq)
		}
		finished <- interrupted
		return nil
	}}
	if _, err := r.attach(healthyScope, tr, true); err != nil {
		t.Fatal(err)
	}
	if !desktopMeetingReceive(t, finished) {
		t.Fatal("legacy Stop intent must not be mistaken for a saved tail")
	}
	desktopMeetingEventually(t, func() bool { return desktopMeetingTestSnapshot(t, r, healthyScope).Status == "" })
	if _, err := os.Stat(healthy); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("finished healthy spool was not removed: %v", err)
	}
	if _, err := r.start(t.Context(), newScope, &desktopMeetingTestTransport{}, "New capture"); !errors.Is(err, errDesktopMeetingLimit) {
		t.Fatalf("remaining damaged audio must count against the budget: %v", err)
	}
	if _, err := os.Stat(filepath.Join(bad, "0003.wav.tmp")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("恢复后仍有未发布的临时分片：%v", err)
	}
	for _, name := range []string{"0001.wav", "0003.wav"} {
		want := badFiles[name]
		if got, err := os.ReadFile(filepath.Join(bad, name)); err != nil || !bytes.Equal(got, want) {
			t.Errorf("retained corrupt spool file %s: bytes=%d, %v", name, len(got), err)
		}
	}
	accountScope := desktopMeetingScope{Server: badScope.Server, Account: badScope.Account}
	if _, err := r.actionForLogin(t.Context(), t.Context(), accountScope, "discard", "old-spool-id"); err == nil {
		t.Fatal("stale confirmation discarded a different recording")
	}
	if _, err := r.actionForLogin(t.Context(), t.Context(), accountScope, "discard", badState.LocalID); err != nil {
		t.Fatalf("account could not discard without project access: %v", err)
	}
	if _, err := os.Stat(bad); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("damaged spool was not removed: %v", err)
	}
	if s, err := r.start(t.Context(), newScope, &desktopMeetingTestTransport{}, "New capture"); err != nil || s.Status != "recording" {
		t.Fatalf("discard did not release the budget: %+v, %v", s, err)
	}
}

func TestDesktopMeetingRecoveryQuarantinesDamagedWAV(t *testing.T) {
	for _, damage := range []string{"malformed", "oversized", "unreadable"} {
		t.Run(damage, func(t *testing.T) {
			if damage == "unreadable" && (runtime.GOOS == "windows" || os.Geteuid() == 0) {
				t.Skip("unreadable file requires unprivileged POSIX permissions")
			}
			dir := filepath.Join(t.TempDir(), "meetings")
			factory := newDesktopMeetingTestFactory()
			config := desktopMeetingTestConfig(factory)
			scope := desktopMeetingTestScope
			wav := asr.EncodePCM16WAV(make([]int16, config.chunkSamples), desktopMeetingRate)
			bad := []byte("broken WAV")
			if damage == "oversized" {
				bad = make([]byte, desktopMeetingChunkBytes+1)
			} else if damage == "unreadable" {
				bad = wav
			}
			// The last chunk is damaged: valid earlier chunks alone would make
			// a contiguous queue and could otherwise be uploaded and finished.
			const spoolID = "00000000-0000-0000-0000-000000000001"
			spool := desktopMeetingWriteRecoveryFixture(t, dir, spoolID, desktopMeetingManifest{
				Server: desktopMeetingKey(scope.Server), Account: desktopMeetingKey(scope.Account), Project: scope.Project,
				Title: "Damaged recording", ID: "remote-id", Stopping: true, Sealed: true, AckSeq: 1, AckMS: 100,
			}, map[string][]byte{"0001.wav": wav, "0002.wav": wav, "0003.wav": bad, "0004.wav.tmp": wav})
			badPath := filepath.Join(spool, "0003.wav")
			if damage == "unreadable" {
				if err := os.Chmod(badPath, 0); err != nil {
					t.Fatal(err)
				}
			}
			config.spoolLimit = int64(len(wav)*2 + len(bad) - 1)
			r := desktopMeetingTestRecorder(t, dir, config)
			accountScope := desktopMeetingScope{Server: scope.Server, Account: scope.Account}
			state := desktopMeetingTestSnapshot(t, r, accountScope)
			if state.Status != "stopping" || state.LocalID != spoolID || state.ID != "remote-id" || state.Project != scope.Project ||
				state.Error == "" || state.CanRetry || state.NeedsAttach || !state.CanDiscard || state.UploadedMS != 100 || state.PendingMS != 100 {
				t.Fatalf("damaged spool should be visible for discard only: %+v", state)
			}
			other := scope
			other.Account = "another-account"
			for _, wrong := range []desktopMeetingScope{other, {Server: scope.Server + "/other", Account: scope.Account}, {Server: scope.Server, Account: scope.Account, Project: "another-project"}} {
				if s := desktopMeetingTestSnapshot(t, r, wrong); s.Status != "" {
					t.Fatalf("damaged spool leaked to another scope: %+v", s)
				}
				if s, err := r.actionForLogin(t.Context(), t.Context(), wrong, "discard", spoolID); err != nil || s.Status != "" {
					t.Fatalf("wrong-scope discard: %+v, %v", s, err)
				}
			}
			tr := &desktopMeetingTestTransport{check: func(context.Context, string) error {
				t.Error("quarantined spool called the transport")
				return errDesktopMeetingAuthorization
			}}
			for _, automatic := range []bool{true, false} {
				if s, err := r.attach(scope, tr, automatic); err != nil || s.LocalID != state.LocalID || s.NeedsAttach || s.CanRetry || !s.CanDiscard {
					t.Fatalf("attach changed quarantined state: %+v, %v", s, err)
				}
			}
			if _, err := r.action(t.Context(), scope, "retry"); !errors.Is(err, errDesktopMeetingStorage) {
				t.Fatalf("retry of damaged spool returned %v", err)
			}
			if raw, err := os.ReadFile(filepath.Join(spool, desktopMeetingManifestName)); err != nil || !bytes.Contains(raw, []byte(`"missing_chunk":true`)) {
				t.Fatalf("quarantine was not persisted: %v", err)
			}
			for _, name := range []string{"0001.wav", "0004.wav.tmp"} {
				if _, err := os.Stat(filepath.Join(spool, name)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("disposable file %s remained: %v", name, err)
				}
			}
			for name, size := range map[string]int{"0002.wav": len(wav), "0003.wav": len(bad)} {
				if info, err := os.Stat(filepath.Join(spool, name)); err != nil || info.Size() != int64(size) {
					t.Fatalf("quarantined file %s did not remain intact: %v", name, err)
				}
			}
			manifest, err := os.Stat(filepath.Join(spool, desktopMeetingManifestName))
			if err != nil {
				t.Fatal(err)
			}
			if want := min(config.spoolLimit, int64(len(wav)+len(bad))+manifest.Size()); r.bytes != want {
				t.Fatalf("charged %d bytes for damaged spool, want %d", r.bytes, want)
			}
			if _, err := r.start(t.Context(), other, &desktopMeetingTestTransport{}, "New capture"); !errors.Is(err, errDesktopMeetingLimit) {
				t.Fatalf("damaged spool did not prevent over-budget capture: %v", err)
			}
			if s, err := r.actionForLogin(t.Context(), t.Context(), accountScope, "discard", state.LocalID); err != nil || s.Status != "" {
				t.Fatalf("verified account could not discard: %+v, %v", s, err)
			}
			if _, err := os.Stat(spool); !errors.Is(err, os.ErrNotExist) || r.bytes != 0 {
				t.Fatalf("discard did not remove spool and release its bytes: %d, %v", r.bytes, err)
			}
			if s, err := r.start(t.Context(), other, &desktopMeetingTestTransport{}, "New capture"); err != nil || s.Status != "recording" {
				t.Fatalf("capture after discard = %+v, %v", s, err)
			}
		})
	}
}

func TestDesktopMeetingRecoveryKeepsQuarantineWhenCleanupFails(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("cleanup fault requires unprivileged POSIX permissions")
	}
	dir := filepath.Join(t.TempDir(), "meetings")
	config := desktopMeetingTestConfig(newDesktopMeetingTestFactory())
	scope := desktopMeetingTestScope
	wav := asr.EncodePCM16WAV(make([]int16, config.chunkSamples), desktopMeetingRate)
	bad := []byte("truncated WAV")
	const spoolID = "00000000-0000-0000-0000-000000000001"
	spool := desktopMeetingWriteRecoveryFixture(t, dir, spoolID, desktopMeetingManifest{
		Server: desktopMeetingKey(scope.Server), Account: desktopMeetingKey(scope.Account), Project: scope.Project,
		Title: "Damaged recording", ID: "remote-id", Stopping: true, Sealed: true, AckSeq: 1, AckMS: 100,
	}, map[string][]byte{"0001.wav": wav, "0002.wav": bad, "0003.wav.tmp": wav})
	if err := os.Chmod(spool, 0500); err != nil {
		t.Fatal(err)
	}
	discarded := filepath.Join(dir, desktopMeetingDiscardPrefix+spoolID)
	t.Cleanup(func() {
		for _, path := range []string{spool, discarded} {
			if err := os.Chmod(path, 0700); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Error(err)
			}
		}
	})
	manifest, err := os.Stat(filepath.Join(spool, desktopMeetingManifestName))
	if err != nil {
		t.Fatal(err)
	}
	wantBytes := int64(len(wav)*2+len(bad)) + manifest.Size()
	r := desktopMeetingTestRecorder(t, dir, config)
	if state := desktopMeetingTestSnapshot(t, r, scope); state.LocalID != spoolID || state.NeedsAttach || state.CanRetry || !state.CanDiscard || state.Error == "" {
		t.Fatalf("failed cleanup hid damaged recording: %+v", state)
	}
	if r.bytes != wantBytes {
		t.Fatalf("accounting omitted retained acknowledged or temporary bytes: got %d, want %d", r.bytes, wantBytes)
	}
	if s, err := r.actionForLogin(t.Context(), t.Context(), scope, "discard", spoolID); !errors.Is(err, errDesktopMeetingStorage) || !s.CanDiscard || r.bytes != wantBytes {
		t.Fatalf("failed discard lost state or accounting: state=%+v, bytes=%d, err=%v", s, r.bytes, err)
	}
	if err := os.Chmod(discarded, 0700); err != nil {
		t.Fatal(err)
	}
	if s, err := r.actionForLogin(t.Context(), t.Context(), scope, "discard", spoolID); err != nil || s.Status != "" || r.bytes != 0 {
		t.Fatalf("discard retry failed: state=%+v, bytes=%d, err=%v", s, r.bytes, err)
	}
}

func TestDesktopMeetingRecoveryRejectsUnsafeWAV(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows spool ACLs and reparse points are covered separately")
	}
	base := t.TempDir()
	dir := filepath.Join(base, "meetings")
	scope := desktopMeetingTestScope
	spool := desktopMeetingWriteRecoveryFixture(t, dir, "00000000-0000-0000-0000-000000000001", desktopMeetingManifest{
		Server: desktopMeetingKey(scope.Server), Account: desktopMeetingKey(scope.Account), Project: scope.Project,
		Title: "Private recording", ID: "remote-id", Stopping: true,
	}, map[string][]byte{"0001.wav": []byte("truncated WAV")})
	target := filepath.Join(base, "outside.wav")
	if err := os.WriteFile(target, []byte("outside data"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(spool, "0002.wav")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	r := desktopMeetingTestRecorder(t, dir, desktopMeetingDefaults())
	if s := desktopMeetingTestSnapshot(t, r, scope); s.Status != "" || r.bytes != 0 {
		t.Fatalf("unsafe spool was published: state=%+v, bytes=%d", s, r.bytes)
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Fatalf("unsafe spool link was not preserved: %q, %v", got, err)
	}
}

func TestDesktopMeetingRecoveryChargesDiscardedSpoolUntilRemoved(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("删除故障模拟需要普通用户的 POSIX 权限")
	}
	dir := filepath.Join(t.TempDir(), "meetings")
	factory := newDesktopMeetingTestFactory()
	config := desktopMeetingTestConfig(factory)
	wav := asr.EncodePCM16WAV(make([]int16, config.chunkSamples), desktopMeetingRate)
	config.spoolLimit = int64(len(wav))
	scope := desktopMeetingTestScope
	discarded := desktopMeetingWriteRecoveryFixture(t, dir, desktopMeetingDiscardPrefix+"00000000-0000-0000-0000-000000000001", desktopMeetingManifest{
		Server: desktopMeetingKey(scope.Server), Account: desktopMeetingKey(scope.Account), Project: scope.Project,
		Title: "已丢弃的录音", ID: "discarded-meeting", Stopping: true, Rejected: true,
	}, map[string][]byte{"0001.wav": wav})
	if err := os.Chmod(discarded, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(discarded, 0700); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Error(err)
		}
	})

	r := desktopMeetingTestRecorder(t, dir, config)
	if _, err := os.Stat(filepath.Join(discarded, "0001.wav")); err != nil {
		t.Fatalf("预期删除失败后分片仍存在，实际错误 = %v", err)
	}
	tr := &desktopMeetingTestTransport{}
	if state, err := r.attach(scope, tr, true); err != nil || state.Status != "" {
		t.Fatalf("已丢弃的录音被重新附加，状态 = %+v，错误 = %v", state, err)
	}
	if _, err := r.start(t.Context(), scope, tr, "暂存空间不足"); !errors.Is(err, errDesktopMeetingLimit) {
		t.Fatalf("残留分片应占用暂存预算，启动错误 = %v", err)
	}
	if len(factory.opened) != 0 {
		t.Fatal("预算不足时打开了麦克风")
	}
	r.shutdown()

	if err := os.Chmod(discarded, 0700); err != nil {
		t.Fatal(err)
	}
	r = desktopMeetingTestRecorder(t, dir, config)
	if _, err := os.Stat(discarded); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("重启未清理已丢弃的录音，检查目录错误 = %v", err)
	}
	if state, err := r.start(t.Context(), scope, tr, "暂存空间已释放"); err != nil || state.Status != "recording" {
		t.Fatalf("清理后应可录音，状态 = %+v，错误 = %v", state, err)
	}
}

func desktopMeetingWriteRecoveryFixture(t *testing.T, root, name string, manifest desktopMeetingManifest, files map[string][]byte) string {
	t.Helper()
	spool, err := desktopMeetingOpenSpoolRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer spool.Close()
	if err := desktopMeetingMakeSessionDir(spool, name); err != nil {
		t.Fatal(err)
	}
	manifest.Version = 1
	if _, err := desktopMeetingWriteManifest(spool, name, manifest); err != nil {
		t.Fatal(err)
	}
	for file, data := range files {
		// 夹具可同时包含已发布分片和 .tmp 文件，直接写入以保留两者。
		if err := os.WriteFile(filepath.Join(root, name, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(root, name)
}

func TestDesktopMeetingRecoveryReplaysLegacyFinishTuple(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "meetings")
	scope := desktopMeetingTestScope
	desktopMeetingWriteRecoveryFixture(t, dir, "00000000-0000-0000-0000-000000000001", desktopMeetingManifest{
		Server: desktopMeetingKey(scope.Server), Account: desktopMeetingKey(scope.Account), Project: scope.Project,
		Title: "Legacy finish", ID: "legacy", AckSeq: 2, AckMS: 200, Stopping: true, FinishIssued: true,
	}, nil)
	r := desktopMeetingTestRecorder(t, dir, desktopMeetingDefaults())
	finished := make(chan struct{}, 1)
	tr := &desktopMeetingTestTransport{finish: func(_ context.Context, id string, seq int, interrupted bool) error {
		if id != "legacy" || seq != 2 || interrupted {
			t.Errorf("legacy finish tuple changed: %s/%d interrupted=%v", id, seq, interrupted)
		}
		finished <- struct{}{}
		return nil
	}}
	if _, err := r.attach(scope, tr, true); err != nil {
		t.Fatal(err)
	}
	desktopMeetingReceive(t, finished)
	desktopMeetingEventually(t, func() bool { return desktopMeetingTestSnapshot(t, r, scope).Status == "" })
}

func TestDesktopMeetingOfflineStopRecoversAsNormal(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "meetings")
	factory := newDesktopMeetingTestFactory()
	config := desktopMeetingTestConfig(factory)
	r := desktopMeetingTestRecorder(t, dir, config)
	scope := desktopMeetingTestScope
	blocked := make(chan struct{}, 1)
	offline := &desktopMeetingTestTransport{upload: func(_ context.Context, _ string, seq int, _ int64, _ []byte) error {
		if seq == 1 {
			return nil
		}
		select {
		case blocked <- struct{}{}:
		default:
		}
		return errors.New("offline")
	}, finish: func(context.Context, string, int, bool) error {
		t.Error("finish sent before the remaining audio was uploaded")
		return errors.New("offline")
	}}
	if _, err := r.start(t.Context(), scope, offline, "Offline stop"); err != nil {
		t.Fatal(err)
	}
	mic := desktopMeetingReceive(t, factory.opened)
	tail := make([]int16, config.chunkSamples/2)
	tail[0] = -100
	mic.tail = tail
	pcm := make([]int16, config.chunkSamples*2)
	pcm[config.chunkSamples] = 123
	mic.samples <- pcm
	desktopMeetingReceive(t, blocked)
	if s, err := r.action(t.Context(), scope, "stop"); err != nil || s.Status != "stopping" || s.UploadedMS != 100 || s.PendingMS != 150 {
		t.Fatalf("offline stop = %+v, %v", s, err)
	}
	r.shutdown()

	recovered := desktopMeetingTestRecorder(t, dir, config)
	if s := desktopMeetingTestSnapshot(t, recovered, scope); !s.NeedsAttach || s.ElapsedMS != 250 || s.PendingMS != 150 {
		t.Fatalf("recovered normal stop = %+v", s)
	}
	type upload struct {
		seq    int
		offset int64
		wav    []byte
	}
	uploads := make(chan upload, 4)
	finished := make(chan bool, 1)
	online := &desktopMeetingTestTransport{create: func(context.Context, string, string) (string, error) {
		t.Error("already acknowledged create was repeated")
		return "recording-id", nil
	}, upload: func(_ context.Context, id string, seq int, offset int64, wav []byte) error {
		if id != "recording-id" {
			t.Errorf("recovered upload id = %q", id)
		}
		uploads <- upload{seq, offset, wav}
		return nil
	}, finish: func(_ context.Context, id string, seq int, interrupted bool) error {
		if id != "recording-id" || seq != 3 {
			t.Errorf("recovered finish = %s/%d", id, seq)
		}
		finished <- interrupted
		return nil
	}}
	if _, err := recovered.attach(scope, online, true); err != nil {
		t.Fatal(err)
	}
	for i, samples := range [][]int16{pcm[config.chunkSamples:], tail} {
		got := desktopMeetingReceive(t, uploads)
		if got.seq != i+2 || got.offset != int64(i+1)*100 || !bytes.Equal(got.wav, asr.EncodePCM16WAV(samples, desktopMeetingRate)) {
			t.Fatalf("recovered chunk %d: seq=%d offset=%d bytes=%d", i, got.seq, got.offset, len(got.wav))
		}
	}
	if desktopMeetingReceive(t, finished) {
		t.Fatal("offline stop recovered as interrupted")
	}
	desktopMeetingEventually(t, func() bool { return desktopMeetingTestSnapshot(t, recovered, scope).Status == "" })
	if len(uploads) != 0 || len(factory.opened) != 0 {
		t.Fatal("recovery repeated an upload or reopened the microphone")
	}
}

func TestDesktopMeetingAuthorizationPreflightAndPausedRevocation(t *testing.T) {
	rDir := filepath.Join(t.TempDir(), "meetings")
	factory := newDesktopMeetingTestFactory()
	r := desktopMeetingTestRecorder(t, rDir, desktopMeetingTestConfig(factory))
	scope := desktopMeetingTestScope
	denied := &desktopMeetingTestTransport{check: func(context.Context, string) error { return errDesktopMeetingAuthorization }}
	if s, err := r.start(t.Context(), scope, denied, "Denied"); !errors.Is(err, errDesktopMeetingAuthorization) || s.Status != "" {
		t.Fatalf("unauthorized start = %+v, %v", s, err)
	}
	if len(factory.opened) != 0 {
		t.Fatal("preflight denial still captured microphone")
	}
	var checks atomic.Int32
	var revoke atomic.Bool
	tr := &desktopMeetingTestTransport{check: func(_ context.Context, id string) error {
		if id != "" {
			checks.Add(1)
			if revoke.Load() {
				return errDesktopMeetingAuthorization
			}
		}
		return nil
	}}
	if _, err := r.start(t.Context(), scope, tr, "Authorized"); err != nil {
		t.Fatal(err)
	}
	m := desktopMeetingReceive(t, factory.opened)
	if _, err := r.action(t.Context(), scope, "pause"); err != nil {
		t.Fatal(err)
	}
	desktopMeetingReceive(t, m.closed)
	revoke.Store(true)
	desktopMeetingEventually(t, func() bool { return desktopMeetingTestSnapshot(t, r, scope).Frozen })
	if s := desktopMeetingTestSnapshot(t, r, scope); s.Status != "stopping" || !s.NeedsAttach || s.Error == "" {
		t.Fatalf("revoked = %+v", s)
	}
	n := checks.Load()
	time.Sleep(75 * time.Millisecond)
	if checks.Load() != n {
		t.Fatal("revoked credentials were repeatedly checked")
	}
	finished := make(chan bool, 1)
	restored := &desktopMeetingTestTransport{finish: func(_ context.Context, _ string, last int, interrupted bool) error {
		if last != 0 {
			t.Errorf("empty recording last_seq = %d", last)
		}
		finished <- interrupted
		return nil
	}}
	if s, err := r.attach(scope, restored, true); err != nil || !s.Frozen || !s.NeedsAttach {
		t.Fatalf("status polling reattached a frozen recording: %+v, %v", s, err)
	}
	if _, err := r.attach(scope, restored, false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
		t.Fatal("frozen spool sent before explicit retry")
	default:
	}
	if _, err := r.action(t.Context(), scope, "retry"); err != nil {
		t.Fatal(err)
	}
	if !desktopMeetingReceive(t, finished) {
		t.Fatal("revoked recording was not interrupted")
	}
}

func TestDesktopMeetingReplaysCreateWithSameClientID(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "meetings")
	factory := newDesktopMeetingTestFactory()
	config := desktopMeetingTestConfig(factory)
	r := desktopMeetingTestRecorder(t, dir, config)
	scope := desktopMeetingTestScope
	created := make(chan string, 1)
	tr := &desktopMeetingTestTransport{create: func(ctx context.Context, _, clientID string) (string, error) {
		created <- clientID
		<-ctx.Done()
		return "", ctx.Err()
	}}
	if _, err := r.start(t.Context(), scope, tr, "Create replay"); err != nil {
		t.Fatal(err)
	}
	clientID := desktopMeetingReceive(t, created)
	mic := desktopMeetingReceive(t, factory.opened)
	mic.samples <- make([]int16, config.chunkSamples)
	desktopMeetingEventually(t, func() bool { return desktopMeetingTestSnapshot(t, r, scope).ElapsedMS == 100 })
	r.shutdown()
	recovered := desktopMeetingTestRecorder(t, dir, config)
	tr2 := &desktopMeetingTestTransport{create: func(_ context.Context, title, clientID string) (string, error) {
		if title != "Create replay" {
			t.Errorf("create replay title = %q", title)
		}
		created <- clientID
		return "recording-id", nil
	}}
	if _, err := recovered.attach(scope, tr2, true); err != nil {
		t.Fatal(err)
	}
	if replayed := desktopMeetingReceive(t, created); replayed != clientID {
		t.Fatalf("create replay client ID = %q, want %q", replayed, clientID)
	}
	desktopMeetingEventually(t, func() bool { return desktopMeetingTestSnapshot(t, recovered, scope).Status == "" })
}

func TestDesktopMeetingReplaysFinishAfterLosingAcknowledgement(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "meetings")
	factory := newDesktopMeetingTestFactory()
	config := desktopMeetingTestConfig(factory)
	r := desktopMeetingTestRecorder(t, dir, config)
	scope := desktopMeetingTestScope
	finish := make(chan bool, 1)
	tr := &desktopMeetingTestTransport{finish: func(ctx context.Context, _ string, seq int, interrupted bool) error {
		if seq != 0 {
			t.Errorf("empty finish sequence = %d", seq)
		}
		finish <- interrupted
		<-ctx.Done()
		return ctx.Err()
	}}
	if _, err := r.start(t.Context(), scope, tr, "Finish replay"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.action(t.Context(), scope, "stop"); err != nil {
		t.Fatal(err)
	}
	if desktopMeetingReceive(t, finish) {
		t.Fatal("an explicit stop was sent as interrupted")
	}
	r.shutdown()
	recovered := desktopMeetingTestRecorder(t, dir, config)
	tr2 := &desktopMeetingTestTransport{finish: func(_ context.Context, _ string, seq int, interrupted bool) error {
		if seq != 0 {
			t.Errorf("recovered empty finish sequence = %d", seq)
		}
		finish <- interrupted
		return nil
	}}
	if _, err := recovered.attach(scope, tr2, true); err != nil {
		t.Fatal(err)
	}
	if desktopMeetingReceive(t, finish) {
		t.Fatal("recovery changed a previously issued Finish and broke idempotency")
	}
	desktopMeetingEventually(t, func() bool { return desktopMeetingTestSnapshot(t, recovered, scope).Status == "" })
}

func TestDesktopMeetingDetachServerCancelsOnlyMatchingScope(t *testing.T) {
	factory := newDesktopMeetingTestFactory()
	r := desktopMeetingTestRecorder(t, filepath.Join(t.TempDir(), "meetings"), desktopMeetingTestConfig(factory))
	scope := desktopMeetingTestScope
	other := scope
	other.Server += "/other"
	started, canceled := make(chan struct{}), make(chan struct{})
	tr := &desktopMeetingTestTransport{upload: func(ctx context.Context, _ string, _ int, _ int64, _ []byte) error {
		close(started)
		<-ctx.Done()
		close(canceled)
		return ctx.Err()
	}}
	if _, err := r.start(t.Context(), scope, tr, "First"); err != nil {
		t.Fatal(err)
	}
	first := desktopMeetingReceive(t, factory.opened)
	first.samples <- make([]int16, desktopMeetingRate/20)
	if _, err := r.action(t.Context(), scope, "pause"); err != nil {
		t.Fatal(err)
	}
	desktopMeetingReceive(t, started)
	if _, err := r.start(t.Context(), other, &desktopMeetingTestTransport{}, "Other"); err != nil {
		t.Fatal(err)
	}
	second := desktopMeetingReceive(t, factory.opened)
	r.detachServer(scope.Server)
	desktopMeetingReceive(t, canceled)
	if s := desktopMeetingTestSnapshot(t, r, scope); s.Status != "stopping" || !s.NeedsAttach || s.PendingMS != 50 {
		t.Fatalf("detached spool = %+v", s)
	}
	if s := desktopMeetingTestSnapshot(t, r, other); s.Status != "recording" || s.NeedsAttach {
		t.Fatalf("detaching one server affected a different recorder: %+v", s)
	}
	select {
	case <-second.closed:
		t.Fatal("detaching one server stopped another server's microphone")
	default:
	}
}

func TestDesktopMeetingStopsAtStorageLimit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "meetings")
	factory := newDesktopMeetingTestFactory()
	config := desktopMeetingTestConfig(factory)
	config.spoolLimit = int64(44 + 2*config.chunkSamples)
	r := desktopMeetingTestRecorder(t, dir, config)
	scope := desktopMeetingTestScope
	tr := &desktopMeetingTestTransport{upload: func(context.Context, string, int, int64, []byte) error { return errors.New("offline") }}
	if _, err := r.start(t.Context(), scope, tr, "Offline"); err != nil {
		t.Fatal(err)
	}
	m := desktopMeetingReceive(t, factory.opened)
	m.samples <- make([]int16, 2*config.chunkSamples)
	desktopMeetingReceive(t, m.closed)
	desktopMeetingEventually(t, func() bool { return desktopMeetingTestSnapshot(t, r, scope).Status == "stopping" })
	s := desktopMeetingTestSnapshot(t, r, scope)
	if s.PendingMS != 100 || s.Error != errDesktopMeetingLimit.Error() {
		t.Fatalf("storage limit state = %+v", s)
	}
}
