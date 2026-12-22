package calico

import (
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// fileSubdirScanMax bounds how many immediate non-hidden subdirectories the
// one-level workspace fallback probes for a relative path. A workspace root
// with more entries is still served for its direct paths; the fallback only
// needs a cheap, bounded scan for the common multi-repo layout.
const fileSubdirScanMax = 256

// sanitizeSubdirRel validates the client-supplied relative path used by the
// one-level subdirectory fallback. It must stay a plain relative slash path:
// no absolute root, home prefix, backslash, NUL/control bytes or traversal
// segment that could escape the scanned subdirectory.
func sanitizeSubdirRel(rel string) (string, bool) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", false
	}
	if strings.ContainsAny(rel, "\\\x00") {
		return "", false
	}
	for _, r := range rel {
		if r < 0x20 {
			return "", false
		}
	}
	if strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "~") {
		return "", false
	}
	cleaned := path.Clean(rel)
	if cleaned == "." || cleaned == "/" || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", false
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == "" || seg == ".." {
			return "", false
		}
	}
	return cleaned, true
}

// resolveFileSubdirFallback handles repo-relative paths clicked inside a Worker
// drawer under a multi-repository workspace root (for example a workspace
// directory containing one folder per repository). When the direct join
// <cwd>/<rel> does not exist, it scans exactly one level of non-hidden
// subdirectories of cwd:
//
//   - exactly one hit  -> resolved is the real absolute file path and
//     candidates contains that single hit; the caller serves it through the
//     normal validation/serving pipeline and announces it via
//     X-Calico-Resolved-Path;
//   - more than one hit -> candidates lists every hit and found is true with
//     resolved empty; the caller must answer 404 with the candidates and
//     must never guess;
//   - no hit / invalid context -> found is false and the caller keeps the
//     existing remote-node fallback and plain 404 behavior.
//
// The scan never descends deeper than one level, skips dot-directories and
// does not follow symlinked directories (DirEntry.IsDir is an lstat type
// check), so it does not widen the existing authenticated file-read boundary.
func (s *Server) resolveFileSubdirFallback(r *http.Request) (resolved string, candidates []string, found bool) {
	q := r.URL.Query()
	cwdRaw := strings.TrimSpace(q.Get("cwd"))
	relRaw := strings.TrimSpace(q.Get("rel"))
	if cwdRaw == "" || relRaw == "" {
		return "", nil, false
	}
	rel, ok := sanitizeSubdirRel(relRaw)
	if !ok {
		return "", nil, false
	}
	cwdAbs := s.expand(cwdRaw)
	cwdFi, err := os.Stat(cwdAbs)
	if err != nil || !cwdFi.IsDir() {
		return "", nil, false
	}
	entries, err := os.ReadDir(cwdAbs)
	if err != nil {
		return "", nil, false
	}
	hits := make([]string, 0, 2)
	scanned := 0
	cwdProtected := isMacOSTCCProtectedPath(s.home, cwdAbs)
	for _, ent := range entries {
		if scanned >= fileSubdirScanMax {
			break
		}
		name := ent.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		// IsDir reports the lstat type: a symlink to a directory is not
		// treated as a scan target.
		if !ent.IsDir() {
			continue
		}
		subdir := filepath.Join(cwdAbs, name)
		// Never speculatively cross from an unprotected root (such as $HOME)
		// into macOS TCC-gated folders (~/Documents, ~/Desktop, ~/Downloads,
		// ~/Library/Containers, etc.) when Full Disk Access is not granted.
		if !cwdProtected && shouldSkipMacOSBackgroundPath(s.home, subdir) {
			continue
		}
		scanned++
		hit := filepath.Join(subdir, rel)
		fi, err := os.Stat(hit)
		if err != nil || fi.IsDir() {
			continue
		}
		hits = append(hits, hit)
	}
	sort.Strings(hits)
	switch len(hits) {
	case 0:
		return "", nil, false
	case 1:
		return hits[0], hits, true
	default:
		return "", hits, true
	}
}

// fileRelContextSuffix renders the cwd/rel context as a query suffix for
// implicit cross-machine file fallback URLs, so the target node applies the
// same one-level subdirectory resolution. It returns "" when the request did
// not carry relative-path context.
func fileRelContextSuffix(r *http.Request) string {
	q := r.URL.Query()
	cwd := strings.TrimSpace(q.Get("cwd"))
	rel := strings.TrimSpace(q.Get("rel"))
	if cwd == "" || rel == "" {
		return ""
	}
	return "&cwd=" + url.QueryEscape(cwd) + "&rel=" + url.QueryEscape(rel)
}
