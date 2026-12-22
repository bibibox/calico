package calico

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Everything the super-agent keeps must survive a restart.
func TestStateRoundTrip(t *testing.T) {
	t.Parallel()
	db, err := openDB(filepath.Join(t.TempDir(), "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().Truncate(time.Second)

	st := defaultState("/home/x")
	st.Seq = 7
	st.Triggers = append(st.Triggers, &Trigger{ID: "t1", Source: "chat", Thread: mainThread, Text: "hi", At: now, Status: "queued"})
	st.Threads[mainThread] = &Thread{ID: mainThread, LastAt: now}
	st.Workers["w1"] = &Worker{Name: "w1", Kind: "claude", CreatedAt: now, Status: "working"}
	st.Entries = append(st.Entries, &Entry{ID: "e2", Role: "calico", Thread: mainThread, Text: "ok", At: now})
	st.Timers = append(st.Timers, &Timer{ID: "m3", Spec: "daily 09:00", Text: "check", NextRun: now, Enabled: true})
	st.Settings.RouterKind = "codex"
	if err := saveState(db, st, nil); err != nil {
		t.Fatal(err)
	}

	got, err := loadState(db, "/home/x")
	if err != nil {
		t.Fatal(err)
	}
	if got.Seq != 7 || len(got.Triggers) != 1 || got.Workers["w1"] == nil || len(got.Entries) != 1 || len(got.Timers) != 1 || got.Settings.RouterKind != "codex" {
		t.Fatalf("lost state: seq=%d triggers=%d workers=%v entries=%d timers=%d router=%q",
			got.Seq, len(got.Triggers), got.Workers, len(got.Entries), len(got.Timers), got.Settings.RouterKind)
	}

	if err := saveState(db, got, []string{"m3"}); err != nil {
		t.Fatal(err)
	}
	got, _ = loadState(db, "/home/x")
	if len(got.Timers) != 0 {
		t.Fatalf("deleted timer came back")
	}
}

// The removed project Dream's history row is read as nothing, neither a
// custom timer nor a routine, and stays as it was through a save.
func TestRemovedRoutineRowIgnored(t *testing.T) {
	t.Parallel()
	db, err := openDB(filepath.Join(t.TempDir(), "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const id, row = "builtin:project_dream", `{"id":"builtin:project_dream","builtin":true,"kind":"project_dream","spec":"","thread":"main",` +
		`"runs":[{"fired_at":"2026-12-20T04:00:00Z","status":"running","project_runs":[{"id":"p1"}]}]}`
	if _, err := db.Exec(`INSERT INTO timers(id,data) VALUES(?,?)`, id, row); err != nil {
		t.Fatal(err)
	}
	st, err := loadState(db, "/home/x")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Timers) != 0 || st.BuiltinTimers["project_dream"] != nil {
		t.Fatalf("removed routine loaded: timers %v, builtin %v", st.Timers, st.BuiltinTimers)
	}
	if err := saveState(db, st, nil); err != nil {
		t.Fatal(err)
	}
	var kept string
	if err := db.QueryRow(`SELECT data FROM timers WHERE id = ?`, id).Scan(&kept); err != nil || kept != row {
		t.Fatalf("row after a save: %q %v", kept, err)
	}
}

func explainQueryPlan(t *testing.T, db *sql.DB, q string, args ...any) []string {
	t.Helper()
	rows, err := db.Query("EXPLAIN QUERY PLAN "+q, args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN %q: %v", q, err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows err: %v", err)
	}
	return details
}

func TestEntryHistoryExplainQueryPlanNoTempBTree(t *testing.T) {
	t.Parallel()
	db, err := openDB(filepath.Join(t.TempDir(), "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO entries(id,n,at,thread,data) VALUES(?,?,?,?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for i := 1; i <= 2000; i++ {
		th := mainThread
		if i%40 == 0 {
			th = "" // legacy empty-thread main entry
		} else if i%13 == 0 {
			th = "peer:demo"
		}
		at := base.Add(time.Duration(i) * time.Second)
		raw := fmt.Sprintf(`{"id":"e%d","role":"calico","thread":%q,"text":"msg %d","at":%q}`, i, th, i, at.Format(time.RFC3339))
		if _, err := stmt.Exec(fmt.Sprintf("e%d", i), i, at.Unix(), th, raw); err != nil {
			t.Fatal(err)
		}
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ANALYZE`); err != nil {
		t.Fatal(err)
	}

	type planCase struct {
		name string
		q    string
		args []any
	}
	q1, a1 := entryHistoryQuery(mainThread, 1800, 50)
	q2, a2 := entryHistoryQuery("peer:demo", 1800, 50)
	q3, a3 := entryHistoryUntilQuery(mainThread, 1800, 1500, 100)
	q4, a4 := entryHistoryAfterQuery(mainThread, 1500, 50)
	q5, a5 := entryHistoryFromQuery(mainThread, 1500, 50)
	q6, a6 := threadEntriesQuery(mainThread)

	cases := []planCase{
		{"entryHistory(main)", q1, a1},
		{"entryHistory(peer)", q2, a2},
		{"entryHistoryUntil(main)", q3, a3},
		{"entryHistoryAfter(main)", q4, a4},
		{"entryHistoryFrom(main)", q5, a5},
		{"threadEntries(main)", q6, a6},
	}
	for _, tc := range cases {
		plan := explainQueryPlan(t, db, tc.q, tc.args...)
		joined := strings.Join(plan, "\n")
		t.Logf("%s plan:\n%s", tc.name, joined)
		if strings.Contains(joined, "USE TEMP B-TREE FOR ORDER BY") {
			t.Fatalf("%s must not use temp B-tree for ORDER BY:\n%s", tc.name, joined)
		}
		if strings.Contains(joined, "MULTI-INDEX OR") {
			t.Fatalf("%s must not fall back to MULTI-INDEX OR:\n%s", tc.name, joined)
		}
		if !strings.Contains(joined, "USING INDEX entries_thread") {
			t.Fatalf("%s must use entries_thread index:\n%s", tc.name, joined)
		}
	}

	// Functional check: interleaved chat:main and legacy "" rows merge cleanly in order,
	// excluding peer:demo rows.
	hist := entryHistory(db, mainThread, 85, 10)
	if len(hist) != 10 {
		t.Fatalf("entryHistory len = %d, want 10", len(hist))
	}
	// Expected descending IDs < 85 skipping multiples of 13 (78): 84,83,82,81,80(legacy ""),79,77,76,75,74.
	wantIDs := []string{"e84", "e83", "e82", "e81", "e80", "e79", "e77", "e76", "e75", "e74"}
	for i, want := range wantIDs {
		if hist[i].ID != want {
			t.Fatalf("hist[%d] = %s, want %s", i, hist[i].ID, want)
		}
	}
	if hist[4].Thread != "" {
		t.Fatalf("hist[4] (e80) thread = %q, want legacy empty thread", hist[4].Thread)
	}

	peerHist := entryHistory(db, "peer:demo", 85, 3)
	if len(peerHist) != 3 || peerHist[0].ID != "e78" || peerHist[1].ID != "e65" || peerHist[2].ID != "e52" {
		t.Fatalf("peer entryHistory = %+v, want [e78 e65 e52]", peerHist)
	}

	after, hasNewer := entryHistoryAfter(db, mainThread, 77, 4)
	if !hasNewer || len(after) != 4 || after[0].ID != "e79" || after[1].ID != "e80" || after[2].ID != "e81" || after[3].ID != "e82" {
		t.Fatalf("entryHistoryAfter = len:%d hasNewer:%v first:%v", len(after), hasNewer, after)
	}

	win, hasOlder, hasNewerWin := entryHistoryWindow(db, mainThread, 80, 2)
	if !hasOlder || !hasNewerWin || len(win) != 5 {
		t.Fatalf("entryHistoryWindow = len:%d hasOlder:%v hasNewer:%v", len(win), hasOlder, hasNewerWin)
	}
	wantWin := []string{"e77", "e79", "e80", "e81", "e82"}
	for i, want := range wantWin {
		if win[i].ID != want {
			t.Fatalf("win[%d] = %s, want %s", i, win[i].ID, want)
		}
	}
}

func TestWALCheckpointPeriodicAndTruncate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "herd.db")
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Disable SQLite auto-checkpoint during seeding so WAL visibly grows.
	if _, err := db.Exec(`PRAGMA wal_autocheckpoint=0`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	payload := strings.Repeat("wal-frame-padding-", 128)
	for i := 0; i < 60; i++ {
		if _, err := tx.Exec(`INSERT INTO kv(k,v) VALUES(?,?)`, fmt.Sprintf("k%d", i), payload); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	beforeSize := walFileSize(dbPath)
	if beforeSize == 0 {
		t.Fatalf("expected non-zero WAL file after bulk insert, got 0")
	}

	sp := &Super{db: db, dir: dir, dirty: true}
	t0 := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

	// While dirty (busy), only lightweight PASSIVE runs; TRUNCATE is deferred.
	mode, res, ran := sp.maybeCheckpointWALWith(t0, 1024, 1<<20)
	if !ran || mode != "PASSIVE" || res.Busy != 0 {
		t.Fatalf("dirty checkpoint = mode:%q res:%+v ran:%v, want PASSIVE", mode, res, ran)
	}
	// Repeat inside walPassiveInterval is throttled.
	if mode2, _, ran2 := sp.maybeCheckpointWALWith(t0.Add(time.Minute), 1024, 1<<20); ran2 {
		t.Fatalf("expected throttled checkpoint within passive interval, got mode=%q", mode2)
	}

	// Once idle and WAL exceeds minTruncateBytes, TRUNCATE shrinks herd.db-wal to 0.
	sp.dirty = false
	mode, res, ran = sp.maybeCheckpointWALWith(t0.Add(walPassiveInterval), 1024, 1<<20)
	if !ran || mode != "TRUNCATE" || res.Busy != 0 {
		t.Fatalf("idle truncate = mode:%q res:%+v ran:%v, want TRUNCATE", mode, res, ran)
	}
	if afterSize := walFileSize(dbPath); afterSize != 0 {
		t.Fatalf("WAL size after TRUNCATE = %d bytes, want 0 (was %d)", afterSize, beforeSize)
	}
}
