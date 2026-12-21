package main

import (
	"context"
	"errors"
)

// 仅由已授权的管理员 dispatcher 调用；不暴露 WebView 或 HTTP 入口。
func adminStartupUI[T any](ctx context.Context, p *panel, fn func() (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if p == nil || p.window == nil {
		return zero, errors.New("Desktop startup is unavailable")
	}
	type result struct {
		value T
		err   error
	}
	reply := make(chan result, 1)
	p.window.Update(func() {
		if err := ctx.Err(); err != nil {
			reply <- result{err: err}
			return
		}
		if p.quitting {
			reply <- result{err: errors.New("Desktop is stopping")}
			return
		}
		value, err := fn()
		reply <- result{value, err}
	})
	select {
	case result := <-reply:
		return result.value, result.err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

func (p *panel) getAdminStartup(ctx context.Context) (bool, error) {
	item, err := adminStartupUI(ctx, p, func() (desktopLoginItem, error) { return p.loginItem(), nil })
	if err != nil {
		return false, err
	}
	read := p.beginStartupRead(item)
	select {
	case <-read.done:
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if p.quittingAtomic.Load() {
			return false, errors.New("Desktop is stopping")
		}
		return read.enabled, read.err
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (p *panel) setAdminStartup(ctx context.Context, enabled, expected bool, apply func(func() error) error) error {
	item, err := adminStartupUI(ctx, p, func() (desktopLoginItem, error) { return p.loginItem(), nil })
	if err != nil {
		return err
	}
	return p.applyAdminStartupWith(ctx, item, enabled, expected, apply, p.quittingAtomic.Load)
}

func (p *panel) applyAdminStartup(ctx context.Context, enabled, expected bool, apply func(func() error) error) error {
	return p.applyAdminStartupWith(ctx, p.loginItem(), enabled, expected, apply, func() bool {
		return p.quitting || p.quittingAtomic.Load()
	})
}

func (p *panel) applyAdminStartupWith(ctx context.Context, item desktopLoginItem, enabled, expected bool, apply func(func() error) error, stopping func() bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if stopping() {
		return errors.New("Desktop is stopping")
	}
	if apply == nil {
		return errors.New("Startup request is missing its execution guard")
	}
	return p.withStartupItem(ctx, item, func() error {
		return p.setOpenAtLoginLocked(item, enabled, &expected, func(write func() error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if stopping() {
				return errors.New("Desktop is stopping")
			}
			return apply(func() error {
				if err := ctx.Err(); err != nil {
					return err
				}
				if stopping() {
					return errors.New("Desktop is stopping")
				}
				return write()
			})
		})
	})
}
