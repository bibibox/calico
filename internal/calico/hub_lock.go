package calico

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const hubLockFilename = "hub.lock"

var errHubDirLocked = errors.New("hub directory locked")

// hubDirLock holds an exclusive non-blocking process lock on <dataDir>/hub.lock
// so two Hub processes never open or write the same herd.db concurrently.
// The lock file uses O_CLOEXEC on Unix so syscall.Exec hot restarts release and
// re-acquire it atomically, and Close intentionally never unlinks the file to
// avoid classic flock inode races.
type hubDirLock struct {
	mu      sync.Mutex
	path    string
	file    *os.File
	started time.Time
}

func acquireHubDirLock(dir, addr string) (*hubDirLock, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, errors.New("hub data directory is empty")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create hub dir %s: %w", dir, err)
	}
	lockPath := filepath.Join(dir, hubLockFilename)
	// Never pass O_TRUNC here: a contending process must not truncate the active
	// holder's PID metadata before acquiring the lock.
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open hub lock %s: %w", lockPath, err)
	}
	acquired, err := tryLockHubFile(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock hub dir %s: %w", dir, err)
	}
	if !acquired {
		_ = f.Close()
		if holder := readHubLockHolder(lockPath); holder != "" {
			return nil, fmt.Errorf("%w: another calico hub is already running for %s (%s)", errHubDirLocked, dir, holder)
		}
		return nil, fmt.Errorf("%w: another calico hub is already running for %s (lock file %s)", errHubDirLocked, dir, lockPath)
	}
	l := &hubDirLock{
		path:    lockPath,
		file:    f,
		started: time.Now().UTC(),
	}
	l.writeMetaLocked(addr)
	return l, nil
}

func (l *hubDirLock) updateAddr(addr string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return
	}
	l.writeMetaLocked(addr)
}

func (l *hubDirLock) writeMetaLocked(addr string) {
	if l.file == nil {
		return
	}
	meta := formatHubLockMeta(os.Getpid(), addr, l.started)
	_, _ = l.file.Seek(0, io.SeekStart)
	_, _ = l.file.WriteString(meta)
	_ = l.file.Truncate(int64(len(meta)))
	_ = l.file.Sync()
}

// Close releases the process lock and closes the descriptor without deleting
// hub.lock so concurrent contenders never lock different inodes.
func (l *hubDirLock) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	_ = unlockHubFile(f)
	return f.Close()
}

func formatHubLockMeta(pid int, addr string, started time.Time) string {
	ts := started.UTC().Format(time.RFC3339)
	if addr = strings.TrimSpace(addr); addr != "" {
		return fmt.Sprintf("pid=%d addr=%s started=%s\n", pid, addr, ts)
	}
	return fmt.Sprintf("pid=%d started=%s\n", pid, ts)
}

func readHubLockHolder(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, 512)
	n, _ := f.Read(buf)
	if n <= 0 {
		return ""
	}
	return strings.TrimSpace(string(buf[:n]))
}
