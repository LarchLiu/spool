package main

import (
	"context"
	"fmt"
	"runtime"
	"time"

	"github.com/egoist/mygo"
)

// Exercise minimize and tray restoration without relying on an extra window
// gaining foreground activation in a hosted Windows session.
func (p *panel) probeDesktopFocus(ctx context.Context, view *mygo.WebView) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := p.smokeUI(ctx, func() error {
		p.showMainWindow()
		view.Focus()
		return nil
	}); err != nil {
		return err
	}
	page := view.Page()
	if err := waitChatScript(ctx, page, `return document.hasFocus();`); err != nil {
		return err
	}
	if _, err := page.EvalContext(ctx, `
		const input = document.querySelector('input[name="username"]');
		input.focus();
		input.setSelectionRange(2, 7, 'backward');
	`); err != nil {
		return err
	}
	for _, step := range []struct {
		name       string
		leave      func()
		background func() bool
	}{
		{"minimize", p.window.Minimize, p.window.IsMinimized},
		{"hide to tray", p.window.Hide, func() bool { return !p.window.IsVisible() }},
	} {
		if err := p.smokeUI(ctx, func() error { step.leave(); return nil }); err != nil {
			return err
		}
		if err := p.waitSmokeUI(ctx, step.background); err != nil {
			return fmt.Errorf("focus probe %s: %w", step.name, err)
		}
		if err := waitChatScript(ctx, page, `return !document.hasFocus();`); err != nil {
			return fmt.Errorf("focus probe %s did not deactivate the page: %w", step.name, err)
		}
		if err := p.smokeUI(ctx, func() error { p.showMainWindow(); return nil }); err != nil {
			return err
		}
		if err := waitChatScript(ctx, page, `
			const input = document.querySelector('input[name="username"]');
			return document.hasFocus() && document.activeElement === input &&
				input.value === 'smoke-draft' && input.selectionStart === 2 &&
				input.selectionEnd === 7 && input.selectionDirection === 'backward';
		`); err != nil {
			return fmt.Errorf("focus was not restored after %s: %w", step.name, err)
		}
	}
	return nil
}

func (p *panel) smokeUI(ctx context.Context, fn func() error) error {
	done := make(chan error, 1)
	p.window.Update(func() {
		if err := ctx.Err(); err != nil {
			done <- err
			return
		}
		done <- fn()
	})
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *panel) waitSmokeUI(ctx context.Context, check func() bool) error {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		state := make(chan bool, 1)
		p.window.Update(func() { state <- check() })
		select {
		case ready := <-state:
			if ready {
				return nil
			}
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
