package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Claude Code asks Calico for leave through its PermissionRequest hook, in the
// settings each session Calico starts gets (claudeSettingsArgs):
//
//	Claude ── hook ──> calico _ask <sock> ── one line: the request ──> Hub
//	Claude <─ stdout ─ calico _ask        <─ one line: the decision ── Hub
//
// The line stays open while the request does, and only _ask can tell how long
// that is: Claude shows its own dialog at the same time and leaves the hook
// running when that, or another hook, is what answers. So _ask watches what
// Claude says of itself (claudeAskOver) and hangs up. It decides nothing by
// itself: with no Hub, or a line gone, it says nothing and the dialog stands.
//
// A sub-agent in the background is the exception: Claude shows its dialog
// only once every hook has returned, so while Calico holds its request the
// terminal shows none.

const (
	claudeAskMax  = 8 << 20 // of a request, a file's whole new text in it
	claudeAskPoll = 200 * time.Millisecond
	claudeAskHold = 24 * time.Hour // the hook's own time limit
)

func (s *Server) claudeAskSock() string { return filepath.Join(s.calicoDataDir(), "asks.sock") }

// claudeHubHooks are the hooks that run _ask, for a session's launch: those
// that tell this Hub of its rounds and compactions (claude_rounds.go) and of
// what it writes (claude_writing.go), which Claude waits for, and with asks the
// one that puts its requests to it.
func (s *Server) claudeHubHooks(asks bool) map[string]any {
	command := "exec " + shellQuote(s.calicoBinFor("")) + " _ask " + shellQuote(s.claudeAskSock())
	hook := func(matcher string, limit time.Duration) []any {
		h := map[string]any{"hooks": []any{map[string]any{"type": "command", "timeout": int(limit / time.Second), "command": command}}}
		if matcher != "" {
			h["matcher"] = matcher
		}
		return []any{h}
	}
	const tell = 5 * time.Second
	hooks := map[string]any{"UserPromptSubmit": hook("", tell), "PreCompact": hook("auto", tell), "PostCompact": hook("auto", tell),
		"MessageDisplay": hook("", 2*time.Second)} // the terminal shows no line before its hook is done
	if asks {
		hooks["PermissionRequest"] = hook("", claudeAskHold)
	}
	return hooks
}

// claudeRequest is a PermissionRequest hook's input, or what a hook that only
// tells (tellClaudeRound) has of its own, and the pane it is on.
type claudeRequest struct {
	Pane        string          `json:"pane"` // _ask's own word: herdr's name for the terminal it runs in
	Event       string          `json:"hook_event_name"`
	Session     string          `json:"session_id"`
	Agent       string          `json:"agent_id"`
	Transcript  string          `json:"transcript_path"`
	Tool        string          `json:"tool_name"`
	Input       json.RawMessage `json:"tool_input"`
	Suggestions []claudeUpdate  `json:"permission_suggestions"`
	Message     string          `json:"message_id,omitempty"` // MessageDisplay's, with the next three
	Index       int             `json:"index,omitempty"`
	Final       bool            `json:"final,omitempty"`
	Delta       string          `json:"delta,omitempty"`
	Call        *toolRequest    `json:"calico_call,omitempty"` // no hook's: a call of Calico's own session tools (claude_tools.go)
}

// claudeUpdate is a change to Claude's permissions, sent back as it came.
type claudeUpdate struct {
	raw   json.RawMessage
	Type  string `json:"type"`
	Mode  string `json:"mode"`
	Rules []struct {
		Tool    string `json:"toolName"`
		Content string `json:"ruleContent"`
	} `json:"rules"`
}

func (u *claudeUpdate) UnmarshalJSON(b []byte) error {
	type plain claudeUpdate
	u.raw = bytes.Clone(b)
	return json.Unmarshal(b, (*plain)(u))
}

func (u claudeUpdate) MarshalJSON() ([]byte, error) { return u.raw, nil }

type claudeDecision struct {
	Behavior  string         `json:"behavior"`
	Updates   []claudeUpdate `json:"updatedPermissions,omitempty"`
	Message   string         `json:"message,omitempty"`
	Interrupt bool           `json:"interrupt,omitempty"`
}

// ---------------------------------------------------------------- the hook

// runAsk is `calico _ask <sock>`.
func runAsk(args []string, stdin io.Reader, stdout io.Writer) {
	pane := os.Getenv("HERDR_PANE_ID")
	raw, err := io.ReadAll(io.LimitReader(stdin, claudeAskMax+1))
	var in claudeRequest
	if len(args) != 1 || pane == "" || err != nil || len(raw) > claudeAskMax || json.Unmarshal(raw, &in) != nil {
		return
	}
	in.Pane = pane
	if in.Tool == "" {
		tellClaudeRound(args[0], in)
		return
	}
	switch in.Tool {
	case "AskUserQuestion", "ExitPlanMode": // more than a yes or no: the terminal's dialog, as its screen shows it
		return
	}
	over, ok := claudeAskOver(in, os.Getppid(), claudeConfigHome()) // before it is told: from then on it may end any time
	if !ok {
		return
	}
	conn, err := net.DialTimeout("unix", args[0], time.Second)
	if err != nil {
		return
	}
	defer conn.Close()
	if json.NewEncoder(conn).Encode(in) != nil {
		return
	}
	go func() {
		for !over() {
			time.Sleep(claudeAskPoll)
		}
		conn.Close()
	}()
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return
	}
	json.NewEncoder(stdout).Encode(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": "PermissionRequest", "decision": json.RawMessage(line)}})
}

func claudeConfigHome() string {
	home, _ := os.UserHomeDir()
	return envOr("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
}

// claudeAskOver tells, each time it is asked, whether Claude, process pid, is
// done with in, answered by something other than this hook; ok is false when
// it is already, or nothing would tell.
//
// The main thread's: Claude's own record of the session says "waiting" from
// before the hook starts till the dialog is answered, each dialog with its
// own time. A sub-agent's leaves that record alone; its log has the call's
// result once it ran, or was refused.
func claudeAskOver(in claudeRequest, pid int, config string) (over func() bool, ok bool) {
	if in.Agent == "" {
		path := filepath.Join(config, "sessions", strconv.Itoa(pid)+".json")
		waits := func() (at int64, read bool) { // since when it waits, 0 for not
			var rec struct {
				Session string `json:"sessionId"`
				Status  string `json:"status"`
				At      int64  `json:"statusUpdatedAt"`
			}
			if b, err := os.ReadFile(path); err != nil || json.Unmarshal(b, &rec) != nil {
				return 0, false // mid-write
			}
			if rec.Session != in.Session || rec.Status != "waiting" {
				return 0, true
			}
			return rec.At, true
		}
		shown, read := waits()
		for i := 0; !read && i < 10; i++ {
			time.Sleep(claudeAskPoll / 4)
			shown, read = waits()
		}
		if shown == 0 { // answered already, or a Claude that keeps no such record: nothing would tell when it is over
			return nil, false
		}
		unread := 0
		return func() bool {
			at, read := waits()
			if unread++; read {
				unread = 0
			}
			return os.Getppid() != pid || read && at != shown || unread > 25 // 5 s: nothing tells any more
		}, true
	}
	log, size := filepath.Join(claudeSubagentDir(in.Transcript), "agent-"+in.Agent+".jsonl"), int64(-1)
	return func() bool {
		if os.Getppid() != pid {
			return true
		}
		fi, err := os.Stat(log)
		if err != nil || fi.Size() == size {
			return false
		}
		size = fi.Size()
		return claudeCallDone(log, in)
	}, true
}

// claudeCallDone: log has a result for every call of just what in asks. Which
// of several alike in is, Claude doesn't say: it waits for them all.
func claudeCallDone(log string, in claudeRequest) bool {
	f, err := os.Open(log)
	if err != nil {
		return false
	}
	defer f.Close()
	want, open, made := compactJSON(in.Input), map[string]bool{}, false
	for r := bufio.NewReader(f); ; {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return made && len(open) == 0
		}
		var l struct {
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		var parts []struct {
			Type  string          `json:"type"`
			ID    string          `json:"id"`
			Of    string          `json:"tool_use_id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		}
		if json.Unmarshal(line, &l) != nil || json.Unmarshal(l.Message.Content, &parts) != nil {
			continue
		}
		for _, p := range parts {
			switch {
			case p.Type == "tool_use" && p.Name == in.Tool && compactJSON(p.Input) == want:
				open[p.ID], made = true, true
			case p.Type == "tool_result":
				delete(open, p.Of)
			}
		}
	}
}

// compactJSON is raw with its keys in order and no spacing.
func compactJSON(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// ---------------------------------------------------------------- the Hub

// serveClaudeAsks takes the requests _ask brings, till ctx ends.
func (s *Server) serveClaudeAsks(ctx context.Context) error {
	sock := s.claudeAskSock()
	os.Remove(sock) // a Hub before this one's: hubLock keeps this directory to one
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		ln.Close()
		return err
	}
	context.AfterFunc(ctx, func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.takeClaudeAsk(ctx, conn)
		}
	}()
	return nil
}

// takeClaudeAsk keeps the request on conn open on the desk till conn ends.
func (s *Server) takeClaudeAsk(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReader(io.LimitReader(conn, 2*claudeAskMax))
	line, err := r.ReadBytes('\n')
	var in claudeRequest
	if err != nil || json.Unmarshal(line, &in) != nil || in.Pane == "" {
		return
	}
	if in.Call != nil {
		s.takeToolCall(ctx, conn, r, in.Pane, *in.Call)
		return
	}
	if in.Tool == "" {
		s.claudeTold(in)
		return
	}
	conn.SetReadDeadline(time.Now().Add(claudeAskHold)) // the hook's own limit: past it no one waits there
	a := in.ask()
	if s.sideChatOrigin("claude", in.Session, "") != nil {
		a.choices = slices.DeleteFunc(a.choices, func(c agentChoice) bool { return leavesAskingRe.MatchString(c.Label) })
	}
	a.answer = func(_ context.Context, reply any) error {
		conn.SetWriteDeadline(time.Now().Add(5 * time.Second)) // its pane's commands wait on this
		if err := json.NewEncoder(conn).Encode(reply); err != nil {
			return errAskLeft
		}
		return nil
	}
	s.desk.put(a)
	defer s.dropAsk(a)
	io.Copy(io.Discard, r) // nothing more comes: this waits for the line to end
}

// ask is in as the desk holds it. Its choices are its dialog's: yes; yes with
// what Claude suggests to allow from now on; no, which ends the turn. The
// human's own words refuse it too, and the turn goes on with them.
func (in claudeRequest) ask() *agentAsk {
	a := &agentAsk{id: askIDBase + "c" + strconv.FormatUint(askIDs.Add(1), 36), pane: in.Pane, call: in.call()}
	a.choices = []agentChoice{{Choice{Label: "Yes", Act: askAllow}, claudeDecision{Behavior: "allow"}}}
	if c, ok := claudeAlways(in.Suggestions); ok {
		a.choices = append(a.choices, agentChoice{c, claudeDecision{Behavior: "allow", Updates: in.Suggestions}})
	}
	a.choices = append(a.choices, agentChoice{Choice{Label: "No", Act: askRefuse}, claudeDecision{Behavior: "deny", Interrupt: true}})
	a.refuse = func() any { return claudeDecision{Behavior: "deny", Interrupt: true} }
	a.words = func(words string) any { return claudeDecision{Behavior: "deny", Message: words} }
	return a
}

// claudeAlways is the choice that takes ups, what Claude suggests to allow from
// now on; ok is false when some of it is of a kind there are no words for: a
// button must say all it does.
func claudeAlways(ups []claudeUpdate) (c Choice, ok bool) {
	var rules []string
	edits := false
	for _, u := range ups {
		switch {
		case u.Type == "addRules" && len(u.Rules) > 0:
			for _, r := range u.Rules {
				switch {
				case r.Content == "":
					rules = append(rules, r.Tool)
				case r.Tool == "Bash": // as its dialog has it
					rules = append(rules, r.Content)
				default:
					rules = append(rules, r.Tool+"("+r.Content+")")
				}
			}
		case u.Type == "setMode" && u.Mode == "acceptEdits":
			edits = true
		default:
			return c, false
		}
	}
	switch what := strings.Join(rules, ", "); {
	case what != "" && !edits:
		return Choice{Label: "Yes, and don't ask again for: " + what, Act: askAlways, For: forRule, What: what}, true
	case edits && what == "":
		return Choice{Label: "Yes, and accept edits for this session", Act: askAlways, For: forEdits}, true
	}
	return c, false
}

// call lays out what in asks leave for, all of it: a tool not known here, by
// what it is given.
func (in claudeRequest) call() askCall {
	var p struct {
		Command     string `json:"command"`
		Description string `json:"description"`
		File        string `json:"file_path"`
		Content     string `json:"content"`
		Old         string `json:"old_string"`
		New         string `json:"new_string"`
		All         bool   `json:"replace_all"`
	}
	json.Unmarshal(in.Input, &p)
	switch {
	case in.Tool == "Bash" && p.Command != "":
		return askCall{Kind: askCommand, Ask: "Do you want to proceed?", Reason: p.Description, Detail: p.Command}
	case in.Tool == "Write" && p.File != "":
		c := askCall{Kind: askWrite, What: filepath.Base(p.File), Ask: "Do you want to create " + filepath.Base(p.File) + "?", Detail: p.File + "\n\n" + diffLines("", p.Content)}
		if _, err := os.Lstat(p.File); err == nil {
			c.Over, c.Ask = true, "Do you want to overwrite "+c.What+"?"
		}
		return c
	case in.Tool == "Edit" && p.File != "":
		c := askCall{Kind: askEdit, What: filepath.Base(p.File), Ask: "Do you want to make this edit to " + filepath.Base(p.File) + "?", Detail: p.File + "\n\n" + diffLines(p.Old, p.New)}
		if p.All {
			c.Note = "replace_all"
		}
		return c
	}
	var b bytes.Buffer
	if json.Indent(&b, in.Input, "", "  ") != nil {
		b.Reset()
	}
	return askCall{Kind: askTool, What: in.Tool, Ask: "Do you want to use " + in.Tool + "?", Detail: b.String()}
}

// diffLines is a change from was to now, "-" and "+" ahead of its lines; the
// lines both start and end with stand once.
func diffLines(was, now string) string {
	split := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	}
	a, b := split(was), split(now)
	head := 0
	for head < min(len(a), len(b)) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < min(len(a), len(b))-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	var out []string
	add := func(mark string, lines []string) {
		for _, l := range lines {
			out = append(out, mark+l)
		}
	}
	add("  ", a[:head])
	add("- ", a[head:len(a)-tail])
	add("+ ", b[head:len(b)-tail])
	add("  ", a[len(a)-tail:])
	return strings.Join(out, "\n")
}
