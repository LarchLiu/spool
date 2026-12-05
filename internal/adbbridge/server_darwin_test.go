//go:build darwin && !ios

package adbbridge

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ebitengine/purego"
)

func processCoalitions(t *testing.T, pid int) [2]uint64 {
	t.Helper()
	lib, err := purego.Dlopen("/usr/lib/libproc.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		t.Fatal(err)
	}
	defer purego.Dlclose(lib)
	var info func(int32, int32, uint64, *[5]uint64, int32) int32
	purego.RegisterLibFunc(&info, lib, "proc_pidinfo")
	// PROC_PIDCOALITIONINFO: resource and jetsam IDs, then three reserved
	// uint64s. This diagnostic is never called by production code.
	var coalitions [5]uint64
	if size := info(int32(pid), 20, 0, &coalitions, 40); size != 40 {
		t.Fatalf("read process %d coalitions: returned %d bytes", pid, size)
	}
	return [2]uint64{coalitions[0], coalitions[1]}
}

func TestDarwinADBStartupPreservesEnvironmentAndDirectory(t *testing.T) {
	client, err := loadADBLaunchd()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	output := filepath.Join(root, "output")
	cmd := exec.Command("/bin/sh", "-c", `printf '%s|%s|%s' "$SPOOL_ADB_TEST_VALUE" "$PWD" "$2" > "$1"`, "adb-test", output, "argument with spaces")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "SPOOL_ADB_TEST_VALUE=old", "SPOOL_ADB_TEST_VALUE=effective")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := client.run(ctx, cmd); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(output)
	if err != nil || string(data) != "effective|"+root+"|argument with spaces" {
		t.Fatalf("job environment, directory or arguments changed: %q, %v", data, err)
	}
	if err := client.run(ctx, exec.Command("/bin/sh", "-c", "exit 17")); err == nil {
		t.Error("failed startup reported success")
	}
	if err := client.run(ctx, exec.Command("/bin/sh", "nul\x00argument")); !errors.Is(err, syscall.EINVAL) {
		t.Errorf("invalid argument: %v", err)
	}
}

func TestDarwinADBStartupCancelsAndRemovesItsJob(t *testing.T) {
	client, err := loadADBLaunchd()
	if err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(t.TempDir(), "startup.pid")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	var commandErr error
	go func() {
		commandErr = client.run(ctx, exec.Command("/bin/sh", "-c", `printf '%s' "$$" > "$1"; exec /bin/sleep 60`, "adb-test", pidFile))
		close(done)
	}()
	var pid int
	t.Cleanup(func() {
		cancel()
		<-done
		deadline := time.Now().Add(3 * time.Second)
		for pid > 0 && syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if pid > 0 && syscall.Kill(pid, 0) == nil {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Error("canceled startup process did not exit")
		}
	})
	deadline := time.Now().Add(3 * time.Second)
	for pid == 0 && time.Now().Before(deadline) {
		data, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(string(data))
		if pid == 0 {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if pid == 0 {
		t.Fatal("startup process did not start")
	}
	cancel()
	select {
	case <-done:
		if commandErr != context.Canceled {
			t.Errorf("canceled startup: %v", commandErr)
		}
	case <-time.After(3 * time.Second):
		t.Error("startup did not honor cancellation")
	}
	output, err := exec.Command("/bin/launchctl", "list").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(output), "\n") {
		if strings.Contains(line, "com.cloudgeek.spool.adb-start."+strconv.Itoa(os.Getpid())+".") {
			t.Errorf("startup left a transient launchd job behind: %s (canceled PID %d)", line, pid)
		}
	}
}

func TestDarwinADBStartupWaitsForJobRemoval(t *testing.T) {
	client, err := loadADBLaunchd()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	pidFile, stopping, release := filepath.Join(root, "startup.pid"), filepath.Join(root, "stopping"), filepath.Join(root, "release")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	var commandErr error
	go func() {
		commandErr = client.run(ctx, exec.Command("/bin/sh", "-c", `
trap 'printf stopping > "$2"; while [ ! -e "$3" ]; do /bin/sleep 0.01; done; exit 0' TERM
printf '%s' "$$" > "$1"
while :; do /bin/sleep 0.01; done
`, "adb-test", pidFile, stopping, release))
		close(done)
	}()
	var pid int
	t.Cleanup(func() {
		cancel()
		_ = os.WriteFile(release, nil, 0600)
		<-done
		deadline := time.Now().Add(3 * time.Second)
		for pid > 0 && syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if pid > 0 && syscall.Kill(pid, 0) == nil {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Error("canceled startup process did not exit")
		}
	})
	deadline := time.Now().Add(3 * time.Second)
	for pid == 0 && time.Now().Before(deadline) {
		data, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(string(data))
		if pid == 0 {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if pid == 0 {
		t.Fatal("startup process did not start")
	}
	cancel()
	deadline = time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(stopping); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("startup did not receive SIGTERM")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case <-done:
		t.Fatalf("startup returned before its job finished stopping: %v", commandErr)
	default:
	}
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		if commandErr != context.Canceled {
			t.Errorf("canceled startup: %v", commandErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("startup did not finish after its job exited")
	}
}

// Let a real client autostart a daemon. A private port and Android home keep
// the host's shared server, keys and phones untouched, including during cleanup.
func TestDarwinADBServerHasAnIndependentCoalition(t *testing.T) {
	path, ok := Locate()
	if !ok {
		t.Skip("adb is not installed")
	}
	root := t.TempDir()
	reserved, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(reserved.Addr().(*net.TCPAddr).Port)
	_ = reserved.Close()
	cli := CLI{Path: path, Env: []string{
		"HOME=" + root, "ADB_VENDOR_KEYS=", "ADB_USB=0", "ADB_EMU=0", "ADB_MDNS=0",
		"ADB_SERVER_SOCKET=tcp:" + port,
	}}
	// A numeric host prevents cleanup from autostarting another daemon.
	connected := cli
	connected.Env = append(append([]string{}, cli.Env...), "ADB_SERVER_SOCKET=tcp:127.0.0.1:"+port)
	var pid int
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if output, err := connected.run(ctx, 0, "", "kill-server"); err != nil {
			t.Errorf("stop private adb server: %v: %s", err, output)
		}
		deadline := time.Now().Add(3 * time.Second)
		for pid > 0 && syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if pid > 0 && syscall.Kill(pid, 0) == nil {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Error("private adb daemon did not exit after kill-server")
		}
	})
	if err := cli.prepareServer(t.Context()); err != nil {
		t.Fatal(err)
	}
	findDaemon := func() int {
		output, err := exec.CommandContext(t.Context(), "/usr/sbin/lsof", "-nP", "-t", "-iTCP:"+port, "-sTCP:LISTEN").Output()
		if err != nil {
			t.Fatalf("find private adb daemon: %v", err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(output)))
		if err != nil {
			t.Fatalf("private daemon PID %q: %v", output, err)
		}
		return pid
	}
	pid = findDaemon()
	daemonCoalitions, launcherCoalitions := processCoalitions(t, pid), processCoalitions(t, os.Getpid())
	t.Logf("daemon coalitions=%v launcher coalitions=%v", daemonCoalitions, launcherCoalitions)
	if daemonCoalitions[0] == launcherCoalitions[0] {
		t.Error("shared daemon still belongs to Spool's resource coalition")
	}
	if output, err := connected.run(t.Context(), 3*time.Second, "", "devices"); err != nil || !strings.HasPrefix(output, "List of devices attached") {
		t.Fatalf("private daemon did not survive its startup job: %v: %s", err, output)
	}
	if _, err := os.Stat(filepath.Join(root, ".android", "adbkey")); err != nil {
		t.Fatalf("private daemon did not use its own Android home: %v", err)
	}
	if err := cli.prepareServer(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := findDaemon(); got != pid {
		t.Errorf("preparing ADB restarted an existing shared daemon: got %d, want %d", got, pid)
	}
}
