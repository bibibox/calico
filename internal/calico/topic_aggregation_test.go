package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func TestWorkerEventTopicPassthroughAndZeroBreakage(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Now()
	sp := &Super{
		s:    &Server{home: dir},
		dir:  dir,
		bin:  "calico",
		st:   defaultState(dir),
		subs: map[chan struct{}]bool{},
	}

	sp.mu.Lock()
	sp.st.Workers["wk-topic"] = &Worker{
		Name:      "wk-topic",
		Thread:    mainThread,
		Kind:      "claude",
		Status:    "working",
		CreatedAt: now.Add(-20 * time.Minute),
		Topic:     "数据卡问题梳理",
	}
	sp.st.Workers["wk-plain"] = &Worker{
		Name:      "wk-plain",
		Thread:    mainThread,
		Kind:      "claude",
		Status:    "working",
		CreatedAt: now.Add(-15 * time.Minute),
	}
	origEntry := sp.addEntryLocked("user", mainThread, "帮我看看构建失败原因", "", "")
	origEntry.Topic = "回绑原话题"
	sp.st.Workers["wk-origin-fallback"] = &Worker{
		Name:        "wk-origin-fallback",
		Thread:      mainThread,
		Kind:        "claude",
		Status:      "working",
		CreatedAt:   now.Add(-10 * time.Minute),
		OriginEntry: origEntry.ID,
	}
	sp.mu.Unlock()

	// 1) Report from tagged worker carries Topic and preserves existing report parser behavior.
	if err := sp.Report("wk-topic", "已完成排查并修复回归。"); err != nil {
		t.Fatalf("Report(wk-topic): %v", err)
	}
	sp.mu.Lock()
	repTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
	turnTrig := sp.ingestLocked("worker", mainThread, "wk-topic",
		"worker wk-topic finished a turn. Last message:\n所有单测已通过。", "", "", "wk-topic")
	blockedTrig := sp.ingestLocked("worker", mainThread, "wk-topic",
		"worker wk-topic is BLOCKED on a dialog in its terminal (note). Screen:\nAllow tool?\nIf the answer follows from what the human asked, answer it yourself.", "", "", "wk-topic")
	exitedTrig := sp.ingestLocked("worker", mainThread, "wk-topic",
		"worker wk-topic exited (its herdr pane is gone).", "", "", "wk-topic")
	watchdogTrig := sp.ingestLocked("system", mainThread, "watchdog",
		"watchdog: worker wk-topic has shown no visible progress for 10 min while 'working'. Inspect with `calico show wk-topic`.", "", "", "wk-topic")
	spilledTrig := sp.ingestLocked("worker", mainThread, "wk-topic",
		"report from wk-topic:\n"+strings.Repeat("详细排查日志输出记录，", 850), "", "", "wk-topic")
	// Worker-directed brief must NOT inherit worker topic on the inbound worker prompt.
	workerBriefTrig := sp.ingestLocked("system", mainThread, routerName, "Do task body", "", "wk-topic", "wk-topic")
	sp.mu.Unlock()

	for _, tc := range []struct {
		label string
		trig  *Trigger
	}{
		{"report", repTrig},
		{"finished_turn", turnTrig},
		{"blocked", blockedTrig},
		{"exited", exitedTrig},
		{"watchdog", watchdogTrig},
		{"spilled_report", spilledTrig},
	} {
		if tc.trig == nil {
			t.Fatalf("%s trigger is nil", tc.label)
		}
		if tc.trig.Topic != "数据卡问题梳理" {
			t.Fatalf("%s trigger Topic = %q, want 数据卡问题梳理", tc.label, tc.trig.Topic)
		}
		prompt := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{tc.trig})
		if !strings.Contains(prompt, " · [topic: 数据卡问题梳理] · ") {
			t.Fatalf("%s prompt missing [topic: 数据卡问题梳理] header:\n%s", tc.label, prompt)
		}
		shown, ok := sp.Show(tc.trig.ID)
		if !ok || !strings.Contains(shown, "topic: 数据卡问题梳理\n") {
			t.Fatalf("Show(%s) missing topic line (ok=%v):\n%s", tc.label, ok, shown)
		}
	}
	if !strings.Contains(formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{spilledTrig}), "[spilled; run `calico show "+spilledTrig.ID+"`]") {
		t.Fatalf("expected oversized report to spill while keeping [topic: ...] in header")
	}
	if workerBriefTrig.Topic != "" {
		t.Fatalf("worker-directed brief trigger should keep empty Topic, got %q", workerBriefTrig.Topic)
	}

	// Zero breakage of existing trigger text parsers & quotes.
	if !isWorkerTurnFinishedTrigger(turnTrig) {
		t.Fatalf("isWorkerTurnFinishedTrigger(turnTrig) = false, want true")
	}
	sp.mu.Lock()
	qRep := sp.quoteLocked(repTrig.ID)
	qTurn := sp.quoteLocked(turnTrig.ID)
	qBlk := sp.quoteLocked(blockedTrig.ID)
	qExit := sp.quoteLocked(exitedTrig.ID)
	qWd := sp.quoteLocked(watchdogTrig.ID)
	sp.mu.Unlock()
	if qRep == nil || qRep.Text != "已完成排查并修复回归。" {
		t.Fatalf("report quote broken: %+v", qRep)
	}
	if qTurn == nil || qTurn.Text != "所有单测已通过。" {
		t.Fatalf("finished-turn quote broken: %+v", qTurn)
	}
	if qBlk == nil || !strings.HasPrefix(qBlk.Text, "等你确认：Allow tool?") {
		t.Fatalf("blocked quote broken: %+v", qBlk)
	}
	if qExit == nil || qExit.Text != "已退出" {
		t.Fatalf("exited quote broken: %+v", qExit)
	}
	if qWd == nil || !strings.Contains(qWd.Text, "no visible progress") {
		t.Fatalf("watchdog quote broken: %+v", qWd)
	}

	// 2) Untagged worker links its entry and omits the empty topic in the prompt, JSON, and Show.
	if err := sp.Report("wk-plain", "普通汇报内容"); err != nil {
		t.Fatalf("Report(wk-plain): %v", err)
	}
	sp.mu.Lock()
	plainTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
	sp.mu.Unlock()
	if plainTrig.Topic != "" {
		t.Fatalf("plain worker trigger Topic = %q, want empty", plainTrig.Topic)
	}
	rawPlain, _ := json.Marshal(plainTrig)
	if strings.Contains(string(rawPlain), `"topic"`) {
		t.Fatalf("empty Trigger.Topic must be omitted from JSON: %s", rawPlain)
	}
	plainPrompt := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{plainTrig})
	if strings.Contains(plainPrompt, "[topic:") {
		t.Fatalf("untagged worker prompt should not include [topic:]:\n%s", plainPrompt)
	}
	if plainTrig.Entry == "" {
		t.Fatal("worker report trigger must reference its entry")
	}
	wantPlainHeader := fmt.Sprintf("#%s · %s · worker · from wk-plain · entry %s · %s\n", plainTrig.ID, mainThread, plainTrig.Entry, plainTrig.At.Format("15:04"))
	if !strings.Contains(plainPrompt, wantPlainHeader) {
		t.Fatalf("untagged worker header altered:\nwant substring: %q\ngot:\n%s", wantPlainHeader, plainPrompt)
	}
	if shownPlain, ok := sp.Show(plainTrig.ID); !ok || strings.Contains(shownPlain, "\ntopic: ") {
		t.Fatalf("Show(plainTrig) should omit topic line:\n%s", shownPlain)
	}

	// 3) Worker with empty Topic falls back to its backbound OriginEntry's Topic.
	if err := sp.Report("wk-origin-fallback", "已修复依赖锁冲突"); err != nil {
		t.Fatalf("Report(wk-origin-fallback): %v", err)
	}
	sp.mu.Lock()
	fbTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
	sp.mu.Unlock()
	if fbTrig.Topic != "回绑原话题" {
		t.Fatalf("origin fallback trigger Topic = %q, want 回绑原话题", fbTrig.Topic)
	}
	if got := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{fbTrig}); !strings.Contains(got, " · [topic: 回绑原话题] · ") {
		t.Fatalf("origin fallback prompt missing topic header:\n%s", got)
	}

	// 4) Legacy queued trigger (Topic == "") still resolves worker topic during deliver() and Show().
	var deliveredMu sync.Mutex
	var deliveredPrompt string
	mockDial := func(ctx context.Context) (net.Conn, error) {
		c1, c2 := net.Pipe()
		go func() {
			defer c2.Close()
			rd := bufio.NewReader(c2)
			line, err := rd.ReadBytes('\n')
			if err != nil {
				return
			}
			var req struct {
				ID     string         `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if json.Unmarshal(line, &req) != nil {
				return
			}
			if req.Method == "agent.prompt" {
				if p, ok := req.Params["text"].(string); ok {
					deliveredMu.Lock()
					deliveredPrompt = p
					deliveredMu.Unlock()
				}
			}
			resp, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{"ok": true}})
			_, _ = c2.Write(append(resp, '\n'))
		}()
		return c1, nil
	}
	herdr := newHerdr(filepath.Join(dir, "mock-herdr.sock"), "devbox", dir)
	herdr.local.conn.dial = mockDial
	sp.s = &Server{herdr: herdr, home: dir, web: fstest.MapFS{}}
	legacyTrig := &Trigger{
		ID:      "t999",
		Source:  "worker",
		Thread:  mainThread,
		From:    "wk-topic",
		Ref:     "wk-topic",
		Text:    "worker wk-topic exited (its herdr pane is gone).",
		At:      now,
		Action:  "respond",
		Status:  "queued",
		Targets: []string{routerName},
	}
	sp.mu.Lock()
	sp.st.Triggers = append(sp.st.Triggers, legacyTrig)
	sp.mu.Unlock()
	if shownLegacy, ok := sp.Show(legacyTrig.ID); !ok || !strings.Contains(shownLegacy, "topic: 数据卡问题梳理\n") {
		t.Fatalf("Show(legacyTrig) missing fallback worker topic:\n%s", shownLegacy)
	}
	sp.deliver(context.Background(), routerName, []*Trigger{legacyTrig})
	deliveredMu.Lock()
	gotDelivered := deliveredPrompt
	deliveredMu.Unlock()
	if !strings.Contains(gotDelivered, " · from wk-topic · [topic: 数据卡问题梳理] · ") {
		t.Fatalf("deliver() did not resolve worker topic for legacy trigger:\n%s", gotDelivered)
	}
}

func TestMessagesMDActiveTopics24hWindow(t *testing.T) {
	t.Parallel()

	// A) When no topics exist in the last 24h, messages.md keeps its exact original format (no Active topics line).
	t.Run("no topics omits active topics line", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		sp := &Super{s: &Server{home: dir}, dir: dir, st: defaultState(dir), subs: map[chan struct{}]bool{}}
		now := time.Now()
		sp.mu.Lock()
		e := sp.addEntryLocked("calico", mainThread, "无话题普通回复", "", "")
		e.At = now.Add(-5 * time.Minute)
		old := sp.addEntryLocked("calico", mainThread, "超过 24 小时的话题", "", "")
		old.At = now.Add(-26 * time.Hour)
		old.Topic = "过期旧话题"
		sp.mu.Unlock()

		sp.writeMessages()
		b, err := os.ReadFile(filepath.Join(sp.memDir(), "messages.md"))
		if err != nil {
			t.Fatalf("read messages.md: %v", err)
		}
		got := string(b)
		if strings.Contains(got, "Active topics") {
			t.Fatalf("messages.md should omit Active topics when none within 24h:\n%s", got)
		}
		if !strings.Contains(got, "[chat:main] 无话题普通回复") {
			t.Fatalf("messages.md missing plain reply:\n%s", got)
		}
	})

	// B) Rolled-off topic (>10 replies ago) + active worker topic + case-insensitive dedup + 24h expiry.
	t.Run("rolls off recent 10 but stays in 24h active topics line", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		sp := &Super{s: &Server{home: dir}, dir: dir, st: defaultState(dir), subs: map[chan struct{}]bool{}}
		now := time.Now()

		sp.mu.Lock()
		expired := sp.addEntryLocked("calico", mainThread, "昨天的回复", "", "")
		expired.At = now.Add(-25 * time.Hour)
		expired.Topic = "昨日过期话题"

		rolledOff := sp.addEntryLocked("calico", mainThread, "已派出 worker 排查文档问题", "", "")
		rolledOff.At = now.Add(-40 * time.Minute)
		rolledOff.Topic = "早期长任务话题"

		caseOld := sp.addEntryLocked("calico", mainThread, "排查 auth 首次回复", "", "")
		caseOld.At = now.Add(-35 * time.Minute)
		caseOld.Topic = "Auth Fix"

		// Push rolledOff and caseOld out of the 10-line recent replies window.
		for i := 0; i < 12; i++ {
			e := sp.addEntryLocked("calico", mainThread, fmt.Sprintf("后续杂项回复 #%d", i+1), "", "")
			e.At = now.Add(-time.Duration(25-i) * time.Minute)
			if i == 11 {
				e.Topic = "auth fix" // newer casing must win dedup
			}
		}

		sp.st.Workers["wk-live"] = &Worker{
			Name:      "wk-live",
			Thread:    mainThread,
			Kind:      "claude",
			Status:    "working",
			CreatedAt: now.Add(-30 * time.Minute),
			Topic:     "长跑工人话题",
		}
		sp.st.Workers["wk-old-ended"] = &Worker{
			Name:      "wk-old-ended",
			Thread:    mainThread,
			Kind:      "claude",
			Status:    "gone",
			Ended:     true,
			CreatedAt: now.Add(-30 * time.Hour),
			Topic:     "过期工人话题",
		}
		sp.mu.Unlock()

		sp.writeMessages()
		b, err := os.ReadFile(filepath.Join(sp.memDir(), "messages.md"))
		if err != nil {
			t.Fatalf("read messages.md: %v", err)
		}
		msgMD := string(b)

		// Confirm rolledOff is no longer in the 10-line recent replies section.
		if strings.Contains(msgMD, "已派出 worker 排查文档问题") {
			t.Fatalf("expected rolledOff reply to scroll out of recent 10 lines:\n%s", msgMD)
		}
		// Locate the Active topics line.
		var activeLine string
		for _, line := range strings.Split(msgMD, "\n") {
			if strings.HasPrefix(line, "Active topics (last 24h") {
				activeLine = line
				break
			}
		}
		if activeLine == "" {
			t.Fatalf("messages.md missing Active topics line:\n%s", msgMD)
		}
		wantOrder := "auth fix | 长跑工人话题 | 早期长任务话题"
		if !strings.HasSuffix(activeLine, ": "+wantOrder) {
			t.Fatalf("Active topics line = %q, want suffix %q", activeLine, ": "+wantOrder)
		}
		for _, forbidden := range []string{"昨日过期话题", "过期工人话题", "Auth Fix"} {
			if strings.Contains(activeLine, forbidden) {
				t.Fatalf("Active topics line must not contain %q:\n%s", forbidden, activeLine)
			}
		}
	})

	// C) Cap at 45 deduplicated topics (newest first) and keep output compact.
	t.Run("caps at 45 deduplicated topics newest first", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		sp := &Super{s: &Server{home: dir}, dir: dir, st: defaultState(dir), subs: map[chan struct{}]bool{}}
		now := time.Now()
		sp.mu.Lock()
		for i := 1; i <= 55; i++ {
			e := sp.addEntryLocked("calico", mainThread, fmt.Sprintf("reply %d", i), "", "")
			e.At = now.Add(-time.Duration(56-i) * time.Minute)
			e.Topic = fmt.Sprintf("活跃话题%02d", i)
		}
		sp.mu.Unlock()

		sp.writeMessages()
		b, err := os.ReadFile(filepath.Join(sp.memDir(), "messages.md"))
		if err != nil {
			t.Fatalf("read messages.md: %v", err)
		}
		var activeLine string
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "Active topics (last 24h") {
				activeLine = line
				break
			}
		}
		if activeLine == "" {
			t.Fatalf("missing Active topics line:\n%s", string(b))
		}
		_, rhs, ok := strings.Cut(activeLine, ": ")
		if !ok {
			t.Fatalf("malformed Active topics line: %q", activeLine)
		}
		parts := strings.Split(rhs, " | ")
		if len(parts) != recentTopicsMax {
			t.Fatalf("got %d active topics, want %d: %v", len(parts), recentTopicsMax, parts)
		}
		if parts[0] != "活跃话题55" || parts[len(parts)-1] != "活跃话题11" {
			t.Fatalf("unexpected topic ordering/capping: first=%q last=%q", parts[0], parts[len(parts)-1])
		}
		if strings.Contains(activeLine, "活跃话题10") {
			t.Fatalf("oldest topic beyond cap 45 should be omitted: %s", activeLine)
		}
		if len(activeLine) > recentTopicsMaxBytes+128 {
			t.Fatalf("Active topics line too large (%d bytes): %s", len(activeLine), activeLine)
		}
	})

	// D) High-volume 24h burst (>600 entries trimmed into SQLite) still recovers earlier 24h topic.
	t.Run("recovers trimmed 24h topic from SQLite", func(t *testing.T) {
		t.Parallel()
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
		sp := &Super{s: &Server{home: dir}, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
		now := time.Now()
		sp.mu.Lock()
		early := sp.addEntryLocked("calico", mainThread, "很早的一条 24h 内回复", "", "")
		early.At = now.Add(-2 * time.Hour)
		early.Topic = "落盘找回话题"
		for i := 0; i < 610; i++ {
			e := sp.addEntryLocked("calico", mainThread, fmt.Sprintf("burst %d", i), "", "")
			e.At = now.Add(-time.Duration(610-i) * time.Second)
		}
		sp.mu.Unlock()
		sp.flush() // trims in-memory Entries to 600 while retaining early in SQLite

		sp.writeMessages()
		b, err := os.ReadFile(filepath.Join(sp.memDir(), "messages.md"))
		if err != nil {
			t.Fatalf("read messages.md: %v", err)
		}
		if !strings.Contains(string(b), "落盘找回话题") {
			t.Fatalf("expected trimmed 24h topic recovered from SQLite in messages.md:\n%s", string(b))
		}
	})
}

func TestRouterDocTopicAggregationGuidance(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sp := &Super{
		s:    &Server{home: dir},
		dir:  dir,
		bin:  "calico",
		st:   defaultState(dir),
		subs: map[chan struct{}]bool{},
	}
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	rb, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatalf("read ROUTER.md: %v", err)
	}
	checkRouterDocBudget(t, rb)
	doc := string(rb)
	for _, want := range []string{
		"Pass `--re t123`",
		"`[topic: X]`",
		"`Active topics`",
		"fixed, no date prefix",
		"1 closable task = 1 natural title",
		"no forced format",
		"context if ambiguous",
		"split independent sub-tasks",
		"on follow-ups/fixes/wrap-up",
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("ROUTER.md missing topic aggregation rule %q:\n%s", want, doc)
		}
	}
	for _, banned := range []string{"per workstream", "Area-Task"} {
		if strings.Contains(doc, banned) {
			t.Fatalf("ROUTER.md must not frame --topic with %q:\n%s", banned, doc)
		}
	}
	activeMirror := routerInstructionFile(sp.st.Settings.RouterKind)
	mb, err := os.ReadFile(filepath.Join(sp.routerDir(), activeMirror))
	if err != nil {
		t.Fatalf("read %s: %v", activeMirror, err)
	}
	if string(mb) != doc {
		t.Fatalf("%s diverged from ROUTER.md", activeMirror)
	}
	for _, mirror := range routerInstructionMirrors {
		p := filepath.Join(sp.routerDir(), mirror)
		target, err := os.Readlink(p)
		if err != nil || target != "ROUTER.md" {
			t.Fatalf("mirror %s readlink = (%q, %v), want relative symlink to ROUTER.md", mirror, target, err)
		}
	}
}
