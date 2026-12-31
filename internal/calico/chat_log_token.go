package calico

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Several generations may share their early lines. Keep known rewrites
// across rescans and checkpoints without accumulating a log of all reads.
type replacedLogs [8]string

func (ids *replacedLogs) add(id string) {
	copy(ids[1:], ids[:])
	ids[0] = id
}

// Index blocks keep the same generation through appends. A browser token
// additionally covers the log up to the latest read, including any pages
// added since the last checkpoint.
func (r *overviewReader) newLogToken() string {
	n := r.logLength()
	if n <= 0 {
		return ""
	}
	header := fmt.Sprintf("%s~%x~%s~%x", r.logID, n, r.logFileKey(), r.file.ModTime().UnixNano())
	if sum := r.logPrefix(header, n); sum != "" {
		return header + "~" + sum
	}
	return r.logID
}

// Include an incomplete final line: appending half a record changes the
// modification time without advancing the parser's offset.
func (r *overviewReader) logLength() int64 {
	if r.file == nil {
		return 0
	}
	if isZstLog(r.t.path) {
		n, _ := logLen(r.t.path)
		return n
	}
	return r.file.Size()
}

func (r *overviewReader) logFileKey() string {
	dev, ino := logFileID(r.file)
	sum := sha256.Sum256(fmt.Appendf(nil, "%x.%x", dev, ino))
	if isZstLog(r.t.path) {
		return fmt.Sprintf("z%x", sum[:8])
	}
	return fmt.Sprintf("p%x", sum[:8])
}

// A restored index may be older than the client's page, so its generation
// alone can't vouch for that page. Check older tokens against their own
// prefix: a live cursor can advance beyond it between page requests.
func (r *overviewReader) acceptsLog(token string) bool {
	if token == "" || token == r.logToken {
		return true
	}
	fields := strings.SplitN(token, "~", 6)
	if len(fields) != 5 || fields[4] == "" || slices.Contains(r.replacedLogs[:], fields[0]) || r.file == nil {
		return false
	}
	n, err := strconv.ParseInt(fields[1], 16, 64)
	size := r.logLength()
	if err != nil || n <= 0 || n > size {
		return false
	}
	// Codex can replace a rollout with its compressed form in place.
	// Its decompressed bytes have the very same offsets.
	if !(isZstLog(r.t.path) && strings.HasPrefix(fields[2], "p")) {
		if fields[2] != r.logFileKey() || n == size && fields[3] != strconv.FormatInt(r.file.ModTime().UnixNano(), 16) {
			return false
		}
	}
	return fields[4] == r.logPrefix(strings.Join(fields[:4], "~"), n)
}

// Use the same fixed-size samples as index validation, also covering the
// inherited prefix of a fork. A client's offset never sizes a read buffer.
func (r *overviewReader) logPrefix(header string, n int64) string {
	t := r.t
	sum := r.index.stamp.Sample
	if n != r.index.stamp.Size {
		f, _, err := openLog(t.path)
		if err != nil {
			return ""
		}
		var ok bool
		sum, ok = sampleLogBytes(f, n)
		f.Close()
		if !ok {
			return ""
		}
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%d.%d", header, t.format, strings.TrimSuffix(t.path, ".zst"), t.top, t.base.size())
	h.Write(sum[:])
	if len(t.base) > 0 {
		base := &histFile{base: t.base}
		inherited, ok := sampleLogBytes(base, t.base.size())
		base.Close()
		if !ok {
			return ""
		}
		h.Write(inherited[:])
	}
	return fmt.Sprintf("%x", h.Sum(nil)[:16])
}
