//go:build !linux && !windows

package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

func TestACPUnsupportedPlatformRejectsBeforeStart(t *testing.T) {
	fixture := agentfixture.New(t)
	backend := chatmodel.Backend("acp:unsupported-fixture")
	profile := ACPProfile{Backend: backend, Executable: fixture.Binary, Args: []string{"--spool-acp-fixture"}}
	assertRejected := func(err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "refusing to start an uncontained process") || !strings.Contains(err.Error(), runtime.GOOS) {
			t.Fatalf("expected explicit unsupported ownership error on %s: %v", runtime.GOOS, err)
		}
		if _, err := os.Stat(filepath.Join(fixture.Directory, "fixture-log.jsonl")); !os.IsNotExist(err) {
			t.Fatalf("rejected platform launched the fixture: %v", err)
		}
	}
	t.Run("process", func(t *testing.T) {
		process, err := startACPProcess(profile, fixture.Binary, fixture.Directory, append(os.Environ(), "HOME="+fixture.Directory))
		if process != nil {
			process.cancel()
			<-process.done
			t.Fatal("unsupported platform returned a live ACP process")
		}
		assertRejected(err)
	})
	t.Run("runner", func(t *testing.T) {
		runner, err := NewACPRunner(profile)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = runner.Close() })
		_, err = runner.Run(t.Context(), AgentRequest{
			ChatID: fixture.ID, TurnID: chatmodel.NewID(), Backend: backend,
			WorkingDirectory: fixture.Directory, Prompt: "spawn-child",
		}, nil)
		assertRejected(err)
		if err := runner.Close(); err != nil {
			t.Fatal(err)
		}
	})
}
