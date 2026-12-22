package calico

import (
	"bufio"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// When an external tool overwrites ~/.claude/settings.json and removes Calico's
// SessionStart hook, herdr leaves agent_session empty for Claude panes. Like
// guessCodex and guessAgy, guessClaude pairs a pane with its session JSONL
// under $CLAUDE_CONFIG_DIR/projects using the encoded cwd, creation/write
// window, subagent/sidechain exclusion, optional Calico worker identity, and
// exclusive per-pane claims so concurrent sessions in the same directory never
// cross-talk.

func (s *Server) claudeConfigDir() string {
	home := ""
	if s != nil {
		home = s.home
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return envOr("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
}

// claudeProjectSlug encodes a working directory the same way Claude Code maps
// cwd paths to subdirectories under <config>/projects/.
func claudeProjectSlug(cwd string) string {
	cwd = filepath.Clean(cwd)
	if len(cwd) > 1 {
		cwd = strings.TrimRight(cwd, `/\`)
	}
	var b strings.Builder
	b.Grow(len(cwd))
	for _, r := range cwd {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func claudeProjectDirs(root, cwd string) []string {
	return claudeProjectDirsForHome("", root, cwd)
}

func claudeProjectDirsForHome(home, root, cwd string) []string {
	if root == "" || cwd == "" {
		return nil
	}
	projectsRoot := filepath.Join(root, "projects")
	seen := map[string]bool{}
	var dirs []string
	add := func(p string) {
		if p == "" {
			return
		}
		d := filepath.Join(projectsRoot, claudeProjectSlug(p))
		if seen[d] || !tccPermGuard.isDir(d) {
			return
		}
		seen[d] = true
		dirs = append(dirs, d)
	}
	add(cwd)
	if !shouldSkipMacOSBackgroundPath(home, cwd) {
		if real, err := tccPermGuard.evalSymlinks(cwd); err == nil && real != "" {
			add(real)
		}
	}
	return dirs
}

func claudeSessionID(path string) string {
	base := filepath.Base(path)
	if !strings.HasSuffix(base, ".jsonl") {
		return ""
	}
	return strings.TrimSuffix(base, ".jsonl")
}

func isClaudeCandidateFile(name string) bool {
	if !strings.HasSuffix(name, ".jsonl") || len(name) <= len(".jsonl") {
		return false
	}
	if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "agent-") || strings.HasPrefix(name, "subagent-") {
		return false
	}
	return true
}

func isClaudeTranscriptPath(p string) bool {
	base := filepath.Base(p)
	if !isClaudeCandidateFile(base) {
		return false
	}
	if strings.HasPrefix(base, "rollout-") || base == "transcript.jsonl" || base == "transcript_full.jsonl" {
		return false
	}
	return filepath.Base(filepath.Dir(filepath.Dir(p))) == "projects"
}

type claudeMeta struct {
	cwd         string
	born        time.Time
	sidechain   bool
	workerName  string
	isRouter    bool
	firstPrompt string
}

func parseRFC3339Any(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func extractClaudePromptIdentity(raw json.RawMessage, m *claudeMeta) {
	if len(raw) == 0 || (m.workerName != "" && m.isRouter && m.firstPrompt != "") {
		return
	}
	text, _ := promptText(raw)
	text = strings.TrimSpace(unwrapPastedContent(text))
	if text == "" {
		return
	}
	if m.firstPrompt == "" && !noise(text) {
		m.firstPrompt = text
	}
	if m.workerName == "" {
		if match := agyWorkerLineRe.FindStringSubmatch(text); match != nil {
			m.workerName = match[1]
		} else if match := agyWorkerBriefRe.FindStringSubmatch(text); match != nil {
			m.workerName = match[1]
		}
	}
	if !m.isRouter && strings.Contains(text, "[calico] Session start.") {
		m.isRouter = true
	}
}

// claudeTranscriptMeta inspects the leading lines of a Claude session JSONL to
// recover its creation timestamp, cwd, sidechain/subagent status, and optional
// Calico worker/router identity.
func claudeTranscriptMeta(path string, fi os.FileInfo) claudeMeta {
	var m claudeMeta
	if f, err := tccPermGuard.open(path); err == nil {
		defer f.Close()
		r := bufio.NewReaderSize(f, 64<<10)
		const (
			maxLines    = 24
			maxLineSize = 512 << 10
			maxTotal    = 1 << 20
		)
		var total int
		seenSidechain := false
		seenMain := false
		seenUser := false
		for i := 0; i < maxLines && total < maxTotal; i++ {
			line, err := r.ReadBytes('\n')
			if len(line) == 0 && err != nil {
				break
			}
			total += len(line)
			if len(line) <= maxLineSize {
				var e struct {
					Type        string          `json:"type"`
					Timestamp   string          `json:"timestamp"`
					Cwd         string          `json:"cwd"`
					IsSidechain *bool           `json:"isSidechain"`
					AgentID     string          `json:"agentId"`
					Content     json.RawMessage `json:"content"`
					Message     struct {
						Content json.RawMessage `json:"content"`
					} `json:"message"`
					Attachment *struct {
						Type   string          `json:"type"`
						Prompt json.RawMessage `json:"prompt"`
					} `json:"attachment"`
				}
				if json.Unmarshal(line, &e) == nil {
					if m.born.IsZero() {
						if t, ok := parseRFC3339Any(e.Timestamp); ok {
							m.born = t
						}
					}
					if m.cwd == "" && e.Cwd != "" {
						m.cwd = e.Cwd
					}
					if !seenSidechain && e.IsSidechain != nil {
						seenSidechain = true
						if *e.IsSidechain {
							m.sidechain = true
						} else {
							seenMain = true
						}
					}
					if e.AgentID != "" && !seenMain {
						m.sidechain = true
					}
					switch e.Type {
					case "queue-operation":
						extractClaudePromptIdentity(e.Content, &m)
					case "user":
						seenUser = true
						extractClaudePromptIdentity(e.Message.Content, &m)
					case "attachment":
						if e.Attachment != nil {
							extractClaudePromptIdentity(e.Attachment.Prompt, &m)
						}
					}
					if m.sidechain {
						break
					}
					if !m.born.IsZero() && m.cwd != "" && (m.workerName != "" || m.isRouter || seenUser) {
						break
					}
				}
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				break
			}
		}
	}
	if m.born.IsZero() && fi != nil {
		if bt := birthTime(fi); !bt.IsZero() {
			m.born = bt
		} else {
			m.born = fi.ModTime()
		}
	}
	return m
}

const claudeFallbackScanBudget = 150 * time.Millisecond

var claudeSessionIDCache = struct {
	sync.RWMutex
	m map[sessionIDCacheKey]string
}{m: map[sessionIDCacheKey]string{}}

func resetClaudeSessionCache() {
	claudeSessionIDCache.Lock()
	claudeSessionIDCache.m = map[sessionIDCacheKey]string{}
	claudeSessionIDCache.Unlock()
}

type projectDirEntry struct {
	path string
	mod  time.Time
}

// claudeProjectSubdirsSorted lists immediate subdirectories under projectsRoot
// sorted by directory mtime descending (newest first). When minMod is non-zero,
// directories with known mtime strictly before minMod are pruned.
func claudeProjectSubdirsSorted(projectsRoot string, minMod time.Time) []projectDirEntry {
	if projectsRoot == "" || tccPermGuard.isDenied(projectsRoot) {
		return nil
	}
	entries, err := tccPermGuard.readDir(projectsRoot)
	if err != nil {
		return nil
	}
	hasFloor := !minMod.IsZero()
	dirs := make([]projectDirEntry, 0, len(entries))
	for _, ent := range entries {
		if !ent.IsDir() && ent.Type()&fs.ModeSymlink == 0 {
			continue
		}
		p := filepath.Join(projectsRoot, ent.Name())
		if tccPermGuard.isDenied(p) {
			continue
		}
		var mod time.Time
		if fi, err := ent.Info(); err == nil {
			mod = fi.ModTime()
		}
		if hasFloor && !mod.IsZero() && mod.Before(minMod) {
			continue
		}
		dirs = append(dirs, projectDirEntry{path: p, mod: mod})
	}
	sort.Slice(dirs, func(i, j int) bool {
		if !dirs[i].mod.Equal(dirs[j].mod) {
			return dirs[i].mod.After(dirs[j].mod)
		}
		return dirs[i].path < dirs[j].path
	})
	return dirs
}

// findClaudeSessionByID resolves an explicit Claude session ID via an in-memory
// cache (O(1) isFile check on hit), then direct cwd project directories, and
// finally mtime-sorted project subdirectories.
func findClaudeSessionByID(root, id, cwd string) string {
	return findClaudeSessionByIDForHome("", root, id, cwd)
}

func findClaudeSessionByIDForHome(home, root, id, cwd string) string {
	if root == "" || id == "" || strings.ContainsAny(id, "/*?[\\") {
		return ""
	}
	key := sessionIDCacheKey{root: filepath.Clean(root), id: id}
	claudeSessionIDCache.RLock()
	cached := claudeSessionIDCache.m[key]
	claudeSessionIDCache.RUnlock()
	if cached != "" {
		if tccPermGuard.isFile(cached) {
			return cached
		}
		claudeSessionIDCache.Lock()
		if claudeSessionIDCache.m[key] == cached {
			delete(claudeSessionIDCache.m, key)
		}
		claudeSessionIDCache.Unlock()
	}

	store := func(p string) string {
		claudeSessionIDCache.Lock()
		if len(claudeSessionIDCache.m) >= 4096 {
			claudeSessionIDCache.m = map[sessionIDCacheKey]string{}
		}
		claudeSessionIDCache.m[key] = p
		claudeSessionIDCache.Unlock()
		return p
	}

	checked := map[string]bool{}
	if cwd != "" {
		for _, dir := range claudeProjectDirsForHome(home, root, cwd) {
			checked[dir] = true
			p := filepath.Join(dir, id+".jsonl")
			if tccPermGuard.isFile(p) {
				return store(p)
			}
		}
	}

	projectsRoot := filepath.Join(root, "projects")
	for _, d := range claudeProjectSubdirsSorted(projectsRoot, time.Time{}) {
		if checked[d.path] || tccPermGuard.isDenied(d.path) {
			continue
		}
		p := filepath.Join(d.path, id+".jsonl")
		fi, err := tccPermGuard.stat(p)
		if err == nil && fi.Mode().IsRegular() {
			return store(p)
		}
		if isPermError(err) {
			tccPermGuard.markDenied(d.path, err)
		}
	}
	return ""
}

// claudeLaunchedSession recovers the --session-id / --resume a personal Claude
// pane this Hub started was launched with (launchedSession) and binds it;
// "" leaves the caller guessing.
func (s *Server) claudeLaunchedSession(pane string) string {
	sess := s.launchedSession("claude", pane)
	if sess != "" {
		local, _ := split(pane)
		s.rememberPaneSession(local, "claude", sess)
	}
	return sess
}

func (s *Server) guessClaude(root, pane, cwd string) string {
	sess := s.boundSessionFor("claude", pane)
	if sess == "" {
		sess = s.claudeLaunchedSession(pane)
	}
	if sess != "" {
		if root != "" {
			if p := findClaudeSessionByIDForHome(s.home, root, sess, cwd); p != "" {
				claimTranscript(p, pane)
				return p
			}
		}
		// Explicitly bound session (--session-id or --resume) not on disk yet:
		// never fall through and steal an unrelated session.
		return ""
	}
	pane, _ = split(pane)
	if pane == "" {
		return ""
	}
	since, known := s.startedAt(pane)
	wantName := s.paneName(pane)
	expectedPrompt := s.expectedPromptFor(pane, wantName)
	excluded := s.collectExcludedSessions("claude", pane)

	snap := takeClaimedSnapshot(pane, isClaudeTranscriptPath)
	if existing := snap.existingOwnedFile(); existing != "" {
		return existing
	}
	if cwd == "" || root == "" {
		return ""
	}
	cutoff6h := time.Now().Add(-6 * time.Hour)
	modFloor := cutoff6h
	if known {
		modFloor = since.Truncate(time.Second)
	}

	type cand struct {
		path        string
		born        time.Time
		mod         time.Time
		exact       bool
		promptScore int
	}
	var cs []cand
	considered := map[string]bool{}

	consider := func(path string, requireMetaCwd bool) {
		if considered[path] {
			return
		}
		considered[path] = true
		if snap.isClaimedByOther(path) {
			return
		}
		if !isClaudeCandidateFile(filepath.Base(path)) {
			return
		}
		if sid := claudeSessionID(path); sid != "" && excluded[sid] {
			return
		}
		fi, err := tccPermGuard.stat(path)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 || fi.ModTime().Before(modFloor) {
			return
		}
		meta := claudeTranscriptMeta(path, fi)
		if meta.sidechain {
			return
		}
		if meta.cwd != "" {
			if !sameDirForHome(s.home, meta.cwd, cwd) {
				return
			}
		} else if requireMetaCwd {
			return
		}
		if known {
			if bornBeforeStart(meta.born, since) {
				return
			}
		} else if meta.born.Before(cutoff6h) {
			return
		}
		if wantName != "" {
			if meta.workerName != "" && meta.workerName != wantName {
				return
			}
			if meta.isRouter && wantName != routerName {
				return
			}
			if wantName == routerName && meta.workerName != "" {
				return
			}
		}
		pm := 0
		if expectedPrompt != "" {
			if meta.firstPrompt == "" {
				return
			}
			pm = promptMatch(expectedPrompt, meta.firstPrompt)
			if pm < 0 {
				return
			}
		}
		exact := wantName != "" && (meta.workerName == wantName || (wantName == routerName && meta.isRouter))
		cs = append(cs, cand{path: path, born: meta.born, mod: fi.ModTime(), exact: exact, promptScore: pm})
	}

	// Fast path: check project directories derived directly from cwd (and its
	// resolved symlink target).
	checkedDirs := map[string]bool{}
	for _, dir := range claudeProjectDirsForHome(s.home, root, cwd) {
		checkedDirs[dir] = true
		entries, err := tccPermGuard.readDir(dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir() || !isClaudeCandidateFile(ent.Name()) {
				continue
			}
			consider(filepath.Join(dir, ent.Name()), false)
		}
	}

	// Fallback scan: if slug encoding differs (e.g. non-standard path chars),
	// scan recently modified project subdirectories (pruned by dir mtime and
	// bounded by a short per-scan time budget) and require an exact cwd match
	// from inside the transcript.
	if len(cs) == 0 {
		projectsRoot := filepath.Join(root, "projects")
		dirFloor := modFloor.Add(-24 * time.Hour)
		deadline := time.Now().Add(claudeFallbackScanBudget)
		for _, d := range claudeProjectSubdirsSorted(projectsRoot, dirFloor) {
			if time.Now().After(deadline) {
				break
			}
			if checkedDirs[d.path] {
				continue
			}
			entries, err := tccPermGuard.readDir(d.path)
			if err != nil {
				continue
			}
			for i, ent := range entries {
				if i&31 == 31 && time.Now().After(deadline) {
					break
				}
				if ent.IsDir() || !isClaudeCandidateFile(ent.Name()) {
					continue
				}
				consider(filepath.Join(d.path, ent.Name()), true)
			}
		}
	}

	if len(cs) == 0 {
		return ""
	}
	sort.Slice(cs, func(i, j int) bool {
		if cs[i].promptScore != cs[j].promptScore {
			return cs[i].promptScore > cs[j].promptScore
		}
		if cs[i].exact != cs[j].exact {
			return cs[i].exact
		}
		if known {
			if !cs[i].born.Equal(cs[j].born) {
				return cs[i].born.Before(cs[j].born)
			}
			return cs[i].mod.After(cs[j].mod)
		}
		// Unknown start time: prefer the most recently written session.
		if !cs[i].mod.Equal(cs[j].mod) {
			return cs[i].mod.After(cs[j].mod)
		}
		return cs[i].born.After(cs[j].born)
	})
	paths := make([]string, len(cs))
	for i, c := range cs {
		paths[i] = c.path
	}
	return claimBestCandidate(pane, isClaudeTranscriptPath, paths, snap)
}
