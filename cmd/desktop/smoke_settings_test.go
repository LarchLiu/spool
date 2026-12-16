package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	chatmodel "spool/internal/model"
	"spool/internal/workspace"
)

type smokeObservedLoginItem struct {
	reads, writes int
}

func (item *smokeObservedLoginItem) OpenAtLogin() bool {
	item.reads++
	return true
}

func (item *smokeObservedLoginItem) SetOpenAtLogin(bool) error {
	item.writes++
	return nil
}

func TestSmokeStartupDoesNotQueryOrMutateNativeLoginItems(t *testing.T) {
	native := &smokeObservedLoginItem{}
	p := &panel{startup: native, settings: workspace.DefaultSettings()}
	p.isolateSmokeStartup()
	for range 20 {
		if p.loginItem().OpenAtLogin() {
			t.Fatal("smoke exposed the native login state")
		}
	}
	if err := p.setOpenAtLogin(false); err != nil {
		t.Fatalf("disabled smoke login state was not preserved: %v", err)
	}
	if err := p.setOpenAtLogin(true); err == nil {
		t.Fatal("smoke allowed registering a native login item")
	}
	if err := p.loginItem().SetOpenAtLogin(false); err == nil {
		t.Fatal("smoke allowed a direct native login item change")
	}
	if native.reads != 0 || native.writes != 0 || !p.settings.AutoStart {
		t.Fatalf("smoke touched host or service startup: reads=%d writes=%d autoStart=%v", native.reads, native.writes, p.settings.AutoStart)
	}
	// 隔离只属于当前 smoke panel，不改变正常 Desktop 的系统状态读取。
	normal := &panel{startup: native}
	if !normal.loginItem().OpenAtLogin() || native.reads != 1 {
		t.Fatal("smoke isolation changed another panel's native login state")
	}
}

func TestSmokeDataIsolatesAllAgentExecutablesAndHomes(t *testing.T) {
	for _, key := range []string{"SPOOL_CODEX_BIN", "SPOOL_CLAUDE_BIN", "CODEX_HOME", "CLAUDE_CONFIG_DIR", "GEMINI_HOME", "DSH_HOME"} {
		t.Setenv(key, "unused-smoke-fixture")
	}
	root, err := smokeData()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	for key, suffix := range map[string]string{
		"SPOOL_CODEX_BIN": "no-agent-executable", "SPOOL_CLAUDE_BIN": "no-agent-executable",
		"CODEX_HOME": "codex", "CLAUDE_CONFIG_DIR": "claude", "GEMINI_HOME": "gemini", "DSH_HOME": "dsh",
	} {
		if got := os.Getenv(key); got != filepath.Join(root, suffix) {
			t.Fatalf("%s = %q, want private smoke path", key, got)
		}
	}
	store, err := workspace.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	agents, err := store.Agents()
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, info := range agents {
		if info.Backend == chatmodel.BackendAntigravity || info.Backend == chatmodel.BackendDSH {
			if info.Enabled || info.Executable != filepath.Join(root, "no-agent-executable") {
				t.Fatalf("Agent smoke configuration was not isolated: backend=%s enabled=%v path=%q", info.Backend, info.Enabled, info.Executable)
			}
			found++
		}
	}
	if found != 2 {
		t.Fatal("isolated agents are missing from the smoke registry")
	}
}

func TestSmokeRelayWaitsForConnectedState(t *testing.T) {
	states := []string{"connecting", "reconnecting", "connected"}
	reads := 0
	err := waitSmokeRelayConnected(t.Context(), func() workspace.RelayStatus {
		state := states[reads]
		reads++
		return workspace.RelayStatus{State: state}
	})
	if err != nil || reads != len(states) {
		t.Fatalf("relay wait: reads=%d err=%v", reads, err)
	}
}

func TestSmokeRelayWaitPreservesCancellationAndLastState(t *testing.T) {
	for _, state := range []string{"reconnecting", "connected"} {
		t.Run(state, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			err := waitSmokeRelayConnected(ctx, func() workspace.RelayStatus {
				cancel()
				return workspace.RelayStatus{State: state}
			})
			if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), `last state "`+state+`"`) {
				t.Fatalf("relay wait lost cancellation or state: %v", err)
			}
		})
	}
}

func TestSmokeRelayWaitSkipsReadsAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := waitSmokeRelayConnected(ctx, func() workspace.RelayStatus {
		t.Fatal("relay status read after cancellation")
		return workspace.RelayStatus{}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("relay wait lost cancellation: %v", err)
	}
}

func TestSmokeSettingsCommandWaitsForAutosave(t *testing.T) {
	attempts, writes := 0, 0
	err := retrySmokeSettingsCommand(context.Background(), func() error {
		attempts++
		if attempts < 3 {
			return &mygo.EvalError{Message: "Working…"}
		}
		writes++
		return nil
	})
	if err != nil || attempts != 3 || writes != 1 {
		t.Fatalf("command did not resume once autosave finished: attempts=%d writes=%d err=%v", attempts, writes, err)
	}
}

func TestSmokeSettingsCommandPreservesOtherErrors(t *testing.T) {
	for _, want := range []error{errors.New("Working…"), &mygo.EvalError{Message: "invalid settings"}} {
		attempts := 0
		err := retrySmokeSettingsCommand(context.Background(), func() error {
			attempts++
			return want
		})
		if err != want || attempts != 1 {
			t.Fatalf("unexpected retry: attempts=%d err=%v want=%v", attempts, err, want)
		}
	}
}

func TestSmokeSettingsCommandHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := retrySmokeSettingsCommand(ctx, func() error {
		t.Fatal("command ran after cancellation")
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation was lost: %v", err)
	}

	ctx, cancel = context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	attempts := 0
	err = retrySmokeSettingsCommand(ctx, func() error {
		attempts++
		return &mygo.EvalError{Message: "Working…"}
	})
	if !errors.Is(err, context.DeadlineExceeded) || attempts != 1 {
		t.Fatalf("busy command did not stop at its deadline: attempts=%d err=%v", attempts, err)
	}
}
