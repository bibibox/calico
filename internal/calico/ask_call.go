package calico

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

// A permission dialog asks leave for a call: a command to run, files to edit.
// The terminal wraps it, joins it to the prose around it and, once it is
// long, shows only a part. askCall is that call laid out for a card. The
// screen tells that a dialog is up and what it shows of the call
// (screenCall); the agent itself tells the call whole (wholeCall):
//
//   - Claude Code logs a call before it asks leave for it, and its result
//     once it is answered: what may be asked is its last message's calls
//     with no result (claudeOpenCalls);
//   - Codex's shared daemon replays its open requests to a client that joins
//     the thread (codexOpenCalls).
//
// The human answers what the terminal asks, so a whole call replaces the
// screen's only when it is open now, reads as the screen does in all the
// screen shows of it (laidOut), and no other open call does; else the
// screen's stays, marked Cut if it is a part. Neither source answers, holds
// or changes a dialog: that stays with its showing (interactions.go), which
// takes from here what tells two dialogs apart: all the screen shows of them
// (Approval.key) and, once told, the agent's own id of the call (req).
type askCall struct {
	Kind   string `json:"kind"`             // askCommand, askEdit; "" when only the end of a long dialog shows
	Ask    string `json:"ask"`              // the dialog's own question
	Reason string `json:"reason,omitempty"` // why, in the agent's words
	Detail string `json:"detail"`           // the command, or the edit
	Note   string `json:"note,omitempty"`   // what else the dialog says, its warnings, a line each
	Cut    bool   `json:"cut,omitempty"`    // Detail is only a part
	end    bool   // Cut: the part is its end, not its start
	files  string // of an edit, each ending in \x00
	shown  string // all the screen shows of it, for key
	req    string // its agent's own id of it, "" while not told
}

const (
	askCommand = "command"
	askEdit    = "edit"

	askDetailMax = 64 << 10 // of a call's text, on a card
	askCutMin    = 40       // characters a part must show to tell its call
)

// fingerprint sets a's ID, its menu's (approvalID), which takes in its last
// lines only, and with a call its Key, which takes in that as shown too, the
// time left on it aside: the same whether its agent told the call or not.
func (a *Approval) fingerprint() {
	if a.ID = approvalID(*a); a.Call != nil {
		h := sha256.Sum256([]byte(countdownRe.ReplaceAllString(a.Call.shown, "")))
		a.Key = a.ID + "/" + hex.EncodeToString(h[:8])
	}
}

// key is the dialog a on the screen, for the ledger.
func (a *Approval) key() string { return cmp.Or(a.Key, a.ID) }

// reqID is the agent's own id of the call a asks leave for, "" if not told.
func (a *Approval) reqID() string {
	if a.Call == nil {
		return ""
	}
	return a.Call.req
}

// squash is s without its spacing.
func squash(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// ---------------------------------------------------------------- the screen

var (
	codexAskRe  = regexp.MustCompile(`^\s*Would you like to (run the following command|make the following edits)\?$`)
	codexCutRe  = regexp.MustCompile(`^  \[… \d+ lines\]`)
	claudeAskRe = regexp.MustCompile(`^ Do you want to (proceed|create .+|make this edit to .+|overwrite .+)\?$`)
	// Claude Code draws these from the first column, where no text of a dialog starts.
	claudeTopRe   = regexp.MustCompile(`^─{12,}$`)
	claudeSplitRe = regexp.MustCompile(`^╌{12,}$`)
	claudeGutter  = regexp.MustCompile(`^ │ ?`)
	claudeRowRe   = regexp.MustCompile(`^\s*\d+(?: |$)`)
)

// screenCall is the call the dialog on screen asks leave for, first being its
// menu's first choice; nil for a dialog of any other kind, and for one whose
// parts can't be told apart for sure: its card shows the terminal's text.
func screenCall(screen, first string) *askCall {
	lines := strings.Split(screen, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \r")
	}
	menu := len(lines) - 1
	for ; menu >= 0; menu-- {
		if m := numberedRe.FindStringSubmatch(lines[menu]); m != nil && m[2] == "1" {
			break
		}
	}
	for menu > 0 && lines[menu-1] == "" {
		menu--
	}
	if menu <= 0 {
		return nil
	}
	lines = lines[:menu]
	var c *askCall
	switch first {
	case "Yes, proceed (y)":
		c = codexScreenCall(lines)
	case "Yes":
		c = claudeScreenCall(lines)
	}
	if c != nil {
		c.shown = strings.Join([]string{c.Kind, c.Ask, c.Reason, c.Detail, c.Note}, "\x00\n")
	}
	return c
}

// codexScreenCall reads Codex's dialog, all indented by two: its question;
// "Environment: …"; "Reason: …"; then "$ " and the command, its end left out
// when long, or the files an edit goes to.
func codexScreenCall(lines []string) *askCall {
	top := slices.IndexFunc(lines, codexAskRe.MatchString)
	if top < 0 {
		return nil
	}
	c := &askCall{Kind: askCommand, Ask: strings.TrimSpace(lines[top])}
	if slices.ContainsFunc(lines[top+1:], codexAskRe.MatchString) { // a command, or the reply above, holds another: all of it, as it is
		c.Kind, c.Detail = "", unindent(trimBlank(lines[top+1:]), 2)
		return c
	}
	lines = trimBlank(lines[top+1:])
	last := "  $ "
	if strings.Contains(c.Ask, "edits") {
		c.Kind, last = askEdit, "  Destination: "
	}
	at := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, last) })
	if at < 0 {
		return nil
	}
	head, body := lines[:at], slices.Clone(lines[at:])
	why := slices.IndexFunc(head, func(l string) bool { return l == "  Reason:" || strings.HasPrefix(l, "  Reason: ") })
	if why < 0 {
		why = len(head)
	} else { // all of it down to the command, whatever its lines look like
		c.Reason = strings.TrimSpace(strings.TrimPrefix(paragraphs(head[why:]), "Reason:"))
	}
	var notes []string
	for _, p := range strings.Split(paragraphs(head[:why]), "\n") {
		if p != "" && p != "Environment: local" && p != "Description: Apply proposed file edits" {
			notes = append(notes, p)
		}
	}
	c.Note = strings.Join(notes, "\n")
	if c.Kind == askEdit {
		var files []string
		for _, l := range body {
			if f, ok := strings.CutPrefix(l, last); ok {
				files = append(files, f)
			} else if n := len(files) - 1; l != "" { // wrapped
				files[n] += "\n" + strings.TrimPrefix(l, "  ")
			}
		}
		c.Detail, c.files = strings.Join(files, "\n"), strings.Join(files, "\x00")+"\x00"
		return c
	}
	if n := len(body) - 1; codexCutRe.MatchString(body[n]) {
		c.Cut, body = true, body[:n]
	}
	body[0] = "  " + strings.TrimPrefix(body[0], last)
	c.Detail = strings.TrimRight(unindent(body, 2), "\n")
	return c
}

// claudeScreenCall reads Claude Code's dialog, a rule over it and a dashed
// line on each side of the call: "Bash command" and what it is for, or the
// kind of edit and its file; the command, each line after a "│" once it takes
// several, or the edit's rows; its warnings and its question. One taller than
// the pane shows only its end.
func claudeScreenCall(lines []string) *askCall {
	last := len(lines) - 1
	m := claudeAskRe.FindStringSubmatch(lines[last])
	if m == nil {
		return nil
	}
	c := &askCall{Kind: askEdit, Ask: strings.TrimSpace(lines[last])}
	if m[1] == "proceed" {
		c.Kind = askCommand
	}
	top, splits := -1, []int(nil)
	for i := last - 1; i >= 0 && top < 0; i-- {
		switch {
		case claudeTopRe.MatchString(lines[i]):
			top = i
		case claudeSplitRe.MatchString(lines[i]):
			splits = slices.Insert(splits, 0, i)
		}
	}
	var body []string
	switch {
	case top >= 0 && len(splits) == 2:
		head := trimBlank(lines[top+1 : splits[0]])
		if len(head) == 0 {
			return nil
		}
		switch title := strings.TrimSpace(head[0]); {
		case c.Kind == askCommand && title == "Bash command":
			c.Reason = strings.ReplaceAll(paragraphs(head[1:]), "\n", " ")
		case c.Kind == askEdit && (title == "Create file" || title == "Edit file" || title == "Overwrite file"):
			body = append(slices.Clone(head[1:]), "")
		default:
			return nil
		}
		body = append(body, lines[splits[0]+1:splits[1]]...)
	case top < 0 && len(splits) == 1:
		body, c.Cut, c.end = lines[:splits[0]], true, true
	default:
		return nil
	}
	if body = trimBlank(slices.Clone(body)); len(body) == 0 {
		return nil
	}
	switch gutters := !slices.ContainsFunc(body, func(l string) bool { return !claudeGutter.MatchString(l) }); {
	case c.Kind == askEdit && c.Cut && !claudeRowRe.MatchString(body[0]),
		c.Kind == askCommand && !gutters && (c.Cut || len(body) > 1):
		return nil
	case gutters && c.Kind == askCommand:
		for i, l := range body {
			body[i] = claudeGutter.ReplaceAllString(l, "")
		}
		c.Detail = strings.Join(body, "\n")
		if c.Cut { // its head is out of sight: it may be another tool's
			c.Kind = ""
		}
	default:
		margin := len(body[0])
		for _, l := range body {
			if l != "" {
				margin = min(margin, leadingSpaces(l))
			}
		}
		c.Detail = unindent(body, margin)
	}
	notes := slices.Clone(lines[splits[len(splits)-1]+1 : last])
	for i, l := range notes { // each warning is one of its own
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "│") || strings.HasPrefix(t, "⚠") {
			notes[i] = "\n" + strings.TrimSpace(strings.TrimPrefix(t, "│"))
		}
	}
	c.Note = paragraphs(strings.Split(strings.Join(notes, "\n"), "\n"))
	return c
}

// paragraphs is what lines say, each paragraph a line: joined where the
// terminal wrapped it, where Chinese takes no space.
func paragraphs(lines []string) string {
	var ps []string
	p := ""
	for _, l := range append(slices.Clone(lines), "") {
		l = strings.TrimSpace(l)
		if l == "" {
			if p != "" {
				ps = append(ps, p)
			}
			p = ""
			continue
		}
		last, _ := utf8.DecodeLastRuneInString(p)
		first, _ := utf8.DecodeRuneInString(l)
		if p != "" && cells(string(last)) == 1 && cells(string(first)) == 1 {
			p += " "
		}
		p += l
	}
	return strings.Join(ps, "\n")
}

// unindent takes up to n leading spaces off each line.
func unindent(lines []string, n int) string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l[min(n, leadingSpaces(l)):]
	}
	return strings.Join(out, "\n")
}

// ---------------------------------------------------------------- the agent's word

// wholeCall is a, the dialog pane's screen shows, with its call as its agent
// tells it whole, when it is told for sure; else a as it is. Only on a Hub,
// for a pane of its own computer: answers go through it, so what a card shows
// it must be able to check. fresh: for an answer, told from now on, with the
// time that takes.
func (s *Server) wholeCall(pane, kind string, a *Approval, fresh bool) *Approval {
	if a == nil || a.Call == nil || a.Call.req != "" || s.node {
		return a
	}
	local, machine := split(pane)
	if machine != "" {
		return a
	}
	session := cachedTitles("")[local].Session
	var open func(context.Context) []askCall
	switch canonicalSessionKind(kind) {
	case "claude":
		if a.Call.Kind == askEdit { // the dialog draws the edit as no log has it
			return a
		}
		open = func(ctx context.Context) []askCall { return s.claudeOpenCalls(ctx, session) }
	case "codex":
		if t, ok := s.codexTitleFor(local); ok && t.id != "" {
			session = t.id
		}
		sock := s.codexDaemonSock()
		if sock == "" {
			return a
		}
		open = func(ctx context.Context) []askCall { return codexOpenCalls(ctx, sock, session) }
	}
	if open == nil || session == "" {
		return a
	}
	shown := *a.Call
	shown.Note, shown.shown = "", a.key() // its countdown makes it no other
	told := s.calls.told(local, session, shown, open, fresh)
	if told == nil {
		return a
	}
	cp, c := *a, *a.Call // the screen's own stays as its probe keeps it
	c.Kind, c.Reason, c.Detail, c.Cut, c.req = told.Kind, told.Reason, strings.TrimRight(told.Detail, "\n"), false, told.req
	if len(c.Detail) > askDetailMax {
		c.Detail, c.Cut = strings.ToValidUTF8(c.Detail[:askDetailMax], ""), true
	}
	cp.Call = &c
	return &cp
}

// withCall is screen, which reads the dialog pane shows, with its call whole
// (wholeCall): for a page to show.
func (s *Server) withCall(pane, kind string, screen func() (*Approval, bool)) func() (*Approval, bool) {
	return func() (*Approval, bool) {
		a, read := screen()
		return s.wholeCall(pane, kind, a, false), read
	}
}

// How long what an agent told of a dialog's call stands for the passes that
// ask at about the same time, how long one of them waits for it, how long it
// may take at all, and how long an agent that took that long is let be.
const (
	askTellKeep  = 2 * time.Second
	askTellWait  = 250 * time.Millisecond
	askTellLimit = time.Second
	askTellRest  = 10 * time.Second
)

// askTellings is what each pane's agent told last of the call shown there.
// One is asked at a time for a pane.
type askTellings struct {
	mu sync.Mutex
	by map[string]*askTelling
}

type askTelling struct {
	session string
	shown   askCall
	at      time.Time     // when it was asked
	until   time.Time     // stands till then; zero while it is asked
	done    chan struct{} // closed once it has told
	call    *askCall      // till then what it told last of this dialog
}

// told is the one of open's calls that c, shown on pane in session, is. Open
// runs apart: a pass waits askTellWait at most and takes what was told last
// of this dialog meanwhile, if anything; fresh waits for one asked from now on.
func (k *askTellings) told(pane, session string, c askCall, open func(context.Context) []askCall, fresh bool) *askCall {
	now, limit := time.Now(), askTellWait
	if fresh {
		limit = 2 * askTellLimit // one on its way first, then its own
	}
	wait := time.NewTimer(limit)
	defer wait.Stop()
	for {
		k.mu.Lock()
		t := k.by[pane]
		same := t != nil && t.session == session && t.shown == c
		if asked := t != nil && t.until.IsZero(); !asked && (!same || time.Now().After(t.until) || fresh && t.at.Before(now)) {
			n := &askTelling{session: session, shown: c, at: time.Now(), done: make(chan struct{})}
			if same {
				n.call = t.call
			}
			k.put(pane, n)
			go k.ask(n, c, open)
			t, same = n, true
		}
		last, ours := t.call, same && !(fresh && t.at.Before(now))
		k.mu.Unlock()
		select {
		case <-t.done:
			if ours {
				k.mu.Lock()
				defer k.mu.Unlock()
				return t.call
			}
		case <-wait.C:
			if fresh || !same {
				return nil
			}
			return last
		}
	}
}

func (k *askTellings) put(pane string, t *askTelling) {
	if k.by == nil {
		k.by = map[string]*askTelling{}
	}
	if len(k.by) >= 256 { // panes gone
		maps.DeleteFunc(k.by, func(_ string, t *askTelling) bool { return !t.until.IsZero() && time.Now().After(t.until) })
	}
	k.by[pane] = t
}

func (k *askTellings) ask(t *askTelling, c askCall, open func(context.Context) []askCall) {
	ctx, cancel := context.WithTimeout(context.Background(), askTellLimit)
	defer cancel()
	call, keep := c.among(open(ctx)), askTellKeep
	if ctx.Err() != nil {
		call, keep = nil, askTellRest
	}
	k.mu.Lock()
	t.call, t.until = call, time.Now().Add(keep)
	k.mu.Unlock()
	close(t.done)
}

// drop: pane's dialog went or was answered; one alike is asked about anew.
func (k *askTellings) drop(pane string) {
	k.mu.Lock()
	if t := k.by[pane]; t != nil {
		t.shown, t.call = askCall{}, nil
	}
	k.mu.Unlock()
}

// among is the call of open that c shows, nil for none, or when two could be.
func (c askCall) among(open []askCall) *askCall {
	var one *askCall
	for i, o := range open {
		switch {
		case !c.shows(o):
		case one != nil:
			return nil
		default:
			one = &open[i]
		}
	}
	return one
}

// shows: whole, a call as its agent has it, reads as c does on the screen.
func (c askCall) shows(whole askCall) bool {
	if whole.Kind != c.Kind && c.Kind != "" || c.Reason != "" && squash(c.Reason) != squash(whole.Reason) {
		return false
	}
	if c.Kind == askEdit { // the dialog names its files only: the same ones, each once
		files := strings.Split(whole.files, "\x00")
		for _, shown := range strings.Split(c.files, "\x00") {
			i := slices.IndexFunc(files, func(f string) bool { return laidOut([]rune(f), []rune(shown), false) })
			if i < 0 {
				return false
			}
			files = slices.Delete(files, i, i+1)
		}
		return len(files) == 0
	}
	all, shown := []rune(strings.TrimSpace(whole.Detail)), []rune(strings.TrimSpace(c.Detail))
	if c.Cut && len(shown) < askCutMin {
		return false
	}
	if c.end {
		slices.Reverse(all)
		slices.Reverse(shown)
	}
	return laidOut(all, shown, c.Cut)
}

// laidOut: shown is text, or with part its start, as a terminal lays it out:
// each line break of text is one of shown's, a line of shown may break
// anywhere else and start indented, and any other space stays as wide.
func laidOut(text, shown []rune, part bool) bool {
	gap := func(s []rune, i int) int {
		for i < len(s) && unicode.IsSpace(s[i]) {
			i++
		}
		return i
	}
	for i, j := 0, 0; ; i, j = i+1, j+1 {
		ti, sj := gap(text, i), gap(shown, j)
		was, now := text[i:ti], shown[j:sj]
		i, j = ti, sj
		switch {
		case j == len(shown):
			return part || i == len(text)
		case i == len(text) || text[i] != shown[j]:
			return false
		case slices.Contains(now, '\n'):
		case slices.Contains(was, '\n'), len(was) != len(now) && (len(now) == 0 || !slices.Contains(was, '\t')):
			return false
		}
	}
}

// ---------------------------------------------------------------- Claude Code

// Each log is read from its end, further back while its last message is not
// all in; keep what each told by its size and time if sessions with many
// sub-agents make that slow.
const (
	claudeCallTail    = 256 << 10
	claudeCallTailMax = 16 << 20
	claudeAgentsMax   = 200 // sub-agents' logs looked into
)

// claudeOpenCalls is the commands session and its sub-agents have asked for
// and that no result is logged of: running, or waiting for leave. None when
// some may be missing.
func (s *Server) claudeOpenCalls(ctx context.Context, session string) (open []askCall) {
	path, _ := s.findTranscriptByExplicitID("claude", session)
	if path == "" {
		return nil
	}
	agents, _ := filepath.Glob(filepath.Join(claudeSubagentDir(path), "agent-*.jsonl"))
	if len(agents) > claudeAgentsMax {
		return nil
	}
	for _, p := range append([]string{path}, agents...) {
		calls, whole := claudeLogOpenCalls(p, claudeCallTail)
		for tail := int64(claudeCallTail) * 8; !whole && tail <= claudeCallTailMax && ctx.Err() == nil; tail *= 8 {
			calls, whole = claudeLogOpenCalls(p, tail)
		}
		if !whole || ctx.Err() != nil {
			return nil
		}
		open = append(open, calls...)
	}
	return open
}

// claudeLogOpenCalls is the commands of the last message in the log at path
// that have no result yet: an earlier message's all had theirs before it.
// whole: the read took in all of that message.
func claudeLogOpenCalls(path string, tail int64) (open []askCall, whole bool) {
	raw, part, err := readBoundedTailFile(path, tail)
	if err != nil {
		return nil, false
	}
	lines, message, done := bytes.Split(raw, []byte("\n")), "", map[string]bool{}
	for i := len(lines) - 1; i >= 0; i-- {
		var l struct {
			Type    string `json:"type"`
			Side    bool   `json:"isSidechain"`
			Message struct {
				ID      string          `json:"id"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(lines[i], &l) != nil || l.Type != "assistant" && l.Type != "user" || l.Side != isClaudeSubagentLog(path) {
			continue
		}
		if l.Type == "assistant" {
			if message == "" {
				message = l.Message.ID
			}
			if l.Message.ID != message {
				return open, true
			}
		}
		var parts []struct {
			Type  string `json:"type"`
			ID    string `json:"id"`
			Of    string `json:"tool_use_id"`
			Name  string `json:"name"`
			Input struct {
				Command     string `json:"command"`
				Description string `json:"description"`
			} `json:"input"`
		}
		json.Unmarshal(l.Message.Content, &parts) // a plain text has none
		for _, p := range parts {
			switch {
			case p.Type == "tool_result":
				done[p.Of] = true
			case p.Type == "tool_use" && p.Name == "Bash" && p.Input.Command != "" && !done[p.ID]:
				open = append(open, askCall{Kind: askCommand, Reason: p.Input.Description, Detail: p.Input.Command, req: p.ID})
			}
		}
	}
	return open, !part
}

// ---------------------------------------------------------------- Codex

// codexReplayGrace: a daemon replays its open requests at once as it takes the
// thread's joining, before it answers a call made after: this long after both
// with no other, all are in.
const codexReplayGrace = 50 * time.Millisecond

// codexOpenCalls joins thread, which the daemon at sock runs, takes the
// requests it replays and leaves. It answers none, so they stay open in the
// thread's terminal. None when some may be missing.
func codexOpenCalls(ctx context.Context, sock, thread string) (open []askCall) {
	conn, err := dialCodex(ctx, sock)
	if err != nil {
		return nil
	}
	defer conn.close()
	if ids, err := conn.loaded(); err != nil || !ids[thread] { // resuming one it doesn't run would start it there
		return nil
	}
	type message struct {
		method string
		params json.RawMessage
	}
	heard := make(chan message, 1024)
	var missed atomic.Bool
	conn.hear(func(method string, params json.RawMessage) {
		select {
		case heard <- message{method, params}:
		default:
			missed.Store(true)
		}
	})
	if conn.call("thread/resume", map[string]any{"threadId": thread, "excludeTurns": true}, nil) != nil {
		return nil
	}
	if _, err := conn.loaded(); err != nil {
		return nil
	}
	edits := map[string]askCall{} // by its item
	var rest <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-rest:
			if missed.Load() {
				return nil
			}
			return open
		case m := <-heard:
			var p struct {
				Thread  string `json:"threadId"`
				ItemID  string `json:"itemId"`
				Again   string `json:"approvalId"` // a retry's own, on the same item
				Reason  string `json:"reason"`
				Command string `json:"command"`
				Item    struct {
					ID      string `json:"id"`
					Type    string `json:"type"`
					Changes []struct {
						Path string `json:"path"`
						Diff string `json:"diff"`
					} `json:"changes"`
				} `json:"item"`
			}
			if err := json.Unmarshal(m.params, &p); m.method != "" && (err != nil || p.Thread != thread) {
				if err != nil && strings.HasSuffix(m.method, "/requestApproval") {
					return nil
				}
				continue
			}
			switch m.method {
			case "": // the connection went, or a message it can't read
				return nil
			case "item/started":
				if p.Item.Type == "fileChange" {
					files, text := "", []string{}
					for _, ch := range p.Item.Changes {
						files += ch.Path + "\x00"
						text = append(text, ch.Path+"\n"+strings.TrimRight(ch.Diff, "\n"))
					}
					edits[p.Item.ID] = askCall{Kind: askEdit, Detail: strings.Join(text, "\n\n"), files: files}
				}
				continue
			case "item/commandExecution/requestApproval":
				open = append(open, askCall{Kind: askCommand, Reason: p.Reason, Detail: codexScript(p.Command), req: p.ItemID + "/" + p.Again})
			case "item/fileChange/requestApproval":
				e, ok := edits[p.ItemID]
				if !ok {
					return nil
				}
				e.Reason, e.req = p.Reason, p.ItemID+"/"+p.Again
				open = append(open, e)
			default:
				continue
			}
			rest = time.After(codexReplayGrace)
		}
	}
}

// codexScript is the script of a command Codex runs in a shell
// ("/bin/zsh -lc '…'"), as its dialog shows it; else the command.
func codexScript(cmd string) string {
	if t := splitShellTokens(cmd); len(t) == 3 && (t[1] == "-lc" || t[1] == "-c") {
		return t[2]
	}
	return cmd
}
