package calico

import (
	"os"
	"slices"
	"sync"
)

// wrapNote is the end-of-turn box (askOf) a personal Claude Code session at
// rest was left with, for its sidebar row: where things stand, and whether the
// work waits on my answer. Only then does it name the box, as the chat's
// Message has it: the page knows one I closed by that (wrapClosed).
type wrapNote struct {
	Recap     string `json:"recap"`
	Blocked   bool   `json:"blocked,omitempty"`
	TurnID    string `json:"turn_id,omitempty"`
	StartedAt int64  `json:"started_at,omitempty"`
	Text      string `json:"text,omitempty"`
}

// wrapTail is how much of a log's end is read for its box, which comes right
// before the closing reply.
const wrapTail = 256 << 10

// wrapRead is what a log of this size and time ended on.
type wrapRead struct {
	size, mod int64
	wrap      *wrapNote
}

var wrapReads = struct {
	sync.Mutex
	m map[string]wrapRead
}{m: map[string]wrapRead{}}

// lastWrap is the box the Claude Code log at path ends on, nil once a message
// of mine follows it. Only a log that changed is read again.
func lastWrap(path string) *wrapNote {
	fi, err := os.Stat(path)
	if err != nil {
		return nil
	}
	now := wrapRead{size: fi.Size(), mod: fi.ModTime().UnixNano()}
	wrapReads.Lock()
	was, ok := wrapReads.m[path]
	wrapReads.Unlock()
	if ok && was.size == now.size && was.mod == now.mod {
		return was.wrap
	}
	t := newTranscript(path, "claude")
	t.limit, t.planSought = now.size, true // this much alone: no look back for the turn's list
	if now.size > wrapTail {
		t.offset, t.partial = now.size-wrapTail, true
	}
	t.update()
	for _, m := range slices.Backward(t.msgs) {
		if m.Kind == "user" {
			break
		}
		if m.Kind != "ask" || m.Name != "wrap_up" && m.Name != "recap" {
			continue
		}
		if recap := clip(m.Input, maxOutput); recap != "" {
			now.wrap = &wrapNote{Recap: recap}
			if m.Blocked {
				// ponytail: a blocked turn longer than the tail is read back to its start, once per change, as its chat is
				t.fillHeadTurn()
				now.wrap.Blocked, now.wrap.TurnID, now.wrap.StartedAt, now.wrap.Text = true, m.TurnID, m.StartedAt, m.Text
			}
		}
		break
	}
	wrapReads.Lock()
	defer wrapReads.Unlock()
	if len(wrapReads.m) >= 128 {
		clear(wrapReads.m)
	}
	wrapReads.m[path] = now
	return now.wrap
}
