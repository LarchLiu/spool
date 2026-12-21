package main

import (
	"context"
	"errors"
	"testing"
)

func TestAdminStartupChecksCancellationStoppingAndCurrentState(t *testing.T) {
	for _, scenario := range []string{"canceled", "stopping", "changed", "revoked", "missing-guard"} {
		t.Run(scenario, func(t *testing.T) {
			item := &testDesktopLoginItem{}
			p := &panel{startup: item}
			ctx := t.Context()
			calls := 0
			apply := func(mutate func() error) error { calls++; return mutate() }
			var want error
			switch scenario {
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
				want = context.Canceled
			case "stopping":
				p.quitting = true
			case "changed":
				item.enabled = true
			case "revoked":
				want = errors.New("administrator revoked")
				apply = func(func() error) error { calls++; return want }
			case "missing-guard":
				apply = nil
			}
			err := p.applyAdminStartup(ctx, true, false, apply)
			if err == nil || want != nil && !errors.Is(err, want) {
				t.Fatalf("invalid startup request was not rejected: %v", err)
			}
			if len(item.writes) != 0 {
				t.Fatalf("startup changed despite a failed guard: %v", item.writes)
			}
			wantCalls := 0
			if scenario == "revoked" {
				wantCalls = 1
			}
			if calls != wantCalls {
				t.Fatalf("execution guard ran %d times, want %d", calls, wantCalls)
			}
		})
	}
}

func TestAdminStartupReusesNativeLoginItemAndWritesInsideExecutionGuard(t *testing.T) {
	item := &testDesktopLoginItem{}
	p := &panel{startup: item}
	for _, enabled := range []bool{true, false} {
		expected := item.enabled
		calls := 0
		writesBefore := len(item.writes)
		err := p.applyAdminStartup(t.Context(), enabled, expected, func(mutate func() error) error {
			calls++
			if len(item.writes) != writesBefore {
				t.Fatal("execution guard started after a system write")
			}
			err := mutate()
			if len(item.writes) != writesBefore+1 || item.enabled != enabled {
				t.Fatal("system write did not complete inside the execution guard")
			}
			return err
		})
		if err != nil || item.enabled != enabled || calls != 1 || len(item.writes) != writesBefore+1 {
			t.Fatalf("native startup was not applied once: enabled=%v calls=%d writes=%v err=%v", item.enabled, calls, item.writes, err)
		}
	}
}

func TestAdminStartupRejectsCancellationAndStoppingInsideExecutionGuard(t *testing.T) {
	for _, scenario := range []string{"canceled", "stopping"} {
		t.Run(scenario, func(t *testing.T) {
			item := &testDesktopLoginItem{}
			p := &panel{startup: item}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			err := p.applyAdminStartup(ctx, true, false, func(mutate func() error) error {
				calls++
				if scenario == "canceled" {
					cancel()
				} else {
					p.quitting = true
				}
				return mutate()
			})
			if err == nil || scenario == "canceled" && !errors.Is(err, context.Canceled) {
				t.Fatalf("invalidated request was not rejected inside the guard: %v", err)
			}
			if calls != 1 || len(item.writes) != 0 || item.enabled {
				t.Fatalf("invalidated request reached the OS: calls=%d writes=%v enabled=%v", calls, item.writes, item.enabled)
			}
		})
	}
}

func TestAdminStartupPreservesNativeErrorThroughExecutionGuard(t *testing.T) {
	want := errors.New("login item registration failed")
	item := &testDesktopLoginItem{err: want}
	p := &panel{startup: item}
	calls := 0
	err := p.applyAdminStartup(t.Context(), true, false, func(mutate func() error) error {
		calls++
		err := mutate()
		if !errors.Is(err, want) || len(item.writes) != 1 {
			t.Fatalf("execution guard lost the OS error: writes=%v err=%v", item.writes, err)
		}
		return err
	})
	if !errors.Is(err, want) || calls != 1 || item.enabled {
		t.Fatalf("native failure was not preserved: calls=%d enabled=%v err=%v", calls, item.enabled, err)
	}
}

func TestAdminStartupCallbacksRejectUnavailableDesktopAndCanceledContext(t *testing.T) {
	item := &testDesktopLoginItem{}
	p := &panel{startup: item}
	if _, err := p.getAdminStartup(t.Context()); err == nil {
		t.Fatal("read without a Desktop window was accepted")
	}
	if err := p.setAdminStartup(t.Context(), true, false, func(mutate func() error) error { return mutate() }); err == nil {
		t.Fatal("write without a Desktop window was accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.getAdminStartup(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("read cancellation was lost: %v", err)
	}
	if err := p.setAdminStartup(ctx, true, false, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("write cancellation was lost: %v", err)
	}
	if len(item.writes) != 0 {
		t.Fatalf("unavailable or canceled callback reached the OS: %v", item.writes)
	}
}

func TestAdminStartupRevalidatesAfterSlowReadBeforeExecutionGuard(t *testing.T) {
	for _, scenario := range []string{"canceled", "stopping"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p := &panel{}
			item := &testDesktopLoginItem{onRead: func() {
				if scenario == "canceled" {
					cancel()
				} else {
					p.quittingAtomic.Store(true)
				}
			}}
			calls := 0
			err := p.applyAdminStartupWith(ctx, item, true, false, func(write func() error) error {
				calls++
				return write()
			}, p.quittingAtomic.Load)
			if err == nil || calls != 0 || len(item.writes) != 0 {
				t.Fatalf("invalidated read reached guard/native setter: calls=%d writes=%v err=%v", calls, item.writes, err)
			}
		})
	}
}

func TestAdminStartupWriteUpdatesCachedDesktopStateAndHonorsAtomicStopping(t *testing.T) {
	var events []bool
	item := &testDesktopLoginItem{}
	p := &panel{
		startup:      item,
		startupState: desktopStartupState{notify: func(enabled bool) { events = append(events, enabled) }},
	}
	if err := p.applyAdminStartup(t.Context(), true, false, func(mutate func() error) error { return mutate() }); err != nil {
		t.Fatal(err)
	}
	if enabled, loading := p.startupSnapshot(); !enabled || loading {
		t.Fatalf("admin startup write did not update desktop cache: enabled=%v loading=%v", enabled, loading)
	}
	if len(events) != 1 || !events[0] {
		t.Fatalf("admin startup write did not publish update: %v", events)
	}
	p.quittingAtomic.Store(true)
	if err := p.applyAdminStartup(t.Context(), false, true, func(mutate func() error) error { return mutate() }); err == nil {
		t.Fatal("atomic stopping flag did not reject admin startup write")
	}
	if len(item.writes) != 1 {
		t.Fatalf("write occurred after stopping flag was set: %v", item.writes)
	}
}
