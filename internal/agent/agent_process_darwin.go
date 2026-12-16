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
)

const agentGroupLauncherFlag = "--spool-agent-group-launcher"

// launcher 自己保持进程组 leader；宿主从不向一个已回收的 PID／PGID 发信号。
func init() {
	if len(os.Args) < 3 || os.Args[1] != agentGroupLauncherFlag {
		return
	}
	control := os.NewFile(3, "agent-group-control")
	if control == nil {
		os.Exit(125)
	}
	syscall.CloseOnExec(3)
	child := exec.Command(os.Args[2], os.Args[3:]...)
	var childMu sync.Mutex
	go func() {
		reader := bufio.NewReader(control)
		for {
			line, err := reader.ReadString('\n')
			if err == nil && line == "interrupt\n" {
				childMu.Lock()
				if child.Process != nil {
					_ = child.Process.Signal(os.Interrupt)
				}
				childMu.Unlock()
				continue
			}
			// 显式停止或宿主退出导致 EOF，只终止这个存活 leader 的本组。
			_ = syscall.Kill(-os.Getpid(), syscall.SIGKILL)
			os.Exit(125)
		}
	}()
	child.Stdin = os.Stdin
	// 使用受管管道，避免 detached 后代继承宿主 stdout FD 而阻塞协议 EOF。
	child.Stdout = agentLauncherWriter{os.Stdout}
	child.Stderr = agentLauncherWriter{os.Stderr}
	child.WaitDelay = agentExitGracePeriod
	childMu.Lock()
	err := child.Start()
	childMu.Unlock()
	if err == nil {
		err = child.Wait()
	}
	if err != nil {
		_, _ = io.WriteString(os.Stderr, "Agent child exited\n")
	}
	_ = os.Stdout.Close()
	_ = os.Stderr.Close()
	// 即使 Agent 已退出仍保持组身份，等待宿主控制消息再结束本组。
	select {}
}

type agentLauncherWriter struct{ writer io.Writer }

func (w agentLauncherWriter) Write(body []byte) (int, error) { return w.writer.Write(body) }

// configureAgentGroupCommand 用存活的 leader 固定本次启动的进程组身份。
// 它只提供本地可信 CLI 的进程生命周期管理，不提供沙箱隔离。
func configureAgentGroupCommand(cmd *exec.Cmd) (agentProcessControl, error) {
	self, err := os.Executable()
	if err != nil {
		return agentProcessControl{}, err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return agentProcessControl{}, err
	}
	binary, args := cmd.Path, append([]string(nil), cmd.Args[1:]...)
	cmd.Path = self
	cmd.Args = append([]string{self, agentGroupLauncherFlag, binary}, args...)
	cmd.ExtraFiles = []*os.File{reader}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var once sync.Once
	var stopErr error
	stop := func() error {
		once.Do(func() {
			_ = reader.Close()
			if cmd.Process != nil {
				if _, err := io.WriteString(writer, "stop\n"); err != nil {
					stopErr = errors.New("Agent cleanup_unverified: process-group anchor disappeared")
				}
			}
			_ = writer.Close()
		})
		return stopErr
	}
	cmd.Cancel = stop
	return agentProcessControl{started: func() error { return reader.Close() }, stop: stop, interrupt: func() error { _, err := io.WriteString(writer, "interrupt\n"); return err }}, nil
}
