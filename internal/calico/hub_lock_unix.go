//go:build unix

package calico

import (
	"errors"
	"os"
	"syscall"
)

func tryLockHubFile(f *os.File) (bool, error) {
	fd := int(f.Fd())
	// Guarantee FD_CLOEXEC so syscall.Exec hot restarts release the flock
	// atomically before the replacement process re-acquires hub.lock.
	syscall.CloseOnExec(fd)
	for {
		err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return true, nil
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return false, nil
		}
		return false, err
	}
}

func unlockHubFile(f *os.File) error {
	if f == nil {
		return nil
	}
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
