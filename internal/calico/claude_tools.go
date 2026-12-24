package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// A personal Claude Code session Calico starts here gets the Claude desktop
// app's tools for the end of a turn, served by this binary over stdio (MCP),
// for that process only (claudeToolArgs):
//
//	calico _tools turn            update_plan, wrap_up: the task list in the
//	                              chat, the recap in the session list, and the
//	                              box under the turn's last word. The answer says
//	                              what the page shows; the page draws it from the
//	                              session's log, a refused call never.
//	calico _tools session <sock>  start_session, dismiss_task: work for a session
//	                              of its own, kept by the Hub (session_tasks.go),
//	                              which starts one on the human's click alone.
//
// They go by the app's names: a log reads the same whichever of the two wrote
// it, and a session taken from one to the other finds the tools it knows. None
// of them writes or sends anything by itself, nor runs more than a read-only
// git status (canCommit), so they need no leave.

const (
	turnServer = "ccd_turn"
	taskServer = "ccd_session"
	planTool   = "mcp__" + turnServer + "__update_plan"

	maxPlanSteps  = 12
	maxRecap      = 300 // characters, as the next three
	maxWrapAsk    = 100
	maxWrapLabel  = 24
	maxTaskTitle  = 60
	maxTaskBrief  = 20000 // bytes
	minBackground = 80    // characters
	wrapRefused   = "Not shown"

	commitApp       = "commit"
	commitCheckWait = 2 * time.Second
)

// wrapApps are the app actions wrap_up may offer: what the page does itself,
// each asking the human once more in its own dialog. commit, offered only while
// there is something to commit (canCommit), sends the session a message asking
// it to; Calico runs no git for it. Pull requests, CI and the like have no
// button here, and none is made up.
var wrapApps = []string{"archive", "new_session", commitApp}

// A launch may be typed into a shell, which can cut a line past 4 KB: the
// prompt is one line and short, and how to split tasks off comes with the
// server that does it (claudeTaskAbout, its MCP instructions).
const (
	claudeTurnPrompt = "# Task list and wrap-up (Calico) The user reads this session in Calico, which draws what these tools say. " +
		"Plan: for a request that edits files or runs more than one command, send mcp__ccd_turn__update_plan in the same message as your first tool call, with intro, scope and the whole plan as items; then {advance:true} along with the call that begins each next step. Use it in place of TaskCreate, TaskUpdate and TodoWrite, and do not repeat the plan in prose. " +
		"Wrap-up: in every turn that kept a plan, changed files or ran commands, call mcp__ccd_turn__wrap_up once the work is done and before your closing message, then write that message in full as the last thing you say. recap tells what is now true and what is not done or not verified. Add ask with 1-2 actions only when the next move is the user's, and blocked only when you cannot go on without the answer. " +
		"The app action commit works only while this folder has changes to commit. Calico has no pull request, merge or CI button: ask for such a go-ahead with a reply button in words. A click is the user's answer in those words, never leave for more than they say. When a call is refused, do as its result says and call again. " +
		"Follow-ups: look for one before you wrap up, but most turns have none; then offer none. Work left undone or unverified is no follow-up: finish it or say so plainly. One that rests on what you just found stays here, as ask. Never repeat an offer the user passed over. " +
		"Write these in the user's language. If a tool is listed as deferred, load it with ToolSearch first."
	claudeTaskPrompt = " A task unrelated to this session, or a follow-up of real value that lands apart from this change, goes to mcp__ccd_session__start_session, never only named in prose; one whose brief would mostly retell this conversation stays here."
	claudeTaskAbout  = "Separate tasks in Calico. Work that stands on its own apart from this request goes through start_session: offer (a title only, alone in its message) when the user's latest message names a task unrelated to this session; own_initiative with a full brief for a separate follow-up you found yourself; user_asked only when the user told you to start it in its own session. " +
		"Look for a follow-up before each wrap-up, but most turns have none. Work of this request left undone or unverified is never a task: finish it, or say so plainly. " +
		"What acts on something you just found, or needs a brief that mostly retells this conversation, stays here: put it to the user with wrap_up. When unsure, it is a continuation and stays here. " +
		"A card is for separate work of real value to the user, never again for what they passed over. At most three proposals wait at a time, none twice; withdraw one gone stale with dismiss_task. " +
		"Nothing starts before the user clicks, and Calico brings no report back from a session it starts."
)

// claudeToolArgs are the flags that give a launch those tools, their prompt and
// leave to use just them; nil for a launch they are not for. tasks: with
// start_session too. A launch that brings settings of its own is left as it is
// (claudeSettingsArgs), one with a prompt of its own keeps that. fixed: a
// wrapper's own command and args ahead of args. The flags take "=": two of them
// would else take what follows as theirs.
func (s *Server) claudeToolArgs(args []string, tasks bool, fixed ...string) []string {
	all := append(slices.Clone(unwrapEnvArgv(fixed)), args...)
	brings := func(flags ...string) bool {
		return slices.ContainsFunc(all, func(a string) bool {
			name, _, _ := strings.Cut(a, "=")
			return slices.Contains(flags, name)
		})
	}
	if s.node || brings("--settings", "--strict-mcp-config") {
		return nil
	}
	if i := slices.Index(args, "--resume"); i >= 0 && i+1 < len(args) && s.sideChatOrigin("claude", args[i+1], "") != nil {
		return nil // a side chat only answers
	}
	server := func(args ...string) map[string]any {
		return map[string]any{"type": "stdio", "command": s.calicoBinFor(""), "args": append([]string{"_tools"}, args...)}
	}
	servers := map[string]any{turnServer: server("turn")}
	allowed, prompt := []string{planTool, "mcp__" + turnServer + "__wrap_up"}, claudeTurnPrompt
	if tasks {
		own := server("session", s.claudeAskSock())
		own["env"] = map[string]string{"HERDR_PANE_ID": "${HERDR_PANE_ID:-}"} // the pane is made after these flags
		servers[taskServer] = own
		allowed = append(allowed, "mcp__"+taskServer+"__start_session", "mcp__"+taskServer+"__dismiss_task")
		prompt += claudeTaskPrompt
	}
	flags := []string{"--mcp-config=" + string(jsonNoEscape(map[string]any{"mcpServers": servers})), "--allowedTools=" + strings.Join(allowed, ",")}
	if !brings("--append-system-prompt", "--append-system-prompt-file") {
		flags = append(flags, "--append-system-prompt="+prompt)
	}
	return flags
}

// ---------------------------------------------------------------- the calls

// toolArgs reads a tool call's arguments into v; one the model sent as JSON in
// a string is read as that JSON.
func toolArgs(raw json.RawMessage, v any) bool {
	args, _ := parseToolArgs(raw)
	b, err := json.Marshal(args)
	return args != nil && err == nil && json.Unmarshal(b, v) == nil
}

type planStep struct {
	Content string `json:"content"`
	Status  string `json:"status"` // pending | in_progress | completed
}

// planCall is an update_plan call: a whole new list, or a change to the one kept.
type planCall struct {
	Intro   string     `json:"intro"`
	Scope   string     `json:"scope"`
	Items   []planStep `json:"items"`
	Advance bool       `json:"advance"`
	Done    []float64  `json:"done"`  // from 1
	Start   float64    `json:"start"` // from 1
}

// apply is the list after c, was the one before it; ok is false when c says
// nothing of a list known here. It takes a log as it is: check is for calls.
func (c planCall) apply(was []planStep) (steps []planStep, ok bool) {
	if c.Items != nil {
		for _, it := range c.Items {
			if it.Content = strings.TrimSpace(it.Content); it.Content != "" {
				steps = append(steps, it)
			}
		}
		return steps, len(steps) > 0
	}
	if len(was) == 0 || !c.Advance && len(c.Done) == 0 && c.Start == 0 {
		return nil, false
	}
	steps = slices.Clone(was)
	active := func() int {
		return slices.IndexFunc(steps, func(s planStep) bool { return s.Status == "in_progress" })
	}
	for _, n := range c.Done {
		if i := int(n) - 1; i >= 0 && i < len(steps) {
			steps[i].Status = "completed"
		}
	}
	if i := int(c.Start) - 1; i >= 0 && i < len(steps) {
		for at := active(); at >= 0; at = active() {
			steps[at].Status = "pending"
		}
		steps[i].Status = "in_progress"
	}
	if c.Advance {
		at := active()
		if at >= 0 {
			steps[at].Status = "completed"
		}
		for i := range steps { // the next one waiting after it, else any before it
			if n := (at + 1 + i) % len(steps); steps[n].Status != "completed" {
				steps[n].Status = "in_progress"
				break
			}
		}
	}
	return steps, true
}

// check says why c is refused, nil when it is not.
func (c planCall) check(was []planStep) error {
	if c.Items == nil {
		switch {
		case !c.Advance && len(c.Done) == 0 && c.Start == 0:
			return errors.New("Task list not changed: send intro, scope and items, or advance, or done and start.")
		case len(was) == 0:
			return errors.New("Task list not changed: there is none in this run yet. Send intro, scope and items first.")
		case c.Advance && (len(c.Done) > 0 || c.Start != 0):
			return errors.New("Task list not changed: advance goes alone; use done and start for steps out of order.")
		}
		named := slices.Clone(c.Done)
		if c.Start != 0 {
			named = append(named, c.Start)
		}
		for _, n := range named {
			if n != float64(int(n)) || n < 1 || int(n) > len(was) {
				return fmt.Errorf("Task list not changed: there is no step %v; steps count from 1 to %d.", n, len(was))
			}
		}
		return nil
	}
	if c.Advance || len(c.Done) > 0 || c.Start != 0 {
		return errors.New("Task list not changed: items replaces the whole list, so send it without advance, done or start.")
	}
	if len(c.Items) == 0 || len(c.Items) > maxPlanSteps {
		return fmt.Errorf("Task list not changed: it takes 1 to %d steps.", maxPlanSteps)
	}
	if strings.TrimSpace(c.Intro) == "" {
		return errors.New("Task list not changed: items needs intro, one short sentence on what you are about to do.")
	}
	if !slices.Contains([]string{"first_task", "continuation", "new_task"}, c.Scope) {
		return errors.New(`Task list not changed: items needs scope: "first_task", "continuation" or "new_task".`)
	}
	active := 0
	for i, it := range c.Items {
		if strings.TrimSpace(it.Content) == "" || !slices.Contains([]string{"pending", "in_progress", "completed"}, it.Status) {
			return fmt.Errorf(`Task list not changed: step %d needs content and a status: "pending", "in_progress" or "completed".`, i+1)
		}
		if it.Status == "in_progress" {
			active++
		}
	}
	if active > 1 {
		return errors.New("Task list not changed: only one step is in_progress at a time.")
	}
	return nil
}

// wrapAction is a button of the end-of-turn box: a reply (Label), or an app
// action (Action, of wrapApps; in a log also one only the Claude app has).
type wrapAction struct {
	Label  string `json:"label,omitempty"`
	Action string `json:"action,omitempty"`
}

type wrapCall struct {
	Recap   string       `json:"recap"`
	Ask     string       `json:"ask"`
	Blocked bool         `json:"blocked"`
	Actions []wrapAction `json:"actions"`
}

// runsAsCommand: Claude Code reads a message that starts so as a command, a
// shell line or a note to itself, not as words. No button sends one.
func runsAsCommand(text string) bool {
	return strings.ContainsAny(text[:min(len(text), 1)], "/!#&@")
}

// check says why c is refused, nil when it is not. canCommit is asked only of a
// box that offers a commit.
func (c wrapCall) check(canCommit func() bool) error {
	refuse := func(format string, a ...any) error {
		return fmt.Errorf(wrapRefused+": "+format+" Call wrap_up again.", a...)
	}
	size := utf8.RuneCountInString
	switch {
	case strings.TrimSpace(c.Recap) == "":
		return refuse("recap is missing: say what is now true and what is not done or not verified.")
	case size(c.Recap) > maxRecap:
		return refuse("recap is %d characters; keep it to %d.", size(c.Recap), maxRecap)
	case strings.TrimSpace(c.Ask) == "" && (len(c.Actions) > 0 || c.Blocked):
		return refuse("actions and blocked go with a question in ask; leave them out when nothing waits on the user.")
	case strings.TrimSpace(c.Ask) == "":
		return nil
	case size(c.Ask) > maxWrapAsk || strings.ContainsAny(c.Ask, "\r\n"):
		return refuse("ask is one short question on one line, at most %d characters.", maxWrapAsk)
	case len(c.Actions) == 0 || len(c.Actions) > 2:
		return refuse("ask needs 1 or 2 actions that answer it, your recommendation first.")
	}
	seen := map[wrapAction]bool{}
	for _, a := range c.Actions {
		a.Label = strings.TrimSpace(a.Label)
		if a.Action != "" {
			a.Label = ""
		}
		switch {
		case a.Action == commitApp && !canCommit():
			return refuse("Calico cannot do %q now: git shows nothing to commit in this folder. Offer something else, or leave the question out.", a.Action)
		case a.Action != "" && !slices.Contains(wrapApps, a.Action):
			return refuse("Calico cannot do %q itself, so there is no such button (it has: %s). Ask for a go-ahead with a reply label in the user's words, or leave the question out.", a.Action, strings.Join(wrapApps, ", "))
		case a.Action == "" && a.Label == "":
			return refuse("each action needs a label, or an app action.")
		case size(a.Label) > maxWrapLabel || strings.ContainsAny(a.Label, "\r\n"):
			return refuse("the label %q is too long for a button; keep it to 1-3 words, %d characters.", a.Label, maxWrapLabel)
		case runsAsCommand(a.Label):
			return refuse("the label %q would run as a command; start it with a word.", a.Label)
		case seen[a]:
			return refuse("two actions are the same.")
		}
		seen[a] = true
	}
	return nil
}

// ---------------------------------------------------------------- the servers

// toolCall answers one call: text, or the error that refuses it.
type toolCall func(ctx context.Context, name string, args json.RawMessage) (string, error)

// runTools is `calico _tools turn` and `calico _tools session <sock>`.
func runTools(args []string, in io.Reader, out io.Writer) {
	switch {
	case len(args) == 1 && args[0] == "turn":
		dir, _ := os.Getwd() // the session's: Claude Code starts its servers there
		serveTools(in, out, turnServer, "", turnToolDefs, false, (&turnTools{dir: dir}).call)
	case len(args) == 2 && args[0] == "session":
		serveTools(in, out, taskServer, claudeTaskAbout, taskToolDefs, true, passToolCall(args[1], os.Getenv("HERDR_PANE_ID")))
	}
}

// canCommit: a read-only git status of the repository dir is in shows changes.
// No repository, a git that fails or one that takes too long is a no.
func canCommit(ctx context.Context, dir string) bool {
	root := dir
	for { // projectGitOutput looks for the repository in the folder it is given alone
		if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
			break
		}
		up := filepath.Dir(root)
		if up == root {
			return false
		}
		root = up
	}
	ctx, cancel := context.WithTimeout(ctx, commitCheckWait)
	defer cancel()
	out, err := projectGitOutput(ctx, root, "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=dirty")
	return err == nil && len(out) > 0
}

// turnTools keeps the task list of the turn under way, for this run in dir.
type turnTools struct {
	dir  string
	plan []planStep
}

func (t *turnTools) call(ctx context.Context, name string, args json.RawMessage) (string, error) {
	switch name {
	case "update_plan":
		var c planCall
		if !toolArgs(args, &c) {
			return "", errors.New("Task list not changed: the arguments do not read as update_plan's.")
		}
		if err := c.check(t.plan); err != nil {
			return "", fmt.Errorf("update_plan: %w", err) // each result names it: planTouched
		}
		t.plan, _ = c.apply(t.plan)
		done, now := 0, ""
		for _, s := range t.plan {
			switch s.Status {
			case "completed":
				done++
			case "in_progress":
				now = "; now: " + s.Content
			}
		}
		said := fmt.Sprintf("update_plan: %d of %d steps done%s.", done, len(t.plan), now)
		if c.Items != nil {
			apps := slices.Clone(wrapApps)
			if !canCommit(ctx, t.dir) {
				apps = slices.DeleteFunc(apps, func(a string) bool { return a == commitApp })
			}
			said += " App actions wrap_up can offer: " + strings.Join(apps, ", ") + "."
		}
		return said, nil
	case "wrap_up":
		var c wrapCall
		if !toolArgs(args, &c) {
			return "", errors.New(wrapRefused + ": the arguments do not read as wrap_up's: recap, ask, blocked, actions. Call wrap_up again.")
		}
		if err := c.check(func() bool { return canCommit(ctx, t.dir) }); err != nil {
			return "", err
		}
		checked := ""
		if len(t.plan) > 0 { // done with: the next task sends its own
			t.plan, checked = nil, " The update_plan list is checked off."
		}
		if strings.TrimSpace(c.Ask) == "" {
			return "Nothing is pending, so no question shows; the recap goes to the session list." + checked +
				" Now write your closing message, the whole answer, as the last thing you say this turn.", nil
		}
		return "Shown under this turn, with your question and its buttons." + checked +
			" Now write your closing message, the whole answer, as the last thing you say this turn, without asking the question again.", nil
	}
	return "", fmt.Errorf("unknown tool %q", name)
}

// toolRequest is a call of the session tools on its way to the Hub, and
// toolReply its answer, a line each.
type toolRequest struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

type toolReply struct {
	Text  string `json:"text"`
	Error bool   `json:"error,omitempty"`
}

// passToolCall hands each call of pane's session to the Hub at sock, on a line
// open till it is answered: hanging up takes the question back.
func passToolCall(sock, pane string) toolCall {
	return func(ctx context.Context, name string, args json.RawMessage) (string, error) {
		away := errors.New("Calico cannot be reached: nothing was proposed, started or withdrawn. Do the work here, or tell the user.")
		if pane == "" {
			return "", away
		}
		conn, err := net.DialTimeout("unix", sock, time.Second)
		if err != nil {
			return "", away
		}
		defer conn.Close()
		defer context.AfterFunc(ctx, func() { conn.Close() })()
		if len(args) == 0 {
			args = json.RawMessage("{}")
		}
		var said toolReply
		if json.NewEncoder(conn).Encode(claudeRequest{Pane: pane, Call: &toolRequest{name, args}}) != nil || json.NewDecoder(conn).Decode(&said) != nil {
			return "", errors.New("Calico went away before it answered, so whether anything started is unknown. Do not call again for the same task: ask the user.")
		}
		if said.Error {
			return "", errors.New(said.Text)
		}
		return said.Text, nil
	}
}

// serveTools speaks MCP on in and out, a JSON-RPC message a line, till in ends.
// about: what Claude is told of the server's tools as a whole. waits: calls may
// wait on the human, so they run beside each other and one Claude cancels is
// let go; else they run in the order they came.
func serveTools(in io.Reader, out io.Writer, name, about string, tools json.RawMessage, waits bool, call toolCall) {
	var mu sync.Mutex // of out and open
	open := map[string]context.CancelFunc{}
	say := func(id json.RawMessage, key string, v any) {
		mu.Lock()
		defer mu.Unlock()
		out.Write(append(jsonNoEscape(map[string]any{"jsonrpc": "2.0", "id": id, key: v}), '\n'))
	}
	all, stop := context.WithCancel(context.Background())
	defer stop()
	for r := bufio.NewReader(in); ; {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Version string          `json:"protocolVersion"`
				Name    string          `json:"name"`
				Args    json.RawMessage `json:"arguments"`
				Request json.RawMessage `json:"requestId"`
			} `json:"params"`
		}
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		if len(m.ID) == 0 {
			if m.Method == "notifications/cancelled" {
				mu.Lock()
				if cancel := open[string(m.Params.Request)]; cancel != nil {
					cancel()
				}
				mu.Unlock()
			}
			continue
		}
		switch m.Method {
		case "initialize":
			hello := map[string]any{"protocolVersion": orStr(m.Params.Version, "2025-06-18"),
				"capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": name, "version": version}}
			if about != "" {
				hello["instructions"] = about
			}
			say(m.ID, "result", hello)
		case "ping":
			say(m.ID, "result", map[string]any{})
		case "tools/list":
			say(m.ID, "result", map[string]any{"tools": tools})
		case "tools/call":
			ctx, cancel := context.WithCancel(all)
			mu.Lock()
			open[string(m.ID)] = cancel
			mu.Unlock()
			run := func() {
				defer func() {
					mu.Lock()
					delete(open, string(m.ID))
					mu.Unlock()
					cancel()
				}()
				text, err := call(ctx, m.Params.Name, m.Params.Args)
				if err != nil {
					text = err.Error()
				}
				if ctx.Err() == nil { // one cancelled is answered to no one
					say(m.ID, "result", map[string]any{"content": []any{map[string]string{"type": "text", "text": text}}, "isError": err != nil})
				}
			}
			if waits {
				go run()
			} else {
				run()
			}
		default:
			say(m.ID, "error", map[string]any{"code": -32601, "message": "method not found: " + m.Method})
		}
	}
}

// The tools as Claude reads them. alwaysLoad: at hand from the first message,
// not behind a tool search. Claude Code cuts a description at 2 KB.
var turnToolDefs = json.RawMessage(`[
{"name":"update_plan",
 "description":"Keep the task list Calico shows in the conversation, under your latest words, while you work. Use it for every request that edits files or runs more than one command; skip it for a one-command answer or plain conversation.\n\nNever spend a message on it alone: send it together with the tool call it goes with.\n- Start: with the turn's first tool call, {\"intro\":\"...\",\"scope\":\"...\",\"items\":[...]}: the whole plan in order, short imperative steps, the one you begin \"in_progress\" and the rest \"pending\".\n- Next step: {\"advance\":true} with the call that begins it; it completes the current step and starts the next one waiting.\n- Out of order: {\"done\":[2],\"start\":4}, steps counted from 1.\n- The plan changed, or the user sent something new mid-task: intro, scope and items again, the whole new list.\nscope is what the request is to this session: \"first_task\" until a task was wrapped up here; then \"continuation\" for anything that builds on this conversation, and when unsure; \"new_task\" for unrelated work, which start_session offers a session of its own first.\nOne step at a time is in_progress. wrap_up checks off the rest at the end. Do not also write the plan as a list in your message.",
 "inputSchema":{"type":"object","additionalProperties":false,"properties":{
  "intro":{"type":"string","description":"With items: one short sentence to the user on what you are about to do, shown above the list."},
  "scope":{"type":"string","enum":["first_task","continuation","new_task"],"description":"With items: what this request is to the session."},
  "items":{"type":"array","minItems":1,"maxItems":12,"description":"The whole plan in order; it replaces the list before it.","items":{"type":"object","additionalProperties":false,"required":["content","status"],"properties":{"content":{"type":"string"},"status":{"type":"string","enum":["pending","in_progress","completed"]}}}},
  "advance":{"type":"boolean"},
  "done":{"type":"array","items":{"type":"number"},"description":"Steps now completed, counted from 1."},
  "start":{"type":"number","description":"The step now in progress, counted from 1."}}},
 "annotations":{"readOnlyHint":true,"openWorldHint":false},"_meta":{"anthropic/alwaysLoad":true}},
{"name":"wrap_up",
 "description":"Give a short recap for the user's session list and, only when the next move is the user's, one question with buttons that answer it: a box under your closing message, recap on top. Call it once in every turn that kept a task list, changed files or ran commands: when the work is done, before your closing message. It checks off the task list. Skip it for short answers and plain conversation.\n\nYour closing message is ordinary text right after this call, the last thing you say this turn: the whole answer, which the recap never replaces. The result says whether the question shows; then do not ask it again in the message. A refused call shows nothing: do as the result says and call again.\n\n- recap: what is now true, then where it stands, with what is not done or not verified (nothing committed, not tried in the app). Two or three short sentences that stand on their own. No recommendation here.\n- ask with actions: that one decision, in one short question, without reasons and without listing the options; your recommendation is actions[0]. Leave both out when nothing waits on the user.\n- blocked: only when you cannot go on until the user answers.\n\nA reply button sends its label as the user's message. It gives you those words and nothing more: a go-ahead to push is not one to merge. App actions, each confirmed by the user in Calico: archive (close this session, kept in history), new_session (open the new-session page), commit (sends you the user's go-ahead to commit this task's changes, not to push; refused when git shows none). Calico has no pull request, merge, CI or verify button; ask for those with a reply label such as \"Open a PR\". Work left undone or unverified is no offer: finish it or say so. Do not repeat an offer the user passed over.",
 "inputSchema":{"type":"object","additionalProperties":false,"required":["recap"],"properties":{
  "ask":{"type":"string","description":"The one question, at most 100 characters, when the next move is the user's."},
  "blocked":{"type":"boolean","description":"true when the work stops here until the user answers."},
  "actions":{"type":"array","minItems":1,"maxItems":2,"description":"1-2 buttons that answer ask, your recommendation first; a second only when the user might really pick it.","items":{"type":"object","additionalProperties":false,"properties":{
   "label":{"type":"string","description":"A reply's button text: 1-3 words, at most 24 characters, in the user's words. No leading / ! # & or @."},
   "action":{"type":"string","enum":["archive","new_session","commit"],"description":"An app action, in place of a label."}}}},
  "recap":{"type":"string","description":"At most 300 characters to the user: what is now true, then what is not done or not verified."}}},
 "annotations":{"readOnlyHint":true,"openWorldHint":false},"_meta":{"anthropic/alwaysLoad":true}}
]`)

var taskToolDefs = json.RawMessage(`[
{"name":"start_session",
 "description":"Put a task of its own to the user as a separate Claude Code session in this folder. Nothing starts before the user clicks in Calico, whoever asked.\n\ninitiation says whose task it is:\n- \"offer\": the user's latest message names a task unrelated to this session, or asks you to suggest or split one off. Send title alone, as the only call in the message. It WAITS for \"new session\" or \"do it here\"; for a new session, call again with proposal_id and the brief, and it starts.\n- \"own_initiative\": separate work you noticed or a follow-up that lands apart from this change, of real value to the user; most turns have none. It needs the brief; a card shows and you carry on. Never for a task the user told you to do or work you left undone or unverified, nor for what acts on something you just found here or takes a brief that mostly retells this conversation: ask that with wrap_up.\n- \"user_asked\": the user told you to start this in its own session. It needs the brief and WAITS for the user's click.\nproposal_id alone starts a card the user told you to start; it waits for the click too.\n\nThe brief is prompt (the task, the files or area, what done looks like) and, with context \"fresh\", background: the goal, decisions and constraints for someone who has not seen this conversation. context \"fork\" gives the new session this whole conversation; use it only for a task that leans on it.\n\nThe new session works in this same folder, on this computer, with this session's model; it gets no worktree, so do not give it files you are changing. No other folder, computer, cloud, model or permission mode can be picked. Calico reports nothing back from it: do not wait for it or guess its result.",
 "inputSchema":{"type":"object","additionalProperties":false,"properties":{
  "initiation":{"type":"string","enum":["user_asked","own_initiative","offer"],"description":"Required unless proposal_id is set."},
  "proposal_id":{"type":"string","description":"The task_id of a proposal the user chose or told you to start."},
  "title":{"type":"string","description":"Names the task, at most 60 characters. Required unless proposal_id is set."},
  "prompt":{"type":"string","description":"The brief: the task, the files or area, what done looks like."},
  "context":{"type":"string","enum":["fresh","fork"],"description":"\"fresh\" (default): prompt and background only. \"fork\": this whole conversation and prompt."},
  "background":{"type":"string","description":"Required with \"fresh\", at least 80 characters: goal, decisions and constraints so far."}}},
 "annotations":{"destructiveHint":false,"openWorldHint":false},"_meta":{"anthropic/alwaysLoad":true}},
{"name":"dismiss_task",
 "description":"Withdraw a proposal you made with start_session that the user has not started: the work was done here after all, it turned out unnecessary, or a better proposal replaces it (propose that one first). A card the user answered has left already. Read the result: after \"Not withdrawn\", neither start the task anew nor do it here.",
 "inputSchema":{"type":"object","additionalProperties":false,"required":["task_id"],"properties":{
  "task_id":{"type":"string","description":"The task_id start_session returned."},
  "reason":{"type":"string","description":"Optional, one line: why it is no longer needed."}}},
 "annotations":{"destructiveHint":false,"openWorldHint":false},"_meta":{"anthropic/alwaysLoad":true}}
]`)
