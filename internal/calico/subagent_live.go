package calico

import (
	"cmp"
	"fmt"
	"hash/fnv"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// What a chat shows of its sub-agents beyond how each stands (subagents.go): what a running one is doing, what a
// finished one answered, and the messages agents send each other. All are in the sub-agents' own logs, each read from
// near its end: on while it runs, once it is done. The session's own log tells what the main agent sent.

// agentDoing is a running sub-agent's latest call, as its chat names it: the client puts it in words.
type agentDoing struct {
	Category string `json:"category"`
	What     string `json:"what,omitempty"`
}

// agentNote is a message between agents: From and To are sub-agents' ids, "" the main agent (To as its log writes it,
// till the overview tells).
type agentNote struct {
	ID   string `json:"id"`
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	Text string `json:"text,omitempty"` // its summary, else its opening; none for one Codex logs encrypted
	Task bool   `json:"task,omitempty"` // it gives new work, as Codex tells apart from a word on the work at hand
	At   int64  `json:"at,omitempty"`
}

const (
	// How far back a running sub-agent's log is read: its latest call, not its history.
	// ponytail: one it resumed before that shows done till its run ends; read its log whole if that comes up
	agentTail     = 512 << 10
	answerTail    = 128 << 10 // and a finished one's, for its answer: the last thing in it
	maxAgentNotes = 12        // the latest, enough for what was sent between two reads of the overview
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
		return &agentNote{To: to, Text: noteText(orStr(argString(args, "summary"), argString(args, "message", "content"))), Task: name == "followup_task"}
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

// Codex writes its calls as code: the command is what it hands tools.exec_command, or a helper it stored before
// (eval(load("sh"))(`…`)), with what it stored filled in (${load("dir")}); a patch names its file. The code may be cut
// short.
var (
	codexCmdRe   = regexp.MustCompile("(?:\\bcmd\\s*:|load\\([^()]*\\)\\)\\s*\\()\\s*(?:`([^`]+)|\"((?:[^\"\\\\]|\\\\.)+)|'((?:[^'\\\\]|\\\\.)+))")
	codexFillRe  = regexp.MustCompile(`\$\{[^}]*\}?`)
	codexCdRe    = regexp.MustCompile(`^\s*cd …[^\n&;]*(?:&&|;|\n)\s*`)
	codexWaitRe  = regexp.MustCompile(`\bwrite_stdin\([^)]*\bchars\s*:\s*(?:""|'')`)
	codexPatchRe = regexp.MustCompile(`\*\*\* (?:Add|Update|Delete) File: ([^\n\\]+)`)
)

// codexCodeDoing is what a call written as code does, never the code itself; nil for one that only waits for a command
// from before.
func codexCodeDoing(code string) *agentDoing {
	if m := codexPatchRe.FindStringSubmatch(code); m != nil {
		return &agentDoing{Category: "edit", What: clip(m[1], 160)}
	}
	d := &agentDoing{Category: "command"}
	if m := codexCmdRe.FindStringSubmatch(code); m != nil {
		cmd := codexCdRe.ReplaceAllString(codexFillRe.ReplaceAllString(m[1], "…"), "") + m[2] + m[3]
		d.What = clip(firstMeaningfulLine(cmd), 160)
	} else if codexWaitRe.MatchString(code) {
		return nil
	}
	return d
}

// takeNote keeps a message read in the log of agent ("" the session's own), the latest few.
func (r *overviewReader) takeNote(agent string, n agentNote) {
	n.ID, n.From = agent+"|"+n.ID, agent
	if slices.ContainsFunc(r.notes, func(o agentNote) bool { return o.ID == n.ID }) { // read again: resumed
		return
	}
	r.notes = append(r.notes, n)
	if len(r.notes) > 8*maxAgentNotes { // some may name no agent listed
		r.notes = slices.Delete(r.notes, 0, 4*maxAgentNotes)
	}
}

// agentLog is the log of the sub-agent id, to be read from tail before its end; nil while there is none of its own yet.
func (r *overviewReader) agentLog(id string, tail int64) *transcript {
	path, ok := subagentLog(r.path, r.format, id)
	if !ok {
		return nil
	}
	t := newTranscript(path, r.format)
	size, ok := t.size()
	if !ok || t.top < 0 {
		return nil
	}
	if from := size - tail; from > t.top {
		t.offset, t.partial = from, true
	}
	return t
}

type agentAnswer struct {
	size int64 // of the log's file it was read from
	text string
}

// answer is what the finished sub-agent id ended on since it was last asked (since, where its row tells): what it handed back, else the last it
// said; when that is nothing, what it had before. An Antigravity one hands back by a message to its maker, and ends by
// saying it did. Its log is read again only once it grew.
func (r *overviewReader) answer(id string, since int64) string {
	path, _ := subagentLog(r.path, r.format, id)
	fi, err := os.Stat(resolveTranscriptPath(path, r.format)) // the one read
	if err != nil {
		return ""
	}
	if a, ok := r.answers[id]; ok && a.size == fi.Size() {
		return a.text
	}
	t := r.agentLog(id, answerTail)
	if t == nil {
		return ""
	}
	t.update()
	text, maker := "", agentParent
	if r.format == "agy" {
		maker = agyTranscriptMeta(path).maker
	}
	for _, m := range slices.Backward(t.msgs) {
		if m.Kind == "user" || text != "" && (m.at < t.askedAt || m.StartedAt < since) { // the run before's
			break
		}
		if m.sent != nil && (m.sent.To == agentParent || m.sent.To == maker) {
			text = m.sent.Text
			break
		}
		if text == "" && m.Kind == "assistant" && !m.Error {
			text = noteText(m.Text)
		}
	}
	r.answers[id] = agentAnswer{fi.Size(), text}
	return text
}

// openAgent opens the log of the running sub-agent id; nil while there is none of its own yet.
func (r *overviewReader) openAgent(id string) *agentReader {
	t := r.agentLog(id, agentTail)
	if t == nil {
		return nil
	}
	a := &agentReader{t: t}
	a.t.onAdd = func(m *Message) {
		switch {
		case m.Kind == "user":
			a.doing = nil // asked anew: nothing done for it yet
		case m.Kind == "tool" && m.sent == nil && m.Category != "plan":
			d := &agentDoing{Category: m.Category, What: clip(orStr(m.Label, m.Summary), 160)}
			if m.Subagent != nil && m.Subagent.Role != "" { // its name, never its whole brief
				d.What = m.Subagent.Role
			} else if r.format == "codex" && m.Name == "exec" {
				d = cmp.Or(codexCodeDoing(orStr(m.Detail, m.Input)), a.doing, &agentDoing{Category: "command"})
			}
			a.doing = d
		}
		if m.Subagent != nil {
			r.kidCalls = append(r.kidCalls, m)
		}
	}
	a.t.onNote = func(n agentNote) { r.takeNote(id, n) }
	a.t.onTask = func(ev taskEvent) { // its own sub-agents', by ids no other in the session has
		// The session's log, read before this one, may have told of what came later: an end noticed there.
		if ev.cmd == nil && (ev.at == 0 || ev.at >= r.agentStates()[ev.id].last) {
			// The parent's checkpoint can resume only its own log. A child's
			// status must come from its current log when it is opened again.
			if r.liveAgents == nil {
				r.liveAgents = maps.Clone(r.agents)
			}
			foldAgent(r.liveAgents, ev)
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

// liveSubagents are the rows of the session's sub-agents with what each is doing or answered, and the latest messages
// between agents. A sub-agent's own ones stand as its log, read on here, tells.
func (r *overviewReader) liveSubagents() ([]subagentRow, []agentNote) {
	rows := r.subagentRows()
	r.followAgents(rows)
	if slices.ContainsFunc(rows, func(s subagentRow) bool { return s.Parent != "" && s.Status == "running" }) {
		rows = r.subagentRows()
		r.followAgents(rows)
	}
	for i := range rows {
		if rows[i].Status == "done" {
			rows[i].Answer = r.answer(rows[i].ID, rows[i].since)
		}
	}
	return rows, r.notesAmong(rows)
}

func (r *overviewReader) agentStates() map[string]agentState {
	if r.liveAgents != nil {
		return r.liveAgents
	}
	return r.agents
}

func (r *overviewReader) subagentRows() []subagentRow {
	return subagentsOf(r.path, r.format, slices.Concat(r.calls, r.kidCalls), r.agentStates())
}

// notesAmong are the latest messages between the agents listed, oldest first, by their ids: a log names an agent by
// its id, the name it was given or its Codex task path.
func (r *overviewReader) notesAmong(rows []subagentRow) []agentNote {
	ids := map[string]string{"": "", "main": "", "/root": ""}
	ids[agySessionIDFromPath(r.path)] = "" // an Antigravity main agent goes by its conversation's id
	for _, s := range rows {               // the first of a name wins: running ones, then the newest
		for _, ref := range []string{s.ID, s.path, s.Name} {
			if _, taken := ids[ref]; !taken {
				ids[ref] = s.ID
			}
		}
	}
	var out []agentNote
	for _, n := range r.notes {
		if n.To == agentParent && r.format == "agy" { // what one tells its swarm's coordinator; any other's is its row's answer alone
			i := slices.IndexFunc(rows, func(s subagentRow) bool { return s.ID == n.From })
			if i < 0 {
				continue
			}
			n.To = rows[i].Parent
		}
		if to, ok := ids[n.To]; ok && to != n.From {
			n.To = to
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
