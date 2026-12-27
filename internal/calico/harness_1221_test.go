package calico

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestHarness1221DreamBudgetSplitAndDynamicWindow(t *testing.T) {
	resetHistoryForTest(t)

	t.Run("dreamSessionLogBudget scales by window and preserves 240KiB small/unknown fallback", func(t *testing.T) {
		cases := []struct {
			win  int
			want int
		}{
			{0, 240 << 10},
			{128000, 240 << 10},
			{200000, 240 << 10},
			{400000, 384 << 10},
			{500000, 576 << 10},
			{512000, 576 << 10},
			{900000, 640 << 10},
			{1000000, 640 << 10},
		}
		for _, tc := range cases {
			if got := dreamSessionLogBudget(tc.win); got != tc.want {
				t.Fatalf("dreamSessionLogBudget(%d) = %d, want %d", tc.win, got, tc.want)
			}
		}
	})

	t.Run("routine event flood never evicts human or Calico chat messages", func(t *testing.T) {
		_, sp, _ := newWorkerErrTestEnv(t, nil)
		base := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
		sp.setLastDream(base.Add(-time.Hour))

		sp.mu.Lock()
		sp.st.Entries = append(sp.st.Entries,
			&Entry{ID: "e1", Role: "user", Thread: mainThread, At: base, Text: "MORNING_HUMAN_PRIORITY_NOTE"},
			&Entry{ID: "e2", Role: "calico", Thread: mainThread, At: base.Add(time.Minute), Text: "MORNING_CALICO_REPLY_NOTE"},
		)
		// Add 650 routine event rows (more than old 500-line cap), including consecutive duplicates.
		for i := 0; i < 650; i++ {
			txt := fmt.Sprintf("worker w%d 完成了一轮", i)
			if i >= 100 && i < 110 {
				txt = "routine heartbeat ok"
			}
			sp.st.Entries = append(sp.st.Entries, &Entry{
				ID: fmt.Sprintf("ev%d", i), Role: "event", Thread: mainThread,
				At: base.Add(time.Duration(i+2) * time.Minute), Text: txt, Tone: "done",
			})
		}
		sp.st.Entries = append(sp.st.Entries,
			&Entry{ID: "e999", Role: "user", Thread: mainThread, At: base.Add(12 * time.Hour), Text: "EVENING_HUMAN_CHECKIN"},
		)
		sp.mu.Unlock()

		if err := sp.writeDreamInput(); err != nil {
			t.Fatalf("writeDreamInput: %v", err)
		}
		raw, err := os.ReadFile(filepath.Join(sp.routerDir(), "dream", "input.md"))
		if err != nil {
			t.Fatal(err)
		}
		content := string(raw)
		for _, want := range []string{
			"MORNING_HUMAN_PRIORITY_NOTE",
			"MORNING_CALICO_REPLY_NOTE",
			"EVENING_HUMAN_CHECKIN",
			"older routine events omitted; human/Calico chat preserved",
		} {
			if !strings.Contains(content, want) {
				t.Fatalf("dream/input.md missing %q", want)
			}
		}
		// Consecutive identical routine events outside eviction window or within kept tail fold with (×N).
		// Verify earliest routine event was trimmed while newest survived.
		if strings.Contains(content, "worker w0 完成了一轮") {
			t.Fatal("oldest routine event should be trimmed by independent event cap")
		}
		if !strings.Contains(content, "worker w649 完成了一轮") {
			t.Fatal("newest routine event should be preserved")
		}
		// Check chronological order: morning human before evening human.
		if strings.Index(content, "MORNING_HUMAN_PRIORITY_NOTE") >= strings.Index(content, "EVENING_HUMAN_CHECKIN") {
			t.Fatal("merged chat/event lines lost chronological order")
		}
	})

	t.Run("large window retains daytime sessions while small window keeps 240KiB cap, and strips inline/timer noise", func(t *testing.T) {
		_, sp, _ := newWorkerErrTestEnv(t, nil)
		base := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
		sp.setLastDream(base.Add(-time.Hour))

		// Build 3 router sessions (~115 KiB each -> ~345 KiB total: >240 KiB, <576 KiB).
		// Session 1 also contains duplicate session_start_inline block and a no-op timer turn + actionable timer turn.
		inlineBlock := "[calico] Session start. Read memory.\n\n" +
			sessionStartInlineStartMarker + "\n=== memory/instructions.md ===\n" +
			strings.Repeat("REPEATED_INLINE_RULE_LINE\n", 80) +
			sessionStartInlineEndMarker + "\n\n[calico] 1 new event\n\n#t10 · chat:main · chat · from you · 09:05\n  SESSION_ONE_REAL_EVENT"

		makeBigMsgs := func(tag string, firstUser string) []map[string]any {
			msgs := []map[string]any{
				{"type": "user", "text": firstUser},
				{"type": "assistant", "text": tag + " initial reply"},
			}
			// No-op timer turn (read-only tool only, no reply/spawn/edit).
			msgs = append(msgs,
				map[string]any{"type": "user", "text": "[calico] 1 new event\n\n#t11 · chat:main · timer · from m1 · 09:30\n  NOOP_TIMER_POLL_" + tag},
				map[string]any{"type": "tool", "id": "t-ro-" + tag, "title": "Bash", "kind": "command", "input": "calico list", "output": "all idle", "status": "done"},
				map[string]any{"type": "assistant", "text": "静默无新增 " + tag},
			)
			// Actionable timer turn (runs calico reply).
			msgs = append(msgs,
				map[string]any{"type": "user", "text": "[calico] 1 new event\n\n#t12 · chat:main · timer · from m2 · 09:45\n  ACTIONABLE_TIMER_" + tag},
				map[string]any{"type": "tool", "id": "t-act-" + tag, "title": "Bash", "kind": "command", "input": `calico reply --re #t12 "alert"`, "output": `{"ok":true}`, "status": "done"},
				map[string]any{"type": "assistant", "text": "已汇报异常 " + tag},
			)
			// Pad to ~115 KiB with substantive user/assistant turns.
			chunk := strings.Repeat("substantive reasoning payload "+tag+" ", 35)
			for i := 0; i < 42; i++ {
				msgs = append(msgs,
					map[string]any{"type": "user", "text": fmt.Sprintf("[calico] 1 new event\n\n#t%d · chat:main · chat · from you\n  turn %d %s", 100+i, i, chunk)},
					map[string]any{"type": "assistant", "text": fmt.Sprintf("reply %d %s", i, chunk)},
				)
			}
			return msgs
		}

		for i, tag := range []string{"SESS_MORNING", "SESS_NOON", "SESS_EVENING"} {
			sid := fmt.Sprintf("router-dream-%d", i+1)
			firstU := "[calico] 1 new event\n\n#t1 · chat:main · chat · from you\n  start " + tag
			if i == 0 {
				firstU = inlineBlock
			}
			writeACPTestTranscript(t, sp, "cursor", sid, "", makeBigMsgs(tag, firstU))
			sp.s.remember(&Ended{
				Kind: "cursor", Cwd: sp.routerDir(), Name: routerName, Session: sid,
				Ended: base.Add(time.Duration(i+1) * 3 * time.Hour),
				Title: "Router " + tag,
			})
		}

		// 1) Small 200K window -> 240 KiB cap omits SESS_MORNING.
		sp.mu.Lock()
		sp.st.Settings.RouterKind = "cursor"
		sp.dream = &dreamRun{window: 200000}
		sp.mu.Unlock()
		if err := sp.writeDreamInput(); err != nil {
			t.Fatalf("writeDreamInput(200K): %v", err)
		}
		smallRaw, err := os.ReadFile(filepath.Join(sp.routerDir(), "dream", "input.md"))
		if err != nil {
			t.Fatal(err)
		}
		smallTxt := string(smallRaw)
		if !strings.Contains(smallTxt, "older sessions left out for length") || strings.Contains(smallTxt, "### Router SESS_MORNING") {
			t.Fatalf("200K window should omit oldest session under 240KiB budget (len=%d)", len(smallTxt))
		}
		if !strings.Contains(smallTxt, "### Router SESS_EVENING") {
			t.Fatal("200K window should retain newest session")
		}

		// 2) Large 512K window -> 576 KiB cap retains ALL 3 sessions including SESS_MORNING,
		//    with repeated session_start_inline and no-op timer turns stripped.
		sp.mu.Lock()
		sp.dream = &dreamRun{window: 512000}
		sp.mu.Unlock()
		if err := sp.writeDreamInput(); err != nil {
			t.Fatalf("writeDreamInput(512K): %v", err)
		}
		largeRaw, err := os.ReadFile(filepath.Join(sp.routerDir(), "dream", "input.md"))
		if err != nil {
			t.Fatal(err)
		}
		largeTxt := string(largeRaw)
		for _, want := range []string{
			"### Router SESS_MORNING",
			"### Router SESS_NOON",
			"### Router SESS_EVENING",
			"SESSION_ONE_REAL_EVENT",
			"ACTIONABLE_TIMER_SESS_MORNING",
			"(1 no-op timer turns omitted.)",
		} {
			if !strings.Contains(largeTxt, want) {
				t.Fatalf("512K dream/input.md missing %q", want)
			}
		}
		for _, forbid := range []string{
			"REPEATED_INLINE_RULE_LINE",
			sessionStartInlineStartMarker,
			"NOOP_TIMER_POLL_SESS_MORNING",
			"NOOP_TIMER_POLL_SESS_EVENING",
		} {
			if strings.Contains(largeTxt, forbid) {
				t.Fatalf("512K dream/input.md leaked stripped noise %q", forbid)
			}
		}
	})
}

func TestDreamWindow(t *testing.T) {
	_, sp, _ := newWorkerErrTestEnv(t, nil)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	st := &sp.st.Settings
	window := func() int { return sp.dreamWindowLocked() }

	st.RouterKind, st.RouterModel, st.WorkerKind, st.WorkerModel = "claude", "opus", "codex", "gpt"
	if got := window(); got != 200000 {
		t.Fatalf("unmeasured = %d, want the declared 200000", got)
	}
	sp.routerUsage.Window = 1000000 // what Claude Code reports of the router's own model
	if got := window(); got != 1000000 {
		t.Fatalf("router's model = %d, want the measured 1000000", got)
	}
	st.WorkerKind, st.WorkerModel = "claude", "sonnet" // the Dream runs on the worker's
	if got := window(); got != 200000 {
		t.Fatalf("worker's model = %d, want its own 200000", got)
	}
	st.WorkerModel = "sonnet[1m]"
	if got := window(); got != 1000000 {
		t.Fatalf("worker's 1M model = %d, want 1000000", got)
	}
}

func TestKeepDreamLines(t *testing.T) {
	ev := func(s string) dreamLine { return dreamLine{head: "- ", text: s, event: true} }
	bad := ev("boom")
	bad.isErr = true
	kept, omitted := keepDreamLines([]dreamLine{ev("tick"), {head: "- ", text: "hi"}, ev("tick"), ev("tick"), bad, bad, ev("tick")})
	if want := []string{"- hi", "- tick (×3)", "- boom", "- boom", "- tick"}; !slices.Equal(kept, want) || omitted != 0 {
		t.Fatalf("kept %q omitted %d, want %q", kept, omitted, want)
	}
}

func TestDreamToolActs(t *testing.T) {
	for in, want := range map[string]bool{
		"calico list": false, "/home/u/.local/bin/calico show w12 --screen": false, "calico timer ls": false, "calico session list foo": false,
		"cat ~/.calico/router/memory/okr.md": false, "calico list && calico topic close x": true, "calico queue cancel t1": true,
		`"/opt/my bin/calico" say hi`: true, "calico timer run weekly_review": true, "echo x > notes.md": true, "git push": true,
		"calico reply list is ready": true, "calico spawn show it": true, "gh pr merge 12": true, "curl -X POST https://example.com": true,
		"python3 scripts/fix.py": true, "echo $(calico say hi)": true, "cat a.md 2>/dev/null | head -5; git -C x push": true,
		"calico list 2>&1 | grep w59 && cat notes.md": false, "git log -3\ncalico quota": false, "": true,
	} {
		if got := dreamToolActs(&Message{Kind: "tool", Name: "Bash", Input: in}); got != want {
			t.Errorf("dreamToolActs(%q) = %v, want %v", in, got, want)
		}
	}
	// What a transcript keeps of a long command, and of one past keeping.
	for n, want := range map[int]bool{100: false, 600: false, 3000: true} {
		cmd, _ := json.Marshal(map[string]string{"command": "calico list\necho " + strings.Repeat("x", n)})
		if m := buildToolMessage("Bash", cmd); dreamToolActs(m) != want {
			t.Errorf("a %d-byte read: acts = %v, want %v", n, !want, want)
		}
	}
	cmd, _ := json.Marshal(map[string]string{"command": "calico list; echo " + strings.Repeat("x", 500) + "; calico reply done"})
	if !dreamToolActs(buildToolMessage("Bash", cmd)) {
		t.Error("a reply far into a long command must count")
	}
	if !dreamToolActs(&Message{Kind: "tool", Name: "mcp__calico__send"}) || !dreamToolActs(&Message{Kind: "tool", Name: "Read", Error: true}) || dreamToolActs(&Message{Kind: "tool", Name: "Read"}) {
		t.Error("an unknown tool and a failed one count as acting, a read does not")
	}
}
