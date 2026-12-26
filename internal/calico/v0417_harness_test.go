package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func TestV0417OneShotSettleTimingAndTranscriptIdle(t *testing.T) {
	resetHistoryForTest(t)

	newFastOneShotEnv := func(t *testing.T, grace time.Duration) (*Server, *Super, *gcMockNode) {
		t.Helper()
		local := &gcMockNode{}
		srv, sp := newWorkerGCTestEnv(t, local, nil)
		sp.workerOneShotGrace = grace
		stopDrainTimingsMu.Lock()
		stopDrainTimingsOverride[sp] = stopDrainTimings{
			freshWindow: 90 * time.Second,
			maxWait:     250 * time.Millisecond,
			poll:        10 * time.Millisecond,
			idleSettle:  15 * time.Millisecond,
			escSettle:   10 * time.Millisecond,
		}
		stopDrainTimingsMu.Unlock()
		t.Cleanup(func() {
			sp.cancelAllWorkerOneShotRetires()
			stopDrainTimingsMu.Lock()
			delete(stopDrainTimingsOverride, sp)
			stopDrainTimingsMu.Unlock()
		})
		return srv, sp, local
	}

	waitCond := func(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for: %s", desc)
	}

	t.Run("closing reply taking >6s after report settles then auto-hibernates despite rt.screenWorked", func(t *testing.T) {
		_, sp, local := newFastOneShotEnv(t, 45*time.Millisecond)
		t0 := time.Date(2026, 12, 21, 20, 0, 0, 0, time.UTC)
		curNow := t0
		sp.nowFn = func() time.Time { return curNow }

		sess := "sess-slow-close-1"
		ws := "ws-wk-slow"
		pid := ws + ":p1"
		local.mu.Lock()
		local.panes = append(local.panes, gcMockPane{
			name: "wk-slow", paneID: pid, wsID: ws, kind: "doubao", status: "working", sess: sess, screen: "writing closing summary...",
		})
		local.mu.Unlock()

		// Local structured ACP transcript: brief -> calico report tool -> closing assistant reply (no post-report tools).
		writeACPTestTranscript(t, sp, "doubao", sess, pid, []map[string]any{
			{"type": "user", "text": "audit repo and report"},
			{"type": "tool", "id": "tc-rep", "title": "Bash", "kind": "command", "input": `calico report "audit complete"`, "output": `{"ok":true}`, "status": "done"},
			{"type": "assistant", "text": "已通过 calico report 提交完整审计摘要。"},
		})

		sp.mu.Lock()
		w := &Worker{
			Name: "wk-slow", Kind: "doubao", Cwd: sp.dir, Thread: mainThread,
			PaneID: pid, WorkspaceID: ws, Session: sess, CreatedBy: routerName,
			CreatedAt: t0.Add(-2 * time.Minute), Status: workerStatusWorking,
			OneShot: true,
		}
		sp.installWorkerGenerationLocked(w)
		sp.workerTurnAt[w.Name] = t0.Add(-time.Minute)
		sp.mu.Unlock()

		// Worker calls calico report while still working.
		if err := sp.Report("wk-slow", "audit complete"); err != nil {
			t.Fatalf("Report: %v", err)
		}

		// Simulate >6s closing reply streaming on PTY (17s) triggering rt.screenWorked=true.
		curNow = t0.Add(2 * time.Second)
		sp.mu.Lock()
		sp.observeWorkerPostReportScreenLocked("wk-slow", pid, ReadResult{Text: "Drafting closing summary paragraph", Revision: 1}, curNow)
		curNow = t0.Add(9 * time.Second)
		sp.observeWorkerPostReportScreenLocked("wk-slow", pid, ReadResult{Text: "Formatting final verification table", Revision: 2}, curNow)
		curNow = t0.Add(17 * time.Second)
		sp.observeWorkerPostReportScreenLocked("wk-slow", pid, ReadResult{Text: "Wrapping up final response text", Revision: 3}, curNow)
		rt := sp.workerReportState["wk-slow"]
		sp.mu.Unlock()
		if !rt.screenWorked {
			t.Fatalf("expected rt.screenWorked=true after >6s closing output, got %+v", rt)
		}

		// Must NOT have auto-hibernated prematurely before workerSettled.
		time.Sleep(110 * time.Millisecond)
		sp.mu.Lock()
		prematureEnded := sp.st.Workers["wk-slow"].Ended || sp.st.Workers["wk-slow"].Hibernating
		sp.mu.Unlock()
		if prematureEnded {
			t.Fatal("oneshot worker must not retire before workerSettled confirms turn closed")
		}

		// Closing reply finishes after 17s -> pane transitions to idle -> workerSettled runs.
		local.mu.Lock()
		local.panes[0].status = "idle"
		local.panes[0].screen = "❯ "
		local.mu.Unlock()
		sp.testSettleWorker(context.Background(), w, false, workerStatusIdle, false)

		// Closing report was suppressed (no duplicate finished-a-turn trigger), and grace timer now fires.
		waitCond(t, 3*time.Second, "wk-slow auto-hibernated after settle", func() bool {
			sp.mu.Lock()
			defer sp.mu.Unlock()
			cur := sp.st.Workers["wk-slow"]
			return cur != nil && cur.Ended && !cur.Hibernating
		})

		sp.mu.Lock()
		got := cloneWorker(sp.st.Workers["wk-slow"])
		turnTrigs := 0
		for _, tr := range sp.st.Triggers {
			if strings.Contains(tr.Text, "finished a turn") {
				turnTrigs++
			}
		}
		sp.mu.Unlock()
		if turnTrigs != 0 {
			t.Fatalf("expected suppressSettled to suppress duplicate finished-a-turn, got %d triggers", turnTrigs)
		}
		if got.Status != workerStatusDone || got.Stopped || got.Session != sess || got.WorkspaceID != "" {
			t.Fatalf("unexpected auto-hibernated state: %+v", got)
		}
		if res, err := sp.resumeFrom("wk-slow"); err != nil || res.Session != sess {
			t.Fatalf("resumeFrom(wk-slow) = (%+v, %v), want session %s", res, err, sess)
		}
	})

	t.Run("report while already idle arms immediately and local transcript overrides screenWorked veto", func(t *testing.T) {
		_, sp, local := newFastOneShotEnv(t, 45*time.Millisecond)
		sess := "sess-idle-tx-2"
		ws := "ws-wk-idle-tx"
		pid := ws + ":p1"
		local.mu.Lock()
		local.panes = append(local.panes, gcMockPane{
			name: "wk-idle-tx", paneID: pid, wsID: ws, kind: "doubao", status: "idle", sess: sess, screen: "❯ ",
		})
		local.mu.Unlock()
		writeACPTestTranscript(t, sp, "doubao", sess, pid, []map[string]any{
			{"type": "user", "text": "quick check"},
			{"type": "tool", "id": "tc-1", "title": "Bash", "kind": "command", "input": `calico report "all green"`, "output": `{"ok":true}`, "status": "done"},
			{"type": "assistant", "text": "已回报。"},
		})

		sp.mu.Lock()
		w := &Worker{
			Name: "wk-idle-tx", Kind: "doubao", Cwd: sp.dir, Thread: mainThread,
			PaneID: pid, WorkspaceID: ws, Session: sess, CreatedBy: routerName,
			CreatedAt: time.Now().Add(-time.Minute), Status: workerStatusIdle,
			OneShot: true,
		}
		sp.installWorkerGenerationLocked(w)
		sp.mu.Unlock()

		if err := sp.reportWorkerWithOpts("wk-idle-tx", "", "all green", true); err != nil {
			t.Fatalf("reportWorkerWithOpts: %v", err)
		}
		// Inject screenWorked=true on the active tracker; local structured transcript must prevent veto.
		sp.mu.Lock()
		rt := sp.workerReportState["wk-idle-tx"]
		rt.screenWorked = true
		sp.workerReportState["wk-idle-tx"] = rt
		sp.mu.Unlock()

		waitCond(t, 3*time.Second, "wk-idle-tx auto-hibernated despite screenWorked", func() bool {
			sp.mu.Lock()
			defer sp.mu.Unlock()
			cur := sp.st.Workers["wk-idle-tx"]
			return cur != nil && cur.Ended && !cur.Hibernating
		})
	})

	t.Run("no local transcript keeps screenWorked veto active and real post-report tool work vetoes", func(t *testing.T) {
		_, sp, local := newFastOneShotEnv(t, 40*time.Millisecond)
		// 1) Local pane with NO transcript + screenWorked=true -> must NOT auto-hibernate.
		local.mu.Lock()
		local.panes = append(local.panes,
			gcMockPane{name: "wk-notx", paneID: "ws-notx:p1", wsID: "ws-notx", kind: "claude", status: "idle", sess: "sess-notx", screen: "❯ "},
			gcMockPane{name: "wk-moretool", paneID: "ws-more:p1", wsID: "ws-more", kind: "doubao", status: "idle", sess: "sess-more", screen: "❯ "},
		)
		local.mu.Unlock()
		writeACPTestTranscript(t, sp, "doubao", "sess-more", "ws-more:p1", []map[string]any{
			{"type": "user", "text": "multi step"},
			{"type": "tool", "id": "tc-rep", "title": "Bash", "kind": "command", "input": `calico report "step 1 done"`, "output": `{"ok":true}`, "status": "done"},
			{"type": "tool", "id": "tc-next", "title": "Bash", "kind": "command", "input": `go test ./...`, "output": `PASS`, "status": "done"},
			{"type": "assistant", "text": "step 2 done"},
		})

		sp.mu.Lock()
		sp.installWorkerGenerationLocked(&Worker{
			Name: "wk-notx", Kind: "claude", Cwd: sp.dir, Thread: mainThread,
			PaneID: "ws-notx:p1", WorkspaceID: "ws-notx", Session: "sess-notx",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute),
			Status: workerStatusIdle, OneShot: true,
		})
		sp.installWorkerGenerationLocked(&Worker{
			Name: "wk-moretool", Kind: "doubao", Cwd: sp.dir, Thread: mainThread,
			PaneID: "ws-more:p1", WorkspaceID: "ws-more", Session: "sess-more",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute),
			Status: workerStatusIdle, OneShot: true,
		})
		sp.mu.Unlock()

		if err := sp.reportWorkerWithOpts("wk-notx", "", "mid report", true); err != nil {
			t.Fatalf("reportWorkerWithOpts wk-notx: %v", err)
		}
		if err := sp.reportWorkerWithOpts("wk-moretool", "", "step 1 done", true); err != nil {
			t.Fatalf("reportWorkerWithOpts wk-moretool: %v", err)
		}
		sp.mu.Lock()
		rt1 := sp.workerReportState["wk-notx"]
		rt1.screenWorked = true
		sp.workerReportState["wk-notx"] = rt1
		sp.mu.Unlock()

		time.Sleep(180 * time.Millisecond)
		sp.mu.Lock()
		notxEnded := sp.st.Workers["wk-notx"].Ended || sp.st.Workers["wk-notx"].Hibernating
		moreEnded := sp.st.Workers["wk-moretool"].Ended || sp.st.Workers["wk-moretool"].Hibernating
		sp.mu.Unlock()
		if notxEnded {
			t.Fatal("worker without transcript must still respect rt.screenWorked veto")
		}
		if moreEnded {
			t.Fatal("worker with post-report non-report tool call in transcript must not auto-hibernate")
		}
	})
}

func TestV0417TimerUpdateCLIAndStore(t *testing.T) {
	t.Run("CLI parseTimerUpdate and runTimerCLI", func(t *testing.T) {
		var out, errOut bytes.Buffer

		// Help exits cleanly with flag.ErrHelp and prints usage.
		if _, _, err := parseTimerUpdate([]string{"--help"}, &errOut); !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("parseTimerUpdate(--help) err = %v, want flag.ErrHelp", err)
		}
		if !strings.Contains(errOut.String(), "--check-cmd") {
			t.Fatalf("help output missing --check-cmd: %q", errOut.String())
		}
		out.Reset()
		if err := runTimerCLI([]string{"update", "--help"}, nil, &out, &errOut); err != nil {
			t.Fatalf("runTimerCLI(update --help) = %v, want nil", err)
		}
		if !strings.Contains(timerUsageText, "update <id>") {
			t.Fatalf("timerUsageText missing update subcommand:\n%s", timerUsageText)
		}

		// Single check-cmd update preserves omitted fields.
		id, body, err := parseTimerUpdate([]string{"m12", "--check-cmd", "git status --porcelain"}, &errOut)
		if err != nil || id != "m12" || len(body) != 1 || body["check_cmd"] != "git status --porcelain" {
			t.Fatalf("parseTimerUpdate check-cmd: id=%q body=%+v err=%v", id, body, err)
		}

		// Empty --check-cmd "" and --check-cmd= explicitly send empty string to clear.
		for _, args := range [][]string{
			{"m12", "--check-cmd", ""},
			{"m12", "--check-cmd="},
		} {
			id, body, err := parseTimerUpdate(args, &errOut)
			v, exists := body["check_cmd"]
			if err != nil || id != "m12" || !exists || v != "" {
				t.Fatalf("parseTimerUpdate(%q): id=%q body=%+v err=%v", args, id, body, err)
			}
		}

		// Reordered flags before <id> with multiple fields.
		id, body, err = parseTimerUpdate([]string{
			"--spec", "every 30m", "--text", "check queue", "--topic", "Ops", "--to", "wk-ops", "--check-cmd", "echo 1", "m7",
		}, &errOut)
		if err != nil || id != "m7" || body["spec"] != "every 30m" || body["text"] != "check queue" ||
			body["topic"] != "Ops" || body["target"] != "wk-ops" || body["check_cmd"] != "echo 1" {
			t.Fatalf("parseTimerUpdate multi-flag: id=%q body=%+v err=%v", id, body, err)
		}

		// Missing flags rejected.
		if _, _, err := parseTimerUpdate([]string{"m12"}, &errOut); err == nil {
			t.Fatal("expected error when no update flags are provided")
		}

		// runTimerCLI dispatches PATCH /api/super/timers/{id}.
		var gotMethod, gotPath string
		var gotBody map[string]any
		err = runTimerCLI([]string{"update", "m12", "--check-cmd", "true"}, func(method, path string, payload any) ([]byte, error) {
			gotMethod, gotPath = method, path
			if m, ok := payload.(map[string]any); ok {
				gotBody = m
			}
			return []byte(`{"id":"m12","check_cmd":"true"}`), nil
		}, &out, &errOut)
		if err != nil {
			t.Fatalf("runTimerCLI update: %v", err)
		}
		if gotMethod != http.MethodPatch || gotPath != "/api/super/timers/m12" || gotBody["check_cmd"] != "true" {
			t.Fatalf("unexpected CLI dispatch: %s %s body=%+v", gotMethod, gotPath, gotBody)
		}
	})

	t.Run("API PATCH /api/super/timers/{id}, auth boundary, and SQLite persistence", func(t *testing.T) {
		dir := t.TempDir()
		db, err := openDB(filepath.Join(dir, "herd.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		st, err := loadState(db, dir)
		if err != nil {
			t.Fatal(err)
		}
		auths := newAuth(db, "master-tok-update")
		codeM, _ := auths.newCode("machine")
		_, machineTok, err := auths.redeem(codeM, "machine", "remote-node", "linux")
		if err != nil {
			t.Fatal(err)
		}
		codeB, _ := auths.newCode("browser")
		_, browserTok, err := auths.redeem(codeB, "browser", "web-ui", "macOS")
		if err != nil {
			t.Fatal(err)
		}

		srv := &Server{token: "master-tok-update", auths: auths, home: dir, web: fstest.MapFS{}}
		sp := &Super{s: srv, db: db, dir: dir, bin: "calico", st: st, subs: map[chan struct{}]bool{}}
		srv.sup = sp
		mux := http.NewServeMux()
		srv.superRoutes(mux)

		// Seed existing timer m1 with history and FireCount.
		origRunAt := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		sp.mu.Lock()
		sp.st.Timers = []*Timer{{
			ID:        "m1",
			Spec:      "every 1h",
			Thread:    mainThread,
			Topic:     "Daily Check",
			Text:      "original prompt",
			NextRun:   origRunAt.Add(time.Hour),
			Enabled:   true,
			Owner:     "router",
			FireCount: 7,
			Runs:      []TimerRun{{FiredAt: origRunAt, Status: timerRunStatusSilent, Summary: "ok"}},
		}}
		sp.changedLocked()
		sp.mu.Unlock()
		sp.flush()

		patch := func(tok, id string, payload map[string]any) *httptest.ResponseRecorder {
			raw, _ := json.Marshal(payload)
			req := httptest.NewRequest(http.MethodPatch, "/api/super/timers/"+id, bytes.NewReader(raw))
			req.RemoteAddr = "127.0.0.1:4242"
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			return rec
		}

		// Security boundary: paired machine/browser cannot touch check_cmd.
		if rec := patch(machineTok, "m1", map[string]any{"check_cmd": "echo hi"}); rec.Code != http.StatusForbidden {
			t.Fatalf("machine updating check_cmd = %d %s, want 403", rec.Code, rec.Body.String())
		}
		if rec := patch(browserTok, "m1", map[string]any{"check_cmd": ""}); rec.Code != http.StatusForbidden {
			t.Fatalf("browser clearing check_cmd = %d %s, want 403", rec.Code, rec.Body.String())
		}
		// Paired machine CAN update plain text/spec without check_cmd.
		if rec := patch(machineTok, "m1", map[string]any{"text": "refined prompt"}); rec.Code != http.StatusOK {
			t.Fatalf("machine updating text = %d %s, want 200", rec.Code, rec.Body.String())
		}

		// Validation errors.
		if rec := patch("master-tok-update", builtinTimerID(routineMorningBrief), map[string]any{"text": "x"}); rec.Code != http.StatusBadRequest {
			t.Fatalf("builtin timer update = %d, want 400", rec.Code)
		}
		if rec := patch("master-tok-update", "m999", map[string]any{"text": "x"}); rec.Code != http.StatusNotFound {
			t.Fatalf("missing timer update = %d, want 404", rec.Code)
		}
		if rec := patch("master-tok-update", "m1", map[string]any{}); rec.Code != http.StatusBadRequest {
			t.Fatalf("empty update = %d, want 400", rec.Code)
		}
		if rec := patch("master-tok-update", "m1", map[string]any{"spec": "not-a-spec"}); rec.Code != http.StatusBadRequest {
			t.Fatalf("bad spec update = %d, want 400", rec.Code)
		}

		// Local master updates check_cmd + spec in place without changing ID or history.
		recSet := patch("master-tok-update", "m1", map[string]any{
			"check_cmd": "test -f /tmp/flag && echo changed",
			"spec":      "every 30m",
		})
		if recSet.Code != http.StatusOK {
			t.Fatalf("master update check_cmd = %d %s, want 200", recSet.Code, recSet.Body.String())
		}
		var updated Timer
		if err := json.Unmarshal(recSet.Body.Bytes(), &updated); err != nil {
			t.Fatal(err)
		}
		if updated.ID != "m1" || updated.CheckCmd != "test -f /tmp/flag && echo changed" ||
			updated.Spec != "every 30m" || updated.Text != "refined prompt" ||
			updated.FireCount != 7 || len(updated.Runs) != 1 {
			t.Fatalf("unexpected updated timer: %+v", updated)
		}

		// A timer that runs a command is the local CLI's: nobody else reschedules or redirects it.
		for _, body := range []map[string]any{{"spec": "in 1m"}, {"target": "wk"}, {"text": "x"}} {
			if rec := patch(machineTok, "m1", body); rec.Code != http.StatusForbidden {
				t.Fatalf("machine changing a check_cmd timer with %v = %d, want 403", body, rec.Code)
			}
		}
		sp.mu.Lock()
		sp.timerCheckInFlight = map[string]bool{"m1": true}
		sp.mu.Unlock()
		if rec := patch("master-tok-update", "m1", map[string]any{"spec": "in 1m"}); rec.Code != http.StatusConflict {
			t.Fatalf("update while the check runs = %d, want 409", rec.Code)
		}
		sp.mu.Lock()
		sp.timerCheckInFlight = nil
		sp.st.Timers = append(sp.st.Timers, &Timer{ID: "m2", Spec: "in 5m", Text: "again", Thread: mainThread, FireCount: 1})
		sp.mu.Unlock()
		if rec := patch(machineTok, "m2", map[string]any{"text": "once more"}); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"enabled":true`) {
			t.Fatalf("new text for an ended timer = %d %s, want it still off", rec.Code, rec.Body.String())
		}
		if rec := patch(machineTok, "m2", map[string]any{"spec": "in 10m"}); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":true`) {
			t.Fatalf("new spec for an ended timer = %d %s, want it on again", rec.Code, rec.Body.String())
		}
		sp.mu.Lock()
		sp.st.Timers = sp.st.Timers[:1]
		sp.deletedTimers = append(sp.deletedTimers, "m2")
		sp.mu.Unlock()

		// Flush to SQLite and reload to verify persistence.
		sp.flush()
		reloaded, err := loadState(db, dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(reloaded.Timers) != 1 || reloaded.Timers[0].ID != "m1" ||
			reloaded.Timers[0].CheckCmd != "test -f /tmp/flag && echo changed" ||
			reloaded.Timers[0].Spec != "every 30m" || reloaded.Timers[0].FireCount != 7 {
			t.Fatalf("reloaded timer mismatch: %+v", reloaded.Timers)
		}

		// Empty string clears check_cmd and persists cleanly.
		recClear := patch("master-tok-update", "m1", map[string]any{"check_cmd": ""})
		if recClear.Code != http.StatusOK {
			t.Fatalf("master clear check_cmd = %d %s, want 200", recClear.Code, recClear.Body.String())
		}
		sp.flush()
		reloaded2, err := loadState(db, dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(reloaded2.Timers) != 1 || reloaded2.Timers[0].ID != "m1" ||
			reloaded2.Timers[0].CheckCmd != "" || reloaded2.Timers[0].Text != "refined prompt" {
			t.Fatalf("reloaded cleared timer mismatch: %+v", reloaded2.Timers)
		}
	})
}

func TestV0417RouterChinesePrefixAndTranscriptFirst(t *testing.T) {
	t.Run("Chinese prefix and error=null/error=0 never false-positive while 402/429/5xx still catch", func(t *testing.T) {
		for line, want := range map[string]bool{
			// Chinese prefixes and key=value zero/null fields -> false
			"已完成检查，状态正常（error=null，无需打扰）": false,
			"巡检通过，error=0，pending=0":      false,
			"error=null":                  false,
			"error=0":                     false,
			"  error=false, status=ok":    false,
			"巡检结果：API Error: 0 次":         false,
			"今天汇总说明包含 ⚠ Warning 示例":       false,
			"全部任务正常，error=null 且无新增阻塞":    false,

			// Real 402 / 429 / 5xx / CLI error banners -> true
			"API Error: 402 Payment Required":         true,
			"402 Payment Required":                    true,
			"unexpected status 402 Payment Required":  true,
			"Error 402: payment required":             true,
			"API Error: 429 RESOURCE_EXHAUSTED":       true,
			"429 Too Many Requests":                   true,
			"⎿  API Error: 500 Internal Server Error": true,
			"unexpected status 502 Bad Gateway":       true,
			"Error: 503 Service Unavailable":          true,
			"⎿  API Error: 529 overloaded":            true,
			"⚠ Error: upstream connection reset":      true,
			"Error: request failed":                   true,
			"● Error: invalid api key":                true,
		} {
			if got := isAgentErrLine(line); got != want {
				t.Errorf("isAgentErrLine(%q) = %v, want %v", line, got, want)
			}
		}

		// Multi-line screen with Chinese silent summary mentioning error=null must stay clean.
		zhScreen := strings.Join([]string{
			"[calico] 1 new event",
			"#t88 · chat:main · timer · from m5 · 21:00",
			"  检查服务状态",
			"已完成检查，状态正常（error=null，error=0，无需打扰）",
			"❯ ",
		}, "\n")
		if got := routerScreenError(zhScreen); got != "" {
			t.Fatalf("routerScreenError falsely matched Chinese error=null reply: %q", got)
		}

		// Real 402 / 429 / 5xx screens must still be caught.
		for _, errLine := range []string{
			"API Error: 402 Payment Required",
			"API Error: 429 RESOURCE_EXHAUSTED",
			"⎿  API Error: 503 Service Unavailable",
		} {
			scr := "[calico] 1 new event\n#t89 · chat:main · chat · from you\n  hi\n" + errLine + "\n❯ \n"
			if got := routerScreenError(scr); !strings.Contains(got, strings.TrimSpace(errLine)) {
				t.Fatalf("routerScreenError missed %q: got %q", errLine, got)
			}
		}
	})

	newRouterSettleEnv := func(t *testing.T, screen string) (*Super, string) {
		t.Helper()
		const pane = "r1:p1"
		_, sp, _ := newWorkerErrTestEnv(t, []workerErrMockPane{{
			name: routerName, paneID: pane, wsID: "r1", kind: "cursor", status: "idle",
			cwd: "/tmp", screen: screen,
		}})
		t.Cleanup(func() {
			sp.mu.Lock()
			sp.cancelRouterRetryLocked()
			sp.mu.Unlock()
		})
		sp.mu.Lock()
		sp.st.Settings.RouterKind = "cursor"
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.routerTurnPane = pane
		sp.mu.Unlock()
		return sp, pane
	}

	t.Run("routerSettled trusts clean local JSONL transcript over noisy PTY screen", func(t *testing.T) {
		sp, pane := newRouterSettleEnv(t, "API Error: 500 Internal Server Error\n❯ \n")
		sess := "cur-router-clean-1"
		writeACPTestTranscript(t, sp, "cursor", sess, pane, []map[string]any{
			{"type": "user", "text": "[calico] 1 new event\n\n#t201 · chat:main · timer · from m1\n  check health"},
			{"type": "assistant", "text": "已完成巡检，状态正常（error=null），保持静默。"},
		})
		sp.mu.Lock()
		sp.st.Triggers = []*Trigger{{ID: "t201", Source: "timer", Thread: mainThread, Status: "delivered"}}
		sp.routerTurnTriggers = []string{"t201"}
		sp.routerTurnSession = sess
		sp.routerTurnPreUserCnt = 0
		sp.mu.Unlock()

		sp.routerSettled(context.Background(), pane)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if sp.routerRetries != 0 || sp.routerErr != nil || sp.routerRetrying {
			t.Fatalf("clean local transcript should suppress PTY error false positive: retries=%d retrying=%v err=%+v",
				sp.routerRetries, sp.routerRetrying, sp.routerErr)
		}
		if sp.routerHandledTriggers["t201"].IsZero() {
			t.Fatalf("expected trigger t201 marked handled in routerHandledTriggers, got %+v", sp.routerHandledTriggers)
		}
	})

	t.Run("routerSettled needs no pane once the transcript shows a clean end", func(t *testing.T) {
		sp, _ := newRouterSettleEnv(t, "")
		const gone = "r9:p9"
		writeACPTestTranscript(t, sp, "cursor", "cur-router-gone", gone, []map[string]any{
			{"type": "user", "text": "[calico] 1 new event\n\n#t202 · chat:main · timer · from m1\n  check health"},
			{"type": "assistant", "text": "all fine"},
		})
		sp.mu.Lock()
		sp.st.Triggers = []*Trigger{{ID: "t202", Source: "timer", Thread: mainThread, Status: "delivered"}}
		sp.routerTurnTriggers, sp.routerTurnSession, sp.routerTurnPane = []string{"t202"}, "cur-router-gone", gone
		sp.mu.Unlock()
		sp.routerSettled(context.Background(), gone)
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if sp.routerHandledTriggers["t202"].IsZero() {
			t.Fatal("a clean turn must settle although its pane is gone")
		}
	})

	t.Run("routerSettled falls back to PTY when transcript is missing, stale, or ends in error/tool", func(t *testing.T) {
		cases := []struct {
			name       string
			screen     string
			msgs       []map[string]any
			preUserCnt int
			earlier    string // a trigger of the same turn, delivered before trigID
			trigID     string
			wantErrSub string
		}{
			{
				name:       "missing transcript catches 429 from PTY",
				screen:     "[calico] 1 new event\n#t301 · chat:main · chat · from you\n  ping\nAPI Error: 429 RESOURCE_EXHAUSTED\n❯ \n",
				msgs:       nil,
				trigID:     "t301",
				wantErrSub: "429",
			},
			{
				name:   "stale pre-turn transcript falls back to PTY 503",
				screen: "[calico] 1 new event\n#t302 · chat:main · chat · from you\n  ping\nAPI Error: 503 Service Unavailable\n❯ \n",
				msgs: []map[string]any{
					{"type": "user", "text": "[calico] 1 new event\n\n#t100 · chat:main · chat · from you\n  old turn"},
					{"type": "assistant", "text": "old reply"},
				},
				preUserCnt: 1,
				trigID:     "t302",
				wantErrSub: "503",
			},
			{
				name:   "previous turn that ended just before this prompt falls back to PTY 503",
				screen: "[calico] 1 new event\n#t306 · chat:main · chat · from you\n  ping\nAPI Error: 503 Service Unavailable\n❯ \n",
				msgs: []map[string]any{
					{"type": "user", "text": "[calico] 1 new event\n\n#t100 · chat:main · chat · from you\n  old turn", "ts": time.Now().Add(-11 * time.Second).UnixMilli()},
					{"type": "assistant", "text": "old reply"},
				},
				trigID:     "t306",
				wantErrSub: "503",
			},
			{
				name:   "message added mid-turn that never reached the transcript falls back to PTY 503",
				screen: "[calico] 1 mid-turn event\n#t307 · chat:main · chat · from you\n  and this\nAPI Error: 503 Service Unavailable\n❯ \n",
				msgs: []map[string]any{
					{"type": "user", "text": "[calico] 1 new event\n\n#t100 · chat:main · chat · from you\n  first"},
					{"type": "assistant", "text": "first answered"},
				},
				earlier:    "t100",
				trigID:     "t307",
				wantErrSub: "503",
			},
			{
				name:   "transcript ending in structured error falls back to PTY 402",
				screen: "[calico] 1 new event\n#t303 · chat:main · chat · from you\n  ping\nAPI Error: 402 Payment Required\n❯ \n",
				msgs: []map[string]any{
					{"type": "user", "text": "[calico] 1 new event\n\n#t303 · chat:main · chat · from you\n  ping"},
					{"type": "turn_ended", "status": "error", "error": "API Error: 402 Payment Required"},
				},
				preUserCnt: 0,
				trigID:     "t303",
				wantErrSub: "402",
			},
			{
				name:   "transcript ending in plain API error text falls back to PTY 429",
				screen: "[calico] 1 new event\n#t304 · chat:main · chat · from you\n  ping\nAPI Error: 429 RESOURCE_EXHAUSTED\n❯ \n",
				msgs: []map[string]any{
					{"type": "user", "text": "[calico] 1 new event\n\n#t304 · chat:main · chat · from you\n  ping"},
					{"type": "assistant", "text": "API Error: 429 RESOURCE_EXHAUSTED"},
				},
				preUserCnt: 0,
				trigID:     "t304",
				wantErrSub: "429",
			},
			{
				name:   "transcript ending in tool without assistant reply falls back to PTY 502",
				screen: "[calico] 1 new event\n#t305 · chat:main · chat · from you\n  ping\nAPI Error: 502 Bad Gateway\n❯ \n",
				msgs: []map[string]any{
					{"type": "user", "text": "[calico] 1 new event\n\n#t305 · chat:main · chat · from you\n  ping"},
					{"type": "tool", "id": "tc-1", "title": "Bash", "kind": "command", "input": "calico list", "output": "ok", "status": "done"},
				},
				preUserCnt: 0,
				trigID:     "t305",
				wantErrSub: "502",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				sp, pane := newRouterSettleEnv(t, tc.screen)
				sess := "cur-router-fb-" + tc.trigID
				if tc.msgs != nil {
					writeACPTestTranscript(t, sp, "cursor", sess, pane, tc.msgs)
				}
				sp.mu.Lock()
				sp.st.Triggers = []*Trigger{{ID: tc.trigID, Source: "chat", Thread: mainThread, Status: "delivered"}}
				sp.routerTurnTriggers = []string{tc.trigID}
				if tc.earlier != "" {
					sp.routerTurnTriggers = []string{tc.earlier, tc.trigID}
				}
				sp.routerTurnSession = sess
				sp.routerTurnPreUserCnt = tc.preUserCnt
				sp.mu.Unlock()

				sp.routerSettled(context.Background(), pane)

				sp.mu.Lock()
				retrying := sp.routerRetrying
				retries := sp.routerRetries
				rErr := sp.routerErr
				sp.mu.Unlock()
				if !retrying && retries == 0 && rErr == nil {
					t.Fatalf("expected PTY fallback to detect %s error, but router settled silently", tc.wantErrSub)
				}
			})
		}
	})
}

func TestV0417TickRouterSettlementAndHardCompactRedLine(t *testing.T) {
	t.Parallel()

	newTickRouterEnv := func(t *testing.T, used, window, autoCompact int, screen string) (*Super, *workerErrMockHerdr, string, time.Time) {
		t.Helper()
		_, sp, mock, _ := newQuotaFallbackTestEnv(t, screen)
		now := time.Now()
		sp.nowFn = func() time.Time { return now }
		sp.routerDebounceDisabled = true
		sp.st.Settings.RouterKind = "cursor"
		sp.st.Settings.RotatePct = 75
		sp.routerLaunchAt = now.Add(-15 * time.Minute)
		sp.routerLaunching = false

		sid := "cur-tick-1222"
		curDir := filepath.Join(sp.dir, "transcripts", "cursor")
		if err := os.MkdirAll(curDir, 0o700); err != nil {
			t.Fatal(err)
		}
		logPath := filepath.Join(curDir, sid+".jsonl")
		lines := []string{
			`{"type":"user","text":"previous turn"}`,
			`{"type":"assistant","text":"previous turn done"}`,
			fmt.Sprintf(`{"type":"usage","used":%d,"window":%d}`, used, window),
		}
		if err := os.WriteFile(logPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := writeACPPaneMeta(curDir, acpPaneMeta{
			PaneID: "w1:p1", SessionID: sid, Path: logPath, Cwd: sp.routerDir(),
		}); err != nil {
			t.Fatal(err)
		}
		if autoCompact > 0 {
			sp.st.Settings.EngineOverrides = map[string]EngineLaunchOverride{
				"cursor": {
					ContextWindow:     window,
					AutoCompactWindow: autoCompact,
				},
			}
		}
		mock.mu.Lock()
		mock.panes[0].kind = "cursor"
		mock.panes[0].status = "idle"
		mock.panes[0].session = sid
		mock.mu.Unlock()
		return sp, mock, sid, now
	}

	t.Run("0-tick concurrent traffic settles routerAskedAt and refreshes routerUsage before dispatch", func(t *testing.T) {
		t.Parallel()
		// 280K >= 272K default soft ceiling, no AutoCompactWindow set.
		sp, mock, _, now := newTickRouterEnv(t, 280000, 1000000, 0, "❯ \n")

		// Simulate just-finished turn: routerAskedAt is still non-zero (>4s old),
		// and cached sp.routerUsage is stale (0) while disk transcript holds 280K.
		sp.mu.Lock()
		sp.routerAskedAt = now.Add(-10 * time.Second)
		sp.routerUsage = ctxUsage{}
		bg := sp.ingestLocked("worker", mainThread, "wk-bg", "report from wk-bg:\nall green", "", routerName, "wk-bg")
		sp.mu.Unlock()

		sp.tickRouter(context.Background())

		sp.mu.Lock()
		ho := sp.handover
		bgStatus := bg.Status
		usageUsed := sp.routerUsage.Used
		askedZero := sp.routerAskedAt.IsZero()
		sp.mu.Unlock()

		if !askedZero {
			t.Fatal("expected routerSettled to clear routerAskedAt before dispatchRouterTick")
		}
		if usageUsed != 280000 {
			t.Fatalf("expected refreshed routerUsage.Used=280000, got %d", usageUsed)
		}
		if ho == nil {
			t.Fatal("expected handover to start immediately instead of being starved by 0-tick background traffic")
		}
		if bgStatus != "queued" {
			t.Fatalf("background trigger must remain queued during handover, got status=%q", bgStatus)
		}
		mock.mu.Lock()
		prompts := append([]struct{ target, text string }(nil), mock.prompts...)
		mock.mu.Unlock()
		if len(prompts) != 1 || !strings.Contains(prompts[0].text, "[calico] Handover.") {
			t.Fatalf("expected single handover prompt, got %+v", prompts)
		}
	})

	t.Run("hard auto-compact red line preempts queued human messages while soft-cap band keeps human priority", func(t *testing.T) {
		t.Parallel()
		// AutoCompactWindow=400K -> safeAutoCompactTokens(400000) = 328000.
		// Soft cap = 272000.
		if got := safeAutoCompactTokens(400000); got != 328000 {
			t.Fatalf("safeAutoCompactTokens(400000) = %d, want 328000", got)
		}

		// Case A: 280K (above 272K soft cap, below 328K hard red line) -> human message still goes first.
		spSoft, mockSoft, _, nowSoft := newTickRouterEnv(t, 280000, 1000000, 400000, "❯ \n")
		spSoft.mu.Lock()
		spSoft.routerAskedAt = nowSoft.Add(-10 * time.Second)
		humanSoft := spSoft.ingestLocked("chat", mainThread, "you", "quick question", "", routerName, "")
		spSoft.mu.Unlock()

		spSoft.tickRouter(context.Background())

		spSoft.mu.Lock()
		hoSoft := spSoft.handover
		hSoftStatus := humanSoft.Status
		spSoft.mu.Unlock()
		if hoSoft != nil {
			t.Fatalf("soft-cap band must keep human message priority over handover, got handover=%+v", hoSoft)
		}
		if hSoftStatus != "delivered" {
			t.Fatalf("human message in soft-cap band status = %q, want delivered", hSoftStatus)
		}
		mockSoft.mu.Lock()
		softPrompts := len(mockSoft.prompts)
		mockSoft.mu.Unlock()
		if softPrompts != 1 {
			t.Fatalf("expected 1 delivered human prompt, got %d", softPrompts)
		}

		// Case B: 330K (>= 328K hard auto-compact red line) -> handover unconditionally preempts queued human message.
		spHard, mockHard, _, nowHard := newTickRouterEnv(t, 330000, 1000000, 400000, "❯ \n")
		spHard.mu.Lock()
		spHard.routerAskedAt = nowHard.Add(-10 * time.Second)
		humanHard := spHard.ingestLocked("chat", mainThread, "you", "urgent ask", "", routerName, "")
		spHard.mu.Unlock()

		spHard.tickRouter(context.Background())

		spHard.mu.Lock()
		hoHard := spHard.handover
		hHardStatus := humanHard.Status
		spHard.mu.Unlock()
		if hoHard == nil {
			t.Fatal("hard auto-compact red line must trigger handover even with queued human message")
		}
		if hHardStatus != "queued" {
			t.Fatalf("human message must stay queued in SQLite during hard-red-line handover, got status=%q", hHardStatus)
		}
		mockHard.mu.Lock()
		hardPrompts := append([]struct{ target, text string }(nil), mockHard.prompts...)
		mockHard.mu.Unlock()
		if len(hardPrompts) != 1 || !strings.Contains(hardPrompts[0].text, "[calico] Handover.") {
			t.Fatalf("expected only handover prompt above hard red line, got %+v", hardPrompts)
		}
	})

	t.Run("past the red line a turn that just ended settles before the next message", func(t *testing.T) {
		t.Parallel()
		sp, mock, _, now := newTickRouterEnv(t, 330000, 1000000, 400000, "❯ \n")
		sp.mu.Lock()
		sp.routerAskedAt = now.Add(-2 * time.Second)
		human := sp.ingestLocked("chat", mainThread, "you", "next one", "", routerName, "")
		sp.mu.Unlock()
		sp.tickRouter(context.Background())
		sp.mu.Lock()
		status := human.Status
		sp.mu.Unlock()
		mock.mu.Lock()
		prompts := len(mock.prompts)
		mock.mu.Unlock()
		if status != "queued" || prompts != 0 {
			t.Fatalf("message status = %q with %d prompts, want it held for the handover", status, prompts)
		}
		// Unless the handover could not start: then the message goes out.
		sp.mu.Lock()
		sp.routerAskedAt = time.Time{}
		sp.pendingHandoverRetryAfter = now.Add(30 * time.Second)
		sp.mu.Unlock()
		if sp.shouldDeferDeliveryForHandover(true, now) || !sp.shouldDeferDeliveryForHandover(true, now.Add(31*time.Second)) {
			t.Fatal("a failed handover must release the message, for the backoff only")
		}
		live := map[string]liveAgent{routerName: {Name: routerName, Pane: "w1:p1", Kind: "cursor", Status: "idle", Session: "cur-tick-1222"}}
		sp.checkHandoverAt(context.Background(), live, true, now)
		sp.mu.Lock()
		early := sp.handover
		sp.mu.Unlock()
		sp.checkHandoverAt(context.Background(), live, true, now.Add(31*time.Second))
		sp.mu.Lock()
		late := sp.handover
		sp.mu.Unlock()
		if early != nil || late == nil {
			t.Fatalf("handover during the backoff = %v, after it = %v", early, late)
		}
	})

	t.Run("zero-regression: 4s debounce, routerPendingAck lock, and routerRetrying hold background triggers", func(t *testing.T) {
		t.Parallel()
		errScreen := "reply with calico reply if needed.\nAPI Error: 503 Service Unavailable\n❯ \n"
		sp, mock, _, now := newTickRouterEnv(t, 50000, 1000000, 0, errScreen)
		t.Cleanup(sp.cancelRouterRetry)
		sp.routerQuickRetryWaits = []time.Duration{time.Hour}
		// Remove clean assistant transcript so routerSettled inspects PTY error screen.
		logPath := filepath.Join(sp.dir, "transcripts", "cursor", "cur-tick-1222.jsonl")
		_ = os.WriteFile(logPath, []byte(`{"type":"user","text":"prev"}`+"\n"), 0o600)

		// 1) Within 4s debounce: routerSettled must NOT clear routerAskedAt.
		sp.mu.Lock()
		recentAsked := now.Add(-1 * time.Second)
		sp.routerAskedAt = recentAsked
		sp.mu.Unlock()
		sp.routerSettled(context.Background(), "w1:p1")
		sp.mu.Lock()
		stillAsked := sp.routerAskedAt
		sp.mu.Unlock()
		if !stillAsked.Equal(recentAsked) {
			t.Fatalf("4s debounce violated: routerAskedAt changed from %v to %v", recentAsked, stillAsked)
		}

		// 2) Non-empty routerPendingAck: routerSettled must NOT clear routerAskedAt.
		sp.mu.Lock()
		oldAsked := now.Add(-10 * time.Second)
		sp.routerAskedAt = oldAsked
		sp.routerPendingAck = []pendingRouterDelivery{{Seq: 1, DeliveredAt: oldAsked, PaneID: "w1:p1"}}
		sp.mu.Unlock()
		sp.routerSettled(context.Background(), "w1:p1")
		sp.mu.Lock()
		stillLocked := sp.routerAskedAt
		sp.routerPendingAck = nil
		sp.mu.Unlock()
		if !stillLocked.Equal(oldAsked) {
			t.Fatalf("routerPendingAck lock violated: routerAskedAt = %v, want %v", stillLocked, oldAsked)
		}

		// 3) Past 4s debounce with transient 503 error: tickRouter runs routerSettled
		//    which sets routerRetrying=true, and dispatchRouterTick must NOT preemptively
		//    dispatch the queued background trigger (even if routerStale were true).
		sp.mu.Lock()
		bg := sp.ingestLocked("timer", mainThread, "tm-1", "periodic check", "", routerName, "")
		sp.mu.Unlock()

		sp.tickRouter(context.Background())

		sp.mu.Lock()
		retrying := sp.routerRetrying
		bgStatus := bg.Status
		sp.mu.Unlock()
		if !retrying {
			t.Fatal("expected routerSettled to arm silent retry (routerRetrying=true)")
		}
		if bgStatus != "queued" {
			t.Fatalf("dispatchRouterTick must hold background trigger when routerRetrying=true, got %q", bgStatus)
		}
		// Even with stale=true directly into dispatchRouterTick, retrying=true still holds background triggers.
		live := map[string]liveAgent{routerName: {Name: routerName, Pane: "w1:p1", Kind: "cursor", Status: "working"}}
		sp.dispatchRouterTick(context.Background(), context.Background(), live, []*Trigger{bg}, true, now)
		mock.mu.Lock()
		pCount := len(mock.prompts)
		mock.mu.Unlock()
		if pCount != 0 {
			t.Fatalf("expected 0 prompts dispatched while routerRetrying=true, got %d", pCount)
		}
	})
}

func TestV0417SendResumesEndedWorker(t *testing.T) {
	t.Parallel()
	local := &gcMockNode{}
	srv, sp := newWorkerGCTestEnv(t, local, nil)
	// Configure a local standalone TUI plugin so spawnWithOptions launches cleanly against mock herdr.
	binDir := filepath.Join(srv.home, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	exe := writeExecutable(t, binDir, "fake-send-tui", "#!/bin/sh\nexit 0\n")
	agentsDir := filepath.Join(sp.dir, "agents")
	if err := os.MkdirAll(agentsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"id":"mocktui","label":"Mock TUI","protocol":"tui","command":"` + exe + `"}`
	if err := os.WriteFile(filepath.Join(agentsDir, "mocktui.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	// Upgrade mock herdr socket to handle workspace.create + pane.send_text + agent.get for spawn.
	sock := filepath.Join(t.TempDir(), "resume-herdr.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var rpcMu sync.Mutex
	var launchCmd string
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				sc := bufio.NewScanner(conn)
				sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
				for sc.Scan() {
					var req struct {
						ID     any            `json:"id"`
						Method string         `json:"method"`
						Params map[string]any `json:"params"`
					}
					if json.Unmarshal(sc.Bytes(), &req) != nil {
						continue
					}
					var res any = map[string]any{"ok": true}
					switch req.Method {
					case "workspace.create":
						res = map[string]any{
							"workspace": map[string]any{"workspace_id": "w-res"},
							"root_pane": map[string]any{"pane_id": "w-res:p1"},
						}
					case "pane.send_input", "pane.send_text":
						rpcMu.Lock()
						launchCmd, _ = req.Params["text"].(string)
						rpcMu.Unlock()
					case "agent.get":
						res = map[string]any{"agent": map[string]any{"pane_id": "w-res:p1", "agent": "mocktui", "agent_status": "idle"}}
					case "pane.read":
						res = map[string]any{"read": map[string]any{"text": "❯ \n"}}
					}
					resp, _ := json.Marshal(map[string]any{"id": req.ID, "ok": true, "result": res})
					_, _ = conn.Write(append(resp, '\n'))
				}
			}(c)
		}
	}()
	srv.herdr = newHerdr(sock, "hub", srv.home)

	now := time.Now()
	sp.mu.Lock()
	sp.st.Workers["wk-hib"] = &Worker{
		Name: "wk-hib", Kind: "mocktui", Cwd: sp.dir, Thread: mainThread,
		Session: "sess-resume-42", Status: workerStatusDone, Ended: true, OneShot: true,
		CreatedAt: now.Add(-5 * time.Minute),
	}
	sp.st.Workers["wk-nosess"] = &Worker{
		Name: "wk-nosess", Kind: "mocktui", Cwd: sp.dir, Thread: mainThread,
		Session: "", Status: workerStatusDone, Ended: true,
		CreatedAt: now.Add(-5 * time.Minute),
	}
	wkStopping := &Worker{
		Name: "wk-stopping", Kind: "mocktui", Cwd: sp.dir, Thread: mainThread,
		Session: "sess-stop-1", Status: workerStatusWorking, PaneID: "w-s:p1", WorkspaceID: "w-s",
		CreatedAt: now.Add(-5 * time.Minute),
	}
	sp.installWorkerGenerationLocked(wkStopping)
	sp.beginWorkerStopLocked(wkStopping, now)
	sp.mu.Unlock()

	postSend := func(to, text string) *httptest.ResponseRecorder {
		payload, _ := json.Marshal(map[string]any{"to": to, "text": text})
		req := httptest.NewRequest(http.MethodPost, "/api/super/send", bytes.NewReader(payload))
		rec := httptest.NewRecorder()
		srv.superSend(rec, req)
		return rec
	}

	// 1) Nothing to resume -> still 404.
	if rec := postSend("wk-nosess", "follow up"); rec.Code != http.StatusNotFound {
		t.Fatalf("send to sessionless worker = %d body=%s, want 404", rec.Code, rec.Body.String())
	}

	// 1b) Failed/error ended worker even WITH session -> must NOT auto-resume (still 404).
	sp.mu.Lock()
	sp.st.Workers["wk-failed-sess"] = &Worker{
		Name: "wk-failed-sess", Kind: "mocktui", Cwd: sp.dir, Thread: mainThread,
		Session: "sess-fail-1", Status: workerStatusFailed, Ended: true, CreatedAt: now.Add(-5 * time.Minute),
	}
	sp.st.Workers["wk-error-sess"] = &Worker{
		Name: "wk-error-sess", Kind: "mocktui", Cwd: sp.dir, Thread: mainThread,
		Session: "sess-err-1", Status: workerStatusError, Ended: true, CreatedAt: now.Add(-5 * time.Minute),
	}
	sp.mu.Unlock()
	if rec := postSend("wk-failed-sess", "retry"); rec.Code != http.StatusNotFound {
		t.Fatalf("send to failed ended worker = %d body=%s, want 404", rec.Code, rec.Body.String())
	}
	if rec := postSend("wk-error-sess", "retry"); rec.Code != http.StatusNotFound {
		t.Fatalf("send to error ended worker = %d body=%s, want 404", rec.Code, rec.Body.String())
	}

	// 2) Same-generation stop in flight -> still 409 stopping.
	if rec := postSend("wk-stopping", "follow up"); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "stopping") {
		t.Fatalf("send to stopping worker = %d body=%s, want 409 stopping", rec.Code, rec.Body.String())
	}

	// The Router is busy with an unrelated, untagged message meanwhile.
	sp.mu.Lock()
	asked := sp.addEntryLocked("user", mainThread, "the original ask", "", "")
	asked.Topic = "Topic A"
	other := sp.addEntryLocked("user", mainThread, "something else", "", "")
	sp.st.Triggers = append(sp.st.Triggers, &Trigger{ID: "t9001", Source: "chat", Thread: mainThread, From: "you", Ref: other.ID, Entry: other.ID, Text: other.Text, At: now, Status: "delivered"})
	sp.routerTurnTriggers, sp.routerAskedAt = []string{"t9001"}, now
	hib := sp.st.Workers["wk-hib"]
	hib.Topic, hib.OriginEntry = "Topic A", asked.ID
	stale := sp.workerRefLocked(hib)
	stale.generation++
	sp.mu.Unlock()

	// 3) The name moved on to another run since: refused.
	if code, res := srv.spawnWorker(spawnRequest{Resume: "wk-hib", Task: "late", revives: stale}); code != http.StatusConflict {
		t.Fatalf("reviving a run the name left = %d %v, want 409", code, res)
	}

	// 3b) Its conversation runs on under another name: two agents must not share it.
	sp.mu.Lock()
	cont := &Worker{Name: "wk-cont", Kind: "mocktui", Thread: mainThread, Session: "sess-resume-42", Status: workerStatusIdle, CreatedAt: now}
	sp.installWorkerGenerationLocked(cont)
	sp.st.Workers["wk-cont"] = cont
	sp.mu.Unlock()
	if rec := postSend("wk-hib", "hello"); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "still running as "+workerShortID(cont.ID)) {
		t.Fatalf("send to a run continued elsewhere = %d %s, want 400 naming the live one", rec.Code, rec.Body.String())
	}
	// The same when it got there after resumeFrom looked.
	if _, _, err := sp.SpawnWithTopic("mocktui", sp.dir, "late", mainThread, "wk-late", "", routerName, "", "", "", false, "sess-resume-42", "", ""); err == nil || !strings.Contains(err.Error(), "still running as") {
		t.Fatalf("spawn onto a live conversation = %v, want it refused", err)
	}
	sp.mu.Lock()
	delete(sp.st.Workers, "wk-cont")
	sp.mu.Unlock()

	// 4) Hibernated worker with valid session -> transparently resumed (202) and brief queued.
	rec := postSend("wk-hib", "please also verify edge case")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send to hibernated worker = %d body=%s, want 202", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode send resume resp: %v", err)
	}
	if out["resumed"] != true || out["name"] != "wk-hib" || out["oneshot"] != true {
		t.Fatalf("unexpected auto-resume response: %+v", out)
	}
	sp.mu.Lock()
	resumedWk := sp.st.Workers["wk-hib"]
	if resumedWk == nil || resumedWk.OriginEntry != asked.ID || resumedWk.Topic != "Topic A" || cleanTopic(sp.findEntryLocked(other.ID).Topic) != "" {
		t.Errorf("resumed worker must keep its origin and topic: %+v; other message topic %q", resumedWk, sp.findEntryLocked(other.ID).Topic)
	}
	resumedActive := resumedWk != nil && !resumedWk.Ended && resumedWk.Session == "sess-resume-42" && resumedWk.OneShot
	sp.mu.Unlock()
	if !resumedActive {
		t.Fatalf("expected wk-hib to be active with preserved session/oneshot, got %+v", resumedWk)
	}
	rpcMu.Lock()
	gotCmd := launchCmd
	rpcMu.Unlock()
	if !strings.Contains(gotCmd, "fake-send-tui") {
		t.Fatalf("expected resumed launch command, got %q", gotCmd)
	}
}
