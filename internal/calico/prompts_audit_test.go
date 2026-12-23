package calico

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCLITimerAddAndReorderKnownFlagsFirst(t *testing.T) {
	t.Parallel()

	// Flags before positional args.
	body1, err := parseTimerAdd([]string{"--to", "w1", "--thread", "t-build", "in 30m", "check", "status"})
	if err != nil {
		t.Fatalf("parseTimerAdd flags-first: %v", err)
	}
	if body1["target"] != "w1" || body1["thread"] != "t-build" || body1["spec"] != "in 30m" || body1["text"] != "check status" {
		t.Fatalf("unexpected flags-first body: %+v", body1)
	}

	// Flags after positional args (previously silently dropped by Go flag.Parse).
	body2, err := parseTimerAdd([]string{"in 30m", "check status", "--to", "w1", "--thread", "t-build"})
	if err != nil {
		t.Fatalf("parseTimerAdd flags-last: %v", err)
	}
	if body2["target"] != "w1" || body2["thread"] != "t-build" || body2["spec"] != "in 30m" || body2["text"] != "check status" {
		t.Fatalf("unexpected flags-last body: %+v", body2)
	}

	// Inline --to=w2 syntax after positional args, plus dash-prefixed body token must not fail.
	body3, err := parseTimerAdd([]string{"every 2h", "review", "- item 1", "--to=w2"})
	if err != nil {
		t.Fatalf("parseTimerAdd inline flag + dash text: %v", err)
	}
	if body3["target"] != "w2" || body3["spec"] != "every 2h" || body3["text"] != "review - item 1" {
		t.Fatalf("unexpected inline body: %+v", body3)
	}

	// parseReply with trailing flags after positional text.
	rBody, err := parseReply([]string{"Ship it?", "--re", "t42", "--opt", "Yes", "--opt", "No", "--file", "/tmp/report.md"}, nil, true)
	if err != nil {
		t.Fatalf("parseReply trailing flags: %v", err)
	}
	if rBody["text"] != "Ship it?" || rBody["re"] != "t42" {
		t.Fatalf("unexpected parseReply body: %+v", rBody)
	}
	if opts, _ := rBody["options"].([]string); len(opts) != 2 || opts[0] != "Yes" || opts[1] != "No" {
		t.Fatalf("unexpected parseReply options: %+v", rBody["options"])
	}
	if files, _ := rBody["files"].([]string); len(files) != 1 || files[0] != "/tmp/report.md" {
		t.Fatalf("unexpected parseReply files: %+v", rBody["files"])
	}

	// parseSpawn with trailing flags after task text.
	sBody, err := parseSpawn([]string{"investigate logs", "--name", "log-check", "--label", "查日志", "--machine", "mac", "--subscribe"}, nil, true)
	if err != nil {
		t.Fatalf("parseSpawn trailing flags: %v", err)
	}
	if sBody["task"] != "investigate logs" || sBody["name"] != "log-check" || sBody["label"] != "查日志" || sBody["machine"] != "mac" || sBody["subscribe"] != true {
		t.Fatalf("unexpected parseSpawn body: %+v", sBody)
	}

	// parseFeishuReply & parseForgeComment with trailing --confirm.
	fBody, err := parseFeishuReply([]string{"已修复，请刷新验证", "--chat", "oc_1", "--reply-to", "om_1", "--confirm"}, nil, true)
	if err != nil || fBody["chat_id"] != "oc_1" || fBody["reply_to_message_id"] != "om_1" || fBody["text"] != "已修复，请刷新验证" {
		t.Fatalf("parseFeishuReply trailing flags: body=%+v err=%v", fBody, err)
	}
	prov, gBody, err := parseForgeComment([]string{"LGTM", "--thread", "github:org/repo#9", "--confirm"}, nil, true)
	if err != nil || prov != "github" || gBody["body"] != "LGTM" || gBody["repo"] != "org/repo" || gBody["number"] != 9 {
		t.Fatalf("parseForgeComment trailing flags: prov=%q body=%+v err=%v", prov, gBody, err)
	}

	// routerDoc lists [--to WORKER] [--thread T] before positional arguments.
	if !strings.Contains(routerDoc, "`timer add [--to WORKER] [--thread T]") {
		t.Fatalf("routerDoc timer add must place [--to WORKER] before positional args")
	}

}

func TestDeliverSpillPreservesGuardrailsAndWorkerBrief(t *testing.T) {
	t.Parallel()

	// 1. GitForge advise event: normal clipped PR body stays inline under the 2000-rune default spill threshold
	//    with guardrail/thread/command intact, and oversized (>2000 runes) payloads spill cleanly without cutting guardrails.
	sp, mgr, adapter, _ := newTestForgeEnv(t, &stubForgeProvider{name: "mockforge"})
	sp.bin = "/opt/bin/calico"
	sink := &managerSink{mgr: mgr, kind: "mockforge"}
	longBody := strings.Repeat("详细的 PR 变更说明与压测数据记录，", 80) // >1200 runes
	ok, err := adapter.emitItem(context.Background(), ForgeConfig{HandleMode: forgeModeAdvise}, ForgeItem{
		Kind:   "review",
		Repo:   "octo/calico",
		Number: 88,
		Title:  "Fix prompt truncation",
		Author: "alice",
		Body:   longBody,
		URL:    "https://example.com/octo/calico/pull/88",
		At:     time.Now(),
	}, sink)
	if err != nil || !ok {
		t.Fatalf("emitItem advise: ok=%v err=%v", ok, err)
	}
	forgeTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
	deliveredForge := formatDeliverPrompt(routerName, false, "", 200, sp.cliBin(), []*Trigger{forgeTrig})
	for _, want := range []string{
		"严禁未经人类确认",
		"mockforge:octo/calico#88",
		`/opt/bin/calico forge comment --thread mockforge:octo/calico#88 --confirm`,
	} {
		if !strings.Contains(deliveredForge, want) {
			t.Fatalf("delivered GitForge prompt missing %q:\n%s", want, deliveredForge)
		}
	}
	oversizedForgeTrig := *forgeTrig
	oversizedForgeTrig.Text = forgeTrig.Text + "\n" + strings.Repeat("补充超长日志详情行。", 220)
	deliveredOversizedForge := formatDeliverPrompt(routerName, false, "", 200, sp.cliBin(), []*Trigger{&oversizedForgeTrig})
	for _, want := range []string{
		"严禁未经人类确认",
		"mockforge:octo/calico#88",
		`/opt/bin/calico forge comment --thread mockforge:octo/calico#88 --confirm`,
		"[spilled; run `/opt/bin/calico show " + forgeTrig.ID + "`]",
	} {
		if !strings.Contains(deliveredOversizedForge, want) {
			t.Fatalf("delivered oversized GitForge prompt missing %q:\n%s", want, deliveredOversizedForge)
		}
	}

	// 2. Feishu group feedback with huge groupCtx (2500 runes): 700-rune spill preserves tag, guardrail, feishu reply cmd, and feedback body!
	hugeCtx := "[群聊最近上下文]\n" + strings.Repeat("甲同学：讨论了一些背景闲聊内容\n", 120)
	fbText := formatFeishuGroupFeedbackWithBin("/opt/bin/calico", "林同学 (ou_a…1)", "oc_grp1", "om_msg9", "暗黑模式按钮对比度偏低", hugeCtx)
	fbTrig := &Trigger{ID: "t55", Source: "webhook:feishu", Thread: mainThread, From: "林同学", Text: fbText, At: time.Now()}
	deliveredFB := formatDeliverPrompt(routerName, false, "", 200, "/opt/bin/calico", []*Trigger{fbTrig})
	for _, want := range []string{
		feishuGroupFeedbackTag,
		"群 ID：oc_grp1",
		"消息 ID：om_msg9",
		`/opt/bin/calico feishu reply --chat oc_grp1 --reply-to om_msg9 --confirm`,
		"反馈内容：\n  暗黑模式按钮对比度偏低",
		"[spilled; run `/opt/bin/calico show t55`]",
	} {
		if !strings.Contains(deliveredFB, want) {
			t.Fatalf("delivered Feishu feedback prompt missing %q:\n%s", want, deliveredFB)
		}
	}
	// Trigger quote extraction keeps only the feedback content without trailing group context.
	sp.mu.Lock()
	sp.st.Triggers = append(sp.st.Triggers, fbTrig)
	q := sp.quoteLocked(fbTrig.ID)
	sp.mu.Unlock()
	if q == nil || q.Text != "暗黑模式按钮对比度偏低" {
		t.Fatalf("feedback trigger quote = %+v, want clean feedback text only", q)
	}

	// 3. Worker initial brief (2000 runes) is NOT spilled at 700 runes; the
	// task leads and the new plain collaboration footer (report / BLOCKED) is
	// preserved, with none of the old role-override / fake-system wording.
	w := &Worker{Name: "wk-long", Thread: mainThread, Task: strings.Repeat("Implement step detail. ", 90)}
	brief := workerBrief("/remote/bin/calico", w)
	wkTrig := &Trigger{ID: "t77", Source: "system", Thread: mainThread, From: routerName, Text: brief, At: time.Now()}
	deliveredWk := formatDeliverPrompt("wk-long", false, "", 200, "/remote/bin/calico", []*Trigger{wkTrig})
	if strings.Contains(deliveredWk, "[spilled;") {
		t.Fatalf("normal 2000-rune worker brief should not be spilled:\n%s", deliveredWk)
	}
	for _, want := range []string{
		workerBriefFooterHeading + ` for worker "wk-long" (thread ` + mainThread + `):`,
		"`/remote/bin/calico report`",
		"BLOCKED:",
	} {
		if !strings.Contains(deliveredWk, want) {
			t.Fatalf("worker brief missing collaboration note %q:\n%s", want, deliveredWk)
		}
	}
	if strings.Contains(deliveredWk, "`[calico]`") {
		t.Fatalf("softened worker brief must not reintroduce bracketed [calico] tag note:\n%s", deliveredWk)
	}
	for _, banned := range []string{"You are worker", "managed by Calico", "Calico relays between you and the human", "system · from calico", "How this works:"} {
		if strings.Contains(deliveredWk, banned) {
			t.Fatalf("task-first worker brief must not contain old injection-shaped wording %q:\n%s", banned, deliveredWk)
		}
	}
	if !strings.HasPrefix(deliveredWk, strings.TrimSpace(w.Task)[:32]) {
		t.Fatalf("worker brief must lead with the task body:\n%s", deliveredWk)
	}

	// 4. Oversized worker brief (>12000 runes) spills only the task body with
	// the target bin while preserving the trailing collaboration footer
	// (report / BLOCKED notes) after the spill note.
	wHuge := &Worker{Name: "wk-huge", Thread: mainThread, Task: strings.Repeat("Very long specification line.\n", 450)}
	hugeBrief := workerBrief("/remote/bin/calico", wHuge)
	wkHugeTrig := &Trigger{ID: "t78", Source: "system", Thread: mainThread, From: routerName, Text: hugeBrief, At: time.Now()}
	deliveredHuge := formatDeliverPrompt("wk-huge", false, "", 200, "/remote/bin/calico", []*Trigger{wkHugeTrig})
	if !strings.Contains(deliveredHuge, "[spilled; run `/remote/bin/calico show t78`]") {
		t.Fatalf("oversized worker brief missing target-bin spill note:\n%s", deliveredHuge)
	}
	for _, want := range []string{
		workerBriefFooterHeading,
		"`/remote/bin/calico report`",
		"BLOCKED:",
	} {
		if !strings.Contains(deliveredHuge, want) {
			t.Fatalf("oversized worker brief lost collaboration footer %q:\n%s", want, deliveredHuge)
		}
	}
	spillIdx := strings.Index(deliveredHuge, "[spilled;")
	footIdx := strings.Index(deliveredHuge, workerBriefFooterHeading)
	if spillIdx < 0 || footIdx < 0 || spillIdx > footIdx {
		t.Fatalf("spill note must precede the preserved collaboration footer (spill=%d foot=%d):\n%s", spillIdx, footIdx, deliveredHuge)
	}
	if !strings.HasSuffix(deliveredHuge, "your suggested option.") {
		t.Fatalf("oversized brief must keep the softened collaboration footer as its tail:\n%s", deliveredHuge)
	}
}

func TestWriteRouterFilesInjectsPermissionsDefaultsAndOpenSourceClean(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "/usr/local/bin/calico"

	// 1. Bypass mode with machine/model/effort set.
	sp.mu.Lock()
	sp.st.Settings.AskPermissions = false
	sp.st.Settings.WorkerKind = "codex"
	sp.st.Settings.WorkerCwd = sp.s.home
	sp.st.Settings.WorkerMachine = "macbook"
	sp.st.Settings.WorkerModel = "o4-mini"
	sp.st.Settings.WorkerEffort = "high"
	sp.mu.Unlock()
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles bypass: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	if re := regexp.MustCompile(`\{\{[^}]+\}\}`); re.MatchString(doc) {
		t.Fatalf("ROUTER.md has unreplaced placeholders: %v", re.FindAllString(doc, -1))
	}
	for _, want := range []string{
		"Defaults: kind codex, cwd ~, machine macbook, model o4-mini, effort high, permissions bypass.",
		"currently `bypass`",
		"show --screen W --source visible|recent-unwrapped --lines 80",
		"auto-hibernates",
		"`--file PATH`",
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("ROUTER.md missing %q:\n%s", want, doc)
		}
	}
	// Zero personal / non-public leftovers.
	for _, bad := range []string{"book-df.md", "GPT-6.1-Sol", "6.1sol"} {
		if strings.Contains(doc, bad) {
			t.Fatalf("ROUTER.md must not contain leftover %q", bad)
		}
	}
	checkRouterDocBudget(t, b)

	// 2. AskPermissions=true updates ROUTER.md permissions mode to ask-before-tool.
	sp.mu.Lock()
	sp.st.Settings.AskPermissions = true
	sp.mu.Unlock()
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles ask-before-tool: %v", err)
	}
	b2, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc2 := string(b2)
	if !strings.Contains(doc2, "permissions ask-before-tool.") || !strings.Contains(doc2, "currently `ask-before-tool`") {
		t.Fatalf("ROUTER.md did not reflect AskPermissions=true:\n%s", doc2)
	}
}

func TestShowWorkerLocalVsRemoteAndListFlag(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "/opt/calico/bin/calico"
	sp.s.herdr = newHerdr("", "hub", sp.dir)

	sp.mu.Lock()
	sp.st.Workers["local-wk"] = &Worker{Name: "local-wk", Kind: "claude", Machine: "", Cwd: "/tmp", Status: "idle", Thread: mainThread, CreatedAt: time.Now()}
	sp.st.Workers["remote-wk"] = &Worker{Name: "remote-wk", Kind: "claude", Machine: "mac", Cwd: "/Users/me", Status: "idle", Thread: mainThread, CreatedAt: time.Now()}
	sp.mu.Unlock()

	localOut, ok := sp.Show("local-wk")
	if !ok || !strings.Contains(localOut, "terminal: /opt/calico/bin/calico show --screen local-wk --source recent-unwrapped --lines 80") {
		t.Fatalf("Show(local-wk) missing unified show --screen hint: %q", localOut)
	}
	remoteOut, ok := sp.Show("remote-wk")
	if !ok {
		t.Fatalf("Show(remote-wk) not found")
	}
	if strings.Contains(remoteOut, "herdr agent read") {
		t.Fatalf("Show(remote-wk) must not reference local herdr agent read:\n%s", remoteOut)
	}
	if !strings.Contains(remoteOut, "machine: mac (remote worker)") || !strings.Contains(remoteOut, "terminal: /opt/calico/bin/calico show --screen remote-wk --source recent-unwrapped --lines 80") {
		t.Fatalf("Show(remote-wk) missing remote machine or unified show --screen hint:\n%s", remoteOut)
	}

	listOut := sp.List()
	if !strings.Contains(listOut, "`/opt/calico/bin/calico spawn --machine`") {
		t.Fatalf("List() should use double-dash --machine and sp.bin:\n%s", listOut)
	}
}

func TestShowWorkerActivityAndProgressSignals(t *testing.T) {
	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude", "projects", "-tmp-show-proj")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))

	db, err := openDB(filepath.Join(home, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st, err := loadState(db, home)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 5, 2, 54, 30, 0, time.Local)
	srv := &Server{home: home, herdr: newHerdr("", "hub", home)}
	sp := &Super{
		s:     srv,
		db:    db,
		dir:   home,
		st:    st,
		subs:  map[chan struct{}]bool{},
		nowFn: func() time.Time { return now },
	}
	srv.sup = sp

	// 1. Local working worker with transcript todo progress -> exposes last active, step progress, and --source visible.
	sessWithTodo := "sess-show-todo-1"
	txWithTodo := filepath.Join(claudeDir, sessWithTodo+".jsonl")
	todoLine := `{"type":"assistant","timestamp":"2026-12-05T02:54:00Z","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"tu1","name":"TodoWrite","input":{"todos":[{"content":"Inspect bug","status":"completed"},{"content":"Patch loop","status":"completed"},{"content":"Add tests","status":"completed"},{"content":"Fix show signals","status":"in_progress"},{"content":"Run race suite","status":"pending"},{"content":"Hot swap hub","status":"pending"}]}}]}}` + "\n"
	if err := os.WriteFile(txWithTodo, []byte(todoLine), 0o600); err != nil {
		t.Fatal(err)
	}
	activeAt := now.Add(-30 * time.Second)
	if err := os.Chtimes(txWithTodo, activeAt, activeAt); err != nil {
		t.Fatal(err)
	}

	// 2. Local idle worker with NO todo progress -> exposes last active without progress line or extra blank line.
	sessNoTodo := "sess-show-notodo-2"
	txNoTodo := filepath.Join(claudeDir, sessNoTodo+".jsonl")
	if err := os.WriteFile(txNoTodo, []byte(`{"type":"user","message":{"role":"user","content":"hi"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	idleActiveAt := now.Add(-5 * time.Minute)
	if err := os.Chtimes(txNoTodo, idleActiveAt, idleActiveAt); err != nil {
		t.Fatal(err)
	}

	sp.mu.Lock()
	sp.st.Workers["wk-progress"] = &Worker{
		Name:      "wk-progress",
		Kind:      "claude",
		Cwd:       "/tmp/show-proj",
		Task:      "Implement show signals",
		Thread:    mainThread,
		PaneID:    "w5:p1",
		Session:   sessWithTodo,
		Status:    "working",
		CreatedBy: "calico",
		CreatedAt: now.Add(-10 * time.Minute),
	}
	sp.st.Workers["wk-plain"] = &Worker{
		Name:      "wk-plain",
		Kind:      "claude",
		Cwd:       "/tmp/show-proj",
		Task:      "Simple lookup",
		Thread:    mainThread,
		PaneID:    "w6:p1",
		Session:   sessNoTodo,
		Status:    "idle",
		CreatedBy: "calico",
		CreatedAt: now.Add(-12 * time.Minute),
	}
	sp.mu.Unlock()

	outProg, ok := sp.Show("wk-progress")
	if !ok {
		t.Fatal("Show(wk-progress) not found")
	}
	wantLast := "last active: " + activeAt.Format("01-02 15:04") + " (30s ago)\n"
	wantProg := "progress: step 4/6 · Fix show signals\n"
	if !strings.Contains(outProg, wantLast) {
		t.Fatalf("Show(wk-progress) missing %q:\n%s", wantLast, outProg)
	}
	if !strings.Contains(outProg, wantProg) {
		t.Fatalf("Show(wk-progress) missing %q:\n%s", wantProg, outProg)
	}
	if !strings.Contains(outProg, "terminal: calico show --screen wk-progress --source visible --lines 80") {
		t.Fatalf("working worker Show() should recommend --source visible:\n%s", outProg)
	}

	outPlain, ok := sp.Show("wk-plain")
	if !ok {
		t.Fatal("Show(wk-plain) not found")
	}
	wantPlainLast := "last active: " + idleActiveAt.Format("01-02 15:04") + " (5m ago)\n\ntask:\n"
	if !strings.Contains(outPlain, wantPlainLast) {
		t.Fatalf("Show(wk-plain) should omit progress with no extra blank line (want %q):\n%s", wantPlainLast, outPlain)
	}
	if strings.Contains(outPlain, "progress:") {
		t.Fatalf("Show(wk-plain) must omit progress line when absent:\n%s", outPlain)
	}
	if !strings.Contains(outPlain, "terminal: calico show --screen wk-plain --source recent-unwrapped --lines 80") {
		t.Fatalf("idle worker Show() should keep --source recent-unwrapped:\n%s", outPlain)
	}
}

func TestRouterDocThinRoutingPositiveGuidance(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	checkRouterDocBudget(t, b)
	doc := string(b)
	for _, want := range []string{
		"Per human topic: dispatch+`calico reply` before the next",
		"[--topic \"t\"] [--origin t123]",
		"prefer over `list`",
		"show --screen W --source visible|recent-unwrapped --lines 80",
		"check `show`/deliverables",
		"Keep while awaiting a reply",
		"Consider `send` or `spawn --resume` if model/context fit",
		"`stop` when no longer needed",
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("ROUTER.md missing thin-routing guidance %q:\n%s", want, doc)
		}
	}
}

func TestSessionStartAndDreamPromptImprovements(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)

	// P1-1: sessionStart avoids unconditionally re-reading already-loaded ROUTER.md.
	s := sp.sessionStart()
	if !strings.Contains(s, "If ROUTER.md is not already loaded") {
		t.Fatalf("sessionStart should conditionally read ROUTER.md: %q", s)
	}

	// P0-3, P0-6, P1-1, P1-4, P1-5, P1-6 in dreamPrompt.
	bypassPrompt := renderDreamPrompt("2026-11-29-0400", "/opt/calico", 10, "", false)
	if !strings.HasPrefix(bypassPrompt, "Scheduled offline memory-maintenance session") {
		t.Fatalf("dreamPrompt must open neutrally without injection-shaped override wording:\n%s", bypassPrompt)
	}
	if strings.Contains(bypassPrompt, "Ignore the router instructions") {
		t.Fatalf("dreamPrompt must not contain literal prompt-injection phrase 'Ignore the router instructions':\n%s", bypassPrompt)
	}
	for _, want := range []string{
		"[claps:N]",
		"Check `notes/skills.md` if present",
		"in the human's language",
		"Attention:",
		"/opt/calico list",
	} {
		if !strings.Contains(bypassPrompt, want) {
			t.Fatalf("bypass dreamPrompt missing %q", want)
		}
	}
	for _, bad := range []string{"notes/skills.md says where they live", "80 Chinese characters", "one sentence in Chinese"} {
		if strings.Contains(bypassPrompt, bad) {
			t.Fatalf("dreamPrompt must not contain %q", bad)
		}
	}

	askPrompt := renderDreamPrompt("2026-11-29-0400", "/opt/calico", 10, "", true)
	if !strings.Contains(askPrompt, "ask-before-tool") || !strings.Contains(askPrompt, "Use read-only inventory for environment hygiene") {
		t.Fatalf("AskPermissions=true dreamPrompt must restrict hygiene to read-only inventory:\n%s", askPrompt)
	}

	// P0-6: memoryRules includes read-only inspection without whitelisting destructive cleanup.
	rules := memoryRules("/tmp/router")
	hasRule := func(want string) bool {
		for _, r := range rules {
			if r == want {
				return true
			}
		}
		return false
	}
	for _, want := range []string{"Bash(df:*)", "Bash(git status:*)", "Bash(git worktree list:*)", "Bash(git branch:*)"} {
		if !hasRule(want) {
			t.Fatalf("memoryRules missing read-only rule %q", want)
		}
	}
	for _, r := range rules {
		if strings.Contains(r, "git worktree remove") || strings.Contains(r, "rm -rf") {
			t.Fatalf("memoryRules must not whitelist destructive rule %q", r)
		}
	}

	// Historical Markdown journals remain readable.
	enJournal := filepath.Join(t.TempDir(), "2026-11-29-0400.md")
	if err := os.WriteFile(enJournal, []byte("# Dream\nTidied memory and pruned 1 merged worktree.\nSkill candidates: db-readonly-query, release-check\nSkills to fix: feishu-todo (missed threads)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := dreamSummary(enJournal); got != "Tidied memory and pruned 1 merged worktree." {
		t.Fatalf("dreamSummary(en) = %q", got)
	}
}

func TestDreamAttentionGateAvoidsRoutineCleanupFalsePositives(t *testing.T) {
	t.Parallel()

	// Routine cleanup mentioning sockets / disk usage must NOT trigger morning brief alerts.
	routineJournal := strings.Join([]string{
		"整理了近期记忆并完成了常规清理。",
		"",
		"- 已清理 1 个孤儿 socket，磁盘使用率 38%。",
		"- Cleaned 2 merged worktrees and 1 stale socket; disk usage 42%.",
		"- 常规巡检：工作盘磁盘占用 35%，无遗留异常。",
	}, "\n")
	if hits := dreamAttentionLines(routineJournal); len(hits) != 0 {
		t.Fatalf("routine cleanup journal falsely triggered attention hits: %v", hits)
	}

	// Explicit Attention: / 待关注： lines MUST be captured cleanly.
	flaggedJournal := strings.Join([]string{
		"整理了近期记忆并巡检了磁盘。",
		"",
		"- 已清理 1 个孤儿 socket。",
		"- Attention: /data disk is 94% full with 5 unmerged worktrees.",
		"- 待关注：有 2 个长时间空闲的外部计算节点待确认是否释放。",
	}, "\n")
	hits := dreamAttentionLines(flaggedJournal)
	if len(hits) != 2 {
		t.Fatalf("flagged journal hits = %v, want 2 explicit attention lines", hits)
	}
	if !strings.Contains(hits[0], "Attention:") || !strings.Contains(hits[1], "待关注：") {
		t.Fatalf("unexpected explicit hits: %v", hits)
	}
}

func TestReplyLenStripsRichBlocksAndRouterScreenErrorAnchor(t *testing.T) {
	t.Parallel()

	// routerScreenError anchors after legacy deliver() footers (both default and custom bin paths).
	for _, footer := range []string{
		"Use `calico reply` only when the human needs a response (usually ≤200 chars for plain updates).",
		"Use `/opt/bin/mycalico reply` only when the human needs a response (usually ≤200 chars for plain updates).",
	} {
		screen := strings.Join([]string{
			"  API Error: 500 mentioned inside event body above footer",
			footer,
			"⎿  API Error: 529 overloaded",
			"❯ ",
		}, "\n")
		if got := routerScreenError(screen); got != "⎿  API Error: 529 overloaded" {
			t.Fatalf("routerScreenError(%q) = %q, want overloaded error", footer, got)
		}

		cleanScreen := strings.Join([]string{
			"  API Error: 500 mentioned inside event body above footer",
			footer,
			"❯ ",
		}, "\n")
		if got := routerScreenError(cleanScreen); got != "" {
			t.Fatalf("routerScreenError(%q) on clean screen = %q, want empty", footer, got)
		}
	}

	// Footer-less [calico] event envelopes also isolate indented event body error text
	// while catching real post-event agent errors.
	noFooterErr := strings.Join([]string{
		"❯ [calico] 1 new event",
		"",
		"#t91 · chat:main · worker · from wk-a · 12:00",
		"  API Error: 500 mentioned inside event body",
		"⎿  API Error: 529 overloaded",
		"❯ ",
	}, "\n")
	if got := routerScreenError(noFooterErr); got != "⎿  API Error: 529 overloaded" {
		t.Fatalf("routerScreenError(no-footer err) = %q, want overloaded error", got)
	}
	noFooterBareErr := strings.Join([]string{
		"[calico] 1 new event",
		"",
		"#t91 · chat:main · worker · from wk-a · 12:00",
		"  API Error: 500 mentioned inside event body",
		"",
		"API Error: 429 RESOURCE_EXHAUSTED",
		"❯ ",
	}, "\n")
	if got := routerScreenError(noFooterBareErr); got != "API Error: 429 RESOURCE_EXHAUSTED" {
		t.Fatalf("routerScreenError(no-footer bare err) = %q, want 429 error", got)
	}
	noFooterClean := strings.Join([]string{
		"❯ [calico] 1 new event",
		"",
		"#t91 · chat:main · worker · from wk-a · 12:00",
		"  API Error: 500 mentioned inside event body",
		"❯ ",
	}, "\n")
	if got := routerScreenError(noFooterClean); got != "" {
		t.Fatalf("routerScreenError(no-footer clean) = %q, want empty", got)
	}

}

func hardWrapForTest(s string, width int) string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		r := []rune(line)
		if len(r) <= width {
			out = append(out, line)
			continue
		}
		for len(r) > width {
			out = append(out, string(r[:width]))
			r = r[width:]
		}
		if len(r) > 0 {
			out = append(out, string(r))
		}
	}
	return strings.Join(out, "\n")
}

func TestDeliveredPromptUnifiedScreenErrorAndAuthBoundary(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC)
	// Build a realistic multi-event batch with the real formatDeliverPrompt formatter,
	// embedding blank-line paragraphs, ⎿ API Error, [calico] headers, all three
	// prompt glyphs, legacy footer substrings, and a long wrappable line containing
	// raw API/login text.
	triggers := []*Trigger{
		{
			ID:     "t9101",
			Source: "worker",
			Thread: mainThread,
			From:   "wk-alpha",
			At:     now,
			Text: strings.Join([]string{
				"worker wk-alpha saw a simulated downstream log snippet:",
				"⎿  API Error: 529 overloaded",
				"> [calico] 1 new event",
				"❯ quoted claude prompt line",
				"› quoted codex prompt line",
				"> quoted markdown blockquote",
				"",
				"Use `calico reply` only when the human needs a response (usually ≤200 chars for plain updates).",
				"Reply with `calico reply`.",
				"[calico] Your last turn stopped after a temporary interruption.",
			}, "\n"),
		},
		{
			ID:     "t9102",
			Source: "chat",
			Thread: mainThread,
			From:   "you",
			At:     now.Add(time.Second),
			Text: strings.Join([]string{
				"Please check why a relayed message mentioning Welcome to the Antigravity CLI. You are currently not signed in. and API Error: 429 RESOURCE_EXHAUSTED wrapped cleanly.",
				"",
				"Second paragraph after blank line: ⎿  API Error: 529 overloaded",
			}, "\n"),
		},
	}
	delivered := formatDeliverPrompt(routerName, false, "", 200, "calico", triggers)
	if strings.Contains(delivered, "only when the human needs a response\n") {
		t.Fatalf("unexpected footer in delivered prompt:\n%s", delivered)
	}

	// Render the delivered prompt in multiple terminal shapes:
	// - all three prompt glyphs (❯, ›, >) + bare
	// - normal echo, terminal-stripped blank lines, hard-wrapped at 68 cols,
	//   and unindented paragraph echo after blank lines.
	stripBlankIndent := func(s string) string {
		lines := strings.Split(s, "\n")
		for i, l := range lines {
			if strings.TrimSpace(l) == "" {
				lines[i] = ""
			}
		}
		return strings.Join(lines, "\n")
	}
	unindentBody := func(s string) string {
		lines := strings.Split(s, "\n")
		for i, l := range lines {
			lines[i] = strings.TrimLeft(l, " ")
		}
		return strings.Join(lines, "\n")
	}

	variants := []struct {
		name           string
		echoed         string
		needPromptSpan bool
	}{
		{"claude_prompt_glyph", "❯ " + stripBlankIndent(delivered), false},
		{"codex_prompt_glyph", "› " + stripBlankIndent(delivered), false},
		{"gemini_prompt_glyph", "> " + stripBlankIndent(delivered), false},
		{"bare_no_glyph", stripBlankIndent(delivered), false},
		{"hard_wrapped_68col_claude", hardWrapForTest("❯ "+stripBlankIndent(delivered), 68), true},
		{"hard_wrapped_68col_codex", hardWrapForTest("› "+stripBlankIndent(delivered), 68), true},
		{"hard_wrapped_68col_gemini", hardWrapForTest("> "+stripBlankIndent(delivered), 68), true},
		{"unindented_blank_paragraph_echo", "❯ " + unindentBody(stripBlankIndent(delivered)), true},
	}

	authOpts := cliAuthDetectOptions{
		IgnoreSpans:             []string{delivered},
		AnchorAfterRouterPrompt: true,
	}

	for _, v := range variants {
		v := v
		t.Run(v.name, func(t *testing.T) {
			t.Parallel()
			base := strings.TrimRight(v.echoed, "\n")

			// 1. Fake errors & auth strings strictly inside the event body MUST NEVER trigger.
			cleanScreen := base + "\n❯ \n"
			if got := routerScreenErrorEx(cleanScreen, []string{delivered}); got != "" {
				t.Fatalf("routerScreenErrorEx false-positived on clean echoed batch: %q", got)
			}
			if wall, ok := detectCLIAuthWallEx(cleanScreen, authOpts); ok {
				t.Fatalf("detectCLIAuthWallEx false-positived on clean echoed batch: %+v", wall)
			}
			if !v.needPromptSpan {
				if got := routerScreenError(cleanScreen); got != "" {
					t.Fatalf("routerScreenError (structural fallback) false-positived: %q", got)
				}
				if wall, ok := detectCLIAuthWallEx(cleanScreen, cliAuthDetectOptions{AnchorAfterRouterPrompt: true}); ok {
					t.Fatalf("detectCLIAuthWallEx (structural fallback) false-positived: %+v", wall)
				}
			}

			// 2. Real bare 429 immediately after the last event (NO blank line, NO chrome!) MUST trigger.
			bare429Screen := base + "\nAPI Error: 429 RESOURCE_EXHAUSTED\n"
			if got := routerScreenErrorEx(bare429Screen, []string{delivered}); !strings.Contains(got, "API Error: 429 RESOURCE_EXHAUSTED") {
				t.Fatalf("routerScreenErrorEx missed immediately-following bare 429: got %q", got)
			}
			if !v.needPromptSpan {
				if got := routerScreenError(bare429Screen); !strings.Contains(got, "API Error: 429 RESOURCE_EXHAUSTED") {
					t.Fatalf("routerScreenError (structural fallback) missed bare 429: got %q", got)
				}
			}

			// 3. Real bare login prompts immediately after the last event (NO blank line!) MUST trigger,
			//    even when the exact same login banner phrase appeared inside the event body.
			for _, loginLine := range []string{
				"Welcome to the Antigravity CLI. You are currently not signed in.",
				"Not logged in · Please run /login",
			} {
				bareLoginScreen := base + "\n" + loginLine + "\n"
				if wall, ok := detectCLIAuthWallEx(bareLoginScreen, authOpts); !ok {
					t.Fatalf("detectCLIAuthWallEx missed immediately-following bare login %q (wall=%+v)", loginLine, wall)
				}
				if !v.needPromptSpan {
					if wall, ok := detectCLIAuthWallEx(bareLoginScreen, cliAuthDetectOptions{AnchorAfterRouterPrompt: true}); !ok {
						t.Fatalf("detectCLIAuthWallEx (structural fallback) missed bare login %q (wall=%+v)", loginLine, wall)
					}
				}
			}
		})
	}

	// 4. markCalicoRelayLines directly shares the same input-end boundary:
	//    lines inside the delivered batch are flagged; bare post-batch login is NOT flagged.
	t.Run("markCalicoRelayLines_shares_unified_end_boundary", func(t *testing.T) {
		t.Parallel()
		screen := strings.TrimRight("❯ "+stripBlankIndent(delivered), "\n") + "\nWelcome to the Antigravity CLI. You are currently not signed in.\n"
		rawLines := strings.Split(screen, "\n")
		scanned := scanWorkerScreenLines(rawLines)
		flags := markCalicoRelayLines(scanned, delivered)
		if len(flags) != len(scanned) || len(flags) < 2 {
			t.Fatalf("unexpected relay flags len=%d scanned=%d", len(flags), len(scanned))
		}
		if flags[len(flags)-1] {
			t.Fatalf("markCalicoRelayLines wrongly masked post-batch bare login line: %q", scanned[len(scanned)-1].raw)
		}
		for i := 0; i < len(flags)-1; i++ {
			if !flags[i] {
				t.Fatalf("markCalicoRelayLines failed to mask delivered batch line %d: %q", i, scanned[i].raw)
			}
		}
	})

	// 5. Scrolled-off-top delivered prompt still isolates body fake errors and catches real post-event 429.
	t.Run("scrolled_off_top_tail_with_delivered_prompt", func(t *testing.T) {
		t.Parallel()
		allLines := strings.Split(strings.TrimRight(stripBlankIndent(delivered), "\n"), "\n")
		// Drop the top [calico] header and first event so only event 2 remains at top of screen.
		cut := 0
		for i, l := range allLines {
			if strings.HasPrefix(l, "#t9102") {
				cut = i
				break
			}
		}
		if cut <= 0 {
			t.Fatalf("could not locate #t9102 in formatted prompt")
		}
		tailOnly := strings.Join(allLines[cut:], "\n")
		if got := routerScreenErrorEx(tailOnly+"\n❯ \n", []string{delivered}); got != "" {
			t.Fatalf("scrolled tail clean screen false-positived: %q", got)
		}
		if got := routerScreenErrorEx(tailOnly+"\nAPI Error: 429 RESOURCE_EXHAUSTED\n", []string{delivered}); !strings.Contains(got, "API Error: 429 RESOURCE_EXHAUSTED") {
			t.Fatalf("scrolled tail missed bare 429: %q", got)
		}
	})

	// 6. Legacy pre-upgrade footers remain accurately anchored (both default and custom bin),
	//    while indented legacy footer substrings inside a new footer-less event body never shift the anchor.
	t.Run("legacy_footer_exact_compat_vs_indented_substring", func(t *testing.T) {
		t.Parallel()
		legacy := strings.Join([]string{
			"❯ [calico] 1 new event",
			"",
			"#t9103 · chat:main · worker · from wk-a · 14:01",
			"  ⎿  API Error: 529 overloaded",
			"",
			"Use `/opt/bin/calico reply` only when the human needs a response (usually ≤200 chars for plain updates).",
			"API Error: 429 RESOURCE_EXHAUSTED",
		}, "\n")
		if got := routerScreenError(legacy); got != "API Error: 429 RESOURCE_EXHAUSTED" {
			t.Fatalf("legacy custom-bin footer missed post-footer 429: %q", got)
		}
		legacyClean := strings.TrimSuffix(legacy, "API Error: 429 RESOURCE_EXHAUSTED") + "❯ "
		if got := routerScreenError(legacyClean); got != "" {
			t.Fatalf("legacy custom-bin footer clean screen false-positived: %q", got)
		}
	})

	// 7. End-to-end routerSettled: clean delivered prompt with fake ⎿ 529 stays silent (no retry/error);
	//    same prompt followed immediately (no blank line) by bare 429 triggers retry instead of silent settle.
	t.Run("routerSettled_uses_recorded_delivered_prompt_boundary", func(t *testing.T) {
		base := strings.TrimRight("❯ "+stripBlankIndent(delivered), "\n")

		// 7a: Clean turn with fake ⎿ 529 inside body -> zero retry, zero error.
		_, spClean, _, _ := newQuotaFallbackTestEnv(t, base+"\n❯ \n")
		t.Cleanup(spClean.cancelRouterRetry)
		spClean.mu.Lock()
		spClean.recordRouterPromptLocked(delivered)
		spClean.routerAskedAt = time.Now().Add(-10 * time.Second)
		spClean.mu.Unlock()
		spClean.routerSettled(context.Background(), "w1:p1")
		spClean.mu.Lock()
		cleanRetries, cleanErr := spClean.routerRetries, spClean.routerErr
		spClean.mu.Unlock()
		if cleanRetries != 0 || cleanErr != nil {
			t.Fatalf("routerSettled false-positived on delivered body fake 529: retries=%d err=%+v", cleanRetries, cleanErr)
		}

		// 7b: Same delivered prompt followed immediately (no blank line) by bare 429 -> enters retry, NOT silent done.
		_, spFail, _, _ := newQuotaFallbackTestEnv(t, base+"\nAPI Error: 429 RESOURCE_EXHAUSTED\n")
		t.Cleanup(spFail.cancelRouterRetry)
		spFail.mu.Lock()
		spFail.st.Settings.RouterKind = "claude"
		spFail.recordRouterPromptLocked(delivered)
		spFail.routerAskedAt = time.Now().Add(-10 * time.Second)
		spFail.mu.Unlock()
		spFail.routerSettled(context.Background(), "w1:p1")
		spFail.mu.Lock()
		failRetries, failRetrying := spFail.routerRetries, spFail.routerRetrying
		spFail.mu.Unlock()
		if failRetries == 0 || !failRetrying {
			t.Fatalf("routerSettled silently dropped bare 429 immediately after delivered batch: retries=%d retrying=%v", failRetries, failRetrying)
		}

		// 7c: Same delivered prompt followed immediately (no blank line) by bare login wall -> triggers router auth wall.
		_, spAuth, _, _ := newQuotaFallbackTestEnv(t, base+"\nWelcome to the Antigravity CLI. You are currently not signed in.\n")
		t.Cleanup(spAuth.cancelRouterRetry)
		spAuth.mu.Lock()
		spAuth.st.Settings.RouterKind = "antigravity"
		spAuth.recordRouterPromptLocked(delivered)
		spAuth.routerAskedAt = time.Now().Add(-10 * time.Second)
		spAuth.mu.Unlock()
		spAuth.routerSettled(context.Background(), "w1:p1")
		spAuth.mu.Lock()
		authErr := spAuth.routerErr
		spAuth.mu.Unlock()
		if authErr == nil || authErr.Code != "auth" {
			t.Fatalf("routerSettled silently dropped bare login wall immediately after delivered batch: err=%+v", authErr)
		}
	})
}

// TestScreenBoundarySecondReviewHardening verifies all P0 edge cases from the
// second cross-model blind review:
//   - P0.1: stale prompt history never swallows bare post-scroll or post-batch
//     "Not logged in · Please run /login" banners.
//   - P0.2: fallback without LastPrompts (narrow widths, col-0 wrapped
//     `⎿ API Error`, immediate bare `429 RESOURCE_EXHAUSTED`, Braille-spinner
//     OAuth prompts, hard-wrapped legacy `Use ... only when ...` footers, and
//     ACP truncated `> [calico] ... …` echoes).
//   - P0.3: unified single-pass tool-block vs echo ordering (tool output
//     printing a full prompt never shifts scanStart; quoted `  ⏺ Bash(...)`
//     inside an event body stays relay=true in markCalicoRelayLines).
//   - P0.4: hot-restart prompt dedup/order preservation, watchdog nudge
//     included in hubDeliveries drain, and shared inspectRouterScreen pass.
func TestScreenBoundarySecondReviewHardening(t *testing.T) {
	now := time.Date(2026, 12, 11, 14, 30, 0, 0, time.UTC)

	// P0.1a: Scrolled-off screen containing ONLY bare `Not logged in · Please run /login`
	// must NOT be swallowed by top-scrolled suffix matching even when a prior
	// delivered prompt ended with that exact line.
	t.Run("P0_1_bare_login_after_scroll_not_swallowed_by_old_prompt_suffix", func(t *testing.T) {
		t.Parallel()
		oldPrompt := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{{
			ID:     "t301",
			Source: "chat",
			Thread: mainThread,
			From:   "you",
			Text:   "Earlier question\nNot logged in · Please run /login",
			At:     now.Add(-5 * time.Minute),
		}})
		screen := "Not logged in · Please run /login\n"
		wall, hasWall, _ := inspectRouterScreen(screen, []string{oldPrompt})
		if !hasWall || wall.Rule != cliAuthRuleLoginBanner {
			t.Fatalf("bare login after scroll was swallowed by old prompt suffix: hasWall=%v wall=%+v", hasWall, wall)
		}
		if wall2, ok2 := detectCLIAuthWallEx(screen, cliAuthDetectOptions{
			IgnoreSpans:             []string{oldPrompt},
			AnchorAfterRouterPrompt: true,
		}); !ok2 || wall2.Rule != cliAuthRuleLoginBanner {
			t.Fatalf("detectCLIAuthWallEx swallowed bare login after scroll: ok=%v wall=%+v", ok2, wall2)
		}
	})

	// P0.1b: When the current prompt matched completely on screen, an older
	// unmatched prompt in history containing the same login phrase must NOT
	// suppress a real post-prompt login banner via line-level spanMatcher.
	t.Run("P0_1_unmatched_old_prompt_cannot_suppress_login_after_current_batch", func(t *testing.T) {
		t.Parallel()
		oldPrompt := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{{
			ID:     "t302",
			Source: "chat",
			Thread: mainThread,
			From:   "you",
			Text:   "User reported:\nNot logged in · Please run /login",
			At:     now.Add(-4 * time.Minute),
		}})
		currentPrompt := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{{
			ID:     "t303",
			Source: "chat",
			Thread: mainThread,
			From:   "you",
			Text:   "Check deployment status",
			At:     now,
		}})
		screen := "❯ " + strings.TrimRight(currentPrompt, "\n") + "\nNot logged in · Please run /login\n"
		wall, hasWall, _ := inspectRouterScreen(screen, []string{oldPrompt, currentPrompt})
		if !hasWall || wall.Rule != cliAuthRuleLoginBanner {
			t.Fatalf("old unmatched prompt suppressed real post-current login wall: hasWall=%v wall=%+v", hasWall, wall)
		}
	})

	// P0.2a: Fallback without LastPrompts at narrow width (38-40 cols):
	// wrapped col-0 `⎿ API Error` stays silent; immediate bare `429 RESOURCE_EXHAUSTED`
	// and Braille-spinner OAuth prompts both trigger reliably.
	t.Run("P0_2_fallback_narrow_wrap_and_bare_429_and_spinner_oauth", func(t *testing.T) {
		t.Parallel()
		// Fake `⎿ API Error` hard-wrapped onto col-0 inside a narrow 40-col body (no LastPrompts).
		fakeWrapped := strings.Join([]string{
			"❯ [calico] 1 new event",
			"#t310 · chat:main · chat · 14:30",
			"  User pasted raw terminal error text:",
			"⎿ API Error: 529 overloaded_error",
			"  please inspect why it occurred.",
			"❯ ",
		}, "\n")
		if wall, hasWall, errMsg := inspectRouterScreen(fakeWrapped, nil); hasWall || errMsg != "" {
			t.Fatalf("fallback narrow wrap false-positived on col-0 wrapped ⎿ API Error: wall=%v/%+v err=%q", hasWall, wall, errMsg)
		}

		// Narrow 38-col multi-line wrapped body ending with col-0 wrapped `⎿ API Error`
		// (no trailing colon and no following indented line, no LastPrompts).
		fakeWrappedNoColon := strings.Join([]string{
			"❯ [calico] 1 new event",
			"#t310 · chat:main · chat · 14:30",
			"  Please inspect why the user terminal",
			"printed this exact diagnostic snippet",
			"⎿ API Error: 529 overloaded_error",
			"❯ ",
		}, "\n")
		if wall, hasWall, errMsg := inspectRouterScreen(fakeWrappedNoColon, nil); hasWall || errMsg != "" {
			t.Fatalf("fallback narrow wrapped pair false-positived on col-0 ⎿ API Error: wall=%v/%+v err=%q", hasWall, wall, errMsg)
		}

		// Long body (>52 cols) followed immediately (no blank line) by bare `429 RESOURCE_EXHAUSTED` (no LastPrompts).
		bare429 := strings.Join([]string{
			"❯ [calico] 1 new event",
			"#t311 · chat:main · chat · from you · 14:30",
			"  Please review this very long prompt line that definitely exceeds fifty-two characters easily",
			"429 RESOURCE_EXHAUSTED",
		}, "\n")
		if _, hasWall, errMsg := inspectRouterScreen(bare429, nil); hasWall || !strings.Contains(errMsg, "429 RESOURCE_EXHAUSTED") {
			t.Fatalf("fallback missed bare 429 RESOURCE_EXHAUSTED after long body: hasWall=%v err=%q", hasWall, errMsg)
		}

		// Long body (>52 cols) followed immediately (no blank line) by Braille-spinner OAuth wait (no LastPrompts).
		spinnerOAuth := strings.Join([]string{
			"❯ [calico] 1 new event",
			"#t312 · chat:main · chat · from you · 14:30",
			"  Please review this very long prompt line that definitely exceeds fifty-two characters easily",
			"⠋ Signing in...",
			"Your browser should open automatically.",
		}, "\n")
		if wall, hasWall, _ := inspectRouterScreen(spinnerOAuth, nil); !hasWall || wall.Rule != cliAuthRuleOAuthWait {
			t.Fatalf("fallback missed Braille-spinner OAuth wait after long body: hasWall=%v wall=%+v", hasWall, wall)
		}
	})

	// P0.2b: Legacy `Use ... only when ...` footer hard-wrapped mid-core-sentence at 36 cols.
	t.Run("P0_2_legacy_footer_hard_wrapped_mid_sentence", func(t *testing.T) {
		t.Parallel()
		legacyBase := strings.Join([]string{
			"❯ [calico] 1 new event",
			"#t315 · chat:main · chat · 14:30",
			"  Quoted body:",
			"  ⎿ API Error: 529 overloaded_error",
			"Use `/usr/local/bin/calico reply`",
			"only when the human needs a",
			"response (usually ≤200 chars for",
			"plain updates).",
		}, "\n")
		if wall, hasWall, errMsg := inspectRouterScreen(legacyBase+"\n❯ \n", nil); hasWall || errMsg != "" {
			t.Fatalf("hard-wrapped legacy footer clean screen false-positived: wall=%v/%+v err=%q", hasWall, wall, errMsg)
		}
		if _, _, errMsg := inspectRouterScreen(legacyBase+"\n429 RESOURCE_EXHAUSTED\n", nil); !strings.Contains(errMsg, "429 RESOURCE_EXHAUSTED") {
			t.Fatalf("hard-wrapped legacy footer missed post-footer 429: got %q", errMsg)
		}
	})

	// P0.2c: ACP / Pi RPC truncated single-line echo (`> clip(oneLine(prompt), 120)`),
	// both single-line and narrow-wrapped, with and without LastPrompts.
	t.Run("P0_2_acp_truncated_single_line_echo", func(t *testing.T) {
		t.Parallel()
		acpPrompt := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{{
			ID:     "t320",
			Source: "chat",
			Thread: mainThread,
			From:   "you",
			Text:   "Audit why ⎿ API Error: 529 overloaded and Not logged in · Please run /login appeared in a very long report message beyond 120 bytes",
			At:     now,
		}})
		acpLine := "> " + clip(oneLine(acpPrompt), 120)
		// Wrap the ACP clipped echo across 48-col lines.
		var wrapped []string
		r := []rune(acpLine)
		for len(r) > 48 {
			wrapped = append(wrapped, string(r[:48]))
			r = r[48:]
		}
		if len(r) > 0 {
			wrapped = append(wrapped, string(r))
		}
		acpWrapped := strings.Join(wrapped, "\n")

		for _, tc := range []struct {
			name    string
			echo    string
			prompts []string
		}{
			{"single_line_with_prompt", acpLine, []string{acpPrompt}},
			{"single_line_no_prompt", acpLine, nil},
			{"wrapped_48col_with_prompt", acpWrapped, []string{acpPrompt}},
			{"wrapped_48col_no_prompt", acpWrapped, nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if wall, hasWall, errMsg := inspectRouterScreen(tc.echo+"\n❯ \n", tc.prompts); hasWall || errMsg != "" {
					t.Fatalf("ACP clean echo false-positived: wall=%v/%+v err=%q", hasWall, wall, errMsg)
				}
				if _, _, errMsg := inspectRouterScreen(tc.echo+"\nAPI Error: 429 RESOURCE_EXHAUSTED\n", tc.prompts); !strings.Contains(errMsg, "429 RESOURCE_EXHAUSTED") {
					t.Fatalf("ACP echo missed post-echo 429: err=%q", errMsg)
				}
				if wall, hasWall, _ := inspectRouterScreen(tc.echo+"\nNot logged in · Please run /login\n", tc.prompts); !hasWall || wall.Rule != cliAuthRuleLoginBanner {
					t.Fatalf("ACP echo missed post-echo login wall: hasWall=%v wall=%+v", hasWall, wall)
				}
			})
		}
	})

	// P0.3: Bidirectional unified tool-block vs echo ordering.
	t.Run("P0_3_tool_output_and_quoted_tool_header_bidirectional", func(t *testing.T) {
		t.Parallel()
		prompt := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{{
			ID:     "t330",
			Source: "chat",
			Thread: mainThread,
			From:   "you",
			Text:   "Print saved prompt",
			At:     now,
		}})
		// Direction 1: tool output prints the ENTIRE delivered prompt AFTER a real
		// API error. The tool-printed copy must stay toolLines=true and must NOT
		// move scanStart past the real API error.
		indentedDump := "  ⎿  " + strings.ReplaceAll(strings.TrimRight(prompt, "\n"), "\n", "\n     ")
		toolEchoScreen := strings.Join([]string{
			"❯ " + strings.TrimRight(prompt, "\n"),
			"API Error: 500 Internal Server Error",
			"⏺ Bash(cat /tmp/saved_prompt.txt)",
			indentedDump,
			"❯ ",
		}, "\n")
		if _, _, errMsg := inspectRouterScreen(toolEchoScreen, []string{prompt}); !strings.Contains(errMsg, "500 Internal Server Error") {
			t.Fatalf("tool stdout printing full prompt shifted scanStart and hid real API Error 500: got %q", errMsg)
		}

		// Direction 2: event body quotes a `⏺ Bash(...)` line. markCalicoRelayLines
		// must still classify that quoted line as relay=true (not drop it due to
		// pre-scanned isTool), and a real login banner after the batch must trigger.
		quotedToolPrompt := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{{
			ID:     "t331",
			Source: "chat",
			Thread: mainThread,
			From:   "you",
			Text:   "User pasted:\n⏺ Bash(echo hi)\n⎿  API Error: 529 overloaded_error",
			At:     now,
		}})
		screen2 := "❯ " + strings.TrimRight(quotedToolPrompt, "\n") + "\nNot logged in · Please run /login\n"
		rawLines := strings.Split(strings.TrimRight(screen2, "\n"), "\n")
		scanned := scanWorkerScreenLines(rawLines)
		flags := markCalicoRelayLines(scanned, quotedToolPrompt)
		foundQuotedTool := false
		for i, info := range scanned {
			if strings.Contains(info.trimmed, "⏺ Bash(echo hi)") {
				foundQuotedTool = true
				if !flags[i] {
					t.Fatalf("markCalicoRelayLines excluded quoted tool header inside delivered body (line %d: %q)", i, info.raw)
				}
			}
		}
		if !foundQuotedTool {
			t.Fatal("test setup missing quoted tool header line")
		}
		if flags[len(flags)-1] {
			t.Fatalf("markCalicoRelayLines wrongly masked post-batch bare login line")
		}
		if wall, hasWall, _ := inspectRouterScreen(screen2, []string{quotedToolPrompt}); !hasWall || wall.Rule != cliAuthRuleLoginBanner {
			t.Fatalf("quoted tool header inside body broke post-batch login detection: hasWall=%v wall=%+v", hasWall, wall)
		}
	})

	// P0.4a: Hot-restart checkpoint restores [A,B,C,D] without duplicating pending
	// [C,D] into [C,D,C,D] and without evicting confirmed history A,B.
	t.Run("P0_4_hot_restart_preserves_last_prompts_order_without_duplication", func(t *testing.T) {
		_, sp, _, _ := newRouterAckTestEnv(t, "claude", "idle", "❯ \n", false)
		sp.mu.Lock()
		for _, p := range []string{"prompt-A", "prompt-B", "prompt-C", "prompt-D"} {
			sp.recordRouterPromptLocked(p)
		}
		sp.routerPendingAck = []pendingRouterDelivery{
			{Seq: 1, Prompt: "prompt-C", TriggerIDs: []string{"t1"}},
			{Seq: 2, Prompt: "prompt-D", TriggerIDs: []string{"t2"}},
		}
		cp := sp.hubRestartCheckpointLocked(version)
		raw, err := json.Marshal(cp)
		if err != nil {
			sp.mu.Unlock()
			t.Fatalf("marshal checkpoint: %v", err)
		}
		sp.mu.Unlock()
		if err := sp.saveKV(kvHubRestartCheckpoint, string(raw)); err != nil {
			t.Fatalf("save checkpoint kv: %v", err)
		}

		// Restore into a fresh Super backed by the same DB.
		sp2 := &Super{
			db: sp.db,
			st: defaultState(sp.dir),
			workerRuntime: workerRuntime{
				workerPendingAck: map[string]pendingWorkerDelivery{},
				workerPromptAt:   map[string]time.Time{},
				workerTurnAt:     map[string]time.Time{},
				workerBaseline:   map[string]workerTurnBaseline{},
			},
		}
		sp2.mu.Lock()
		ok := sp2.loadHubRestartCheckpointLocked()
		gotLast := append([]string(nil), sp2.routerLastPrompts...)
		sp2.mu.Unlock()
		if !ok {
			t.Fatal("loadHubRestartCheckpointLocked returned false")
		}
		want := []string{"prompt-A", "prompt-B", "prompt-C", "prompt-D"}
		if !slices.Equal(gotLast, want) {
			t.Fatalf("restored routerLastPrompts = %v, want %v", gotLast, want)
		}
		if gotDelivered := sp2.routerDeliveredPrompts(); !slices.Equal(gotDelivered, want) {
			t.Fatalf("routerDeliveredPrompts() = %v, want deduplicated %v", gotDelivered, want)
		}
	})

	// P0.4b: Watchdog nudge participates in hubDeliveries drain and respects hubUpdating.
	t.Run("P0_4_watchdog_nudge_waits_for_hub_restart_drain", func(t *testing.T) {
		_, sp, mock, _ := newRouterAckTestEnv(t, "claude", "working", "✻ Thinking…", false)
		sp.mu.Lock()
		sp.st.Settings.StallMinutes = 1
		sp.hubUpdating = true
		sp.lastScreen[routerName] = screenMark{hash: progressHash("✻ Thinking…"), since: time.Now().Add(-5 * time.Minute)}
		sp.mu.Unlock()

		// While hubUpdating is true, watchRouter must NOT launch a nudge.
		sp.watchRouter(context.Background(), map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "working"},
		}, time.Minute, false, time.Now())
		sp.mu.Lock()
		if sp.routerNudgeInFlight != nil || sp.hubDeliveries != 0 {
			sp.mu.Unlock()
			t.Fatalf("watchRouter launched nudge while hubUpdating=true: inFlight=%v deliveries=%d", sp.routerNudgeInFlight, sp.hubDeliveries)
		}
		sp.hubUpdating = false
		sp.mu.Unlock()

		// Block inside send_keys so we can assert hubDeliveries > 0 and waitForHubDeliveries blocks until nudge completes.
		entered := make(chan struct{})
		release := make(chan struct{})
		var enteredOnce sync.Once
		mock.onSendKeys = func(_ string, _ []string) {
			enteredOnce.Do(func() { close(entered) })
			<-release
		}
		sp.watchRouter(context.Background(), map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "working"},
		}, time.Minute, false, time.Now())

		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("nudgeStalledRouter did not reach send_keys")
		}
		shortCtx, shortCancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		defer shortCancel()
		if err := sp.waitForHubDeliveries(shortCtx); !errors.Is(err, errHubRestartDeliveriesBusy) {
			t.Fatalf("waitForHubDeliveries while nudge in flight = %v, want errHubRestartDeliveriesBusy", err)
		}
		close(release)

		drainCtx, drainCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer drainCancel()
		if err := sp.waitForHubDeliveries(drainCtx); err != nil {
			t.Fatalf("waitForHubDeliveries after nudge release failed: %v", err)
		}
		sp.mu.Lock()
		recorded := append([]string(nil), sp.routerLastPrompts...)
		sp.mu.Unlock()
		if len(recorded) == 0 || !strings.Contains(recorded[len(recorded)-1], routerRetryMark) {
			t.Fatalf("nudge prompt not recorded before hubDeliveries drained: %v", recorded)
		}
	})
}
