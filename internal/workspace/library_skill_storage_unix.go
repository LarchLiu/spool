//go:build !windows

package workspace

import (
	"os"
	"syscall"
)

func openLibraryLock(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
}

func checkLibrarySkillDir(file *os.File, entry os.FileInfo) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !entry.IsDir() || !os.SameFile(entry, info) || info.Mode().Perm() != 0700 || !ok || stat.Uid != uint32(os.Geteuid()) {
		return errLibrarySkillStorage
	}
	return nil
}

func syncLibrarySkillDir(dir *os.Root) error {
	file, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}
