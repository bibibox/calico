package calico

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"modernc.org/sqlite"
)

const (
	routerTurnTestDir      = "CALICO_TEST_ROUTER_TURN_DIR"
	routerTurnTestPoint    = "CALICO_TEST_ROUTER_TURN_POINT"
	routerTurnTestExitCode = 42
	routerTurnTestSession  = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
)

func openRouterTurnTestSuper(t *testing.T, dir string) (*Super, *routerAckMockHerdr, liveAgent) {
	t.Helper()
	live := liveAgent{Name: routerName, Pane: "r1:p1", Kind: "claude", Session: routerTurnTestSession, Status: "idle"}
	mock := &routerAckMockHerdr{
		pane: workerErrMockPane{
			name: live.Name, paneID: live.Pane, wsID: "r1", kind: live.Kind,
			status: live.Status, cwd: filepath.Join(dir, "router"), screen: "❯ \n",
		},
		session: live.Session,
	}
	herdr := newHerdr(filepath.Join(dir, "unused.sock"), "test-host", dir)
	herdr.local.conn = mock.conn()
	srv := &Server{home: dir, dataDir: dir, herdr: herdr}
	sp, err := newSuper(srv, dir)
	if err != nil {
		t.Fatal(err)
	}
	sp.st.Settings.DreamAt = "off"
	srv.sup = sp
	t.Cleanup(func() { _ = sp.db.Close() })
	return sp, mock, live
}

func routerTurnTestDeliver(t *testing.T, sp *Super, mock *routerAckMockHerdr, live liveAgent) {
	t.Helper()
	logPath := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", claudeProjectSlug(sp.routerDir()), live.Session+".jsonl")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		t.Fatal(err)
	}
	// A successful mock prompt becomes a user message in the same transcript
	// that a restarted Hub will consult. Each send appends exactly one line.
	mock.onPrompt = func(_ int, _, text string) {
		appendRouterUserLog(t, logPath, text, sp.now())
	}
	sp.mu.Lock()
	plan := tickPlan{deliveries: make(map[string][]*Trigger)}
	sp.routeQueuedTriggersLocked(&plan)
	sp.mu.Unlock()
	sp.deliverWithLive(context.Background(), routerName, plan.deliveries[routerName], &live, false)
}

func driveRouterTurnTestTick(t *testing.T, sp *Super, mock *routerAckMockHerdr) {
	t.Helper()
	mock.onPrompt = func(_ int, _, text string) {
		t.Errorf("unexpected prompt after reopen: %s", text)
	}
	sp.tick(t.Context())
}

func TestRouterTurnPersistenceReopen(t *testing.T) {
	if point := os.Getenv(routerTurnTestPoint); point != "" {
		routerTurnPersistenceChild(t, point)
		return
	}

	cases := []struct {
		name       string
		crash      string
		attempt    bool
		delivered  bool
		checkpoint bool
		settled    bool
	}{
		{
			name: "delivery_before_commit",
			crash: `CREATE TRIGGER crash_turn AFTER UPDATE OF v ON kv
			        WHEN NEW.k='router_active_turn' AND json_type(NEW.v,'$.delivery') IS NULL
			        BEGIN SELECT test_exit_router_turn(); END`,
			attempt: true,
		},
		{name: "delivery_after_commit", delivered: true, checkpoint: true},
		{
			name: "settlement_before_commit",
			crash: `CREATE TRIGGER crash_turn AFTER DELETE ON kv WHEN OLD.k='router_active_turn'
			        BEGIN SELECT test_exit_router_turn(); END`,
			delivered: true, checkpoint: true,
		},
		{name: "settlement_after_commit", delivered: true, settled: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "claude"))
			sp, mock, live := openRouterTurnTestSuper(t, dir)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			now := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
			sp.nowFn = func() time.Time { return now }
			sp.mu.Lock()
			entry := sp.addEntryLocked("user", mainThread, "Check the report", "", "")
			chat := sp.ingestLocked("chat", mainThread, "you", entry.Text, "", routerName, entry.ID)
			timer := sp.ingestLocked("timer", mainThread, "m1", "Check the schedule", "", routerName, "m1")
			sp.st.Timers = []*Timer{{ID: "m1", Runs: []TimerRun{{TriggerID: timer.ID, FiredAt: now, Status: timerRunStatusRunning}}}}
			sp.mu.Unlock()
			ids := []string{chat.ID, timer.ID}
			settling := tc.name == "settlement_before_commit" || tc.name == "settlement_after_commit"
			if settling {
				// The normal delivery path persists fresh entries, even when the
				// periodic flush has not run since they were enqueued.
				routerTurnTestDeliver(t, sp, mock, live)
				if got := mock.promptCount(); got != 1 {
					t.Fatalf("sent %d prompts before settlement, want one", got)
				}
				assertRouterTurnDisk(t, sp.db, ids, entry.ID, false, true, true, false)
			} else if err := sp.flushErr(); err != nil {
				t.Fatal(err)
			}
			if tc.crash != "" {
				if _, err := sp.db.Exec(tc.crash); err != nil {
					t.Fatal(err)
				}
			}
			if err := sp.db.Close(); err != nil {
				t.Fatal(err)
			}

			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRouterTurnPersistenceReopen$")
			cmd.Env = append(os.Environ(), routerTurnTestDir+"="+dir, routerTurnTestPoint+"="+tc.name)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != routerTurnTestExitCode {
				t.Fatalf("expected crash at %s, got %v\n%s", tc.name, err, out)
			}

			reopened, restartedMock, restartedLive := openRouterTurnTestSuper(t, dir)
			assertRouterTurnDisk(t, reopened.db, ids, entry.ID, tc.attempt, tc.delivered, tc.checkpoint, tc.settled)
			if tc.crash != "" {
				if _, err := reopened.db.Exec(`DROP TRIGGER crash_turn`); err != nil {
					t.Fatal(err)
				}
			}
			if got := reopened.routerRestoredTurn != nil; got != tc.checkpoint {
				t.Fatalf("restored active turn = %v, want %v", got, tc.checkpoint)
			}
			if tc.checkpoint && !slices.Equal(reopened.routerTurnTriggers, ids) {
				t.Fatalf("restored trigger IDs = %v, want %v", reopened.routerTurnTriggers, ids)
			}
			if got := reopened.routerInterruptedDelivery != nil; got != tc.attempt {
				t.Fatalf("restored delivery attempt = %v, want %v", got, tc.attempt)
			}

			if tc.attempt {
				reopened.recoverRouterDelivery(ctx, restartedLive, true, true)
				assertRouterTurnDisk(t, reopened.db, ids, entry.ID, false, true, true, false)
			}
			driveRouterTurnTestTick(t, reopened, restartedMock)
			if got := restartedMock.promptCount(); got != 0 {
				t.Fatalf("sent %d extra prompts after restart", got)
			}
			assertRouterTurnDisk(t, reopened.db, ids, entry.ID, false, true, false, true)
			if _, missed := reopened.routerMissedEntriesLocked()[entry.ID]; missed {
				t.Fatal("consumed turn recovered as missed")
			}
		})
	}
}

func routerTurnPersistenceChild(t *testing.T, point string) {
	t.Helper()
	sqlite.MustRegisterScalarFunction("test_exit_router_turn", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
		os.Exit(routerTurnTestExitCode)
		return nil, nil
	})
	sp, mock, live := openRouterTurnTestSuper(t, os.Getenv(routerTurnTestDir))
	switch point {
	case "delivery_before_commit", "delivery_after_commit":
		now := time.Now().Add(-time.Minute)
		sp.nowFn = func() time.Time { return now }
		// Both cuts leave a consumed prompt in the terminal transcript.
		routerTurnTestDeliver(t, sp, mock, live)
	case "settlement_before_commit", "settlement_after_commit":
		if sp.routerRestoredTurn == nil {
			t.Fatal("expected to restore the delivered turn")
		}
		sp.routerSettled(context.Background(), live.Pane)
	default:
		t.Fatalf("unknown crash point %q", point)
	}
	if point == "delivery_after_commit" || point == "settlement_after_commit" {
		os.Exit(routerTurnTestExitCode)
	}
	t.Fatalf("expected process exit inside the SQLite transaction at %s", point)
}

func TestRouterDeliveryCommitOutsideSuperLock(t *testing.T) {
	_, sp, mock, _ := newRouterAckTestEnv(t, "claude", "idle", "❯ \n", true)
	tr := sp.Ingest("chat", mainThread, "you", "Check the report", "", routerName, "")
	entered := make(chan struct{})
	release := make(chan struct{})
	releaseWrite := sync.OnceFunc(func() { close(release) })
	defer releaseWrite()
	id := tr.ID
	sp.flushSaveFn = func(db *sql.DB, st *State, deletedTimers []string, cache *flushCache) (map[string]string, error) {
		if trigger := st.trigger(id); trigger != nil && trigger.Status == "delivered" {
			close(entered)
			<-release
		}
		return saveStateCachedWithSearchDelta(db, st, deletedTimers, cache)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		sp.deliver(t.Context(), routerName, []*Trigger{tr})
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("Router delivery did not reach its post-send transaction")
	}
	locked := make(chan struct{})
	go func() {
		sp.mu.Lock()
		sp.mu.Unlock()
		close(locked)
	}()
	select {
	case <-locked:
	case <-time.After(time.Second):
		t.Fatal("Router delivery waited for SQLite under Super.mu")
	}
	releaseWrite()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Router delivery did not return after commit")
	}
	if got := mock.promptCount(); got != 1 {
		t.Fatalf("sent %d prompts, want one", got)
	}
}

func assertRouterTurnDisk(t *testing.T, db *sql.DB, ids []string, entryID string, attempt, delivered, checkpoint, settled bool) {
	t.Helper()
	wantStatus := "queued"
	if delivered {
		wantStatus = "delivered"
	}
	for _, id := range ids {
		var status, raw string
		var tr Trigger
		if err := db.QueryRow(`SELECT status,data FROM triggers WHERE id=?`, id).Scan(&status, &raw); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(raw), &tr); err != nil {
			t.Fatal(err)
		}
		if status != wantStatus || tr.Status != wantStatus || slices.Contains(tr.Targets, routerName) == delivered {
			t.Fatalf("trigger %s has status=%q JSON status=%q targets=%v, want %q", id, status, tr.Status, tr.Targets, wantStatus)
		}
	}
	var raw string
	err := db.QueryRow(`SELECT v FROM kv WHERE k=?`, kvRouterActiveTurnKey).Scan(&raw)
	if attempt || checkpoint {
		var cp routerActiveTurnCheckpoint
		if err != nil || json.Unmarshal([]byte(raw), &cp) != nil {
			t.Fatalf("checkpoint = %+v, err = %v", cp, err)
		}
		if attempt {
			delivery := cp.Delivery
			if len(cp.Triggers) != 0 || delivery == nil || !slices.Equal(delivery.Triggers, ids) ||
				delivery.Session != routerTurnTestSession || delivery.PaneID != "r1:p1" || delivery.DeliverAfter != idNum(entryID) {
				t.Fatalf("pending delivery checkpoint = %+v (attempt %+v)", cp, delivery)
			}
		} else if cp.Delivery != nil || !slices.Equal(cp.Triggers, ids) || cp.Session != routerTurnTestSession ||
			cp.PaneID != "r1:p1" || cp.AskedAt.IsZero() || cp.DeliverAfter[ids[0]] != idNum(entryID) {
			t.Fatalf("active checkpoint = %+v", cp)
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected no active checkpoint, got %q, err = %v", raw, err)
	}
	if e := loadEntryByID(db, entryID); e == nil || e.SilentAck != settled {
		t.Fatalf("settled=%v, entry = %+v", settled, e)
	}
	var timer Timer
	if err := db.QueryRow(`SELECT data FROM timers WHERE id='m1'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(raw), &timer); err != nil {
		t.Fatal(err)
	}
	wantRunStatus := timerRunStatusRunning
	if settled {
		wantRunStatus = timerRunStatusSilent
	}
	if len(timer.Runs) != 1 || timer.Runs[0].Status != wantRunStatus {
		t.Fatalf("timer runs = %+v, want one %q run", timer.Runs, wantRunStatus)
	}
}
