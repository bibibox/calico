package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

type sseFrame struct {
	event string
	id    string
	data  string
}

func startSSETestReader(t *testing.T, url, token string) (<-chan sseFrame, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		cancel()
		t.Fatalf("new SSE request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("connect SSE %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		cancel()
		t.Fatalf("SSE %s status=%d", url, resp.StatusCode)
	}
	frames := make(chan sseFrame, 64)
	go func() {
		defer close(frames)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		var cur sseFrame
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				cur.event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "id: "):
				cur.id = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "data: "):
				cur.data = strings.TrimPrefix(line, "data: ")
				select {
				case frames <- cur:
				case <-ctx.Done():
					return
				}
				cur = sseFrame{}
			}
		}
	}()
	t.Cleanup(cancel)
	return frames, cancel
}

func waitSSEFrame(t *testing.T, frames <-chan sseFrame, timeout time.Duration, pred func(sseFrame) bool, desc string) sseFrame {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case f, ok := <-frames:
			if !ok {
				t.Fatalf("SSE stream closed while waiting for %s", desc)
			}
			if pred(f) {
				return f
			}
		case <-timer.C:
			t.Fatalf("timed out after %v waiting for %s", timeout, desc)
		}
	}
}

func newDynamicMockHerdrConn(delay time.Duration, counter *atomic.Int64, routerStatus *atomic.Value) *herdrConn {
	return &herdrConn{
		dial: func(ctx context.Context) (net.Conn, error) {
			c1, c2 := net.Pipe()
			go func() {
				defer c2.Close()
				line, err := bufio.NewReader(c2).ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     string `json:"id"`
					Method string `json:"method"`
				}
				_ = json.Unmarshal(line, &req)
				if delay > 0 {
					time.Sleep(delay)
				}
				if counter != nil && (req.Method == "workspace.list" || req.Method == "pane.list" || req.Method == "agent.list") {
					counter.Add(1)
				}
				rStatus := "idle"
				if routerStatus != nil {
					if v, ok := routerStatus.Load().(string); ok && v != "" {
						rStatus = v
					}
				}
				var result any
				switch req.Method {
				case "workspace.list":
					result = map[string]any{"workspaces": []map[string]any{
						{"workspace_id": "w0", "label": "calico", "number": 0},
						{"workspace_id": "w1", "label": "wk-1", "number": 1},
					}}
				case "pane.list":
					result = map[string]any{"panes": []map[string]any{
						{"pane_id": "w0:p0", "workspace_id": "w0", "agent": "claude", "agent_status": rStatus, "cwd": "/tmp"},
						{"pane_id": "w1:p1", "workspace_id": "w1", "agent": "codex", "agent_status": "idle", "cwd": "/tmp"},
					}}
				case "agent.list":
					result = map[string]any{"agents": []map[string]any{
						{"pane_id": "w0:p0", "workspace_id": "w0", "name": routerName, "agent": "claude", "agent_status": rStatus, "interactive_ready": true},
						{"pane_id": "w1:p1", "workspace_id": "w1", "name": "wk-1", "agent": "codex", "agent_status": "idle", "interactive_ready": true},
					}}
				default:
					result = map[string]any{}
				}
				resp, _ := json.Marshal(map[string]any{"id": req.ID, "ok": true, "result": result})
				_, _ = c2.Write(append(resp, '\n'))
			}()
			return c1, nil
		},
	}
}

func newBroadcasterTestServer(t *testing.T, delay time.Duration, pollInterval time.Duration) (*Server, *Super, *atomic.Int64, *atomic.Value, *httptest.Server) {
	t.Helper()
	home := t.TempDir()
	dataDir := filepath.Join(home, ".calico")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	var rpcCount atomic.Int64
	var routerStatus atomic.Value
	routerStatus.Store("idle")
	srv := &Server{
		herdr:   newHerdr(filepath.Join(home, "unused.sock"), "local", home),
		token:   "tok",
		home:    home,
		dataDir: dataDir,
	}
	srv.herdr.local.conn = newDynamicMockHerdrConn(delay, &rpcCount, &routerStatus)
	sp, err := newSuper(srv, dataDir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() { _ = sp.db.Close() })
	srv.sup = sp
	srv.broadcaster().pollInterval = pollInterval

	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)
	return srv, sp, &rpcCount, &routerStatus, ts
}

func TestStateBroadcasterQuotaOnlyRefresh(t *testing.T) {
	t.Parallel()
	srv, _, rpcCount, _, ts := newBroadcasterTestServer(t, 5*time.Millisecond, 30*time.Second)
	bc := srv.broadcaster()

	frames, cancel := startSSETestReader(t, ts.URL+"/api/events", "tok")
	defer cancel()

	// Wait for initial super + state push.
	var gotSuper, gotState bool
	for !gotSuper || !gotState {
		f := waitSSEFrame(t, frames, 3*time.Second, func(f sseFrame) bool {
			return f.event == "super" || f.event == "state"
		}, "initial super+state")
		if f.event == "super" {
			gotSuper = true
		}
		if f.event == "state" {
			gotState = true
		}
	}

	rpcBefore := rpcCount.Load()
	fetchesBefore := bc.herdrFetches.Load()
	superBefore := bc.superBuilds.Load()
	stateBefore := bc.stateBuilds.Load()
	quotaBefore := bc.quotaBuilds.Load()

	// Publish a quota update directly via quotaManager -> wakes quotaCh only.
	qm := srv.quotaMgr()
	qm.mu.Lock()
	qm.loaded = true
	qm.snapshot = QuotaSnapshot{
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Agents: []AgentQuota{{
			Kind:   "claude",
			Name:   "Claude",
			Status: "ok",
			Pools: []QuotaPool{{
				Windows: []QuotaWindow{{
					ID:           "5h",
					Label:        "5h",
					RemainingPct: 58,
				}},
			}},
		}},
	}
	qm.notifyLocked()
	qm.mu.Unlock()

	qFrame := waitSSEFrame(t, frames, 2*time.Second, func(f sseFrame) bool {
		return f.event == "quota" && strings.Contains(f.data, `"remaining_pct":58`)
	}, "quota event")
	if !strings.Contains(qFrame.data, `"claude"`) {
		t.Fatalf("unexpected quota payload: %s", qFrame.data)
	}

	if got := rpcCount.Load() - rpcBefore; got != 0 {
		t.Fatalf("quotaCh must execute 0 Herdr RPCs, got %d", got)
	}
	if got := bc.herdrFetches.Load() - fetchesBefore; got != 0 {
		t.Fatalf("quotaCh must execute 0 herdrFetches, got %d", got)
	}
	if got := bc.superBuilds.Load() - superBefore; got != 0 {
		t.Fatalf("quotaCh must execute 0 superBuilds, got %d", got)
	}
	if got := bc.stateBuilds.Load() - stateBefore; got != 0 {
		t.Fatalf("quotaCh must execute 0 stateBuilds, got %d", got)
	}
	if got := bc.quotaBuilds.Load() - quotaBefore; got != 1 {
		t.Fatalf("quotaCh quotaBuilds delta = %d, want 1", got)
	}
}

func TestStateBroadcasterSuperReusesCachedHerdrSnap(t *testing.T) {
	t.Parallel()
	// 80ms RPC delay makes any unintended Herdr round-trip immediately detectable.
	srv, sp, rpcCount, _, ts := newBroadcasterTestServer(t, 80*time.Millisecond, 30*time.Second)
	bc := srv.broadcaster()

	frames, cancel := startSSETestReader(t, ts.URL+"/api/events", "tok")
	defer cancel()

	var gotSuper, gotState bool
	for !gotSuper || !gotState {
		f := waitSSEFrame(t, frames, 3*time.Second, func(f sseFrame) bool {
			return f.event == "super" || f.event == "state"
		}, "initial super+state")
		if f.event == "super" {
			gotSuper = true
		}
		if f.event == "state" {
			gotState = true
		}
	}

	// Simulate a brand-new pane recorded after the last Herdr snapshot:
	// cached overlay refreshes must NOT prune its runs or firstSeen metadata.
	srv.herdr.RememberRun("w9:p9", "gpt-5", "high")
	srv.rememberPaneKind("w9:p9", "codex")
	srv.seen.mu.Lock()
	srv.seen.ensureMapsLocked()
	srv.seen.first["w9:p9"] = paneSight{At: time.Now()}
	srv.seen.mu.Unlock()

	rpcBefore := rpcCount.Load()
	fetchesBefore := bc.herdrFetches.Load()
	superBefore := bc.superBuilds.Load()
	stateBefore := bc.stateBuilds.Load()

	// Mutate Super state (worker label + error overlay + chat entry) and wake supCh.
	start := time.Now()
	sp.mu.Lock()
	sp.st.Workers["wk-1"] = &Worker{
		Name:      "wk-1",
		Label:     "Overlay Label",
		Kind:      "codex",
		PaneID:    "w1:p1",
		Status:    "error",
		LastError: "rate limited",
		CreatedAt: time.Now().Add(-2 * time.Minute),
	}
	sp.st.LastReadEntryID = "e1"
	sp.addEntryLocked("calico", mainThread, "instant-supch-marker", "", "")
	sp.mu.Unlock()

	var sawSuper, sawState bool
	for !sawSuper || !sawState {
		f := waitSSEFrame(t, frames, 2*time.Second, func(f sseFrame) bool {
			return (f.event == "super" && strings.Contains(f.data, "instant-supch-marker")) ||
				(f.event == "state" && strings.Contains(f.data, "Overlay Label") && strings.Contains(f.data, `"last_read_entry_id":"e1"`))
		}, "supCh super+state overlay")
		if f.event == "super" {
			sawSuper = true
		}
		if f.event == "state" {
			var ps PaneState
			if err := json.Unmarshal([]byte(f.data), &ps); err != nil {
				t.Fatalf("unmarshal state overlay: %v", err)
			}
			var found bool
			for _, a := range ps.Agents {
				if a.PaneID == "w1:p1" && a.Label == "Overlay Label" && a.Status == "error" && a.LastError == "rate limited" {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("state overlay missing expected worker fields: %+v", ps.Agents)
			}
			sawState = true
		}
	}
	elapsed := time.Since(start)

	if got := rpcCount.Load() - rpcBefore; got != 0 {
		t.Fatalf("supCh must execute 0 Herdr RPCs, got %d", got)
	}
	if got := bc.herdrFetches.Load() - fetchesBefore; got != 0 {
		t.Fatalf("supCh must execute 0 herdrFetches, got %d", got)
	}
	if bc.superBuilds.Load() <= superBefore || bc.stateBuilds.Load() <= stateBefore {
		t.Fatalf("supCh must rebuild both super and state overlay: superDelta=%d stateDelta=%d",
			bc.superBuilds.Load()-superBefore, bc.stateBuilds.Load()-stateBefore)
	}
	if elapsed >= 70*time.Millisecond {
		t.Fatalf("supCh took %v (expected well below 80ms mock Herdr RTT)", elapsed)
	}
	// Verify newly spawned pane metadata survived the cached-snapshot overlay.
	if run, ok := srv.herdr.Run("w9:p9"); !ok || run == nil || run[0] != "gpt-5" {
		t.Fatalf("cached supCh overlay pruned newly registered herdr run: ok=%v run=%v", ok, run)
	}
	srv.startMu.Lock()
	pk := srv.paneKinds["w9:p9"]
	srv.startMu.Unlock()
	srv.seen.mu.Lock()
	_, hasFirstSeen := srv.seen.first["w9:p9"]
	srv.seen.mu.Unlock()
	if pk != "codex" || !hasFirstSeen {
		t.Fatalf("cached supCh overlay pruned newly registered pane metadata: paneKind=%q hasFirstSeen=%v", pk, hasFirstSeen)
	}
	t.Logf("supCh pushed super+state overlay in %v with 0 Herdr RPCs (vs 80ms mock RTT)", elapsed)
}

func TestStateBroadcasterTickSkipsUnchangedSuper(t *testing.T) {
	t.Parallel()
	srv, sp, _, routerStatus, ts := newBroadcasterTestServer(t, 2*time.Millisecond, 25*time.Millisecond)
	bc := srv.broadcaster()

	var clockMu sync.Mutex
	curNow := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curNow
	}

	frames, cancel := startSSETestReader(t, ts.URL+"/api/events", "tok")
	defer cancel()

	// Wait for initial super push.
	waitSSEFrame(t, frames, 2*time.Second, func(f sseFrame) bool {
		return f.event == "super" && strings.Contains(f.data, `"status":"idle"`)
	}, "initial idle super")

	// Let several periodic ticks run with unchanged sseGen and unchanged live router.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && bc.herdrFetches.Load() < 6 {
		time.Sleep(15 * time.Millisecond)
	}
	fetches := bc.herdrFetches.Load()
	skips := bc.superSkips.Load()
	builds := bc.superBuilds.Load()
	if fetches < 6 {
		t.Fatalf("expected >=6 herdrFetches, got %d", fetches)
	}
	if skips < 4 {
		t.Fatalf("expected tick.C to skip unchanged super rebuilds (>=4 skips), got skips=%d builds=%d fetches=%d", skips, builds, fetches)
	}
	if builds != 1 {
		t.Fatalf("expected exactly 1 super build while sseGen & live unchanged, got %d (skips=%d)", builds, skips)
	}

	// 1) Mutate router live status in Herdr WITHOUT bumping sseGen -> live digest change forces super rebuild on tick.C.
	genBefore := sp.sseGeneration()
	routerStatus.Store("working")
	waitSSEFrame(t, frames, 2*time.Second, func(f sseFrame) bool {
		return f.event == "super" && strings.Contains(f.data, `"status":"working"`)
	}, "live status change super")
	if sp.sseGeneration() != genBefore {
		t.Fatalf("expected sseGen unchanged during pure Herdr live status change")
	}
	buildsAfterLive := bc.superBuilds.Load()
	if buildsAfterLive <= builds {
		t.Fatalf("expected superBuilds to increment after live digest change: before=%d after=%d", builds, buildsAfterLive)
	}

	// 2) Ephemeral SilentAck TTL: while active, tick.C must NOT skip across expiry.
	sp.mu.Lock()
	sp.routerSilentAck = &routerSilentAckState{Seq: 1, Entries: []string{"e1"}, At: curNow}
	sp.broadcastSSELocked()
	sp.mu.Unlock()
	routerStatus.Store("idle")
	waitSSEFrame(t, frames, 2*time.Second, func(f sseFrame) bool {
		return f.event == "super" && strings.Contains(f.data, `"silent_ack"`)
	}, "silent_ack active super")

	// Advance deterministic clock past routerSilentAckTTL (15s) without calling broadcastSSELocked.
	clockMu.Lock()
	curNow = curNow.Add(routerSilentAckTTL + 2*time.Second)
	clockMu.Unlock()
	waitSSEFrame(t, frames, 2*time.Second, func(f sseFrame) bool {
		return f.event == "super" && !strings.Contains(f.data, `"silent_ack"`)
	}, "silent_ack expired super")

	// Once ephemeral TTL has cleared, subsequent steady ticks resume skipping.
	skipsBeforeResume := bc.superSkips.Load()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && bc.superSkips.Load() < skipsBeforeResume+3 {
		time.Sleep(15 * time.Millisecond)
	}
	if bc.superSkips.Load() < skipsBeforeResume+3 {
		t.Fatalf("expected superSkips to resume after ephemeral TTL cleared: before=%d after=%d", skipsBeforeResume, bc.superSkips.Load())
	}
	t.Logf("steady-state ticks: fetches=%d initialBuilds=%d initialSkips=%d", fetches, builds, skips)
}

func TestWorkerStateSnapshotParityAndConcurrency(t *testing.T) {
	t.Parallel()
	sup, _, _ := newPendingTestEnv(t)
	hdir := t.TempDir()
	sup.s.herdr = newHerdr(filepath.Join(hdir, "unused.sock"), "local", hdir)
	now := time.Date(2026, 12, 6, 14, 0, 0, 0, time.UTC)
	sup.nowFn = func() time.Time { return now }

	run1 := [2]string{"sonnet", "high"}
	sup.mu.Lock()
	if sup.workerStaleWorking == nil {
		sup.workerStaleWorking = map[string]workerStaleWorkingMark{}
	}
	if sup.workerBlockedAt == nil {
		sup.workerBlockedAt = map[string]time.Time{}
	}
	if sup.workerBlockedSurfaced == nil {
		sup.workerBlockedSurfaced = map[string]bool{}
	}
	sup.st.LastReadEntryID = "e42"
	sup.st.Settings.AskPermissions = false
	sup.st.Workers["wk-working"] = &Worker{
		Name:      "wk-working",
		Label:     "  Build API  ",
		Kind:      "claude",
		PaneID:    "w1:p1",
		Status:    "working",
		Run:       &run1,
		CreatedAt: now.Add(-10 * time.Minute),
	}
	sup.st.Workers["wk-local-prefixed"] = &Worker{
		Name:       "wk-local-prefixed",
		Label:      "Local Split",
		Kind:       "codex",
		Machine:    "",
		PaneID:     "w2:p1",
		Status:     "retrying",
		LastError:  "429 retry",
		RetryCount: 2,
		Model:      "gpt-5",
		Effort:     "default",
		CreatedAt:  now.Add(-8 * time.Minute),
	}
	sup.workerStaleWorking["wk-local-prefixed"] = workerStaleWorkingMark{paneID: "w2:p1"}
	sup.st.Workers["wk-blocked-grace"] = &Worker{
		Name:      "wk-blocked-grace",
		Kind:      "codex",
		PaneID:    "w3:p1",
		Status:    "blocked",
		CreatedAt: now.Add(-5 * time.Minute),
	}
	sup.workerBlockedAt["wk-blocked-grace"] = now.Add(-5 * time.Second)
	sup.st.Workers["wk-blocked-surfaced"] = &Worker{
		Name:      "wk-blocked-surfaced",
		Kind:      "codex",
		PaneID:    "w3:p2",
		Status:    "blocked",
		CreatedAt: now.Add(-6 * time.Minute),
	}
	sup.workerBlockedSurfaced["wk-blocked-surfaced"] = true
	sup.st.Workers["wk-shell"] = &Worker{
		Name:      "wk-shell",
		Label:     "Shell Only",
		Kind:      "shell",
		PaneID:    "w4:p1",
		Status:    "shell",
		CreatedAt: now.Add(-4 * time.Minute),
	}
	sup.st.Workers["wk-stopped-not-ended"] = &Worker{
		Name:      "wk-stopped-not-ended",
		Label:     "Stopped Flag",
		Kind:      "claude",
		PaneID:    "w5:p1",
		Status:    "idle",
		Stopped:   true,
		CreatedAt: now.Add(-3 * time.Minute),
	}
	sup.st.Workers["wk-ended"] = &Worker{
		Name:      "wk-ended",
		Label:     "Ended Worker",
		Kind:      "claude",
		PaneID:    "w6:p1",
		Status:    "error",
		LastError: "boom",
		Ended:     true,
		CreatedAt: now.Add(-20 * time.Minute),
	}
	sup.mu.Unlock()

	kindStr := "codex"
	nameStr := "wk-local-prefixed"
	hsnap := herdrSnapshot{
		ws:     []Workspace{{ID: "w2", Number: 2, Label: "wk-local-prefixed"}},
		panes:  []Pane{{ID: "w2:p1", WorkspaceID: "w2", Agent: &kindStr, AgentStatus: "working"}},
		agents: []Agent{{PaneID: "w2:p1", Name: &nameStr, Agent: &kindStr, AgentStatus: "working"}},
	}
	sup.mu.Lock()
	sup.st.LastReadEntryID = "entry"
	sup.mu.Unlock()
	live := hsnap.workerLiveSnapshot()
	got := sup.s.workerStateSnapshot(live, now)
	if got.lastReadEntryID != "entry" {
		t.Fatalf("read cursor = %q, want entry", got.lastReadEntryID)
	}
	w := got.byPane["w2:p1"]
	if w.status != workerStatusRetrying || w.lastError != "429 retry" || w.retryCount != 2 ||
		w.label != "Local Split" || w.run != [2]string{"gpt-5", ""} || !w.active {
		t.Fatalf("worker display = %+v", w)
	}

	// Concurrent stress test under -race: readers calling workerStateSnapshot + stateFromSnapshot
	// alongside writers mutating sp.st.Workers.
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < 120; i++ {
			_ = sup.s.workerStateSnapshot(live, now)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 80; i++ {
			ps := sup.s.stateFromSnapshotWithPrune(context.Background(), hsnap, false)
			if !ps.OK {
				t.Errorf("stateFromSnapshotWithPrune not OK: %+v", ps)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 120; i++ {
			sup.mu.Lock()
			if w := sup.st.Workers["wk-local-prefixed"]; w != nil {
				w.RetryCount = i
				if i%2 == 0 {
					w.Status = "retrying"
				} else {
					w.Status = "working"
				}
			}
			sup.st.LastReadEntryID = "e42"
			sup.mu.Unlock()
		}
	}()
	wg.Wait()
}

func TestSlimEndedWorkerViewBoundariesAndPayloadSavings(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)

	// Exact boundary checks: 160 runes kept, 161 runes clipped + LastReportClipped=true;
	// <=1h task keeps up to 400 runes; >1h task clips at 120 runes.
	wExact := &Worker{
		Name:       "wk-exact",
		Ended:      true,
		Status:     "done",
		CreatedAt:  now.Add(-45 * time.Minute),
		ReportAt:   now.Add(-30 * time.Minute),
		Task:       strings.Repeat("t", 400),
		LastReport: strings.Repeat("r", 160),
		LastError:  strings.Repeat("e", 160),
	}
	slimEndedWorkerView(wExact, now)
	if wExact.LastReportClipped || wExact.LastErrorClipped || len(wExact.Task) != 400 || len(wExact.LastReport) != 160 {
		t.Fatalf("exact boundary worker must not be clipped: %+v", wExact)
	}

	wRecentOver := &Worker{
		Name:       "wk-recent-over",
		Ended:      true,
		Status:     "done",
		CreatedAt:  now.Add(-2 * time.Hour),
		ReportAt:   now.Add(-59 * time.Minute), // latest activity < 1h -> keeps 400-rune task cap
		Task:       strings.Repeat("任", 420),
		LastReport: strings.Repeat("报", 161),
		LastError:  strings.Repeat("错", 161),
	}
	slimEndedWorkerView(wRecentOver, now)
	if utf8.RuneCountInString(wRecentOver.Task) != endedWorkerTaskMaxRunes+1 || !strings.HasSuffix(wRecentOver.Task, "…") {
		t.Fatalf("recent ended task runes=%d, want %d", utf8.RuneCountInString(wRecentOver.Task), endedWorkerTaskMaxRunes+1)
	}
	if !wRecentOver.LastReportClipped || utf8.RuneCountInString(wRecentOver.LastReport) != endedWorkerLastReportMaxRunes+1 {
		t.Fatalf("recent ended report runes=%d clipped=%v", utf8.RuneCountInString(wRecentOver.LastReport), wRecentOver.LastReportClipped)
	}
	if !wRecentOver.LastErrorClipped || utf8.RuneCountInString(wRecentOver.LastError) != endedWorkerLastReportMaxRunes+1 {
		t.Fatalf("recent ended error runes=%d clipped=%v", utf8.RuneCountInString(wRecentOver.LastError), wRecentOver.LastErrorClipped)
	}

	// Ended >1h with zero ReportAt falls back to CreatedAt -> 120-rune task cap.
	wOldNoReport := &Worker{
		Name:       "wk-old-noreport",
		Ended:      true,
		Status:     "stopped",
		CreatedAt:  now.Add(-61 * time.Minute),
		Task:       strings.Repeat("旧", 250),
		LastReport: strings.Repeat("结", 200),
	}
	slimEndedWorkerView(wOldNoReport, now)
	if utf8.RuneCountInString(wOldNoReport.Task) != endedWorkerOldTaskMaxRunes+1 || !strings.HasSuffix(wOldNoReport.Task, "…") {
		t.Fatalf("old ended task runes=%d, want %d", utf8.RuneCountInString(wOldNoReport.Task), endedWorkerOldTaskMaxRunes+1)
	}
	if !wOldNoReport.LastReportClipped || utf8.RuneCountInString(wOldNoReport.LastReport) != endedWorkerLastReportMaxRunes+1 {
		t.Fatalf("old ended report runes=%d clipped=%v", utf8.RuneCountInString(wOldNoReport.LastReport), wOldNoReport.LastReportClipped)
	}

	// Measure payload reduction across 10 ended (>1h) workers vs previous (400/240) limits.
	oldList := make([]*Worker, 0, 10)
	newList := make([]*Worker, 0, 10)
	for i := 0; i < 10; i++ {
		rawTask := "任务目标：" + strings.Repeat("详细上下文与约束说明", 60)
		rawRep := "最终结论：" + strings.Repeat("完整验收细节与指标汇总", 40)
		prev := &Worker{
			Name:              "wk",
			Kind:              "claude",
			Ended:             true,
			Status:            "done",
			CreatedAt:         now.Add(-3 * time.Hour),
			ReportAt:          now.Add(-2 * time.Hour),
			Task:              clipWorkerSummaryRunes(rawTask, 400),
			LastReport:        clipWorkerSummaryRunes(rawRep, 240),
			LastReportClipped: true,
		}
		cur := &Worker{
			Name:       "wk",
			Kind:       "claude",
			Ended:      true,
			Status:     "done",
			CreatedAt:  now.Add(-3 * time.Hour),
			ReportAt:   now.Add(-2 * time.Hour),
			Task:       rawTask,
			LastReport: rawRep,
		}
		slimEndedWorkerView(cur, now)
		oldList = append(oldList, prev)
		newList = append(newList, cur)
	}
	oldBytes, _ := json.Marshal(oldList)
	newBytes, _ := json.Marshal(newList)
	if len(newBytes) >= len(oldBytes) {
		t.Fatalf("expected tightened slimEndedWorkerView to reduce payload: old=%d new=%d", len(oldBytes), len(newBytes))
	}
	reductionPct := float64(len(oldBytes)-len(newBytes)) * 100 / float64(len(oldBytes))
	t.Logf("10 ended (>1h) workers JSON payload: prev(400/240)=%dB -> new(120/160)=%dB (-%.1f%%)", len(oldBytes), len(newBytes), reductionPct)
}

func TestSuperStateFromLivePrecomputedTasksSigPassthrough(t *testing.T) {
	t.Parallel()
	srv, sp, _, _, ts := newBroadcasterTestServer(t, 2*time.Millisecond, 25*time.Millisecond)
	tasksDir := filepath.Join(sp.memDir(), "tasks")
	if err := os.MkdirAll(tasksDir, 0o700); err != nil {
		t.Fatal(err)
	}
	taskPath := filepath.Join(tasksDir, "sample-task.md")
	if err := os.WriteFile(taskPath, []byte("# Sample Task\n- [ ] step one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	diskSig := memoryTasksDirSig(sp.memDir())
	if diskSig == "" {
		t.Fatal("expected non-empty memoryTasksDirSig for sample-task.md")
	}

	// Default call (hasTasksSig=false) computes signature from disk.
	svDisk := srv.superStateFromLive(context.Background(), nil, workerLiveSnapshot{}, superStateOpts{}, nil)
	if svDisk.TasksSig != diskSig {
		t.Fatalf("default TasksSig = %q, want %q", svDisk.TasksSig, diskSig)
	}

	// Precomputed non-empty signature is passed through verbatim without overwriting from disk.
	svPassed := srv.superStateFromLive(context.Background(), nil, workerLiveSnapshot{}, superStateOpts{
		hasTasksSig: true,
		tasksSig:    "precomputed-sig-token",
	}, nil)
	if svPassed.TasksSig != "precomputed-sig-token" {
		t.Fatalf("precomputed TasksSig = %q, want precomputed-sig-token", svPassed.TasksSig)
	}

	// Explicit empty precomputed signature is also respected (does not re-stat disk).
	svEmpty := srv.superStateFromLive(context.Background(), nil, workerLiveSnapshot{}, superStateOpts{
		hasTasksSig: true,
		tasksSig:    "",
	}, nil)
	if svEmpty.TasksSig != "" {
		t.Fatalf("explicit empty precomputed TasksSig = %q, want empty", svEmpty.TasksSig)
	}

	// Broadcaster end-to-end: initial snapshot carries diskSig, edits on disk trigger rebuild with updated TasksSig.
	frames, cancel := startSSETestReader(t, ts.URL+"/api/events", "tok")
	defer cancel()
	waitSSEFrame(t, frames, 2*time.Second, func(f sseFrame) bool {
		return f.event == "super" && strings.Contains(f.data, `"tasks_sig":"`+diskSig+`"`)
	}, "initial super with tasks_sig")

	if err := os.WriteFile(taskPath, []byte("# Sample Task\n- [x] step one\n- [ ] step two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(taskPath, future, future)
	updatedSig := memoryTasksDirSig(sp.memDir())
	if updatedSig == "" || updatedSig == diskSig {
		t.Fatalf("expected updated tasks sig to differ from %q, got %q", diskSig, updatedSig)
	}
	waitSSEFrame(t, frames, 2*time.Second, func(f sseFrame) bool {
		return f.event == "super" && strings.Contains(f.data, `"tasks_sig":"`+updatedSig+`"`)
	}, "updated super with new tasks_sig")
}

// A healthy herdr feed: ticks rebuild the state from the last list, while feed
// messages, the calibration and a pending ending list again; a dropped feed
// polls. Only a fresh list reaches watchEndings, and a round a message saw
// between two lists still ends on the page.
func TestStateBroadcasterHerdrFeedGatesLists(t *testing.T) {
	t.Parallel()
	srv, _, _, _, _ := newBroadcasterTestServer(t, 0, time.Hour)
	bc := srv.broadcaster()
	bc.mu.Lock()
	bc.running, bc.always = true, true
	bc.mu.Unlock()
	_, unsub := bc.subscribe(srv) // a page open: every tick counts
	defer unsub()
	var rs broadcasterRunState
	expect := func(step string, kind broadcastRefreshKind, want uint64) {
		t.Helper()
		lists, builds := bc.herdrFetches.Load(), bc.stateBuilds.Load()
		bc.refresh(context.Background(), srv, bc.gen, kind, &rs)
		fresh := false
		select {
		case <-bc.fresh:
			fresh = true
		default:
		}
		if n := bc.herdrFetches.Load() - lists; n != want || fresh != (want == 1) || bc.stateBuilds.Load() == builds {
			t.Fatalf("%s: lists=%d fresh=%v built=%v, want %d lists", step, n, fresh, bc.stateBuilds.Load() > builds, want)
		}
	}
	expect("first pass", refreshFull, 1)
	expect("no feed yet", refreshTick, 1)
	rs.note(paneEvent{ready: true})
	expect("healthy feed", refreshTick, 0)
	expect("feed message", refreshEvent, 1)
	rs.lastFetch = time.Now().Add(-herdrCalibrateInterval)
	expect("calibration", refreshTick, 1)
	bc.recheck.Store(true)
	expect("ending pending, just listed", refreshTick, 0)
	rs.lastFetch = time.Now().Add(-idleStateInterval)
	expect("ending pending", refreshTick, 1)
	bc.recheck.Store(false)

	rs.note(paneEvent{paneID: "w1:p1", status: workerStatusWorking})
	expect("dropped feed", refreshTick, 1)
	var st PaneState
	if err := json.Unmarshal(bc.snapshot().state.raw, &st); err != nil {
		t.Fatal(err)
	}
	for _, a := range st.Agents {
		if a.PaneID == "w1:p1" {
			if a.Status != workerStatusIdle || a.Transition != transitionDone {
				t.Fatalf("a round between two lists must still end: %+v", a)
			}
			return
		}
	}
	t.Fatalf("w1:p1 not listed: %+v", st.Agents)
}

// The project lists read the panes the broadcaster last built while its herdr
// list is current. Before its first, once another list merged, or once a
// launch attached its pane after that list began (a pass on it since
// included), they list anew, and see the launch's pane on its sid.
func TestPaneAgentsReuseCurrentList(t *testing.T) {
	t.Parallel()
	srv, _, _, _, _ := newBroadcasterTestServer(t, 0, time.Hour)
	bc := srv.broadcaster()
	bc.mu.Lock()
	bc.running, bc.always = true, true
	bc.mu.Unlock()
	var rs broadcasterRunState
	ctx := context.Background()
	read := func(step string, lists bool) []AgentView {
		t.Helper()
		n := srv.samples.turns.Load() // herdr state lists begun
		agents := srv.paneAgents(ctx)
		if listed := srv.samples.turns.Load() > n; listed != lists || len(agents) == 0 {
			t.Fatalf("%s: listed=%v with %d agents, want listed=%v", step, listed, len(agents), lists)
		}
		return agents
	}
	read("cold start", true)
	bc.refresh(ctx, srv, bc.gen, refreshFull, &rs)
	read("the broadcaster's list", false)
	srv.state(ctx) // another list
	read("another list merged since", true)
	bc.refresh(ctx, srv, bc.gen, refreshFull, &rs)
	read("listed again", false)

	id, err := srv.reserveLaunch(newSessionKey("codex", "", ""), "ps-reuse")
	if err != nil || id.sid == "" {
		t.Fatalf("reserve: %q %v", id.sid, err)
	}
	id.answer(map[string]any{"pane_id": "w1:p1"})
	bc.refresh(ctx, srv, bc.gen, refreshSuper, &rs) // on the list from before the launch
	agents := read("launched since", true)
	if !slices.ContainsFunc(agents, func(a AgentView) bool { return a.PaneID == "w1:p1" && a.SID == id.sid }) {
		t.Fatalf("the launch's pane on its sid: %+v", agents)
	}
}
