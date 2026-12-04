//go:build unix

package main

import (
	"os"
	"syscall"
)

func desktopMeetingFileLock(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}
