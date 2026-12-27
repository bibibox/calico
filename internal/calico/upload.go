package calico

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Files added in a composer are saved on the machine where the work happens
// (the hub, or the node the request is forwarded to), and their paths are
// put into the message: agents read files by path.

const (
	maxUpload             = 25 << 20
	replyImageSnapshotMax = fileImageMax // 20 MiB; aligns with /api/file?as=image limit
)

// uploadPrefixRe is what sets files of one name in uploads/ apart.
var uploadPrefixRe = regexp.MustCompile(`^[0-9a-f]{6}-`)

var unsafeName = regexp.MustCompile(`[^\p{L}\p{N}._-]+`)

func uploadName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	ext := filepath.Ext(name)
	stem := strings.Trim(unsafeName.ReplaceAllString(strings.TrimSuffix(name, ext), "-"), "-.")
	ext = unsafeName.ReplaceAllString(ext, "")
	if r := []rune(stem); len(r) > 60 {
		stem = string(r[:60])
	}
	if stem == "" {
		stem = "file"
	}
	return stem + ext
}

func isReplySnapshotImagePath(p string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(p)))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".bmp", ".ico":
		return true
	default:
		return false
	}
}

func canonicalPathOrParent(p string) string {
	p = filepath.Clean(strings.TrimSpace(p))
	if p == "" {
		return ""
	}
	if res, err := filepath.EvalSymlinks(p); err == nil && res != "" {
		return filepath.Clean(res)
	}
	// If the leaf does not exist yet (e.g. uploads/ before first write), resolve
	// the deepest existing ancestor so symlinked roots like /tmp -> /private/tmp
	// still compare identically.
	var tail []string
	cur := p
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if res, err := filepath.EvalSymlinks(cur); err == nil && res != "" {
			for i := len(tail) - 1; i >= 0; i-- {
				res = filepath.Join(res, tail[i])
			}
			return filepath.Clean(res)
		}
	}
}

func isPathWithinDir(target, dir string) bool {
	target = filepath.Clean(strings.TrimSpace(target))
	dir = filepath.Clean(strings.TrimSpace(dir))
	if target == "" || dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func fileMatchesSHA256(path string, wantSize int64, wantSum []byte) bool {
	lfi, err := os.Lstat(path)
	if err != nil || !lfi.Mode().IsRegular() || lfi.Size() != wantSize {
		return false
	}
	f, err := openRegularFileReadOnly(path)
	if err != nil {
		return false
	}
	defer f.Close()
	ffi, err := f.Stat()
	if err != nil || !ffi.Mode().IsRegular() || !os.SameFile(lfi, ffi) || ffi.Size() != wantSize {
		return false
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, replyImageSnapshotMax+1))
	if err != nil || n != wantSize {
		return false
	}
	return bytes.Equal(h.Sum(nil), wantSum)
}

func publishReplyImageSnapshot(tmpPath, dayDir, name string, size int64, fullDigest []byte) (string, bool) {
	hex6 := hex.EncodeToString(fullDigest)[:6]
	destPath := filepath.Join(dayDir, hex6+"-"+name)

	err := os.Link(tmpPath, destPath)
	if err == nil {
		_ = os.Remove(tmpPath)
		return destPath, true
	}
	if errors.Is(err, os.ErrExist) {
		if fileMatchesSHA256(destPath, size, fullDigest) {
			_ = os.Remove(tmpPath)
			return destPath, true
		}
		// Rare 24-bit prefix collision with distinct content: pick a fresh 6-hex prefix
		// without clobbering the existing immutable snapshot.
		for attempt := 0; attempt < 8; attempt++ {
			alt := filepath.Join(dayDir, randomToken()[:6]+"-"+name)
			if lerr := os.Link(tmpPath, alt); lerr == nil {
				_ = os.Remove(tmpPath)
				return alt, true
			}
		}
		_ = os.Remove(tmpPath)
		return "", false
	}

	// Fallback for filesystems where hard links are unsupported.
	if fileMatchesSHA256(destPath, size, fullDigest) {
		_ = os.Remove(tmpPath)
		return destPath, true
	}
	if rerr := os.Rename(tmpPath, destPath); rerr == nil {
		return destPath, true
	}
	_ = os.Remove(tmpPath)
	return "", false
}

func (sp *Super) uploadsBaseDir() string {
	if sp != nil {
		if sp.s != nil {
			if d := strings.TrimSpace(sp.s.calicoDataDir()); d != "" {
				return d
			}
		}
		if d := strings.TrimSpace(sp.dir); d != "" {
			return d
		}
	}
	return calicoDir()
}

func (sp *Super) expandLocalReplyFile(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	low := strings.ToLower(raw)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		return "", false
	}
	var expanded string
	if strings.HasPrefix(raw, "~/") {
		if sp != nil && sp.s != nil && strings.TrimSpace(sp.s.home) != "" {
			expanded = sp.s.expand(raw)
		} else if home, err := os.UserHomeDir(); err == nil && home != "" {
			expanded = filepath.Join(home, raw[2:])
		} else {
			return "", false
		}
	} else if filepath.IsAbs(raw) {
		expanded = filepath.Clean(raw)
	} else {
		return "", false
	}
	if !filepath.IsAbs(expanded) {
		return "", false
	}
	return expanded, true
}

// persistReplyImageFiles copies readable local image files attached via
// `calico reply --file` into `<calico_home>/uploads/YYYYMMDD/<6hex>-<uploadName>`
// so previews survive cleanup of temporary source paths (e.g. /tmp/...).
// Any non-image, oversized (>20 MiB), non-regular/symlink, unreadable, or
// already-uploaded path safely falls back to its original value without
// blocking reply delivery.
func (sp *Super) persistReplyImageFiles(files []string) []string {
	if len(files) == 0 {
		return files
	}
	baseDir := sp.uploadsBaseDir()
	if baseDir == "" {
		return files
	}
	uploadsRoot := filepath.Join(baseDir, "uploads")
	canonUploads := canonicalPathOrParent(uploadsRoot)
	now := time.Now()
	if sp != nil {
		if n := sp.now(); !n.IsZero() {
			now = n
		}
	}

	out := make([]string, 0, len(files))
	for _, raw := range files {
		resolved := sp.persistReplyImageFile(raw, uploadsRoot, canonUploads, now)
		if resolved == "" || slices.Contains(out, resolved) {
			continue
		}
		out = append(out, resolved)
	}
	return out
}

func (sp *Super) persistReplyImageFile(raw, uploadsRoot, canonUploads string, now time.Time) string {
	expanded, ok := sp.expandLocalReplyFile(raw)
	if !ok || !isReplySnapshotImagePath(expanded) {
		return raw
	}

	// Reject directories, leaf symlinks, FIFOs, sockets, and special devices before opening.
	lfi, err := os.Lstat(expanded)
	if err != nil || !lfi.Mode().IsRegular() || lfi.Size() <= 0 || lfi.Size() > replyImageSnapshotMax {
		return raw
	}

	// Skip files that already live inside <calico_home>/uploads/ (handling symlinked
	// ancestor directories such as /tmp -> /private/tmp).
	parentReal, err := filepath.EvalSymlinks(filepath.Dir(expanded))
	if err != nil || parentReal == "" {
		return raw
	}
	canonSrc := filepath.Join(filepath.Clean(parentReal), filepath.Base(expanded))
	if isPathWithinDir(expanded, uploadsRoot) || isPathWithinDir(canonSrc, canonUploads) {
		return raw
	}

	f, err := openRegularFileReadOnly(expanded)
	if err != nil {
		return raw
	}
	defer f.Close()

	ffi, err := f.Stat()
	if err != nil || !ffi.Mode().IsRegular() || !os.SameFile(lfi, ffi) || ffi.Size() <= 0 || ffi.Size() > replyImageSnapshotMax {
		return raw
	}

	dayDir := filepath.Join(uploadsRoot, now.Format("20060102"))
	if err := os.MkdirAll(dayDir, 0o700); err != nil {
		return raw
	}
	tmp, err := os.CreateTemp(dayDir, ".reply-snap-*")
	if err != nil {
		return raw
	}
	tmpPath := tmp.Name()
	_ = tmp.Chmod(0o600)

	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(f, replyImageSnapshotMax+1))
	closeErr := tmp.Close()
	if copyErr != nil || closeErr != nil || n <= 0 || n > replyImageSnapshotMax {
		_ = os.Remove(tmpPath)
		return raw
	}

	name := uploadName(filepath.Base(expanded))
	if destPath, ok := publishReplyImageSnapshot(tmpPath, dayDir, name, n, h.Sum(nil)); ok {
		return destPath
	}
	return raw
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	name := uploadName(r.URL.Query().Get("name"))
	dir := filepath.Join(calicoDir(), "uploads", time.Now().Format("20060102"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fail(w, err)
		return
	}
	path := filepath.Join(dir, randomToken()[:6]+"-"+name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		fail(w, err)
		return
	}
	n, err := io.Copy(f, http.MaxBytesReader(w, r.Body, maxUpload))
	f.Close()
	if err != nil {
		os.Remove(path)
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeJSON(w, 413, map[string]any{"error": "文件太大了（最多 25 MB）"})
			return
		}
		fail(w, err)
		return
	}
	resp := map[string]any{"path": path, "name": name, "size": n}
	if w, h, ok := s.imgDims.probe(path); ok {
		resp["w"] = w
		resp["h"] = h
	}
	writeJSON(w, 200, resp)
}
