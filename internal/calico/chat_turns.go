package calico

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// How a conversation reads, decided here once rather than guessed by each
// client, live or finished: a turn is my message and all the agent did and said
// till my next one; within it each run of work (the thoughts and tool calls
// between two pieces of prose) is one block, and prose stays where it was said:
// a note on the way, or the reply that ends the turn, as is any the agent called
// final before it was woken to work on in the same turn. Every read a chat shows
// (its live view and patches, pages back, a finished one's pages) is whole turns
// grouped so: Block on a run's steps, Phase final or interim on prose, ErrKind on
// an API error. A collapsed block is one "work" message standing in for its steps,
// with what they did (workSummary); a client reads the steps by its range when the
// block is opened (/api/transcript/work). A turn still being written keeps its
// steps as the log has them, and its last run, still going, is not summed up yet.

// workSummary is what a run of work did, for its folded line.
type workSummary struct {
	Items       int   `json:"items"`
	Read        int   `json:"read,omitempty"`
	Search      int   `json:"search,omitempty"`
	Edit        int   `json:"edit,omitempty"`
	Command     int   `json:"command,omitempty"`
	Web         int   `json:"web,omitempty"`
	Subagent    int   `json:"subagent,omitempty"`
	Other       int   `json:"other,omitempty"`
	Thoughts    int   `json:"thoughts,omitempty"`
	Errors      int   `json:"errors,omitempty"`
	Files       int   `json:"files,omitempty"` // edited, with lines changed
	Added       int   `json:"added,omitempty"`
	Removed     int   `json:"removed,omitempty"`
	StartedAt   int64 `json:"started_at,omitempty"`  // Unix ms, its first step's
	DurationMs  int64 `json:"duration_ms,omitempty"` // wall clock, its first step's start to its last's end; untimed, their own sum
	Interrupted bool  `json:"interrupted,omitempty"`
	// Where its turn's lines are, to read its steps from: [From, To), To 0 the log's end.
	From int64 `json:"from"`
	To   int64 `json:"to,omitempty"`
	// A live view may have begun within this run, at a different first step.
	LastLine int64 `json:"last_line,omitempty"`
}

// summarizeWork sums up a run of work.
// ponytail: an apply_patch over several files names them in one target, so it counts as one file.
func summarizeWork(items []*Message, interrupted bool) *workSummary {
	s := &workSummary{Items: len(items), Interrupted: interrupted}
	if len(items) > 1 && items[0].at != items[len(items)-1].at {
		s.LastLine = items[len(items)-1].at
	}
	files := map[string]bool{}
	var end, sum int64
	for _, m := range items {
		sum += max(m.DurationMs, 0)
		if m.StartedAt > 0 { // as a live chat reckons it (tlWorkOf)
			if s.StartedAt == 0 || m.StartedAt < s.StartedAt {
				s.StartedAt = m.StartedAt
			}
			end = max(end, m.StartedAt+m.DurationMs)
		}
		switch m.Kind {
		case "thought":
			s.Thoughts++
		case "tool":
			if m.Error || m.Status == "error" {
				s.Errors++
			}
			switch m.Category {
			case "read":
				s.Read++
			case "search":
				s.Search++
			case "edit":
				s.Edit++
			case "command":
				s.Command++
			case "web":
				s.Web++
			case "subagent":
				s.Subagent++
			case "plan": // bookkeeping, not work
			default:
				s.Other++
			}
			if d := m.DiffStat; d != nil && d.Added+d.Removed > 0 {
				s.Added += d.Added
				s.Removed += d.Removed
				files[m.Summary] = true
			}
		}
	}
	s.Files = len(files)
	switch {
	case s.StartedAt > 0 && end > s.StartedAt:
		s.DurationMs = end - s.StartedAt
	case s.StartedAt == 0: // a log with no times: what its steps say they took
		s.DurationMs = sum
	}
	return s
}

var (
	apiErrStreamRe = regexp.MustCompile(`(?i)(?:server\s+error\s+mid-response|the\s+response\s+above\s+may\s+be\s+incomplete|upstream\s+stream\s+error|stream\s+error\b|unexpected\s+eof|connection\s+reset)`)
	apiErrRateRe   = regexp.MustCompile(`(?i)(?:\b429\b|too\s+many\s+requests|rate[\s_-]*limit|overloaded(?:_error)?\b|\b529\b|请求频率过高|触发限流)`)
	apiErrLeadRe   = regexp.MustCompile(`(?i)^(?:[⚠■✗✘⎿]\s*)?(?:api\s+error\s*[:：]|upstream\s+stream\s+error\b|stream\s+error\s*[:：]|server\s+error\s+mid-response\b)`)
)

// apiErrorKind tells an API error the agent ran into from its prose: one it
// marked as an error, or a short line that reads like one. "" when it is prose.
func apiErrorKind(m *Message) string {
	if m == nil || m.Kind != "assistant" {
		return ""
	}
	raw := strings.TrimSpace(m.Text)
	if raw == "" {
		return ""
	}
	if !m.Error && (utf8.RuneCountInString(raw) > 400 || strings.Count(raw, "\n") > 3 || !apiErrLeadRe.MatchString(raw)) {
		return ""
	}
	switch {
	case apiErrStreamRe.MatchString(raw):
		return "stream"
	case apiErrRateRe.MatchString(raw):
		return "rate-limit"
	case m.Error:
		return "failed" // the agent says the request failed
	}
	return "api"
}

// repeatKey is what a message of mine says, the same for one sent again as it was: the same answer to
// another question is not.
func repeatKey(m *Message) string {
	key := strings.Join(strings.Fields(m.Text), " ")
	for _, r := range m.Replies {
		key += fmt.Sprintf("\x00%s/%d", r.Ask, r.Index)
	}
	return key
}

// answers: m is the agent doing or saying something, so a message of mine before it was answered.
func answers(m *Message) bool {
	switch m.Kind {
	case "tool", "ask", "compaction", "retry", "refusal":
		return true
	case "assistant":
		return strings.TrimSpace(m.Text) != ""
	}
	return false
}

// turnBox: m is the box a turn ends with, its question or its recap alone (askOf).
func turnBox(m *Message) bool {
	return m.Kind == "ask" && (m.Name == "wrap_up" || m.Name == "recap")
}

// turnStart is where the turn msgs[i] is in starts, as turnIndex reads msgs: the message of mine at or
// before i, or back at the first of mine it sends again before an answer; -1 when msgs hold none.
// sure is false when msgs begin before that is known: no answer between their start and that message.
func turnStart(msgs []*Message, i int) (start int, sure bool) {
	i = min(i, len(msgs)-1)
	for i >= 0 && msgs[i].Kind != "user" {
		i--
	}
	for i >= 0 {
		j := i - 1
		for j >= 0 && msgs[j].Kind != "user" && !answers(msgs[j]) {
			j--
		}
		switch {
		case j < 0:
			return i, false
		case msgs[j].Kind != "user" || repeatKey(msgs[j]) != repeatKey(msgs[i]):
			return i, true
		}
		i = j
	}
	return -1, false
}

// groupMsgs groups msgs, which start where a turn does (or mid-turn, a turn too long to read whole),
// as the chat shows them. sawUser: a message of mine comes before them; live: the last turn is still
// being written.
func groupMsgs(msgs []*Message, sawUser, live bool) []*Message {
	x := turnIndex{sawUser: sawUser, live: live}
	for _, m := range msgs {
		x.add(m)
	}
	out := []*Message{}
	for _, t := range x.all() {
		out = append(out, t.shown...)
	}
	return out
}

// groupTurn reads one turn as the chat shows it: user is my message (nil for
// the messages before the log's first), body the rest. Prose, questions, compactions,
// retries, refusals and errors cut its steps into runs; the end-of-turn box,
// drawn under all the turn says, cuts none and comes after the run it was called
// in. answered: the agent did or said something. An open turn is one still being
// written: its steps are as the log has them, not settled as an ended one's, its
// last run, still going, has no summary yet, and its reply is final only where
// the agent said so. Works on copies.
func groupTurn(user *Message, body []*Message, collapse, open bool) (shown []*Message, answered bool) {
	items := make([]*Message, 0, len(body))
	for _, m := range body {
		if m != nil {
			c := *m
			items = append(items, &c)
		}
	}
	if !open {
		settleEndedTranscriptMessages(items)
	}
	turnID := ""
	if user != nil {
		u := *user
		turnID = u.TurnID
		shown = append(shown, &u)
	} else if len(items) > 0 {
		turnID = items[0].TurnID
	}
	show := func(m *Message) {
		m.Line = m.at
		m.TurnID = orStr(turnID, m.TurnID)
		shown = append(shown, m)
	}

	var run, boxes []*Message
	emit := func(interrupted bool) {
		if len(run) > 0 {
			key, tools := "", 0
			for _, m := range run {
				key = orStr(key, m.StepID)
				if m.Kind == "tool" {
					tools++
				}
			}
			if key == "" {
				key = fmt.Sprintf("work:%d", run[0].at)
			}
			last := run[len(run)-1]
			sum := summarizeWork(run, interrupted || last.Kind == "thought" && last.Status == "interrupted")
			if collapse && tools != 1 { // a single step shows as itself, so it comes whole
				show(&Message{Kind: "work", TurnID: run[0].TurnID, StepID: key, Block: key, StartedAt: sum.StartedAt, Work: sum, at: run[0].at})
			} else {
				for _, m := range run {
					m.Block = key
					show(m)
				}
				run[0].Work = sum
			}
		}
		for _, m := range boxes {
			show(m)
		}
		run, boxes = nil, nil
	}
	// Prose is a note on the way when more work follows it before anything that ends a run;
	// the agent's own word decides when it gave one.
	interim := func(j int) bool {
		switch items[j].Phase {
		case "interim":
			return true
		case "final":
			return false
		}
		for _, n := range items[j+1:] {
			if turnBox(n) {
				continue
			}
			switch n.Kind {
			case "ask", "compaction", "retry":
				return false
			case "thought", "tool", "refusal":
				return true
			case "assistant":
				if strings.TrimSpace(n.Text) == "" {
					continue
				}
				return apiErrorKind(n) == ""
			}
		}
		return false
	}
	var reply *Message // the prose the turn ends on so far
	for j, m := range items {
		answered = answered || answers(m)
		if turnBox(m) {
			boxes = append(boxes, m)
			continue
		}
		switch m.Kind {
		case "thought", "tool":
			// A planner line can hold a thought, prose, then tools. Keep
			// its opening thought out of the preceding line's work: a
			// live or paged view can start at this very line.
			if m.Kind == "thought" && len(run) > 0 && run[len(run)-1].at < m.at &&
				j+1 < len(items) && items[j+1].at == m.at && items[j+1].Kind == "assistant" {
				emit(false)
			}
			run, reply = append(run, m), nil
		case "ask":
			emit(false)
			show(m)
			reply = nil
		case "compaction", "retry", "refusal":
			emit(false)
			show(m)
			if m.Kind != "compaction" {
				reply = nil
			}
		case "assistant":
			if strings.TrimSpace(m.Text) == "" {
				continue
			}
			m.ErrKind = apiErrorKind(m)
			emit(m.ErrKind != "")
			reply = nil
			if m.ErrKind == "" {
				if interim(j) {
					m.Phase = "interim"
				} else {
					reply = m
				}
			}
			show(m)
		}
	}
	emit(false)
	if !open && reply != nil && !reply.goesOn { // ended on it, a reply is final; still being written, or before more, only by the agent's own word
		reply.Phase = "final"
	}
	if n := len(shown); open && !collapse && n > 0 && shown[n-1].Block != "" {
		for _, m := range shown {
			if m.Block == shown[n-1].Block {
				m.Work = nil
			}
		}
	}
	return shown, answered
}

// turnIndex reads a log's messages, as they are added, into turns grouped as
// the chat shows them: each turn grouped once my next message closes it, the
// last one when asked. An unanswered message of mine sent again is folded into
// the first, counted in its Repeats.
type turnIndex struct {
	collapse bool
	live     bool           // the open turn is still being written (groupTurn's open)
	turns    []*indexedTurn // closed
	open     *indexedTurn   // the one being read
	sawUser  bool
}

type indexedTurn struct {
	at       int64    // where its first line starts
	user     *Message // nil: before the log's first message of mine
	body     []*Message
	shown    []*Message // grouped, once closed
	works    []*Message // its collapsed runs, whose range a fold widens
	answered bool
	saved    bool       // closed and unchanged since it was indexed in herd.db
	waiting  []*Message // closed: its tool calls with no output yet, as the log's read has them
	late     []int64    // where the lines start that brought their outputs after it
}

// awaitsOutput: m is a tool call the read so far has not settled: no output for it yet, or a
// background sub-agent its launch answered (still running till its notice comes).
func awaitsOutput(m *Message) bool {
	return m.Kind == "tool" && (m.Status == "" || m.Status == "running")
}

func (x *turnIndex) add(m *Message) {
	if m.Kind == "user" {
		x.close(m.at)
		x.open = &indexedTurn{at: m.at, user: m}
		return
	}
	if x.open == nil {
		x.open = &indexedTurn{at: m.at}
	}
	x.open.body = append(x.open.body, m)
}

// group groups t as its lines [t.at, end) read now (end 0: to the log's end).
func (x *turnIndex) group(t *indexedTurn, end int64, open bool) *indexedTurn {
	g := &indexedTurn{at: t.at, user: t.user}
	body := t.body
	if g.user != nil && g.user.Kind != "user" { // came in as mine, turned out a retry prompt (ACP)
		body = append([]*Message{g.user}, body...)
		g.user = nil
	}
	g.shown, g.answered = groupTurn(g.user, body, x.collapse, open)
	for _, m := range body {
		if !open && awaitsOutput(m) {
			g.waiting = append(g.waiting, m)
		}
	}
	for _, m := range g.shown {
		if m.Kind == "work" {
			m.Work.From, m.Work.To = t.at, end
			g.works = append(g.works, m)
		}
	}
	return g
}

// parts is t as the turns it holds now: one, or more where a message that came in as a retry prompt
// turned out mine as its chunks came in (ACP), a turn of its own from its line on.
func (t *indexedTurn) parts() []*indexedTurn {
	out := []*indexedTurn{{at: t.at, user: t.user}}
	for _, m := range t.body {
		if m.Kind == "user" {
			out = append(out, &indexedTurn{at: m.at, user: m})
			continue
		}
		last := out[len(out)-1]
		last.body = append(last.body, m)
	}
	return out
}

// place puts t's parts, grouped, after turns, the last part's lines ending at end: each into the turn
// before it when it is no turn of its own (foldable), else as one, the log's first message of mine
// marked. keep: turns are the index's own, a fold into one of them copies it; open: t is still being
// written (its last part is).
func (x *turnIndex) place(turns []*indexedTurn, t *indexedTurn, end int64, keep, open bool, sawUser *bool) []*indexedTurn {
	parts := t.parts()
	for i, p := range parts {
		e := end
		if i+1 < len(parts) {
			e = parts[i+1].at
		}
		g := x.group(p, e, open && i == len(parts)-1)
		if n := len(turns); n > 0 && foldable(turns[n-1], g) {
			turns[n-1] = fold(turns[n-1], g, e, keep)
			continue
		}
		if g.user != nil && !*sawUser {
			g.shown[0].First = true
			*sawUser = true
		}
		turns = append(turns, g)
	}
	return turns
}

// close groups the open turn, ended at end, into the closed ones.
func (x *turnIndex) close(end int64) {
	if x.open != nil {
		x.turns = x.place(x.turns, x.open, end, false, false, &x.sawUser)
		x.open = nil
	}
}

// lateOutputs notes, for each closed turn, where the lines start that brought its waiting calls an
// output since, logged after the turn's lines end; regroup groups a turn that got any again.
func (x *turnIndex) lateOutputs(regroup func(t *indexedTurn, end int64) *indexedTurn) {
	for i, t := range x.turns {
		if len(t.waiting) == 0 {
			continue
		}
		end := x.open.at // closing a turn opens the next
		if i+1 < len(x.turns) {
			end = x.turns[i+1].at
		}
		still, n := t.waiting[:0], len(t.late)
		for _, m := range t.waiting {
			// A background launch can itself arrive past the turn. Keep its
			// line even when the same read brings the final answer too.
			if s := m.Subagent; s != nil && s.launchAt >= end && !slices.Contains(t.late, s.launchAt) {
				t.late = append(t.late, s.launchAt)
			}
			switch {
			case awaitsOutput(m):
				still = append(still, m)
			case m.outAt >= end:
				t.late = append(t.late, m.outAt)
			}
		}
		t.waiting = still
		if len(t.late) > n {
			t.saved = false
			slices.Sort(t.late)
			t.late = slices.Compact(t.late)
			x.turns[i] = regroup(t, end)
		}
	}
}

// all is every turn, the open one grouped as it reads now; the closed ones stay as they are.
func (x *turnIndex) all() []*indexedTurn {
	if x.open == nil {
		return x.turns
	}
	saw := x.sawUser
	return x.place(append([]*indexedTurn(nil), x.turns...), x.open, 0, true, x.live, &saw)
}

// foldable: g is no turn of its own but a part of last, the turn before it: no message of mine
// mid-log, or mine sent again before an answer. A turn that shows nothing (a head of blank lines)
// takes in nothing: g stays a turn of its own.
func foldable(last, g *indexedTurn) bool {
	return len(last.shown) > 0 && (g.user == nil || last.user != nil && !last.answered && repeatKey(last.user) == repeatKey(g.user))
}

// fold puts g, its lines ending at end, into last; with keep, into a copy, last left as it was.
func fold(last, g *indexedTurn, end int64, keep bool) *indexedTurn {
	f := last
	if keep {
		c := *last
		f = &c
		f.shown, f.works = make([]*Message, len(last.shown)), nil
		for i, m := range last.shown {
			mc := *m
			if m.Kind == "work" {
				w := *m.Work
				mc.Work = &w
				f.works = append(f.works, &mc)
			}
			f.shown[i] = &mc
		}
	} else {
		f.saved = false
		f.waiting = append(f.waiting, g.waiting...)
	}
	if g.user != nil {
		f.shown[0].Repeats++
		f.shown[0].SentAt = g.user.SentAt // it ends what was asked till then
		g.shown = g.shown[1:]
	}
	id := f.shown[0].TurnID
	for _, m := range g.shown {
		m.TurnID = id
	}
	for _, w := range f.works {
		w.Work.To = end
	}
	for _, w := range g.works {
		w.Work.From = f.at
	}
	f.shown = append(f.shown, g.shown...)
	f.works = append(f.works, g.works...)
	f.answered = f.answered || g.answered
	return f
}

// A chat opens at the end. A short first page keeps the initial layout small,
// then scrolling back loads more at once.
const (
	turnTailMsgs = 12
	turnPageMsgs = 60
)

type groupedPage struct {
	Grouped   bool       `json:"grouped"`
	Messages  []*Message `json:"messages"`
	Earlier   int64      `json:"earlier"`
	Plan      *Message   `json:"plan,omitempty"`
	Log       string     `json:"log,omitempty"`
	Continued bool       `json:"continued,omitempty"`
}

// turnPage picks whole turns: with want == 0 all from that line on (a jump back), else the last
// ones preceding the cursor (0: the end) bringing about want messages. Only a client that can read
// intermediate windows asks for a bounded tail of a very long turn.
func turnPage(turns []*indexedTurn, from, before int64, want int, boundedTail bool) groupedPage {
	p := groupedPage{Grouped: true, Messages: []*Message{}}
	end := len(turns)
	for end > 0 && before > 0 && turns[end-1].at >= before {
		end--
	}
	start := end
	if want == 0 {
		for start > 0 && turns[start-1].at >= from {
			start--
		}
	} else {
		for n := 0; start > 0 && n < want; n += len(turns[start].shown) {
			if t := turns[start-1]; boundedTail && len(t.shown) > maxTailTurnMessages {
				if start < end { // a newer turn fits on its own
					break
				}
				msgs, earlier := t.lastWindowPart()
				if earlier > 0 {
					p.Messages = slices.Clone(msgs)
					p.Earlier, p.Continued = earlier, true
					return p
				}
			}
			start--
		}
	}
	for _, t := range turns[start:end] {
		p.Messages = append(p.Messages, t.shown...)
	}
	switch {
	case start == 0:
	case start == end: // a jump that found nothing from its line on: all before it is still to read
		p.Earlier = from
	default:
		p.Earlier = turns[start].at
	}
	return p
}
