package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeEventHerdr answers pane.list and events.subscribe over net.Pipe and
// keeps the latest subscription open so the test can push events into it.
type fakeEventHerdr struct {
	mu     sync.Mutex
	panes  []string
	reject *HerdrError
	subs   [][]string // subscription types and pane ids, per accepted subscribe
	stream net.Conn
	active atomic.Int32
}

func (f *fakeEventHerdr) dial(context.Context) (net.Conn, error) {
	client, server := net.Pipe()
	f.active.Add(1)
	go f.serve(server)
	return client, nil
}

func (f *fakeEventHerdr) serve(c net.Conn) {
	defer f.active.Add(-1)
	defer c.Close()
	r := bufio.NewReader(c)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return
	}
	var req struct {
		ID     string `json:"id"`
		Method string `json:"method"`
		Params struct {
			Subscriptions []map[string]string `json:"subscriptions"`
		} `json:"params"`
	}
	json.Unmarshal(line, &req)
	reply := func(v map[string]any) {
		v["id"] = req.ID
		b, _ := json.Marshal(v)
		c.Write(append(b, '\n'))
	}
	f.mu.Lock()
	switch {
	case req.Method == "pane.list":
		var panes []map[string]string
		for _, p := range f.panes {
			panes = append(panes, map[string]string{"pane_id": p})
		}
		f.mu.Unlock()
		reply(map[string]any{"result": map[string]any{"type": "pane_list", "panes": panes}})
	case f.reject != nil:
		f.mu.Unlock()
		reply(map[string]any{"error": f.reject})
	default:
		var got []string
		for _, s := range req.Params.Subscriptions {
			got = append(got, s["type"]+" "+s["pane_id"])
		}
		slices.Sort(got)
		f.subs = append(f.subs, got)
		f.stream = c
		f.mu.Unlock()
		reply(map[string]any{"result": map[string]any{"type": "subscription_started"}})
		io.Copy(io.Discard, r)
		f.mu.Lock()
		if f.stream == c {
			f.stream = nil
		}
		f.mu.Unlock()
	}
}

func (f *fakeEventHerdr) push(t *testing.T, line string) {
	t.Helper()
	f.mu.Lock()
	c := f.stream
	f.mu.Unlock()
	if c == nil {
		t.Fatal("no open subscription")
	}
	c.Write([]byte(line + "\n"))
}

func (f *fakeEventHerdr) setPanes(ids ...string) {
	f.mu.Lock()
	f.panes = ids
	f.mu.Unlock()
}

// wantSubs checks how many subscriptions were accepted and which panes the
// latest one follows for agent status.
func (f *fakeEventHerdr) wantSubs(t *testing.T, n int, panes ...string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.subs) != n {
		t.Fatalf("subscribe count = %d, want %d", len(f.subs), n)
	}
	var got []string
	for _, s := range f.subs[n-1] {
		if p, ok := strings.CutPrefix(s, "pane.agent_status_changed "); ok {
			got = append(got, p)
		}
	}
	if !slices.Equal(got, panes) {
		t.Fatalf("status subscriptions = %v, want %v", got, panes)
	}
	for _, kind := range []string{"pane.created ", "pane.closed ", "workspace.closed "} {
		if !slices.Contains(f.subs[n-1], kind) {
			t.Fatalf("subscription %v misses %q", f.subs[n-1], kind)
		}
	}
}

func nextPaneEvent(t *testing.T, out <-chan paneEvent, want paneEvent) {
	t.Helper()
	select {
	case got := <-out:
		if got != want {
			t.Fatalf("event = %+v, want %+v", got, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("no event, want %+v", want)
	}
}

func startPaneEvents(t *testing.T, h *Herdr, fakes ...*fakeEventHerdr) (<-chan paneEvent, func()) {
	t.Helper()
	for p, v := range map[*time.Duration]time.Duration{
		&herdrEventsRetryMin: 5 * time.Millisecond, &herdrEventsRetryMax: 20 * time.Millisecond,
		&herdrEventsMachinePoll: 5 * time.Millisecond,
	} {
		old := *p
		*p = v
		t.Cleanup(func() { *p = old })
	}
	ctx, cancel := context.WithCancel(context.Background())
	out := make(chan paneEvent, 16)
	done := make(chan struct{})
	go func() { h.watchPaneEvents(ctx, out); close(done) }()
	return out, func() {
		t.Helper()
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("watchPaneEvents did not return after cancel")
		}
		deadline := time.Now().Add(3 * time.Second)
		for _, f := range fakes {
			for f.active.Load() != 0 {
				if time.Now().After(deadline) {
					t.Fatalf("%d herdr connections left open", f.active.Load())
				}
				time.Sleep(time.Millisecond)
			}
		}
	}
}

func TestWatchPaneEventsFollowsOneMachine(t *testing.T) {
	f := &fakeEventHerdr{panes: []string{"w1:p1"}}
	h := newHerdr("", "hub", t.TempDir())
	h.local.conn.dial = f.dial
	out, stop := startPaneEvents(t, h, f)

	nextPaneEvent(t, out, paneEvent{})
	nextPaneEvent(t, out, paneEvent{ready: true})
	f.wantSubs(t, 1, "w1:p1")

	f.push(t, `{"event":"pane.agent_status_changed","data":{"pane_id":"w1:p1","workspace_id":"w1","agent_status":"working"}}`)
	nextPaneEvent(t, out, paneEvent{paneID: "w1:p1", status: "working", ready: true})
	f.push(t, `{"event":"pane_updated","data":{"type":"pane_updated","pane":{"pane_id":"w1:p1"}}}`)
	nextPaneEvent(t, out, paneEvent{ready: true})
	f.wantSubs(t, 1, "w1:p1") // neither a status nor an update resubscribes

	f.setPanes("w1:p1", "w1:p2")
	f.push(t, `{"event":"pane_created","data":{"type":"pane_created","pane":{"pane_id":"w1:p2"}}}`)
	nextPaneEvent(t, out, paneEvent{ready: true})
	f.wantSubs(t, 2, "w1:p1", "w1:p2")

	f.push(t, `{"event":"events_lost"}`)
	nextPaneEvent(t, out, paneEvent{})
	nextPaneEvent(t, out, paneEvent{ready: true})

	f.mu.Lock()
	f.stream.Close() // herdr restarts: EOF
	f.mu.Unlock()
	nextPaneEvent(t, out, paneEvent{})
	nextPaneEvent(t, out, paneEvent{ready: true})
	f.wantSubs(t, 4, "w1:p1", "w1:p2")
	stop()
}

func TestWatchPaneEventsReadyNeedsEveryOnlineMachine(t *testing.T) {
	local := &fakeEventHerdr{panes: []string{"w1:p1"}}
	old := &fakeEventHerdr{panes: []string{"w1:p1"}, reject: &HerdrError{Code: "unknown_method", Message: "events.subscribe"}}
	mac := &fakeEventHerdr{panes: []string{"w2:p1"}}
	h := newHerdr("", "hub", t.TempDir())
	h.local.conn.dial = local.dial
	h.remote["mac"] = &Machine{ID: "mac", Online: true, conn: &herdrConn{dial: old.dial}}
	out, stop := startPaneEvents(t, h, local, old, mac)

	nextPaneEvent(t, out, paneEvent{})
	nextPaneEvent(t, out, paneEvent{}) // local is up, the old herdr on mac cannot subscribe

	h.mu.Lock()
	h.remote["mac"] = &Machine{ID: "mac", Online: true, conn: &herdrConn{dial: mac.dial}}
	h.mu.Unlock()
	nextPaneEvent(t, out, paneEvent{})
	nextPaneEvent(t, out, paneEvent{ready: true})

	mac.push(t, `{"event":"pane.agent_status_changed","data":{"pane_id":"w2:p1","workspace_id":"w2","agent_status":"blocked"}}`)
	nextPaneEvent(t, out, paneEvent{paneID: "w2:p1@mac", status: "blocked", ready: true})

	h.mu.Lock()
	h.remote["mac"].Online = false
	h.mu.Unlock()
	nextPaneEvent(t, out, paneEvent{ready: true})
	stop()
}
