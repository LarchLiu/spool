//go:build unix

package wiki

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestWikiRejectsFIFOWithoutWriter(t *testing.T) {
	const rootEnv = "SPOOL_TEST_WIKI_FIFO_ROOT"
	if root := os.Getenv(rootEnv); root != "" {
		if _, err := Load(root, ""); !errors.Is(err, ErrInvalid) {
			t.Fatalf("load FIFO: %v", err)
		}
		return
	}
	root := t.TempDir()
	put(t, root, Directory+"/.business-wiki-state.json", State{GeneratedFiles: []string{"index.md"}})
	if err := unix.Mkfifo(filepath.Join(root, Directory, "index.md"), 0600); err != nil {
		t.Fatal(err)
	}
	// A subprocess deadline keeps a regression from hanging the test suite.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWikiRejectsFIFOWithoutWriter$")
	cmd.Env = append(os.Environ(), rootEnv+"="+root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("reader did not promptly reject FIFO without a writer: %v\n%s", err, out)
	}
}
