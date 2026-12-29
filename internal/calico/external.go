package calico

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// External sessions are claude / codex / agy running in an ordinary terminal
// (iTerm, VS Code, tmux, an SSH session…) rather than inside herdr. Calico
// cannot type into those terminals, but every agent keeps its conversation on
// disk, so it can show them read-only, and take one over: stop the original
// process and resume the same conversation in a herdr pane, where it becomes
// a normal agent you can talk to from anywhere.
type External struct {
	ID      string    `json:"id"` // "<kind>-<pid>", plus "@machine" on the hub
	Kind    string    `json:"kind"`
	PID     int       `json:"pid"`
	Cwd     string    `json:"cwd"`
	App     string    `json:"app,omitempty"` // the terminal it runs in
	Started time.Time `json:"started"`
	Session string    `json:"session,omitempty"`
	Title   string    `json:"title,omitempty"`
	Updated time.Time `json:"updated,omitempty"`
	// Ended: when its last round ended, where its log dates that (a Codex
	// App thread); later writes such as settings move Updated, not this. The
	// hub's off-duty clock counts from it.
	Ended   time.Time `json:"ended,omitzero"`
	Aborted bool      `json:"aborted,omitempty"` // that last round was stopped (turn_aborted), not finished
	Machine string    `json:"machine,omitempty"`
	Status  string    `json:"status,omitempty"` // working | idle | blocked, when the agent says
	// CanSend: a message can go to it where it runs (Claude's peer inbox, the
	// Codex daemon); otherwise ReadOnly says why.
	CanSend  bool   `json:"can_send,omitempty"`
	ReadOnly string `json:"read_only,omitempty"`
	// Via: where sendExternal delivers a message, set with CanSend: "inbox"
	// (Claude's peer inbox), "daemon" (Codex's shared background service,
	// which runs the thread), "bg" (that service continues a thread nothing
	// runs), "app" (the Codex App's message bus, or the Antigravity app).
	Via string `json:"via,omitempty"`
	// Live: it runs right now (a process, or a turn the app is running). A
	// desktop app's conversation is listed while it rests too.
	Live bool `json:"live"`
	// CanTakeOver: it can be continued in a herdr pane from here.
	CanTakeOver bool `json:"can_take_over,omitempty"`
	// SentAt: when you last sent it a message from Calico.
	SentAt *time.Time `json:"sent_at,omitempty"`
	// Duty: the hub's off-duty clock for it (seen.go), on | off, and while it
	// counts down, since when (Away) and until when (OffAt). Live, Status and
	// what it can do stay as they are; a node leaves the clock to its hub.
	Duty  string     `json:"duty,omitempty"`
	Away  *time.Time `json:"away,omitempty"`
	OffAt *time.Time `json:"off_at,omitempty"`
	// SID: the hub's record of its session, and the ids that record took in
	// (session_identity_views.go); the hub's list alone gives them.
	SID        string   `json:"sid,omitempty"`
	SIDAliases []string `json:"sid_aliases,omitempty"`
	// ForkedFrom: where a side chat belongs; the hub's list alone tells.
	ForkedFrom *ForkOrigin `json:"forked_from,omitempty"`
	// Archived: put away by hand (session_archive.go); the hub's list alone tells.
	Archived bool `json:"archived,omitempty"`
	// Binding: which run of it the hub lists (externalBinding); a command on
	// it acts only while it is still that run.
	Binding string `json:"binding,omitempty"`
	// Stale: its source's last full sample, kept while that source can't be
	// read (sessionSources): shown, never acted on, bound or taken as news.
	Stale bool `json:"stale,omitempty"`
	// Actions: what can be done with it from here, on the hub's copies
	// (setExternalActions); CanSend, Via, ReadOnly and the rest are its facts.
	Actions *sessionActions `json:"actions,omitempty"`

	path, format string
	reg          *claudeReg
	desktop      bool // listed from a desktop app's index (desktop.go)
	guessed      bool // Codex matched by directory only; never proof of another writer
}

type proc struct {
	pid, ppid int
	tty       string
	age       time.Duration
	args      []string
	name      string // what the process is, by its program name
}

// externalKinds maps program names to agent kinds.
var externalKinds = map[string]string{"claude": "claude", "codex": "codex", "agy": "agy", "antigravity": "agy", "cursor-agent": "cursor"}

func listProcs() (map[int]*proc, error) {
	out, err := exec.Command("ps", "-axww", "-o", "pid=,ppid=,tty=,etime=,command=").Output()
	if err != nil {
		return nil, err
	}
	ps := map[int]*proc{}
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 5 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		ppid, _ := strconv.Atoi(f[1])
		p := &proc{pid: pid, ppid: ppid, tty: f[2], age: parseEtime(f[3]), args: f[4:]}
		p.name = progName(p.args)
		ps[pid] = p
	}
	return ps, nil
}

// progName is the program a command line runs; for "node …/codex.js" it is
// the script.
func progName(args []string) string {
	n := strings.TrimPrefix(filepath.Base(args[0]), "-")
	if (n == "node" || n == "bun") && len(args) > 1 && !strings.HasPrefix(args[1], "-") {
		n = filepath.Base(args[1])
	}
	return strings.TrimSuffix(strings.TrimSuffix(n, ".js"), ".mjs")
}

// parseEtime reads ps's [[dd-]hh:]mm:ss.
func parseEtime(s string) time.Duration {
	var d, h, m, sec int
	if i := strings.IndexByte(s, '-'); i >= 0 {
		d, _ = strconv.Atoi(s[:i])
		s = s[i+1:]
	}
	parts := strings.Split(s, ":")
	switch len(parts) {
	case 3:
		h, _ = strconv.Atoi(parts[0])
		m, _ = strconv.Atoi(parts[1])
		sec, _ = strconv.Atoi(parts[2])
	case 2:
		m, _ = strconv.Atoi(parts[0])
		sec, _ = strconv.Atoi(parts[1])
	}
	return time.Duration(((d*24+h)*60+m)*60+sec) * time.Second
}

var shells = map[string]bool{"zsh": true, "bash": true, "fish": true, "sh": true, "login": true, "sudo": true, "su": true, "nu": true, "env": true, "script": true}

// terminalApp names what an agent process runs in, from its ancestors.
func terminalApp(ps map[int]*proc, p *proc) (app string, inHerdr bool) {
	for q, n := ps[p.ppid], 0; q != nil && n < 30; q, n = ps[q.ppid], n+1 {
		name := strings.ToLower(q.name)
		if strings.HasPrefix(name, "herdr") {
			return "", true
		}
		if app == "" && !shells[name] && externalKindOf(q) == "" {
			app = q.name
			switch {
			case strings.HasPrefix(name, "sshd"):
				app = "SSH"
			case strings.HasPrefix(name, "tmux"):
				app = "tmux"
			case strings.HasPrefix(name, "code") || strings.Contains(name, "electron"):
				app = "VS Code"
			case name == "iterm2":
				app = "iTerm2"
			}
		}
		if q.ppid <= 1 {
			break
		}
	}
	return app, false
}

func cwdOf(pids []int) map[int]string {
	m := map[int]string{}
	if runtime.GOOS == "linux" {
		for _, pid := range pids {
			if c, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid)); err == nil {
				m[pid] = c
			}
		}
		return m
	}
	if len(pids) == 0 {
		return m
	}
	ids := make([]string, len(pids))
	for i, p := range pids {
		ids[i] = strconv.Itoa(p)
	}
	out, _ := exec.Command("lsof", "-nP", "-a", "-d", "cwd", "-p", strings.Join(ids, ","), "-Fpn").Output()
	pid := 0
	for _, l := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(l, "p"):
			pid, _ = strconv.Atoi(l[1:])
		case strings.HasPrefix(l, "n") && pid != 0:
			m[pid] = l[1:]
		}
	}
	return m
}

// sessionSources is each source's sample state (sampleFresh, sampleKept,
// sampleNone) by machine ("" this one) and source. A source not read here
// (switched off, or not on that machine) is not in it.
type sessionSources map[string]map[string]string

// The sources of a machine's list outside herdr.
const (
	sourceTerminal  = "terminal"   // its processes (ps)
	sourceClaudeApp = "claude-app" // the Claude app's session index
	sourceCodexApp  = "codex-app"  // the Codex App's thread index
	sourceAgyApp    = "agy-app"    // Antigravity's conversation index
	sourceAgyCLI    = "agy-cli"    // the agy CLI's conversations
	sourceCursor    = "cursor"     // Cursor's CLI chats and IDE transcripts
	sourceNode      = "node"       // the hub's request to that computer
)

// sourceKind is the one kind a source lists; the rest list every kind.
var sourceKind = map[string]string{sourceClaudeApp: "claude", sourceCodexApp: "codex", sourceAgyApp: "agy", sourceAgyCLI: "agy", sourceCursor: "cursor"}

// whole: every source of machine that lists kind (canonical) is fresh, so a
// session of it they don't list is gone. A machine x lacks is no longer
// paired: nothing will list it again.
func (x sessionSources) whole(machine, kind string) bool {
	for src, v := range x[machine] {
		if v != sampleFresh && (sourceKind[src] == "" || sourceKind[src] == kind) {
			return false
		}
	}
	return true
}

// keptSample is a source's state after a failed read, by its last one.
func keptSample(last string) string {
	if last == sampleFresh || last == sampleKept {
		return sampleKept
	}
	return sampleNone
}

// externalCache keeps discovery cheap when several viewers poll.
type externalSnapshot struct {
	at      time.Time
	list    []*External
	sources map[string]string // this machine's part of sessionSources
}

var externalCache struct {
	sync.Mutex // serializes discovery; readers can use the previous snapshot
	snapshot   atomic.Pointer[externalSnapshot]
	started    map[string]time.Time // keepStarted's, kept when the snapshot is forgotten
}

func forgetExternalSessions() {
	externalCache.Lock()
	externalCache.snapshot.Store(nil)
	externalCache.Unlock()
}

// externalSessions finds interactive agents on this machine outside herdr.
func (s *Server) externalSessions() []*External { return s.withoutPersonal(s.externalSample().list) }

// A daemon thread this Hub owns may also appear in Codex's desktop index.
// Apply this even on cached discovery results (a launch can be newer).
func (s *Server) withoutPersonal(list []*External) []*External {
	threads := s.personalCodexThreads()
	if len(threads) == 0 {
		return list
	}
	out := make([]*External, 0, len(list))
	for _, e := range list {
		if e.Kind != "codex" || threads[e.Session] == "" {
			out = append(out, e)
		}
	}
	return out
}

// externalSample is the last discovery pass, made anew once a few seconds
// old. When the process list can't be read, the terminals the pass before
// listed stand, stale.
func (s *Server) externalSample() *externalSnapshot {
	externalCache.Lock()
	defer externalCache.Unlock()
	cached := externalCache.snapshot.Load()
	if cached != nil && time.Since(cached.at) < 4*time.Second {
		return cached
	}
	terminal := sampleFresh
	ps, err := listProcs()
	now := time.Now() // what ps's elapsed times count back from
	if err != nil {
		ps, terminal = map[int]*proc{}, sampleNone
		if cached != nil {
			terminal = keptSample(cached.sources[sourceTerminal])
		}
	}
	var cands []*proc
	listed := map[string]bool{}
	for id := range s.activeBridgeCursorSessions() {
		listed[id] = true
	}
	// A conversation running in one of Calico's panes is listed as that pane,
	// not again as the app's (e.g. a Codex pane joined to the shared daemon).
	for _, p := range s.titlesFor("", context.Background()) {
		if p.Session != "" {
			listed[p.Session] = true
		}
	}
	for _, p := range ps {
		// Record cursor sessions currently running inside Calico's ACP bridge
		// so their resting CLI rows are not duplicated in the sidebar.
		if id := calicoBridgeCursorSession(p.args); id != "" {
			listed[id] = true
		}
		kind := externalKindOf(p)
		if kind == "" || p.tty == "" || strings.HasPrefix(p.tty, "?") {
			continue
		}
		// One agent can be a wrapper plus its real process; keep the outer one.
		if parent := ps[p.ppid]; parent != nil && externalKindOf(parent) == kind {
			continue
		}
		cands = append(cands, p)
	}
	list := []*External{}
	// Claude registers each interactive process (maybe a wrapper's child).
	regs := s.claudeRegs()
	regOf := map[int]*claudeReg{}
	for pid, r := range regs {
		for q, n := ps[pid], 0; q != nil && n < 4; q, n = ps[q.ppid], n+1 {
			if externalKinds[q.name] == "claude" {
				regOf[q.pid] = r
			}
		}
	}
	type candMeta struct {
		app     string
		inHerdr bool
	}
	metaOf := make([]candMeta, len(cands))
	hasExternalTmuxCodex := false
	for i, p := range cands {
		app, inHerdr := terminalApp(ps, p)
		metaOf[i] = candMeta{app: app, inHerdr: inHerdr}
		if !inHerdr && externalKinds[p.name] == "codex" && app == "tmux" {
			hasExternalTmuxCodex = true
		}
	}
	cwds := map[int]string{}
	pids := make([]int, 0, len(cands))
	for i, p := range cands {
		if metaOf[i].inHerdr {
			if hasExternalTmuxCodex && externalKinds[p.name] == "codex" {
				pids = append(pids, p.pid)
			}
			continue
		}
		if r := regOf[p.pid]; r != nil && r.Cwd != "" {
			cwds[p.pid] = r.Cwd
			continue
		}
		pids = append(pids, p.pid)
	}
	for pid, c := range cwdOf(pids) {
		cwds[pid] = c
	}
	codexDirs := make(map[string]int)
	for _, p := range cands {
		if externalKinds[p.name] == "codex" {
			if c := cwds[p.pid]; c != "" {
				codexDirs[c]++
			}
		}
	}
	tmuxTitles := sync.OnceValue(tmuxPaneTitles)
	threadNames := sync.OnceValue(s.uniqueCodexThreadNames)
	used := map[int]bool{}
	var codex []*External
	for i, p := range cands {
		app, inHerdr := metaOf[i].app, metaOf[i].inHerdr
		if r := regOf[p.pid]; r != nil {
			used[r.PID] = true
		}
		if inHerdr {
			switch externalKindOf(p) {
			case "agy":
				if id := agyConversationArg(p.args); id != "" {
					listed[id] = true
				}
			case "cursor":
				if id := cursorResumeArg(p.args); id != "" {
					listed[id] = true
				}
			}
			continue
		}
		kind := externalKindOf(p)
		e := &External{ID: fmt.Sprintf("%s-%d", kind, p.pid), Kind: kind, PID: p.pid, Cwd: cwds[p.pid], App: app, Started: now.Add(-p.age), Live: true}
		if kind == "codex" {
			handled := false
			if app == "tmux" {
				title := tmuxProcessTitle(ps, p, tmuxTitles())
				handled = s.locateTmuxCodex(e, p, title, threadNames(), codexDirs[e.Cwd] > 1)
			} else {
				handled = s.locateResumedCodex(e, p)
			}
			if !handled {
				codex = append(codex, e)
			}
		} else {
			s.locateExternal(e, p)
		}
		e.reg = regOf[p.pid]
		list = append(list, e)
	}
	s.locateExternalCodex(codex, listed)
	for _, e := range list {
		s.reachable(e)
		if e.path != "" && !shouldSkipMacOSBackgroundPath(s.home, e.path) {
			if fi, err := tccPermGuard.stat(e.path); err == nil {
				e.Updated = fi.ModTime()
			}
			if e.format == "cursor-store" {
				if _, newest, ok := cursorStoreFingerprint(e.path); ok && newest.After(e.Updated) {
					e.Updated = newest
				}
			}
			if e.Title == "" {
				e.Title = firstUserLine(e.path, e.format)
			}
		}
		e.CanTakeOver = e.Session != "" && (e.Kind != "cursor" || s.cursorCLIResumeData(e.Session, e.Cwd, e.path))
		if e.Session != "" {
			listed[e.Session] = true
		}
	}
	if terminal == sampleKept {
		for _, e := range cached.list {
			if e.desktop {
				continue
			}
			c := *e // as sampled then: nothing is read again for it
			c.Stale = true
			list = append(list, &c)
			if c.Session != "" {
				listed[c.Session] = true
			}
		}
	}
	// A conversation Calico started here and keeps in its history (an own
	// session that went off duty, say) is listed there, to continue as Calico's.
	for _, h := range s.endedSessions() {
		if h.CalicoBorn && h.Machine == "" && h.Kind != "codex" {
			listed[h.Session] = true
		}
	}
	// A desktop Codex may genuinely be running an old conversation. Its
	// resting history duplicates are removed by calicoExternal.
	// The desktop apps' conversations, running or resting (desktop.go).
	list = append(list, s.desktopSessions(regs, listed, now)...)
	// Calico's own workers (a herdr pane while they run, its history after)
	// are listed as Calico's, not as the computer's other sessions. Task-first
	// briefs no longer start with a "[calico]" title prefix, so the transcript
	// body is checked for the stable brief/envelope markers as well.
	kept := list[:0]
	for _, e := range list {
		if calicoSession(e.Title) || calicoTranscriptMarked(e.path) {
			continue
		}
		kept = append(kept, e)
	}
	list = kept
	externalCache.started = keepStarted(list, externalCache.started, now)
	sortSessions(list)
	sources := map[string]string{sourceTerminal: terminal}
	desktopCache.Lock()
	for k, v := range desktopCache.sources {
		sources[k] = v
	}
	desktopCache.Unlock()
	snap := &externalSnapshot{at: time.Now(), list: list, sources: sources}
	externalCache.snapshot.Store(snap)
	return snap
}

// keepStarted gives each live session of list the start it was first listed
// with (prev, by id), so ps's whole seconds move neither its place nor its
// binding: a terminal's while the one counted now is within a few seconds of
// it (a reused pid starts anew), a desktop process first seen now always. It
// returns the starts to keep for the next pass.
func keepStarted(list []*External, prev map[string]time.Time, now time.Time) map[string]time.Time {
	kept := make(map[string]time.Time, len(list))
	for _, e := range list {
		if !e.Live || e.Started.IsZero() {
			continue
		}
		if p, ok := prev[e.ID]; ok && (e.desktop && e.Started.Equal(now) || !e.desktop && e.Started.Sub(p).Abs() < 3*time.Second) {
			e.Started = p
		}
		kept[e.ID] = e.Started
	}
	return kept
}

// reachable works out whether a message can reach e where it runs.
func (s *Server) reachable(e *External) {
	switch e.Kind {
	case "claude":
		if e.reg == nil {
			e.ReadOnly = "找不到这个 Claude 会话的登记信息，只能看"
			return
		}
		e.Status = e.reg.state()
		if e.Session == "" {
			e.Session = e.reg.SessionID
		}
		if e.CanSend, e.ReadOnly = e.reg.canSend(); e.CanSend {
			e.Via = "inbox"
		}
	case "codex":
		if e.Session == "" {
			if e.ReadOnly == "" {
				e.ReadOnly = "这个 Codex 还没开始对话：先在那边说第一句，之后就能从这里发消息"
			}
			return
		}
		ids, err := s.codexLoaded()
		switch {
		case err != nil:
			e.ReadOnly = err.Error()
		case !ids[e.Session]:
			e.ReadOnly = "这个 Codex 会话没有在共享后台里运行（旧版本，或用了独立的后台），只能看"
		default:
			e.CanSend, e.Via = true, "daemon"
		}
	case "cursor":
		e.ReadOnly = "Cursor 不支持从外面发消息；要对话可以在 herdr 里接管"
	default:
		e.ReadOnly = "Antigravity 不支持从外面发消息；要对话可以在 herdr 里接管"
	}
}

var conversationRe = regexp.MustCompile(`^[0-9a-f-]{16,}$`)

// locateExternal finds the conversation file an external agent is writing.
func (s *Server) locateExternal(e *External, p *proc) {
	since := e.Started.Add(-5 * time.Second)
	switch e.Kind {
	case "claude":
		root := envOr("CLAUDE_CONFIG_DIR", filepath.Join(s.home, ".claude"))
		// Claude Code registers each interactive process with its session id.
		var reg struct {
			SessionID string `json:"sessionId"`
		}
		if b, err := tccPermGuard.readFile(filepath.Join(root, "sessions", strconv.Itoa(p.pid)+".json")); err == nil && json.Unmarshal(b, &reg) == nil && reg.SessionID != "" {
			e.Session = reg.SessionID
			if f := findClaudeSessionByID(root, reg.SessionID, e.Cwd); f != "" {
				e.path, e.format = f, "claude"
				return
			}
		}
		if e.Cwd != "" {
			// Folders whose names differ in Chinese alone share a slug.
			here := func(f string) bool {
				cwd := claudeTranscriptMeta(f, nil).cwd
				return cwd == "" || sameDirForHome(s.home, cwd, e.Cwd)
			}
			if f := newestSince(filepath.Join(root, "projects", claudeProjectSlug(e.Cwd), "*.jsonl"), since, here); f != "" {
				e.path, e.format = f, "claude"
				e.Session = strings.TrimSuffix(filepath.Base(f), ".jsonl")
			}
		}
	case "agy":
		brain := filepath.Join(s.agyCLIHome(), "brain")
		if id := agyConversationArg(p.args); id != "" {
			if f := s.agyTranscriptByID(brain, id); f != "" {
				e.Session, e.path, e.format = id, f, "agy"
				return
			}
			// Even before the transcript file appears, record the explicit
			// conversation id so the session remains identifiable/takeoverable.
			e.Session = id
		}
		if e.Cwd == "" {
			return
		}
		wantCwd := normPathForHome(s.home, e.Cwd)
		index := agyWorkspaces(filepath.Dir(brain))
		var bestAt time.Time
		for id, wss := range index {
			match := false
			for _, w := range wss {
				if normPathForHome(s.home, w) == wantCwd {
					match = true
					break
				}
			}
			if !match {
				continue
			}
			f := filepath.Join(brain, id, ".system_generated", "logs", "transcript.jsonl")
			fi, err := tccPermGuard.stat(f)
			if err != nil || fi.ModTime().Before(since) || fi.ModTime().Before(bestAt) || agyTranscriptMeta(f).subagent {
				continue
			}
			e.Session, e.path, e.format, bestAt = id, f, "agy", fi.ModTime()
		}
	case "cursor":
		s.locateExternalCursor(e, p, since)
	}
}

// locateExternalCodex scans rollout headers once per discovery pass. Each
// process uses the newest rollout in its cwd active since its own start,
// except one a Calico pane runs (taken).
func (s *Server) locateExternalCodex(sessions []*External, taken map[string]bool) {
	if taken == nil {
		taken = map[string]bool{}
	}
	for thread := range s.personalCodexThreads() {
		taken[thread] = true
	}
	if len(sessions) == 0 {
		return
	}
	const slack = 5 * time.Second
	oldest := sessions[0].Started
	for _, e := range sessions {
		if e.Started.Before(oldest) {
			oldest = e.Started
		}
	}
	cutoff := oldest.Add(-slack)
	// A just-closed native rollout can be newer than an unrelated idle
	// terminal in the same directory. It belongs to history unless another
	// writer now holds it. Explicit resumes were already matched by argv.
	kept := map[string]bool{}
	if s.bindingsDB() != nil {
		for _, h := range s.endedSessions() {
			if h.CalicoBorn && h.Machine == "" && h.Kind == "codex" {
				kept[h.Session] = true
			}
		}
	}
	type rollout struct {
		path, id string
		updated  time.Time
	}
	latest := map[string]rollout{}
	walkCodexRolloutsRecent(s.codexHome(), cutoff, func(f string, _ os.DirEntry) bool {
		fi, err := tccPermGuard.stat(f)
		if err != nil || fi.ModTime().Before(cutoff) {
			return true
		}
		id, cwd, originator := codexMeta(f)
		if taken[id] || kept[id] && (!s.codexThreadLocked(id) || s.codexDaemonHas(id)) {
			return true
		}
		if originator != claudeCodeOriginator && fi.ModTime().After(latest[cwd].updated) {
			latest[cwd] = rollout{f, id, fi.ModTime()}
		}
		return true
	})
	for _, e := range sessions {
		if r, ok := latest[e.Cwd]; ok && !r.updated.Before(e.Started.Add(-slack)) {
			e.path, e.format, e.Session, e.guessed = r.path, "codex", r.id, true
		}
	}
}

func newestSince(glob string, since time.Time, ok func(string) bool) string {
	files, _ := tccPermGuard.glob(glob)
	var best string
	var at time.Time
	for _, f := range files {
		if fi, err := tccPermGuard.stat(f); err == nil && !fi.ModTime().Before(since) && fi.ModTime().After(at) && ok(f) {
			best, at = f, fi.ModTime()
		}
	}
	return best
}

// codexMeta reads a rollout's session id, cwd and originator from its first line.
func codexMeta(path string) (id, cwd, originator string) {
	f, err := tccPermGuard.open(path)
	if err != nil {
		return "", "", ""
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	line, _ := r.ReadBytes('\n')
	var m struct {
		Payload struct {
			ID         string `json:"id"`
			Cwd        string `json:"cwd"`
			Originator string `json:"originator"`
		} `json:"payload"`
	}
	json.Unmarshal(line, &m)
	return m.Payload.ID, m.Payload.Cwd, m.Payload.Originator
}

// externalByID looks a session up in a list at most a few seconds old, to act
// on: a stale sample of it is not one.
func (s *Server) externalByID(id string) *External {
	for _, e := range s.externalSessions() {
		if e.ID == id && !e.Stale {
			return e
		}
	}
	return nil
}

func (s *Server) viewableByID(id string) *External {
	return s.viewable(func(e *External) bool { return e.ID == id })
}

// viewable is for reading only: the list the page just showed is almost
// always still there, so use it rather than look at every process again.
func (s *Server) viewable(match func(*External) bool) *External {
	if cached := externalCache.snapshot.Load(); cached != nil && time.Since(cached.at) < time.Minute {
		for _, e := range cached.list {
			if match(e) {
				return e
			}
		}
	}
	for _, e := range s.externalSessions() {
		if match(e) {
			return e
		}
	}
	return nil
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// ---------------------------------------------------------------- HTTP

// listExternal answers for this machine; the hub adds every connected node's.
func (s *Server) listExternal(w http.ResponseWriter, r *http.Request) {
	if s.node {
		snap := s.externalSample()
		writeJSON(w, 200, map[string]any{"sessions": snap.list, "sources": sessionSources{"": snap.sources}})
		return
	}
	writeList(w, r, &s.extVersion, func() any {
		list, sources := s.hubExternalView()
		return map[string]any{"sessions": list, "sources": sources}
	})
}

// hubExternalView is hubExternalFacts less Calico's own, for the page: copies
// each with its clock as it shows now (externalDuties: a read moves none,
// watchExternal's sample does), record and actions, and each machine's sources.
func (s *Server) hubExternalView() ([]*External, sessionSources) {
	all, sources := s.hubExternalFacts()
	all = s.filterCalicoOwnedExternal(all)
	duty := s.seen.externalDuties(all, s.dutyNow())
	s.withExternalSIDs(all)
	for i, e := range all {
		if t := s.seen.sentAt("x:" + e.ID); !t.IsZero() {
			e.SentAt = &t
		}
		e.Duty, e.Away, e.OffAt = duty[i].shown(s.seen.waitOf(duty[i]))
		setExternalActions(e)
	}
	return all, sources
}

// adoptExternalDuty readies the clock of pane, when it names a session outside
// herdr ("x:"+id), for a page's action on it (/api/viewing, /api/off-duty):
// the countdown a read showed before the hub's own pass kept it is kept now,
// from the same sample (seenPanes.adoptExternal). stale: the samples show it
// only as a failed read left it, so the clock it has stands, for no view to
// hold off nor early clock-out to take (an undo may still put one back).
func (s *Server) adoptExternalDuty(pane string, now time.Time) (stale bool) {
	if id, ok := strings.CutPrefix(pane, "x:"); ok {
		if e := s.externalFact(id); e != nil {
			s.seen.adoptExternal(e, now)
			return e.Stale
		}
	}
	return false
}

// externalFact is the hub's listed session id as the samples already taken
// give it, Stale as hubExternalFacts marks it, or nil when they don't list it
// as the hub's. Nothing is sampled or asked of a node for it.
func (s *Server) externalFact(id string) *External {
	var list []*External
	fresh := true
	if _, m := split(id); m == "" {
		if snap := externalCache.snapshot.Load(); snap != nil {
			list = snap.list
		}
	} else {
		c := remoteExternal.peek(m)
		_, err := s.herdr.machine(m) // paired and online, as remoteExternalView's sourceNode
		list, fresh = c.list, err == nil && c.current()
	}
	for _, e := range list {
		if e.ID == id {
			c := *e
			c.Stale = e.Stale || !fresh
			if kept := s.filterCalicoOwnedExternal([]*External{&c}); len(kept) == 1 {
				return kept[0]
			}
			return nil
		}
	}
	return nil
}

// watchExternalLoop runs watchExternal every few seconds until ctx ends, one
// pass at a time on its own goroutine (watchEndings starts it), so a node slow
// to answer holds up neither watchEndings' fresh states nor another server's
// passes, and no pass outlives the loop's own goroutine; ticks missed during a
// slow pass are not made up.
func (s *Server) watchExternalLoop(ctx context.Context) {
	seen := map[sessionKey]time.Time{}
	tick := time.NewTicker(idleStateInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			list := s.watchExternal()
			next := map[sessionKey]time.Time{}
			for _, e := range list {
				if e.Machine != "" || e.Session == "" {
					continue
				}
				k := newSessionKey(e.Kind, e.Session, e.Machine)
				at := cmp.Or(e.Ended, e.Updated)
				last, ok := seen[k]
				if e.Stale || e.busy() {
					next[k] = last
					continue
				}
				if ok && at.After(last) && !e.Aborted {
					s.queueOutputCapture(nil, []*External{e})
				}
				next[k] = at
			}
			seen = next
		}
	}
}

// watchExternal is the hub's own look at the sessions outside herdr, on
// watchExternalLoop's tick whether a page is open or not: one sample of its
// list less Calico's own, at the caches' pace, moves their off-duty clocks and
// the reminders of those no pane holds. It makes no records (withExternalSIDs
// is a read's).
func (s *Server) watchExternal() []*External {
	list, sources := s.hubExternalFacts()
	list = s.filterCalicoOwnedExternal(list)
	s.seen.observeExternal(list, s.dutyNow())
	s.watchExternalReminders(list, sources)
	return list
}

// hubExternalFacts are the sessions outside herdr on the hub and every paired
// node, Calico's own too (filterCalicoOwnedExternal and personalRows leave
// them out), in the sidebar's order, and each machine's sources: copies, each
// Stale unless a source confirms it now, with nothing moved or recorded for
// them.
func (s *Server) hubExternalFacts() ([]*External, sessionSources) {
	local := s.externalSample()
	all := append([]*External{}, s.withoutPersonal(local.list)...)
	sources := sessionSources{"": local.sources}
	var mu sync.Mutex
	var wg sync.WaitGroup
	paired := map[string]bool{}
	for _, m := range s.herdr.Machines() {
		if m.Local {
			continue
		}
		paired[m.ID] = true
		wg.Add(1)
		go func(m Machine) {
			defer wg.Done()
			list, src := s.remoteExternalView(m)
			mu.Lock()
			all = append(all, list...)
			sources[m.ID] = src
			mu.Unlock()
		}(m)
	}
	wg.Wait()
	remoteExternal.prune(paired)
	for i, e := range all {
		c := *e // listed sessions are shared with caches and other requests
		c.Stale = e.Stale || e.Machine != "" && sources[e.Machine][sourceNode] != sampleFresh
		all[i] = &c
	}
	sortSessions(all)
	return all, sources
}

// filterCalicoOwnedExternal strips external disk sessions that belong to
// Calico's own router or dispatched workers (matched by machine+session across
// both active/historical workers and ended history), preventing stopped workers
// from leaking into the sidebar's "Recent" list. A conversation the user
// started in a Calico pane stays Calico's history too, unless it is running
// elsewhere now.
func (s *Server) filterCalicoOwnedExternal(list []*External) []*External {
	if len(list) == 0 || s == nil {
		return list
	}
	owned, born, _ := s.calicoOwned(s.endedSessions())
	kept := make([]*External, 0, len(list))
	for _, e := range list {
		if e != nil && !s.calicoExternal(e, owned, born) {
			kept = append(kept, e)
		}
	}
	return kept
}

// A desktop row's Live bit comes from the rollout. It can outlast a crash
// or a just-finished turn. Where Codex supports writer locks, trust those.
func (s *Server) checkDesktopLock(e *External) bool {
	return e.desktop && e.Kind == "codex" && e.Machine == "" && isDir(filepath.Join(s.codexHome(), "thread-writer-locks"))
}

// calicoExternal reports whether e, listed outside herdr, is Calico's by
// calicoOwned's owned and born, or by its title.
func (s *Server) calicoExternal(e *External, owned, born map[sessionKey]bool) bool {
	k := newSessionKey(e.Kind, e.Session, e.Machine)
	if born[k] && (!e.Live || s.checkDesktopLock(e) && !s.codexThreadLocked(e.Session)) {
		return true
	}
	return e.Session != "" && owned[k] || calicoSession(e.Title)
}

// calicoOwned reads which sessions are Calico's own, by native key: its
// router's, Dream's and workers' conversations, as its workers run them and
// its history recorded them. born are conversations the human started in a
// Calico pane: marked so, a worker's name they reuse says nothing of them, a
// worker's session does. clash: the machine and name of each worker; a
// session there under that name, unmarked (no pane's duty, no history's
// calico_born), may be that worker's, so it counts as Calico's. A name on
// another machine says nothing.
func (s *Server) calicoOwned(ended []*Ended) (owned, born map[sessionKey]bool, clash map[[2]string]bool) {
	clash, owned = s.sup.ownedWorkerSessions()
	born = map[sessionKey]bool{}
	for _, h := range ended {
		if h == nil || h.Session == "" {
			continue
		}
		if isHubSystemName(h.Name) || h.CreatedBy != "" || clash[[2]string{h.Machine, h.Name}] && !h.CalicoBorn {
			owned[h.key()] = true
		} else if h.CalicoBorn {
			born[h.key()] = true
		}
	}
	return owned, born, clash
}

// remoteExternal is the hub's last copy of each computer's session list.
var remoteExternal = &remoteLists{m: map[string]*remoteList{}}

type remoteLists struct {
	sync.Mutex
	m map[string]*remoteList
}

type remoteList struct {
	at, tried time.Time         // the last complete answer came; the last request ended
	list      []*External       // that answer (nil: none yet)
	srcs      map[string]string // what it said of its own sources, if it did
	failed    bool              // a request since got no complete answer
	busy      bool              // a request is out
}

const (
	remoteFresh = 2 * time.Second  // asked again at most this often
	remoteStale = 60 * time.Second // older answers are asked anew before they are served
)

// current: the last answer stands, nothing since failed, and it is recent.
func (c *remoteList) current() bool {
	return c.list != nil && !c.failed && time.Since(c.at) <= remoteStale
}

// due: no request is out, and none ended in the last remoteFresh.
func (c *remoteList) due() bool { return !c.busy && time.Since(c.tried) >= remoteFresh }

// peek is a copy of the record for machine (zero: none).
func (r *remoteLists) peek(machine string) remoteList {
	r.Lock()
	defer r.Unlock()
	if c := r.m[machine]; c != nil {
		return *c
	}
	return remoteList{}
}

// get: the copy while current (nil otherwise: a stale one is not acted on)
// and whether it is fresh.
func (r *remoteLists) get(machine string) ([]*External, bool) {
	c := r.peek(machine)
	if !c.current() {
		return nil, false
	}
	return c.list, time.Since(c.at) < remoteFresh || c.busy
}

// prune forgets the computers no longer paired.
func (r *remoteLists) prune(paired map[string]bool) {
	r.Lock()
	defer r.Unlock()
	for id := range r.m {
		if !paired[id] {
			delete(r.m, id)
		}
	}
}

// remoteExternalView is computer m's part of the hub's list, its last
// complete answer, and its sources: the node's own (none from an older node)
// and sourceNode. Never asked yet, or its answer old, it is asked now;
// otherwise behind the scenes once due.
func (s *Server) remoteExternalView(m Machine) ([]*External, map[string]string) {
	c := remoteExternal.peek(m.ID)
	if m.Online && c.due() {
		if c.tried.IsZero() || !c.failed && time.Since(c.at) > remoteStale {
			s.refreshRemoteExternal(m)
			c = remoteExternal.peek(m.ID)
		} else {
			go s.refreshRemoteExternal(m)
		}
	}
	node := sampleNone
	switch {
	case m.Online && c.current():
		node = sampleFresh
	case c.list != nil:
		node = sampleKept
	}
	src := make(map[string]string, len(c.srcs)+1)
	for k, v := range c.srcs {
		if node != sampleFresh && v == sampleFresh {
			v = sampleKept
		}
		src[k] = v
	}
	src[sourceNode] = node
	return c.list, src
}

// refreshRemoteExternal asks a computer for its sessions and keeps a complete
// answer; anything else leaves the last one standing, failed. It returns the
// answer while current, else nil.
func (s *Server) refreshRemoteExternal(m Machine) []*External {
	r := remoteExternal
	r.Lock()
	c := r.m[m.ID]
	if c == nil {
		c = &remoteList{}
		r.m[m.ID] = c
	}
	if c.busy {
		var list []*External
		if c.current() {
			list = c.list
		}
		r.Unlock()
		return list
	}
	c.busy = true
	r.Unlock()
	list, srcs, err := s.fetchRemoteExternal(m)
	r.Lock()
	defer r.Unlock()
	c.busy, c.tried = false, time.Now()
	if err != nil {
		if !c.failed {
			log.Printf("sessions outside herdr on %s: %v", m.ID, err)
		}
		c.failed = true
		return nil
	}
	c.at, c.list, c.srcs, c.failed = c.tried, list, srcs, false
	return list
}

// fetchRemoteExternal is a computer's answer and what it says of its own
// sources. One that isn't whole (not a 200, no list, a null or a session
// without its id in it, one page of more) is an error, never a list.
func (s *Server) fetchRemoteExternal(m Machine) ([]*External, map[string]string, error) {
	client, err := s.herdr.Client(m.ID)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://node/api/external", nil)
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("answered %s", resp.Status)
	}
	var body struct {
		Sessions   *[]*External   `json:"sessions"`
		Sources    sessionSources `json:"sources"`
		HasMore    bool           `json:"has_more"`
		NextCursor string         `json:"next_cursor"`
		Truncated  bool           `json:"truncated"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, nil, err
	}
	switch {
	case body.Sessions == nil:
		return nil, nil, errors.New("the answer lists no sessions")
	case body.HasMore || body.NextCursor != "" || body.Truncated:
		return nil, nil, errors.New("the answer is one page of more")
	}
	list := *body.Sessions
	for _, e := range list {
		if e == nil || e.ID == "" {
			return nil, nil, errors.New("the answer lists a session without its id")
		}
		e.ID, e.Machine, e.Actions = join(e.ID, m.ID), m.ID, nil // actions are the hub's to judge
	}
	return list, body.Sources[""], nil
}

// externalSnapshot returns the same initial view as the live stream in a
// finite response, for viewers still waiting for the first complete SSE event.
func (s *Server) externalSnapshot(w http.ResponseWriter, r *http.Request) {
	e := s.viewableByID(r.PathValue("id"))
	if e == nil || e.path == "" {
		writeJSON(w, 404, map[string]any{"error": "没有找到这个会话的记录"})
		return
	}
	tr := newTranscript(e.path, e.format)
	tr.openView()
	var ms msgSync
	writeJSON(w, 200, ms.patch(tr))
}

// streamExternal follows an external agent's conversation, read-only.
func (s *Server) streamExternal(w http.ResponseWriter, r *http.Request) {
	e := s.viewableByID(r.PathValue("id"))
	if e == nil {
		writeJSON(w, 404, map[string]any{"error": "这个会话已经结束了"})
		return
	}
	sse, ok := newSSE(w)
	if !ok {
		return
	}
	send := func(ev string, v any) bool { b, _ := json.Marshal(v); return sse.send(ev, b) == nil }
	if !send("meta", map[string]any{"structured": e.path != ""}) {
		return
	}
	var tr *transcript
	var ms msgSync
	if e.path != "" {
		tr = newTranscript(e.path, e.format)
		tr.openView()
	}
	first, beat := true, time.Now()
	checked := time.Now()
	for {
		if tr != nil && (tr.update() || first) {
			if p := ms.patch(tr); p != nil {
				if !send("patch", p) {
					return
				}
				beat = time.Now()
			}
		}
		first = false
		if time.Since(checked) >= time.Second {
			checked = time.Now()
			if !e.desktop && !alive(e.PID) {
				send("gone", map[string]any{})
				return
			}
		}
		if time.Since(beat) > 15*time.Second {
			sse.comment()
			beat = time.Now()
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// takeOverExternal stops an external agent and resumes its conversation in a
// new herdr pane on the same machine, in the same directory; for a Hub's
// command, only the run it checked (commandBinding).
func (s *Server) takeOverExternal(w http.ResponseWriter, r *http.Request) {
	id, binding := r.PathValue("id"), commandBinding(r)
	if strings.HasPrefix(id, "ag-cli-") {
		if _, busy := s.agyResuming.LoadOrStore(id, true); busy {
			writeJSON(w, 409, map[string]any{"error": "正在恢复这个会话"})
			return
		}
		defer s.agyResuming.Delete(id)
		// A second viewer or a terminal may already have resumed it.
		forgetExternalSessions()
		defer forgetExternalSessions()
	} else if strings.HasPrefix(id, "cu-cli-") {
		if _, busy := s.cursorResuming.LoadOrStore(id, true); busy {
			writeJSON(w, 409, map[string]any{"error": "正在恢复这个会话"})
			return
		}
		defer s.cursorResuming.Delete(id)
		forgetExternalSessions()
		defer forgetExternalSessions()
	}
	e := s.externalByID(id)
	if e == nil {
		writeJSON(w, 404, map[string]any{"error": "这个会话已经结束了"})
		return
	}
	if otherRun(e, binding) {
		rejectCommand(w)
		return
	}
	if e.Session == "" || e.Cwd == "" {
		writeJSON(w, 409, map[string]any{"error": "找不到这个会话的记录，没法在 herdr 里续上"})
		return
	}
	if !e.CanTakeOver {
		writeJSON(w, 409, map[string]any{"error": "这个会话要在 " + e.App + " 里继续"})
		return
	}
	if e.Kind == "codex" && e.PID == 0 && codexForkChild(e.path) {
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		s.takeOverCodexFork(ctx, w, e)
		return
	}
	args := resumeArgs(e.Kind, e.Session)
	name := e.Kind + "-" + strconv.Itoa(e.PID)
	if e.PID == 0 {
		name = e.Kind + "-" + strings.SplitN(e.Session, "-", 2)[0]
	}
	// The session goes on in a pane here: its own sid, before anything is stopped.
	launch, err := s.reserveLaunch(newSessionKey(e.Kind, e.Session, ""), name)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	defer launch.settle()
	// Two processes writing one conversation would garble it: stop the
	// original first, the way Ctrl-C would, and give it a moment to save.
	if e.PID > 0 && alive(e.PID) {
		syscall.Kill(e.PID, syscall.SIGINT)
		for i := 0; i < 30 && alive(e.PID); i++ {
			if i == 10 {
				syscall.Kill(e.PID, syscall.SIGTERM)
			}
			time.Sleep(200 * time.Millisecond)
		}
		if alive(e.PID) {
			writeJSON(w, 409, map[string]any{"error": "原来的进程没有退出（PID " + strconv.Itoa(e.PID) + "），请先在那个终端里退出它"})
			return
		}
	}
	forgetExternalSessions()
	if e.Kind == "cursor" {
		if err := s.prepareCursorACPResume(e.Session, e.Cwd, e.Title, e.path); err != nil {
			writeJSON(w, 409, map[string]any{"error": "无法准备 Cursor 会话数据：" + err.Error()})
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	pane, ws, err := s.startAgent(ctx, "", kinds[e.Kind], name, e.Cwd, name, args)
	var he *HerdrError
	if err != nil && !(errors.As(err, &he) && he.Code == "agent_not_ready") {
		fail(w, err)
		return
	}
	writeJSON(w, 200, launch.answer(map[string]any{"pane_id": pane, "workspace_id": ws, "name": name}))
}

// sortSessions puts running sessions first (newest created first with stable
// ID tie-breaker), then resting sessions by most recently active.
func sortSessions(list []*External) {
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Live != list[j].Live {
			return list[i].Live
		}
		if list[i].Live {
			if !list[i].Started.Equal(list[j].Started) {
				return list[i].Started.After(list[j].Started)
			}
			return list[i].ID < list[j].ID
		}
		ai, aj := lastActive(list[i]), lastActive(list[j])
		if !ai.Equal(aj) {
			return ai.After(aj)
		}
		return list[i].ID < list[j].ID
	})
}

// busy: it runs a round right now (the sidebar's extGoing).
func (e *External) busy() bool {
	return e.Live && e.Status != workerStatusIdle && e.Status != workerStatusUnknown
}

func lastActive(e *External) time.Time {
	if e.Updated.After(e.Started) {
		return e.Updated
	}
	return e.Started
}

// calicoSession: a conversation Calico started, recognised by its first
// message (a worker's brief, or the event batches Calico delivers).
func calicoSession(title string) bool {
	t := strings.TrimSpace(title)
	return strings.HasPrefix(t, "[calico]") || strings.HasPrefix(t, "You are worker ")
}

// calicoTranscriptMarkers are stable substrings that only appear in prompts
// Calico itself delivered: the task-first brief's collaboration footer, the
// legacy role-override brief opening, the Router event-batch headers and the
// Router session preamble. They are matched in the transcript's head so a
// Worker conversation whose first line is now the bare task body is still
// recognised as Calico-owned and kept out of the computer's external list.
var calicoTranscriptMarkers = []string{
	workerBriefFooterHeading,    // "Local collaboration notes" (new task-first briefs)
	`You are worker "`,          // legacy role-override briefs still on disk
	"[calico] 1 new event",      // Router single-event envelope
	"new events (batched)",      // Router multi-event envelope ("[calico] N new events (batched)")
	"[calico] 1 mid-turn event", // Router single mid-turn event envelope
	"mid-turn events (batched)", // Router multi mid-turn event envelope
	"[calico] Follow-up",        // legacy Worker follow-up batch headers
	"Follow-up (ref #t",         // clean Worker follow-up header
	"[calico] Session start.",
	"Scheduled offline memory-maintenance session", // Dream offline memory session
}

var calicoFollowBatchRe = regexp.MustCompile(`(?m)^Follow-ups \(\d+\):\n\nRef #t\d+:`)

var calicoMarkCache = struct {
	sync.Mutex
	m map[string]bool
}{m: map[string]bool{}}

// calicoTranscriptMarked caches ownership by path once the initial prompt is available.
func calicoTranscriptMarked(path string) bool {
	if path == "" {
		return false
	}
	calicoMarkCache.Lock()
	marked, ok := calicoMarkCache.m[path]
	calicoMarkCache.Unlock()
	if ok {
		return marked
	}
	var text string
	if isCodexRolloutPath(path) {
		// Later tool output can quote Calico's own prompts when reviewing its source.
		text = codexRolloutMetaFull(path, nil).firstPrompt
		if text == "" {
			return false
		}
	} else {
		f, err := tccPermGuard.open(path)
		if err != nil {
			return false
		}
		head, _ := io.ReadAll(io.LimitReader(f, 1<<20))
		f.Close()
		text = string(head)
	}
	for _, marker := range calicoTranscriptMarkers {
		if strings.Contains(text, marker) {
			marked = true
			break
		}
	}
	if !marked && calicoFollowBatchRe.MatchString(text) {
		marked = true
	}
	calicoMarkCache.Lock()
	if len(calicoMarkCache.m) > 2000 {
		calicoMarkCache.m = map[string]bool{}
	}
	calicoMarkCache.m[path] = marked
	calicoMarkCache.Unlock()
	return marked
}

// revealExternal brings the session up in the app it runs in, on this
// computer: Claude's desktop app opens it where it waits for you (its own
// dialogs can only be answered there), the Codex App opens the thread.
func (s *Server) revealExternal(w http.ResponseWriter, r *http.Request) {
	e := s.viewableByID(r.PathValue("id"))
	if e == nil {
		writeJSON(w, 404, map[string]any{"error": "这个会话已经结束了"})
		return
	}
	if otherRun(e, commandBinding(r)) {
		rejectCommand(w)
		return
	}
	if runtime.GOOS != "darwin" {
		writeJSON(w, 409, map[string]any{"error": "只能在 Mac 上打开 " + e.App})
		return
	}
	var link string
	switch {
	case e.Kind == "claude" && strings.HasPrefix(e.ID, "cd-"):
		link = "claude://code/needs-input?source=calico&session=" + url.QueryEscape("local_"+strings.TrimPrefix(e.ID, "cd-"))
	case e.Kind == "codex" && e.Via == "app" && e.Session != "":
		link = "codex://threads/" + url.PathEscape(e.Session)
	default:
		writeJSON(w, 409, map[string]any{"error": "这个会话没法从这里在 " + e.App + " 里打开"})
		return
	}
	if err := exec.CommandContext(r.Context(), "open", link).Run(); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
