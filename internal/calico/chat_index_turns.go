package calico

import "slices"

// Closed turns have already been grouped. Keep only what a page can show,
// the positions of the original messages and where to fetch late outputs.
// Opening a collapsed run still reads its steps from the log.
type indexBlock struct {
	Log    string
	PageAt []int64
	Turns  []indexTurn
}

type indexTurn struct {
	At       int64
	Shown    []*Message
	Late     []int64
	Answered bool
}

func (r *overviewReader) turnBlock(turns []*indexedTurn, end int64) indexBlock {
	from, _ := slices.BinarySearch(r.t.pageAt, turns[0].at)
	to, _ := slices.BinarySearch(r.t.pageAt, end)
	b := indexBlock{Log: r.logID, PageAt: r.t.pageAt[from:to]}
	for _, g := range turns {
		b.Turns = append(b.Turns, indexTurn{At: g.at, Shown: g.shown, Late: g.late, Answered: g.answered})
	}
	return b
}

func (r *overviewReader) restoreBlock(b indexBlock) bool {
	r.t.pageAt = append(r.t.pageAt, b.PageAt...)
	for _, t := range b.Turns {
		if t.At < 0 || len(r.idx.turns) > 0 && t.At <= r.idx.turns[len(r.idx.turns)-1].at {
			return false
		}
		g := &indexedTurn{at: t.At, shown: t.Shown, late: t.Late, answered: t.Answered, saved: true}
		for _, m := range g.shown {
			if m == nil {
				return false
			}
			m.at = m.Line
			switch m.Kind {
			case "user":
				m.at = g.at
				g.user, r.idx.sawUser = m, true
			case "work":
				if m.Work == nil {
					return false
				}
				g.works = append(g.works, m)
			}
			if m.at < g.at || m.at >= r.t.offset {
				return false
			}
		}
		r.idx.turns = append(r.idx.turns, g)
	}
	return true
}

// Only the current turn and outstanding calls can still change. A call
// awaiting a result can also be the last plan, an agent launch, or a closed
// turn's waiting step. Store these messages once and refer to the same
// Message on restore, so settling a tool settles all its readers.
type indexTail struct {
	Version              int
	Log                  string
	ReplacedLogs         replacedLogs
	Stamp                indexStamp
	Offset               int64
	Turns                int
	PageAt               []int64
	TurnID, LastID       string
	IDAt, SaidAt         int64
	UserCount, PreTokens int
	Background           bool
	Messages             []indexMessage
	Open, Calls, Asks    []int
	Tools, Wraps         map[string]int
	Waiting              map[int][]int
	Plan                 int

	Notes    []agentNote
	Agents   map[string]indexAgent
	Commands []indexCommand
	Early    []indexNotice
	Uses     map[string]indexUse
	Enqueued map[string][]int64
}

type indexMessage struct {
	M          *Message
	At, OutAt  int64
	PlanWas    int
	PlanClosed bool
	Asked      []askedID
}

type indexAgent struct {
	Status, Run string
	At, Last    int64
}

type indexCommand struct {
	Row        commandRow
	Full, Path string
}

type indexNotice struct {
	ID, Status, Summary, Run string
	At                       int64
}

type indexUse struct {
	Desc, Command, Stop string
	At                  int64
}

func (r *overviewReader) indexTail() *indexTail {
	t, open := r.t, r.idx.open
	from, _ := slices.BinarySearch(t.pageAt, open.at)
	x := &indexTail{
		Version: chatIndexVersion, Log: r.logID, ReplacedLogs: r.replacedLogs, Stamp: r.index.stamp, Offset: t.offset,
		Turns: len(r.idx.turns), PageAt: t.pageAt[from:],
		TurnID: t.turnID, LastID: t.lastID, IDAt: t.idAt, SaidAt: t.saidAt,
		UserCount: t.userCount, PreTokens: t.preTokens, Background: t.backgroundTurn,
		Waiting: map[int][]int{}, Tools: map[string]int{}, Wraps: map[string]int{},
		Agents: map[string]indexAgent{}, Uses: map[string]indexUse{}, Enqueued: t.enqueued,
	}
	ids := map[*Message]int{}
	var ref func(*Message) int
	ref = func(m *Message) int {
		if m == nil || ids[m] != 0 {
			return ids[m]
		}
		was := ref(m.planWas)
		x.Messages = append(x.Messages, indexMessage{m, m.at, m.outAt, was, m.planClosed, m.asked})
		ids[m] = len(x.Messages)
		return ids[m]
	}
	if open.user != nil {
		x.Open = append(x.Open, ref(open.user))
	}
	for _, m := range open.body {
		x.Open = append(x.Open, ref(m))
	}
	x.Plan = ref(t.lastPlan)
	for id, m := range t.tools {
		x.Tools[id] = ref(m)
	}
	for id, m := range t.wraps {
		x.Wraps[id] = ref(m)
	}
	for _, m := range t.turnAsks {
		x.Asks = append(x.Asks, ref(m))
	}
	for j, g := range r.idx.turns {
		for _, m := range g.waiting {
			x.Waiting[j] = append(x.Waiting[j], ref(m))
		}
	}
	for _, m := range r.calls {
		x.Calls = append(x.Calls, ref(m))
	}
	for _, n := range r.notes {
		if n.From == "" {
			x.Notes = append(x.Notes, n)
		}
	}
	for id, a := range r.agents {
		x.Agents[id] = indexAgent{a.status, a.run, a.at, a.last}
	}
	for _, c := range r.commands {
		x.Commands = append(x.Commands, indexCommand{*c, c.full, c.path})
	}
	for _, evs := range r.early {
		for _, e := range evs {
			x.Early = append(x.Early, indexNotice{e.id, e.status, e.summary, e.run, e.at})
		}
	}
	for id, u := range t.bgUses {
		x.Uses[id] = indexUse{u.desc, u.command, u.stop, u.at}
	}
	return x
}

func (r *overviewReader) resumeIndex(x *indexTail, parts [][]byte, budget int) bool {
	if x.Log == "" || x.Offset <= 0 || x.Offset > x.Stamp.Size || len(x.Open) == 0 || x.Turns < 0 || len(parts) != (x.Turns+indexTurns-1)/indexTurns {
		return false
	}
	t := r.t
	t.offset = x.Offset
	for j, data := range parts {
		var b indexBlock
		if !unpackIndex(data, &b, &budget) || b.Log != x.Log || len(b.Turns) != min(indexTurns, x.Turns-j*indexTurns) || !r.restoreBlock(b) {
			return false
		}
	}
	t.turnID, t.lastID, t.idAt, t.saidAt = x.TurnID, x.LastID, x.IDAt, x.SaidAt
	t.userCount, t.preTokens, t.backgroundTurn = x.UserCount, x.PreTokens, x.Background
	t.pageAt = append(t.pageAt, x.PageAt...)
	if !slices.IsSorted(t.pageAt) || len(t.pageAt) == 0 || t.pageAt[0] < 0 || t.pageAt[len(t.pageAt)-1] >= t.offset {
		return false
	}
	msgs := make([]*Message, len(x.Messages)+1)
	for n, p := range x.Messages {
		if p.M == nil || p.PlanWas < 0 || p.PlanWas > n || len(p.Asked) > len(p.M.QA) {
			return false
		}
		p.M.at, p.M.outAt, p.M.planWas, p.M.planClosed, p.M.asked = p.At, p.OutAt, msgs[p.PlanWas], p.PlanClosed, p.Asked
		msgs[n+1] = p.M
	}
	valid := true
	at := func(i int) *Message {
		if i <= 0 || i >= len(msgs) {
			valid = false
			return &Message{}
		}
		return msgs[i]
	}
	for _, n := range x.Open {
		m := at(n)
		t.msgs = append(t.msgs, m)
		r.idx.add(m)
	}
	if x.Plan != 0 {
		t.lastPlan = at(x.Plan)
	}
	for id, n := range x.Tools {
		t.tools[id] = at(n)
	}
	t.wraps = map[string]*Message{}
	for id, n := range x.Wraps {
		t.wraps[id] = at(n)
	}
	for _, n := range x.Asks {
		t.turnAsks = append(t.turnAsks, at(n))
	}
	for j, ns := range x.Waiting {
		if j < 0 || j >= len(r.idx.turns) {
			return false
		}
		g := r.idx.turns[j]
		for _, n := range ns {
			g.waiting = append(g.waiting, at(n))
		}
	}
	for _, n := range x.Calls {
		m := at(n)
		if m.Subagent == nil {
			return false
		}
		r.calls = append(r.calls, m)
	}
	r.notes, t.enqueued = x.Notes, x.Enqueued
	for id, a := range x.Agents {
		r.agents[id] = agentState{status: a.Status, run: a.Run, at: a.At, last: a.Last}
	}
	for _, c := range x.Commands {
		c.Row.full = c.Full
		c.Row.path = claudeTaskOutput(r.path, c.Row.ID, c.Path)
		r.commands[c.Row.ID] = &c.Row
	}
	for _, e := range x.Early {
		r.early[e.ID] = append(r.early[e.ID], taskEvent{id: e.ID, status: e.Status, run: e.Run, summary: e.Summary, at: e.At, notice: true})
	}
	t.bgUses = map[string]bgUse{}
	for id, u := range x.Uses {
		t.bgUses[id] = bgUse{desc: u.Desc, command: u.Command, stop: u.Stop, at: u.At}
	}
	return valid
}
