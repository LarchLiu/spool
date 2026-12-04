package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"spool/internal/privatedir"
)

func desktopMeetingOpenSpoolRoot(path string) (*os.Root, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	checked, err := privatedir.OpenDirectory(path, true)
	if err != nil {
		return nil, fmt.Errorf("meeting spool directory must be private: %w", err)
	}
	defer checked.Close()
	// Windows os.OpenRoot holds the directory without sharing delete access.
	// Check the identity against the pinned, ACL-checked directory before use.
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(".")
	if err != nil {
		root.Close()
		return nil, err
	}
	verified, err := checked.Stat()
	if err != nil || !os.SameFile(info, verified) {
		root.Close()
		return nil, errors.New("meeting spool directory changed while opening")
	}
	return root, nil
}

func desktopMeetingOpenSpoolLock(root *os.Root) (*os.File, error) {
	const name = ".lock"
	f, err := desktopMeetingCreateSpoolFile(root, name)
	if errors.Is(err, os.ErrExist) {
		f, err = desktopMeetingOpenCheckedSpoolEntry(root, name, os.O_RDWR, false)
	}
	return f, err
}

func desktopMeetingMakeSessionDir(root *os.Root, name string) error {
	f, err := desktopMeetingCreateSpoolEntry(root, name, true)
	if err != nil {
		return err
	}
	return f.Close()
}

func desktopMeetingCreateSpoolFile(root *os.Root, name string) (*os.File, error) {
	return desktopMeetingCreateSpoolEntry(root, name, false)
}

func desktopMeetingCreateSpoolEntry(root *os.Root, name string, dir bool) (*os.File, error) {
	parent, err := desktopMeetingOpenSpoolEntry(root, filepath.Dir(name), true)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	return privatedir.CreateAt(parent, filepath.Base(name), dir)
}

func desktopMeetingOpenSpoolEntry(root *os.Root, name string, dir bool) (*os.File, error) {
	return desktopMeetingOpenCheckedSpoolEntry(root, name, os.O_RDONLY, dir)
}

func desktopMeetingOpenCheckedSpoolEntry(root *os.Root, name string, flags int, dir bool) (*os.File, error) {
	// os.Root can resolve intermediate symlinks within the root. Check a
	// session directory itself before resolving the file beneath it.
	if parent := filepath.Dir(name); parent != "." {
		if filepath.Dir(parent) != "." {
			return nil, os.ErrInvalid
		}
		f, err := desktopMeetingOpenCheckedSpoolEntry(root, parent, os.O_RDONLY, true)
		if err != nil {
			return nil, err
		}
		defer f.Close()
	}
	f, err := root.OpenFile(name, flags|int(windows.FILE_FLAG_OPEN_REPARSE_POINT), 0)
	if err != nil {
		return nil, err
	}
	if err := privatedir.Check(f, dir, true); err != nil {
		f.Close()
		return nil, fmt.Errorf("%w %q: %w", errDesktopMeetingUnsafeSpoolEntry, name, err)
	}
	return f, nil
}
