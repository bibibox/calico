package calico

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func writeAgyTestTranscript(t *testing.T, home, sid string, lines []map[string]any) string {
	t.Helper()
	logDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", sid, ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatalf("mkdir agy log dir: %v", err)
	}
	path := filepath.Join(logDir, "transcript.jsonl")
	var b strings.Builder
	for _, rec := range lines {
		raw, err := json.Marshal(rec)
		if err != nil {
			t.Fatalf("marshal agy line: %v", err)
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatalf("write agy transcript: %v", err)
	}
	return path
}

func writeACPTestTranscript(t *testing.T, sp *Super, kind, sid, paneID string, lines []map[string]any) string {
	t.Helper()
	dir := filepath.Join(sp.dir, "transcripts", kind)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir acp dir: %v", err)
	}
	path := filepath.Join(dir, sid+".jsonl")
	var b strings.Builder
	for _, rec := range lines {
		raw, err := json.Marshal(rec)
		if err != nil {
			t.Fatalf("marshal acp line: %v", err)
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatalf("write acp transcript: %v", err)
	}
	if paneID != "" {
		if err := writeACPPaneMeta(dir, acpPaneMeta{
			PaneID: paneID, SessionID: sid, Path: path, Cwd: sp.routerDir(),
		}); err != nil {
			t.Fatalf("writeACPPaneMeta: %v", err)
		}
	}
	return path
}

func TestAutoQuotaFallbackColdSwitchPickupInjectsTailAndClearsOnce(t *testing.T) {
	screenQuota := "reply with calico reply if needed.\nThird-party quota reached. Please switch to Gemini models.\nResets in 2h 15m.\n❯ \n"
	srv, sp, mock, _ := newQuotaFallbackTestEnv(t, screenQuota)

	sid := "agy-quota-pickup-001"
	mock.mu.Lock()
	mock.panes[0].session = sid
	mock.mu.Unlock()

	sp.mu.Lock()
	sp.st.Settings.RouterKind = "antigravity"
	sp.st.Settings.RouterModel = "claude-opus-4-6-thinking"
	sp.st.Settings.RouterFallbackKind = "antigravity"
	sp.st.Settings.RouterFallbackModel = "gemini-4-neon-medium"
	tBlocked := sp.ingestLocked("chat", mainThread, "you", "帮我继续整理发布说明", "", "", "e-blocked")
	tBlocked.Status = "delivered"
	tBlocked.Targets = nil
	sp.routerTurnTriggers = []string{tBlocked.ID}
	sp.routerAskedAt = time.Now().Add(-10 * time.Second)
	sp.mu.Unlock()

	logPath := writeAgyTestTranscript(t, srv.home, sid, []map[string]any{
		{
			"type":    "USER_INPUT",
			"content": "<USER_REQUEST>\n[calico] Session start. If ROUTER.md is not already loaded in your project instructions, read ROUTER.md.\nThere are no open tasks.\n\n[calico] 1 new event · ctx 12%\n\n#t900 · chat:main · chat · from you · entry e900 · 14:00\n  把灰度发布的超时从 30s 提到 90s，并顺手核对配置\n</USER_REQUEST>",
		},
		{
			"type":     "PLANNER_RESPONSE",
			"thinking": "internal hidden chain-of-thought that must never leak into pickup",
			"content":  "已核对灰度配置：确认把发布超时调至 90s（尚未落盘到 memory/tasks/release.md）。",
			"tool_calls": []map[string]any{
				{"name": "run_command", "args": map[string]any{"CommandLine": "env | grep SECRET"}},
			},
		},
		{
			"type":    "GENERIC",
			"content": "RAW_TOOL_STDOUT_SHOULD_NOT_LEAK=1",
		},
		{
			"type":    "USER_INPUT",
			"content": "[calico] 1 new event · ctx 28%\n\n#t901 · chat:main · worker · from wk-bench · 14:05\n  [approval_token: apv_secret_999 — valid for one confirmed external send]\n  基准脚本已跑通，建议在发版说明里注明回滚命令；Bearer sk-live-secret1234567890\n",
		},
		{
			"type":    "PLANNER_RESPONSE",
			"content": "收到 wk-bench 报告，下一步把 90s 超时与回滚步骤补进 memory/tasks/release.md。",
		},
		{
			"type":    "USER_INPUT",
			"content": fmt.Sprintf("[calico] 1 new event · ctx 35%%\n\n#%s · chat:main · chat · from you · entry e-blocked · 14:08\n  帮我继续整理发布说明\n", tBlocked.ID),
		},
		{
			"type":    "ERROR_MESSAGE",
			"content": "Third-party quota reached. Please switch to Gemini models.",
		},
	})

	// 1) Primary hits 0 quota -> executeAutoQuotaFallback archives session as unflushed & arms pickup.
	sp.routerSettled(context.Background(), "w1:p1")
	waitRouterLaunchSettled(t, sp)

	sp.mu.Lock()
	prevPtr := sp.routerPrevUnflushed
	sp.mu.Unlock()
	if prevPtr == nil || prevPtr.Reason != routerUnflushedReasonQuotaSwitch || prevPtr.Session != sid || prevPtr.Transcript != logPath || prevPtr.HistoryRef == "" {
		t.Fatalf("routerPrevUnflushed = %+v, want reason=%q session=%q transcript=%q and history ref", prevPtr, routerUnflushedReasonQuotaSwitch, sid, logPath)
	}

	// Verify archived Ended record carries Unflushed=true and Reason="quota_switch" for Dream prioritization.
	history.Lock()
	var archived *Ended
	for _, h := range history.list {
		if h != nil && h.Session == sid && h.Name == routerName {
			cp := *h
			archived = &cp
			break
		}
	}
	history.Unlock()
	if archived == nil || !archived.Unflushed || archived.Reason != routerUnflushedReasonQuotaSwitch {
		t.Fatalf("archived Ended = %+v, want Unflushed=true Reason=%q", archived, routerUnflushedReasonQuotaSwitch)
	}

	// 2) Next tick delivers the re-queued blocked trigger to the freshly started fallback router.
	mock.setPane(routerName, "idle", "❯ \n")
	sp.mu.Lock()
	sp.routerFresh = true
	sp.mu.Unlock()
	sp.tick(context.Background())

	if mock.promptCount() != 1 {
		t.Fatalf("fallback router should receive 1 initial prompt, got %d", mock.promptCount())
	}
	_, firstPrompt := mock.lastPrompt()
	for _, want := range []string{
		"cold-switched due to quota exhaustion without a memory handover",
		"record them into",
		prevPtr.HistoryRef,
		"session " + sid,
		"transcript: " + logPath,
		coldSwitchTailStartMarker,
		coldSwitchTailEndMarker,
		"#t900",
		"把灰度发布的超时从 30s 提到 90s",
		"尚未落盘到 memory/tasks/release.md",
		"#t901",
		"wk-bench",
		"把 90s 超时与回滚步骤补进 memory/tasks/release.md",
		"帮我继续整理发布说明",
	} {
		if !strings.Contains(firstPrompt, want) {
			t.Fatalf("first fallback prompt missing %q:\n%s", want, firstPrompt)
		}
	}

	// Verify tail excerpt denoising, blocked-trigger dedup, and secret redaction.
	tailStart := strings.Index(firstPrompt, coldSwitchTailStartMarker)
	tailEnd := strings.Index(firstPrompt, coldSwitchTailEndMarker) + len(coldSwitchTailEndMarker) + 1
	tailBlock := firstPrompt[tailStart:tailEnd]
	if len(tailBlock) > coldSwitchTailMaxBytes {
		t.Fatalf("tail block len=%d exceeds cap %d", len(tailBlock), coldSwitchTailMaxBytes)
	}
	for _, forbidden := range []string{
		"internal hidden chain-of-thought",
		"RAW_TOOL_STDOUT_SHOULD_NOT_LEAK",
		"apv_secret_999",
		"sk-live-secret1234567890",
		"Third-party quota reached",
		"[calico] Session start.",
		"#" + tBlocked.ID,
	} {
		if strings.Contains(tailBlock, forbidden) {
			t.Fatalf("tail block must not contain %q:\n%s", forbidden, tailBlock)
		}
	}
	if !strings.Contains(tailBlock, "[REDACTED]") {
		t.Fatalf("expected bearer secret to be redacted in tail block:\n%s", tailBlock)
	}

	// 3) One-shot consumption: cleared immediately after Turn 1 delivery and never leaks into Turn 2.
	sp.mu.Lock()
	afterPtr := sp.routerPrevUnflushed
	sp.resetRouterTurnStateLocked()
	sp.mu.Unlock()
	if afterPtr != nil {
		t.Fatalf("routerPrevUnflushed must be cleared after first fallback delivery, got %+v", afterPtr)
	}
	if laterStart := sp.sessionStart(); strings.Contains(laterStart, coldSwitchTailStartMarker) || strings.Contains(laterStart, "cold-switched due to quota") {
		t.Fatalf("subsequent sessionStart must not leak cleared cold-switch pickup:\n%s", laterStart)
	}

	sp.Ingest("chat", mainThread, "you", "下一轮普通追问", "", "", "e-turn-2")
	sp.tick(context.Background())
	if mock.promptCount() != 2 {
		t.Fatalf("expected second turn prompt, got count=%d", mock.promptCount())
	}
	_, secondPrompt := mock.lastPrompt()
	if strings.Contains(secondPrompt, coldSwitchTailStartMarker) || strings.Contains(secondPrompt, "cold-switched due to quota") {
		t.Fatalf("turn 2 prompt must not repeat cold-switch pickup:\n%s", secondPrompt)
	}
}

func TestQuotaRecoveryCardManualSwitchReusesColdSwitchPickup(t *testing.T) {
	t.Run("one-click recovery card reuses pickup even after exhausted pane exits", func(t *testing.T) {
		screen := "reply with calico reply if needed.\nThird-party quota reached.\n❯ \n"
		srv, sp, mock, _ := newQuotaFallbackTestEnv(t, screen)

		sid := "agy-card-pickup-002"
		logPath := writeAgyTestTranscript(t, srv.home, sid, []map[string]any{
			{
				"type":    "USER_INPUT",
				"content": "[calico] 1 new event\n\n#t800 · chat:main · chat · from you · entry e800 · 10:15\n  先记一下：主库迁移窗口改到周六凌晨 2 点\n",
			},
			{
				"type":    "PLANNER_RESPONSE",
				"content": "明白，周六凌晨 2 点执行迁移，待会补录到 notes/ops.md。",
			},
		})

		mock.mu.Lock()
		mock.panes[0].session = sid
		mock.mu.Unlock()

		sp.mu.Lock()
		sp.st.Settings.RouterKind = "antigravity"
		sp.st.Settings.RouterModel = "claude-opus-4-6-thinking"
		sp.setRouterCanonicalLocked(&routerCanonicalState{
			PaneID:  "w1:p1",
			Kind:    "agy",
			Session: sid,
		})
		trig := sp.ingestLocked("chat", mainThread, "you", "继续把迁移 checklist 补齐", "", "", "e-card-blocked")
		trig.Status = "delivered"
		trig.Targets = nil
		sp.routerTurnTriggers = []string{trig.ID}
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.mu.Unlock()

		// Primary hits 0 quota with no auto-fallback -> posts recovery card.
		sp.routerSettled(context.Background(), "w1:p1")

		sp.mu.Lock()
		var card *Entry
		for _, e := range sp.st.Entries {
			if e.Role == "calico" && e.Tone == "quota-switch" {
				card = e
			}
		}
		sp.mu.Unlock()
		if card == nil || len(card.SwitchOptions) == 0 {
			t.Fatalf("expected quota-switch recovery card, got %+v", card)
		}

		// Simulate the exhausted router pane exiting before the human clicks the card.
		mock.mu.Lock()
		mock.panes = nil
		mock.mu.Unlock()

		rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/recover",
			`{"entry_id":"`+card.ID+`","option_index":0}`)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("recover status = %d body=%s", rec.Code, rec.Body.String())
		}
		waitRouterLaunchSettled(t, sp)

		sp.mu.Lock()
		prevPtr := sp.routerPrevUnflushed
		sp.mu.Unlock()
		if prevPtr == nil || prevPtr.Reason != routerUnflushedReasonQuotaSwitch || prevPtr.Session != sid || prevPtr.Transcript != logPath {
			t.Fatalf("manual recovery card must arm unified pickup via canonical fallback: got %+v", prevPtr)
		}

		// Fresh chosen model boots and consumes the pickup once.
		mock.mu.Lock()
		mock.panes = []workerErrMockPane{{
			name: routerName, paneID: "w2:p1", wsID: "w2", kind: "agy", status: "idle",
			cwd: sp.routerDir(), screen: "❯ \n",
		}}
		mock.mu.Unlock()
		sp.mu.Lock()
		sp.routerFresh = true
		sp.mu.Unlock()
		sp.tick(context.Background())

		if mock.promptCount() != 1 {
			t.Fatalf("recovered router should receive 1 prompt, got %d", mock.promptCount())
		}
		_, firstPrompt := mock.lastPrompt()
		for _, want := range []string{
			"cold-switched due to quota exhaustion without a memory handover",
			coldSwitchTailStartMarker,
			"主库迁移窗口改到周六凌晨 2 点",
			"待会补录到 notes/ops.md",
			"继续把迁移 checklist 补齐",
		} {
			if !strings.Contains(firstPrompt, want) {
				t.Fatalf("recovered router first prompt missing %q:\n%s", want, firstPrompt)
			}
		}
		sp.mu.Lock()
		cleared := sp.routerPrevUnflushed == nil
		sp.mu.Unlock()
		if !cleared {
			t.Fatal("routerPrevUnflushed must be cleared after manual recovery card Turn 1 delivery")
		}
	})

	t.Run("topbar manual engine switch during quota error also arms unified pickup", func(t *testing.T) {
		screen := "reply with calico reply if needed.\nError: usage limit reached\n❯ \n"
		srv, sp, mock, _ := newQuotaFallbackTestEnv(t, screen)

		sid := "agy-topbar-quota-003"
		writeAgyTestTranscript(t, srv.home, sid, []map[string]any{
			{
				"type":    "USER_INPUT",
				"content": "[calico] 1 new event\n\n#t810 · chat:main · chat · from you · 11:00\n  把文档评审意见先暂存一下\n",
			},
			{
				"type":    "PLANNER_RESPONSE",
				"content": "已整理三条评审意见，待写入 notes/review.md。",
			},
		})
		mock.mu.Lock()
		mock.panes[0].session = sid
		mock.mu.Unlock()

		sp.mu.Lock()
		sp.st.Settings.RouterKind = "antigravity"
		sp.st.Settings.RouterModel = "claude-opus-4-6-thinking"
		sp.routerErr = classifyRouterError("antigravity", "usage limit reached", 0)
		sp.mu.Unlock()

		rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
			`{"kind":"codex","model":"gpt-5.4","confirm":true}`)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("engine switch status = %d body=%s", rec.Code, rec.Body.String())
		}
		waitRouterLaunchSettled(t, sp)

		start := sp.sessionStart()
		for _, want := range []string{
			"cold-switched due to quota exhaustion without a memory handover",
			coldSwitchTailStartMarker,
			"已整理三条评审意见，待写入 notes/review.md",
		} {
			if !strings.Contains(start, want) {
				t.Fatalf("topbar quota-switch sessionStart missing %q:\n%s", want, start)
			}
		}
	})
}

func TestColdSwitchTailTruncationAndRecursionGuards(t *testing.T) {
	t.Parallel()

	t.Run("enforces byte and message limits oldest-first with valid UTF-8", func(t *testing.T) {
		_, sp, _ := newWorkerErrTestEnv(t, nil)
		lines := make([]map[string]any, 0, 20)
		for i := 1; i <= 10; i++ {
			lines = append(lines,
				map[string]any{
					"type": "user",
					"text": fmt.Sprintf("[calico] 1 new event\n\n#t%d · chat:main · chat · from you\n  第%02d轮上下文：%s\n", i, i, strings.Repeat("需求细节", 90)),
				},
				map[string]any{
					"type": "assistant",
					"text": fmt.Sprintf("第%02d轮结论：%s", i, strings.Repeat("执行进展", 90)),
				},
			)
		}
		path := writeACPTestTranscript(t, sp, "cursor", "cur-trunc-1", "", lines)
		prev := &routerUnflushedPrev{
			Reason:     routerUnflushedReasonQuotaSwitch,
			Kind:       "cursor",
			Session:    "cur-trunc-1",
			Format:     "cursor",
			Transcript: path,
		}

		out := sp.coldSwitchTranscriptTail(prev, nil, coldSwitchTailMaxMessages, coldSwitchTailMaxBytes)
		if out == "" {
			t.Fatal("expected non-empty truncated tail")
		}
		if len(out) > coldSwitchTailMaxBytes {
			t.Fatalf("tail len = %d, exceeds hard cap %d", len(out), coldSwitchTailMaxBytes)
		}
		if !utf8.ValidString(out) {
			t.Fatalf("tail output contains invalid UTF-8:\n%q", out)
		}
		if !strings.Contains(out, "第10轮结论") {
			t.Fatalf("truncated tail must retain newest turn (10):\n%s", out)
		}
		if strings.Contains(out, "第01轮上下文") {
			t.Fatalf("truncated tail must drop oldest turns under cap:\n%s", out)
		}
		// Verify chronological order (older retained item precedes newer item).
		idx10In := strings.Index(out, "第10轮上下文")
		idx10Out := strings.Index(out, "第10轮结论")
		if idx10In >= 0 && idx10Out >= 0 && idx10In > idx10Out {
			t.Fatalf("tail items must be emitted oldest-first:\n%s", out)
		}
	})

	t.Run("single oversized multi-byte message clips safely under tight budget", func(t *testing.T) {
		_, sp, _ := newWorkerErrTestEnv(t, nil)
		huge := "核心结论：" + strings.Repeat("中文长段细节", 600) // >10 KB
		path := writeACPTestTranscript(t, sp, "cursor", "cur-huge-1", "", []map[string]any{
			{"type": "assistant", "text": huge},
		})
		prev := &routerUnflushedPrev{
			Reason:     routerUnflushedReasonQuotaSwitch,
			Kind:       "cursor",
			Session:    "cur-huge-1",
			Format:     "cursor",
			Transcript: path,
		}
		const tightCap = 512
		out := sp.coldSwitchTranscriptTail(prev, nil, 4, tightCap)
		if out == "" {
			t.Fatal("expected clipped single-message tail under tight cap")
		}
		if len(out) > tightCap {
			t.Fatalf("clipped tail len = %d, want <= %d", len(out), tightCap)
		}
		if !utf8.ValidString(out) {
			t.Fatal("clipped tail produced invalid UTF-8")
		}
		if !strings.Contains(out, "核心结论：") {
			t.Fatalf("clipped tail lost leading content:\n%s", out)
		}
	})

	t.Run("bounded disk read handles >1MiB transcripts and strips nested pickup blocks", func(t *testing.T) {
		_, sp, _ := newWorkerErrTestEnv(t, nil)
		lines := make([]map[string]any, 0, 80)
		bigPad := strings.Repeat("x", 20000)
		for i := 0; i < 65; i++ { // ~1.3 MiB of older history
			lines = append(lines, map[string]any{
				"type": "assistant",
				"text": fmt.Sprintf("OLD_PADDING_%02d_%s", i, bigPad),
			})
		}
		// Simulate a second cold switch whose Turn 1 prompt carried a previous pickup block.
		lines = append(lines,
			map[string]any{
				"type": "user",
				"text": "[calico] Session start. Read ROUTER.md.\n" +
					coldSwitchTailStartMarker + "\n- [Calico] STALE_NESTED_SESSION_1\n" + coldSwitchTailEndMarker + "\n\n" +
					"[calico] 1 new event\n\n#t50 · chat:main · chat · from you\n  SESSION_2_LIVE_TASK\n",
			},
			map[string]any{
				"type": "assistant",
				"text": "SESSION_2_FINAL_PROGRESS",
			},
		)
		path := writeACPTestTranscript(t, sp, "cursor", "cur-big-1", "", lines)
		prev := &routerUnflushedPrev{
			Reason:     routerUnflushedReasonQuotaSwitch,
			Kind:       "cursor",
			Session:    "cur-big-1",
			Format:     "cursor",
			Transcript: path,
		}
		out := sp.coldSwitchTranscriptTail(prev, nil, coldSwitchTailMaxMessages, coldSwitchTailMaxBytes)
		if !strings.Contains(out, "SESSION_2_LIVE_TASK") || !strings.Contains(out, "SESSION_2_FINAL_PROGRESS") {
			t.Fatalf("expected newest tail from >1MiB transcript:\n%s", out)
		}
		if strings.Contains(out, "STALE_NESTED_SESSION_1") || strings.Contains(out, "OLD_PADDING_00") {
			t.Fatalf("must strip nested pickup block and skip ancient >1MiB prefix:\n%s", out)
		}
	})
}

func TestColdSwitchPickupGracefulDegradationOnMissingOrEmptyArchive(t *testing.T) {
	t.Run("missing transcript and dead herdr degrade to hub conversation snapshot without blocking switch", func(t *testing.T) {
		_, sp, mock, _ := newQuotaFallbackTestEnv(t, "❯ \n")
		// Simulate unavailable live pane and missing transcript.
		mock.mu.Lock()
		mock.panes = nil
		mock.mu.Unlock()

		sp.mu.Lock()
		u1 := sp.addEntryLocked("user", mainThread, "离线兜底验证：切前先把测试数据口径对齐", "", "")
		u1.At = time.Now().Add(-3 * time.Minute)
		c1 := sp.addEntryLocked("calico", mainThread, "已确认口径：只统计主流程耗时。", "", "")
		c1.At = time.Now().Add(-2 * time.Minute)
		sp.mu.Unlock()

		histRef := sp.archiveRouterSessionBeforeSwitch(context.Background(), "Calico · 切至备用前的会话")
		if histRef != "" {
			t.Fatalf("expected empty histRef when no session exists, got %q", histRef)
		}

		start := sp.sessionStart()
		for _, want := range []string{
			"cold-switched due to quota exhaustion without a memory handover",
			unflushedSnapshotStartMarker,
			"离线兜底验证：切前先把测试数据口径对齐",
			"只统计主流程耗时",
			unflushedSnapshotEndMarker,
		} {
			if !strings.Contains(start, want) {
				t.Fatalf("hub-snapshot fallback sessionStart missing %q:\n%s", want, start)
			}
		}
		if strings.Contains(start, coldSwitchTailStartMarker) || strings.Contains(start, "transcript:") {
			t.Fatalf("missing transcript must not emit transcript tail markers or broken path:\n%s", start)
		}
	})

	t.Run("corrupt or empty transcript with no hub history emits clean pointer-only note or stays quiet", func(t *testing.T) {
		_, sp, _ := newWorkerErrTestEnv(t, nil)
		corruptPath := filepath.Join(sp.dir, "corrupt.jsonl")
		if err := os.WriteFile(corruptPath, []byte("{not valid json\n\x00\xff\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Case A: archive/session ref exists, transcript is corrupt, and hub has no entries -> pointer-only note, no empty excerpt markers.
		sp.mu.Lock()
		sp.routerPrevUnflushed = &routerUnflushedPrev{
			Reason:     routerUnflushedReasonQuotaSwitch,
			Kind:       "cursor",
			Session:    "cur-corrupt-1",
			Format:     "cursor",
			HistoryRef: "h:deadbeef01",
			Transcript: corruptPath,
		}
		sp.mu.Unlock()

		startWithRef := sp.sessionStart()
		if !strings.Contains(startWithRef, "history h:deadbeef01") || !strings.Contains(startWithRef, "cold-switched due to quota") {
			t.Fatalf("expected pointer-only quota notice when ref exists:\n%s", startWithRef)
		}
		if strings.Contains(startWithRef, coldSwitchTailStartMarker) || strings.Contains(startWithRef, unflushedSnapshotStartMarker) || strings.Contains(startWithRef, "context below") {
			t.Fatalf("must not emit empty excerpt markers or 'context below' when both transcript & hub are empty:\n%s", startWithRef)
		}

		// Case B: completely empty archive (no refs, no transcript, no hub entries) -> silent clean degradation.
		sp.mu.Lock()
		sp.routerPrevUnflushed = &routerUnflushedPrev{Reason: routerUnflushedReasonQuotaSwitch}
		sp.mu.Unlock()

		startEmpty := sp.sessionStart()
		if strings.Contains(startEmpty, "cold-switched due to quota") || strings.Contains(startEmpty, coldSwitchTailStartMarker) {
			t.Fatalf("completely empty cold-switch state must stay silent:\n%s", startEmpty)
		}
	})

	t.Run("nil server archive never panics and never blocks", func(t *testing.T) {
		sp := &Super{st: defaultState(t.TempDir())}
		if got := sp.archiveRouterSessionBeforeSwitch(context.Background(), "title"); got != "" {
			t.Fatalf("expected empty histRef for nil server, got %q", got)
		}
		if got := sp.coldSwitchTranscriptTail(&routerUnflushedPrev{
			Reason:     routerUnflushedReasonQuotaSwitch,
			Kind:       "agy",
			Transcript: filepath.Join(t.TempDir(), "does-not-exist.jsonl"),
		}, nil, coldSwitchTailMaxMessages, coldSwitchTailMaxBytes); got != "" {
			t.Fatalf("expected empty tail for missing transcript, got %q", got)
		}
	})
}
