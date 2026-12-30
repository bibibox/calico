package calico

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Codex's shared daemon puts each request for leave, and each question a turn
// waits on, to every client that has joined its thread, and takes the first
// answer: the terminal's own Codex is one of them, Calico another. Calico keeps
// one connection and joins the threads its panes run, whose replies it hears
// as they are written too. The daemon says "…/requestApproval" as a request
// opens, again for one open already as Calico joins, and
// "serverRequest/resolved" as it is answered by whoever; with the connection
// gone, so are the requests it brought, till the next one brings them again.

const codexAsksHeard = 4096 // messages that may wait; more, and it starts over

// How often the panes' threads are looked at, and how long the daemon may take
// over one call: longer, and it is left and joined anew.
var (
	codexAsksEvery = 2 * time.Second
	codexAsksCall  = 5 * time.Second
)

func (s *Server) serveCodexAsks(ctx context.Context) error {
	s.threads.mu.Lock()
	s.threads.said = make(chan struct{}, 1)
	s.threads.mu.Unlock()
	s.native.ctx = ctx
	go s.reclaimNativeCodex(ctx)
	go s.watchCodexAsks(ctx)
	return nil
}

// watchCodexAsks keeps the panes' Codex requests on the desk till ctx ends.
func (s *Server) watchCodexAsks(ctx context.Context) {
	tick := time.NewTicker(codexAsksEvery)
	defer tick.Stop()
	for {
		if sock := s.codexDaemonSock(); sock != "" && len(s.codexPaneThreads()) > 0 {
			s.followCodexAsks(ctx, sock, tick.C)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// codexThreadKnown is the thread local pane is on, told by its title, herdr
// (told) or its launch, "" when none of them tells.
func (s *Server) codexThreadKnown(pane, told string) string {
	p, _ := s.codexTitleFor(pane)
	thread := cmp.Or(p.id, strings.TrimSpace(told), s.namedSession("codex", pane))
	if !wholeNative("codex", thread) || s.codexTitleOff(pane, thread) {
		return ""
	}
	return thread
}

// codexPaneThreads is the pane each such thread is on now: not one its title
// has moved on from (/new).
func (s *Server) codexPaneThreads() map[string]string {
	s.threads.mu.Lock()
	on := maps.Clone(s.threads.on)
	s.threads.mu.Unlock()
	maps.DeleteFunc(on, func(thread, pane string) bool { return s.codexTitleOff(pane, thread) })
	return on
}

type codexHeard struct {
	id     json.RawMessage // of a request, to answer it by
	method string          // "": the connection went, or a message it can't read
	params json.RawMessage
}

// followCodexAsks is one connection's worth of watchCodexAsks. It returns when
// the connection goes, no pane runs a Codex thread, or ctx ends.
func (s *Server) followCodexAsks(ctx context.Context, sock string, tick <-chan time.Time) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	late := time.AfterFunc(codexAsksCall, cancel)
	conn, err := dialCodex(ctx, sock)
	if late.Stop(); err != nil {
		return
	}
	defer conn.close()
	f := s.newCodexFollow(conn, cancel, codexAsksHeard)
	f.unsubscribe = func(thread string) {
		defer time.AfterFunc(codexAsksCall, cancel).Stop()
		conn.notify("thread/unsubscribe", map[string]any{"threadId": thread})
	}
	defer f.leave(func(string) bool { return true })
	said := s.threads.news()
	for f.join() {
		for again := false; !again; {
			select {
			case <-ctx.Done():
				return
			case <-tick:
				again = true
			case <-said:
				again = true
			case m := <-f.heard:
				if !f.take(m) {
					return
				}
			}
		}
	}
}

func (s *Server) newCodexFollow(conn *codexRPC, cancel context.CancelFunc, capacity int) *codexFollow {
	heard := make(chan codexHeard, capacity)
	conn.hear(func(id json.RawMessage, method string, params json.RawMessage) {
		select {
		case heard <- codexHeard{id, method, params}:
		default: // some would be missed: over, and the next connection is told all of them
			cancel()
		}
	})
	return &codexFollow{heard: heard, s: s, conn: conn, over: cancel, joined: map[string]string{}, open: map[string]*agentAsk{}, asked: map[string]*codexAsk{}, edits: map[string]string{}, writing: map[string]int{}}
}

type codexFollow struct {
	heard  <-chan codexHeard
	native *nativeCodexRun

	s           *Server
	conn        *codexRPC
	over        context.CancelFunc // ends the connection
	unsubscribe func(thread string)
	joined      map[string]string    // thread → its pane
	open        map[string]*agentAsk // codexAskKey → the request
	asked       map[string]*codexAsk // codexAskKey → the questions a turn waits on
	edits       map[string]string    // codexAskKey of an item → the change it makes
	writing     map[string]int       // codexAskKey of a message heard from its start → its pieces so far
}

func codexAskKey(thread, id string) string { return thread + "\x00" + id }

// join joins the threads panes run now and leaves those they no longer do;
// false when there are none, or the daemon can't be asked.
func (f *codexFollow) join() bool {
	want := f.s.codexPaneThreads()
	if len(want) == 0 {
		return false
	}
	f.leave(func(thread string) bool { return want[thread] != f.joined[thread] })
	if !slices.ContainsFunc(slices.Collect(maps.Keys(want)), func(t string) bool { return f.joined[t] == "" }) {
		return true
	}
	late := time.AfterFunc(codexAsksCall, f.over)
	defer late.Stop()
	loaded, err := f.conn.loaded()
	if err != nil {
		return false
	}
	for thread, pane := range want {
		if f.joined[thread] == "" && loaded[thread] { // resuming one it doesn't run would start it there
			late.Reset(codexAsksCall)
			f.joined[thread] = pane // first: its open requests come before the reply
			if f.conn.call("thread/resume", map[string]any{"threadId": thread, "excludeTurns": true}, nil) != nil {
				delete(f.joined, thread)
				continue
			}
			f.reconcileSent(thread)
		}
	}
	return true
}

// An item taken while disconnected has no item/started to hear on rejoin, nor
// has the turn it went into an end, once over.
func (f *codexFollow) reconcileSent(thread string) {
	if sent := f.s.threads.waiting(thread); len(sent) > 0 {
		if left, running, err := f.conn.untaken(thread, sent); err == nil {
			f.s.threads.settled(thread, slices.DeleteFunc(sent, func(m codexSent) bool {
				return slices.Contains(left, m) && (running || m.turn == "")
			})...)
		}
	}
}

// leave leaves the joined threads which picks, with their requests.
func (f *codexFollow) leave(which func(thread string) bool) {
	for thread := range f.joined {
		if !which(thread) {
			continue
		}
		for key, a := range f.open {
			if strings.HasPrefix(key, codexAskKey(thread, "")) {
				delete(f.open, key)
				f.s.dropAsk(a)
			}
		}
		for key, q := range f.asked {
			if strings.HasPrefix(key, codexAskKey(thread, "")) {
				delete(f.asked, key)
				f.s.dropCodexAsk(q)
			}
		}
		maps.DeleteFunc(f.edits, func(key, _ string) bool { return strings.HasPrefix(key, codexAskKey(thread, "")) })
		maps.DeleteFunc(f.writing, func(key string, _ int) bool { return strings.HasPrefix(key, codexAskKey(thread, "")) })
		delete(f.joined, thread)
		if f.unsubscribe != nil {
			f.unsubscribe(thread)
		}
	}
}

// take takes in a message; false when the connection can't be followed on.
func (f *codexFollow) take(m codexHeard) bool {
	if m.method == "" {
		return false
	}
	var p struct {
		nativeCodexEvent
		Request json.RawMessage `json:"requestId"`
		codexAskParams
		Questions []codexAskedQuestion `json:"questions"`
		Delta     string               `json:"delta"`
		Item      struct {
			ID       string `json:"id"`
			Type     string `json:"type"`
			ClientID string `json:"clientId"` // of a message of mine: sending's
			Changes  []struct {
				Path string `json:"path"`
				Diff string `json:"diff"`
				Kind struct {
					To string `json:"move_path"`
				} `json:"kind"`
			} `json:"changes"`
		} `json:"item"`
	}
	if json.Unmarshal(m.params, &p) != nil {
		return !strings.HasSuffix(m.method, "/requestApproval") && m.method != codexAskMethod
	}
	pane := f.joined[p.Thread]
	if pane == "" {
		return true
	}
	here := func() bool {
		if f.native != nil {
			return f.s.native.current(p.Thread) == f.native
		}
		return f.s.codexPaneThreads()[p.Thread] == pane
	}
	if f.native != nil && here() {
		f.native.event(f.s, m.method, p.nativeCodexEvent)
	}
	switch m.method {
	case "item/started":
		if f.native != nil {
			f.native.thinks.Store(p.Item.Type == "reasoning")
		}
		switch p.Item.Type {
		case "userMessage":
			// A steer is a new user line even when Codex keeps its turn id.
			if r := f.native; r != nil && r.turnID == p.TurnID && r.plan.Swap(nil) != nil {
				f.s.wakeState()
			}
			f.s.threads.settled(p.Thread, codexSent{id: p.Item.ClientID})
		case "agentMessage":
			f.writing[codexAskKey(p.Thread, p.Item.ID)] = 0
		case "fileChange":
			var text []string
			for _, ch := range p.Item.Changes {
				path := ch.Path
				if ch.Kind.To != "" {
					path += " → " + ch.Kind.To
				}
				text = append(text, path+"\n"+strings.TrimRight(ch.Diff, "\n"))
			}
			f.edits[codexAskKey(p.Thread, p.Item.ID)] = strings.Join(text, "\n\n")
		}
	case "item/agentMessage/delta":
		key := codexAskKey(p.Thread, p.ItemID)
		if n, ok := f.writing[key]; ok {
			f.writing[key]++ // one not shown leaves a gap, never a join
			if here() {
				f.s.writings.wrote(pane, p.Thread, p.ItemID, n, p.Delta, false, time.Now())
			}
		}
	case "item/completed":
		key := codexAskKey(p.Thread, p.Item.ID)
		delete(f.edits, key)
		if n := f.writing[key]; n > 0 {
			f.s.writings.wrote(pane, p.Thread, p.Item.ID, n, "", true, time.Now())
		}
		delete(f.writing, key)
		if f.native != nil && p.Item.Type == "reasoning" {
			f.native.thinks.Store(false)
		}
	case "turn/completed":
		f.s.threads.ended(p.Thread, p.Turn.ID)
		if p.Turn.Status != "completed" { // stopped: its log has none of what it was writing
			f.s.writings.over(pane, p.Thread)
		}
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/permissions/requestApproval", codexMCPRequest:
		key := codexAskKey(p.Thread, string(m.id))
		if f.open[key] != nil {
			return true
		}
		if !here() { // the pane moved on: join tells again whatever is still open there
			f.leave(func(thread string) bool { return thread == p.Thread })
			return true
		}
		edit, isEdit := "", m.method == "item/fileChange/requestApproval"
		if isEdit {
			edit = f.edits[codexAskKey(p.Thread, p.ItemID)]
		}
		permissions := m.method == "item/permissions/requestApproval"
		a := p.ask(isEdit, edit)
		switch {
		case m.method == codexMCPRequest:
			if f.native == nil {
				return true
			}
			a.elicitation(m.params)
		case permissions:
			if f.native == nil {
				return true // a pane's own dialog handles these
			}
			a.call = askCall{Kind: askTool, What: "Codex", Ask: "允许本轮使用这些权限？", Reason: p.Reason, Detail: string(p.Permissions), Note: a.call.Note}
			a.choices = []agentChoice{{Choice{Label: "仅允许本轮", Act: askAllow}, p.Permissions}, {Choice{Label: "拒绝", Act: askRefuse}, struct{}{}}}
			a.refuse = func() any { return struct{}{} }
		case isEdit && edit == "" || !isEdit && p.Command == "" && p.Network == nil:
			// After a reconnect an edit can lack the original item/started.
			// A pane can show the diff itself. Never offer blind approval.
			if f.native == nil {
				return true
			}
			a.call.Detail = "Codex 未返回完整的操作内容。请拒绝后让它重新发起。"
			a.choices = []agentChoice{{Choice{Label: "拒绝", Act: askRefuse}, "cancel"}}
		}
		a.pane = pane
		a.answer = func(ctx context.Context, reply any) error {
			if !here() {
				return errAskLeft
			}
			ctx, cancel := context.WithTimeout(ctx, codexAsksCall)
			defer cancel()
			if m.method == codexMCPRequest {
				return f.conn.reply(ctx, m.id, reply)
			}
			if permissions {
				return f.conn.reply(ctx, m.id, map[string]any{"permissions": reply, "scope": "turn"})
			}
			return f.conn.reply(ctx, m.id, map[string]any{"decision": reply})
		}
		f.open[key] = a
		f.s.desk.put(a)
	case codexAskMethod:
		key := codexAskKey(p.Thread, string(m.id))
		if f.asked[key] != nil || f.native == nil && !f.s.herdr.Born(pane) { // a worker's or the router's is answered off its screen
			return true
		}
		if !here() {
			f.leave(func(thread string) bool { return thread == p.Thread })
			return true
		}
		q := newCodexAsk(pane, p.ItemID, p.Questions)
		q.answer = func(ctx context.Context, answers []string) error {
			if !here() {
				return errAskLeft
			}
			ctx, cancel := context.WithTimeout(ctx, codexAsksCall)
			defer cancel()
			return f.conn.reply(ctx, m.id, q.reply(answers))
		}
		f.asked[key] = q
		f.s.putCodexAsk(q)
	case "serverRequest/resolved":
		key := codexAskKey(p.Thread, string(p.Request))
		if q := f.asked[key]; q != nil {
			delete(f.asked, key)
			f.s.dropCodexAsk(q)
		}
		if a := f.open[key]; a != nil {
			delete(f.open, key)
			f.s.dropAsk(a)
		}
	default:
		// Answer only requests for this subscription. A shared daemon
		// can notify us about threads belonging to a different client.
		if f.native != nil && here() && len(m.id) > 0 && string(m.id) != "null" {
			return f.conn.unsupportedRequest(m.id, m.method) == nil
		}
	}
	return true
}

const codexMCPRequest = "mcpServer/elicitation/request"

// MCP approvals are empty forms or a single boolean. A challenge, a URL,
// or a form needing other input cannot be confirmed on a two-button card.
func (a *agentAsk) elicitation(raw json.RawMessage) {
	var p struct {
		Server  string `json:"serverName"`
		Mode    string `json:"mode"`
		Message string `json:"message"`
		Meta    struct {
			Tool   string          `json:"tool_name"`
			Params json.RawMessage `json:"tool_params"`
		} `json:"_meta"`
		Schema struct {
			Type       string                                               `json:"type"`
			Properties map[string]struct{ Type, Title, Description string } `json:"properties"`
			Required   []string                                             `json:"required"`
		} `json:"requestedSchema"`
	}
	err := json.Unmarshal(raw, &p)
	a.call = askCall{Kind: askTool, What: "MCP · " + p.Server, Ask: "允许这次 MCP 请求？", Detail: p.Message}
	if p.Meta.Tool != "" {
		a.call.What += " · " + p.Meta.Tool
	}
	if len(p.Meta.Params) > 0 {
		a.call.Detail += "\n" + string(p.Meta.Params)
	}
	a.refuse = func() any { return map[string]any{"action": "cancel"} }
	a.choices = []agentChoice{{Choice{Label: "拒绝", Act: askRefuse}, map[string]any{"action": "decline"}}}
	a.call.Note = "此请求需要额外输入或验证，当前只能拒绝。"
	if err != nil || p.Message == "" || p.Server == "" || p.Mode != "form" || p.Schema.Type != "object" || p.Schema.Properties == nil {
		return
	}
	content := map[string]bool{}
	for name, field := range p.Schema.Properties {
		if field.Type != "boolean" || len(p.Schema.Properties) != 1 {
			return
		}
		a.call.Detail += "\n" + name + " = true · " + cmp.Or(field.Title, field.Description, name)
		content[name] = true
	}
	for _, required := range p.Schema.Required {
		if !content[required] {
			return
		}
	}
	a.call.Note = ""
	a.choices = slices.Insert(a.choices, 0, agentChoice{Choice{Label: "仅允许这一次", Act: askAllow}, map[string]any{"action": "accept", "content": content}})
}

// codexAskParams is what the daemon says of a request for leave.
type codexAskParams struct {
	Permissions json.RawMessage   `json:"permissions"`
	ItemID      string            `json:"itemId"`
	Reason      string            `json:"reason"`
	Command     string            `json:"command"`
	Environment string            `json:"environmentId"`
	GrantRoot   string            `json:"grantRoot"`
	Decisions   []json.RawMessage `json:"availableDecisions"`
	Network     *struct {
		Host     string `json:"host"`
		Protocol string `json:"protocol"`
	} `json:"networkApprovalContext"`
}

// ask is p as the desk holds it, with the answers Codex says it takes. One
// there are no words for gets no button.
func (p codexAskParams) ask(isEdit bool, edit string) *agentAsk {
	c := askCall{Kind: askCommand, Ask: "Would you like to run the following command?", Reason: p.Reason, Detail: codexScript(p.Command)}
	if isEdit {
		c.Kind, c.Ask, c.Detail = askEdit, "Would you like to make the following edits?", edit
	}
	var notes []string
	if p.Environment != "" && p.Environment != "local" {
		notes = append(notes, "Environment: "+p.Environment)
	}
	if p.Network != nil {
		notes = append(notes, "Network: "+strings.TrimPrefix(p.Network.Protocol+"://"+p.Network.Host, "://"))
	}
	if p.GrantRoot != "" {
		notes = append(notes, "Grant: "+p.GrantRoot)
	}
	c.Note = strings.Join(notes, "\n")
	a := &agentAsk{id: askIDBase + "x" + strconv.FormatUint(askIDs.Add(1), 36), call: c, refuse: func() any { return "cancel" }}
	decisions := p.Decisions
	if len(decisions) == 0 {
		decisions = []json.RawMessage{[]byte(`"accept"`), []byte(`"cancel"`)}
		if isEdit {
			decisions = slices.Insert(decisions, 1, []byte(`"acceptForSession"`))
		}
	}
	for _, d := range decisions {
		c, ok := codexDecision(d, isEdit)
		if c.Act == askRefuse && slices.ContainsFunc(a.choices, func(o agentChoice) bool { return o.Act == askRefuse }) {
			continue // "decline" beside "cancel": one button, Esc is the other
		}
		if ok {
			a.choices = append(a.choices, agentChoice{c, d})
		}
	}
	return a
}

// codexDecision is decision d as a choice; ok is false for one of a kind there
// are no words for.
func codexDecision(d json.RawMessage, isEdit bool) (c Choice, ok bool) {
	var word string
	if json.Unmarshal(d, &word) == nil {
		switch {
		case word == "accept":
			return Choice{Label: "Yes, proceed", Act: askAllow}, true
		case word == "acceptForSession" && isEdit:
			return Choice{Label: "Yes, and don't ask again for these files", Act: askAlways, For: forFiles}, true
		case word == "acceptForSession":
			return Choice{Label: "Yes, and don't ask again for this command in this session", Act: askAlways, For: forCommand}, true
		case word == "decline", word == "cancel":
			return Choice{Label: "No", Act: askRefuse}, true
		}
		return c, false
	}
	var rule struct {
		Accept *struct {
			Prefix []string `json:"execpolicy_amendment"`
		} `json:"acceptWithExecpolicyAmendment"`
	}
	if json.Unmarshal(d, &rule) != nil || rule.Accept == nil || len(rule.Accept.Prefix) == 0 {
		return c, false
	}
	prefix := rule.Accept.Prefix[len(rule.Accept.Prefix)-1]
	if w := rule.Accept.Prefix; len(w) != 3 || w[1] != "-lc" && w[1] != "-c" { // else a whole script, as codexScript has it
		quoted := make([]string, len(w))
		for i := range w {
			quoted[i] = shellQuote(w[i])
		}
		prefix = strings.Join(quoted, " ")
	}
	if strings.ContainsAny(prefix, "\r\n") { // too much for a button: Codex's own dialog leaves it out too
		return c, false
	}
	return Choice{Label: "Yes, and don't ask again for commands that start with " + prefix, Act: askAlways, For: forPrefix, What: prefix}, true
}

// codexScript is the script of a command Codex runs in a shell
// ("/bin/zsh -lc '…'"), as its dialog shows it; else the command.
func codexScript(cmd string) string {
	if t := splitShellTokens(cmd); len(t) == 3 && (t[1] == "-lc" || t[1] == "-c") {
		return t[2]
	}
	return cmd
}
