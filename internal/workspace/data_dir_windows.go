package workspace

import (
	"context"
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

func lockDatabaseLayout(file *os.File) error {
	return windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{})
}

func lockDatabaseLayoutContext(ctx context.Context, file *os.File) error {
	return waitForStorageLock(ctx, func() (bool, error) {
		err := windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return false, nil
		}
		return err == nil, err
	})
}
