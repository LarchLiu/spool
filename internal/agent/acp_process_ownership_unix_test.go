//go:build linux

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	chatmodel "spool/internal/model"

	"golang.org/x/sys/unix"
)

const acpOwnershipHelperEnv = "SPOOL_TEST_ACP_OWNERSHIP_HELPER"

// 这个独立子进程 fixture 不使用 TestMain home 或真实应用数据。
// 后代重定向全部 stdio，并可脱离原始 group、session 和祖先链。
// 每个 helper 都使用调用方拥有的 t.TempDir。
func TestACPOwnershipHelperProcess(t *testing.T) {
	mode := os.Getenv(acpOwnershipHelperEnv)
	if mode == "" {
		return
	}
	if mode == "worker" {
		ownershipWritePID("worker-pid", os.Getpid())
		for {
			time.Sleep(time.Hour)
		}
	}
	if mode == "intermediate" {
		ownershipSpawn("worker", true, false)
		os.Exit(0)
	}
	if mode == "signed-intermediate" {
		ownershipSpawnSleep()
		os.Exit(0)
	}
	if mode == "exit-root" {
		ownershipSpawn("worker", true, false)
		ownershipWaitWorker()
		os.Exit(0)
	}
	if mode != "protocol" {
		os.Exit(9)
	}
	decoder := json.NewDecoder(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	respond := func(id any, result any) {
		if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result}); err != nil {
			os.Exit(8)
		}
	}
	for {
		var message struct {
			ID     any             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := decoder.Decode(&message); err != nil {
			os.Exit(0)
		}
		switch message.Method {
		case "initialize":
			respond(message.ID, map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}})
		case "session/new":
			respond(message.ID, map[string]any{"sessionId": "owned-fixture"})
		case "session/prompt":
			var params struct {
				Prompt []struct{ Text string } `json:"prompt"`
			}
			if json.Unmarshal(message.Params, &params) != nil || len(params.Prompt) != 1 {
				os.Exit(8)
			}
			scenario := params.Prompt[0].Text
			mode := "worker"
			if scenario == "double-fork" {
				mode = "intermediate"
			}
			if scenario == "signed-double-fork" {
				mode = "signed-intermediate"
			}
			if scenario == "signed-setsid" || scenario == "signed-exit" {
				ownershipSpawnSleep()
			} else {
				ownershipSpawn(mode, scenario != "detached-group", scenario == "detached-group")
			}
			ownershipWaitWorker()
			if scenario == "exit" || scenario == "signed-exit" {
				respond(message.ID, map[string]any{"stopReason": "end_turn"})
				os.Exit(0)
			}
			if scenario == "crash" {
				os.Exit(7)
			}
		case "session/cancel":
			// 故意忽略协议取消，让 Stop 验证宿主强制回收 owned 进程，
			// 而不是依赖 Agent 的配合。
		}
	}
}

func ownershipWritePID(name string, pid int) {
	if err := os.WriteFile(filepath.Join(os.Getenv("SPOOL_TEST_ACP_OWNERSHIP_DIR"), name), []byte(strconv.Itoa(pid)), 0600); err != nil {
		os.Exit(8)
	}
}

func ownershipWaitWorker() {
	path := filepath.Join(os.Getenv("SPOOL_TEST_ACP_OWNERSHIP_DIR"), "worker-pid")
	for i := 0; i < 1000; i++ {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	os.Exit(8)
}

func ownershipSpawn(mode string, session, group bool) {
	executable, err := os.Executable()
	if err != nil {
		os.Exit(8)
	}
	cmd := exec.Command(executable, "-test.run=^TestACPOwnershipHelperProcess$")
	cmd.Env = ownershipHelperEnvironment(mode, os.Getenv("SPOOL_TEST_ACP_OWNERSHIP_DIR"))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: session, Setpgid: group}
	// exec.Cmd 的空 stdio 指向 /dev/null，所有权不依赖任何协议管道。
	if err := cmd.Start(); err != nil {
		os.Exit(8)
	}
	if mode == "intermediate" || mode == "signed-intermediate" {
		ownershipWritePID("intermediate-pid", cmd.Process.Pid)
	}
	go cmd.Wait()
}

func ownershipSpawnSleep() {
	cmd := exec.Command("sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		os.Exit(8)
	}
	ownershipWritePID("worker-pid", cmd.Process.Pid)
	go cmd.Wait()
}

func ownershipHelperEnvironment(mode, directory string) []string {
	var env []string
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, acpOwnershipHelperEnv+"=") && !strings.HasPrefix(entry, "SPOOL_TEST_ACP_OWNERSHIP_DIR=") {
			env = append(env, entry)
		}
	}
	env = append(env, acpOwnershipHelperEnv+"="+mode, "SPOOL_TEST_ACP_OWNERSHIP_DIR="+directory)
	if !strings.Contains(os.Getenv("GORACE"), "atexit_sleep_ms=") {
		env = append(env, "GORACE="+os.Getenv("GORACE")+" atexit_sleep_ms=0")
	}
	return env
}

func ownershipFixturePID(t *testing.T, directory, name string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(filepath.Join(directory, name))
		pid, parseErr := strconv.Atoi(string(data))
		if err == nil && parseErr == nil && pid > 1 {
			return pid
		}
		if time.Now().After(deadline) {
			t.Fatalf("helper did not publish %s: %v %v", name, err, parseErr)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func startUnownedProcessSentinel(t *testing.T, executable string) *exec.Cmd {
	t.Helper()
	directory := t.TempDir()
	cmd := exec.Command(executable, "-test.run=^TestACPOwnershipHelperProcess$")
	for _, entry := range ownershipHelperEnvironment("worker", directory) {
		if !strings.HasPrefix(entry, agentProcessOwnerEnv+"=") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill() // The original os.Process is retained, not a stale PID.
		_ = cmd.Wait()
	})
	ownershipFixturePID(t, directory, "worker-pid")
	return cmd
}

func TestACPRunnerDetachedProcessCleanup(t *testing.T) {
	tests := []struct{ prompt, action string }{
		{"setsid", "stop"}, {"setsid", "close"}, {"detached-group", "stop"},
		{"double-fork", "close"}, {"signed-setsid", "stop"}, {"signed-double-fork", "close"},
		{"exit", "exit"}, {"signed-exit", "exit"}, {"crash", "exit"},
	}
	for _, test := range tests {
		t.Run(test.prompt+"/"+test.action, func(t *testing.T) {
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			sentinel := startUnownedProcessSentinel(t, executable)
			directory := t.TempDir()
			backend := chatmodel.Backend("acp:ownership")
			profile := ACPProfile{Backend: backend, Executable: executable,
				Args: []string{"-test.run=^TestACPOwnershipHelperProcess$"},
				Env:  ownershipHelperEnvironment("protocol", directory)}
			request := AgentRequest{Backend: backend, ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), WorkingDirectory: directory, Prompt: test.prompt}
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
				t.Fatalf("helper failed before session: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("helper did not initialize")
			}
			worker := ownershipFixturePID(t, directory, "worker-pid")
			registerOwnedProcessCleanup(t, process.cmd, worker)
			if test.action != "exit" {
				if !processIsRunning(worker) {
					t.Fatal("detached worker exited before Stop/Close")
				}
				group, err := syscall.Getpgid(worker)
				if err != nil || group == process.cmd.Process.Pid {
					t.Fatalf("worker did not detach its process group: %d %v", group, err)
				}
				if test.prompt != "detached-group" {
					if session, err := unix.Getsid(worker); err != nil || session != worker {
						t.Fatalf("worker did not create a detached session: %d %v", session, err)
					}
				}
			}
			if test.prompt == "double-fork" || test.prompt == "signed-double-fork" {
				intermediate := ownershipFixturePID(t, directory, "intermediate-pid")
				waitOwnedProcessExit(t, intermediate)
			}
			if test.action == "stop" {
				runner.Stop(request.ChatID)
			} else if test.action == "close" {
				if err := runner.Close(); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-finished:
				if test.prompt == "crash" && err == nil || test.action != "exit" && !errors.Is(err, context.Canceled) {
					t.Fatalf("unexpected completion: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("owned run did not finish")
			}
			if err := runner.Close(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-process.done:
			default:
				t.Fatal("Close returned before process cleanup")
			}
			waitOwnedProcessExit(t, process.cmd.Process.Pid)
			waitOwnedProcessExit(t, worker)
			if !processIsRunning(sentinel.Process.Pid) {
				t.Fatal("cleanup killed an untagged, same-UID process")
			}
		})
	}
}

func waitOwnedProcessExit(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for processIsRunning(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("owned process %d survived cleanup", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestOwnedAgentProcessControlAfterRootWait(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestACPOwnershipHelperProcess$")
	cmd.Env = ownershipHelperEnvironment("exit-root", directory)
	control, err := configureOwnedAgentCommand(cmd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = control.stop(); _ = cmd.Wait() })
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := control.started(); err != nil {
		_ = control.stop()
		_ = cmd.Wait()
		t.Fatal(err)
	}
	worker := ownershipFixturePID(t, directory, "worker-pid")
	registerOwnedProcessCleanup(t, cmd, worker)
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if !processIsRunning(worker) {
		t.Fatal("fixture worker did not survive its already-waited parent")
	}
	var group sync.WaitGroup
	for range 4 {
		group.Go(func() {
			if err := control.stop(); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	waitOwnedProcessExit(t, worker)
}

func TestOwnedAgentProcessControlIndependentOwners(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var commands []*exec.Cmd
	var controls []agentProcessControl
	for range 2 {
		directory := t.TempDir()
		cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestACPOwnershipHelperProcess$")
		cmd.Env = ownershipHelperEnvironment("worker", directory)
		control, err := configureOwnedAgentCommand(cmd)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = control.stop(); _ = cmd.Wait() })
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if err := control.started(); err != nil {
			t.Fatal(err)
		}
		ownershipFixturePID(t, directory, "worker-pid")
		commands, controls = append(commands, cmd), append(controls, control)
	}
	if ownedCommandOwnershipTag(commands[0]) == ownedCommandOwnershipTag(commands[1]) {
		t.Fatal("independent commands share ownership")
	}
	if err := controls[0].stop(); err != nil {
		t.Fatal(err)
	}
	_ = commands[0].Wait()
	if err := controls[0].stop(); err != nil {
		t.Fatal(err)
	}
	if !processIsRunning(commands[1].Process.Pid) {
		t.Fatal("stopping one owner killed another tagged session")
	}
}

func TestOwnedAgentProcessControlCancelledBeforeStart(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestACPOwnershipHelperProcess$")
	cmd.Env = ownershipHelperEnvironment("worker", t.TempDir())
	cmd.Env = append(cmd.Env, agentProcessOwnerEnv+"=old-owner", agentProcessOwnerEnv+"=another-old-owner")
	control, err := configureOwnedAgentCommand(cmd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = control.stop(); _ = cmd.Wait() })
	if err := control.stop(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := control.started(); err == nil {
		t.Fatal("cancelled ownership accepted a later start")
	}
	_ = cmd.Wait()
	waitOwnedProcessExit(t, cmd.Process.Pid)
	if tag := ownedCommandOwnershipTag(cmd); tag == "" || tag == agentProcessOwnerEnv+"=old-owner" || tag == agentProcessOwnerEnv+"=another-old-owner" {
		t.Fatal("configured command did not acquire an independent owner tag")
	}
}
