package calico

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
)

// Codex compresses the rollout of a thread it is done with in place:
// rollout-….jsonl becomes rollout-….jsonl.zst, while its state db still names
// the .jsonl. Reading a conversation back (historyTranscript from sessions, a
// paginated fork's base from archived_sessions too) takes the .zst when no
// .jsonl is there: decompressed whole into memory, never written out, its
// first line checked to be the session_meta of the thread its name holds, and
// kept a while so paging through it decompresses it once. Its bytes are the
// .jsonl's, so offsets, turn ids and cursors are the same. A running session
// never binds one: findTranscript and findCodexRolloutByID list only .jsonl.

const (
	zstLogExt   = ".jsonl.zst"
	maxZstLog   = 256 << 20 // decompressed; a larger one is refused, never read short
	maxZstCache = 256 << 20 // decompressed bytes kept between reads
	zstLogIdle  = 2 * time.Minute
)

var errZstLog = errors.New("压缩的会话记录读不了")

// logFile is a log opened to read; a compressed one reads from memory.
type logFile interface {
	io.ReadSeekCloser
	io.ReaderAt
}

type memLog struct{ *bytes.Reader }

func (memLog) Close() error { return nil }

func isZstLog(path string) bool { return strings.HasSuffix(path, zstLogExt) }

// openLog opens the log at path, and how long it reads. A compressed one is a
// thread's own log only where Codex files it, sessions/YYYY/MM/DD, opened
// inside sessions.
func openLog(path string) (logFile, int64, error) {
	open := os.Open
	if isZstLog(path) {
		root := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(path))))
		if filepath.Base(root) != "sessions" {
			return nil, 0, fmt.Errorf("%w：不在 Codex 的 sessions 目录里", errZstLog)
		}
		open = func(p string) (*os.File, error) {
			rel, _ := filepath.Rel(root, p)
			return os.OpenInRoot(root, rel)
		}
	}
	f, err := open(path)
	if err != nil {
		return nil, 0, err
	}
	return readLog(path, f)
}

// readLog reads f, opened at path: a compressed one as the bytes it holds
// (and f is closed).
func readLog(path string, f *os.File) (logFile, int64, error) {
	if !isZstLog(path) {
		fi, err := f.Stat()
		if err != nil {
			f.Close()
			return nil, 0, err
		}
		return f, fi.Size(), nil
	}
	defer f.Close()
	data, err := inflateLog(path, f)
	if err != nil {
		return nil, 0, err
	}
	return memLog{bytes.NewReader(data)}, int64(len(data)), nil
}

// logLen is how long the log at path reads.
func logLen(path string) (int64, error) {
	if !isZstLog(path) {
		fi, err := os.Stat(path)
		if err != nil {
			return 0, err
		}
		return fi.Size(), nil
	}
	f, n, err := openLog(path)
	if err == nil {
		f.Close()
	}
	return n, err
}

// codexZstRollout finds thread's compressed rollout under home's sessions: to
// read back, never to run.
func codexZstRollout(home, thread string) (root, name string) {
	if home == "" || !isForkUUID(thread) { // a whole id: never another thread's
		return "", ""
	}
	root = filepath.Join(home, "sessions")
	walkCodexRollouts(home, time.Time{}, zstLogExt, func(p string, e os.DirEntry) bool {
		if zstThread(e.Name()) == thread {
			name, _ = filepath.Rel(root, p)
		}
		return name == ""
	})
	if name == "" {
		return "", ""
	}
	return root, name
}

// zstThread is the thread a compressed rollout's name says it holds,
// rollout-<time>-<thread>.jsonl.zst; "" for any other name.
func zstThread(path string) string {
	stem, _ := strings.CutSuffix(filepath.Base(path), zstLogExt)
	if i := len(stem) - 36; strings.HasPrefix(stem, "rollout-") && i > len("rollout-") && stem[i-1] == '-' && isForkUUID(stem[i:]) {
		return stem[i:]
	}
	return ""
}

// sameLogFile: the log at path is still the file was, as read. A compressed
// one is written whole, never appended to: rewritten in place, its size or
// time tells.
func sameLogFile(path string, fi, was os.FileInfo) bool {
	return os.SameFile(fi, was) && (!isZstLog(path) || fi.Size() == was.Size() && fi.ModTime().Equal(was.ModTime()))
}

// zstLog is a compressed log as last read: its bytes or why it cannot be read.
type zstLog struct {
	file os.FileInfo // the compressed file read (sameLogFile)
	data []byte
	err  error
	used time.Time
}

var zstLogs = struct {
	sync.Mutex
	m     map[string]*zstLog
	n     int64 // bytes held
	sweep *time.Timer
}{m: map[string]*zstLog{}}

// zstInflating runs one decompression at a time, bounding the memory they take.
var zstInflating sync.Mutex

// inflateLog is the log f holds, decompressed, kept under path.
func inflateLog(path string, f *os.File) ([]byte, error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if e := cachedZstLog(path, fi); e != nil {
		return e.data, e.err
	}
	zstInflating.Lock()
	defer zstInflating.Unlock()
	if e := cachedZstLog(path, fi); e != nil { // decompressed while this one waited
		return e.data, e.err
	}
	data, err := inflateZst(f, zstThread(path))
	keepZstLog(path, &zstLog{file: fi, data: data, err: err})
	return data, err
}

// inflateZst decompresses the rollout of thread r holds: its first line must
// be thread's session_meta.
func inflateZst(r io.Reader, thread string) ([]byte, error) {
	if thread == "" {
		return nil, fmt.Errorf("%w：文件名不是 rollout-<时间>-<会话 ID>%s", errZstLog, zstLogExt)
	}
	d, err := zstd.NewReader(r, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(maxZstLog))
	if err != nil {
		return nil, fmt.Errorf("%w：%v", errZstLog, err)
	}
	defer d.Close()
	data, err := io.ReadAll(io.LimitReader(d, maxZstLog+1))
	switch {
	case err != nil:
	case len(data) > maxZstLog:
		err = fmt.Errorf("解压后超过 %d MiB", maxZstLog>>20)
	default: // a fork's broken history_base is codexHistoryBase's to tell, as for a plain one
		if h, _ := readCodexHead(bytes.NewReader(data)); h.id != thread {
			err = errors.New("第一行不是这个会话的 session_meta")
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w：%v", errZstLog, err)
	}
	return data, nil
}

func cachedZstLog(path string, fi os.FileInfo) *zstLog {
	zstLogs.Lock()
	defer zstLogs.Unlock()
	e := zstLogs.m[path]
	if e == nil || !sameLogFile(path, fi, e.file) {
		return nil
	}
	e.used = time.Now()
	return e
}

// keepZstLog keeps e, letting the least recently read go past maxZstCache;
// what is not read for zstLogIdle goes too.
func keepZstLog(path string, e *zstLog) {
	zstLogs.Lock()
	defer zstLogs.Unlock()
	dropZstLog(path)
	for zstLogs.n+int64(len(e.data)) > maxZstCache && len(zstLogs.m) > 0 {
		oldest := ""
		for k, o := range zstLogs.m {
			if oldest == "" || o.used.Before(zstLogs.m[oldest].used) {
				oldest = k
			}
		}
		dropZstLog(oldest)
	}
	e.used = time.Now()
	zstLogs.m[path] = e
	zstLogs.n += int64(len(e.data))
	if zstLogs.sweep == nil {
		zstLogs.sweep = time.AfterFunc(zstLogIdle, sweepZstLogs)
	}
}

func dropZstLog(path string) {
	if e := zstLogs.m[path]; e != nil {
		zstLogs.n -= int64(len(e.data))
		delete(zstLogs.m, path)
	}
}

func sweepZstLogs() {
	zstLogs.Lock()
	defer zstLogs.Unlock()
	for k, e := range zstLogs.m {
		if time.Since(e.used) >= zstLogIdle {
			dropZstLog(k)
		}
	}
	if len(zstLogs.m) > 0 {
		zstLogs.sweep.Reset(zstLogIdle)
	} else {
		zstLogs.sweep = nil
	}
}
