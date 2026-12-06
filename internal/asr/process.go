package asr

import (
	"context"
	"os/exec"

	"spool/internal/executil"
)

func backgroundCommand(ctx context.Context, executable string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, executable, args...)
	executil.HideWindow(cmd)
	return cmd
}
