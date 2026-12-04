//go:build !windows

package main

import (
	"errors"
	"os"
)

func desktopMeetingPrivate(info os.FileInfo, dir bool) bool {
	return (dir && info.IsDir() || !dir && info.Mode().IsRegular()) && info.Mode().Perm()&0077 == 0
}

func desktopMeetingOpenSpoolRoot(path string) (*os.Root, error) {
	if err := os.MkdirAll(path, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !desktopMeetingPrivate(info, true) {
		return nil, errors.New("meeting spool directory must be private")
	}
	return os.OpenRoot(path)
}

func desktopMeetingOpenSpoolLock(root *os.Root) (*os.File, error) {
	info, err := root.Lstat(".lock")
	if err == nil && !desktopMeetingPrivate(info, false) {
		return nil, errors.New("invalid meeting spool lock")
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return root.OpenFile(".lock", os.O_CREATE|os.O_RDWR, 0600)
}

func desktopMeetingMakeSessionDir(root *os.Root, name string) error {
	return root.Mkdir(name, 0700)
}

func desktopMeetingCreateSpoolFile(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
}

func desktopMeetingOpenSpoolEntry(root *os.Root, name string, dir bool) (*os.File, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !desktopMeetingPrivate(info, dir) {
		return nil, errors.New("invalid private meeting spool entry")
	}
	return root.Open(name)
}
