//go:build !darwin && !freebsd && !linux && !netbsd && !openbsd && !windows

package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

func claudePromptScratchDir() (string, error) {
	base, wrapped, err := claudePromptTempBase()
	if err != nil {
		return "", err
	}
	if !wrapped {
		base = filepath.Join(base, "spool-"+strconv.Itoa(os.Geteuid()), "spool")
		if err := os.MkdirAll(base, 0700); err != nil {
			return "", err
		}
	}
	return os.MkdirTemp(base, "agent-prompt.")
}

func configureAgentCommand(cmd *exec.Cmd) {}
