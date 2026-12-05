//go:build !windows

package workspace

import (
	"os"
	"syscall"
)

const externalMeetingAudio = true

func lockMeetingAudio(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func checkMeetingAudioDir(file *os.File, entry os.FileInfo) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !entry.IsDir() || !os.SameFile(entry, info) || info.Mode().Perm() != 0700 || !ok || stat.Uid != uint32(os.Geteuid()) {
		return errMeetingAudioPath
	}
	return nil
}

func openMeetingAudioFile(dir *os.Root, name string) (*os.File, error) {
	// 不跟随替换后的链接，也不会在替换后的 FIFO 上阻塞。
	return dir.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

func syncMeetingAudioDir(dir *os.Root) error {
	file, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}
