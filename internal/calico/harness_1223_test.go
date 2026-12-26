package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestHarness1223RateLimitRecognitionAndJitter(t *testing.T) {
	t.Parallel()

	t.Run("recognizes parenthesized 429 and too many active requests without weakening hard quota", func(t *testing.T) {
		t.Parallel()
		for _, msg := range []string{
			"API Error (429): Too many active requests",
			"Request failed (429)",
			"Error: too many active requests, retry shortly",
			"429 Too Many Active Requests",
			"upstream error ( 429 ): rate limit hit",
		} {
			if !isWorkerRateLimitError(msg) {
				t.Fatalf("isWorkerRateLimitError(%q) = false, want true", msg)
			}
			if !workerQuotaRe.MatchString(msg) {
				t.Fatalf("workerQuotaRe did not match %q", msg)
			}
			info := classifyWorkerAPIError(msg)
			if !info.Retryable || !info.RateLimit {
				t.Fatalf("classifyWorkerAPIError(%q) = %+v, want Retryable=true RateLimit=true", msg, info)
			}
		}

		// Hard quota with (429) must remain deterministic non-retryable.
		hardQuota := classifyWorkerAPIError("API Error (429): You have reached your daily limit")
		if hardQuota.Retryable || hardQuota.RateLimit {
			t.Fatalf("hard quota (429) must fail immediately, got %+v", hardQuota)
		}

		// Non-429 parenthesized numbers must not match.
		for _, benign := range []string{
			"processed (4290) records cleanly",
			"line (1429) ok",
		} {
			if isWorkerRateLimitError(benign) {
				t.Fatalf("isWorkerRateLimitError(%q) = true, want false", benign)
			}
		}
	})

	t.Run("429 backoff applies ±25% jitter deterministically and spreads random samples", func(t *testing.T) {
		t.Parallel()
		base := 60 * time.Second
		sp := &Super{}
		for _, tc := range []struct {
			u    float64
			want time.Duration
		}{
			{0.0, 45 * time.Second},
			{0.5, 60 * time.Second},
			{1.0, 75 * time.Second},
		} {
			sp.workerJitterFloat64 = func() float64 { return tc.u }
			if got := sp.jitterRateLimitWait(base); got != tc.want {
				t.Fatalf("jitterRateLimitWait(60s, u=%.1f) = %s, want %s", tc.u, got, tc.want)
			}
		}

		// Real random jitter stays within [0.75×, 1.25×] and produces spread.
		sp.workerJitterFloat64 = nil
		minWait, maxWait := 45*time.Second, 75*time.Second
		seen := map[time.Duration]bool{}
		for range 80 {
			got := sp.jitterRateLimitWait(base)
			if got < minWait || got > maxWait {
				t.Fatalf("random jitter %s out of [%s, %s]", got, minWait, maxWait)
			}
			seen[got] = true
		}
		if len(seen) < 10 {
			t.Fatalf("expected wide jitter spread across 80 samples, only saw %d unique values", len(seen))
		}
	})
}

func TestHarness1223RouterMeterPerEngineAndEngineConcurrencyCap(t *testing.T) {
	t.Parallel()

	t.Run("formatRouterMeter displays compact per-engine working counts and omits when zero", func(t *testing.T) {
		t.Parallel()
		sp := &Super{
			st: &State{
				Workers: map[string]*Worker{
					"wk-c1": {Name: "wk-c1", Kind: "claude", Status: workerStatusWorking},
					"wk-c2": {Name: "wk-c2", Kind: "claude", Status: workerStatusStarting},
					"wk-x1": {Name: "wk-x1", Kind: "codex", Status: workerStatusWaiting},
					"wk-a1": {Name: "wk-a1", Kind: "antigravity", Status: workerStatusRetrying},
					"wk-id": {Name: "wk-id", Kind: "codex", Status: workerStatusIdle},
				},
			},
			routerRuntime: routerRuntime{routerUsage: ctxUsage{Used: 84000, Window: 200000}},
		}
		sp.mu.Lock()
		m := sp.snapshotRouterMeterLocked(false)
		sp.mu.Unlock()

		got := formatRouterMeter(m)
		want := "ctx 56% (84k/150k) · workers 4 working (claude:2 agy:1 codex:1), 1 idle"
		if got != want {
			t.Fatalf("formatRouterMeter = %q, want %q", got, want)
		}

		// Header remains clean for router delivery & screen detectors.
		trig := &Trigger{ID: "t99100", Thread: mainThread, Source: "chat", From: "you", Text: "status", At: time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)}
		prompt := formatDeliverPromptWithMeter(routerName, false, "", 200, "calico", []*Trigger{trig}, m)
		if !routerUserHasDeliveryHeaders(prompt, []string{"t99100"}) {
			t.Fatalf("routerUserHasDeliveryHeaders rejected per-engine meter prompt:\n%s", prompt)
		}
		if wall, hasWall, errMsg := inspectRouterScreen("❯ "+prompt+"\n❯ \n", []string{prompt}); hasWall || errMsg != "" {
			t.Fatalf("inspectRouterScreen false-positived: hasWall=%v wall=%+v err=%q", hasWall, wall, errMsg)
		}
	})

	t.Run("settings PATCH validates and canonicalizes engine_max_concurrent", func(t *testing.T) {
		t.Parallel()
		sp, _, call := newPendingTestEnv(t)

		rec := call(http.MethodPatch, "/api/super/settings", map[string]any{
			"engine_max_concurrent": map[string]int{
				"antigravity": 3,
				"codex":       2,
				"claude":      0, // 0 means unlimited -> omitted
			},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("PATCH engine_max_concurrent: HTTP %d %s", rec.Code, rec.Body.String())
		}
		sp.mu.Lock()
		got := sp.settingsSnapshotLocked().EngineMaxConcurrent
		sp.mu.Unlock()
		if len(got) != 2 || got["agy"] != 3 || got["codex"] != 2 {
			t.Fatalf("normalized EngineMaxConcurrent = %#v, want {agy:3, codex:2}", got)
		}

		bad := call(http.MethodPatch, "/api/super/settings", map[string]any{
			"engine_max_concurrent": map[string]int{"codex": -1},
		})
		if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "invalid_engine_max_concurrent") {
			t.Fatalf("negative cap must return 400 invalid_engine_max_concurrent, got HTTP %d %s", bad.Code, bad.Body.String())
		}
	})

	t.Run("engine_max_concurrent queues excess spawns in FIFO order, exempts waiting workers from startup watchdog, and releases on completion", func(t *testing.T) {
		t.Parallel()
		var launchMu sync.Mutex
		var launched []string
		var nextPane atomic.Int32

		sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "workspace.create":
				id := nextPane.Add(1)
				label, _ := params["label"].(string)
				launchMu.Lock()
				launched = append(launched, label)
				launchMu.Unlock()
				return map[string]any{
					"workspace_id": "ws-" + label,
					"pane_id":      "ws-" + label + ":p" + string(rune('0'+id)),
				}, nil, false
			case "agent.rename", "pane.send_keys", "workspace.close":
				return map[string]any{"ok": true}, nil, false
			case "pane.list":
				return map[string]any{"panes": []any{}}, nil, false
			case "workspace.list":
				return map[string]any{"workspaces": []any{}}, nil, false
			case "agent.list":
				return map[string]any{"agents": []any{}}, nil, false
			default:
				return map[string]any{"ok": true}, nil, false
			}
		})
		t.Cleanup(func() { sp.cancelWaitingWorkerSpawns() })
		sp.s.home = t.TempDir()
		sp.workerStartupSoftTimeout = 10 * time.Millisecond
		sp.workerStartupHardTimeout = 20 * time.Millisecond

		sp.mu.Lock()
		sp.st.Settings.EngineMaxConcurrent = map[string]int{"codex": 1}
		sp.st.Settings.EngineOverrides = map[string]EngineLaunchOverride{
			"codex":  {Command: "/bin/sh"},
			"claude": {Command: "/bin/sh"},
		}
		// Pre-register an active working codex worker occupying the single slot.
		w1 := &Worker{
			Name: "wk-c1", Kind: "codex", Cwd: sp.s.home, Thread: mainThread,
			PaneID: "ws-c1:p1", WorkspaceID: "ws-c1", CreatedBy: routerName,
			CreatedAt: sp.now(), Status: workerStatusWorking,
		}
		sp.installWorkerGenerationLocked(w1)
		sp.mu.Unlock()

		// Spawn excess codex workers #2 and #3 via HTTP API -> must return 202 immediately with waiting_slot=true.
		spawnHTTP := func(name, kind string) map[string]any {
			t.Helper()
			start := time.Now()
			body := `{"name":"` + name + `","kind":"` + kind + `","cwd":"` + sp.s.home + `","task":"run check"}`
			req := httptest.NewRequest(http.MethodPost, "/api/super/spawn", strings.NewReader(body))
			rec := httptest.NewRecorder()
			sp.s.superSpawn(rec, req)
			if rec.Code != http.StatusAccepted {
				t.Fatalf("spawn %s: HTTP %d %s", name, rec.Code, rec.Body.String())
			}
			if elapsed := time.Since(start); elapsed > 2*time.Second {
				t.Fatalf("queued spawn %s blocked %s instead of returning 202 promptly", name, elapsed)
			}
			var out map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode spawn %s: %v", name, err)
			}
			return out
		}

		res2 := spawnHTTP("wk-c2", "codex")
		res3 := spawnHTTP("wk-c3", "codex")
		if res2["waiting_slot"] != true || res3["waiting_slot"] != true {
			t.Fatalf("expected waiting_slot=true for excess codex spawns, got res2=%v res3=%v", res2, res3)
		}

		// Startup watchdog running far in the future must NOT fail slot-waiting workers.
		sp.watchStartingWorkersAt(context.Background(), map[string]liveAgent{}, sp.now().Add(10*time.Minute))
		sp.mu.Lock()
		if sp.st.Workers["wk-c2"].Ended || sp.st.Workers["wk-c3"].Ended {
			sp.mu.Unlock()
			t.Fatalf("startup watchdog must not fail slot-waiting workers")
		}
		if !sp.isWorkerSlotWaitingLocked(sp.st.Workers["wk-c2"]) || !sp.isWorkerSlotWaitingLocked(sp.st.Workers["wk-c3"]) {
			sp.mu.Unlock()
			t.Fatalf("workers should still be marked slot-waiting while wk-c1 is active")
		}
		sp.mu.Unlock()

		// Verify wk-c2 and wk-c3 have NOT launched yet.
		launchMu.Lock()
		if len(launched) != 0 {
			launchMu.Unlock()
			t.Fatalf("excess codex workers launched before slot freed: %v", launched)
		}
		launchMu.Unlock()

		// Release wk-c1 (transition to done) -> wk-c2 must acquire the slot first (FIFO), while wk-c3 keeps waiting.
		sp.mu.Lock()
		ok := sp.transitionWorkerSettledLocked(sp.st.Workers["wk-c1"], workerStatusDone, sp.now())
		sp.mu.Unlock()
		if !ok {
			t.Fatalf("failed to settle wk-c1")
		}

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if !sp.isWorkerSlotWaiting("wk-c2") {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if sp.isWorkerSlotWaiting("wk-c2") {
			t.Fatalf("wk-c2 failed to acquire freed codex slot")
		}
		if !sp.isWorkerSlotWaiting("wk-c3") {
			t.Fatalf("wk-c3 acquired slot while wk-c2 still occupies the 1 codex slot")
		}

		// Cancel wk-c3 while still waiting -> cleanly exits slot queue.
		sp.mu.Lock()
		sp.cancelWorkerSpawnLocked("wk-c3")
		sp.mu.Unlock()
		deadline = time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if !sp.isWorkerSlotWaiting("wk-c3") {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if sp.isWorkerSlotWaiting("wk-c3") {
			t.Fatalf("cancelled wk-c3 remained in workerSlotWaiting")
		}
	})
}

func TestHarness1223QueueStalledAndSendInterrupt(t *testing.T) {
	t.Parallel()

	t.Run("scanQueueTimeouts injects one-time queue_stalled alert past 3m threshold", func(t *testing.T) {
		t.Parallel()
		sp, _, _ := newPendingTestEnv(t)
		now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
		sp.nowFn = func() time.Time { return now }
		w := &Worker{Name: "wk-busy", Kind: "codex", Thread: mainThread, Status: workerStatusWorking, CreatedAt: now}
		sp.mu.Lock()
		sp.installWorkerGenerationLocked(w)
		sp.mu.Unlock()

		tr := sp.Ingest("router", mainThread, routerName, "switch to plan B immediately", "", "wk-busy", "")
		// At +2m59s: below 3m stall threshold -> 0 queue_stalled alerts.
		now = now.Add(2*time.Minute + 59*time.Second)
		sp.scanQueueTimeouts()
		countStalled := func() []*Trigger {
			sp.mu.Lock()
			defer sp.mu.Unlock()
			var out []*Trigger
			for _, x := range sp.st.Triggers {
				if x != nil && x.Meta[triggerMetaKind] == workerTriggerQueueStalled {
					out = append(out, x)
				}
			}
			return out
		}
		if got := countStalled(); len(got) != 0 {
			t.Fatalf("unexpected queue_stalled before 3m: %+v", got)
		}

		// At +3m01s: emits exactly 1 queue_stalled trigger referencing tr.ID and --interrupt.
		now = now.Add(2 * time.Second)
		sp.scanQueueTimeouts()
		stalled := countStalled()
		if len(stalled) != 1 {
			t.Fatalf("expected 1 queue_stalled alert at +3m01s, got %d", len(stalled))
		}
		if stalled[0].Meta["queued_trigger_id"] != tr.ID || !strings.Contains(stalled[0].Text, "--interrupt") {
			t.Fatalf("unexpected queue_stalled payload: meta=%+v text=%q", stalled[0].Meta, stalled[0].Text)
		}

		// Repeated scans must NOT duplicate the alert for the same trigger.
		now = now.Add(2 * time.Minute)
		sp.scanQueueTimeouts()
		if got := countStalled(); len(got) != 1 {
			t.Fatalf("queue_stalled duplicated across scans: got %d, want 1", len(got))
		}
	})

	t.Run("send --interrupt triggers Esc/ACP cancel and delivers immediately on busy workers while keeping default unchanged", func(t *testing.T) {
		t.Parallel()
		// 1) CLI parser checks: default omits interrupt; --interrupt sets true.
		defBody, err := parseSend([]string{"wk-1", "normal follow-up"}, nil, true)
		if err != nil {
			t.Fatalf("parseSend default: %v", err)
		}
		if _, has := defBody["interrupt"]; has {
			t.Fatalf("default parseSend must omit interrupt, got %+v", defBody)
		}
		intBody, err := parseSend([]string{"--interrupt", "wk-1", "change course"}, nil, true)
		if err != nil {
			t.Fatalf("parseSend --interrupt: %v", err)
		}
		if intBody["interrupt"] != true || intBody["to"] != "wk-1" || intBody["text"] != "change course" {
			t.Fatalf("parseSend --interrupt = %+v", intBody)
		}

		// 2) Busy ACP worker (doubao) receives Esc (ACP session/cancel), settles idle, and delivers immediately.
		for _, tc := range []struct {
			name     string
			kind     string
			wantMode string
		}{
			{"acp_worker", "doubao", "acp_cancel"},
			{"native_tui_worker", "codex", "soft_esc"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var mu sync.Mutex
				escSent := 0
				promptSent := 0
				status := "working"

				sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
					mu.Lock()
					defer mu.Unlock()
					switch method {
					case "agent.get":
						return map[string]any{
							"agent": map[string]any{
								"pane_id":      "w1:p1",
								"agent":        tc.kind,
								"agent_status": status,
							},
						}, nil, false
					case "pane.send_keys":
						escSent++
						status = "idle"
						return map[string]any{"ok": true}, nil, false
					case "agent.prompt":
						promptSent++
						return map[string]any{"ok": true}, nil, false
					case "pane.read":
						return map[string]any{"read": map[string]any{"text": "❯ \n"}}, nil, false
					default:
						return map[string]any{"ok": true}, nil, false
					}
				})
				sp.workerInterruptPollBudget = 200 * time.Millisecond
				sp.mu.Lock()
				sp.installWorkerGenerationLocked(&Worker{
					Name: "wk-int", Kind: tc.kind, Cwd: t.TempDir(), Thread: mainThread,
					PaneID: "w1:p1", WorkspaceID: "w1", Status: workerStatusWorking, CreatedAt: sp.now(),
				})
				sp.mu.Unlock()

				req := httptest.NewRequest(http.MethodPost, "/api/super/send", strings.NewReader(`{"to":"wk-int","text":"pivot now","interrupt":true}`))
				rec := httptest.NewRecorder()
				sp.s.superSend(rec, req)
				if rec.Code != http.StatusAccepted {
					t.Fatalf("superSend --interrupt: HTTP %d %s", rec.Code, rec.Body.String())
				}
				var resp map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
					t.Fatalf("decode resp: %v", err)
				}
				mu.Lock()
				gotEsc, gotPrompt := escSent, promptSent
				mu.Unlock()
				if gotEsc != 1 || gotPrompt != 1 {
					t.Fatalf("escSent=%d promptSent=%d, want 1 and 1 (resp=%v)", gotEsc, gotPrompt, resp)
				}
				if resp["interrupted"] != true || resp["interrupt_mode"] != tc.wantMode || resp["status"] != "delivered" {
					t.Fatalf("unexpected interrupt response: %+v", resp)
				}
			})
		}
	})
}

// send --interrupt delivers next to the tick: one of them at a time.
func TestWorkerMessageOnItsWayIsNotSentTwice(t *testing.T) {
	t.Parallel()
	var prompts atomic.Int32
	sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
		if method == "agent.prompt" {
			prompts.Add(1)
		}
		return map[string]any{"ok": true}, nil, false
	})
	sp.mu.Lock()
	w := &Worker{Name: "wk-once", Kind: "claude", Cwd: t.TempDir(), Thread: mainThread,
		PaneID: "w1:p1", WorkspaceID: "w1", Status: workerStatusIdle, CreatedAt: sp.now()}
	sp.installWorkerGenerationLocked(w)
	ref := sp.workerRefLocked(w)
	tr := sp.ingestLocked("router", mainThread, routerName, "pivot", "", "wk-once", "")
	sp.workerQueueDelivering = map[queueTarget]int{{tr, "wk-once"}: 1}
	sp.mu.Unlock()
	live := &liveAgent{Name: "wk-once", Pane: "w1:p1", Kind: "claude", Status: "idle", Ready: true}
	sp.deliverToSnapshot(context.Background(), "wk-once", []*Trigger{tr}, live, false, ref)
	if n := prompts.Load(); n != 0 {
		t.Fatalf("prompts = %d for a message on its way already, want 0", n)
	}
	sp.mu.Lock()
	delete(sp.workerQueueDelivering, queueTarget{tr, "wk-once"})
	sp.mu.Unlock()
	sp.deliverToSnapshot(context.Background(), "wk-once", []*Trigger{tr}, live, false, ref)
	if n := prompts.Load(); n != 1 {
		t.Fatalf("prompts = %d once it is free, want 1", n)
	}
}

func TestHarness1223ACPWatchdogActiveToolFloor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t0 := time.Date(2026, 12, 23, 14, 0, 0, 0, time.UTC)

	newACPWd := func(t *testing.T, kind, machine, screen string, txEntries []map[string]any) (*Super, func(time.Time), func() []*Trigger) {
		t.Helper()
		var clockMu sync.Mutex
		curNow := t0
		setNow := func(ts time.Time) { clockMu.Lock(); curNow = ts; clockMu.Unlock() }

		paneID := "w-acp:p1"
		wsID := "w-acp"
		if machine != "" {
			paneID = machine + ":w-acp:p1"
			wsID = machine + ":w-acp"
		}
		sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			if method == "pane.read" {
				return map[string]any{"read": map[string]any{"text": screen}}, nil, false
			}
			return map[string]any{"ok": true}, nil, false
		})
		sp.dir = t.TempDir()
		sp.s.home = sp.dir
		sp.nowFn = func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return curNow }
		sp.st.Settings.StallMinutes = 12
		sp.watchdogLocalWorkFn = func(context.Context, string, string) bool { return false }

		sess := "sess-acp-wd"
		if len(txEntries) > 0 && machine == "" {
			writeACPTestTranscript(t, sp, kind, sess, paneID, txEntries)
		}
		sp.mu.Lock()
		sp.st.Workers["wk-acp"] = &Worker{
			Name: "wk-acp", Kind: kind, Machine: machine, Cwd: sp.dir, Task: "long acp tool",
			Thread: mainThread, PaneID: paneID, WorkspaceID: wsID, Session: sess,
			CreatedBy: routerName, CreatedAt: t0, Status: workerStatusWorking,
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-acp"] = t0
		sp.mu.Unlock()

		getWD := func() []*Trigger {
			sp.mu.Lock()
			defer sp.mu.Unlock()
			var out []*Trigger
			for _, tr := range sp.st.Triggers {
				if tr.From == "watchdog" {
					out = append(out, tr)
				}
			}
			return out
		}
		return sp, setNow, getWD
	}

	t.Run("local ACP worker with running tool in transcript suppresses 12m/30m false alarms and alerts at 60m", func(t *testing.T) {
		t.Parallel()
		runningTx := []map[string]any{
			{"type": "user", "text": "run remote batch job"},
			{"type": "tool", "id": "tc-1", "title": "remote_exec", "kind": "execute", "status": "in_progress"},
		}
		sp, setNow, getWD := newACPWd(t, "doubao", "", "● remote_exec\n", runningTx)
		live := map[string]liveAgent{"wk-acp": {Name: "wk-acp", Pane: "w-acp:p1", Kind: "doubao", Status: "working", Session: "sess-acp-wd"}}

		sp.watchdogAt(ctx, live, false, false, t0)
		for _, mins := range []int{12, 30, 55} {
			ts := t0.Add(time.Duration(mins) * time.Minute)
			setNow(ts)
			sp.watchdogAt(ctx, live, false, false, ts)
			if got := len(getWD()); got != 0 {
				t.Fatalf("false watchdog alert at +%dm for active ACP tool (count=%d)", mins, got)
			}
		}
		ts60 := t0.Add(60 * time.Minute)
		setNow(ts60)
		sp.watchdogAt(ctx, live, false, false, ts60)
		wds := getWD()
		if len(wds) != 1 || !strings.Contains(wds[0].Text, "active ACP tool call") {
			t.Fatalf("expected 60m deadlock alert mentioning active ACP tool call, got %+v", wds)
		}
	})

	t.Run("local ACP worker with completed tools still alerts promptly at 12m when truly hung", func(t *testing.T) {
		t.Parallel()
		doneTx := []map[string]any{
			{"type": "user", "text": "analyze"},
			{"type": "tool", "id": "tc-1", "title": "read_file", "kind": "read", "status": "completed", "output": "ok"},
		}
		sp, setNow, getWD := newACPWd(t, "doubao", "", "● read_file\n  ✓ read_file\n", doneTx)
		live := map[string]liveAgent{"wk-acp": {Name: "wk-acp", Pane: "w-acp:p1", Kind: "doubao", Status: "working", Session: "sess-acp-wd"}}

		sp.watchdogAt(ctx, live, false, false, t0)
		ts12 := t0.Add(12 * time.Minute)
		setNow(ts12)
		sp.watchdogAt(ctx, live, false, false, ts12)
		if got := len(getWD()); got != 1 {
			t.Fatalf("expected 12m stall alert when no ACP tool is running, got %d", got)
		}
	})

	t.Run("remote ACP worker falls back to screen active tool indicator", func(t *testing.T) {
		t.Parallel()
		sp, setNow, getWD := newACPWd(t, "doubao", "node-b", "> run remote build\n● build_project\n", nil)
		live := map[string]liveAgent{"wk-acp": {Name: "wk-acp", Pane: "node-b:w-acp:p1", Kind: "doubao", Status: "working"}}

		sp.watchdogAt(ctx, live, false, false, t0)
		ts30 := t0.Add(30 * time.Minute)
		setNow(ts30)
		sp.watchdogAt(ctx, live, false, false, ts30)
		if got := len(getWD()); got != 0 {
			t.Fatalf("false watchdog alert at +30m for remote active ACP tool, got %d", got)
		}
		ts60 := t0.Add(60 * time.Minute)
		setNow(ts60)
		sp.watchdogAt(ctx, live, false, false, ts60)
		if got := len(getWD()); got != 1 {
			t.Fatalf("expected 60m deadlock alert for remote active ACP tool, got %d", got)
		}
	})
}

func TestHarness1223DeliverSpillAndLiveTranscriptSource(t *testing.T) {
	t.Parallel()

	t.Run("deliverSpillLimit raises timer to 4000 while keeping candidate at 2000", func(t *testing.T) {
		t.Parallel()
		body2500 := strings.Repeat("甲乙丙丁戊", 500) // 2500 runes
		body3500 := strings.Repeat("甲乙丙丁戊", 700) // 3500 runes
		body4500 := strings.Repeat("甲乙丙丁戊", 900) // 4500 runes

		// Candidate webhooks remain capped at 2000 runes.
		candSpill := formatTriggerBody(routerName, &Trigger{ID: "t3", Source: "webhook:github", Action: "candidate", Text: body2500}, "calico")
		if !strings.Contains(candSpill, "[spilled; run `calico show t3`]") {
			t.Fatalf("candidate webhook (2500 runes) must still spill at 2000")
		}

		// Non-candidate timer stays inline up to 4000 runes and spills above 4000.
		timerIn := formatTriggerBody(routerName, &Trigger{ID: "t4", Source: "timer", Action: "respond", Text: body3500}, "calico")
		if strings.Contains(timerIn, "[spilled;") || timerIn != body3500 {
			t.Fatalf("timer (3500 runes) must stay inline, got len=%d", utf8.RuneCountInString(timerIn))
		}
		timerSpill := formatTriggerBody(routerName, &Trigger{ID: "t5", Source: "timer", Action: "respond", Text: body4500}, "calico")
		if !strings.Contains(timerSpill, "[spilled; run `calico show t5`]") {
			t.Fatalf("timer (4500 runes) must spill at 4000")
		}
	})

	t.Run("show --source transcript serves structured tail for live local worker with owner auth and preserves default screen read", func(t *testing.T) {
		t.Parallel()
		if src, ok := normalizeShowScreenSource("transcript"); !ok || src != "transcript" {
			t.Fatalf("normalizeShowScreenSource(transcript) = (%q, %v), want (transcript, true)", src, ok)
		}
		p, err := parseShow([]string{"--source", "transcript", "wk-live"})
		if err != nil || p != "/api/super/show/wk-live?screen=1&source=transcript" {
			t.Fatalf("parseShow(--source transcript wk-live) = (%q, %v)", p, err)
		}

		var herdrReadCalls atomic.Int32
		sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			if method == "pane.read" {
				herdrReadCalls.Add(1)
				return map[string]any{"read": map[string]any{"text": "LIVE_TERMINAL_SCREEN\n"}}, nil, false
			}
			return map[string]any{"ok": true}, nil, false
		})
		sp.dir = t.TempDir()
		sp.s.home = sp.dir

		writeACPTestTranscript(t, sp, "doubao", "sess-live-tx", "w-live:p1", []map[string]any{
			{"type": "user", "text": "inspect metrics"},
			{"type": "tool", "id": "tc1", "title": "Bash", "kind": "command", "input": "go test ./...", "output": "PASS", "status": "completed"},
			{"type": "assistant", "text": "All 12 tests passed cleanly."},
		})
		sp.mu.Lock()
		sp.installWorkerGenerationLocked(&Worker{
			Name: "wk-live", Kind: "doubao", Cwd: sp.dir, Thread: mainThread,
			PaneID: "w-live:p1", WorkspaceID: "w-live", Session: "sess-live-tx",
			Status: workerStatusWorking, CreatedAt: sp.now(),
		})
		sp.installWorkerGenerationLocked(&Worker{
			Name: "wk-remote", Kind: "doubao", Machine: "node-remote", Cwd: "/tmp", Thread: mainThread,
			PaneID: "node-remote:w2:p1", WorkspaceID: "node-remote:w2", Session: "sess-rem",
			Status: workerStatusWorking, CreatedAt: sp.now(),
		})
		sp.mu.Unlock()

		// 1) Active local worker with ?screen=1&source=transcript returns structured transcript without hitting herdr.Read.
		text, usedSrc, _, status, errMsg, readErr := sp.s.readWorkerScreen(context.Background(), "wk-live", "transcript", 40, defaultShowScreenLines)
		if readErr != nil || status != 0 || usedSrc != "transcript" {
			t.Fatalf("readWorkerScreen(transcript) = status=%d usedSrc=%q errMsg=%q readErr=%v", status, usedSrc, errMsg, readErr)
		}
		if !strings.HasPrefix(text, "[transcript] worker wk-live ") || !strings.Contains(text, "All 12 tests passed cleanly.") || !strings.Contains(text, "[tool] Bash") {
			t.Fatalf("unexpected live transcript output:\n%s", text)
		}
		if herdrReadCalls.Load() != 0 {
			t.Fatalf("source=transcript must not invoke herdr.Read, got %d calls", herdrReadCalls.Load())
		}

		// 2) Default (empty source) on active worker keeps calling herdr.Read unchanged.
		defText, defSrc, _, defStatus, _, _ := sp.s.readWorkerScreen(context.Background(), "wk-live", "", -1, defaultShowScreenLines)
		if defStatus != 0 || defSrc != "visible" || !strings.Contains(defText, "LIVE_TERMINAL_SCREEN") || herdrReadCalls.Load() != 1 {
			t.Fatalf("default live screen read regressed: status=%d src=%q text=%q calls=%d", defStatus, defSrc, defText, herdrReadCalls.Load())
		}

		// 3) Remote worker with source=transcript returns 409 cleanly.
		_, _, _, remStatus, remMsg, _ := sp.s.readWorkerScreen(context.Background(), "wk-remote", "transcript", 40, defaultShowScreenLines)
		if remStatus != http.StatusConflict || !strings.Contains(remMsg, "local workers") {
			t.Fatalf("remote transcript expected 409 local workers, got %d %q", remStatus, remMsg)
		}

		// 4) Non-owner HTTP request is rejected by owner auth guard.
		sp.s.token = "owner-secret-token"
		mux := http.NewServeMux()
		sp.s.superRoutes(mux)
		guestReq := httptest.NewRequest(http.MethodGet, "/api/super/show/wk-live?screen=1&source=transcript", nil)
		guestRec := httptest.NewRecorder()
		mux.ServeHTTP(guestRec, guestReq)
		if guestRec.Code != http.StatusUnauthorized && guestRec.Code != http.StatusForbidden {
			t.Fatalf("unauthenticated transcript read must be rejected, got HTTP %d", guestRec.Code)
		}

		// 5) Owner HTTP request succeeds with 200 and structured transcript.
		ownerReq := httptest.NewRequest(http.MethodGet, "/api/super/show/wk-live?screen=1&source=transcript", nil)
		ownerReq.Header.Set("Authorization", "Bearer owner-secret-token")
		ownerRec := httptest.NewRecorder()
		mux.ServeHTTP(ownerRec, ownerReq)
		if ownerRec.Code != http.StatusOK || !strings.Contains(ownerRec.Body.String(), "All 12 tests passed cleanly.") {
			t.Fatalf("owner transcript read failed: HTTP %d %s", ownerRec.Code, ownerRec.Body.String())
		}
	})
}

func TestHarness1223OneShotReportGuardAndGCFallback(t *testing.T) {
	t.Parallel()

	t.Run("isCalicoReportTool excludes --help/-h probes while matching real reports mentioning --help", func(t *testing.T) {
		t.Parallel()
		for _, helpCmd := range []string{
			`calico report --help`,
			`calico report -h`,
			`/usr/local/bin/calico report --done --help`,
			`calico report -h 2>&1 | grep done`,
			`bash -lc "calico report --help"`,
		} {
			m := &Message{Kind: "tool", Name: "Bash", Category: "command", Input: helpCmd}
			if isCalicoReportTool(m) {
				t.Fatalf("isCalicoReportTool(%q) = true, want false (help probe)", helpCmd)
			}
			if screenLineIsCalicoReport("⏺ Bash(" + helpCmd + ")") {
				t.Fatalf("screenLineIsCalicoReport(%q) = true, want false", helpCmd)
			}
		}

		for _, realCmd := range []string{
			`calico report --done "Fixed reply --help and -h flags"`,
			"calico report --done - <<'EOF'\nFixed --help output\nEOF",
			`calico report --help && calico report --done "All green"`,
		} {
			m := &Message{Kind: "tool", Name: "Bash", Category: "command", Input: realCmd}
			if !isCalicoReportTool(m) {
				t.Fatalf("isCalicoReportTool(%q) = false, want true", realCmd)
			}
		}
	})

	t.Run("unmatched heredoc report surrounding reportAt does not trigger txPostReportWorked while later tools do", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
		// Simulates ACP/Claude truncated heredoc command that wrote output for 14s
		// before invoking `calico report --done` at t0 and exited 1s later (within
		// postReportLongToolMs).
		msgs := []*Message{
			{Kind: "user", Text: "run audit and report", StartedAt: t0.Add(-30 * time.Second).UnixMilli()},
			{
				Kind:       "tool",
				Name:       "Bash",
				Category:   "command",
				Input:      "cat > /tmp/out.md <<'EOF' ...", // truncated before `calico report --done`
				StartedAt:  t0.Add(-14 * time.Second).UnixMilli(),
				DurationMs: (15 * time.Second).Milliseconds(), // finishes 1s after reportAt
			},
			{Kind: "assistant", Text: "Reported completion.", StartedAt: t0.Add(2 * time.Second).UnixMilli()},
		}
		if transcriptHasPostReportWork(msgs, t0, t0.Add(-30*time.Second)) {
			t.Fatalf("heredoc command surrounding reportAt must NOT trigger txPostReportWorked")
		}

		// A tool strictly started after reportAt + skew MUST still trigger txPostReportWorked.
		withLaterTool := append(append([]*Message(nil), msgs[:2]...),
			&Message{
				Kind:       "tool",
				Name:       "Edit",
				Category:   "edit",
				Input:      "main.go",
				StartedAt:  t0.Add(3 * time.Second).UnixMilli(),
				DurationMs: 200,
			},
			msgs[2],
		)
		if !transcriptHasPostReportWork(withLaterTool, t0, t0.Add(-30*time.Second)) {
			t.Fatalf("tool strictly started after reportAt + skew must trigger txPostReportWorked")
		}
	})

	t.Run("worker_gc hibernates reported idle oneshot workers after 2m while keeping all safety vetoes", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 12, 23, 16, 0, 0, 0, time.UTC)
		idle2m10s := now.Add(-2*time.Minute - 10*time.Second)
		idle1m30s := now.Add(-1*time.Minute - 30*time.Second)
		idle5m := now.Add(-5 * time.Minute)

		var closedMu sync.Mutex
		closedWS := map[string]int{}
		sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "pane.list":
				return map[string]any{
					"panes": []map[string]any{
						{"pane_id": "ws-os-due:p1", "workspace_id": "ws-os-due", "agent_status": "done"},
						{"pane_id": "ws-os-fresh:p1", "workspace_id": "ws-os-fresh", "agent_status": "done"},
						{"pane_id": "ws-os-blk:p1", "workspace_id": "ws-os-blk", "agent_status": "idle"},
						{"pane_id": "ws-os-q:p1", "workspace_id": "ws-os-q", "agent_status": "done"},
						{"pane_id": "ws-os-nosess:p1", "workspace_id": "ws-os-nosess", "agent_status": "done"},
						{"pane_id": "ws-os-busyscr:p1", "workspace_id": "ws-os-busyscr", "agent_status": "done"},
						{"pane_id": "ws-normal:p1", "workspace_id": "ws-normal", "agent_status": "done"},
						{"pane_id": "ws-os-on:p1", "workspace_id": "ws-os-on", "agent_status": "done"},
					},
				}, nil, false
			case "pane.read":
				if params["pane_id"] == "ws-os-busyscr:p1" {
					return map[string]any{"read": map[string]any{"text": "2 shells running\n❯ \n"}}, nil, false
				}
				return map[string]any{"read": map[string]any{"text": "Done.\n❯ \n"}}, nil, false
			case "pane.process_info":
				return map[string]any{"process_info": PaneProcessInfo{ShellPID: testIdleShellPID()}}, nil, false
			case "workspace.close":
				ws, _ := params["workspace_id"].(string)
				closedMu.Lock()
				closedWS[ws]++
				closedMu.Unlock()
				return map[string]any{"ok": true}, nil, false
			default:
				return map[string]any{"ok": true}, nil, false
			}
		})
		sp.nowFn = func() time.Time { return now }
		sp.st.Settings.WorkerIdleGCMinutes = 120
		sp.st.Settings.WorkerMaxLivePerMachine = -1
		sp.gc.gracePeriod = -1
		sp.gc.activityCooldown = -1

		addW := func(name, ws, pane, sess, lastReport string, oneShot bool, reportAt, idleSince time.Time) {
			tCopy := idleSince
			w := &Worker{
				Name: name, Kind: "codex", Cwd: "/tmp", Thread: mainThread,
				PaneID: pane, WorkspaceID: ws, Session: sess, CreatedBy: routerName,
				CreatedAt: idleSince.Add(-time.Minute), Status: workerStatusDone,
				OneShot: oneShot, LastReport: lastReport, ReportAt: reportAt, IdleSince: &tCopy,
			}
			sp.mu.Lock()
			sp.installWorkerGenerationLocked(w)
			sp.mu.Unlock()
		}

		// Eligible: reported non-blocked oneshot idle >= 2m.
		addW("os-due", "ws-os-due", "ws-os-due:p1", "sess-1", "All tests passed.", true, idle2m10s, idle2m10s)
		// Not yet 2m idle.
		addW("os-fresh", "ws-os-fresh", "ws-os-fresh:p1", "sess-2", "Done.", true, idle1m30s, idle1m30s)
		// BLOCKED report -> exempt from 2m fallback.
		addW("os-blk", "ws-os-blk", "ws-os-blk:p1", "sess-3", "BLOCKED: need credentials", true, idle5m, idle5m)
		// Has queued trigger -> vetoed.
		addW("os-queued", "ws-os-q", "ws-os-q:p1", "sess-4", "Done.", true, idle5m, idle5m)
		sp.Ingest("router", mainThread, routerName, "follow up", "", "os-queued", "")
		// No resumable session -> vetoed.
		addW("os-nosess", "ws-os-nosess", "ws-os-nosess:p1", "", "Done.", true, idle5m, idle5m)
		// Active terminal footer -> vetoed by workerGCQuiet.
		addW("os-busyscr", "ws-os-busyscr", "ws-os-busyscr:p1", "sess-5", "Done.", true, idle5m, idle5m)
		// Non-oneshot worker idle 5m (<120m) -> stays awake.
		addW("normal-wk", "ws-normal", "ws-normal:p1", "sess-6", "Done.", false, idle5m, idle5m)

		// Reported, then prompted again, with no report since -> stays awake.
		addW("os-went-on", "ws-os-on", "ws-os-on:p1", "sess-7", "Done.", true, idle5m.Add(-time.Hour), idle5m)
		sp.mu.Lock()
		sp.initWorkerRetryMapsLocked()
		sp.workerPromptAt["os-went-on"] = idle5m.Add(-time.Minute)
		sp.workerTurnAt["os-due"] = idle2m10s.Add(time.Second) // its own turn, seen after its report
		sp.mu.Unlock()

		live := map[string]liveAgent{
			"os-went-on": {Name: "os-went-on", Pane: "ws-os-on:p1", Status: "done", Session: "sess-7"},
			"os-due":     {Name: "os-due", Pane: "ws-os-due:p1", Status: "done", Session: "sess-1"},
			"os-fresh":   {Name: "os-fresh", Pane: "ws-os-fresh:p1", Status: "done", Session: "sess-2"},
			"os-blk":     {Name: "os-blk", Pane: "ws-os-blk:p1", Status: "idle", Session: "sess-3"},
			"os-queued":  {Name: "os-queued", Pane: "ws-os-q:p1", Status: "done", Session: "sess-4"},
			"os-nosess":  {Name: "os-nosess", Pane: "ws-os-nosess:p1", Status: "done"},
			"os-busyscr": {Name: "os-busyscr", Pane: "ws-os-busyscr:p1", Status: "done", Session: "sess-5"},
			"normal-wk":  {Name: "normal-wk", Pane: "ws-normal:p1", Status: "done", Session: "sess-6"},
		}
		closed := sp.runWorkerGCSweep(context.Background(), live, map[string]bool{"": true}, now)
		if closed != 1 {
			t.Fatalf("runWorkerGCSweep closed = %d, want 1 (only os-due); closedWS=%+v", closed, closedWS)
		}
		if closedWS["ws-os-due"] != 1 {
			t.Fatalf("expected ws-os-due to be hibernated, got %+v", closedWS)
		}
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if !sp.st.Workers["os-due"].Ended || sp.st.Workers["os-due"].Session != "sess-1" {
			t.Fatalf("os-due must be losslessly hibernated preserving session, got %+v", sp.st.Workers["os-due"])
		}
		for _, stayAwake := range []string{"os-fresh", "os-blk", "os-queued", "os-nosess", "os-busyscr", "normal-wk", "os-went-on"} {
			if sp.st.Workers[stayAwake].Ended {
				t.Fatalf("worker %s must stay awake, but was hibernated", stayAwake)
			}
		}
	})
}

func TestHarness1223CLISmallFrictions(t *testing.T) {
	t.Parallel()

	t.Run("reply and consistent subcommands write --help to stdout and return exit 0", func(t *testing.T) {
		t.Parallel()
		// 1) In-process stdout/stderr split check for CLI runners.
		var out, errOut bytes.Buffer
		if err := runShowCLI([]string{"--help"}, nil, &out, &errOut); err != nil {
			t.Fatalf("runShowCLI(--help) err = %v", err)
		}
		if !strings.Contains(out.String(), "transcript") || errOut.Len() != 0 {
			t.Fatalf("show --help must write to stdout only; stdout=%q stderr=%q", out.String(), errOut.String())
		}

		out.Reset()
		errOut.Reset()
		if err := runStopCLI([]string{"--help"}, nil, &out, &errOut); err != nil {
			t.Fatalf("runStopCLI(--help) err = %v", err)
		}
		if !strings.Contains(out.String(), "usage: calico stop") || errOut.Len() != 0 {
			t.Fatalf("stop --help must write to stdout only; stdout=%q stderr=%q", out.String(), errOut.String())
		}

		out.Reset()
		errOut.Reset()
		if err := runTimerCLI([]string{"add", "--help"}, nil, &out, &errOut); err != nil {
			t.Fatalf("runTimerCLI(add --help) err = %v", err)
		}
		if !strings.Contains(out.String(), "--in") || !strings.Contains(out.String(), "--every") || errOut.Len() != 0 {
			t.Fatalf("timer add --help must write to stdout only; stdout=%q stderr=%q", out.String(), errOut.String())
		}

		// 2) Unknown flag still writes to stderr and errors.
		out.Reset()
		errOut.Reset()
		if err := runShowCLI([]string{"--no-such-flag"}, nil, &out, &errOut); err == nil {
			t.Fatalf("unknown flag must fail")
		}
		if out.Len() != 0 || !strings.Contains(errOut.String(), "no-such-flag") {
			t.Fatalf("parse error must write to stderr only; stdout=%q stderr=%q", out.String(), errOut.String())
		}

		// 3) parseReplyWithWarnAndOutput keeps custom writer compatibility and routes default --help to stdout.
		var replyHelp bytes.Buffer
		if _, _, err := parseReplyWithWarnAndOutput([]string{"--help"}, nil, true, &replyHelp); !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("parseReply(--help) err = %v, want flag.ErrHelp", err)
		}
		if !strings.Contains(replyHelp.String(), "--approve-opt") {
			t.Fatalf("reply --help missing --approve-opt:\n%s", replyHelp.String())
		}

		// 4) Subprocess check verifies real os.Stdout vs os.Stderr + exit code 0 for `reply --help` & `send --help`.
		for _, args := range [][]string{
			{"reply", "--help"},
			{"send", "--help"},
			{"timer", "add", "--help"},
			{"queue", "--help"},
		} {
			stdoutStr, stderrStr, code := runMainSubprocess(t, t.TempDir(), args...)
			if code != 0 {
				t.Fatalf("calico %v exited %d (stderr=%q)", args, code, stderrStr)
			}
			if strings.TrimSpace(stdoutStr) == "" || strings.TrimSpace(stderrStr) != "" {
				t.Fatalf("calico %v must write help to stdout only: stdout=%q stderr=%q", args, stdoutStr, stderrStr)
			}
		}
	})

	t.Run("timer add accepts --in and --every flag aliases alongside legacy positional specs", func(t *testing.T) {
		t.Parallel()
		b1, err := parseTimerAdd([]string{"--in", "30m", "check deployment"})
		if err != nil || b1["spec"] != "in 30m" || b1["text"] != "check deployment" {
			t.Fatalf("timer add --in 30m: body=%+v err=%v", b1, err)
		}
		b2, err := parseTimerAdd([]string{"--in", "in 45m", "check", "status"})
		if err != nil || b2["spec"] != "in 45m" || b2["text"] != "check status" {
			t.Fatalf("timer add --in 'in 45m': body=%+v err=%v", b2, err)
		}
		b3, err := parseTimerAdd([]string{"--every", "2h", "--topic", "Health", "poll metrics"})
		if err != nil || b3["spec"] != "every 2h" || b3["topic"] != "Health" || b3["text"] != "poll metrics" {
			t.Fatalf("timer add --every 2h: body=%+v err=%v", b3, err)
		}
		b4, err := parseTimerAdd([]string{"--every", "every 15m", "ping"})
		if err != nil || b4["spec"] != "every 15m" || b4["text"] != "ping" {
			t.Fatalf("timer add --every 'every 15m': body=%+v err=%v", b4, err)
		}
		if _, err := parseTimerAdd([]string{"--in", "10m", "--every", "1h", "conflict"}); err == nil {
			t.Fatalf("expected error when both --in and --every are set")
		}
		if _, err := parseTimerAdd([]string{"--in", "10m"}); err == nil {
			t.Fatalf("expected error when text is missing with --in")
		}
		legacy, err := parseTimerAdd([]string{"daily 09:00", "morning brief"})
		if err != nil || legacy["spec"] != "daily 09:00" || legacy["text"] != "morning brief" {
			t.Fatalf("legacy timer add regressed: body=%+v err=%v", legacy, err)
		}
	})

	t.Run("approval --approve-opt tolerates trailing recommended suffix without weakening fail-closed scope", func(t *testing.T) {
		t.Parallel()
		// Chinese full-width suffix: --opt "确认发送（推荐）" matched by --approve-opt "确认发送".
		scZH, err := normalizeApprovalScope("feishu_reply", "chat-1", "", []string{"确认发送"}, []string{"确认发送（推荐）", "修改文案", "取消"})
		if err != nil {
			t.Fatalf("normalizeApprovalScope ZH suffix failed: %v", err)
		}
		if len(scZH.approveOpts) != 1 || scZH.approveOpts[0] != "确认发送（推荐）" {
			t.Fatalf("canonicalized approveOpts = %v, want [确认发送（推荐）]", scZH.approveOpts)
		}

		// English suffix: --opt "Send (Recommended)" matched by --approve-opt "Send".
		scEN, err := normalizeApprovalScope("feishu_reply", "chat-1", "", []string{"Send"}, []string{"Send (Recommended)", "Edit", "Cancel"})
		if err != nil {
			t.Fatalf("normalizeApprovalScope EN suffix failed: %v", err)
		}
		if len(scEN.approveOpts) != 1 || scEN.approveOpts[0] != "Send (Recommended)" {
			t.Fatalf("canonicalized approveOpts = %v, want [Send (Recommended)]", scEN.approveOpts)
		}

		// Reverse direction: --opt "确认发送" matched by --approve-opt "确认发送 (推荐)".
		scRev, err := normalizeApprovalScope("feishu_reply", "chat-1", "", []string{"确认发送 (推荐)"}, []string{"确认发送", "取消"})
		if err != nil || len(scRev.approveOpts) != 1 || scRev.approveOpts[0] != "确认发送" {
			t.Fatalf("reverse suffix match failed: sc=%+v err=%v", scRev, err)
		}

		// Non-matching option still fails closed.
		if _, err := normalizeApprovalScope("feishu_reply", "chat-1", "", []string{"不存在"}, []string{"确认发送（推荐）", "取消"}); err == nil {
			t.Fatalf("non-matching --approve-opt must still fail")
		}

		// End-to-end token activation vs revocation on pick.
		sp, _, _ := newPendingTestEnv(t)
		now := sp.now()
		e := &Entry{ID: "e501", Role: "calico", Thread: mainThread, Options: []string{"确认发送（推荐）", "修改文案", "取消"}}
		sp.mu.Lock()
		if err := sp.issueApprovalTokenLocked(e, scZH, now); err != nil {
			sp.mu.Unlock()
			t.Fatalf("issueApprovalTokenLocked: %v", err)
		}
		// Picking the recommended option activates the token.
		tok, ok := sp.activateApprovalOnPickLocked(e.ID, "确认发送（推荐）", "t501", now)
		sp.mu.Unlock()
		if !ok || tok == "" {
			t.Fatalf("picking 确认发送（推荐） must activate approval token")
		}

		// Picking a non-approved option still revokes the token.
		e2 := &Entry{ID: "e502", Role: "calico", Thread: mainThread, Options: []string{"确认发送（推荐）", "修改文案", "取消"}}
		sp.mu.Lock()
		_ = sp.issueApprovalTokenLocked(e2, scZH, now)
		if tok2, ok2 := sp.activateApprovalOnPickLocked(e2.ID, "修改文案", "t502", now); ok2 || tok2 != "" {
			sp.mu.Unlock()
			t.Fatalf("picking non-approved option must revoke, got tok=%q ok=%v", tok2, ok2)
		}
		sp.mu.Unlock()
	})

	// Silence unused imports if helpers shift.
	_ = io.Discard
	_ = os.DevNull
	_ = filepath.Clean
}
