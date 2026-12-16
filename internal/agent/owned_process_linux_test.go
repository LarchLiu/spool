package agent

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestLinuxOwnedProcessRejectsStaleIdentity(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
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
	process, alive, err := readOwnedProcStat(cmd.Process.Pid)
	if err != nil || !alive {
		t.Fatalf("owned helper is not alive: %v", err)
	}
	process.birth++ // A cached identity no longer describes this PID.
	if err := killOwnedTaggedProcess(process, ownedCommandOwnershipTag(cmd)); err != nil {
		t.Fatal(err)
	}
	if !processIsRunning(cmd.Process.Pid) {
		t.Fatal("cleanup signaled a process with a mismatched start identity")
	}
}

func TestLinuxOwnedProcessBirth(t *testing.T) {
	for _, test := range []struct {
		name, state string
		alive       bool
	}{
		{"worker (with) spaces", "S", true}, {"zombie", "Z", false}, {"dead", "X", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			stat := "123 (" + test.name + ") " + test.state + strings.Repeat(" 0", 18) + " 54321 0 0"
			birth, alive, err := linuxProcessBirth(stat)
			if err != nil || birth != 54321 || alive != test.alive {
				t.Fatalf("birth=%d alive=%v err=%v", birth, alive, err)
			}
		})
	}
	for _, stat := range []string{"", "123 (worker) S 1", "123 worker S 1"} {
		if _, _, err := linuxProcessBirth(stat); err == nil {
			t.Fatal("accepted incomplete process stat")
		}
	}
}
