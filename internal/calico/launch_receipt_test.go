package calico

import "testing"

// A launch answered early (its stream's first line) whose pane another launch
// took over before its final reply: that reply names the run it answered
// first, and the pane keeps the run that took it over.
func TestLaunchFinalReceiptKeepsTakenOverPane(t *testing.T) {
	db := keptTestDB(t)
	s := &Server{sup: &Super{db: db}}
	reserve := func(name string) *launchSID {
		t.Helper()
		l, err := s.reserveLaunch(newSessionKey("claude", "", ""), name)
		if err != nil || l.sid == "" {
			t.Fatalf("reserve %s: %q %v", name, l.sid, err)
		}
		return l
	}
	old, next := reserve("old"), reserve("new")
	early := old.tag(map[string]any{"pane_id": "p1", "starting": true})
	took := next.answer(map[string]any{"pane_id": "p1"})
	final := old.answer(map[string]any{"pane_id": "p1"})

	if b, _ := early["binding"].(string); b == "" || early["sid"] != old.sid || final["sid"] != early["sid"] || final["binding"] != b {
		t.Fatalf("old launch answered %v, then %v", early, final)
	}
	if e := s.bindings.get("p1"); e == nil || e.sid != next.sid || e.binding != took["binding"] {
		t.Fatalf("p1 runs %+v, want %s under %v", e, next.sid, took["binding"])
	}
	var sid string
	if err := db.QueryRow(`SELECT sid FROM session_bindings WHERE pane = 'p1'`).Scan(&sid); err != nil || sid != next.sid {
		t.Fatalf("p1 saved for %q (%v), want %s", sid, err, next.sid)
	}
}
