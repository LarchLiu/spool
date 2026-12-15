//go:build race

package agentfixture

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestFixtureChildStillReportsRaces(t *testing.T) {
	t.Setenv("GORACE", "halt_on_error=1 exitcode=23")
	t.Setenv("SPOOL_TEST_FIXTURE_RACE", "1")
	fixture := New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, fixture.Binary, "--version").CombinedOutput()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 23 || !strings.Contains(string(output), "WARNING: DATA RACE") {
		t.Fatalf("fixture lost race detection or caller options: %v\n%s", err, output)
	}
}
