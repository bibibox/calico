package calico

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// A session's sub-agents, and theirs, for what is beside its chat to show (chat_overview.go) and its
// drawer to read. Claude Code keeps each in <session>/subagents/agent-<id>.jsonl, described by the
// .meta.json beside it, which names the call that made it. A Codex child is a rollout of its own whose
// session_meta names the parent thread and its task path; it opens with a copy of its parent's history,
// its own part starting at subagent_history_start_ordinal. Antigravity's are in agy_subagents.go.

type subagentRow struct {
	ID         string `json:"id"`                   // Claude's agent id, a Codex child's thread id, an Antigravity one's conversation id
	Name       string `json:"name"`                 // what it was asked to do: its description, a Codex child's task name, an Antigravity one's role
	Type       string `json:"type,omitempty"`       // its agent type; a Codex child's role, else its nickname
	Status     string `json:"status"`               // running | done | error | stopped
	Background bool   `json:"background,omitempty"` // launched to run on its own
	StartedAt  int64  `json:"started_at,omitempty"` // Unix ms
	ChangedAt  int64  `json:"changed_at,omitempty"` // Unix ms, its latest state change: launched or resumed while it runs, else its finish
	Call       string `json:"call,omitempty"`       // the step id of the call that made it, in the parent's chat
	Turn       string `json:"turn,omitempty"`       // the turn that call is in
	At         int64  `json:"at,omitempty"`         // where that turn's lines start: a jump back reads from there
	CallAt     int64  `json:"call_at,omitempty"`    // the call itself can be several pages into a long turn
	Parent     string `json:"parent,omitempty"`     // the sub-agent that made it; the session's own has none, and only it a call here

	Doing  *agentDoing `json:"doing,omitempty"`  // while it runs (subagent_live.go)
	Answer string      `json:"answer,omitempty"` // once done: how what it answered opens
	path   string      // a Codex child's task path
	since  int64       // when its latest run that said anything began, Unix ms: an Antigravity one's, whose log does not show it
}

// agentState is where a Claude sub-agent stands by its log's events so far (the reader's onTask), the
// latest winning: its status, since when, and the call that started its latest run (its launch, or the
// SendMessage that resumed it).
type agentState struct {
	status string
	at     int64
	run    string
	last   int64 // the latest event told of it, whatever it changed
}

// foldAgent takes in a sub-agent's state change. A launch or resume starts a run, from then. A notice of a
// run before the latest (naming another call; or, naming none, sent before the latest resume) only ends
// that run, never the one going now; one saying it waits on its own background work keeps its run's start.
func foldAgent(agents map[string]agentState, ev taskEvent) {
	a, seen := agents[ev.id]
	last := max(a.last, ev.at)
	switch {
	case !ev.notice && ev.status == "running":
		a = agentState{status: "running", at: ev.at, run: ev.run}
	case ev.notice && seen && a.run != "" && (ev.run != "" && ev.run != a.run || ev.run == "" && ev.at < a.at):
	case seen && ev.status == a.status: // so already: since when stands (waiting on its own work, a finish told again)
	default:
		a = agentState{status: ev.status, at: ev.at, run: a.run}
	}
	a.last = last
	agents[ev.id] = a
}

// subagentsOf lists the sub-agents of the session logged at path, and theirs, running ones first, then by their
// latest state change, newest first; calls are the sub-agent calls its log and theirs have made so far, as read,
// agents where the events left each Claude one.
func subagentsOf(path, format string, calls []*Message, agents map[string]agentState) []subagentRow {
	var rows []subagentRow
	switch format {
	case "claude":
		rows = claudeSubagents(path, calls, agents)
	case "codex":
		rows = codexSubagents(path, calls)
	case "agy":
		rows = agySubagents(path, calls)
	}
	slices.SortStableFunc(rows, func(a, b subagentRow) int {
		if ra, rb := a.Status == "running", b.Status == "running"; ra != rb {
			if ra {
				return -1
			}
			return 1
		}
		return cmp.Compare(orZero(b.ChangedAt, b.StartedAt), orZero(a.ChangedAt, a.StartedAt))
	})
	return rows
}

func orZero(a, b int64) int64 {
	if a != 0 {
		return a
	}
	return b
}

// subagentsSig changes when a row the card shows does.
func subagentsSig(rows []subagentRow) string {
	h := fnv.New64a()
	for _, r := range rows {
		fmt.Fprintf(h, "%s|%s|%s|%s|%s|%t|%d|%d|%s|%d|%d|%s|%s\n", r.ID, r.Name, r.Type, r.Status, r.Call, r.Background, r.StartedAt, r.ChangedAt, r.Turn, r.At, r.CallAt, r.Parent, r.Answer)
		if r.Doing != nil {
			fmt.Fprintf(h, "%s|%s\n", r.Doing.Category, r.Doing.What)
		}
	}
	return strconv.FormatUint(h.Sum64(), 36)
}

// placeCall fills in where the call that made it is, and its status as the parent's log has it.
func (r *subagentRow) placeCall(m *Message) {
	r.Call, r.Turn, r.CallAt = m.StepID, m.TurnID, m.at
	r.At, _ = strconv.ParseInt(strings.TrimPrefix(m.TurnID, "turn-"), 10, 64) // a turn's id is where its line starts
	if m.StartedAt > 0 {
		r.StartedAt, r.ChangedAt = m.StartedAt, m.StartedAt
	}
	switch m.Status {
	case "done", "error":
		r.Status = m.Status
	case "interrupted":
		r.Status = "stopped"
	}
	if r.Status != "running" && m.DurationMs > 0 {
		r.ChangedAt = m.StartedAt + m.DurationMs
	}
	r.Background = r.Background || m.Subagent.Background
}

// ---------------------------------------------------------------- Claude Code

type claudeSubMeta struct {
	AgentType    string `json:"agentType"`
	Description  string `json:"description"`
	ToolUseID    string `json:"toolUseId"`
	RequestShape string `json:"requestShape"`
	Finished     bool   `json:"finished"`
	SpawnDepth   int    `json:"spawnDepth"`
	ParentAgent  string `json:"parentAgentId"`
}

// A meta is rewritten as its sub-agent finishes: kept by its size and time.
var claudeSubMetas = struct {
	sync.Mutex
	m map[string]claudeSubMetaRead
}{m: map[string]claudeSubMetaRead{}}

type claudeSubMetaRead struct {
	size int64
	mod  time.Time
	meta claudeSubMeta
}

var subagentRefRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// claudeSubagents: each stands as its events in the log left it (agents), else as its call did, its meta's
// finished mark the last word where the log says nothing of it.
func claudeSubagents(path string, calls []*Message, agents map[string]agentState) []subagentRow {
	dir := claudeSubagentDir(path)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	byCall := map[string]*Message{}
	for _, m := range calls {
		byCall[m.StepID] = m
	}
	var rows []subagentRow
	for _, de := range ents {
		id, ok := strings.CutSuffix(strings.TrimPrefix(de.Name(), "agent-"), ".meta.json")
		if !ok || !subagentRefRe.MatchString(id) {
			continue
		}
		meta, ok := claudeSubMetaOf(filepath.Join(dir, de.Name()), de)
		if !ok || meta.SpawnDepth > 1 && meta.ParentAgent == "" { // a sub-agent's own, never said whose
			continue
		}
		row := subagentRow{ID: id, Name: meta.Description, Type: meta.AgentType, Status: "running", Background: meta.RequestShape == "background", Parent: meta.ParentAgent}
		if m := byCall["tool:"+meta.ToolUseID]; m != nil && meta.ToolUseID != "" {
			row.placeCall(m)
		}
		if a, ok := agents[id]; ok {
			row.Status, row.ChangedAt = a.status, a.at
		} else if meta.Finished && row.Status == "running" {
			row.Status = "done"
		}
		if row.Parent != "" { // its call is in its parent's chat, not in this one
			row.Call, row.Turn, row.At, row.CallAt = "", "", 0, 0
			row.StartedAt = orZero(row.StartedAt, claudeLogBegan(filepath.Join(dir, "agent-"+id+".jsonl")))
		}
		rows = append(rows, row)
	}
	settleKids(rows, agents)
	return rows
}

// claudeBegan is when each log looked at by claudeLogBegan began.
var claudeBegan sync.Map

// claudeLogBegan is the first time stamped in the log at path, Unix ms: 0 while it has none.
func claudeLogBegan(path string) int64 {
	if at, ok := claudeBegan.Load(path); ok {
		return at.(int64)
	}
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	head, _ := io.ReadAll(io.LimitReader(f, 256<<10)) // past a long brief
	_, ts, ok := bytes.Cut(head, []byte(`"timestamp":"`))
	if !ok {
		return 0
	}
	ts, _, _ = bytes.Cut(ts, []byte(`"`))
	at := parseTimestampMs(string(ts))
	if at > 0 {
		claudeBegan.Store(path, at)
	}
	return at
}

// settleKids: a sub-agent's own no event tells of (its maker's log was not being read then) ended with its maker.
// One known to run may well outlive it.
func settleKids(rows []subagentRow, agents map[string]agentState) {
	status := make(map[string]string, len(rows))
	for _, r := range rows {
		status[r.ID] = r.Status
	}
	for range rows { // a level at a time
		changed := false
		for i := range rows {
			r := &rows[i]
			up := status[r.Parent]
			if r.Parent == "" || r.Status != "running" || up == "" || up == "running" || agents[r.ID].status == "running" {
				continue
			}
			if r.Status = "done"; up != "done" {
				r.Status = "stopped"
			}
			status[r.ID], changed = r.Status, true
		}
		if !changed {
			return
		}
	}
}

func claudeSubMetaOf(path string, de os.DirEntry) (claudeSubMeta, bool) {
	fi, err := de.Info()
	if err != nil {
		return claudeSubMeta{}, false
	}
	claudeSubMetas.Lock()
	c, ok := claudeSubMetas.m[path]
	claudeSubMetas.Unlock()
	if ok && c.size == fi.Size() && c.mod.Equal(fi.ModTime()) {
		return c.meta, true
	}
	b, err := os.ReadFile(path)
	var meta claudeSubMeta
	if err != nil || json.Unmarshal(b, &meta) != nil { // one being written is read next time
		return meta, false
	}
	claudeSubMetas.Lock()
	if len(claudeSubMetas.m) >= 4096 {
		claudeSubMetas.m = map[string]claudeSubMetaRead{}
	}
	claudeSubMetas.m[path] = claudeSubMetaRead{fi.Size(), fi.ModTime(), meta}
	claudeSubMetas.Unlock()
	return meta, true
}

// ---------------------------------------------------------------- Codex

type codexChild struct {
	path, id, parent string
	task, nick, role string
	born             int64 // Unix ms
	startOrd         int64 // subagent_history_start_ordinal, 0 when its head gives none
	mu               sync.Mutex
	start            int64 // its own part's first line, once found
	found            bool
	tailSize         int64 // the status read last, at this size and time
	tailMod          time.Time
	tailStatus       string
	tailAt           int64 // Unix ms of its latest turn event
}

// The head of a rollout never changes: each is read once, nil for a thread of its own. Past the
// bound one entry goes, never the lot, so a full list is not read again on the next poll.
var codexHeads = struct {
	sync.Mutex
	m map[string]*codexChild
}{m: map[string]*codexChild{}}

const maxCodexHeads = 4096

// codexChildOf is the Codex child the rollout at path is, nil for a thread of its own.
func codexChildOf(path string) *codexChild {
	c, _ := codexChildHead(path)
	return c
}

// codexChildHead is codexChildOf, known false while the rollout's first line is still being written.
func codexChildHead(path string) (c *codexChild, known bool) {
	codexHeads.Lock()
	c, known = codexHeads.m[path]
	codexHeads.Unlock()
	if known {
		return c, true
	}
	if c, known = readCodexChild(path); !known {
		return nil, false
	}
	codexHeads.Lock()
	if len(codexHeads.m) >= maxCodexHeads {
		for k := range codexHeads.m { // any one: a head read again costs one line
			delete(codexHeads.m, k)
			break
		}
	}
	codexHeads.m[path] = c
	codexHeads.Unlock()
	return c, true
}

// readCodexChild reads the session_meta a rollout opens with (a compressed one decompressed, codex_zstd.go).
func readCodexChild(path string) (c *codexChild, ok bool) {
	f, _, err := openLog(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	line, err := bufio.NewReader(io.NewSectionReader(f, 0, maxCodexHead)).ReadBytes('\n')
	if err != nil {
		return nil, len(line) >= maxCodexHead
	}
	var e struct {
		Type    string `json:"type"`
		Payload struct {
			ID        string          `json:"id"`
			Timestamp string          `json:"timestamp"`
			Source    json.RawMessage `json:"source"`
			StartOrd  int64           `json:"subagent_history_start_ordinal"`
		} `json:"payload"`
	}
	var src struct {
		Subagent struct {
			Spawn *struct {
				Parent string  `json:"parent_thread_id"`
				Task   string  `json:"agent_path"`
				Nick   string  `json:"agent_nickname"`
				Role   *string `json:"agent_role"`
			} `json:"thread_spawn"`
		} `json:"subagent"`
	}
	if json.Unmarshal(line, &e) != nil || e.Type != "session_meta" || json.Unmarshal(e.Payload.Source, &src) != nil {
		return nil, true // a thread of its own (its source a word), or the guardian Codex runs on its own
	}
	s := src.Subagent.Spawn
	if s == nil || s.Parent == "" {
		return nil, true
	}
	c = &codexChild{path: path, id: e.Payload.ID, parent: s.Parent, task: s.Task, nick: s.Nick, startOrd: e.Payload.StartOrd}
	if s.Role != nil {
		c.role = *s.Role
	}
	if t, ok := parseRFC3339Any(e.Payload.Timestamp); ok {
		c.born = t.UnixMilli()
	}
	return c, true
}

var codexChildNote = []byte("You are now a newly spawned child agent")

// ownStart is where the child's own part starts, past the copy of its parent's history it opens with (the
// parent's session_meta its second line): the line of its subagent_history_start_ordinal, else the line
// after the developer note telling it it is a newly spawned child. A log with no copy (an older Codex) is
// all its own, as is one with a copy that names neither. ok is false while the copy is still being
// written: nothing of its own yet, looked at again next time.
func (c *codexChild) ownStart() (start int64, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.found {
		c.start, c.found = findCodexOwnStart(c.path, c.startOrd)
	}
	return c.start, c.found
}

func findCodexOwnStart(path string, ord int64) (start int64, sure bool) {
	f, _, err := openLog(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	var at, afterNote int64
	second, copied := false, false
	for i := 0; ; i++ {
		line, err := r.ReadBytes('\n')
		if err != nil {
			break
		}
		if i == 1 {
			second, copied = true, bytes.Contains(line[:min(len(line), 160)], []byte(`"type":"session_meta"`))
		}
		if ord > 0 && i > 0 {
			if n, ok := codexLineOrdinal(line); ok && n >= ord {
				return at, true
			}
		}
		at += int64(len(line))
		if afterNote == 0 && bytes.Contains(line, codexChildNote) && bytes.Contains(line, []byte(`"role":"developer"`)) {
			if afterNote = at; ord == 0 {
				return at, true
			}
		}
	}
	if !second { // its head alone so far: whether a copy follows is not known yet
		return 0, false
	}
	if !copied || ord == 0 {
		return afterNote, true
	}
	return afterNote, afterNote > 0
}

// codexLineOrdinal reads the ordinal a rollout line carries near its start.
func codexLineOrdinal(line []byte) (int64, bool) {
	head := line[:min(len(line), 160)]
	i := bytes.Index(head, []byte(`"ordinal":`))
	if i < 0 {
		return 0, false
	}
	digits := head[i+len(`"ordinal":`):]
	j := 0
	for j < len(digits) && digits[j] >= '0' && digits[j] <= '9' {
		j++
	}
	n, err := strconv.ParseInt(string(digits[:j]), 10, 64)
	return n, err == nil
}

// status is how the child's latest turn stands, by the last turn event of its own part, read back from
// its end as far as it takes (lastTurnOpen): one begun runs, one complete is done (or failed), one aborted
// stopped; one with none yet, or whose own part is not written yet, has just begun. Read again only once
// the file changes.
func (c *codexChild) status() (string, int64) {
	own, ok := c.ownStart()
	fi, err := os.Stat(c.path)
	if !ok || err != nil {
		return "running", c.born
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tailStatus != "" && c.tailSize == fi.Size() && c.tailMod.Equal(fi.ModTime()) {
		return c.tailStatus, c.tailAt
	}
	st, at := "running", c.born
	if f, n, err := openLog(c.path); err == nil {
		end := lastLineEnd(f, own, n) // a line still being written tells nothing yet
		part := io.NewSectionReader(f, own, end-own)
		open, ended, aborted, failed := lastTurnOpen(part, end-own)
		switch {
		case open: // since its latest task began
			if t := lastMarkAt(part, end-own, `"type":"task_started"`); !t.IsZero() {
				at = t.UnixMilli()
			}
		case aborted:
			st = "stopped"
		case failed != "":
			st = "error"
		case !ended.IsZero(): // a finish is stamped; none found leaves it just begun
			st = "done"
		}
		if st != "running" && !ended.IsZero() {
			at = ended.UnixMilli()
		}
		f.Close()
	}
	c.tailSize, c.tailMod, c.tailStatus, c.tailAt = fi.Size(), fi.ModTime(), st, at
	return st, at
}

// lastMarkAt is the time stamped at the head of the last line of [0, size) carrying mark, read back a
// chunk at a time as lastTurnOpen does; zero if none.
func lastMarkAt(r io.ReaderAt, size int64, mark string) time.Time {
	const chunk, overlap = 512 << 10, 256
	for end := size; end > 0; end -= chunk - overlap {
		off := max(end-chunk, 0)
		b := make([]byte, end-off)
		if _, err := r.ReadAt(b, off); err != nil && err != io.EOF {
			return time.Time{}
		}
		if i := bytes.LastIndex(b, []byte(mark)); i >= 0 {
			nl := bytes.LastIndexByte(b[:i], '\n')
			if nl < 0 && off > 0 {
				continue // its line starts in the chunk before, which overlaps this one
			}
			if _, ts, ok := bytes.Cut(b[nl+1:i], []byte(`"timestamp":"`)); ok {
				ts, _, _ = bytes.Cut(ts, []byte(`"`))
				t, _ := time.Parse(time.RFC3339Nano, string(ts))
				return t
			}
			return time.Time{}
		}
		if off == 0 {
			break
		}
	}
	return time.Time{}
}

// lastLineEnd is where the last whole line of [from, size) ends: past its newline, from if none.
func lastLineEnd(r io.ReaderAt, from, size int64) int64 {
	const chunk = 64 << 10
	for end := size; end > from; end -= chunk {
		off := max(end-chunk, from)
		b := make([]byte, end-off)
		if _, err := r.ReadAt(b, off); err != nil && err != io.EOF {
			return from
		}
		if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
			return off + int64(i) + 1
		}
	}
	return from
}

// codexKids is what one parent thread's children are known to be: each day's folder as last listed
// (its time), the rollouts looked at there, and the children among them by thread id, a compressed
// rollout standing in for the one it replaced.
type codexKids struct {
	mu    sync.Mutex
	since time.Time // the earliest a child of its may begin: its first spawn, a little before
	dirs  map[string]time.Time
	seen  map[string]bool
	kids  map[string]*codexChild
	used  time.Time // under codexParents' lock
}

// The parents whose children are looked for, the least recently asked about going past the bound.
var codexParents = struct {
	sync.Mutex
	m map[string]*codexKids
}{m: map[string]*codexKids{}}

const maxCodexParents = 64

func codexKidsOf(path string) *codexKids {
	codexParents.Lock()
	defer codexParents.Unlock()
	k := codexParents.m[path]
	if k == nil {
		if len(codexParents.m) >= maxCodexParents {
			var oldest string
			for p, o := range codexParents.m {
				if oldest == "" || o.used.Before(codexParents.m[oldest].used) {
					oldest = p
				}
			}
			delete(codexParents.m, oldest)
		}
		k = &codexKids{}
		codexParents.m[path] = k
	}
	k.used = time.Now()
	return k
}

// codexChildren are the children the thread logged at path spawned since `since`, and theirs, oldest first. Its
// rollouts are looked for in the day folders from a day before through a day past now (a folder is
// named for a local date, whatever zone its rollouts were written in), a folder listed again only once
// it changed, each rollout looked at once; a child is the thread's by its session_meta's parent and
// its own start, not its file's name.
// ponytail: a child's own are found only if listed after it, as the rollouts of one zone's clock are
func codexChildren(path string, since time.Time) []*codexChild {
	sessions, parent := codexSessionsDir(path), sessionID("path", path)
	if sessions == "" || parent == "" {
		return nil
	}
	k := codexKidsOf(path)
	k.mu.Lock()
	defer k.mu.Unlock()
	if !since.Equal(k.since) { // its first spawn moved (a log read anew): looked for anew
		k.since, k.dirs, k.seen, k.kids = since, map[string]time.Time{}, map[string]bool{}, map[string]*codexChild{}
	}
	mine := func(c *codexChild) bool { // its parent's, and begun since: never another thread's log of the same id
		return c != nil && (c.parent == parent || k.kids[c.parent] != nil) && (c.born == 0 || c.born >= since.UnixMilli())
	}
	from := since.Add(-24 * time.Hour).In(time.Local)
	day := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.Local)
	for end := time.Now().Add(24 * time.Hour); !day.After(end); day = day.AddDate(0, 0, 1) {
		dir := filepath.Join(sessions, day.Format("2006"), day.Format("01"), day.Format("02"))
		fi, err := os.Stat(dir)
		if err != nil || k.dirs[dir].Equal(fi.ModTime()) {
			continue
		}
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		settled, here := true, map[string]bool{}
		for _, de := range ents {
			n, p := de.Name(), filepath.Join(dir, de.Name())
			here[p] = true
			if !strings.HasPrefix(n, "rollout-") || !strings.HasSuffix(n, ".jsonl") && !isZstLog(n) || k.seen[p] {
				continue
			}
			c, known := codexChildHead(p)
			if !known { // its head still being written: this folder is listed again
				settled = false
				continue
			}
			k.seen[p] = true
			if mine(c) {
				k.kids[c.id] = c
			}
		}
		for p := range k.seen { // gone from the folder: forgotten, its child too unless found again here (compressed)
			if filepath.Dir(p) == dir && !here[p] {
				delete(k.seen, p)
			}
		}
		for id, c := range k.kids {
			if filepath.Dir(c.path) != dir || here[c.path] {
				continue
			}
			delete(k.kids, id)
			for p := range k.seen { // the same thread still here under its other name (compressed, or not)
				if here[p] {
					if o := codexChildOf(p); mine(o) && o.id == id {
						k.kids[id] = o
						break
					}
				}
			}
		}
		// A folder changed just now can change again under the same coarse mtime: listed again.
		if settled && time.Since(fi.ModTime()) > time.Second {
			k.dirs[dir] = fi.ModTime()
		}
	}
	out := make([]*codexChild, 0, len(k.kids))
	for _, c := range k.kids {
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b *codexChild) int { return cmp.Or(cmp.Compare(a.born, b.born), cmp.Compare(a.id, b.id)) })
	return out
}

// codexKnownChild is the child id of the thread at path, as its list last found it.
func codexKnownChild(path, id string) *codexChild {
	k := codexKidsOf(path)
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.kids[id]
}

// codexSubagents: a thread spawns its children by calls, so one that made none has none to look for,
// and none begun before its first spawn.
func codexSubagents(path string, calls []*Message) []subagentRow {
	if len(calls) == 0 {
		return nil
	}
	since := time.UnixMilli(calls[0].StartedAt).Add(-time.Minute) // a clock a little off
	if calls[0].StartedAt == 0 {                                  // a call with no time: since the thread began, as its rollout is named
		name := filepath.Base(path)
		t, err := time.ParseInLocation("2006-01-02T15-04-05", strings.TrimPrefix(name[:min(len(name), len("rollout-2006-01-02T15-04-05"))], "rollout-"), time.Local)
		if err != nil {
			return nil
		}
		since = t.Add(-24 * time.Hour) // named in its own zone, whatever this one is
	}
	var rows []subagentRow
	self := sessionID("path", path)
	for _, c := range codexChildren(path, since) {
		status, at := c.status()
		row := subagentRow{ID: c.id, Name: orStr(c.task[strings.LastIndex(c.task, "/")+1:], c.nick), Type: orStr(c.role, c.nick), Status: status, Background: true, StartedAt: c.born, path: c.task}
		if c.parent != self {
			row.Parent = c.parent
		}
		var call *Message // the latest spawn of its task path (an older Codex: of its thread) begun by the time it was
		for _, m := range calls {
			if (m.Subagent.ID == c.task && c.task != "" || m.Subagent.ID == c.id) && (call == nil || m.StartedAt <= c.born+5000) {
				call = m
			}
		}
		if call != nil && row.Parent == "" {
			row.placeCall(call)
		}
		row.Status, row.StartedAt, row.ChangedAt = status, c.born, at // its own log knows how its latest task stands
		rows = append(rows, row)
	}
	return rows
}

// ---------------------------------------------------------------- reading one

// subagentLog is the log of the direct sub-agent id of the session logged at path, as its list
// (subagentsOf) last found it.
func subagentLog(path, format, id string) (string, bool) {
	if !subagentRefRe.MatchString(id) {
		return "", false
	}
	switch format {
	case "claude":
		p := filepath.Join(claudeSubagentDir(path), "agent-"+id+".jsonl")
		return p, isFile(p)
	case "codex":
		if c := codexKnownChild(path, id); c != nil {
			return c.path, true
		}
	case "agy":
		if conversationRe.MatchString(id) {
			p := agyLogIn(agyBrain(path), id)
			return p, p != ""
		}
	}
	return "", false
}

// writeSubagentPage answers a page of the sub-agent ?sub= of the session logged at path, as a finished
// conversation's plain read pages it (?before=, ?from=): its own part only, its last turn read as still
// being written while it runs (never once the session ended).
func (s *Server) writeSubagentPage(w http.ResponseWriter, r *http.Request, path, format string, ended bool) {
	if task := r.URL.Query().Get("task"); task != "" { // a background command: its own page
		s.writeCommandPage(w, path, format, task)
		return
	}
	id := r.URL.Query().Get("sub")
	var row *subagentRow
	if rd := s.overviewReaderOf(path, format); rd != nil {
		rows := rd.subagents()
		for i := range rows {
			if rows[i].ID == id {
				row = &rows[i]
			}
		}
	}
	log, ok := subagentLog(path, format, id)
	if row == nil || !ok {
		writeJSON(w, 404, map[string]any{"error": "找不到这个子 agent 的记录"})
		return
	}
	from, want := queryFrom(r)
	msgs, earlier, plan := s.logPage(log, format, from, queryOffset(r), want, false, !ended && row.Status == "running")
	resp := map[string]any{"messages": msgs, "earlier": earlier}
	if plan != nil {
		resp["plan"] = plan
	}
	writeJSON(w, 200, resp)
}

// paneSubagent: GET /api/panes/{id}/subagent?sub=, a sub-agent of a herdr agent's conversation.
func (s *Server) paneSubagent(w http.ResponseWriter, r *http.Request) {
	tr, ok := s.paneTranscript(w, r)
	if !ok {
		return
	}
	if tr == nil {
		writeJSON(w, 404, map[string]any{"error": "这个 agent 没有会话记录"})
		return
	}
	s.writeSubagentPage(w, r, tr.path, tr.format, false)
}

// externalSubagent: GET /api/external/{id}/subagent?sub=, the same for a session outside herdr.
func (s *Server) externalSubagent(w http.ResponseWriter, r *http.Request) {
	e := s.viewableByID(r.PathValue("id"))
	if e == nil || e.path == "" {
		writeJSON(w, 404, map[string]any{"error": "这个会话没有记录"})
		return
	}
	s.writeSubagentPage(w, r, e.path, e.format, !e.Live)
}

// transcriptSubagent: GET /api/transcript/subagent?kind=&session=&cwd=&sub=, the same for a finished conversation.
func (s *Server) transcriptSubagent(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	path, format, err := s.historyTranscript(s.transcriptKindForHistory(q.Get("kind")), q.Get("session"), s.expand(q.Get("cwd")))
	if err != nil {
		writeHistoryErr(w, err)
		return
	}
	s.writeSubagentPage(w, r, path, format, true)
}

// ---------------------------------------------------------------- background commands (Claude Code)

// taskEvent is a background task's state change in a Claude log: a sub-agent launched or resumed (run: the
// call that did it), a command launched (cmd: what it runs) or stopped, or either's notice (notice; run: the
// call it names; its summary).
type taskEvent struct {
	id, status, summary, run string
	at                       int64
	cmd                      *bgUse
	notice                   bool
}

// bgUse is a call that starts a background command (what it runs, and where its output is said to go once
// its result names it) or stops a task (stop: its id).
type bgUse struct {
	desc, command, path, stop string
	at                        int64 // when the call was made: a command's start
}

// noteBackgroundUse keeps a Bash call run in the background, or a call stopping a task, till its result.
func (t *transcript) noteBackgroundUse(id, name string, raw json.RawMessage, at int64) {
	var in struct {
		Background bool   `json:"run_in_background"`
		Desc       string `json:"description"`
		Command    string `json:"command"`
		Task       string `json:"task_id"`
		Shell      string `json:"shell_id"`
	}
	if id == "" || json.Unmarshal(raw, &in) != nil {
		return
	}
	u := bgUse{desc: in.Desc, command: in.Command, stop: orStr(in.Task, in.Shell), at: at}
	switch {
	case name == "Bash" && in.Background:
		u.stop = ""
	case (name == "TaskStop" || name == "KillShell" || name == "KillBash") && u.stop != "":
	default:
		return
	}
	if t.bgUses == nil {
		t.bgUses = map[string]bgUse{}
	}
	t.bgUses[id] = u
}

var bgLaunchRe = regexp.MustCompile(`with ID: ([a-z0-9]+)\. Output is being written to: (\S+\.output)`)

// backgroundResult is a background command launched (its id and output as its result names them) or a
// task stopped, by the result of the call that did it.
func (t *transcript) backgroundResult(u bgUse, out string, raw json.RawMessage, isErr bool, at int64) {
	if isErr {
		return
	}
	if u.stop != "" {
		t.onTask(taskEvent{id: u.stop, status: "stopped", at: at})
		return
	}
	var r struct {
		ID   string `json:"backgroundTaskId"`
		Path string `json:"backgroundOutputPath"`
	}
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &r) != nil || r.ID == "" {
		if m := bgLaunchRe.FindStringSubmatch(out); m != nil {
			r.ID, r.Path = m[1], m[2]
		}
	}
	if r.ID != "" {
		u.path = r.Path
		t.onTask(taskEvent{id: r.ID, status: "running", at: at, cmd: &u})
	}
}

// commandRow is a background command the session ran: running from its launch till its notice or its stop.
type commandRow struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
	Command     string `json:"command"` // its first line
	Status      string `json:"status"`  // running | done | error | stopped
	Exit        *int   `json:"exit,omitempty"`
	StartedAt   int64  `json:"started_at,omitempty"`
	ChangedAt   int64  `json:"changed_at,omitempty"` // its launch while it runs, else its end
	full, path  string // all it runs (clipped); its output, once checked to be where its session's go
}

// newCommandRow is the command a launch names; nil for one whose output is a link (a sub-agent's, listed
// as one already).
func newCommandRow(parent string, ev taskEvent) *commandRow {
	start := orZero(ev.cmd.at, ev.at) // its call's time: its notice may come before the result that names it
	c := &commandRow{ID: ev.id, Description: clip(ev.cmd.desc, 200), Command: clip(firstMeaningfulLine(ev.cmd.command), 200),
		full: clip(ev.cmd.command, maxDetail), Status: "running", StartedAt: start, ChangedAt: start}
	c.path = claudeTaskOutput(parent, ev.id, ev.cmd.path)
	if fi, err := os.Lstat(c.path); c.path != "" && err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	return c
}

var exitCodeRe = regexp.MustCompile(`exit code (-?\d+)`)

// settle takes in its end: its notice (its exit code from its summary) or its stop.
func (c *commandRow) settle(ev taskEvent) {
	if ev.status == "running" {
		return
	}
	if ev.status != c.Status { // an end told again keeps when it ended
		c.Status, c.ChangedAt = ev.status, ev.at
	}
	if m := exitCodeRe.FindStringSubmatch(ev.summary); m != nil {
		n, _ := strconv.Atoi(m[1])
		c.Exit = &n
	}
}

var claudeTaskIDRe = regexp.MustCompile(`^[a-z0-9]{6,32}$`)

// claudeTaskOutput is where task id of the Claude session logged at parent writes its output, if logged is
// exactly that: <root>/claude-<uid>/<its project folder>/<its session>/tasks/<id>.output, its root one of
// Claude Code's temp folders (os.TempDir, /tmp, $CLAUDE_CODE_TMPDIR) and each folder below it a real folder
// of this user's. "" for any other path: a log's word never sends a read elsewhere.
func claudeTaskOutput(parent, id, logged string) string {
	if !claudeTaskIDRe.MatchString(id) || logged == "" {
		return ""
	}
	logged = filepath.Clean(logged)
	user := "claude-" + strconv.Itoa(os.Getuid())
	i := strings.Index(logged, string(filepath.Separator)+user+string(filepath.Separator))
	if i < 0 {
		return ""
	}
	root := logged[:i]
	dirs := []string{user, filepath.Base(filepath.Dir(parent)), strings.TrimSuffix(filepath.Base(parent), ".jsonl"), "tasks"}
	want := filepath.Join(append(append([]string{root}, dirs...), id+".output")...)
	if logged != want || !claudeTempRoot(root) {
		return ""
	}
	for _, d := range dirs {
		root = filepath.Join(root, d)
		if fi, err := os.Lstat(root); err != nil || !fi.IsDir() || !ownedByMe(fi) { // a link is no folder here
			return ""
		}
	}
	return want
}

// claudeTempRoot: root is one of the folders Claude Code keeps its sessions' temp files under.
func claudeTempRoot(root string) bool {
	got, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	for _, r := range []string{os.TempDir(), "/tmp", os.Getenv("CLAUDE_CODE_TMPDIR")} {
		if want, err := filepath.EvalSymlinks(r); r != "" && err == nil && want == got {
			return true
		}
	}
	return false
}

const taskOutputTail = 64 << 10

// readTaskOutput is the end of a command's output: its last 64 KiB from a line's start (truncated: cut so),
// read only from a regular file (never through a link), the very one checked.
func readTaskOutput(path string) (out string, truncated, ok bool) {
	lst, err := os.Lstat(path)
	if path == "" || err != nil || !lst.Mode().IsRegular() {
		return "", false, false
	}
	f, err := os.Open(path)
	if err != nil {
		return "", false, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !os.SameFile(lst, fi) {
		return "", false, false
	}
	truncated = fi.Size() > taskOutputTail
	from := max(fi.Size()-taskOutputTail-1, 0) // the window, and the byte before it: whether it starts a line
	b := make([]byte, fi.Size()-from)
	n, _ := f.ReadAt(b, from)
	b = b[:n]
	if truncated && len(b) > taskOutputTail {
		w := b[len(b)-taskOutputTail:]
		if b[len(b)-taskOutputTail-1] != '\n' {
			if i := bytes.IndexByte(w, '\n'); i >= 0 && i+1 < len(w) {
				w = w[i+1:]
			} else { // no whole line after the cut: its tail all the same, from a character's start
				for len(w) > 0 && !utf8.RuneStart(w[0]) {
					w = w[1:]
				}
			}
		}
		b = w
	}
	return string(b), truncated, true
}

// writeCommandPage answers ?task= of the session logged at path: the background command, and the end of
// its output.
func (s *Server) writeCommandPage(w http.ResponseWriter, path, format, id string) {
	var c *commandRow
	if rd := s.overviewReaderOf(path, format); rd != nil {
		c = rd.command(id)
	}
	if c == nil {
		writeJSON(w, 404, map[string]any{"error": "找不到这个后台命令的记录"})
		return
	}
	out, cut, _ := readTaskOutput(c.path)
	writeJSON(w, 200, map[string]any{"id": c.ID, "command": c.full, "description": c.Description, "status": c.Status, "exit": c.Exit,
		"started_at": c.StartedAt, "changed_at": c.ChangedAt, "output": out, "truncated": cut})
}

// commandsSig changes when a row the card shows does.
func commandsSig(rows []commandRow) string {
	h := fnv.New64a()
	for _, c := range rows {
		exit := ""
		if c.Exit != nil {
			exit = strconv.Itoa(*c.Exit)
		}
		fmt.Fprintf(h, "%s|%s|%s|%s|%s|%d|%d\n", c.ID, c.Description, c.Command, c.Status, exit, c.StartedAt, c.ChangedAt)
	}
	return strconv.FormatUint(h.Sum64(), 36)
}
