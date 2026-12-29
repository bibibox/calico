package calico

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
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

	claudeLaunchPrefix = "calico-claude-"
	claudeToolDirEnv   = "CALICO_CLAUDE_TOOL_DIR"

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

// A shell can truncate input past 4 KB. Pass the prompts by file, including
// the separate-session rules only when the session tools are available.
var (
	//go:embed claude_turn.md
	claudeTurnPrompt string

	//go:embed claude_task.md
	claudeTaskPrompt string
)

// Keep the core choice in the MCP instructions too. A launch with its own
// appended prompt gets the tools without our prompt files.
const claudeTaskAbout = "Quick things (a question, a read, one edit, a handful of tool calls) stay here. So do a correction, the next iteration, acting on what you just suggested, and testing, checking, reviewing or demoing what you built. When unsure, it is a continuation. " +
	"Unrelated work the user named in their latest message, or work they asked you to suggest or split off, opens with start_session (offer, title only, alone in its message). Use user_asked when they told you to start it in its own session. " +
	"Look for a follow-up before each wrap-up, but most turns leave none. A piece you left or could not verify is still this task. Finish or check it now, or name it in the recap. " +
	"One piece of work that acts on what this session just found stays here while this session has nothing else in flight (no unfinished change or open PR for other work). Ask with wrap_up. When unsure, a brief that would mostly retell what you found here means the work stays here. " +
	"A follow-up of real value that stands on its own gets a start_session card (own_initiative, complete brief), even after a question. After ExitPlanMode, independent steps of an accepted plan may also get cards as described in the session instructions. Three per turn at most, at most three open, none twice. Withdraw one gone stale with dismiss_task. Nothing starts before the user clicks. Calico brings no report back."

// claudeToolArgs adds the turn tools and, for native launches, the session
// tools. Respect settings and appended prompts in both the wrapper's fixed
// command and the launch arguments. Use '=' so flags consume one argument.
func (s *Server) claudeToolArgs(args []string, tasks bool, fixed ...string) ([]string, error) {
	all := append(slices.Clone(unwrapEnvArgv(fixed)), args...)
	brings := func(flags ...string) bool {
		return slices.ContainsFunc(all, func(a string) bool {
			name, _, _ := strings.Cut(a, "=")
			return slices.Contains(flags, name)
		})
	}
	if s.node || brings("--settings", "--strict-mcp-config") {
		return nil, nil
	}
	if i := slices.Index(args, "--resume"); i >= 0 && i+1 < len(args) && s.sideChatOrigin("claude", args[i+1], "") != nil {
		return nil, nil // a side chat only answers
	}
	server := func(args ...string) map[string]any {
		return map[string]any{"type": "stdio", "command": s.calicoBinFor(""), "args": append([]string{"_tools"}, args...)}
	}
	servers := map[string]any{turnServer: server("turn")}
	allowed := []string{planTool, "mcp__" + turnServer + "__wrap_up"}
	file, prompt := "turn.md", claudeTurnPrompt
	if tasks {
		own := server("session", s.claudeAskSock())
		own["env"] = map[string]string{"HERDR_PANE_ID": "${HERDR_PANE_ID:-}"} // the pane is made after these flags
		servers[taskServer] = own
		allowed = append(allowed, "mcp__"+taskServer+"__start_session", "mcp__"+taskServer+"__dismiss_task")
		file, prompt = "turn-task.md", claudeTurnPrompt+claudeTaskPrompt
	}
	flags := []string{"--mcp-config=" + string(jsonNoEscape(map[string]any{"mcpServers": servers})), "--allowedTools=" + strings.Join(allowed, ",")}
	if !brings("--append-system-prompt", "--append-system-prompt-file") {
		path, err := s.claudePromptFile(file, prompt)
		if err != nil {
			return nil, err
		}
		flags = append(flags, "--append-system-prompt-file="+path)
	}
	return flags, nil
}

// Launches of a kind share one prompt file across working directories.
func (s *Server) claudePromptFile(name, prompt string) (string, error) {
	path, err := filepath.Abs(filepath.Join(s.calicoDataDir(), "claude-prompts", name))
	if err != nil {
		return "", fmt.Errorf("无法确定 Claude 提示词文件路径：%w", err)
	}
	if b, err := os.ReadFile(path); err == nil && string(b) == prompt {
		return path, nil
	}
	if err := writeFileAtomic0600(path, []byte(prompt)); err != nil {
		return "", fmt.Errorf("无法写入 Claude 提示词文件：%w", err)
	}
	return path, nil
}

// ---------------------------------------------------------------- the calls

// toolArgs reads a tool call's arguments into v; one the model sent as JSON in
// a string is read as that JSON.
func toolArgs(raw json.RawMessage, v any) bool {
	args, _ := parseToolArgs(raw)
	b, err := json.Marshal(args)
	return args != nil && err == nil && json.Unmarshal(b, v) == nil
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

// A prompt on stdin can beat MCP discovery. Only a launch with that prompt
// and both Calico servers gets the wait hook. The private directory already
// holding its input keeps concurrent starts (even of the same cwd) apart.
type waitClaudeToolsKey struct{}

func claudeToolsEnv(ctx context.Context, env map[string]string, tools []string, dir string) (context.Context, map[string]string) {
	if len(tools) == 0 || dir == "" {
		return ctx, env
	}
	add := map[string]string{claudeToolDirEnv: dir}
	maps.Copy(add, env)
	return context.WithValue(ctx, waitClaudeToolsKey{}, true), add
}

func claudeToolDir() string {
	dir := os.Getenv(claudeToolDirEnv)
	if !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), claudeLaunchPrefix) {
		return ""
	}
	if fi, err := os.Lstat(dir); err == nil && fi.IsDir() && fi.Mode().Perm()&0o077 == 0 {
		return dir
	}
	return ""
}

// SessionStart runs concurrently with MCP startup. Each server marks its
// tools/list reply. Bound the wait in case the user disabled either server.
func waitClaudeTools() {
	const budget = time.Second
	dir := claudeToolDir()
	if dir == "" {
		// A folder trust dialog can outlast the launch directory. Give
		// discovery its full budget when its replies can't be observed.
		time.Sleep(budget)
		return
	}
	turn, task := filepath.Join(dir, turnServer), filepath.Join(dir, taskServer)
	defer syscall.Rmdir(dir) // empty directories only, never a file
	defer syscall.Rmdir(turn)
	defer syscall.Rmdir(task)
	for until := time.Now().Add(budget); time.Now().Before(until); {
		if isDir(turn) && isDir(task) {
			// Claude batches changes to its tool list after reading the replies.
			time.Sleep(60 * time.Millisecond)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// runTools serves the two MCP servers and their SessionStart hook.
func runTools(args []string, in io.Reader, out io.Writer) {
	switch {
	case len(args) == 1 && args[0] == "wait":
		waitClaudeTools()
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
	say := func(id json.RawMessage, key string, v any) error {
		mu.Lock()
		defer mu.Unlock()
		_, err := out.Write(append(jsonNoEscape(map[string]any{"jsonrpc": "2.0", "id": id, key: v}), '\n'))
		return err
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
			if say(m.ID, "result", map[string]any{"tools": tools}) == nil {
				if dir := claudeToolDir(); dir != "" {
					os.Mkdir(filepath.Join(dir, name), 0700)
				}
			}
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
 "description":"Keep the task list the app shows under your latest message while you work. Every request that edits files or runs more than one command gets one (implement-and-test, investigate-then-fix, anything the user listed); only a single-command answer or pure conversation does not.\n\nNever spend a message on this tool alone: send it IN THE SAME MESSAGE as another tool call (in parallel), so it costs no extra round trip.\n- First call: with the VERY FIRST tool call of the turn, even one that only reads or lists files: {\"intro\": \"...\", \"scope\": \"...\", \"items\": [...]}, the whole plan in order, short imperative phrases (at most ~7 words, no numbering), the step you are starting \"in_progress\", the rest \"pending\". If you must look around first, make \"Look at how X is set up\" step one and refine the list once you know.\n- Next step: {\"advance\": true} alongside the call that begins it (completes the in_progress step, starts the next pending one); wrap_up checks off the last step.\n- Out of order: {\"done\": [2], \"start\": 4} (1-based).\n- Plan changed, including right after the user interrupts or sends a new instruction mid-task: intro, scope and {\"items\": [...]} again, the new whole list, so the pinned list never shows an abandoned plan.\n- Every {\"items\"} call says in \"scope\" what this request is to the session: \"first_task\" (nothing finished here yet); after that, \"new_task\" (unrelated work: it builds on nothing done, found or decided here) or \"continuation\" (everything else: anything a few tool calls settle, the next iteration, acting on what you just investigated or suggested, even if that work gets its own commit or PR; when unsure, this one).\nKeep exactly one step in_progress while working and none when everything is done. Do not also write the plan as a numbered list in your message: the pinned list is the plan.",
 "inputSchema":{"type":"object","additionalProperties":false,"properties":{
  "intro":{"type":"string","description":"Required with items: one short sentence telling the user what you are about to do. The app shows it above the list."},
  "scope":{"type":"string","enum":["first_task","continuation","new_task"],"description":"Required with items: \"first_task\", \"continuation\" or \"new_task\" (see the tool description). Omit on advance / done / start updates."},
  "items":{"type":"array","minItems":1,"maxItems":12,"description":"The whole plan, in order (1–12 steps); replaces the previous list.","items":{"type":"object","additionalProperties":false,"required":["content","status"],"properties":{"content":{"type":"string"},"status":{"type":"string","enum":["pending","in_progress","completed"]}}}},
  "advance":{"type":"boolean"},
  "done":{"type":"array","items":{"type":"number"},"description":"Steps now completed, counted from 1."},
  "start":{"type":"number","description":"The step now in progress, counted from 1."}}},
 "annotations":{"readOnlyHint":true,"openWorldHint":false},"_meta":{"anthropic/alwaysLoad":true}},
{"name":"wrap_up",
 "description":"Fill the \"next step\" box the app shows at the end of your turn: a two-or-three-sentence recap and, when this turn leaves the user a decision to make or a step to take, one question and buttons that answer it; a turn with nothing pending ends with the recap alone, and the app then draws no box. Call it once in EVERY turn in which you kept a task list, changed files, ran commands, or completed multi-step work: when this turn's work is done, before any closing message (it also checks off the task list; no closing update_plan is needed). Skip it for short answers, pure conversation, or a brief read-and-explain turn — a reply that names a follow-up is not brief: ask or propose it, and call this.\n\nYour closing message is ordinary text right after this call, the last thing you say this turn: your answer to the user in full, which the recap never replaces. Never write it before this call, where it can reach the user cut to a short summary. The result says whether the box shows your question: ask in the message only a question it does not show.\n\nFields (write recap last) — ask and recap are said to the user, in the second person; a reply button's label is the user's words back to you:\n- ask (with actions, only when the next move is the user's call — a choice of approach, a go-ahead to fix, commit, push, post or send, an approval): just that ONE decision in one short sentence, never two joined by \"and\" (\"Which fix first?\"), with no reason or recommendation and without listing the options the buttons give: your pick, actions[0], is drawn as the primary button. At most 100 characters.\n- recap: what is now true or changed, then where it stands, including what is not done or not verified (for example: nothing committed, or not checked in the app). Two or three short sentences, about 40 words / 300 characters, in the project's own words. No recommendation here.\nEvery field is a top-level parameter holding plain prose (actions: a JSON array); none contains markup or another field.",
 "inputSchema":{"type":"object","additionalProperties":false,"required":["recap"],"properties":{
  "ask":{"type":"string","description":"The one question (≤100 chars) when the next move is the user's call — a choice, a go-ahead (to act here on what this turn found, say), an approval: the decision alone, with no reason or recommendation and without listing the options the buttons give (actions[0] is your pick). Like the recap, never point at anything else in the conversation. Omit it, and actions, when nothing waits on the user."},
  "blocked":{"type":"boolean","description":"true when your work stops here until the user answers (the app marks the session as waiting on them); omit when the answer can wait."},
  "actions":{"type":"array","minItems":1,"maxItems":2,"description":"1–2 buttons, recommendation first. They are answers to your ask: the first accepts your recommendation, and another is there only when it is a realistic alternative the user might pick instead — not a menu of everything you mentioned. When blocked is true, they are the most likely answers to your question. Never repeat an offer the user passed over, as an app action, a reply or a question in your closing message, unless what it acts on has changed since or they bring it up.","items":{"type":"object","additionalProperties":false,"properties":{
   "label":{"type":"string","description":"For a reply: the button text, 1–3 words (4 only when three cannot say it) / 24 characters — \"Yes, fix 1\", \"Not now\": a button, not a sentence. A click sends it to you as the user's answer. Never a go-ahead to commit: that is the commit app action. No leading / ! # & or @. Ignored for an app action."},
   "action":{"type":"string","enum":["archive","new_session","commit"],"description":"An app action update_plan’s result listed as available, or one your own work this turn made available. Others are refused, so do not guess. Offer commit only once the work the user asked for is done and there are changes to commit. Omit for a reply. Calico confirms each action with the user. archive closes this session and keeps its history, new_session opens the new-session page, commit asks you to commit this task’s changes without pushing. For a go-ahead to open a PR, merge, fix CI or verify, use a reply label."}}}},
  "recap":{"type":"string","description":"Two or three short sentences to the user (≤300 chars): what is now true or changed, then where it stands, including what is not done or not verified. Its first sentence is the sidebar status. It must stand on its own, since it is also read away from the transcript and the box draws under anything you write after this call: never point at anything else in the conversation (\"listed below\", \"see above\", \"in my message\")."}}},
 "annotations":{"readOnlyHint":true,"openWorldHint":false},"_meta":{"anthropic/alwaysLoad":true}}
]`)

var taskToolDefs = json.RawMessage(`[
{"name":"start_session",
 "description":"Start a separate Claude Code session for a task while you stay with the user (when: see \"Starting other sessions\"). initiation says who wants it: \"user_asked\" waits for the user’s click to start it; \"offer\" is for a task the user named in their latest message (unrelated work here, or \"suggest / split off / make a task or session for X\"): called with a title alone, it shows a \"New session\" / \"Do it here\" card and WAITS for their answer, so it must be the only call in that message (no update_plan, no other tool); the result then tells you to carry on here, or to send the brief with proposal_id so the session starts; \"own_initiative\" is for work you propose yourself that the user has not told you to do — something you noticed, or the follow-up your own answer or work turned up (when your reply calls work a follow-up or a separate PR, propose it here rather than only saying so, unless it acts on what this session just found with nothing else in flight), never what \"Starting other sessions\" keeps here or gives to a subagent; the user sees a card and nothing runs until they start it, by clicking it or by telling you (then call this again with just proposal_id, which also waits for their click).\n\"user_asked\" and \"own_initiative\" both need a prompt — the brief: the task, the files or area, what done looks like — and the call is refused without it; background does not stand in for it. Only an \"offer\" is a title alone.\ncontext: \"fork\" = this whole conversation + your prompt. \"fresh\" (default) = your prompt + background only, so background is required too, at least 80 characters.\nThe new session shares this folder, computer and model. Two writers never touch the same files. Calico brings no report back. Do not wait for it or guess its result. For the exception for independent steps after ExitPlanMode, see \"Starting other sessions\".",
 "inputSchema":{"type":"object","additionalProperties":false,"properties":{
  "initiation":{"type":"string","enum":["user_asked","own_initiative","offer"],"description":"\"user_asked\": the user asked in words for separate, parallel or background work, or told you to start this piece — Calico asks for confirmation (not for a piece \"Starting other sessions\" gives to a subagent). \"offer\": a task the user named in their latest message (unrelated work for this session, or one they asked you to suggest, split off or make a session for) — the user is asked first and the call waits for their answer; send only title with it (the brief follows, with proposal_id, if they choose New session). \"own_initiative\": work you propose yourself that the user has not told you to do — something you noticed, or the follow-up your own answer or work turned up; it waits as a proposal card until the user starts it; never for a task the user's message tells you to do, nor for the one piece of work \"Starting other sessions\" keeps here, nor for what it gives to a subagent. The independent steps after ExitPlanMode are the one exception. Required unless proposal_id is set."},
  "proposal_id":{"type":"string","description":"For an offer where the user chose New session, send the returned proposal_id with the brief. To start a proposal the user told you to start, exactly as proposed, send only proposal_id set to its task_id. To start it with changes, dismiss_task it first and read the result. If withdrawn, start a new session with the revised brief."},
  "title":{"type":"string","description":"Name the task on one line, starting with a word, at most 60 characters. Required unless proposal_id is set."},
  "prompt":{"type":"string","description":"The brief: the task, the files or area, what done looks like. Required for \"user_asked\" and \"own_initiative\" — the call is refused without it, and background does not stand in for it; an \"offer\" leaves it out and you send it with proposal_id once they choose New session. Here and in background, put file paths and code identifiers in backticks."},
  "context":{"type":"string","enum":["fresh","fork"],"description":"\"fresh\" (default) for a self-contained task or once this conversation is long. \"fork\" for a task that leans on this conversation while it is short."},
  "background":{"type":"string","description":"Required with \"fresh\", besides prompt: at least 80 characters of overall goal, decisions and constraints so far, how this piece fits — for someone who has not seen this conversation. Ignored for \"fork\"."}}},
 "annotations":{"destructiveHint":false,"openWorldHint":false},"_meta":{"anthropic/alwaysLoad":true}},
{"name":"dismiss_task",
 "description":"Withdraw a proposal you made with start_session (initiation \"own_initiative\" or \"offer\") that the user has not started.\n\nCall this when it went stale: the work was done here after all (by you or the user), it turned out unnecessary, or you proposed a better-scoped replacement (propose the new one first, then dismiss the old task_id). A card the user answered has already left, \"Do it here\" included, so it needs no call.\n\nRead the result before you start the task anew or do it here: after \"Not withdrawn\", do neither.",
 "inputSchema":{"type":"object","additionalProperties":false,"required":["task_id"],"properties":{
  "task_id":{"type":"string","description":"The task_id the start_session proposal returned."},
  "reason":{"type":"string","description":"Optional one-line reason the suggestion is no longer needed, e.g. \"fixed in this session\" or \"superseded by task_ab12cd34\"."}}},
 "annotations":{"destructiveHint":false,"openWorldHint":false},"_meta":{"anthropic/alwaysLoad":true}}
]`)
