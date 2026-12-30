package calico

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Each agent names its own session: claude puts the topic in the terminal
// title, codex keeps thread names in session_index.jsonl, antigravity keeps
// titles in conversation_summaries.db. Those beat names like "agy-1".
// The files live on the agent's machine, so every machine reads its own and
// the hub collects them from the nodes.

var genericTitles = map[string]bool{"": true, "claude": true, "claude code": true, "codex": true, "agy": true, "antigravity": true, "doubao": true, "cursor": true, "cursor-agent": true, "pi": true, "omp": true, "oh-my-pi": true, "bash": true, "zsh": true}

// isPathLikeTerminalTitle reports whether raw looks like a filesystem path or
// executable command line leaked as a terminal title (including clipped titles
// whose leading slash was already stripped by an earlier cleanTitle pass).
func isPathLikeTerminalTitle(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		return false
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return false
	}
	first := strings.TrimRight(fields[0], "…")
	if first == "" {
		return false
	}
	if len(fields) == 1 && (strings.HasPrefix(first, "/") || strings.HasPrefix(first, "~/")) {
		return true
	}
	if !strings.Contains(first, "/") {
		return false
	}
	for _, r := range first {
		if r > unicode.MaxASCII || !(unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("/._-+~:@", r)) {
			return false
		}
	}
	norm := strings.TrimLeft(first, "/")
	normLow := strings.ToLower(norm)
	if strings.HasSuffix(normLow, "/calico") || strings.HasSuffix(normLow, "/calico.exe") ||
		strings.Contains(normLow, "/.local/bin/") || strings.Contains(normLow, "/usr/local/bin/") ||
		strings.Contains(normLow, "/usr/bin/") {
		return true
	}
	slashes := strings.Count(norm, "/")
	if slashes >= 2 {
		seg0 := normLow[:strings.IndexByte(normLow, '/')]
		switch seg0 {
		case "home", "users", "usr", "opt", "var", "tmp", "mnt", "volumes", "root", "bin", "sbin", "etc", "private", "library", "applications":
			return true
		}
		if strings.HasPrefix(seg0, "data") && len(seg0) > 4 {
			allDigits := true
			for i := 4; i < len(seg0); i++ {
				if seg0[i] < '0' || seg0[i] > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				return true
			}
		}
	}
	return strings.HasPrefix(first, "/") && slashes >= 3
}

// isDirtyTerminalTitle reports whether t is a raw bridge launch command or
// filesystem/binary path terminal title that should never be shown or persisted
// as a session title.
func isDirtyTerminalTitle(t string) bool {
	raw := strings.TrimSpace(t)
	if raw == "" {
		return false
	}
	if isBridgeTerminalTitle(raw) || isPathLikeTerminalTitle(raw) {
		return true
	}
	trimmed := strings.TrimSpace(strings.TrimLeftFunc(raw, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }))
	return trimmed != "" && (isBridgeTerminalTitle(trimmed) || isPathLikeTerminalTitle(trimmed))
}

// cleanTitle drops the spinner/status glyphs claude puts in front of the topic
// and rejects bridge launch command lines or filesystem path terminal titles.
func cleanTitle(t string) string {
	if isDirtyTerminalTitle(t) {
		return ""
	}
	t = strings.TrimLeftFunc(t, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	t = strings.TrimSpace(t)
	if genericTitles[strings.ToLower(t)] {
		return ""
	}
	return clipWorkerSummaryRunes(t, maxTitleRunes)
}

var codexNames struct {
	sync.Mutex
	mod    time.Time
	m      map[string]string
	byName map[string]string
	shared map[string]bool // names more than one thread has carried
}

func (s *Server) codexThreadName(id string) string {
	s.loadCodexNames()
	codexNames.Lock()
	defer codexNames.Unlock()
	return codexNames.m[id]
}

// codexIDByName is the latest thread named name; shared says other threads
// carry it too, so the name alone doesn't tell which is a pane's.
func (s *Server) codexIDByName(name string) (id string, shared bool) {
	s.loadCodexNames()
	codexNames.Lock()
	defer codexNames.Unlock()
	return codexNames.byName[name], codexNames.shared[name]
}

func (s *Server) loadCodexNames() {
	path := filepath.Join(envOr("CODEX_HOME", filepath.Join(s.home, ".codex")), "session_index.jsonl")
	fi, err := tccPermGuard.stat(path)
	if err != nil {
		return
	}
	codexNames.Lock()
	defer codexNames.Unlock()
	if !fi.ModTime().Equal(codexNames.mod) {
		m, byName, shared := map[string]string{}, map[string]string{}, map[string]bool{}
		if f, err := tccPermGuard.open(path); err == nil {
			sc := bufio.NewScanner(f)
			sc.Buffer(make([]byte, 64<<10), 1<<20)
			for sc.Scan() {
				var e struct {
					ID   string `json:"id"`
					Name string `json:"thread_name"`
				}
				if json.Unmarshal(sc.Bytes(), &e) == nil && e.ID != "" {
					m[e.ID] = e.Name // later lines are renames
					if prev, ok := byName[e.Name]; ok && prev != e.ID {
						shared[e.Name] = true
					}
					byName[e.Name] = e.ID
				}
			}
			f.Close()
		}
		codexNames.mod, codexNames.m, codexNames.byName, codexNames.shared = fi.ModTime(), m, byName, shared
	}
}

var agyTitles struct {
	sync.Mutex
	home string
	at   time.Time
	m    map[string]string
}

func (s *Server) agyTitle(id string) string {
	agyTitles.Lock()
	defer agyTitles.Unlock()
	if agyTitles.home != s.home || time.Since(agyTitles.at) > 5*time.Second {
		agyTitles.home, agyTitles.at = s.home, time.Now()
		m := map[string]string{}
		// Read desktop app first, then CLI so CLI overrides when both exist.
		roots := []string{filepath.Join(s.home, ".gemini", "antigravity")}
		if cli := s.agyCLIHome(); cli != roots[0] {
			roots = append(roots, cli)
		}
		cutoff := time.Now().Add(-7 * 24 * time.Hour).UTC().Format("2006-01-02 15:04:05")
		for _, root := range roots {
			path := filepath.Join(root, "conversation_summaries.db")
			if !tccPermGuard.probeFile(path) {
				continue
			}
			db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(2000)")
			if err != nil {
				continue
			}
			if rows, err := db.Query(`SELECT conversation_id, title FROM conversation_summaries WHERE last_modified_time > ?`, cutoff); err == nil {
				for rows.Next() {
					var cid, t string
					if rows.Scan(&cid, &t) == nil && t != "" {
						m[cid] = t
					}
				}
				rows.Close()
			}
			db.Close()
		}
		agyTitles.m = m
	}
	return agyTitles.m[id]
}

// paneSession is what a machine knows about one of its agents' sessions.
type paneSession struct {
	Title   string        `json:"title,omitempty"`
	Session string        `json:"session,omitempty"` // id to resume it by
	Run     *[2]string    `json:"run,omitempty"`     // model, effort it was started with
	Perm    string        `json:"perm,omitempty"`    // permission mode picked for its launch
	Todo    *TodoProgress `json:"todo,omitempty"`    // latest structured todo progress while working
	Bridge  *[2]string    `json:"bridge,omitempty"`  // kind, terminal: Session is what the pane's live bridge wrote in its pane meta (server.go)
	rollout string        // a local Codex pane's rollout: how its last turn ended (server.go)
	hold    bool          // its bridge's meta could not be read: what was read of its run before stands (machineTitles)
	wrap    *wrapNote     // a local personal Claude Code's at rest: the box its last turn ended on (session_wrap.go)
}

// localSessions maps this machine's agent panes (local ids) to their sessions;
// nil when its herdr does not answer a whole agent list, which says nothing
// of them. Only a whole pane list prunes what panes gone left.
func (s *Server) localSessions(ctx context.Context) map[string]paneSession {
	agents, answered, err := s.herdr.listAgents(ctx, true, true)
	if err != nil || !answered[""] {
		return nil
	}
	out := map[string]paneSession{}
	terms := map[string]string{} // pane → its terminal, which a bridge's word is for
	var listed struct {
		Panes []Pane `json:"panes"`
	}
	if raw, whole, err := s.herdr.listWithStatus(ctx, "pane.list", true, false); err == nil && whole[""] && json.Unmarshal(raw, &listed) == nil {
		alive := map[string]bool{}
		for _, p := range listed.Panes {
			alive[p.ID] = true
			terms[p.ID] = p.TerminalID
		}
		s.herdr.pruneRuns(alive, func(m string) bool { return m == "" })
		codexHeld.Lock()
		maps.DeleteFunc(codexHeld.m, func(pane string, _ [2]string) bool { return !alive[pane] })
		codexHeld.Unlock()
	}
	// Pass 1: record live agent names and claim all explicit herdr sessions
	// before any heuristic guess runs so an unbound pane can never steal a
	// sibling pane's explicit session.
	s.recordLiveHerdrSessions(agents)
	for _, a := range agents {
		local, machine := split(a.PaneID)
		if machine != "" {
			continue
		}
		sess := ""
		if a.Session != nil {
			if id := sessionID(a.Session.Kind, a.Session.Value); !strings.ContainsAny(id, "/") {
				sess = id
			}
		}
		kind := deref(a.Agent)
		var t string
		var txPath, txFormat string
		var metaRun, bridge *[2]string
		var hold bool
		switch kind {
		case "claude":
			if sess == "" {
				if p, f := s.findTranscript("claude", "", "", local, deref(a.Cwd)); p != "" {
					txPath, txFormat = p, f
					sess = claudeSessionID(p)
				}
			}
		case "codex":
			if sess == "" {
				sess, txPath = s.codexSessionFromAgentTitle(a)
				txFormat = "codex"
			}
			if sess == "" {
				if p, f := s.findTranscript("codex", "", "", local, deref(a.Cwd)); p != "" {
					txPath, txFormat = p, f
					sess = codexSessionID(p)
				}
			}
			t = s.codexThreadName(sess)
		case "agy":
			if sess == "" {
				// Antigravity doesn't tell herdr its conversation; pair it like the chat view does.
				if p, f := s.findTranscript("agy", "", "", local, deref(a.Cwd)); p != "" {
					txPath, txFormat = p, f
					sess = filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(p))))
				}
			}
			t = s.agyTitle(sess)
		default:
			if kind != "" && kind != "claude" {
				dir := s.bridgeTranscriptDir(kind)
				if meta, ok := readACPPaneMeta(dir, local); !ok {
					hold = bridgeMetaUnread(dir, local)
				} else {
					if sess == "" {
						sess = meta.SessionID
						if meta.PID > 0 && alive(meta.PID) {
							// Its bridge, alive here, wrote it: herdr may not echo it, nor as a UUID.
							bridge = &[2]string{canonicalSessionKind(kind), terms[local]}
						}
					}
					if meta.Title != "" {
						t = meta.Title
					}
					if meta.Path != "" {
						txPath, txFormat = meta.Path, "acp"
					}
					if m, e := strings.TrimSpace(meta.Model), cleanEffortForView(meta.Effort); m != "" || e != "" {
						r := [2]string{m, e}
						metaRun = &r
					}
				}
			}
		}
		if t = cleanTitle(t); t == "" {
			t = s.terminalTopic(local, kind, a.TerminalTitle)
		}
		var todo *TodoProgress
		working := a.AgentStatus == "working" && deref(a.Name) != routerName && kind != ""
		// A Codex pane at rest is looked up by the session herdr names too.
		if txPath == "" && (working || kind == "codex" && a.Session != nil && a.Session.Value != "") {
			if a.Session != nil && a.Session.Value != "" {
				txPath, txFormat = s.findTranscript(kind, a.Session.Kind, a.Session.Value, local, deref(a.Cwd))
			} else if sess != "" {
				txPath, txFormat = s.findTranscript(kind, "id", sess, local, deref(a.Cwd))
			} else {
				txPath, txFormat = s.findTranscript(kind, "", "", local, deref(a.Cwd))
			}
		}
		if working && txPath != "" {
			todo = transcriptTodoProgress(txPath, txFormat)
		}
		var wrap *wrapNote
		if kind == "claude" && (a.AgentStatus == workerStatusIdle || a.AgentStatus == workerStatusDone) && s.herdr.Born(local) {
			if txPath == "" && sess != "" {
				txPath, _ = s.findTranscript(kind, "id", sess, "", deref(a.Cwd))
			}
			wrap = lastWrap(txPath)
		}
		var rollout string
		if kind == "codex" {
			rollout = txPath
		}
		run, _ := s.herdr.Run(local)
		if run == nil && metaRun != nil {
			run = metaRun
		}
		perm := s.herdr.Perm(local)
		if hold {
			bridge = &[2]string{canonicalSessionKind(kind), terms[local]} // the run whose meta was read before
		}
		if t != "" || sess != "" || run != nil || perm != "" || todo != nil || hold {
			out[local] = paneSession{Title: t, Session: sess, Run: run, Perm: perm, Todo: todo, Bridge: bridge, rollout: rollout, hold: hold, wrap: wrap}
		}
	}
	return out
}

// bridgeMetaUnread: pane's bridge meta is there but not read in full (being
// written, unreadable), unlike one not written yet or naming no session yet.
func bridgeMetaUnread(dir, pane string) bool {
	if dir == "" || pane == "" {
		return false
	}
	b, err := os.ReadFile(acpPaneMetaPath(dir, pane))
	if err != nil {
		return !os.IsNotExist(err)
	}
	return !json.Valid(b)
}

// heldOver is what a load that could not read some bridges' meta keeps:
// each such pane's entry before, still held, while it runs the same (its
// terminal's bridge, or the session herdr tells); held reports any. A held
// entry is shown, never bound (server.go, getTitles).
func heldOver(got, before map[string]paneSession) (held bool) {
	for k, ps := range got {
		if !ps.hold {
			continue
		}
		held = true
		old, ok := before[k]
		if ok && (old.Bridge != nil && *old.Bridge == *ps.Bridge || ps.Session != "" && old.Session == ps.Session) {
			old.hold = true
			got[k] = old
			continue
		}
		ps.hold, ps.Bridge = false, nil
		got[k] = ps
	}
	return held
}

// terminalTopic is what a local pane's terminal title says of its topic. A
// Codex terminal Calico started says none: the shell's launch command first,
// then, titled by its thread (codex_title.go), its project and thread ID. It
// goes by the name Codex gives its thread, untitled until then.
func (s *Server) terminalTopic(local, kind, title string) string {
	if _, byID := s.codexTitleFor(local); byID {
		return ""
	}
	if kind == "codex" {
		if s.herdr != nil && s.herdr.Born(local) {
			return ""
		}
		title = codexTitlePart(title) // codex titles its terminal "<thread name> | <user>"
	}
	return cleanTitle(title)
}

func (s *Server) codexSessionFromAgentTitle(a Agent) (session, transcript string) {
	if _, byID := s.codexTitleFor(a.PaneID); byID {
		return "", "" // its title names the project, not the thread
	}
	title := codexTitlePart(a.TerminalTitle)
	if cleanTitle(title) == "" {
		return "", ""
	}
	id, shared := s.codexIDByName(title)
	if shared {
		// Same-named threads (terminals given one first prompt) are told apart
		// by the one this pane's standalone Codex holds open, which beats any
		// guess; a --remote one holds none and keeps the title pairing.
		if held := s.codexHeldThread(a.PaneID, title); held != "" {
			if b := s.boundSessionFor("codex", a.PaneID); (b != "" && b != held) || s.collectExcludedSessions("codex", a.PaneID)[held] {
				return "", ""
			}
			if p, _ := s.findTranscriptByExplicitID("codex", held); p != "" {
				claimTranscript(p, a.PaneID)
				return held, p
			}
			return "", ""
		}
	}
	if p, ok := s.canBindCodexTitleSession(a.PaneID, deref(a.Cwd), id); ok {
		claimTranscript(p, a.PaneID)
		return id, p
	}
	return "", ""
}

// codexHeld remembers, per local pane, the thread its foreground processes
// were found holding for a title, so lsof runs once per process and title.
var codexHeld = struct {
	sync.Mutex
	m map[string][2]string // pane -> {pids + title, thread}
}{m: map[string][2]string{}}

// codexHeldThread is the one thread named name whose rollout or writer lock
// (thread-writer-locks/<id>.lock) pane's foreground processes hold open, or "".
func (s *Server) codexHeldThread(pane, name string) string {
	local, machine := split(pane)
	if s.herdr == nil || machine != "" || local == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	info, err := s.herdr.ProcessInfo(ctx, local)
	if err != nil || len(info.ForegroundProcesses) == 0 {
		return ""
	}
	pids := make([]string, len(info.ForegroundProcesses))
	for i, p := range info.ForegroundProcesses {
		pids[i] = strconv.Itoa(p.PID)
	}
	key := strings.Join(pids, ",") + "\n" + name
	codexHeld.Lock()
	e, ok := codexHeld.m[local]
	codexHeld.Unlock()
	if ok && e[0] == key {
		return e[1]
	}
	ids := map[string]bool{}
	for _, f := range openFiles(ctx, pids) {
		id := ""
		if base := filepath.Base(f); filepath.Base(filepath.Dir(f)) == "thread-writer-locks" {
			id = strings.TrimSuffix(base, ".lock")
		} else if isCodexRolloutPath(f) && strings.HasSuffix(base, ".jsonl") {
			id = sessionID("path", f)
		}
		if id != "" && s.codexThreadName(id) == name {
			ids[id] = true
		}
	}
	held := ""
	if len(ids) == 1 {
		for id := range ids {
			held = id
		}
	}
	codexHeld.Lock()
	codexHeld.m[local] = [2]string{key, held}
	codexHeld.Unlock()
	return held
}

// codexSessionUnsure: a local Codex pane's session is a thread whose name others
// share, and neither herdr, a binding, the title's id nor the pane's own process
// (codexHeldThread) confirms it. It is shown, but the pane is not closed for it.
func (s *Server) codexSessionUnsure(pane, session string) bool {
	local, machine := split(pane)
	if machine != "" || session == "" {
		return false
	}
	s.startMu.Lock()
	explicit := s.liveHerdrSess[local].Session == session
	s.startMu.Unlock()
	if explicit || s.boundSessionFor("codex", local) == session {
		return false
	}
	if p, byID := s.codexTitleFor(local); byID && p.id == session {
		return false
	}
	name := s.codexThreadName(session)
	if _, shared := s.codexIDByName(name); name == "" || !shared {
		return false
	}
	return s.codexHeldThread(local, name) != session
}

// openFiles lists the paths pids have open.
func openFiles(ctx context.Context, pids []string) []string {
	var out []string
	if runtime.GOOS == "linux" {
		for _, pid := range pids {
			fds, _ := os.ReadDir(filepath.Join("/proc", pid, "fd"))
			for _, fd := range fds {
				if p, err := os.Readlink(filepath.Join("/proc", pid, "fd", fd.Name())); err == nil {
					out = append(out, p)
				}
			}
		}
		return out
	}
	// lsof exits non-zero when any pid is gone; the rest still print.
	raw, _ := exec.CommandContext(ctx, "lsof", "-nP", "-Fn", "-p", strings.Join(pids, ",")).Output()
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(l, "n/") {
			out = append(out, l[1:])
		}
	}
	return out
}

func (s *Server) getTitles(w http.ResponseWriter, r *http.Request) {
	m := s.titlesFor("", r.Context())
	held := false
	for _, ps := range m {
		held = held || ps.hold
	}
	if held {
		m = maps.Clone(m) // the cache's own keeps its bridge for the next load
		for k, ps := range m {
			if ps.hold {
				ps.Bridge = nil // read before: its hub binds no run by it
				m[k] = ps
			}
		}
	}
	writeJSON(w, 200, map[string]any{"sessions": m})
}

// titlesFor returns the cached titles of one machine ("" = this one) and
// refreshes them in the background, so building the state never waits.
// A load that fails keeps what the one before read (the native sample's
// state, titleSampleStates); one under way when a pane is forgotten keeps
// nothing of it.
type titleCache struct {
	at      time.Time
	m       map[string]paneSession
	loading bool
	ok      bool            // the last load answered
	held    bool            // and kept some panes' entries over meta it could not read (heldOver)
	dropped map[string]bool // panes forgotten while a load runs, which it read before
}

var titles = struct {
	sync.Mutex
	by map[string]*titleCache
}{by: map[string]*titleCache{}}

func forgetTitlePane(pane string) {
	if pane == "" {
		return
	}
	local, machine := split(pane)
	titles.Lock()
	defer titles.Unlock()
	c := titles.by[machine]
	if c != nil && c.loading {
		if c.dropped == nil {
			c.dropped = map[string]bool{}
		}
		c.dropped[local] = true
	}
	if c == nil || c.m == nil {
		return
	}
	if _, ok := c.m[local]; !ok {
		return
	}
	// Copy-on-write so concurrent readers of the previously returned map never race.
	cp := make(map[string]paneSession, len(c.m)-1)
	for k, v := range c.m {
		if k != local {
			cp[k] = v
		}
	}
	c.m = cp
}

func (s *Server) titlesFor(machine string, _ context.Context) map[string]paneSession {
	return s.machineTitles(machine, true)
}

// cachedTitles is what machine's titles last read, with no load: for a node
// that is away.
func cachedTitles(machine string) map[string]paneSession {
	titles.Lock()
	defer titles.Unlock()
	if c := titles.by[machine]; c != nil {
		return c.m
	}
	return nil
}

// titleSampleStates is machine's native sample and, on this one, its
// bridges' (session_samples.go).
func titleSampleStates(machine string) (native, bridge string) {
	titles.Lock()
	defer titles.Unlock()
	switch c := titles.by[machine]; {
	case c == nil || c.m == nil:
		return sampleNone, sampleNone
	case !c.ok:
		return sampleKept, sampleKept
	case c.held:
		return sampleFresh, sampleKept
	}
	return sampleFresh, sampleFresh
}

// forgetMachineTitles drops the titles of a machine taken off the Hub.
func forgetMachineTitles(machine string) {
	if machine == "" {
		return
	}
	titles.Lock()
	delete(titles.by, machine)
	titles.Unlock()
}

const defaultRemoteTitleWait = 400 * time.Millisecond

func (s *Server) effectiveRemoteTitleWait() time.Duration {
	if s != nil && s.remoteTitleWait > 0 {
		return s.remoteTitleWait
	}
	return defaultRemoteTitleWait
}

func (s *Server) machineTitles(machine string, waitForFirst bool) map[string]paneSession {
	if machine != "" && s.herdr != nil && s.herdr.isRemoteSlow(machine, time.Now()) {
		titles.Lock()
		c := titles.by[machine]
		var m map[string]paneSession
		if c != nil {
			m = c.m
		}
		titles.Unlock()
		return m
	}
	titles.Lock()
	c := titles.by[machine]
	if c == nil {
		c = &titleCache{}
		titles.by[machine] = c
	}
	stale := time.Since(c.at) > 4*time.Second && !c.loading
	if stale {
		c.loading = true
	}
	m, first := c.m, c.at.IsZero()
	titles.Unlock()
	if !stale {
		return m
	}
	load := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var got map[string]paneSession
		if machine == "" {
			got = s.localSessions(ctx)
		} else if client, err := s.herdr.Client(machine); err == nil {
			req, _ := http.NewRequestWithContext(ctx, "GET", "http://node/api/titles", nil)
			if resp, err := client.Do(req); err == nil {
				var body struct {
					Sessions map[string]paneSession `json:"sessions"`
				}
				// Only a 200 with its sessions is its whole list; a node's
				// herdr failing answers null.
				if resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&body) == nil && body.Sessions != nil {
					for k, ps := range body.Sessions {
						if isDirtyTerminalTitle(ps.Title) {
							ps.Title = ""
							body.Sessions[k] = ps
						}
					}
					got = body.Sessions
				}
				resp.Body.Close()
			}
		}
		titles.Lock()
		c.loading, c.at, c.ok = false, time.Now(), got != nil
		if got != nil {
			for k := range c.dropped {
				delete(got, k)
			}
			c.held = heldOver(got, c.m)
			c.m = got
		}
		c.dropped = nil
		titles.Unlock()
	}
	if m == nil && first && waitForFirst {
		if machine == "" {
			load() // first local load: fast and worth the wait; one that failed is not waited on again
			titles.Lock()
			m = c.m
			titles.Unlock()
			return m
		}
		// Remote first load: wait only up to a short budget so a half-open or
		// sleeping node can never stall /api/state for 6 seconds.
		done := make(chan struct{})
		go func() {
			defer close(done)
			load()
		}()
		timer := time.NewTimer(s.effectiveRemoteTitleWait())
		defer timer.Stop()
		select {
		case <-done:
			titles.Lock()
			m = c.m
			titles.Unlock()
		case <-timer.C:
		}
		return m
	}
	// Refresh the shared cache independently of the requesting tick or HTTP call.
	go load()
	return m
}

// freeName picks an unused handle like "claude-2" for an agent the human
// didn't name; the UI shows the session's title instead.
func (s *Server) freeName(ctx context.Context, kind string) string {
	base := kind
	if base == "antigravity" {
		base = "agy"
	} else if base == "cursor-agent" {
		base = "cursor"
	} else if base == "oh-my-pi" {
		base = "omp"
	}
	taken := map[string]bool{}
	if agents, err := s.herdr.Agents(ctx); err == nil {
		for _, a := range agents {
			taken[deref(a.Name)] = true
		}
	}
	for i := 1; ; i++ {
		if n := base + "-" + strconv.Itoa(i); !taken[n] {
			return n
		}
	}
}
