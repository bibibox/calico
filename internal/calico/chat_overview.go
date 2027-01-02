package calico

import (
	"cmp"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// One reader per log keeps reading it from where it stopped into its turns
// (turnIndex): the card beside a personal chat lists the messages I sent over
// the whole log, to jump back to, and a finished conversation's chat reads its
// grouped turns page by page.

type overviewTurn struct {
	ID        string `json:"id"`                   // the turn_id the chat's messages carry
	At        int64  `json:"at"`                   // where its line starts: a jump back reads the log from there
	StartedAt int64  `json:"started_at,omitempty"` // when I sent it: the card shows it on row hover
	Text      string `json:"text"`
	Reply     bool   `json:"reply,omitempty"` // answers a question of the agent's: Text is the answers alone
}

type chatOverview struct {
	Log       string         `json:"log,omitempty"` // validates the log prefix up through this read
	V         string         `json:"v"`             // asked with the same v: nothing else is sent
	Same      bool           `json:"same,omitempty"`
	Turns     []overviewTurn `json:"turns,omitempty"`
	Subagents []subagentRow  `json:"subagents,omitempty"` // its sub-agents, and theirs (subagents.go)
	Notes     []agentNote    `json:"notes,omitempty"`     // the latest messages between agents, oldest first
	Commands  []commandRow   `json:"commands,omitempty"`  // its background commands (Claude Code)
	Kind      string         `json:"kind,omitempty"`      // with them: the kind of its log, theirs too
}

type overviewReader struct {
	mu           sync.Mutex
	sup          *Super
	index        indexProgress
	logID        string // stable generation shared by the index blocks
	logToken     string // this generation and the prefix sent to the client
	replacedLogs replacedLogs
	path, format string
	t            *transcript
	file         os.FileInfo // the log read: another file there is read from the top
	gen          int64       // this read of the log, unique in this run
	idx          turnIndex
	calls        []*Message              // its sub-agent calls, as the read settles them
	agents       map[string]agentState   // its Claude sub-agents, as its own log left them
	liveAgents   map[string]agentState   // once a child log contributes events: the combined view, never persisted
	commands     map[string]*commandRow  // its background commands, as its events left them
	early        map[string][]taskEvent  // notices of tasks it knows nothing of yet: a command's, its result to come
	live         map[string]*agentReader // its running sub-agents' own logs, by id (subagent_live.go)
	kidCalls     []*Message              // the calls that made its sub-agents' own
	notes        []agentNote             // the messages between agents, as their logs name them
	answers      map[string]agentAnswer  // what its finished sub-agents answered, by id
	used         time.Time
}

type overviewCache struct {
	sync.Mutex
	m map[string]*overviewReader
}

var overviews overviewCache // no hub (node only)

func (s *Server) readers() *overviewCache {
	if s != nil && s.sup.hasDB() {
		return &s.sup.overviews
	}
	return &overviews
}

// Versions differ across reads of different logs and across runs of the hub,
// so a card never keeps another log's list for this one's.
var (
	overviewRun  = strconv.FormatInt(time.Now().UnixNano(), 36)
	overviewGens atomic.Int64
)

const (
	maxOverviews     = 32
	overviewTurnText = 300 // enough to find the first line worth showing
)

// overviewReaderOf is the reader of a log, nil for one kept in a database.
func (s *Server) overviewReaderOf(path, format string) *overviewReader {
	if format == "cursor-store" {
		return nil
	}
	key := format + "\x00" + path
	c := s.readers()
	c.Lock()
	defer c.Unlock()
	if c.m == nil {
		c.m = map[string]*overviewReader{}
	}
	r := c.m[key]
	if r == nil {
		if len(c.m) >= maxOverviews {
			var oldest string
			for k, o := range c.m {
				if oldest == "" || o.used.Before(c.m[oldest].used) {
					oldest = k
				}
			}
			delete(c.m, oldest)
		}
		r = &overviewReader{path: path, format: format}
		if s != nil {
			r.sup = s.sup
		}
		c.m[key] = r
	}
	r.used = time.Now()
	return r
}

// readOn reads what was added to the log since last time; r.mu is held. A turn is grouped once my next
// message closes it, and again when an output of its calls is logged after that.
func (r *overviewReader) readOn() {
	fi, err := os.Stat(resolveTranscriptPath(r.path, r.format))
	if r.t == nil {
		r.reset(false)
		r.loadIndex()
	} else if reuse, replaced := r.checkLog(fi); !reuse {
		r.reset(replaced || r.file != nil && os.IsNotExist(err))
	} else {
		if fi.Size() != r.file.Size() {
			r.logToken = ""
		}
		r.file = fi
	}
	r.sampleIndex()
	r.t.update()
	if r.t.onAdd == nil { // the read started over on its own (a rewritten log): so does the list
		r.reset(true)
		r.sampleIndex()
		r.t.update()
	}
	r.idx.lateOutputs(r.regroup)
	r.t.forgetDone()
	if r.logToken == "" {
		r.logToken = r.newLogToken()
	}
	r.checkpoint()
}

// Refresh the page token even if the list has not changed. A cached
// page may cover more of the file than a restored checkpoint does.
func (r *overviewReader) readOverview(v, token string) (chatOverview, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.readOn()
	if !r.acceptsLog(token) {
		return chatOverview{}, false
	}
	// Most polls only confirm the same list. Count the current text (ACP
	// fills it over several lines) before building any labels for the card.
	turns := r.idx.all()
	count, text := 0, 0
	for _, t := range turns {
		if m := t.user; m != nil && m.Kind == "user" {
			count++
			text += len(m.Text)
		}
	}
	subs, notes := r.liveSubagents()
	cmds := r.commandRows()
	o := chatOverview{Log: r.logToken, V: fmt.Sprintf("%s.%d.%d.%d", overviewRun, r.gen, count, text)}
	if len(subs) > 0 || len(cmds) > 0 {
		o.V += "." + subagentsSig(subs) + "." + commandsSig(cmds) + "." + notesSig(notes)
	}
	if o.V == v {
		o.Same = true
		return o, true
	}
	o.Turns = make([]overviewTurn, 0, count)
	for _, t := range turns {
		m := t.user
		if m == nil || m.Kind != "user" {
			continue
		}
		said := m.Text
		if len(m.Replies) > 0 { // what I answered, not what was asked
			answers := make([]string, len(m.Replies))
			for i, reply := range m.Replies {
				answers[i] = reply.Answer
			}
			said = strings.Join(answers, "、")
		}
		o.Turns = append(o.Turns, overviewTurn{ID: m.TurnID, At: m.at, StartedAt: m.StartedAt, Text: clip(said, overviewTurnText), Reply: len(m.Replies) > 0})
	}
	o.Subagents, o.Notes, o.Commands = subs, notes, cmds
	if len(subs) > 0 || len(cmds) > 0 {
		o.Kind = r.format
	}
	return o, true
}

// commandRows are its background commands, running ones first, then by their latest change, newest first.
func (r *overviewReader) commandRows() []commandRow {
	rows := make([]commandRow, 0, len(r.commands))
	for _, c := range r.commands {
		rows = append(rows, *c)
	}
	slices.SortFunc(rows, func(a, b commandRow) int {
		if ra, rb := a.Status == "running", b.Status == "running"; ra != rb {
			if ra {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(b.ChangedAt, a.ChangedAt), cmp.Compare(a.ID, b.ID))
	})
	return rows
}

// command is its background command id as its read so far left it, nil for none.
func (r *overviewReader) command(id string) *commandRow {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.readOn()
	if c := r.commands[id]; c != nil {
		cp := *c
		return &cp
	}
	return nil
}

// subagents lists the log's sub-agents, their calls as the read so far settled them.
func (r *overviewReader) subagents() []subagentRow {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.readOn()
	return r.subagentRows()
}

// groupedPage is a page of the log's grouped turns with its latest plan.
func (r *overviewReader) groupedPage(from, before int64, want int, boundedTail bool) groupedPage {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.readOn()
	page := turnPage(r.idx.all(), from, before, want, boundedTail)
	cloneTurnMessages(page.Messages)
	page.Log = r.logToken
	if r.t.lastPlan != nil {
		p := *r.t.lastPlan
		page.Plan = &p
	}
	return page
}

func cloneTurnMessages(msgs []*Message) {
	for i, m := range msgs { // sent after r.mu is let go, while reading on may fold into the turn
		c := *m
		if c.Work != nil {
			w := *c.Work
			c.Work = &w
		}
		if c.Subagent != nil { // a later launch result fills its id and background flag
			s := *c.Subagent
			c.Subagent = &s
		}
		msgs[i] = &c
	}
}

// Every rescan starts a new read and rebuilds all blocks. Keep the log's
// identity until replacement so that even its earliest tokens retire then.
func (r *overviewReader) reset(replaced bool) {
	if replaced {
		r.replacedLogs.add(r.logID)
	}
	r.t = newTranscript(r.path, r.format)
	if r.format == "codex" || r.format == "claude" {
		r.t.pageAt = []int64{}
	}
	r.index = indexProgress{}
	r.idx = turnIndex{collapse: true}
	r.calls, r.agents, r.commands, r.early = nil, map[string]agentState{}, map[string]*commandRow{}, map[string][]taskEvent{}
	r.live, r.kidCalls, r.notes, r.answers = map[string]*agentReader{}, nil, nil, map[string]agentAnswer{}
	r.liveAgents = nil
	r.t.onNote = func(n agentNote) { r.takeNote("", n) }
	r.t.onTask = func(ev taskEvent) { // a command's launch, or the end of one it knows; else a sub-agent's
		switch c := r.commands[ev.id]; {
		case ev.cmd != nil:
			if c := newCommandRow(r.path, ev); c != nil {
				r.commands[ev.id] = c
				for _, p := range r.early[ev.id] { // its notice came before its launch's result did
					c.settle(p)
				}
				delete(r.agents, ev.id)
				delete(r.liveAgents, ev.id)
			}
			delete(r.early, ev.id)
		case c != nil:
			c.settle(ev)
		default:
			if ev.notice && r.agents[ev.id].run == "" { // no launch or resume of its seen yet: perhaps a command's, its result to come
				r.early[ev.id] = append(r.early[ev.id], ev)
			}
			foldAgent(r.agents, ev)
			if r.liveAgents != nil {
				foldAgent(r.liveAgents, ev)
			}
		}
	}
	r.t.onAdd = func(m *Message) {
		if r.t.pageAt != nil {
			r.t.pageAt = append(r.t.pageAt, m.at)
		}
		r.idx.add(m)
		if m.Subagent != nil {
			r.calls = append(r.calls, m)
		}
	}
	r.file, _ = os.Stat(r.t.path)
	r.gen = overviewGens.Add(1)
	r.logToken = ""
	if replaced || r.logID == "" {
		r.logID = fmt.Sprintf("%s.%d", overviewRun, r.gen)
	}
}

// earlierWindow uses an existing overview without waiting for one. Skip only
// windows too small for the raw messages. Keep the usual window sizes: the
// context before a page affects plan timestamps. earlierLog still finds the turn.
func (c *overviewCache) earlierWindow(t *transcript, size, from, before int64, want int) int64 {
	const first = 512 << 10
	if from != 0 || want <= 0 || before <= first || before > size || t.base != nil || t.side || !c.TryLock() {
		return first
	}
	r := c.m[t.format+"\x00"+t.path]
	c.Unlock()
	if r == nil || !r.mu.TryLock() {
		return first
	}
	// Appends leave the indexed prefix intact. A reset installs a new transcript.
	var offsets []int64
	if r.t != nil && r.t.offset <= size {
		offsets = r.t.pageAt
	}
	file, stamp := r.file, r.index.stamp
	r.mu.Unlock()
	// Each complete line can add several messages at the same offset.
	i, ok := slices.BinarySearch(offsets, before)
	if !ok {
		return first
	}
	var start int64
	if i > want {
		start = offsets[i-want]
	}
	win := int64(first)
	// A partial read can split a merged message at the boundary. Skip only
	// windows with strictly fewer than want messages; pageStart needs more.
	for win < 32<<20 && win < before-start {
		win *= 4
	}
	if win > first {
		if fi, err := os.Stat(t.path); err != nil || !sameLogFile(t.path, fi, file) || stamp.Size > 0 && !stamp.matches(t.path, fi) {
			return first
		}
	}
	return win
}

// regroup groups the closed turn t, its lines [t.at, end), again, with the outputs logged after it.
func (r *overviewReader) regroup(t *indexedTurn, end int64) *indexedTurn {
	g := r.groupLines(t, end, end)
	if g == nil { // the log changed under it: the next read starts over
		return t
	}
	g.waiting, g.late = t.waiting, t.late // the calls the reader's own read fills in
	return g
}

// groupLines groups [t.at, to). A live tail can cut this short of the turn's end.
func (r *overviewReader) groupLines(t *indexedTurn, to, end int64) *indexedTurn {
	var msgs []*Message
	if open := r.idx.open; open != nil && open.at == t.at && to != end {
		// The active turn already has its raw steps and their latest outputs.
		n, _ := slices.BinarySearchFunc(open.body, to, func(m *Message, at int64) int { return cmp.Compare(m.at, at) })
		msgs = make([]*Message, 0, n+1)
		if open.user != nil {
			msgs = append(msgs, open.user)
		}
		msgs = append(msgs, open.body[:n]...)
		markContinued(msgs)
	} else {
		msgs = readLines(r.path, r.format, t.at, to, end, t.late)
	}
	y := turnIndex{collapse: r.idx.collapse, sawUser: true}
	for _, m := range msgs {
		y.add(m)
	}
	y.close(to)
	if len(y.turns) != 1 {
		return nil
	}
	g := y.turns[0]
	if g.user != nil && t.user != nil {
		g.shown[0].First = t.shown[0].First
	}
	return g
}

// lateIn is where the lines start, in order, that brought outputs to the calls of the closed turns
// whose lines run into [from, to), logged after them, and where the last turn there ends (0: it is
// the open one, which ends with the log).
func (r *overviewReader) lateIn(from, to int64) (late []int64, end int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.readOn()
	return r.lateInLocked(from, to)
}

func (r *overviewReader) lateInLocked(from, to int64) (late []int64, end int64) {
	end = to // a range before the first turn has no reason to read on
	ts := r.idx.turns
	i, _ := slices.BinarySearchFunc(ts, from+1, func(t *indexedTurn, at int64) int { return cmp.Compare(t.at, at) })
	for i = max(i-1, 0); i < len(ts) && ts[i].at < to; i++ { // from the one from falls in
		late = append(late, ts[i].late...)
		end = r.idx.open.at // closing a turn opens the next
		if i+1 < len(ts) {
			end = ts[i+1].at
		}
	}
	if r.idx.open != nil && r.idx.open.at < to {
		end = 0
	}
	slices.Sort(late)
	return slices.Compact(late), end
}

// readLines reads [from, to) with the results its calls got up to the end of
// their turn and on the lines at late, past it. Zero means the end of the log.
func readLines(path, format string, from, to, end int64, late []int64) []*Message {
	t := newTranscript(path, format)
	size, ok := t.size()
	if !ok {
		return nil
	}
	if from > 0 {
		t.offset, t.partial = from-1, true // the line at from is its first
	}
	t.limit = size
	if end > 0 {
		t.limit = min(size, end+1)
	}
	t.update()
	n := len(t.msgs)
	for to > 0 && n > 0 && t.msgs[n-1].at >= to {
		n--
	}
	t.readLate(late, size)
	if to != end {
		markContinued(t.msgs[:n])
	}
	return t.msgs[:n]
}

// Cutting before the live tail doesn't turn an interim note into a final
// reply. Keep the reader's own message intact for subsequent full reads.
func markContinued(msgs []*Message) {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Kind != "compaction" {
			m := *msgs[i]
			m.goesOn = true
			msgs[i] = &m
			return
		}
	}
}

// readLate reads each line at late that t has not read past, alone: the outputs it brings t's calls.
func (t *transcript) readLate(late []int64, size int64) {
	for _, at := range late {
		if at >= t.offset && at < size {
			t.offset, t.limit = at, at+1 // that line alone
			t.update()
		}
	}
}

// workSteps reads the steps of the run of work block in the turn(s) whose lines are
// [from, to) (to 0: to the log's end), grouped as the reader that collapsed it grouped them, with the
// outputs its calls got after the turn.
func (r *overviewReader) workSteps(from, to int64, block, token string) ([]*Message, bool) {
	if r == nil {
		return []*Message{}, token == ""
	}
	if from < 0 || to < 0 || (to > 0 && to <= from) {
		return []*Message{}, true
	}
	var late []int64
	var end int64
	if to > 0 || token != "" {
		r.mu.Lock()
		r.readOn()
		match := r.acceptsLog(token)
		if to > 0 && match {
			late, end = r.lateInLocked(from, to)
		}
		r.mu.Unlock()
		if !match {
			return nil, false
		}
	}
	out := []*Message{}
	for _, m := range groupMsgs(readLines(r.path, r.format, from, to, end, late), true, false) {
		if m.Block == block {
			out = append(out, m)
		}
	}
	return out, true
}

// paneOverview: GET /api/panes/{id}/overview?v=, the card's view of a herdr agent's whole conversation.
func (s *Server) paneOverview(w http.ResponseWriter, r *http.Request) {
	tr, ok := s.paneTranscript(w, r)
	if !ok {
		return
	}
	if tr == nil { // no log yet: nothing to list
		writeJSON(w, 200, chatOverview{})
		return
	}
	s.writeOverview(w, r, tr.path, tr.format)
}

// externalOverview: GET /api/external/{id}/overview?v=, the same for a session outside herdr.
func (s *Server) externalOverview(w http.ResponseWriter, r *http.Request) {
	e := s.viewableByID(r.PathValue("id"))
	if e == nil || e.path == "" {
		writeJSON(w, 404, map[string]any{"error": "这个会话没有记录"})
		return
	}
	s.writeOverview(w, r, e.path, e.format)
}

// transcriptWork: GET /api/transcript/work?kind=&session=&cwd=&from=&to=&block=, the steps of a run of
// work a grouped read of a finished conversation collapsed (its "work" message says from, to and block).
// ponytail: a run comes whole, outputs and all; read each step's own when opened if big runs are slow on phones.
func (s *Server) transcriptWork(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	path, format, err := s.historyTranscript(s.transcriptKindForHistory(q.Get("kind")), q.Get("session"), s.expand(q.Get("cwd")))
	if err != nil {
		writeHistoryErr(w, err)
		return
	}
	s.writeWork(w, r, path, format)
}

func (s *Server) paneWork(w http.ResponseWriter, r *http.Request) {
	tr, ok := s.paneTranscript(w, r)
	if !ok {
		return
	}
	if tr == nil {
		writeJSON(w, 404, map[string]any{"error": "这个 agent 没有会话记录"})
		return
	}
	s.writeWork(w, r, tr.path, tr.format)
}

func (s *Server) externalWork(w http.ResponseWriter, r *http.Request) {
	e := s.viewableByID(r.PathValue("id"))
	if e == nil || e.path == "" {
		writeJSON(w, 404, map[string]any{"error": "这个会话没有记录"})
		return
	}
	s.writeWork(w, r, e.path, e.format)
}

func (s *Server) writeWork(w http.ResponseWriter, r *http.Request, path, format string) {
	q := r.URL.Query()
	from, err1 := strconv.ParseInt(q.Get("from"), 10, 64)
	to, err2 := strconv.ParseInt(orStr(q.Get("to"), "0"), 10, 64)
	if err1 != nil || err2 != nil || q.Get("block") == "" {
		writeJSON(w, 400, map[string]any{"error": "from, to and block say which run to read"})
		return
	}
	msgs, ok := s.overviewReaderOf(path, format).workSteps(from, to, q.Get("block"), q.Get("log"))
	if !ok {
		writeLogChanged(w, r)
		return
	}
	writeJSON(w, 200, map[string]any{"messages": msgs})
}

// transcriptOverview: GET /api/transcript/overview?kind=&session=&cwd=&v=, the same for a finished conversation.
func (s *Server) transcriptOverview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	path, format, err := s.historyTranscript(s.transcriptKindForHistory(q.Get("kind")), q.Get("session"), s.expand(q.Get("cwd")))
	if err != nil {
		writeHistoryErr(w, err)
		return
	}
	s.writeOverview(w, r, path, format)
}

func (s *Server) writeOverview(w http.ResponseWriter, r *http.Request, path, format string) {
	rd := s.overviewReaderOf(path, format)
	if rd == nil {
		writeJSON(w, 404, map[string]any{"error": "这类会话没有概览", "code": "no_overview"})
		return
	}
	q := r.URL.Query()
	o, ok := rd.readOverview(q.Get("v"), q.Get("log"))
	if !ok {
		writeLogChanged(w, r)
		return
	}
	writeJSON(w, 200, o)
}
