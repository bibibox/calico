package calico

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestDynamicHandoverThresholdsAndUnknownFallback(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		usage         ctxUsage
		rotatePct     int
		wantRotateCap int
		wantIdleFloor int
		wantReasonAt  string
	}{
		{
			name:          "200k_window_default_75",
			usage:         ctxUsage{Window: 200000},
			rotatePct:     defaultRotatePct,
			wantRotateCap: 150000,
			wantIdleFloor: 120000,
			wantReasonAt:  "pct",
		},
		{
			name:          "400k_window_default_75",
			usage:         ctxUsage{Window: 400000},
			rotatePct:     defaultRotatePct,
			wantRotateCap: 300000,
			wantIdleFloor: 240000,
			wantReasonAt:  "pct",
		},
		{
			name:          "512k_window_default_75_below_auto_compact",
			usage:         ctxUsage{Window: 512000, AutoCompactWindow: 409600},
			rotatePct:     defaultRotatePct,
			wantRotateCap: 384000,
			wantIdleFloor: 307200,
			wantReasonAt:  "pct",
		},
		{
			name:          "512k_window_85_clamped_by_auto_compact",
			usage:         ctxUsage{Window: 512000, AutoCompactWindow: 409600},
			rotatePct:     85,
			wantRotateCap: 409600,
			wantIdleFloor: 327680,
			wantReasonAt:  "tokens",
		},
		{
			name:          "1M_window_default_75_no_250k_cap",
			usage:         ctxUsage{Window: 1000000},
			rotatePct:     defaultRotatePct,
			wantRotateCap: 750000,
			wantIdleFloor: 600000,
			wantReasonAt:  "pct",
		},
		{
			name:          "2M_window_custom_60",
			usage:         ctxUsage{Window: 2000000},
			rotatePct:     60,
			wantRotateCap: 1200000,
			wantIdleFloor: 960000,
			wantReasonAt:  "pct",
		},
		{
			name:          "unknown_window_default_75_fallback",
			usage:         ctxUsage{},
			rotatePct:     defaultRotatePct,
			wantRotateCap: 150000,
			wantIdleFloor: 120000,
			wantReasonAt:  "tokens",
		},
		{
			name:          "unknown_window_custom_60_fallback",
			usage:         ctxUsage{},
			rotatePct:     60,
			wantRotateCap: 120000,
			wantIdleFloor: 96000,
			wantReasonAt:  "tokens",
		},
		{
			name:          "unknown_window_with_explicit_auto_compact",
			usage:         ctxUsage{AutoCompactWindow: 180000},
			rotatePct:     defaultRotatePct,
			wantRotateCap: 180000,
			wantIdleFloor: 144000,
			wantReasonAt:  "tokens",
		},
		{
			name:          "disabled_rotate_pct_zero",
			usage:         ctxUsage{Window: 1000000},
			rotatePct:     0,
			wantRotateCap: 0,
			wantIdleFloor: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := effectiveRouterRotateTokens(tc.usage, tc.rotatePct); got != tc.wantRotateCap {
				t.Fatalf("effectiveRouterRotateTokens = %d, want %d", got, tc.wantRotateCap)
			}
			if got := effectiveIdleRotateFloorTokens(tc.usage, tc.rotatePct); got != tc.wantIdleFloor {
				t.Fatalf("effectiveIdleRotateFloorTokens = %d, want %d", got, tc.wantIdleFloor)
			}
			if tc.wantRotateCap <= 0 {
				u := tc.usage
				u.Used = 900000
				if ok, _ := shouldRotateForSize(u, tc.rotatePct); ok {
					t.Fatal("disabled rotatePct must not trigger rotation")
				}
				if shouldRotateIdleColdCache("claude", u, tc.rotatePct, 6*time.Hour, claudeSettings{}, 0) {
					t.Fatal("disabled rotatePct must not trigger idle rotation")
				}
				return
			}

			below := tc.usage
			below.Used = tc.wantRotateCap - 1
			if ok, why := shouldRotateForSize(below, tc.rotatePct); ok || why != "" {
				t.Fatalf("below cap (%d) unexpectedly rotated: (%v, %q)", below.Used, ok, why)
			}
			atCap := tc.usage
			atCap.Used = tc.wantRotateCap
			if ok, why := shouldRotateForSize(atCap, tc.rotatePct); !ok || why != tc.wantReasonAt {
				t.Fatalf("at cap (%d) = (%v, %q), want (true, %q)", atCap.Used, ok, why, tc.wantReasonAt)
			}

			idleBelow := tc.usage
			idleBelow.Used = tc.wantIdleFloor - 1
			if shouldRotateIdleColdCache("claude", idleBelow, tc.rotatePct, 4*time.Hour, claudeSettings{}, 0) {
				t.Fatalf("below idle floor (%d) unexpectedly rotated", idleBelow.Used)
			}
			idleAt := tc.usage
			idleAt.Used = tc.wantIdleFloor
			if !shouldRotateIdleColdCache("claude", idleAt, tc.rotatePct, 3*time.Hour, claudeSettings{}, 0) {
				t.Fatalf("at idle floor (%d) failed to rotate at 3h", idleAt.Used)
			}
		})
	}
}

func TestWorkerTurnSummaryPreservesLongReplyAndAppendsPointerOnOverflow(t *testing.T) {
	t.Parallel()

	// 1) 3000-rune CJK reply (~9000 bytes, well above old 1200-byte clip) stays 100% verbatim.
	cjk3000 := "汇总报告：" + strings.Repeat("已完成模块验证与回归检查。", 249) + "尾行结论：全部通过。"
	if n := utf8.RuneCountInString(cjk3000); n < 3000 || len(cjk3000) < 9000 {
		t.Fatalf("unexpected fixture size: runes=%d bytes=%d", n, len(cjk3000))
	}
	if got := clipWorkerTurnSummary(cjk3000, "wk-audit", "/usr/local/bin/calico", "/tmp/tr.jsonl"); got != cjk3000 {
		t.Fatalf("3000-rune CJK worker reply was truncated prematurely: got %d runes", utf8.RuneCountInString(got))
	}

	// 2) Exact boundary (workerTurnSummaryMaxRunes) stays verbatim without truncation marker.
	exact := strings.Repeat("甲", workerTurnSummaryMaxRunes)
	if got := clipWorkerTurnSummary(exact, "wk-exact", "calico", "/tmp/exact.jsonl"); got != exact {
		t.Fatalf("exact %d-rune reply mutated: got %d runes", workerTurnSummaryMaxRunes, utf8.RuneCountInString(got))
	}

	// 3) Overflow (>16000 runes) truncates cleanly on rune boundary with both transcript and show pointers.
	huge := strings.Repeat("长输出段", 4500) // 18000 runes
	gotLocal := clipWorkerTurnSummary(huge, "wk-huge", "/opt/calico", "/var/log/session-1.jsonl")
	if !utf8.ValidString(gotLocal) {
		t.Fatal("clipped local summary contains invalid UTF-8")
	}
	for _, want := range []string{
		fmt.Sprintf("[truncated at %d/18000 runes;", workerTurnSummaryMaxRunes),
		"transcript: /var/log/session-1.jsonl",
		"run `/opt/calico show --screen wk-huge`",
	} {
		if !strings.Contains(gotLocal, want) {
			t.Fatalf("local clipped summary missing pointer %q:\ntail=%q", want, tailRunes(gotLocal, 200))
		}
	}

	// Remote worker (no local transcript path) still gets explicit show --screen pointer.
	gotRemote := clipWorkerTurnSummary(huge, "wk-remote", "calico", "")
	if !strings.Contains(gotRemote, "run `calico show --screen wk-remote`") || strings.Contains(gotRemote, "transcript:") {
		t.Fatalf("remote clipped summary pointer unexpected: tail=%q", tailRunes(gotRemote, 200))
	}

	// 4) End-to-end: 10000-rune worker turn arrives spilled at 8000 runes inline,
	//    and `calico show <trigger-id>` recovers all 10000 runes intact.
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	body10k := "详细结论开头：" + strings.Repeat("测试数据段落内容。", 1110) + "最终收尾标记。"
	if n := utf8.RuneCountInString(body10k); n <= routerInlineDeliverSpillRunes || n > workerTurnSummaryMaxRunes {
		t.Fatalf("fixture runes = %d, want in (%d, %d]", n, routerInlineDeliverSpillRunes, workerTurnSummaryMaxRunes)
	}
	w := &Worker{Name: "wk-long", ID: "w-long-1", Thread: mainThread, Kind: "codex"}
	sp.mu.Lock()
	trig := sp.ingestWorkerTurnLocked(w, clipWorkerTurnSummary(body10k, w.Name, sp.bin, ""))
	sp.mu.Unlock()

	prompt := formatDeliverPrompt(routerName, false, "", 200, sp.bin, []*Trigger{trig})
	if !strings.Contains(prompt, fmt.Sprintf("[spilled; run `calico show %s`]", trig.ID)) {
		t.Fatalf("10k-rune worker turn prompt missing spill pointer:\ntail=%q", tailRunes(prompt, 200))
	}
	shown, ok := sp.Show(trig.ID)
	if !ok || !strings.Contains(shown, "详细结论开头：") || !strings.Contains(shown, "最终收尾标记。") {
		t.Fatalf("Show(%s) did not preserve full 10k-rune worker turn (ok=%v)", trig.ID, ok)
	}
}

func TestInspectWorkerTurnOutcomeRemoteNoPremature1200Clip(t *testing.T) {
	t.Parallel()

	longReply := "远端总结：" + strings.Repeat("已验证每个接口的返回结构与耗时指标。", 150) + "远端收尾。"
	if len(longReply) <= 1200 {
		t.Fatalf("fixture bytes = %d, want > 1200", len(longReply))
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"text":           longReply,
			"turn_id":        "turn-remote-1",
			"started_at":     time.Now().UnixMilli(),
			"has_transcript": true,
		})
	}))
	defer ts.Close()

	sp := &Super{
		bin: "calico",
		s: &Server{
			herdr: &Herdr{
				remote: map[string]*Machine{
					"node-a": {
						ID:     "node-a",
						Online: true,
						client: &http.Client{
							Transport: harnessLimitsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
								clone := req.Clone(req.Context())
								clone.URL.Scheme = "http"
								clone.URL.Host = strings.TrimPrefix(ts.URL, "http://")
								return http.DefaultTransport.RoundTrip(clone)
							}),
						},
					},
				},
			},
		},
	}

	out := sp.inspectWorkerTurnOutcome(context.Background(), &Worker{
		Name:   "wk-node-a",
		PaneID: "w1:p1@node-a",
		Kind:   "codex",
	}, workerTurnBaseline{}, time.Time{}, time.Time{}, false)
	if !out.foundNew || out.summary != longReply {
		t.Fatalf("remote inspectWorkerTurnOutcome truncated or missed reply: found=%v len=%d want=%d", out.foundNew, len(out.summary), len(longReply))
	}
}

type harnessLimitsRoundTripFunc func(*http.Request) (*http.Response, error)

func (f harnessLimitsRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRelaxedMemoryBudgetsAndAtomicTaskIndexPointers(t *testing.T) {
	t.Parallel()

	// 1) Atomic task index pointer joining: >60 runes preserved intact up to 240 runes;
	//    overflow drops whole tokens cleanly with ", +N more" (never slicing a name mid-identifier).
	workers := []string{
		"worker-alpha-migration",
		"worker-beta-verification",
		"worker-gamma-rollout",
		"worker-delta-cleanup",
	}
	timers := []string{"m1001", "m2002"}
	raw := "Tracked by worker-alpha-migration, worker-beta-verification, worker-gamma-rollout, worker-delta-cleanup and timers m1001, m2002."
	gotPtrs := extractTaskPointers(raw, nil, nil, "", workers, timers)
	for _, want := range []string{
		"worker:worker-alpha-migration",
		"worker:worker-beta-verification",
		"worker:worker-gamma-rollout",
		"worker:worker-delta-cleanup",
		"timer:m1001",
		"timer:m2002",
	} {
		if !strings.Contains(gotPtrs, want) {
			t.Fatalf("extractTaskPointers dropped %q under relaxed 240-rune limit: got %q", want, gotPtrs)
		}
	}
	if strings.Contains(gotPtrs, "…") {
		t.Fatalf("extractTaskPointers unexpectedly truncated %d-rune pointer list: %q", utf8.RuneCountInString(gotPtrs), gotPtrs)
	}

	// Overflow test: 15 long worker tokens exceed 240 runes -> every rendered token must remain whole + ", +N more".
	var many []string
	for i := 1; i <= 15; i++ {
		many = append(many, fmt.Sprintf("worker:service-worker-%02d-pipeline", i))
	}
	joined := joinTaskPointers(many, taskIndexPtrRunes)
	if utf8.RuneCountInString(joined) > taskIndexPtrRunes {
		t.Fatalf("joinTaskPointers exceeded %d runes: got %d (%q)", taskIndexPtrRunes, utf8.RuneCountInString(joined), joined)
	}
	if !strings.Contains(joined, " more") || !strings.Contains(joined, ", +") {
		t.Fatalf("overflow joinTaskPointers should end with ', +N more', got %q", joined)
	}
	parts := strings.Split(joined, ", ")
	for _, p := range parts[:len(parts)-1] {
		if !strings.HasSuffix(p, "-pipeline") {
			t.Fatalf("joinTaskPointers sliced pointer token mid-identifier: %q (full=%q)", p, joined)
		}
	}

	// 2) Relaxed memory audit thresholds: 20 KB up-front, 3.5 KB task, 14 KB note all pass cleanly;
	//    >24 KB up-front, >4 KB task, >16 KB note are flagged.
	sp, _, _ := newPendingTestEnv(t)
	memDir := sp.memDir()
	mustWrite := func(rel, body string) {
		t.Helper()
		p := filepath.Join(memDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("instructions.md", strings.Repeat("a", 20<<10))
	mustWrite("notes/index.md", "# Notes\n- topic.md: summary\n")
	mustWrite("tasks/active.md", strings.Repeat("b", 3500))
	mustWrite("notes/topic.md", strings.Repeat("c", 14<<10))
	sp.writeTasksIndex()

	if rep := sp.auditMemoryBudget(); rep.HasViolations() {
		t.Fatalf("expected relaxed sizes (20KB up-front, 3.5KB task, 14KB note) to pass audit cleanly, got %+v", rep)
	}

	mustWrite("instructions.md", strings.Repeat("a", (24<<10)+1))
	mustWrite("tasks/active.md", strings.Repeat("b", (4<<10)+1))
	mustWrite("notes/topic.md", strings.Repeat("c", (16<<10)+1))
	repOver := sp.auditMemoryBudget()
	if !repOver.HasViolations() || repOver.UpFrontBytes <= upFrontBudget || len(repOver.Oversized) != 2 {
		t.Fatalf("expected violations above 24KB/4KB/16KB caps, got %+v", repOver)
	}

	// 3) messages.md preserves up to 24 lines and 1500 runes per message.
	var multiLines []string
	for i := 1; i <= 20; i++ {
		multiLines = append(multiLines, fmt.Sprintf("- step %02d: detailed milestone description kept intact", i))
	}
	longStructured := strings.Join(multiLines, "\n")
	sp.mu.Lock()
	e := sp.addEntryLocked("calico", mainThread, longStructured, "", "")
	e.At = time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	sp.mu.Unlock()
	if err := sp.writeMessages(); err != nil {
		t.Fatalf("writeMessages: %v", err)
	}
	msgBytes, err := os.ReadFile(filepath.Join(memDir, "messages.md"))
	if err != nil {
		t.Fatalf("read messages.md: %v", err)
	}
	if !strings.Contains(string(msgBytes), "step 20: detailed milestone description kept intact") {
		t.Fatalf("messages.md truncated 20-line structured reply:\n%s", string(msgBytes))
	}
}
