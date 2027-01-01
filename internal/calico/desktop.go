package calico

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The desktop apps (Claude, Codex, Antigravity) keep their own lists of
// conversations. Calico reads those lists, so a conversation shows whether or
// not it runs right now, the way the app's own sidebar shows it: the running
// ones, and the rest of the last week. Each app is read its own way, read-only:
//
//   - Claude: the desktop app's session index, one JSON per session under
//     ~/Library/Application Support/Claude/claude-code-sessions (title,
//     directory, archived, which transcript it runs).
//   - Codex: the App's thread table in <CODEX_HOME>/state_<n>.sqlite (source
//     "vscode" is the App); a message goes through the App's local message bus,
//     so it runs in the App window that owns the thread.
//   - Antigravity: its conversation index, ~/.gemini/antigravity/conversation_summaries.db.

const (
	desktopWindow = 7 * 24 * time.Hour
	desktopMax    = 20 // per app
)

const (
	appClaude = "Claude 桌面版"
	appCodex  = "Codex 桌面版"
	appAgy    = "Antigravity 桌面版"
	appAgyCLI = "Antigravity CLI"
)

// desktopRow is one conversation as an app's index lists it.
type desktopRow struct {
	id, kind, app       string
	session, title, cwd string
	path, format        string
	created, updated    time.Time
	ended               time.Time // when its last turn ended, if the log dates it (Codex)
	aborted             bool      // its last turn was stopped, not finished (Codex)
	failed              string    // the error its last turn finished on (Codex)
	running             bool      // the app says a turn is running (Codex, Antigravity)
	waiting             bool      // stopped, with something still to come (an Antigravity timer)
	archived            bool      // archived in the app: listed only when its whole index is read (limit < 0)
	stale               bool      // kept from the last read of an index that could not be read since
}

var desktopCache struct {
	sync.Mutex
	at      time.Time
	rows    []desktopRow
	app     bool              // the Codex App is up
	sources map[string]string // each index's sample state (sessionSources); replaced, never changed
}

// desktopRows reads the apps' indexes, at most every 5 seconds. One that
// can't be read (nil; one not here reads as none), or read in part (a folder
// at, above or under it denied), keeps the rows it gave last that it did not
// give now, stale, the newest desktopMax as a whole read lists, and its last
// full sample stands (keptSample). One cut at desktopMax lists what it read
// but tells none gone (sampleNone). A Claude app index switched off is not a
// source.
func (s *Server) desktopRows() ([]desktopRow, bool) {
	desktopCache.Lock()
	defer desktopCache.Unlock()
	if time.Since(desktopCache.at) < 5*time.Second && desktopCache.rows != nil {
		return desktopCache.rows, desktopCache.app
	}
	sources := map[string]string{}
	take := func(source string, got []desktopRow, of func(desktopRow) bool, roots ...string) []desktopRow {
		if got != nil && !restricted(roots) {
			sources[source] = sampleFresh
			if len(got) >= desktopMax {
				sources[source] = sampleNone
			}
			return got
		}
		sources[source] = keptSample(desktopCache.sources[source])
		read := make(map[string]bool, len(got))
		for _, d := range got {
			read[d.id] = true
		}
		for _, d := range desktopCache.rows {
			if of(d) && !read[d.id] {
				d.stale = true
				got = append(got, d)
			}
		}
		return newestRows(got, desktopMax)
	}
	var rows []desktopRow
	if dirs := s.claudeDesktopDirs(); len(dirs) > 0 {
		rows = take(sourceClaudeApp, s.claudeDesktopRows(), func(d desktopRow) bool { return d.app == appClaude }, dirs...)
	}
	rows = append(rows, take(sourceCodexApp, s.codexAppRows(), func(d desktopRow) bool { return d.kind == "codex" })...)
	agyRows := take(sourceAgyApp, s.agyDesktopRows(time.Now().Add(-desktopWindow), desktopMax), func(d desktopRow) bool { return d.app == appAgy })
	for _, cli := range take(sourceAgyCLI, s.recentAgyCLI(), func(d desktopRow) bool { return d.app == appAgyCLI },
		filepath.Join(s.home, ".gemini", "antigravity-cli")) {
		// A CLI can import a desktop conversation with the same ID. Keep a
		// running desktop turn, otherwise prefer the latest readable copy.
		i := slices.IndexFunc(agyRows, func(r desktopRow) bool { return r.session == cli.session })
		if i < 0 {
			agyRows = append(agyRows, cli)
		} else if d := agyRows[i]; !d.running && !d.waiting && (d.path == "" || !d.updated.After(cli.updated)) {
			agyRows[i] = cli
		}
	}
	rows = append(rows, agyRows...)
	rows = append(rows, take(sourceCursor, s.cursorDesktopRows(), func(d desktopRow) bool { return d.kind == "cursor" },
		s.cursorConfigDir(), s.cursorDataDir())...)
	desktopCache.at, desktopCache.rows, desktopCache.app, desktopCache.sources = time.Now(), rows, s.codexAppUp(), sources
	return rows, desktopCache.app
}

// probeIndex is probeFile for an app's index, by the same one open, telling
// one that isn't there (absent) from one that can't be read.
func probeIndex(path string) (ok, absent bool) {
	f, err := tccPermGuard.open(path)
	if err != nil {
		return false, errors.Is(err, fs.ErrNotExist)
	}
	defer f.Close()
	fi, err := f.Stat()
	return err == nil && fi.Mode().IsRegular(), false
}

// restricted: the guard denied a folder at, above or under one of roots, so
// a read there saw only part. It asks the guard's record, nothing on disk.
func restricted(roots []string) bool {
	g := tccPermGuard
	g.mu.RLock()
	defer g.mu.RUnlock()
	for _, root := range roots {
		root = filepath.Clean(root)
		if g.isDeniedLocked(root) {
			return true
		}
		for p := range g.denied {
			if strings.HasPrefix(p, root+string(filepath.Separator)) {
				return true
			}
		}
	}
	return false
}

func forgetDesktopRows() {
	desktopCache.Lock()
	desktopCache.at = time.Time{}
	desktopCache.Unlock()
}

// desktopSessions turns the apps' rows into sessions, joined with what runs
// now: Claude desktop processes (regs) and terminal agents already listed.
func (s *Server) desktopSessions(regs map[int]*claudeReg, listed map[string]bool, now time.Time) []*External {
	rows, appUp := s.desktopRows()
	bySession := map[string]*claudeReg{}
	for _, r := range regs {
		if strings.HasPrefix(r.Entrypoint, "claude-desktop") {
			bySession[r.SessionID] = r
		}
	}
	var out []*External
	for _, d := range rows {
		if listed[d.session] || d.kind == "codex" && s.codexTitleHolds(d.session) {
			continue
		}
		e := &External{ID: d.id, Kind: d.kind, Cwd: d.cwd, App: d.app, Started: d.created, Session: d.session, Title: d.title, Updated: d.updated, Ended: d.ended, Aborted: d.aborted, Stale: d.stale, path: d.path, format: d.format, desktop: true}
		if !d.stale && e.path != "" && !shouldSkipMacOSBackgroundPath(s.home, e.path) {
			if fi, err := tccPermGuard.stat(e.path); err == nil && fi.ModTime().After(e.Updated) {
				e.Updated = fi.ModTime()
			}
		}
		switch d.kind {
		case "claude":
			if r := bySession[d.session]; r != nil {
				e.reg, e.PID, e.Live = r, r.PID, true
				s.reachable(e)
			} else {
				e.ReadOnly = "这个会话现在没在运行：在 Claude 桌面版里打开它，就能从这里发消息"
				e.CanTakeOver = e.path != "" && e.Cwd != ""
			}
		case "codex":
			e.Live = d.running
			if d.running {
				e.Status = "working"
			} else if d.failed != "" {
				e.Status = workerStatusError // its last turn ended on an error, not a finish
			}
			switch {
			case codexForkChild(d.path) && !s.codexDaemonHas(d.session) && s.codexThreadLocked(d.session):
				// Whoever started it, App up or not: another writer has it now.
				e.ReadOnly = "这个分支正被另一个 Codex 客户端（Codex App 或终端）打开着，这里只能看。那边关掉它后，可以接管到 herdr 里接着这个分支"
			case appUp:
				e.CanSend, e.Via = true, "app"
			case s.codexDaemonHas(d.session):
				// A thread the App opened on this machine from another
				// computer runs in Codex's shared background service.
				e.CanSend, e.Via = true, "daemon"
			case isCodexApp(d.app) && !d.running && s.codexDaemonSock() != "":
				// The new App (and a closed one) can't be written to; the
				// shared daemon continues the thread instead.
				e.CanSend, e.Via = true, "bg"
				// The CLI shares ~/.codex with the App: `codex resume` picks
				// the thread up in a herdr pane too.
				e.CanTakeOver = e.Session != "" && e.Cwd != ""
			case isCodexApp(d.app) && d.running:
				e.ReadOnly = "Codex 正在跑这个对话：等它这一轮跑完再发，或直接在 Codex 里说"
			case isCodexApp(d.app):
				e.ReadOnly = "这台电脑上没有 Codex 后台：在 Codex 里接着说，或在 herdr 里接管"
				e.CanTakeOver = e.Session != "" && e.Cwd != ""
			case codexForkChild(d.path):
				// A branch forked off another thread that no daemon runs: what
				// started it (its originator) says nothing of who holds it now.
				e.ReadOnly = "这是从另一个 Codex 会话分出来的分支，没有在共享后台里运行：可能正被 Codex App 或别的终端打开着，这里只能看。那边关掉它后，可以接管到 herdr 里接着这个分支"
				e.CanTakeOver = !d.running && e.Session != "" && e.Cwd != ""
			default:
				e.ReadOnly = "这个对话现在没有在 Codex 里打开：在 Codex App 里点开它，就能从这里发消息"
			}
		case "agy":
			if d.app == appAgyCLI {
				switch {
				case !backgroundWorkdirAvailable(s.home, d.cwd):
					e.ReadOnly = "原工作目录不可用，可以在这里查看历史记录"
				case !s.agyCLIResumeData(d.session):
					e.ReadOnly = "只找到了聊天记录，缺少恢复会话所需的数据"
				default:
					e.CanTakeOver = true
					e.ReadOnly = "这个 CLI 会话已退出"
				}
				break
			}
			e.Live = d.running || d.waiting
			if d.running {
				e.Status = "working"
			} else if d.waiting {
				e.Status = "waiting"
			}
			if len(s.agyDesktopServers()) > 0 {
				e.CanSend, e.Via = true, "app"
			} else {
				e.ReadOnly = "Antigravity 没有打开：打开它之后就能从这里发消息"
			}
			if !e.Live && e.Session != "" && e.Cwd != "" {
				e.CanTakeOver = true
			}
		case "cursor":
			if d.app == appCursorCLI {
				switch {
				case !backgroundWorkdirAvailable(s.home, d.cwd):
					e.ReadOnly = "原工作目录不可用，可以在这里查看历史记录"
				case !s.cursorCLIResumeData(d.session, d.cwd, d.path):
					e.ReadOnly = "只找到了聊天记录，缺少恢复会话所需的数据"
				default:
					e.CanTakeOver = true
					e.ReadOnly = "这个 CLI 会话已退出"
				}
				break
			}
			e.ReadOnly = "Cursor 桌面版会话目前只支持在 Calico 里查看，请回到 Cursor 继续对话"
		}
		out = append(out, e)
	}
	// Desktop processes the index does not know yet (just created) still show.
	for pid, r := range regs {
		if !strings.HasPrefix(r.Entrypoint, "claude-desktop") || listed[r.SessionID] || rowsHave(rows, r.SessionID) {
			continue
		}
		e := &External{ID: fmt.Sprintf("claude-%d", pid), Kind: "claude", PID: pid, Cwd: r.Cwd, App: appClaude, Session: r.SessionID, reg: r, Live: true, desktop: true, Started: now}
		if path, format := s.findTranscript("claude", "id", r.SessionID, "", ""); path != "" {
			e.path, e.format = path, format
			if !shouldSkipMacOSBackgroundPath(s.home, path) {
				if fi, err := tccPermGuard.stat(path); err == nil {
					e.Updated = fi.ModTime()
				}
			}
			e.Title = firstUserLine(path, format)
		}
		s.reachable(e)
		out = append(out, e)
	}
	return out
}

func rowsHave(rows []desktopRow, session string) bool {
	for _, d := range rows {
		if d.session == session {
			return true
		}
	}
	return false
}

// firstUserLine is a conversation's first message, as a title. It reads from
// the top only until that message (a session's log can be tens of MB, and the
// session list asks for every running one every few seconds), and remembers it.
var firstUserCache = struct {
	sync.Mutex
	m map[string]string
}{m: map[string]string{}}

func firstUserLine(path, format string) string {
	if format == "cursor-store" {
		return firstCursorStoreUserLine(path)
	}
	firstUserCache.Lock()
	t, ok := firstUserCache.m[path]
	firstUserCache.Unlock()
	if ok {
		return t
	}
	f, err := tccPermGuard.open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	tr := newTranscript(path, format)
	r := bufio.NewReaderSize(f, 1<<20)
	read := 0
	for read < 8<<20 && t == "" {
		line, err := r.ReadBytes('\n')
		if err != nil {
			break
		}
		read += len(line)
		tr.line(line)
		for _, m := range tr.msgs {
			if m.Kind == "user" && strings.TrimSpace(m.Text) != "" && !strings.HasPrefix(m.Text, "[calico]") {
				t = messageTitle(m.Text)
				break
			}
		}
		tr.msgs = tr.msgs[:0]
	}
	if t != "" {
		firstUserCache.Lock()
		if len(firstUserCache.m) > 2000 {
			firstUserCache.m = map[string]string{}
		}
		firstUserCache.m[path] = t
		firstUserCache.Unlock()
	}
	return t
}

// ---------------------------------------------------------------- Claude

// claudeDesktopDirs are the desktop apps' data directories (the build on a
// third-party provider keeps its own). Only macOS's layout is known, and on
// macOS Sonoma/Sequoia scanning ~/Library/Application Support/Claude* is gated
// by Full Disk Access (or CALICO_CLAUDE_DESKTOP=1) to prevent bare CLI TCC
// prompt loops; active Claude Desktop sessions still appear via ~/.claude/sessions.
func (s *Server) claudeDesktopDirs() []string {
	if desktopGOOS != "darwin" {
		return nil
	}
	if !claudeDesktopScanAllowed(s.home) {
		return nil
	}
	base := filepath.Join(s.home, "Library", "Application Support")
	return []string{filepath.Join(base, "Claude"), filepath.Join(base, "Claude-3p")}
}

type claudeDesktopJSON struct {
	SessionID    string `json:"sessionId"`
	CliSessionID string `json:"cliSessionId"`
	Cwd          string `json:"cwd"`
	Title        string `json:"title"`
	Archived     bool   `json:"isArchived"`
	Created      int64  `json:"createdAt"`
	Activity     int64  `json:"lastActivityAt"`
}

// Index files are read again only when they change.
var claudeDesktopFiles = struct {
	sync.Mutex
	m map[string]struct {
		mod time.Time
		v   claudeDesktopJSON
	}
}{m: map[string]struct {
	mod time.Time
	v   claudeDesktopJSON
}{}}

// claudeDesktopRows are the sidebar's: the newest desktopMax of the week, each
// with the transcript it runs.
func (s *Server) claudeDesktopRows() []desktopRow {
	rows := s.claudeDesktopIndex(time.Now().Add(-desktopWindow), desktopMax)
	for i := range rows {
		rows[i].path, rows[i].format = s.findTranscript("claude", "id", rows[i].session, "", "")
	}
	return rows
}

// claudeDesktopIndex reads the apps' session indexes alone, newest first:
// active after since, at most limit (negative: all, the archived ones too). No
// transcript is looked up. Read, never nil: a folder denied is the guard's
// record (restricted).
func (s *Server) claudeDesktopIndex(since time.Time, limit int) []desktopRow {
	dirs := s.claudeDesktopDirs()
	if len(dirs) == 0 {
		return nil
	}
	rows := []desktopRow{}
	claudeDesktopFiles.Lock()
	defer claudeDesktopFiles.Unlock()
	for _, dir := range dirs {
		sessionsDir := filepath.Join(dir, "claude-code-sessions")
		if tccPermGuard.isDenied(dir) || tccPermGuard.isDenied(sessionsDir) {
			continue
		}
		if !tccPermGuard.probeDir(dir) {
			continue
		}
		files, _ := tccPermGuard.glob(filepath.Join(sessionsDir, "*", "*", "local_*.json"))
		for _, f := range files {
			fi, err := tccPermGuard.stat(f)
			if err != nil {
				continue
			}
			c, ok := claudeDesktopFiles.m[f]
			if !ok || !c.mod.Equal(fi.ModTime()) {
				b, rerr := tccPermGuard.readFile(f)
				if rerr != nil {
					continue
				}
				c.mod = fi.ModTime()
				c.v = claudeDesktopJSON{}
				json.Unmarshal(b, &c.v)
				claudeDesktopFiles.m[f] = c
			}
			v := c.v
			last := time.UnixMilli(v.Activity)
			if v.Activity == 0 {
				last = fi.ModTime()
			}
			if v.CliSessionID == "" || v.Archived && limit >= 0 || last.Before(since) {
				continue
			}
			local := strings.TrimPrefix(v.SessionID, "local_")
			if local == "" {
				local = v.CliSessionID
			}
			rows = append(rows, desktopRow{id: "cd-" + local, kind: "claude", app: appClaude, session: v.CliSessionID, title: v.Title, cwd: v.Cwd,
				created: time.UnixMilli(v.Created), updated: last, archived: v.Archived})
		}
	}
	return newestRows(rows, limit)
}

// newestRows sorts rows newest first and keeps at most limit (negative: all).
func newestRows(rows []desktopRow, limit int) []desktopRow {
	sort.Slice(rows, func(i, j int) bool { return rows[i].updated.After(rows[j].updated) })
	if limit >= 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	return rows
}

// ---------------------------------------------------------------- Codex App

// codexStateDB is the newest of the App's state databases (its number goes up with its schema).
func (s *Server) codexStateDB() string {
	paths, _ := tccPermGuard.glob(filepath.Join(s.codexHome(), "state_*.sqlite"))
	best, bestN := "", -1
	for _, p := range paths {
		n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(filepath.Base(p), "state_"), ".sqlite"))
		if err == nil && n > bestN {
			best, bestN = p, n
		}
	}
	return best
}

func (s *Server) codexAppRows() []desktopRow {
	rows := s.codexAppThreads(time.Now().Add(-desktopWindow), desktopMax)
	for i := range rows {
		d := &rows[i]
		rollout := d.path
		d.path = ""
		if rollout != "" && !shouldSkipMacOSBackgroundPath(s.home, rollout) && tccPermGuard.isFile(rollout) {
			d.path, d.format = rollout, "codex"
			d.running, d.ended, d.aborted, d.failed = codexTurn(rollout, s.seen.waitOf(paneDuty{}))
		}
	}
	return rows
}

// codexAppThreads reads the App's threads from its index alone, newest first:
// updated after since, at most limit and not archived (negative limit: all,
// the archived ones too), less Claude Code's own (claudeCodeOriginator). path
// is the rollout the index names, not checked. nil: the index is there but
// could not be read; read, or with no App here, never nil.
func (s *Server) codexAppThreads(since time.Time, limit int) []desktopRow {
	path := s.codexStateDB()
	if path == "" {
		return []desktopRow{}
	}
	if !tccPermGuard.probeFile(path) {
		return nil
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(2000)")
	if err != nil {
		return nil
	}
	defer db.Close()
	live := "archived = 0 AND "
	if limit < 0 {
		live = ""
	}
	q := `SELECT id, COALESCE(NULLIF(name,''), NULLIF(title,''), first_user_message, ''), cwd, rollout_path,
		COALESCE(created_at_ms, created_at*1000), COALESCE(updated_at_ms, updated_at*1000), COALESCE(originator, ''), archived <> 0
		FROM threads WHERE ` + live + `source = 'vscode' AND COALESCE(originator, '') <> ? AND updated_at > ?
		ORDER BY updated_at DESC LIMIT ?`
	res, err := db.Query(q, claudeCodeOriginator, since.Unix(), limit)
	if err != nil {
		return nil
	}
	defer res.Close()
	rows := []desktopRow{}
	for res.Next() {
		var id, title, cwd, rollout, originator string
		var created, updated int64
		var archived bool
		if res.Scan(&id, &title, &cwd, &rollout, &created, &updated, &originator, &archived) != nil {
			return nil // a row unread: the index is not read whole
		}
		app := codexClient(originator, cwd)
		rows = append(rows, desktopRow{id: "cx-" + id, kind: "codex", app: app, session: id, title: messageTitle(title), cwd: cwd, path: rollout,
			created: time.UnixMilli(created), updated: time.UnixMilli(updated), archived: archived})
	}
	if res.Err() != nil {
		return nil
	}
	return rows
}

// codexTurn: whether the rollout's last turn has started and not ended, and
// when the last one ended, by that line's timestamp (settings the App writes
// after a turn move the file's time, not this; zero if none dates it). A turn
// silent for 20 minutes is taken as over (the App may have died mid-turn).
// aborted: the last turn was stopped, and failed: the error it finished on
// instead. Silent past wait, the off-duty one (a minute spare for a hub's
// clock), neither tells any more, and its last write dates an end nothing else
// does.
func codexTurn(path string, wait time.Duration) (running bool, ended time.Time, aborted bool, failed string) {
	t, ok := codexLastTurn(path)
	if !ok {
		return false, time.Time{}, false, ""
	}
	silent := time.Since(t.mod)
	if silent > wait+time.Minute {
		if t.ended.IsZero() {
			t.ended = t.mod
		}
		return false, t.ended, false, ""
	}
	return t.open && silent <= 20*time.Minute, t.ended, t.aborted, t.failed
}

// Find all three marks in one pass over the chunk. A single open turn can
// span many chunks with no mark at all.
func turnMarks(b []byte) (started, complete, stopped int) {
	started, complete, stopped = -1, -1, -1
	for off := 0; ; {
		i := bytes.Index(b[off:], []byte(`"type":"t`))
		if i < 0 {
			return
		}
		i += off
		switch {
		case bytes.HasPrefix(b[i:], []byte(`"type":"task_started"`)):
			started = i
		case bytes.HasPrefix(b[i:], []byte(`"type":"task_complete"`)):
			complete = i
		case bytes.HasPrefix(b[i:], []byte(`"type":"turn_aborted"`)):
			stopped = i
		}
		off = i + 1
	}
}

// lastTurnOpen reads backwards a chunk at a time until a start or an end
// turns up: a long turn's start can sit megabytes back. aborted: the last
// end was a stop (turn_aborted), not a finish; failed: the error that finish
// carries (task_complete's error), "" for a clean one.
func lastTurnOpen(r io.ReaderAt, size int64) (open bool, ended time.Time, aborted bool, failed string) {
	// The overlap covers an end line's head ahead of its mark.
	const chunk, overlap = 512 << 10, 256
	for end := size; end > 0; end -= chunk - overlap {
		off := max(end-chunk, 0)
		b := make([]byte, end-off)
		if _, err := r.ReadAt(b, off); err != nil && err != io.EOF {
			return false, time.Time{}, false, ""
		}
		started, complete, stopped := turnMarks(b)
		done := max(complete, stopped)
		if started > done {
			return true, time.Time{}, false, ""
		}
		if done >= 0 {
			// The line's top-level timestamp comes first, ahead of the mark.
			nl := bytes.LastIndexByte(b[:done], '\n')
			if nl < 0 && off > 0 {
				continue // the line starts before this chunk: the one before, overlapping it, holds its head
			}
			start := nl + 1
			if _, ts, ok := bytes.Cut(b[start:done], []byte(`"timestamp":"`)); ok {
				ts, _, _ = bytes.Cut(ts, []byte(`"`))
				ended, _ = time.Parse(time.RFC3339Nano, string(ts))
			}
			if stopped > complete {
				return false, ended, true, ""
			}
			line := b[start:]
			if i := bytes.IndexByte(line, '\n'); i >= 0 {
				line = line[:i]
			} else if end < size {
				// The line runs past this chunk: read it whole.
				line, _ = bufio.NewReader(io.NewSectionReader(r, off+int64(start), size-off-int64(start))).ReadBytes('\n')
			}
			var e struct {
				Payload struct {
					Error json.RawMessage `json:"error"`
				} `json:"payload"`
			}
			if json.Unmarshal(line, &e) == nil {
				failed = codexTurnError(e.Payload.Error)
			}
			return false, ended, false, failed
		}
		if off == 0 {
			break
		}
	}
	return false, time.Time{}, false, ""
}

// codexTurns keeps codexLastTurn's answer per rollout until the file changes.
var codexTurns = struct {
	sync.Mutex
	m map[string]codexTurnEnd
}{m: map[string]codexTurnEnd{}}

// codexTurnEnd is what lastTurnOpen read of a rollout of that size and time.
type codexTurnEnd struct {
	size    int64
	mod     time.Time
	open    bool
	ended   time.Time
	aborted bool
	failed  string
}

// codexLastTurn is how the rollout's last turn stands. State is built again
// and again on an unchanged file, so the answer is kept until its size or time
// moves; ok is false for one that can't be read.
func codexLastTurn(path string) (t codexTurnEnd, ok bool) {
	fi, err := tccPermGuard.stat(path)
	if err != nil {
		return t, false
	}
	codexTurns.Lock()
	t, ok = codexTurns.m[path]
	codexTurns.Unlock()
	if ok && t.size == fi.Size() && t.mod.Equal(fi.ModTime()) {
		return t, true
	}
	f, err := tccPermGuard.open(path)
	if err != nil {
		return codexTurnEnd{}, false
	}
	defer f.Close()
	t = codexTurnEnd{size: fi.Size(), mod: fi.ModTime()}
	t.open, t.ended, t.aborted, t.failed = lastTurnOpen(f, fi.Size())
	codexTurns.Lock()
	defer codexTurns.Unlock()
	if len(codexTurns.m) >= 256 {
		clear(codexTurns.m)
	}
	codexTurns.m[path] = t
	return t, true
}

// codexTurnFailure is the error a resting Codex rollout's last turn ended on,
// "" for a clean end.
func codexTurnFailure(path string) string {
	t, _ := codexLastTurn(path)
	return t.failed
}

// The Codex App's local message bus: its windows ask each other to run a turn
// in a thread one of them owns; Calico joins as one more client. Frames are a
// 4-byte little-endian length and a JSON object; each request carries the
// version the App expects for its method.
func (s *Server) codexAppSock() string { return filepath.Join(s.codexHome(), "ipc", "ipc.sock") }

func (s *Server) codexAppUp() bool {
	sock := s.codexAppSock()
	if tccPermGuard.isDenied(sock) {
		return false
	}
	c, err := net.DialTimeout("unix", sock, 300*time.Millisecond)
	if err != nil {
		if isPermError(err) {
			tccPermGuard.markDenied(sock, err)
		}
		return false
	}
	c.Close()
	return true
}

var codexAppVersions = map[string]int{"thread-owner-discovery": 1, "thread-follower-start-turn": 2, "thread-follower-steer-turn": 1}

type codexAppFrame struct {
	Type            string          `json:"type"`
	RequestID       string          `json:"requestId,omitempty"`
	Method          string          `json:"method,omitempty"`
	ResultType      string          `json:"resultType,omitempty"`
	Error           string          `json:"error,omitempty"`
	HandledByClient string          `json:"handledByClientId,omitempty"`
	Params          any             `json:"params,omitempty"`
	Version         int             `json:"version,omitempty"`
	TargetClientID  string          `json:"targetClientId,omitempty"`
	Response        any             `json:"response,omitempty"`
	Result          json.RawMessage `json:"result,omitempty"`
}

type codexApp struct{ conn net.Conn }

func (c *codexApp) write(f codexAppFrame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	buf := make([]byte, 4+len(b))
	binary.LittleEndian.PutUint32(buf, uint32(len(b)))
	copy(buf[4:], b)
	_, err = c.conn.Write(buf)
	return err
}

func (c *codexApp) read() (codexAppFrame, error) {
	var f codexAppFrame
	var head [4]byte
	if _, err := io.ReadFull(c.conn, head[:]); err != nil {
		return f, err
	}
	n := binary.LittleEndian.Uint32(head[:])
	if n == 0 || n > 64<<20 {
		return f, fmt.Errorf("Codex App 消息格式不对（%d 字节）", n)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(c.conn, b); err != nil {
		return f, err
	}
	return f, json.Unmarshal(b, &f)
}

// request sends one request and waits for its answer. When the bus asks
// whether Calico handles someone else's request, it says no at once.
func (c *codexApp) request(method string, params any, target string) (codexAppFrame, error) {
	id := uuid4()
	if err := c.write(codexAppFrame{Type: "request", RequestID: id, Method: method, Params: params, Version: codexAppVersions[method], TargetClientID: target}); err != nil {
		return codexAppFrame{}, err
	}
	for {
		f, err := c.read()
		if err != nil {
			return f, err
		}
		switch f.Type {
		case "client-discovery-request":
			if err := c.write(codexAppFrame{Type: "client-discovery-response", RequestID: f.RequestID, Response: map[string]any{"canHandle": false}}); err != nil {
				return f, err
			}
		case "response":
			if f.RequestID != id {
				continue
			}
			if f.ResultType != "success" {
				return f, fmt.Errorf("Codex App %s: %s", method, f.Error)
			}
			return f, nil
		}
	}
}

var errCodexNotLoaded = errors.New("Codex App 没能打开这个对话：在电脑上的 Codex App 里点开它一次再发")

func (c *codexApp) owner(thread string) (string, error) {
	f, err := c.request("thread-owner-discovery", map[string]any{"hostId": "local", "conversationId": thread}, "")
	if err == nil && f.HandledByClient == "" {
		err = errCodexNotLoaded
	}
	return f.HandledByClient, err
}

// codexAppSend runs a turn in the App window that owns the thread. A thread
// the App has not loaded is opened in it first (the App comes forward).
func (s *Server) codexAppSend(ctx context.Context, thread, text string) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", s.codexAppSock())
	if err != nil {
		return errors.New("连不上电脑上的 Codex App：它可能没有打开")
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	c := &codexApp{conn: conn}
	if _, err := c.request("initialize", map[string]any{"clientType": "calico"}, ""); err != nil {
		return err
	}
	owner, err := c.owner(thread)
	if err != nil && exec.Command("open", "codex://threads/"+thread).Run() == nil {
		for deadline := time.Now().Add(30 * time.Second); err != nil && time.Now().Before(deadline) && ctx.Err() == nil; {
			time.Sleep(time.Second)
			owner, err = c.owner(thread)
		}
	}
	if err != nil {
		return errCodexNotLoaded
	}
	turn := map[string]any{
		"conversationId": thread,
		"turnStart": map[string]any{
			"request": map[string]any{"threadId": thread, "clientUserMessageId": uuid4(), "input": []map[string]any{{"type": "text", "text": text, "text_elements": []any{}}}},
			"context": map[string]any{},
		},
	}
	opSending(ctx)
	_, err = c.request("thread-follower-start-turn", turn, owner)
	forgetDesktopRows()
	return err
}

// ---------------------------------------------------------------- Antigravity

// agyDesktopRows reads the app's top-level conversations from its index,
// newest first: modified after since, at most limit (negative: all). nil:
// the index is there but could not be read; read, or with no app here, never nil.
func (s *Server) agyDesktopRows(since time.Time, limit int) []desktopRow {
	root := filepath.Join(s.home, ".gemini", "antigravity")
	path := filepath.Join(root, "conversation_summaries.db")
	switch ok, absent := probeIndex(path); {
	case absent:
		return []desktopRow{}
	case !ok:
		return nil
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(2000)")
	if err != nil {
		return nil
	}
	defer db.Close()
	// not_fully_idle: the turn is over but the agent will be back on its own
	// (it set a timer, or a command runs in the background).
	cols := agySummaryColumns(db)
	q := `SELECT conversation_id, COALESCE(title, ''), COALESCE(preview, ''), COALESCE(workspace_uris, ''), status, not_fully_idle, last_modified_time, last_user_input_time
		FROM conversation_summaries WHERE last_modified_time > ?` + agyTopLevelWhere(cols) + `
		ORDER BY last_modified_time DESC LIMIT ?`
	res, err := db.Query(q, since.UTC().Format("2006-01-02 15:04:05"), limit)
	if err != nil {
		return nil
	}
	defer res.Close()
	rows := []desktopRow{}
	for res.Next() {
		var id, title, preview, uris, status string
		var notIdle bool
		var mod, input any
		if res.Scan(&id, &title, &preview, &uris, &status, &notIdle, &mod, &input) != nil {
			return nil // a row unread: the index is not read whole
		}
		if title == "" {
			title = preview
		}
		var ws []string
		json.Unmarshal([]byte(uris), &ws)
		cwd := ""
		if len(ws) > 0 {
			cwd = fileURIToPath(ws[0])
		}
		d := desktopRow{id: "ag-" + id, kind: "agy", app: appAgy, session: id, title: messageTitle(title), cwd: cwd,
			created: sqlTime(input), updated: sqlTime(mod), running: status == "CASCADE_RUN_STATUS_RUNNING"}
		d.waiting = !d.running && notIdle
		if f := filepath.Join(root, "brain", id, ".system_generated", "logs", "transcript.jsonl"); tccPermGuard.isFile(f) {
			d.path, d.format = f, "agy"
		}
		rows = append(rows, d)
	}
	if res.Err() != nil {
		return nil
	}
	return rows
}

// sqlTime reads a datetime column, which the driver may hand back as a time or as text.
func sqlTime(v any) time.Time {
	switch t := v.(type) {
	case time.Time:
		return t
	case string:
		for _, layout := range []string{"2006-01-02 15:04:05.999999999-07:00", "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05"} {
			if p, err := time.Parse(layout, t); err == nil {
				return p
			}
		}
	}
	return time.Time{}
}

// leadingTag is a block of context a tool put before the message itself
// (<persona-context>…</persona-context> and the like).
var leadingTag = regexp.MustCompile(`(?s)^\s*<([A-Za-z][\w:-]*)[^>]*>.*?</([A-Za-z][\w:-]*)>`)

// messageTitle is a conversation's title as one short line, without the context
// blocks some tools put before the message.
var imageMark = regexp.MustCompile(`\[image(:[^\]\s]*)?\]\s*`)

func messageTitle(t string) string {
	t = imageMark.ReplaceAllString(t, "") // a picture says nothing as a title
	for i := 0; i < 4; i++ {
		m := leadingTag.FindStringSubmatchIndex(t)
		if m == nil || t[m[2]:m[3]] != t[m[4]:m[5]] {
			break
		}
		t = t[m[1]:]
	}
	return clip(oneLine(t), 80)
}

// codexDaemonHas: Codex's shared background service has the thread loaded.
func (s *Server) codexDaemonHas(thread string) bool {
	ids, err := s.codexLoaded()
	return err == nil && ids[thread]
}

const appCodexRemote = "Codex App（远程）"

// claudeCodeOriginator stamps the threads Claude Code's Codex plugin runs on
// the shared service as its own steps ("Codex Companion Task: …", a review),
// named or not: never a conversation to list, nor a pane's to guess.
const claudeCodeOriginator = "Claude Code"

func isCodexApp(app string) bool { return app == appCodex || app == appCodexRemote }

// codexClient names what started a "vscode" thread: the Codex App, or another
// program driving Codex's app-server.
func codexClient(originator, cwd string) string {
	// The Mac's shared Codex service stamps every thread it runs with the
	// program that started the service, so "persona" says nothing about who
	// asked: these are the App's.
	if originator == "persona" {
		originator = ""
	}
	switch originator {
	case "", "Codex Desktop", "codex_work_desktop":
		if runtime.GOOS != "darwin" {
			return appCodexRemote // the App on another computer opened it here over SSH
		}
		return appCodex
	case "codex-tui":
		return "Codex 终端"
	}
	return originator + "（Codex）"
}
