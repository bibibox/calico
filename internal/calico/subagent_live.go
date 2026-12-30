package calico

import (
	"cmp"
	"fmt"
	"hash/fnv"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// What a chat shows of its sub-agents beyond how each stands (subagents.go): what a running one is doing, and the
// messages agents send each other. Both are in the sub-agents' own logs: each is read on while it runs, from near
// its end. The session's own log tells what the main agent sent.

// agentDoing is a running sub-agent's latest call, as its chat names it: the client puts it in words.
type agentDoing struct {
	Category string `json:"category"`
	What     string `json:"what,omitempty"`
}

// agentNote is a message between agents. While its transcript is read, From and To are as the log writes them (From
// "" is the log's own agent); in an overview they are sub-agents' ids, "" the main agent.
type agentNote struct {
	ID   string `json:"id"`
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	Text string `json:"text,omitempty"` // its summary, else its opening; none for one Codex logs encrypted
	At   int64  `json:"at,omitempty"`
}

const (
	// How far back a running sub-agent's log is read: its latest call, not its history.
	// ponytail: one it resumed before that shows asleep till its run ends; read its log whole if that comes up
	agentTail     = 512 << 10
	maxAgentNotes = 12 // the latest, enough for what was sent between two reads of the overview
	agentParent   = "\x00parent"
)

var boardNameRe = regexp.MustCompile(`(?:^|\s)@([\w-]+)`)

type agentReader struct {
	t     *transcript
	doing *agentDoing
}

// agentMail is the message a call sends to another agent: Claude Code's SendMessage and a sub-agent's hand-back to
// the one that made it, Codex's send_message and followup_task, Antigravity's send_message and post_message. nil for
// any other call.
func agentMail(name string, args map[string]any) *agentNote {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "sendmessage", "send_message", "followup_task":
		to := argString(args, "to", "recipient", "target")
		if to == "" {
			return nil
		}
		return &agentNote{To: to, Text: noteText(orStr(argString(args, "summary"), argString(args, "message", "content")))}
	case "subagenthandback":
		return &agentNote{To: agentParent, Text: noteText(argString(args, "message"))}
	case "post_message": // on an Antigravity swarm's board, for the one it names
		// ponytail: the first alone, where it names several
		text := argString(args, "text")
		m := boardNameRe.FindStringSubmatch(text)
		if m == nil {
			return nil
		}
		n := &agentNote{To: m[1], Text: noteText(strings.TrimPrefix(text, m[0]))}
		if n.To == "coordinator" {
			n.To = agentParent
		}
		return n
	}
	return nil
}

func noteText(s string) string {
	if s = strings.TrimSpace(s); codexSealed(s) {
		return ""
	}
	return clip(s, overviewTurnText)
}

// codexFinalNote is the final answer a Codex child's parent gets, the one message Codex logs in plain text.
func codexFinalNote(author, recipient, content string) *agentNote {
	_, body, ok := strings.Cut(content, "Payload:")
	if !ok || author == "" || !strings.HasPrefix(content, "Message Type: FINAL_ANSWER") {
		return nil
	}
	return &agentNote{From: author, To: recipient, Text: noteText(body)}
}

// takeNote keeps a message read in the log of agent ("" the session's own), the latest few.
func (r *overviewReader) takeNote(agent string, n agentNote) {
	n.ID = agent + "|" + n.ID
	n.From = orStr(n.From, agent)
	if slices.ContainsFunc(r.notes, func(o agentNote) bool { return o.ID == n.ID }) { // read again: resumed
		return
	}
	r.notes = append(r.notes, n)
	if len(r.notes) > 8*maxAgentNotes { // some may name no agent listed
		r.notes = slices.Delete(r.notes, 0, 4*maxAgentNotes)
	}
}

// openAgent opens the log of the running sub-agent id near its end; nil while there is none of its own yet.
func (r *overviewReader) openAgent(id string) *agentReader {
	path, ok := subagentLog(r.path, r.format, id)
	if !ok {
		return nil
	}
	a := &agentReader{t: newTranscript(path, r.format)}
	size, ok := a.t.size()
	if !ok || a.t.top < 0 {
		return nil
	}
	if from := size - agentTail; from > a.t.top {
		a.t.offset, a.t.partial = from, true
	}
	a.t.onAdd = func(m *Message) {
		switch {
		case m.Kind == "user":
			a.doing = nil // asked anew: nothing done for it yet
		case m.Kind == "tool" && m.sent == nil && m.Category != "plan":
			a.doing = &agentDoing{Category: m.Category, What: clip(orStr(m.Label, m.Summary), 160)}
			if m.Subagent != nil && m.Subagent.Role != "" { // its name, never its whole brief
				a.doing.What = m.Subagent.Role
			}
		}
		if m.Subagent != nil {
			r.kidCalls = append(r.kidCalls, m)
		}
	}
	a.t.onNote = func(n agentNote) { r.takeNote(id, n) }
	a.t.onTask = func(ev taskEvent) { // its own sub-agents', by ids no other in the session has
		// The session's log, read before this one, may have told of what came later: an end noticed there.
		if ev.cmd == nil && (ev.at == 0 || ev.at >= r.agents[ev.id].last) {
			foldAgent(r.agents, ev)
		}
	}
	return a
}

// followAgents reads on the logs of the running sub-agents and says on their rows what each is doing. One that
// stopped is read a last time, for what it said to the end.
func (r *overviewReader) followAgents(rows []subagentRow) {
	for i := range rows {
		row := &rows[i]
		a := r.live[row.ID]
		if a == nil && row.Status == "running" {
			a = r.openAgent(row.ID)
		}
		if a == nil {
			continue
		}
		a.t.update()
		a.t.forgetDone()
		if row.Status != "running" || a.t.onAdd == nil { // over, or its log was rewritten: opened anew if it runs on
			delete(r.live, row.ID)
			continue
		}
		r.live[row.ID] = a
		row.Doing = a.doing
	}
}

// liveSubagents are the rows of the session's sub-agents with what each is doing, and the latest messages between
// agents. A sub-agent's own ones stand as its log, read on here, tells.
func (r *overviewReader) liveSubagents() ([]subagentRow, []agentNote) {
	rows := r.subagentRows()
	r.followAgents(rows)
	if slices.ContainsFunc(rows, func(s subagentRow) bool { return s.Parent != "" && s.Status == "running" }) {
		rows = r.subagentRows()
		r.followAgents(rows)
	}
	return rows, r.notesAmong(rows)
}

func (r *overviewReader) subagentRows() []subagentRow {
	return subagentsOf(r.path, r.format, slices.Concat(r.calls, r.kidCalls), r.agents)
}

// notesAmong are the latest messages between the agents listed, oldest first, by their ids: a log names an agent by
// its id, the name it was given or its Codex task path.
func (r *overviewReader) notesAmong(rows []subagentRow) []agentNote {
	ids, parents := map[string]string{"": "", "main": "", "/root": ""}, map[string]string{}
	ids[agySessionIDFromPath(r.path)] = "" // an Antigravity main agent goes by its conversation's id
	for _, s := range rows {               // the first of a name wins: running ones, then the newest
		for _, ref := range []string{s.ID, s.path, s.Name} {
			if _, taken := ids[ref]; !taken {
				ids[ref] = s.ID
			}
		}
		parents[s.ID] = s.Parent
	}
	var out []agentNote
	for _, n := range r.notes {
		from, ok1 := ids[n.From]
		to, ok2 := ids[n.To]
		if n.To == agentParent {
			to, ok2 = parents[from]
		}
		if ok1 && ok2 && from != to {
			n.From, n.To = from, to
			out = append(out, n)
		}
	}
	slices.SortStableFunc(out, func(a, b agentNote) int { return cmp.Compare(a.At, b.At) })
	return out[max(0, len(out)-maxAgentNotes):]
}

// notesSig changes when a message the chat shows does.
func notesSig(notes []agentNote) string {
	h := fnv.New64a()
	for _, n := range notes {
		fmt.Fprintf(h, "%s>%s|", n.ID, n.To)
	}
	return strconv.FormatUint(h.Sum64(), 36)
}
