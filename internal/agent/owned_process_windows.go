package agent

import (
	"errors"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func configureOwnedAgentCommand(cmd *exec.Cmd) (agentProcessControl, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return agentProcessControl{}, err
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		_ = windows.CloseHandle(job)
		return agentProcessControl{}, err
	}
	// 新进程先挂起，进入专属 Job 后才恢复，避免启动时的子进程逃出 owned 树。
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_SUSPENDED}
	var mu sync.Mutex
	closed, assigned := false, false
	stop := func() error {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return nil
		}
		closed = true
		err := windows.TerminateJobObject(job, 1)
		err = errors.Join(err, windows.CloseHandle(job))
		if !assigned && cmd.Process != nil {
			err = errors.Join(err, cmd.Process.Kill())
		}
		return err
	}
	cmd.Cancel = stop
	started := func() error {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			// 启动前的取消可能先关闭 Job，cmd.Start 随后才发布挂起进程。
			// 此进程尚未加入 Job，必须直接终止原始 os.Process，不能让它持续挂起。
			return errors.Join(errors.New("Agent process ownership was cancelled during startup"), cmd.Process.Kill())
		}
		process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
		if err != nil {
			return err
		}
		defer windows.CloseHandle(process)
		if err := windows.AssignProcessToJobObject(job, process); err != nil {
			return err
		}
		assigned = true
		return resumeOwnedProcessThread(uint32(cmd.Process.Pid))
	}
	return agentProcessControl{started: started, stop: stop}, nil
}

func resumeOwnedProcessThread(pid uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return err
		}
		_, resumeErr := windows.ResumeThread(thread)
		closeErr := windows.CloseHandle(thread)
		return errors.Join(resumeErr, closeErr)
	}
	return errors.New("could not locate suspended Agent process thread")
}
