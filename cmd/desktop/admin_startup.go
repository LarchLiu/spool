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
	return adminStartupUI(ctx, p, func() (bool, error) { return p.loginItem().OpenAtLogin(), nil })
}

func (p *panel) setAdminStartup(ctx context.Context, enabled, expected bool, apply func(func() error) error) error {
	_, err := adminStartupUI(ctx, p, func() (bool, error) {
		return false, p.applyAdminStartup(ctx, enabled, expected, apply)
	})
	return err
}

func (p *panel) applyAdminStartup(ctx context.Context, enabled, expected bool, apply func(func() error) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.quitting {
		return errors.New("Desktop is stopping")
	}
	if p.loginItem().OpenAtLogin() != expected {
		return errors.New("settings_changed")
	}
	if apply == nil {
		return errors.New("Startup request is missing its execution guard")
	}
	return apply(func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if p.quitting {
			return errors.New("Desktop is stopping")
		}
		return p.setOpenAtLogin(enabled)
	})
}
