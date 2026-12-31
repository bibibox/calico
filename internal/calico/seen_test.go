package calico

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// observeDuty moves pane's off-duty clock as a pass would on what it shows,
// with no background work, and returns it.
func (sp *seenPanes) observeDuty(pane, status string, errSeen bool, now time.Time) paneDuty {
	sp.mu.Lock()
	sp.ensureMapsLocked()
	old := sp.duty[pane]
	d := old.take(restOf(status, errSeen, false), now, sp.waitLocked(old))
	sp.setDutyLocked(pane, d)
	sp.unlockPersist(d != old)
	return d
}

// An own personal session's off-duty clock: news holds 上班喵, a settled one
// goes off duty 30 minutes after it settled or a tab last showed it, a tab
// still beating holds it, and the clock survives a Hub restart.
func TestPaneDutyClock(t *testing.T) {
	t.Parallel()
	db, err := openDB(filepath.Join(t.TempDir(), "calico.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()
	sp := &seenPanes{}
	sp.attachDB(db)
	t0, m := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC), time.Minute
	// wantActive < 0: no activity time yet.
	step := func(why, status string, errSeen bool, now time.Duration, wantOff bool, wantActive time.Duration) {
		t.Helper()
		d := sp.observeDuty("p", status, errSeen, t0.Add(now))
		off, active := d.Off, d.Active
		if got := active.Sub(t0); off != wantOff || (wantActive < 0) != active.IsZero() || (wantActive >= 0 && got != wantActive) {
			t.Fatalf("%s: off=%v active=%v (zero %v), want off=%v active=%v", why, off, got, active.IsZero(), wantOff, wantActive)
		}
	}
	beat := func(from, to time.Duration) {
		for d := from; d <= to; d += m {
			sp.view("p", t0.Add(d), false)
		}
	}

	step("working", "working", false, 0, false, -1)
	step("finished, nobody looking", "idle", false, 10*m, false, 10*m)
	step("29 minutes later", "idle", false, 39*m, false, 10*m)
	step("30 minutes later", "idle", false, 40*m, true, 10*m)
	beat(41*m, 46*m)
	step("only looking at it off duty", "idle", false, 120*m, true, 10*m)
	step("unknown keeps the clock", "unknown", false, 121*m, true, 10*m)

	step("a new round clears it", "working", false, 200*m, false, -1)
	beat(201*m, 209*m)
	step("finished in front of you", "idle", false, 210*m, false, 210*m)
	beat(211*m, 300*m)
	step("an hour and a half in front of you", "idle", false, 300*m, false, 210*m)
	beat(301*m, 301*m) // left
	step("29 minutes after leaving", "idle", false, 330*m, false, 210*m)
	step("30 minutes after leaving", "idle", false, 331*m, true, 210*m)

	step("new round", "working", false, 400*m, false, -1)
	step("unread done holds 上班喵", "done", false, 401*m, false, 401*m)
	step("hours later", "done", false, 700*m, false, 401*m)
	step("read it", "idle", false, 701*m, false, 401*m)
	beat(702*m, 705*m) // then the tab dies without a word
	step("29 minutes after its last beat", "idle", false, 734*m, false, 401*m)
	step("off 30 minutes after it", "idle", false, 735*m, true, 401*m)

	step("unseen error holds 上班喵", "error", false, 800*m, false, 800*m)
	step("hours later", "error", false, 1000*m, false, 800*m)
	step("error seen settles", "error", true, 1001*m, false, 800*m)
	sp = &seenPanes{} // Hub restart mid-buffer
	sp.attachDB(db)
	step("restart keeps the clock", "error", true, 1030*m, false, 800*m)
	step("off on time", "error", true, 1031*m, true, 800*m)
	sp = &seenPanes{}
	sp.attachDB(db)
	step("restart keeps it off", "idle", false, 1032*m, true, 800*m)

	sp.forgetDuty(func(p string) bool { return p != "p" })
	step("a reused or untracked settled pane counts from first sight", "idle", false, 1100*m, false, 1100*m)
	step("then goes off on time", "idle", false, 1130*m, true, 1100*m)
}

// Reading an own session's news starts its countdown at once, so leaving right
// away with no state pass in between, then a Hub restart, still puts it off
// duty 30 minutes after the read; its birth, not a restart, dates the read
// watermarks, and a reused pane's new task holds its own news.
func TestPaneDutyReadAcrossQuickLeaveRestartAndReuse(t *testing.T) {
	for _, st := range []string{workerStatusDone, workerStatusError} {
		t.Run(st, func(t *testing.T) {
			sp, db, _ := newPendingTestEnv(t)
			t0 := time.Now()
			now := t0
			sp.nowFn = func() time.Time { return now }
			kind, name := "codex", "mine"
			snap := herdrSnapshot{at: t0, panes: []Pane{{ID: "me:p1", WorkspaceID: "me", Agent: &kind, AgentStatus: st}},
				agents: []Agent{{Name: &name, PaneID: "me:p1", WorkspaceID: "me", Agent: &kind}}}
			restart := func() *Server { // a fresh Server keeps only what is on disk
				s := &Server{sup: sp, herdr: newHerdr("", "local", t.TempDir())}
				s.seen.attachDB(db)
				loadAgentBorn(db, s.herdr)
				return s
			}
			s := restart()
			s.herdr.SetBorn("me:p1", true)
			check := func(why string, at time.Duration, status string, seen bool, duty string) {
				t.Helper()
				now = t0.Add(at)
				a := s.statePass(t.Context(), snap, false).Agents[0]
				if a.Status != status || a.Seen != seen || a.Duty != duty {
					t.Fatalf("%s: status=%s seen=%v duty=%s, want %s %v %s", why, a.Status, a.Seen, a.Duty, status, seen, duty)
				}
			}
			read, readSeen := st, true // a read error stays an error, seen
			if st == workerStatusDone {
				read, readSeen = workerStatusIdle, false
			}
			check("unread", 0, st, false, "on")
			now = t0.Add(5 * time.Minute)
			rec := httptest.NewRecorder()
			s.seenPane(rec, httptest.NewRequest(http.MethodPost, "/api/seen", bytes.NewBufferString(`{"pane":"me:p1"}`)))
			s = restart()
			check("29 minutes after the read, across a restart", 34*time.Minute, read, readSeen, "on")
			check("30 minutes after the read", 35*time.Minute, read, readSeen, "off")

			s.markStarted("me:p1")
			s.herdr.SetBorn("me:p1", true)
			check("a reused pane's new task", 36*time.Minute, st, false, "on")
		})
	}
}

// Only personal sessions this Hub started get a duty; external panes, its
// workers and its own system panes keep their behavior.
func TestPaneDutyOnlyForOwnPersonalSessions(t *testing.T) {
	sp, _, _ := newPendingTestEnv(t)
	s := sp.s
	s.herdr = newHerdr("", "local", t.TempDir())
	t0 := time.Now().Truncate(time.Second)
	now := t0
	sp.nowFn = func() time.Time { return now }
	kind, snap := "claude", herdrSnapshot{at: t0}
	for _, ws := range []string{"me", "ext", "wk", routerName} {
		name, pane := ws, ws+":p1"
		snap.panes = append(snap.panes, Pane{ID: pane, WorkspaceID: ws, Agent: &kind, AgentStatus: workerStatusIdle})
		snap.agents = append(snap.agents, Agent{Name: &name, PaneID: pane, WorkspaceID: ws, Agent: &kind})
		if ws != "ext" {
			s.herdr.SetBorn(pane, true)
		}
	}
	sp.mu.Lock()
	sp.st.Workers["wk"] = &Worker{Name: "wk", Kind: kind, PaneID: "wk:p1", WorkspaceID: "wk", Status: workerStatusIdle, CreatedAt: t0.Add(-time.Hour)}
	sp.mu.Unlock()
	check := func(why string, at time.Duration, want string) {
		t.Helper()
		now = t0.Add(at)
		got := map[string]string{}
		for _, a := range s.statePass(t.Context(), snap, false).Agents {
			got[a.PaneID] = a.Duty
			if a.PaneID == "me:p1" && (a.Updated == nil || !a.Updated.Equal(t0)) {
				t.Fatalf("%s: updated = %v, want when it was first seen settled", why, a.Updated)
			}
		}
		if w := map[string]string{"me:p1": want, "ext:p1": "", "wk:p1": "", routerName + ":p1": ""}; !maps.Equal(got, w) {
			t.Fatalf("%s: duty = %v, want %v", why, got, w)
		}
	}
	viewing := func(body string, wantCode int) {
		t.Helper()
		rec := httptest.NewRecorder()
		s.viewingPane(rec, httptest.NewRequest(http.MethodPost, "/api/viewing", bytes.NewBufferString(body)))
		if rec.Code != wantCode {
			t.Fatalf("POST /api/viewing %s = %d, want %d", body, rec.Code, wantCode)
		}
	}

	check("settled", 0, "on")
	now = t0.Add(5 * time.Minute)
	viewing(`{"pane":"me:p1"}`, 200)
	viewing(`{"pane":"ext:p1"}`, 200)
	viewing(`{}`, 400)
	now = t0.Add(6 * time.Minute)
	viewing(`{"pane":"me:p1"}`, 200) // left
	if len(s.seen.duty) != 1 {
		t.Fatalf("clocks = %v, want only the own personal session's", s.seen.duty)
	}
	check("29 minutes after leaving", 35*time.Minute, "on")
	check("30 minutes after leaving", 36*time.Minute, "off")

	// herdr reuses the pane id for a new Calico launch: it starts a fresh clock.
	s.markStarted("me:p1")
	s.herdr.SetBorn("me:p1", true)
	t0 = t0.Add(40 * time.Minute)
	check("a reused pane starts over", 0, "on")
}

// The state names a running countdown by its start and deadline, steady
// between passes. Clocking out early moves only that countdown of an own
// personal session and keeps its activity time across a restart. Its undo,
// within undoClockOutFor and ahead of the deadline, resumes the countdown; a
// stale page, a replay, a second or late undo, an earlier clock-out's undo, a
// passed deadline, a new round, a view or another session change nothing.
func TestPaneDutyClockOutEarly(t *testing.T) {
	sp, db, _ := newPendingTestEnv(t)
	t0 := time.Now()
	now, status := t0, workerStatusIdle
	sp.nowFn = func() time.Time { return now }
	kind, mine, ext := "codex", "mine", "ext"
	snap := func() herdrSnapshot {
		return herdrSnapshot{at: now, panes: []Pane{
			{ID: "me:p1", WorkspaceID: "me", Agent: &kind, AgentStatus: status},
			{ID: "ext:p1", WorkspaceID: "ext", Agent: &kind, AgentStatus: workerStatusIdle},
		}, agents: []Agent{
			{Name: &mine, PaneID: "me:p1", WorkspaceID: "me", Agent: &kind},
			{Name: &ext, PaneID: "ext:p1", WorkspaceID: "ext", Agent: &kind},
		}}
	}
	restart := func() *Server {
		s := &Server{sup: sp, herdr: newHerdr("", "local", t.TempDir())}
		s.seen.attachDB(db)
		loadAgentBorn(db, s.herdr)
		return s
	}
	s := restart()
	s.herdr.SetBorn("me:p1", true)
	m, sec := time.Minute, time.Second
	// away < 0: no countdown.
	check := func(why string, at time.Duration, duty string, away time.Duration) AgentView {
		t.Helper()
		now = t0.Add(at)
		var a AgentView
		for _, v := range s.statePass(t.Context(), snap(), false).Agents {
			if v.PaneID == "me:p1" {
				a = v
			} else if v.Away != nil || v.OffAt != nil {
				t.Fatalf("%s: %s has a countdown", why, v.PaneID)
			}
		}
		counting := a.Away != nil && a.OffAt != nil && a.Away.Equal(t0.Add(away)) && a.OffAt.Equal(t0.Add(away+30*m))
		if a.Duty != duty || (away >= 0 && !counting) || (away < 0 && (a.Away != nil || a.OffAt != nil)) {
			t.Fatalf("%s: duty=%s away=%v off_at=%v, want %s from %v", why, a.Duty, a.Away, a.OffAt, duty, away)
		}
		return a
	}
	// A zero undo clocks out from the countdown since names and returns the
	// clock-out's early; else it undoes the clock-out undo names.
	post := func(why string, at time.Duration, pane string, since time.Duration, undo time.Time, want int) time.Time {
		t.Helper()
		now = t0.Add(at)
		gen := sp.sseGeneration()
		req := map[string]any{"pane": pane, "since": t0.Add(since)}
		if !undo.IsZero() {
			req = map[string]any{"pane": pane, "undo": undo}
		}
		body, _ := json.Marshal(req)
		rec := httptest.NewRecorder()
		s.offDuty(rec, httptest.NewRequest(http.MethodPost, "/api/off-duty", bytes.NewReader(body)))
		var res struct{ Early time.Time }
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		if rec.Code != want || (want == 200) != (sp.sseGeneration() > gen) || (want == 200 && undo.IsZero()) != res.Early.Equal(now) {
			t.Fatalf("%s: POST /api/off-duty = %d %s (stream woken %v), want %d", why, rec.Code, rec.Body, sp.sseGeneration() > gen, want)
		}
		return res.Early
	}
	var none time.Time

	check("settled", 0, "on", 0)
	check("steady between passes", 5*m, "on", 0)
	post("a stale page", 6*m, "me:p1", -m, none, 409)
	post("a session this Hub did not start", 6*m, "ext:p1", 0, none, 409)
	a := post("clock out early", 6*m, "me:p1", 0, none, 200)
	post("replayed", 6*m+sec, "me:p1", 0, none, 409)
	s = restart()
	if v := check("off across a restart", 6*m+2*sec, "off", -1); v.Updated == nil || !v.Updated.Equal(t0) {
		t.Fatalf("updated = %v, want the activity time kept", v.Updated)
	}
	post("another session's undo", 6*m+3*sec, "ext:p1", 0, a, 409)
	post("undo", 6*m+3*sec, "me:p1", 0, a, 200)
	check("the same countdown resumes", 6*m+3*sec, "on", 0)
	post("a second undo", 6*m+4*sec, "me:p1", 0, a, 409)
	b := post("clock out again", 6*m+4*sec, "me:p1", 0, none, 200)
	post("the earlier clock-out's undo", 6*m+5*sec, "me:p1", 0, a, 409)
	post("an undo too late", 6*m+10*sec, "me:p1", 0, b, 409)
	check("stays off", 7*m, "off", -1)

	status = workerStatusWorking
	check("a new round", 20*m, "on", -1)
	status = workerStatusIdle
	check("settles with its own countdown", 21*m, "on", 21*m)
	post("the old round's clock-out", 22*m, "me:p1", 0, none, 409)
	c := post("this round's clock-out", 50*m+58*sec, "me:p1", 21*m, none, 200)
	post("an undo past the deadline", 51*m+sec, "me:p1", 0, c, 409)
	check("stays off past the deadline", 52*m, "off", -1)

	status = workerStatusWorking
	check("another round", 60*m, "on", -1)
	status = workerStatusIdle
	check("settles", 61*m, "on", 61*m)
	post("an old round's undo", 61*m+sec, "me:p1", 0, c, 409)
	s.seen.view("me:p1", t0.Add(62*m), false)
	post("a page from before a view", 62*m+sec, "me:p1", 61*m, none, 409)
	check("untouched", 62*m+sec, "on", 62*m)
	post("from the view's countdown", 62*m+2*sec, "me:p1", 62*m, none, 200)

	// The tab showing it gets from its beat the countdown it now runs, and
	// clocks out of that one with no state pass in between; off, it has none.
	viewing := func(at time.Duration) *time.Time {
		t.Helper()
		now = t0.Add(at)
		rec := httptest.NewRecorder()
		s.viewingPane(rec, httptest.NewRequest(http.MethodPost, "/api/viewing", bytes.NewReader([]byte(`{"pane":"me:p1"}`))))
		var res struct {
			Away  *time.Time `json:"away"`
			OffAt *time.Time `json:"off_at"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &res); rec.Code != 200 || err != nil || (res.Away == nil) != (res.OffAt == nil) ||
			res.Away != nil && !res.OffAt.Equal(res.Away.Add(30*m)) {
			t.Fatalf("POST /api/viewing at %v = %d %s", at, rec.Code, rec.Body)
		}
		return res.Away
	}
	status = workerStatusWorking
	check("one more round", 70*m, "on", -1)
	status = workerStatusIdle
	check("settles", 71*m, "on", 71*m)
	if away := viewing(72 * m); away == nil || !away.Equal(t0.Add(72*m)) {
		t.Fatalf("viewing names %v, want the countdown from now", away)
	}
	post("the page's countdown, older than the beat", 72*m+sec, "me:p1", 71*m, none, 409)
	post("the countdown the beat named", 72*m+sec, "me:p1", 72*m, none, 200)
	if away := viewing(72*m + 2*sec); away != nil {
		t.Fatalf("an off session names a countdown: %v", away)
	}
}

// A session outside herdr runs the same clock, from its round's end: one long
// settled is off at first sight, a newer write wakes it even when the round
// ran between two lists, opening it off duty leaves it there, a view holds
// it, and it clocks out early and back across a restart. A state pass keeps
// its clock; one no longer listed goes once due.
func TestExternalDutyClock(t *testing.T) {
	for _, c := range []struct {
		e    External
		busy bool
	}{
		{External{Live: true, Status: workerStatusWorking}, true},
		{External{Live: true, Status: workerStatusBlocked}, true},
		{External{Live: true}, true}, // a terminal that doesn't say
		{External{Live: true, Status: workerStatusIdle}, false},
		{External{}, false}, // a desktop conversation at rest
	} {
		if c.e.busy() != c.busy {
			t.Fatalf("%+v busy = %v, want %v", c.e, !c.busy, c.busy)
		}
	}

	sp, db, _ := newPendingTestEnv(t)
	t0 := time.Now()
	now := t0
	sp.nowFn = func() time.Time { return now }
	restart := func() *Server {
		s := &Server{sup: sp, herdr: newHerdr("", "local", t.TempDir())}
		s.seen.attachDB(db)
		return s
	}
	s := restart()
	m, sec := time.Minute, time.Second
	desk := &External{ID: "cx-1", Kind: "codex", App: appCodex, Live: true, Status: workerStatusWorking, Updated: t0}
	old := &External{ID: "cx-old", Kind: "codex", App: appCodex, Updated: t0.Add(-2 * time.Hour)}
	// away < 0: no countdown.
	check := func(why string, at time.Duration, duty string, away time.Duration) {
		t.Helper()
		now = t0.Add(at)
		got := s.seen.observeExternal([]*External{desk, old}, s.dutyNow())
		d, a, off := got[0].shown(offDutyMin)
		counting := a != nil && off != nil && a.Equal(t0.Add(away)) && off.Equal(t0.Add(away+30*m))
		if d != duty || (away >= 0 && !counting) || (away < 0 && (a != nil || off != nil)) {
			t.Fatalf("%s: duty=%s away=%v off_at=%v, want %s from %v", why, d, a, off, duty, away)
		}
		if d, _, _ := got[1].shown(offDutyMin); d != "off" {
			t.Fatalf("%s: a conversation settled hours ago is %s duty, want off from the start", why, d)
		}
	}
	post := func(path, body string, want int) time.Time {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		if path == "/api/viewing" {
			s.viewingPane(rec, req)
		} else {
			s.offDuty(rec, req)
		}
		var res struct{ Early time.Time }
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		if rec.Code != want {
			t.Fatalf("POST %s %s = %d %s, want %d", path, body, rec.Code, rec.Body, want)
		}
		return res.Early
	}
	stamp := func(d time.Duration) string { b, _ := json.Marshal(t0.Add(d)); return string(b) }

	check("its turn runs", 0, "on", -1)
	desk.Live, desk.Status, desk.Updated = false, "", t0.Add(2*m)
	check("counts down from the round's end, not the list", 5*m, "on", 2*m)
	check("29 minutes after it", 31*m, "on", 2*m)
	check("off 30 minutes after it", 32*m, "off", -1)
	now = t0.Add(40 * m)
	post("/api/viewing", `{"pane":"x:cx-1"}`, 200)
	check("opening it off duty leaves it there", 41*m, "off", -1)

	desk.Updated = t0.Add(50 * m)
	check("a round run between two lists wakes it", 51*m, "on", 50*m)
	now = t0.Add(60 * m)
	post("/api/viewing", `{"pane":"x:cx-1"}`, 200)
	check("a view holds it", 62*m, "on", 60*m)
	desk.Updated = t0.Add(50*m + 5*time.Millisecond) // its log's end has aged out; the file is a write after it
	check("a later write from before the view keeps the view", 63*m, "on", 60*m)
	s = restart()
	check("across a restart", 89*m, "on", 60*m)
	check("off 30 minutes after the view", 90*m, "off", -1)

	desk.Updated = t0.Add(100 * m)
	check("another round", 101*m, "on", 100*m)
	now = t0.Add(102 * m)
	post("/api/off-duty", `{"pane":"x:cx-1","since":`+stamp(99*m)+`}`, 409)
	post("/api/off-duty", `{"pane":"x:unlisted","since":`+stamp(100*m)+`}`, 409)
	early := post("/api/off-duty", `{"pane":"x:cx-1","since":`+stamp(100*m)+`}`, 200)
	check("clocked out early", 102*m+sec, "off", -1)
	now = t0.Add(102*m + 2*sec)
	b, _ := json.Marshal(early)
	post("/api/off-duty", `{"pane":"x:cx-1","undo":`+string(b)+`}`, 200)
	check("the undo resumes its countdown", 102*m+3*sec, "on", 100*m)

	s.statePass(t.Context(), herdrSnapshot{at: now}, true)
	if _, ok := s.seen.duty["x:cx-1"]; !ok {
		t.Fatalf("a state pass dropped the clock of a session outside herdr: %v", s.seen.duty)
	}
	s.seen.observeExternal(nil, t0.Add(110*m))
	if got := slices.Sorted(maps.Keys(s.seen.duty)); !slices.Equal(got, []string{"x:cx-1"}) {
		t.Fatalf("unlisted clocks = %v, want only the one not yet due", got)
	}
	s.seen.observeExternal(nil, t0.Add(130*m))
	if len(s.seen.duty) != 0 {
		t.Fatalf("unlisted clocks past due = %v, want none", s.seen.duty)
	}
}

func TestSeenPanes(t *testing.T) {
	t.Parallel()
	s := &Server{herdr: newHerdr("", "local", t.TempDir())}
	sp := &s.seen
	status := func(pane, status string) string { return takeIn(s, pane, status).Status }
	if got := status("p1", "done"); got != "done" {
		t.Fatalf("unseen done: %s", got)
	}
	time.Sleep(time.Millisecond)
	sp.mark("p1")
	if got := status("p1", "done"); got != "idle" {
		t.Fatalf("seen done: %s", got)
	}
	// It works again and finishes again: new news, not seen yet.
	status("p1", "working")
	time.Sleep(time.Millisecond)
	if got := status("p1", "done"); got != "done" {
		t.Fatalf("done again: %s", got)
	}
	// Open while it is still working: finishing after that is still news.
	status("p2", "working")
	sp.mark("p2")
	time.Sleep(time.Millisecond)
	if got := status("p2", "done"); got != "done" {
		t.Fatalf("seen before it finished: %s", got)
	}
}

func TestSeenPanesPersistenceAndErrorSeen(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "calico.db")
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()

	hub := func() *Server { // a fresh one keeps only what is on disk
		s := &Server{herdr: newHerdr("", "local", t.TempDir())}
		s.seen.attachDB(db)
		return s
	}
	errorSeen := func(s *Server, pane, status string) bool { return takeIn(s, pane, status).Seen }
	s := hub()
	sp := &s.seen

	if got := takeIn(s, "p-done", "done").Status; got != "done" {
		t.Fatalf("unseen done = %q, want done", got)
	}
	if errorSeen(s, "p-err", workerStatusError) {
		t.Fatal("unseen error should report seen=false")
	}
	time.Sleep(2 * time.Millisecond)
	sp.mark("p-done")
	sp.mark("p-err")

	if got := takeIn(s, "p-done", "done").Status; got != "idle" {
		t.Fatalf("seen done = %q, want idle", got)
	}
	if !errorSeen(s, "p-err", workerStatusError) {
		t.Fatal("seen error should report seen=true")
	}

	// Simulate Hub restart with a fresh seenPanes attached to the same SQLite DB.
	restarted := hub()
	if got := takeIn(restarted, "p-done", "done").Status; got != "idle" {
		t.Fatalf("after restart seen done = %q, want idle", got)
	}
	if !errorSeen(restarted, "p-err", workerStatusError) {
		t.Fatal("after restart seen error should remain seen=true")
	}
	// Retrying and failing again re-arms error seen=false.
	if errorSeen(restarted, "p-err", workerStatusWorking) {
		t.Fatal("working status must clear error seen")
	}
	time.Sleep(2 * time.Millisecond)
	if errorSeen(restarted, "p-err", workerStatusError) {
		t.Fatal("new error episode after working must report seen=false")
	}
}

func TestSeenPaneAndMarkReadWakeSSE(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "calico.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()
	st, err := loadState(db, dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	srv := &Server{}
	srv.seen.attachDB(db)
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp

	beforeSeenGen := sp.sseGeneration()
	req := httptest.NewRequest(http.MethodPost, "/api/seen", bytes.NewBufferString(`{"pane":"w1:p1"}`))
	rec := httptest.NewRecorder()
	srv.seenPane(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/seen status = %d, want 200", rec.Code)
	}
	if sp.sseGeneration() <= beforeSeenGen {
		t.Fatalf("POST /api/seen must bump SSE generation so other devices sync immediately")
	}

	beforeReadGen := sp.sseGeneration()
	got, changed, err := sp.MarkRead(t.Context(), chatReadReport{EntryID: "e42"})
	if err != nil || !changed || got.LastReadEntryID != "e42" {
		t.Fatalf("MarkRead(e42) = (%+v, %v, %v), want (e42, true, nil)", got, changed, err)
	}
	if sp.sseGeneration() <= beforeReadGen {
		t.Fatalf("MarkRead must bump SSE generation so other devices sync last_read_entry_id and topics[].unread")
	}
}

// A message you send a session dates it for 上班喵 in the state, across a restart.
func TestPaneSentAt(t *testing.T) {
	sp, _, _ := newPendingTestEnv(t)
	s := sp.s
	s.herdr = newHerdr("", "local", t.TempDir())
	db, err := openDB(filepath.Join(t.TempDir(), "calico.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()
	s.seen.attachDB(db)
	kind, name, t0 := "claude", "me", time.Now().Truncate(time.Second)
	snap := herdrSnapshot{at: t0,
		panes:  []Pane{{ID: "me:p1", WorkspaceID: "me", Agent: &kind, AgentStatus: workerStatusIdle}},
		agents: []Agent{{Name: &name, PaneID: "me:p1", WorkspaceID: "me", Agent: &kind}}}
	sentAt := func() *time.Time {
		return s.stateFromSnapshotWithPrune(t.Context(), snap, false).Agents[0].SentAt
	}
	if got := sentAt(); got != nil {
		t.Fatalf("sent_at before any message = %v, want none", got)
	}
	s.seen.noteSent("me:p1", t0)
	s.seen = seenPanes{} // the Hub restarts
	s.seen.attachDB(db)
	if got := sentAt(); got == nil || !got.Equal(t0) {
		t.Fatalf("sent_at after restart = %v, want %v", got, t0)
	}

	// A snapshot taken before the send but written after it must not undo it on disk.
	s.seen.mu.Lock()
	staleDB, stale, staleSeq := s.seen.snapshotDiskLocked()
	s.seen.mu.Unlock()
	s.seen.noteSent("me:p1", t0.Add(time.Minute))
	s.seen.noteSent("me:p1", t0.Add(30*time.Second)) // a slower, earlier send answering late
	s.seen.writeDisk(staleDB, stale, staleSeq)
	var reread seenPanes
	reread.attachDB(db)
	if got := reread.sentAt("me:p1"); !got.Equal(t0.Add(time.Minute)) {
		t.Fatalf("sent_at on disk = %v, want the newer send", got)
	}

	// A pane gone from a full list, or relaunched by Calico, starts over; one sent after the list was taken stays.
	s.seen.noteSent("gone:p1", t0)
	s.seen.noteSent("fresh:p1", t0.Add(time.Second))
	s.seen.noteSent("off:p1@mac", t0)       // on a computer not listed now
	snap.listed = map[string]bool{"": true} // a title refresh can change herdr's last list
	s.statePass(t.Context(), snap, true)
	if !s.seen.sentAt("gone:p1").IsZero() || s.seen.sentAt("fresh:p1").IsZero() || s.seen.sentAt("me:p1").IsZero() || s.seen.sentAt("off:p1@mac").IsZero() {
		t.Fatalf("after pruning: sent = %v", s.seen.sent)
	}
	s.markStarted("me:p1@mac") // the same pane id on another computer
	if s.seen.sentAt("me:p1").IsZero() {
		t.Fatal("a launch on another computer forgot this one's send time")
	}
	s.markStarted("me:p1")
	if got := sentAt(); got != nil {
		t.Fatalf("sent_at of a relaunched pane = %v, want none", got)
	}
}

// A prompt the hub forwards to another computer dates that pane here, by its
// hub id, once the node took it.
func TestForwardedPromptSentAt(t *testing.T) {
	h := newHerdr("/nonexistent.sock", "hub", t.TempDir())
	srv := &Server{herdr: h}
	code := http.StatusConflict
	h.attach(&Machine{ID: "mac", Name: "mac", Online: true, client: &http.Client{Transport: updateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/agents/w1:p1/prompt" {
			t.Errorf("node got %s", r.URL.Path)
		}
		return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})}})
	mux := http.NewServeMux()
	mux.Handle("POST /api/agents/{target}/prompt", srv.routed(srv.promptAgent))
	post := func() {
		mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/agents/w1:p1@mac/prompt", strings.NewReader(`{"text":"hi"}`)))
	}
	if post(); !srv.seen.sentAt("w1:p1@mac").IsZero() {
		t.Fatal("a prompt the node refused dates the pane")
	}
	code = http.StatusOK
	if post(); srv.seen.sentAt("w1:p1@mac").IsZero() {
		t.Fatalf("a forwarded prompt leaves the pane undated: %v", srv.seen.sent)
	}
}

// A pane Calico did not start keeps the time it was first listed across a Hub
// restart; another terminal under the same pane id is a new session. A read
// (/api/state) shows both as the broadcaster's next pass keeps them, and
// keeps, drops or forgets nothing itself.
func TestPaneFirstSeenAcrossRestartAndReuse(t *testing.T) {
	sp, _, _ := newPendingTestEnv(t)
	s := sp.s
	s.herdr = newHerdr("", "local", t.TempDir())
	db, err := openDB(filepath.Join(t.TempDir(), "calico.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()
	s.seen.attachDB(db)
	t0 := time.Now().Truncate(time.Second)
	now := t0
	sp.nowFn = func() time.Time { return now }
	kind, name := "codex", "tui"
	list := func(term string) herdrSnapshot {
		return herdrSnapshot{at: now,
			panes:  []Pane{{ID: "w7:p1", WorkspaceID: "w7", Agent: &kind, AgentStatus: workerStatusIdle, TerminalID: term}},
			agents: []Agent{{Name: &name, PaneID: "w7:p1", WorkspaceID: "w7", Agent: &kind}}}
	}
	state := func(term string) AgentView { return s.statePass(t.Context(), list(term), true).Agents[0] }
	read := func(term string) AgentView {
		return s.stateFromSnapshotWithPrune(t.Context(), list(term), true).Agents[0]
	}
	kept := func() (uint64, paneSight, time.Time) {
		s.seen.mu.Lock()
		defer s.seen.mu.Unlock()
		return s.seen.seq, s.seen.first["w7:p1"], s.seen.sent["w7:p1"]
	}
	seq0, _, _ := kept()
	if a := read("term_a"); a.CreatedAt == nil || !a.CreatedAt.Equal(t0) {
		t.Fatalf("a cold read: created_at = %v, want now", a.CreatedAt)
	}
	if seq, f, _ := kept(); seq != seq0 || f != (paneSight{}) {
		t.Fatalf("a cold read kept %+v (%d snapshots, want %d)", f, seq, seq0)
	}
	if a := state("term_a"); a.CreatedAt == nil || !a.CreatedAt.Equal(t0) {
		t.Fatalf("created_at = %v, want when first listed", a.CreatedAt)
	}
	s.seen.noteSent("w7:p1", t0.Add(time.Minute))

	now = t0.Add(time.Hour)
	s.seen = seenPanes{} // the Hub restarts
	s.seen.attachDB(db)
	if a := state("term_a"); a.CreatedAt == nil || !a.CreatedAt.Equal(t0) || a.SentAt == nil {
		t.Fatalf("after restart: created_at = %v, sent_at = %v, want both kept", a.CreatedAt, a.SentAt)
	}
	stale := herdrSnapshot{at: now,
		panes:  []Pane{{ID: "w7:p1", WorkspaceID: "w7", Agent: &kind, AgentStatus: workerStatusIdle, TerminalID: "term_old"}},
		agents: []Agent{{Name: &name, PaneID: "w7:p1", WorkspaceID: "w7", Agent: &kind}}}
	if a := s.stateFromSnapshotWithPrune(t.Context(), stale, false).Agents[0]; a.CreatedAt == nil || !a.CreatedAt.Equal(t0) || a.SentAt == nil {
		t.Fatalf("a cached older list: created_at = %v, sent_at = %v, want both kept", a.CreatedAt, a.SentAt)
	}
	seq, f, sent := kept()
	if a := read("term_b"); a.CreatedAt == nil || !a.CreatedAt.Equal(now) || a.SentAt != nil {
		t.Fatalf("a read of a new terminal: created_at = %v, sent_at = %v, want a fresh start shown", a.CreatedAt, a.SentAt)
	}
	if seq2, f2, sent2 := kept(); seq2 != seq || f2 != f || !sent2.Equal(sent) {
		t.Fatalf("a read of a new terminal kept %+v, sent %v (%d snapshots); want %+v, %v (%d)", f2, sent2, seq2, f, sent, seq)
	}
	if a := state("term_b"); a.CreatedAt == nil || !a.CreatedAt.Equal(now) || a.SentAt != nil {
		t.Fatalf("new terminal: created_at = %v, sent_at = %v, want a fresh start", a.CreatedAt, a.SentAt)
	}

	// A cached list naming the old terminal right after a relaunch must not
	// let the next fresh one drop what was sent in between.
	s.markStarted("w7:p1")
	s.statePass(t.Context(), stale, false)
	s.seen.noteSent("w7:p1", now)
	if a := state("term_b"); a.SentAt == nil {
		t.Fatal("a cached list right after a relaunch let the next fresh one drop the new session's send time")
	}

	// A list without the pane: only the pass forgets it.
	gone := herdrSnapshot{at: now, listed: map[string]bool{"": true}}
	s.stateFromSnapshotWithPrune(t.Context(), gone, true)
	if _, f, sent := kept(); f == (paneSight{}) || sent.IsZero() {
		t.Fatalf("a read of a list without the pane forgot it: %+v, sent %v", f, sent)
	}
	s.statePass(t.Context(), gone, true)
	if _, f, sent := kept(); f != (paneSight{}) || !sent.IsZero() {
		t.Fatalf("the pass kept a gone pane's first listing %+v or send time %v", f, sent)
	}
}
