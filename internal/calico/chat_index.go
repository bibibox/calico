package calico

import (
	"context"
	"crypto/sha256"
	"io"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/segmentio/encoding/json"
)

// The JSONL log is authoritative. herd.db keeps grouped turns, in blocks so a
// new turn or a late result only replaces the affected block, and the reader at
// the last complete line (part -1). A missing or unusable index costs a rescan.
// The reader's lock covers this work, never the overview cache's lock.
const (
	chatIndexVersion = 2 // raise when grouping or the saved reader changes
	indexTurns       = 32
	maxIndexPart     = 8 << 20   // uncompressed
	maxIndexDecoded  = 64 << 20  // uncompressed, per read
	maxIndexSize     = 16 << 20  // compressed, per log
	maxIndexTotal    = 128 << 20 // compressed, over the hub
	maxIndexLogs     = 512
)

// A checkpoint is optional. Keep only the common, seekable single-file logs:
// inherited history has more than one file to validate, children a moving top.
func (r *overviewReader) indexable() bool {
	return r.sup.hasDB() && r.t.singleLog(r.file)
}

func (t *transcript) singleLog(fi os.FileInfo) bool {
	return fi != nil && fi.Mode().IsRegular() &&
		(t.format == "claude" || t.format == "codex") && !t.side && !t.sidechain && t.top == 0 &&
		!isZstLog(t.path) && t.base == nil && t.baseErr == nil
}

type indexStamp struct {
	Dev, Ino  uint64
	Size, Mod int64
	Sample    [sha256.Size]byte
}

// Log writers append. Check the existing prefix too, including when a rewrite
// grew the log past the old end. Check only a few pages even on a very long log.
func sampleLog(path string, n int64) (sum [sha256.Size]byte, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return sum, false
	}
	defer f.Close()
	return sampleLogBytes(f, n)
}

func sampleLogBytes(f io.ReaderAt, n int64) (sum [sha256.Size]byte, ok bool) {
	h := sha256.New()
	var buf [4096]byte
	for _, at := range [...]int64{0, max(n-int64(len(buf)), 0) / 2, max(n-int64(len(buf)), 0)} {
		b := buf[:min(n-at, int64(len(buf)))]
		if _, err := f.ReadAt(b, at); err != nil {
			return sum, false
		}
		h.Write(b)
		if n <= int64(len(buf)) {
			break
		}
	}
	h.Sum(sum[:0])
	return sum, true
}

func (s indexStamp) matches(path string, fi os.FileInfo) bool {
	reuse, _ := s.check(path, fi)
	return reuse
}

// An mtime change without growth calls for a rescan even when the sample
// agrees. Only positive evidence of a rewrite retires a generation.
func (s indexStamp) check(path string, fi os.FileInfo) (reuse, replaced bool) {
	if s.Size <= 0 {
		return false, false
	}
	dev, ino := logFileID(fi)
	if s.Size > fi.Size() || s.Dev != dev || s.Ino != ino {
		return false, true
	}
	sum, ok := sampleLog(path, s.Size)
	if !ok {
		return false, false
	}
	if s.Sample != sum {
		return false, true
	}
	return s.Size < fi.Size() || s.Mod == fi.ModTime().UnixNano(), false
}

type indexProgress struct {
	stamp        indexStamp
	saved        int64 // revision as stored; zero means no blocks can be reused
	offset, open int64
	next         time.Time
	retryTurns   int // after hitting a size limit, wait until this many turns are closed
}

func (r *overviewReader) checkLog(fi os.FileInfo) (reuse, replaced bool) {
	if fi == nil || r.file == nil {
		return false, false
	}
	if !os.SameFile(fi, r.file) || fi.Size() < r.file.Size() {
		return false, true
	}
	if fi.Size() == r.file.Size() && fi.ModTime().Equal(r.file.ModTime()) {
		return true, false
	}
	if r.index.stamp.Size > 0 {
		reuse, replaced := r.index.stamp.check(r.t.path, fi)
		return reuse && fi.Size() > r.file.Size(), replaced
	}
	return !isZstLog(r.t.path) && fi.Size() > r.file.Size(), false
}

// Take the signature before parsing. Reading a large log can take long enough
// for a writer to replace the bytes under the reader's buffer.
func (r *overviewReader) sampleIndex() {
	if r.file == nil || !r.file.Mode().IsRegular() || isZstLog(r.t.path) || r.index.stamp.Size == r.file.Size() {
		return
	}
	if stamp := stampLog(r.t.path, r.file); stamp != nil {
		r.index.stamp = *stamp
	}
}

func stampLog(path string, fi os.FileInfo) *indexStamp {
	sum, ok := sampleLog(path, fi.Size())
	if !ok {
		return nil
	}
	dev, ino := logFileID(fi)
	return &indexStamp{dev, ino, fi.Size(), fi.ModTime().UnixNano(), sum}
}

func (r *overviewReader) checkpoint() {
	t, i := r.t, &r.index
	if !r.indexable() || t.offset <= 0 || r.idx.open == nil || t.offset > i.stamp.Size || i.stamp.Size != r.file.Size() {
		return
	}
	// A growing tail may be polled every second. The intervening complete
	// lines are cheap to read after a restart. Save a newly closed turn sooner.
	if t.offset == i.offset || len(r.idx.turns) < i.retryTurns || (i.open == r.idx.open.at && time.Now().Before(i.next)) {
		return
	}
	fi, err := os.Stat(r.path)
	if err != nil || !os.SameFile(fi, r.file) || fi.Size() != r.file.Size() || !fi.ModTime().Equal(r.file.ModTime()) {
		return
	}
	i.next = time.Now().Add(30 * time.Second)
	i.open = r.idx.open.at
	// A large open turn can collapse to almost nothing when it closes. Check
	// it first. Oversized closed blocks are unlikely to shrink, so back off.
	budget := maxIndexDecoded
	head := packIndex(r.indexTail(), &budget)
	if head == nil {
		i.retryTurns = len(r.idx.turns) + 1
		return
	}
	parts := map[int][]byte{}
	packed := len(head)
	for n := 0; n < len(r.idx.turns); n += indexTurns {
		ts := r.idx.turns[n:min(n+indexTurns, len(r.idx.turns))]
		if i.saved != 0 && !slices.ContainsFunc(ts, func(g *indexedTurn) bool { return !g.saved }) {
			continue
		}
		end := i.open
		if n+len(ts) < len(r.idx.turns) {
			end = r.idx.turns[n+len(ts)].at
		}
		b := packIndex(r.turnBlock(ts, end), &budget)
		packed += len(b)
		if b == nil || packed > maxIndexSize {
			r.deferLargeIndex()
			return
		}
		parts[n/indexTurns] = b
	}
	if saved := r.writeIndex(head, parts); saved != 0 {
		i.saved, i.offset = saved, t.offset
		for _, g := range r.idx.turns {
			g.saved = true
		}
	}
}

func (r *overviewReader) deferLargeIndex() {
	n := len(r.idx.turns)
	r.index.retryTurns = n + max(indexTurns, n/10)
}

// Compression and parsing are outside SQLite. One writer and one decoder for
// all readers bound scratch space, including simultaneous first opens.
var indexEncoder = sync.OnceValue(func() *zstd.Encoder {
	enc, _ := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedFastest))
	return enc
})

var indexDecoder = sync.OnceValue(func() *zstd.Decoder {
	dec, _ := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(maxIndexPart))
	return dec
})

func packIndex(v any, budget *int) []byte {
	b, err := json.Marshal(v)
	*budget -= len(b)
	if err != nil || len(b) > maxIndexPart || *budget < 0 {
		return nil
	}
	return indexEncoder().EncodeAll(b, nil)
}

func unpackIndex(b []byte, v any, budget *int) bool {
	raw, err := indexDecoder().DecodeAll(b, nil)
	*budget -= len(raw)
	return err == nil && *budget >= 0 && json.Unmarshal(raw, v) == nil
}

func (r *overviewReader) writeIndex(head []byte, parts map[int][]byte) int64 {
	saved := time.Now().UnixNano()
	ok, _ := withSQLiteWrite(context.Background(), r.sup.db, 400*time.Millisecond, func(tx sqlExecer) (bool, error) {
		if r.index.saved == 0 {
			if _, err := tx.Exec("DELETE FROM chat_index WHERE path=? AND format=?", r.path, r.format); err != nil {
				return false, err
			}
		} else {
			// Another reader can win after eviction. Never mix its blocks with ours.
			var rev int64
			if err := tx.QueryRow("SELECT saved FROM chat_index WHERE path=? AND format=? AND part=-1", r.path, r.format).Scan(&rev); err != nil || rev != r.index.saved {
				r.index.saved = 0
				return false, err
			}
		}
		for n, b := range parts {
			if _, err := tx.Exec("INSERT OR REPLACE INTO chat_index(path,format,part,data) VALUES(?,?,?,?)", r.path, r.format, n, b); err != nil {
				return false, err
			}
		}
		var total int
		if err := tx.QueryRow("SELECT coalesce(sum(length(data)),0) FROM chat_index WHERE path=? AND format=? AND part>=0", r.path, r.format).Scan(&total); err != nil {
			return false, err
		}
		if total+len(head) > maxIndexSize {
			r.deferLargeIndex()
			return false, nil
		}
		if _, err := tx.Exec("INSERT OR REPLACE INTO chat_index(path,format,part,saved,bytes,data) VALUES(?,?,-1,?,?,?)", r.path, r.format, saved, total+len(head), head); err != nil {
			return false, err
		}
		_, err := tx.Exec(`DELETE FROM chat_index WHERE (path,format) IN (
			SELECT path,format FROM (
				SELECT path,format, row_number() OVER by_age AS n, sum(bytes) OVER by_age AS total
				FROM chat_index WHERE part=-1 WINDOW by_age AS (ORDER BY saved DESC)
			) WHERE n>? OR total>?)`, maxIndexLogs, maxIndexTotal)
		return err == nil, err
	})
	if !ok {
		return 0
	}
	return saved
}

func (r *overviewReader) loadIndex() {
	if !r.indexable() {
		return
	}
	if _, ok := r.t.history(); !ok || r.t.base != nil || r.t.baseErr != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	rows, err := r.sup.readDB().QueryContext(ctx, "SELECT part,saved,data FROM chat_index WHERE path=? AND format=? ORDER BY part", r.path, r.format)
	if err != nil {
		return
	}
	defer rows.Close()
	var rev int64
	var parts [][]byte
	var broken bool
	total := 0
	for rows.Next() {
		var n int
		var saved int64
		var b []byte
		if rows.Scan(&n, &saved, &b) != nil || n != len(parts)-1 || len(b) == 0 || total+len(b) > maxIndexSize {
			broken = true
			rows.Close()
			break
		}
		if n == -1 {
			rev = saved
		}
		total += len(b)
		parts = append(parts, b)
	}
	if rev == 0 {
		return
	}
	var tail indexTail
	budget := maxIndexDecoded
	if !unpackIndex(parts[0], &tail, &budget) || tail.Version != chatIndexVersion || tail.Log == "" {
		return
	}
	// The checkpoint knows which generations were replaced even if a
	// later block is unusable or this read has to start from the top.
	r.replacedLogs = tail.ReplacedLogs
	reuse, replaced := tail.Stamp.check(r.path, r.file)
	if replaced {
		r.replacedLogs.add(tail.Log)
		return
	}
	r.logID = tail.Log
	if !reuse || broken || rows.Err() != nil {
		return
	}
	if !r.resumeIndex(&tail, parts[1:], budget) {
		r.reset(false)
		return
	}
	r.index = indexProgress{stamp: tail.Stamp, saved: rev, offset: r.t.offset, open: r.idx.open.at}
}
