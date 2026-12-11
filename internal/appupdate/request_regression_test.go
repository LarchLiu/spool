package appupdate

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func requestedController(t *testing.T, install func(context.Context, func(int64, int64)) error, restart func(func() (func(), error))) *Controller {
	t.Helper()
	c := New(Options{
		Enabled: true,
		Preferences: func() (Preferences, error) {
			return Preferences{AutomaticChecks: true, CheckInterval: time.Hour}, nil
		},
		Check: func(context.Context) (*Release, error) {
			return &Release{Version: "2.0.0", Install: install}, nil
		},
		Acquire:          func() (func(), error) { return func() {}, nil },
		RequestedRestart: restart,
	})
	t.Cleanup(c.Close)
	c.Check()
	// 保留正常请求校验，使用屏障逐次推进调度器，避免依赖计时竞争。
	c.mu.Lock()
	c.started = true
	c.mu.Unlock()
	return c
}

func releaseUpdateBarrier(t *testing.T, barrier chan struct{}) func() {
	t.Helper()
	var once sync.Once
	release := func() { once.Do(func() { close(barrier) }) }
	t.Cleanup(release)
	return release
}

func awaitRestart(t *testing.T, callbacks <-chan func() (func(), error)) func() (func(), error) {
	t.Helper()
	select {
	case prepare := <-callbacks:
		return prepare
	case <-time.After(3 * time.Second):
		t.Fatal("requested restart callback was not scheduled")
		return nil
	}
}

func awaitUpdate(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("update worker did not reach the expected boundary")
	}
}

func TestRequestedRestartCallbackCannotConsumeClearedOrNewRequest(t *testing.T) {
	callbacks := make(chan func() (func(), error), 4)
	c := requestedController(t, func(context.Context, func(int64, int64)) error { return nil }, func(prepare func() (func(), error)) { callbacks <- prepare })
	c.Install()
	var allowed atomic.Bool
	allowed.Store(true)
	guard := func() error {
		if !allowed.Load() {
			return errors.New("administrator revoked")
		}
		return nil
	}
	if err := c.RequestUpdate("2.0.0", false, true, guard); err != nil {
		t.Fatal(err)
	}
	c.advanceRequested()
	stale := awaitRestart(t, callbacks)
	allowed.Store(false)
	if c.advanceRequested() {
		t.Fatal("revoked request still blocks scheduling")
	}
	if release, err := stale(); err == nil {
		release()
		t.Fatal("cleared request restarted")
	}
	allowed.Store(true)
	if err := c.RequestUpdate("2.0.0", false, true, guard); err != nil {
		t.Fatal(err)
	}
	if release, err := stale(); err == nil {
		release()
		t.Fatal("stale callback consumed a new request")
	}
	if c.State().RequestedVersion == "" {
		t.Fatal("stale callback cleared the new request")
	}
	c.advanceRequested()
	release, err := awaitRestart(t, callbacks)()
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestRequestedRestartRechecksAfterAcquiringLease(t *testing.T) {
	callbacks := make(chan func() (func(), error), 1)
	c := requestedController(t, func(context.Context, func(int64, int64)) error { return nil }, func(prepare func() (func(), error)) { callbacks <- prepare })
	c.Install()
	var allowed atomic.Bool
	allowed.Store(true)
	guard := func() error {
		if !allowed.Load() {
			return errors.New("administrator revoked")
		}
		return nil
	}
	if err := c.RequestUpdate("2.0.0", false, true, guard); err != nil {
		t.Fatal(err)
	}
	c.advanceRequested()
	prepare := awaitRestart(t, callbacks)
	acquiring, resume := make(chan struct{}), make(chan struct{})
	releaseBarrier := releaseUpdateBarrier(t, resume)
	var released atomic.Int32
	c.opts.Acquire = func() (func(), error) { close(acquiring); <-resume; return func() { released.Add(1) }, nil }
	finished := make(chan struct{})
	var restartErr error
	go func() {
		defer close(finished)
		release, err := prepare()
		restartErr = err
		if err == nil {
			release()
		}
	}()
	awaitUpdate(t, acquiring)
	allowed.Store(false)
	c.advanceRequested()
	allowed.Store(true)
	if err := c.RequestUpdate("2.0.0", false, true, guard); err != nil {
		t.Fatal(err)
	}
	releaseBarrier()
	awaitUpdate(t, finished)
	if restartErr == nil || released.Load() != 1 || c.State().RequestedVersion == "" {
		t.Fatalf("stale lease admitted or new request lost: err=%v released=%d state=%+v", restartErr, released.Load(), c.State())
	}
}

func TestRequestedInstallCancelsWhenAuthorizationIsRevoked(t *testing.T) {
	started, canceled, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var allowed atomic.Bool
	allowed.Store(true)
	var installs, released atomic.Int32
	c := requestedController(t, func(ctx context.Context, _ func(int64, int64)) error {
		installs.Add(1)
		close(started)
		<-ctx.Done()
		close(canceled)
		return ctx.Err()
	}, nil)
	c.opts.Acquire = func() (func(), error) { return func() { released.Add(1) }, nil }
	guard := func() error {
		if !allowed.Load() {
			return errors.New("administrator revoked")
		}
		return nil
	}
	if err := c.RequestUpdate("2.0.0", true, false, guard); err != nil {
		t.Fatal(err)
	}
	go func() { defer close(finished); c.advance(time.Now().Add(time.Hour)) }()
	awaitUpdate(t, started)
	allowed.Store(false)
	awaitUpdate(t, canceled)
	awaitUpdate(t, finished)
	state := c.State()
	if state.Installed || state.Installing || state.RequestedVersion != "" || state.ErrorPhase != "authorization" || installs.Load() != 1 || released.Load() != 1 {
		t.Fatalf("revoked installation continued: installs=%d releases=%d state=%+v", installs.Load(), released.Load(), state)
	}
}

func TestRequestedInstallChecksAuthorizationAtPublicationWithoutProgress(t *testing.T) {
	for _, path := range []string{"full", "delta"} {
		t.Run(path, func(t *testing.T) {
			var allowed atomic.Bool
			allowed.Store(true)
			published := false
			c := requestedController(t, func(ctx context.Context, _ func(int64, int64)) error {
				// 模拟最后一次下载检查之后、安装器发布之前的撤权。
				allowed.Store(false)
				if err := ctx.Err(); err != nil {
					return err
				}
				published = true
				return nil
			}, nil)
			guard := func() error {
				if !allowed.Load() {
					return errors.New("administrator revoked")
				}
				return nil
			}
			if err := c.RequestUpdate("2.0.0", true, false, guard); err != nil {
				t.Fatal(err)
			}
			c.advance(time.Now().Add(time.Hour))
			if published || c.State().Installed || c.State().ErrorPhase != "authorization" {
				t.Fatalf("published without authorization: published=%v state=%+v", published, c.State())
			}
		})
	}
}

func TestRequestedUpdateSurvivesConcurrentManualInstallation(t *testing.T) {
	started, resume, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	callbacks := make(chan func() (func(), error), 1)
	var installs atomic.Int32
	c := requestedController(t, func(context.Context, func(int64, int64)) error { installs.Add(1); close(started); <-resume; return nil }, func(prepare func() (func(), error)) { callbacks <- prepare })
	releaseBarrier := releaseUpdateBarrier(t, resume)
	if err := c.RequestUpdate("2.0.0", true, true, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	go func() { defer close(finished); c.Install() }()
	awaitUpdate(t, started)
	if !c.advanceRequested() || c.State().RequestedVersion == "" {
		t.Fatal("in-progress manual installation lost the request")
	}
	releaseBarrier()
	awaitUpdate(t, finished)
	c.advanceRequested()
	if installs.Load() != 1 {
		t.Fatalf("installed %d times", installs.Load())
	}
	release, err := awaitRestart(t, callbacks)()
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestRequestedFailureRestoresAutomaticCheckDeadline(t *testing.T) {
	for _, phase := range []string{"authorization", "install"} {
		t.Run(phase, func(t *testing.T) {
			c := requestedController(t, func(context.Context, func(int64, int64)) error { return errors.New("installation failed") }, nil)
			guard := func() error {
				if phase == "authorization" {
					return errors.New("administrator revoked")
				}
				return nil
			}
			if err := c.RequestUpdate("2.0.0", true, false, guard); err != nil {
				t.Fatal(err)
			}
			want := c.lastAttempt.Add(time.Hour)
			if got := c.advance(time.Now().Add(time.Hour)); !got.Equal(want) || c.State().RequestedVersion != "" {
				t.Fatalf("automatic schedule lost: got=%v want=%v state=%+v", got, want, c.State())
			}
		})
	}
}
