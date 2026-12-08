//go:build darwin || freebsd || linux || netbsd || openbsd

package agent

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
)

func claudePromptScratchDir() (string, error) {
	base, wrapped, err := claudePromptTempBase()
	if err != nil {
		return "", err
	}
	if !wrapped {
		uid := os.Geteuid()
		parent := filepath.Join(base, "spool-"+strconv.Itoa(uid))
		if err := os.Mkdir(parent, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		info, err := os.Lstat(parent)
		if err != nil {
			return "", err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !info.IsDir() || info.Mode().Perm()&0077 != 0 || !ok || stat.Uid != uint32(uid) {
			return "", &os.PathError{Op: "verify private temporary directory", Path: parent, Err: os.ErrPermission}
		}
		base = filepath.Join(parent, "spool")
		if err := os.MkdirAll(base, 0700); err != nil {
			return "", err
		}
	}
	return os.MkdirTemp(base, "agent-prompt.")
}

func configureAgentCommand(cmd *exec.Cmd) {
	configureAgentEnvironment(cmd)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
