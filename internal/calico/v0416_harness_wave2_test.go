package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"
	"unicode/utf8"
)

func TestHarnessWave2SessionStartInlineMessagesTailAndColdSwitchWindow(t *testing.T) {
	t.Parallel()

	t.Run("constants aligned to 20KiB/40KiB inline and 12KiB/1500r/24l cold-switch tail", func(t *testing.T) {
		if sessionStartInlineMaxFileBytes != 20*1024 {
			t.Fatalf("sessionStartInlineMaxFileBytes = %d, want %d", sessionStartInlineMaxFileBytes, 20*1024)
		}
		if sessionStartInlineMaxTotalBytes != 40*1024 {
			t.Fatalf("sessionStartInlineMaxTotalBytes = %d, want %d", sessionStartInlineMaxTotalBytes, 40*1024)
		}
		if coldSwitchTailMaxBytes != 12*1024 {
			t.Fatalf("coldSwitchTailMaxBytes = %d, want %d", coldSwitchTailMaxBytes, 12*1024)
		}
		if coldSwitchTailItemMaxRunes != 1500 {
			t.Fatalf("coldSwitchTailItemMaxRunes = %d, want 1500", coldSwitchTailItemMaxRunes)
		}
		if coldSwitchTailItemMaxLines != 24 {
			t.Fatalf("coldSwitchTailItemMaxLines = %d, want 24", coldSwitchTailItemMaxLines)
		}
		if coldSwitchTranscriptReadMaxBytes != 1<<20 {
			t.Fatalf("coldSwitchTranscriptReadMaxBytes = %d, want 1MiB", coldSwitchTranscriptReadMaxBytes)
		}
	})

	t.Run("normal 15KiB messages.md inlines completely without fallback", func(t *testing.T) {
		sp, _, _ := newPendingTestEnv(t)
		sp.ensureMemory()
		memDir := sp.memDir()
		writeFile := func(rel, content string) {
			t.Helper()
			p := filepath.Join(memDir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		writeFile("instructions.md", "# Instructions\n"+strings.Repeat("- rule line\n", 400)) // ~4.8 KiB
		writeFile("notes/index.md", "# Notes\n"+strings.Repeat("- note item\n", 300))         // ~3.6 KiB
		var mb strings.Builder
		mb.WriteString("# Recent conversation between the human and Calico (written by the hub, oldest first)\n\n")
		for i := 1; i <= 30; i++ {
			fmt.Fprintf(&mb, "- 12-20 10:%02d [Human] [chat:main] entry-%02d %s\n", i%60, i, strings.Repeat("detail ", 60))
		}
		mb.WriteString("\nActive topics (last 24h, newest first; reuse verbatim): Release Cut | CI Triage\n")
		writeFile("messages.md", mb.String()) // ~14 KiB (> old 8 KiB, < new 20 KiB)
		sp.writeTasksIndex()

		start := sp.sessionStart()
		if strings.Contains(start, "Not inlined (read on demand):") {
			t.Fatalf("all 4 up-front files should inline under 20KiB/40KiB caps:\n%s", start)
		}
		if !strings.Contains(start, "entry-01 ") || !strings.Contains(start, "entry-30 ") {
			t.Fatalf("full 15KiB messages.md should be inlined verbatim")
		}
		if strings.Contains(start, "older entries omitted") {
			t.Fatalf("messages.md within budget must not be tail-sliced")
		}
	})

	t.Run("messages.md over per-file 20KiB cap tail-slices on complete entry boundary with path pointer", func(t *testing.T) {
		sp, _, _ := newPendingTestEnv(t)
		sp.ensureMemory()
		memDir := sp.memDir()
		writeFile := func(rel, content string) {
			t.Helper()
			p := filepath.Join(memDir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		writeFile("instructions.md", "# Instructions\n- Keep concise.\n")
		writeFile("notes/index.md", "# Notes\n- arch.md\n")
		sp.writeTasksIndex()

		var mb strings.Builder
		mb.WriteString("# Recent conversation between the human and Calico (written by the hub, oldest first)\n\n")
		for i := 1; i <= 60; i++ {
			fmt.Fprintf(&mb, "- 12-20 11:%02d [Human] [chat:main] MSG_%03d_START %s\n  MSG_%03d_CONT_LINE %s\n",
				i%60, i, strings.Repeat("alpha ", 50), i, strings.Repeat("beta ", 40))
		}
		mb.WriteString("\nActive topics (last 24h, newest first; reuse verbatim): Harness Wave2 | SQLite Lock\n")
		if mb.Len() <= sessionStartInlineMaxFileBytes {
			t.Fatalf("test fixture must exceed 20KiB, got %d", mb.Len())
		}
		writeFile("messages.md", mb.String())

		inline, unread := buildSessionStartInlineMemory(memDir, "memory", sessionStartInlineMaxFileBytes, sessionStartInlineMaxTotalBytes)
		if len(unread) != 0 {
			t.Fatalf("tail-sliced messages.md should not appear in unreadPaths, got %v", unread)
		}
		if !strings.Contains(inline, "older entries omitted; full file: memory/messages.md") {
			t.Fatalf("tail-sliced messages.md missing full-file path pointer:\n%s", inline)
		}
		if !strings.Contains(inline, "MSG_060_START") || !strings.Contains(inline, "MSG_060_CONT_LINE") {
			t.Fatalf("tail-sliced messages.md must preserve newest complete multiline entry")
		}
		if strings.Contains(inline, "MSG_001_START") {
			t.Fatalf("tail-sliced messages.md should omit oldest entries")
		}
		if !strings.Contains(inline, "Active topics (last 24h, newest first; reuse verbatim): Harness Wave2 | SQLite Lock") {
			t.Fatalf("tail-sliced messages.md should preserve Active topics footer")
		}
		// Verify complete entry boundary: every retained MSG_XXX_CONT_LINE must have its matching MSG_XXX_START.
		for i := 1; i <= 60; i++ {
			hasStart := strings.Contains(inline, fmt.Sprintf("MSG_%03d_START", i))
			hasCont := strings.Contains(inline, fmt.Sprintf("MSG_%03d_CONT_LINE", i))
			if hasStart != hasCont {
				t.Fatalf("entry %03d split mid-entry: hasStart=%v hasCont=%v", i, hasStart, hasCont)
			}
		}
		// Verify chronological order (oldest retained before newest).
		idx59 := strings.Index(inline, "MSG_059_START")
		idx60 := strings.Index(inline, "MSG_060_START")
		if !(idx59 > 0 && idx59 < idx60) {
			t.Fatalf("retained entries must stay oldest-first: idx59=%d idx60=%d", idx59, idx60)
		}
		// Verify messages.md body stays strictly within per-file cap.
		_, msgSec, ok := strings.Cut(inline, "=== memory/messages.md ===\n")
		if !ok {
			t.Fatal("missing messages.md section header")
		}
		msgBody, _, _ := strings.Cut(msgSec, "\n"+sessionStartInlineEndMarker)
		if len(msgBody) > sessionStartInlineMaxFileBytes {
			t.Fatalf("tail-sliced messages.md len=%d exceeds per-file cap %d", len(msgBody), sessionStartInlineMaxFileBytes)
		}
	})

	t.Run("messages.md over remaining total budget tail-slices into remaining room", func(t *testing.T) {
		sp, _, _ := newPendingTestEnv(t)
		sp.ensureMemory()
		memDir := sp.memDir()
		writeFile := func(rel, content string) {
			t.Helper()
			p := filepath.Join(memDir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		// Fill 36 KiB of 40 KiB total budget with instructions + notes so ~4 KiB remains for messages.md.
		writeFile("instructions.md", "# Ins\n"+strings.Repeat("a", 18*1024))
		writeFile("notes/index.md", "# Notes\n"+strings.Repeat("b", 18*1024))
		sp.writeTasksIndex()

		var mb strings.Builder
		mb.WriteString("# Recent conversation\n\n")
		for i := 1; i <= 20; i++ {
			fmt.Fprintf(&mb, "- 12-20 12:%02d [Calico] [chat:main] REM_%02d %s\n", i, i, strings.Repeat("payload ", 70))
		}
		// ~12 KiB (< 20 KiB per-file, but > ~3.9 KiB remaining total budget).
		writeFile("messages.md", mb.String())

		inline, unread := buildSessionStartInlineMemory(memDir, "memory", sessionStartInlineMaxFileBytes, sessionStartInlineMaxTotalBytes)
		if len(unread) != 0 {
			t.Fatalf("messages.md should tail-slice into remaining budget instead of skipping: unread=%v", unread)
		}
		if !strings.Contains(inline, "older entries omitted; full file: memory/messages.md") {
			t.Fatalf("expected tail-slice pointer in messages.md")
		}
		if !strings.Contains(inline, "REM_20 ") {
			t.Fatalf("newest entry REM_20 must be retained")
		}
		if strings.Contains(inline, "REM_01 ") {
			t.Fatalf("oldest entry REM_01 must be dropped under remaining budget")
		}
		_, msgSec, _ := strings.Cut(inline, "=== memory/messages.md ===\n")
		msgBody, _, _ := strings.Cut(msgSec, "\n"+sessionStartInlineEndMarker)
		if len(msgBody) > 4*1024 {
			t.Fatalf("tail-sliced messages.md len=%d exceeded remaining ~4KiB budget", len(msgBody))
		}
	})

	t.Run("coldSwitchTranscriptTail preserves 12KiB/1500 runes/24 lines and keeps redaction + bounds", func(t *testing.T) {
		_, sp, _ := newWorkerErrTestEnv(t, nil)
		ss, err := openSecretStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := ss.Update("demo", map[string]string{"api_key": "sk-wave2-secret-value-9999"}); err != nil {
			t.Fatal(err)
		}
		sp.secrets = ss

		// Build:
		//   1) A 16-line reply (> old 8 lines, < new 24 lines) with a registered secret
		//   2) A 35-line short-line reply (> 24 lines, < 1500 runes) to test the 24-line cap
		//   3) A >2000-rune single-line user message (> 1500 runes) to test the 1500-rune cap
		var midLines []string
		for i := 1; i <= 16; i++ {
			midLines = append(midLines, fmt.Sprintf("Step %02d: verified checkpoint with token sk-wave2-secret-value-9999", i))
		}
		var manyShortLines []string
		for i := 1; i <= 35; i++ {
			manyShortLines = append(manyShortLines, fmt.Sprintf("Line %02d: short-item", i))
		}
		path := writeACPTestTranscript(t, sp, "cursor", "cur-wave2-1", "", []map[string]any{
			{"type": "user", "text": "[calico] 1 new event\n\n#t1 · chat:main · chat · from you\n  " + strings.Repeat("历史背景说明", 180)},
			{"type": "assistant", "text": strings.Join(midLines, "\n")},
			{"type": "user", "text": "[calico] 1 new event\n\n#t2 · chat:main · chat · from you\n  " + strings.Repeat("超长上下文追问", 300)},
			{"type": "assistant", "text": strings.Join(manyShortLines, "\n")},
		})
		prev := &routerUnflushedPrev{
			Reason:     routerUnflushedReasonQuotaSwitch,
			Kind:       "cursor",
			Session:    "cur-wave2-1",
			Format:     "cursor",
			Transcript: path,
		}
		out := sp.coldSwitchTranscriptTail(prev, nil, coldSwitchTailMaxMessages, coldSwitchTailMaxBytes)
		if out == "" {
			t.Fatal("expected non-empty cold-switch tail")
		}
		if len(out) <= 4096 {
			t.Fatalf("expected expanded tail > old 4KiB cap, got %d bytes", len(out))
		}
		if len(out) > coldSwitchTailMaxBytes {
			t.Fatalf("tail len=%d exceeds 12KiB cap", len(out))
		}
		if !utf8.ValidString(out) {
			t.Fatal("tail produced invalid UTF-8")
		}
		if strings.Contains(out, "sk-wave2-secret-value-9999") {
			t.Fatalf("secret leaked into cold-switch tail:\n%s", out)
		}
		// 16-line message must NOT be truncated at old 8-line cap.
		if !strings.Contains(out, "Step 16:") {
			t.Fatalf("16-line item should survive under 24-line cap:\n%s", out)
		}
		// 35-line message MUST be capped cleanly at 24 lines.
		if !strings.Contains(out, "Line 24:") || strings.Contains(out, "Line 25:") {
			t.Fatalf("35-line item should clip cleanly at 24 lines:\n%s", out)
		}
		// Over-1500-rune message MUST be clipped cleanly (2100 runes > 1500 cap).
		if strings.Contains(out, strings.Repeat("超长上下文追问", 250)) {
			t.Fatalf("2100-rune item should clip at 1500 runes")
		}
	})
}

func TestHarnessWave2OneShotWorkerAutoHibernate(t *testing.T) {
	resetHistoryForTest(t)

	// 1) CLI parsing for spawn --oneshot and report --done (before and after text).
	spBody, err := parseSpawn([]string{"--name", "quick-check", "--oneshot", "run audit"}, nil, true)
	if err != nil || spBody["oneshot"] != true {
		t.Fatalf("parseSpawn --oneshot failed: body=%+v err=%v", spBody, err)
	}
	spBodyTrail, err := parseSpawn([]string{"run audit", "--oneshot"}, nil, true)
	if err != nil || spBodyTrail["oneshot"] != true {
		t.Fatalf("parseSpawn trailing --oneshot failed: body=%+v err=%v", spBodyTrail, err)
	}
	spBodyDef, err := parseSpawn([]string{"run audit"}, nil, true)
	if err != nil || spBodyDef["oneshot"] != nil {
		t.Fatalf("parseSpawn without --oneshot should omit oneshot: body=%+v err=%v", spBodyDef, err)
	}
	repDone, err := parseReport([]string{"--worker", "w1", "--done", "all passed"}, nil, true)
	if err != nil || repDone["done"] != true || repDone["text"] != "all passed" {
		t.Fatalf("parseReport --done failed: body=%+v err=%v", repDone, err)
	}
	repPlain, err := parseReport([]string{"--worker", "w1", "still working"}, nil, true)
	if err != nil || repPlain["done"] != nil {
		t.Fatalf("parseReport without --done should omit done: body=%+v err=%v", repPlain, err)
	}

	// Helper to build a fast deterministic test environment with mock herdr.
	newFastOneShotEnv := func(t *testing.T, grace time.Duration) (*Server, *Super, *gcMockNode, *http.ServeMux) {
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
		mux := http.NewServeMux()
		srv.superRoutes(mux)
		return srv, sp, local, mux
	}

	seedWorker := func(sp *Super, local *gcMockNode, name, sess string, oneShot bool) {
		ws := "ws-" + name
		pid := ws + ":p1"
		local.mu.Lock()
		local.panes = append(local.panes, gcMockPane{
			name: name, paneID: pid, wsID: ws, kind: "claude", status: "idle", sess: sess, screen: "> ",
		})
		local.mu.Unlock()
		sp.mu.Lock()
		w := &Worker{
			Name: name, Kind: "claude", Cwd: sp.dir, Thread: mainThread,
			PaneID: pid, WorkspaceID: ws, Session: sess, CreatedBy: routerName,
			CreatedAt: time.Now().Add(-time.Minute), Status: workerStatusWorking,
			OneShot: oneShot,
		}
		sp.installWorkerGenerationLocked(w)
		sp.mu.Unlock()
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

	t.Run("oneshot normal report auto-hibernates losslessly and stays resumable", func(t *testing.T) {
		_, sp, local, _ := newFastOneShotEnv(t, 40*time.Millisecond)
		seedWorker(sp, local, "wk-one", "sess-oneshot-1", true)

		if err := sp.Report("wk-one", "completed audit cleanly"); err != nil {
			t.Fatalf("Report: %v", err)
		}
		// While still working, oneshot waits for workerSettled to confirm closing settle.
		sp.mu.Lock()
		wkOne := sp.st.Workers["wk-one"]
		sp.mu.Unlock()
		sp.testSettleWorker(context.Background(), wkOne, false, workerStatusIdle, false)

		waitCond(t, 3*time.Second, "wk-one auto-hibernated", func() bool {
			sp.mu.Lock()
			defer sp.mu.Unlock()
			w := sp.st.Workers["wk-one"]
			return w != nil && w.Ended && !w.Hibernating
		})

		sp.mu.Lock()
		w := cloneWorker(sp.st.Workers["wk-one"])
		sp.mu.Unlock()
		if w.Status != workerStatusDone || w.Stopped || w.Session != "sess-oneshot-1" || w.PaneID != "" || w.WorkspaceID != "" {
			t.Fatalf("unexpected hibernated oneshot worker state: %+v", w)
		}
		local.mu.Lock()
		closedWS := append([]string(nil), local.closedWS...)
		local.mu.Unlock()
		if len(closedWS) != 1 || closedWS[0] != "ws-wk-one" {
			t.Fatalf("expected workspace ws-wk-one closed once, got %v", closedWS)
		}
		// Must remain resumable via spawn --resume.
		resumed, err := sp.resumeFrom("wk-one")
		if err != nil || resumed.Session != "sess-oneshot-1" {
			t.Fatalf("resumeFrom(wk-one) = (%+v, %v), want session sess-oneshot-1", resumed, err)
		}
	})

	t.Run("report --done on non-oneshot worker also auto-hibernates losslessly", func(t *testing.T) {
		srv, sp, local, mux := newFastOneShotEnv(t, 40*time.Millisecond)
		seedWorker(sp, local, "wk-done-flag", "sess-done-2", false)

		rawBody, _ := json.Marshal(map[string]any{"worker": "wk-done-flag", "text": "finished with --done", "done": true})
		req := httptest.NewRequest(http.MethodPost, "/api/super/report", bytes.NewReader(rawBody))
		req.Header.Set("Authorization", "Bearer "+srv.token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/super/report --done = %d %s", rec.Code, rec.Body.String())
		}
		sp.mu.Lock()
		wkDone := sp.st.Workers["wk-done-flag"]
		sp.mu.Unlock()
		sp.testSettleWorker(context.Background(), wkDone, false, workerStatusIdle, false)

		waitCond(t, 3*time.Second, "wk-done-flag auto-hibernated", func() bool {
			sp.mu.Lock()
			defer sp.mu.Unlock()
			w := sp.st.Workers["wk-done-flag"]
			return w != nil && w.Ended && !w.Hibernating
		})
		if res, err := sp.resumeFrom("wk-done-flag"); err != nil || res.Session != "sess-done-2" {
			t.Fatalf("resumeFrom(wk-done-flag) = (%+v, %v), want sess-done-2", res, err)
		}
	})

	t.Run("BLOCKED report never auto-hibernates even with oneshot and done", func(t *testing.T) {
		_, sp, local, _ := newFastOneShotEnv(t, 35*time.Millisecond)
		seedWorker(sp, local, "wk-blocked", "sess-blk-3", true)

		if err := sp.reportWorkerWithOpts("wk-blocked", "", "BLOCKED: need prod confirmation", true); err != nil {
			t.Fatalf("reportWorkerWithOpts BLOCKED: %v", err)
		}
		time.Sleep(180 * time.Millisecond)

		sp.mu.Lock()
		w := cloneWorker(sp.st.Workers["wk-blocked"])
		sp.mu.Unlock()
		if w.Ended || w.Hibernating || w.Stopped || w.WorkspaceID != "ws-wk-blocked" {
			t.Fatalf("BLOCKED oneshot worker must remain alive, got %+v", w)
		}
		local.mu.Lock()
		closedCount := len(local.closedWS)
		local.mu.Unlock()
		if closedCount != 0 {
			t.Fatalf("BLOCKED worker workspace must not be closed, got %d closes", closedCount)
		}
	})

	t.Run("default worker without oneshot or done stays alive after normal report", func(t *testing.T) {
		_, sp, local, _ := newFastOneShotEnv(t, 35*time.Millisecond)
		seedWorker(sp, local, "wk-default", "sess-def-4", false)

		if err := sp.Report("wk-default", "regular report"); err != nil {
			t.Fatalf("Report: %v", err)
		}
		time.Sleep(180 * time.Millisecond)

		sp.mu.Lock()
		w := cloneWorker(sp.st.Workers["wk-default"])
		sp.mu.Unlock()
		if w.Ended || w.Hibernating || w.Stopped {
			t.Fatalf("default worker must stay alive after normal report, got %+v", w)
		}
		local.mu.Lock()
		closedCount := len(local.closedWS)
		local.mu.Unlock()
		if closedCount != 0 {
			t.Fatalf("default worker workspace must not be closed, got %d", closedCount)
		}
	})

	t.Run("send during grace window cancels auto-hibernation cleanly under race", func(t *testing.T) {
		srv, sp, local, mux := newFastOneShotEnv(t, 120*time.Millisecond)
		seedWorker(sp, local, "wk-cancel", "sess-cancel-5", true)

		if err := sp.Report("wk-cancel", "phase 1 complete"); err != nil {
			t.Fatalf("Report: %v", err)
		}
		sp.mu.Lock()
		wkCancel := sp.st.Workers["wk-cancel"]
		sp.mu.Unlock()
		sp.testSettleWorker(context.Background(), wkCancel, false, workerStatusIdle, false)
		time.Sleep(30 * time.Millisecond)

		sendBody, _ := json.Marshal(map[string]any{"to": "wk-cancel", "text": "also check edge case B", "if_busy": "queue"})
		req := httptest.NewRequest(http.MethodPost, "/api/super/send", bytes.NewReader(sendBody))
		req.Header.Set("Authorization", "Bearer "+srv.token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("POST /api/super/send = %d %s, want 202", rec.Code, rec.Body.String())
		}

		// Wait well past original 120ms grace window.
		time.Sleep(260 * time.Millisecond)

		sp.mu.Lock()
		w := cloneWorker(sp.st.Workers["wk-cancel"])
		sp.mu.Unlock()
		if w.Ended || w.Hibernating || w.Stopped || w.WorkspaceID != "ws-wk-cancel" {
			t.Fatalf("send during grace window must cancel auto-hibernate, got %+v", w)
		}
		local.mu.Lock()
		closedCount := len(local.closedWS)
		local.mu.Unlock()
		if closedCount != 0 {
			t.Fatalf("cancelled oneshot worker workspace must stay open, got %d closes", closedCount)
		}
	})
}

func TestHarnessWave2TimerCheckCmdPreFilter(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell check_cmd integration uses sh on unix")
	}

	// 1) CLI parseTimerAdd --check-cmd + help text.
	b1, err := parseTimerAdd([]string{"--check-cmd", "git status --porcelain", "every 30m", "check dirty repo"})
	if err != nil || b1["check_cmd"] != "git status --porcelain" || b1["spec"] != "every 30m" || b1["text"] != "check dirty repo" {
		t.Fatalf("parseTimerAdd --check-cmd failed: body=%+v err=%v", b1, err)
	}
	b2, err := parseTimerAdd([]string{"every 30m", "check repo", "--check-cmd", "echo delta"})
	if err != nil || b2["check_cmd"] != "echo delta" {
		t.Fatalf("parseTimerAdd trailing --check-cmd failed: body=%+v err=%v", b2, err)
	}
	bPlain, err := parseTimerAdd([]string{"every 30m", "plain check"})
	if err != nil || bPlain["check_cmd"] != nil {
		t.Fatalf("parseTimerAdd without --check-cmd should omit check_cmd: body=%+v err=%v", bPlain, err)
	}
	if !strings.Contains(timerUsageText, "--check-cmd") {
		t.Fatalf("timerUsageText missing --check-cmd:\n%s", timerUsageText)
	}

	// 2) Security boundary: check_cmd requires local Hub master token (paired machine/browser rejected).
	t.Run("security boundary rejects non-master callers for check_cmd", func(t *testing.T) {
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
		auths := newAuth(db, "master-tok-secret")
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

		srv := &Server{token: "master-tok-secret", auths: auths, home: dir, web: fstest.MapFS{}}
		sp := &Super{s: srv, db: db, dir: dir, bin: "calico", st: st, subs: map[chan struct{}]bool{}}
		srv.sup = sp
		mux := http.NewServeMux()
		srv.superRoutes(mux)

		// The calico CLI on this computer: loopback, the token in its header.
		postFrom := func(remote string, auth func(*http.Request), payload map[string]any) *httptest.ResponseRecorder {
			raw, _ := json.Marshal(payload)
			req := httptest.NewRequest(http.MethodPost, "/api/super/timers", bytes.NewReader(raw))
			req.RemoteAddr = remote
			auth(req)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			return rec
		}
		bearer := func(tok string) func(*http.Request) {
			return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
		}
		post := func(tok string, payload map[string]any) *httptest.ResponseRecorder {
			return postFrom("127.0.0.1:50123", bearer(tok), payload)
		}
		watch := map[string]any{"spec": "every 1h", "text": "watch", "check_cmd": "echo hi"}

		if rec := post(machineTok, map[string]any{"spec": "every 1h", "text": "watch", "check_cmd": "echo hi"}); rec.Code != http.StatusForbidden {
			t.Fatalf("paired machine setting check_cmd = %d %s, want 403", rec.Code, rec.Body.String())
		}
		if rec := post(browserTok, map[string]any{"spec": "every 1h", "text": "watch", "check_cmd": "echo hi"}); rec.Code != http.StatusForbidden {
			t.Fatalf("paired browser setting check_cmd = %d %s, want 403", rec.Code, rec.Body.String())
		}
		// The master token anywhere but the local CLI's header and connection.
		timersBefore := len(sp.st.Timers)
		for name, rec := range map[string]*httptest.ResponseRecorder{
			"master cookie (a browser)": postFrom("127.0.0.1:50123", func(r *http.Request) {
				r.AddCookie(&http.Cookie{Name: srv.cookieName(), Value: "master-tok-secret"})
			}, watch),
			"master token from another computer": postFrom("192.0.2.7:50123", bearer("master-tok-secret"), watch),
			"master token relayed by a local proxy": postFrom("127.0.0.1:50123", func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer master-tok-secret")
				r.Header.Set("X-Forwarded-For", "203.0.113.9")
			}, watch),
		} {
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "local_cli_required") {
				t.Fatalf("%s setting check_cmd = %d %s, want 403 local_cli_required", name, rec.Code, rec.Body.String())
			}
		}
		if n := len(sp.st.Timers); n != timersBefore {
			t.Fatalf("refused check_cmd timers stored %d timers", n-timersBefore)
		}
		// A paired browser still sets ordinary reminders.
		if rec := post(browserTok, map[string]any{"spec": "every 1h", "text": "drink water", "kind": timerKindReminder}); rec.Code != http.StatusOK {
			t.Fatalf("paired browser reminder = %d %s, want 200", rec.Code, rec.Body.String())
		}
		// Plain timer without check_cmd remains allowed for paired machine.
		if rec := post(machineTok, map[string]any{"spec": "every 1h", "text": "plain watch"}); rec.Code != http.StatusOK {
			t.Fatalf("paired machine plain timer = %d %s, want 200", rec.Code, rec.Body.String())
		}
		// Master local CLI token succeeds and stores check_cmd + exposes in show.
		recOK := post("master-tok-secret", map[string]any{"spec": "every 1h", "text": "watch", "check_cmd": "true"})
		if recOK.Code != http.StatusOK {
			t.Fatalf("local master token setting check_cmd = %d %s, want 200", recOK.Code, recOK.Body.String())
		}
		var tm Timer
		if err := json.Unmarshal(recOK.Body.Bytes(), &tm); err != nil || tm.CheckCmd != "true" {
			t.Fatalf("unexpected timer response: %s", recOK.Body.String())
		}
		shown, ok := sp.show(tm.ID, true)
		if !ok || !strings.Contains(shown, "check_cmd: true") {
			t.Fatalf("show(%s) missing check_cmd: %q", tm.ID, shown)
		}
	})

	newTimerEnv := func(t *testing.T) *Super {
		t.Helper()
		dir := t.TempDir()
		ss, err := openSecretStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := ss.Update("demo", map[string]string{"k": "tok-super-secret-42"}); err != nil {
			t.Fatal(err)
		}
		sp := &Super{
			dir:           dir,
			bin:           "calico",
			st:            &State{Workers: map[string]*Worker{}, Threads: map[string]*Thread{}},
			subs:          map[chan struct{}]bool{},
			deliveryQueue: deliveryQueue{routerWakeCh: make(chan struct{}, 8)},
			secrets:       ss,
		}
		t.Cleanup(func() { sp.waitTimerChecks() })
		return sp
	}

	t.Run("exit 0 with empty/whitespace stdout records silent run without waking router", func(t *testing.T) {
		sp := newTimerEnv(t)
		now := time.Now()
		sp.st.Timers = []*Timer{{
			ID: "m1", Spec: "every 1h", Thread: mainThread, Text: "check inbox",
			CheckCmd: `printf "   \n\t  "; echo "diag on stderr" >&2; exit 0`,
			NextRun:  now.Add(-time.Minute), Enabled: true,
		}}
		sp.mu.Lock()
		checks := sp.fireDueTimersLocked(now)
		sp.mu.Unlock()
		if len(checks) != 1 {
			t.Fatalf("expected 1 due check, got %d", len(checks))
		}
		sp.startDueTimerChecks(context.Background(), checks)
		sp.waitTimerChecks()

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if len(sp.st.Triggers) != 0 {
			t.Fatalf("silent check_cmd must create 0 triggers, got %d: %+v", len(sp.st.Triggers), sp.st.Triggers)
		}
		if len(sp.routerWakeCh) != 0 {
			t.Fatalf("silent check_cmd must NOT wake routerWakeCh")
		}
		tm := sp.st.Timers[0]
		if tm.FireCount != 1 || len(tm.Runs) != 1 || tm.Runs[0].Status != timerRunStatusSilent || tm.Runs[0].EndedAt == nil {
			t.Fatalf("unexpected silent timer run: FireCount=%d Runs=%+v", tm.FireCount, tm.Runs)
		}
	})

	t.Run("non-empty stdout wakes router with bounded redacted excerpt", func(t *testing.T) {
		sp := newTimerEnv(t)
		now := time.Now()
		sp.st.Timers = []*Timer{{
			ID: "m2", Spec: "every 1h", Thread: mainThread, Topic: "Release Watch",
			Text:     "check release delta",
			CheckCmd: `printf "3 new commits\nsecret=tok-super-secret-42\n"`,
			NextRun:  now.Add(-time.Minute), Enabled: true,
		}}
		sp.mu.Lock()
		checks := sp.fireDueTimersLocked(now)
		sp.mu.Unlock()
		sp.startDueTimerChecks(context.Background(), checks)
		sp.waitTimerChecks()

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if len(sp.st.Triggers) != 1 {
			t.Fatalf("non-empty stdout must create 1 trigger, got %d", len(sp.st.Triggers))
		}
		trig := sp.st.Triggers[0]
		if trig.Source != "timer" || trig.Ref != "m2" || trig.Topic != "Release Watch" {
			t.Fatalf("unexpected trigger metadata: %+v", trig)
		}
		if !strings.Contains(trig.Text, "check release delta") || !strings.Contains(trig.Text, "[check_cmd exit=0]") || !strings.Contains(trig.Text, "3 new commits") {
			t.Fatalf("trigger text missing base text or stdout excerpt:\n%s", trig.Text)
		}
		if strings.Contains(trig.Text, "tok-super-secret-42") {
			t.Fatalf("check_cmd stdout leaked secret:\n%s", trig.Text)
		}
		if len(sp.routerWakeCh) == 0 {
			t.Fatalf("non-empty stdout must poke routerWakeCh")
		}
		tm := sp.st.Timers[0]
		if tm.FireCount != 1 || len(tm.Runs) != 1 || tm.Runs[0].Status != timerRunStatusRunning || tm.Runs[0].TriggerID != trig.ID {
			t.Fatalf("unexpected running timer run: FireCount=%d Runs=%+v", tm.FireCount, tm.Runs)
		}
	})

	t.Run("non-zero exit code wakes router with stderr excerpt", func(t *testing.T) {
		sp := newTimerEnv(t)
		now := time.Now()
		sp.st.Timers = []*Timer{{
			ID: "m3", Spec: "every 1h", Thread: mainThread, Text: "health probe",
			CheckCmd: `echo "db connection refused" >&2; exit 2`,
			NextRun:  now.Add(-time.Minute), Enabled: true,
		}}
		sp.mu.Lock()
		checks := sp.fireDueTimersLocked(now)
		sp.mu.Unlock()
		sp.startDueTimerChecks(context.Background(), checks)
		sp.waitTimerChecks()

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if len(sp.st.Triggers) != 1 {
			t.Fatalf("non-zero exit must create 1 trigger, got %d", len(sp.st.Triggers))
		}
		txt := sp.st.Triggers[0].Text
		if !strings.Contains(txt, "[check_cmd exit=2]") || !strings.Contains(txt, "stderr:\ndb connection refused") {
			t.Fatalf("non-zero exit trigger text unexpected:\n%s", txt)
		}
	})

	t.Run("timeout kills process group cleanly with zero leaked child processes", func(t *testing.T) {
		sp := newTimerEnv(t)
		sp.timerCheckTimeout = 200 * time.Millisecond
		pidFile := filepath.Join(sp.dir, "child.pid")
		now := time.Now()
		sp.st.Timers = []*Timer{{
			ID: "m4", Spec: "every 1h", Thread: mainThread, Text: "hung probe",
			CheckCmd: fmt.Sprintf(`sleep 30 & echo $! > %q; wait`, pidFile),
			NextRun:  now.Add(-time.Minute), Enabled: true,
		}}
		sp.mu.Lock()
		checks := sp.fireDueTimersLocked(now)
		sp.mu.Unlock()
		start := time.Now()
		sp.startDueTimerChecks(context.Background(), checks)
		sp.waitTimerChecks()
		if elapsed := time.Since(start); elapsed > 4*time.Second {
			t.Fatalf("timeout check took too long: %v", elapsed)
		}

		sp.mu.Lock()
		if len(sp.st.Triggers) != 1 || !strings.Contains(sp.st.Triggers[0].Text, "[check_cmd timed out]") {
			sp.mu.Unlock()
			t.Fatalf("timeout must wake router with timed out marker: %+v", sp.st.Triggers)
		}
		sp.mu.Unlock()

		// Verify the spawned background sleep child in the process group was killed.
		if rawPID, err := os.ReadFile(pidFile); err == nil {
			if pid, perr := strconv.Atoi(strings.TrimSpace(string(rawPID))); perr == nil && pid > 0 {
				deadline := time.Now().Add(2 * time.Second)
				for time.Now().Before(deadline) {
					if err := syscall.Kill(pid, 0); err != nil {
						return // process gone cleanly
					}
					time.Sleep(25 * time.Millisecond)
				}
				_ = syscall.Kill(pid, syscall.SIGKILL)
				t.Fatalf("background child pid %d survived check_cmd timeout (process group not cleaned)", pid)
			}
		}
	})

	t.Run("plain timer without check_cmd remains synchronous and unchanged", func(t *testing.T) {
		sp := newTimerEnv(t)
		now := time.Now()
		sp.st.Timers = []*Timer{{
			ID: "m5", Spec: "every 1h", Thread: mainThread, Text: "normal reminder",
			NextRun: now.Add(-time.Minute), Enabled: true,
		}}
		sp.mu.Lock()
		checks := sp.fireDueTimersLocked(now)
		sp.mu.Unlock()
		if len(checks) != 0 {
			t.Fatalf("plain timer must not enqueue async check, got %d", len(checks))
		}
		if len(sp.st.Triggers) != 1 || sp.st.Triggers[0].Text != "normal reminder" {
			t.Fatalf("plain timer trigger mismatch: %+v", sp.st.Triggers)
		}
	})
}
