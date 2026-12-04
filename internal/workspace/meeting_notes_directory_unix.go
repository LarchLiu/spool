//go:build !windows

package workspace

import (
	"errors"
	"os"
)

func ensureMeetingNotesDirectory(path string) error {
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 {
		return errors.New("meeting notes workspace is not a private directory")
	}
	return nil
}
