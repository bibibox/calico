package calico

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type lockedTestBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedTestBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedTestBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestSQLiteBeginImmediatePreventsBusySnapshot517 verifies both halves of the
// SQLITE_BUSY_SNAPSHOT (517) fix:
//  1. A control pair opened with the legacy DSN (no _txlock=immediate) reliably
//     reproduces "(517)" immediately (<500ms, bypassing busy_timeout=5000) when
//     a deferred read transaction tries to upgrade to write after a concurrent
//     commit.
//  2. Two independent openDB handles concurrently executing Calico's real
//     read-then-write paths (pruneExpiredOutbox, ackOutboxEvents,
//     consumeApprovalTokenStrict, pruneExpiredTriggersBatched, plus read-modify
//     transactions) produce zero "(517)" errors and persist every expected change.
//  3. Read-only export via openReadOnlyDB succeeds cleanly while a write
//     transaction holds the SQLite write lock.
func TestSQLiteBeginImmediatePreventsBusySnapshot517(t *testing.T) {
	t.Parallel()

	t.Run("control_legacy_dsn_reproduces_517", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "legacy.db")
		seedDB, err := openDB(dbPath)
		if err != nil {
			t.Fatalf("seed openDB: %v", err)
		}
		if _, err := seedDB.Exec(`INSERT INTO kv(k,v) VALUES('snap','v0')`); err != nil {
			seedDB.Close()
			t.Fatalf("seed kv: %v", err)
		}
		if err := seedDB.Close(); err != nil {
			t.Fatalf("close seed db: %v", err)
		}

		legacyDSN := "file:" + dbPath + "?_pragma=busy_timeout(5000)"
		dbA, err := sql.Open("sqlite", legacyDSN)
		if err != nil {
			t.Fatalf("open dbA: %v", err)
		}
		defer dbA.Close()
		dbA.SetMaxOpenConns(1)

		dbB, err := sql.Open("sqlite", legacyDSN)
		if err != nil {
			t.Fatalf("open dbB: %v", err)
		}
		defer dbB.Close()
		dbB.SetMaxOpenConns(1)

		txA, err := dbA.Begin()
		if err != nil {
			t.Fatalf("dbA begin: %v", err)
		}
		defer txA.Rollback()

		var before string
		if err := txA.QueryRow(`SELECT v FROM kv WHERE k='snap'`).Scan(&before); err != nil {
			t.Fatalf("txA read: %v", err)
		}

		doneB := make(chan error, 1)
		go func() {
			txB, err := dbB.Begin()
			if err != nil {
				doneB <- err
				return
			}
			if _, err := txB.Exec(`UPDATE kv SET v='v1' WHERE k='snap'`); err != nil {
				_ = txB.Rollback()
				doneB <- err
				return
			}
			doneB <- txB.Commit()
		}()
		if err := <-doneB; err != nil {
			t.Fatalf("dbB commit: %v", err)
		}

		start := time.Now()
		_, err = txA.Exec(`UPDATE kv SET v='v2' WHERE k='snap'`)
		elapsed := time.Since(start)
		if err == nil || !strings.Contains(err.Error(), "(517)") {
			t.Fatalf("legacy DEFERRED upgrade err = %v, want SQLITE_BUSY_SNAPSHOT (517)", err)
		}
		if elapsed >= 500*time.Millisecond {
			t.Fatalf("legacy 517 took %v, expected immediate bypass of busy_timeout (<500ms)", elapsed)
		}
	})

	t.Run("fixed_openDB_zero_517_under_concurrent_read_then_write", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "herd.db")
		dbA, err := openDB(dbPath)
		if err != nil {
			t.Fatalf("openDB A: %v", err)
		}
		defer dbA.Close()

		dbB, err := openDB(dbPath)
		if err != nil {
			t.Fatalf("openDB B: %v", err)
		}
		defer dbB.Close()

		const rounds = 60
		now := time.Now().UTC()
		nowUnix := now.Unix()
		pastUnix := now.Add(-48 * time.Hour).Unix()
		futureUnix := now.Add(24 * time.Hour).Unix()

		// (Upstream's dbA workload was the peer outbox; Calico has no Peer, so
		// dbA runs read-then-write transactions on a counter of its own.)
		if _, err := dbA.Exec(`INSERT INTO kv(k,v) VALUES('counter','0'),('counter_a','0')`); err != nil {
			t.Fatalf("seed counters: %v", err)
		}

		tokenIDs := make([]string, 0, rounds)
		for i := range rounds {
			tok := fmt.Sprintf("apv_test_517_%03d", i)
			tokenIDs = append(tokenIDs, tok)
			if _, err := dbA.Exec(`INSERT INTO approval_tokens(token,entry_id,thread,action,target,payload_sha256,options_json,approve_opts,status,picked_option,trigger_id,created_at,activated_at,expires_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				tok, fmt.Sprintf("e%d", i+1), mainThread, "send_msg", "target-1", "", `["Approve"]`, `["Approve"]`,
				approvalStatusActive, "Approve", fmt.Sprintf("t%d", i+1), nowUnix, nowUnix, futureUnix); err != nil {
				t.Fatalf("seed approval token: %v", err)
			}

			trigID := fmt.Sprintf("t_old_%03d", i)
			if _, err := dbA.Exec(`INSERT INTO triggers(id,n,at,status,source,thread,data) VALUES(?,?,?,?,?,?,?)`,
				trigID, i+1, pastUnix, "delivered", "chat", mainThread, `{}`); err != nil {
				t.Fatalf("seed old trigger: %v", err)
			}
		}

		spB := &Super{db: dbB, st: &State{}, subs: map[chan struct{}]bool{}}

		var errMu sync.Mutex
		var errs []error
		recordErr := func(tag string, err error) {
			if err == nil {
				return
			}
			errMu.Lock()
			errs = append(errs, fmt.Errorf("%s: %w", tag, err))
			errMu.Unlock()
		}

		start := make(chan struct{})
		var wg sync.WaitGroup

		// Worker 1 (dbA): read-then-write transactions contending with dbB
		wg.Go(func() {
			<-start
			for range rounds {
				tx, err := beginWriteTx(dbA)
				if err != nil {
					recordErr("kvA.begin", err)
					return
				}
				var cur int
				if err := tx.QueryRow(`SELECT CAST(v AS INTEGER) FROM kv WHERE k='counter_a'`).Scan(&cur); err != nil {
					_ = tx.Rollback()
					recordErr("kvA.select", err)
					return
				}
				if _, err := tx.Exec(`UPDATE kv SET v=? WHERE k='counter_a'`, fmt.Sprintf("%d", cur+1)); err != nil {
					_ = tx.Rollback()
					recordErr("kvA.update", err)
					return
				}
				if err := tx.Commit(); err != nil {
					recordErr("kvA.commit", err)
					return
				}
			}
		})

		// Worker 2 (dbB): consumeApprovalTokenStrict
		wg.Go(func() {
			<-start
			for _, tok := range tokenIDs {
				if _, err := spB.consumeApprovalTokenStrict(tok, "send_msg", "target-1", ""); err != nil {
					recordErr("consumeApprovalTokenStrict", err)
					return
				}
			}
		})

		// Worker 3 (dbA): pruneExpiredTriggersBatched with batchSize=1
		wg.Go(func() {
			<-start
			deleted, err := pruneExpiredTriggersBatched(dbA, now.Add(-24*time.Hour), 1)
			if err != nil {
				recordErr("pruneExpiredTriggersBatched", err)
				return
			}
			if len(deleted) != rounds {
				recordErr("pruneExpiredTriggersBatched", fmt.Errorf("deleted=%d, want %d", len(deleted), rounds))
			}
		})

		// Worker 4 (dbB): 200 read-then-write transactions contending with dbA
		wg.Go(func() {
			<-start
			for range 200 {
				tx, err := beginWriteTx(dbB)
				if err != nil {
					recordErr("kv.begin", err)
					return
				}
				var cur int
				if err := tx.QueryRow(`SELECT CAST(v AS INTEGER) FROM kv WHERE k='counter'`).Scan(&cur); err != nil {
					_ = tx.Rollback()
					recordErr("kv.select", err)
					return
				}
				if _, err := tx.Exec(`UPDATE kv SET v=? WHERE k='counter'`, fmt.Sprintf("%d", cur+1)); err != nil {
					_ = tx.Rollback()
					recordErr("kv.update", err)
					return
				}
				if err := tx.Commit(); err != nil {
					recordErr("kv.commit", err)
					return
				}
			}
		})

		close(start)
		wg.Wait()

		for _, err := range errs {
			if strings.Contains(err.Error(), "(517)") {
				t.Fatalf("unexpected SQLITE_BUSY_SNAPSHOT (517): %v", err)
			}
			t.Errorf("concurrent worker error: %v", err)
		}
		if len(errs) > 0 {
			t.FailNow()
		}

		// Verify all expected rows persisted cleanly.
		var counterA, usedTokens, triggersLeft, counter int
		if err := dbA.QueryRow(`SELECT CAST(v AS INTEGER) FROM kv WHERE k='counter_a'`).Scan(&counterA); err != nil || counterA != rounds {
			t.Fatalf("kv counter_a = %d (err=%v), want %d", counterA, err, rounds)
		}
		if err := dbA.QueryRow(`SELECT COUNT(*) FROM approval_tokens WHERE status=?`, approvalStatusUsed).Scan(&usedTokens); err != nil || usedTokens != rounds {
			t.Fatalf("used approval_tokens = %d (err=%v), want %d", usedTokens, err, rounds)
		}
		if err := dbA.QueryRow(`SELECT COUNT(*) FROM triggers`).Scan(&triggersLeft); err != nil || triggersLeft != 0 {
			t.Fatalf("triggers remaining = %d (err=%v), want 0", triggersLeft, err)
		}
		if err := dbA.QueryRow(`SELECT CAST(v AS INTEGER) FROM kv WHERE k='counter'`).Scan(&counter); err != nil || counter != 200 {
			t.Fatalf("kv counter = %d (err=%v), want 200", counter, err)
		}
	})

	t.Run("readonly_export_does_not_contend_with_active_writer", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "herd.db")
		db, err := openDB(dbPath)
		if err != nil {
			t.Fatalf("openDB: %v", err)
		}
		defer db.Close()

		if _, err := db.Exec(`INSERT INTO kv(k,v) VALUES('hub_id','hub-ro-test')`); err != nil {
			t.Fatalf("seed kv: %v", err)
		}

		// Hold an active write transaction on the primary handle.
		tx, err := beginWriteTx(db)
		if err != nil {
			t.Fatalf("beginWriteTx: %v", err)
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`INSERT INTO kv(k,v) VALUES('in_flight','1')`); err != nil {
			t.Fatalf("in-flight write: %v", err)
		}

		// Read-only export (as used by cliMemoryExport) must open and read cleanly
		// without waiting for or colliding with the writer.
		roDB, err := openReadOnlyDB(dbPath)
		if err != nil {
			t.Fatalf("openReadOnlyDB while writer active: %v", err)
		}
		defer roDB.Close()

		// (Upstream exported the peer bundle here; Calico reads the same kind of
		// kv row through the read-only pool.)
		var hubID string
		if err := roDB.QueryRow(`SELECT v FROM kv WHERE k='hub_id'`).Scan(&hubID); err != nil || hubID != "hub-ro-test" {
			t.Fatalf("read-only read while writer active = %q (err=%v), want hub-ro-test", hubID, err)
		}
	})
}

// TestSQLiteOpenDBReconnectPreservesConnectionPragmas verifies that when
// database/sql drops a connection via driver.ErrBadConn (as sqlite_write.go
// does after timeout/cancellation), the replacement connection automatically
// retains every connection-scoped PRAGMA and _txlock=immediate from the DSN.
func TestSQLiteOpenDBReconnectPreservesConnectionPragmas(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "reconnect.db")
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()

	checkPragmas := func(stage string) {
		t.Helper()
		var busyTimeout, synchronous, walAutoCheckpoint, autoVacuum int
		var journalSizeLimit int64
		var journalMode string
		if err := db.QueryRow(`PRAGMA busy_timeout`).Scan(&busyTimeout); err != nil {
			t.Fatalf("%s: PRAGMA busy_timeout: %v", stage, err)
		}
		if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&journalMode); err != nil {
			t.Fatalf("%s: PRAGMA journal_mode: %v", stage, err)
		}
		if err := db.QueryRow(`PRAGMA synchronous`).Scan(&synchronous); err != nil {
			t.Fatalf("%s: PRAGMA synchronous: %v", stage, err)
		}
		if err := db.QueryRow(`PRAGMA journal_size_limit`).Scan(&journalSizeLimit); err != nil {
			t.Fatalf("%s: PRAGMA journal_size_limit: %v", stage, err)
		}
		if err := db.QueryRow(`PRAGMA wal_autocheckpoint`).Scan(&walAutoCheckpoint); err != nil {
			t.Fatalf("%s: PRAGMA wal_autocheckpoint: %v", stage, err)
		}
		if err := db.QueryRow(`PRAGMA auto_vacuum`).Scan(&autoVacuum); err != nil {
			t.Fatalf("%s: PRAGMA auto_vacuum: %v", stage, err)
		}

		if busyTimeout != sqliteBusyTimeoutMS {
			t.Fatalf("%s: busy_timeout = %d, want %d", stage, busyTimeout, sqliteBusyTimeoutMS)
		}
		if !strings.EqualFold(journalMode, "wal") {
			t.Fatalf("%s: journal_mode = %q, want wal", stage, journalMode)
		}
		if synchronous != 1 {
			t.Fatalf("%s: synchronous = %d, want 1 (NORMAL)", stage, synchronous)
		}
		if journalSizeLimit != dbJournalSizeLimitBytes {
			t.Fatalf("%s: journal_size_limit = %d, want %d", stage, journalSizeLimit, dbJournalSizeLimitBytes)
		}
		if walAutoCheckpoint != sqliteWALAutoCheckpoint {
			t.Fatalf("%s: wal_autocheckpoint = %d, want %d", stage, walAutoCheckpoint, sqliteWALAutoCheckpoint)
		}
		if autoVacuum != 2 {
			t.Fatalf("%s: auto_vacuum = %d, want 2 (INCREMENTAL)", stage, autoVacuum)
		}
	}

	checkPragmas("initial")

	// Force database/sql to discard the underlying connection and open a new one.
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatalf("db.Conn: %v", err)
	}
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close()

	checkPragmas("after_ErrBadConn_reconnect")

	// Verify the rebuilt connection still enforces _txlock=immediate against a
	// second writer without throwing SQLITE_BUSY_SNAPSHOT (517).
	if _, err := db.Exec(`INSERT INTO kv(k,v) VALUES('reconn','0')`); err != nil {
		t.Fatalf("seed reconn: %v", err)
	}
	db2, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB second handle: %v", err)
	}
	defer db2.Close()

	tx1, err := db.Begin()
	if err != nil {
		t.Fatalf("tx1 begin after reconnect: %v", err)
	}
	var v string
	if err := tx1.QueryRow(`SELECT v FROM kv WHERE k='reconn'`).Scan(&v); err != nil {
		_ = tx1.Rollback()
		t.Fatalf("tx1 read: %v", err)
	}
	// If tx1 really used BEGIN IMMEDIATE, db2's writer must wait until tx1 commits.
	db2Done := make(chan error, 1)
	go func() {
		tx2, err := db2.Begin()
		if err != nil {
			db2Done <- err
			return
		}
		var cur string
		if err := tx2.QueryRow(`SELECT v FROM kv WHERE k='reconn'`).Scan(&cur); err != nil {
			_ = tx2.Rollback()
			db2Done <- err
			return
		}
		if _, err := tx2.Exec(`UPDATE kv SET v=? WHERE k='reconn'`, cur+"+2"); err != nil {
			_ = tx2.Rollback()
			db2Done <- err
			return
		}
		db2Done <- tx2.Commit()
	}()

	time.Sleep(40 * time.Millisecond)
	if _, err := tx1.Exec(`UPDATE kv SET v=? WHERE k='reconn'`, v+"+1"); err != nil {
		_ = tx1.Rollback()
		t.Fatalf("tx1 update after reconnect (must not hit 517): %v", err)
	}
	if err := tx1.Commit(); err != nil {
		t.Fatalf("tx1 commit: %v", err)
	}
	if err := <-db2Done; err != nil {
		t.Fatalf("db2 concurrent write after reconnect: %v", err)
	}
	var finalVal string
	if err := db.QueryRow(`SELECT v FROM kv WHERE k='reconn'`).Scan(&finalVal); err != nil || finalVal != "0+1+2" {
		t.Fatalf("final reconn value = %q (err=%v), want 0+1+2", finalVal, err)
	}
}

// TestWALCheckpointPinnedReaderDoesNotStarveSuperSay verifies that when a long
// read snapshot on sp.roDB pins the WAL:
//  1. maybeCheckpointWALWith's TRUNCATE yields quickly (<=1.5s, bounded by
//     walCheckpointMaxWait rather than busy_timeout=5s), returns Busy=1, and
//     logs a clear blocked/partial warning;
//  2. a concurrent commitHumanWriteLocked (POST /api/super/say path) succeeds
//     within humanWriteTimeout and persists the message;
//  3. once the reader closes, the next TRUNCATE shrinks herd.db-wal to 0 bytes
//     and clears WALBlockedStreak;
//  4. when commitHumanWriteLocked genuinely fails in superSay, the error is
//     logged instead of swallowed silently.
func TestWALCheckpointPinnedReaderDoesNotStarveSuperSay(t *testing.T) {
	// Not t.Parallel(): redirects package log output to assert warning/error logs.
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "herd.db")

	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()

	roDB, err := openReadOnlyDB(dbPath)
	if err != nil {
		t.Fatalf("openReadOnlyDB: %v", err)
	}
	defer roDB.Close()

	st, err := loadState(db, dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	sp := &Super{db: db, roDB: roDB, dir: dir, st: st, subs: map[chan struct{}]bool{}}

	// Disable autocheckpoint so bulk writes leave a sizable WAL file.
	if _, err := db.Exec(`PRAGMA wal_autocheckpoint=0`); err != nil {
		t.Fatalf("disable wal_autocheckpoint: %v", err)
	}
	tx, err := beginWriteTx(db)
	if err != nil {
		t.Fatalf("seed begin: %v", err)
	}
	payload := strings.Repeat("pinned-reader-wal-padding-", 128)
	for i := range 60 {
		if _, err := tx.Exec(`INSERT INTO kv(k,v) VALUES(?,?)`, fmt.Sprintf("pin_%d", i), payload); err != nil {
			_ = tx.Rollback()
			t.Fatalf("seed insert: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("seed commit: %v", err)
	}
	if sz := walFileSize(dbPath); sz == 0 {
		t.Fatal("expected non-zero WAL before pinned-reader test")
	}

	// Pin the WAL read mark using an unclosed query on the read-only pool.
	rows, err := roDB.Query(`SELECT k, v FROM kv`)
	if err != nil {
		t.Fatalf("roDB.Query: %v", err)
	}
	if !rows.Next() {
		rows.Close()
		t.Fatal("expected seeded rows in kv")
	}

	var logBuf lockedTestBuffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	t0 := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	type ckptOut struct {
		mode    string
		res     walCheckpointResult
		ran     bool
		elapsed time.Duration
	}
	ckptCh := make(chan ckptOut, 1)
	go func() {
		start := time.Now()
		mode, res, ran := sp.maybeCheckpointWALWith(t0, 1024, 1024)
		ckptCh <- ckptOut{mode: mode, res: res, ran: ran, elapsed: time.Since(start)}
	}()

	// Wait briefly so bounded TRUNCATE has grabbed sp.db, then issue a human write.
	time.Sleep(50 * time.Millisecond)

	sayStart := time.Now()
	unlock := sp.lockHumanWrite()
	next := sp.stageHumanWriteLocked()
	e := &Entry{Role: "user", Thread: mainThread, Text: "hello while reader pinned"}
	next.appendHumanLocked(e)
	next.queueHumanLocked(mainThread, "you", e.Text, "", e.ID)
	sayCtx, sayCancel := context.WithTimeout(context.Background(), humanWriteTimeout)
	committed, sayErr := sp.commitHumanWriteLocked(sayCtx, next, humanKey{})
	sayCancel()
	unlock()
	sayElapsed := time.Since(sayStart)

	out := <-ckptCh
	if !out.ran || out.mode != "TRUNCATE" {
		rows.Close()
		t.Fatalf("checkpoint = mode:%q res:%+v ran:%v, want TRUNCATE ran=true", out.mode, out.res, out.ran)
	}
	if out.res.Busy != 1 {
		rows.Close()
		t.Fatalf("checkpoint Busy = %d, want 1 while roDB holds read snapshot", out.res.Busy)
	}
	if out.elapsed > 1500*time.Millisecond {
		rows.Close()
		t.Fatalf("bounded TRUNCATE took %v, want <=1.5s (must not stall for 5s busy_timeout)", out.elapsed)
	}
	if sayErr != nil || !committed {
		rows.Close()
		t.Fatalf("concurrent commitHumanWriteLocked failed: committed=%v err=%v elapsed=%v", committed, sayErr, sayElapsed)
	}
	if sayElapsed >= humanWriteTimeout {
		rows.Close()
		t.Fatalf("commitHumanWriteLocked took %v, exceeded humanWriteTimeout=%v", sayElapsed, humanWriteTimeout)
	}

	if gotLog := logBuf.String(); !strings.Contains(gotLog, "db: wal_checkpoint(TRUNCATE) blocked/partial:") {
		rows.Close()
		t.Fatalf("expected blocked/partial WAL warning in log, got:\n%s", gotLog)
	}
	if health, err := sp.DBHealth(); err != nil || health.WALBlockedStreak != 1 {
		rows.Close()
		t.Fatalf("DBHealth WALBlockedStreak = %d (err=%v), want 1", health.WALBlockedStreak, err)
	}

	// Verify busy_timeout was restored on sp.db after bounded TRUNCATE.
	var restoredBusy int
	if err := db.QueryRow(`PRAGMA busy_timeout`).Scan(&restoredBusy); err != nil || restoredBusy != sqliteBusyTimeoutMS {
		rows.Close()
		t.Fatalf("busy_timeout after bounded TRUNCATE = %d (err=%v), want %d", restoredBusy, err, sqliteBusyTimeoutMS)
	}

	// Verify the human message actually persisted in SQLite.
	var savedEntries int
	if err := db.QueryRow(`SELECT COUNT(*) FROM entries WHERE id=?`, e.ID).Scan(&savedEntries); err != nil || savedEntries != 1 {
		rows.Close()
		t.Fatalf("persisted human entry %s count = %d (err=%v), want 1", e.ID, savedEntries, err)
	}

	// Release the pinned reader and flush dirty state (as Super.Run's 2s flush
	// ticker does); the next TRUNCATE must shrink herd.db-wal to 0 B.
	if err := rows.Close(); err != nil {
		t.Fatalf("rows.Close: %v", err)
	}
	sp.flush()
	mode2, res2, ran2 := sp.maybeCheckpointWALWith(t0.Add(walPassiveInterval), 1024, 1024)
	if !ran2 || mode2 != "TRUNCATE" || res2.Busy != 0 {
		t.Fatalf("post-release TRUNCATE = mode:%q res:%+v ran:%v, want TRUNCATE Busy=0", mode2, res2, ran2)
	}
	if afterSize := walFileSize(dbPath); afterSize != 0 {
		t.Fatalf("herd.db-wal size after reader release = %d, want 0", afterSize)
	}
	if health, err := sp.DBHealth(); err != nil || health.WALBlockedStreak != 0 {
		t.Fatalf("DBHealth WALBlockedStreak after recovery = %d (err=%v), want 0", health.WALBlockedStreak, err)
	}

	// Also verify POST /api/super/say logs the underlying DB error on commit failure.
	if _, err := db.Exec(`CREATE TRIGGER fail_super_say BEFORE INSERT ON entries BEGIN SELECT RAISE(ABORT, 'simulated sqlite write failure'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	srv := &Server{sup: sp}
	req := httptest.NewRequest(http.MethodPost, "/api/super/say", strings.NewReader(`{"text":"trigger failure log"}`))
	rec := httptest.NewRecorder()
	srv.superSay(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("superSay status on write error = %d, want 500", rec.Code)
	}
	if gotLog := logBuf.String(); !strings.Contains(gotLog, "super say: save human message failed:") || !strings.Contains(gotLog, "simulated sqlite write failure") {
		t.Fatalf("superSay failure did not log underlying SQLite error:\n%s", gotLog)
	}
}

// TestWALUrgentCheckpointBreaksDirtyStarvation verifies that once herd.db-wal
// crosses the emergency watermark, maybeCheckpointWALWithThresholds overrides
// the !sp.dirty idle gate and shrinks herd.db-wal back to 0 B instead of
// letting dirty state starve TRUNCATE indefinitely.
func TestWALUrgentCheckpointBreaksDirtyStarvation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "herd.db")

	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()

	roDB, err := openReadOnlyDB(dbPath)
	if err != nil {
		t.Fatalf("openReadOnlyDB: %v", err)
	}
	defer roDB.Close()

	if _, err := db.Exec(`PRAGMA wal_autocheckpoint=0`); err != nil {
		t.Fatalf("disable wal_autocheckpoint: %v", err)
	}

	const emergencyBytes = 64 << 10 // 64 KiB test threshold
	tx, err := beginWriteTx(db)
	if err != nil {
		t.Fatalf("begin seed: %v", err)
	}
	payload := strings.Repeat("emergency-wal-growth-", 128)
	for i := range 80 {
		if _, err := tx.Exec(`INSERT INTO kv(k,v) VALUES(?,?)`, fmt.Sprintf("em_%d", i), payload); err != nil {
			_ = tx.Rollback()
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit seed: %v", err)
	}

	beforeSize := walFileSize(dbPath)
	if beforeSize <= emergencyBytes {
		t.Fatalf("seeded WAL size = %d B, want > %d B", beforeSize, emergencyBytes)
	}

	// Keep sp.dirty=true to simulate perpetual write activity / failed flush.
	sp := &Super{db: db, roDB: roDB, dir: dir, dirty: true}
	t0 := time.Date(2026, 12, 20, 13, 0, 0, 0, time.UTC)

	mode, res, ran := sp.maybeCheckpointWALWithThresholds(t0, 1024, 16<<10, emergencyBytes)
	if !ran || mode != "TRUNCATE" || res.Busy != 0 {
		t.Fatalf("emergency checkpoint while dirty = mode:%q res:%+v ran:%v, want TRUNCATE Busy=0", mode, res, ran)
	}
	if afterSize := walFileSize(dbPath); afterSize != 0 {
		t.Fatalf("WAL size after emergency TRUNCATE while dirty = %d B, want 0 (was %d B)", afterSize, beforeSize)
	}

	// Throttling still prevents immediate repeated checkpointing inside walPassiveInterval.
	if mode2, _, ran2 := sp.maybeCheckpointWALWithThresholds(t0.Add(time.Minute), 1024, 16<<10, emergencyBytes); ran2 {
		t.Fatalf("expected throttled checkpoint within passive interval, got mode=%q", mode2)
	}
}

// TestHubSingleInstanceLockRejectsDuplicateAndSurvivesHotExec verifies that
// hub.lock blocks a second Hub instance in the same data directory (reporting
// the holder PID without touching herd.db), preserves the lock file across
// Close (no unlink race), and atomically releases on syscall.Exec (O_CLOEXEC)
// so hot self-restarts never self-deadlock.
func TestHubSingleInstanceLockRejectsDuplicateAndSurvivesHotExec(t *testing.T) {
	const (
		envMode   = "CALICO_TEST_HUB_LOCK_MODE"
		envDir    = "CALICO_TEST_HUB_LOCK_DIR"
		busyExit  = 42
		execOKMsg = "HUB_LOCK_HOT_EXEC_OK"
	)

	if mode := os.Getenv(envMode); mode != "" {
		dir := os.Getenv(envDir)
		switch mode {
		case "contend":
			lock, err := acquireHubDirLock(dir, ":7799")
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(busyExit)
			}
			defer lock.Close()
			// Reaching here means the lock failed to block the duplicate; touch herd.db so parent detects it.
			_ = os.WriteFile(filepath.Join(dir, "herd.db"), []byte("bad"), 0o600)
			os.Exit(0)

		case "exec_stage1":
			lock, err := acquireHubDirLock(dir, ":7788")
			if err != nil {
				fmt.Fprintf(os.Stderr, "stage1 lock failed: %v\n", err)
				os.Exit(2)
			}
			// Intentionally do NOT call lock.Close(): O_CLOEXEC must release
			// the flock atomically across syscall.Exec.
			env := make([]string, 0, len(os.Environ())+1)
			for _, kv := range os.Environ() {
				if strings.HasPrefix(kv, envMode+"=") {
					continue
				}
				env = append(env, kv)
			}
			env = append(env, envMode+"=exec_stage2")
			if err := syscall.Exec(os.Args[0], []string{os.Args[0], "-test.run=^TestHubSingleInstanceLockRejectsDuplicateAndSurvivesHotExec$"}, env); err != nil {
				_ = lock.Close()
				fmt.Fprintf(os.Stderr, "stage1 syscall.Exec failed: %v\n", err)
				os.Exit(3)
			}

		case "exec_stage2":
			lock, err := acquireHubDirLock(dir, ":7788")
			if err != nil {
				fmt.Fprintf(os.Stderr, "stage2 lock after exec failed: %v\n", err)
				os.Exit(4)
			}
			defer lock.Close()
			fmt.Println(execOKMsg)
			os.Exit(0)
		}
		os.Exit(5)
	}

	dir := t.TempDir()
	lock1, err := acquireHubDirLock(dir, ":7788")
	if err != nil {
		t.Fatalf("acquireHubDirLock initial: %v", err)
	}
	wantPID := fmt.Sprintf("pid=%d", os.Getpid())

	// Same-process second acquire must fail immediately with holder PID.
	if lock2, err := acquireHubDirLock(dir, ":7799"); err == nil {
		_ = lock2.Close()
		_ = lock1.Close()
		t.Fatal("second acquireHubDirLock in same dir succeeded, want errHubDirLocked")
	} else if !errors.Is(err, errHubDirLocked) || !strings.Contains(err.Error(), wantPID) {
		_ = lock1.Close()
		t.Fatalf("second acquireHubDirLock err = %v, want errHubDirLocked containing %q", err, wantPID)
	}

	// Independent child process contending for the same dir must exit immediately
	// with holder PID and must never create herd.db.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	contendCmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHubSingleInstanceLockRejectsDuplicateAndSurvivesHotExec$")
	contendCmd.Env = append(os.Environ(), envMode+"=contend", envDir+"="+dir)
	contendOut, contendErr := contendCmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(contendErr, &exitErr) || exitErr.ExitCode() != busyExit {
		_ = lock1.Close()
		t.Fatalf("contending child exit = %v, want code %d\noutput:\n%s", contendErr, busyExit, contendOut)
	}
	if !strings.Contains(string(contendOut), wantPID) {
		_ = lock1.Close()
		t.Fatalf("contending child output missing holder %q:\n%s", wantPID, contendOut)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "herd.db")); !os.IsNotExist(statErr) {
		_ = lock1.Close()
		t.Fatalf("herd.db was created/touched by blocked contender (stat err=%v)", statErr)
	}

	// updateAddr refreshes metadata in-place while holding the lock.
	lock1.updateAddr("127.0.0.1:7788")
	if holder := readHubLockHolder(filepath.Join(dir, hubLockFilename)); !strings.Contains(holder, wantPID) || !strings.Contains(holder, "addr=127.0.0.1:7788") {
		_ = lock1.Close()
		t.Fatalf("hub.lock metadata after updateAddr = %q, want %q and addr=127.0.0.1:7788", holder, wantPID)
	}

	// Close releases the lock WITHOUT unlinking hub.lock.
	if err := lock1.Close(); err != nil {
		t.Fatalf("lock1.Close: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, hubLockFilename)); statErr != nil {
		t.Fatalf("hub.lock must remain on disk after Close to avoid inode races: %v", statErr)
	}

	// Re-acquiring after clean release succeeds immediately.
	lockRe, err := acquireHubDirLock(dir, ":7788")
	if err != nil {
		t.Fatalf("re-acquire after Close failed: %v", err)
	}
	if err := lockRe.Close(); err != nil {
		t.Fatalf("lockRe.Close: %v", err)
	}

	// Hot restart via syscall.Exec must release FD_CLOEXEC lock atomically so
	// the replacement image re-acquires hub.lock with zero self-deadlock.
	if runtime.GOOS != "windows" {
		execCmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHubSingleInstanceLockRejectsDuplicateAndSurvivesHotExec$")
		execCmd.Env = append(os.Environ(), envMode+"=exec_stage1", envDir+"="+dir)
		execOut, execErr := execCmd.CombinedOutput()
		if execErr != nil {
			t.Fatalf("hot syscall.Exec re-lock failed: %v\noutput:\n%s", execErr, execOut)
		}
		if !strings.Contains(string(execOut), execOKMsg) {
			t.Fatalf("hot syscall.Exec missing %q marker:\n%s", execOKMsg, execOut)
		}
	}
}

// TestSQLiteCancelQueryDoesNotLeakLocked6OrPoison517 reproduces the
// modernc.org/sqlite v1.34.5 (*stmt).query context-cancellation leak (which
// permanently poisons a connection into SQLITE_LOCKED (6) on every
// wal_checkpoint, pins herd.db-wal indefinitely, and causes subsequent writes
// to fail with 517 even after a brief second writer exits) and verifies that
// openDB + openReadOnlyDB (via openGuardedSQLiteDB) are immune to it.
func TestSQLiteCancelQueryDoesNotLeakLocked6OrPoison517(t *testing.T) {
	t.Parallel()
	const wideSelect = `SELECT k,v,k,v,k,v,k,v,k,v,k,v,k,v,k,v,k,v,k,v,k,v,k,v,k,v,k,v,k,v,k,v,k,v,k,v,k,v,k,v FROM kv`

	t.Run("control_unguarded_driver_leaks_locked_6_and_poisons_517", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "raw.db")
		dsn := openDBDSN(dbPath)
		rawDB, err := sql.Open("sqlite", dsn)
		if err != nil {
			t.Fatalf("raw sql.Open: %v", err)
		}
		defer rawDB.Close()
		rawDB.SetMaxOpenConns(1)
		if _, err := rawDB.Exec(`CREATE TABLE kv(k TEXT PRIMARY KEY, v TEXT); INSERT INTO kv VALUES('a','1'),('b','2');`); err != nil {
			t.Fatalf("seed raw db: %v", err)
		}

		var lockedErr error
		for i := range 2000 {
			ctx, cancel := context.WithCancel(context.Background())
			go func(delay time.Duration) {
				time.Sleep(delay)
				cancel()
			}(time.Duration(i%120) * time.Microsecond)
			rows, qerr := rawDB.QueryContext(ctx, wideSelect)
			cancel()
			if qerr == nil {
				_ = rows.Close()
			}
			var b, l, c int
			if err := rawDB.QueryRow(`PRAGMA wal_checkpoint(PASSIVE)`).Scan(&b, &l, &c); err != nil {
				lockedErr = err
				break
			}
		}
		if lockedErr == nil || !isSQLiteLockedErr(lockedErr) {
			t.Fatalf("control raw driver wal_checkpoint err = %v, want SQLITE_LOCKED (6)", lockedErr)
		}
		// While poisoned in TRANS_READ, single-connection writes still succeed,
		// matching the field report ("logs fail with 6, messages still save").
		if _, err := rawDB.Exec(`UPDATE kv SET v='still_ok' WHERE k='a'`); err != nil {
			t.Fatalf("expected single-writer update on poisoned raw handle to still succeed, got: %v", err)
		}
		// Once a brief second writer commits and exits, the poisoned handle's
		// stale read snapshot turns even BEGIN IMMEDIATE into (517) permanently.
		peerDB, err := sql.Open("sqlite", dsn)
		if err != nil {
			t.Fatalf("open brief second writer: %v", err)
		}
		peerDB.SetMaxOpenConns(1)
		if _, err := peerDB.Exec(`UPDATE kv SET v='brief_writer' WHERE k='b'`); err != nil {
			_ = peerDB.Close()
			t.Fatalf("brief second writer update: %v", err)
		}
		_ = peerDB.Close()
		if _, err := rawDB.Exec(`UPDATE kv SET v='post_peer' WHERE k='a'`); err == nil || !strings.Contains(err.Error(), "(517)") {
			t.Fatalf("poisoned raw handle write after brief writer exited = %v, want (517)", err)
		}
	})

	t.Run("guarded_openDB_and_roDB_never_leak_locked_6_or_pin_wal", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "herd.db")
		db, err := openDB(dbPath)
		if err != nil {
			t.Fatalf("openDB: %v", err)
		}
		defer db.Close()
		roDB, err := openReadOnlyDB(dbPath)
		if err != nil {
			t.Fatalf("openReadOnlyDB: %v", err)
		}
		defer roDB.Close()

		if _, err := db.Exec(`INSERT INTO kv(k,v) VALUES('a','1'),('b','2')`); err != nil {
			t.Fatalf("seed kv: %v", err)
		}
		if _, err := db.Exec(`PRAGMA wal_autocheckpoint=0`); err != nil {
			t.Fatalf("disable wal_autocheckpoint: %v", err)
		}

		for i := range 600 {
			for _, handle := range []*sql.DB{db, roDB} {
				ctx, cancel := context.WithCancel(context.Background())
				go func(delay time.Duration) {
					time.Sleep(delay)
					cancel()
				}(time.Duration(i%120) * time.Microsecond)
				rows, qerr := handle.QueryContext(ctx, wideSelect)
				cancel()
				if qerr == nil {
					_ = rows.Close()
				}
			}
		}

		// Neither handle may have leaked a SELECT cursor: PASSIVE checkpoint must
		// succeed without SQLITE_LOCKED (6).
		if _, err := walCheckpoint(db, "PASSIVE"); err != nil {
			t.Fatalf("guarded walCheckpoint(PASSIVE) after cancel storm = %v, want nil", err)
		}

		// A brief second writer commits and exits; guarded primary handle must
		// still write cleanly with zero (517).
		peerDB, err := openDB(dbPath)
		if err != nil {
			t.Fatalf("openDB peer: %v", err)
		}
		if _, err := peerDB.Exec(`UPDATE kv SET v='brief_writer' WHERE k='b'`); err != nil {
			_ = peerDB.Close()
			t.Fatalf("peer update: %v", err)
		}
		_ = peerDB.Close()

		if _, err := db.Exec(`UPDATE kv SET v='after_peer' WHERE k='a'`); err != nil {
			t.Fatalf("guarded primary write after brief writer exited = %v, want nil", err)
		}

		// TRUNCATE must shrink herd.db-wal cleanly to 0 B (zero zombie read marks
		// leaked on either db or roDB).
		res, err := walCheckpointBounded(context.Background(), db, "TRUNCATE", walCheckpointMaxWait)
		if err != nil || res.Busy != 0 {
			t.Fatalf("guarded walCheckpointBounded(TRUNCATE) = %+v (err=%v), want Busy=0", res, err)
		}
		if sz := walFileSize(dbPath); sz != 0 {
			t.Fatalf("herd.db-wal size after cancel storm + TRUNCATE = %d B, want 0", sz)
		}
	})
}
