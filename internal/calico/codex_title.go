package calico

import (
	"context"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A Codex terminal Calico starts on the shared daemon (freshNativeLaunch) ends
// its title with its thread ID. That ID, confirmed by the daemon, pairs the
// pane with its rollout; cwd and timing never do. Until then the pane has no
// rollout at all, so two terminals started together in one folder never swap,
// the one nobody has typed into yet included.

// codexThreadTitleArg has Codex title its terminal "<project> | <thread id>".
const codexThreadTitleArg = `tui.terminal_title=["spinner","project","thread-id"]`

// "work | 01a28406-0c93-7641-aca9-b53a3...": the last " | " item, or the whole
// title, is a whole thread ID or one Codex clipped (at least 29 characters,
// then an ellipsis). A UUID elsewhere in a title says nothing.
var codexTitleIDRe = regexp.MustCompile(`(?:^|\s\|\s)([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-(?:[0-9a-f]{12}|[0-9a-f]{5,11}(?:\.\.\.|…)))$`)

// codexTitleThread splits a Codex terminal title into its text and the thread
// ID prefix it ends with ("" when none).
func codexTitleThread(title string) (text, prefix string) {
	t := strings.TrimSpace(title)
	m := codexTitleIDRe.FindStringSubmatchIndex(t)
	if m == nil {
		return title, ""
	}
	return strings.TrimRight(t[:m[2]], " |"), strings.TrimRight(t[m[2]:m[3]], ".…")
}

type codexTitlePane struct {
	cwd      string
	daemon   bool   // started on the shared daemon by this Hub (watchCodexTitle)
	prefix   string // the thread as the title shows it
	gen      uint64 // new for every thread, so an answer about an older one is dropped
	id, path string // the thread and its rollout (maybe not written yet), once confirmed
	fails    int
	retry    time.Time
}

// watchCodexTitle marks a pane about to start Codex with codexThreadTitleArg.
func (s *Server) watchCodexTitle(pane, cwd string) {
	if local, machine := split(pane); machine == "" {
		s.codexTitleMu.Lock()
		s.newCodexTitleLocked(local, cwd).daemon = true
		s.codexTitleMu.Unlock()
	}
}

func (s *Server) newCodexTitleLocked(local, cwd string) *codexTitlePane {
	if s.codexTitles == nil {
		s.codexTitles = map[string]*codexTitlePane{}
	}
	s.codexTitleGen++
	p := &codexTitlePane{cwd: cwd, gen: s.codexTitleGen}
	s.codexTitles[local] = p
	return p
}

// forgetCodexTitle drops a local pane's thread; another machine's pane of the
// same id is not this one.
func (s *Server) forgetCodexTitle(pane string) {
	if local, machine := split(pane); machine == "" {
		s.codexTitleMu.Lock()
		delete(s.codexTitles, local)
		s.codexTitleMu.Unlock()
	}
}

// pruneCodexTitles forgets the panes pruneRuns no longer counts as born: gone
// for a while, so one just made and not listed yet stays.
func (s *Server) pruneCodexTitles() {
	s.codexTitleMu.Lock()
	maps.DeleteFunc(s.codexTitles, func(pane string, _ *codexTitlePane) bool { return !s.herdr.Born(pane) })
	s.codexTitleMu.Unlock()
}

// codexTitleFor is what pane's title told of its thread; ok is false for a
// pane whose rollout is found the usual way.
func (s *Server) codexTitleFor(pane string) (p codexTitlePane, ok bool) {
	local, machine := split(pane)
	if s == nil || s.herdr == nil || machine != "" {
		return p, false
	}
	s.codexTitleMu.Lock()
	if r := s.codexTitles[local]; r != nil {
		p, ok = *r, true
	}
	s.codexTitleMu.Unlock()
	// A pane id herdr gave to a terminal Calico didn't start is not one of these.
	return p, ok && s.herdr.Born(local)
}

// codexTitlePending: pane, with no rollout found for it a moment ago, may have
// one: its title names a thread the daemon hasn't confirmed yet, as after a
// Calico restart, or has since.
func (s *Server) codexTitlePending(pane string) bool {
	p, ok := s.codexTitleFor(pane)
	return ok && p.prefix != "" && (p.id == "" || tccPermGuard.isFile(p.path))
}

// codexTitleTranscript is the rollout of a pane watchCodexTitle marked: its
// confirmed thread's once written, else "" (never a guess). ok is false for
// other panes.
func (s *Server) codexTitleTranscript(pane string) (path string, ok bool) {
	p, ok := s.codexTitleFor(pane)
	if ok && p.path != "" && tccPermGuard.isFile(p.path) {
		return p.path, true
	}
	return "", ok
}

// codexTitleLeft reports whether pane's Codex has moved on from tr's thread
// (/new): its messages must go even though the new thread has none yet.
func (s *Server) codexTitleLeft(pane string, tr *transcript) bool {
	p, ok := s.codexTitleFor(pane)
	return ok && tr != nil && p.path != tr.path
}

// codexTitleOff reports whether pane's Codex is off native: its title names
// another thread, the one confirmed for it or, from a /new till that one's
// whole ID is confirmed, the prefix it shows. In that gap the pane runs no
// session a binding can name yet, and a list that still says native is
// behind. False for panes whose title tells nothing.
func (s *Server) codexTitleOff(pane, native string) bool {
	p, ok := s.codexTitleFor(pane)
	switch {
	case !ok || native == "":
		return false
	case p.id != "":
		return p.id != native
	}
	return p.prefix != "" && !strings.HasPrefix(native, p.prefix)
}

// noteCodexTitle takes a Codex pane's terminal title from agent.get or
// agent.list. A thread it names that the daemon hasn't confirmed yet is looked
// up in the background, so this never waits. It returns the thread the pane is
// on ("" for other panes) to key caches by.
func (s *Server) noteCodexTitle(pane, cwd, title string) string {
	local, machine := split(pane)
	if s == nil || s.herdr == nil || machine != "" || local == "" || !s.herdr.Born(local) {
		return ""
	}
	_, prefix := codexTitleThread(title)
	s.codexTitleMu.Lock()
	p := s.codexTitles[local]
	if p == nil && prefix != "" {
		// Calico restarted: a terminal it started still names its thread and
		// waits for it like a new one, never a guess.
		p = s.newCodexTitleLocked(local, cwd)
	}
	if p == nil {
		s.codexTitleMu.Unlock()
		return ""
	}
	known, moved := firstNonEmpty(p.id, p.prefix), false
	if prefix != "" && (known == "" || !strings.HasPrefix(known, prefix) && !strings.HasPrefix(prefix, known)) {
		s.codexTitleGen++
		*p = codexTitlePane{cwd: firstNonEmpty(p.cwd, cwd), daemon: p.daemon, prefix: prefix, gen: s.codexTitleGen}
		if moved = known != ""; moved {
			// /new: the thread it left is no longer this pane's, nor anyone's to guess.
			claimed.Lock()
			for path, owner := range claimed.m {
				if owner == local {
					claimed.m[path] = ""
				}
			}
			claimed.Unlock()
		}
	}
	if p.cwd == "" {
		p.cwd = cwd
	}
	if p.id == "" && p.prefix != "" && !s.codexTitleBusy && !time.Now().Before(p.retry) {
		s.codexTitleBusy = true
		go s.lookupCodexTitles()
	}
	out := p.prefix
	s.codexTitleMu.Unlock()
	if moved {
		// Nor is it the thread a `codex resume` launch bound the pane to.
		if b := s.boundSessionFor("codex", local); b != "" && !strings.HasPrefix(b, prefix) {
			s.forgetPaneSession(local)
		}
		forgetTitlePane(local)
	}
	return out
}

// lookupCodexTitles confirms the threads waiting panes' titles name, all in one
// daemon connection. A pane left unconfirmed (no daemon, no or several matches,
// a failed read) waits longer each time, up to a minute, before the next try.
func (s *Server) lookupCodexTitles() {
	type ask struct {
		pane, prefix, cwd string
		gen               uint64
	}
	for {
		var asks []ask
		var prefixes []string
		now := time.Now()
		s.codexTitleMu.Lock()
		for pane, p := range s.codexTitles {
			if p.id == "" && p.prefix != "" && !now.Before(p.retry) {
				asks = append(asks, ask{pane, p.prefix, p.cwd, p.gen})
				prefixes = append(prefixes, p.prefix)
			}
		}
		if len(asks) == 0 {
			s.codexTitleBusy = false
			s.codexTitleMu.Unlock()
			return
		}
		s.codexTitleMu.Unlock()

		threads := s.codexThreadsByPrefix(prefixes)
		for _, a := range asks {
			t := threads[a.prefix]
			path := s.codexThreadPath(a.pane, a.prefix, a.cwd, t) // "" for none
			s.codexTitleMu.Lock()
			p := s.codexTitles[a.pane]
			switch {
			case p == nil || p.gen != a.gen:
				// The pane was reused or moved to another thread meanwhile.
			case path != "" && !s.codexThreadHeldLocked(a.pane, t.ID):
				claimTranscript(path, a.pane) // beats a guess; explicit owners were excluded
				p.id, p.path = t.ID, path
			default:
				p.fails++
				p.retry = time.Now().Add(time.Second << min(p.fails, 6))
			}
			s.codexTitleMu.Unlock()
		}
	}
}

// codexThreadHeldLocked: another titled pane already has thread id.
func (s *Server) codexThreadHeldLocked(pane, id string) bool {
	for other, p := range s.codexTitles {
		if other != pane && p.id == id {
			return true
		}
	}
	return false
}

type codexThreadInfo struct {
	ID   string `json:"id"`
	Cwd  string `json:"cwd"`
	Path string `json:"path"`
}

// codexThreadsByPrefix lists the daemon's threads once and reads the one each
// prefix alone names. A prefix naming none or several, or whose read fails, is
// left out, as are all when the daemon can't be reached.
func (s *Server) codexThreadsByPrefix(prefixes []string) map[string]codexThreadInfo {
	out := map[string]codexThreadInfo{}
	sock := s.codexDaemonSock()
	if sock == "" {
		return out
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := dialCodex(ctx, sock)
	if err != nil {
		return out
	}
	defer c.close()
	ids, err := c.loaded() // fresh: codexLoaded's cache may predate a new thread
	if err != nil {
		return out
	}
	for _, prefix := range prefixes {
		var match []string
		for id := range ids {
			if strings.HasPrefix(id, prefix) {
				match = append(match, id)
			}
		}
		var read struct {
			Thread codexThreadInfo `json:"thread"`
		}
		if len(match) == 1 && c.call("thread/read", map[string]any{"threadId": match[0], "includeTurns": false}, &read) == nil && read.Thread.ID == match[0] {
			out[prefix] = read.Thread
		}
	}
	return out
}

// codexThreadPath is where thread t, named by pane's title, keeps its rollout,
// or "" when t can't be that pane's: an ID the title doesn't start, a path
// that isn't this Codex home's rollout of it, another folder, one another pane
// or worker holds by ID, or a thread made before the pane it wasn't launched
// to resume.
func (s *Server) codexThreadPath(pane, prefix, cwd string, t codexThreadInfo) string {
	if len(t.ID) != 36 || !uuidRe.MatchString(t.ID) || !strings.HasPrefix(t.ID, prefix) || !filepath.IsAbs(t.Path) {
		return ""
	}
	root := filepath.Join(s.codexHome(), "sessions")
	rel, err := filepath.Rel(root, filepath.Clean(t.Path))
	if err != nil || strings.HasPrefix(rel, "..") {
		if real, e := filepath.EvalSymlinks(root); e == nil {
			rel, err = filepath.Rel(real, filepath.Clean(t.Path))
		}
	}
	if err != nil || strings.HasPrefix(rel, "..") {
		return ""
	}
	path := filepath.Join(root, rel) // as the rollout walk spells it, so claims compare
	if base := filepath.Base(path); !strings.HasPrefix(base, "rollout-") || !strings.HasSuffix(base, "-"+t.ID+".jsonl") {
		return ""
	}
	if cwd != "" && t.Cwd != "" && !sameDir(cwd, t.Cwd) {
		return ""
	}
	if !s.codexThreadBeforePane(pane, t.ID) {
		if s.collectExcludedSessions("codex", pane)[t.ID] {
			return ""
		}
	} else if s.excludedSessionsBut("codex", pane, t.ID)[t.ID] || !s.codexPaneResumes(pane, t.ID) {
		// Reopened from history, its row there goes once the pane lists it (observeEndings).
		return ""
	}
	return path
}

// codexPaneResumes: pane was launched as `codex resume <id>`, as its binding
// tells or, once a Hub restart lost that, its live argv (asked only here, in
// the background lookup).
func (s *Server) codexPaneResumes(pane, id string) bool {
	if b := s.boundSessionFor("codex", pane); b != "" {
		return b == id
	}
	return s.launchedSession("codex", pane) == id
}

// codexThreadBeforePane: thread id was made before pane started, so it is no
// thread the pane's own launch made.
func (s *Server) codexThreadBeforePane(pane, id string) bool {
	since, known := s.startedAt(pane)
	if !known {
		since = s.herdr.BornAt(pane)
	}
	born, ok := uuidV7Time(id)
	return ok && born.Before(since)
}

// codexTitleHolds: a local terminal Calico started is on thread id, as its
// title tells: the thread confirmed for it, or until then the prefix the title
// shows, of a thread no older than the pane or the one its `codex resume`
// launch bound it to. That pane lists the thread; the
// App's index (desktop.go) has it as soon as Codex records it, before the
// pane's rollout is there to pair it the usual way, and must not list it twice.
func (s *Server) codexTitleHolds(id string) bool {
	if s == nil || s.herdr == nil || id == "" {
		return false
	}
	var confirmed, named []string
	s.codexTitleMu.Lock()
	for pane, p := range s.codexTitles {
		switch {
		case p.id == id:
			confirmed = append(confirmed, pane)
		case p.id == "" && p.prefix != "" && strings.HasPrefix(id, p.prefix):
			named = append(named, pane)
		}
	}
	s.codexTitleMu.Unlock()
	return slices.ContainsFunc(confirmed, s.herdr.Born) ||
		slices.ContainsFunc(named, func(pane string) bool {
			return s.herdr.Born(pane) && (!s.codexThreadBeforePane(pane, id) || s.boundSessionFor("codex", pane) == id)
		})
}

// uuidV7Time is when a UUIDv7, as Codex's thread IDs are, was made.
func uuidV7Time(id string) (time.Time, bool) {
	if len(id) != 36 || id[14] != '7' {
		return time.Time{}, false
	}
	ms, err := strconv.ParseInt(id[:8]+id[9:13], 16, 64)
	return time.UnixMilli(ms), err == nil
}
