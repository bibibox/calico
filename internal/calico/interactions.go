package calico

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// An interaction is one request an agent puts to the human, and one source
// tells it: a question a local Codex asks while it works on, by its rollout
// (native, codex_questions.go); a request for leave its agent puts to Calico
// itself (agent, agent_asks.go); a dialog a bridge raises, by the request it
// writes to its pane meta (bridge, bridge_common.go); else a menu its
// terminal shows (screen, parseApproval). A source says what it knows, no
// more: a rollout proves a question open while no menu shows; a bridge which
// request it holds and how the last one ended; an agent's line to Calico that
// its request is open, as long as it holds; a screen only that a menu is up or
// isn't. A pane's dialog is its agent's own request while one is open, its live
// bridge's word when that tells its requests, else its screen's, never two of
// them at once (dialogOf).
//
// Each showing of a request has an ID, the sid and binding of the run it is
// on, the source's own request id (a Codex call, a bridge's request, a
// menu's content, Approval.key) and a version: a bridge's own
// count of its requests; a menu's showings, a new one each time it is back
// after it was seen gone or answered (askLedger.show). The to-do queue, a
// pane's live card and composer, the Worker drawer and the reminders read the
// same showing. An answer names it and runs only while it is the one up, and
// once (claim): a second click or tab, an answer given in the terminal, or a
// menu alike that came after never takes another's. The ledger is this
// process's: a restart forgets it, as it does a hold.

// Sources.
const (
	askNative = "native"
	askAgent  = "agent"
	askBridge = "bridge"
	askScreen = "screen"
)

// What came of a showing, and so why an answer to it does nothing.
const (
	askOpen      = ""          // up, waiting on the human
	askSending   = "sending"   // an answer from here is on its way, till its source shows it gone or its hold passes
	askAnswered  = "answered"  // answered from Calico
	askElsewhere = "elsewhere" // its source tells it was answered outside Calico: in its terminal
	askExpired   = "expired"   // its source tells it went unanswered: its turn ended, its bridge dropped it, its pane went
	askGone      = "gone"      // no longer up, and its source can't tell why (a menu off the screen)
	askChanged   = "changed"   // another showing is up now: a newer one alike, or another request
	askHistory   = "history"   // none this Hub holds: a history card's, one from before a restart; read only

	askAgain = "again" // settle: nothing went, it is up again
)

// Interaction is a showing as pages get it, on the dialog (Approval) or the
// question (codexQuestion) it is of.
type Interaction struct {
	ID      string `json:"id"`
	Source  string `json:"source"`
	Native  string `json:"native"` // the source's request id
	Version int64  `json:"version"`
	SID     string `json:"sid,omitempty"`
	Binding string `json:"binding,omitempty"`
	State   string `json:"state,omitempty"` // askSending while an answer from here is on its way; "" up
	pid     int    // a bridge's: the process that raised it, which counts its requests from 1
}

// How long an answer from here holds its showing when its source shows
// nothing of it: a question or a bridge's request opens again; a menu still
// up after askScreenHold is taken for a new one alike (the keys took the old
// one and it came back, or never took it: either way the human sees it up).
// A closed showing is kept askKeep, to tell an answer to it what came of it.
var (
	askScreenHold = 10 * time.Second
	askKeep       = 30 * time.Minute
)

func askHold(source string) time.Duration {
	if source == askScreen {
		return askScreenHold
	}
	return codexReplyHold
}

// askIDBase marks this process's showings: another's (a node's live card, a
// page from before a restart) is never taken for one of them.
var (
	askIDBase = "q" + transitionIDBase
	askIDs    atomic.Uint64
)

type askLedger struct {
	mu     sync.Mutex
	cur    map[string]map[askKey]*askRec // pane → each request's latest showing there
	by     map[string]*askRec            // showings by ID, kept askKeep once closed
	pruned time.Time
}

type askKey struct {
	source, native string
	pid            int
}

type askRec struct {
	Interaction
	pane   string
	key    askKey
	after  time.Time // an answer that names no showing may be for the last one alike till then
	until  time.Time // sending: its hold
	answer string    // what Calico answered it with, as its source records one
	closed time.Time
}

// askSeen is a request a source shows: its own id, and its version when the
// source counts them (a bridge, a Codex call by its questions answered), 0
// when the ledger does (a menu); pid, a bridge's process.
type askSeen struct {
	native  string
	version int64
	pid     int
}

// show takes what pane's source shows now, on the run sid and binding name:
// each request's showing, the one before while it holds, a new one for a
// request new or back, or on another run (a binding gone counts: its run
// went). whole: that is all the source shows, so a showing it leaves out has
// closed, as ended tells (nil: askGone); one an answer from here was on its
// way to closes answered, unless ended tells otherwise.
func (l *askLedger) show(pane, sid, binding, source string, seen []askSeen, whole bool, ended func(*askRec) string, now time.Time) []Interaction {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pruneLocked(now)
	why := func(r *askRec) string {
		if ended == nil {
			return askGone
		}
		return ended(r)
	}
	out := make([]Interaction, len(seen))
	for i, s := range seen {
		k := askKey{source, s.native, s.pid}
		r, held := l.cur[pane][k], l.heldLocked(pane, k)
		if r != nil && r.State == askSending && now.After(r.until) { // its answer never showed
			if source == askScreen {
				l.closeLocked(r, askAnswered, now)
			} else {
				r.State = askOpen
			}
		}
		switch {
		case r == nil:
			r = l.openLocked(pane, k, max(s.version, 1))
			r.after = held
		case r.closed.IsZero() && (s.version == 0 || s.version == r.Version) && (r.Binding == "" || r.Binding == binding):
		default: // back, a newer request alike, or on another run
			if r.closed.IsZero() {
				if r.Binding != "" && r.Binding != binding {
					l.closeLocked(r, askExpired, now)
				} else {
					l.closeLocked(r, why(r), now)
				}
			}
			v := s.version
			if v == 0 {
				v = r.Version + 1
			}
			r = l.openLocked(pane, k, v)
			r.after = held
		}
		r.SID, r.Binding = cmp.Or(sid, r.SID), cmp.Or(binding, r.Binding)
		out[i] = r.Interaction
	}
	if whole {
		for k, r := range l.cur[pane] {
			if r.closed.IsZero() && k.source == source && !slices.ContainsFunc(seen, func(s askSeen) bool { return s.native == k.native && s.pid == k.pid }) {
				l.closeLocked(r, why(r), now)
			}
		}
	}
	return out
}

// heldLocked is till when an answer from here holds the menu pane shows that
// ends as k's does (its Approval.ID), or held the one it took the place of,
// neither seen gone: one that names no showing, only that end, may be its
// second click.
func (l *askLedger) heldLocked(pane string, k askKey) (held time.Time) {
	end, _, _ := strings.Cut(k.native, "/")
	for o, r := range l.cur[pane] {
		if as, _, _ := strings.Cut(o.native, "/"); o.source != askScreen || k.source != askScreen || as != end || !r.closed.IsZero() {
			continue
		}
		for _, t := range []time.Time{r.until, r.after} {
			if t.After(held) {
				held = t
			}
		}
	}
	return held
}

func (l *askLedger) openLocked(pane string, k askKey, version int64) *askRec {
	if l.cur == nil {
		l.cur, l.by = map[string]map[askKey]*askRec{}, map[string]*askRec{}
	}
	if l.cur[pane] == nil {
		l.cur[pane] = map[askKey]*askRec{}
	}
	r := &askRec{Interaction: Interaction{ID: askIDBase + strconv.FormatUint(askIDs.Add(1), 36), Source: k.source, Native: k.native, Version: version, pid: k.pid}, pane: pane, key: k}
	l.cur[pane][k], l.by[r.ID] = r, r
	return r
}

// closeLocked closes r as why; one an answer from here was on its way to was
// answered from here unless its source tells it went otherwise.
func (l *askLedger) closeLocked(r *askRec, why string, now time.Time) {
	if r.State == askSending && (r.Source == askAgent || why != askElsewhere && why != askExpired) { // its line took the answer: that is why it went
		why = askAnswered
	}
	r.State, r.closed = why, now
}

// pruneLocked drops, at most once a minute, the showings closed askKeep ago.
func (l *askLedger) pruneLocked(now time.Time) {
	if now.Sub(l.pruned) < time.Minute {
		return
	}
	l.pruned = now
	for id, r := range l.by {
		if !r.closed.IsZero() && now.Sub(r.closed) > askKeep {
			delete(l.by, id)
			if m := l.cur[r.pane]; m[r.key] == r {
				if delete(m, r.key); len(m) == 0 {
					delete(l.cur, r.pane)
				}
			}
		}
	}
}

// leave closes pane's showings from source, as why: it shows none of them,
// as a full read of something else tells (a pane at work shows no menu, a
// pane's dialogs another source tells now).
func (l *askLedger) leave(pane, source, why string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, r := range l.cur[pane] {
		if k.source == source && r.closed.IsZero() {
			l.closeLocked(r, why, now)
		}
	}
}

// forget closes, expired, the showings of the panes a whole list no longer
// has (alive and listed, as prunePaneMeta takes them).
func (l *askLedger) forget(alive map[string]bool, listed func(machine string) bool, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for pane, m := range l.cur {
		if _, machine := split(pane); alive[pane] || !listed(machine) {
			continue
		}
		for _, r := range m {
			if r.closed.IsZero() {
				l.closeLocked(r, askExpired, now)
			}
		}
	}
}

// peek is the showing pane's request native last had, if still up: for a
// pane shown from a kept sample, read nowhere anew.
func (l *askLedger) peek(pane, source, native string) *Interaction {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r := l.cur[pane][askKey{source: source, native: native}]; r != nil && r.closed.IsZero() {
		it := r.Interaction
		return &it
	}
	return nil
}

// last is the ID of the latest showing pane's request native had, "" for none.
func (l *askLedger) last(pane, source, native string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r := l.cur[pane][askKey{source: source, native: native}]; r != nil {
		return r.ID
	}
	return ""
}

// claim takes up, the showing up now, for an answer from here to want, the
// one the page saw ("" for one that named none, an older page or node's: up
// by the content the caller checked), held its source's hold: "" when it may
// go, else why not. A showing this Hub doesn't hold, a node's or one from
// before a restart, never takes one of its own, however alike.
func (l *askLedger) claim(want string, up Interaction, now time.Time) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if want != "" && want != up.ID {
		return l.stateLocked(want)
	}
	r := l.by[up.ID]
	switch {
	case r == nil:
		return askChanged
	case r.State == askSending && now.Before(r.until), want == "" && now.Before(r.after):
		return askSending
	case !r.closed.IsZero():
		return r.State
	}
	r.State, r.until = askSending, now.Add(askHold(r.Source))
	return ""
}

// stateLocked is what came of showing id, which is not up: what it closed
// as, askChanged while it is held up but another is shown, askHistory for one
// this Hub doesn't hold (no longer, or never: another's); "" for none named.
func (l *askLedger) stateLocked(id string) string {
	switch r := l.by[id]; {
	case id == "":
		return ""
	case r == nil:
		return askHistory
	case !r.closed.IsZero():
		return r.State
	}
	return askChanged
}

// gone is why an answer to want finds nothing up: what came of want, else askGone.
func (l *askLedger) gone(want string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return cmp.Or(l.stateLocked(want), askGone)
}

// settle ends the answer from here on its way to showing id: answer, what
// it sent, kept for its source's record; why "" leaves it held, askAgain
// opens it again (nothing went), else closes it so.
func (l *askLedger) settle(id, answer, why string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r := l.by[id]
	if r == nil || r.State != askSending {
		return
	}
	r.answer = cmp.Or(answer, r.answer)
	switch why {
	case "":
	case askAgain:
		r.State = askOpen
	default:
		l.closeLocked(r, why, now)
	}
}

// showAsks is askLedger.show on the run pane has now.
func (s *Server) showAsks(pane, source string, seen []askSeen, whole bool, ended func(*askRec) string) []Interaction {
	var sid, binding string
	if p := s.personalByID(pane); p != nil {
		sid, binding = p.SID, p.Binding
	} else if e, _ := s.boundAs(commandTarget{PaneID: pane}); e != nil { // a copy: retarget writes its sid in place
		sid, binding = e.sid, e.binding
	}
	return s.asks.show(pane, sid, binding, source, seen, whole, ended, time.Now())
}

// ---------------------------------------------------------------- dialogs

// dialogOf is the dialog pane shows the human now, if any, as the one source
// that tells its dialogs there says: its agent, by the request it holds open to
// Calico (agentAskOf); its bridge, when that tells its requests (bridgeOf);
// else its screen, which screen reads (the dialog screenAsk finds,
// nil for none; read false when it couldn't). told: that source answered, so
// nil means none is up; else nothing is known of it, as of a bridge that
// tells its requests but can't be read live now: never its screen instead.
// The source not telling closes its showings.
func (s *Server) dialogOf(pane, kind string, screen func() (*Approval, bool)) (a *Approval, told bool) {
	if s.node { // its Hub holds the showings, read by the screen: a node tells only the menu, by its fingerprint
		return screen()
	}
	if a := s.agentAskOf(pane); a != nil { // the menu its terminal may show is the same request
		s.asks.leave(pane, askScreen, askGone, time.Now())
		return s.agentDialog(pane, a), true
	}
	s.asks.leave(pane, askAgent, askElsewhere, time.Now()) // its agent let go of it, and not for an answer from here
	if strings.HasPrefix(pane, "local-") {
		return nil, true
	}
	switch m, tells, live := s.bridgeOf(pane, kind); {
	case live:
		s.asks.leave(pane, askScreen, askGone, time.Now())
		return s.bridgeDialog(pane, m), true
	case tells:
		return nil, false
	}
	s.asks.leave(pane, askBridge, askExpired, time.Now())
	if local, machine := split(pane); machine == "" && (s.desk.redrawing(local) || s.waits.listed(pane)) { // its terminal's menu is that question
		s.showAsks(pane, askScreen, nil, true, nil)
		return nil, true
	}
	if q, ok := s.typing.Load(pane); ok { // half typed, its screen reads as another question
		cp := *q.(*Approval)
		return &cp, true
	}
	shown, read := screen()
	if !read {
		return nil, false
	}
	if shown == nil {
		s.showAsks(pane, askScreen, nil, true, nil)
		return nil, true
	}
	its := s.showAsks(pane, askScreen, []askSeen{{native: shown.key()}}, true, nil)
	cp := *shown
	cp.Interaction = &its[0]
	if kind, session := s.paneSession(pane); s.sideChatOrigin(kind, session, "") != nil {
		cp.Choices = slices.DeleteFunc(slices.Clone(cp.Choices), func(c Choice) bool { return leavesAskingRe.MatchString(c.Label) })
	}
	return &cp, true
}

// lastDialog is a, the dialog pane's screen last showed, with the showing it
// had: for a pane shown from a kept sample, read nowhere anew.
func (s *Server) lastDialog(pane string, a *Approval) *Approval {
	if a == nil {
		return nil
	}
	cp := *a
	cp.Interaction = s.asks.peek(pane, askScreen, a.key())
	return &cp
}

// dialogNow is dialogOf on a read of pane's screen made right now; nothing
// known of it is an error.
func (s *Server) dialogNow(ctx context.Context, pane, kind string) (*Approval, error) {
	var err error
	a, told := s.dialogOf(pane, kind, func() (*Approval, bool) {
		var rr ReadResult
		if rr, err = s.herdr.Read(ctx, pane, "detection", "text", 0); err != nil {
			return nil, false
		}
		if a, ok := screenAsk(rr.Text); ok {
			return &a, true
		}
		return nil, true
	})
	if err == nil && !told {
		err = &askError{status: 409, msg: "暂时读不到这个会话的对话框，稍后再试"}
	}
	return a, err
}

// paneKind is pane's agent kind as the Hub last listed it, or started it.
func (s *Server) paneKind(pane string) string {
	if p := s.personalByID(pane); p != nil {
		return p.Kind
	}
	if k := s.samples.kindOf(pane); k != "" {
		return k
	}
	k, _, _ := s.knownAgentPane(pane)
	return k
}

// bridgeOf is the pane meta of pane's bridge, on this computer: tells, it
// tells its requests (bridgeAsksVersion), so it alone tells the pane's
// dialogs; live, its process runs and its meta was read whole just now.
// None, an older bridge, or one on a node is read by its screen; one that
// tells but isn't live tells nothing now, and its screen is not asked either.
func (s *Server) bridgeOf(pane, kind string) (m acpPaneMeta, tells, live bool) {
	local, machine := split(pane)
	switch k := canonicalSessionKind(kind); {
	case machine != "", k == "", k == "claude", k == "codex", k == "agy":
		return m, false, false
	default:
		b, err := os.ReadFile(acpPaneMetaPath(s.bridgeTranscriptDir(k), local))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return m, false, false
		case err != nil || json.Unmarshal(b, &m) != nil: // can't tell which: nothing known
			return m, true, false
		}
	}
	tells = m.Asks >= bridgeAsksVersion
	return m, tells, tells && m.SessionID != "" && m.PID > 0 && alive(m.PID)
}

// bridgeDialog is the dialog a live bridge's meta m tells on pane, nil for
// none: its request's own options, each taken by its number, its fingerprint
// its own (Title), never a screen menu's alike. A request of another process
// of the pane's, which counts its own from 1, went with it.
func (s *Server) bridgeDialog(pane string, m acpPaneMeta) *Approval {
	q := m.Ask
	var seen []askSeen
	if q != nil && q.Seq > 0 && q.ID != "" && len(q.Options) > 0 {
		seen = []askSeen{{native: q.ID, version: q.Seq, pid: m.PID}}
	}
	its := s.showAsks(pane, askBridge, seen, true, func(r *askRec) string {
		if r.pid != m.PID {
			return askExpired
		}
		return m.AskEnd.of(r.Version)
	})
	if len(seen) == 0 {
		return nil
	}
	menu, _ := renderBridgeMenu(q.Header, q.Detail, q.Options)
	a := Approval{Title: q.Header, Question: strings.TrimSpace(q.Header + "\n" + q.Detail), Screen: menu, Choices: make([]Choice, len(q.Options))}
	for i, o := range q.Options {
		a.Choices[i] = Choice{Label: o, Text: strconv.Itoa(i + 1)}
	}
	a.ID, a.Interaction = approvalID(a), &its[0]
	return &a
}

// of is how a bridge's request seq ended, as its last ending e tells.
func (e *bridgeAskEnd) of(seq int64) string {
	switch {
	case e == nil || e.Seq != seq:
		return askGone
	case e.By == bridgeByCalico:
		return askAnswered
	case e.By == bridgeByTerminal:
		return askElsewhere
	}
	return askExpired
}

// askPick is what an answer to a dialog picks: a choice by its index, one the
// router named (pickChoice: its number, or words of its label), a key, Enter
// or Esc, or text typed as the answer to a question that takes it (takesText):
// one line, no control characters, as superAskAnswer checks.
type askPick struct {
	choice *int
	named  string
	key    string
	text   string
}

// takesText: a screen's question takes typed text now, the keys that lead to
// where, and the key that hands it in: the row of Claude's that is an input
// box (askType), the cursor moved there, then Enter; of one that takes several
// answers, typing ticks it, and older versions' Enter unticks it again, so
// Down leaves it; Codex's answer box (no options); or notes on Codex's current
// option, where its hint says Tab takes it ("tab to add notes") and its
// placeholder shows them empty ("Add notes"): Tab, so no digit picks an
// option. Any of them empty: text typed there in the terminal, an answer typed
// from here would join.
func takesText(a Approval) (to []string, done string, ok bool) {
	if i := slices.IndexFunc(a.Choices, func(c Choice) bool { return c.Act == askType }); i >= 0 {
		keys := a.Choices[i].Keys // ends with the Enter that picks
		done = "enter"
		if strings.HasPrefix(a.Choices[i].Label, "[") {
			done = "down"
		}
		return keys[:max(0, len(keys)-1)], done, a.cursors == 1
	}
	switch {
	case !isFreeformApproval(a):
		return nil, "", false
	case len(a.Choices) == 0:
		return nil, "enter", a.cursors == 0
	}
	return []string{"tab"}, "enter", a.cursors == 1 && tabToNotesRe.MatchString(a.Hint) && slices.ContainsFunc(strings.Split(a.Screen, "\n"), addNotesRe.MatchString)
}

var (
	tabToNotesRe = regexp.MustCompile(`(?i)\btab\s+to\s+add\s+notes\b`)
	addNotesRe   = regexp.MustCompile(`(?i)^\s*(?:[❯›>▸●➜→]\s*)?add\s+notes\s*$`)
)

// typeAnswer types text as the answer to pane's question, where the keys to
// lead, then the key done (takesText). Herdr refusing the first send leaves
// nothing sent (a HerdrError); any other failure may leave some of it in, or
// it submitted: unsure, never to be sent again. It returns once the screen has
// had time to show it handed in.
func (s *Server) typeAnswer(ctx context.Context, pane, text string, to []string, done string) error {
	sends := []map[string]any{{"text": text}, {"keys": []string{done}}}
	if len(to) > 0 {
		sends = slices.Insert(sends, 0, map[string]any{"keys": to})
	}
	for i, p := range sends {
		method := "pane.send_keys"
		if p["text"] != nil {
			method = "pane.send_text"
		}
		p["pane_id"] = pane
		var he *HerdrError
		switch err := s.herdr.Call(ctx, method, p, nil); {
		case err == nil: // Claude Code takes an Enter in one burst with long text for part of it
			select {
			case <-ctx.Done(): // the next send fails then
			case <-time.After(menuEnterDelay):
			}
		case i == 0 && errors.As(err, &he):
			return err
		default:
			return &askError{status: http.StatusBadGateway, msg: "回答可能已部分输入终端，提交结果未确认，请到终端核实", extra: map[string]any{"code": "ask_unsubmitted"}}
		}
	}
	return nil
}

// askError is an answer that did nothing: its status, why (a ledger state,
// or "" for none) and what its route says.
type askError struct {
	status int
	state  string
	msg    string
	extra  map[string]any
}

func (e *askError) Error() string { return e.msg }

// askSaid is what an answer that came to nothing for why tells the human.
var askSaid = map[string]string{
	askSending:   "这个回答已经提交，正在等结果",
	askAnswered:  "这个问题已经在 Calico 里回答过了",
	askElsewhere: "这个问题已经在终端里回答过了",
	askExpired:   "这个问题已经失效，没有作答",
	askGone:      "这个问题已经关闭",
	askChanged:   "这个问题已经变了，请看最新的问题",
	askHistory:   "这是历史里的问题，只能查看",
}

func askRefused(why string) *askError {
	return &askError{status: 409, state: why, msg: askSaid[why]}
}

// askUnconfirmed: a bridge took the answer's keys but has not yet said it
// took the answer; its showing holds till it does.
var askUnconfirmed = &askError{status: 202, msg: "回答已送到终端，还没收到确认；确认后问题会自动消失"}

// answerDialog answers the dialog pane shows, read right now from the source
// that tells it (dialogNow), with pick: only while it is the showing the page
// saw (want, its interaction ID, one of this Hub's; seen, the menu's
// fingerprint, the one check for a page or node that names no showing), on
// the run the pane runs now (onRun), no answer to it is on its way (claim),
// and current, if given, holds right before the send. Commands on its
// session wait their turn. A live bridge takes it by its request's process
// and sequence (bridgeAnswer) and says whose answer it took; a menu takes
// keys; a question that takes text (takesText), its text (typeAnswer). It
// returns the choice made.
func (s *Server) answerDialog(ctx context.Context, pane, want, seen string, pick askPick, current func() bool) (Choice, error) {
	if !strings.HasPrefix(pane, "local-") && s.samples.stale(machineOf(pane)) {
		return Choice{}, &askError{status: 409, msg: "这个会话现在不能这样操作，刷新后再试", extra: map[string]any{"code": "action_unavailable"}}
	}
	unlock, err := s.lockPane(ctx, pane)
	if err != nil {
		return Choice{}, err
	}
	defer unlock()
	a, err := s.dialogNow(ctx, pane, s.paneKind(pane))
	switch {
	case err != nil:
		return Choice{}, err
	case a == nil:
		return Choice{}, askRefused(s.asks.gone(want))
	case seen != "" && seen != a.ID && seen != a.key() && (want == "" || want == a.Interaction.ID):
		return Choice{}, askRefused(askChanged)
	}
	if a.Interaction.Source == askAgent {
		return s.answerAgent(ctx, pane, want, a, pick, current)
	}
	it, bridge := *a.Interaction, a.Interaction.Source == askBridge
	to, done, typable := takesText(*a)
	c := Choice{Keys: []string{pick.key}}
	switch {
	case pick.choice != nil:
		if *pick.choice < 0 || *pick.choice >= len(a.Choices) {
			return Choice{}, &askError{status: 400, msg: "no such choice"}
		}
		c = a.Choices[*pick.choice]
	case pick.named != "":
		var ok bool
		if c, ok = pickChoice(*a, pick.named); !ok {
			return Choice{}, noChoice(*a, pick.named)
		}
	case pick.text != "":
		if bridge || !typable {
			return Choice{}, &askError{status: 409, msg: "这个问题现在不能直接输入文字回答，请到终端处理", extra: map[string]any{"code": "ask_text_unavailable"}}
		}
		c = Choice{} // its text stays out of the showing's record
	case bridge && pick.key != "esc": // a bridge's menu takes a number or Esc
		return Choice{}, &askError{status: 400, msg: "no such choice"}
	}
	if c.Act == askType { // Enter there, empty, answers nothing
		return Choice{}, &askError{status: 400, msg: "这一项要输入文字来回答"}
	}
	if a.Call != nil && a.Call.Cut && pick.key != "esc" && c.Act != askRefuse { // another that looks alike would pass for it
		return Choice{}, &askError{status: 409, msg: "这条请求是从终端屏幕读到的，可能不完整，请到终端看全文再批准", extra: map[string]any{"code": "ask_cut"}}
	}
	if err := s.onRun(ctx, pane, it); err != nil {
		return Choice{}, err
	}
	if current != nil && !current() {
		return Choice{}, &askError{status: 409, msg: "worker state changed before answer"}
	}
	if why := s.asks.claim(want, it, time.Now()); why != "" {
		return Choice{}, askRefused(why)
	}
	said := cmp.Or(strings.Join(strings.Fields(c.Label), " "), strings.Join(c.Keys, "+"))
	switch {
	case bridge:
		err = s.herdr.Call(ctx, "pane.send_text", map[string]any{"pane_id": pane, "text": bridgeAnswer(it.pid, it.Version, cmp.Or(c.Text, pick.key))}, nil)
	case pick.text != "": // unsure once something went: held, never sent again
		up := *a
		up.Interaction = &it
		it.State = askSending
		s.typing.Store(pane, &up)
		err = s.typeAnswer(ctx, pane, pick.text, to, done)
		s.typing.Delete(pane)
	default:
		err = s.choose(ctx, pane, c)
	}
	var he *HerdrError
	switch {
	case errors.As(err, &he): // refused: nothing went
		s.asks.settle(it.ID, "", askAgain, time.Now())
		return Choice{}, err
	case err != nil:
		return Choice{}, err
	case !bridge:
		s.asks.settle(it.ID, said, "", time.Now())
		return c, nil
	}
	// The bridge tells whose answer it took, the moment it takes one.
	for deadline := time.Now().Add(codexReplyConfirm); ; {
		if m, _, live := s.bridgeOf(pane, s.paneKind(pane)); live {
			why := askExpired // another process now: the request went with the one that raised it
			if m.PID == it.pid {
				why = m.AskEnd.of(it.Version)
			}
			if why != askGone {
				s.asks.settle(it.ID, said, why, time.Now())
				if why != askAnswered {
					return Choice{}, askRefused(why)
				}
				return c, nil
			}
		}
		if !time.Now().Before(deadline) {
			s.asks.settle(it.ID, said, "", time.Now())
			return c, askUnconfirmed
		}
		select {
		case <-ctx.Done():
			return c, ctx.Err()
		case <-time.After(codexReplyPoll):
		}
	}
}

// noChoice refuses named, which is no one choice of a's, and lists them.
func noChoice(a Approval, named string) error {
	list := make([]string, len(a.Choices))
	for i, c := range a.Choices {
		list[i] = strconv.Itoa(i+1) + ". " + c.Label
	}
	return &askError{status: 400, msg: "no single choice matches " + strconv.Quote(named), extra: map[string]any{"choices": list}}
}

// lockPane waits for the commands on pane's session before it
// (session_command.go) and holds it for one more, till unlock, which may be
// called again.
func (s *Server) lockPane(ctx context.Context, pane string) (unlock func(), err error) {
	t := commandTarget{PaneID: pane}
	if p := s.personalByID(pane); p != nil {
		t.SID = p.SID
	} else if e, _ := s.boundAs(t); e != nil {
		t.SID = e.sid
	}
	if unlock, err = s.commands.lock(ctx, t.lockKeys()); err != nil {
		return nil, err
	}
	return sync.OnceFunc(unlock), nil
}

// onRun refuses an answer to it, the showing up on pane, unless the pane runs
// its run now, as its herdr, here or on its node, tells right then
// (livePane): the binding it was shown under, its terminal, no other agent or
// session (ranOff). A list binds a change only at its next full pass, and the
// run a window moved on to may show a menu alike before that. A pane with no
// binding, shown under none, goes as ever.
func (s *Server) onRun(ctx context.Context, pane string, it Interaction) error {
	e, _ := s.boundAs(commandTarget{PaneID: pane})
	switch {
	case e == nil && it.Binding == "":
		return nil
	case e == nil || e.binding != it.Binding:
		return askRefused(askExpired)
	}
	p, err := s.livePane(ctx, commandTarget{PaneID: pane, SID: e.sid, Binding: e.binding}, "answer")
	if err != nil {
		return err
	}
	if e.terminal != "" && p.terminal != e.terminal || s.ranOff(pane, p, e) {
		return askRefused(askExpired)
	}
	return nil
}

// menuEnterDelay is how long a menu gets to move its cursor, or an input to
// take its text, before the next keys.
const menuEnterDelay = 200 * time.Millisecond

// choose answers a menu in pane with one of its choices: cursor movement and
// Enter when the menu has a cursor, else its digit for a cursorless numbered menu.
func (s *Server) choose(ctx context.Context, pane string, c Choice) error {
	if len(c.Keys) > 0 {
		keys := c.Keys
		if n := len(keys) - 1; n > 0 && keys[n] == "enter" {
			// Claude Code at times drops an Enter that comes in one burst with the arrows: the cursor moves, nothing is chosen.
			if err := s.herdr.Call(ctx, "pane.send_keys", map[string]any{"pane_id": pane, "keys": keys[:n]}, nil); err != nil {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(menuEnterDelay):
			}
			keys = keys[n:]
		}
		return s.herdr.Call(ctx, "pane.send_keys", map[string]any{"pane_id": pane, "keys": keys}, nil)
	}
	if c.Text != "" {
		return s.herdr.Call(ctx, "pane.send_text", map[string]any{"pane_id": pane, "text": c.Text}, nil)
	}
	return s.herdr.Call(ctx, "pane.send_keys", map[string]any{"pane_id": pane, "keys": []string{"enter"}}, nil)
}

// tellsDialogs: pane's bridge or agent tells its dialogs itself (dialogOf), or
// its screen may still show one that ended: what it shows is not to be answered.
func (s *Server) tellsDialogs(pane string) bool {
	local, machine := split(pane)
	_, tells, _ := s.bridgeOf(pane, s.paneKind(pane))
	return tells || machine == "" && (s.desk.first(local) != nil || s.desk.redrawing(local))
}

// chooseShown is choose for Calico's own answers to a menu it read on pane's
// screen (screen): through its showing when it is one a page may answer too,
// so only one of them goes; never on a pane whose bridge or agent tells its
// dialogs, which takes answers by its requests only (dialogOf), nor on one
// whose screen may still show a request that ended.
func (s *Server) chooseShown(ctx context.Context, pane, screen string, c Choice) error {
	if s.tellsDialogs(pane) {
		return askRefused(askChanged)
	}
	a, ok := screenAsk(screen)
	if !ok {
		return s.choose(ctx, pane, c)
	}
	it := s.showAsks(pane, askScreen, []askSeen{{native: a.key()}}, true, nil)[0]
	if why := s.asks.claim(it.ID, it, time.Now()); why != "" {
		return askRefused(why)
	}
	err := s.choose(ctx, pane, c)
	var he *HerdrError
	if errors.As(err, &he) {
		s.asks.settle(it.ID, "", askAgain, time.Now())
	} else if err == nil {
		s.asks.settle(it.ID, c.Label, "", time.Now())
	}
	return err
}

// answerFailed answers err as fail would, or, an answer that did nothing,
// with its state and a code, codes[its state] or else other, the one its
// route has always given for a question or dialog no longer up.
func answerFailed(w http.ResponseWriter, err error, codes map[string]string, other string) {
	var ae *askError
	if !errors.As(err, &ae) {
		fail(w, err)
		return
	}
	body := map[string]any{"error": ae.msg}
	switch {
	case ae.status == http.StatusAccepted:
		body["ok"], body["code"] = false, "unconfirmed"
	case ae.state != "":
		body["state"], body["code"] = ae.state, cmp.Or(codes[ae.state], other)
	}
	maps.Copy(body, ae.extra)
	writeJSON(w, ae.status, body)
}
