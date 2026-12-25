package calico

import (
	"strings"
	"sync"
	"time"
)

// Claude Code logs what it says only once it has said it all. Its MessageDisplay
// hook (claudeHubHooks) tells the lines as they are written, a batch at a time,
// and a chat shows them as its last message till the log brings its own
// (setWriting). A batch may be late or lost: what shows is the lines that follow
// on from the first, and the log has the last word.

const (
	// writingWait is how long lines the log never brought stand once no more come.
	writingWait = 10 * time.Second
	// writingHold is the same while the session works on: the next line may be long.
	writingHold = 2 * time.Minute
)

// claudeWriting is the message a pane's Claude is writing.
type claudeWriting struct {
	session, id, before string // before: the message it wrote before this one, whose batches come too late
	lines               map[int]string
	since, at           time.Time // its first and its latest batch
	final               bool
}

// claudeWritings holds each pane's, till it writes another.
type claudeWritings struct {
	mu    sync.Mutex
	panes map[string]*claudeWriting
	news  chan struct{} // closed as one of them changes
}

// told takes a batch of lines; my next message ends what was written before it.
func (ws *claudeWritings) told(in claudeRequest, now time.Time) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	w := ws.panes[in.Pane]
	switch in.Event {
	case "UserPromptSubmit":
		delete(ws.panes, in.Pane)
		return
	case "MessageDisplay":
	default:
		return
	}
	if w == nil || w.id != in.Message {
		next := &claudeWriting{session: in.Session, id: in.Message, lines: map[int]string{}, since: now}
		if w != nil {
			if w.before == in.Message {
				return
			}
			next.before = w.id
		}
		if ws.panes == nil {
			ws.panes = map[string]*claudeWriting{}
		}
		w, ws.panes[in.Pane] = next, next
	}
	w.lines[in.Index], w.at, w.final = in.Delta, now, w.final || in.Final
	if ws.news != nil {
		close(ws.news)
		ws.news = nil
	}
}

// next is closed as any pane's writing changes.
func (ws *claudeWritings) next() <-chan struct{} {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.news == nil {
		ws.news = make(chan struct{})
	}
	return ws.news
}

// of is what pane's session, logged at path, has written of its latest message, and since when; "" for none.
func (ws *claudeWritings) of(pane, path string, working bool, now time.Time) (text string, since time.Time) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	w := ws.panes[pane]
	if w == nil || w.session != claudeSessionID(path) {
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
		line, ok := w.lines[i]
		if !ok {
			return b.String(), w.since
		}
		b.WriteString(line)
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
