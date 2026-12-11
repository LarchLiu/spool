// Package appupdate coordinates signed desktop updates with the chat service.
package appupdate

import (
	"context"
	"errors"
	"sync"
	"time"
)

type Release struct {
	Version string
	Notes   string
	Install func(context.Context, func(int64, int64)) error
}

type Preferences struct {
	AutomaticChecks   bool
	AutomaticInstalls bool // Also restarts the app when idle after installation.
	CheckInterval     time.Duration
}

type Options struct {
	Enabled      bool
	Check        func(context.Context) (*Release, error)
	ReleaseNotes func(context.Context, string, string) ([]ReleaseNotes, error)
	Acquire      func() (func(), error)
	Preferences  func() (Preferences, error)
	// Events wakes the scheduler after preferences are saved or all chat work
	// has finished cleaning up. The producer must buffer/coalesce notifications
	// so an event during a check, installation or idle-lease attempt is retained.
	Events <-chan struct{}

	// Restart must schedule the UI-thread restart without waiting for shutdown:
	// shutdown closes the controller and waits for the scheduler to exit.
	// The UI callback must use PrepareRestart to recheck and hold the idle lease.
	Restart func()
	// 显式重启必须使用绑定原请求的准备函数，不能退回通用重启路径。
	RequestedRestart func(prepare func() (func(), error))
	Log              func(phase, version string, err error)
}

type State struct {
	Enabled           bool
	Checking          bool
	Installing        bool
	Installed         bool
	Version, Notes    string
	Error             string
	ErrorPhase        string
	LastCheck         time.Time
	Downloaded, Total int64
	RequestedVersion  string
	RequestedRestart  bool
	WaitingForIdle    bool
}

type Controller struct {
	mu                   sync.Mutex
	state                State
	opts                 Options
	release              *Release
	ctx                  context.Context
	cancel               context.CancelFunc
	closed               bool
	started              bool
	workers              sync.WaitGroup
	retryDelays          []time.Duration
	autoInstallHeld      bool
	wake                 chan struct{}
	lastAttempt          time.Time
	checkFailed          bool
	requested            *updateRequest
	installAcquireFailed bool
}

type updateRequest struct {
	version          string
	install, restart bool
	guard            func() error
}

// RequestUpdate pins a previously checked version and never installs from the
// requesting chat. The scheduler waits for the host's idle event instead.
func (c *Controller) RequestUpdate(version string, install, restart bool, guard func() error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || !c.started || !c.state.Enabled || c.state.Checking || c.state.Installing || version == "" || version != c.state.Version || c.release == nil {
		return errors.New("Read update status and check the available version before requesting an update")
	}
	if c.requested != nil {
		return errors.New("An update request is already queued")
	}
	if !install && !c.state.Installed {
		return errors.New("The requested update is not installed")
	}
	if restart && c.opts.RequestedRestart == nil {
		return errors.New("Explicit update restart is unavailable")
	}
	c.requested = &updateRequest{version: version, install: install, restart: restart, guard: guard}
	c.state.RequestedVersion, c.state.RequestedRestart = version, restart
	c.state.WaitingForIdle = true
	select {
	case c.wake <- struct{}{}:
	default:
	}
	return nil
}

func New(opts Options) *Controller {
	ctx, cancel := context.WithCancel(context.Background())
	return &Controller{opts: opts, state: State{Enabled: opts.Enabled}, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1), retryDelays: []time.Duration{2 * time.Second, 4 * time.Second}}
}

func (c *Controller) log(phase, version string, err error) {
	if c.opts.Log != nil {
		c.opts.Log(phase, version, err)
	}
}

func (c *Controller) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

func (c *Controller) ReleaseNotes(ctx context.Context, current string) (ReleaseHistory, error) {
	c.mu.Lock()
	if c.closed || !c.state.Enabled || c.state.Version == "" || c.opts.ReleaseNotes == nil {
		c.mu.Unlock()
		return ReleaseHistory{}, errors.New("No update release information is available")
	}
	target := c.state.Version
	c.workers.Add(1)
	c.mu.Unlock()
	defer c.workers.Done()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	var notes []ReleaseNotes
	err := retryNetwork(ctx, c.retryDelays, func() error {
		var err error
		notes, err = c.opts.ReleaseNotes(ctx, current, target)
		return err
	}, nil)
	return ReleaseHistory{CurrentVersion: current, TargetVersion: target, Releases: notes}, err
}

func (c *Controller) begin(install bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.beginLocked(install)
}

func (c *Controller) beginLocked(install bool) bool {
	if c.closed || !c.state.Enabled || c.state.Checking || c.state.Installing || c.state.Installed || install && c.release == nil || !install && c.requested != nil {
		return false
	}
	c.state.Checking = !install
	c.state.Installing = install
	if install {
		c.state.WaitingForIdle = false
	}
	c.state.Error = ""
	c.state.ErrorPhase = ""
	c.workers.Add(1)
	return true
}

func (c *Controller) Check() {
	if c.check() {
		c.notify()
	}
}

func (c *Controller) check() bool {
	if !c.begin(false) {
		return false
	}
	defer c.workers.Done()
	ctx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
	defer cancel()
	c.log("check_started", "", nil)
	var release *Release
	err := retryNetwork(ctx, c.retryDelays, func() error {
		var err error
		release, err = c.opts.Check(ctx)
		return err
	}, func(err error) { c.log("check_retry", "", err) })
	c.mu.Lock()
	defer c.mu.Unlock()
	c.state.Checking = false
	c.lastAttempt = time.Now()
	c.checkFailed = err != nil
	if err != nil {
		c.state.Error, c.state.ErrorPhase = SafeError(err), "check"
		c.log("check_failed", "", err)
		return true
	}
	c.state.LastCheck = c.lastAttempt
	if release == nil || c.release == nil || release.Version != c.release.Version {
		c.autoInstallHeld = false
	}
	c.release = release
	c.state.Version, c.state.Notes = "", ""
	if release != nil {
		c.state.Version, c.state.Notes = release.Version, release.Notes
	}
	c.log("check_completed", c.state.Version, nil)
	return true
}

func (c *Controller) Install() {
	if c.install() {
		c.notify()
	}
}

func (c *Controller) install() bool {
	return c.installGuarded(nil)
}

func (c *Controller) installGuarded(request *updateRequest) bool {
	// 手动安装也须继承已排队请求的授权；旧调度结果不能启动新请求。
	c.mu.Lock()
	if request != nil && c.requested != request {
		c.mu.Unlock()
		return false
	}
	r := c.requested
	var guard func() error
	if r != nil {
		guard = r.guard
	}
	// 选择授权、固定 release 与登记 worker 必须在同一次锁内完成。
	if !c.beginLocked(true) {
		c.mu.Unlock()
		return false
	}
	update := c.release
	c.mu.Unlock()
	if r != nil {
		originalGuard := guard
		guard = func() error {
			c.mu.Lock()
			active := c.requested == r && c.state.Version == r.version && !c.closed
			c.mu.Unlock()
			if !active {
				return errors.New("Update request is no longer active")
			}
			if originalGuard != nil {
				return originalGuard()
			}
			return nil
		}
	}
	defer c.workers.Done()
	// Acquire before even downloading; the lease also rejects incoming turns
	// until the verified archive has been installed, or the operation fails.
	release, err := c.opts.Acquire()
	authorizationFailed := false
	c.mu.Lock()
	c.installAcquireFailed = err != nil
	c.mu.Unlock()
	if err == nil {
		defer release()
		if guard != nil {
			err = guard()
		}
		if err != nil {
			c.rejectRequest(r, err)
			c.mu.Lock()
			c.state.Installing = false
			c.state.Error, c.state.ErrorPhase = SafeError(err), "authorization"
			c.autoInstallHeld = true
			c.mu.Unlock()
			return true
		}
		deadline, cancel := context.WithTimeout(c.ctx, 30*time.Minute)
		defer cancel()
		ctx, stopGuard := guardedInstallContext(deadline, guard)
		defer stopGuard()
		c.log("install_started", update.Version, nil)
		err = retryNetwork(ctx, c.retryDelays, func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			c.mu.Lock()
			c.state.Downloaded, c.state.Total = 0, 0
			c.mu.Unlock()
			return update.Install(ctx, func(downloaded, total int64) {
				_ = ctx.Err()
				c.mu.Lock()
				c.state.Downloaded, c.state.Total = downloaded, total
				c.mu.Unlock()
			})
		}, func(err error) { c.log("install_retry", update.Version, err) })
		stopGuard()
		if cause := context.Cause(ctx); err != nil && cause != nil && !errors.Is(cause, context.Canceled) && !errors.Is(cause, context.DeadlineExceeded) {
			err = cause
			authorizationFailed = true
			c.rejectRequest(r, cause)
		}
		c.mu.Lock()
		c.autoInstallHeld = err != nil
		c.mu.Unlock()
	} else {
		c.log("install_waiting_for_idle", update.Version, err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.state.Installing = false
	c.state.Installed = err == nil
	if err != nil {
		c.state.Error, c.state.ErrorPhase = SafeError(err), "install"
		if authorizationFailed {
			c.state.ErrorPhase = "authorization"
		}
		c.log("install_failed", update.Version, err)
	} else {
		c.log("install_completed", update.Version, nil)
	}
	return true
}

func (c *Controller) notify() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.started || c.closed {
		return
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Start waits directly for the next check deadline. Manual checks/installations,
// preference changes and idle events advance pending updates without polling.
func (c *Controller) Start() {
	c.mu.Lock()
	if c.closed || c.started || !c.state.Enabled {
		c.mu.Unlock()
		return
	}
	c.started = true
	c.workers.Add(1)
	c.mu.Unlock()
	go func() {
		defer c.workers.Done()
		initialCheck := time.Now().Add(10 * time.Second)
		timer := time.NewTimer(0)
		defer timer.Stop()
		events := c.opts.Events
		for {
			if c.ctx.Err() != nil {
				return
			}
			next := c.advance(initialCheck)
			timer.Stop()
			var deadline <-chan time.Time
			if !next.IsZero() {
				timer.Reset(time.Until(next))
				deadline = timer.C
			}
			select {
			case <-c.ctx.Done():
				return
			case _, ok := <-events:
				if !ok {
					events = nil
				}
			case <-c.wake:
			case <-deadline:
			}
		}
	}()
}

// nextCheck is zero when there is no scheduled network check. Busy chat retries
// have no deadline: they wait for Events instead.
func (c *Controller) nextCheck(p Preferences, initial time.Time) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || !c.state.Enabled || !p.AutomaticChecks || c.state.Checking || c.state.Installing || c.state.Installed {
		return time.Time{}
	}
	if c.lastAttempt.IsZero() {
		return initial
	}
	delay := p.CheckInterval
	if delay <= 0 {
		delay = 12 * time.Hour
	}
	if c.checkFailed {
		delay = 5 * time.Minute
	}
	return c.lastAttempt.Add(delay)
}

func (c *Controller) advance(initial time.Time) time.Time {
	if c.advanceRequested() {
		return time.Time{}
	}
	p, err := c.opts.Preferences()
	if err != nil {
		// Retry a failed settings read, rather than losing the schedule forever.
		return time.Now().Add(5 * time.Minute)
	}
	if next := c.nextCheck(p, initial); !next.IsZero() && !time.Now().Before(next) {
		c.check()
		// A check can take a while; use preferences saved while it was running.
		p, err = c.opts.Preferences()
		if err != nil {
			return time.Now().Add(5 * time.Minute)
		}
	}
	c.mu.Lock()
	held := c.autoInstallHeld
	c.mu.Unlock()
	if p.AutomaticInstalls && !held {
		c.install()
	}
	c.mu.Lock()
	restart := !c.closed && c.state.Installed && c.opts.Restart != nil
	c.mu.Unlock()
	if restart {
		// Installation can take a while; honor a switch turned off meanwhile.
		if p, err := c.opts.Preferences(); err == nil && p.AutomaticInstalls {
			c.opts.Restart()
		}
	}
	// An event saved during installation remains buffered and will reschedule
	// again, including when the switch was changed while the worker was busy.
	return c.nextCheck(p, initial)
}

func (c *Controller) clearRequestLocked() {
	c.requested = nil
	c.state.RequestedVersion, c.state.RequestedRestart = "", false
	c.state.WaitingForIdle = false
	// UI 回调也可能清除请求，需要唤醒调度器恢复普通检查期限。
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *Controller) rejectRequest(r *updateRequest, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r != nil && c.requested == r {
		c.clearRequestLocked()
		c.autoInstallHeld = true
		c.state.Error, c.state.ErrorPhase = SafeError(err), "authorization"
	}
}

// 返回值表示仍有请求阻塞普通调度，而不是本轮曾处理过请求。
func (c *Controller) advanceRequested() bool {
	c.mu.Lock()
	r := c.requested
	c.mu.Unlock()
	if r == nil {
		return false
	}
	if r.guard != nil {
		if err := r.guard(); err != nil {
			c.rejectRequest(r, err)
			c.mu.Lock()
			pending := c.requested != nil
			c.mu.Unlock()
			return pending
		}
	}
	if r.install {
		c.installGuarded(r)
	}
	c.mu.Lock()
	if c.requested != r {
		pending := c.requested != nil
		c.mu.Unlock()
		return pending
	}
	// 另一个手动 worker 正在安装，不是本次请求安装失败。
	if c.state.Installing {
		c.mu.Unlock()
		return true
	}
	installed, busy := c.state.Installed, c.installAcquireFailed
	c.state.WaitingForIdle = !installed && busy
	if c.state.WaitingForIdle {
		c.state.Error, c.state.ErrorPhase = "", ""
	}
	if !installed && !busy || installed && !r.restart {
		c.clearRequestLocked()
	}
	restart := installed && r.restart && !c.closed
	pending := c.requested != nil
	c.mu.Unlock()
	if restart {
		c.opts.RequestedRestart(func() (func(), error) { return c.prepareRestart(r) })
	}
	return pending
}

// PrepareRestart takes the same lease again: chats may have started since
// installation. The caller holds the returned lease until shutdown completes.
func (c *Controller) PrepareRestart() (func(), error) {
	c.mu.Lock()
	r := c.requested
	c.mu.Unlock()
	return c.prepareRestart(r)
}

func (c *Controller) restartReadyLocked(r *updateRequest) error {
	if c.closed || !c.state.Installed {
		return errors.New("No installed update is ready to restart.")
	}
	if r != nil && r.restart {
		if c.requested != r {
			return errors.New("Update request is no longer active")
		}
		if r.version != c.state.Version {
			return errors.New("Requested update version changed")
		}
	}
	return nil
}

func (c *Controller) prepareRestart(r *updateRequest) (func(), error) {
	c.mu.Lock()
	if err := c.restartReadyLocked(r); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	c.workers.Add(1)
	c.mu.Unlock()
	defer c.workers.Done()
	check := func() error {
		c.mu.Lock()
		err := c.restartReadyLocked(r)
		c.mu.Unlock()
		if err == nil && r != nil && r.restart && r.guard != nil {
			err = r.guard()
			if err != nil {
				c.rejectRequest(r, err)
			}
		}
		return err
	}
	if err := check(); err != nil {
		return nil, err
	}
	release, err := c.opts.Acquire()
	if err == nil {
		if guardErr := check(); guardErr != nil {
			release()
			return nil, guardErr
		}
	}
	c.mu.Lock()
	if readyErr := c.restartReadyLocked(r); err == nil && readyErr != nil {
		c.mu.Unlock()
		release()
		return nil, readyErr
	}
	defer c.mu.Unlock()
	c.state.Error, c.state.ErrorPhase = "", ""
	if err != nil {
		c.state.Error, c.state.ErrorPhase = SafeError(err), "restart"
		c.log("restart_waiting_for_idle", c.state.Version, err)
	}
	return release, err
}

// RestartFailed keeps an installed update available when restart preparation
// outside the controller (such as persisting its journal) fails.
func (c *Controller) RestartFailed(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.state.Error, c.state.ErrorPhase = SafeError(err), "restart"
	c.log("restart_failed", c.state.Version, err)
}

func (c *Controller) Close() {
	c.mu.Lock()
	c.closed = true
	c.cancel()
	c.mu.Unlock()
	c.workers.Wait()
}
