package calico

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// forgetRemoteExternal drops the hub's copy for machine when t ends.
func forgetRemoteExternal(t *testing.T, machine string) {
	t.Cleanup(func() {
		remoteExternal.Lock()
		delete(remoteExternal.m, machine)
		remoteExternal.Unlock()
	})
}

// A computer's list outside herdr is taken only whole: a failed request (not
// a 200, a body that lists no sessions, a null in it, one page of more)
// leaves the last answer standing, kept and never acted on; an empty list is
// an answer; an offline computer keeps its last answer; one no longer paired
// is forgotten. A resting thread that takes messages (live false, can_send
// true) is fresh.
func TestRemoteExternalKeepsLastCompleteAnswer(t *testing.T) {
	var answer atomic.Value
	answer.Store("ok")
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		row := map[string]any{"id": "cx-1", "kind": "codex", "session": "s1", "live": false, "can_send": true, "via": "bg"}
		switch answer.Load() {
		case "ok":
			writeJSON(w, http.StatusOK, map[string]any{
				"sessions": []map[string]any{row},
				"sources":  map[string]any{"": map[string]string{sourceTerminal: sampleFresh}},
			})
		case "error":
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "节点出错了"})
		case "body":
			writeJSON(w, http.StatusOK, map[string]any{"error": "no list"})
		case "null":
			writeJSON(w, http.StatusOK, map[string]any{"sessions": []any{row, nil}})
		case "page":
			writeJSON(w, http.StatusOK, map[string]any{"sessions": []any{}, "has_more": true})
		case "empty":
			writeJSON(w, http.StatusOK, map[string]any{"sessions": []any{}})
		}
	}))
	t.Cleanup(node.Close)
	const id = "ext-sources-node"
	dir := t.TempDir()
	s := &Server{herdr: newHerdr(filepath.Join(dir, "herdr.sock"), "hub", dir), home: dir}
	s.herdr.attach(&Machine{ID: id, Name: id, Online: true, client: projectDirTestClient(node)})
	forgetRemoteExternal(t, id)
	online, offline := Machine{ID: id, Online: true}, Machine{ID: id}
	check := func(step string, m Machine, n int, asked, terminal string) []*External {
		t.Helper()
		list, src := s.remoteExternalView(m)
		if len(list) != n || src[sourceNode] != asked || src[sourceTerminal] != terminal {
			t.Fatalf("%s: %d listed, sources %v; want %d, node %s, terminal %q", step, len(list), src, n, asked, terminal)
		}
		return list
	}

	list := check("first answer", online, 1, sampleFresh, sampleFresh)
	if e := list[0]; e.ID != join("cx-1", id) || e.Machine != id || e.Live || !e.CanSend || e.Via != "bg" || e.Stale {
		t.Fatalf("resting but sendable: %+v", e)
	}
	if got, _ := remoteExternal.get(id); len(got) != 1 {
		t.Fatal("a current answer is there to act on")
	}
	for _, a := range []string{"error", "body", "null", "page"} {
		answer.Store(a)
		if s.refreshRemoteExternal(online) != nil {
			t.Fatalf("%s: no complete answer, nothing to act on", a)
		}
		check(a, online, 1, sampleKept, sampleKept)
		if got, _ := remoteExternal.get(id); got != nil {
			t.Fatalf("%s: a stale answer is not acted on", a)
		}
	}
	answer.Store("empty")
	if got := s.refreshRemoteExternal(online); got == nil || len(got) != 0 {
		t.Fatalf("an empty list is an answer: %v", got)
	}
	check("empty", online, 0, sampleFresh, "")
	check("offline", offline, 0, sampleKept, "")
	remoteExternal.Lock()
	paired := map[string]bool{}
	for k := range remoteExternal.m {
		paired[k] = k != id
	}
	remoteExternal.Unlock()
	remoteExternal.prune(paired)
	check("unpaired", offline, 0, sampleNone, "")
}

// The hub's list marks, on its copies, each session no source confirms now,
// and says by machine and source how current it is: a machine not read whole
// is no news of what it doesn't list, one no longer paired is.
func TestHubExternalViewMarksStale(t *testing.T) {
	var fail atomic.Bool
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"sessions": []map[string]any{{"id": "cx-2", "kind": "codex", "session": "s2", "can_send": true, "via": "bg"}}})
	}))
	t.Cleanup(node.Close)
	const id = "ext-sources-hub"
	h := newTestAPIHub(t, "hub")
	externalCache.Lock()
	externalCache.snapshot.Store(&externalSnapshot{at: time.Now(), list: []*External{}, sources: map[string]string{sourceTerminal: sampleFresh}})
	externalCache.Unlock()
	t.Cleanup(forgetExternalSessions)
	noHerdr := func(context.Context) (net.Conn, error) { return nil, errors.New("no herdr in this test") }
	h.srv.herdr.attach(&Machine{ID: id, Name: id, Online: true, conn: &herdrConn{dial: noHerdr}, client: projectDirTestClient(node)})
	forgetRemoteExternal(t, id)
	view := func() (*External, sessionSources) {
		t.Helper()
		list, src := h.srv.hubExternalView()
		for _, e := range list {
			if e.ID == join("cx-2", id) {
				return e, src
			}
		}
		return nil, src
	}

	e, src := view()
	if e == nil || e.Stale || src[id][sourceNode] != sampleFresh || !src.whole(id, "codex") || !src.whole("", "codex") {
		t.Fatalf("read whole: %+v %v", e, src)
	}
	fail.Store(true)
	h.srv.refreshRemoteExternal(Machine{ID: id, Online: true})
	e, src = view()
	if e == nil || !e.Stale || !e.CanSend || src[id][sourceNode] != sampleKept || src.whole(id, "codex") || !src.whole("gone", "codex") {
		t.Fatalf("its node unread: %+v %v", e, src)
	}
}

// A session whose node can't be read keeps its off-duty clock and record as
// the last full answer left them: idle 29 minutes it is on duty, its node
// down at 31 still on, back at 32 off. The hub's own pass (watchExternal)
// moves the clock, with no page reading; a read moves nothing.
func TestStaleExternalClockHolds(t *testing.T) {
	const id, session = "ext-clock-node", "11111111-2222-3333-4444-555555555555"
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	var down atomic.Bool
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"sessions": []map[string]any{{"id": "claude-9", "kind": "claude", "session": session, "updated": t0}}})
	}))
	t.Cleanup(node.Close)
	h := newTestAPIHub(t, "hub")
	var clock atomic.Int64
	clock.Store(t0.UnixNano())
	h.srv.sup.nowFn = func() time.Time { return time.Unix(0, clock.Load()) }
	externalCache.Lock()
	externalCache.snapshot.Store(&externalSnapshot{at: time.Now(), list: []*External{}, sources: map[string]string{sourceTerminal: sampleFresh}})
	externalCache.Unlock()
	t.Cleanup(forgetExternalSessions)
	noHerdr := func(context.Context) (net.Conn, error) { return nil, errors.New("no herdr in this test") }
	h.srv.herdr.attach(&Machine{ID: id, Name: id, Online: true, conn: &herdrConn{dial: noHerdr}, client: projectDirTestClient(node)})
	forgetRemoteExternal(t, id)

	stored := func() paneDuty {
		h.srv.seen.mu.Lock()
		defer h.srv.seen.mu.Unlock()
		return h.srv.seen.duty["x:"+join("claude-9", id)]
	}
	sid := ""
	for _, step := range []struct {
		at   time.Duration
		down bool
		duty string
	}{{29 * time.Minute, false, "on"}, {31 * time.Minute, true, "on"}, {32 * time.Minute, false, "off"}} {
		clock.Store(t0.Add(step.at).UnixNano())
		down.Store(step.down)
		h.srv.refreshRemoteExternal(Machine{ID: id, Online: true})
		h.srv.watchExternal()
		kept := stored()
		list, _ := h.srv.hubExternalView()
		if got := stored(); got != kept {
			t.Fatalf("at %v: a read moved the clock to %+v from %+v", step.at, got, kept)
		}
		var e *External
		for _, x := range list {
			if x.ID == join("claude-9", id) {
				e = x
			}
		}
		if e == nil || e.Stale != step.down || e.Duty != step.duty {
			t.Fatalf("at %v: %+v; want stale %v, duty %s", step.at, e, step.down, step.duty)
		}
		if sid == "" {
			sid = e.SID
		}
		if sid == "" || e.SID != sid {
			t.Fatalf("at %v: record %q, want the one it had (%q)", step.at, e.SID, sid)
		}
	}
	if !stored().Off {
		t.Fatalf("the pass alone puts it off duty: %+v", stored())
	}
}

// A read shows a clock as the next sample keeps it and moves none: a session
// first listed long settled reads off at once, one just settled counts down
// from its end, and neither is recorded; only the sample (observeExternal)
// keeps them, and puts one off when due with nothing read in between.
func TestExternalDutyReadMovesNothing(t *testing.T) {
	t.Parallel()
	var sp seenPanes
	t0, m := time.Now(), time.Minute
	list := []*External{
		{ID: "cx-old", Kind: "codex", Updated: t0.Add(-2 * time.Hour)},
		{ID: "cx-new", Kind: "codex", Updated: t0},
	}
	shown := func(d paneDuty) string { duty, _, _ := d.shown(offDutyMin); return duty }
	if got := sp.externalDuties(list, t0); shown(got[0]) != "off" || shown(got[1]) != "on" || !got[1].Since.Equal(t0) || len(sp.duty) != 0 {
		t.Fatalf("first read: %+v, clocks %v", got, sp.duty)
	}
	sp.observeExternal(list, t0)
	kept := maps.Clone(sp.duty)
	if got := sp.externalDuties(list, t0.Add(31*m)); shown(got[1]) != "off" || !maps.Equal(sp.duty, kept) {
		t.Fatalf("read past due: %+v, clocks %v, want off shown and %v kept", got, sp.duty, kept)
	}
	sp.observeExternal(list, t0.Add(31*m))
	if !sp.duty["x:cx-new"].Off {
		t.Fatalf("the sample alone puts it off: %+v", sp.duty)
	}
}

// A countdown a read shows ahead of the hub's own pass (a session just listed,
// or a round ended since the pass) can be viewed, clocked out of and undone at
// once, judged by the sample the read came from, and the next pass keeps what
// that did. A page's countdown of an earlier round, of a session working
// again, or one only a stale sample or a node's failed copy would back is
// refused, as is a view or early clock-out of a clock kept before its sample
// went stale (its undo is not). No node is asked: the samples are the caches
// as they stand.
func TestExternalDutyActsBeforeThePass(t *testing.T) {
	h := newTestAPIHub(t, "hub")
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	m, sec := time.Minute, time.Second
	var clock atomic.Int64
	h.srv.sup.nowFn = func() time.Time { return time.Unix(0, clock.Load()) }
	set := func(d time.Duration) { clock.Store(t0.Add(d).UnixNano()) }
	sample := func(list ...*External) {
		externalCache.Lock()
		externalCache.snapshot.Store(&externalSnapshot{at: time.Now(), list: list, sources: map[string]string{sourceTerminal: sampleFresh}})
		externalCache.Unlock()
	}
	t.Cleanup(forgetExternalSessions)
	stamp := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	post := func(why, path, body string, want int) (res struct{ Early, Away time.Time }) {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		if path == "/api/viewing" {
			h.srv.viewingPane(rec, req)
		} else {
			h.srv.offDuty(rec, req)
		}
		if rec.Code != want {
			t.Fatalf("%s: POST %s %s = %d %s, want %d", why, path, body, rec.Code, rec.Body, want)
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		return res
	}
	out := func(why, id string, since time.Time, want int) time.Time {
		t.Helper()
		return post(why, "/api/off-duty", `{"pane":"x:`+id+`","since":`+stamp(since)+`}`, want).Early
	}
	shown := func(id string) (string, *time.Time) {
		t.Helper()
		list, _ := h.srv.hubExternalView()
		for _, e := range list {
			if e.ID == id {
				return e.Duty, e.Away
			}
		}
		t.Fatalf("%s not listed", id)
		return "", nil
	}
	settled := func(id string) *External { return &External{ID: id, Kind: "codex", App: appCodex, Ended: t0} }

	a, b, c := settled("cx-a"), settled("cx-b"), settled("cx-c")
	sample(a, b, c)
	set(m)
	if duty, away := shown("cx-b"); duty != "on" || away == nil || !away.Equal(t0) || len(h.srv.seen.duty) != 0 {
		t.Fatalf("a read shows the countdown from its end and keeps none: %s %v %v", duty, away, h.srv.seen.duty)
	}
	if away := post("a view before the pass", "/api/viewing", `{"pane":"x:cx-a"}`, 200).Away; !away.Equal(t0.Add(m)) {
		t.Fatalf("a view before the pass holds it from now: %v", away)
	}
	early := out("a clock-out before the pass", "cx-b", t0, 200)
	set(m + sec)
	post("its undo", "/api/off-duty", `{"pane":"x:cx-b","undo":`+stamp(early)+`}`, 200)
	out("out again", "cx-b", t0, 200)
	set(m + 10*sec)
	h.srv.watchExternal()
	if duty, _ := shown("cx-b"); duty != "off" {
		t.Fatalf("the next pass undid the clock-out: %s", duty)
	}
	if _, away := shown("cx-a"); away == nil || !away.Equal(t0.Add(m)) {
		t.Fatalf("the next pass dropped the view: %v", away)
	}

	set(6 * m)
	a.Ended = t0.Add(5 * m)
	c.Live, c.Status = true, workerStatusWorking
	d := settled("cx-d")
	d.Stale = true
	sample(a, b, c, d)
	out("the countdown of the round before", "cx-a", t0.Add(m), 409)
	out("a round ended since the pass", "cx-a", t0.Add(5*m), 200)
	out("working again", "cx-c", t0, 409)
	out("only a stale sample", "cx-d", t0, 409)

	// A clock kept while its sample was fresh stands once that sample is known
	// stale: no early clock-out or view moves it; an undo still may.
	f := settled("cx-f")
	sample(a, b, c, d, f)
	since := post("a view while fresh", "/api/viewing", `{"pane":"x:cx-f"}`, 200).Away
	early = out("out while fresh", "cx-f", since, 200)
	f.Stale = true
	set(6*m + sec)
	post("its undo on a stale sample", "/api/off-duty", `{"pane":"x:cx-f","undo":`+stamp(early)+`}`, 200)
	out("out on a stale sample", "cx-f", since, 409)
	if away := post("a view on a stale sample", "/api/viewing", `{"pane":"x:cx-f"}`, 200).Away; !away.IsZero() || !h.srv.seen.duty["x:cx-f"].Since.Equal(since) {
		t.Fatalf("a stale sample moved the clock: away %v, %+v", away, h.srv.seen.duty["x:cx-f"])
	}

	const node = "ext-adopt-node"
	forgetRemoteExternal(t, node)
	h.srv.herdr.attach(&Machine{ID: node, Name: node, Online: true})
	r1, r2 := settled(join("cx-r1", node)), settled(join("cx-r2", node))
	r1.Machine, r2.Machine = node, node
	remoteExternal.Lock()
	remoteExternal.m[node] = &remoteList{at: time.Now(), tried: time.Now(), list: []*External{r1, r2}}
	remoteExternal.Unlock()
	out("a node's current copy", r1.ID, t0, 200)
	remoteExternal.Lock()
	remoteExternal.m[node].failed = true
	remoteExternal.Unlock()
	out("a node's failed copy", r2.ID, t0, 409)
}

// An app's index that can't be read says nothing of its conversations: the
// rows it gave last stand, stale, and are listed so; with none before, the
// index is unknown.
func TestDesktopIndexFailureKeepsLastRows(t *testing.T) {
	s, home := historyServer(t)
	desktopCache.Lock()
	at, rows, app, sources := desktopCache.at, desktopCache.rows, desktopCache.app, desktopCache.sources
	desktopCache.rows, desktopCache.sources = nil, nil
	desktopCache.Unlock()
	t.Cleanup(func() {
		desktopCache.Lock()
		desktopCache.at, desktopCache.rows, desktopCache.app, desktopCache.sources = at, rows, app, sources
		desktopCache.Unlock()
	})
	db, err := sql.Open("sqlite", filepath.Join(home, "state_5.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	for _, q := range []string{
		`CREATE TABLE threads(id TEXT, name TEXT, title TEXT, first_user_message TEXT, cwd TEXT, rollout_path TEXT,
			created_at INTEGER, created_at_ms INTEGER, updated_at INTEGER, updated_at_ms INTEGER, originator TEXT, archived INTEGER, source TEXT)`,
		fmt.Sprintf(`INSERT INTO threads VALUES('t1','','','hello','/w','',%d,%d,%d,%d,'',0,'vscode')`, now.Unix(), now.UnixMilli(), now.Unix(), now.UnixMilli()),
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	read := func() (*desktopRow, string) {
		t.Helper()
		forgetDesktopRows()
		rows, _ := s.desktopRows()
		desktopCache.Lock()
		src := desktopCache.sources[sourceCodexApp]
		desktopCache.Unlock()
		for i := range rows {
			if rows[i].id == "cx-t1" {
				return &rows[i], src
			}
		}
		return nil, src
	}

	if d, src := read(); d == nil || d.stale || src != sampleFresh {
		t.Fatalf("read whole: %+v %s", d, src)
	}
	if _, err := db.Exec(`DROP TABLE threads`); err != nil {
		t.Fatal(err)
	}
	if d, src := read(); d == nil || !d.stale || src != sampleKept {
		t.Fatalf("unread: the last rows stand, stale: %+v %s", d, src)
	}
	var listed *External
	for _, e := range s.desktopSessions(nil, map[string]bool{}, time.Now()) {
		if e.ID == "cx-t1" {
			listed = e
		}
	}
	if listed == nil || !listed.Stale {
		t.Fatalf("listed from a stale row: %+v", listed)
	}
	desktopCache.Lock()
	desktopCache.rows, desktopCache.sources = nil, nil
	desktopCache.Unlock()
	if d, src := read(); d != nil || src != sampleNone {
		t.Fatalf("unread, never read before: %+v %s", d, src)
	}
}
