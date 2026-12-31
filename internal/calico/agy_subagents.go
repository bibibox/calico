package calico

import (
	"bufio"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// An Antigravity sub-agent, made by invoke_subagent or added to a swarm, is a conversation of its own, its folder
// beside its maker's in brain/. The maker's keeps a card of each in subagents/ (its role, its type, whether it was
// killed), and in messages/ what the system told it of them: that one failed, that all were stopped. Else its own log
// tells how one stands, as agy's own swarm board has it (turnEnded and backgroundCommands in its main.mjs): it is done
// at a reply that calls nothing or once its swarm_wait went through, with no command of its own left in the background,
// and runs on once told something more.

type agyCard struct {
	Of struct {
		Type string `json:"typeName"`
		Role string `json:"role"`
	} `json:"subagentDescriptor"`
	State string `json:"state"`
}

var (
	agySwarmRoleRe = regexp.MustCompile(`^Swarm \w+ \((.+)\)$`) // the name it goes by on the swarm's board
	agyFailedRe    = regexp.MustCompile(`^The subagent .* with id "([0-9a-f-]+)" encountered an error`)
	agyStoppedRe   = regexp.MustCompile(`^\[Notice\] All your (subagents and )?background tasks have been stopped`)
	agyInBackRe    = regexp.MustCompile(`background task with task id: (\S+)`)
	// agyMessageRe is a message as the log of the conversation it was sent to has it: its sender, a conversation, one
	// of its tasks (<id>/task-<n>) or "system", and what it says.
	agyMessageRe = regexp.MustCompile(`(?s)\[Message\] (?:timestamp=\S+ )?sender=(\S+) (?:priority=\S+ )?content=(.*?)\s*(?:</SYSTEM_MESSAGE>\s*)?$`)
)

// agySubagents: the session's by the cards in its folder, theirs by those in their own.
func agySubagents(path string, calls []*Message) []subagentRow {
	self := agySessionIDFromPath(path)
	if self == "" {
		return nil
	}
	made := map[string]*Message{}
	for _, m := range calls {
		made[m.Subagent.ID] = m
	}
	type maker struct {
		id     string
		halted []int64 // each time all it made, and all they made, were stopped
	}
	var rows []subagentRow
	brain, seen := agyBrain(path), map[string]bool{self: true}
	for todo := []maker{{id: self}}; len(todo) > 0; todo = todo[1:] {
		by, sys := todo[0], filepath.Join(brain, todo[0].id, ".system_generated")
		cards, _ := os.ReadDir(filepath.Join(sys, "subagents"))
		if len(cards) == 0 {
			continue
		}
		failed, halted := agyConvOf(filepath.Join(brain, by.id)).mail(filepath.Join(sys, "messages"))
		halted = append(halted, by.halted...)
		slices.Sort(halted)
		for _, de := range cards {
			id, ok := strings.CutSuffix(de.Name(), ".json")
			if !ok || !conversationRe.MatchString(id) || seen[id] {
				continue
			}
			var card agyCard
			b, err := os.ReadFile(filepath.Join(sys, "subagents", de.Name()))
			fi, err2 := de.Info()
			if err != nil || err2 != nil || json.Unmarshal(b, &card) != nil { // one being written is read next time
				continue
			}
			seen[id] = true
			row := subagentRow{ID: id, Name: card.Of.Role, Type: card.Of.Type, Background: true}
			if m := agySwarmRoleRe.FindStringSubmatch(row.Name); m != nil {
				row.Name = m[1]
			}
			if by.id != self {
				row.Parent = by.id
			} else if m := made[id]; m != nil {
				row.placeCall(m)
			}
			st := agyConvOf(filepath.Join(brain, id)).stands(filepath.Join(brain, id), agyLogIn(brain, id), failed[id], halted)
			carded := fi.ModTime().UnixMilli() // written as it was made, and as it was killed
			killed := strings.HasSuffix(card.State, "_KILLED")
			ran := orZero(st.ran, carded)
			stop, _ := slices.BinarySearch(halted, ran) // the first since
			switch {
			case failed[id] >= ran:
				st.status, st.at = "error", failed[id]
			case st.status != "running":
			case killed:
				if st.status, st.at = "stopped", carded; stop < len(halted) { // whichever came first
					st.at = min(st.at, halted[stop])
				}
			case stop < len(halted):
				st.status, st.at = "stopped", halted[stop]
			}
			row.since = st.said
			row.Status, row.StartedAt, row.ChangedAt = st.status, orZero(st.born, row.StartedAt), orZero(st.at, row.StartedAt)
			rows = append(rows, row)
			theirs := slices.Clip(halted)
			if killed { // with all it made
				theirs = append(theirs, carded)
			}
			todo = append(todo, maker{id, theirs})
		}
	}
	return rows
}

// agyBrain is the folder the conversation logged at path has its own in, beside those of its sub-agents.
func agyBrain(path string) string {
	return filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(path))))
}

// agyStand is how a conversation stands by its log, times in Unix ms.
type agyStand struct {
	status string // how its turn ended, done or stopped; "" while one goes on
	at     int64  // when it did
	since  int64  // when it last had something to do again
	said   int64  // and when it last had, of the times it then said something
	born   int64
	ran    int64 // when it was last told something or replied: one that failed or was stopped has run on if after that
	step   int64 // its latest reply's, the calls it made, how many of them have results, and whether its swarm_wait's is in
	calls  []agyCall
	got    int
	parked bool
	cmds   map[string]int64 // its commands still running in the background, and when each went there
}

type agyCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

// agyConv is what was read of a conversation so far: its log, and the messages others sent it.
type agyConv struct {
	mu      sync.Mutex
	path    string
	offset  int64
	stand   agyStand
	seen    map[string]bool
	failed  map[string]int64 // its sub-agents that failed, and when
	over    map[string]bool  // its background tasks that ended without waking it
	halted  []int64          // each time all its sub-agents were stopped
	cleared int64            // when all its background tasks last were
}

var agyConvs = struct {
	sync.Mutex
	m map[string]*agyConv
}{m: map[string]*agyConv{}}

func agyConvOf(dir string) *agyConv {
	agyConvs.Lock()
	defer agyConvs.Unlock()
	c := agyConvs.m[dir]
	if c == nil {
		if len(agyConvs.m) >= 4096 {
			agyConvs.m = map[string]*agyConv{}
		}
		c = &agyConv{seen: map[string]bool{}, failed: map[string]int64{}, over: map[string]bool{}}
		agyConvs.m[dir] = c
	}
	return c
}

// stands reads on the log at path ("": none yet) of the conversation in dir and tells how it stands: running, done or
// stopped, and since when. failed is when it last failed, halted each time it was stopped, in order, as its maker was told.
func (c *agyConv) stands(dir, path string, failed int64, halted []int64) agyStand {
	c.mu.Lock()
	defer c.mu.Unlock()
	if f, err := os.Open(path); err == nil {
		defer f.Close()
		if n, _ := f.Seek(0, io.SeekEnd); path != c.path || n < c.offset { // another, or rewritten
			c.path, c.offset, c.stand = path, 0, agyStand{}
		}
		f.Seek(c.offset, io.SeekStart)
		for r := bufio.NewReaderSize(f, 64<<10); ; {
			line, err := r.ReadBytes('\n')
			if err != nil { // the end, or a line still being written
				break
			}
			c.offset += int64(len(line))
			c.stand.take(line, failed, halted)
		}
	}
	if c.stand.status != "" && len(c.stand.cmds) > 0 { // the end of one may be told it without waking it: not in its log
		c.readMail(filepath.Join(dir, ".system_generated", "messages"))
		for id, at := range c.stand.cmds {
			if c.over[id] || c.cleared >= at {
				delete(c.stand.cmds, id)
			}
		}
	}
	st := c.stand
	if st.status == "" || len(st.cmds) > 0 {
		st.status, st.at = "running", st.since
	}
	return st
}

func (s *agyStand) take(line []byte, failed int64, halted []int64) {
	var e struct {
		Step      int64     `json:"step_index"`
		Type      string    `json:"type"`
		Source    string    `json:"source"`
		Status    string    `json:"status"`
		CreatedAt string    `json:"created_at"`
		Content   string    `json:"content"`
		Error     string    `json:"error"`
		ToolCalls []agyCall `json:"tool_calls"`
	}
	if json.Unmarshal(line, &e) != nil || e.Source == "SYSTEM_SDK" && e.Type == "SYSTEM_MESSAGE" && e.Content+e.Error == "" { // a hook's card, for me to see
		return
	}
	at := parseTimestampMs(e.CreatedAt)
	if s.born == 0 || s.status != "" && len(s.cmds) == 0 {
		s.since = at
	}
	ended, ran := "", s.born == 0 || e.Type == "USER_INPUT"
	s.born = orZero(s.born, at)
	switch e.Type {
	case "SYSTEM_MESSAGE":
		if m := agyMessageRe.FindStringSubmatch(e.Content); m == nil {
		} else if conversationRe.MatchString(m[1]) {
			ran = true
		} else if agyTaskOver(m[1], m[2]) {
			delete(s.cmds, m[1])
		} else if m[1] == "system" && agyStoppedRe.MatchString(m[2]) {
			clear(s.cmds)
		}
	case "PLANNER_RESPONSE":
		s.step, s.calls, s.got, s.parked = e.Step, e.ToolCalls, 0, false
		if e.Status == "ERROR" { // tried again; one it stops on, the system tells its maker of
			break
		}
		if ran = true; len(e.ToolCalls) == 0 {
			if ended = "done"; e.Status == "CANCELED" {
				ended = "stopped"
			}
		}
	case "GENERIC": // a call's result, their steps in the calls' order
		if i := e.Step - s.step - 1; i >= 0 && i < int64(len(s.calls)) {
			s.result(s.calls[i], e.Status, e.Content, at)
			if s.got++; s.parked && s.got == len(s.calls) {
				ended = "done"
			}
		}
	}
	if ran {
		if s.ran <= failed && failed < at { // on again
			s.since = at
		}
		for _, h := range halted {
			if s.ran <= h && h < at { // and what it had in the background stopped with it
				s.since = at
				maps.DeleteFunc(s.cmds, func(_ string, began int64) bool { return began <= h })
			}
		}
		s.ran = at
	}
	if e.Type == "PLANNER_RESPONSE" && strings.TrimSpace(e.Content) != "" {
		s.said = s.since
	}
	if s.status = ended; ended != "" {
		s.at = at
	}
}

func (s *agyStand) result(c agyCall, status, content string, at int64) {
	switch {
	case c.Name == "swarm_wait" && status == "DONE":
		s.parked = true
	case c.Name == "run_command" && status == "RUNNING":
		args, _ := parseToolArgs(c.Args)
		if m := agyInBackRe.FindStringSubmatch(content); m != nil && argString(args, "IsDaemon") != "true" {
			if s.cmds == nil {
				s.cmds = map[string]int64{}
			}
			s.cmds[m[1]] = at
		}
	case c.Name == "manage_task" && status == "DONE":
		if args, _ := parseToolArgs(c.Args); argString(args, "Action") == "kill" {
			task := argString(args, "TaskId") // perhaps without its conversation's id
			for id := range s.cmds {
				if id == task || strings.HasSuffix(id, "/"+task) {
					delete(s.cmds, id)
				}
			}
		}
	}
}

// agyTaskOver: a message from the background task sender says that it ended.
func agyTaskOver(sender, text string) bool {
	return strings.HasPrefix(text, `Task id "`+sender+`" `)
}

// mail tells which sub-agents last failed when, and each time all were stopped (agy restarted, or I cancelled them).
func (c *agyConv) mail(dir string) (failed map[string]int64, halted []int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.readMail(dir)
	return maps.Clone(c.failed), slices.Clone(c.halted)
}

// readMail reads the messages new in dir, each once; c.mu is held.
func (c *agyConv) readMail(dir string) {
	ents, _ := os.ReadDir(dir)
	for _, de := range ents {
		n := de.Name()
		if c.seen[n] || filepath.Ext(n) != ".json" || n == "read.json" {
			continue
		}
		var m struct {
			Sender    string `json:"sender"`
			Priority  string `json:"priority"`
			Timestamp string `json:"timestamp"`
			Content   string `json:"content"`
		}
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil || json.Unmarshal(b, &m) != nil { // one being written is read next time
			continue
		}
		c.seen[n] = true
		if m.Priority == "MESSAGE_PRIORITY_LOW" && agyTaskOver(m.Sender, m.Content) { // any other is about to wake it: its log will tell
			c.over[m.Sender] = true
		}
		if m.Sender != "system" {
			continue
		}
		at := parseTimestampMs(m.Timestamp)
		if f := agyFailedRe.FindStringSubmatch(m.Content); f != nil {
			c.failed[f[1]] = max(c.failed[f[1]], at)
		} else if f := agyStoppedRe.FindStringSubmatch(m.Content); f != nil {
			if c.cleared = max(c.cleared, at); f[1] != "" {
				c.halted = append(c.halted, at)
			}
		}
	}
}
