package calico

import (
	"os"
	"slices"
	"sync"
)

// wrapNote is the end-of-turn box (askOf) a personal Claude Code session at
// rest was left with, for its sidebar row: where things stand, and whether the
// work waits on my answer.
type wrapNote struct {
	Recap   string `json:"recap"`
	Blocked bool   `json:"blocked,omitempty"`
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

// logTail is what the last wrapTail of the Claude Code log at path, size long,
// says.
func logTail(path string, size int64) []*Message {
	t := newTranscript(path, "claude")
	t.limit, t.planSought = size, true // this much alone: no look back for the turn's list
	if size > wrapTail {
		t.offset, t.partial = size-wrapTail, true
	}
	t.update()
	return t.msgs
}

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
	for _, m := range slices.Backward(logTail(path, now.size)) {
		if m.Kind == "user" {
			break
		}
		if !turnBox(m) {
			continue
		}
		if recap := clip(m.Input, maxOutput); recap != "" {
			now.wrap = &wrapNote{Recap: recap, Blocked: m.Blocked}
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
