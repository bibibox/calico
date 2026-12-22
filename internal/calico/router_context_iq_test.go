package calico

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestMessagesMDBidirectionalTurnsAndMultiLinePreservation(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)

	base := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	sp.mu.Lock()
	// Seed 12 full Human + Calico turns (24 entries) + 1 quota-switch card that must be excluded.
	for i := 1; i <= 12; i++ {
		ts := base.Add(time.Duration(i*2) * time.Minute)
		u := sp.addEntryLocked("user", mainThread, "第"+jsonNumber(i)+"轮人类需求：\n- 要点A\n- 要点B", "", "")
		u.At = ts
		u.Topic = "产品规划"
		c := sp.addEntryLocked("calico", mainThread, "第"+jsonNumber(i)+"轮Calico回复：\n1. 结论明确\n2. 下一步推进", "", "")
		c.At = ts.Add(30 * time.Second)
		c.Topic = "产品规划"
	}
	// Add a long (~1100 rune) multi-line Human message (preserved intact under 1500-rune limit)
	// and a >1700 rune Calico reply in turn 13 (clipped cleanly).
	longHuman := "长需求背景：\n" + strings.Repeat("需要保留完整多轮上下文与核心指标数字，", 55)
	uLong := sp.addEntryLocked("user", mainThread, longHuman, "", "")
	uLong.At = base.Add(30 * time.Minute)
	uLong.Topic = "产品规划"
	overLongCalico := "详细方案拆解：\n" + strings.Repeat("这是一段超过一千五百字的详细产品分析内容，", 85)
	cLong := sp.addEntryLocked("calico", mainThread, overLongCalico, "", "")
	cLong.At = base.Add(31 * time.Minute)
	cLong.Topic = "产品规划"

	// Quota-switch card must stay excluded from messages.md.
	sw := sp.addEntryLocked("calico", mainThread, "额度已用完，请切换引擎", "", "quota-switch")
	sw.At = base.Add(32 * time.Minute)
	sw.SwitchOptions = []RouterSwitchOption{{Label: "切 Codex", Kind: "codex"}}
	sp.mu.Unlock()

	sp.writeMessages()
	raw, err := os.ReadFile(filepath.Join(sp.memDir(), "messages.md"))
	if err != nil {
		t.Fatalf("read messages.md: %v", err)
	}
	got := string(raw)

	// Oldest turns 1–3 should have scrolled out (window keeps latest 10 turns: turns 4–13).
	for _, old := range []string{"第1轮人类需求", "第2轮Calico回复", "第3轮人类需求"} {
		if strings.Contains(got, old) {
			t.Fatalf("messages.md should drop turn outside 10-turn window (%q):\n%s", old, got)
		}
	}
	// Recent turns 4–13 MUST include both [Human] and [Calico] entries with preserved newlines.
	for _, want := range []string{
		"[Human] [chat:main] [topic: 产品规划] 第4轮人类需求：\n  - 要点A\n  - 要点B",
		"[Calico] [chat:main] [topic: 产品规划] 第12轮Calico回复：\n  1. 结论明确\n  2. 下一步推进",
		"[Human] [chat:main] [topic: 产品规划] 长需求背景：\n  " + strings.Repeat("需要保留完整多轮上下文与核心指标数字，", 55),
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("messages.md missing expected bidirectional multi-line turn %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "额度已用完，请切换引擎") {
		t.Fatalf("messages.md must exclude quota-switch cards:\n%s", got)
	}
	// Over-1500-rune reply must be clipped cleanly with valid UTF-8 and ellipsis.
	if !utf8.ValidString(got) {
		t.Fatalf("messages.md contains invalid UTF-8")
	}
	if strings.Contains(got, overLongCalico) {
		t.Fatalf("messages.md did not clip >1500-rune entry")
	}
	if !strings.Contains(got, "详细方案拆解：\n  ") || !strings.Contains(got, "…") {
		t.Fatalf("messages.md lost structure or ellipsis on clipped reply:\n%s", got)
	}

	// SQLite fallback: flush to DB, clear in-memory entries, and ensure writeMessages still recovers turns from SQLite.
	sp.flush()
	sp.mu.Lock()
	sp.st.Entries = nil
	sp.mu.Unlock()
	sp.writeMessages()
	rawDB, err := os.ReadFile(filepath.Join(sp.memDir(), "messages.md"))
	if err != nil {
		t.Fatalf("read messages.md after SQLite fallback: %v", err)
	}
	if !strings.Contains(string(rawDB), "[Human] [chat:main] [topic: 产品规划] 长需求背景：") {
		t.Fatalf("messages.md SQLite fallback missing recent human turn:\n%s", string(rawDB))
	}
}

func TestUnflushedIdleRotationActiveProtectionAndSnapshotInjection(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	curNow := now
	getNow := func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return curNow }
	setNow := func(ts time.Time) { clockMu.Lock(); curNow = ts; clockMu.Unlock() }

	sid := "cur-protect-1"
	_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
		{name: routerName, paneID: "w0:p0", wsID: "w0", kind: "cursor", status: "idle", cwd: "/tmp", screen: "❯ ", session: sid},
	})
	sp.nowFn = getNow
	sp.routerLaunching = false
	sp.routerLaunchAt = now.Add(-4 * time.Hour)
	sp.st.Settings.RouterKind = "cursor"
	sp.st.Settings.RotatePct = 0 // default 75% (1M -> 750K rotate, 600K idle floor)
	sp.st.Settings.DreamAt = "off"

	curDir := filepath.Join(sp.dir, "transcripts", "cursor")
	if err := os.MkdirAll(curDir, 0o700); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(curDir, sid+".jsonl")
	if err := os.WriteFile(logPath, []byte(`{"type":"usage","used":610000,"window":1000000}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeACPPaneMeta(curDir, acpPaneMeta{
		PaneID: "w0:p0", SessionID: sid, Path: logPath, Cwd: sp.routerDir(),
	}); err != nil {
		t.Fatal(err)
	}

	// Seed prior bidirectional conversation (including a note path mention to verify note-audit stripping).
	sp.mu.Lock()
	u1 := sp.addEntryLocked("user", mainThread, "请先对齐 notes/pricing.md 里的会员定价档位", "", "")
	u1.At = now.Add(-10 * time.Minute)
	c1 := sp.addEntryLocked("calico", mainThread, "已核对 pricing.md：Tier A $9/月，Tier B $5+用量包。", "", "")
	c1.At = now.Add(-9 * time.Minute)
	sp.routerIdleSince = now.Add(-3*time.Hour - 10*time.Minute)
	sp.mu.Unlock()

	// 1) Recent human interaction (10m ago < 30m protection window) blocks silent rotation even when idle>=3h and used=160K.
	sp.Ingest("chat", mainThread, "you", "继续聊 Tier A", "", "", "e-in-1")
	sp.tick(context.Background())
	if mock.promptCount() != 1 {
		t.Fatalf("recent human interaction within 30m must block silent rotation, prompts=%d", mock.promptCount())
	}

	// 1b) Short/medium idle (10m / 30m / 1h) MUST NEVER trigger silent rotation even after active human window passes and used=160K.
	tMed := now.Add(40 * time.Minute)
	for i, dur := range []time.Duration{10 * time.Minute, 30 * time.Minute, time.Hour} {
		sp.mu.Lock()
		sp.resetRouterTurnStateLocked()
		ts := tMed.Add(time.Duration(i) * time.Minute)
		setNow(ts)
		sp.routerIdleSince = ts.Add(-dur)
		sp.mu.Unlock()
		sp.Ingest("chat", mainThread, "you", "短中空闲不轮换-"+dur.String(), "", "", "e-med-"+jsonNumber(i))
		sp.tick(context.Background())
		wantPrompts := 2 + i
		if mock.promptCount() != wantPrompts {
			t.Fatalf("idle %v with 160K must never trigger silent rotation (prompts=%d want=%d)", dur, mock.promptCount(), wantPrompts)
		}
	}

	// 2) Move clock forward with idle>=3h and no recent human turn, but seed an unresolved --opt card -> still protected!
	sp.mu.Lock()
	sp.resetRouterTurnStateLocked()
	t2 := now.Add(50 * time.Minute)
	setNow(t2)
	sp.routerIdleSince = t2.Add(-3*time.Hour - 10*time.Minute)
	optCard := sp.addEntryLocked("calico", mainThread, "是否确认发布会员方案？", "", "")
	optCard.At = t2.Add(-3*time.Hour - 10*time.Minute)
	optCard.Options = []string{"确认发布", "暂缓"}
	sp.mu.Unlock()
	sp.Ingest("chat", mainThread, "you", "我再确认一下数字", "", "", "e-in-2")
	sp.tick(context.Background())
	if mock.promptCount() != 5 {
		t.Fatalf("open --opt confirmation card must block silent rotation, prompts=%d", mock.promptCount())
	}

	// 3) Resolve --opt card, but leave an active approval_token -> STILL protected!
	sp.mu.Lock()
	sp.resetRouterTurnStateLocked()
	optCard.Pick = &DecisionPick{State: "picked", Text: "确认发布", At: t2}
	sp.approvalLoaded = true
	sp.approvalTokens = map[string]*approvalToken{
		"apv_active_guard": {
			Token:     "apv_active_guard",
			EntryID:   optCard.ID,
			Status:    approvalStatusActive,
			CreatedAt: t2.Add(-1 * time.Minute),
			ExpiresAt: t2.Add(1 * time.Hour),
		},
	}
	sp.routerIdleSince = t2.Add(-3*time.Hour - 10*time.Minute)
	sp.mu.Unlock()
	sp.Ingest("chat", mainThread, "you", "执行已授权外发", "", "", "e-in-3")
	sp.tick(context.Background())
	if mock.promptCount() != 6 {
		t.Fatalf("active approval token must block silent rotation, prompts=%d", mock.promptCount())
	}

	// 4) Mark approval token used, idle>=3h + high watermark (160K >= 150K), wake with a new human entry ->
	// silent rotation fires AND sessionStart injects a <=3KB bidirectional snapshot WITHOUT duplicating the waking entry!
	sp.mu.Lock()
	sp.resetRouterTurnStateLocked()
	sp.approvalTokens["apv_active_guard"].Status = approvalStatusUsed
	t3 := t2.Add(10 * time.Minute)
	setNow(t3)
	sp.routerIdleSince = t3.Add(-3*time.Hour - 5*time.Minute)
	wakingEntry := sp.addEntryLocked("user", mainThread, "新唤醒问题：请基于前面结论起草摘要", "", "")
	wakingEntry.At = t3
	trig := sp.ingestLocked("chat", mainThread, "you", wakingEntry.Text, "", "", wakingEntry.ID)
	sp.mu.Unlock()

	sp.tick(context.Background())
	waitUntil(t, 2*time.Second, "unflushed idle rotation settled", func() bool {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return !sp.routerLaunching
	})
	if mock.promptCount() != 6 || trig.Status != "queued" {
		t.Fatalf("expected silent rotation without prompting old pane (prompts=%d status=%q)", mock.promptCount(), trig.Status)
	}

	// Deliver queued trigger to the fresh router session and inspect the injected snapshot.
	sp.mu.Lock()
	sp.routerFresh = true
	sp.routerLaunchAt = t3
	sp.mu.Unlock()
	sp.tick(context.Background())
	if mock.promptCount() != 7 {
		t.Fatalf("fresh router should receive queued trigger, prompts=%d", mock.promptCount())
	}
	_, firstPrompt := mock.lastPrompt()
	if !strings.Contains(firstPrompt, unflushedSnapshotStartMarker) || !strings.Contains(firstPrompt, unflushedSnapshotEndMarker) {
		t.Fatalf("fresh session prompt missing injected bidirectional snapshot:\n%s", firstPrompt)
	}
	snapStart := strings.Index(firstPrompt, unflushedSnapshotStartMarker)
	snapEnd := strings.Index(firstPrompt, unflushedSnapshotEndMarker) + len(unflushedSnapshotEndMarker) + 1
	snapBlock := firstPrompt[snapStart:snapEnd]
	if len(snapBlock) > unflushedSnapshotMaxBytes {
		t.Fatalf("injected snapshot exceeded %d bytes: got %d", unflushedSnapshotMaxBytes, len(snapBlock))
	}
	if !strings.Contains(snapBlock, "[Human] [chat:main] 请先对齐 notes/pricing.md 里的会员定价档位") ||
		!strings.Contains(snapBlock, "[Calico] [chat:main] 已核对 pricing.md：Tier A $9/月") {
		t.Fatalf("injected snapshot missing prior Human+Calico turns:\n%s", snapBlock)
	}
	if strings.Contains(snapBlock, "新唤醒问题：请基于前面结论起草摘要") {
		t.Fatalf("injected snapshot must not duplicate the currently queued waking human message:\n%s", snapBlock)
	}
}

func TestDeliverSpillSourceTieredThresholds(t *testing.T) {
	t.Parallel()
	body1800 := strings.Repeat("常规事件详情", 300)  // 1800 runes: <=2000 (inline for all)
	body4500 := strings.Repeat("产品方案细节", 750)  // 4500 runes: >2000 and <8000
	body8500 := strings.Repeat("超长方案细节", 1417) // 8502 runes: >8000

	// High-locality chat & worker reports stay inline at 4500 runes and spill at >8000 runes.
	for _, src := range []string{"chat", "worker"} {
		in := formatTriggerBody(routerName, &Trigger{ID: "t1", Source: src, Action: "respond", Text: body4500}, "calico")
		if strings.Contains(in, "[spilled;") || in != body4500 {
			t.Fatalf("router %s trigger (4500 runes) must stay inline, got len=%d", src, utf8.RuneCountInString(in))
		}
		spilled := formatTriggerBody(routerName, &Trigger{ID: "t2", Source: src, Action: "respond", Text: body8500}, "calico")
		if !strings.Contains(spilled, "[spilled; run `calico show t2`]") {
			t.Fatalf("router %s trigger (8502 runes) must spill at %d runes", src, routerInlineDeliverSpillRunes)
		}
	}

	// Worker BLOCKED system dialog also gets the high-locality 8000-rune budget.
	blkText := "worker wk-1 is BLOCKED on a dialog:\n" + body4500
	blkOut := formatTriggerBody(routerName, &Trigger{ID: "t3", Source: "system", Action: "respond", Text: blkText}, "calico")
	if strings.Contains(blkOut, "[spilled;") {
		t.Fatalf("worker BLOCKED dialog (4500 runes) must stay inline")
	}

	// Low-locality candidate webhooks, external webhooks, and timers stay inline at 1800 runes and spill at 4500 runes (>2000).
	for _, tc := range []struct {
		name   string
		source string
		action string
	}{
		{"candidate webhook", "webhook:github", "candidate"},
		{"feishu webhook", "webhook:feishu", "respond"},
		{"timer log", "timer", "respond"},
		{"candidate worker", "worker", "candidate"},
	} {
		in := formatTriggerBody(routerName, &Trigger{ID: "t4a", Source: tc.source, Action: tc.action, Text: body1800}, "calico")
		if strings.Contains(in, "[spilled;") || in != body1800 {
			t.Fatalf("%s (1800 runes) must stay inline under %d-rune limit", tc.name, defaultDeliverSpillRunes)
		}
		out := formatTriggerBody(routerName, &Trigger{ID: "t4", Source: tc.source, Action: tc.action, Text: body4500}, "calico")
		if !strings.Contains(out, "[spilled; run `calico show t4`]") {
			t.Fatalf("%s (4500 runes) must still spill at %d runes", tc.name, defaultDeliverSpillRunes)
		}
	}
}

func TestRouterEffortPreservedAcrossAllSwitchAndFallbackPaths(t *testing.T) {
	t.Parallel()

	// 1) Pure cross-engine fallbackRouterEffort capability matrix.
	for _, tc := range []struct {
		kind, model, prev, want string
	}{
		{"codex", "gpt-5.4", "high", "high"},
		{"codex", "gpt-5.4", "max", "max"},
		{windowsCodexKind, "gpt-5.4", "max", "max"},
		{"codex", "gpt-5.4", "minimal", ""},
		{"claude", "claude-opus-4-6", "max", "max"},
		{"claude", "claude-opus-4-6", "auto", ""},
		{"antigravity", "claude-sonnet-4-6", "high", "high"},
		{"antigravity", "gemini-3.1-pro-high", "high", ""},
		{"agy", "gemini-orchestrator", "high", ""},
		{"doubao", "Auto", "xhigh", "xhigh"},
		{"doubao", "Auto", "max", "max"},
		{"doubao", "Auto", "medium", "medium"},
		{"cursor", "composer-1", "high", "high"},
		{"cursor", "claude-opus-4-8[context=1m,effort=high,fast=false]", "max", ""},
		{"pi", "openai/gpt-5", "minimal", "minimal"},
		{"pi", "openai/gpt-5:high", "minimal", ""},
		{"pi", "openai/gpt-5", "auto", ""},
		{"omp", "openai/gpt-5", "auto", "auto"},
		{"omp", "openai/gpt-5", "minimal", "minimal"},
		{"oh-my-pi", "openai/gpt-5", "auto", "auto"},
		{"oh-my-pi", "openai/gpt-5:high", "auto", ""},
	} {
		if got := fallbackRouterEffort(tc.kind, tc.model, tc.prev); got != tc.want {
			t.Errorf("fallbackRouterEffort(%q, %q, %q) = %q, want %q", tc.kind, tc.model, tc.prev, got, tc.want)
		}
	}

	// 2) Auto-fallback (effectiveRouterSettingsLocked) preserves primary RouterEffort.
	sp, _, _ := newPendingTestEnv(t)
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "claude"
	sp.st.Settings.RouterModel = "opus"
	sp.st.Settings.RouterEffort = "max"
	sp.setRouterFallbackLocked(&routerFallbackState{
		Active:    true,
		FromKind:  "claude",
		FromModel: "opus",
		ToKind:    "codex",
		ToModel:   "gpt-5.4",
	})
	eff := sp.effectiveRouterSettingsLocked()
	sp.mu.Unlock()
	if eff.RouterKind != "codex" || eff.RouterModel != "gpt-5.4" || eff.RouterEffort != "max" {
		t.Fatalf("effectiveRouterSettingsLocked = (%s, %s, %s), want (codex, gpt-5.4, max)", eff.RouterKind, eff.RouterModel, eff.RouterEffort)
	}

	// 3) Manual / API engine switch (applyRouterEngineSwitch) inherits prev.RouterEffort when rawEffort == "".
	now := time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC)
	res := sp.applyRouterEngineSwitch("codex", "gpt-5.4", "", now)
	if res.settings.RouterEffort != "max" {
		t.Fatalf("applyRouterEngineSwitch inherited effort = %q, want max", res.settings.RouterEffort)
	}
	resExplicit := sp.applyRouterEngineSwitch("claude", "sonnet", "medium", now)
	if resExplicit.settings.RouterEffort != "medium" {
		t.Fatalf("applyRouterEngineSwitch explicit effort = %q, want medium", resExplicit.settings.RouterEffort)
	}

	// 4) One-click quota recovery (ApplyQuotaSwitchRecovery) inherits prev.RouterEffort when opt.Effort == "".
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "claude"
	sp.st.Settings.RouterModel = "opus"
	sp.st.Settings.RouterEffort = "high"
	card := sp.addEntryLocked("calico", mainThread, "额度已用完", "", "quota-switch")
	card.Options = []string{"切换到 Codex"}
	card.SwitchOptions = []RouterSwitchOption{{Label: "切换到 Codex", Kind: "codex", Model: "gpt-5.4"}}
	cardID := card.ID
	sp.mu.Unlock()

	picked, _, err := sp.ApplyQuotaSwitchRecovery(context.Background(), cardID, 0)
	if err != nil {
		t.Fatalf("ApplyQuotaSwitchRecovery: %v", err)
	}
	if picked == nil || picked.Kind != "codex" {
		t.Fatalf("unexpected picked option: %+v", picked)
	}
	sp.mu.Lock()
	gotEffort := sp.st.Settings.RouterEffort
	sp.mu.Unlock()
	if gotEffort != "high" {
		t.Fatalf("ApplyQuotaSwitchRecovery effort = %q, want inherited high", gotEffort)
	}
}

func TestShowSQLiteFallbackForTriggersAndEntriesAndRelaxedQuotes(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)

	// 1) Create a trigger and a long chat entry, flush to SQLite, then evict both from memory to simulate >600-item trim.
	longEntryText := "完整历史正文：" + strings.Repeat("记录多轮决策依据与实测指标数据，", 40) // >650 runes
	longTrigText := "完整触发器内容：" + strings.Repeat("详细排查结论和回归验证清单，", 50)
	sp.mu.Lock()
	e := sp.addEntryLocked("user", mainThread, longEntryText, "", "")
	e.Topic = "历史回查"
	trig := sp.ingestLocked("chat", mainThread, "you", longTrigText, "", "", e.ID)
	trig.Topic = "历史回查"
	entryID := e.ID
	trigID := trig.ID
	sp.st.Workers["wk-zeta"] = &Worker{Name: "wk-zeta", OriginEntry: entryID, Kind: "claude", Machine: "test-node", Session: "test-session"}
	sp.st.Workers["wk-alpha"] = &Worker{Name: "wk-alpha", OriginEntry: entryID, Kind: "claude"}
	prompt := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{trig})
	sp.mu.Unlock()
	if !strings.Contains(prompt, " · entry "+entryID+" · ") {
		t.Fatalf("event header does not link to %s:\n%s", entryID, prompt)
	}

	sp.flush()
	sp.mu.Lock()
	sp.st.Triggers = nil
	sp.st.Entries = nil
	liveTrig := sp.ingestLocked("chat", "chat:other", "you", "后续触发器", "", "", entryID)
	sp.mu.Unlock()

	// Show(t<id>) & Show(#t<id>) fall back to SQLite cleanly instead of 404.
	outTrig, ok := sp.Show(trigID)
	if !ok || !strings.Contains(outTrig, longTrigText) || !strings.Contains(outTrig, "entry: "+entryID) {
		t.Fatalf("Show(%s) SQLite fallback failed (ok=%v):\n%s", trigID, ok, outTrig)
	}
	if outTrigHash, okHash := sp.Show("#" + trigID); !okHash || outTrigHash != outTrig {
		t.Fatalf("Show(#%s) mismatch (ok=%v)", trigID, okHash)
	}

	// Show(e<id>) & HTTP /api/super/show/e<id> return full verbatim chat entry text from SQLite.
	outEntry, ok := sp.Show(entryID)
	if !ok || !strings.Contains(outEntry, "entry "+entryID) || !strings.Contains(outEntry, "topic: 历史回查") || !strings.Contains(outEntry, longEntryText) {
		t.Fatalf("Show(%s) SQLite entry lookup failed (ok=%v):\n%s", entryID, ok, outEntry)
	}
	for _, want := range []string{"triggers: #" + trigID + ", #" + liveTrig.ID, "workers: wk-alpha, wk-zeta"} {
		if !strings.Contains(outEntry, want) {
			t.Fatalf("Show(%s) is missing %q:\n%s", entryID, want, outEntry)
		}
	}
	for name, want := range map[string]string{"wk-alpha": "machine: hub  session: -", "wk-zeta": "machine: test-node (remote worker)  session: test-session"} {
		if out, ok := sp.Show(name); !ok || !strings.Contains(strings.SplitN(out, "\ntask:", 2)[0], want) {
			t.Fatalf("Show(%s) header should include %q:\n%s", name, want, out)
		}
	}
	rec := call("GET", "/api/super/show/"+entryID, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), longEntryText) {
		t.Fatalf("GET /api/super/show/%s = %d: %s", entryID, rec.Code, rec.Body.String())
	}

	// Thread view Show("chat:main") also resolves SQLite-archived triggers.
	outThread, ok := sp.Show(mainThread)
	if !ok || !strings.Contains(outThread, "#"+trigID) {
		t.Fatalf("Show(%s) missing SQLite-archived trigger #%s:\n%s", mainThread, trigID, outThread)
	}

	// 2) Relaxed reply-to quote clip: 650-rune quoted Calico message is preserved verbatim (no old 300-rune cut),
	// and >800-rune quoted message clips cleanly at 800 runes.
	calico650 := "方案全文：" + strings.Repeat("零一二三四五六七八九", 64) + "结尾标记" // 649 runes
	calico950 := "超长方案：" + strings.Repeat("零一二三四五六七八九", 94) + "尾部截断" // 949 runes
	sp.mu.Lock()
	ce650 := sp.addEntryLocked("calico", mainThread, calico650, "", "")
	ce950 := sp.addEntryLocked("calico", mainThread, calico950, "", "")
	id650, id950 := ce650.ID, ce950.ID
	sp.mu.Unlock()

	r1 := call("POST", "/api/super/say", map[string]any{"text": "按这个执行", "re": id650})
	if r1.Code != http.StatusOK {
		t.Fatalf("say quote 650 status=%d body=%s", r1.Code, r1.Body.String())
	}
	var resp1 struct {
		Trigger string `json:"trigger"`
	}
	_ = json.Unmarshal(r1.Body.Bytes(), &resp1)
	sp.mu.Lock()
	tQuote1 := sp.findTriggerLocked(resp1.Trigger)
	sp.mu.Unlock()
	if tQuote1 == nil || !strings.Contains(tQuote1.Text, "结尾标记") {
		t.Fatalf("650-rune reply-to quote must not be clipped at old 300-rune cap:\n%v", tQuote1)
	}

	r2 := call("POST", "/api/super/say", map[string]any{"text": "再精简一下", "re": id950})
	if r2.Code != http.StatusOK {
		t.Fatalf("say quote 950 status=%d body=%s", r2.Code, r2.Body.String())
	}
	var resp2 struct {
		Trigger string `json:"trigger"`
	}
	_ = json.Unmarshal(r2.Body.Bytes(), &resp2)
	sp.mu.Lock()
	tQuote2 := sp.findTriggerLocked(resp2.Trigger)
	sp.mu.Unlock()
	if tQuote2 == nil || strings.Contains(tQuote2.Text, "尾部截断") || !strings.Contains(tQuote2.Text, "…") {
		t.Fatalf("950-rune reply-to quote should clip cleanly at %d runes:\n%v", replyToQuoteClipRunes, tQuote2)
	}
}
