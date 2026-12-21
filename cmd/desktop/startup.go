package main

import (
	"context"
	"errors"
	"sync"
)

type desktopLoginItem interface {
	OpenAtLogin() bool
	SetOpenAtLogin(bool) error
}

// MyGo 的跨平台实现会同步切回主线程；整次操作必须在取得数据库保护锁之前调度。
type mainThreadLoginItem struct{ desktopLoginItem }

func (mainThreadLoginItem) requiresMainThread() bool { return true }

func loginItemRequiresMainThread(item desktopLoginItem) bool {
	ui, ok := item.(interface{ requiresMainThread() bool })
	return ok && ui.requiresMainThread()
}

type desktopStartupRead struct {
	done    chan struct{}
	enabled bool
	err     error
}

type desktopStartupState struct {
	mu      sync.Mutex
	opMu    sync.Mutex
	loaded  bool
	enabled bool
	read    *desktopStartupRead
	notify  func(bool)
}

func (p *panel) loginItem() desktopLoginItem {
	if p.startup != nil {
		return p.startup
	}
	return defaultDesktopLoginItem()
}

func (p *panel) startupSnapshot() (enabled, loading bool) {
	p.startupState.mu.Lock()
	defer p.startupState.mu.Unlock()
	return p.startupState.enabled, !p.startupState.loaded
}

func (p *panel) startupLoaded() bool {
	_, loading := p.startupSnapshot()
	return !loading
}

func (p *panel) deliverStartupState(notify func(bool)) {
	enabled, loading := p.startupSnapshot()
	if !loading {
		notify(enabled)
	}
}

func (p *panel) publishStartupState() {
	if p.startupState.notify != nil {
		p.deliverStartupState(p.startupState.notify)
		return
	}
	if p.window == nil || p.quittingAtomic.Load() {
		return
	}
	p.window.Update(func() {
		if p.quitting {
			return
		}
		// 排队期间可能有更新的系统写入；发送时再读缓存，不能推送捕获的旧值。
		if p.settingsView != nil && !p.settingsFailed {
			p.deliverStartupState(func(enabled bool) {
				_ = settingsStartup.EmitPage(p.settingsView.Page(), enabled)
			})
		}
		p.window.Invalidate()
	})
}

func (p *panel) commitStartupState(enabled bool) {
	p.startupState.mu.Lock()
	publish := !p.startupState.loaded || p.startupState.enabled != enabled
	p.startupState.loaded = true
	p.startupState.enabled = enabled
	p.startupState.mu.Unlock()
	if publish {
		p.publishStartupState()
	}
}

// 主线程后端不能在 worker 持有 opMu/数据库锁之后再等待 UI；主线程也不能阻塞等待 opMu。
func (p *panel) withStartupItemOn(ctx context.Context, item desktopLoginItem, onUI func(func() error) error, fn func() error) error {
	run := func(onMain bool) error {
		if onMain {
			if !p.startupState.opMu.TryLock() {
				return errors.New("Startup settings are busy; retry the operation")
			}
		} else {
			p.startupState.opMu.Lock()
		}
		defer p.startupState.opMu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		if p.quittingAtomic.Load() {
			return errors.New("Desktop is stopping")
		}
		return fn()
	}
	if loginItemRequiresMainThread(item) {
		return onUI(func() error { return run(true) })
	}
	return run(false)
}

func (p *panel) withStartupItem(ctx context.Context, item desktopLoginItem, fn func() error) error {
	return p.withStartupItemOn(ctx, item, func(run func() error) error {
		_, err := adminStartupUI(ctx, p, func() (bool, error) { return true, run() })
		return err
	}, fn)
}

// 所有按需读（包括管理员读取）合并到同一个 flight，且与系统写入串行执行。
// 单个等待者取消不能中断其他等待者共享的、macOS 本身不可取消的同步调用。
func (p *panel) beginStartupRead(item desktopLoginItem) *desktopStartupRead {
	p.startupState.mu.Lock()
	if read := p.startupState.read; read != nil {
		p.startupState.mu.Unlock()
		return read
	}
	read := &desktopStartupRead{done: make(chan struct{})}
	p.startupState.read = read
	p.startupState.mu.Unlock()
	go func() {
		complete := func() {
			p.startupState.mu.Lock()
			p.startupState.read = nil
			close(read.done)
			p.startupState.mu.Unlock()
		}
		err := p.withStartupItem(context.Background(), item, func() error {
			read.enabled = item.OpenAtLogin()
			p.commitStartupState(read.enabled)
			// 在释放操作锁前结束 flight，写入之后的新读不能复用旧读结果。
			complete()
			return nil
		})
		if err != nil {
			read.err = err
			complete()
		}
	}()
	return read
}

func (p *panel) refreshStartupAsync() {
	if p != nil && !p.quittingAtomic.Load() {
		p.beginStartupRead(p.loginItem())
	}
}

func (p *panel) setOpenAtLogin(enabled bool) error {
	return p.setOpenAtLoginWith(p.loginItem(), enabled)
}

func (p *panel) setOpenAtLoginWith(item desktopLoginItem, enabled bool) error {
	return p.withStartupItem(context.Background(), item, func() error {
		return p.setOpenAtLoginLocked(item, enabled, nil, func(write func() error) error {
			if p.quittingAtomic.Load() {
				return errors.New("Desktop is stopping")
			}
			return write()
		})
	})
}

func (p *panel) setSettingsOpenAtLogin(ctx context.Context, item desktopLoginItem, enabled bool, onUI func(func() error) error) error {
	return p.withStartupItemOn(ctx, item, onUI, func() error {
		return p.setOpenAtLoginLocked(item, enabled, nil, func(write func() error) error {
			if !loginItemRequiresMainThread(item) {
				// 慢读取结束后再次核对当前私有页面；不能把原生慢写入放进此 UI 回调。
				if err := onUI(func() error { return nil }); err != nil {
					return err
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if p.quittingAtomic.Load() {
				return errors.New("Desktop is stopping")
			}
			return write()
		})
	})
}

// apply 在排队及前置慢读取结束后、真正写入之前复核页面/取消/授权，原生调用不再二次调度 UI。
func (p *panel) setOpenAtLoginLocked(item desktopLoginItem, enabled bool, expected *bool, apply func(func() error) error) error {
	current := item.OpenAtLogin()
	if expected != nil && current != *expected {
		p.commitStartupState(current)
		return errors.New("settings_changed")
	}
	return apply(func() error {
		if current == enabled {
			p.commitStartupState(current)
			return nil
		}
		err := item.SetOpenAtLogin(enabled)
		// setter 可能部分成功后报错，不能把写入前状态当成已确认的系统状态。
		actual := item.OpenAtLogin()
		p.commitStartupState(actual)
		if err != nil {
			return err
		}
		if actual != enabled {
			return errors.New("The system did not apply the startup setting. Check your system's login items.")
		}
		return nil
	})
}
