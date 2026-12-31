package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
)

// The page's commands on a session: POST /api/session/{action} {target,
// input}, this Hub's own. target names what the page acted on as this Hub
// listed it; each command checks it against what the Hub knows now, then
// hands input, the body of the action's own machine route, to that route's
// handler, here or on the target's node (commandOnMachine), which answers as
// it always has. Nodes, the CLI and other Hubs keep those routes. Commands on
// one session, or one worker, run one at a time, in order.

// commandTarget is what a command acts on: a pane (its session's sid and
// binding, none for a shell or the Hub's own; its workspace and terminal; a
// worker's run), a worker by its run, a session outside herdr or in history
// (id), or a machine to launch on. Machine is always given, "" this one.
type commandTarget struct {
	SID         string `json:"sid"`
	Binding     string `json:"binding"`
	Machine     string `json:"machine"`
	PaneID      string `json:"pane_id"`
	WorkspaceID string `json:"workspace_id"`
	TerminalID  string `json:"terminal_id"`
	WorkerID    string `json:"worker_id"`
	WorkerRun   string `json:"worker_run"`
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Session     string `json:"session"`
	Via         string `json:"via"`
	Takeover    string `json:"takeover"`
}

// targetFields are commandTarget's fields by their JSON names.
var targetFields = func() map[string]any {
	var m map[string]any
	b, _ := json.Marshal(commandTarget{})
	json.Unmarshal(b, &m)
	return m
}()

// lockKeys are what t's command runs alone on: its session, else its pane or
// the record it names; and its worker, so a stop waits on a send to its pane.
func (t commandTarget) lockKeys() []string {
	var keys []string
	switch {
	case t.SID != "":
		keys = append(keys, "sid "+t.SID)
	case t.PaneID != "":
		keys = append(keys, "pane "+t.PaneID)
	case t.ID != "":
		keys = append(keys, "id "+join(t.ID, t.Machine))
	}
	if t.WorkerID != "" {
		keys = append(keys, "worker "+t.WorkerID)
	}
	return keys
}

type commandRunner func(w http.ResponseWriter, r *http.Request, t commandTarget, input json.RawMessage)

// commandFor is what runs action, nil for none.
func (s *Server) commandFor(action string) commandRunner {
	var run func(w http.ResponseWriter, r *http.Request, action string, t commandTarget, input json.RawMessage)
	switch action {
	case "prompt", "text", "keys", "interrupt", "close", "fork", "side", "model", "rename", "send-now", "withdraw", "queue":
		run = s.paneCommand
	case "fork-history":
		return s.forkHistory
	case "rename-history":
		return s.renameHistory
	case "stop":
		return func(w http.ResponseWriter, r *http.Request, t commandTarget, _ json.RawMessage) {
			s.stopCommand(w, r, t)
		}
	case "external-send", "takeover", "reveal":
		run = s.externalCommand
	case "resume", "resume-send", "launch":
		run = s.launchCommand
	default:
		return nil
	}
	return func(w http.ResponseWriter, r *http.Request, t commandTarget, input json.RawMessage) {
		run(w, r, action, t, input)
	}
}

// sessionCommand: POST /api/session/{action}, from this Hub's own page only.
// It runs once the commands before it on the same session are done; one
// whose page gave up by then runs nothing. A delivery under an operation ID
// runs as that operation (session_command_op.go), alone on its ID too.
func (s *Server) sessionCommand(w http.ResponseWriter, r *http.Request) {
	if crossSite(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "session commands are this Hub's page's own"})
		return
	}
	action := r.PathValue("action")
	run := s.commandFor(action)
	if run == nil {
		badCommand(w, "unknown command")
		return
	}
	var op *opWriter
	unlock := func() {}
	defer func() {
		defer unlock() // even if finish panics
		if op != nil {
			op.finish() // before unlock: the next on its ID finds its answer kept
		}
	}()
	id := r.Header.Get(opHeader)
	if id != "" && opActions[action] {
		op = &opWriter{ResponseWriter: w, note: &opNote{}}
		w, r = op, r.WithContext(context.WithValue(r.Context(), opNoteKey{}, op.note))
	}
	if r.URL.RawQuery != "" {
		badCommand(w, "a command takes no query")
		return
	}
	if op != nil && !opIDRe.MatchString(id) {
		badCommand(w, "invalid operation id")
		return
	}
	t, input, why := readCommand(w, r)
	if why != "" {
		badCommand(w, why)
		return
	}
	keys := t.lockKeys()
	if op != nil {
		keys = append(keys, "write "+id) // sorts after its session's and worker's
	}
	held, err := s.commands.lock(r.Context(), keys)
	if err != nil {
		return
	}
	unlock = held
	if r.Context().Err() != nil {
		return
	}
	if op != nil {
		s.operation(op, r, id, action, t, input, run)
		return
	}
	run(w, r, t, input)
}

// readCommand reads {target, input}: target's fields strings, machine among
// them, its pane and workspace that machine's; input an object.
func readCommand(w http.ResponseWriter, r *http.Request) (t commandTarget, input json.RawMessage, why string) {
	var body struct {
		Target json.RawMessage `json:"target"`
		Input  json.RawMessage `json:"input"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	var fields map[string]any
	if dec.Decode(&body) != nil || json.Unmarshal(body.Target, &fields) != nil {
		return t, nil, "invalid JSON body"
	}
	if _, ok := fields["machine"].(string); !ok {
		return t, nil, "target needs its machine"
	}
	for name, v := range fields {
		if _, known := targetFields[name]; !known {
			return t, nil, "unknown target field " + name
		}
		if _, ok := v.(string); !ok {
			return t, nil, "target field " + name + " must be a string"
		}
	}
	json.Unmarshal(body.Target, &t)
	if t.PaneID != "" && machineOf(t.PaneID) != t.Machine || t.WorkspaceID != "" && machineOf(t.WorkspaceID) != t.Machine {
		return t, nil, "target is on another machine than its machine"
	}
	if len(body.Input) == 0 || body.Input[0] != '{' {
		return t, nil, "input must be an object"
	}
	return t, body.Input, ""
}

func badCommand(w http.ResponseWriter, why string) {
	writeJSON(w, http.StatusBadRequest, map[string]any{"code": "bad_command", "error": why})
}

// rejectCommand answers a command whose target is no longer what the page
// acted on: nothing ran, the page reads the session again.
func rejectCommand(w http.ResponseWriter) {
	writeJSON(w, http.StatusConflict, map[string]any{"code": "target_changed", "error": "这个会话已经变了，刷新后再试"})
}

// commandOnMachine runs h, the handler of machine route pattern (as "POST
// /api/agents/{target}/prompt"), with id its path value and input its body,
// through routed: here, or on the node of id's machine (POST /api/agents: of
// input's machine), as a request to that route would.
func (s *Server) commandOnMachine(w http.ResponseWriter, r *http.Request, pattern, id string, input json.RawMessage, h http.HandlerFunc) {
	method, path, _ := strings.Cut(pattern, " ")
	r = r.Clone(r.Context())
	r.Method, r.Pattern = method, pattern
	if i, j := strings.IndexByte(path, '{'), strings.IndexByte(path, '}'); i >= 0 && j > i {
		r.SetPathValue(path[i+1:j], id)
		path = path[:i] + id + path[j+1:]
	}
	r.URL, r.RequestURI = &url.URL{Path: path}, path
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(input)), int64(len(input))
	s.routed(h)(w, r)
}

// commandLocks lets one command at a time run on a key, the others waiting
// their turn in the order they came; other keys' run alongside.
type commandLocks struct {
	mu sync.Mutex
	m  map[string]*commandTurn
}

type commandTurn struct {
	held  chan struct{} // full while a command runs
	users int           // commands running or waiting
}

// lock takes each of keys in turn, in order; ctx ending first leaves it
// holding none.
func (c *commandLocks) lock(ctx context.Context, keys []string) (unlock func(), err error) {
	slices.Sort(keys)
	keys = slices.Compact(keys)
	n := 0
	unlock = func() {
		for _, k := range keys[:n] {
			c.leave(k, true)
		}
	}
	for _, k := range keys {
		select {
		case c.join(k).held <- struct{}{}:
			n++
		case <-ctx.Done():
			c.leave(k, false)
			unlock()
			return nil, ctx.Err()
		}
	}
	return unlock, nil
}

func (c *commandLocks) join(k string) *commandTurn {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]*commandTurn{}
	}
	turn := c.m[k]
	if turn == nil {
		turn = &commandTurn{held: make(chan struct{}, 1)}
		c.m[k] = turn
	}
	turn.users++
	return turn
}

func (c *commandLocks) leave(k string, held bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	turn := c.m[k]
	if held {
		<-turn.held
	}
	if turn.users--; turn.users == 0 {
		delete(c.m, k)
	}
}
