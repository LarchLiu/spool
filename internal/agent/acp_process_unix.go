//go:build linux

package agent

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

const acpProcessOwnerEnv = "SPOOL_ACP_PROCESS_OWNER"

// 每次启动的继承标记不受 setsid、double-fork、父进程变更和 stdio 重定向影响。
// 这是针对可信本地 executable 的所有权追踪，不是沙箱；后代仍能主动移除标记或环境。
type acpUnixProcess struct {
	pid   int
	birth uint64
}

func configureACPCommand(cmd *exec.Cmd) (acpProcessControl, error) {
	if err := checkACPPidfdSupport(); err != nil {
		return acpProcessControl{}, fmt.Errorf("ACP process ownership requires pidfds: %w", err)
	}
	if _, err := listACPProcesses(); err != nil {
		return acpProcessControl{}, fmt.Errorf("ACP process ownership: %w", err)
	}
	configureAgentEnvironment(cmd)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	tag := acpProcessOwnerEnv + "=" + rand.Text()
	env := cmd.Environ()
	cmd.Env = make([]string, 0, len(env)+1)
	for _, entry := range env {
		if !strings.HasPrefix(entry, acpProcessOwnerEnv+"=") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, tag)

	var mu sync.Mutex
	stopped := false
	var stopErr error
	cleanup := func() error {
		var err error
		if cmd.Process != nil {
			// Wait 后不能向旧 PGID 发送信号，它可能已被其他会话复用。
			// os.Process 保留原始根进程的身份。
			if killErr := cmd.Process.Kill(); !errors.Is(killErr, os.ErrProcessDone) {
				err = killErr
			}
		}
		return errors.Join(err, stopACPTaggedProcesses(tag))
	}
	stop := func() error {
		mu.Lock()
		defer mu.Unlock()
		if !stopped {
			stopped = true
			stopErr = cleanup()
		}
		return stopErr
	}
	cmd.Cancel = stop
	started := func() error {
		mu.Lock()
		defer mu.Unlock()
		if stopped {
			// 取消可能早于 cmd.Start 发布根进程；也必须回收随后启动的进程，
			// 不能只执行第一次 stop 的清理。
			stopErr = errors.Join(stopErr, cleanup())
			return errors.Join(errors.New("ACP process ownership was cancelled during startup"), stopErr)
		}
		deadline := time.Now().Add(250 * time.Millisecond)
		for {
			matches, err := acpRootHasTag(cmd.Process.Pid, tag)
			if matches && err == nil {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("ACP process ownership tag is unreadable: %w", errors.Join(err, os.ErrPermission))
			}
			// /proc 可能短暂暴露 exec 切换中的子进程；只接受已验证的标记，
			// 或原始根进程确实已经退出的情况。
			time.Sleep(5 * time.Millisecond)
		}
	}
	return acpProcessControl{started: started, stop: stop}, nil
}

func stopACPTaggedProcesses(tag string) error {
	deadline := time.Now().Add(agentExitGracePeriod)
	empty := false
	for {
		processes, err := listACPProcesses()
		if err != nil {
			return fmt.Errorf("enumerate ACP owned processes: %w", err)
		}
		found := false
		for _, process := range processes {
			matches, err := acpProcessHasTag(process, tag)
			if err != nil || !matches {
				// 无关进程的环境可能有意设为不可读；不能仅凭 PID、名称或 UID 杀进程。
				continue
			}
			found = true
			if err := killACPTaggedProcess(process, tag); err != nil {
				return fmt.Errorf("stop ACP owned process %d: %w", process.pid, err)
			}
		}
		if !found && empty {
			return nil
		}
		empty = !found
		if time.Now().After(deadline) {
			return errors.New("ACP owned processes did not exit before cleanup deadline")
		}
		// 信号异步交付；重复扫描，直到所有可观测的 owned 进程（包括关闭期间
		// 派生的进程）都已退出，僵尸进程不再视为运行中。
		time.Sleep(10 * time.Millisecond)
	}
}
