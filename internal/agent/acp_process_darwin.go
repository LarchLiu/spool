//go:build darwin

package agent

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"

	chatmodel "spool/internal/model"
)

const acpGroupLauncherFlag = "--spool-acp-group-launcher"

// launcher 自己保持进程组 leader；宿主从不向一个已回收的 PID／PGID 发信号。
func init() {
	if len(os.Args) < 3 || os.Args[1] != acpGroupLauncherFlag {
		return
	}
	control := os.NewFile(3, "acp-group-control")
	if control == nil {
		os.Exit(125)
	}
	syscall.CloseOnExec(3)
	go func() {
		reader := bufio.NewReader(control)
		// 显式停止或宿主退出导致 EOF，都仅终止这个仍存活 leader 的本组。
		_, _ = reader.ReadString('\n')
		_ = syscall.Kill(-os.Getpid(), syscall.SIGKILL)
		os.Exit(125)
	}()
	child := exec.Command(os.Args[2], os.Args[3:]...)
	child.Stdin = os.Stdin
	// 使用受管管道，避免 detached 后代继承宿主 stdout FD 而阻塞协议 EOF。
	child.Stdout = acpLauncherWriter{os.Stdout}
	child.Stderr = acpLauncherWriter{os.Stderr}
	child.WaitDelay = agentExitGracePeriod
	err := child.Run()
	if err != nil {
		_, _ = io.WriteString(os.Stderr, "ACP child exited\n")
	}
	_ = os.Stdout.Close()
	_ = os.Stderr.Close()
	// 即使 Agent 已退出仍保持组身份，等待宿主控制消息再结束本组。
	select {}
}

type acpLauncherWriter struct{ writer io.Writer }

func (w acpLauncherWriter) Write(body []byte) (int, error) { return w.writer.Write(body) }

func configureTrustedACPCommand(cmd *exec.Cmd, profile ACPProfile) (acpProcessControl, error) {
	if !profile.trustedProcessGroup || profile.Backend != chatmodel.BackendAntigravity {
		return acpProcessControl{}, errors.New("ACP trusted process-group policy is unavailable")
	}
	self, err := os.Executable()
	if err != nil {
		return acpProcessControl{}, err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return acpProcessControl{}, err
	}
	binary, args := cmd.Path, append([]string(nil), cmd.Args[1:]...)
	cmd.Path = self
	cmd.Args = append([]string{self, acpGroupLauncherFlag, binary}, args...)
	cmd.ExtraFiles = []*os.File{reader}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var once sync.Once
	var stopErr error
	stop := func() error {
		once.Do(func() {
			_ = reader.Close()
			if cmd.Process != nil {
				if _, err := io.WriteString(writer, "stop\n"); err != nil {
					stopErr = errors.New("ACP cleanup_unverified: process-group anchor disappeared")
				}
			}
			_ = writer.Close()
		})
		return stopErr
	}
	cmd.Cancel = stop
	return acpProcessControl{started: func() error { return reader.Close() }, stop: stop}, nil
}
