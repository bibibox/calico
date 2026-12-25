package calico

import (
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// An agent logs what it says only once it has said it all. As it writes, it
// tells Calico piece by piece: Claude Code whole lines, by its MessageDisplay
// hook (claudeHubHooks), Codex a few characters, by its shared daemon
// (codex_asks.go). A chat shows them as its last message till the log brings
// its own (setWriting). A piece may be late or lost: what shows is those that
// follow on from the first, and the log has the last word.

const (
	// writingWait is how long lines the log never brought stand once no more come.
	writingWait = 10 * time.Second
	// writingHold is the same while the session works on: the next line may be long.
	writingHold = 2 * time.Minute
	// writingTick is how long pieces gather before chats are told.
	writingTick = 40 * time.Millisecond
)

// agentWriting is the message a pane's agent is writing.
type agentWriting struct {
	session, id, before string // before: the message it wrote before this one, whose pieces come too late
	pieces              map[int]string
	since, at           time.Time // its first and its latest piece
	final               bool
}

// agentWritings holds each pane's, till it writes another.
type agentWritings struct {
	mu    sync.Mutex
	panes map[string]*agentWriting
	news  chan struct{} // closed, a tick on, as one of them changes
	due   bool
}

// wrote takes piece index of message id, which pane's session is writing.
func (ws *agentWritings) wrote(pane, session, id string, index int, piece string, final bool, now time.Time) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	w := ws.panes[pane]
	if w == nil || w.id != id {
		next := &agentWriting{session: session, id: id, pieces: map[int]string{}, since: now}
		if w != nil {
			if w.before == id {
				return
			}
			next.before = w.id
		}
		if ws.panes == nil {
			ws.panes = map[string]*agentWriting{}
		}
		w, ws.panes[pane] = next, next
	}
	w.pieces[index], w.at, w.final = piece, now, w.final || final
	ws.tellLocked()
}

// over: what pane's session was writing is not to come: its turn was stopped, or another began.
func (ws *agentWritings) over(pane, session string) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if w := ws.panes[pane]; w != nil && w.session == session {
		delete(ws.panes, pane)
		ws.tellLocked()
	}
}

func (ws *agentWritings) tellLocked() {
	if ws.news == nil || ws.due {
		return
	}
	ws.due = true
	time.AfterFunc(writingTick, func() {
		ws.mu.Lock()
		defer ws.mu.Unlock()
		close(ws.news)
		ws.news, ws.due = nil, false
	})
}

// next is closed as any pane's writing changes.
func (ws *agentWritings) next() <-chan struct{} {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.news == nil {
		ws.news = make(chan struct{})
	}
	return ws.news
}

// of is what pane's session, logged at path, has written of its latest message, and since when; "" for none.
func (ws *agentWritings) of(pane, path string, working bool, now time.Time) (text string, since time.Time) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	w := ws.panes[pane]
	if w == nil || !strings.HasSuffix(strings.TrimSuffix(filepath.Base(path), ".jsonl"), w.session) {
		return "", since
	}
	hold := writingWait
	if working && !w.final {
		hold = writingHold
	}
	if now.Sub(w.at) > hold {
		return "", since
	}
	var b strings.Builder
	for i := 0; ; i++ {
		piece, ok := w.pieces[i]
		if !ok {
			return b.String(), w.since
		}
		b.WriteString(piece)
	}
}

// setWriting shows text as the chat's last message, unless the log says it already. It reports a change.
func (t *transcript) setWriting(text string, since time.Time) bool {
	was := t.writing
	t.writing = nil
	if said := strings.TrimSpace(text); said != "" && !t.said(said, since.UnixMilli()) {
		t.writing = &Message{Kind: "assistant", Text: strings.TrimRight(text, "\n"), Status: "running", TurnID: t.curTurnID(), StartedAt: since.UnixMilli(), at: t.offset}
	}
	if was == nil || t.writing == nil {
		return was != t.writing
	}
	return was.Text != t.writing.Text || was.StartedAt != t.writing.StartedAt || was.TurnID != t.writing.TurnID
}

// said: the log has text, begun at since, in its last turn, or went on without it: to a message of mine that
// stopped it, or a step after an attempt that failed.
func (t *transcript) said(text string, since int64) bool {
	for i := len(t.msgs) - 1; i >= 0; i-- {
		switch m := t.msgs[i]; {
		case m.Kind == "user":
			return m.StartedAt > since
		case m.Kind == "assistant" && strings.Contains(m.Text, text), m.Kind != "assistant" && m.StartedAt > since:
			return true
		}
	}
	return false
}
