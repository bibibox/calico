package calico

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// With SQLite's one write connection busy, what runs on every tick or reply
// under Super.mu (topic conflicts, Feishu routes, the handover marker) and
// messages.md still answer; and the conflict check finds a topic whose last
// message left the working set within the day.
func TestHotPathsDontWaitOnTheWriteConnection(t *testing.T) {
	dir := t.TempDir()
	_, sp := newRaceTestSuper(t, dir, newRaceMockHerdr(nil))
	t.Cleanup(sp.closeReadDB)
	now := time.Now().Truncate(time.Second)
	sp.nowFn = func() time.Time { return now }

	add := func(role, topic, channel string, age time.Duration) *Entry {
		e := sp.addEntryLocked(role, mainThread, "text", "", "")
		e.At, e.Topic, e.Channel = now.Add(-age), topic, channel
		return e
	}
	sp.mu.Lock()
	add("user", "Long Ago", "", 30*time.Hour)
	add("user", "Earlier Today", "", 6*time.Hour)
	sp.st.ClosedTopics = map[string]string{"shut today": add("user", "Shut Today", "", 6*time.Hour).ID}
	for i := range 610 {
		add("calico", fmt.Sprintf("Other %d", i%40), "", 5*time.Hour-time.Duration(i)*time.Second)
	}
	add("calico", "Builds", "", 10*time.Minute)
	alpha := add("user", "Builds", feishuKind, 5*time.Minute)
	sameChat := add("user", "", feishuKind, 2*time.Minute)
	otherChat := add("user", "", feishuKind, time.Minute)
	sp.mu.Unlock()
	sp.flush()
	if n := len(sp.st.Entries); n != 600 {
		t.Fatalf("the working set holds %d entries, want it trimmed to 600", n)
	}
	for e, chat := range map[*Entry]string{alpha: "oc_a", sameChat: "oc_a", otherChat: "oc_b"} {
		sp.feishu.bindEntryOrigin(e.ID, feishuRoute{chatID: chat, chatType: "group", messageID: "om_" + e.ID, at: now})
	}
	sp.feishu.mu.Lock()
	sp.feishu.origins, sp.feishu.originOrder = nil, nil // as after a restart: SQLite has them
	sp.feishu.mu.Unlock()

	tx, err := sp.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO kv(k,v) VALUES('probe','1')`); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, c := range []struct {
			topic  string
			target *Entry
			want   bool
		}{
			{"Brand New", sameChat, false},
			{"Builds", sameChat, false},
			{"Builds", otherChat, true},
			{"Earlier Today", otherChat, true},
			{"earlier today", otherChat, true},
			{"Shut Today", otherChat, true}, // as while its messages are in memory
			{"Long Ago", otherChat, false},
		} {
			sp.mu.Lock()
			got := sp.topicConflictsWithExternalEntryLocked(c.topic, c.target)
			sp.mu.Unlock()
			if got != c.want {
				t.Errorf("conflict of %q with %s = %v, want %v", c.topic, c.target.ID, got, c.want)
			}
		}
		if _, ok := sp.loadActiveHandover(); ok {
			t.Error("a handover marker out of nowhere")
		}
		if err := sp.writeMessages(); err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("waited on the write connection")
	}
	b, err := os.ReadFile(filepath.Join(sp.memDir(), "messages.md"))
	if err != nil || !strings.Contains(string(b), "Builds") {
		t.Fatalf("messages.md: %v\n%s", err, b)
	}
}

// A marker staged or cleared in memory counts at once, before SQLite has it,
// and is what the next Hub starts from.
func TestActiveHandoverMarkerFollowsMemory(t *testing.T) {
	dir := t.TempDir()
	_, sp := newRaceTestSuper(t, dir, newRaceMockHerdr(nil))
	sp.setActiveHandover(&handover{at: time.Now(), kind: "claude", session: "s-old", pane: "w1:p1", pct: 80})
	if m, ok := sp.loadActiveHandover(); !ok || m.Session != "s-old" {
		t.Fatalf("marker = %+v, %v", m, ok)
	}
	st, err := loadState(sp.db, dir)
	if err != nil || !strings.Contains(st.routerKV[activeHandoverKVKey], "s-old") {
		t.Fatalf("a restart loads %q, %v", st.routerKV[activeHandoverKVKey], err)
	}
	sp.mu.Lock()
	sp.setRouterKVLocked(activeHandoverKVKey, "")
	sp.mu.Unlock()
	if m, ok := sp.loadActiveHandover(); ok {
		t.Fatalf("cleared but not flushed, the marker came back: %+v", m)
	}
	sp.flush()
	var n int
	if err := sp.db.QueryRow(`SELECT count(*) FROM kv WHERE k=?`, activeHandoverKVKey).Scan(&n); err != nil || n != 0 {
		t.Fatalf("SQLite keeps %d markers, %v", n, err)
	}
}

// The broadcaster's view answers GET /api/super for as long as the view is
// the same: through a flush, router screen samples and changing pane titles.
// A worker going idle, though no message tells of it, is not the same view.
func TestCachedSuperViewOutlivesOnlyWhatItDoesNotShow(t *testing.T) {
	srv, sp, _, _, _ := newBroadcasterTestServer(t, 0, time.Hour)
	t.Cleanup(sp.closeReadDB)
	sp.mu.Lock()
	w := &Worker{Name: "wk", Kind: "codex", PaneID: "w1:p1", Status: "working", CreatedAt: time.Now().Add(-time.Minute)}
	sp.st.Workers["wk"] = w
	sp.changedLocked()
	sp.mu.Unlock()

	bc := srv.broadcaster()
	bc.mu.Lock()
	bc.running, bc.gen = true, 1
	bc.subs[make(chan struct{}, 1)] = struct{}{}
	bc.mu.Unlock()
	rs := &broadcasterRunState{}
	bc.refresh(context.Background(), srv, 1, refreshFull, rs) // numbers the workers' bindings as it goes
	bc.refresh(context.Background(), srv, 1, refreshSuper, rs)

	cached := func() bool {
		_, ok := srv.freshBroadcasterSuper(memoryTasksDirSig(sp.memDir()), sp.now())
		return ok
	}
	if !cached() {
		t.Fatal("a view just built doesn't answer")
	}
	sp.flush()
	sp.mu.Lock()
	dirty := sp.dirty
	sp.mu.Unlock()
	if dirty {
		t.Fatal("the flush left the state dirty")
	}
	if !cached() {
		t.Fatal("a flush dropped the view")
	}
	sp.mu.Lock()
	sp.routerScreenSamples = routerMinScreenSamples
	sp.mu.Unlock()
	if cached() {
		t.Fatal("the router's health may now be judged: a view from before answers")
	}
	bc.refresh(context.Background(), srv, 1, refreshSuper, rs)
	sp.mu.Lock()
	sp.routerScreenSamples += 5
	sp.mu.Unlock()
	for pane, a := range rs.lastLiveByPane {
		a.TerminalTitle = "⠋ thinking"
		rs.lastLiveByPane[pane] = a
	}
	sp.recordLiveDigest(rs.lastLive, rs.lastLiveByPane)
	if !cached() {
		t.Fatal("a screen sample and a title, neither in the view, dropped it")
	}
	builds := bc.superBuilds.Load()
	rec := httptest.NewRecorder()
	srv.superSnapshot(rec, httptest.NewRequest(http.MethodGet, "/api/super", nil))
	if snap := bc.snapshot(); rec.Header().Get("ETag") != snap.superETag || snap.superETag != jsonContentETag(snap.superJSON) || bc.superBuilds.Load() != builds {
		t.Fatalf("ETag %q, the view's %q", rec.Header().Get("ETag"), snap.superETag)
	}

	sp.mu.Lock()
	plan := &tickPlan{}
	sp.reconcileWorkerSteadyStateLocked(w, liveAgent{Name: "wk", Pane: "w1:p1", Kind: "codex", Status: "idle"}, sp.now(), plan)
	idle := w.IdleSince != nil
	sp.mu.Unlock()
	if !idle {
		t.Fatal("the worker was not marked idle")
	}
	if cached() {
		t.Fatal("the worker went idle: the view from before still answers")
	}
}
