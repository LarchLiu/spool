//go:build darwin || freebsd || linux || netbsd || openbsd

package workspace

import (
	"context"
	"errors"
	"os"
	"syscall"
)

func lockDatabaseLayout(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
}

func lockDatabaseLayoutContext(ctx context.Context, file *os.File) error {
	return waitForStorageLock(ctx, func() (bool, error) {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EINTR) {
			return false, nil
		}
		return err == nil, err
	})
}
