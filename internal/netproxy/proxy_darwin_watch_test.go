//go:build darwin && !ios

package netproxy

import (
	"context"
	"testing"
	"time"
)

func TestWatchSystemProxyInitialNotificationAndSynchronousCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	changed := make(chan struct{}, 1)
	done := make(chan struct{})
	var watchErr error
	go func() {
		defer close(done)
		watchErr = watchSystemProxy(ctx, changed)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("system proxy watcher did not synchronously stop")
		}
	})

	select {
	case <-changed:
	case <-done:
		t.Fatalf("start system proxy watcher: %v", watchErr)
	case <-time.After(5 * time.Second):
		t.Fatal("system proxy watcher did not finish subscription")
	}
	cancel()
	select {
	case <-done:
		if watchErr != nil {
			t.Fatal("stop system proxy watcher:", watchErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("system proxy watcher did not synchronously stop")
	}
}

func TestWatchSystemProxyReturnsWhenAlreadyCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := watchSystemProxy(ctx, make(chan struct{}, 1)); err != nil {
		t.Fatal(err)
	}
}
