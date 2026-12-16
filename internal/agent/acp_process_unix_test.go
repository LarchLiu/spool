//go:build linux

package agent

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func ownedCommandOwnershipTag(cmd *exec.Cmd) string {
	for _, entry := range cmd.Environ() {
		if strings.HasPrefix(entry, agentProcessOwnerEnv+"=") {
			return entry
		}
	}
	return ""
}

func registerOwnedProcessCleanup(t *testing.T, cmd *exec.Cmd, pid int) {
	t.Helper()
	processes, err := listOwnedProcesses()
	if err != nil {
		t.Fatal(err)
	}
	for _, process := range processes {
		if process.pid == pid {
			tag := ownedCommandOwnershipTag(cmd)
			t.Cleanup(func() { _ = killOwnedTaggedProcess(process, tag) })
			return
		}
	}
}

func TestACPRunnerOwnedProcessTreeCleanup(t *testing.T) {
	for _, prompt := range []string{"spawn-child", "spawn-grandchild", "exit-child", "crash-child"} {
		t.Run(prompt, func(t *testing.T) {
			request, profile := acpFixture(t)
			request.Prompt = prompt
			runner := acpTestRunner(t, profile)
			processes := make(chan *acpProcess, 1)
			finished := make(chan error, 1)
			go func() {
				_, err := runner.Run(t.Context(), request, func(event AgentEvent) error {
					if event.Type == "session" {
						runner.mu.Lock()
						processes <- runner.chats[request.ChatID].process
						runner.mu.Unlock()
					}
					return nil
				})
				finished <- err
			}()
			var process *acpProcess
			select {
			case process = <-processes:
			case err := <-finished:
				t.Fatalf("ACP process failed before session: %v", err)
			case <-time.After(3 * time.Second):
				t.Fatal("ACP process did not start")
			}
			pids := []int{process.cmd.Process.Pid}
			for _, name := range []string{"acp-child-pid", "acp-grandchild-pid"} {
				if name == "acp-grandchild-pid" && prompt != "spawn-grandchild" {
					continue
				}
				pid, err := strconv.Atoi(strings.TrimSpace(string(waitACPFile(t, request, name))))
				if err != nil || pid <= 1 {
					t.Fatal("invalid owned process PID", pid, err)
				}
				pids = append(pids, pid)
				registerOwnedProcessCleanup(t, process.cmd, pid)
			}
			if prompt != "exit-child" && prompt != "crash-child" {
				for _, pid := range pids[1:] {
					if !processIsRunning(pid) {
						t.Fatal("fixture child exited before stop", pid)
					}
				}
				runner.Stop(request.ChatID)
			}
			select {
			case err := <-finished:
				if prompt == "exit-child" && err != nil || prompt == "crash-child" && err == nil || prompt != "exit-child" && prompt != "crash-child" && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("owned turn did not finish")
			}
			if err := runner.Close(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-process.done:
			default:
				t.Fatal("Close returned before process cleanup")
			}
			for _, pid := range pids {
				deadline := time.Now().Add(2 * time.Second)
				for processIsRunning(pid) {
					if time.Now().After(deadline) {
						t.Fatal("owned process survived cleanup", pid)
					}
					time.Sleep(20 * time.Millisecond)
				}
			}
		})
	}
}
