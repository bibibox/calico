package calico

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func openHistoryTest(t *testing.T) (*Server, *Super) {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	srv := &Server{home: dir, dataDir: dir}
	sp := &Super{s: srv, db: db, dir: dir, st: defaultState(dir)}
	srv.sup = sp
	return srv, sp
}

func holdHistoryDB(t *testing.T, db *sql.DB) (release func(), waiting func()) {
	t.Helper()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release = func() { _ = conn.Close() }
	t.Cleanup(release)
	start := db.Stats().WaitCount
	waiting = func() {
		t.Helper()
		deadline := time.NewTimer(3 * time.Second)
		defer deadline.Stop()
		poll := time.NewTicker(time.Millisecond)
		defer poll.Stop()
		for db.Stats().WaitCount == start {
			select {
			case <-poll.C:
			case <-deadline.C:
				t.Fatal("cold read did not reach the reserved SQLite connection")
			}
		}
	}
	return release, waiting
}

func TestSuperColdHistoryReleasesSuperLock(t *testing.T) {
	t.Parallel()
	srv, sp := openHistoryTest(t)
	now := time.Now().UTC()
	older := defaultState(sp.dir)
	older.Seq = 9
	older.Entries = []*Entry{
		{ID: "e1", Role: "user", Thread: mainThread, Text: "Old topic", At: now, Topic: "Review"},
		{ID: "e2", Role: "calico", Thread: mainThread, Text: "Choose a way to proceed", At: now, Re: &Quote{Entry: "e1"}, Options: []string{"A", "B"}},
		{ID: "e3", Role: "calico", Thread: mainThread, Text: "Resolved card", At: now, Pick: &DecisionPick{State: "custom", InPlace: true}},
		{ID: "e4", Role: "user", Thread: mainThread, Text: "An inline answer", At: now, InPlace: true, Re: &Quote{Entry: "e3"}},
	}
	older.Triggers = []*Trigger{{ID: "t9", Source: "chat", Thread: mainThread, Entry: "e4", At: now, Status: "delivered"}}
	if err := saveState(sp.db, older, nil); err != nil {
		t.Fatal(err)
	}
	sp.st.Seq = older.Seq
	sp.st.Pinned = []string{"e2"}
	sp.st.PendingIDs = []string{"e2"}
	sp.routerAskedAt = now
	sp.routerAskedChat = true
	sp.routerTurnTriggers = []string{"t9"}
	w := &Worker{Name: "task", Kind: "claude", Status: "idle", CreatedAt: now}
	sp.st.Workers[w.Name] = w
	sp.addEntryLocked("user", mainThread, "Current message", "", "")
	live := map[string]liveAgent{routerName: {Status: "working", Kind: "claude"}}
	release, waiting := holdHistoryDB(t, sp.db)

	got := make(chan superView, 1)
	go func() { got <- srv.superStateFromLive(t.Context(), live, workerLiveSnapshot{}, superStateOpts{}, nil) }()
	waiting()
	mutated := make(chan struct{})
	go func() {
		sp.mu.Lock()
		w.Status = "working"
		sp.addEntryLocked("user", mainThread, "Later message", "", "")
		sp.mu.Unlock()
		close(mutated)
	}()
	select {
	case <-mutated:
	case <-time.After(2 * time.Second):
		t.Fatal("cold view held Super.mu across SQLite")
	}
	release()
	select {
	case v := <-got:
		if len(v.Entries) != 1 || v.Entries[0].Text != "Current message" || len(v.Workers) != 1 || v.Workers[0].Status != "idle" {
			t.Fatalf("in-memory view was changed after capture: entries=%+v workers=%+v", v.Entries, v.Workers)
		}
		if len(v.Pending) != 1 || v.Pending[0].ID != "e2" || v.Pending[0].Topic != "Review" ||
			len(v.Pinned) != 1 || v.Pinned[0].ID != "e2" || v.Pinned[0].Topic != "Review" {
			t.Fatalf("cold pending/pinned topic lost: pending=%+v pinned=%+v", v.Pending, v.Pinned)
		}
		if v.Router.TurnKind != "chat" || v.MsgStates["e4"].State != "processing" || v.MsgStates["e3"].State != "processing" {
			t.Fatalf("cold active turn or paired card lost: router=%+v messages=%+v", v.Router, v.MsgStates)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("view did not finish after releasing SQLite")
	}
}

func TestRouterRecoveryColdHistoryReleasesSuperLock(t *testing.T) {
	t.Parallel()
	_, sp := openHistoryTest(t)
	now := time.Now().UTC()
	older := defaultState(sp.dir)
	older.Seq = 9
	older.Entries = []*Entry{{ID: "e1", Role: "user", Thread: mainThread, Text: "Interrupted", At: now}}
	older.Triggers = []*Trigger{{ID: "t9", Source: "chat", Thread: mainThread, Entry: "e1", At: now, Status: "delivered"}}
	if err := saveState(sp.db, older, nil); err != nil {
		t.Fatal(err)
	}
	sp.st.Seq = older.Seq
	sp.routerAskedAt = now
	sp.routerTurnTriggers = []string{"t9"}
	sp.saveActiveTurnCheckpointLocked()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	release, waiting := holdHistoryDB(t, sp.db)
	recovered := make(chan struct{})
	go func() {
		sp.reconcileRouterPresence(t.Context(), nil, true, now)
		close(recovered)
	}()
	waiting()
	mutated := make(chan struct{})
	go func() {
		sp.Ingest("webhook", mainThread, "test", "New trigger", "", "", "")
		close(mutated)
	}()
	select {
	case <-mutated:
	case <-time.After(2 * time.Second):
		t.Fatal("recovery held Super.mu across SQLite")
	}
	release()
	select {
	case <-recovered:
	case <-time.After(3 * time.Second):
		t.Fatal("recovery did not finish after releasing SQLite")
	}
	sp.mu.Lock()
	missed := sp.routerMissedEntriesLocked()["e1"]
	asked := sp.routerAskedAt
	sp.mu.Unlock()
	if missed.Reason != "interrupted" || !asked.IsZero() {
		t.Fatalf("cold turn was not reconciled: missed=%+v asked=%v", missed, asked)
	}
	var exists bool
	if err := sp.db.QueryRow("SELECT EXISTS(SELECT 1 FROM kv WHERE k=?)", kvRouterActiveTurnKey).Scan(&exists); err != nil || exists {
		t.Fatalf("completed recovery left a checkpoint: exists=%t err=%v", exists, err)
	}
}
