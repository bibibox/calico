package calico

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Antigravity does not tell herdr which conversation a pane is running, so we
// pair them ourselves. Showing the wrong conversation would leak an unrelated
// session (or a child subagent transcript) into this pane, so a candidate must
// be provably this pane's:
//
//   - Calico itself started the pane with --conversation/--resume <id>; or
//   - agy's own index (conversation_summaries.db) lists the pane's cwd as a
//     top-level (non-subagent, non-killed) conversation's workspace (after
//     resolving symlinks), the transcript's first entry is not a subagent
//     SYSTEM_MESSAGE and does not belong to another Calico worker/router, and
//     the conversation was born after the agent started (or within the last few
//     hours).
//
// Each transcript is claimed by at most one pane.

var agyIndex struct {
	sync.Mutex
	root string
	at   time.Time
	ws   map[string][]string // top-level conversation id → workspace paths
}

func forgetAgyIndex() {
	agyIndex.Lock()
	agyIndex.root = ""
	agyIndex.at = time.Time{}
	agyIndex.ws = nil
	agyIndex.Unlock()
}

type agyMeta struct {
	born        time.Time
	subagent    bool
	maker       string // the conversation that made it, for a subagent
	workerName  string
	isRouter    bool
	firstPrompt string
	parsed      bool
}

var (
	// agyWorkerLineRe matches the legacy role-override brief first line.
	agyWorkerLineRe = regexp.MustCompile(`You are worker "([^"]+)", managed by Calico`)
	// agyWorkerBriefRe matches the task-first brief's collaboration footer,
	// which carries the same immutable worker identity.
	agyWorkerBriefRe = regexp.MustCompile(`Local collaboration notes for worker "([^"]+)"`)
)

// agyMetas keeps what parseAgyMetaFile read from each file, for as long as the file stays as it was: the sidebar's
// list asks for every conversation of the week every few seconds.
var agyMetas struct {
	sync.Mutex
	m map[string]agyMetaOf
}

type agyMetaOf struct {
	file fs.FileInfo
	meta agyMeta
}

// ponytail: past this many files it starts over; an LRU once someone has more.
const agyMetasMax = 4096

func parseAgyMetaFile(path string) agyMeta {
	fi, err := os.Stat(path)
	if err != nil {
		return agyMeta{}
	}
	agyMetas.Lock()
	was, ok := agyMetas.m[path]
	agyMetas.Unlock()
	if ok && os.SameFile(fi, was.file) && fi.Size() == was.file.Size() && fi.ModTime().Equal(was.file.ModTime()) {
		return was.meta
	}
	meta := readAgyMetaFile(path)
	if !meta.parsed {
		return meta // it may be there, or readable, next time
	}
	agyMetas.Lock()
	defer agyMetas.Unlock()
	if agyMetas.m == nil || len(agyMetas.m) >= agyMetasMax {
		agyMetas.m = map[string]agyMetaOf{}
	}
	agyMetas.m[path] = agyMetaOf{fi, meta}
	return meta
}

func readAgyMetaFile(path string) agyMeta {
	f, err := os.Open(path)
	if err != nil {
		return agyMeta{}
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	line, err := r.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return agyMeta{}
	}
	var e struct {
		Type      string `json:"type"`
		Source    string `json:"source"`
		CreatedAt string `json:"created_at"`
		Content   string `json:"content"`
	}
	if json.Unmarshal(line, &e) != nil {
		return agyMeta{}
	}
	m := agyMeta{parsed: true}
	if t, ok := parseRFC3339Any(e.CreatedAt); ok {
		m.born = t
	}
	if e.Type == "SYSTEM_MESSAGE" || (e.Source == "SYSTEM" && e.Type != "" && e.Type != "USER_INPUT") {
		m.subagent = true
		if by := agyMessageRe.FindStringSubmatch(e.Content); by != nil {
			m.maker = by[1]
		}
	}
	if match := agyWorkerLineRe.FindStringSubmatch(e.Content); match != nil {
		m.workerName = match[1]
	} else if match := agyWorkerBriefRe.FindStringSubmatch(e.Content); match != nil {
		m.workerName = match[1]
	}
	if strings.Contains(e.Content, "[calico] Session start.") {
		m.isRouter = true
	}
	if !m.subagent && (e.Type == "USER_INPUT" || e.Type == "") && e.Content != "" {
		text := e.Content
		if um := agyRequestRe.FindStringSubmatch(text); um != nil {
			text = um[1]
		} else if noise(text) {
			text = ""
		}
		m.firstPrompt = strings.TrimSpace(text)
	}
	return m
}

// agyTranscriptMeta reads only the first line of an Antigravity transcript to
// recover its immutable creation timestamp (dir mtime mutates on Linux whenever
// artifacts are saved in brain/<id>/), detect subagent transcripts started by a
// parent SYSTEM_MESSAGE, and identify Calico worker/router prompts. When
// transcript_full.jsonl sits next to transcript.jsonl, it is preferred so long
// briefs truncated in transcript.jsonl keep their full body and worker footer.
func agyTranscriptMeta(path string) agyMeta {
	if strings.HasSuffix(path, "transcript.jsonl") {
		full := strings.TrimSuffix(path, "transcript.jsonl") + "transcript_full.jsonl"
		if full != path && isFile(full) {
			if m := parseAgyMetaFile(full); m.parsed {
				return m
			}
		}
	}
	return parseAgyMetaFile(path)
}

// agySummaryColumns inspects conversation_summaries columns so queries work
// across Antigravity versions (older schemas may omit parent_conversation_id or
// agent_name).
func agySummaryColumns(db *sql.DB) map[string]bool {
	cols := map[string]bool{}
	rows, err := db.Query(`PRAGMA table_info(conversation_summaries)`)
	if err != nil {
		return cols
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var dflt sql.NullString
		if rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk) == nil {
			cols[name] = true
		}
	}
	return cols
}

func agyTopLevelWhere(cols map[string]bool) string {
	var parts []string
	if cols["nesting_depth"] {
		parts = append(parts, "COALESCE(nesting_depth, 0) = 0")
	}
	if cols["killed"] {
		parts = append(parts, "COALESCE(killed, 0) = 0")
	}
	if cols["parent_conversation_id"] {
		parts = append(parts, "COALESCE(parent_conversation_id, '') = ''")
	}
	if cols["agent_name"] {
		parts = append(parts, "COALESCE(agent_name, '') = ''")
	}
	if len(parts) == 0 {
		return ""
	}
	return " AND " + strings.Join(parts, " AND ")
}

func (s *Server) paneName(pane string) string {
	if s == nil || pane == "" {
		return ""
	}
	if s.herdr != nil {
		if n := s.herdr.Name(pane); n != "" {
			return n
		}
	}
	s.startMu.Lock()
	defer s.startMu.Unlock()
	return s.observedNames[pane]
}

// agyPaneSessions remembers the conversation id Calico explicitly passed to
// `agy --conversation <id>` (e.g., when taking over an idle Antigravity app
// session or resuming from history) so the pane maps directly to its transcript
// even when the conversation is older than the pane or lives in the app dir.
var agyPaneSessions = struct {
	sync.Mutex
	m map[string]string // pane id → conversation id
}{m: map[string]string{}}

func (s *Server) rememberAgySession(pane, session string) {
	if pane == "" || session == "" {
		return
	}
	agyPaneSessions.Lock()
	agyPaneSessions.m[pane] = session
	agyPaneSessions.Unlock()
}

func forgetAgySession(pane string) {
	agyPaneSessions.Lock()
	delete(agyPaneSessions.m, pane)
	agyPaneSessions.Unlock()
}

func agySessionForPane(pane string) string {
	if pane == "" {
		return ""
	}
	agyPaneSessions.Lock()
	defer agyPaneSessions.Unlock()
	return agyPaneSessions.m[pane]
}

// normPath canonicalizes a filesystem path, resolving symlinks when possible
// so e.g. /home/<user>/... and /data/home/<user>/... compare equal. On macOS
// without Full Disk Access, TCC-protected paths (such as ~/Documents, ~/Desktop,
// ~/Downloads, ~/Library/Containers) stay lexically normalized so background
// matching never triggers a TCC prompt via EvalSymlinks.
func normPath(p string) string {
	return normPathForHome("", p)
}

func normPathForHome(home, p string) string {
	if p == "" {
		return ""
	}
	p = filepath.Clean(p)
	if !shouldSkipMacOSBackgroundPath(home, p) {
		if r, err := tccPermGuard.evalSymlinks(p); err == nil && r != "" {
			p = r
		}
	}
	return strings.TrimSuffix(p, string(filepath.Separator))
}

func fileURIToPath(raw string) string {
	if strings.HasPrefix(raw, "file://") {
		if u, err := url.Parse(raw); err == nil && u.Path != "" {
			if p, err := url.PathUnescape(u.Path); err == nil {
				return strings.TrimSuffix(p, "/")
			}
			return strings.TrimSuffix(u.Path, "/")
		}
		raw = strings.TrimPrefix(raw, "file://")
	}
	return strings.TrimSuffix(raw, "/")
}

// agyConversationArg extracts the conversation id from agy CLI arguments
// (--conversation, --resume, -r, and legacy -c when followed by an id).
func agyConversationArg(args []string) string {
	for i, a := range args {
		switch {
		case a == "--conversation" || a == "--resume" || a == "-r" || a == "-c":
			if i+1 < len(args) && conversationRe.MatchString(args[i+1]) {
				return args[i+1]
			}
		case strings.HasPrefix(a, "--conversation="):
			if v := strings.TrimPrefix(a, "--conversation="); conversationRe.MatchString(v) {
				return v
			}
		case strings.HasPrefix(a, "--resume="):
			if v := strings.TrimPrefix(a, "--resume="); conversationRe.MatchString(v) {
				return v
			}
		case strings.HasPrefix(a, "-r="):
			if v := strings.TrimPrefix(a, "-r="); conversationRe.MatchString(v) {
				return v
			}
		}
	}
	return ""
}

func agyWorkspaces(root string) map[string][]string {
	agyIndex.Lock()
	defer agyIndex.Unlock()
	if agyIndex.root == root && time.Since(agyIndex.at) < 3*time.Second && agyIndex.ws != nil {
		return agyIndex.ws
	}
	agyIndex.root, agyIndex.at = root, time.Now()
	m := map[string][]string{}
	path := filepath.Join(root, "conversation_summaries.db")
	if !tccPermGuard.probeFile(path) {
		agyIndex.ws = m
		return m
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(2000)")
	if err != nil {
		agyIndex.ws = m
		return m
	}
	defer db.Close()
	cols := agySummaryColumns(db)
	q := `SELECT conversation_id, workspace_uris FROM conversation_summaries WHERE (last_modified_time > ? OR last_modified_time < '0002')` + agyTopLevelWhere(cols)
	rows, err := db.Query(q, time.Now().Add(-48*time.Hour).UTC().Format("2006-01-02 15:04:05"))
	if err != nil {
		agyIndex.ws = m
		return m
	}
	defer rows.Close()
	for rows.Next() {
		var id, raw string
		if rows.Scan(&id, &raw) != nil {
			continue
		}
		var uris []string
		json.Unmarshal([]byte(raw), &uris)
		for _, u := range uris {
			m[id] = append(m[id], fileURIToPath(u))
		}
	}
	agyIndex.ws = m
	return m
}

func (s *Server) agyTranscriptByID(brain, id string) string {
	if id == "" {
		return ""
	}
	if p := agyLogIn(brain, id); p != "" {
		return p
	}
	return agyLogIn(filepath.Join(s.home, ".gemini", "antigravity", "brain"), id)
}

// agyLogIn is the log of conversation id among those in brain, "" while it has none.
func agyLogIn(brain, id string) string {
	logsDir := filepath.Join(brain, id, ".system_generated", "logs")
	for _, n := range []string{"transcript.jsonl", "transcript_full.jsonl"} {
		if p := filepath.Join(logsDir, n); tccPermGuard.isFile(p) {
			return p
		}
	}
	return ""
}

// agySessionIDFromPath extracts the conversation ID from an Antigravity
// transcript path (.../brain/<id>/.system_generated/logs/transcript[_full].jsonl).
func agySessionIDFromPath(path string) string {
	if path == "" {
		return ""
	}
	base := filepath.Base(path)
	if base != "transcript.jsonl" && base != "transcript_full.jsonl" {
		return ""
	}
	id := filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path))))
	if conversationRe.MatchString(id) {
		return id
	}
	return ""
}

// readLastNonEmptyLine reads only the tail of path to extract its last
// non-empty line without loading multi-megabyte transcripts into memory.
func readLastNonEmptyLine(path string) ([]byte, time.Time, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, time.Time{}, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		return nil, time.Time{}, false
	}
	size := fi.Size()
	const (
		initChunk = 64 << 10
		maxChunk  = 4 << 20
	)
	for chunk := int64(initChunk); ; chunk *= 4 {
		start := size - chunk
		if start < 0 {
			start = 0
		}
		buf := make([]byte, size-start)
		n, rerr := f.ReadAt(buf, start)
		if n <= 0 && rerr != nil {
			return nil, time.Time{}, false
		}
		buf = bytes.TrimRight(buf[:n], " \t\r\n")
		if len(buf) == 0 {
			if start == 0 || chunk >= maxChunk {
				return nil, time.Time{}, false
			}
			continue
		}
		if nl := bytes.LastIndexByte(buf, '\n'); nl >= 0 {
			return bytes.TrimSpace(buf[nl+1:]), fi.ModTime(), true
		}
		if start == 0 {
			return bytes.TrimSpace(buf), fi.ModTime(), true
		}
		if chunk >= maxChunk {
			return nil, time.Time{}, false
		}
	}
}

// agyPostReportReplyState inspects the last line of an Antigravity transcript
// to report whether the worker has already flushed its closing post-report
// PLANNER_RESPONSE (settled) or is still sitting right after a tool call or
// tool result while its closing reply streams (pending).
func agyPostReportReplyState(path string, reportAt time.Time) (settled, pending bool) {
	if path == "" {
		return false, false
	}
	path = resolveTranscriptPath(path, "agy")
	line, modTime, ok := readLastNonEmptyLine(path)
	if !ok || len(line) == 0 {
		return false, false
	}
	var e struct {
		Type      string            `json:"type"`
		Status    string            `json:"status"`
		CreatedAt string            `json:"created_at"`
		ToolCalls []json.RawMessage `json:"tool_calls"`
	}
	if json.Unmarshal(line, &e) != nil {
		return false, false
	}
	switch e.Type {
	case "PLANNER_RESPONSE":
		if len(e.ToolCalls) > 0 {
			return false, true
		}
		switch strings.ToUpper(strings.TrimSpace(e.Status)) {
		case "RUNNING", "IN_PROGRESS", "PENDING":
			return false, true
		}
		// Antigravity formats created_at at whole-second precision while reportAt
		// has sub-second precision, so allow a small rounding window.
		fresh := reportAt.IsZero() || !modTime.Before(reportAt.Add(-1*time.Second))
		if !fresh {
			if ts, ok := parseRFC3339Any(e.CreatedAt); ok && !ts.Before(reportAt.Add(-2*time.Second)) {
				fresh = true
			}
		}
		if fresh {
			return true, false
		}
		return false, false
	case "GENERIC", "USER_INPUT":
		return false, true
	case "ERROR_MESSAGE":
		return true, false
	}
	return false, false
}

func isAgyTranscriptPath(p string) bool {
	base := filepath.Base(p)
	return base == "transcript.jsonl" || base == "transcript_full.jsonl"
}

func (s *Server) guessAgy(brain, pane, cwd string) string {
	if sess := s.boundSessionFor("agy", pane); sess != "" {
		if p := s.agyTranscriptByID(brain, sess); p != "" {
			claimTranscript(p, pane)
			return p
		}
		// Explicitly bound session (--conversation/--resume) not on disk yet:
		// never fall through and steal an unrelated conversation.
		return ""
	}
	pane, _ = split(pane)
	if pane == "" {
		return ""
	}
	since, known := s.startedAt(pane)
	wantName := s.paneName(pane)
	expectedPrompt := s.expectedPromptFor(pane, wantName)
	excluded := s.collectExcludedSessions("agy", pane)

	snap := takeClaimedSnapshot(pane, isAgyTranscriptPath)
	if existing := snap.existingOwnedFile(); existing != "" {
		return existing
	}
	if cwd == "" || brain == "" {
		return ""
	}
	if !tccPermGuard.isDir(brain) {
		return ""
	}
	cwd = normPathForHome(s.home, cwd)
	cutoff6h := time.Now().Add(-6 * time.Hour)
	modFloor := cutoff6h
	if known {
		modFloor = since.Truncate(time.Second)
	}
	index := agyWorkspaces(filepath.Dir(brain))

	type cand struct {
		path        string
		born        time.Time
		mod         time.Time
		exact       bool
		promptScore int
	}
	var cs []cand
	for sid, wss := range index {
		if excluded[sid] {
			continue
		}
		match := false
		for _, w := range wss {
			if normPathForHome(s.home, w) == cwd {
				match = true
				break
			}
		}
		if !match {
			continue
		}
		f := filepath.Join(brain, sid, ".system_generated", "logs", "transcript.jsonl")
		if snap.isClaimedByOther(f) {
			continue
		}
		fi, err := tccPermGuard.stat(f)
		if err != nil {
			if isPermError(err) {
				tccPermGuard.markDenied(brain, err)
				break
			}
			continue
		}
		if !fi.Mode().IsRegular() || fi.Size() == 0 || fi.ModTime().Before(modFloor) {
			continue
		}
		meta := agyTranscriptMeta(f)
		// Never pair an unparseable or child subagent transcript with a parent pane.
		if !meta.parsed || meta.subagent {
			continue
		}
		// Prevent cross-talk between sibling Calico workers (or router) running
		// concurrently in the same cwd.
		if wantName != "" {
			if meta.workerName != "" && meta.workerName != wantName {
				continue
			}
			if meta.isRouter && wantName != routerName {
				continue
			}
			if wantName == routerName && meta.workerName != "" {
				continue
			}
		}
		pm := 0
		if expectedPrompt != "" {
			if meta.firstPrompt == "" {
				continue
			}
			pm = promptMatch(expectedPrompt, meta.firstPrompt)
			if pm < 0 {
				continue
			}
		}
		born := meta.born
		if born.IsZero() {
			// Never fall back to brain/<id>/ dir mtime (it mutates on artifact writes).
			if bt := birthTime(fi); !bt.IsZero() {
				born = bt
			} else {
				born = fi.ModTime()
			}
		}
		if known {
			if bornBeforeStart(born, since) {
				continue
			}
		} else if born.Before(cutoff6h) {
			continue
		}
		exact := wantName != "" && (meta.workerName == wantName || (wantName == routerName && meta.isRouter))
		cs = append(cs, cand{path: f, born: born, mod: fi.ModTime(), exact: exact, promptScore: pm})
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
			if !cs[i].mod.Equal(cs[j].mod) {
				return cs[i].mod.After(cs[j].mod)
			}
			return cs[i].path < cs[j].path
		}
		// Unknown start time (e.g. non-Calico agent): prefer the most recently active.
		if !cs[i].mod.Equal(cs[j].mod) {
			return cs[i].mod.After(cs[j].mod)
		}
		if !cs[i].born.Equal(cs[j].born) {
			return cs[i].born.After(cs[j].born)
		}
		return cs[i].path < cs[j].path
	})
	paths := make([]string, len(cs))
	for i, c := range cs {
		paths[i] = c.path
	}
	return claimBestCandidate(pane, isAgyTranscriptPath, paths, snap)
}

// agyCLIHome is where the agy CLI keeps its conversations. The desktop app
// keeps its own in ~/.gemini/antigravity (desktop.go); the CLI, in a
// terminal or a herdr pane, uses antigravity-cli (older ones used the app's).
func (s *Server) agyCLIHome() string {
	if d := filepath.Join(s.home, ".gemini", "antigravity-cli"); isDir(d) {
		return d
	}
	return filepath.Join(s.home, ".gemini", "antigravity")
}

// Only resume in a local workspace. A file URI for another host may have
// the same path as an unrelated directory on this computer.
func agyCLIWorkspace(raw string) string {
	if filepath.IsAbs(raw) {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" || u.User != nil ||
		(u.Host != "" && !strings.EqualFold(u.Host, "localhost")) || !filepath.IsAbs(u.Path) {
		return ""
	}
	return u.Path
}

func (s *Server) agyCLIResumeData(id string) bool {
	base := filepath.Join(s.home, ".gemini", "antigravity-cli", "conversations", id)
	return isFile(base+".db") || isFile(base+".pb")
}

// recentAgyCLI are the sidebar's: the newest desktopMax of the week.
func (s *Server) recentAgyCLI() []desktopRow {
	return s.agyCLIRows(time.Now().Add(-desktopWindow), desktopMax)
}

// agyCLIRows are the CLI's top-level conversations, newest first: active after
// since, at most limit (negative: all). They are dated by transcript activity
// because early CLI sessions can have zero timestamps in the summary index,
// even after the first user message. nil: its folder or index is there but
// could not be read; read, or with no CLI here, never nil.
func (s *Server) agyCLIRows(since time.Time, limit int) []desktopRow {
	root := filepath.Join(s.home, ".gemini", "antigravity-cli")
	brain := filepath.Join(root, "brain")
	entries, err := tccPermGuard.readDir(brain)
	if errors.Is(err, fs.ErrNotExist) {
		return []desktopRow{}
	}
	if err != nil {
		return nil
	}
	var candidates []desktopRow
	for _, entry := range entries {
		id := entry.Name()
		if !entry.IsDir() || !conversationRe.MatchString(id) {
			continue
		}
		logsDir := filepath.Join(brain, id, ".system_generated", "logs")
		path := filepath.Join(logsDir, "transcript.jsonl")
		info, err := tccPermGuard.stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			full := filepath.Join(logsDir, "transcript_full.jsonl")
			if fi, ferr := tccPermGuard.stat(full); ferr == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
				path, info, err = full, fi, nil
			}
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.ModTime().Before(since) {
			continue
		}
		candidates = append(candidates, desktopRow{id: "ag-cli-" + id, session: id, kind: "agy", app: appAgyCLI,
			path: path, format: "agy", updated: info.ModTime()})
	}
	rows := []desktopRow{}
	if len(candidates) == 0 {
		return rows
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].updated.After(candidates[j].updated) })
	var meta *sql.Stmt
	index := filepath.Join(root, "conversation_summaries.db")
	switch ok, absent := probeIndex(index); {
	case !ok && !absent:
		return nil
	case ok:
		db, err := sql.Open("sqlite", "file:"+index+"?mode=ro&_pragma=busy_timeout(2000)")
		if err != nil {
			return nil
		}
		defer db.Close()
		cols := agySummaryColumns(db)
		parentExpr := "''"
		if cols["parent_conversation_id"] {
			parentExpr = "COALESCE(parent_conversation_id, '')"
		}
		agentExpr := "''"
		if cols["agent_name"] {
			agentExpr = "COALESCE(agent_name, '')"
		}
		meta, err = db.Prepare(`SELECT title, preview, workspace_uris, COALESCE(nesting_depth, 0), COALESCE(killed, 0), ` + parentExpr + `, ` + agentExpr + `
			FROM conversation_summaries WHERE conversation_id = ?`)
		if err != nil {
			return nil
		}
		defer meta.Close()
	}
	for _, d := range candidates {
		if agyTranscriptMeta(d.path).subagent {
			continue
		}
		if meta != nil {
			var title, preview, raw, parentID, agentName sql.NullString
			var depth, killed int
			err := meta.QueryRow(d.session).Scan(&title, &preview, &raw, &depth, &killed, &parentID, &agentName)
			if err != nil && err != sql.ErrNoRows {
				return nil // the index is not read whole
			}
			if depth != 0 || killed != 0 || parentID.String != "" || agentName.String != "" {
				continue
			}
			d.title = messageTitle(title.String)
			var uris []string
			if json.Unmarshal([]byte(raw.String), &uris) == nil && len(uris) > 0 {
				d.cwd = agyCLIWorkspace(uris[0])
			}
			if d.title == "" {
				d.title = messageTitle(preview.String)
			}
		}
		if d.title == "" {
			d.title = firstUserLine(d.path, d.format)
		}
		rows = append(rows, d)
		if len(rows) == limit {
			break
		}
	}
	return rows
}
