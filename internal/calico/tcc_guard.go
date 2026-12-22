package calico

import (
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
)

// macOS TCC (Transparency, Consent, and Control) protection for background
// filesystem discovery.
//
// Two macOS Sonoma/Sequoia behaviors can trap a background CLI polling loop in
// an endless "would like to access data from other apps" prompt loop:
//
//  1. Go's filepath.Glob silently swallows EPERM/EACCES from os.Stat/os.Open/
//     Readdirnames and returns (nil, nil). A periodic poller therefore keeps
//     re-probing a denied directory every few seconds forever.
//  2. Bare ad-hoc-signed Go CLI binaries (no .app bundle / Developer ID) often
//     cannot persist kTCCServiceSystemPolicyAppData grants even when the user
//     clicks "Allow" — the current call returns err == nil, and the very next
//     poll triggers the same modal again.
//
// To eliminate both loops while keeping normal permitted environments zero-
// regression:
//
//   - On macOS, scanning third-party app-data directories (such as
//     ~/Library/Application Support/Claude*, ~/Library/Application Support/Cursor/User,
//     ~/Library/Containers, and ~/Library/Group Containers) is gated by a silent,
//     non-prompting Full Disk Access (FDA) probe (with CALICO_CLAUDE_DESKTOP=1/0
//     and CALICO_CURSOR_IDE=1/0 overrides; live Claude Desktop sessions still
//     appear via ~/.claude/sessions and Cursor IDE transcripts still appear via
//     ~/.cursor/projects without touching ~/Library).
//   - Every external/desktop directory scan goes through permDeniedGuard, which
//     probes directories explicitly, replaces filepath.Glob with a permission-
//     aware progressive glob, serializes concurrent probes to the same path,
//     and permanently skips any path (and its descendants) in this process the
//     first time fs.ErrPermission (EPERM/EACCES) is observed.

var desktopGOOS = runtime.GOOS

var tccPermGuard = newPermDeniedGuard()

func isPermError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, fs.ErrPermission) ||
		errors.Is(err, os.ErrPermission) ||
		errors.Is(err, syscall.EPERM) ||
		errors.Is(err, syscall.EACCES)
}

type permDeniedGuard struct {
	mu       sync.RWMutex
	denied   map[string]struct{}
	inFlight map[string]chan struct{}

	// Optional hooks for deterministic unit tests. Always copied under RLock
	// and called outside the lock so blocking OS syscalls never stall callers.
	onProbe        func(path string)
	openFn         func(path string) (*os.File, error)
	statFn         func(path string) (os.FileInfo, error)
	lstatFn        func(path string) (os.FileInfo, error)
	readDirFn      func(path string) ([]os.DirEntry, error)
	readFileFn     func(path string) ([]byte, error)
	evalSymlinksFn func(path string) (string, error)
}

func newPermDeniedGuard() *permDeniedGuard {
	return &permDeniedGuard{
		denied:   map[string]struct{}{},
		inFlight: map[string]chan struct{}{},
	}
}

func (g *permDeniedGuard) reset() {
	g.mu.Lock()
	g.denied = map[string]struct{}{}
	g.inFlight = map[string]chan struct{}{}
	g.onProbe = nil
	g.openFn = nil
	g.statFn = nil
	g.lstatFn = nil
	g.readDirFn = nil
	g.readFileFn = nil
	g.evalSymlinksFn = nil
	g.mu.Unlock()
}

func (g *permDeniedGuard) isDenied(p string) bool {
	if p == "" {
		return false
	}
	p = filepath.Clean(p)
	g.mu.RLock()
	denied := g.isDeniedLocked(p)
	g.mu.RUnlock()
	return denied
}

func (g *permDeniedGuard) isDeniedLocked(cleanPath string) bool {
	if len(g.denied) == 0 {
		return false
	}
	for cur := cleanPath; ; {
		if _, ok := g.denied[cur]; ok {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

func (g *permDeniedGuard) markDeniedLocked(cleanPath string) bool {
	if cleanPath == "" {
		return false
	}
	if _, exists := g.denied[cleanPath]; exists {
		return false
	}
	g.denied[cleanPath] = struct{}{}
	return true
}

func (g *permDeniedGuard) markDenied(p string, err error) {
	if p == "" {
		return
	}
	clean := filepath.Clean(p)
	g.mu.Lock()
	newlyDenied := g.markDeniedLocked(clean)
	g.mu.Unlock()
	if newlyDenied {
		log.Printf("permission denied for %s (%v); skipping further probes in this process", clean, err)
	}
}

// beginProbe checks whether p (or any ancestor) is already marked denied, and
// serializes concurrent first-time probes to the same exact path so simultaneous
// callers do not stack duplicate TCC prompts while waiting on a modal dialog.
func (g *permDeniedGuard) beginProbe(p string) (release func(err error), denied bool) {
	if p == "" {
		return func(error) {}, false
	}
	clean := filepath.Clean(p)
	for {
		g.mu.Lock()
		if g.isDeniedLocked(clean) {
			g.mu.Unlock()
			return nil, true
		}
		if wait, busy := g.inFlight[clean]; busy {
			g.mu.Unlock()
			<-wait
			continue
		}
		done := make(chan struct{})
		g.inFlight[clean] = done
		g.mu.Unlock()
		return func(err error) {
			newlyDenied := false
			g.mu.Lock()
			if isPermError(err) {
				newlyDenied = g.markDeniedLocked(clean)
			}
			delete(g.inFlight, clean)
			g.mu.Unlock()
			close(done)
			if newlyDenied {
				log.Printf("permission denied for %s (%v); skipping further probes in this process", clean, err)
			}
		}, false
	}
}

func (g *permDeniedGuard) getOpenHooks() (func(string) (*os.File, error), func(string)) {
	g.mu.RLock()
	openFn := g.openFn
	onProbe := g.onProbe
	g.mu.RUnlock()
	if openFn == nil {
		openFn = os.Open
	}
	return openFn, onProbe
}

func (g *permDeniedGuard) getStatHooks() (func(string) (os.FileInfo, error), func(string)) {
	g.mu.RLock()
	statFn := g.statFn
	onProbe := g.onProbe
	g.mu.RUnlock()
	if statFn == nil {
		statFn = os.Stat
	}
	return statFn, onProbe
}

func (g *permDeniedGuard) getLstatHooks() (func(string) (os.FileInfo, error), func(string)) {
	g.mu.RLock()
	lstatFn := g.lstatFn
	onProbe := g.onProbe
	g.mu.RUnlock()
	if lstatFn == nil {
		lstatFn = os.Lstat
	}
	return lstatFn, onProbe
}

func (g *permDeniedGuard) getReadDirHooks() (func(string) ([]os.DirEntry, error), func(string)) {
	g.mu.RLock()
	readDirFn := g.readDirFn
	onProbe := g.onProbe
	g.mu.RUnlock()
	if readDirFn == nil {
		readDirFn = os.ReadDir
	}
	return readDirFn, onProbe
}

func (g *permDeniedGuard) getReadFileHooks() (func(string) ([]byte, error), func(string)) {
	g.mu.RLock()
	readFileFn := g.readFileFn
	onProbe := g.onProbe
	g.mu.RUnlock()
	if readFileFn == nil {
		readFileFn = os.ReadFile
	}
	return readFileFn, onProbe
}

func (g *permDeniedGuard) getEvalSymlinksHooks() (func(string) (string, error), func(string)) {
	g.mu.RLock()
	evalFn := g.evalSymlinksFn
	onProbe := g.onProbe
	g.mu.RUnlock()
	if evalFn == nil {
		evalFn = filepath.EvalSymlinks
	}
	return evalFn, onProbe
}

// probeDir explicitly opens dir and reads at most one directory entry so both
// open(2) and getdirentries(2) TCC checks are surfaced immediately. ENOENT and
// ENOTDIR return false without tripping the circuit breaker; EPERM/EACCES trip
// the circuit breaker so subsequent polls skip dir with zero syscalls.
func (g *permDeniedGuard) probeDir(dir string) bool {
	if dir == "" {
		return false
	}
	release, denied := g.beginProbe(dir)
	if denied {
		return false
	}
	var probeErr error
	defer func() { release(probeErr) }()

	openFn, onProbe := g.getOpenHooks()
	if onProbe != nil {
		onProbe(dir)
	}
	f, err := openFn(dir)
	if err != nil {
		probeErr = err
		return false
	}
	_, rerr := f.ReadDir(1)
	_ = f.Close()
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		probeErr = rerr
		return false
	}
	return true
}

// probeFile explicitly opens path and verifies it is a readable regular file.
// Used before sql.Open("sqlite", ...) so SQLite never hides EPERM/EACCES behind
// a generic SQLITE_CANTOPEN error.
func (g *permDeniedGuard) probeFile(path string) bool {
	if path == "" {
		return false
	}
	release, denied := g.beginProbe(path)
	if denied {
		return false
	}
	var probeErr error
	defer func() { release(probeErr) }()

	openFn, onProbe := g.getOpenHooks()
	if onProbe != nil {
		onProbe(path)
	}
	f, err := openFn(path)
	if err != nil {
		probeErr = err
		return false
	}
	fi, serr := f.Stat()
	_ = f.Close()
	if serr != nil {
		probeErr = serr
		return false
	}
	return fi.Mode().IsRegular()
}

func (g *permDeniedGuard) open(path string) (*os.File, error) {
	if path == "" {
		return nil, fs.ErrInvalid
	}
	release, denied := g.beginProbe(path)
	if denied {
		return nil, fs.ErrPermission
	}
	var probeErr error
	defer func() { release(probeErr) }()

	openFn, onProbe := g.getOpenHooks()
	if onProbe != nil {
		onProbe(path)
	}
	f, err := openFn(path)
	probeErr = err
	return f, err
}

func (g *permDeniedGuard) readDir(dir string) ([]os.DirEntry, error) {
	if dir == "" {
		return nil, fs.ErrInvalid
	}
	release, denied := g.beginProbe(dir)
	if denied {
		return nil, fs.ErrPermission
	}
	var probeErr error
	defer func() { release(probeErr) }()

	readDirFn, onProbe := g.getReadDirHooks()
	if onProbe != nil {
		onProbe(dir)
	}
	entries, err := readDirFn(dir)
	probeErr = err
	return entries, err
}

func (g *permDeniedGuard) stat(path string) (os.FileInfo, error) {
	if path == "" {
		return nil, fs.ErrInvalid
	}
	release, denied := g.beginProbe(path)
	if denied {
		return nil, fs.ErrPermission
	}
	var probeErr error
	defer func() { release(probeErr) }()

	statFn, onProbe := g.getStatHooks()
	if onProbe != nil {
		onProbe(path)
	}
	fi, err := statFn(path)
	probeErr = err
	return fi, err
}

func (g *permDeniedGuard) lstat(path string) (os.FileInfo, error) {
	if path == "" {
		return nil, fs.ErrInvalid
	}
	release, denied := g.beginProbe(path)
	if denied {
		return nil, fs.ErrPermission
	}
	var probeErr error
	defer func() { release(probeErr) }()

	lstatFn, onProbe := g.getLstatHooks()
	if onProbe != nil {
		onProbe(path)
	}
	fi, err := lstatFn(path)
	probeErr = err
	return fi, err
}

func (g *permDeniedGuard) readFile(path string) ([]byte, error) {
	if path == "" {
		return nil, fs.ErrInvalid
	}
	release, denied := g.beginProbe(path)
	if denied {
		return nil, fs.ErrPermission
	}
	var probeErr error
	defer func() { release(probeErr) }()

	readFileFn, onProbe := g.getReadFileHooks()
	if onProbe != nil {
		onProbe(path)
	}
	b, err := readFileFn(path)
	probeErr = err
	return b, err
}

func (g *permDeniedGuard) evalSymlinks(path string) (string, error) {
	if path == "" {
		return "", fs.ErrInvalid
	}
	release, denied := g.beginProbe(path)
	if denied {
		return "", fs.ErrPermission
	}
	var probeErr error
	defer func() { release(probeErr) }()

	evalFn, onProbe := g.getEvalSymlinksHooks()
	if onProbe != nil {
		onProbe(path)
	}
	resolved, err := evalFn(path)
	probeErr = err
	return resolved, err
}

func (g *permDeniedGuard) isDir(path string) bool {
	fi, err := g.stat(path)
	return err == nil && fi.IsDir()
}

func (g *permDeniedGuard) isFile(path string) bool {
	fi, err := g.stat(path)
	return err == nil && fi.Mode().IsRegular()
}

func hasGlobMeta(path string) bool {
	magicChars := `*?[`
	if runtime.GOOS != "windows" {
		magicChars = `*?[\`
	}
	return strings.ContainsAny(path, magicChars)
}

func cleanGlobDir(path string) string {
	switch path {
	case "":
		return "."
	case string(filepath.Separator):
		return path
	default:
		return path[:len(path)-1]
	}
}

func validateGlobPattern(pattern string) error {
	if _, err := filepath.Match(pattern, ""); err != nil {
		return err
	}
	for _, seg := range strings.Split(pattern, string(filepath.Separator)) {
		if _, err := filepath.Match(seg, ""); err != nil {
			return err
		}
	}
	return nil
}

// glob is a permission-aware replacement for filepath.Glob. Unlike
// filepath.Glob, it never silently swallows EPERM/EACCES: every directory read
// and entry probe passes through permDeniedGuard so any permission-denied
// directory is recorded once and skipped on all subsequent polls.
func (g *permDeniedGuard) glob(pattern string) ([]string, error) {
	if err := validateGlobPattern(pattern); err != nil {
		return nil, err
	}
	matches, err := g.globRecursive(pattern, false)
	if err != nil {
		return nil, err
	}
	sort.Strings(matches)
	return matches, nil
}

func (g *permDeniedGuard) globRecursive(pattern string, dirsOnly bool) ([]string, error) {
	if !hasGlobMeta(pattern) {
		if _, err := g.lstat(pattern); err != nil {
			return nil, nil
		}
		return []string{pattern}, nil
	}
	dir, file := filepath.Split(pattern)
	dir = cleanGlobDir(dir)
	if !hasGlobMeta(dir) {
		return g.globInDir(dir, file, dirsOnly, nil)
	}
	if dir == pattern {
		return nil, filepath.ErrBadPattern
	}
	parents, err := g.globRecursive(dir, true)
	if err != nil {
		return nil, err
	}
	var matches []string
	if !hasGlobMeta(file) {
		for _, d := range parents {
			if g.isDenied(d) {
				continue
			}
			p := filepath.Join(d, file)
			if _, err := g.lstat(p); err == nil {
				matches = append(matches, p)
			} else if isPermError(err) {
				// On POSIX/macOS, lstat(d/file) fails with EACCES/EPERM when
				// traversing parent directory d is denied, so circuit-break d
				// directly to prevent probing other filenames under d.
				g.markDenied(d, err)
			}
		}
		return matches, nil
	}
	for _, d := range parents {
		matches, err = g.globInDir(d, file, dirsOnly, matches)
		if err != nil {
			return matches, err
		}
	}
	return matches, nil
}

func (g *permDeniedGuard) globInDir(dir, pattern string, dirsOnly bool, matches []string) ([]string, error) {
	if g.isDenied(dir) {
		return matches, nil
	}
	entries, err := g.readDir(dir)
	if err != nil {
		return matches, nil
	}
	for _, ent := range entries {
		if dirsOnly && !ent.IsDir() && ent.Type()&fs.ModeSymlink == 0 {
			continue
		}
		name := ent.Name()
		matched, err := filepath.Match(pattern, name)
		if err != nil {
			return matches, err
		}
		if matched {
			matches = append(matches, filepath.Join(dir, name))
		}
	}
	return matches, nil
}

// walkDir guards filepath.WalkDir against permission-denied roots and subtrees.
func (g *permDeniedGuard) walkDir(root string, fn fs.WalkDirFunc) error {
	if root == "" || g.isDenied(root) {
		return nil
	}
	if !g.probeDir(root) {
		return nil
	}
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if isPermError(err) {
				g.markDenied(p, err)
				return nil
			}
			return fn(p, d, err)
		}
		if p != root && d != nil && d.IsDir() && g.isDenied(p) {
			return fs.SkipDir
		}
		return fn(p, d, nil)
	})
}

// ---------------------------------------------------------------- macOS FDA & App-Data Gate

var (
	macOSFDAProbeFn = probeMacOSFullDiskAccess

	macOSFDACache struct {
		sync.Mutex
		m        map[string]bool
		loggedNo map[string]bool
	}
)

func resetMacOSFDACache() {
	macOSFDACache.Lock()
	macOSFDACache.m = nil
	macOSFDACache.loggedNo = nil
	macOSFDACache.Unlock()
}

// probeMacOSFullDiskAccess checks whether this process holds macOS Full Disk
// Access (kTCCServiceSystemPolicyAllFiles) without triggering any user TCC
// dialog. Opening TCC.db (or the TimeMachine system plist fallback) fails
// silently with EPERM when FDA is absent and succeeds when FDA is granted.
func probeMacOSFullDiskAccess(home string) bool {
	var candidates []string
	if home != "" {
		candidates = append(candidates, filepath.Join(home, "Library", "Application Support", "com.apple.TCC", "TCC.db"))
	}
	candidates = append(candidates, "/Library/Preferences/com.apple.TimeMachine.plist")
	for _, p := range candidates {
		f, err := os.Open(p)
		if err != nil {
			if isPermError(err) {
				return false
			}
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return false
		}
		var buf [1]byte
		_, rerr := f.Read(buf[:])
		_ = f.Close()
		if rerr == nil || errors.Is(rerr, io.EOF) {
			return true
		}
		return false
	}
	return false
}

// hasMacOSFullDiskAccess returns true on non-macOS systems, or on macOS when
// the silent FDA probe succeeded (cached per home for the process lifetime).
func hasMacOSFullDiskAccess(home string) bool {
	if desktopGOOS != "darwin" {
		return true
	}
	if strings.TrimSpace(home) == "" {
		home, _ = os.UserHomeDir()
	}
	key := filepath.Clean(home)
	macOSFDACache.Lock()
	if macOSFDACache.m != nil {
		if ok, found := macOSFDACache.m[key]; found {
			macOSFDACache.Unlock()
			return ok
		}
	}
	probe := macOSFDAProbeFn
	macOSFDACache.Unlock()

	ok := probe(home)

	macOSFDACache.Lock()
	if macOSFDACache.m == nil {
		macOSFDACache.m = map[string]bool{}
	}
	macOSFDACache.m[key] = ok
	macOSFDACache.Unlock()
	return ok
}

// claudeDesktopScanAllowed decides whether background polling should scan
// ~/Library/Application Support/Claude and Claude-3p on macOS.
//
// Bare ad-hoc-signed Go binaries without Full Disk Access frequently trigger an
// endless "would like to access data from other apps" prompt loop on macOS
// Sonoma/Sequoia even after the user clicks Allow. Active Claude Desktop
// sessions are already discovered via ~/.claude/sessions/<pid>.json without
// touching ~/Library, so resting history scanning is enabled automatically when
// Full Disk Access is present or when explicitly opted in via
// CALICO_CLAUDE_DESKTOP=1.
func claudeDesktopScanAllowed(home string) bool {
	if desktopGOOS != "darwin" {
		return false
	}
	if raw, ok := os.LookupEnv("CALICO_CLAUDE_DESKTOP"); ok {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "0", "false", "off", "no":
			return false
		case "1", "true", "on", "yes":
			return true
		}
	}
	if hasMacOSFullDiskAccess(home) {
		return true
	}
	key := filepath.Clean(home)
	shouldLog := false
	macOSFDACache.Lock()
	if macOSFDACache.loggedNo == nil {
		macOSFDACache.loggedNo = map[string]bool{}
	}
	if !macOSFDACache.loggedNo[key] {
		macOSFDACache.loggedNo[key] = true
		shouldLog = true
	}
	macOSFDACache.Unlock()
	if shouldLog {
		log.Printf("skipping macOS ~/Library/Application Support/Claude* index scan (Full Disk Access not granted; live Claude Desktop sessions still appear via ~/.claude/sessions; grant Full Disk Access or set CALICO_CLAUDE_DESKTOP=1 to include resting history)")
	}
	return false
}

// cursorIDEScanAllowed decides whether background polling should scan
// ~/Library/Application Support/Cursor/User on macOS for Cursor IDE metadata
// enrichment (state.vscdb and workspaceStorage/*/workspace.json).
//
// Without Full Disk Access, polling ~/Library/Application Support/Cursor/User
// can trigger repeated macOS app-data TCC prompts. Cursor IDE transcripts under
// ~/.cursor/projects/*/agent-transcripts/ remain discoverable and viewable
// without touching ~/Library, so IDE metadata enrichment is gated behind Full
// Disk Access on macOS with an optional CALICO_CURSOR_IDE=1/0 override.
func cursorIDEScanAllowed(home string) bool {
	if raw, ok := os.LookupEnv("CALICO_CURSOR_IDE"); ok {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "0", "false", "off", "no":
			return false
		case "1", "true", "on", "yes":
			return true
		}
	}
	if desktopGOOS != "darwin" {
		return true
	}
	if hasMacOSFullDiskAccess(home) {
		return true
	}
	key := "cursor:" + filepath.Clean(home)
	shouldLog := false
	macOSFDACache.Lock()
	if macOSFDACache.loggedNo == nil {
		macOSFDACache.loggedNo = map[string]bool{}
	}
	if !macOSFDACache.loggedNo[key] {
		macOSFDACache.loggedNo[key] = true
		shouldLog = true
	}
	macOSFDACache.Unlock()
	if shouldLog {
		log.Printf("skipping macOS ~/Library/Application Support/Cursor/User metadata scan (Full Disk Access not granted; Cursor IDE transcripts still appear via ~/.cursor/projects; grant Full Disk Access or set CALICO_CURSOR_IDE=1 to include workspace/title enrichment)")
	}
	return false
}

func resolveMacOSHomeCandidates(home string) []string {
	if strings.TrimSpace(home) == "" {
		home, _ = os.UserHomeDir()
	}
	if strings.TrimSpace(home) == "" {
		return nil
	}
	cleanHome := filepath.Clean(home)
	out := []string{cleanHome}
	if resolved, err := filepath.EvalSymlinks(cleanHome); err == nil && resolved != "" {
		if cleanRes := filepath.Clean(resolved); cleanRes != cleanHome {
			out = append(out, cleanRes)
		}
	}
	return out
}

func pathWithinHomeSubdirCaseInsensitive(home, p string, relParts ...string) bool {
	if desktopGOOS != "darwin" || strings.TrimSpace(p) == "" || len(relParts) == 0 {
		return false
	}
	homes := resolveMacOSHomeCandidates(home)
	if len(homes) == 0 {
		return false
	}
	raw := strings.TrimSpace(p)
	if strings.HasPrefix(raw, "~/") {
		raw = filepath.Join(homes[0], raw[2:])
	}
	clean := filepath.Clean(raw)
	for _, h := range homes {
		rel, err := filepath.Rel(h, clean)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		segs := strings.Split(filepath.ToSlash(rel), "/")
		if len(segs) < len(relParts) {
			continue
		}
		match := true
		for i, want := range relParts {
			if !strings.EqualFold(segs[i], want) {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// isMacOSTCCAppContainer reports whether p points into macOS sandboxed app
// container directories (~/Library/Containers or ~/Library/Group Containers)
// that trigger kTCCServiceSystemPolicyAppData when accessed without FDA.
func isMacOSTCCAppContainer(home, p string) bool {
	return pathWithinHomeSubdirCaseInsensitive(home, p, "Library", "Containers") ||
		pathWithinHomeSubdirCaseInsensitive(home, p, "Library", "Group Containers")
}

// isMacOSTCCProtectedUserFolder reports whether p points into macOS TCC-gated
// user folders (~/Documents, ~/Desktop, ~/Downloads, or iCloud Drive under
// ~/Library/Mobile Documents). Background stat/lstat/EvalSymlinks/ReadDir
// calls inside these folders without Full Disk Access trigger system TCC
// prompts attributing the access to calico (and re-prompt whenever an ad-hoc
// signed binary's CDHash changes across updates).
func isMacOSTCCProtectedUserFolder(home, p string) bool {
	return pathWithinHomeSubdirCaseInsensitive(home, p, "Documents") ||
		pathWithinHomeSubdirCaseInsensitive(home, p, "Desktop") ||
		pathWithinHomeSubdirCaseInsensitive(home, p, "Downloads") ||
		pathWithinHomeSubdirCaseInsensitive(home, p, "Library", "Mobile Documents")
}

// isMacOSTCCProtectedPath reports whether p points into any macOS TCC-gated
// app-container or user-folder tree.
func isMacOSTCCProtectedPath(home, p string) bool {
	return isMacOSTCCAppContainer(home, p) || isMacOSTCCProtectedUserFolder(home, p)
}

// shouldSkipMacOSBackgroundPath reports whether a background poller should skip
// probing p either because p was previously permission-denied or because p
// points into a TCC-protected macOS app container or user folder (~/Documents,
// ~/Desktop, ~/Downloads, ~/Library/Mobile Documents) while FDA is not granted.
func shouldSkipMacOSBackgroundPath(home, p string) bool {
	if p == "" {
		return false
	}
	if tccPermGuard.isDenied(p) {
		return true
	}
	if strings.TrimSpace(home) == "" {
		home, _ = os.UserHomeDir()
	}
	if isMacOSTCCProtectedPath(home, p) && !hasMacOSFullDiskAccess(home) {
		return true
	}
	return false
}

// backgroundWorkdirAvailable checks whether an external resting CLI session's
// working directory can be probed during background discovery. On macOS without
// Full Disk Access, protected user folders (~/Documents, ~/Desktop,
// ~/Downloads, ~/Library/Mobile Documents) are treated as available without
// issuing a stat syscall so background discovery never triggers a TCC dialog
// and never falsely labels a real user project as unavailable; app containers
// and already permission-denied paths remain unavailable.
func backgroundWorkdirAvailable(home, dir string) bool {
	if !filepath.IsAbs(dir) || tccPermGuard.isDenied(dir) {
		return false
	}
	if strings.TrimSpace(home) == "" {
		home, _ = os.UserHomeDir()
	}
	if isMacOSTCCAppContainer(home, dir) && !hasMacOSFullDiskAccess(home) {
		return false
	}
	if isMacOSTCCProtectedUserFolder(home, dir) && !hasMacOSFullDiskAccess(home) {
		return true
	}
	return tccPermGuard.isDir(dir)
}

// darwinSafeSubprocessDir returns ~/.calico on macOS (creating it if needed)
// so background and on-demand CLI probes never inherit $HOME as their working
// directory and accidentally scan ~/Documents under calico's macOS TCC
// responsible-process chain. Returns "" on non-macOS platforms.
func darwinSafeSubprocessDir(home string) string {
	if desktopGOOS != "darwin" {
		return ""
	}
	if strings.TrimSpace(home) == "" {
		home, _ = os.UserHomeDir()
	}
	if strings.TrimSpace(home) == "" {
		return ""
	}
	dir := filepath.Join(filepath.Clean(home), ".calico")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	return dir
}
