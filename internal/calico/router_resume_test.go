package calico

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// newLostRouterSuper is a Hub whose canonical router session was lost (the
// pane is gone) with no intentional restart recorded.
func newLostRouterSuper(t *testing.T, mock *raceMockHerdr, lost routerCanonicalState) (*Super, func(time.Time)) {
	t.Helper()
	_, sp := newRaceTestSuper(t, t.TempDir(), mock)
	var mu sync.Mutex
	clock := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	sp.mu.Lock()
	sp.setRouterCanonicalLocked(&lost)
	sp.mu.Unlock()
	return sp, func(at time.Time) { mu.Lock(); clock = at; mu.Unlock() }
}

func wakeRouterAndWait(t *testing.T, sp *Super) {
	t.Helper()
	sp.ensureRouter(context.Background())
	waitUntil(t, 5*time.Second, "router launch finished", func() bool {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return !sp.routerLaunching
	})
}

func routerEventWith(sp *Super, text string) *Entry {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for _, e := range sp.st.Entries {
		if e != nil && e.Role == "event" && strings.Contains(e.Text, text) {
			return e
		}
	}
	return nil
}

func init() { routerResumeSettle = 200 * time.Millisecond }

func TestRouterWakeResumesLostSession(t *testing.T) {
	t.Parallel()
	const lostID = "a11c5b12-3d55-42e6-a126-ea74e3b0ed01"
	mock := newRaceMockHerdr(nil)
	mock.upAfter = routerResumeSettle / 2
	sp, setClock := newLostRouterSuper(t, mock, routerCanonicalState{PaneID: "w-gone:p1", Kind: "agy", Session: lostID, Generation: 4})

	wakeRouterAndWait(t, sp)

	_, _, started := mock.snapshot()
	if len(started) != 1 || explicitSessionArg("agy", started[0]) != lostID || !slices.Contains(started[0], "gemini-4-neon-medium") {
		t.Fatalf("want one native resume with the planned model flags, got %v", started)
	}
	sp.mu.Lock()
	fresh := sp.routerFresh
	canon := *sp.routerCanonicalLocked()
	sp.mu.Unlock()
	if fresh || canon.Fresh {
		t.Fatal("a resumed session must not get a Session start")
	}
	if canon.Session != lostID || canon.PaneID == "w-gone:p1" || canon.ResumeAt.IsZero() || canon.NoResume {
		t.Fatalf("canonical after resume = %+v, want new pane on %s awaiting confirmation", canon, lostID)
	}
	if sp.isEndedRouterSession("agy", lostID) || routerEventWith(sp, "意外中断") != nil {
		t.Fatal("a resumed session must not be archived or reported as interrupted")
	}

	// Seen alive on its own session past the confirmation window: confirmed.
	setClock(canon.ResumeAt.Add(routerResumeConfirmAfter))
	sp.mu.Lock()
	sp.observeCanonicalRouterLocked(liveAgent{Pane: canon.PaneID, Kind: "agy", Session: lostID}, sp.now())
	confirmed := sp.routerCanonicalLocked().ResumeAt.IsZero()
	sp.mu.Unlock()
	if !confirmed {
		t.Fatal("resume should be confirmed once the router stays alive")
	}
}

// A Hub restart with a new PID (launchctl) keeps a fresh router owing its
// sessionStart until the first delivery, including after the session ID is
// backfilled onto the same pane.
func TestRouterFreshSurvivesHubRestartUntilFirstDelivery(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mock := newRaceMockHerdr(nil)
	_, sp := newRaceTestSuper(t, dir, mock)
	wakeRouterAndWait(t, sp)
	sp.mu.Lock()
	launched := *sp.routerCanonicalLocked()
	launched.Session = "" // herdr had not reported the session at launch
	sp.setRouterCanonicalLocked(&launched)
	sp.mu.Unlock()
	restart := func() {
		t.Helper()
		if err := sp.flushErr(); err != nil {
			t.Fatal(err)
		}
		_ = sp.db.Close()
		_, sp = newRaceTestSuper(t, dir, mock)
	}

	restart()
	panes, _, _ := mock.snapshot()
	sp.mu.Lock()
	sp.observeCanonicalRouterLocked(liveAgent{Pane: panes[0].paneID, Kind: panes[0].kind, Session: panes[0].sess}, sp.now())
	fresh, canon := sp.routerFresh, *sp.routerCanonicalLocked()
	sp.clearRouterFreshLocked() // first delivery done
	sp.mu.Unlock()
	if !fresh || !canon.Fresh || canon.Session != panes[0].sess {
		t.Fatalf("after restart fresh=%v canonical=%+v, want the undelivered session to still owe sessionStart", fresh, canon)
	}

	restart()
	sp.mu.Lock()
	fresh, canon = sp.routerFresh, *sp.routerCanonicalLocked()
	sp.mu.Unlock()
	if fresh || canon.Fresh {
		t.Fatalf("after the first delivery fresh=%v canonical=%+v, want no repeat sessionStart", fresh, canon)
	}
}

func TestRouterWakeFallsBackWhenResumeQuitsToShell(t *testing.T) {
	t.Parallel()
	const badID = "b01c5b12-3d55-42e6-a126-ea74e3b0ed97"
	mock := newRaceMockHerdr(nil)
	mock.exitSessions = map[string]bool{badID: true}
	sp, _ := newLostRouterSuper(t, mock, routerCanonicalState{PaneID: "w-gone:p1", Kind: "agy", Session: badID, Generation: 2})
	tr := writeAgyTranscript(t, filepath.Join(sp.s.home, ".gemini", "antigravity", "brain"), badID,
		`{"source":"USER","type":"USER_INPUT","created_at":"2026-12-17T08:00:00Z","content":"plan the release"}`)

	wakeRouterAndWait(t, sp)

	panes, _, started := mock.snapshot()
	if len(started) != 2 || explicitSessionArg("agy", started[0]) != badID || slices.Contains(started[1], "--conversation") {
		t.Fatalf("want a failed resume then one fresh launch, got %v", started)
	}
	for _, p := range panes {
		if p.exited {
			t.Fatalf("the pane the resume quit in must be closed, panes=%+v", panes)
		}
	}
	sp.mu.Lock()
	fresh := sp.routerFresh
	prev := sp.routerPrevUnflushed
	canon := *sp.routerCanonicalLocked()
	sp.mu.Unlock()
	if !fresh || prev == nil || prev.Reason != routerInterruptedReason || prev.Transcript != tr || !strings.HasPrefix(prev.HistoryRef, "h:") {
		t.Fatalf("fresh=%v prev=%+v, want a fresh session pointed at the interrupted one", fresh, prev)
	}
	if canon.Session == badID || canon.NoResume {
		t.Fatalf("canonical = %+v, want the fresh session", canon)
	}
	var archived *Ended
	history.Lock()
	for _, e := range history.list {
		if e.Session == badID && sameCleanPath(e.Cwd, sp.routerDir()) {
			cp := *e
			archived = &cp
		}
	}
	history.Unlock()
	if archived == nil || !archived.Unflushed || archived.Reason != routerInterruptedReason || "h:"+archived.ID != prev.HistoryRef {
		t.Fatalf("archived = %+v, want an unflushed interrupted record behind %s", archived, prev.HistoryRef)
	}
	ev := routerEventWith(sp, "意外中断")
	if ev == nil || ev.Ref != prev.HistoryRef || hiddenOnMainTimeline(ev) || strings.Contains(ev.Text, "新会话") {
		t.Fatalf("event = %+v, want a visible main-chat link to %s that promises no new session", ev, prev.HistoryRef)
	}
	start := sp.sessionStart()
	if !strings.Contains(start, "cut off unexpectedly") || !strings.Contains(start, tr) || strings.Contains(start, "long idle") {
		t.Fatalf("session start must say the session was interrupted and point at its transcript:\n%s", start)
	}
}

func TestRouterWakeNeverRetriesUnconfirmedResume(t *testing.T) {
	t.Parallel()
	const flakyID = "c22c5b12-3d55-42e6-a126-ea74e3b0ed02"
	mock := newRaceMockHerdr(nil)
	sp, _ := newLostRouterSuper(t, mock, routerCanonicalState{
		PaneID: "w-gone:p1", Kind: "agy", Session: flakyID, Generation: 5,
		ResumeAt: time.Date(2026, 12, 17, 8, 59, 50, 0, time.UTC),
	})

	wakeRouterAndWait(t, sp)

	_, _, started := mock.snapshot()
	if len(started) != 1 || slices.Contains(started[0], "--conversation") {
		t.Fatalf("an unconfirmed resume lost again must start fresh, got %v", started)
	}
	if sp.isEndedRouterSession("agy", flakyID) {
		t.Fatal("no history record without a transcript")
	}
	ev := routerEventWith(sp, "意外中断")
	if ev == nil || ev.Ref != "" || strings.Contains(ev.Text, "点此") {
		t.Fatalf("event = %+v, want a plain notice without a link", ev)
	}
	if start := sp.sessionStart(); !strings.Contains(start, "transcript is not available") {
		t.Fatalf("session start must still say the session was interrupted:\n%s", start)
	}
}

func TestRouterWakeAdoptsLateRestoredPaneAndRestartStaysFresh(t *testing.T) {
	t.Parallel()
	const lostID = "d33c5b12-3d55-42e6-a126-ea74e3b0ed03"
	restored := func(sp *Super) raceMockPane {
		return raceMockPane{
			name: routerName, paneID: "w-back:p1", wsID: "w-back", kind: "agy", status: "idle", ready: true,
			cwd: sp.routerDir(), sess: lostID, argv: []string{"agy", "--conversation", lostID},
		}
	}
	untouched := func(t *testing.T, sp *Super, mock *raceMockHerdr) {
		t.Helper()
		_, closed, started := mock.snapshot()
		if len(started) != 0 || len(closed) != 0 {
			t.Fatalf("the wake must leave herdr alone: started=%v closed=%v", started, closed)
		}
		sp.mu.Lock()
		launchAt, canon := sp.routerLaunchAt, *sp.routerCanonicalLocked()
		sp.mu.Unlock()
		if !launchAt.IsZero() || canon.Session != lostID || canon.NoResume || !canon.ResumeAt.IsZero() {
			t.Fatalf("launchAt=%v canonical=%+v, want no cooldown and the lost session still resumable", launchAt, canon)
		}
		if routerEventWith(sp, "意外中断") != nil {
			t.Fatal("nothing may be archived")
		}
	}

	t.Run("herdr restores the pane after the wake began", func(t *testing.T) {
		t.Parallel()
		mock := newRaceMockHerdr(nil)
		sp, _ := newLostRouterSuper(t, mock, routerCanonicalState{PaneID: "w-gone:p1", Kind: "agy", Session: lostID, Generation: 3})
		mock.mu.Lock()
		mock.panes = append(mock.panes, restored(sp))
		mock.mu.Unlock()

		wakeRouterAndWait(t, sp)
		untouched(t, sp, mock)
	})

	t.Run("herdr cannot be checked", func(t *testing.T) {
		t.Parallel()
		mock := newRaceMockHerdr(nil)
		sp, _ := newLostRouterSuper(t, mock, routerCanonicalState{PaneID: "w-gone:p1", Kind: "agy", Session: lostID, Generation: 3})
		mock.mu.Lock()
		mock.panes = append(mock.panes, restored(sp))
		mock.failAgentList = true
		mock.mu.Unlock()

		wakeRouterAndWait(t, sp)
		untouched(t, sp, mock)
	})

	t.Run("restart starts fresh instead of resuming the closed session", func(t *testing.T) {
		t.Parallel()
		mock := newRaceMockHerdr([]raceMockPane{{
			name: routerName, paneID: "w-cur:p1", wsID: "w-cur", kind: "agy", status: "idle",
			sess: lostID, argv: []string{"agy", "--conversation", lostID},
		}})
		sp, _ := newLostRouterSuper(t, mock, routerCanonicalState{PaneID: "w-cur:p1", Kind: "agy", Session: lostID, Generation: 7})

		if err := sp.RestartRouter(context.Background()); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, 5*time.Second, "router restart finished", func() bool {
			sp.mu.Lock()
			defer sp.mu.Unlock()
			return !sp.routerLaunching
		})

		_, _, started := mock.snapshot()
		if len(started) != 1 || slices.Contains(started[0], "--conversation") {
			t.Fatalf("restart must launch one fresh session, got %v", started)
		}
		if routerEventWith(sp, "意外中断") != nil {
			t.Fatal("an intentional restart is not an interruption")
		}
	})
}

func TestPaneBackAtShellOnlyForBareShell(t *testing.T) {
	t.Parallel()
	mock := newRaceMockHerdr([]raceMockPane{
		{paneID: "w-a:p1", wsID: "w-a", argv: []string{"-zsh"}},
		{paneID: "w-b:p1", wsID: "w-b", argv: []string{"sh", "-c", "agy --conversation d33c5b12-3d55-42e6-a126-ea74e3b0ed03"}},
		{paneID: "w-c:p1", wsID: "w-c", kind: "agy", argv: []string{"agy"}},
	})
	_, sp := newRaceTestSuper(t, t.TempDir(), mock)
	for pane, want := range map[string]bool{"w-a:p1": true, "w-b:p1": false, "w-c:p1": false} {
		if got := sp.paneBackAtShell(context.Background(), pane); got != want {
			t.Errorf("paneBackAtShell(%s) = %v, want %v", pane, got, want)
		}
	}
}
