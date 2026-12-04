package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo"
	"spool/internal/asr"
)

func TestDesktopMeetingQuitPreservesUpdateAcrossBothWorkers(t *testing.T) {
	screenshotDone := make(chan struct{})
	meetingDone := make(chan struct{})
	r := &desktopMeetingRecorder{closeDone: meetingDone}
	r.closeOnce.Do(func() {}) // 测试中独立控制两个收尾流程何时完成。
	var canceled, quit, relaunch bool
	p := &panel{meetingRecorder: r, screenshotDone: screenshotDone,
		screenshotCancel: func() { canceled = true }, updateRelease: func() {}}
	posted := make(chan func(), 2)
	runOnMain := func(f func()) { posted <- f }
	tryQuit := func() *mygo.QuitEvent {
		e := &mygo.QuitEvent{}
		p.prepareDesktopQuit(e, runOnMain, func() { quit = true }, func() { relaunch = true })
		return e
	}
	if !tryQuit().DefaultPrevented() || !canceled {
		t.Fatal("退出在后台工作完成前未被延后")
	}
	close(screenshotDone)
	if !tryQuit().DefaultPrevented() {
		t.Fatal("截图完成后但录音未完成时允许退出")
	}
	close(meetingDone)
	desktopMeetingReceive(t, posted)()
	if quit || !relaunch || tryQuit().DefaultPrevented() || len(posted) != 0 {
		t.Fatal("两个任务完成后应当只请求一次更新重启")
	}
}

func TestDesktopMeetingLogoutSavesTailWithoutWaitingForServer(t *testing.T) {
	factory := newDesktopMeetingTestFactory()
	config := desktopMeetingTestConfig(factory)
	dir := filepath.Join(t.TempDir(), "spool")
	r := desktopMeetingTestRecorder(t, dir, config)
	entered := make(chan struct{}, 1)
	tr := &desktopMeetingTestTransport{create: func(ctx context.Context, _, _ string) (string, error) {
		entered <- struct{}{}
		<-ctx.Done()
		return "", ctx.Err()
	}}
	scope := desktopMeetingTestScope
	if _, err := r.start(t.Context(), scope, tr, "关机录音"); err != nil {
		t.Fatal(err)
	}
	mic := desktopMeetingReceive(t, factory.opened)
	mic.samples <- make([]int16, config.chunkSamples/2)
	desktopMeetingEventually(t, func() bool { return desktopMeetingTestSnapshot(t, r, scope).ElapsedMS == 50 })
	desktopMeetingReceive(t, entered)
	p := &panel{meetingRecorder: r}
	e := &mygo.QuitEvent{SessionEnding: true}
	p.prepareDesktopQuit(e, nil, nil, nil)
	if e.DefaultPrevented() || !p.systemSessionEnding {
		t.Fatal("系统结束不应被拦截")
	}
	p.finishMeetingShutdown()
	recovered := desktopMeetingTestRecorder(t, dir, config)
	if s := desktopMeetingTestSnapshot(t, recovered, scope); s.Status != "stopping" || s.PendingMS != 50 {
		t.Fatalf("退出后应能恢复本地尾段：%+v", s)
	}
}

type desktopMeetingLoginTransport struct {
	*desktopMeetingTestTransport
	ctx context.Context
}

func (s desktopMeetingLoginTransport) loginContext() context.Context { return s.ctx }

func TestDesktopMeetingCookieChangeInvalidatesCaptureAndRejectsStaleRequests(t *testing.T) {
	factory := newDesktopMeetingTestFactory()
	r := desktopMeetingTestRecorder(t, filepath.Join(t.TempDir(), "spool"), desktopMeetingTestConfig(factory))
	scope := desktopMeetingTestScope
	scope.Server = localDesktopServer
	p := &panel{meetingRecorder: r}
	chat := &desktopServerChat{}
	a, b := [32]byte{1}, [32]byte{2}
	if !p.observeDesktopMeetingCookie(localDesktopServer, chat, nil, &a) {
		t.Fatal("初始 Cookie 未被接纳")
	}
	old := chat.meetingCtx
	chat.meetingLogin.account, chat.meetingLogin.csrf = scope.Account, "old-csrf"
	started, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var releaseOnce atomic.Bool
	unblock := func() {
		if releaseOnce.CompareAndSwap(false, true) {
			close(release)
		}
	}
	defer unblock()
	tr := desktopMeetingLoginTransport{ctx: old, desktopMeetingTestTransport: &desktopMeetingTestTransport{
		create: func(context.Context, string, string) (string, error) {
			close(started)
			<-release
			close(returned)
			return "late-id", nil
		},
	}}
	if _, err := r.start(t.Context(), scope, tr, "原账号录音"); err != nil {
		t.Fatal(err)
	}
	mic := desktopMeetingReceive(t, factory.opened)
	desktopMeetingReceive(t, started)
	if !p.observeDesktopMeetingCookie(localDesktopServer, chat, old, &b) || old.Err() == nil || chat.meetingLogin.account != "" {
		t.Fatal("Cookie 更换必须使旧录音和凭据失效")
	}
	if p.observeDesktopMeetingCookie(localDesktopServer, chat, old, &a) || chat.meetingLogin.token != b {
		t.Fatal("过期请求覆盖了新 Cookie")
	}
	desktopMeetingReceive(t, mic.closed)
	if _, err := r.attach(scope, tr, false); !errors.Is(err, errDesktopMeetingAuthorization) {
		t.Fatalf("旧凭据重新绑定了录音：%v", err)
	}
	if _, err := r.actionForLogin(t.Context(), old, scope, "discard", ""); !errors.Is(err, errDesktopMeetingAuthorization) {
		t.Fatalf("切换前排队的请求仍能控制录音：%v", err)
	}
	unblock()
	desktopMeetingReceive(t, returned)
	if got := desktopMeetingTestSnapshot(t, r, scope); got.ID != "" || got.Status != "stopping" {
		t.Fatalf("旧请求的迟到响应被接收：%+v", got)
	}
}

func TestDesktopMeetingHTTPStatusClassification(t *testing.T) {
	for _, status := range []int{401, 403, 404, 400, 409, 413, 415, 422, 408, 425, 429, 503, 200} {
		err := desktopMeetingHTTPError(status)
		switch status {
		case 200:
			if err != nil {
				t.Fatal(err)
			}
		case 401, 403, 404:
			if !errors.Is(err, errDesktopMeetingAuthorization) {
				t.Fatalf("HTTP %d 应冻结授权：%v", status, err)
			}
		case 408, 425, 429, 503:
			if err == nil || errors.Is(err, errDesktopMeetingRejected) || errors.Is(err, errDesktopMeetingAuthorization) {
				t.Fatalf("HTTP %d 应当可重试：%v", status, err)
			}
		default:
			if !errors.Is(err, errDesktopMeetingRejected) {
				t.Fatalf("HTTP %d 应当拒收：%v", status, err)
			}
		}
	}
}

func TestDesktopMeetingRejectedUploadSurvivesRestartAndCanBeDiscarded(t *testing.T) {
	factory := newDesktopMeetingTestFactory()
	config := desktopMeetingTestConfig(factory)
	dir := filepath.Join(t.TempDir(), "spool")
	r := desktopMeetingTestRecorder(t, dir, config)
	scope := desktopMeetingTestScope
	var attempts atomic.Int32
	tr := &desktopMeetingTestTransport{upload: func(context.Context, string, int, int64, []byte) error {
		attempts.Add(1)
		return desktopMeetingHTTPError(http.StatusConflict)
	}}
	if _, err := r.start(t.Context(), scope, tr, "测试拒收"); err != nil {
		t.Fatal(err)
	}
	mic := desktopMeetingReceive(t, factory.opened)
	mic.samples <- make([]int16, 3*config.chunkSamples/2)
	desktopMeetingEventually(t, func() bool { return desktopMeetingTestSnapshot(t, r, scope).CanDiscard })
	if s := desktopMeetingTestSnapshot(t, r, scope); s.Error != errDesktopMeetingRejected.Error() || s.PendingMS != 150 || !s.CanRetry {
		t.Fatalf("拒收后应保留分片和尾段：%+v", s)
	}
	r.shutdown()
	r = desktopMeetingTestRecorder(t, dir, config)
	if s, err := r.attach(scope, tr, true); err != nil || !s.CanDiscard || !s.CanRetry || s.PendingMS != 150 || !s.NeedsAttach {
		t.Fatalf("自动恢复不应绕过拒收状态：%+v, %v", s, err)
	}
	other := scope
	other.Project = "other-project"
	if _, err := r.action(t.Context(), other, "discard"); err != nil || !desktopMeetingTestSnapshot(t, r, scope).CanDiscard {
		t.Fatal("别的项目不应能丢弃录音")
	}
	if _, err := r.attach(scope, tr, false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.action(t.Context(), scope, "retry"); err != nil {
		t.Fatal(err)
	}
	desktopMeetingEventually(t, func() bool {
		return attempts.Load() == 2 && desktopMeetingTestSnapshot(t, r, scope).CanDiscard
	})
	if s, err := r.action(t.Context(), scope, "discard"); err != nil || s.Status != "" {
		t.Fatalf("已确认丢弃后仍有残留：%+v, %v", s, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 || files[0].Name() != ".lock" {
		t.Fatalf("本地 spool 未清理：%v, %v", files, err)
	}
	if _, err := r.start(t.Context(), scope, &desktopMeetingTestTransport{}, "可再次录音"); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopMeetingMissingLocalChunkRemainsDiscardableAfterRestart(t *testing.T) {
	const id = "00000000-0000-0000-0000-000000000001"
	scope := desktopMeetingTestScope
	dir := filepath.Join(t.TempDir(), "spool")
	config := desktopMeetingTestConfig(newDesktopMeetingTestFactory())
	wav := asr.EncodePCM16WAV(make([]int16, config.chunkSamples), desktopMeetingRate)
	job := desktopMeetingWriteRecoveryFixture(t, dir, id, desktopMeetingManifest{
		Server: desktopMeetingKey(scope.Server), Account: desktopMeetingKey(scope.Account),
		Project: scope.Project, Title: "Lost recording", ID: "lost-meeting", Stopping: true, Sealed: true,
	}, map[string][]byte{"0001.wav": wav})
	r := desktopMeetingTestRecorder(t, dir, config)
	if err := os.Remove(filepath.Join(job, "0001.wav")); err != nil {
		t.Fatal(err)
	}
	tr := &desktopMeetingTestTransport{
		upload: func(context.Context, string, int, int64, []byte) error {
			t.Error("uploaded a missing chunk")
			return nil
		},
		finish: func(context.Context, string, int, bool) error { t.Error("finished a damaged recording"); return nil },
	}
	if _, err := r.attach(scope, tr, true); err != nil {
		t.Fatal(err)
	}
	desktopMeetingEventually(t, func() bool {
		return desktopMeetingTestSnapshot(t, r, scope).Error == "A local meeting audio chunk is missing or damaged"
	})
	r.shutdown()
	r = desktopMeetingTestRecorder(t, dir, config)
	account := desktopMeetingScope{Server: scope.Server, Account: scope.Account}
	state := desktopMeetingTestSnapshot(t, r, account)
	if !state.CanDiscard || state.CanRetry || state.NeedsAttach || state.LocalID != id {
		t.Fatalf("missing chunk after restart: %+v", state)
	}
	if _, err := r.actionForLogin(t.Context(), t.Context(), account, "discard", state.LocalID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(job); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("damaged spool was not removed: %v", err)
	}
}

func TestDesktopMeetingAtomicWriteRecoversStaleTemporaryFile(t *testing.T) {
	root, err := desktopMeetingOpenSpoolRoot(filepath.Join(t.TempDir(), "spool"))
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := desktopMeetingMakeSessionDir(root, "meeting"); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join("meeting", "0001.wav")
	if err := root.Mkdir(name, 0700); err != nil {
		t.Fatal(err)
	}
	if committed, err := desktopMeetingAtomicWrite(root, name, []byte("blocked rename")); err == nil || committed {
		t.Fatalf("不应覆盖分片同名的目录：%v, %v", committed, err)
	}
	if err := root.Remove(name); err != nil {
		t.Fatal(err)
	}
	f, err := desktopMeetingCreateSpoolFile(root, name+".tmp")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	want := []byte("expected PCM")
	if committed, err := desktopMeetingAtomicWrite(root, name, want); err != nil || !committed {
		t.Fatalf("残留的临时文件阻止了重试：%v, %v", committed, err)
	}
	if got, err := desktopMeetingReadFile(root, name, 128); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("恢复后的新数据不正确：%q, %v", got, err)
	}
}

func TestDesktopMeetingFailedStartCannotBeUploadedAfterRecovery(t *testing.T) {
	const id = "00000000-0000-0000-0000-000000000001"
	scope := desktopMeetingTestScope
	dir := filepath.Join(t.TempDir(), "spool")
	desktopMeetingWriteRecoveryFixture(t, dir, id, desktopMeetingManifest{Server: desktopMeetingKey(scope.Server),
		Account: desktopMeetingKey(scope.Account), Project: scope.Project, Title: "启动失败", Stopping: true, FailedStart: true}, nil)
	r := desktopMeetingTestRecorder(t, dir, desktopMeetingDefaults())
	if s, err := r.attach(scope, &desktopMeetingTestTransport{}, false); err != nil || !s.CanDiscard || s.CanRetry || s.NeedsAttach {
		t.Fatalf("启动失败只能丢弃：%+v, %v", s, err)
	}
	if _, err := r.action(t.Context(), scope, "retry"); !errors.Is(err, errDesktopMeetingStorage) {
		t.Fatalf("启动失败的录音不应上传：%v", err)
	}
	if s, err := r.action(t.Context(), scope, "discard"); err != nil || s.Status != "" {
		t.Fatalf("不能清理未完成的启动：%+v, %v", s, err)
	}
}
