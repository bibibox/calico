package calico

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEffectiveRouterRotateTokensMatchesShouldRotate(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		usage      ctxUsage
		rotatePct  int
		wantCap    int
		wantReason string
	}{
		{
			name:       "512k_default_75_soft_capped_272k",
			usage:      ctxUsage{Window: 512000},
			rotatePct:  defaultRotatePct,
			wantCap:    defaultRotateMaxTokens,
			wantReason: "tokens",
		},
		{
			name:       "1M_default_75_soft_capped_272k",
			usage:      ctxUsage{Window: 1000000},
			rotatePct:  defaultRotatePct,
			wantCap:    defaultRotateMaxTokens,
			wantReason: "tokens",
		},
		{
			name:       "200k_default_75_pct_150k",
			usage:      ctxUsage{Window: 200000},
			rotatePct:  defaultRotatePct,
			wantCap:    150000,
			wantReason: "pct",
		},
		{
			name:       "128k_default_75_pct_96k",
			usage:      ctxUsage{Window: 128000},
			rotatePct:  defaultRotatePct,
			wantCap:    96000,
			wantReason: "pct",
		},
		{
			name:       "200k_custom_rotate_pct_60",
			usage:      ctxUsage{Window: 200000},
			rotatePct:  60,
			wantCap:    120000,
			wantReason: "pct",
		},
		{
			name:       "1M_custom_rotate_pct_20",
			usage:      ctxUsage{Window: 1000000},
			rotatePct:  20,
			wantCap:    200000,
			wantReason: "pct",
		},
		{
			name:       "512k_auto_compact_200k_with_headroom_150k",
			usage:      ctxUsage{Window: 512000, AutoCompactWindow: 200000},
			rotatePct:  defaultRotatePct,
			wantCap:    150000,
			wantReason: "tokens",
		},
		{
			name:       "200k_auto_compact_100k_small_floor_70k",
			usage:      ctxUsage{Window: 200000, AutoCompactWindow: 100000},
			rotatePct:  defaultRotatePct,
			wantCap:    70000,
			wantReason: "tokens",
		},
		{
			name:       "512k_auto_compact_409k_75pct_soft_capped_272k",
			usage:      ctxUsage{Window: 512000, AutoCompactWindow: 409600},
			rotatePct:  defaultRotatePct,
			wantCap:    defaultRotateMaxTokens,
			wantReason: "tokens",
		},
		{
			name:       "512k_auto_compact_409k_85pct_soft_capped_272k",
			usage:      ctxUsage{Window: 512000, AutoCompactWindow: 409600},
			rotatePct:  85,
			wantCap:    defaultRotateMaxTokens,
			wantReason: "tokens",
		},
		{
			name:       "non_divisible_window_ceil_boundary_131072_70pct",
			usage:      ctxUsage{Window: 131072},
			rotatePct:  70,
			wantCap:    91751,
			wantReason: "pct",
		},
		{
			name:       "non_divisible_window_ceil_boundary_100001_75pct",
			usage:      ctxUsage{Window: 100001},
			rotatePct:  75,
			wantCap:    75001,
			wantReason: "pct",
		},
		{
			name:       "unknown_window_uses_200k_fallback_times_pct",
			usage:      ctxUsage{},
			rotatePct:  defaultRotatePct,
			wantCap:    150000,
			wantReason: "tokens",
		},
		{
			name:       "unknown_window_uses_safe_auto_compact_headroom",
			usage:      ctxUsage{AutoCompactWindow: 180000},
			rotatePct:  defaultRotatePct,
			wantCap:    130000,
			wantReason: "tokens",
		},
		{
			name:      "disabled_rotate_pct_zero",
			usage:     ctxUsage{Window: 512000, AutoCompactWindow: 200000},
			rotatePct: 0,
			wantCap:   0,
		},
		{
			name:      "disabled_rotate_pct_negative",
			usage:     ctxUsage{Window: 512000, AutoCompactWindow: 200000},
			rotatePct: -1,
			wantCap:   0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotCap := effectiveRouterRotateTokens(tc.usage, tc.rotatePct)
			if gotCap != tc.wantCap {
				t.Fatalf("effectiveRouterRotateTokens(%+v, %d) = %d, want %d", tc.usage, tc.rotatePct, gotCap, tc.wantCap)
			}
			if gotCap <= 0 {
				over := tc.usage
				over.Used = 350000
				if ok, why := shouldRotateForSize(over, tc.rotatePct); ok || why != "" {
					t.Fatalf("disabled rotation unexpectedly triggered: (%v, %q)", ok, why)
				}
				return
			}
			below := tc.usage
			below.Used = gotCap - 1
			if ok, why := shouldRotateForSize(below, tc.rotatePct); ok || why != "" {
				t.Fatalf("used=%d (cap-1) should not rotate, got (%v, %q)", below.Used, ok, why)
			}
			if got := formatRouterMeter(routerMeter{Usage: below, RotateCap: gotCap}); strings.Contains(got, "ctx 100%") {
				t.Fatalf("used=%d (cap-1) unexpectedly formatted as 100%%: %q", below.Used, got)
			}

			atCap := tc.usage
			atCap.Used = gotCap
			if ok, why := shouldRotateForSize(atCap, tc.rotatePct); !ok || why != tc.wantReason {
				t.Fatalf("used=%d (at cap) shouldRotateForSize = (%v, %q), want (true, %q)", atCap.Used, ok, why, tc.wantReason)
			}
			if got := formatRouterMeter(routerMeter{Usage: atCap, RotateCap: gotCap}); !strings.HasPrefix(got, "ctx 100% (") {
				t.Fatalf("used=%d (at cap) meter = %q, want ctx 100%% prefix", atCap.Used, got)
			}
		})
	}
}

func TestFormatRouterMeter(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   routerMeter
		want string
	}{
		{
			name: "empty_zero_value",
			in:   routerMeter{},
			want: "",
		},
		{
			name: "200k_default_75_cap_mixed_workers",
			in: routerMeter{
				Usage:     ctxUsage{Used: 84200, Window: 200000},
				RotateCap: 150000,
				Workers:   routerWorkerCounts{Known: true, Working: 2, Idle: 1, Blocked: 1},
				Turn:      12,
			},
			want: "ctx 56% (84k/150k) · workers 2 working, 1 idle, 1 blocked · turn 12",
		},
		{
			name: "512k_capped_at_250k",
			in: routerMeter{
				Usage:     ctxUsage{Used: 196000, Window: 512000},
				RotateCap: 250000,
				Workers:   routerWorkerCounts{Known: true},
				Turn:      18,
			},
			want: "ctx 78% (196k/250k) · workers 0 · turn 18",
		},
		{
			name: "one_million_capped_at_250k_and_zero_workers",
			in: routerMeter{
				Usage:     ctxUsage{Used: 210000, Window: 1000000},
				RotateCap: 250000,
				Workers:   routerWorkerCounts{Known: true},
				Turn:      27,
			},
			want: "ctx 84% (210k/250k) · workers 0 · turn 27",
		},
		{
			name: "over_cap_shows_exact_pct_above_100",
			in: routerMeter{
				Usage:     ctxUsage{Used: 255000, Window: 512000},
				RotateCap: 250000,
			},
			want: "ctx 102% (255k/250k)",
		},
		{
			name: "auto_compact_below_250k",
			in: routerMeter{
				Usage:     ctxUsage{Used: 160000, Window: 512000, AutoCompactWindow: 200000},
				RotateCap: 200000,
			},
			want: "ctx 80% (160k/200k)",
		},
		{
			name: "disabled_cap_falls_back_to_model_window",
			in: routerMeter{
				Usage:     ctxUsage{Used: 196000, Window: 512000},
				RotateCap: 0,
			},
			want: "ctx 38% (196k/512k)",
		},
		{
			name: "sub_1k_tokens_and_rounding",
			in: routerMeter{
				Usage:     ctxUsage{Used: 500, Window: 200000},
				RotateCap: 150000,
			},
			want: "ctx 0% (500/150k)",
		},
		{
			name: "used_without_cap_or_window_omits_pct",
			in: routerMeter{
				Usage: ctxUsage{Used: 84500},
				Turn:  3,
			},
			want: "ctx 85k · turn 3",
		},
		{
			name: "unsampled_usage_omits_ctx",
			in: routerMeter{
				Usage:     ctxUsage{Used: 0, Window: 200000},
				RotateCap: 150000,
				Workers:   routerWorkerCounts{Known: true, Working: 1},
				Turn:      1,
			},
			want: "workers 1 working · turn 1",
		},
		{
			name: "errored_and_unknown_workers_omits_zero_buckets",
			in: routerMeter{
				Workers: routerWorkerCounts{Known: true, Blocked: 1, Errored: 2, Unknown: 1},
			},
			want: "workers 1 blocked, 2 errored, 1 unknown",
		},
		{
			name: "unknown_turn_and_workers_only_ctx_window_fallback",
			in: routerMeter{
				Usage: ctxUsage{Used: 128000, Window: 200000},
				Turn:  0,
			},
			want: "ctx 64% (128k/200k)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := formatRouterMeter(tc.in); got != tc.want {
				t.Fatalf("formatRouterMeter(%+v) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestSnapshotRouterMeterLocked(t *testing.T) {
	t.Parallel()

	quarantined := &Worker{Name: "wk-quarantined", Kind: "claude", Status: workerStatusWorking}
	sp := &Super{
		st: &State{
			Workers: map[string]*Worker{
				routerName:       {Name: routerName, Kind: "claude", Status: workerStatusWorking},
				"wk-working":     {Name: "wk-working", Kind: "claude", Status: workerStatusWorking},
				"wk-starting":    {Name: "wk-starting", Kind: "codex", Status: workerStatusStarting},
				"wk-waiting":     {Name: "wk-waiting", Kind: "claude", Status: workerStatusWaiting},
				"wk-retrying":    {Name: "wk-retrying", Kind: "claude", Status: workerStatusRetrying},
				"wk-empty-agent": {Name: "wk-empty-agent", Kind: "agy", Status: ""},
				"wk-idle":        {Name: "wk-idle", Kind: "claude", Status: workerStatusIdle},
				"wk-done":        {Name: "wk-done", Kind: "codex", Status: workerStatusDone},
				"wk-blocked":     {Name: "wk-blocked", Kind: "claude", Status: workerStatusBlocked},
				"wk-error":       {Name: "wk-error", Kind: "claude", Status: workerStatusError},
				"wk-unknown":     {Name: "wk-unknown", Kind: "claude", Status: workerStatusUnknown},
				"wk-ended":       {Name: "wk-ended", Kind: "claude", Status: workerStatusDone, Ended: true},
				"wk-stopped":     {Name: "wk-stopped", Kind: "claude", Status: workerStatusIdle, Stopped: true},
				"wk-hibernating": {Name: "wk-hibernating", Kind: "claude", Status: workerStatusIdle, Hibernating: true},
				"wk-gone":        {Name: "wk-gone", Kind: "claude", Status: workerStatusGone},
				"wk-failed":      {Name: "wk-failed", Kind: "claude", Status: workerStatusFailed},
				"wk-quarantined": quarantined,
			},
		},
		workerRecoveryBlocked: true,
		quarantinedWorkers:    map[string]*Worker{"wk-quarantined": quarantined},
		routerRuntime: routerRuntime{
			routerUsage: ctxUsage{Used: 96000, Window: 200000},
		},
	}

	sp.mu.Lock()
	mid := sp.snapshotRouterMeterLocked(false)
	fresh := sp.snapshotRouterMeterLocked(true)
	sp.mu.Unlock()

	if mid.Usage.Used != 96000 || mid.Usage.Window != 200000 || mid.RotateCap != 150000 {
		t.Fatalf("mid-session usage/cap = %+v (cap=%d), want 96000/200000 cap=150000", mid.Usage, mid.RotateCap)
	}
	if fresh.Usage.Used != 0 || fresh.Usage.Window != 0 || fresh.RotateCap != 0 {
		t.Fatalf("fresh session must suppress stale routerUsage and RotateCap, got usage=%+v cap=%d", fresh.Usage, fresh.RotateCap)
	}
	wantWorkers := routerWorkerCounts{
		Known:   true,
		Working: 5, // working, starting, waiting, retrying, empty-agent
		Idle:    2, // idle, done
		Blocked: 1,
		Errored: 1,
		Unknown: 1,
	}
	if mid.Workers != wantWorkers {
		t.Fatalf("worker counts = %+v, want %+v", mid.Workers, wantWorkers)
	}
	if fresh.Workers != wantWorkers {
		t.Fatalf("fresh worker counts = %+v, want %+v", fresh.Workers, wantWorkers)
	}
}

func TestSnapshotRouterMeterLockedRotateCapScenarios(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name            string
		rotatePct       int
		rotateMaxTokens int
		usage           ctxUsage
		fresh           bool
		wantCap         int
		wantMeter       string
	}{
		{
			name:      "512k_default_75_uses_272k_soft_cap",
			rotatePct: 0,
			usage:     ctxUsage{Used: 196000, Window: 512000},
			wantCap:   272000,
			wantMeter: "ctx 72% (196k/272k) · workers 0",
		},
		{
			name:            "512k_409k_soft_cap_disabled_uses_safe_compact_336k",
			rotatePct:       0,
			rotateMaxTokens: -1,
			usage:           ctxUsage{Used: 196000, Window: 512000, AutoCompactWindow: 409600},
			wantCap:         335872,
			wantMeter:       "ctx 58% (196k/336k) · workers 0",
		},
		{
			name:      "1M_default_75_uses_272k_soft_cap",
			rotatePct: 0,
			usage:     ctxUsage{Used: 210000, Window: 1000000},
			wantCap:   272000,
			wantMeter: "ctx 77% (210k/272k) · workers 0",
		},
		{
			name:            "1M_default_75_soft_cap_disabled_uses_750k",
			rotatePct:       0,
			rotateMaxTokens: -1,
			usage:           ctxUsage{Used: 210000, Window: 1000000},
			wantCap:         750000,
			wantMeter:       "ctx 28% (210k/750k) · workers 0",
		},
		{
			name:            "1M_custom_rotate_max_tokens_400k",
			rotatePct:       0,
			rotateMaxTokens: 400000,
			usage:           ctxUsage{Used: 200000, Window: 1000000},
			wantCap:         400000,
			wantMeter:       "ctx 50% (200k/400k) · workers 0",
		},
		{
			name:      "200k_default_75_uses_150k_cap",
			rotatePct: 0,
			usage:     ctxUsage{Used: 84000, Window: 200000},
			wantCap:   150000,
			wantMeter: "ctx 56% (84k/150k) · workers 0",
		},
		{
			name:      "custom_rotate_pct_60_on_200k",
			rotatePct: 60,
			usage:     ctxUsage{Used: 84000, Window: 200000},
			wantCap:   120000,
			wantMeter: "ctx 70% (84k/120k) · workers 0",
		},
		{
			name:      "custom_rotate_pct_20_on_1M",
			rotatePct: 20,
			usage:     ctxUsage{Used: 150000, Window: 1000000},
			wantCap:   200000,
			wantMeter: "ctx 75% (150k/200k) · workers 0",
		},
		{
			name:      "auto_compact_200k_uses_safe_150k_headroom",
			rotatePct: 0,
			usage:     ctxUsage{Used: 120000, Window: 512000, AutoCompactWindow: 200000},
			wantCap:   150000,
			wantMeter: "ctx 80% (120k/150k) · workers 0 · rotating soon",
		},
		{
			name:      "disabled_rotate_pct_negative_falls_back_to_window",
			rotatePct: -1,
			usage:     ctxUsage{Used: 196000, Window: 512000},
			wantCap:   0,
			wantMeter: "ctx 38% (196k/512k) · workers 0",
		},
		{
			name:      "disabled_rotate_pct_negative_without_window_omits_pct",
			rotatePct: -1,
			usage:     ctxUsage{Used: 84500},
			wantCap:   0,
			wantMeter: "ctx 85k · workers 0",
		},
		{
			name:      "over_cap_not_clamped",
			rotatePct: 0,
			usage:     ctxUsage{Used: 278000, Window: 512000},
			wantCap:   272000,
			wantMeter: "ctx 102% (278k/272k) · workers 0 · rotating soon",
		},
		{
			name:      "fresh_turn_suppresses_ctx_and_cap",
			rotatePct: 0,
			usage:     ctxUsage{Used: 255000, Window: 512000},
			fresh:     true,
			wantCap:   0,
			wantMeter: "workers 0",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sp := &Super{
				st: &State{
					Settings: Settings{RotatePct: tc.rotatePct, RotateMaxTokens: tc.rotateMaxTokens},
					Workers:  map[string]*Worker{},
				},
				routerRuntime: routerRuntime{
					routerUsage: tc.usage,
				},
			}
			sp.mu.Lock()
			m := sp.snapshotRouterMeterLocked(tc.fresh)
			sp.mu.Unlock()

			if m.RotateCap != tc.wantCap {
				t.Fatalf("RotateCap = %d, want %d", m.RotateCap, tc.wantCap)
			}
			if got := formatRouterMeter(m); got != tc.wantMeter {
				t.Fatalf("formatRouterMeter = %q, want %q", got, tc.wantMeter)
			}
		})
	}
}

func TestFormatDeliverPromptWithMeter(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 12, 14, 14, 30, 0, 0, time.UTC)
	t1 := &Trigger{ID: "t57120", Thread: mainThread, Source: "chat", From: "you", Text: "check PR", At: at}
	t2 := &Trigger{ID: "t57121", Thread: mainThread, Source: "worker", From: "wk-a", Text: "done", At: at.Add(time.Minute)}
	meter := routerMeter{
		Usage:     ctxUsage{Used: 84000, Window: 200000},
		RotateCap: 150000,
		Workers:   routerWorkerCounts{Known: true, Working: 2, Idle: 1},
		Turn:      9,
	}

	single := formatDeliverPromptWithMeter(routerName, false, "", 200, "calico", []*Trigger{t1}, meter)
	wantSingleHead := "[calico] 1 new event · ctx 56% (84k/150k) · workers 2 working, 1 idle · turn 9\n\n#t57120 · chat:main · chat · from you · 14:30\n"
	if !strings.HasPrefix(single, wantSingleHead) {
		t.Fatalf("single metered prompt mismatch:\nwant prefix:\n%s\ngot:\n%s", wantSingleHead, single)
	}

	batched := formatDeliverPromptWithMeter(routerName, false, "", 200, "calico", []*Trigger{t1, t2}, meter)
	wantBatchHead := "[calico] 2 new events (batched) · ctx 56% (84k/150k) · workers 2 working, 1 idle · turn 9\n\n#t57120 · "
	if !strings.HasPrefix(batched, wantBatchHead) {
		t.Fatalf("batched metered prompt mismatch:\nwant prefix:\n%s\ngot:\n%s", wantBatchHead, batched)
	}

	const preamble = "[calico] Session start. Read ROUTER.md.\nThere are no open tasks.\n"
	freshMeter := routerMeter{Workers: routerWorkerCounts{Known: true}, Turn: 1}
	freshPrompt := formatDeliverPromptWithMeter(routerName, true, preamble, 200, "calico", []*Trigger{t1}, freshMeter)
	if !strings.HasPrefix(freshPrompt, preamble+"\n[calico] 1 new event · workers 0 · turn 1\n\n#t57120 · ") {
		t.Fatalf("fresh prompt altered preamble or meter placement:\n%s", freshPrompt)
	}

	// Empty meter keeps legacy header verbatim.
	plain := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{t1})
	if !strings.HasPrefix(plain, "[calico] 1 new event\n\n#t57120 · ") {
		t.Fatalf("empty-meter header changed:\n%s", plain)
	}

	// Worker prompts never carry the router meter.
	wkBrief := &Trigger{ID: "t57122", Thread: mainThread, Source: "system", From: routerName, Text: "Fix bug", At: at}
	if got := formatDeliverPromptWithMeter("wk-1", false, "", 200, "calico", []*Trigger{wkBrief}, meter); got != "Fix bug" {
		t.Fatalf("worker initial brief unexpectedly modified: %q", got)
	}
	wkFollow := &Trigger{ID: "t57123", Thread: mainThread, Source: "router", From: routerName, Text: "Add test", At: at}
	if got := formatDeliverPromptWithMeter("wk-1", false, "", 200, "calico", []*Trigger{wkFollow}, meter); strings.Contains(got, "ctx ") || strings.Contains(got, "workers ") {
		t.Fatalf("worker follow-up leaked router meter: %q", got)
	}
}

func TestDeliverRouterMeterEndToEnd(t *testing.T) {
	ctx := context.Background()

	t.Run("fresh_turn_1_omits_stale_ctx_and_subsequent_turn_uses_exact_transcript_count", func(t *testing.T) {
		_, sp, mock, logPath := newRouterAckTestEnv(t, "claude", "idle", "❯ ", true)
		sp.mu.Lock()
		sp.routerFresh = true
		sp.routerUsage = ctxUsage{Used: 150000, Window: 200000} // stale pre-handover sample
		sp.st.Workers["wk-run"] = &Worker{Name: "wk-run", Kind: "claude", Status: workerStatusWorking}
		sp.st.Workers["wk-idle"] = &Worker{Name: "wk-idle", Kind: "claude", Status: workerStatusIdle}
		sp.st.Workers["wk-blk"] = &Worker{Name: "wk-blk", Kind: "claude", Status: workerStatusBlocked}
		sp.st.Workers["wk-done-ended"] = &Worker{Name: "wk-done-ended", Kind: "claude", Status: workerStatusDone, Ended: true}
		sp.mu.Unlock()

		live := liveAgent{Name: routerName, Pane: mock.pane.paneID, Kind: "claude", Status: "idle", Ready: true, Session: mock.session}
		trig1 := sp.Ingest("chat", mainThread, "you", "first turn after handover", "", "", "")
		sp.deliverWithLive(ctx, routerName, []*Trigger{trig1}, &live, false)

		prompts := mock.promptTexts()
		if len(prompts) != 1 {
			t.Fatalf("prompts = %d, want 1", len(prompts))
		}
		if !strings.Contains(prompts[0], "\n[calico] 1 new event · workers 1 working (claude:1), 1 idle, 1 blocked · turn 1\n") {
			t.Fatalf("fresh turn 1 meter mismatch:\n%s", prompts[0])
		}
		if strings.Contains(prompts[0], "ctx ") {
			t.Fatalf("fresh turn 1 leaked stale pre-handover ctx:\n%s", prompts[0])
		}

		// Record 3 turns in the session transcript (small file -> began == 0 -> exact)
		// and update sampled usage, then deliver turn 4.
		now := time.Now()
		appendRouterUserLog(t, logPath, prompts[0], now.Add(-3*time.Minute))
		appendRouterUserLog(t, logPath, "[calico] 1 new event\n\n#t2 · chat:main · chat · 10:01\n  turn 2", now.Add(-2*time.Minute))
		appendRouterUserLog(t, logPath, "[calico] 1 new event\n\n#t3 · chat:main · chat · 10:02\n  turn 3", now.Add(-time.Minute))

		sp.mu.Lock()
		sp.routerPendingAck = nil
		sp.routerUsage = ctxUsage{Used: 84000, Window: 200000}
		sp.st.Workers["wk-start"] = &Worker{Name: "wk-start", Kind: "codex", Status: workerStatusStarting}
		sp.mu.Unlock()

		trig2 := sp.Ingest("chat", mainThread, "you", "fourth turn", "", "", "")
		sp.deliverWithLive(ctx, routerName, []*Trigger{trig2}, &live, false)

		prompts = mock.promptTexts()
		if len(prompts) != 2 {
			t.Fatalf("prompts = %d, want 2", len(prompts))
		}
		wantLine := "[calico] 1 new event · ctx 56% (84k/150k) · workers 2 working (claude:1 codex:1), 1 idle, 1 blocked · turn 4\n"
		if !strings.HasPrefix(prompts[1], wantLine) {
			t.Fatalf("turn 4 meter mismatch:\nwant prefix: %q\ngot:\n%s", wantLine, prompts[1])
		}
	})

	t.Run("adopted_large_transcript_tail_seek_omits_inexact_turn_count", func(t *testing.T) {
		_, sp, mock, logPath := newRouterAckTestEnv(t, "claude", "idle", "❯ ", true)
		// Write >1 MiB transcript with >=30 messages inside the 1 MiB tail so
		// openTail() stops mid-file (began > 0) instead of expanding to byte 0.
		bigPayload := strings.Repeat("x", 32*1024)
		now := time.Now()
		for i := range 45 {
			appendRouterUserLog(t, logPath, "[calico] 1 new event\n\n#t0 · chat:main · chat · 10:00\n  "+bigPayload, now.Add(time.Duration(i-45)*time.Minute))
		}
		fi, err := os.Stat(logPath)
		if err != nil || fi.Size() <= 1<<20 {
			t.Fatalf("test transcript size = %d (err=%v), want >1 MiB", fi.Size(), err)
		}

		sp.mu.Lock()
		sp.routerUsage = ctxUsage{Used: 116000, Window: 200000}
		sp.mu.Unlock()

		live := liveAgent{Name: routerName, Pane: mock.pane.paneID, Kind: "claude", Status: "idle", Ready: true, Session: mock.session}
		trig := sp.Ingest("chat", mainThread, "you", "after hub restart", "", "", "")
		sp.deliverWithLive(ctx, routerName, []*Trigger{trig}, &live, false)

		prompts := mock.promptTexts()
		if len(prompts) != 1 {
			t.Fatalf("prompts = %d, want 1", len(prompts))
		}
		wantLine := "[calico] 1 new event · ctx 77% (116k/150k) · workers 0\n"
		if !strings.HasPrefix(prompts[0], wantLine) {
			t.Fatalf("adopted >1 MiB session must omit inexact turn count:\nwant prefix: %q\ngot:\n%s", wantLine, prompts[0])
		}
		if strings.Contains(prompts[0], " · turn ") {
			t.Fatalf("adopted >1 MiB session fabricated a turn count:\n%s", prompts[0])
		}
	})

	t.Run("missing_transcript_omits_turn_cleanly", func(t *testing.T) {
		_, sp, mock, _ := newRouterAckTestEnv(t, "claude", "idle", "❯ ", false)
		sp.mu.Lock()
		sp.routerUsage = ctxUsage{Used: 40000, Window: 200000}
		sp.mu.Unlock()

		live := liveAgent{Name: routerName, Pane: mock.pane.paneID, Kind: "claude", Status: "idle", Ready: true}
		trig := sp.Ingest("chat", mainThread, "you", "no transcript yet", "", "", "")
		sp.deliverWithLive(ctx, routerName, []*Trigger{trig}, &live, false)

		prompts := mock.promptTexts()
		if len(prompts) != 1 {
			t.Fatalf("prompts = %d, want 1", len(prompts))
		}
		wantLine := "[calico] 1 new event · ctx 26% (40k/150k) · workers 0\n"
		if !strings.HasPrefix(prompts[0], wantLine) {
			t.Fatalf("missing-transcript prompt mismatch:\nwant prefix: %q\ngot:\n%s", wantLine, prompts[0])
		}
	})

	t.Run("512k_window_uses_272k_soft_cap_and_disabled_rotate_falls_back_to_window", func(t *testing.T) {
		_, sp, mock, _ := newRouterAckTestEnv(t, "claude", "idle", "❯ ", false)
		sp.mu.Lock()
		sp.routerUsage = ctxUsage{Used: 196000, Window: 512000}
		sp.mu.Unlock()

		live := liveAgent{Name: routerName, Pane: mock.pane.paneID, Kind: "claude", Status: "idle", Ready: true}
		trig1 := sp.Ingest("chat", mainThread, "you", "512k default cap", "", "", "")
		sp.deliverWithLive(ctx, routerName, []*Trigger{trig1}, &live, false)

		sp.mu.Lock()
		sp.routerPendingAck = nil
		sp.st.Settings.RotatePct = -1 // disable automatic handover
		sp.mu.Unlock()

		trig2 := sp.Ingest("chat", mainThread, "you", "512k auto-handover disabled", "", "", "")
		sp.deliverWithLive(ctx, routerName, []*Trigger{trig2}, &live, false)

		prompts := mock.promptTexts()
		if len(prompts) != 2 {
			t.Fatalf("prompts = %d, want 2", len(prompts))
		}
		wantCapped := "[calico] 1 new event · ctx 72% (196k/272k) · workers 0\n"
		if !strings.HasPrefix(prompts[0], wantCapped) {
			t.Fatalf("512k capped prompt mismatch:\nwant prefix: %q\ngot:\n%s", wantCapped, prompts[0])
		}
		wantFallback := "[calico] 1 new event · ctx 38% (196k/512k) · workers 0\n"
		if !strings.HasPrefix(prompts[1], wantFallback) {
			t.Fatalf("512k disabled-rotate fallback mismatch:\nwant prefix: %q\ngot:\n%s", wantFallback, prompts[1])
		}
	})
}

func TestRouterMeterPreservesEventParsersAndScreenDetectors(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	meter := routerMeter{
		Usage:     ctxUsage{Used: 255000, Window: 512000},
		RotateCap: 250000,
		Workers:   routerWorkerCounts{Known: true, Working: 2, Idle: 1, Blocked: 1, Errored: 1},
		Turn:      17,
	}
	triggers := []*Trigger{
		{
			ID:     "t57201",
			Source: "worker",
			Thread: mainThread,
			From:   "wk-alpha",
			At:     now,
			Text:   "Worker log quoted:\n⎿  API Error: 529 overloaded\nNot logged in · Please run /login",
		},
		{
			ID:     "t57202",
			Source: "chat",
			Thread: mainThread,
			From:   "you",
			At:     now.Add(time.Second),
			Text:   "Please summarize status.",
		},
	}

	singlePrompt := formatDeliverPromptWithMeter(routerName, false, "", 200, "calico", triggers[:1], meter)
	batchPrompt := formatDeliverPromptWithMeter(routerName, false, "", 200, "calico", triggers, meter)

	// 1) Recovery header matching (msg_lifecycle.go).
	if !routerUserHasDeliveryHeaders(singlePrompt, []string{"t57201"}) {
		t.Fatalf("routerUserHasDeliveryHeaders rejected metered single prompt:\n%s", singlePrompt)
	}
	if !routerUserHasDeliveryHeaders(batchPrompt, []string{"t57201", "t57202"}) {
		t.Fatalf("routerUserHasDeliveryHeaders rejected metered batch prompt:\n%s", batchPrompt)
	}

	// 2) External session / transcript ownership markers (external.go).
	for _, p := range []string{singlePrompt, batchPrompt} {
		if !calicoSession(firstLine(p)) {
			t.Fatalf("calicoSession rejected metered header %q", firstLine(p))
		}
		tmp := filepath.Join(t.TempDir(), "router.jsonl")
		if err := os.WriteFile(tmp, []byte(p), 0o600); err != nil {
			t.Fatal(err)
		}
		if !calicoTranscriptMarked(tmp) {
			t.Fatalf("calicoTranscriptMarked rejected metered prompt:\n%s", p)
		}
	}

	// 3) Unsent composer check (super_worker_runtime.go).
	if !screenHasUnsentPrompt("● Done.\n❯ [calico] 1 new event\n  ? for shortcuts", singlePrompt) {
		t.Fatalf("screenHasUnsentPrompt failed to match metered prompt against composer line")
	}

	// 4) Unified screen boundary, auth-wall, and error detectors (cli_auth.go + super_router.go),
	//    including narrow 36-col wrapping (with "1 errored") and ACP clipped single-line echoes,
	//    both with and without LastPrompts.
	for _, tc := range []struct {
		name   string
		prompt string
	}{
		{"single", singlePrompt},
		{"batch", batchPrompt},
	} {
		rendered := "❯ " + strings.TrimRight(tc.prompt, "\n")
		wrapped36 := hardWrapForTest(rendered, 36)
		acpLine := "> " + clip(oneLine(tc.prompt), bridgePromptPreviewBytes)
		acpWrapped := hardWrapForTest(acpLine, 44)

		for _, shape := range []struct {
			name    string
			body    string
			prompts []string
		}{
			{"normal_with_prompt", rendered, []string{tc.prompt}},
			{"normal_no_prompt", rendered, nil},
			{"wrapped36_with_prompt", wrapped36, []string{tc.prompt}},
			{"wrapped36_no_prompt", wrapped36, nil},
			{"acp_with_prompt", acpLine, []string{tc.prompt}},
			{"acp_no_prompt", acpLine, nil},
			{"acp_wrapped_with_prompt", acpWrapped, []string{tc.prompt}},
			{"acp_wrapped_no_prompt", acpWrapped, nil},
		} {
			t.Run(tc.name+"/"+shape.name, func(t *testing.T) {
				if wall, hasWall, errMsg := inspectRouterScreen(shape.body+"\n❯ \n", shape.prompts); hasWall || errMsg != "" {
					t.Fatalf("clean metered screen false-positived: hasWall=%v wall=%+v err=%q\nscreen:\n%s", hasWall, wall, errMsg, shape.body)
				}
				if _, _, errMsg := inspectRouterScreen(shape.body+"\nAPI Error: 429 RESOURCE_EXHAUSTED\n", shape.prompts); !strings.Contains(errMsg, "429 RESOURCE_EXHAUSTED") {
					t.Fatalf("metered screen hid genuine post-prompt 429 error: got %q", errMsg)
				}
				if wall, hasWall, _ := inspectRouterScreen(shape.body+"\nNot logged in · Please run /login\n", shape.prompts); !hasWall || wall.Rule != cliAuthRuleLoginBanner {
					t.Fatalf("metered screen hid genuine post-prompt login wall: hasWall=%v wall=%+v", hasWall, wall)
				}
			})
		}
	}
}
