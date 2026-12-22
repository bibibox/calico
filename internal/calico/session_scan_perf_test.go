package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// populateCodexRolloutArchive builds a realistic 2-year Codex sessions tree
// with totalHistorical historical rollout files spread across 730 calendar days
// (sessions/YYYY/MM/DD/rollout-*.jsonl) plus fresh files in today's directory.
func populateCodexRolloutArchive(tb testing.TB, root string, totalHistorical int, now time.Time) (recentPath, recentID, oldPath, oldID, cwd string) {
	tb.Helper()
	cwd = filepath.Join(root, "workspace")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		tb.Fatal(err)
	}
	otherCwd := filepath.Join(root, "other-workspace")
	if err := os.MkdirAll(otherCwd, 0o755); err != nil {
		tb.Fatal(err)
	}

	const spanDays = 730 // 2 years
	perDay := totalHistorical / spanDays
	rem := totalHistorical % spanDays

	oldID = "01940000-0000-7000-8000-000000000365"
	histLine := []byte(`{"timestamp":"2025-01-01T00:00:00Z","type":"session_meta","payload":{"id":"hist","cwd":"/tmp/hist","timestamp":"2025-01-01T00:00:00Z"}}` + "\n")

	for d := 0; d < spanDays; d++ {
		day := now.UTC().AddDate(0, 0, -(d + 3))
		dir := filepath.Join(root, "sessions", day.Format("2006"), day.Format("01"), day.Format("02"))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			tb.Fatal(err)
		}
		count := perDay
		if d < rem {
			count++
		}
		dayStamp := day.Format("2006-01-02")
		for k := 0; k < count; k++ {
			id := fmt.Sprintf("0190%04d-0000-7000-8000-%012d", d, k)
			if d == 365 && k == 0 {
				id = oldID
			}
			name := fmt.Sprintf("rollout-%sT%02d-%02d-00-%s.jsonl", dayStamp, k%24, (k*7)%60, id)
			p := filepath.Join(dir, name)
			if err := os.WriteFile(p, histLine, 0o600); err != nil {
				tb.Fatal(err)
			}
			if err := os.Chtimes(p, day, day); err != nil {
				tb.Fatal(err)
			}
			if id == oldID {
				oldPath = p
			}
		}
	}

	// Recent rollouts in today's directory.
	todayDir := filepath.Join(root, "sessions", now.UTC().Format("2006"), now.UTC().Format("01"), now.UTC().Format("02"))
	if err := os.MkdirAll(todayDir, 0o755); err != nil {
		tb.Fatal(err)
	}
	otherToday := filepath.Join(todayDir, fmt.Sprintf("rollout-%s-%s.jsonl", now.UTC().Add(-10*time.Minute).Format("2006-01-02T15-04-05"), "01990000-0000-7000-8000-000000000001"))
	otherMeta := fmt.Sprintf(`{"timestamp":%q,"type":"session_meta","payload":{"id":"01990000-0000-7000-8000-000000000001","cwd":%q,"timestamp":%q}}`+"\n",
		now.UTC().Add(-10*time.Minute).Format(time.RFC3339Nano), otherCwd, now.UTC().Add(-10*time.Minute).Format(time.RFC3339Nano))
	if err := os.WriteFile(otherToday, []byte(otherMeta), 0o600); err != nil {
		tb.Fatal(err)
	}
	_ = os.Chtimes(otherToday, now.Add(-10*time.Minute), now.Add(-10*time.Minute))

	recentID = "01990000-0000-7000-8000-000000009999"
	born := now.UTC().Add(1 * time.Second)
	recentPath = filepath.Join(todayDir, fmt.Sprintf("rollout-%s-%s.jsonl", born.Format("2006-01-02T15-04-05"), recentID))
	recentContent := strings.Join([]string{
		fmt.Sprintf(`{"timestamp":%q,"type":"session_meta","payload":{"id":%q,"cwd":%q,"timestamp":%q}}`,
			born.Format(time.RFC3339Nano), recentID, cwd, born.Format(time.RFC3339Nano)),
		fmt.Sprintf(`{"timestamp":%q,"payload":{"type":"token_count","rate_limits":{"plan_type":"pro","primary":{"used_percent":32,"window_duration_mins":300,"resets_at":1797000000},"secondary":{"used_percent":18,"window_duration_mins":10080,"resets_at":1797500000}}}}`,
			born.Format(time.RFC3339Nano)),
	}, "\n") + "\n"
	if err := os.WriteFile(recentPath, []byte(recentContent), 0o600); err != nil {
		tb.Fatal(err)
	}
	_ = os.Chtimes(recentPath, born, born)
	return recentPath, recentID, oldPath, oldID, cwd
}

func TestCodexSessionScan6000FilesPerfBudget(t *testing.T) {
	resetClaimedForTest(t)
	resetCodexRolloutCache()
	t.Cleanup(resetCodexRolloutCache)
	setupTCCGuardTest(t)

	root := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	recentPath, recentID, oldPath, oldID, cwd := populateCodexRolloutArchive(t, root, 6000, now)
	t.Setenv("CODEX_HOME", root)

	// Track probed directories so we also prove historical year/month trees are skipped.
	var probeMu sync.Mutex
	var probedPaths []string
	tccPermGuard.mu.Lock()
	tccPermGuard.onProbe = func(p string) {
		probeMu.Lock()
		probedPaths = append(probedPaths, p)
		probeMu.Unlock()
	}
	tccPermGuard.mu.Unlock()
	resetProbes := func() []string {
		probeMu.Lock()
		out := probedPaths
		probedPaths = nil
		probeMu.Unlock()
		return out
	}

	s := &Server{
		home:    root,
		started: map[string]time.Time{"w1:p1": now},
	}

	// Busy machines produce single wall-clock spikes, so each budget applies to
	// the median of five samples over the same tree. Only run is timed; reset
	// runs before it and check asserts every sample after it.
	median5 := func(reset, run, check func()) time.Duration {
		var d [5]time.Duration
		for i := range d {
			reset()
			t0 := time.Now()
			run()
			d[i] = time.Since(t0)
			check()
		}
		slices.Sort(d[:])
		return d[2]
	}
	oldestDay := now.UTC().AddDate(0, 0, -(730 + 2))
	oldYearSeg := string(filepath.Separator) + oldestDay.Format("2006") + string(filepath.Separator)
	assertNoOldYearProbes := func(op string) {
		for _, p := range resetProbes() {
			if strings.Contains(p, oldYearSeg) {
				t.Fatalf("%s descended into pruned historical year path %q", op, p)
			}
		}
	}

	// 1. guessCodex must complete < 20ms and never descend into old years.
	var got string
	guessDur := median5(func() {
		claimed.Lock()
		claimed.m = map[string]string{}
		claimed.Unlock()
		resetProbes()
	}, func() {
		got = s.guessCodex(root, "w1:p1", cwd)
	}, func() {
		if got != recentPath {
			t.Fatalf("guessCodex = %q, want %q", got, recentPath)
		}
		assertNoOldYearProbes("guessCodex")
	})
	if guessDur >= 20*time.Millisecond {
		t.Fatalf("guessCodex median of 5 took %v on 6,000+ rollouts, want < 20ms", guessDur)
	}

	// 2. findTranscriptByExplicitID("codex", recentID): first lookup < 20ms, cached hit < 1ms.
	var gotPath, gotFmt string
	coldIDDur := median5(func() {
		resetCodexRolloutCache()
		resetProbes()
	}, func() {
		gotPath, gotFmt = s.findTranscriptByExplicitID("codex", recentID)
	}, func() {
		if gotPath != recentPath || gotFmt != "codex" {
			t.Fatalf("cold findTranscriptByExplicitID = (%q, %q), want (%q, codex)", gotPath, gotFmt, recentPath)
		}
	})
	if coldIDDur >= 20*time.Millisecond {
		t.Fatalf("cold findTranscriptByExplicitID median of 5 took %v, want < 20ms", coldIDDur)
	}

	// The last cold sample primed the cache; warm hits never evict it.
	warmIDDur := median5(func() { resetProbes() }, func() {
		gotPath, gotFmt = s.findTranscriptByExplicitID("codex", recentID)
	}, func() {
		if gotPath != recentPath || gotFmt != "codex" {
			t.Fatalf("warm findTranscriptByExplicitID = (%q, %q), want (%q, codex)", gotPath, gotFmt, recentPath)
		}
		if probes := resetProbes(); len(probes) != 1 || filepath.Clean(probes[0]) != filepath.Clean(recentPath) {
			t.Fatalf("warm cache hit expected single O(1) stat on %q, got probes=%v", recentPath, probes)
		}
	})
	if warmIDDur >= 1*time.Millisecond {
		t.Fatalf("warm findTranscriptByExplicitID median of 5 took %v, want < 1ms", warmIDDur)
	}

	// Historical explicit session ID (1 year old) is still resolvable when resumed.
	if p, f := s.findTranscriptByExplicitID("codex", oldID); p != oldPath || f != "codex" {
		t.Fatalf("historical findTranscriptByExplicitID(%q) = (%q, %q), want (%q, codex)", oldID, p, f, oldPath)
	}

	// 3. readCodexRolloutRateLimits must complete < 20ms via newest-first early stop.
	var rl *codexRateLimitsRaw
	var ok bool
	quotaDur := median5(func() { resetProbes() }, func() {
		rl, _, ok = readCodexRolloutRateLimits(root)
	}, func() {
		if !ok || rl == nil || rl.Primary == nil {
			t.Fatalf("readCodexRolloutRateLimits = (%+v, ok=%v), want non-nil primary", rl, ok)
		}
		if used, uok := rl.Primary.usedPct(); !uok || used != 32 {
			t.Fatalf("readCodexRolloutRateLimits primary usedPct = (%v, %v), want (32, true)", used, uok)
		}
		assertNoOldYearProbes("readCodexRolloutRateLimits")
	})
	if quotaDur >= 20*time.Millisecond {
		t.Fatalf("readCodexRolloutRateLimits median of 5 took %v on 6,000+ rollouts, want < 20ms", quotaDur)
	}

	// 4. locateExternalCodex also stays well within budget via date pruning.
	var ext []*External
	extDur := median5(func() {
		ext = []*External{{Kind: "codex", Cwd: cwd, Started: now.Add(-5 * time.Minute)}}
	}, func() {
		s.locateExternalCodex(ext, nil)
	}, func() {
		if ext[0].path != recentPath || ext[0].Session != recentID {
			t.Fatalf("locateExternalCodex = (%q, %q), want (%q, %q)", ext[0].path, ext[0].Session, recentPath, recentID)
		}
	})
	if extDur >= 20*time.Millisecond {
		t.Fatalf("locateExternalCodex median of 5 took %v on 6,000+ rollouts, want < 20ms", extDur)
	}

	t.Logf("6000-file median-of-5 timings: guessCodex=%v coldExplicitID=%v warmExplicitID=%v rateLimits=%v locateExternal=%v",
		guessDur, coldIDDur, warmIDDur, quotaDur, extDur)
}

func BenchmarkCodexSessionScan6000Files(b *testing.B) {
	claimed.Lock()
	origClaimed := claimed.m
	claimed.m = map[string]string{}
	claimed.Unlock()
	b.Cleanup(func() {
		claimed.Lock()
		claimed.m = origClaimed
		claimed.Unlock()
		resetCodexRolloutCache()
	})
	root := b.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	recentPath, recentID, _, _, cwd := populateCodexRolloutArchive(b, root, 6000, now)
	b.Setenv("CODEX_HOME", root)

	s := &Server{
		home:    root,
		started: map[string]time.Time{"bench:p1": now},
	}

	b.Run("GuessCodex", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			claimed.Lock()
			claimed.m = map[string]string{}
			claimed.Unlock()
			b.StartTimer()
			if got := s.guessCodex(root, "bench:p1", cwd); got != recentPath {
				b.Fatalf("guessCodex = %q, want %q", got, recentPath)
			}
		}
	})

	b.Run("FindExplicitID_Cold", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			resetCodexRolloutCache()
			b.StartTimer()
			if p, _ := s.findTranscriptByExplicitID("codex", recentID); p != recentPath {
				b.Fatalf("findTranscriptByExplicitID = %q, want %q", p, recentPath)
			}
		}
	})

	b.Run("FindExplicitID_Cached", func(b *testing.B) {
		resetCodexRolloutCache()
		if p, _ := s.findTranscriptByExplicitID("codex", recentID); p != recentPath {
			b.Fatalf("prime cache = %q, want %q", p, recentPath)
		}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if p, _ := s.findTranscriptByExplicitID("codex", recentID); p != recentPath {
				b.Fatalf("cached findTranscriptByExplicitID = %q, want %q", p, recentPath)
			}
		}
	})

	b.Run("ReadCodexRolloutRateLimits", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, _, ok := readCodexRolloutRateLimits(root); !ok {
				b.Fatal("readCodexRolloutRateLimits returned !ok")
			}
		}
	})
}

func TestClaimedLockIsolationUnderSlowDisk(t *testing.T) {
	t.Run("slow guessCodex never blocks concurrent guessClaude or claimTranscript", func(t *testing.T) {
		resetClaimedForTest(t)
		setupTCCGuardTest(t)

		tmp := t.TempDir()
		codexRoot := filepath.Join(tmp, "codex")
		claudeRoot := filepath.Join(tmp, "claude")
		codexCwd := filepath.Join(tmp, "repo-codex")
		claudeCwd := filepath.Join(tmp, "repo-claude")
		for _, d := range []string{codexCwd, claudeCwd} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		now := time.Now().UTC().Truncate(time.Second)
		codexPath := writeRollout(t, codexRoot, "11111111-1111-7111-8111-111111111111", codexCwd, now.Add(time.Second), now.Add(time.Second), "")
		claudePath := writeClaudeSession(t, claudeRoot, claudeProjectSlug(claudeCwd), "22222222-2222-7222-8222-222222222222.jsonl",
			claudeMainLines("22222222-2222-7222-8222-222222222222", claudeCwd, now.Add(time.Second), "hello claude"), now.Add(time.Second))

		codexSessions := filepath.Clean(filepath.Join(codexRoot, "sessions"))
		entered := make(chan struct{})
		release := make(chan struct{})
		var enteredOnce sync.Once
		t.Cleanup(func() {
			select {
			case <-release:
			default:
				close(release)
			}
		})

		tccPermGuard.mu.Lock()
		tccPermGuard.readDirFn = func(p string) ([]os.DirEntry, error) {
			if filepath.Clean(p) == codexSessions {
				enteredOnce.Do(func() { close(entered) })
				<-release
			}
			return os.ReadDir(p)
		}
		tccPermGuard.mu.Unlock()

		s := &Server{
			home: tmp,
			started: map[string]time.Time{
				"w-codex:p1":  now,
				"w-claude:p1": now,
			},
		}

		codexDone := make(chan string, 1)
		go func() {
			codexDone <- s.guessCodex(codexRoot, "w-codex:p1", codexCwd)
		}()

		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for guessCodex to enter slow readDir")
		}

		// While guessCodex is blocked on slow disk I/O, both claimTranscript and
		// guessClaude must complete immediately without waiting on claimed.Lock().
		claimDone := make(chan struct{})
		go func() {
			claimTranscript(filepath.Join(tmp, "manual.jsonl"), "w-manual:p1")
			close(claimDone)
		}()
		select {
		case <-claimDone:
		case <-time.After(200 * time.Millisecond):
			t.Fatal("claimTranscript blocked while guessCodex was scanning slow disk")
		}

		claudeDone := make(chan string, 1)
		go func() {
			claudeDone <- s.guessClaude(claudeRoot, "w-claude:p1", claudeCwd)
		}()
		select {
		case gotClaude := <-claudeDone:
			if gotClaude != claudePath {
				t.Fatalf("concurrent guessClaude = %q, want %q", gotClaude, claudePath)
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatal("guessClaude blocked while guessCodex was scanning slow disk")
		}

		close(release)
		select {
		case gotCodex := <-codexDone:
			if gotCodex != codexPath {
				t.Fatalf("guessCodex after release = %q, want %q", gotCodex, codexPath)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("guessCodex did not finish after slow disk release")
		}
	})

	t.Run("concurrent guessCodex panes in same cwd never double-claim", func(t *testing.T) {
		resetClaimedForTest(t)
		setupTCCGuardTest(t)

		root := t.TempDir()
		cwd := filepath.Join(root, "shared-repo")
		if err := os.MkdirAll(cwd, 0o755); err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Second)
		p1 := writeRollout(t, root, "aaaa1111-1111-7111-8111-111111111111", cwd, now.Add(1*time.Second), now.Add(1*time.Second), "")
		p2 := writeRollout(t, root, "bbbb2222-2222-7222-8222-222222222222", cwd, now.Add(2*time.Second), now.Add(2*time.Second), "")

		s := &Server{
			home: root,
			started: map[string]time.Time{
				"w1:p1": now,
				"w2:p1": now,
			},
		}

		start := make(chan struct{})
		res := make([]string, 2)
		var wg sync.WaitGroup
		wg.Add(2)
		for idx, pane := range []string{"w1:p1", "w2:p1"} {
			go func(i int, p string) {
				defer wg.Done()
				<-start
				res[i] = s.guessCodex(root, p, cwd)
			}(idx, pane)
		}
		close(start)
		wg.Wait()

		if res[0] == "" || res[1] == "" || res[0] == res[1] {
			t.Fatalf("expected distinct exclusive claims from {%q, %q}, got %v", p1, p2, res)
		}
	})
}

func TestAgyAndClaudeScanPruningAndCache(t *testing.T) {
	t.Run("agy prunes stale transcripts by modFloor before opening metadata", func(t *testing.T) {
		resetClaimedForTest(t)
		forgetAgyIndex()
		t.Cleanup(forgetAgyIndex)
		setupTCCGuardTest(t)

		home := t.TempDir()
		cliRoot := filepath.Join(home, ".gemini", "antigravity-cli")
		brain := filepath.Join(cliRoot, "brain")
		cwd := filepath.Join(home, "repo")
		if err := os.MkdirAll(cwd, 0o755); err != nil {
			t.Fatal(err)
		}

		now := time.Now().UTC().Truncate(time.Second)
		staleAt := now.Add(-48 * time.Hour)
		var rows []struct {
			id, title, preview, uri, status, agentName, parentID string
			depth, killed                                        int
		}
		stalePaths := map[string]bool{}
		for i := 0; i < 20; i++ {
			id := fmt.Sprintf("aaaaaaaa-0000-4000-8000-%012d", i)
			rows = append(rows, struct {
				id, title, preview, uri, status, agentName, parentID string
				depth, killed                                        int
			}{id, "Old", "Old", "file://" + cwd, "CASCADE_RUN_STATUS_IDLE", "", "", 0, 0})
			p := writeAgySessionLine(t, brain, id, staleAt, "stale task", staleAt)
			stalePaths[filepath.Clean(p)] = true
		}
		freshID := "bbbbbbbb-0000-4000-8000-000000000099"
		rows = append(rows, struct {
			id, title, preview, uri, status, agentName, parentID string
			depth, killed                                        int
		}{freshID, "Fresh", "Fresh", "file://" + cwd, "CASCADE_RUN_STATUS_RUNNING", "", "", 0, 0})
		freshPath := writeAgySessionLine(t, brain, freshID, now.Add(time.Second), "fresh task", now.Add(time.Second))
		initFullAgySummaryDB(t, cliRoot, rows)

		var openedStale atomic.Int32
		tccPermGuard.mu.Lock()
		tccPermGuard.openFn = func(p string) (*os.File, error) {
			if stalePaths[filepath.Clean(p)] {
				openedStale.Add(1)
			}
			return os.Open(p)
		}
		tccPermGuard.mu.Unlock()

		srv := &Server{
			home:    home,
			started: map[string]time.Time{"w1:p1": now},
		}
		if got := srv.guessAgy(brain, "w1:p1", cwd); got != freshPath {
			t.Fatalf("guessAgy = %q, want %q", got, freshPath)
		}
		if n := openedStale.Load(); n != 0 {
			t.Fatalf("guessAgy opened %d stale transcripts before modFloor pruning, want 0", n)
		}
	})

	t.Run("claude fallback prunes old project dirs, caches explicit IDs, and quota early-stops", func(t *testing.T) {
		resetClaimedForTest(t)
		resetClaudeSessionCache()
		t.Cleanup(resetClaudeSessionCache)
		setupTCCGuardTest(t)

		tmp := t.TempDir()
		claudeRoot := filepath.Join(tmp, "claude")
		t.Setenv("CLAUDE_CONFIG_DIR", claudeRoot)

		now := time.Now().UTC().Truncate(time.Second)
		ancient := now.Add(-30 * 24 * time.Hour)
		oldDirs := map[string]bool{}
		for i := 0; i < 60; i++ {
			slug := fmt.Sprintf("old-proj-%03d", i)
			p := writeClaudeSession(t, claudeRoot, slug, fmt.Sprintf("old-%03d.jsonl", i),
				claudeMainLines(fmt.Sprintf("old-%03d", i), filepath.Join(tmp, slug), ancient, "old work"), ancient)
			dir := filepath.Dir(p)
			_ = os.Chtimes(dir, ancient, ancient)
			oldDirs[filepath.Clean(dir)] = true
		}

		altCwd := filepath.Join(tmp, "alt-workspace")
		if err := os.MkdirAll(altCwd, 0o755); err != nil {
			t.Fatal(err)
		}
		freshID := "33333333-3333-7333-8333-333333333333"
		freshPath := writeClaudeSession(t, claudeRoot, "legacy-nonstandard-slug", freshID+".jsonl",
			claudeMainLines(freshID, altCwd, now.Add(time.Second), "fresh fallback"), now.Add(time.Second))

		// Also create 3 recent files with a rate-limit hit for quota early-stop verification.
		limitDir := filepath.Join(claudeRoot, "projects", "active-quota-proj")
		if err := os.MkdirAll(limitDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 3; i++ {
			fp := filepath.Join(limitDir, fmt.Sprintf("recent-%d.jsonl", i))
			line := `{"type":"assistant","isApiErrorMessage":true,"message":{"content":"You've hit your limit · resets 18:00"}}` + "\n"
			if err := os.WriteFile(fp, []byte(line), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		var oldDirReads atomic.Int32
		var totalReadDirs atomic.Int32
		tccPermGuard.mu.Lock()
		tccPermGuard.readDirFn = func(p string) ([]os.DirEntry, error) {
			totalReadDirs.Add(1)
			if oldDirs[filepath.Clean(p)] {
				oldDirReads.Add(1)
			}
			return os.ReadDir(p)
		}
		tccPermGuard.mu.Unlock()

		s := &Server{
			home:    tmp,
			started: map[string]time.Time{"w1:p1": now},
		}

		// 1. Fallback scan finds freshPath and skips all 60 old project directories.
		if got := s.guessClaude(claudeRoot, "w1:p1", altCwd); got != freshPath {
			t.Fatalf("guessClaude fallback = %q, want %q", got, freshPath)
		}
		if n := oldDirReads.Load(); n != 0 {
			t.Fatalf("guessClaude fallback read %d ancient project dirs, want 0", n)
		}

		// 2. Explicit ID lookup caches the hit (second call issues 0 readDir calls).
		if got, fmtName := s.findTranscriptByExplicitID("claude", freshID); got != freshPath || fmtName != "claude" {
			t.Fatalf("cold findTranscriptByExplicitID(claude) = (%q, %q), want (%q, claude)", got, fmtName, freshPath)
		}
		beforeWarm := totalReadDirs.Load()
		if got, fmtName := s.findTranscriptByExplicitID("claude", freshID); got != freshPath || fmtName != "claude" {
			t.Fatalf("warm findTranscriptByExplicitID(claude) = (%q, %q), want (%q, claude)", got, fmtName, freshPath)
		}
		if delta := totalReadDirs.Load() - beforeWarm; delta != 0 {
			t.Fatalf("warm claude explicit ID cache hit did %d readDir calls, want 0", delta)
		}

		// 3. scanClaudeRecentRateLimitNote finds the recent note and stops before touching old dirs.
		oldDirReads.Store(0)
		note := scanClaudeRecentRateLimitNote(claudeRoot, now)
		if !strings.Contains(note, "hit your limit") {
			t.Fatalf("scanClaudeRecentRateLimitNote = %q, want rate limit note", note)
		}
		if n := oldDirReads.Load(); n != 0 {
			t.Fatalf("scanClaudeRecentRateLimitNote read %d ancient project dirs, want 0", n)
		}
	})
}

type lockedLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestDeliveryBaselineTimeoutDecoupledFromPromptBudget(t *testing.T) {
	t.Run("router baseline timeout degrades to empty baseline with rate-limited warn and prompt still succeeds", func(t *testing.T) {
		resetClaimedForTest(t)
		resetCodexRolloutCache()
		setupTCCGuardTest(t)

		tmp := t.TempDir()
		codexRoot := filepath.Join(tmp, ".codex")
		codexSessions := filepath.Join(codexRoot, "sessions")
		if err := os.MkdirAll(codexSessions, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CODEX_HOME", codexRoot)

		blockEntered := make(chan struct{})
		releaseDisk := make(chan struct{})
		var enteredOnce sync.Once
		var baselineDone sync.WaitGroup
		t.Cleanup(func() {
			select {
			case <-releaseDisk:
			default:
				close(releaseDisk)
			}
			baselineDone.Wait()
		})

		tccPermGuard.mu.Lock()
		tccPermGuard.readDirFn = func(p string) ([]os.DirEntry, error) {
			if filepath.Clean(p) == filepath.Clean(codexSessions) {
				baselineDone.Add(1)
				defer baselineDone.Done()
				enteredOnce.Do(func() { close(blockEntered) })
				<-releaseDisk
			}
			return os.ReadDir(p)
		}
		tccPermGuard.mu.Unlock()

		var promptCalls atomic.Int32
		var promptRemBudget atomic.Int64
		h := &Herdr{
			local: &Machine{
				ID: "", Name: "test", Local: true, Online: true,
				conn: &herdrConn{dial: func(ctx context.Context) (net.Conn, error) {
					c1, c2 := net.Pipe()
					go func() {
						defer c2.Close()
						sc := bufio.NewScanner(c2)
						for sc.Scan() {
							var req struct {
								ID     string `json:"id"`
								Method string `json:"method"`
							}
							if json.Unmarshal(sc.Bytes(), &req) != nil {
								return
							}
							if req.Method == "agent.prompt" {
								promptCalls.Add(1)
								if dl, ok := ctx.Deadline(); ok {
									promptRemBudget.Store(int64(time.Until(dl)))
								}
							}
							b, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{"ok": true}})
							_, _ = c2.Write(append(b, '\n'))
						}
					}()
					return c1, nil
				}},
			},
			remote: map[string]*Machine{},
			names:  map[string]string{routerName: "w0:p0"},
			named:  map[string]string{"w0:p0": routerName},
			runs:   map[string][2]string{},
			asks:   map[string]askCheck{},
		}

		srv := &Server{home: tmp, herdr: h}
		sp := &Super{
			s:    srv,
			dir:  tmp,
			st:   &State{Settings: Settings{RouterKind: "codex"}, Workers: map[string]*Worker{}, Threads: map[string]*Thread{}},
			subs: map[chan struct{}]bool{},
			deliveryQueue: deliveryQueue{
				deliveryBaselineTimeout:      60 * time.Millisecond,
				deliveryPromptTimeout:        5 * time.Second,
				deliveryBaselineWarnInterval: 10 * time.Second,
			},
		}

		// Capture log output to verify rate-limited warning behavior.
		var logBuf lockedLogBuffer
		origOut := log.Writer()
		log.SetOutput(&logBuf)
		t.Cleanup(func() { log.SetOutput(origOut) })

		// Even with an almost-expired caller tick context (80ms), baseline timeout
		// (60ms) degrades cleanly and herdr.Prompt gets its own guaranteed 5s budget.
		shortTickCtx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer cancel()

		trig1 := &Trigger{ID: "t1", Source: "chat", Thread: mainThread, From: "you", Text: "hello", Status: "queued", Targets: []string{routerName}, At: time.Now()}
		live := &liveAgent{Name: routerName, Pane: "w0:p0", Kind: "codex", Status: "idle"}

		t0 := time.Now()
		sp.deliverWithLive(shortTickCtx, routerName, []*Trigger{trig1}, live, false)
		elapsed := time.Since(t0)

		select {
		case <-blockEntered:
		default:
			t.Fatal("expected pre-delivery baseline scan to hit slow disk hook")
		}
		if elapsed > 500*time.Millisecond {
			t.Fatalf("deliverWithLive took %v, expected prompt return after ~60ms baseline timeout", elapsed)
		}
		if promptCalls.Load() != 1 {
			t.Fatalf("promptCalls = %d, want 1", promptCalls.Load())
		}
		if rem := time.Duration(promptRemBudget.Load()); rem < 3*time.Second {
			t.Fatalf("herdr.Prompt remaining ctx budget = %v, want >= 3s independent budget", rem)
		}
		if trig1.Status != "delivered" {
			t.Fatalf("trig1.Status = %q, want delivered", trig1.Status)
		}
		sp.mu.Lock()
		ackLen := len(sp.routerPendingAck)
		preUser := -1
		if ackLen > 0 {
			preUser = sp.routerPendingAck[0].PreUserCnt
		}
		sp.mu.Unlock()
		if ackLen != 1 || preUser != 0 {
			t.Fatalf("routerPendingAck len=%d preUserCnt=%d, want len=1 preUserCnt=0", ackLen, preUser)
		}

		// A second delivery while the first baseline read is still wedged skips
		// spawning a duplicate goroutine, succeeds immediately, and suppresses
		// duplicate warnings within deliveryBaselineWarnInterval.
		trig2 := &Trigger{ID: "t2", Source: "chat", Thread: mainThread, From: "you", Text: "second", Status: "queued", Targets: []string{routerName}, At: time.Now()}
		t0 = time.Now()
		sp.deliverWithLive(context.Background(), routerName, []*Trigger{trig2}, live, false)
		if d := time.Since(t0); d > 100*time.Millisecond {
			t.Fatalf("second delivery while baseline stuck took %v, expected immediate degrade", d)
		}
		if promptCalls.Load() != 2 || trig2.Status != "delivered" {
			t.Fatalf("second delivery failed: promptCalls=%d status=%q", promptCalls.Load(), trig2.Status)
		}
		warnCount := strings.Count(logBuf.String(), "pre-delivery baseline skipped")
		if warnCount != 1 {
			t.Fatalf("expected 1 rate-limited baseline warning, got %d; logs:\n%s", warnCount, logBuf.String())
		}

		close(releaseDisk)
		baselineDone.Wait()
	})

	t.Run("worker baseline timeout preserves previous baseline and still delivers prompt with guaranteed budget", func(t *testing.T) {
		tmp := t.TempDir()
		var promptCalls atomic.Int32
		agentGetStarted := make(chan struct{})
		releaseAgentGet := make(chan struct{})
		var getOnce sync.Once
		var getWG sync.WaitGroup
		t.Cleanup(func() {
			select {
			case <-releaseAgentGet:
			default:
				close(releaseAgentGet)
			}
			getWG.Wait()
		})

		h := &Herdr{
			local: &Machine{
				ID: "", Name: "test", Local: true, Online: true,
				conn: &herdrConn{dial: func(ctx context.Context) (net.Conn, error) {
					c1, c2 := net.Pipe()
					go func() {
						defer c2.Close()
						sc := bufio.NewScanner(c2)
						for sc.Scan() {
							var req struct {
								ID     string `json:"id"`
								Method string `json:"method"`
							}
							if json.Unmarshal(sc.Bytes(), &req) != nil {
								return
							}
							if req.Method == "agent.get" {
								getWG.Add(1)
								getOnce.Do(func() { close(agentGetStarted) })
								<-releaseAgentGet
								getWG.Done()
								return
							}
							if req.Method == "agent.prompt" {
								promptCalls.Add(1)
							}
							b, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{"ok": true}})
							_, _ = c2.Write(append(b, '\n'))
						}
					}()
					return c1, nil
				}},
			},
			remote: map[string]*Machine{},
			names:  map[string]string{"wk-1": "w1:p1"},
			named:  map[string]string{"w1:p1": "wk-1"},
			runs:   map[string][2]string{},
			asks:   map[string]askCheck{},
		}

		srv := &Server{home: tmp, herdr: h}
		sp := &Super{
			s:   srv,
			dir: tmp,
			st: &State{
				Workers: map[string]*Worker{
					"wk-1": {Name: "wk-1", Kind: "codex", PaneID: "w1:p1", Cwd: tmp, Status: workerStatusIdle},
				},
				Threads: map[string]*Thread{},
			},
			subs: map[chan struct{}]bool{},
			workerRuntime: workerRuntime{
				workerBaseline: map[string]workerTurnBaseline{
					"wk-1": {lastTurnID: "turn-prev", lastAssistantAt: 12345},
				},
			},
			deliveryQueue: deliveryQueue{
				deliveryBaselineTimeout: 60 * time.Millisecond,
				deliveryPromptTimeout:   5 * time.Second,
			},
		}

		// Simulate a tick context already expired before delivery starts.
		expiredCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()

		// Confirm deliveryPromptContext grants a full guaranteed budget even when
		// the caller's tick deadline already expired, while obeying explicit cancel.
		pctx, pcancel := sp.deliveryPromptContext(expiredCtx)
		dl, ok := pctx.Deadline()
		if !ok || time.Until(dl) < 3*time.Second || pctx.Err() != nil {
			pcancel()
			t.Fatalf("deliveryPromptContext(expired) failed to grant independent budget: ok=%v rem=%v err=%v", ok, time.Until(dl), pctx.Err())
		}
		pcancel()

		canceledCtx, ccancel := context.WithCancel(context.Background())
		ccancel()
		pctx2, pcancel2 := sp.deliveryPromptContext(canceledCtx)
		if pctx2.Err() != context.Canceled {
			pcancel2()
			t.Fatalf("deliveryPromptContext(canceled) err = %v, want context.Canceled", pctx2.Err())
		}
		pcancel2()

		trig := &Trigger{ID: "tw1", Source: "chat", Thread: mainThread, From: "you", Text: "continue", Status: "queued", Targets: []string{"wk-1"}, At: time.Now()}
		shortCtx, scancel := context.WithTimeout(context.Background(), 90*time.Millisecond)
		defer scancel()

		t0 := time.Now()
		sp.deliverWithLive(shortCtx, "wk-1", []*Trigger{trig}, nil, false)
		elapsed := time.Since(t0)

		select {
		case <-agentGetStarted:
		default:
			t.Fatal("expected worker baseline capture to attempt agent.get")
		}
		if elapsed > 500*time.Millisecond {
			t.Fatalf("worker deliverWithLive took %v, expected prompt return after ~60ms baseline timeout", elapsed)
		}
		if promptCalls.Load() != 1 || trig.Status != "delivered" {
			t.Fatalf("worker prompt delivery failed: calls=%d status=%q", promptCalls.Load(), trig.Status)
		}
		sp.mu.Lock()
		gotBase := sp.workerBaseline["wk-1"]
		sp.mu.Unlock()
		if gotBase.lastTurnID != "turn-prev" || gotBase.lastAssistantAt != 12345 {
			t.Fatalf("worker baseline lost previous watermarks on timeout degrade: %+v", gotBase)
		}

		close(releaseAgentGet)
		getWG.Wait()
	})
}
