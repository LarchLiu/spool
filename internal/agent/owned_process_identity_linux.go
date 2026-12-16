package agent

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func checkOwnedPidfdSupport() error {
	fd, err := unix.PidfdOpen(os.Getpid(), 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	// 用信号 0 检查发送能力，不向宿主进程交付信号或改变其状态。
	return unix.PidfdSendSignal(fd, 0, nil, 0)
}

func listOwnedProcesses() ([]ownedProcessIdentity, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var processes []ownedProcessIdentity
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 {
			continue
		}
		process, alive, err := readOwnedProcStat(pid)
		if err == nil && alive {
			processes = append(processes, process)
		}
	}
	return processes, nil
}

func readOwnedProcStat(pid int) (ownedProcessIdentity, bool, error) {
	path := filepath.Join("/proc", strconv.Itoa(pid))
	info, err := os.Stat(path)
	if err != nil {
		return ownedProcessIdentity{}, false, err
	}
	if info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return ownedProcessIdentity{}, false, os.ErrPermission
	}
	data, err := os.ReadFile(filepath.Join(path, "stat"))
	if err != nil {
		return ownedProcessIdentity{}, false, err
	}
	birth, alive, err := linuxProcessBirth(string(data))
	return ownedProcessIdentity{pid: pid, birth: birth}, alive, err
}

func linuxProcessBirth(stat string) (uint64, bool, error) {
	// comm（字段 2）可能包含空格和括号；最后一个右括号之后从 state（字段 3）
	// 开始，starttime 是字段 22。
	end := strings.LastIndexByte(stat, ')')
	if end < 0 {
		return 0, false, errors.New("invalid Agent process stat")
	}
	fields := strings.Fields(stat[end+1:])
	if len(fields) < 20 {
		return 0, false, errors.New("incomplete Agent process stat")
	}
	birth, err := strconv.ParseUint(fields[19], 10, 64)
	return birth, fields[0] != "Z" && fields[0] != "X", err
}

func ownedRootHasTag(pid int, tag string) (bool, error) {
	process, alive, err := readOwnedProcStat(pid)
	if errors.Is(err, os.ErrNotExist) || err == nil && !alive {
		return true, nil // 根进程在启动阶段退出，停止时仍需扫描后代。
	}
	if err != nil {
		return false, err
	}
	matches, err := ownedProcessHasTag(process, tag)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	return matches, err
}

func ownedProcessHasTag(process ownedProcessIdentity, tag string) (bool, error) {
	current, alive, err := readOwnedProcStat(process.pid)
	if err != nil || !alive || current != process {
		return false, err
	}
	env, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(process.pid), "environ"))
	if err != nil {
		return false, err
	}
	for _, entry := range bytes.Split(env, []byte{0}) {
		if bytes.Equal(entry, []byte(tag)) {
			return true, nil
		}
	}
	return false, nil
}

func killOwnedTaggedProcess(process ownedProcessIdentity, tag string) error {
	fd, err := unix.PidfdOpen(process.pid, 0)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	// 先取得 pidfd，再核对启动身份和标记。发现进程后、取得 pidfd 前发生的 PID
	// 复用无法通过校验；取得 pidfd 后的复用也不能将信号重定向到无关进程。
	matches, matchErr := ownedProcessHasTag(process, tag)
	if matchErr != nil || !matches {
		return nil
	}
	err = unix.PidfdSendSignal(fd, syscall.SIGKILL, nil, 0)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
