package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// paneEvent asks the core to refresh its authoritative snapshot. paneID and
// status are set only for an agent status change (paneID carries the machine
// suffix, status is herdr's raw value); ready reports whether every online
// machine's subscription is healthy, so the core may stop polling.
type paneEvent struct {
	paneID, status string
	ready          bool
}

var (
	herdrEventsRetryMin     = time.Second
	herdrEventsRetryMax     = 30 * time.Second
	herdrEventsStartTimeout = 10 * time.Second
	herdrEventsMachinePoll  = time.Second
)

// herdrLifecycleEvents are the herdr events that change what the page shows.
// true marks those that can change the pane set, so the per-pane status
// subscriptions must follow.
var herdrLifecycleEvents = map[string]bool{
	"workspace.created": true, "workspace.closed": true, "workspace.renamed": false,
	"tab.created": true, "tab.closed": true,
	"pane.created": true, "pane.closed": true, "pane.moved": true,
	"pane.updated": false, "pane.exited": false, "pane.agent_detected": false,
}

var errHerdrPaneSetChanged = errors.New("herdr pane set changed")

// watchPaneEvents follows herdr events on every online machine until ctx ends.
// A message goes out on start, on every machine joining or leaving, on each
// subscription coming up or dropping, on lifecycle events and on agent status
// changes. It never closes out.
func (h *Herdr) watchPaneEvents(ctx context.Context, out chan<- paneEvent) {
	type watcher struct {
		id      string
		conn    *herdrConn
		cancel  context.CancelFunc
		healthy bool
	}
	type note struct {
		w              *watcher
		healthy        bool
		paneID, status string
	}
	notes := make(chan note)
	ws := map[string]*watcher{}
	var wg sync.WaitGroup
	defer func() {
		for _, w := range ws {
			w.cancel()
		}
		wg.Wait()
	}()

	emit := func(paneID, status string) bool {
		ready := len(ws) > 0
		for _, w := range ws {
			ready = ready && w.healthy
		}
		select {
		case out <- paneEvent{paneID: paneID, status: status, ready: ready}:
			return true
		case <-ctx.Done():
			return false
		}
	}
	syncMachines := func() bool {
		live, changed := h.eventConns(), false
		for id, w := range ws {
			if live[id] != w.conn {
				w.cancel()
				delete(ws, id)
				changed = true
			}
		}
		for id, conn := range live {
			if ws[id] != nil {
				continue
			}
			wctx, cancel := context.WithCancel(ctx)
			w := &watcher{id: id, conn: conn, cancel: cancel}
			ws[id], changed = w, true
			wg.Go(func() {
				h.watchMachineEvents(wctx, id, conn, func(healthy bool, paneID, status string) bool {
					select {
					case notes <- note{w, healthy, paneID, status}:
						return true
					case <-wctx.Done():
						return false
					}
				})
			})
		}
		return !changed || emit("", "")
	}

	tick := time.NewTicker(herdrEventsMachinePoll)
	defer tick.Stop()
	for ok := syncMachines(); ok; {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			ok = syncMachines()
		case n := <-notes:
			if ws[n.w.id] != n.w {
				continue // from a machine connection that is gone
			}
			n.w.healthy = n.healthy
			ok = emit(n.paneID, n.status)
		}
	}
}

// eventConns returns the herdr connection of every machine to follow: this
// computer's and each online node's. A reattached node gets a new connection.
func (h *Herdr) eventConns() map[string]*herdrConn {
	h.mu.RLock()
	defer h.mu.RUnlock()
	conns := map[string]*herdrConn{"": h.local.conn}
	for id, m := range h.remote {
		if m.Online && m.conn != nil {
			conns[id] = m.conn
		}
	}
	return conns
}

// watchMachineEvents keeps one machine subscribed, backing off between
// failures. note(false, ...) is sent only when a healthy subscription drops.
func (h *Herdr) watchMachineEvents(ctx context.Context, machine string, conn *herdrConn, note func(healthy bool, paneID, status string) bool) {
	wait := herdrEventsRetryMin
	for first := true; ; first = false {
		start := time.Now()
		up, err := streamMachineEvents(ctx, machine, conn, func(paneID, status string) bool {
			return note(true, paneID, status)
		})
		if ctx.Err() != nil {
			return
		}
		if up || first {
			log.Printf("herdr events on machine %q: %v", machine, err)
		}
		if up && !note(false, "", "") {
			return
		}
		if time.Since(start) > herdrEventsRetryMax {
			wait = herdrEventsRetryMin
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, herdrEventsRetryMax)
	}
}

// streamMachineEvents subscribes to one machine's events and forwards them
// until the stream fails. When the pane set changes it subscribes again with
// the new list; a second listing after the subscription starts catches panes
// created in between. up reports whether a subscription ever became healthy.
func streamMachineEvents(ctx context.Context, machine string, conn *herdrConn, note func(paneID, status string) bool) (up bool, err error) {
	panes, err := herdrPaneIDs(ctx, conn)
	for err == nil {
		var s *paneEventStream
		if s, err = openPaneEventStream(ctx, conn, panes); err != nil {
			break
		}
		var now []string
		if now, err = herdrPaneIDs(ctx, conn); err == nil && slices.Equal(now, panes) {
			up = true
			if err = s.forward(machine, note); errors.Is(err, errHerdrPaneSetChanged) {
				now, err = herdrPaneIDs(ctx, conn)
			}
		}
		s.close()
		panes = now
	}
	return up, err
}

func herdrPaneIDs(ctx context.Context, conn *herdrConn) ([]string, error) {
	raw, err := conn.call(ctx, "pane.list", nil)
	if err != nil {
		return nil, err
	}
	var r struct {
		Panes []Pane `json:"panes"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(r.Panes))
	for _, p := range r.Panes {
		ids = append(ids, p.ID)
	}
	slices.Sort(ids)
	return ids, nil
}

type paneEventStream struct {
	c    net.Conn
	r    *bufio.Reader
	stop func() bool
}

func (s *paneEventStream) close() {
	s.stop()
	s.c.Close()
}

// openPaneEventStream dials herdr and starts an events.subscribe stream for
// the lifecycle events plus each pane's agent status (herdr has no global
// status subscription). Cancelling ctx closes the stream.
func openPaneEventStream(ctx context.Context, conn *herdrConn, panes []string) (*paneEventStream, error) {
	subs := make([]map[string]string, 0, len(herdrLifecycleEvents)+len(panes))
	for kind := range herdrLifecycleEvents {
		subs = append(subs, map[string]string{"type": kind})
	}
	for _, p := range panes {
		subs = append(subs, map[string]string{"type": "pane.agent_status_changed", "pane_id": p})
	}
	id := "ev-" + strconv.FormatUint(conn.seq.Add(1), 10)
	req, _ := json.Marshal(map[string]any{"id": id, "method": "events.subscribe", "params": map[string]any{"subscriptions": subs}})

	c, err := conn.dial(ctx)
	if err != nil {
		return nil, err
	}
	s := &paneEventStream{c: c, r: bufio.NewReaderSize(c, 64*1024), stop: context.AfterFunc(ctx, func() { c.Close() })}
	c.SetDeadline(time.Now().Add(herdrEventsStartTimeout))
	if _, err := c.Write(append(req, '\n')); err != nil {
		s.close()
		return nil, err
	}
	for {
		line, err := s.r.ReadBytes('\n')
		if err != nil {
			s.close()
			return nil, fmt.Errorf("herdr events.subscribe: %w", err)
		}
		var env struct {
			ID     string `json:"id"`
			Result struct {
				Type string `json:"type"`
			} `json:"result"`
			Error *HerdrError `json:"error"`
		}
		if json.Unmarshal(line, &env) != nil || env.ID != id {
			continue
		}
		if env.Error == nil && env.Result.Type != "subscription_started" {
			env.Error = &HerdrError{Code: "unexpected_result", Message: "events.subscribe answered " + strconv.Quote(env.Result.Type)}
		}
		if env.Error != nil {
			s.close()
			return nil, env.Error
		}
		c.SetDeadline(time.Time{})
		return s, nil
	}
}

// forward reports the subscription as healthy, then relays events until the
// stream ends, events are lost, or the pane set changes.
func (s *paneEventStream) forward(machine string, note func(paneID, status string) bool) error {
	if !note("", "") {
		return context.Canceled
	}
	for {
		line, err := s.r.ReadBytes('\n')
		if err != nil {
			return err
		}
		var m struct {
			Event string `json:"event"`
			Type  string `json:"type"`
			Data  struct {
				PaneID string `json:"pane_id"`
				Status string `json:"agent_status"`
			} `json:"data"`
		}
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		// Lifecycle envelopes name the kind "pane_created"; subscriptions say "pane.created".
		kind := m.Event
		if !strings.Contains(kind, ".") {
			kind = strings.Replace(kind, "_", ".", 1)
		}
		paneSet, lifecycle := herdrLifecycleEvents[kind]
		switch {
		case kind == "pane.agent_status_changed" && m.Data.PaneID != "":
			if !note(join(m.Data.PaneID, machine), m.Data.Status) {
				return context.Canceled
			}
		case kind == "events.lost" || m.Type == "events_lost":
			return errors.New("herdr events lost")
		case paneSet:
			return errHerdrPaneSetChanged
		case lifecycle:
			if !note("", "") {
				return context.Canceled
			}
		}
	}
}
