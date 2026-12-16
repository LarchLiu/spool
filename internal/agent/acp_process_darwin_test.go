//go:build darwin

package agent

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func darwinACPProcess(t *testing.T) (*acpProcess, []int) {
	t.Helper()
	directory := t.TempDir()
	pidfile := filepath.Join(directory, "pids")
	profile := AntigravityProfile("/bin/sh")
	profile.Args = []string{"-c", `/bin/sleep 60 & printf '%s %s\n' "$$" "$!" > "$1"; wait`, "fixture", pidfile}
	p, err := startACPProcess(profile, "/bin/sh", directory, os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	var pids []int
	t.Cleanup(func() {
		p.cancel()
		<-p.done
		// 异常锚点测试只能按已记录的本次 fixture PID 清理，不用旧 PGID。
		if p.cleanupErr != nil {
			for _, pid := range pids {
				if group, err := syscall.Getpgid(pid); err == nil && group == p.cmd.Process.Pid {
					_ = syscall.Kill(pid, syscall.SIGKILL)
					deadline := time.Now().Add(3 * time.Second)
					for darwinProcessAlive(pid) && time.Now().Before(deadline) {
						time.Sleep(10 * time.Millisecond)
					}
					if darwinProcessAlive(pid) {
						t.Errorf("owned fixture did not exit: %d", pid)
					}
				}
			}
		}
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		body, err := os.ReadFile(pidfile)
		if err == nil {
			fields := strings.Fields(string(body))
			if len(fields) == 2 {
				for _, field := range fields {
					pid, err := strconv.Atoi(field)
					if err != nil || pid <= 1 {
						t.Fatal("invalid owned PID")
					}
					pids = append(pids, pid)
				}
				return p, pids
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("owned fixture did not start")
	return nil, nil
}

func darwinProcessAlive(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return false
	}
	state, err := exec.Command("/bin/ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	return err == nil && !strings.HasPrefix(strings.TrimSpace(string(state)), "Z")
}

func TestACPTrustedDarwinStopsSameGroupDescendants(t *testing.T) {
	p, pids := darwinACPProcess(t)
	p.cancel()
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Fatal("group stop did not finish")
	}
	if p.cleanupErr != nil {
		t.Fatal(p.cleanupErr)
	}
	deadline := time.Now().Add(3 * time.Second)
	for _, pid := range pids {
		for {
			if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
				break
			}
			state, err := exec.Command("/bin/ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
			if err != nil || strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("owned descendant still runs", pid)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func TestACPTrustedDarwinMissingAnchorIsUnverified(t *testing.T) {
	p, _ := darwinACPProcess(t)
	if err := p.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Fatal("anchor failure did not finish")
	}
	if p.cleanupErr == nil || !strings.Contains(p.cleanupErr.Error(), "cleanup_unverified") {
		t.Fatal("missing anchor was treated as verified cleanup", p.cleanupErr)
	}
	id := chatmodel.NewID()
	acpRunner := acpTestRunner(t, p.profile)
	acpRunner.chats[id] = &acpChat{profile: p.profile, process: p}
	runner := NewRunner(nil, acpRunner)
	t.Cleanup(func() { _ = runner.Close() })
	if err := runner.StopAndWait(t.Context(), id); err == nil || !strings.Contains(err.Error(), "cleanup_unverified") {
		t.Fatal("public stop hid the missing-anchor cleanup failure", err)
	}
	if _, err := runner.Prepare(t.Context(), AgentRequest{ChatID: id, Backend: p.profile.Backend, WorkingDirectory: p.cmd.Dir}); err == nil || !strings.Contains(err.Error(), "cleanup_unverified") {
		t.Fatal("missing anchor allowed rebuilding the chat", err)
	}
}

func TestACPTrustedDarwinChildExitDoesNotDeadlock(t *testing.T) {
	directory := t.TempDir()
	profile := AntigravityProfile("/bin/sh")
	profile.Args = []string{"-c", "exit 1"}
	p, err := startACPProcess(profile, "/bin/sh", directory, os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		p.cancel()
		<-p.done
		t.Fatal("child exit deadlocked darwin ACP process instead of closing stdout")
	}
	if p.cleanupErr != nil {
		t.Fatal("unexpected cleanup error after child exit:", p.cleanupErr)
	}
}
