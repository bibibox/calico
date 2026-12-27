package calico

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAtHardAutoCompactRedLineFallbackToWindow(t *testing.T) {
	t.Parallel()

	// 1. Direct unit checks: AutoCompactWindow==0 falls back to safeAutoCompactTokens(Window).
	// For 384K window: safeAutoCompactTokens(384000) = min(ceil(384000*82%)=314880, 384000-50000=334000) = 314880.
	if got := safeAutoCompactTokens(384000); got != 314880 {
		t.Fatalf("safeAutoCompactTokens(384000) = %d, want 314880", got)
	}
	cases := []struct {
		name string
		u    ctxUsage
		want bool
	}{
		{"zero usage", ctxUsage{Used: 0, Window: 384000}, false},
		{"zero windows", ctxUsage{Used: 320000}, false},
		{"soft cap band below 82pct fallback", ctxUsage{Used: 280000, Window: 384000}, false},
		{"just below 384K fallback red line", ctxUsage{Used: 314879, Window: 384000}, false},
		{"at 384K fallback red line", ctxUsage{Used: 314880, Window: 384000}, true},
		{"above 384K fallback red line (360K)", ctxUsage{Used: 360000, Window: 384000}, true},
		{"explicit AutoCompactWindow takes precedence", ctxUsage{Used: 250000, Window: 384000, AutoCompactWindow: 300000}, true},
		{"below explicit AutoCompactWindow even if high", ctxUsage{Used: 240000, Window: 384000, AutoCompactWindow: 300000}, false},
	}
	for _, tc := range cases {
		if got := atHardAutoCompactRedLine(tc.u); got != tc.want {
			t.Fatalf("%s: atHardAutoCompactRedLine(%+v) = %v, want %v", tc.name, tc.u, got, tc.want)
		}
	}

	// 2. End-to-end tickRouter preemption when AutoCompactWindow==0 (e.g. agy 384K window).
	newAgyTickEnv := func(t *testing.T, used, rotatePct int) (*Super, *workerErrMockHerdr, time.Time) {
		t.Helper()
		_, sp, mock, _ := newQuotaFallbackTestEnv(t, "❯ \n")
		now := time.Now()
		sp.nowFn = func() time.Time { return now }
		sp.routerDebounceDisabled = true
		sp.st.Settings.RouterKind = "agy"
		sp.st.Settings.RotatePct = rotatePct
		sp.routerLaunchAt = now.Add(-15 * time.Minute)
		sp.routerLaunching = false

		sid := fmt.Sprintf("11111111-2222-3333-4444-%012d", used)
		writeTestAgyUsage(t, sp.s.home, sid, used, 384000, now)
		mock.mu.Lock()
		mock.panes[0].kind = "agy"
		mock.panes[0].status = "idle"
		mock.panes[0].session = sid
		mock.mu.Unlock()
		return sp, mock, now
	}

	t.Run("soft cap band (280K/384K, AutoCompactWindow=0) still lets human message go first", func(t *testing.T) {
		t.Parallel()
		sp, mock, now := newAgyTickEnv(t, 280000, 75)
		sp.mu.Lock()
		sp.routerAskedAt = now.Add(-10 * time.Second)
		human := sp.ingestLocked("chat", mainThread, "you", "quick check", "", routerName, "")
		sp.mu.Unlock()

		sp.tickRouter(context.Background())

		sp.mu.Lock()
		ho := sp.handover
		status := human.Status
		sp.mu.Unlock()
		if ho != nil {
			t.Fatalf("expected human priority below fallback hard red line, got handover=%+v", ho)
		}
		if status != "delivered" {
			t.Fatalf("human status = %q, want delivered", status)
		}
		mock.mu.Lock()
		n := len(mock.prompts)
		mock.mu.Unlock()
		if n != 1 {
			t.Fatalf("prompt count = %d, want 1", n)
		}
	})

	t.Run("hard fallback red line (320K/384K, AutoCompactWindow=0) preempts queued human message", func(t *testing.T) {
		t.Parallel()
		sp, mock, now := newAgyTickEnv(t, 320000, 75)
		sp.mu.Lock()
		sp.routerAskedAt = now.Add(-10 * time.Second)
		human := sp.ingestLocked("chat", mainThread, "you", "follow up while high ctx", "", routerName, "")
		sp.mu.Unlock()

		sp.tickRouter(context.Background())

		sp.mu.Lock()
		ho := sp.handover
		status := human.Status
		used := sp.routerUsage.Used
		acWin := sp.routerUsage.AutoCompactWindow
		sp.mu.Unlock()
		if used != 320000 || acWin != 0 {
			t.Fatalf("expected routerUsage=(320000, AutoCompactWindow=0), got used=%d acWin=%d", used, acWin)
		}
		if ho == nil {
			t.Fatal("expected fallback hard red line to trigger handover ahead of queued human message")
		}
		if status != "queued" {
			t.Fatalf("human trigger must stay queued during handover, got %q", status)
		}
		mock.mu.Lock()
		prompts := append([]struct{ target, text string }(nil), mock.prompts...)
		mock.mu.Unlock()
		if len(prompts) != 1 || !strings.Contains(prompts[0].text, "[calico] Handover.") {
			t.Fatalf("expected single handover prompt, got %+v", prompts)
		}
	})

	t.Run("RotatePct=-1 disables fallback hard red line handover completely", func(t *testing.T) {
		t.Parallel()
		sp, _, now := newAgyTickEnv(t, 360000, -1)
		sp.mu.Lock()
		sp.routerAskedAt = now.Add(-10 * time.Second)
		human := sp.ingestLocked("chat", mainThread, "you", "rotation disabled", "", routerName, "")
		sp.mu.Unlock()

		sp.tickRouter(context.Background())

		sp.mu.Lock()
		ho := sp.handover
		status := human.Status
		sp.mu.Unlock()
		if ho != nil {
			t.Fatalf("RotatePct=-1 must not trigger handover, got %+v", ho)
		}
		if status != "delivered" {
			t.Fatalf("human status = %q, want delivered when RotatePct=-1", status)
		}
	})
}

func TestContextUsageAgyDBAndWALCacheInvalidation(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	sid := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	agyHome := filepath.Join(home, ".gemini", "antigravity-cli")
	logsDir := filepath.Join(agyHome, "brain", sid, ".system_generated", "logs")
	convDir := filepath.Join(agyHome, "conversations")
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(convDir, 0o700); err != nil {
		t.Fatal(err)
	}
	trPath := filepath.Join(logsDir, "transcript.jsonl")
	if err := os.WriteFile(trPath, []byte(`{"type":"user","text":"hello"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(convDir, sid+".db")
	conn, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0;`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB)`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO gen_metadata (idx, data) VALUES (1, ?)`, encodeTestAgyMeter(120000, 384000)); err != nil {
		t.Fatal(err)
	}

	// Initial read populates usageCache.
	u1 := contextUsage(trPath, "agy", 0)
	if u1.Used != 120000 || u1.Window != 384000 {
		t.Fatalf("initial agy contextUsage = %+v, want Used=120000 Window=384000", u1)
	}

	// Write a newer gen_metadata row in WAL mode WITHOUT touching transcript.jsonl.
	// With wal_autocheckpoint=0, the new row lives in conversations/<id>.db-wal.
	if _, err := conn.Exec(`INSERT INTO gen_metadata (idx, data) VALUES (2, ?)`, encodeTestAgyMeter(330000, 384000)); err != nil {
		t.Fatal(err)
	}
	if walFI, err := os.Stat(dbPath + "-wal"); err != nil || walFI.Size() == 0 {
		t.Fatalf("expected non-empty .db-wal after WAL insert: err=%v fi=%v", err, walFI)
	}

	u2 := contextUsage(trPath, "agy", 0)
	if u2.Used != 330000 || u2.Window != 384000 {
		t.Fatalf("post-WAL agy contextUsage = %+v, want Used=330000 Window=384000 (stale cache hit!)", u2)
	}

	// Checkpoint WAL into main .db and write another row without touching transcript.jsonl.
	if _, err := conn.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO gen_metadata (idx, data) VALUES (3, ?)`, encodeTestAgyMeter(355000, 384000)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`); err != nil {
		t.Fatal(err)
	}
	u3 := contextUsage(trPath, "agy", 0)
	if u3.Used != 355000 || u3.Window != 384000 {
		t.Fatalf("post-checkpoint .db agy contextUsage = %+v, want Used=355000 Window=384000", u3)
	}
}

func TestComputeRouterHealthUpstreamCapsAndStallZero(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	hubStart := base.Add(-1 * time.Hour)

	check := func(stallMin int, localWork, retrying bool, silent time.Duration) string {
		since := base.Add(-silent)
		return computeRouterHealthWithLocalWork(
			"working", true, false, false, retrying, false, false, false, localWork,
			since, since, since, hubStart, 3, stallMin, base,
		).Health
	}

	// Default StallMinutes=12, no local child process -> capped at 2m (slow) / 5m (stuck).
	if h := check(12, false, false, 119*time.Second); h != routerHealthActive {
		t.Fatalf("12m no-local @ 1m59s = %q, want active", h)
	}
	if h := check(12, false, false, 2*time.Minute); h != routerHealthSlow {
		t.Fatalf("12m no-local @ 2m00s = %q, want slow", h)
	}
	if h := check(12, false, false, 4*time.Minute+59*time.Second); h != routerHealthSlow {
		t.Fatalf("12m no-local @ 4m59s = %q, want slow", h)
	}
	if h := check(12, false, false, 5*time.Minute); h != routerHealthStuck {
		t.Fatalf("12m no-local @ 5m00s = %q, want stuck", h)
	}

	// Default StallMinutes=12 WITH local child process -> uncapped 30% (3m36s) / 60% (7m12s).
	if h := check(12, true, false, 2*time.Minute); h != routerHealthActive {
		t.Fatalf("12m local-work @ 2m00s = %q, want active", h)
	}
	if h := check(12, true, false, 3*time.Minute+35*time.Second); h != routerHealthActive {
		t.Fatalf("12m local-work @ 3m35s = %q, want active", h)
	}
	if h := check(12, true, false, 3*time.Minute+36*time.Second); h != routerHealthSlow {
		t.Fatalf("12m local-work @ 3m36s = %q, want slow", h)
	}
	if h := check(12, true, false, 5*time.Minute); h != routerHealthSlow {
		t.Fatalf("12m local-work @ 5m00s = %q, want slow", h)
	}
	if h := check(12, true, false, 7*time.Minute+11*time.Second); h != routerHealthSlow {
		t.Fatalf("12m local-work @ 7m11s = %q, want slow", h)
	}
	if h := check(12, true, false, 7*time.Minute+12*time.Second); h != routerHealthStuck {
		t.Fatalf("12m local-work @ 7m12s = %q, want stuck", h)
	}

	// Small StallMinutes=4 -> min(30%=1m12s, 2m)=1m12s and min(60%=2m24s, 5m)=2m24s.
	if h := check(4, false, false, 71*time.Second); h != routerHealthActive {
		t.Fatalf("4m no-local @ 1m11s = %q, want active", h)
	}
	if h := check(4, false, false, 72*time.Second); h != routerHealthSlow {
		t.Fatalf("4m no-local @ 1m12s = %q, want slow", h)
	}
	if h := check(4, false, false, 143*time.Second); h != routerHealthSlow {
		t.Fatalf("4m no-local @ 2m23s = %q, want slow", h)
	}
	if h := check(4, false, false, 144*time.Second); h != routerHealthStuck {
		t.Fatalf("4m no-local @ 2m24s = %q, want stuck", h)
	}

	// StallMinutes=0 disables silence escalation completely (both 2m/5m caps and long silence).
	for _, d := range []time.Duration{2 * time.Minute, 5 * time.Minute, 30 * time.Minute} {
		if h := check(0, false, false, d); h != routerHealthActive {
			t.Fatalf("StallMinutes=0 @ %v = %q, want active", d, h)
		}
	}
	// Explicit retrying still reports slow even when StallMinutes=0.
	if h := check(0, false, true, 10*time.Second); h != routerHealthSlow {
		t.Fatalf("StallMinutes=0 + retrying = %q, want slow", h)
	}
}

func TestWatchRouterTranscriptClockAndLazyLocalWorkProbe(t *testing.T) {
	t.Parallel()

	newAgyWatchEnv := func(t *testing.T, withTranscript bool) (*Super, *workerErrMockHerdr, string, string, *atomic.Int32, *atomic.Bool) {
		t.Helper()
		_, sp, mock, _ := newQuotaFallbackTestEnv(t, "Working 1s\n")
		sp.st.Settings.RouterKind = "agy"
		sp.st.Settings.StallMinutes = 12
		t0 := time.Date(2026, 12, 23, 11, 0, 0, 0, time.UTC)
		sp.hubStartAt = t0.Add(-1 * time.Hour)
		sp.routerAskedAt = t0
		sp.routerWorkingSince = t0

		var probes atomic.Int32
		var hasLocal atomic.Bool
		sp.watchdogLocalWorkFn = func(_ context.Context, _, _ string) bool {
			probes.Add(1)
			return hasLocal.Load()
		}

		sid := "fedcba98-7654-3210-fedc-ba9876543210"
		mock.mu.Lock()
		mock.panes[0].kind = "agy"
		mock.panes[0].status = "working"
		mock.panes[0].session = sid
		mock.mu.Unlock()

		var dbPath string
		if withTranscript {
			agyHome := filepath.Join(sp.s.home, ".gemini", "antigravity-cli")
			logsDir := filepath.Join(agyHome, "brain", sid, ".system_generated", "logs")
			convDir := filepath.Join(agyHome, "conversations")
			if err := os.MkdirAll(logsDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(convDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(logsDir, "transcript.jsonl"), []byte(`{"type":"user","text":"go"}`+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			dbPath = filepath.Join(convDir, sid+".db")
			conn, err := sql.Open("sqlite", dbPath)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conn.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB); INSERT INTO gen_metadata (idx, data) VALUES (1, ?);`, encodeTestAgyMeter(100000, 384000)); err != nil {
				conn.Close()
				t.Fatal(err)
			}
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
		}
		return sp, mock, sid, dbPath, &probes, &hasLocal
	}

	t.Run("bound agy transcript and db-wal resist screen noise, lazily probe once at 2m, and advance on real WAL write", func(t *testing.T) {
		t.Parallel()
		sp, mock, sid, dbPath, probes, hasLocal := newAgyWatchEnv(t, true)
		hasLocal.Store(false)
		t0 := time.Date(2026, 12, 23, 11, 0, 0, 0, time.UTC)
		stall := 12 * time.Minute
		live := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "w1:p1", Kind: "agy", Status: "working", Session: sid},
		}

		// Tick 1 (t=0): baseline captured, zero local-work probes.
		sp.watchRouter(context.Background(), live, stall, false, t0)
		if probes.Load() != 0 {
			t.Fatalf("t=0 probes = %d, want 0", probes.Load())
		}

		// Tick 2 (t=1m): terminal shows reconnect noise + spinner + follow-up echo.
		// Because bound transcript/.db did NOT change, silence clock MUST NOT reset!
		mock.mu.Lock()
		mock.panes[0].screen = "⠋ connection reset by peer\nRetrying (attempt 2/5)...\n> user follow-up echo\n"
		mock.mu.Unlock()
		sp.watchRouter(context.Background(), live, stall, false, t0.Add(1*time.Minute))
		sp.mu.Lock()
		since1 := sp.lastScreen[routerName].since
		h1 := sp.routerHealthLocked(true, "working", false, t0.Add(1*time.Minute)).Health
		sp.mu.Unlock()
		if !since1.Equal(t0) {
			t.Fatalf("screen noise reset silence clock: got %v, want %v", since1, t0)
		}
		if probes.Load() != 0 {
			t.Fatalf("t=1m probes = %d, want 0 (must not probe before 2m)", probes.Load())
		}
		if h1 != routerHealthActive {
			t.Fatalf("t=1m health = %q, want active", h1)
		}

		// Tick 3 (t=2m): more terminal noise; lazy probe fires ONCE -> slow!
		mock.mu.Lock()
		mock.panes[0].screen = "⠙ TLS handshake timeout\nRetrying (attempt 3/5)...\n"
		mock.mu.Unlock()
		sp.watchRouter(context.Background(), live, stall, false, t0.Add(2*time.Minute))
		if probes.Load() != 1 {
			t.Fatalf("t=2m probes = %d, want 1", probes.Load())
		}
		sp.mu.Lock()
		h2 := sp.routerHealthLocked(true, "working", false, t0.Add(2*time.Minute)).Health
		sp.mu.Unlock()
		if h2 != routerHealthSlow {
			t.Fatalf("t=2m health = %q, want slow", h2)
		}

		// Tick 4 (t=3m) and Tick 5 (t=5m): still zero extra probes; escalates to stuck at 5m,
		// and does NOT fire aggressive Esc nudge before StallMinutes (12m).
		mock.mu.Lock()
		mock.panes[0].screen = "⠹ Retrying (attempt 4/5)...\n"
		mock.mu.Unlock()
		sp.watchRouter(context.Background(), live, stall, false, t0.Add(3*time.Minute))
		mock.mu.Lock()
		mock.panes[0].screen = "⠸ Retrying (attempt 5/5)...\n"
		mock.mu.Unlock()
		sp.watchRouter(context.Background(), live, stall, false, t0.Add(5*time.Minute))
		if probes.Load() != 1 {
			t.Fatalf("t=5m probes = %d, want 1 (must not rescan when localWork=false)", probes.Load())
		}
		sp.mu.Lock()
		h5 := sp.routerHealthLocked(true, "working", false, t0.Add(5*time.Minute)).Health
		nudgeInFlight := sp.routerNudgeInFlight != nil
		sp.mu.Unlock()
		if h5 != routerHealthStuck {
			t.Fatalf("t=5m health = %q, want stuck", h5)
		}
		if nudgeInFlight {
			t.Fatal("must not auto-nudge at 5m when StallMinutes=12")
		}

		// Tick 6 (t=6m): genuine WAL write in conversations/<id>.db-wal advances the clock -> active!
		conn, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := conn.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; INSERT INTO gen_metadata (idx, data) VALUES (2, ?);`, encodeTestAgyMeter(180000, 384000)); err != nil {
			t.Fatal(err)
		}
		sp.watchRouter(context.Background(), live, stall, false, t0.Add(6*time.Minute))
		sp.mu.Lock()
		since6 := sp.lastScreen[routerName].since
		h6 := sp.routerHealthLocked(true, "working", false, t0.Add(6*time.Minute)).Health
		sp.mu.Unlock()
		if !since6.Equal(t0.Add(6 * time.Minute)) {
			t.Fatalf("WAL write did not advance silence clock: got %v, want %v", since6, t0.Add(6*time.Minute))
		}
		if h6 != routerHealthActive {
			t.Fatalf("t=6m post-WAL-write health = %q, want active", h6)
		}
	})

	t.Run("lazy probe finding active local child process preserves 30pct/60pct thresholds", func(t *testing.T) {
		t.Parallel()
		sp, _, sid, _, probes, hasLocal := newAgyWatchEnv(t, true)
		hasLocal.Store(true)
		t0 := time.Date(2026, 12, 23, 11, 0, 0, 0, time.UTC)
		stall := 12 * time.Minute
		live := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "w1:p1", Kind: "agy", Status: "working", Session: sid},
		}

		sp.watchRouter(context.Background(), live, stall, false, t0)
		sp.watchRouter(context.Background(), live, stall, false, t0.Add(119*time.Second))
		if probes.Load() != 0 {
			t.Fatalf("probes before 2m = %d, want 0", probes.Load())
		}
		sp.watchRouter(context.Background(), live, stall, false, t0.Add(2*time.Minute))
		if probes.Load() != 1 {
			t.Fatalf("probes at 2m = %d, want 1", probes.Load())
		}
		sp.mu.Lock()
		h2 := sp.routerHealthLocked(true, "working", false, t0.Add(2*time.Minute)).Health
		h3 := sp.routerHealthLocked(true, "working", false, t0.Add(3*time.Minute)).Health
		h4 := sp.routerHealthLocked(true, "working", false, t0.Add(4*time.Minute)).Health
		h5 := sp.routerHealthLocked(true, "working", false, t0.Add(5*time.Minute)).Health
		h8 := sp.routerHealthLocked(true, "working", false, t0.Add(8*time.Minute)).Health
		sp.mu.Unlock()
		if h2 != routerHealthActive || h3 != routerHealthActive {
			t.Fatalf("active local child must stay active at 2m/3m, got 2m=%q 3m=%q", h2, h3)
		}
		if h4 != routerHealthSlow || h5 != routerHealthSlow {
			t.Fatalf("active local child must be slow (not 5m-capped stuck) at 4m/5m, got 4m=%q 5m=%q", h4, h5)
		}
		if h8 != routerHealthStuck {
			t.Fatalf("active local child at 8m (>=7m12s) = %q, want stuck", h8)
		}
	})

	t.Run("no bound transcript falls back cleanly to screen hash", func(t *testing.T) {
		t.Parallel()
		sp, mock, sid, _, probes, hasLocal := newAgyWatchEnv(t, false)
		hasLocal.Store(false)
		t0 := time.Date(2026, 12, 23, 11, 0, 0, 0, time.UTC)
		stall := 12 * time.Minute
		// A pane of its own: transcripts are claimed by pane process-wide, and one
		// another test claims for the same pane would be bound here.
		const pane = "w1223:p1"
		mock.mu.Lock()
		mock.panes[0].paneID = pane
		mock.mu.Unlock()
		live := map[string]liveAgent{
			routerName: {Name: routerName, Pane: pane, Kind: "agy", Status: "working", Session: sid},
		}

		sp.watchRouter(context.Background(), live, stall, false, t0)
		mock.mu.Lock()
		mock.panes[0].screen = "Printing tool output line 2\n"
		mock.mu.Unlock()
		sp.watchRouter(context.Background(), live, stall, false, t0.Add(1*time.Minute))
		sp.mu.Lock()
		since1 := sp.lastScreen[routerName].since
		sp.mu.Unlock()
		if !since1.Equal(t0.Add(1 * time.Minute)) {
			t.Fatalf("without bound transcript, screen change should advance clock to %v, got %v", t0.Add(1*time.Minute), since1)
		}
		// Unchanged screen for 2m after t+1m -> lazy probe fires at t+3m -> slow.
		sp.watchRouter(context.Background(), live, stall, false, t0.Add(3*time.Minute))
		if probes.Load() != 1 {
			t.Fatalf("probes at 2m screen silence = %d, want 1", probes.Load())
		}
		sp.mu.Lock()
		h3 := sp.routerHealthLocked(true, "working", false, t0.Add(3*time.Minute)).Health
		sp.mu.Unlock()
		if h3 != routerHealthSlow {
			t.Fatalf("2m screen silence without local work = %q, want slow", h3)
		}
	})
}
