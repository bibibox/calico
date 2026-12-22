package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func makeTinyPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestReplyCharsUncappedDefaultAndSoftGuide(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.bin = "calico"

	// 1) Default settings keep ReplyChars=0 (no rigid 200-char hard cap).
	if sp.st.Settings.ReplyChars != 0 {
		t.Fatalf("default ReplyChars = %d, want 0", sp.st.Settings.ReplyChars)
	}
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles(default): %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	checkRouterDocBudget(t, raw)
	if re := regexp.MustCompile(`\{\{[^}]+\}\}`); re.MatchString(doc) {
		t.Fatalf("ROUTER.md has unreplaced placeholders: %v", re.FindAllString(doc, -1))
	}
	if !strings.Contains(doc, "concise, expand on demand") {
		t.Fatalf("default ROUTER.md missing concise guidance:\n%s", doc)
	}
	for _, banned := range []string{"≤200ch", "≤0ch", "200ch"} {
		if strings.Contains(doc, banned) {
			t.Fatalf("default ROUTER.md must not contain rigid cap %q:\n%s", banned, doc)
		}
	}

	// 2) Explicit ReplyChars renders as soft guidance (~Nch) and PATCH back to 0 stays 0.
	rec := call(http.MethodPatch, "/api/super/settings", map[string]any{"reply_chars": 320})
	if rec.Code != 200 {
		t.Fatalf("PATCH reply_chars=320 failed: %d %s", rec.Code, rec.Body.String())
	}
	raw320, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw320), "concise (~320ch), expand on demand") {
		t.Fatalf("ROUTER.md missing soft ~320ch guide:\n%s", string(raw320))
	}
	recZero := call(http.MethodPatch, "/api/super/settings", map[string]any{"reply_chars": 0})
	if recZero.Code != 200 {
		t.Fatalf("PATCH reply_chars=0 failed: %d %s", recZero.Code, recZero.Body.String())
	}
	if got := sp.st.Settings.ReplyChars; got != 0 {
		t.Fatalf("ReplyChars after PATCH 0 = %d, want 0 (must not snap back to 200)", got)
	}

	// 3) Long replies never emit mechanical over-length warnings.
	longReply := strings.Repeat("Detailed technical breakdown line for verification. ", 50)
	replyRec := call(http.MethodPost, "/api/super/reply", map[string]any{
		"thread": mainThread,
		"text":   longReply,
	})
	if replyRec.Code != 200 {
		t.Fatalf("POST /api/super/reply failed: %d %s", replyRec.Code, replyRec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(replyRec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if w, _ := resp["warning"].(string); w != "" {
		t.Fatalf("unexpected reply length warning: %q", w)
	}
}

func TestSessionStartInlineUpFrontMemoryAndSafetyCaps(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.ensureMemory()
	memDir := sp.memDir()

	writeMem := func(rel, content string) {
		t.Helper()
		p := filepath.Join(memDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 1) Normal sizes: all 4 up-front files inlined in stable->dynamic order; on-demand files never inlined.
	writeMem("instructions.md", "# Instructions\n- Keep answers concise.\n")
	writeMem("notes/index.md", "# Notes\n- arch.md: system design\n")
	writeMem("tasks/demo-job.md", "# Demo Job\n- Next: verify tests\n")
	writeMem("okr.md", "# OKR\n- Secret on-demand objective\n")
	writeMem("messages.md", "# Recent messages\n- user: hello\n")
	sp.writeTasksIndex()

	start := sp.sessionStart()
	for _, want := range []string{
		sessionStartInlineStartMarker,
		sessionStartInlineEndMarker,
		"skip any file already inlined below",
		"Keep answers concise.",
		"arch.md: system design",
		"demo-job",
		"- user: hello",
	} {
		if !strings.Contains(start, want) {
			t.Fatalf("sessionStart missing %q:\n%s", want, start)
		}
	}
	if strings.Contains(start, "Secret on-demand objective") || strings.Contains(start, "demo-job.md") {
		t.Fatalf("sessionStart must not inline on-demand okr.md or individual task files:\n%s", start)
	}
	// Prefix stability order: instructions.md -> notes/index.md -> tasks/index.md -> messages.md.
	idxIns := strings.Index(start, "/instructions.md ===")
	idxNotes := strings.Index(start, "/notes/index.md ===")
	idxTasks := strings.Index(start, "/tasks/index.md ===")
	idxMsgs := strings.Index(start, "/messages.md ===")
	if !(idxIns > 0 && idxIns < idxNotes && idxNotes < idxTasks && idxTasks < idxMsgs) {
		t.Fatalf("unexpected inline order: ins=%d notes=%d tasks=%d msgs=%d", idxIns, idxNotes, idxTasks, idxMsgs)
	}

	// 2) Per-file safety cap (>8 KiB): oversized instructions.md is omitted and listed for Read while others stay inlined.
	writeMem("instructions.md", "# Huge\n"+strings.Repeat("x", sessionStartInlineMaxFileBytes+512)+"\n")
	startBigFile := sp.sessionStart()
	if !strings.Contains(startBigFile, "Not inlined (read on demand):") || !strings.Contains(startBigFile, "instructions.md.") {
		t.Fatalf("oversized instructions.md must be listed as not inlined:\n%s", startBigFile)
	}
	if strings.Contains(startBigFile, strings.Repeat("x", 100)) {
		t.Fatalf("oversized instructions.md body must not be inlined")
	}
	if !strings.Contains(startBigFile, "arch.md: system design") {
		t.Fatalf("smaller sibling files must still be inlined:\n%s", startBigFile)
	}

	// 3) Total safety cap (>40 KiB): once cumulative bytes exceed cap, a single
	// oversized monolithic messages.md that cannot fit even 1 complete entry falls back to Read,
	// while multi-entry messages.md tail-slices its newest complete entries inline.
	writeMem("instructions.md", "# Ins\n"+strings.Repeat("a", 18*1024))
	writeMem("notes/index.md", "# Notes\n"+strings.Repeat("b", 18*1024))
	writeMem("messages.md", "# Msgs\n"+strings.Repeat("c", 6*1024))
	startOverTotal := sp.sessionStart()
	if !strings.Contains(startOverTotal, "Not inlined (read on demand):") || !strings.Contains(startOverTotal, "messages.md.") {
		t.Fatalf("monolithic messages.md pushing total over 40 KiB must fall back to Read:\n%s", startOverTotal)
	}
	if strings.Contains(startOverTotal, strings.Repeat("c", 100)) {
		t.Fatalf("monolithic messages.md over remaining total cap must not be inlined")
	}
	if !strings.Contains(startOverTotal, "# Ins\n") || !strings.Contains(startOverTotal, "# Notes\n") {
		t.Fatalf("earlier files within 40 KiB cap must remain inlined")
	}

	// 4) End-marker collision is escaped cleanly and stripped by cleanColdSwitchUserMessage.
	writeMem("instructions.md", "# Ins\n"+sessionStartInlineEndMarker+"\nstill inside instructions\n")
	writeMem("notes/index.md", "# Notes\n- clean\n")
	writeMem("messages.md", "# Msgs\n- clean\n")
	startEsc := sp.sessionStart()
	combined := startEsc + "\n[calico] 1 new event\n\n#t1 · chat:main · chat · from you · 10:00\n  actual human question\n"
	cleaned := cleanColdSwitchUserMessage(combined, nil)
	if !strings.Contains(cleaned, "actual human question") {
		t.Fatalf("cleanColdSwitchUserMessage dropped real event: %q", cleaned)
	}
	if strings.Contains(cleaned, "still inside instructions") {
		t.Fatalf("cleanColdSwitchUserMessage leaked inlined memory past escaped marker: %q", cleaned)
	}
}

func TestWorkerGCRelaxedCapAndMemGuardPrimaryController(t *testing.T) {
	resetHistoryForTest(t)
	now := time.Now().UTC().Truncate(time.Second)
	mkTime := func(d time.Duration) *time.Time { ts := now.Add(-d); return &ts }

	if defaultWorkerGCMaxLivePerMachine != 12 || defaultWorkerGCCapIdle != 45*time.Minute {
		t.Fatalf("unexpected relaxed GC defaults: cap=%d capIdle=%v", defaultWorkerGCMaxLivePerMachine, defaultWorkerGCCapIdle)
	}

	local := &gcMockNode{}
	_, sp := newWorkerGCTestEnv(t, local, nil)
	addLocal := func(name, status string, idleMin int, sess string) {
		ws := "ws-" + name
		pid := ws + ":p1"
		local.panes = append(local.panes, gcMockPane{name: name, paneID: pid, wsID: ws, kind: "claude", status: status, sess: sess, screen: "> "})
		w := &Worker{Name: name, Kind: "claude", PaneID: pid, WorkspaceID: ws, CreatedBy: routerName, CreatedAt: now.Add(-60 * time.Minute), Status: status, Session: sess}
		if idleMin > 0 {
			w.IdleSince = mkTime(time.Duration(idleMin) * time.Minute)
		}
		sp.st.Workers[name] = w
	}
	// 8 live workers (above old cap=6) with 3 idle 20m-35m (above old 15m): normal GC must NOT thrash them.
	for i := 1; i <= 5; i++ {
		addLocal(fmt.Sprintf("work-%d", i), "working", 0, fmt.Sprintf("sw%d", i))
	}
	addLocal("rest-1", "idle", 35, "sr1")
	addLocal("rest-2", "idle", 25, "sr2")
	addLocal("rest-3", "idle", 20, "sr3")

	ctx := context.Background()
	live, answered, _ := sp.liveAgentsWithStatus(ctx)
	if got := sp.runWorkerGCSweep(ctx, live, answered, now); got != 0 {
		t.Fatalf("normal GC under relaxed 12/45m limits closed %d workers, want 0 (anti-thrash)", got)
	}

	// Physical memory pressure via mem_guard emergency GC (2m Warning) still reaps them immediately.
	if got := sp.runEmergencyWorkerGCSweep(ctx, live, answered, "", memWarnIdleLimit, "mem-warning", now); got != 3 {
		t.Fatalf("mem_guard emergency GC closed %d workers, want 3", got)
	}
}

func TestWatchdogActiveSignalsAndDeadlockSafety(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t0 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)

	newCase := func(t *testing.T, paneID, wsID, kind, screen string) (*Super, func(time.Time), func() []*Trigger) {
		t.Helper()
		var clockMu sync.Mutex
		curNow := t0
		setNow := func(ts time.Time) { clockMu.Lock(); curNow = ts; clockMu.Unlock() }
		_, sp, _ := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-act", paneID: paneID, wsID: wsID, kind: kind, status: "working", cwd: t.TempDir(), screen: screen},
		})
		sp.nowFn = func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return curNow }
		sp.st.Settings.StallMinutes = 12
		sp.st.Workers["wk-act"] = &Worker{
			Name: "wk-act", Kind: kind, Cwd: t.TempDir(), Task: "long job",
			Thread: mainThread, PaneID: paneID, WorkspaceID: wsID,
			CreatedBy: routerName, CreatedAt: t0, Status: workerStatusWorking,
		}
		sp.mu.Lock()
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-act"] = t0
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

	t.Run("active background shell or monitor suppresses 12m/30m noise but flags 60m deadlock", func(t *testing.T) {
		t.Parallel()
		screen := "Running integration monitor...\n❯ \n2 shells · ↓ to manage"
		sp, setNow, getWD := newCase(t, "w-wd-bg:p1", "w-wd-bg", "claude", screen)
		live := map[string]liveAgent{"wk-act": {Name: "wk-act", Pane: "w-wd-bg:p1", Kind: "claude", Status: "working"}}

		sp.watchdogAt(ctx, live, false, false, t0)
		for _, mins := range []int{12, 25, 45, 59} {
			ts := t0.Add(time.Duration(mins) * time.Minute)
			setNow(ts)
			sp.watchdogAt(ctx, live, false, false, ts)
			if got := len(getWD()); got != 0 {
				t.Fatalf("false watchdog alert at +%dm with active background shell (count=%d)", mins, got)
			}
		}
		// True deadlock ceiling (60m = 5×12m) still fires with diagnostic reason.
		ts60 := t0.Add(60 * time.Minute)
		setNow(ts60)
		sp.watchdogAt(ctx, live, false, false, ts60)
		wds := getWD()
		if len(wds) != 1 || !strings.Contains(wds[0].Text, "active background shell/monitor") {
			t.Fatalf("expected 60m deadlock alert mentioning background shell/monitor, got %+v", wds)
		}
	})

	t.Run("active local child process suppresses 12m/30m noise and flags 60m deadlock", func(t *testing.T) {
		t.Parallel()
		sp, setNow, getWD := newCase(t, "w-wd-child:p1", "w-wd-child", "codex", "Building workspace crates...")
		sp.watchdogLocalWorkFn = func(context.Context, string, string) bool { return true }
		live := map[string]liveAgent{"wk-act": {Name: "wk-act", Pane: "w-wd-child:p1", Kind: "codex", Status: "working"}}

		sp.watchdogAt(ctx, live, false, false, t0)
		for _, mins := range []int{12, 30, 55} {
			ts := t0.Add(time.Duration(mins) * time.Minute)
			setNow(ts)
			sp.watchdogAt(ctx, live, false, false, ts)
			if got := len(getWD()); got != 0 {
				t.Fatalf("false watchdog alert at +%dm with active child process (count=%d)", mins, got)
			}
		}
		ts60 := t0.Add(60 * time.Minute)
		setNow(ts60)
		sp.watchdogAt(ctx, live, false, false, ts60)
		wds := getWD()
		if len(wds) != 1 || !strings.Contains(wds[0].Text, "active child process") {
			t.Fatalf("expected 60m deadlock alert mentioning child process, got %+v", wds)
		}
	})

	t.Run("advancing bound transcript mtime resets stall clock while true hang still alerts at 12m", func(t *testing.T) {
		t.Parallel()
		sp, setNow, getWD := newCase(t, "w-wd-tx:p1", "w-wd-tx", "codex", "✻ Thinking… (12m · esc to interrupt)")
		txPath := filepath.Join(t.TempDir(), "tx.jsonl")
		if err := os.WriteFile(txPath, []byte(`{"type":"user","text":"go"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		mt0 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
		_ = os.Chtimes(txPath, mt0, mt0)
		claimTranscript(txPath, "w-wd-tx:p1")
		t.Cleanup(func() {
			claimed.Lock()
			delete(claimed.m, txPath)
			claimed.Unlock()
		})
		live := map[string]liveAgent{"wk-act": {Name: "wk-act", Pane: "w-wd-tx:p1", Kind: "codex", Status: "working"}}

		sp.watchdogAt(ctx, live, false, false, t0)
		// At +10m, transcript advances -> resets stall clock.
		mt1 := mt0.Add(10 * time.Minute)
		_ = os.Chtimes(txPath, mt1, mt1)
		setNow(t0.Add(10 * time.Minute))
		sp.watchdogAt(ctx, live, false, false, t0.Add(10*time.Minute))

		// At +15m (only 5m since transcript write): must stay quiet.
		setNow(t0.Add(15 * time.Minute))
		sp.watchdogAt(ctx, live, false, false, t0.Add(15*time.Minute))
		if got := len(getWD()); got != 0 {
			t.Fatalf("false alert at +5m after transcript output stream progress (count=%d)", got)
		}

		// At +22m (12m since last transcript write, no bg/child work): genuine stall fires!
		setNow(t0.Add(22 * time.Minute))
		sp.watchdogAt(ctx, live, false, false, t0.Add(22*time.Minute))
		if got := len(getWD()); got != 1 {
			t.Fatalf("expected stall alert 12m after transcript stopped writing, got %d", got)
		}
	})
}

func TestACPBridgeLargeFramesAndMultimodalImages(t *testing.T) {
	t.Parallel()

	t.Run("extractOversizeRPCMeta handles response, server request, and notification prefixes", func(t *testing.T) {
		t.Parallel()
		id1, m1 := extractOversizeRPCMeta([]byte(`{"jsonrpc":"2.0","id":42,"result":{"huge":"aaaa`))
		if string(id1) != "42" || m1 != "" {
			t.Fatalf("response meta = (%q, %q), want (42, '')", string(id1), m1)
		}
		id2, m2 := extractOversizeRPCMeta([]byte(`{"jsonrpc":"2.0","params":{"nested":{"id":999}},"method":"session/request_permission","id":7,"extra":"bbb`))
		if string(id2) != "7" || m2 != "session/request_permission" {
			t.Fatalf("request meta = (%q, %q), want (7, session/request_permission)", string(id2), m2)
		}
		id3, m3 := extractOversizeRPCMeta([]byte(`{"jsonrpc":"2.0","method":"session/update","params":{"blob":"ccc`))
		if len(id3) != 0 || m3 != "session/update" {
			t.Fatalf("notification meta = (%q, %q), want ('', session/update)", string(id3), m3)
		}
	})

	t.Run("3 MiB frame (>=2 MiB) reads intact without dropping", func(t *testing.T) {
		t.Parallel()
		payload := strings.Repeat("x", 3*1024*1024)
		frame := `{"jsonrpc":"2.0","id":1,"result":{"text":"` + payload + `"}}` + "\n"
		r := bufio.NewReaderSize(strings.NewReader(frame), acpReadBufBytes)
		got, head, total, over, err := readACPLineWithMeta(r, acpMaxFrameBytes)
		if err != nil || over || len(head) != 0 || total != len(frame) || len(got) != len(frame) {
			t.Fatalf("3 MiB frame failed: len=%d total=%d over=%v err=%v", len(got), total, over, err)
		}
	})

	t.Run("oversize response fails callACP fast and oversize server request replies with error", func(t *testing.T) {
		t.Parallel()
		if _, err := exec.LookPath("python3"); err != nil {
			t.Skip("python3 not installed")
		}
		dir := t.TempDir()
		bin := filepath.Join(dir, "mock-oversize")
		script := `#!/usr/bin/env python3
import json, sys
for raw in sys.stdin:
    m = json.loads(raw)
    method = m.get("method")
    mid = m.get("id")
    if method == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":1,"agentCapabilities":{}}}), flush=True)
    elif method == "session/new":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"sessionId":"sid-over"}}), flush=True)
    elif method == "session/prompt":
        txt = m["params"]["prompt"][0]["text"]
        if txt == "huge-resp":
            # Exceed test maxFrameBytes (4096) in JSON-RPC response -> bridge must fail fast instead of hanging!
            print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"blob":"A"*8192}}), flush=True)
        elif txt == "huge-req":
            # Oversize server request -> bridge must reply with JSON-RPC error so server continues.
            print(json.dumps({"jsonrpc":"2.0","id":99,"method":"session/request_permission","params":{"blob":"B"*8192}}), flush=True)
            reply = json.loads(sys.stdin.readline())
            assert reply["id"] == 99 and "error" in reply
            print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sid-over","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"recovered-after-oversize"}}}}), flush=True)
            print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"stopReason":"end_turn"}}), flush=True)
`
		if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		b := &acpBridge{
			provider:      cursorProvider{},
			cfg:           acpBridgeConfig{Bin: bin, Cwd: dir, CalicoHome: filepath.Join(dir, ".calico")},
			transcriptDir: filepath.Join(dir, "tx"),
			stdin:         strings.NewReader("huge-resp\nhuge-req\n"),
			stdout:        &out,
			stderr:        &out,
			maxFrameBytes: 4096,
		}
		if err := b.run(ctx); err != nil {
			t.Fatalf("bridge run failed: %v\n%s", err, out.String())
		}
		gotOut := out.String()
		if !strings.Contains(gotOut, "ACP frame exceeded 4096 bytes") || !strings.Contains(gotOut, "recovered-after-oversize") {
			t.Fatalf("unexpected bridge output:\n%s", gotOut)
		}
	})

	t.Run("bidirectional multimodal image passthrough and boundary validation", func(t *testing.T) {
		t.Parallel()
		if _, err := exec.LookPath("python3"); err != nil {
			t.Skip("python3 not installed")
		}
		dir := t.TempDir()
		calicoHome := filepath.Join(dir, ".calico")
		imgDir := filepath.Join(calicoHome, "images")
		if err := os.MkdirAll(imgDir, 0o700); err != nil {
			t.Fatal(err)
		}
		pngData := makeTinyPNGBytes(t)
		img1 := filepath.Join(imgDir, "a1b2c3.png")
		img2 := filepath.Join(dir, "diagram.png")
		fakeImg := filepath.Join(dir, "not-an-image.png")
		if err := os.WriteFile(img1, pngData, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(img2, pngData, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fakeImg, []byte("plain text masquerading as png"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Unit check: supportsImage=false returns text-only; supportsImage=true attaches only valid images.
		promptText := "Inspect [image:~/.calico/images/a1b2c3.png] and ![d](diagram.png)\n\n附件：\n" + fakeImg + "\n"
		textOnly := buildACPPromptBlocks(promptText, dir, dir, calicoHome, false)
		if len(textOnly) != 1 || textOnly[0]["type"] != "text" {
			t.Fatalf("textOnly blocks = %+v, want 1 text block", textOnly)
		}
		mm := buildACPPromptBlocks(promptText, dir, dir, calicoHome, true)
		if len(mm) != 3 {
			t.Fatalf("multimodal blocks len = %d, want 3 (1 text + 2 valid PNGs, excluding fake PNG)", len(mm))
		}
		for i := 1; i <= 2; i++ {
			if mm[i]["type"] != "image" || mm[i]["mimeType"] != "image/png" || mm[i]["data"] != base64.StdEncoding.EncodeToString(pngData) {
				t.Fatalf("block[%d] mismatch: %+v", i, mm[i])
			}
		}

		// E2E ACP run: outbound image blocks delivered to server, inbound image chunk persisted to CalicoHome/images.
		bin := filepath.Join(dir, "mock-mm")
		b64PNG := base64.StdEncoding.EncodeToString(pngData)
		script := fmt.Sprintf(`#!/usr/bin/env python3
import json, sys
for raw in sys.stdin:
    m = json.loads(raw)
    method = m.get("method")
    mid = m.get("id")
    if method == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":1,"agentCapabilities":{"promptCapabilities":{"image":True}}}}), flush=True)
    elif method == "session/new":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"sessionId":"sid-mm"}}), flush=True)
    elif method == "session/prompt":
        blocks = m["params"]["prompt"]
        assert len(blocks) == 2 and blocks[0]["type"] == "text" and blocks[1]["type"] == "image" and blocks[1]["mimeType"] == "image/png", f"unexpected blocks: {blocks}"
        print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sid-mm","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"image","mimeType":"image/png","data":"%s"}}}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"stopReason":"end_turn"}}), flush=True)
`, b64PNG)
		if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		txDir := filepath.Join(calicoHome, "transcripts", "cursor")
		b := &acpBridge{
			provider:      cursorProvider{},
			cfg:           acpBridgeConfig{Bin: bin, Cwd: dir, CalicoHome: calicoHome},
			transcriptDir: txDir,
			stdin:         strings.NewReader("Check [image:~/.calico/images/a1b2c3.png]\n"),
			stdout:        &out,
			stderr:        &out,
		}
		if err := b.run(ctx); err != nil {
			t.Fatalf("multimodal bridge run failed: %v\n%s", err, out.String())
		}
		if !strings.Contains(out.String(), "[image:") || !strings.Contains(out.String(), ".png]") {
			t.Fatalf("expected inbound image token in output, got:\n%s", out.String())
		}
		txRaw, err := os.ReadFile(filepath.Join(txDir, "sid-mm.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(txRaw), `"type":"assistant_chunk"`) || !strings.Contains(string(txRaw), ".png]") {
			t.Fatalf("inbound image token missing from transcript:\n%s", string(txRaw))
		}
	})
}

func TestCursorDoubaoEffortUnlockAndPerEngineDefaults(t *testing.T) {
	t.Parallel()

	// 1) Doubao & Cursor effort unlock without hard downgrades.
	if got := fallbackRouterEffort("doubao", "Auto", "max"); got != "max" {
		t.Fatalf("fallbackRouterEffort(doubao, max) = %q, want max", got)
	}
	if got := fallbackRouterEffort("doubao", "Auto", "xhigh"); got != "xhigh" {
		t.Fatalf("fallbackRouterEffort(doubao, xhigh) = %q, want xhigh", got)
	}
	if got := fallbackRouterEffort("cursor", "composer-2.5", "high"); got != "high" {
		t.Fatalf("fallbackRouterEffort(cursor, high) = %q, want high", got)
	}
	if got := fallbackRouterEffort("cursor", "claude-opus-4-8[context=1m,effort=high,fast=false]", "max"); got != "" {
		t.Fatalf("fallbackRouterEffort(cursor baked effort) = %q, want empty", got)
	}

	// 2) Per-engine default effort configuration via Settings PATCH + launch resolution.
	sp, _, call := newPendingTestEnv(t)
	badRec := call(http.MethodPatch, "/api/super/settings", map[string]any{
		"engine_default_efforts": map[string]string{"cursor": "bad effort!"},
	})
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid engine_default_efforts expected 400, got %d: %s", badRec.Code, badRec.Body.String())
	}
	okRec := call(http.MethodPatch, "/api/super/settings", map[string]any{
		"router_kind":   "cursor",
		"router_model":  "composer-2.5",
		"router_effort": "",
		"worker_kind":   "doubao",
		"worker_model":  "Auto",
		"worker_effort": "",
		"engine_default_efforts": map[string]string{
			"cursor-agent": "high",
			"doubao":       "max",
		},
	})
	if okRec.Code != http.StatusOK {
		t.Fatalf("PATCH engine_default_efforts failed: %d %s", okRec.Code, okRec.Body.String())
	}
	sp.mu.Lock()
	gotDefs := sp.st.Settings.EngineDefaultEfforts
	routerArgs := sp.routerArgsLocked()
	launch := routerLaunchOf(sp.st.Settings)
	sp.mu.Unlock()

	if !reflect.DeepEqual(gotDefs, map[string]string{"cursor": "high", "doubao": "max"}) {
		t.Fatalf("canonicalized EngineDefaultEfforts = %#v, want {cursor:high, doubao:max}", gotDefs)
	}
	if !strings.Contains(strings.Join(routerArgs, " "), "--effort high") || launch.Effort != "high" {
		t.Fatalf("cursor router did not apply per-engine default effort: args=%v launch=%+v", routerArgs, launch)
	}
	// ROUTER.md reflects resolved worker default effort ("max") for doubao.
	docRaw, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(docRaw), "kind doubao") || !strings.Contains(string(docRaw), "effort max") {
		t.Fatalf("ROUTER.md missing per-engine worker default effort:\n%s", string(docRaw))
	}
	// Explicit effort still overrides per-engine default.
	if got := resolveEngineEffort("doubao", "Auto", "low", gotDefs); got != "low" {
		t.Fatalf("explicit effort did not override per-engine default: %q", got)
	}
	// Baked-effort Cursor model suppresses independent effort even with per-engine default configured.
	if got := resolveEngineEffort("cursor", "claude-opus-4-8[context=1m,effort=medium]", "", gotDefs); got != "" {
		t.Fatalf("baked-effort Cursor model should omit independent effort, got %q", got)
	}

	// 3) Cursor ACP bridge applies RequestedEffort via session/set_config_option without passing --effort on CLI argv.
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "mock-cursor-effort")
	script := `#!/usr/bin/env python3
import json, sys
assert "--effort" not in sys.argv[1:], f"cursor-agent CLI must never receive --effort: {sys.argv}"
effort = "medium"
for raw in sys.stdin:
    m = json.loads(raw)
    method = m.get("method")
    mid = m.get("id")
    if method == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":1,"agentCapabilities":{}}}), flush=True)
    elif method == "session/new":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"sessionId":"cur-eff-1","configOptions":[
            {"id":"reasoning_effort","category":"thought_level","currentValue":effort,"options":[{"value":"low","name":"Low"},{"value":"medium","name":"Medium"},{"value":"high","name":"High"}]}
        ]}}), flush=True)
    elif method == "session/set_config_option":
        assert m["params"]["configId"] == "reasoning_effort" and m["params"]["value"] == "high"
        effort = "high"
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"configOptions":[{"id":"reasoning_effort","category":"thought_level","currentValue":"high"}]}}), flush=True)
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b := &acpBridge{
		provider:      cursorProvider{},
		cfg:           acpBridgeConfig{Bin: bin, Cwd: dir, Model: "composer-2.5", Effort: "high"},
		transcriptDir: filepath.Join(dir, "tx"),
		stdin:         strings.NewReader(""),
		stdout:        &out,
		stderr:        &out,
	}
	if err := b.run(ctx); err != nil {
		t.Fatalf("cursor ACP effort run failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "composer-2.5 · high") {
		t.Fatalf("cursor banner missing applied effort:\n%s", out.String())
	}
}

func TestWorkerInitDeterministicQuotaExhaustedMetadata(t *testing.T) {
	t.Parallel()

	// 1) Detector matches deterministic init quota exhaustion and ignores transient bursts / negations / task echo.
	if msg, reset, ok := detectWorkerStartupQuotaScreen("API Error: 429 You've hit your usage limit · resets 14:00 UTC\n", cliAuthDetectOptions{}); !ok || msg == "" || reset.Text == "" {
		t.Fatalf("expected startup quota match with reset hint, got ok=%v msg=%q reset=%+v", ok, msg, reset)
	}
	if _, _, ok := detectWorkerStartupQuotaScreen("API Error: 429 rate limit exceeded, too many requests per minute\n", cliAuthDetectOptions{}); ok {
		t.Fatal("transient per-minute rate burst must not classify as deterministic quota exhaustion")
	}
	if _, _, ok := detectWorkerStartupQuotaScreen("Task: verify API Error: 429 insufficient_quota handling\n", cliAuthDetectOptions{IgnoreSpans: []string{"verify API Error: 429 insufficient_quota handling"}}); ok {
		t.Fatal("task brief echo must not trigger startup quota exhaustion")
	}

	// 2) Startup watchdog detects deterministic quota exhaustion on a starting worker and emits structured metadata.
	t0 := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	curNow := t0
	setNow := func(ts time.Time) { clockMu.Lock(); curNow = ts; clockMu.Unlock() }

	_, sp, _ := newWorkerErrTestEnv(t, []workerErrMockPane{
		{
			name:   "wk-init-quota",
			paneID: "w1:p1",
			wsID:   "w1",
			kind:   "claude",
			status: "idle",
			cwd:    t.TempDir(),
			screen: "API Error: 429 You've hit your usage limit (resets 18:00 UTC)\n",
		},
	})
	sp.nowFn = func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return curNow }
	sp.workerStartupSoftTimeout = 5 * time.Second
	sp.workerStartupHardTimeout = 30 * time.Second
	sp.st.Workers["wk-init-quota"] = &Worker{
		Name: "wk-init-quota", Kind: "claude", Cwd: t.TempDir(), Task: "run checks",
		Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1",
		CreatedBy: routerName, CreatedAt: t0, Status: workerStatusStarting,
	}
	live := map[string]liveAgent{}
	ctx := context.Background()

	// Poll 1 (past soft timeout): records pending confirmation.
	setNow(t0.Add(6 * time.Second))
	sp.watchdogAt(ctx, live, false, false, t0.Add(6*time.Second))
	if sp.st.Workers["wk-init-quota"].Ended {
		t.Fatal("single startup quota poll must wait for confirmation")
	}
	// Poll 2 (+3s): confirms and fails fast well before the 30s hard timeout, carrying structured metadata.
	setNow(t0.Add(9 * time.Second))
	sp.watchdogAt(ctx, live, false, false, t0.Add(9*time.Second))

	sp.mu.Lock()
	w := sp.st.Workers["wk-init-quota"]
	var quotaTrig *Trigger
	for _, tr := range sp.st.Triggers {
		if tr.From == "wk-init-quota" && tr.Source == "worker" {
			quotaTrig = tr
		}
	}
	sp.mu.Unlock()

	if !w.Ended || !strings.Contains(w.LastError, "额度已耗尽（初始化期）") {
		t.Fatalf("starting worker not ended with init quota error: ended=%v err=%q", w.Ended, w.LastError)
	}
	if quotaTrig == nil {
		t.Fatal("expected worker error trigger for init quota exhaustion")
	}
	for k, want := range map[string]string{
		"quota_exhausted": "true",
		"error_kind":      "quota_exhausted",
		"non_retryable":   "true",
		"phase":           "init",
		"engine":          "claude",
	} {
		if got := quotaTrig.Meta[k]; got != want {
			t.Fatalf("trigger.Meta[%q] = %q, want %q (meta=%+v)", k, got, want, quotaTrig.Meta)
		}
	}
	if quotaTrig.Meta["reset_hint"] == "" {
		t.Fatalf("expected non-empty reset_hint in trigger.Meta: %+v", quotaTrig.Meta)
	}

	// 3) WorkerQuotaExhaustedError formats cleanly and supports errors.As.
	qErr := &WorkerQuotaExhaustedError{
		Kind:      "codex",
		Reason:    "429 insufficient_quota",
		ResetHint: quotaResetHint{Text: "18:00 UTC"},
		Phase:     "init",
	}
	var target *WorkerQuotaExhaustedError
	if !errors.As(qErr, &target) || !strings.Contains(qErr.Error(), "18:00 UTC") {
		t.Fatalf("WorkerQuotaExhaustedError mismatch: %q", qErr.Error())
	}
}

// Keep unused-import-free sanity check for httptest (used for /api/models check).
func TestListModelsAppliesConfiguredEngineDefaultEffort(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	srv := sp.s
	sp.mu.Lock()
	sp.st.Settings.EngineDefaultEfforts = map[string]string{"cursor": "high"}
	sp.mu.Unlock()

	modelCache.Lock()
	prev, hadPrev := modelCache.m["cursor"]
	modelCache.m["cursor"] = modelMark{
		at: time.Now(),
		info: &ModelInfo{
			Kind:    "cursor",
			Default: "composer-2.5",
			Models:  []ModelOpt{{ID: "composer-2.5", Label: "Composer 2.5"}},
			Efforts: append([]string(nil), allEfforts...),
		},
	}
	modelCache.Unlock()
	t.Cleanup(func() {
		modelCache.Lock()
		if hadPrev {
			modelCache.m["cursor"] = prev
		} else {
			delete(modelCache.m, "cursor")
		}
		modelCache.Unlock()
	})

	req := httptest.NewRequest(http.MethodGet, "/api/models?kind=cursor", nil)
	rec := httptest.NewRecorder()
	srv.listModels(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET /api/models?kind=cursor = %d: %s", rec.Code, rec.Body.String())
	}
	var got ModelInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.DefaultEffort != "high" {
		t.Fatalf("listModels cursor DefaultEffort = %q, want high", got.DefaultEffort)
	}
	// Cached entry itself must remain unmutated.
	modelCache.Lock()
	cachedDef := modelCache.m["cursor"].info.DefaultEffort
	modelCache.Unlock()
	if cachedDef != "" {
		t.Fatalf("modelCache entry was mutated: DefaultEffort=%q", cachedDef)
	}
}
