package agent

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"

	"spool/internal/executil"
	"spool/internal/privatedir"
)

func claudePromptScratchDir() (string, error) {
	base, wrapped, err := claudePromptTempBase()
	if err != nil {
		return "", err
	}
	if !wrapped {
		account, err := user.Current()
		if err != nil {
			return "", err
		}
		parent := filepath.Join(base, "spool-"+account.Uid)
		namespace, err := privatedir.OpenDirectory(parent, false)
		if err != nil {
			return "", err
		}
		defer namespace.Close()
		base = filepath.Join(parent, "spool")
		if err := os.MkdirAll(base, 0700); err != nil {
			return "", err
		}
	}
	// File modes alone do not restrict access on Windows. Give the directory
	// an explicit private DACL that the prompt file will inherit on creation.
	directory := filepath.Join(base, "agent-prompt."+newUUID())
	private, err := privatedir.OpenDirectory(directory, false)
	if err != nil {
		return "", err
	}
	_ = private.Close()
	return directory, nil
}

func configureAgentCommand(cmd *exec.Cmd) {
	executil.HideWindow(cmd)
}
