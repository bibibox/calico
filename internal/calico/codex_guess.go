package calico

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Codex does not need a global ~/.codex/hooks.json integration for Calico to
// drive it; without the hook, herdr leaves agent_session empty. Like guessAgy,
// guessCodex pairs a pane with its rollout-*.jsonl under $CODEX_HOME/sessions
// using cwd + creation time and claims each rollout exclusively per pane so
// multiple panes in the same directory never cross-talk.

func sameDir(a, b string) bool {
	return sameDirForHome("", a, b)
}

func sameDirForHome(home, a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	a = strings.TrimSuffix(filepath.Clean(a), "/")
	b = strings.TrimSuffix(filepath.Clean(b), "/")
	if a == b {
		return true
	}
	if shouldSkipMacOSBackgroundPath(home, a) || shouldSkipMacOSBackgroundPath(home, b) {
		return false
	}
	ra, err1 := tccPermGuard.evalSymlinks(a)
	rb, err2 := tccPermGuard.evalSymlinks(b)
	if err1 == nil && err2 == nil {
		return strings.TrimSuffix(filepath.Clean(ra), "/") == strings.TrimSuffix(filepath.Clean(rb), "/")
	}
	return false
}

type codexMetaInfo struct {
	id          string
	cwd         string
	born        time.Time
	subagent    bool
	codexApp    bool // started by the Codex App: never a pane's by cwd
	workerName  string
	isRouter    bool
	firstPrompt string
	hasPrompt   bool
}

func isCodexSubagentSource(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return strings.EqualFold(strings.TrimSpace(s), "subagent")
	}
	var obj map[string]any
	if json.Unmarshal(trimmed, &obj) == nil {
		if _, ok := obj["subagent"]; ok {
			return true
		}
		if t, ok := obj["type"].(string); ok && strings.EqualFold(strings.TrimSpace(t), "subagent") {
			return true
		}
	}
	return false
}

// isCodexAppSource reports whether a rollout's session_meta names the Codex
// App as its starter. Codex's app-server stamps the terminal UI's threads
// "vscode" as well, so the originator decides, read the way desktop
// discovery reads it (codexClient).
func isCodexAppSource(source json.RawMessage, originator string) bool {
	var s string
	return json.Unmarshal(source, &s) == nil && s == "vscode" && isCodexApp(codexClient(originator, ""))
}

func extractCodexUserText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		s = strings.TrimSpace(s)
		if s == "" || noise(s) {
			return ""
		}
		return s
	}
	var blocks []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		var parts []string
		for _, b := range blocks {
			t := strings.TrimSpace(b.Text)
			if t != "" && !noise(t) {
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, "\n\n")
	}
	return ""
}

// codexRolloutMetaFull inspects the leading lines of a Codex rollout JSONL to
// recover its session id, cwd, immutable creation timestamp, subagent flag,
// first non-noise user prompt, and optional Calico worker/router identity.
func codexRolloutMetaFull(path string, fi os.FileInfo) codexMetaInfo {
	var info codexMetaInfo
	if f, err := tccPermGuard.open(path); err == nil {
		defer f.Close()
		r := bufio.NewReaderSize(f, 64<<10)
		const (
			maxLines    = 48
			maxLineSize = 512 << 10
			maxTotal    = 1 << 20
		)
		var total int
		for i := 0; i < maxLines && total < maxTotal; i++ {
			line, err := r.ReadBytes('\n')
			if len(line) == 0 && err != nil {
				break
			}
			total += len(line)
			if len(line) <= maxLineSize {
				var e struct {
					Type      string `json:"type"`
					Timestamp string `json:"timestamp"`
					Payload   struct {
						ID           string          `json:"id"`
						Cwd          string          `json:"cwd"`
						Timestamp    string          `json:"timestamp"`
						Source       json.RawMessage `json:"source"`
						Originator   string          `json:"originator"`
						ForkedFromID string          `json:"forked_from_id"`
						Type         string          `json:"type"`
						Role         string          `json:"role"`
						Content      json.RawMessage `json:"content"`
						Message      string          `json:"message"`
					} `json:"payload"`
				}
				if json.Unmarshal(line, &e) == nil {
					if i == 0 || e.Type == "session_meta" {
						if info.id == "" && e.Payload.ID != "" {
							info.id = e.Payload.ID
						}
						info.codexApp = info.codexApp || isCodexAppSource(e.Payload.Source, e.Payload.Originator)
						if info.cwd == "" && e.Payload.Cwd != "" {
							info.cwd = e.Payload.Cwd
						}
						if info.born.IsZero() {
							for _, ts := range []string{e.Payload.Timestamp, e.Timestamp} {
								if t, ok := parseRFC3339Any(ts); ok {
									info.born = t
									break
								}
							}
						}
						// Claude Code's Codex steps count as its subagents: no pane's by cwd or title.
						if e.Payload.ForkedFromID != "" || isCodexSubagentSource(e.Payload.Source) || e.Payload.Originator == claudeCodeOriginator {
							info.subagent = true
							break
						}
					}
					if !info.hasPrompt {
						var prompt string
						switch {
						case e.Type == "response_item" && e.Payload.Type == "message" && e.Payload.Role == "user":
							prompt = extractCodexUserText(e.Payload.Content)
						case e.Type == "event_msg" && e.Payload.Type == "user_message":
							t := strings.TrimSpace(e.Payload.Message)
							if t != "" && !noise(t) {
								prompt = t
							}
						}
						if prompt != "" {
							info.firstPrompt = prompt
							info.hasPrompt = true
							if match := agyWorkerLineRe.FindStringSubmatch(prompt); match != nil {
								info.workerName = match[1]
							} else if match := agyWorkerBriefRe.FindStringSubmatch(prompt); match != nil {
								info.workerName = match[1]
							}
							if strings.Contains(prompt, "[calico] Session start.") {
								info.isRouter = true
							}
							if info.id != "" && info.cwd != "" && !info.born.IsZero() {
								break
							}
						}
					}
				}
			}
			if err == io.EOF || err != nil {
				break
			}
		}
	}
	if info.id == "" {
		info.id = sessionID("path", path)
	}
	if info.born.IsZero() && fi != nil {
		if bt := birthTime(fi); !bt.IsZero() {
			info.born = bt
		} else {
			info.born = fi.ModTime()
		}
	}
	return info
}

// codexRolloutMeta reads a rollout's session id, cwd, and creation timestamp
// from its session_meta header line, falling back to birthTime / ModTime.
func codexRolloutMeta(path string, fi os.FileInfo) (id, cwd string, born time.Time) {
	info := codexRolloutMetaFull(path, fi)
	return info.id, info.cwd, info.born
}

// codexSessionID returns the resume id for a Codex rollout path.
func codexSessionID(path string) string {
	if id := sessionID("path", path); id != "" {
		return id
	}
	id, _, _ := codexMeta(path)
	return id
}

// codexTitlePart strips the " | <user>" suffix Codex appends to terminal titles,
// and the thread ID a terminal Calico started ends with (codexThreadTitleArg).
func codexTitlePart(tt string) string {
	tt, _ = codexTitleThread(tt)
	if i := strings.LastIndex(tt, " | "); i > 0 {
		tt = tt[:i]
	}
	return strings.TrimSpace(tt)
}

// claimTranscript explicitly binds a known transcript path (e.g. from
// `codex resume <id>` or an explicit agent_session) to pane.
func claimTranscript(path, pane string) {
	pane, _ = split(pane)
	if path == "" || pane == "" {
		return
	}
	claimed.Lock()
	defer claimed.Unlock()
	for p, owner := range claimed.m {
		if owner == pane && p != path {
			claimed.m[p] = ""
		}
	}
	claimed.m[path] = pane
}

type sessionIDCacheKey struct {
	root string
	id   string
}

var codexRolloutIDCache = struct {
	sync.RWMutex
	m map[sessionIDCacheKey]string
}{m: map[sessionIDCacheKey]string{}}

func resetCodexRolloutCache() {
	codexRolloutIDCache.Lock()
	codexRolloutIDCache.m = map[sessionIDCacheKey]string{}
	codexRolloutIDCache.Unlock()
}

func isASCIIFixedDigits(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < n; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func sortDirEntriesByName(entries []os.DirEntry) {
	if len(entries) <= 1 {
		return
	}
	sorted := true
	for i := 1; i < len(entries); i++ {
		if entries[i-1].Name() > entries[i].Name() {
			sorted = false
			break
		}
	}
	if !sorted {
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].Name() < entries[j].Name()
		})
	}
}

// walkCodexRolloutsRecent traverses <root>/sessions/YYYY/MM/DD/rollout-*.jsonl
// in reverse lexicographical (newest-first) order using per-level ReadDir calls.
// When since is non-zero, year/month/day directories strictly earlier than
// (since - 24h) in UTC are skipped without descending into historical trees.
// Returning false from fn stops the walk immediately.
func walkCodexRolloutsRecent(root string, since time.Time, fn func(path string, entry os.DirEntry) bool) {
	walkCodexRollouts(root, since, ".jsonl", fn)
}

// walkCodexRollouts is walkCodexRolloutsRecent over the rollouts named with ext.
func walkCodexRollouts(root string, since time.Time, ext string, fn func(path string, entry os.DirEntry) bool) {
	if root == "" || fn == nil {
		return
	}
	sessionsRoot := filepath.Join(root, "sessions")
	if tccPermGuard.isDenied(sessionsRoot) {
		return
	}
	hasFloor := !since.IsZero()
	var minY, minM, minD string
	if hasFloor {
		floor := since.UTC().Add(-24 * time.Hour)
		minY = fmt.Sprintf("%04d", floor.Year())
		minM = fmt.Sprintf("%02d", int(floor.Month()))
		minD = fmt.Sprintf("%02d", floor.Day())
	}

	years, err := tccPermGuard.readDir(sessionsRoot)
	if err != nil {
		return
	}
	sortDirEntriesByName(years)
	for yi := len(years) - 1; yi >= 0; yi-- {
		ye := years[yi]
		if !ye.IsDir() && ye.Type()&fs.ModeSymlink == 0 {
			continue
		}
		yName := ye.Name()
		if hasFloor && isASCIIFixedDigits(yName, 4) && yName < minY {
			continue
		}
		yDir := filepath.Join(sessionsRoot, yName)
		if tccPermGuard.isDenied(yDir) {
			continue
		}
		months, err := tccPermGuard.readDir(yDir)
		if err != nil {
			continue
		}
		sortDirEntriesByName(months)
		for mi := len(months) - 1; mi >= 0; mi-- {
			me := months[mi]
			if !me.IsDir() && me.Type()&fs.ModeSymlink == 0 {
				continue
			}
			mName := me.Name()
			if hasFloor && yName == minY && isASCIIFixedDigits(mName, 2) && mName < minM {
				continue
			}
			mDir := filepath.Join(yDir, mName)
			if tccPermGuard.isDenied(mDir) {
				continue
			}
			days, err := tccPermGuard.readDir(mDir)
			if err != nil {
				continue
			}
			sortDirEntriesByName(days)
			for di := len(days) - 1; di >= 0; di-- {
				de := days[di]
				if !de.IsDir() && de.Type()&fs.ModeSymlink == 0 {
					continue
				}
				dName := de.Name()
				if hasFloor && yName == minY && mName == minM && isASCIIFixedDigits(dName, 2) && dName < minD {
					continue
				}
				dDir := filepath.Join(mDir, dName)
				if tccPermGuard.isDenied(dDir) {
					continue
				}
				files, err := tccPermGuard.readDir(dDir)
				if err != nil {
					continue
				}
				sortDirEntriesByName(files)
				for fi := len(files) - 1; fi >= 0; fi-- {
					fe := files[fi]
					if fe.IsDir() {
						continue
					}
					name := fe.Name()
					if !strings.HasPrefix(name, "rollout-") || !strings.HasSuffix(name, ext) {
						continue
					}
					if !fn(filepath.Join(dDir, name), fe) {
						return
					}
				}
			}
		}
	}
}

// findCodexRolloutByID resolves an explicit Codex session ID via an in-memory
// path cache (verified with isFile in O(1)) and falls back to a newest-first
// YYYY/MM/DD reverse scan that stops immediately on the first match.
func findCodexRolloutByID(root, id string) string {
	if root == "" || id == "" || strings.ContainsAny(id, "/*?[\\") {
		return ""
	}
	key := sessionIDCacheKey{root: filepath.Clean(root), id: id}
	codexRolloutIDCache.RLock()
	cached := codexRolloutIDCache.m[key]
	codexRolloutIDCache.RUnlock()
	if cached != "" {
		if tccPermGuard.isFile(cached) {
			return cached
		}
		codexRolloutIDCache.Lock()
		if codexRolloutIDCache.m[key] == cached {
			delete(codexRolloutIDCache.m, key)
		}
		codexRolloutIDCache.Unlock()
	}

	suffix := id + ".jsonl"
	minLen := len("rollout-") + len(suffix)
	var found string
	walkCodexRolloutsRecent(root, time.Time{}, func(path string, entry os.DirEntry) bool {
		name := entry.Name()
		if len(name) >= minLen && strings.HasSuffix(name, suffix) {
			found = path
			return false
		}
		return true
	})
	if found != "" {
		codexRolloutIDCache.Lock()
		if len(codexRolloutIDCache.m) >= 4096 {
			codexRolloutIDCache.m = map[sessionIDCacheKey]string{}
		}
		codexRolloutIDCache.m[key] = found
		codexRolloutIDCache.Unlock()
	}
	return found
}

func isCodexRolloutPath(p string) bool {
	return strings.HasPrefix(filepath.Base(p), "rollout-")
}

// canBindCodexTitleSession validates a Codex session ID resolved from a
// terminal title against the exclusive claimed set, strict birth-time lower
// bound, cwd, worker identity, and expected prompt before binding it to pane.
func (s *Server) canBindCodexTitleSession(pane, cwd, id string) (string, bool) {
	pane, _ = split(pane)
	if s == nil || pane == "" || id == "" {
		return "", false
	}
	bound := s.boundSessionFor("codex", pane)
	if bound != "" && bound != id {
		return "", false
	}
	excluded := s.collectExcludedSessions("codex", pane)
	if excluded[id] {
		return "", false
	}
	p, _ := s.findTranscriptByExplicitID("codex", id)
	if p == "" {
		return "", false
	}
	if isPathClaimedByOther(p, pane) {
		return "", false
	}
	fi, err := tccPermGuard.stat(p)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		return "", false
	}
	meta := codexRolloutMetaFull(p, fi)
	if meta.subagent {
		return "", false
	}
	// A pane Calico started runs its own terminal thread, so a title naming an
	// App thread is a collision; only a takeover's (unmarked) pane may follow it.
	if meta.codexApp && bound == "" && s.herdr != nil && s.herdr.Born(pane) {
		return "", false
	}
	if cwd != "" && meta.cwd != "" && !sameDirForHome(s.home, meta.cwd, cwd) {
		return "", false
	}
	if since, known := s.startedAt(pane); known && bound == "" {
		if bornBeforeStart(meta.born, since) {
			return "", false
		}
	}
	wantName := s.paneName(pane)
	if wantName != "" {
		if meta.workerName != "" && meta.workerName != wantName {
			return "", false
		}
		if meta.isRouter && wantName != routerName {
			return "", false
		}
		if wantName == routerName && meta.workerName != "" {
			return "", false
		}
	}
	if exp := s.expectedPromptFor(pane, wantName); exp != "" {
		if !meta.hasPrompt || promptMatch(exp, meta.firstPrompt) < 0 {
			return "", false
		}
	}
	return p, true
}

func (s *Server) guessCodex(root, pane, cwd string) string {
	if sess := s.boundSessionFor("codex", pane); sess != "" {
		if p := findCodexRolloutByID(root, sess); p != "" {
			claimTranscript(p, pane)
			return p
		}
		// Explicitly bound session (codex resume) not found: never guess another rollout.
		return ""
	}
	if p, ok := s.codexTitleTranscript(pane); ok {
		return p // the thread its title names, or none yet
	}
	pane, _ = split(pane)
	if pane == "" {
		return ""
	}
	since, known := s.startedAt(pane)
	if !known && s.herdr != nil {
		// After a Hub restart the persisted mark still bounds a pane Calico
		// started: older rollouts in its cwd belong to other terminals.
		since = s.herdr.BornAt(pane)
		known = !since.IsZero()
	}
	wantName := s.paneName(pane)
	expectedPrompt := s.expectedPromptFor(pane, wantName)
	excluded := s.collectExcludedSessions("codex", pane)

	snap := takeClaimedSnapshot(pane, isCodexRolloutPath)
	if existing := snap.existingOwnedFile(); existing != "" {
		return existing
	}
	if cwd == "" {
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
	walkCodexRolloutsRecent(root, modFloor, func(f string, _ os.DirEntry) bool {
		if snap.isClaimedByOther(f) {
			return true
		}
		if sid := sessionID("path", f); sid != "" && excluded[sid] {
			return true
		}
		fi, err := tccPermGuard.stat(f)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 || fi.ModTime().Before(modFloor) {
			return true
		}
		meta := codexRolloutMetaFull(f, fi)
		// Sharing the pane's cwd and starting after it proves nothing for an
		// App thread: a pane gets one by its ID (resume/takeover) or its title.
		if meta.subagent || meta.codexApp {
			return true
		}
		if meta.id != "" && excluded[meta.id] {
			return true
		}
		if !sameDirForHome(s.home, meta.cwd, cwd) {
			return true
		}
		if known {
			if bornBeforeStart(meta.born, since) {
				return true
			}
		} else if meta.born.Before(cutoff6h) {
			return true
		}
		if wantName != "" {
			if meta.workerName != "" && meta.workerName != wantName {
				return true
			}
			if meta.isRouter && wantName != routerName {
				return true
			}
			if wantName == routerName && meta.workerName != "" {
				return true
			}
		}
		pm := 0
		if expectedPrompt != "" {
			if !meta.hasPrompt {
				// Wait for the initial user prompt to land before claiming so
				// concurrent header-only rollouts in the same dir never swap.
				return true
			}
			pm = promptMatch(expectedPrompt, meta.firstPrompt)
			if pm < 0 {
				return true
			}
		}
		exact := wantName != "" && (meta.workerName == wantName || (wantName == routerName && meta.isRouter))
		cs = append(cs, cand{path: f, born: meta.born, mod: fi.ModTime(), exact: exact, promptScore: pm})
		return true
	})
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
		// Unknown start time: prefer the most recently active rollout.
		if !cs[i].mod.Equal(cs[j].mod) {
			return cs[i].mod.After(cs[j].mod)
		}
		return cs[i].born.After(cs[j].born)
	})
	paths := make([]string, len(cs))
	for i, c := range cs {
		paths[i] = c.path
	}
	return claimBestCandidate(pane, isCodexRolloutPath, paths, snap)
}
