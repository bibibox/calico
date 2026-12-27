//go:build unix

package calico

import (
	"os"
	"syscall"
)

// openRegularFileReadOnly opens path without following a leaf symlink and
// without blocking if path was concurrently replaced by a FIFO or device.
func openRegularFileReadOnly(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}
