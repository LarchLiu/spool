package appupdate

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestRequestedUpdateWaitsForIdleAndPinsVersion(t *testing.T) {
	var busy atomic.Bool
	busy.Store(true)
	var installs, restarts atomic.Int32
	events := make(chan struct{}, 8)
	var c *Controller
	c = New(Options{Enabled: true, Events: events, Preferences: func() (Preferences, error) { return Preferences{}, nil }, Check: func(context.Context) (*Release, error) {
		return &Release{Version: "2.0.0", Install: func(context.Context, func(int64, int64)) error { installs.Add(1); return nil }}, nil
	}, Acquire: func() (func(), error) {
		if busy.Load() {
			return nil, errors.New("busy")
		}
		return func() {}, nil
	}, RequestedRestart: func(prepare func() (func(), error)) {
		release, err := prepare()
		if err == nil {
			restarts.Add(1)
			release()
		}
	}})
	t.Cleanup(c.Close)
	c.Check()
	c.Start()
	if err := c.RequestUpdate("3.0.0", true, true, nil); err == nil {
		t.Fatal("unreviewed version accepted")
	}
	if err := c.RequestUpdate("2.0.0", true, true, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !c.State().WaitingForIdle {
		time.Sleep(time.Millisecond)
	}
	if installs.Load() != 0 || c.State().RequestedVersion != "2.0.0" {
		t.Fatalf("busy requester was not queued: %+v", c.State())
	}
	c.Check()
	if c.State().Version != "2.0.0" {
		t.Fatal("check replaced queued version")
	}
	busy.Store(false)
	events <- struct{}{}
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) && restarts.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	if installs.Load() != 1 || restarts.Load() == 0 || !c.State().Installed {
		t.Fatalf("approved update not installed/restarted: installs=%d restarts=%d state=%+v", installs.Load(), restarts.Load(), c.State())
	}
}

func TestRequestedUpdateRechecksAuthorizationBeforeInstallAndRestart(t *testing.T) {
	for _, phase := range []string{"install", "restart"} {
		t.Run(phase, func(t *testing.T) {
			var allowed atomic.Bool
			allowed.Store(true)
			var installs atomic.Int32
			c := New(Options{Enabled: true, Preferences: func() (Preferences, error) { return Preferences{}, nil }, Check: func(context.Context) (*Release, error) {
				return &Release{Version: "2.0.0", Install: func(context.Context, func(int64, int64)) error { installs.Add(1); return nil }}, nil
			}, Acquire: func() (func(), error) { return func() {}, nil }, RequestedRestart: func(func() (func(), error)) {}})
			t.Cleanup(c.Close)
			c.Check()
			if phase == "restart" {
				c.Install()
			}
			// Drive the scheduler deterministically while retaining normal request
			// validation, idle acquisition and production install/restart code.
			c.mu.Lock()
			c.started = true
			c.mu.Unlock()
			guard := func() error {
				if !allowed.Load() {
					return errors.New("administrator revoked")
				}
				return nil
			}
			if err := c.RequestUpdate("2.0.0", phase == "install", true, guard); err != nil {
				t.Fatal(err)
			}
			allowed.Store(false)
			if phase == "restart" {
				if release, err := c.PrepareRestart(); err == nil {
					release()
					t.Fatal("revoked restart admitted")
				}
			} else {
				c.advance(time.Now().Add(time.Hour))
				if installs.Load() != 0 || c.State().ErrorPhase != "authorization" {
					t.Fatalf("revoked install admitted: %+v", c.State())
				}
			}
			if c.State().RequestedVersion != "" {
				t.Fatal("revoked request stayed queued")
			}
		})
	}
}
