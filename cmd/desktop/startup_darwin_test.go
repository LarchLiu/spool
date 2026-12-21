//go:build darwin && !ios

package main

import (
	"strings"
	"testing"
	"time"
)

func TestDarwinLoginItemRunsOffMainThreadWithoutAppLoop(t *testing.T) {
	item := defaultDesktopLoginItem()
	if loginItemRequiresMainThread(item) {
		t.Skip("macOS 12 使用主线程回退后端")
	}
	if _, ok := item.(darwinLoginItem); !ok {
		t.Fatalf("expected darwinLoginItem on macOS, got %T", item)
	}
	done := make(chan struct{})
	var opened bool
	var setErr error
	go func() {
		defer close(done)
		opened = item.OpenAtLogin()
		setErr = item.SetOpenAtLogin(true)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("macOS login item check blocked waiting for the native main thread")
	}
	if opened {
		t.Fatal("test binary without an app bundle reported OpenAtLogin=true")
	}
	if setErr == nil || !strings.Contains(setErr.Error(), "app bundle") {
		t.Fatalf("expected app bundle error outside packaged app, got %v", setErr)
	}
}
