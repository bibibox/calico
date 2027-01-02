package calico

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/bibibox/calico/internal/text"
)

// SubagentCall carries structured metadata for a subagent invocation tool call
// (Antigravity invoke_subagent/swarm, Claude Agent/Task, Codex spawn_agent).
type SubagentCall struct {
	Type   string `json:"type,omitempty"`
	Role   string `json:"role,omitempty"`
	Prompt string `json:"prompt,omitempty"`
	Model  string `json:"model,omitempty"`
	ID     string `json:"id,omitempty"`
	// Launched to run on its own: its call is answered at once and stays running till it finishes.
	Background bool  `json:"background,omitempty"`
	launchAt   int64 // its launch result line, even after its completion replaces outAt
}

// DiffStat summarizes line-level additions and removals for an edit tool call.
type DiffStat struct {
	Added   int `json:"added,omitempty"`
	Removed int `json:"removed,omitempty"`
}

// askQA is one question of an ask.
type askQA struct {
	Question string `json:"question"`
	Answer   string `json:"answer,omitempty"`
}

// askReply answers question Index of the ask whose StepID is Ask.
type askReply struct {
	Ask    string `json:"ask"`
	Index  int    `json:"index"`
	Answer string `json:"answer"`
}

// planStep is the state of a single item when the tool reported the plan.
// Times come from observed changes in the transcript, never the tool arguments.
type planStep struct {
	Content   string `json:"content"`
	Status    string `json:"status"`               // pending | in_progress | completed | skipped | failed
	StartedAt int64  `json:"started_at,omitempty"` // Unix ms
	EndedAt   int64  `json:"ended_at,omitempty"`
}

// Message is one entry of the conversation view that wraps an agent terminal.
type Message struct {
	Kind string `json:"kind"` // user | assistant | thought | tool | ask | compaction | retry | refusal | work (a grouped read's collapsed run)
	Text string `json:"text,omitempty"`
	Name string `json:"name,omitempty"` // refusal: the model it went on with, when another
	// ask: the agent's question to the human (Claude's AskUserQuestion, or
	// the Claude app's end-of-turn box); Options are its answers' labels,
	// Output the answer once given, Input a recap that came with it.
	Options []string `json:"options,omitempty"`
	// Its questions, each with its answer once told apart from the rest of Output.
	QA []askQA `json:"qa,omitempty"`
	// user: the answers it brings to questions the agent asked and went on
	// without; Text has them in words, with what was asked.
	Replies []askReply `json:"replies,omitempty"`
	// user: when I sent it, Unix ms, where Codex took it only later (StartedAt):
	// what it asked in between I had not seen.
	SentAt int64 `json:"sent_at,omitempty"`
	// The end-of-turn box's buttons in order, its replies (Options) and app
	// actions; Blocked: the work waits on the answer.
	Actions    []wrapAction  `json:"actions,omitempty"`
	Blocked    bool          `json:"blocked,omitempty"`
	Input      string        `json:"input,omitempty"`
	Detail     string        `json:"detail,omitempty"`
	Output     string        `json:"output,omitempty"`
	Error      bool          `json:"error,omitempty"`
	Subagent   *SubagentCall `json:"subagent,omitempty"`
	PlanSteps  []planStep    `json:"plan_steps,omitempty"`
	Phase      string        `json:"phase,omitempty"`       // assistant: "interim" (timeline note) | ""/"final" (default)
	TurnID     string        `json:"turn_id,omitempty"`     // turn grouping key, advances on each user message
	StepID     string        `json:"step_id,omitempty"`     // stable disclosure key (tool_call_id / byte-offset)
	Category   string        `json:"category,omitempty"`    // tool semantic category: read | search | edit | command | subagent | web
	Status     string        `json:"status,omitempty"`      // running | done | error | interrupted | canceled
	Summary    string        `json:"summary,omitempty"`     // thought first-line summary / tool single-line target
	Label      string        `json:"label,omitempty"`       // a command: what the agent says it does, for its row
	Diff       string        `json:"diff,omitempty"`        // optional unified diff for edit tools
	DiffStat   *DiffStat     `json:"diff_stat,omitempty"`   // {added, removed}
	StartedAt  int64         `json:"started_at,omitempty"`  // Unix ms
	DurationMs int64         `json:"duration_ms,omitempty"` // elapsed ms
	Truncated  bool          `json:"truncated,omitempty"`   // thought body clipped at maxThought
	// The hub's word on how the chat reads (chat_turns.go), on the reads a chat shows.
	Line       int64        `json:"line,omitempty"`       // source offset of the displayed segment (mine already have it in turn_id)
	Block      string       `json:"block,omitempty"`      // the run of work it is a step or note of
	ErrKind    string       `json:"err_kind,omitempty"`   // an API error the agent ran into: api | stream | rate-limit | failed
	Repeats    int          `json:"repeats,omitempty"`    // mine: sent again that many times before an answer
	First      bool         `json:"first,omitempty"`      // mine: the log's first
	Work       *workSummary `json:"work,omitempty"`       // what a run of work did: on its first step, or its "work" stand-in
	To         string       `json:"to,omitempty"`         // a message to a sub-agent (Claude Code's SendMessage): who it is for
	Idle       bool         `json:"idle,omitempty"`       // compaction: Claude Code's own, of a conversation at rest
	PreTokens  int          `json:"pre_tokens,omitempty"` // compaction: the context's size before it
	at         int64        // where in the log its line starts
	outAt      int64        // a tool: where the line that last brought its output or status starts
	endAssumed bool         // ACP: done only because its turn ended cleanly; its own end may still come
	background bool         // Claude task-notification response, for worker settlement
	sent       *agentNote   // the message to another agent it sends (subagent_live.go)
	asked      []askedID    // a Codex ask's questions, as its answers name them
	goesOn     bool         // the last of a page of the log, its turn going on past it

	planWas       *Message // the previous list until a plan result settles or dates the call
	planContinues bool     // an explicit Claude advance/done/start, even after a user interjection
	planClosed    bool     // wrap_up cleared Claude's in-memory list
}

// transcript incrementally parses an agent's JSONL session log.
type transcript struct {
	turnAsks []*Message // codex: what its running turn asked and went on without
	saidAt   int64      // codex: when my last message that answers none was sent, Unix ms

	path               string
	format             string // claude | codex | agy | acp | cursor-store | cursor-transcript
	offset             int64
	storeMod           int64 // cursor-store: stat fingerprint of last SQLite read
	msgs               []*Message
	tools              map[string]*Message
	pending            []*Message // agy: tool calls waiting for their output, in order
	lastID             string
	idAt               int64    // claude: where the first line of the API message lastID names starts
	askedAt            int64    // a Claude sub-agent's log: where another agent's latest message to it starts; its chat shows none
	turnID             string   // current turn_id (immutable byte-offset key of the turn's user line)
	headTurn           string   // the turn a read begun mid-turn starts in, till its own first user line (fillHeadTurn)
	stepLine           int64    // the line the last synthesized step id came from
	stepN              int      // steps synthesized from that line so far
	lastPlan           *Message // latest update_steps / TodoWrite / update_plan tool call across the full log
	dropped            int      // messages trimmed off the front, so positions stay stable
	userCount          int      // monotonic total user messages parsed in this transcript
	turnEndUserCount   int      // userCount at the latest explicit terminal turn-completion event (end_turn / result / task_complete / turn_ended)
	turnEndClean       bool     // true iff the latest explicit turn-end matched the current turn cleanly with no subsequent tool_use/error
	turnEnded          bool     // the log ends on a turn's end, a background task's turn too: nothing runs on in it
	sawExplicitTurnEnd bool     // true once any explicit turn-end event (e.g. ACP turn_end/result) was parsed from this log
	rawAssistantCount  int      // monotonic count of raw assistant/reasoning/tool records parsed
	lastForegroundRaw  int      // ordinal of the last raw assistant record outside a task notification
	lastRawAssistantAt int64    // timestamp of lastForegroundRaw
	lastBackgroundRaw  int      // ordinal of the last raw assistant record in a task notification
	lastBackgroundAt   int64    // timestamp of lastBackgroundRaw
	backgroundTurn     bool     // current Claude input came from a background task notification
	usage              ctxUsage // latest context usage the read range reported; a compaction clears it
	compactedAt        int64    // Unix ms of the latest context compaction in the read range
	preTokens          int      // what Claude's next compaction summary replaces (its compact_boundary)
	partial            bool     // offset may be mid-line: skip to the next line first
	began              int64    // where reading started (0: the top of the log)
	lineAt             int64    // where the line being parsed starts
	limit              int64    // stop reading here (0: at the end)
	sidechain          bool     // a Claude sub-agent's own log (subagents.go): its lines are all sidechain
	maker              *string  // agy: the conversation that made this one, "" for one of mine; looked up at its first system message
	top                int64    // a Codex child's or a side chat's own part starts here, past its parent's history: its log's top (-1: not written yet)
	side               bool     // a side chat's log: from top, it shows from its first question on
	// Offsets above are in the history the log continues (codex_history.go)
	// and its own lines after it; base is nil for a log of its own.
	base     codexBase
	baseRead bool  // base was looked up
	baseErr  error // why the base cannot be read
	// A reader of the whole log (chat_overview.go) sees every message as it is
	// read, before any trimming. Starting over drops it.
	onAdd  func(*Message)
	pageAt []int64 // the overview's line offsets before grouping, one per message a page may read
	// It sees each background task's state change in the log too, as its lines are read (subagents.go): a
	// sub-agent launched or resumed, a command launched or stopped, either's notice. bgUses are the calls
	// that start or stop a command, waiting on their results.
	onTask   func(taskEvent)
	onNote   func(agentNote) // and each message between agents (subagent_live.go)
	bgUses   map[string]bgUse
	enqueued map[string][]int64 // task notices taken in as enqueued, not delivered yet: their text, when
	queued   []queuedMsg        // my messages Claude Code holds till its agent takes them, oldest first (queueLine)
	popped   []queuedMsg        // those taken back into its input box since last cleared (withdrawQueued)

	writing    *Message            // what its agent is writing now, not in the log yet (agent_writing.go)
	wraps      map[string]*Message // wrap_up calls waiting on their results: one shows once it was taken
	planSought bool                // the plan before this read was looked for (takePlan)

	rejectedTools map[string]bool // reverse scan: failed results seen before their calls
}

// history is what the log continues. ok is false while a Codex rollout's
// first line is still being written. A base that cannot be read leaves the
// log's own lines to show, under a notice (a fork from it is refused).
func (t *transcript) history() (codexBase, bool) {
	if t.format != "codex" || t.baseRead {
		return t.base, true
	}
	b, err := codexHistoryBase(t.path)
	if errors.Is(err, errCodexHeadPending) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, errZstLog) {
		return nil, false
	}
	if err != nil {
		log.Printf("codex history of %s: %v", t.path, err)
	}
	t.base, t.baseRead, t.baseErr = b, true, err
	return b, true
}

// restart is a new read of the same log, knowing what it continues.
func (t *transcript) restart() *transcript {
	n := newTranscript(t.path, t.format)
	n.base, n.baseRead, n.baseErr = t.base, t.baseRead, t.baseErr
	return n
}

// size is how long the history it reads is.
func (t *transcript) size() (int64, bool) {
	b, ok := t.history()
	n, err := logLen(t.path)
	if !ok || err != nil {
		return 0, false
	}
	return b.size() + n, true
}

func (t *transcript) noteRawAssistant(tsMs int64) {
	t.rawAssistantCount++
	if t.backgroundTurn {
		t.lastBackgroundRaw = t.rawAssistantCount
		t.lastBackgroundAt = max(t.lastBackgroundAt, tsMs)
	} else {
		t.lastForegroundRaw = t.rawAssistantCount
		t.lastRawAssistantAt = max(t.lastRawAssistantAt, tsMs)
	}
}

// runningForegroundTool: a tool call its turn waits for. A sub-agent launched
// to run on its own stays "running" past the turn's end.
func runningForegroundTool(m *Message) bool {
	return m.Kind == "tool" && strings.EqualFold(strings.TrimSpace(m.Status), "running") && !(m.Subagent != nil && m.Subagent.Background)
}

// finishRunningToolsInCurrentTurn marks done the foreground calls a cleanly
// ended ACP turn left running: some providers omit a call's last update. How
// long such a call took stays unknown.
func (t *transcript) finishRunningToolsInCurrentTurn() (changed bool) {
	for i := len(t.msgs) - 1; i >= 0; i-- {
		m := t.msgs[i]
		if m.TurnID != t.curTurnID() || m.Kind == "user" {
			break
		}
		if !m.background && runningForegroundTool(m) {
			m.Status, m.endAssumed, m.outAt, changed = "done", true, t.lineAt, true
		}
	}
	return changed
}

// hasRunningToolInCurrentTurn reports whether the current foreground turn
// still has an unfinished tool call in flight.
func (t *transcript) hasRunningToolInCurrentTurn() bool {
	if t == nil {
		return false
	}
	for i := len(t.msgs) - 1; i >= 0; i-- {
		m := t.msgs[i]
		if m == nil {
			continue
		}
		if t.turnID != "" && m.TurnID != "" && m.TurnID != t.turnID {
			break
		}
		if m.Kind == "user" {
			break
		}
		if m.background {
			continue
		}
		if runningForegroundTool(m) {
			return true
		}
	}
	return false
}

// currentTurnTailIsError reports whether the latest substantive foreground
// message in the current turn is a tool error or an assistant API/error banner
// without a clean subsequent recovery.
func (t *transcript) currentTurnTailIsError() bool {
	if t == nil {
		return false
	}
	for i := len(t.msgs) - 1; i >= 0; i-- {
		m := t.msgs[i]
		if m == nil {
			continue
		}
		if t.turnID != "" && m.TurnID != "" && m.TurnID != t.turnID {
			break
		}
		if m.Kind == "user" {
			break
		}
		if m.Kind == "thought" || m.background {
			continue
		}
		if m.Kind == "tool" {
			return m.Error || strings.EqualFold(strings.TrimSpace(m.Status), "error")
		}
		if m.Kind == "assistant" {
			return m.Error || routerTranscriptAssistantLooksError(strings.TrimSpace(m.Text))
		}
		return false
	}
	return false
}

const (
	maxMessages         = 60      // what a viewer gets first; older ones load on demand
	maxTailTurnMessages = 240     // bounded lookback for a single long turn without a user boundary in the last maxMessages
	maxTailTurnBytes    = 4 << 20 // max tail byte window grown while looking back for a single long turn's starting user
	maxOutput           = 1600
	maxInput            = 400
	maxDetail           = 2400
	maxThought          = 8000
	maxDiff             = 4000
)

// resolveTranscriptPath maps Antigravity's compact transcript.jsonl to its
// sibling transcript_full.jsonl when present, since transcript.jsonl clips
// long fields while transcript_full.jsonl keeps the full text line for line.
func resolveTranscriptPath(path, format string) string {
	if format == "agy" && strings.HasSuffix(path, "transcript.jsonl") {
		if full := strings.TrimSuffix(path, "transcript.jsonl") + "transcript_full.jsonl"; full != path && isFile(full) {
			return full
		}
	}
	return path
}

func newTranscript(path, format string) *transcript {
	path = resolveTranscriptPath(path, format)
	t := &transcript{path: path, format: format, tools: map[string]*Message{}}
	switch format {
	case "claude":
		t.sidechain = isClaudeSubagentLog(path)
	case "codex":
		if c := codexChildOf(path); c != nil {
			start, ok := c.ownStart()
			t.top, t.baseRead = start, true // its own lines only: what it was handed shows in its parent
			if !ok {
				t.top = -1
			}
		}
	}
	if start, ok := sideChatStart(path, format); ok {
		t.top, t.side = start, true
	}
	return t
}

func clipRaw(s string, n int) string { return text.ClipRaw(s, n) }

func clip(s string, n int) string {
	return clipRaw(strings.TrimSpace(s), n)
}

func clipThoughtRaw(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	return clipRaw(s, n), true
}

func clipThought(s string, n int) (string, bool) {
	return clipThoughtRaw(strings.TrimSpace(s), n)
}

// update reads any complete lines appended since the last call. It reports
// whether the conversation changed.
func (t *transcript) update() bool {
	if t.format == "cursor-store" {
		return t.loadCursorStore(false)
	}
	// If an Antigravity session was opened while only compact transcript.jsonl
	// existed and sibling transcript_full.jsonl appeared afterwards, upgrade to
	// the full log once it has caught up so truncated_fields never persist in
	// live views.
	if t.limit == 0 && t.format == "agy" && strings.HasSuffix(t.path, "transcript.jsonl") {
		if full := resolveTranscriptPath(t.path, t.format); full != t.path {
			if ffi, err := os.Stat(full); err == nil && ffi.Mode().IsRegular() && ffi.Size() > 0 {
				next := newTranscript(full, t.format)
				if ffi.Size() > 1<<20 {
					next.openView() // the same ids the view had
				} else {
					next.update()
				}
				if len(next.msgs) > 0 && (ffi.Size() > 1<<20 || len(next.msgs) >= len(t.msgs)) {
					*t = *next
					return true
				}
			}
		}
	}
	b, ok := t.history()
	if !ok {
		return false
	}
	if t.top < 0 { // a child whose own part is not written yet: nothing of its own to read
		return false
	}
	if t.offset < t.top { // a read reaching back past a child's own part starts with it, as at the top of a log
		t.offset, t.partial = t.top, false
	}
	if n, err := logLen(t.path); err != nil || b.size()+n == t.offset {
		return false
	}
	f, n, err := openLog(t.path)
	if err != nil {
		return false
	}
	defer f.Close()
	if b.size()+n == t.offset {
		return false
	}
	if b.size()+n < t.offset { // rewritten
		*t = *newTranscript(t.path, t.format)
		if b, ok = t.history(); !ok {
			return false
		}
	}
	var src io.Reader = f
	if b == nil {
		f.Seek(t.offset, io.SeekStart)
	} else { // past the base, only the fork's own log is read
		h := &histFile{base: b, leaf: f, pos: t.offset}
		defer h.Close()
		src = h
	}
	r := bufio.NewReaderSize(src, 1<<20)
	if t.partial {
		skip, err := r.ReadBytes('\n')
		if err != nil {
			return false
		}
		t.offset += int64(len(skip))
		t.partial = false
		t.began = t.offset
	}
	changed := false
	if t.offset == 0 && t.baseErr != nil { // at the top, where the history it continues would be
		t.lineAt, changed = 0, true
		t.add(&Message{Kind: "assistant", Text: "⚠ 继承的历史记录不可用，只显示分叉后的内容：" + t.baseErr.Error()})
	}
	for t.limit == 0 || t.offset < t.limit {
		line, err := r.ReadBytes('\n')
		if err != nil { // incomplete trailing line: retry next tick
			break
		}
		t.lineAt = t.offset
		t.offset += int64(len(line))
		changed = t.line(line) || changed
	}
	if len(t.msgs) > maxMessages*2 && t.limit == 0 { // a bounded read keeps all it reads
		if len(t.msgs) > maxTailTurnMessages || t.hasUserInLast(maxMessages) {
			if keepFrom := t.webStart(); keepFrom > 0 { // the chat's view, whose turns start at or before the raw one's
				t.dropped += keepFrom
				t.msgs = append([]*Message(nil), t.msgs[keepFrom:]...)
			}
		}
	}
	return changed
}

// openTail reads only the end of a long log: enough of it to fill the view,
// growing the window when the last few megabytes hold too few messages or when
// a single long turn has not yet reached its starting user message within the
// bounded lookback cap. A 40 MB Claude session otherwise takes most of a second
// to open.
func (t *transcript) openTail() {
	if t.format == "cursor-store" {
		t.loadCursorStore(true)
		return
	}
	size, ok := t.size()
	if !ok {
		return
	}
	for win := int64(1 << 20); ; win *= 4 {
		*t = *t.restart()
		if win >= size {
			t.update()
			return
		}
		t.offset, t.partial = size-win, true
		t.update()
		if len(t.msgs) >= maxMessages/2 {
			// Read further back while the turn the view begins in starts before the read.
			if i, _ := turnStart(t.msgs, t.tailStart()); i < 0 && len(t.msgs) < maxTailTurnMessages && t.dropped == 0 && win < maxTailTurnBytes {
				continue
			}
			t.seekPlan()
			return
		}
	}
}

// openView is openTail for a chat to show: its first messages filed under their turn.
func (t *transcript) openView() {
	t.openTail()
	t.fillHeadTurn()
}

// latestPlanBefore is the latest plan before a read that found none from
// before on. Past a base, the fork's own log is scanned, then the base's
// latest plan, found once per base, stands in.
func (t *transcript) latestPlanBefore(before int64) *Message {
	if t.top > 0 && t.base == nil { // a child's own part: no plan of its parent's from before it
		f, _, err := openLog(t.path)
		if err != nil {
			return nil
		}
		defer f.Close()
		lo := max(t.top, before-planScanMaxBackScan)
		return findLatestPlanInRange(f, t.format, lo, before, lo == t.top)
	}
	if t.base == nil {
		return findLatestPlanBefore(t.path, t.format, before)
	}
	f, _, err := openLog(t.path)
	if err != nil {
		return nil
	}
	defer f.Close()
	h := &histFile{base: t.base, leaf: f}
	defer h.Close()
	if own := max(t.base.size(), t.top); before > own {
		lo := max(own, before-planScanMaxBackScan)
		if m := findLatestPlanInRange(h, t.format, lo, before, lo == own); m != nil || lo > own {
			return m
		}
	}
	if t.side {
		return nil // nor its source's
	}
	return h.basePlan()
}

func isPlanToolName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "update_steps", "todowrite", "todo_write", "update_plan",
		planTool: // the Claude desktop app's plan
		return true
	}
	return false
}

// stampPlan carries times across snapshots only when the same step is still
// in the same place. A new attempt starts its own clock.
func (m *Message) stampPlan(was []planStep, at int64) {
	for i := range m.PlanSteps {
		s := &m.PlanSteps[i]
		var prev planStep
		if i < len(was) && was[i].Content == s.Content {
			prev = was[i]
		}
		s.StartedAt, s.EndedAt = 0, 0
		switch {
		case s.Status == "pending":
		case s.Status == prev.Status:
			s.StartedAt, s.EndedAt = prev.StartedAt, prev.EndedAt
		case s.Status == "in_progress":
			s.StartedAt = max(at, 0)
		case prev.Status == "in_progress" || prev.Status == "pending":
			s.StartedAt = prev.StartedAt
			if at >= s.StartedAt {
				s.EndedAt = at
			}
		}
	}
}

// A list first seen mid-turn may repeat a step started before the read.
func (t *transcript) datePlan(m, p *Message) {
	var was []planStep
	if p != nil && p.Name == m.Name && (p.TurnID == m.TurnID || m.planContinues) {
		was = p.PlanSteps
	}
	at := m.StartedAt
	if t.began > 0 && t.turnID == "" && len(was) == 0 {
		at = 0
	}
	m.stampPlan(was, at)
}

// notePlan is also called for ACP, where a tool may get its input after add.
func (t *transcript) notePlan(m *Message) {
	if t.rejectedTools[m.callKey()] {
		return
	}
	t.datePlan(m, t.lastPlan)
	if t.format == "claude" || t.format == "agy" || isACPFormat(t.format) || m.Name == planTool {
		m.planWas = t.lastPlan
	}
	t.lastPlan = m
}

// takePlan reads an update_plan call into m, the list as it stands after it.
// A read that began after the list was made looks back for it. One that says
// nothing of a list known here stays a plain step.
func (t *transcript) takePlan(m *Message, raw json.RawMessage) {
	var c planCall
	if !toolArgs(raw, &c) {
		return
	}
	var was []planStep
	intro := clip(c.Intro, maxInput)
	if c.Items == nil || t.limit == 0 { // even a replacement can be refused
		t.seekPlan()
	}
	if p := t.lastPlan; c.Items == nil && p != nil && p.Name == planTool && !p.planClosed {
		was, intro = p.PlanSteps, p.Text
	}
	if steps, ok := c.apply(was); ok {
		m.setPlan(steps, "")
		m.Text, m.planContinues = intro, c.Items == nil
	}
}

// seekPlan looks, once, for the plan made before this read began.
func (t *transcript) seekPlan() {
	if t.lastPlan == nil && t.began > 0 && !t.planSought && t.path != "" {
		t.planSought = true
		t.lastPlan = t.latestPlanBefore(t.began)
	}
}

// callKey is the StepID of m's call as its result names it: an ACP one also
// says where the call began.
func (m *Message) callKey() string {
	return strings.TrimSuffix(m.StepID, fmt.Sprintf(":%d", m.at))
}

// A result can be in this read while the call is in an earlier chunk.
func (t *transcript) planFailed(id string) bool {
	if id == "" {
		return false
	}
	key := "tool:" + id
	if t.rejectedTools != nil {
		t.rejectedTools[key] = true
	} else if t.began > 0 && t.limit == 0 {
		t.seekPlan()
		if p := t.lastPlan; p != nil && p.at < t.began && p.callKey() == key {
			t.lastPlan = t.latestPlanBefore(p.at)
			return true
		}
	}
	return false
}

// A failed call leaves the previous plan in effect.
func (t *transcript) planTaken(m *Message, refused bool) {
	if refused {
		if t.lastPlan == m {
			t.lastPlan = m.planWas
			if t.limit == 0 {
				t.seekPlan()
			}
		} else {
			for p := t.lastPlan; p != nil; p = p.planWas {
				if p.planWas == m {
					p.planWas = m.planWas
					break
				}
			}
		}
		m.PlanSteps, m.Text, m.Input, m.Summary, m.Detail = nil, "", "", "", ""
	}
	m.planWas = nil
}

// wrapUp shows m, a wrap_up its result says was taken, and checks off this
// turn's plan.
func (t *transcript) wrapUp(m *Message) {
	if t.limit == 0 { // a page of the log shows no plan from before it
		t.seekPlan()
	}
	if p := t.lastPlan; p != nil && p.Name == planTool {
		p.planClosed = true
		if p.TurnID == t.curTurnID() {
			steps := slices.Clone(p.PlanSteps)
			for i := range steps {
				steps[i].Status = "completed"
			}
			was := p.PlanSteps
			p.setPlan(steps, "")
			p.stampPlan(was, m.StartedAt)
		}
	}
	t.add(m)
}

const (
	planScanDefaultChunk = 512 << 10
	planScanMaxLineChunk = 16 << 20
	planScanMaxBackScan  = 64 << 20
	planScanACPOverlap   = 64 << 10
	planScanMarkerLen    = 16
)

func isACPFormat(format string) bool {
	return format == "doubao" || format == "cursor" || format == "pi" || format == "omp" || format == "acp"
}

func hasPrefixASCIIFold(b []byte, lower string) bool {
	if len(b) < len(lower) {
		return false
	}
	for i := 0; i < len(lower); i++ {
		c := b[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}

func chunkHasPlanMarker(b []byte) bool {
	// All four names have d as their third byte. Let IndexByte skip the rest
	// of a long log instead of testing a prefix at every t and u.
	for _, d := range []byte("dD") {
		for i := 2; i < len(b); i++ {
			n := bytes.IndexByte(b[i:], d)
			if n < 0 {
				break
			}
			i += n
			s := b[i-2:]
			if hasPrefixASCIIFold(s, "update_steps") || hasPrefixASCIIFold(s, "update_plan") ||
				hasPrefixASCIIFold(s, "todowrite") || hasPrefixASCIIFold(s, "todo_write") {
				return true
			}
		}
	}
	return false
}

// findLineStartAtOrBefore locates the byte offset of the line start at or
// immediately before anchor. It returns (offset, true) when offset starts on a
// line boundary (0 or immediately after '\n'), or (anchor, false) if a single
// line spans more than maxBack bytes before anchor.
func findLineStartAtOrBefore(f io.ReaderAt, anchor, maxBack int64) (int64, bool) {
	if anchor <= 0 {
		return 0, true
	}
	floor := int64(0)
	if anchor > maxBack {
		floor = anchor - maxBack
	}
	end := anchor
	step := int64(4 << 10)
	var buf []byte
	for end > floor {
		start := end - step
		if start < floor {
			start = floor
		}
		want := int(end - start)
		if cap(buf) < want {
			buf = make([]byte, want)
		} else {
			buf = buf[:want]
		}
		n, _ := f.ReadAt(buf, start)
		if n < want {
			return anchor, false
		}
		if idx := bytes.LastIndexByte(buf[:n], '\n'); idx >= 0 {
			return start + int64(idx) + 1, true
		}
		if start == 0 {
			return 0, true
		}
		end = start
		if step < planScanDefaultChunk {
			step *= 4
			if step > planScanDefaultChunk {
				step = planScanDefaultChunk
			}
		}
	}
	return anchor, false
}

// Keep the literal prefixes separate so scans can skip unrelated log bytes.
var (
	claudeToolError = regexp.MustCompile(`"is_error"\s*:\s*true`)
	acpToolError    = regexp.MustCompile(`"error"\s*:\s*true`)
	acpFailedStatus = regexp.MustCompile(`"status"\s*:\s*"(?i:failed|error)"`)
)

// Only a hint; the parser checks the result type, error and call ID.
func planFailure(format string, b []byte) bool {
	if format == "claude" {
		return claudeToolError.Match(b)
	}
	return isACPFormat(format) && (acpToolError.Match(b) || acpFailedStatus.Match(b))
}

// findLatestPlanInRange scans backwards within [minStart, before) for the most
// recent structured plan/todo tool call. When minStartAligned is true, minStart
// is known to lie on a line boundary and is not skipped to the next '\n'.
func findLatestPlanInRange(f io.ReaderAt, format string, minStart, before int64, minStartAligned bool) *Message {
	if before <= 0 || minStart >= before {
		return nil
	}
	if minStart < 0 {
		minStart = 0
		minStartAligned = true
	}
	if before-minStart > planScanMaxBackScan {
		minStart = before - planScanMaxBackScan
		minStartAligned = false
	}
	if minStart == 0 {
		minStartAligned = true
	}
	isACP := isACPFormat(format)
	rejected := map[string]bool{}
	end := before
	chunkSize := int64(planScanDefaultChunk)
	var buf []byte
	for end > minStart {
		start := end - chunkSize
		if start < minStart {
			start = minStart
		}
		readEnd := end
		if isACP && end < before {
			readEnd = end + planScanACPOverlap
			if readEnd > before {
				readEnd = before
			}
		}
		want := int(readEnd - start)
		if cap(buf) < want {
			buf = make([]byte, want)
		} else {
			buf = buf[:want]
		}
		n, _ := f.ReadAt(buf, start)
		if n <= 0 {
			break
		}
		buf = buf[:n]
		coreLen := int(end - start)
		if coreLen > len(buf) {
			coreLen = len(buf)
		}
		var aligned []byte
		var nextEnd int64
		alignedAt := start // where aligned starts
		if start > minStart || !minStartAligned {
			nl := bytes.IndexByte(buf[:coreLen], '\n')
			if nl < 0 || nl == coreLen-1 || start+int64(nl)+1 >= end {
				if start == minStart || chunkSize >= planScanMaxLineChunk {
					break
				}
				chunkSize *= 2
				continue
			}
			aligned, alignedAt = buf[nl+1:], start+int64(nl)+1
			if start == minStart {
				nextEnd = minStart
			} else {
				nextEnd = start + int64(nl) + 1
			}
		} else {
			aligned = buf
			nextEnd = minStart
		}
		if readEnd > end && readEnd < before {
			if lastNL := bytes.LastIndexByte(aligned, '\n'); lastNL >= 0 {
				aligned = aligned[:lastNL+1]
			}
		}
		chunkSize = planScanDefaultChunk
		if chunkHasPlanMarker(aligned) || planFailure(format, aligned) {
			lines := bytes.Split(aligned, []byte{'\n'})
			if isACP {
				tmp := &transcript{format: format, tools: map[string]*Message{}, lineAt: alignedAt, began: alignedAt, rejectedTools: rejected}
				for _, ln := range lines {
					if len(ln) > 0 {
						tmp.line(ln)
					}
					tmp.lineAt += int64(len(ln)) + 1
				}
				if tmp.lastPlan != nil {
					return tmp.lastPlan
				}
			} else {
				at := alignedAt + int64(len(aligned)) + 1
				for i := len(lines) - 1; i >= 0; i-- {
					ln := lines[i]
					at -= int64(len(ln)) + 1 // where ln starts
					if len(ln) == 0 || !chunkHasPlanMarker(ln) && !planFailure(format, ln) {
						continue
					}
					tmp := &transcript{format: format, tools: map[string]*Message{}, lineAt: at, began: at, rejectedTools: rejected}
					tmp.line(ln)
					p := tmp.lastPlan
					if p != nil && p.Name == planTool {
						p = replayPlan(f, format, at, before) // with the changes to it since; nil: it was refused
					}
					if p != nil {
						return p
					}
				}
			}
		}
		end = nextEnd
	}
	return nil
}

// replayPlan is the plan the update_plan list on the line at from has become by
// before: the calls since only say what changed. It stands in the turn before
// is in only if that is the turn it was last changed in.
func replayPlan(f io.ReaderAt, format string, from, before int64) *Message {
	t := &transcript{format: format, tools: map[string]*Message{}, offset: from, began: from}
	for r := bufio.NewReaderSize(io.NewSectionReader(f, from, before-from), 1<<20); ; {
		line, err := r.ReadBytes('\n')
		t.lineAt = t.offset
		t.offset += int64(len(line))
		t.line(line) // a last line cut short reads as nothing
		if err != nil {
			break
		}
	}
	if p := t.lastPlan; p != nil {
		if p.TurnID != t.curTurnID() {
			p.TurnID = ""
		} else {
			p.TurnID = headTurnID
		}
	}
	return t.lastPlan
}

// findLatestPlanBefore scans backwards from `before` for the most recent
// structured plan/todo tool call when openTail's initial byte window started
// past the last update_steps / TodoWrite / update_plan entry.
func findLatestPlanBefore(path, format string, before int64) *Message {
	if before <= 0 || path == "" {
		return nil
	}
	f, _, err := openLog(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	minStart := int64(0)
	if before > planScanMaxBackScan {
		minStart = before - planScanMaxBackScan
	}
	return findLatestPlanInRange(f, format, minStart, before, minStart == 0)
}

// findLatestPlanIncremental scans only the newly appended region starting at
// the line boundary near prevSize (plus a 64 KiB lookback for ACP tool call
// updates that span separate JSONL lines).
func findLatestPlanIncremental(path, format string, prevSize, before int64) (*Message, bool) {
	if before <= 0 || path == "" {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	anchor := prevSize
	if isACPFormat(format) {
		anchor -= planScanACPOverlap
		if anchor < 0 {
			anchor = 0
		}
	}
	if before-anchor > planScanMaxBackScan {
		return findLatestPlanInRange(f, format, before-planScanMaxBackScan, before, false), true
	}
	minStart, aligned := findLineStartAtOrBefore(f, anchor, planScanMaxLineChunk)
	return findLatestPlanInRange(f, format, minStart, before, aligned), true
}

// TodoProgress summarizes an active agent's latest structured plan/todo list
// (from update_steps / TodoWrite / update_plan) for compact sidebar display.
type TodoProgress struct {
	Done    int    `json:"done"`
	Total   int    `json:"total"`
	Step    int    `json:"step,omitempty"`    // 1-based active step index (or Done when none active)
	Current string `json:"current,omitempty"` // active step title (empty when all done)
}

type todoCacheEntry struct {
	size    int64
	modNano int64
	format  string
	todo    *TodoProgress
}

var todoCache = struct {
	sync.Mutex
	m map[string]todoCacheEntry
}{m: map[string]todoCacheEntry{}}

func cloneTodoProgress(p *TodoProgress) *TodoProgress {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

func parseTodoProgressFromPlan(m *Message) *TodoProgress {
	if m == nil || len(m.PlanSteps) == 0 {
		return nil
	}
	todo := &TodoProgress{Total: len(m.PlanSteps)}
	var pending string
	for i, s := range m.PlanSteps {
		switch s.Status {
		case "completed":
			todo.Done++
		case "in_progress":
			if todo.Step == 0 {
				todo.Step, todo.Current = i+1, s.Content
			}
		case "pending":
			if pending == "" {
				pending = s.Content
			}
		}
	}
	if todo.Step == 0 {
		todo.Step = todo.Done
		if todo.Done < todo.Total {
			todo.Current = firstNonEmpty(pending, m.PlanSteps[0].Content)
		}
	}
	todo.Current = clipWorkerSummaryRunes(strings.Join(strings.Fields(todo.Current), " "), 80)
	return todo
}

// A delta or rejection may need the last list from before this append.
func planTouched(path, format string, from, to int64) bool {
	from = max(0, from-planScanMarkerLen) // one cut in two there
	if to-from > planScanMaxLineChunk {
		return true
	}
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	b := make([]byte, to-from)
	n, _ := f.ReadAt(b, from)
	return planFailure(format, b[:n]) || format == "claude" && (bytes.Contains(b[:n], []byte("update_plan")) || bytes.Contains(b[:n], []byte("__wrap_up")))
}

// transcriptTodoProgress returns the latest structured todo/plan progress from
// a transcript file, reusing chat.go's reverse plan scanner with a stat-keyed
// cache so unchanged logs incur zero file reads and pure-append active logs
// only scan newly appended bytes.
func transcriptTodoProgress(path, format string) *TodoProgress {
	path = resolveTranscriptPath(strings.TrimSpace(path), format)
	if path == "" {
		return nil
	}
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() || fi.Size() <= 0 {
		todoCache.Lock()
		delete(todoCache.m, path)
		todoCache.Unlock()
		return nil
	}
	size, modNano := fi.Size(), fi.ModTime().UnixNano()
	todoCache.Lock()
	ent, hasEnt := todoCache.m[path]
	todoCache.Unlock()
	if hasEnt && ent.size == size && ent.modNano == modNano && ent.format == format {
		return cloneTodoProgress(ent.todo)
	}

	var todo *TodoProgress
	grew := hasEnt && ent.format == format && ent.size > 0 && ent.size < size
	if grew && (format == "claude" || isACPFormat(format)) && planTouched(path, format, ent.size, size) {
		grew = false // a call that only changes the list reads from the list on
	}
	if grew {
		plan, ok := findLatestPlanIncremental(path, format, ent.size, size)
		if !ok {
			return nil
		}
		if plan != nil {
			todo = parseTodoProgressFromPlan(plan)
		} else {
			todo = cloneTodoProgress(ent.todo)
		}
	} else {
		plan := findLatestPlanBefore(path, format, size)
		todo = parseTodoProgressFromPlan(plan)
	}

	todoCache.Lock()
	if len(todoCache.m) >= 128 {
		todoCache.m = map[string]todoCacheEntry{}
	}
	todoCache.m[path] = todoCacheEntry{size: size, modNano: modNano, format: format, todo: cloneTodoProgress(todo)}
	todoCache.Unlock()
	return todo
}

// msgSync sends a transcript to one viewer as patches: the first carries the
// whole view, later ones only the messages from the first one that changed
// (a tool call gets its output, a new message lands), or a compact append_text
// delta when only the trailing assistant message grew its text suffix.
// Each patch names its sync and count (Sync, Seq): a viewer applies an
// increment only on top of the patch before it from the same sync.
type msgSync struct {
	hasSent  bool
	base     int
	sent     []msgSnapshot
	livePlan *Message // an app-server snapshot outside the transcript
	hasPlan  bool
	sentPlan msgSnapshot
	id       uint64 // from msgSyncIDs, taken by the first patch
	seq      int

	sentQueued []queuedMsg
}

var msgSyncIDs atomic.Uint64

// msgSnapshot holds a comparable value snapshot of Message so msgSync.patch
// can diff a 60-message view in O(N) pointer/header comparisons with zero
// json.Marshal allocations per tick.
type msgSnapshot struct {
	kind, text, name, input, detail, output, phase, turnID, stepID, category, status, summary, diff string
	block, errKind, label                                                                           string
	errFlag, truncated, first, idle                                                                 bool
	startedAt, durationMs, at, sentAt                                                               int64
	repeats, preTokens                                                                              int
	options                                                                                         []string
	actions                                                                                         []wrapAction
	planSteps                                                                                       []planStep
	qa                                                                                              []askQA
	replies                                                                                         []askReply
	blocked                                                                                         bool
	hasSubagent                                                                                     bool
	subagent                                                                                        SubagentCall
	hasDiffStat                                                                                     bool
	diffStat                                                                                        DiffStat
	hasWork                                                                                         bool
	work                                                                                            workSummary
}

func snapshotMessage(m *Message) msgSnapshot {
	if m == nil {
		return msgSnapshot{}
	}
	s := msgSnapshot{
		kind:       m.Kind,
		text:       m.Text,
		name:       m.Name,
		input:      m.Input,
		detail:     m.Detail,
		output:     m.Output,
		phase:      m.Phase,
		turnID:     m.TurnID,
		stepID:     m.StepID,
		category:   m.Category,
		status:     m.Status,
		summary:    m.Summary,
		diff:       m.Diff,
		block:      m.Block,
		errKind:    m.ErrKind,
		errFlag:    m.Error,
		truncated:  m.Truncated,
		first:      m.First,
		startedAt:  m.StartedAt,
		durationMs: m.DurationMs,
		at:         m.at,
		sentAt:     m.SentAt,
		repeats:    m.Repeats,
		label:      m.Label,
		idle:       m.Idle,
		preTokens:  m.PreTokens,
		actions:    slices.Clone(m.Actions),
		planSteps:  slices.Clone(m.PlanSteps),
		qa:         slices.Clone(m.QA),
		replies:    slices.Clone(m.Replies),
		blocked:    m.Blocked,
	}
	if len(m.Options) > 0 {
		s.options = append([]string(nil), m.Options...)
	}
	if m.Subagent != nil {
		s.hasSubagent = true
		s.subagent = *m.Subagent
	}
	if m.DiffStat != nil {
		s.hasDiffStat = true
		s.diffStat = *m.DiffStat
	}
	if m.Work != nil {
		s.hasWork = true
		s.work = *m.Work
	}
	return s
}

// sameMsg: s is a snapshot of m, whatever has changed in it since.
func (s *msgSnapshot) sameMsg(m *Message) bool {
	return s.at == m.at && s.kind == m.Kind && s.stepID == m.StepID && s.turnID == m.TurnID
}

func msgSnapshotMetaEqual(s *msgSnapshot, m *Message) bool {
	if m == nil {
		return false
	}
	if s.kind != m.Kind || s.name != m.Name || s.input != m.Input || s.detail != m.Detail ||
		s.output != m.Output || s.phase != m.Phase || s.turnID != m.TurnID || s.stepID != m.StepID ||
		s.category != m.Category || s.status != m.Status || s.summary != m.Summary || s.diff != m.Diff ||
		s.errFlag != m.Error || s.truncated != m.Truncated || s.startedAt != m.StartedAt || s.durationMs != m.DurationMs ||
		s.block != m.Block || s.errKind != m.ErrKind || s.first != m.First || s.repeats != m.Repeats || s.at != m.at ||
		s.label != m.Label || s.sentAt != m.SentAt || s.idle != m.Idle || s.preTokens != m.PreTokens {
		return false
	}
	if s.hasWork != (m.Work != nil) || (s.hasWork && s.work != *m.Work) {
		return false
	}
	if s.blocked != m.Blocked || !slices.Equal(s.actions, m.Actions) || !slices.Equal(s.options, m.Options) || !slices.Equal(s.planSteps, m.PlanSteps) ||
		!slices.Equal(s.qa, m.QA) || !slices.Equal(s.replies, m.Replies) {
		return false
	}
	if s.hasSubagent != (m.Subagent != nil) || (s.hasSubagent && s.subagent != *m.Subagent) {
		return false
	}
	if s.hasDiffStat != (m.DiffStat != nil) || (s.hasDiffStat && s.diffStat != *m.DiffStat) {
		return false
	}
	return true
}

func msgSnapshotEqual(s *msgSnapshot, m *Message) bool {
	return m != nil && s.text == m.Text && msgSnapshotMetaEqual(s, m)
}

func isAppendOnlyAssistantText(prev *msgSnapshot, cur *Message) bool {
	if cur == nil || prev.kind != "assistant" || cur.Kind != "assistant" {
		return false
	}
	if len(cur.Text) <= len(prev.text) || !strings.HasPrefix(cur.Text, prev.text) {
		return false
	}
	return msgSnapshotMetaEqual(prev, cur)
}

type msgPatch struct {
	Base       int        `json:"base"`                  // position of the first message in the view
	From       int        `json:"from"`                  // position of msgs[0] (or pos for append-only delta)
	Msgs       []*Message `json:"msgs,omitempty"`        // full messages from From onwards
	Pos        *int       `json:"pos,omitempty"`         // absolute index of target message for append_text delta
	AppendText string     `json:"append_text,omitempty"` // text suffix appended to the message at Pos
	Earlier    int64      `json:"earlier,omitempty"`     // cursor for older messages (see earlier)
	Plan       *Message   `json:"plan,omitempty"`        // latest plan tool message even when older than the tail view
	Sync       uint64     `json:"sync,omitempty"`        // the msgSync that made it
	Seq        int        `json:"seq,omitempty"`         // its count in that sync, from 1
	// The messages waiting in the agent's queue, all of them, where they changed or the patch is a whole view.
	Queued    *[]queuedMsg `json:"queued,omitempty"`
	clearPlan bool         // send plan:null when the only plan was refused
}

func (p msgPatch) MarshalJSON() ([]byte, error) {
	if p.Pos != nil && p.AppendText != "" {
		type deltaPatch struct {
			Base       int      `json:"base"`
			From       int      `json:"from"`
			Pos        *int     `json:"pos"`
			AppendText string   `json:"append_text"`
			Earlier    int64    `json:"earlier,omitempty"`
			Plan       *Message `json:"plan,omitempty"`
			Sync       uint64   `json:"sync,omitempty"`
			Seq        int      `json:"seq,omitempty"`
		}
		return json.Marshal(deltaPatch{
			Base:       p.Base,
			From:       p.From,
			Pos:        p.Pos,
			AppendText: p.AppendText,
			Earlier:    p.Earlier,
			Plan:       p.Plan,
			Sync:       p.Sync,
			Seq:        p.Seq,
		})
	}
	msgs := p.Msgs
	if msgs == nil {
		msgs = []*Message{}
	}
	var plan **Message
	if p.Plan != nil || p.clearPlan {
		plan = &p.Plan
	}
	type fullPatch struct {
		Base    int        `json:"base"`
		From    int        `json:"from"`
		Msgs    []*Message `json:"msgs"`
		Earlier int64      `json:"earlier,omitempty"`
		Plan    **Message  `json:"plan,omitempty"`
		Sync    uint64     `json:"sync,omitempty"`
		Seq     int        `json:"seq,omitempty"`

		Queued *[]queuedMsg `json:"queued,omitempty"`
	}
	return json.Marshal(fullPatch{
		Base:    p.Base,
		From:    p.From,
		Msgs:    msgs,
		Earlier: p.Earlier,
		Plan:    plan,
		Sync:    p.Sync,
		Seq:     p.Seq,
		Queued:  p.Queued,
	})
}

// patch: what changed since the last call, or nil. Positions count the view's grouped messages
// (turnView) from the first one sent: a view that moved on starts where its first message was.
func (m *msgSync) patch(t *transcript) *msgPatch {
	view := t.turnView(true)
	base := 0
	initial := !m.hasSent
	if initial {
		m.id, m.seq = msgSyncIDs.Add(1), 0
	} else {
		base = m.base + len(m.sent) // shares nothing with what was sent (a rewritten log): all new
		for k := range m.sent {
			if len(view) > 0 && m.sent[k].sameMsg(view[0]) {
				base = m.base + k
				break
			}
		}
	}
	plan := cmp.Or(m.livePlan, t.lastPlan)
	planChanged := m.hasPlan != (plan != nil) || (m.hasPlan && !msgSnapshotEqual(&m.sentPlan, plan))

	queueChanged := !slices.Equal(m.sentQueued, t.queued)

	from := base + len(view)
	if initial {
		from = base
	} else {
		for i, msg := range view {
			oldIdx := (base + i) - m.base
			if oldIdx < 0 || oldIdx >= len(m.sent) || !msgSnapshotEqual(&m.sent[oldIdx], msg) {
				from = base + i
				break
			}
		}
		if from == base+len(view) && base == m.base && len(m.sent) == len(view) && !planChanged && !queueChanged {
			return nil
		}
		// Fast path: only the trailing assistant message appended text.
		if !planChanged && !queueChanged && base == m.base && len(m.sent) == len(view) && len(view) > 0 && from == base+len(view)-1 {
			last := len(view) - 1
			if isAppendOnlyAssistantText(&m.sent[last], view[last]) {
				delta := view[last].Text[len(m.sent[last].text):]
				m.sent[last].text = view[last].Text
				pos := from
				m.seq++
				return &msgPatch{
					Base:       base,
					From:       from,
					Pos:        &pos,
					AppendText: delta,
					Earlier:    t.earlierCursor(),
					Sync:       m.id,
					Seq:        m.seq,
				}
			}
		}
	}

	nextSent := make([]msgSnapshot, len(view))
	for i, msg := range view {
		if !initial && base+i < from {
			oldIdx := (base + i) - m.base
			if oldIdx >= 0 && oldIdx < len(m.sent) {
				nextSent[i] = m.sent[oldIdx]
				continue
			}
		}
		nextSent[i] = snapshotMessage(msg)
	}
	m.hasSent = true
	m.base = base
	m.sent = nextSent
	m.hasPlan = plan != nil
	if m.hasPlan {
		m.sentPlan = snapshotMessage(plan)
	} else {
		m.sentPlan = msgSnapshot{}
	}

	m.seq++
	p := &msgPatch{Base: base, From: from, Msgs: append([]*Message{}, view[from-base:]...), Earlier: t.earlierCursor(), Sync: m.id, Seq: m.seq}
	if plan != nil && (initial || planChanged || from == base) {
		p.Plan = plan
	} else if planChanged || initial && t.format == "codex" {
		// A reconnect can keep older pages, but never a daemon snapshot
		// from the previous connection.
		p.clearPlan = true
	}
	if queueChanged || from == base && len(t.queued) > 0 {
		queued := append([]queuedMsg{}, t.queued...)
		m.sentQueued, p.Queued = queued, &queued
	}
	return p
}

// headTurnID files the messages before the log's first user line: no turn of mine starts them.
const headTurnID = "turn-head"

func (t *transcript) curTurnID() string {
	switch {
	case t.turnID != "":
		return t.turnID
	case t.headTurn != "":
		return t.headTurn
	}
	return headTurnID
}

// fillHeadTurn files what a read begun mid-turn saw before a user line of its own under the turn it
// belongs to, whose user line comes before the read: the same id however far back the read began.
// Reads a chat shows call it once read (openView, earlierMessages); the hub's own need no turn ids.
func (t *transcript) fillHeadTurn() {
	// A cursor store is read whole every time (loadCursorStore): its ids are a read from the top's already.
	if t.format == "cursor-store" || t.began <= 0 || t.headTurn != "" || len(t.msgs) == 0 || t.msgs[0].TurnID != headTurnID {
		return
	}
	t.headTurn = orStr(t.turnBefore(t.began), headTurnID)
	for _, m := range t.msgs {
		if m.TurnID == headTurnID {
			m.TurnID = t.headTurn
		}
	}
	if p := t.lastPlan; p != nil && p.TurnID == headTurnID {
		// The reverse scan may have read just a native tool line. A user
		// line between it and this read puts that plan in an earlier turn.
		start, _ := strconv.ParseInt(strings.TrimPrefix(t.headTurn, "turn-"), 10, 64)
		if p.at < start {
			p.TurnID = ""
		} else {
			p.TurnID = t.headTurn
		}
	}
}

// turnBefore is the turn a read from the top is in at `before`, read back a chunk at a time; "" when no
// user line comes before it. The read's own turn, not its last user message: an ACP message that turned
// out a retry prompt as its chunks came in still moved the turn on.
// ponytail: every read begun mid-turn scans back to that line; keep it per log if long turns make paging slow.
func (t *transcript) turnBefore(before int64) string {
	const chunk = 4 << 20
	for end := before; end > 0; end -= chunk {
		p := t.restart()
		p.headTurn = headTurnID // its own head needs no search
		if start := end - chunk; start > 0 {
			p.offset, p.partial = start-1, true // a line starting at start is this chunk's; one cut there the chunk before's
		}
		p.limit = end
		p.update()
		if p.turnID != "" {
			return p.turnID
		}
	}
	return ""
}

func (t *transcript) add(m *Message) {
	if t.side && t.began == 0 && t.userCount == 0 && m.Kind != "user" {
		return // what its agent notes of the turn it was cut from
	}
	m.at = t.lineAt
	if m.Kind == "user" && isSystemRetryPrompt(m.Text) {
		m.Kind = "retry"
		m.Text = strings.TrimSpace(m.Text)
	}
	if m.Kind == "user" || m.Kind == "retry" {
		t.backgroundTurn = false
	}
	if m.Kind == "user" || m.Kind == "retry" || m.Kind == "tool" || m.Kind == "ask" || m.Kind == "compaction" {
		t.turnEnded = false
		if !t.backgroundTurn {
			t.turnEndClean = false
		}
	}
	if m.Kind == "compaction" {
		t.noteCompaction(m.StartedAt)
		m.PreTokens, t.preTokens = t.preTokens, 0
	}
	m.background = t.backgroundTurn
	if m.Kind == "user" {
		t.wraps = nil // a late wrap_up result cannot ask or check off a later turn's list
		if rules, text, ok := strings.Cut(m.Text, sideChatClose); ok && strings.HasPrefix(rules, sideChatOpen) {
			m.Text = strings.TrimSpace(text)
		}
		t.turnID = fmt.Sprintf("turn-%d", t.lineAt)
		t.userCount++
		if m.Replies == nil {
			t.saidAt = m.StartedAt
		}
	}
	if m.TurnID == "" {
		m.TurnID = t.curTurnID()
	}
	if m.StepID == "" && (m.Kind == "tool" || m.Kind == "thought") { // the same wherever a read began
		if t.stepLine != t.lineAt {
			t.stepLine, t.stepN = t.lineAt, 0
		}
		m.StepID = fmt.Sprintf("%s:%d:%d", m.Kind, t.lineAt, t.stepN)
		t.stepN++
	}
	if m.Kind == "tool" && m.Category == "" {
		m.Category = toolFallbackCategory(m.Name)
	}
	if m.Kind == "tool" && m.Summary == "" && m.Input != "" {
		m.Summary = m.Input
	}
	if len(m.PlanSteps) > 0 {
		t.notePlan(m)
	}
	t.msgs = append(t.msgs, m)
	if t.onAdd != nil {
		t.onAdd(m)
	}
	if t.onNote != nil && m.sent != nil {
		n := *m.sent
		n.ID, n.At = m.StepID, m.StartedAt
		t.onNote(n)
	}
}

// forgetDone drops the finished tools: none is looked up again, and a whole log's worth would pile up.
func (t *transcript) forgetDone() {
	for id, m := range t.tools {
		if m.Status == "done" || m.Status == "error" || m.Status == "interrupted" {
			delete(t.tools, id)
		}
	}
}

// markTurnAssistantsInterim marks any earlier non-error assistant prose in the
// current turn as Phase="interim" once a tool call follows it: a note, not the
// final reply.
func (t *transcript) markTurnAssistantsInterim() {
	tid := t.curTurnID()
	for i := len(t.msgs) - 1; i >= 0; i-- {
		m := t.msgs[i]
		if m.TurnID != tid {
			break
		}
		if m.Kind == "user" || m.Kind == "compaction" || m.Kind == "retry" {
			break
		}
		if m.Kind == "assistant" && m.Phase == "" && !m.Error && !strings.HasPrefix(strings.TrimSpace(m.Text), "⚠") {
			m.Phase = "interim"
		}
	}
}

// finishRunningThoughts settles any in-flight thought steps in the current turn
// once a tool call, assistant message, or next user turn arrives.
func (t *transcript) finishRunningThoughts(tsMs int64) {
	tid := t.curTurnID()
	for i := len(t.msgs) - 1; i >= 0; i-- {
		m := t.msgs[i]
		if m.TurnID != tid || m.Kind == "user" || m.Kind == "compaction" || m.Kind == "retry" {
			break
		}
		if m.Kind == "thought" && m.Status == "running" {
			m.Status = "done"
			if tsMs > 0 && m.StartedAt > 0 && tsMs >= m.StartedAt && m.DurationMs == 0 {
				if d := tsMs - m.StartedAt; d < 10*60*1000 {
					m.DurationMs = d
				}
			}
		}
	}
}

// interruptTailThoughts marks contiguous trailing thought steps in the current
// turn as Status="interrupted" (instead of "done") when an API error interrupts
// the response stream mid-turn, backfilling DurationMs when timestamps exist.
func (t *transcript) interruptTailThoughts(tsMs int64) {
	tid := t.curTurnID()
	for i := len(t.msgs) - 1; i >= 0; i-- {
		m := t.msgs[i]
		if m == nil || m.TurnID != tid || m.Kind != "thought" {
			break
		}
		m.Status = "interrupted"
		if m.DurationMs == 0 && tsMs > 0 && m.StartedAt > 0 && tsMs > m.StartedAt {
			if d := tsMs - m.StartedAt; d < 60*60*1000 {
				m.DurationMs = d
			}
		}
	}
}

func parseTimestampMs(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if ts, ok := parseRFC3339Any(raw); ok {
		return ts.UnixMilli()
	}
	return 0
}

// earlierCursor: where the messages before the chat's view (turnView) end, or 0
// when it starts at the top of the log.
func (t *transcript) earlierCursor() int64 {
	s := t.webStart()
	if len(t.msgs) == 0 || (t.began == 0 && t.dropped == 0 && s == 0) {
		return 0
	}
	return t.msgs[s].at
}

// webStart is where in msgs the view a chat shows starts: at the start of the turn the view begins in,
// so it shows whole turns. A turn longer than maxTailTurnMessages, or begun before the read, shows from
// a message that moves on a page at a time, not with every new one, so its steps are not sent again each time.
func (t *transcript) webStart() int {
	s := t.tailStart()
	i, _ := turnStart(t.msgs, s)
	if i < 0 && t.began == 0 && t.dropped == 0 { // the log's head, before any message of mine
		i = 0
	}
	if i >= 0 && len(t.msgs)-i <= maxTailTurnMessages {
		return i
	}
	s = max(0, (t.dropped+s)/maxMessages*maxMessages-t.dropped)
	return messageLineStart(t.msgs, s)
}

// The earlier cursor names a line, which can hold several steps.
// Keep all of them on this side of the cut.
func messageLineStart(msgs []*Message, s int) int {
	for s > 0 && msgs[s-1].at == msgs[s].at {
		s--
	}
	return s
}

// turnView is the view a chat shows, from webStart on, grouped as chat_turns.go reads turns; live: its
// last turn is still being written.
func (t *transcript) turnView(live bool) []*Message {
	s, n := t.webStart(), 0
	mine := t.began > 0 // a message of mine may come before the view: none of its own is the log's first
	for i, m := range t.msgs {
		if m.Kind == "user" {
			n++
			mine = mine || i < s
		}
	}
	mine = mine || t.dropped > 0 && t.userCount > n // one was trimmed off the front
	msgs := t.msgs[s:]
	if t.writing != nil {
		msgs = append(slices.Clip(msgs), t.writing)
	}
	view := groupMsgs(msgs, mine, live)
	// agy and ACP report completion separately from the reply. Leave a
	// live turn's work and any interim notes grouped as before.
	if live && t.turnEndClean && t.turnEndUserCount == t.userCount && (t.format == "agy" || isACPFormat(t.format)) && len(view) > 0 {
		if last := view[len(view)-1]; last.Kind == "assistant" && last.Phase == "" && last.ErrKind == "" {
			last.Phase = "final"
		}
	}
	return view
}

// pageStart is where a page of msgs, a read's messages up to a page's end (whole: from where the page
// may start on), starts: want back from their end (0: all of them), moved back to the start of the turn
// that falls in, so a page holds whole turns; a turn longer than maxTailTurnMessages gives a page of it.
// ok is false when the read must reach further back to tell.
func pageStart(msgs []*Message, want int, whole bool) (start int, ok bool) {
	if want <= 0 || len(msgs) <= want {
		return 0, whole
	}
	s := len(msgs) - want
	i, sure := turnStart(msgs, s)
	switch {
	case s-max(i, 0) > maxTailTurnMessages:
		return messageLineStart(msgs, s), true
	case i >= 0 && (sure || whole):
		return i, true
	}
	return 0, whole
}

// earlierMessages is earlierLog's page grouped as a chat shows it (turnView's is).
func (s *Server) earlierMessages(path, format string, from, before int64, want int) ([]*Message, int64) {
	msgs, mine, cursor := s.earlierLog(path, format, from, before, want)
	return groupMsgs(msgs, mine, false), cursor
}

// earlierLog reads the log's own messages of the turns whose lines start from
// `from` up to `before`: the last ones bringing `want` messages (0: all, for a
// jump back to the message of mine whose line starts at from), and the cursor
// for the ones before those (0: none). mine: a message of mine comes before
// them. It reads a little past `before` too, so a tool call there gets its
// output; one still waiting gets it as the whole log's read has it: read on
// in its turn, or from the line the log's reader saw bring it past the turn.
// ponytail: a jump reads its whole range in one go; send old turns as summaries if huge logs make it slow.
func (s *Server) earlierLog(path, format string, from, before int64, want int) (msgs []*Message, mine bool, cursor int64) {
	if from >= before { // nothing asked for: what is older is still to read
		return nil, false, max(before, 0)
	}
	if format == "cursor-store" {
		return earlierCursorStoreMessages(path, from, before, want)
	}
	probe := newTranscript(path, format)
	size, ok := probe.size()
	if !ok || before <= 0 {
		return nil, false, 0
	}
	end := min(size, before+1<<20)
	for win := s.readers().earlierWindow(probe, size, from, before, want); ; win *= 4 {
		start := before - win
		whole := want == 0 || start < from // this read reaches from: all that is asked for
		if whole {
			start = from - 1 // the line at from starts past the newline that ends the one before
		}
		t := probe.restart()
		if start > 0 {
			t.offset, t.partial = start, true
		}
		t.limit = end
		t.update()
		lo := 0 // those of [from, before): t.msgs[lo:hi], in the order of their lines
		for lo < len(t.msgs) && t.msgs[lo].at < from {
			lo++
		}
		hi := lo
		for hi < len(t.msgs) && t.msgs[hi].at < before {
			hi++
		}
		p, ok := pageStart(t.msgs[lo:hi], want, whole || t.began == 0)
		if !ok {
			continue
		}
		page := lo + p
		if page < hi && t.msgs[page].TurnID == headTurnID { // a page in the head of a turn begun before the read
			t.fillHeadTurn()
		}
		mine = t.began > 0
		for _, m := range t.msgs[:page] {
			mine = mine || m.Kind == "user"
		}
		msgs = t.msgs[page:hi]
		if page < hi { // a page that ends mid-turn, but for a compaction: what it ends on is not the turn's last word
			end, next := hi-1, hi
			for end > page && t.msgs[end].Kind == "compaction" {
				end--
			}
			for next < len(t.msgs) && t.msgs[next].Kind == "compaction" {
				next++
			}
			if next < len(t.msgs) {
				t.msgs[end].goesOn = t.msgs[next].Kind != "user"
			} else if t.limit < size { // nothing told within the read past the page
				t.msgs[end].goesOn = true
			}
		}
		if slices.ContainsFunc(msgs, awaitsOutput) { // its output is further on in its turn, or where the log's reader saw it come after
			late, turnEnd := s.overviewReaderOf(path, format).lateIn(msgs[0].at, before)
			if turnEnd == 0 {
				turnEnd = size
			}
			for w := int64(4 << 20); t.limit < turnEnd && slices.ContainsFunc(msgs, awaitsOutput); w *= 4 {
				t.limit = min(turnEnd, t.limit+w)
				t.update()
			}
			t.readLate(late, size)
		}
		switch {
		case page == 0 && t.began == 0 && t.dropped == 0: // read from the top of the log: nothing is older
			return msgs, mine, 0
		case page == hi: // nothing from where it began: what is older is still to read
			return msgs, mine, min(max(from, t.began), before)
		}
		return msgs, mine, t.msgs[page].at
	}
}

// line parses one complete log line.
func (t *transcript) line(line []byte) bool {
	switch t.format {
	case "codex":
		t.usage.applyLine(t.format, line)
		return t.codexLine(line)
	case "agy":
		return t.agyLine(line)
	case "cursor-transcript":
		return t.cursorTranscriptLine(line)
	case "doubao", "cursor", "pi", "omp", "acp":
		t.usage.applyLine(t.format, line)
		return t.acpLine(line)
	}
	return t.claudeLine(line) // folds in its usage from its own parse
}

// noteCompaction: the usage reported before a compaction no longer describes
// the context, so it waits for the next report.
func (t *transcript) noteCompaction(tsMs int64) {
	t.usage = ctxUsage{}
	t.compactedAt = max(t.compactedAt, tsMs)
}

func (t *transcript) hasUserInLast(n int) bool {
	start := len(t.msgs) - n
	if start < 0 {
		start = 0
	}
	for i := start; i < len(t.msgs); i++ {
		if t.msgs[i] != nil && t.msgs[i].Kind == "user" {
			return true
		}
	}
	return false
}

func (t *transcript) tailStart() int {
	n := len(t.msgs)
	if n <= maxMessages {
		return 0
	}
	start := n - maxMessages
	if t.hasUserInLast(maxMessages) {
		return start
	}
	floor := n - maxTailTurnMessages
	if floor < 0 {
		floor = 0
	}
	for i := start - 1; i >= floor; i-- {
		if t.msgs[i] != nil && t.msgs[i].Kind == "user" {
			return i
		}
	}
	return start
}

// view is the tail the hub itself reads (worker summaries, settlement): its messages as the log has
// them, the last maxMessages or back to the user message within maxTailTurnMessages. A chat shows turnView.
func (t *transcript) view() []*Message {
	if start := t.tailStart(); start > 0 {
		return t.msgs[start:]
	}
	return t.msgs
}
