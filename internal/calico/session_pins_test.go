package calico

import (
	"net/http"
	"slices"
	"testing"
	"time"
)

func TestSessionPins(t *testing.T) {
	h := newTestAPIHub(t, "pin")
	setupTCCGuardTest(t)
	isolateHistory(t)
	const id = "019b0000-1111-4222-8333-444444444451"
	now := time.Now().Truncate(time.Second)
	e := &Ended{ID: "h1", Kind: "codex", Session: id, Title: "old", Ended: now, CalicoBorn: true}
	history.Lock()
	history.list, history.loaded = []*Ended{e}, true
	history.Unlock()
	pin := func(on bool, machine string, want int) {
		t.Helper()
		resp, raw := h.doOwner(http.MethodPost, "/api/super/session-pin", map[string]any{"kind": "codex", "session": id, "machine": machine, "pinned": on})
		if resp.StatusCode != want {
			t.Fatalf("pin=%v: %d %s", on, resp.StatusCode, raw)
		}
	}
	pin(true, "other", 404)
	pin(true, "", 200)
	pin(true, "", 200)
	history.Lock()
	history.list = nil
	history.Unlock()
	rows, _, _, _, err := h.srv.projectSessionRows(t.Context())
	if err != nil || !slices.ContainsFunc(rows, func(r projectSessionRow) bool { return r.key() == e.key() && r.Title == e.Title && !r.Archived }) {
		t.Fatalf("lost unlisted pin: %v %v", rows, err)
	}
	var sp seenPanes
	sp.attachDB(h.srv.sup.db)
	if !slices.Equal(sp.sessionPins(), []sessionKey{e.key()}) {
		t.Fatal(sp.sessionPins())
	}
	v := &AgentView{Kind: "codex", Session: id, PaneID: "a", life: &paneLife{fg: workerStatusIdle, duty: true}}
	sp.duty["a"] = paneDuty{Active: now, Since: now, Off: true}
	tick := func(at time.Time) paneDuty {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		r, _ := sp.lifeLocked(v, false, true, at, at)
		return r.duty
	}
	x := &External{ID: "b", Kind: "codex", Session: id, Updated: now}
	outside := func(at time.Time) paneDuty { return sp.observeExternal([]*External{x}, at)[0] }
	later := now.Add(24 * time.Hour)
	for _, d := range []paneDuty{tick(now), tick(later), outside(later)} {
		if d.Off || !d.Since.IsZero() {
			t.Fatalf("pinned clock %+v", d)
		}
	}
	pin(false, "", 200)
	sp.attachDB(h.srv.sup.db)
	if d := sp.externalDuties([]*External{x}, later.Add(-time.Second))[0]; !d.Since.IsZero() {
		t.Fatalf("offered a moving deadline before sampling: %+v", d)
	}
	for _, d := range []paneDuty{tick(later), outside(later)} {
		if d.Off || !d.Since.Equal(later) {
			t.Fatalf("unpin clock %+v", d)
		}
	}
	if !tick(later.Add(offDutyMin)).Off || !outside(later.Add(offDutyMin)).Off {
		t.Fatal("did not go off duty again")
	}
}
