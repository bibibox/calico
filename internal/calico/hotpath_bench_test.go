package calico

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Core hot-path Go benchmarks for Calico.
//
// Run all benchmarks in this package with memory allocation stats:
//   go test -bench=. -benchmem -run=^$ ./internal/calico
//
// Run only this suite:
//   go test -bench='^Benchmark(SuperStateWithLive|SuperFlush|LongHistoryQueries|SSEBroadcasterFanout|TerminalScreenParse|MessageEventDispatch)$' -benchmem -run=^$ ./internal/calico

// Package-level sinks prevent the compiler from eliminating benchmarked calls.
var (
	benchSinkInt    int
	benchSinkBool   bool
	benchSinkString string
	benchSinkBytes  []byte
)

type benchDiscardFlusher struct {
	hdr http.Header
}

func (w *benchDiscardFlusher) Header() http.Header {
	if w.hdr == nil {
		w.hdr = http.Header{}
	}
	return w.hdr
}

func (w *benchDiscardFlusher) Write(p []byte) (int, error) {
	return io.Discard.Write(p)
}

func (w *benchDiscardFlusher) WriteHeader(int) {}
func (w *benchDiscardFlusher) Flush()          {}

// buildBenchState constructs a realistic steady-state Hub working set with
// multiple topics, workers (active + recently ended + historical ended),
// queued/delivered triggers, timers, pinned/pending cards, and dismissals.
func buildBenchState(baseNow time.Time, numEntries, numWorkers, numTriggers int) (*State, map[string]liveAgent) {
	st := &State{
		Seq:       numEntries + numTriggers + 100,
		Threads:   map[string]*Thread{},
		Workers:   map[string]*Worker{},
		Dismissed: map[string]bool{},
		Settings: Settings{
			RouterKind:   "claude",
			RouterModel:  "claude-sonnet-4-5",
			RouterEffort: "medium",
			WorkerKind:   "codex",
			WorkerModel:  "gpt-5-codex",
			NotifyLevel:  "normal",
			StallMinutes: 20,
		},
	}

	topics := []string{
		"Release Pipeline",
		"API Refactor",
		"Search Index Tuning",
		"Web UI Smoothness",
		"SQLite Persistence",
		"Worker Lifecycle",
		"Plugin Runtime",
		"Docs & Changelog",
		"Test Coverage",
		"Memory Guard",
		"Auth & Pairing",
		"SSE Broadcaster",
		"Terminal Parser",
		"CLI Ergonomics",
		"Config Schema",
		"Metrics Export",
		"Retry Backoff",
		"Topic Grouping",
	}

	// Seed threads (main + side threads).
	st.Threads[mainThread] = &Thread{
		ID:          mainThread,
		Title:       "Main Conversation",
		Subscribers: []string{"worker-01", "worker-02"},
		LastAt:      baseNow.Add(-2 * time.Minute),
		Triggers:    make([]string, 0, 60),
	}
	for i := 1; i <= 15; i++ {
		tid := fmt.Sprintf("thread-%02d", i)
		st.Threads[tid] = &Thread{
			ID:          tid,
			Title:       topics[i%len(topics)],
			Subscribers: []string{fmt.Sprintf("worker-%02d", (i%max(1, numWorkers))+1)},
			LastAt:      baseNow.Add(-time.Duration(i*15) * time.Minute),
			Triggers:    []string{fmt.Sprintf("t%d", i)},
		}
	}

	// Seed workers across active, blocked, recently ended (<12h), and aged ended (>12h).
	live := map[string]liveAgent{
		routerName: {
			Name:    routerName,
			Pane:    "w0:p0",
			Status:  "idle",
			Ready:   true,
			Kind:    "claude",
			Session: "sess-router-bench-001",
		},
	}
	longReport := strings.Repeat("Verified benchmark suite output and checked edge cases across modules. ", 18)
	longTask := strings.Repeat("Audit hot-path allocations, trace lock hold durations, and summarize findings. ", 14)

	for i := 1; i <= numWorkers; i++ {
		name := fmt.Sprintf("worker-%02d", i)
		paneID := fmt.Sprintf("w%d:p1", i)
		topic := topics[(i-1)%len(topics)]
		created := baseNow.Add(-time.Duration(i*25) * time.Minute)
		originID := fmt.Sprintf("e%d", max(1, (i*7)%max(1, numEntries)))

		w := &Worker{
			Name:        name,
			Label:       fmt.Sprintf("Task %02d", i),
			Kind:        "codex",
			Cwd:         fmt.Sprintf("/workspace/project-%02d", i),
			Task:        longTask,
			Thread:      mainThread,
			PaneID:      paneID,
			WorkspaceID: fmt.Sprintf("w%d", i),
			CreatedBy:   routerName,
			CreatedAt:   created,
			Run:         &[2]string{"gpt-5-codex", "medium"},
			Status:      "working",
			LastReport:  longReport,
			ReportAt:    baseNow.Add(-time.Duration(i*2) * time.Minute),
			OriginEntry: originID,
			Topic:       topic,
			Session:     fmt.Sprintf("sess-worker-%02d", i),
		}

		switch {
		case i <= numWorkers/2:
			status := "working"
			if i%4 == 0 {
				status = "idle"
				idleAt := baseNow.Add(-8 * time.Minute)
				w.IdleSince = &idleAt
			} else if i%5 == 0 {
				status = "blocked"
			}
			w.Status = status
			live[name] = liveAgent{
				Name:    name,
				Pane:    paneID,
				Status:  status,
				Ready:   status == "idle",
				Kind:    w.Kind,
				Session: w.Session,
			}
		case i <= (numWorkers*3)/4:
			w.Status = "done"
			w.Ended = true
			w.EndedAt = baseNow.Add(-time.Duration(i*10) * time.Minute) // recent (<12h)
		default:
			w.Status = "done"
			w.Ended = true
			w.EndedAt = baseNow.Add(-time.Duration(24+i) * time.Hour) // older (>12h)
			w.LastError = strings.Repeat("transient upstream timeout recovered on retry; ", 12)
		}
		st.Workers[name] = w
	}

	// Seed entries with realistic topic chains, reply quotes, options, picks, files, and events.
	st.Entries = make([]*Entry, 0, numEntries)
	rootByTopic := make([]string, len(topics))
	for i := 1; i <= numEntries; i++ {
		id := fmt.Sprintf("e%d", i)
		topicIdx := (i - 1) % len(topics)
		topic := topics[topicIdx]
		at := baseNow.Add(-time.Duration(numEntries-i) * time.Minute)

		role := "calico"
		switch i % 5 {
		case 1:
			role = "user"
		case 4:
			role = "event"
		}

		e := &Entry{
			ID:     id,
			Role:   role,
			Thread: mainThread,
			At:     at,
			Text: fmt.Sprintf(
				"Message #%d for %s: reviewed benchmark counters, verified state snapshot consistency, and queued follow-up step %d.",
				i, topic, i%12,
			),
		}

		if i <= len(topics) || i%3 != 0 {
			e.Topic = topic
		}
		if rootByTopic[topicIdx] == "" {
			rootByTopic[topicIdx] = id
		} else if i%2 == 0 {
			e.Re = &Quote{
				Entry:  rootByTopic[topicIdx],
				Worker: fmt.Sprintf("worker-%02d", (topicIdx%max(1, numWorkers))+1),
				Who:    "Calico",
				Text:   "Earlier update on " + topic,
			}
		}

		if role == "event" {
			e.Ref = fmt.Sprintf("worker-%02d", (topicIdx%max(1, numWorkers))+1)
			e.Tone = "done"
		} else if role == "calico" {
			if i%17 == 0 {
				e.Options = []string{"Proceed with defaults", "Run dry-run first", "Defer until next cycle"}
				if i < numEntries-90 {
					e.Pick = &DecisionPick{State: "picked", Text: e.Options[0], At: at.Add(30 * time.Second)}
					st.Dismissed[id] = true
				} else {
					st.PendingIDs = append(st.PendingIDs, id)
				}
			} else if i%23 == 0 {
				e.Check = true
				if i >= numEntries-80 {
					st.PendingIDs = append(st.PendingIDs, id)
				} else {
					st.Dismissed[id] = true
				}
			}
			if i%19 == 0 {
				e.Files = []string{fmt.Sprintf("/workspace/reports/summary-%03d.md", i)}
			}
			if i%11 == 0 {
				e.Claps = (i % 5) + 1
			}
			if i%29 == 0 {
				st.Pinned = append(st.Pinned, id)
			}
		}
		if i <= numEntries/2 && i%3 == 0 {
			st.Dismissed[id] = true
		}

		st.Entries = append(st.Entries, e)
	}
	if numEntries > 40 {
		st.LastReadEntryID = fmt.Sprintf("e%d", numEntries-25)
	}

	// Seed triggers (mix of delivered and queued chat/worker/timer triggers).
	st.Triggers = make([]*Trigger, 0, numTriggers)
	for i := 1; i <= numTriggers; i++ {
		tid := fmt.Sprintf("t%d", i)
		status := "delivered"
		if i > numTriggers-16 {
			status = "queued"
		}
		source := "chat"
		from := "human"
		targets := []string{routerName}
		ref := fmt.Sprintf("e%d", max(1, numEntries-(numTriggers-i)))
		switch i % 4 {
		case 1:
			source = "worker"
			from = fmt.Sprintf("worker-%02d", (i%max(1, numWorkers))+1)
			ref = from
		case 2:
			source = "timer"
			from = fmt.Sprintf("tm-%d", (i%8)+1)
			ref = from
		case 3:
			source = "webhook:github"
			from = "ci"
			if status == "queued" {
				targets = nil // exercise subscriber fast-path lookup in routeQueuedTriggersLocked
			}
		}
		tr := &Trigger{
			ID:      tid,
			Source:  source,
			Thread:  mainThread,
			From:    from,
			Topic:   topics[i%len(topics)],
			Text:    fmt.Sprintf("Trigger #%d payload for %s from %s with structured details.", i, source, from),
			At:      baseNow.Add(-time.Duration(numTriggers-i) * 15 * time.Second),
			Action:  "respond",
			Status:  status,
			Targets: targets,
			Ref:     ref,
			Entry:   ref,
		}
		st.Triggers = append(st.Triggers, tr)
		if len(st.Threads[mainThread].Triggers) < 60 {
			st.Threads[mainThread].Triggers = append(st.Threads[mainThread].Triggers, tid)
		}
	}

	// Seed timers (disabled or scheduled in the future so ticks remain deterministic).
	for i := 1; i <= 8; i++ {
		lastRun := baseNow.Add(-time.Duration(i) * time.Hour)
		st.Timers = append(st.Timers, &Timer{
			ID:        fmt.Sprintf("tm-%d", i),
			Spec:      "every 2h",
			Thread:    mainThread,
			Text:      fmt.Sprintf("Periodic health verification check #%d", i),
			NextRun:   baseNow.Add(time.Duration(i*15) * time.Minute),
			LastRun:   &lastRun,
			Enabled:   i%4 != 0,
			FireCount: i * 3,
		})
	}

	return st, live
}

func newBenchSuperServer(b *testing.B, baseNow time.Time, numEntries, numWorkers, numTriggers int, withDB bool) (*Server, *Super, map[string]liveAgent) {
	b.Helper()
	dir := b.TempDir()
	var db *sql.DB
	if withDB {
		var err error
		db, err = openDB(filepath.Join(dir, "herd.db"))
		if err != nil {
			b.Fatalf("openDB: %v", err)
		}
		b.Cleanup(func() { _ = db.Close() })
	}

	st, live := buildBenchState(baseNow, numEntries, numWorkers, numTriggers)
	srv := &Server{
		token:   "bench-token",
		home:    dir,
		dataDir: dir,
	}
	sp := &Super{
		s:     srv,
		db:    db,
		dir:   dir,
		st:    st,
		subs:  map[chan struct{}]bool{},
		nowFn: func() time.Time { return baseNow },
		routerRuntime: routerRuntime{
			routerMissedLoaded: true,
			routerUsage:        ctxUsage{Used: 54000, Window: 200000},
		},
		workerRuntime: workerRuntime{
			workerSeenLive: map[string]bool{},
		},
	}
	for name := range live {
		if name != routerName {
			sp.workerSeenLive[name] = true
		}
	}
	srv.sup = sp
	return srv, sp, live
}

// BenchmarkSuperStateWithLive measures snapshot assembly for GET /api/super
// and SSE pushes across a multi-worker, multi-topic working set, both with and
// without JSON serialization.
func BenchmarkSuperStateWithLive(b *testing.B) {
	baseNow := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	srv, _, live := newBenchSuperServer(b, baseNow, 420, 32, 120, false)

	// Sanity check before timing to ensure topics, entries, and workers populate.
	warm := srv.superStateWithLive(live)
	warmJSON, err := json.Marshal(warm)
	if err != nil {
		b.Fatalf("marshal warm superView: %v", err)
	}
	if len(warm.Entries) < 60 || len(warm.Workers) < 16 || len(warm.Topics) == 0 {
		b.Fatalf("unexpected fixture shape: entries=%d workers=%d topics=%d", len(warm.Entries), len(warm.Workers), len(warm.Topics))
	}

	b.Run("ViewOnly", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			v := srv.superStateWithLive(live)
			benchSinkInt = len(v.Entries) + len(v.Workers) + len(v.Topics)
		}
	})

	b.Run("ViewAndJSON", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(warmJSON)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			v := srv.superStateWithLive(live)
			raw, err := json.Marshal(v)
			if err != nil {
				b.Fatal(err)
			}
			benchSinkBytes = raw
		}
	})
}

// BenchmarkSuperFlush measures the state/message persistence hot path
// (cloneStateForFlush + cached SQLite upsert + FTS5 delta sync + trim/prune)
// at the steady-state 600-entry working-set boundary.
func BenchmarkSuperFlush(b *testing.B) {
	baseNow := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	b.Run("IncrementalEntry", func(b *testing.B) {
		_, sp, _ := newBenchSuperServer(b, baseNow, 600, 24, 240, true)
		sp.mu.Lock()
		sp.changedLocked()
		sp.mu.Unlock()
		sp.flush() // warm flushCache so measured ops reflect incremental steady-state flushes

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			sp.mu.Lock()
			id := sp.st.nextID("e")
			sp.st.Entries = append(sp.st.Entries, &Entry{
				ID:     id,
				Role:   "calico",
				Thread: mainThread,
				Topic:  "SQLite Persistence",
				Text:   fmt.Sprintf("Incremental flush benchmark entry %d verifying WAL commit and FTS5 delta sync.", i),
				At:     baseNow.Add(time.Duration(i+1) * time.Second),
				Re: &Quote{
					Entry: "e550",
					Who:   "You",
					Text:  "Check flush persistence latency",
				},
			})
			sp.changedLocked()
			sp.mu.Unlock()

			sp.flush()
		}
	})

	b.Run("WorkerStatusUpdate", func(b *testing.B) {
		_, sp, _ := newBenchSuperServer(b, baseNow, 600, 24, 240, true)
		sp.mu.Lock()
		sp.changedLocked()
		sp.mu.Unlock()
		sp.flush() // warm flushCache

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			sp.mu.Lock()
			w := sp.st.Workers["worker-01"]
			if i%2 == 0 {
				w.Status = "working"
			} else {
				w.Status = "idle"
			}
			w.LastReport = fmt.Sprintf("Completed step %d and verified output checksums.", i)
			w.ReportAt = baseNow.Add(time.Duration(i+1) * time.Second)
			sp.changedLocked()
			sp.mu.Unlock()

			sp.flush()
		}
	})

	b.Run("CloneStateOnly", func(b *testing.B) {
		st, _ := buildBenchState(baseNow, 600, 24, 240)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			cp := cloneStateForFlush(st)
			benchSinkInt = len(cp.Entries) + len(cp.Workers) + len(cp.Triggers)
		}
	})
}

// seedLongHistoryDB inserts totalRows realistic entries into SQLite inside one
// transaction (mixing mainThread, legacy empty-thread rows, and side threads).
func seedLongHistoryDB(b *testing.B, totalRows int) *sql.DB {
	b.Helper()
	db, err := openDB(filepath.Join(b.TempDir(), "long_history.db"))
	if err != nil {
		b.Fatalf("openDB: %v", err)
	}
	b.Cleanup(func() { _ = db.Close() })

	tx, err := db.Begin()
	if err != nil {
		b.Fatalf("begin tx: %v", err)
	}
	stmt, err := tx.Prepare(insertEntrySQL)
	if err != nil {
		_ = tx.Rollback()
		b.Fatalf("prepare insert: %v", err)
	}
	defer stmt.Close()

	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	topics := []string{"Release Pipeline", "API Refactor", "Search Tuning", "UI Motion", "Storage Layer"}

	for i := 1; i <= totalRows; i++ {
		thread := mainThread
		if i%20 == 0 {
			thread = "" // legacy empty thread merged via UNION ALL for mainThread
		} else if i%19 == 0 {
			thread = fmt.Sprintf("thread-%02d", (i%5)+1)
		}
		role := "calico"
		if i%3 == 0 {
			role = "user"
		} else if i%7 == 0 {
			role = "event"
		}
		e := Entry{
			ID:     fmt.Sprintf("e%d", i),
			Role:   role,
			Thread: thread,
			Topic:  topics[i%len(topics)],
			Text:   fmt.Sprintf("History row #%05d discussing %s milestone progress and verification notes.", i, topics[i%len(topics)]),
			At:     base.Add(time.Duration(i) * time.Minute),
			Claps:  i % 4,
		}
		if i > 10 && i%4 == 0 {
			e.Re = &Quote{
				Entry: fmt.Sprintf("e%d", i-5),
				Who:   "You",
				Text:  "Quoted parent message snippet",
			}
		}
		normalizeEntryFeedback(&e)
		raw, err := json.Marshal(&e)
		if err != nil {
			_ = tx.Rollback()
			b.Fatalf("marshal entry %d: %v", i, err)
		}
		if _, err := stmt.Exec(e.ID, i, e.At.Unix(), thread, string(raw), "", "", 0, e.Topic); err != nil {
			_ = tx.Rollback()
			b.Fatalf("insert entry %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatalf("commit seed: %v", err)
	}
	return db
}

// BenchmarkLongHistoryQueries measures SQLite pagination and far-jump queries
// backing GET /api/super/earlier across a 10,000-entry timeline.
func BenchmarkLongHistoryQueries(b *testing.B) {
	const totalRows = 10000
	db := seedLongHistoryDB(b, totalRows)

	b.Run("BackwardPage80", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			es := entryHistory(db, mainThread, 5000, 81)
			if len(es) != 81 {
				b.Fatalf("got %d rows, want 81", len(es))
			}
			benchSinkInt = len(es)
		}
	})

	b.Run("ForwardPage80", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			es, hasNewer := entryHistoryAfter(db, mainThread, 5000, 80)
			if len(es) != 80 || !hasNewer {
				b.Fatalf("got len=%d hasNewer=%v, want 80/true", len(es), hasNewer)
			}
			benchSinkInt = len(es)
		}
	})

	b.Run("FarJumpWindow120", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			es, hasOlder, hasNewer := entryHistoryWindow(db, mainThread, 2500, 120)
			if len(es) < 200 || !hasOlder || !hasNewer {
				b.Fatalf("unexpected window len=%d older=%v newer=%v", len(es), hasOlder, hasNewer)
			}
			benchSinkInt = len(es)
		}
	})

	b.Run("FarJumpUntilRange", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			es, more := entryHistoryUntil(db, mainThread, 9500, 8800, 36, 10000)
			if len(es) < 600 || !more {
				b.Fatalf("unexpected until range len=%d more=%v", len(es), more)
			}
			benchSinkInt = len(es)
		}
	})
}

// BenchmarkSSEBroadcasterFanout measures stateBroadcaster.commitSnapshot
// (change detection, SHA-256 ETag, subscriber notification fanout) combined
// with subscriber snapshot reads and SSE frame formatting across 1/16/64 clients.
func BenchmarkSSEBroadcasterFanout(b *testing.B) {
	baseNow := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	srv, _, live := newBenchSuperServer(b, baseNow, 420, 32, 120, false)

	svA := srv.superStateWithLive(live)
	payloadA, err := json.Marshal(svA)
	if err != nil {
		b.Fatalf("marshal payloadA: %v", err)
	}
	svB := srv.superStateWithLive(live)
	svB.Queued++
	payloadB, err := json.Marshal(svB)
	if err != nil {
		b.Fatalf("marshal payloadB: %v", err)
	}
	payloads := [][]byte{payloadA, payloadB}

	for _, nSubs := range []int{1, 16, 64} {
		b.Run(fmt.Sprintf("Subs_%d", nSubs), func(b *testing.B) {
			bc := &stateBroadcaster{
				gen:     1,
				running: true,
				subs:    make(map[chan struct{}]struct{}, nSubs),
			}
			subs := make([]chan struct{}, nSubs)
			writers := make([]*sseWriter, nSubs)
			lastSeq := make([]uint64, nSubs)
			lastETag := make([]string, nSubs)
			for i := 0; i < nSubs; i++ {
				ch := make(chan struct{}, 1)
				bc.subs[ch] = struct{}{}
				subs[i] = ch
				dw := &benchDiscardFlusher{}
				writers[i] = &sseWriter{w: dw, f: dw}
			}

			b.ReportAllocs()
			b.SetBytes(int64(len(payloadA) * nSubs))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				p := payloads[i&1]
				bc.commitSnapshot(1, true, p, false, nil, nil)
				for j := 0; j < nSubs; j++ {
					<-subs[j]
					snap := bc.snapshot()
					if snap.seq != lastSeq[j] && snap.superETag != lastETag[j] {
						lastSeq[j] = snap.seq
						lastETag[j] = snap.superETag
						if err := writers[j].sendWithID(snap.superETag, "super", snap.superJSON); err != nil {
							b.Fatal(err)
						}
					}
				}
			}
			benchSinkInt = int(bc.snapshot().seq)
		})
	}

	b.Run("UnchangedNoop", func(b *testing.B) {
		bc := &stateBroadcaster{
			gen:     1,
			running: true,
			subs:    make(map[chan struct{}]struct{}, 32),
		}
		for i := 0; i < 32; i++ {
			bc.subs[make(chan struct{}, 1)] = struct{}{}
		}
		bc.commitSnapshot(1, true, payloadA, false, nil, nil)
		for ch := range bc.subs {
			select {
			case <-ch:
			default:
			}
		}

		// Use a distinct backing array with identical bytes so bytes.Equal
		// measures real content comparison (as produced by json.Marshal) rather
		// than pointer-identity short-circuiting.
		payloadACopy := append([]byte(nil), payloadA...)

		b.ReportAllocs()
		b.SetBytes(int64(len(payloadACopy)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			bc.commitSnapshot(1, true, payloadACopy, false, nil, nil)
		}
		benchSinkInt = int(bc.snapshot().seq)
	})
}

// BenchmarkTerminalScreenParse measures high-frequency terminal state parsers
// invoked on captured pane screens: ANSI stripping, approval/dialog detection,
// live activity/liveness extraction, and API/auth-wall/hard-quota scanning.
func BenchmarkTerminalScreenParse(b *testing.B) {
	rawANSIScreen := strings.Join([]string{
		"\x1b]0;⠋ Claude Code — hotpath benchmarks\x07",
		"\x1b[1;34m╭──────────────────────────────────────────────────────────────────╮\x1b[0m",
		"\x1b[32m●\x1b[0m \x1b[1mRead\x1b[0m(\x1b[36minternal/calico/superapi.go\x1b[0m)",
		"\x1b[2m  ⎿  Read 340 lines from superapi.go (lines 310-650)\x1b[0m",
		"\x1b[32m●\x1b[0m \x1b[1mBash\x1b[0m(\x1b[33mgo test -bench=. -benchmem ./internal/calico\x1b[0m)",
		"\x1b[2m  ⎿  goos: linux\x1b[0m",
		"\x1b[2m  ⎿  goarch: amd64\x1b[0m",
		"\x1b[2m  ⎿  PASS ok  github.com/example/calico/internal/calico 1.42s\x1b[0m",
		"\x1b[38;5;214m✻ Thinking… (18s · ↓ 2.4k tokens · esc to interrupt)\x1b[0m",
		"\x1b[2m────────────────────────────────────────────────────────────────────\x1b[0m",
		"\x1b[1m❯\x1b[0m \x1b[2mType a message...\x1b[0m",
		"\x1b[2m  ? for shortcuts · shift+tab to cycle modes\x1b[0m",
	}, "\n")
	rawANSIScreen = strings.Repeat(rawANSIScreen+"\n", 4)

	approvalScreen := strings.Join([]string{
		"● Bash(git status && go test ./internal/calico)",
		"  ⎿  Inspecting workspace state before running tests",
		"────────────────────────────────────────────────────────────────────",
		"Do you want to proceed with running this command in /workspace/demo?",
		"",
		"  ❯ 1. Yes",
		"    2. Yes, and don't ask again for go test commands in this repo",
		"    3. No, and tell the agent what to do differently",
		"",
		"Enter to confirm · Esc to cancel",
	}, "\n")

	proseScreen := strings.Join([]string{
		"Summary of changes completed in this pass:",
		"  1. Added steady-state fixture builder for multi-topic snapshots.",
		"  2. Added SQLite long-history pagination and far-jump queries.",
		"  3. Verified broadcaster fanout across 1, 16, and 64 subscribers.",
		"  4. Confirmed regular unit tests remain unaffected.",
		"────────────────────────────────────────────────────────────────────",
		"❯ ",
		"  ? for shortcuts · shift+tab to cycle modes",
	}, "\n")

	workingScreen := strings.Join([]string{
		"● Search(pattern: \"superStateWithLive\")",
		"  ⎿  Found 6 matches across 3 files",
		"● Edit(internal/calico/hotpath_bench_test.go)",
		"  ⎿  Updated 42 lines",
		"────────────────────────────────────────────────────────────────────",
		"✻ Analyzing allocations… (42s · ↓ 1.8k tokens · esc to interrupt)",
		"────────────────────────────────────────────────────────────────────",
		"❯ ",
		"  ? for shortcuts · esc to interrupt",
	}, "\n")

	errScreen := strings.Join([]string{
		"● Bash(go test ./...)",
		"  ⎿  ok  internal/calico 0.92s",
		"  ⎿  checked rate limit handling docs and retry backoff table",
		"  ⎿  normal stdout mentioning status 200 and quota helper unit test",
		"────────────────────────────────────────────────────────────────────",
		"API Error: 503 Service Unavailable — upstream stream error mid-response",
		"❯ Resend your message to try again",
		"  ? for shortcuts",
	}, "\n")
	const benchTask = "Implement benchmark coverage for hot paths and report baseline timings."

	b.Run("StripANSI", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(rawANSIScreen)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			benchSinkString = stripANSI(rawANSIScreen)
		}
	})

	b.Run("ApprovalAndScreenAsks", func(b *testing.B) {
		if !screenAsks(approvalScreen) || screenAsks(proseScreen) {
			b.Fatalf("unexpected screenAsks sanity result: approval=%v prose=%v", screenAsks(approvalScreen), screenAsks(proseScreen))
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			a := screenAsks(approvalScreen)
			p := screenAsks(proseScreen)
			benchSinkBool = a && !p
		}
	})

	b.Run("ActivityAndLiveness", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			txt, meta, _ := activityLine(workingScreen)
			hasUI, _ := screenHasAgentUI(workingScreen)
			bare := screenLooksLikeBareShell(workingScreen)
			benchSinkString = txt + meta
			benchSinkBool = hasUI && !bare
		}
	})

	b.Run("ErrorAndAuthWallScan", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, auth := detectCLIAuthWall(errScreen)
			_, quota := detectWorkerHardQuotaScreen(errScreen, benchTask)
			stop := agentStopLine(errScreen, "")
			benchSinkBool = auth || quota
			benchSinkString = stop
		}
	})
}

// BenchmarkMessageEventDispatch measures high-frequency message/event dispatch
// hot paths: Super tick reconciliation & trigger routing, router delivery batch
// sorting & prompt formatting, and live JSONL transcript ingestion.
func BenchmarkMessageEventDispatch(b *testing.B) {
	baseNow := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	b.Run("TickReconcileAndRoute", func(b *testing.B) {
		_, sp, live := newBenchSuperServer(b, baseNow, 240, 24, 60, false)
		liveByPane := make(map[string]liveAgent, len(live))
		for _, a := range live {
			liveByPane[a.Pane] = a
		}
		answered := map[string]bool{"": true}
		snapAt := baseNow.Add(-500 * time.Millisecond)

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			plan := sp.snapshotTickState(live, liveByPane, answered, true, snapAt, baseNow)
			benchSinkInt = len(plan.deliveries[routerName]) + len(plan.fin)
		}
	})

	b.Run("RouterBatchAndFormat", func(b *testing.B) {
		st, _ := buildBenchState(baseNow, 120, 12, 48)
		queued := make([]*Trigger, 0, 24)
		for _, tr := range st.Triggers {
			cp := *tr
			cp.Status = "queued"
			cp.Targets = []string{routerName}
			queued = append(queued, &cp)
			if len(queued) == 24 {
				break
			}
		}

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			batch := routerBatchForDelivery(queued, baseNow, 12)
			prompt := formatDeliverPrompt(routerName, false, "", 200, "calico", batch)
			benchSinkString = prompt
		}
	})

	b.Run("TranscriptJSONLParse", func(b *testing.B) {
		claudeLines := [][]byte{
			[]byte(`{"type":"user","timestamp":"2026-12-01T12:00:01.000Z","message":{"content":"Please profile superStateWithLive and summarize the top allocations."}}`),
			[]byte(`{"type":"assistant","timestamp":"2026-12-01T12:00:02.100Z","message":{"id":"msg_01","content":[{"type":"thinking","thinking":"Let us inspect superapi.go and state_broadcaster.go to locate the serialization hot path."}]}}`),
			[]byte(`{"type":"assistant","timestamp":"2026-12-01T12:00:02.400Z","message":{"id":"msg_01","content":[{"type":"tool_use","id":"call_01","name":"Read","input":{"file_path":"internal/calico/superapi.go","offset":310,"limit":120}}]}}`),
			[]byte(`{"type":"user","timestamp":"2026-12-01T12:00:02.600Z","message":{"content":[{"type":"tool_result","tool_use_id":"call_01","content":"func (s *Server) superStateWithLive(live map[string]liveAgent) superView { ... }"}]}}`),
			[]byte(`{"type":"assistant","timestamp":"2026-12-01T12:00:03.000Z","message":{"id":"msg_02","content":[{"type":"text","text":"Located superStateWithLive in internal/calico/superapi.go."}]}}`),
			[]byte(`{"type":"assistant","timestamp":"2026-12-01T12:00:03.300Z","message":{"id":"msg_02","content":[{"type":"text","text":"Next, checking cloneStateForFlush and saveStateCachedWithSearchDelta in db.go."}]}}`),
		}
		codexLines := [][]byte{
			[]byte(`{"type":"response_item","timestamp":"2026-12-01T12:01:00.000Z","payload":{"type":"message","role":"user","content":[{"text":"Run the benchmark suite and record baseline ns/op and B/op."}]}}`),
			[]byte(`{"type":"response_item","timestamp":"2026-12-01T12:01:01.000Z","payload":{"type":"reasoning","summary":[{"type":"summary_text","text":"Checking go test benchmark invocation flags and verifying zero test regressions."}]}}`),
			[]byte(`{"type":"response_item","timestamp":"2026-12-01T12:01:01.500Z","payload":{"type":"function_call","name":"exec_command","call_id":"fc_01","arguments":{"cmd":"go test -bench=. -benchmem -run=^$ ./internal/calico"}}}`),
			[]byte(`{"type":"response_item","timestamp":"2026-12-01T12:01:03.200Z","payload":{"type":"function_call_output","call_id":"fc_01","output":"Process exited with code 0\nPASS\nok\tgithub.com/example/calico/internal/calico\t2.10s"}}`),
			[]byte(`{"type":"response_item","timestamp":"2026-12-01T12:01:04.000Z","payload":{"type":"message","role":"assistant","content":[{"text":"All benchmarks passed and baseline metrics have been recorded."}]}}`),
		}

		// Repeat into a realistic ~44-line streaming window.
		claudeBatch := make([][]byte, 0, len(claudeLines)*4)
		codexBatch := make([][]byte, 0, len(codexLines)*4)
		var totalBytes int64
		for rep := 0; rep < 4; rep++ {
			for _, ln := range claudeLines {
				claudeBatch = append(claudeBatch, ln)
				totalBytes += int64(len(ln))
			}
			for _, ln := range codexLines {
				codexBatch = append(codexBatch, ln)
				totalBytes += int64(len(ln))
			}
		}

		b.ReportAllocs()
		b.SetBytes(totalBytes)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			tc := newTranscript("", "claude")
			for _, ln := range claudeBatch {
				tc.claudeLine(ln)
			}
			tx := newTranscript("", "codex")
			for _, ln := range codexBatch {
				tx.codexLine(ln)
			}
			benchSinkInt = len(tc.msgs) + len(tx.msgs)
		}
	})
}
