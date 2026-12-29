package calico

import (
	"cmp"
	"context"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"time"
)

// An agentAsk is a request for leave (a command to run, files to edit) its
// agent put to Calico itself, over a line that takes the answer to it and to
// nothing else: Claude Code's by its PermissionRequest hook (claude_asks.go),
// Codex's by its shared daemon (codex_asks.go). It is open as long as its
// agent holds that line: whoever answers it, here, in its terminal or in
// another app, the agent lets go of it, and an answer that comes later finds
// no one. So nothing about it is read off the screen, and no key is pressed.
//
// Another agent takes one more file like those two, listed in askAdapters, and
// whatever its launch needs to reach it (Claude's: claudeHubHooks, in its
// settings). It puts its requests on the desk (put) and takes them off as
// they end (dropAsk). The ledger, the to-do
// queue, the answers and the pages know a request by its askCall and its
// choices' Act only, never by whose it is.
//
// What is on the desk is the human's to answer, or the router's by name: Calico
// allows none of it by itself. A Claude it starts with no permissions to ask
// for never comes here (claudeSettingsArgs), and its rare dialog is answered
// off its screen, as before (answerTrustGuarded).
//
// The desk holds the open ones by pane, oldest first. dialogOf shows a pane's
// first ahead of its screen; a session with no such line (started before this
// or outside Calico, on a node, an agent with no hook) is told by its screen.
type agentAsk struct {
	id      string // among this process's
	pane    string // local
	call    askCall
	choices []agentChoice
	refuse  func() any       // what Esc answers
	words   func(string) any // what the human's own words answer: a refusal that carries them; nil, it takes none
	answer  func(ctx context.Context, reply any) error
}

// agentChoice is one answer an agentAsk takes: what it does (Act), its label
// as the agent's own dialog words it, and what goes back.
type agentChoice struct {
	Choice
	reply any
}

// askAdapters start taking each agent's requests, till ctx ends.
var askAdapters = []func(s *Server, ctx context.Context) error{(*Server).serveClaudeAsks, (*Server).serveCodexAsks}

func (s *Server) serveAsks(ctx context.Context) {
	s.desk.changed = func() {
		s.samples.dirty()
		s.sup.markChanged()
	}
	for _, serve := range askAdapters {
		if err := serve(s, ctx); err != nil {
			log.Printf("approvals: %v; that agent's dialogs are read off the screen", err)
		}
	}
}

// errAskLeft: its agent let go of the request before the answer reached it.
var errAskLeft = errors.New("request left")

type askDesk struct {
	mu      sync.Mutex
	open    map[string][]*agentAsk
	redraws map[string]int // panes whose terminal may still show a request that ended
	changed func()         // told outside mu
}

// askRedraw is how long a terminal gets to take a request that ended off its screen.
const askRedraw = 500 * time.Millisecond

func (d *askDesk) put(a *agentAsk) {
	d.mu.Lock()
	if d.open == nil {
		d.open = map[string][]*agentAsk{}
	}
	d.open[a.pane] = append(d.open[a.pane], a)
	d.mu.Unlock()
	d.tell()
}

// dropAsk takes a, which ended, off the desk; one no longer on it is let be.
// Its terminal may show its dialog a moment longer: till that is redrawn the
// pane's screen tells no dialog (dialogOf), and what was read of it is read anew.
func (s *Server) dropAsk(a *agentAsk) {
	d := &s.desk
	d.mu.Lock()
	had := d.open[a.pane]
	left := slices.DeleteFunc(slices.Clone(had), func(o *agentAsk) bool { return o == a })
	if len(left) == len(had) {
		d.mu.Unlock()
		return
	}
	if d.open[a.pane] = left; len(left) == 0 {
		delete(d.open, a.pane)
	}
	d.mu.Unlock()
	d.redraw(s, a.pane)
}

// redraw gives pane's terminal a moment to take what ended off its screen.
func (d *askDesk) redraw(s *Server, pane string) {
	if strings.HasPrefix(pane, "local-") {
		d.tell()
		return
	}
	d.mu.Lock()
	if d.redraws == nil {
		d.redraws = map[string]int{}
	}
	d.redraws[pane]++
	d.mu.Unlock()
	d.tell()
	time.AfterFunc(askRedraw, func() {
		s.herdr.forgetProbe(pane)
		d.mu.Lock()
		if d.redraws[pane]--; d.redraws[pane] == 0 {
			delete(d.redraws, pane)
		}
		d.mu.Unlock()
		d.tell()
	})
}

// redrawing: pane's terminal may still show a request that ended.
func (d *askDesk) redrawing(pane string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.redraws[pane] > 0
}

func (d *askDesk) tell() {
	if d.changed != nil {
		d.changed()
	}
}

// first is the request pane (local) has waited on longest, nil for none.
func (d *askDesk) first(pane string) *agentAsk {
	d.mu.Lock()
	defer d.mu.Unlock()
	if l := d.open[pane]; len(l) > 0 {
		return l[0]
	}
	return nil
}

// agentAskOf is desk.first for a pane of any machine: a node's are its own.
func (s *Server) agentAskOf(pane string) *agentAsk {
	if local, machine := split(pane); machine == "" {
		return s.desk.first(local)
	}
	return nil
}

// agentDialog is a, open on pane, as the dialog pages show, with its showing.
func (s *Server) agentDialog(pane string, a *agentAsk) *Approval {
	its := s.showAsks(pane, askAgent, []askSeen{{native: a.id, version: 1}}, true, func(*askRec) string { return askElsewhere })
	call := a.call
	d := &Approval{ID: a.id, Title: call.Ask, Question: cmp.Or(call.Reason, call.Ask), Call: &call, Freeform: a.words != nil, Interaction: &its[0]}
	for _, c := range a.choices {
		d.Choices = append(d.Choices, c.Choice)
	}
	return d
}

// answerAgent answers a, the request pane's agent holds open to Calico, down
// its own line, only for an answer that names it (want). It names the request, so there is no screen to check it
// against and no run to tell it from: with the request gone, so is the line.
func (s *Server) answerAgent(ctx context.Context, pane, want string, a *Approval, pick askPick, current func() bool) (Choice, error) {
	it, open := *a.Interaction, s.agentAskOf(pane)
	if want == "" {
		return Choice{}, askRefused(askChanged)
	}
	if open == nil || open.id != it.Native {
		return Choice{}, askRefused(askElsewhere)
	}
	c, at := Choice{Label: cmp.Or(pick.text, pick.key)}, -1
	switch {
	case pick.choice != nil:
		at = *pick.choice
	case pick.named != "":
		named, ok := pickChoice(*a, pick.named)
		if !ok {
			return Choice{}, noChoice(*a, pick.named)
		}
		at = slices.IndexFunc(open.choices, func(o agentChoice) bool { return o.Label == named.Label })
	}
	reply, ok := open.reply(pick)
	if at >= 0 && at < len(open.choices) {
		c, reply, ok = a.Choices[at], open.choices[at].reply, true
	}
	if !ok {
		return Choice{}, &askError{status: 400, msg: "no such choice"}
	}
	if current != nil && !current() {
		return Choice{}, &askError{status: 409, msg: "worker state changed before answer"}
	}
	if why := s.asks.claim(want, it, time.Now()); why != "" {
		return Choice{}, askRefused(why)
	}
	if open.answer(ctx, reply) != nil {
		s.asks.settle(it.ID, "", askAgain, time.Now()) // no one took it
		s.dropAsk(open)
		return Choice{}, askRefused(askElsewhere)
	}
	s.asks.settle(it.ID, c.Label, askAnswered, time.Now())
	s.dropAsk(open)
	return c, nil
}

// reply is what an answer that picks none of a's choices sends: Esc, or words.
func (a *agentAsk) reply(pick askPick) (reply any, ok bool) {
	switch {
	case pick.key == "esc":
		return a.refuse(), true
	case pick.text != "" && a.words != nil:
		return a.words(pick.text), true
	}
	return nil, false
}
