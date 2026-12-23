package calico

import (
	"net/http"
	"testing"
	"time"
)

// The settings say how long a settled session waits before it goes off duty,
// countdowns under way included; one already off stays off. A side chat waits
// 30 minutes from its answer whatever they say, read or not, and then may go
// to history.
func TestOffDutyWait(t *testing.T) {
	sp, db, call := newPendingTestEnv(t)
	now := time.Now()
	t0, m := now, time.Minute
	sp.nowFn = func() time.Time { return now }
	s := sp.s
	s.herdr = newHerdr("", "local", t.TempDir())
	s.seen.attachDB(db)
	kind, born := "claude", map[string]string{"me:p1": workerStatusIdle, "side:p1": workerStatusDone}
	for p := range born {
		s.herdr.SetBorn(p, true)
	}
	var prev *PaneState
	pass := func(at time.Duration) (mine, side AgentView) {
		now = t0.Add(at)
		st := PaneState{OK: true}
		for _, p := range []string{"me:p1", "side:p1"} {
			v := AgentView{PaneID: p, WorkspaceID: p, IsAgent: true, Kind: kind, Session: p, Foreground: born[p]}
			if p == "side:p1" {
				v.ForkedFrom = &ForkOrigin{Side: "why?"}
			}
			v.life = &paneLife{fg: born[p], duty: true, side: v.sideChat(), first: true, term: "t", fresh: true}
			st.Agents = append(st.Agents, v)
		}
		s.advanceLifecycle(&st, prev, now)
		prev = &st
		return st.Agents[0], st.Agents[1]
	}
	set := func(minutes, want int) {
		t.Helper()
		if rec := call(http.MethodPatch, "/api/super/settings", map[string]any{"off_duty_minutes": minutes}); rec.Code != want {
			t.Fatalf("off_duty_minutes=%d: %d %s, want %d", minutes, rec.Code, rec.Body, want)
		}
	}
	until := func(why string, a AgentView, want time.Duration) {
		t.Helper()
		if a.Duty != "on" || a.OffAt == nil || !a.OffAt.Equal(t0.Add(want)) {
			t.Fatalf("%s: duty=%s off_at=%v, want on until %v", why, a.Duty, a.OffAt, t0.Add(want))
		}
	}

	mine, side := pass(0)
	until("by default", mine, 30*m)
	until("a side chat's unread answer", side, 30*m)
	for _, bad := range []int{-30, 15, 40, 1455} {
		set(bad, 400)
	}
	set(1440, 200)
	mine, _ = pass(m)
	until("24 hours", mine, 24*60*m)
	set(120, 200)
	mine, side = pass(2 * m)
	until("2 hours, on the same countdown", mine, 120*m)
	until("a side chat all the same", side, 30*m)

	mine, side = pass(31 * m)
	until("past 30 minutes", mine, 120*m)
	if side.Duty != "off" || side.Status != workerStatusDone {
		t.Fatalf("a side chat 31 minutes after its answer: %s, duty %s", side.Status, side.Duty)
	}
	prevs := map[string]*endingSeen{"me:p1": {}, "side:p1": {}}
	if a, ok := s.offDutyRelease(*prev, prevs, nil, now); !ok || a.PaneID != "side:p1" {
		t.Fatalf("to history goes %q %v, want the side chat", a.PaneID, ok)
	}

	set(30, 200)
	if mine, _ = pass(32 * m); mine.Duty != "off" {
		t.Fatalf("back to 30 minutes, 32 in: duty %s", mine.Duty)
	}
	set(120, 200)
	if mine, _ = pass(33 * m); mine.Duty != "off" {
		t.Fatalf("a longer wait called it back: duty %s", mine.Duty)
	}
}
