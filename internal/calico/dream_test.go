package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFinishDreamSilentDiskOnlyAndDaytimeSkillCard(t *testing.T) {
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")
	var sentCount atomic.Int32
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sentCount.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer hook.Close()

	sp, db, call := newPendingTestEnv(t)
	sp.bin = "calico"
	sp.st.Settings.NotifyWebhook = hook.URL
	sp.st.Settings.AlwaysNotify = true
	sp.st.Settings.NotifyLevel = "normal"
	sp.seenAt = time.Now().Add(-5 * time.Minute)
	sp.Seen("http://hub:7788")
	sp.seenAt = time.Now().Add(-5 * time.Minute)

	at := time.Date(2026, 11, 24, 4, 5, 0, 0, time.Local)
	dreamsDir := filepath.Join(sp.routerDir(), "dreams")
	if err := os.MkdirAll(dreamsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	journal := strings.Join([]string{
		"精简了 instructions.md 并归档 2 个已完成任务。",
		"",
		"- 移除了已有活跃定时器覆盖的重复指令",
	}, "\n")
	journalPath := filepath.Join(dreamsDir, journalName(at)+".md")
	if err := os.WriteFile(journalPath, []byte(journal), 0o600); err != nil {
		t.Fatal(err)
	}
	mustWriteFileWithMod(t, filepath.Join(dreamsDir, journalName(at)+".skills.json"),
		`{"create:release-check":"核对双端产物","create:db-audit":"巡检只读查询","fix:calendar-sync":"修复时区错误"}`, at)

	sp.mu.Lock()
	sp.dream = &dreamRun{at: at, started: true, worked: true, reason: "nightly"}
	sp.mu.Unlock()

	// While dreaming, POST /api/super/reply must be rejected so the offline dream
	// session can never message the human or push cards.
	if rec := call("POST", "/api/super/reply", map[string]any{"text": "半夜提醒你看一下 skill"}); rec.Code != 409 {
		t.Fatalf("POST /api/super/reply while dreaming = %d (%s), want 409", rec.Code, rec.Body.String())
	}

	sp.finishDream(context.Background(), &dreamRun{at: at, reason: "nightly"}, true)

	snapRec := call("GET", "/api/super", nil)
	if snapRec.Code != 200 {
		t.Fatalf("GET /api/super = %d", snapRec.Code)
	}
	var snap superView
	if err := json.Unmarshal(snapRec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Entries) != 1 {
		t.Fatalf("entries len = %d, want 1 quiet info event only (no proactive calico messages): %+v", len(snap.Entries), snap.Entries)
	}
	ev := snap.Entries[0]
	if ev.Role != "event" || ev.Tone != "info" || !strings.Contains(ev.Text, "精简了 instructions.md") {
		t.Fatalf("unexpected dream wake event: %+v", ev)
	}
	if len(snap.Pending) != 0 {
		t.Fatalf("dream must not create pending decision cards at night: %+v", snap.Pending)
	}

	// Even with NotifyWebhook + AlwaysNotify + normal level, finishing a dream with
	// skill candidates/fixes must NOT queue or send any external notification.
	sp.notifyAt = time.Time{}
	sp.sendNotifications()
	if n := sentCount.Load(); n != 0 {
		t.Fatalf("dream must stay completely silent and never push notification, got %d requests", n)
	}

	// Failure and blocked states during dream must also stay silent externally.
	sp.finishDream(context.Background(), &dreamRun{at: at.Add(time.Minute), reason: "nightly"}, false)
	dBlocked := &dreamRun{at: at.Add(2 * time.Minute), started: true, reason: "nightly", blockedAt: time.Now().Add(-2 * time.Minute)}
	sp.mu.Lock()
	sp.dream = dBlocked
	sp.mu.Unlock()
	sp.driveDream(context.Background(), dBlocked, map[string]liveAgent{
		dreamName: {Pane: "w9:p1", Status: "blocked"},
	})
	sp.mu.Lock()
	sp.dream = nil
	sp.mu.Unlock()
	sp.notifyAt = time.Time{}
	sp.sendNotifications()
	if n := sentCount.Load(); n != 0 {
		t.Fatalf("dream failure/blocked must not push notification, got %d requests", n)
	}

	// JSON proposals are persisted for the daytime card and bypass the alert scan.
	sp.flush()
	if _, err := loadState(db, sp.dir); err != nil {
		t.Fatal(err)
	}
	if name, hits := sp.latestDreamAttention(at.Add(-time.Hour), time.Local); name != "" || len(hits) != 0 {
		t.Fatalf("latestDreamAttention must exclude skill proposals, got (%q, %v)", name, hits)
	}
	sp.mu.Lock()
	items := sp.loadDreamSkillStoreLocked().Items
	sp.mu.Unlock()
	if len(items) != 3 || items[0].Status != dreamSkillStatusPending {
		t.Fatalf("expected three pending skill updates, got %+v", items)
	}
	// Nighttime tick right after dream stays 0-trigger / 0-noise; daytime window emits standalone card trigger.
	sp.checkRoutinesAt(context.Background(), at.Add(5*time.Minute), nil, false)
	if got := routineTriggers(sp, "routine:"+routineDreamSkills); len(got) != 0 {
		t.Fatalf("nighttime checkRoutinesAt unexpectedly fired dream_skills: %+v", got)
	}
	sp.checkRoutinesAt(context.Background(), time.Date(2026, 11, 24, 9, 5, 0, 0, time.Local), nil, false)
	if got := routineTriggers(sp, "routine:"+routineDreamSkills); len(got) != 1 {
		t.Fatalf("daytime dream_skills triggers = %d, want 1", len(got))
	} else if !strings.Contains(got[0].Text, "修复时区错误") {
		t.Fatalf("decision card lacks the skill proposal: %q", got[0].Text)
	}
}

func TestMemoryUpFrontSplitAnd24KBBudget(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.bin = "calico"

	if upFrontBudget != 24<<10 {
		t.Fatalf("upFrontBudget = %d, want %d (24 KB)", upFrontBudget, 24<<10)
	}

	// Verify dreamPrompt carries 24 KB budget, has no hardcoded "6 KB",
	// and explicitly allows removing recurring items covered by active timers + notes/.
	renderedDream := strings.ReplaceAll(dreamPrompt, "{{BUDGET}}", "24")
	if !strings.Contains(renderedDream, "~24 KB") || strings.Contains(renderedDream, "~6 KB") {
		t.Fatalf("dreamPrompt budget text unexpected:\n%s", renderedDream)
	}
	if !strings.Contains(dreamPrompt, "Deduplicate against active timers with notes") {
		t.Fatalf("dreamPrompt missing active-timer deduplication rule")
	}
	for _, want := range []string{
		"deduping instructions.md",
		"current skills, and ROUTER.md",
		"Retire stale inferred rules",
		"one short rule per bullet",
		"one readable topic per task",
		"merge synonyms, and split catch-alls by independent task",
	} {
		if !strings.Contains(dreamPrompt, want) {
			t.Fatalf("dreamPrompt missing instructions dedup / inferred retirement / topic granularity clause %q:\n%s", want, dreamPrompt)
		}
	}
	if strings.Contains(dreamPrompt, "Area-Task") {
		t.Fatalf("dreamPrompt must not mandate rigid Area-Task format:\n%s", dreamPrompt)
	}

	// Seed controllable up-front files (~15 KB) + large hub-written messages.md (~12 KB)
	// + non-upfront notes/topic.md & tasks/done/old.md (~8 KB).
	memDir := sp.memDir()
	insBody := "# 指令\n" + strings.Repeat("中文规则测试行\n", 450)         // ~10 KB (now well under 24 KB!)
	idxBody := "# 笔记索引\n" + strings.Repeat("- topic.md：说明\n", 180) // ~4.5 KB
	taskBody := "# 进行中任务\n" + strings.Repeat("步骤详情\n", 150)        // ~2.0 KB (now well under 4 KB!)
	doneBody := "# 已归档任务\n" + strings.Repeat("历史记录\n", 300)        // not counted in upFront
	noteBody := "# 专题笔记\n" + strings.Repeat("长篇复盘经验\n", 300)       // not counted in upFront
	okrBody := "# OKR\n" + strings.Repeat("- [ ] 阶段目标与里程碑\n", 200) // on-demand: not counted in upFront
	msgBody := "# 近期消息\n" + strings.Repeat("- 11-24 08:00 [chat:main] 最近回复内容\n", 320)

	mustWrite := func(rel, content string) int64 {
		p := filepath.Join(memDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return int64(len(content))
	}
	wantUpFront := mustWrite("instructions.md", insBody) +
		mustWrite("notes/index.md", idxBody)
	mustWrite("tasks/active.md", taskBody)
	mustWrite("tasks/done/old.md", doneBody)
	mustWrite("notes/topic.md", noteBody)
	mustWrite("okr.md", okrBody)
	wantMsgs := mustWrite("messages.md", msgBody)
	sp.writeTasksIndex()
	if fi, err := os.Stat(filepath.Join(memDir, "tasks", tasksIndexFile)); err != nil {
		t.Fatalf("stat tasks/index.md: %v", err)
	} else {
		wantUpFront += fi.Size()
	}

	if got := sp.upFrontSize(); got != wantUpFront {
		t.Fatalf("upFrontSize() = %d, want %d (must count instructions.md + notes/index.md + tasks/index.md only)", got, wantUpFront)
	}
	if got := sp.messagesSize(); got != wantMsgs {
		t.Fatalf("messagesSize() = %d, want %d", got, wantMsgs)
	}
	if got := sp.loadedSize(); got != wantUpFront+wantMsgs {
		t.Fatalf("loadedSize() = %d, want %d", got, wantUpFront+wantMsgs)
	}

	rec := call("GET", "/api/super/memory", nil)
	if rec.Code != 200 {
		t.Fatalf("GET /api/super/memory = %d: %s", rec.Code, rec.Body.String())
	}
	var apiOut struct {
		UpFront  int64 `json:"up_front"`
		Messages int64 `json:"messages"`
		Loaded   int64 `json:"loaded"`
		Budget   int64 `json:"budget"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &apiOut); err != nil {
		t.Fatal(err)
	}
	if apiOut.UpFront != wantUpFront || apiOut.Messages != wantMsgs || apiOut.Loaded != wantUpFront+wantMsgs || apiOut.Budget != 24<<10 {
		t.Fatalf("/api/super/memory = %+v, want up_front=%d messages=%d loaded=%d budget=%d",
			apiOut, wantUpFront, wantMsgs, wantUpFront+wantMsgs, 24<<10)
	}
	// Even though loaded (up_front + messages) > 24 KB, up_front itself is well under 24 KB!
	if apiOut.Loaded <= apiOut.Budget || apiOut.UpFront >= apiOut.Budget {
		t.Fatalf("expected loaded (%d) > budget (%d) while up_front (%d) < budget", apiOut.Loaded, apiOut.Budget, apiOut.UpFront)
	}

	// sessionStart stays clean (no cold-start memory-size nags; nightly dream handles slimming),
	// while auditMemoryBudget() accurately tracks oversized tasks and up-front budget violations.
	if s := sp.sessionStart(); strings.Contains(s, "over the ~24 KB budget") || strings.Contains(s, "Oversized memory files") {
		t.Fatalf("unexpected sessionStart warning within budget:\n%s", s)
	}
	mustWrite("tasks/huge.md", strings.Repeat("超长活跃任务内容\n", 200)) // ~5 KB > 4 KB
	rep := sp.auditMemoryBudget()
	if rep.UpFrontBytes > rep.UpFrontLimit || !strings.Contains(rep.formatOversized(), "tasks/huge.md") {
		t.Fatalf("auditMemoryBudget() = %+v, want oversized tasks/huge.md without upFront bloat", rep)
	}
	if s := sp.sessionStart(); strings.Contains(s, "Oversized memory files") || strings.Contains(s, "over the ~24 KB budget") {
		t.Fatalf("sessionStart must not inject cold-start oversized nag:\n%s", s)
	}
	mustWrite("instructions.md", "# 指令\n"+strings.Repeat("中文规则测试行\n", 1200)) // >24 KB
	repOver := sp.auditMemoryBudget()
	if repOver.UpFrontBytes <= repOver.UpFrontLimit || !strings.Contains(repOver.formatUpFrontBreakdown(), "instructions.md") {
		t.Fatalf("auditMemoryBudget() over budget = %+v, want UpFrontBytes > UpFrontLimit naming instructions.md", repOver)
	}
	if s := sp.sessionStart(); strings.Contains(s, "bring them to ~24 KB") || strings.Contains(s, "over the ~24 KB budget") {
		t.Fatalf("sessionStart must not inject cold-start up-front budget nag:\n%s", s)
	}
}

func TestNightlyDreamFailureAdvancesWatermarkAndManualDoesNot(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	now := time.Date(2026, 12, 17, 4, 5, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }
	yesterday := now.AddDate(0, 0, -1)
	sp.setLastDream(yesterday)

	// 1) Manual dream failure must NOT advance last_dream, must clear active_dream,
	// and must NOT schedule nightly background retries.
	manualAt := now.Add(-5 * time.Minute)
	sp.setActiveDream(manualAt, "manual")
	sp.mu.Lock()
	sp.dream = &dreamRun{at: manualAt, started: true, reason: "manual"}
	sp.mu.Unlock()
	sp.finishDream(context.Background(), &dreamRun{at: manualAt, reason: "manual"}, false)

	if _, active := sp.loadActiveDream(); active {
		t.Fatal("active_dream marker must be cleared after failed manual dream")
	}
	if got := sp.lastDream(); !got.Equal(yesterday) {
		t.Fatalf("failed manual dream unexpectedly advanced last_dream to %v (was %v)", got, yesterday)
	}
	sp.mu.Lock()
	manualScheduledRetry := !sp.dreamRetryAfter.IsZero() || sp.dreamNightlyRetries != 0
	sp.mu.Unlock()
	if manualScheduledRetry {
		t.Fatal("failed manual dream must not schedule automatic nightly retries")
	}

	// 2) Nightly dream failure within the 3h window defers with bounded backoff
	// (len(dreamNightlyRetryWaits) retries) without advancing last_dream, and once
	// retries are exhausted advances last_dream so nextDream moves to tomorrow.
	sp.mu.Lock()
	sp.st.Settings.DreamAt = "04:00"
	sp.mu.Unlock()
	maxRetries := len(dreamNightlyRetryWaits)
	for attempt := 0; attempt <= maxRetries; attempt++ {
		nightlyAt := now.Add(-2 * time.Minute)
		sp.setActiveDream(nightlyAt, "nightly")
		sp.mu.Lock()
		sp.dream = &dreamRun{at: nightlyAt, started: true, reason: "nightly"}
		sp.mu.Unlock()
		sp.finishDream(context.Background(), &dreamRun{at: nightlyAt, reason: "nightly"}, false)

		if _, active := sp.loadActiveDream(); active {
			t.Fatalf("attempt %d: active_dream marker must be cleared after failed nightly dream", attempt)
		}
		if attempt < maxRetries {
			if got := sp.lastDream(); !got.Equal(yesterday) {
				t.Fatalf("attempt %d: deferred nightly failure must not advance last_dream yet: got %v, want %v", attempt, got, yesterday)
			}
			sp.mu.Lock()
			retryAfter := sp.dreamRetryAfter
			retries := sp.dreamNightlyRetries
			sp.mu.Unlock()
			if retries != attempt+1 || retryAfter.IsZero() {
				t.Fatalf("attempt %d: expected deferred retry %d/%d, got retries=%d retryAfter=%v", attempt, attempt+1, maxRetries, retries, retryAfter)
			}
			now = retryAfter.Add(time.Minute)
		}
	}

	if got := sp.lastDream(); !got.Equal(now) {
		t.Fatalf("exhausted nightly dream failure did not advance last_dream: got %v, want %v", got, now)
	}
	next := sp.nextDream(now)
	if !next.After(now.Add(12 * time.Hour)) {
		t.Fatalf("nextDream(%v) = %v, want tomorrow after exhausted nightly dream failures", now, next)
	}
}

// A dream set for late evening has its 3-hour window run past midnight: till
// that ends it is still due, or retried, as last night's.
func TestNightlyDreamWindowPastMidnight(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	at := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, time.UTC) }
	for _, c := range []struct {
		dreamAt         string
		last, now, want time.Time
	}{
		{"23:00", at(17, 4, 0), at(17, 23, 30), at(17, 23, 0)},
		{"23:00", at(17, 4, 0), at(18, 0, 30), at(17, 23, 0)},
		{"23:00", at(17, 23, 5), at(18, 0, 30), at(18, 23, 0)},
		{"23:00", at(18, 0, 20), at(18, 0, 30), at(18, 23, 0)},
		{"23:00", at(17, 4, 0), at(18, 2, 1), at(18, 23, 0)},
		{"00:00", at(17, 0, 5), at(17, 23, 30), at(18, 0, 0)},
		{"00:00", at(17, 0, 5), at(18, 0, 30), at(18, 0, 0)},
		{"04:00", at(17, 4, 5), at(18, 0, 30), at(18, 4, 0)},
	} {
		sp.mu.Lock()
		sp.st.Settings.DreamAt = c.dreamAt
		builtin := sp.nextBuiltinRunLocked(&builtinTimerDef{Kind: routineDream}, nil, &Timer{LastRun: &c.last}, c.now)
		sp.mu.Unlock()
		sp.setLastDream(c.last)
		if got := sp.nextDream(c.now); !got.Equal(c.want) || !builtin.Equal(c.want) {
			t.Errorf("%s, last %v, now %v: next %v (timers page %v), want %v", c.dreamAt, c.last, c.now, got, builtin, c.want)
		}
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	sp.st.Settings.DreamAt = "23:00"
	if ok, _, _, _ := sp.scheduleNightlyDreamRetryLocked(at(18, 0, 30)); !ok {
		t.Error("a dream of 23:00 that fails at 00:30 isn't retried")
	}
	if ok, _, _, _ := sp.scheduleNightlyDreamRetryLocked(at(18, 1, 58)); ok {
		t.Error("a retry past the window's end is scheduled")
	}
}

// Setting a time already gone by starts no dream to catch up on it: the first
// is the next day's, across a Hub restart too. One missed later is caught up on.
func TestDreamTimeSetLateWaitsForNextDay(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)
	at := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, time.UTC) }
	var now time.Time
	sp.nowFn = func() time.Time { return now }
	sp.setLastDream(at(16, 4, 5))
	next := func(when string, at, want time.Time) {
		t.Helper()
		if got := sp.nextDream(at); !got.Equal(want) {
			t.Errorf("%s: at %v the next dream is %v, want %v", when, at, got, want)
		}
	}
	set := func(body map[string]any) {
		t.Helper()
		if rec := call("PATCH", "/api/super/settings", body); rec.Code != 200 {
			t.Fatalf("PATCH %v = %d: %s", body, rec.Code, rec.Body)
		}
	}

	now = at(17, 10, 30)
	next("the default, missed", at(17, 6, 0), at(17, 4, 0))
	set(map[string]any{"dream_at": "09:00"})
	next("set to an hour gone by", now, at(18, 9, 0))
	next("missed the day after", at(18, 11, 0), at(18, 9, 0))
	set(map[string]any{"dream_at": "11:00"})
	next("set to an hour to come", at(17, 11, 20), at(17, 11, 0))

	now = at(17, 11, 30) // the same time saved again, or sent by the page, sets nothing
	set(map[string]any{"dream_at": "11:00", "stall_minutes": 25, "dream_set_at": now})
	next("another setting saved", now, at(17, 11, 0))

	now = at(18, 0, 30)
	set(map[string]any{"dream_at": "23:00"})
	next("set past midnight to last night's", now, at(18, 23, 0))
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	st, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	sp.st = st
	next("after a restart", now, at(18, 23, 0))

	set(map[string]any{"dream_at": "off"})
	now = at(18, 5, 0)
	set(map[string]any{"dream_at": "04:00"})
	next("on again after its hour", now, at(19, 4, 0))
}

func TestRecoverActiveDreamClosesOrphanWorkspaceOnHubRestart(t *testing.T) {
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

	// Fake herdr unix socket serving workspace.list (with one orphan dream workspace + one normal workspace)
	// and recording workspace.close calls.
	sockPath := filepath.Join(dir, "herdr.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var closedIDs []string
	var closedMu sync.Mutex
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				dec := json.NewDecoder(conn)
				enc := json.NewEncoder(conn)
				for {
					var req struct {
						ID     string         `json:"id"`
						Method string         `json:"method"`
						Params map[string]any `json:"params"`
					}
					if err := dec.Decode(&req); err != nil {
						return
					}
					switch req.Method {
					case "workspace.list":
						_ = enc.Encode(map[string]any{
							"id": req.ID,
							"ok": true,
							"result": map[string]any{
								"workspaces": []map[string]any{
									{"workspace_id": "ws-dream-1", "label": dreamLabel},
									{"workspace_id": "ws-normal-1", "label": "user-work"},
								},
							},
						})
					case "workspace.close":
						wsID, _ := req.Params["workspace_id"].(string)
						closedMu.Lock()
						closedIDs = append(closedIDs, wsID)
						closedMu.Unlock()
						_ = enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{}})
					default:
						_ = enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{}})
					}
				}
			}(c)
		}
	}()

	herdr := newHerdr(sockPath, "hub", dir)
	srv := &Server{herdr: herdr, home: dir}
	now := time.Date(2026, 12, 16, 10, 30, 0, 0, time.UTC) // outside default 04:00-07:00 window
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}, nowFn: func() time.Time { return now }, dreamHandover: dreamHandover{activeDreamPending: true}}
	srv.sup = sp

	startedAt := now.Add(-10 * time.Minute)
	sp.setActiveDream(startedAt, "nightly")
	sp.setLastDream(now.AddDate(0, 0, -1))

	sp.recoverActiveDream(context.Background())

	closedMu.Lock()
	gotClosed := append([]string(nil), closedIDs...)
	closedMu.Unlock()
	if !slices.Equal(gotClosed, []string{"ws-dream-1"}) {
		t.Fatalf("closed workspaces = %v, want [ws-dream-1]", gotClosed)
	}
	if _, active := sp.loadActiveDream(); active {
		t.Fatal("active_dream marker should be cleared after recovery")
	}
	if sp.activeDreamPending {
		t.Fatal("activeDreamPending should be false after recovery")
	}
	if sp.lastDream().Before(startedAt) {
		t.Fatalf("out-of-window nightly recovery should advance last_dream past %v, got %v", startedAt, sp.lastDream())
	}
}

func TestRecoverActiveDreamNightlyRetryWindow(t *testing.T) {
	newEnv := func(now time.Time) (*Super, func(time.Time)) {
		sp, _, _ := newPendingTestEnv(t)
		cur := now
		sp.nowFn = func() time.Time { return cur }
		sp.mu.Lock()
		sp.st.Settings.DreamAt = "04:00"
		sp.st.Entries = append(sp.st.Entries, &Entry{
			ID:   "e1",
			Role: "user",
			Text: "hello before nightly dream",
			At:   now.Add(-2 * time.Hour),
		})
		sp.activeDreamPending = true
		sp.mu.Unlock()
		return sp, func(next time.Time) { cur = next }
	}

	t.Run("first_interruption_within_3h_window_retries_once", func(t *testing.T) {
		winStart := time.Date(2026, 12, 16, 4, 0, 0, 0, time.UTC)
		startedAt := winStart.Add(5 * time.Minute)
		recoverAt := winStart.Add(20 * time.Minute)
		yesterday := winStart.AddDate(0, 0, -1)

		sp, _ := newEnv(recoverAt)
		sp.setLastDream(yesterday)
		sp.setActiveDream(startedAt, "nightly")

		sp.recoverActiveDream(context.Background())

		if _, active := sp.loadActiveDream(); active {
			t.Fatal("active_dream marker should be cleared after recovery")
		}
		if got := sp.loadDreamRecoveryRetries("2026-12-16"); got != 1 {
			t.Fatalf("recovery retry count = %d, want 1", got)
		}
		if got := sp.lastDream(); !got.Equal(yesterday) {
			t.Fatalf("first in-window recovery should not advance last_dream: got %v, want %v", got, yesterday)
		}
		if next := sp.nextDream(recoverAt); !next.Equal(winStart) {
			t.Fatalf("nextDream(%v) = %v, want today's window start %v for auto-retry", recoverAt, next, winStart)
		}

		// Verify checkDream triggers automatic retry in the same 3-hour window.
		sp.mu.Lock()
		sp.st.Settings.Paused = false
		sp.mu.Unlock()
		sp.checkDream(context.Background(), map[string]liveAgent{}, false, false)
		deadline := time.Now().Add(2 * time.Second)
		retried := false
		for time.Now().Before(deadline) {
			if sp.dreaming() {
				retried = true
				break
			}
			// Failed already, between two looks: it left its next attempt or a new watermark.
			sp.mu.Lock()
			rescheduled := !sp.dreamRetryAfter.IsZero()
			sp.mu.Unlock()
			if _, active := sp.loadActiveDream(); active || rescheduled || !sp.lastDream().Equal(yesterday) {
				retried = true
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !retried {
			t.Fatal("expected checkDream to auto-retry interrupted nightly dream within 3h window")
		}
		// Wait for background StartDream launcher to exit (s.herdr is nil so fail() runs quickly).
		for time.Now().Before(deadline) && sp.dreaming() {
			time.Sleep(10 * time.Millisecond)
		}
	})

	t.Run("interruption_after_3h_window_does_not_retry", func(t *testing.T) {
		winStart := time.Date(2026, 12, 16, 4, 0, 0, 0, time.UTC)
		startedAt := winStart.Add(5 * time.Minute)
		recoverAt := winStart.Add(3*time.Hour + 10*time.Minute) // 07:10 (> 3h window)
		yesterday := winStart.AddDate(0, 0, -1)

		sp, _ := newEnv(recoverAt)
		sp.setLastDream(yesterday)
		sp.setActiveDream(startedAt, "nightly")

		sp.recoverActiveDream(context.Background())

		if got := sp.loadDreamRecoveryRetries("2026-12-16"); got != 0 {
			t.Fatalf("out-of-window recovery should not consume retry count: got %d, want 0", got)
		}
		if got := sp.lastDream(); !got.Equal(startedAt) {
			t.Fatalf("out-of-window recovery should advance last_dream to marker.At (%v), got %v", startedAt, got)
		}
		wantTomorrow := winStart.AddDate(0, 0, 1)
		if next := sp.nextDream(recoverAt); !next.Equal(wantTomorrow) {
			t.Fatalf("nextDream(%v) = %v, want tomorrow %v", recoverAt, next, wantTomorrow)
		}
		sp.checkDream(context.Background(), map[string]liveAgent{}, false, false)
		if sp.dreaming() {
			t.Fatal("checkDream must not auto-retry after 3h window")
		}
	})

	t.Run("second_interruption_after_retry_stops_loss_without_loop", func(t *testing.T) {
		winStart := time.Date(2026, 12, 16, 4, 0, 0, 0, time.UTC)
		firstStart := winStart.Add(5 * time.Minute)
		firstRecover := winStart.Add(20 * time.Minute)
		secondStart := winStart.Add(21 * time.Minute)
		secondRecover := winStart.Add(35 * time.Minute)
		yesterday := winStart.AddDate(0, 0, -1)

		sp1, _ := newEnv(firstRecover)
		sp1.setLastDream(yesterday)
		sp1.setActiveDream(firstStart, "nightly")

		// Restart #1: consumes the 1 allowed retry, leaves last_dream unchanged.
		sp1.recoverActiveDream(context.Background())
		if got := sp1.loadDreamRecoveryRetries("2026-12-16"); got != 1 {
			t.Fatalf("retry count after 1st restart = %d, want 1", got)
		}
		if got := sp1.lastDream(); !got.Equal(yesterday) {
			t.Fatalf("last_dream after 1st restart = %v, want %v", got, yesterday)
		}

		// Simulate retry dream starting and crashing again, recovered by a fresh Super instance using the same DB.
		sp1.setActiveDream(secondStart, "nightly")
		sp2 := &Super{
			s:             sp1.s,
			db:            sp1.db,
			dir:           sp1.dir,
			st:            sp1.st,
			subs:          map[chan struct{}]bool{},
			nowFn:         func() time.Time { return secondRecover },
			dreamHandover: dreamHandover{activeDreamPending: true},
		}
		sp2.recoverActiveDream(context.Background())

		if got := sp2.lastDream(); !got.Equal(secondRecover) {
			t.Fatalf("2nd in-window interruption must stop-loss and advance last_dream to %v, got %v", secondRecover, got)
		}
		wantTomorrow := winStart.AddDate(0, 0, 1)
		if next := sp2.nextDream(secondRecover); !next.Equal(wantTomorrow) {
			t.Fatalf("nextDream(%v) after stop-loss = %v, want tomorrow %v", secondRecover, next, wantTomorrow)
		}
		sp2.checkDream(context.Background(), map[string]liveAgent{}, false, false)
		if sp2.dreaming() {
			t.Fatal("checkDream must not loop after stop-loss")
		}
	})
}

func TestDreamPromptEnvironmentHygieneContract(t *testing.T) {
	t.Parallel()

	rendered := renderDreamPrompt("2026-11-28-0400", "calico", 10, "", false)

	if strings.Contains(rendered, "{{") || strings.Contains(rendered, "}}") {
		t.Fatalf("rendered dreamPrompt still has unreplaced template placeholders:\n%s", rendered)
	}

	required := []string{
		"Environment & resource hygiene",
		"Safe silent cleanup",
		"zero data-loss risk",
		"uncertain cases",
		"calico list",
		"clean temporary worktrees merged into the default branch with all commits pushed",
		"git status --porcelain",
		"git worktree prune",
		"/tmp/calico-*",
		"paths older than 7 days",
		"Remove scratch",
		"checking active cwd and process references",
		"orphan sockets after checking live holders",
		"Preserve unique history verbatim",
		"Preserve unconfirmed objectives as written",
		"Inventory dirty/unmerged worktrees",
		"files over 1 GB",
		"high disk use",
		"orphan processes",
		"idle compute",
		"dreams/2026-11-28-0400.md",
		"Start a line with `Attention:` only for anomalies needing human decision",
		"daytime checks surface only marked lines",
		"Preserve user source code",
		"databases",
		"configs",
		"credentials",
		"active worker workspaces",
		"Stay strictly silent and work within this session",
	}
	for _, want := range required {
		if !strings.Contains(rendered, want) {
			t.Errorf("dreamPrompt missing required hygiene contract clause %q", want)
		}
	}

	low := strings.ToLower(rendered)
	// Generic open-source prompt must never assume a personal scheduled morning briefing,
	// promise proactive messaging to the human, or embed internal domains, hostnames, IPs, paths, or proprietary tool names.
	forbidden := []string{
		"the human gets them as messages from calico",
		"calico tells the human what you found",
		"晨报",
		"morning briefing",
		"daily briefing",
		"09:00",
		"9:00",
	}
	for _, bad := range forbidden {
		if strings.Contains(low, strings.ToLower(bad)) {
			t.Errorf("dreamPrompt must not contain %q", bad)
		}
	}
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`\b10\.\d{1,3}\.\d{1,3}\.\d{1,3}\b`),
		regexp.MustCompile(`\bn\d+-\d+-\d+\b`),
	} {
		if m := re.FindString(low); m != "" {
			t.Errorf("dreamPrompt must not contain private IP/host pattern %q", m)
		}
	}
}

func TestDreamScreenHeuristicsAndSpinnerTitle(t *testing.T) {
	t.Parallel()

	titleCases := map[string]bool{
		"⠋ Claude Code":  true,
		"⠐ Working":      true,
		"◐ Busy":         true,
		"✳ Claude Code":  false, // static idle glyph, not a working spinner
		"Claude Code":    false,
		"Calico session": false,
		"":               false,
	}
	for title, want := range titleCases {
		if got := hasWorkingSpinnerTitle(title); got != want {
			t.Errorf("hasWorkingSpinnerTitle(%q) = %v, want %v", title, got, want)
		}
	}

	workingScreens := []string{
		"✻ Pondering… (42s · ↓ 1.8k tokens)\n❯ ",
		"✻ Interrupting Claude…\n\n────────\n❯ \n────────\n  ⏵⏵ auto mode on · esc to interrupt",
		"● Earlier output line\n\n✶ Thinking… (12s · ↓ 1.2k tokens · esc to interrupt)\n\n╭──────╮\n│ > draft │\n╰──────╯\n  ? for shortcuts",
		"● Explored 2 files\n⣻  Creating a note file...\n────\n> Auto mode: edits auto-approved (shift+tab to cycle)\n────\nesc to cancel        auto · Gemini",
		"• Working (5s • esc to interrupt)\n\n› Ask Codex to do anything\n\n  ⏎ send   ⇧⏎ newline",
		"• Working (5s)\n› Ask Codex to do anything",
		"✻ Reading (src/main.go)\n❯ ",
	}
	for _, s := range workingScreens {
		if !screenLooksActivelyWorking(s) {
			t.Errorf("screenLooksActivelyWorking(%q) = false, want true", s)
		}
		if screenLooksIdle(s) {
			t.Errorf("screenLooksIdle(%q) = true, want false", s)
		}
	}

	idleScreens := []string{
		"● All checks passed.\n✻ Worked for 12s\n\n────────\n❯ \n────────\n  ⏵⏵ bypass permissions on (shift+tab to cycle)",
		"* Fixed the parser edge case\n✻ Brewed for 1m 23s\n\n❯ \n  ? for shortcuts",
		"› Ask Codex to do anything\n\n  ⏎ send   ⇧⏎ newline",
		"> Type your message or @path/to/file\n? for shortcuts      auto · Gemini",
	}
	for _, s := range idleScreens {
		if screenLooksActivelyWorking(s) {
			t.Errorf("screenLooksActivelyWorking(%q) = true, want false", s)
		}
		if !screenLooksIdle(s) {
			t.Errorf("screenLooksIdle(%q) = false, want true", s)
		}
	}

	// Dialogs, background-task footers, and blank/loading screens must NOT be treated as idle.
	nonIdleScreens := []string{
		"",
		"Loading MCP servers...",
		"Do you trust the files in this folder?\n❯ 1. Yes, proceed\n  2. No, exit\nEnter to confirm · Esc to cancel",
		"❯ \n  ⏵⏵ bypass permissions on · 1 background task · ↓ to manage",
	}
	for _, s := range nonIdleScreens {
		if screenLooksIdle(s) {
			t.Errorf("screenLooksIdle(%q) = true, want false", s)
		}
	}
}

// codexStartupLogo stands in for Codex 0.178's 17-line Braille logo: lines of
// Braille cells and spaces only, starting with the same glyph range a spinner uses.
var codexStartupLogo = strings.Repeat("     ⣀⣤⣤⣤⣀⣀\n  ⢀⣴⣿⠿⠛⠛⠿⣿⣦⡀\n ⣰⣿⠏      ⠹⣿⣆\n⢸⣿⡇        ⢸⣿⡇\n", 4) + "  ⠈⠙⠛⠿⠿⠿⠿⠛⠉"

func TestCodexStartupLogoIsNotASpinner(t *testing.T) {
	t.Parallel()
	rule := strings.Repeat("─", 60)
	screen := strings.Join([]string{
		">_ OpenAI Codex (v0.178.0)",
		"~/work/calico",
		codexStartupLogo,
		rule,
		"› Ask Codex to do anything",
		rule,
		"  GPT-6.3-Astra xhigh · Context 100% left",
		"  ← for agents · ? for shortcuts       ⚠ 1 warning · f2 to view",
	}, "\n")
	if screenLooksActivelyWorking(screen) || !screenLooksIdle(screen) || !screenLooksCodexReady(screen) {
		t.Fatalf("Codex startup screen: working=%v idle=%v ready=%v, want idle and ready",
			screenLooksActivelyWorking(screen), screenLooksIdle(screen), screenLooksCodexReady(screen))
	}
	// The logo never hides a real spinner below it.
	working := strings.Join([]string{">_ OpenAI Codex (v0.178.0)", codexStartupLogo, "⠹ Thinking… (3s · esc to interrupt)"}, "\n")
	if !screenLooksActivelyWorking(working) || screenLooksIdle(working) {
		t.Fatalf("spinner under the logo must read as working: %q", working)
	}
	// While booting, the banner and logo alone are boot output, not agent work.
	if bootOnly, alert, _ := classifyStartupLog(">_ OpenAI Codex (v0.178.0)\n" + codexStartupLogo); !bootOnly || alert != "" {
		t.Fatalf("classifyStartupLog(banner+logo) = (bootOnly=%v, alert=%q), want (true, \"\")", bootOnly, alert)
	}
}

func TestFriendlyDreamStartErrorNoRawInternalCodes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  error
		want string
	}{
		{"working", &HerdrError{Code: "agent_blocked", Message: "agent is working"}, "忙碌"},
		{"dialog", &HerdrError{Code: "agent_blocked", Message: "agent is showing a question"}, "确认"},
		{"not_ready", &HerdrError{Code: "agent_not_ready", Message: "launch pending"}, "超时"},
		{"not_found", &HerdrError{Code: "agent_not_found", Message: "missing"}, "未就绪"},
		{"deadline", context.DeadlineExceeded, "超时"},
		{"socket", errors.New("herdr socket unavailable: connection refused"), "终端服务"},
	}
	for _, tc := range cases {
		got := friendlyDreamStartError(tc.err)
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: friendlyDreamStartError(%v) = %q, want substring %q", tc.name, tc.err, got, tc.want)
		}
		for _, raw := range []string{"agent_blocked", "agent is working", "agent_not_ready", "agent_not_found"} {
			if strings.Contains(strings.ToLower(got), raw) {
				t.Errorf("%s: friendlyDreamStartError leaked internal string %q in %q", tc.name, raw, got)
			}
		}
	}
}

func overrideDreamTestTimings(t *testing.T) {
	t.Helper()
	origLaunchTimeout := dreamLaunchTimeout
	origPromptTimeout := dreamPromptTimeout
	origPromptFirst := dreamPromptFirstTimeout
	origPromptPoll := dreamPromptPoll
	origStaleSettle := dreamStaleWorkingSettle
	origRelaunchWorking := dreamRelaunchAfterWorking
	origRelaunchStatic := dreamRelaunchStaticMin
	origNightlyWaits := dreamNightlyRetryWaits
	origMaxLaunches := dreamMaxLaunchAttempts
	origPasteDelay := promptPasteEnterDelay
	origRouterLaunchGrace := routerStaleLaunchGrace
	origRouterQuiet := routerStaleQuietAfter
	origRouterObserve := routerStaleObserveWindow
	origRouterReadInterval := routerStaleReadInterval
	origRouterSettle := routerStaleScreenSettle
	origRouterLongQuiet := routerStaleLongQuiet
	origRouterLongSettle := routerStaleLongSettle
	t.Cleanup(func() {
		dreamLaunchTimeout = origLaunchTimeout
		dreamPromptTimeout = origPromptTimeout
		dreamPromptFirstTimeout = origPromptFirst
		dreamPromptPoll = origPromptPoll
		dreamStaleWorkingSettle = origStaleSettle
		dreamRelaunchAfterWorking = origRelaunchWorking
		dreamRelaunchStaticMin = origRelaunchStatic
		dreamNightlyRetryWaits = origNightlyWaits
		dreamMaxLaunchAttempts = origMaxLaunches
		promptPasteEnterDelay = origPasteDelay
		routerStaleLaunchGrace = origRouterLaunchGrace
		routerStaleQuietAfter = origRouterQuiet
		routerStaleObserveWindow = origRouterObserve
		routerStaleReadInterval = origRouterReadInterval
		routerStaleScreenSettle = origRouterSettle
		routerStaleLongQuiet = origRouterLongQuiet
		routerStaleLongSettle = origRouterLongSettle
	})
}

func newFakeHerdrSuper(t *testing.T, handler func(method string, params map[string]any) (any, *HerdrError, bool)) (*Super, *Herdr) {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Settings.RouterKind = "fake-cli"
	st.Settings.WorkerKind = "fake-cli"

	sock := filepath.Join(dir, "herdr.sock")
	startFakeHerdrSocket(t, sock, handler)
	herdr := newHerdr(sock, "hub", dir)
	srv := &Server{herdr: herdr, home: dir}
	sp := &Super{
		s:    srv,
		db:   db,
		dir:  dir,
		bin:  "calico",
		st:   st,
		subs: map[chan struct{}]bool{},
		workerRuntime: workerRuntime{
			lastScreen:  map[string]screenMark{},
			transcripts: map[string]*transcript{},
			noAgent:     map[string]time.Time{},
		},
	}
	srv.sup = sp
	t.Cleanup(func() { sp.waitMemorySnapshots(context.Background()) })
	return sp, herdr
}

func TestRouterStaleWorkingVsTrulyBusyInCheckDreamAndDeliver(t *testing.T) {
	overrideDreamTestTimings(t)
	promptPasteEnterDelay = 5 * time.Millisecond
	routerStaleLaunchGrace = 10 * time.Millisecond
	routerStaleQuietAfter = 50 * time.Millisecond
	routerStaleObserveWindow = 20 * time.Millisecond
	routerStaleReadInterval = 5 * time.Millisecond
	routerStaleScreenSettle = 20 * time.Millisecond
	dreamPromptPoll = 10 * time.Millisecond
	dreamPromptTimeout = 200 * time.Millisecond

	var (
		mu            sync.Mutex
		routerScreen  = "✻ Pondering… (12s · esc to interrupt)\n❯ "
		sentTexts     []string
		sentKeys      [][]string
		closedWS      []string
		dreamPrompted atomic.Int32
	)

	sp, herdr := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		scr := routerScreen
		mu.Unlock()
		switch method {
		case "agent.list":
			return map[string]any{
				"agents": []map[string]any{
					{
						"name":                    routerName,
						"pane_id":                 "w1:p1",
						"workspace_id":            "w1",
						"agent":                   "fake-cli",
						"agent_status":            "working",
						"interactive_ready":       true,
						"terminal_title_stripped": "⠋ Claude Code",
					},
				},
			}, nil, false
		case "agent.get":
			target, _ := params["target"].(string)
			if target == "w1:p1" || target == routerName {
				return map[string]any{
					"agent": map[string]any{
						"pane_id":      "w1:p1",
						"agent":        "fake-cli",
						"agent_status": "working",
					},
				}, nil, false
			}
			return map[string]any{
				"agent": map[string]any{
					"pane_id":      target,
					"agent":        "fake-cli",
					"agent_status": "idle",
				},
			}, nil, false
		case "pane.get":
			paneID, _ := params["pane_id"].(string)
			return map[string]any{"pane": map[string]any{"pane_id": paneID, "workspace_id": "w1"}}, nil, false
		case "pane.read":
			return map[string]any{"read": map[string]any{"text": scr, "revision": 1}}, nil, false
		case "agent.prompt":
			target, _ := params["target"].(string)
			if target == "w1:p1" || target == routerName {
				return nil, &HerdrError{Code: "agent_not_ready", Message: "launch pending"}, false
			}
			dreamPrompted.Add(1)
			return map[string]any{}, nil, false
		case "pane.send_text":
			txt, _ := params["text"].(string)
			mu.Lock()
			sentTexts = append(sentTexts, txt)
			mu.Unlock()
			return map[string]any{}, nil, false
		case "pane.send_keys":
			var ks []string
			if raw, ok := params["keys"].([]any); ok {
				for _, v := range raw {
					if s, ok := v.(string); ok {
						ks = append(ks, s)
					}
				}
			}
			mu.Lock()
			sentKeys = append(sentKeys, ks)
			mu.Unlock()
			return map[string]any{}, nil, false
		case "workspace.list":
			return map[string]any{
				"workspaces": []map[string]any{
					{"workspace_id": "w1", "label": routerLabel},
				},
			}, nil, false
		case "workspace.close":
			wsID, _ := params["workspace_id"].(string)
			mu.Lock()
			closedWS = append(closedWS, wsID)
			mu.Unlock()
			return map[string]any{}, nil, false
		case "workspace.create":
			return map[string]any{
				"workspace": map[string]any{"workspace_id": "w2"},
				"root_pane": map[string]any{"pane_id": "w2:p1"},
			}, nil, false
		case "agent.start":
			return map[string]any{}, nil, false
		default:
			return map[string]any{}, nil, false
		}
	})
	herdr.Remember("w1:p1", routerName)

	ctx := context.Background()
	now := time.Now()
	sp.mu.Lock()
	sp.st.Settings.DreamAt = fmt.Sprintf("%02d:%02d", now.Hour(), now.Minute())
	sp.st.Entries = append(sp.st.Entries, &Entry{
		ID: "e1", Role: "user", Thread: mainThread, Text: "earlier chat", At: now.Add(-2 * time.Hour),
	})
	sp.mu.Unlock()
	sp.setLastDream(now.AddDate(0, 0, -1))

	live := map[string]liveAgent{
		routerName: {Pane: "w1:p1", Status: "working", Ready: true, Kind: "fake-cli", TerminalTitle: "⠋ Claude Code"},
	}

	// 1) Truly busy router (active working screen): must NOT be treated as stale,
	// and checkDream must smoothly defer without error or advancing last_dream.
	base := now
	if sp.detectRouterStaleWorking(ctx, live, base) {
		t.Fatal("actively working router must not be marked stale on first tick")
	}
	if sp.detectRouterStaleWorking(ctx, live, base.Add(30*time.Millisecond)) {
		t.Fatal("actively working router with esc-to-interrupt cue must not be marked stale")
	}
	sp.checkDream(ctx, live, false, false)
	if sp.dreaming() {
		t.Fatal("checkDream must defer while router is truly busy")
	}

	// 2) Stale working (leftover Braille title spinner while screen is static idle prompt):
	// after observe + settle window, detectRouterStaleWorking returns true.
	mu.Lock()
	routerScreen = "● Done.\n✻ Worked for 8s\n\n❯ \n  ? for shortcuts"
	mu.Unlock()
	if sp.detectRouterStaleWorking(ctx, live, base.Add(40*time.Millisecond)) {
		t.Fatal("stale working should require screen settle before confirming")
	}
	if !sp.detectRouterStaleWorking(ctx, live, base.Add(70*time.Millisecond)) {
		t.Fatal("expected stale working to be confirmed once idle prompt stays static")
	}

	// 3) Delivering to router when herdr.Prompt hits agent_blocked: agent is working
	// self-heals via PromptPaneDirect because stale working is verified.
	trig := sp.Ingest("timer", mainThread, "tm1", "check status", "", routerName, "tm1")
	sp.deliver(ctx, routerName, []*Trigger{trig})
	if trig.Status != "delivered" {
		t.Fatalf("trigger status = %q, want delivered via stale-working direct dispatch", trig.Status)
	}
	mu.Lock()
	gotTexts := len(sentTexts)
	gotKeys := len(sentKeys)
	mu.Unlock()
	if gotTexts != 1 || gotKeys != 1 {
		t.Fatalf("expected 1 direct paste + 1 enter key, got texts=%d keys=%d", gotTexts, gotKeys)
	}

	// 4) RestartRouter clears router turn/stale state and forgets cached name→pane mapping.
	sp.mu.Lock()
	sp.routerAskedAt = time.Now()
	sp.routerNudged = true
	sp.routerStaleWorking = true
	sp.mu.Unlock()
	if err := sp.RestartRouter(ctx); err != nil {
		t.Fatalf("RestartRouter: %v", err)
	}
	sp.mu.Lock()
	askedCleared := sp.routerAskedAt.IsZero() && !sp.routerNudged && !sp.routerStaleWorking
	sp.mu.Unlock()
	if !askedCleared {
		t.Fatal("RestartRouter must reset routerAskedAt, routerNudged, and routerStaleWorking")
	}
	if got := herdr.Name("w1:p1"); got != "" {
		t.Fatalf("RestartRouter should forget old router pane name, still got %q", got)
	}

	// 5) checkDream with routerStale=true proceeds cleanly into StartDream even though live status is "working".
	sp.mu.Lock()
	sp.routerLaunching, sp.routerOverlappedClosings = false, 0 // the restart above is over
	sp.routerAskedAt = time.Now().Add(-time.Hour)              // stale leftover turn timestamp
	sp.mu.Unlock()
	sp.checkDream(ctx, live, false, true)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if dreamPrompted.Load() > 0 {
			sp.mu.Lock()
			started := sp.dream != nil && sp.dream.started
			sp.mu.Unlock()
			if started {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	sp.mu.Lock()
	started := sp.dream != nil && sp.dream.started
	sp.mu.Unlock()
	if !started || dreamPrompted.Load() == 0 {
		t.Fatalf("expected checkDream to start dream past stale-working router (started=%v prompted=%d)", started, dreamPrompted.Load())
	}
	mu.Lock()
	sawCloseW1 := slices.Contains(closedWS, "w1")
	mu.Unlock()
	if !sawCloseW1 {
		t.Fatalf("expected StartDream to close stale router workspace w1, closed=%v", closedWS)
	}
}

func TestStartDreamTransientRetryStaleSelfHealRelaunchAndDeferredFail(t *testing.T) {
	overrideDreamTestTimings(t)
	promptPasteEnterDelay = 5 * time.Millisecond
	dreamLaunchTimeout = 3 * time.Second
	dreamPromptTimeout = 160 * time.Millisecond
	dreamPromptFirstTimeout = 120 * time.Millisecond
	dreamPromptPoll = 15 * time.Millisecond
	dreamStaleWorkingSettle = 25 * time.Millisecond
	dreamRelaunchAfterWorking = 40 * time.Millisecond
	dreamRelaunchStaticMin = 20 * time.Millisecond
	dreamMaxLaunchAttempts = 2
	dreamNightlyRetryWaits = []time.Duration{50 * time.Millisecond}

	t.Run("transient agent_blocked working retries and succeeds", func(t *testing.T) {
		var promptCalls atomic.Int32
		sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "workspace.list":
				return map[string]any{"workspaces": []any{}}, nil, false
			case "agent.list":
				return map[string]any{"agents": []any{}}, nil, false
			case "workspace.create":
				return map[string]any{
					"workspace": map[string]any{"workspace_id": "w-d1"},
					"root_pane": map[string]any{"pane_id": "w-d1:p1"},
				}, nil, false
			case "agent.start":
				return map[string]any{}, nil, false
			case "agent.prompt":
				n := promptCalls.Add(1)
				if n <= 2 {
					return nil, &HerdrError{Code: "agent_not_ready", Message: "launch pending"}, false
				}
				return map[string]any{}, nil, false
			case "agent.get":
				return map[string]any{"agent": map[string]any{"pane_id": "w-d1:p1", "agent": "fake-cli", "agent_status": "working"}}, nil, false
			case "pane.read":
				return map[string]any{"read": map[string]any{"text": "Loading session...", "revision": promptCalls.Load()}}, nil, false
			default:
				return map[string]any{}, nil, false
			}
		})
		if err := sp.StartDream(context.Background(), "nightly"); err != nil {
			t.Fatalf("StartDream: %v", err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			sp.mu.Lock()
			ok := sp.dream != nil && sp.dream.started
			sp.mu.Unlock()
			if ok {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		sp.mu.Lock()
		started := sp.dream != nil && sp.dream.started
		entries := append([]*Entry(nil), sp.st.Entries...)
		sp.mu.Unlock()
		if !started {
			t.Fatalf("expected dream to start after transient working retries (promptCalls=%d, entries=%+v)", promptCalls.Load(), entries)
		}
		for _, e := range entries {
			if e.Tone == "error" {
				t.Fatalf("unexpected error entry on transient retry: %+v", e)
			}
		}
	})

	t.Run("stale working on dream pane self-heals via verified-idle direct dispatch", func(t *testing.T) {
		var sentText atomic.Int32
		var sentEnter atomic.Int32
		sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "workspace.list":
				return map[string]any{"workspaces": []any{}}, nil, false
			case "agent.list":
				return map[string]any{"agents": []any{}}, nil, false
			case "workspace.create":
				return map[string]any{
					"workspace": map[string]any{"workspace_id": "w-d2"},
					"root_pane": map[string]any{"pane_id": "w-d2:p1"},
				}, nil, false
			case "agent.start":
				return map[string]any{}, nil, false
			case "agent.prompt":
				return nil, &HerdrError{Code: "agent_not_ready", Message: "launch pending"}, false
			case "agent.get":
				return map[string]any{"agent": map[string]any{"pane_id": "w-d2:p1", "agent": "fake-cli", "agent_status": "working"}}, nil, false
			case "pane.read":
				return map[string]any{"read": map[string]any{"text": "❯ \n  ? for shortcuts", "revision": 1}}, nil, false
			case "pane.send_text":
				sentText.Add(1)
				return map[string]any{}, nil, false
			case "pane.send_keys":
				sentEnter.Add(1)
				return map[string]any{}, nil, false
			default:
				return map[string]any{}, nil, false
			}
		})
		if err := sp.StartDream(context.Background(), "manual"); err != nil {
			t.Fatalf("StartDream: %v", err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			sp.mu.Lock()
			ok := sp.dream != nil && sp.dream.started
			sp.mu.Unlock()
			if ok {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		sp.mu.Lock()
		started := sp.dream != nil && sp.dream.started
		entries := append([]*Entry(nil), sp.st.Entries...)
		sp.mu.Unlock()
		if !started || sentText.Load() != 1 || sentEnter.Load() != 1 {
			t.Fatalf("expected direct dispatch self-heal (started=%v text=%d enter=%d)", started, sentText.Load(), sentEnter.Load())
		}
		for _, e := range entries {
			if e.Tone == "error" {
				t.Fatalf("unexpected error entry after self-heal: %+v", e)
			}
		}
	})

	t.Run("stuck working on non-idle screen relaunches clean dream session", func(t *testing.T) {
		var creates atomic.Int32
		sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "workspace.list":
				return map[string]any{"workspaces": []map[string]any{{"workspace_id": "w-d3-1", "label": dreamLabel}}}, nil, false
			case "agent.list":
				return map[string]any{"agents": []any{}}, nil, false
			case "workspace.create":
				n := creates.Add(1)
				return map[string]any{
					"workspace": map[string]any{"workspace_id": fmt.Sprintf("w-d3-%d", n)},
					"root_pane": map[string]any{"pane_id": fmt.Sprintf("w-d3-%d:p1", n)},
				}, nil, false
			case "agent.start":
				return map[string]any{}, nil, false
			case "agent.prompt":
				if creates.Load() == 1 {
					return nil, &HerdrError{Code: "agent_not_ready", Message: "launch pending"}, false
				}
				return map[string]any{}, nil, false
			case "agent.get":
				return map[string]any{"agent": map[string]any{"pane_id": "w-d3-1:p1", "agent": "fake-cli", "agent_status": "working"}}, nil, false
			case "pane.read":
				return map[string]any{"read": map[string]any{"text": "Initializing plugins...", "revision": 1}}, nil, false
			default:
				return map[string]any{}, nil, false
			}
		})
		if err := sp.StartDream(context.Background(), "nightly"); err != nil {
			t.Fatalf("StartDream: %v", err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			sp.mu.Lock()
			ok := sp.dream != nil && sp.dream.started
			sp.mu.Unlock()
			if ok {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		sp.mu.Lock()
		started := sp.dream != nil && sp.dream.started
		sp.mu.Unlock()
		if !started || creates.Load() < 2 {
			t.Fatalf("expected clean relaunch to succeed (started=%v creates=%d)", started, creates.Load())
		}
	})

	t.Run("persistent working defers nightly first then reports friendly message without raw code", func(t *testing.T) {
		var routerStarts atomic.Int32
		sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "workspace.list":
				return map[string]any{"workspaces": []any{}}, nil, false
			case "agent.list":
				return map[string]any{"agents": []any{}}, nil, false
			case "workspace.create":
				lbl, _ := params["label"].(string)
				if lbl == routerLabel {
					routerStarts.Add(1)
					return map[string]any{
						"workspace": map[string]any{"workspace_id": "w-r"},
						"root_pane": map[string]any{"pane_id": "w-r:p1"},
					}, nil, false
				}
				return map[string]any{
					"workspace": map[string]any{"workspace_id": "w-d4"},
					"root_pane": map[string]any{"pane_id": "w-d4:p1"},
				}, nil, false
			case "agent.start":
				return map[string]any{}, nil, false
			case "agent.prompt":
				return nil, &HerdrError{Code: "agent_not_ready", Message: "launch pending"}, false
			case "agent.get":
				return map[string]any{"agent": map[string]any{"pane_id": "w-d4:p1", "agent": "fake-cli", "agent_status": "working"}}, nil, false
			case "pane.read":
				return map[string]any{"read": map[string]any{"text": "✻ Thinking… (8s · esc to interrupt)\n❯ ", "revision": 1}}, nil, false
			default:
				return map[string]any{}, nil, false
			}
		})
		now := time.Now()
		yesterday := now.AddDate(0, 0, -1)
		sp.setLastDream(yesterday)
		sp.mu.Lock()
		sp.st.Settings.DreamAt = fmt.Sprintf("%02d:%02d", now.Hour(), now.Minute())
		sp.mu.Unlock()

		// Nightly attempt #1: fails transiently -> silently deferred, NO error entry, last_dream unchanged!
		if err := sp.StartDream(context.Background(), "nightly"); err != nil {
			t.Fatalf("StartDream #1: %v", err)
		}
		waitDreamNil := func() {
			dl := time.Now().Add(3 * time.Second)
			for time.Now().Before(dl) {
				if !sp.dreaming() {
					return
				}
				time.Sleep(15 * time.Millisecond)
			}
			t.Fatal("timed out waiting for StartDream goroutine to finish")
		}
		waitDreamNil()

		sp.mu.Lock()
		retries1 := sp.dreamNightlyRetries
		retryAfter1 := sp.dreamRetryAfter
		var errEntries1 []*Entry
		for _, e := range sp.st.Entries {
			if e.Tone == "error" {
				errEntries1 = append(errEntries1, e)
			}
		}
		sp.mu.Unlock()
		if retries1 != 1 || retryAfter1.IsZero() {
			t.Fatalf("expected silent nightly deferral (retries=%d retryAfter=%v)", retries1, retryAfter1)
		}
		if len(errEntries1) != 0 {
			t.Fatalf("first transient nightly failure must NOT emit red error entry: %+v", errEntries1)
		}
		if got := sp.lastDream(); got.After(yesterday.Add(time.Minute)) {
			t.Fatalf("deferred nightly failure must not advance last_dream yet: got %v", got)
		}

		// Wait out the short backoff and run attempt #2 (exhausts retries -> friendly error + advances last_dream + wakes router).
		time.Sleep(60 * time.Millisecond)
		if err := sp.StartDream(context.Background(), "nightly"); err != nil {
			t.Fatalf("StartDream #2: %v", err)
		}
		waitDreamNil()

		sp.mu.Lock()
		var errEntries2 []*Entry
		for _, e := range sp.st.Entries {
			if e.Tone == "error" {
				errEntries2 = append(errEntries2, e)
			}
		}
		sp.mu.Unlock()
		if len(errEntries2) != 1 {
			t.Fatalf("expected exactly 1 friendly error entry after retry exhaustion, got %+v", errEntries2)
		}
		msg := errEntries2[0].Text
		if !strings.Contains(msg, "忙碌") || strings.Contains(msg, "agent_blocked") || strings.Contains(msg, "agent is working") {
			t.Fatalf("error message not human-friendly or leaked raw code: %q", msg)
		}
		if got := sp.lastDream(); got.Before(now.Add(-5 * time.Second)) {
			t.Fatalf("final nightly failure must advance last_dream: got %v", got)
		}
		dl := time.Now().Add(time.Second)
		for time.Now().Before(dl) {
			sp.mu.Lock()
			launching := sp.routerLaunching
			sp.mu.Unlock()
			if routerStarts.Load() > 0 && !launching {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if routerStarts.Load() == 0 {
			t.Fatal("expected failed StartDream to wake the router back up via ensureRouter")
		}
	})
}

func TestDreamJournalVerificationAndBoundedNightlyRetry(t *testing.T) {
	overrideDreamTestTimings(t)
	dreamLaunchTimeout = 3 * time.Second
	dreamPromptTimeout = 300 * time.Millisecond
	dreamPromptFirstTimeout = 200 * time.Millisecond
	dreamPromptPoll = 10 * time.Millisecond
	dreamNightlyRetryWaits = []time.Duration{5 * time.Minute, 15 * time.Minute}

	newDreamFakeEnv := func(t *testing.T, startNow time.Time) (*Super, func(time.Time), func(string), *atomic.Int32, *atomic.Int32) {
		t.Helper()
		var (
			clockMu    sync.Mutex
			curNow     = startNow
			screenMu   sync.Mutex
			paneScreen = ""
			dreamStart atomic.Int32
			routerWake atomic.Int32
		)
		sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "workspace.list":
				return map[string]any{"workspaces": []any{}}, nil, false
			case "agent.list":
				return map[string]any{"agents": []any{}}, nil, false
			case "workspace.create":
				lbl, _ := params["label"].(string)
				if lbl == routerLabel {
					routerWake.Add(1)
					return map[string]any{
						"workspace": map[string]any{"workspace_id": "w-router"},
						"root_pane": map[string]any{"pane_id": "w-router:p1"},
					}, nil, false
				}
				n := dreamStart.Add(1)
				return map[string]any{
					"workspace": map[string]any{"workspace_id": fmt.Sprintf("w-dream-%d", n)},
					"root_pane": map[string]any{"pane_id": fmt.Sprintf("w-dream-%d:p1", n)},
				}, nil, false
			case "agent.start", "agent.prompt", "workspace.close":
				return map[string]any{}, nil, false
			case "pane.read":
				screenMu.Lock()
				txt := paneScreen
				screenMu.Unlock()
				return map[string]any{"read": map[string]any{"text": txt, "revision": 1}}, nil, false
			default:
				return map[string]any{}, nil, false
			}
		})
		sp.nowFn = func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return curNow
		}
		setNow := func(next time.Time) {
			clockMu.Lock()
			curNow = next
			clockMu.Unlock()
		}
		setScreen := func(s string) {
			screenMu.Lock()
			paneScreen = s
			screenMu.Unlock()
		}
		sp.mu.Lock()
		sp.st.Settings.DreamAt = "04:00"
		sp.st.Entries = append(sp.st.Entries, &Entry{
			ID: "e-day", Role: "user", Thread: mainThread, Text: "recent conversation to review", At: startNow.Add(-2 * time.Hour),
		})
		sp.mu.Unlock()
		sp.setLastDream(startNow.AddDate(0, 0, -1))
		// Seed yesterday's journal so tests verify old files never satisfy today's run.
		dreamsDir := filepath.Join(sp.routerDir(), "dreams")
		if err := os.MkdirAll(dreamsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		yesterdayJournal := filepath.Join(dreamsDir, journalName(startNow.AddDate(0, 0, -1))+".md")
		if err := os.WriteFile(yesterdayJournal, []byte("昨天的旧整理记录。\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			dl := time.Now().Add(2 * time.Second)
			for time.Now().Before(dl) {
				sp.mu.Lock()
				busy := sp.routerLaunching || sp.dream != nil
				sp.mu.Unlock()
				if !busy {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			sp.waitDBMaintenance()
		})
		return sp, setNow, setScreen, &dreamStart, &routerWake
	}

	waitRouterWoke := func(t *testing.T, sp *Super, routerWake *atomic.Int32) {
		t.Helper()
		dl := time.Now().Add(2 * time.Second)
		for time.Now().Before(dl) {
			sp.mu.Lock()
			launching := sp.routerLaunching
			sp.mu.Unlock()
			if routerWake.Load() > 0 && !launching {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("expected router to wake back up during retry backoff (wake=%d)", routerWake.Load())
	}

	waitDreamStarted := func(t *testing.T, sp *Super) *dreamRun {
		t.Helper()
		dl := time.Now().Add(2 * time.Second)
		for time.Now().Before(dl) {
			sp.mu.Lock()
			d := sp.dream
			started := d != nil && d.started
			sp.mu.Unlock()
			if started {
				return d
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timed out waiting for dream session to reach started=true")
		return nil
	}

	readLastOutcome := func(sp *Super) string {
		var out string
		_ = sp.db.QueryRow(`SELECT v FROM kv WHERE k=?`, lastDreamOutcomeKVKey).Scan(&out)
		return out
	}

	t.Run("normal_journal_produced_completes_successfully", func(t *testing.T) {
		winStart := time.Date(2026, 12, 17, 4, 0, 0, 0, time.UTC)
		sp, setNow, _, dreamStarts, _ := newDreamFakeEnv(t, winStart)
		sp.saveDreamRecoveryRetries("2026-12-17", 1)

		sp.checkDream(context.Background(), map[string]liveAgent{}, false, false)
		d := waitDreamStarted(t, sp)
		if dreamStarts.Load() != 1 {
			t.Fatalf("dream starts = %d, want 1", dreamStarts.Load())
		}

		setNow(winStart.Add(2 * time.Minute))
		sp.driveDream(context.Background(), d, map[string]liveAgent{
			dreamName: {Pane: "w-dream-1:p1", Status: "working"},
		})

		// Agent writes a non-empty journal (with a slightly later timestamp than d.at).
		journalPath := filepath.Join(sp.routerDir(), "dreams", journalName(winStart.Add(4*time.Minute))+".md")
		if err := os.WriteFile(journalPath, []byte("整理了今日记忆并归档 1 个完成任务。\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		setNow(winStart.Add(5 * time.Minute))
		sp.driveDream(context.Background(), d, map[string]liveAgent{
			dreamName: {Pane: "w-dream-1:p1", Status: "idle"},
		})
		setNow(winStart.Add(5*time.Minute + 8*time.Second))
		sp.driveDream(context.Background(), d, map[string]liveAgent{
			dreamName: {Pane: "w-dream-1:p1", Status: "idle"},
		})

		if sp.dreaming() {
			t.Fatal("dream should have finished after producing journal")
		}
		if got := readLastOutcome(sp); got != "ok" {
			t.Fatalf("last_dream_outcome = %q, want ok", got)
		}
		if got := sp.lastDream(); !got.Equal(winStart.Add(5*time.Minute + 8*time.Second)) {
			t.Fatalf("last_dream = %v, want completion timestamp", got)
		}
		if got := sp.loadDreamRecoveryRetries("2026-12-17"); got != 0 {
			t.Fatalf("dream_recovery_retry should be cleared on success, got %d", got)
		}
		body, err := os.ReadFile(journalPath)
		if err != nil || !strings.Contains(string(body), "Memory volume:") {
			t.Fatalf("expected volume stats appended to written journal, err=%v body=%q", err, string(body))
		}
	})

	t.Run("rate_limit_429_without_journal_defers_and_retries_to_success", func(t *testing.T) {
		winStart := time.Date(2026, 12, 17, 4, 0, 0, 0, time.UTC)
		yesterday := winStart.AddDate(0, 0, -1)
		sp, setNow, setScreen, dreamStarts, routerWake := newDreamFakeEnv(t, winStart)

		// Attempt 1 starts at 04:00, works, then hits HTTP 429 at 04:07 and returns idle
		// with only a whitespace-only/missing report (no valid dreams/*.md produced).
		sp.checkDream(context.Background(), map[string]liveAgent{}, false, false)
		d1 := waitDreamStarted(t, sp)

		setNow(winStart.Add(2 * time.Minute))
		sp.driveDream(context.Background(), d1, map[string]liveAgent{
			dreamName: {Pane: "w-dream-1:p1", Status: "working"},
		})
		// Empty/whitespace journal file must NOT count as a valid report.
		emptyPath := filepath.Join(sp.routerDir(), "dreams", journalName(d1.at)+".md")
		if err := os.WriteFile(emptyPath, []byte("   \n\t\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		setScreen("Reading dream/input.md...\nAPI Error: 429 Too Many Requests\n❯ \n")

		setNow(winStart.Add(7 * time.Minute))
		sp.driveDream(context.Background(), d1, map[string]liveAgent{
			dreamName: {Pane: "w-dream-1:p1", Status: "idle"},
		})
		failAt := winStart.Add(7*time.Minute + 8*time.Second)
		setNow(failAt)
		sp.driveDream(context.Background(), d1, map[string]liveAgent{
			dreamName: {Pane: "w-dream-1:p1", Status: "idle"},
		})

		if sp.dreaming() {
			t.Fatal("dream should have exited after 429 idle")
		}
		if got := sp.lastDream(); !got.Equal(yesterday) {
			t.Fatalf("incomplete 429 dream must NOT advance last_dream: got %v, want %v", got, yesterday)
		}
		if got := readLastOutcome(sp); got == "ok" {
			t.Fatalf("incomplete 429 dream must NOT set last_dream_outcome=ok")
		}
		sp.mu.Lock()
		retries1 := sp.dreamNightlyRetries
		retryAfter1 := sp.dreamRetryAfter
		sp.mu.Unlock()
		if retries1 != 1 || !retryAfter1.Equal(failAt.Add(5*time.Minute)) {
			t.Fatalf("expected 1st nightly retry in 5m: retries=%d retryAfter=%v want=%v", retries1, retryAfter1, failAt.Add(5*time.Minute))
		}
		waitRouterWoke(t, sp, routerWake)

		// During backoff (04:09), checkDream must NOT spin.
		setNow(failAt.Add(2 * time.Minute))
		sp.checkDream(context.Background(), map[string]liveAgent{}, false, false)
		if sp.dreaming() || dreamStarts.Load() != 1 {
			t.Fatalf("checkDream must respect backoff gate (dreaming=%v starts=%d)", sp.dreaming(), dreamStarts.Load())
		}

		// After backoff elapses (04:12:09), checkDream automatically launches retry #1,
		// and dreamNightlyRetries must NOT be reset to 0 on launch.
		retryStart := failAt.Add(5*time.Minute + time.Second)
		setNow(retryStart)
		setScreen("")
		sp.checkDream(context.Background(), map[string]liveAgent{}, false, false)
		d2 := waitDreamStarted(t, sp)
		if dreamStarts.Load() != 2 {
			t.Fatalf("expected automatic retry #1 to launch, starts=%d", dreamStarts.Load())
		}
		sp.mu.Lock()
		retriesWhileRunning := sp.dreamNightlyRetries
		sp.mu.Unlock()
		if retriesWhileRunning != 1 {
			t.Fatalf("dreamNightlyRetries must stay 1 until retry actually succeeds, got %d", retriesWhileRunning)
		}

		// Retry #1 succeeds and writes its journal.
		setNow(retryStart.Add(2 * time.Minute))
		sp.driveDream(context.Background(), d2, map[string]liveAgent{
			dreamName: {Pane: "w-dream-2:p1", Status: "working"},
		})
		retryJournal := filepath.Join(sp.routerDir(), "dreams", journalName(d2.at)+".md")
		if err := os.WriteFile(retryJournal, []byte("补跑成功，完成记忆瘦身。\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		setNow(retryStart.Add(4 * time.Minute))
		sp.driveDream(context.Background(), d2, map[string]liveAgent{
			dreamName: {Pane: "w-dream-2:p1", Status: "idle"},
		})
		doneAt := retryStart.Add(4*time.Minute + 8*time.Second)
		setNow(doneAt)
		sp.driveDream(context.Background(), d2, map[string]liveAgent{
			dreamName: {Pane: "w-dream-2:p1", Status: "idle"},
		})

		if got := readLastOutcome(sp); got != "ok" {
			t.Fatalf("retry success last_dream_outcome = %q, want ok", got)
		}
		if got := sp.lastDream(); !got.Equal(doneAt) {
			t.Fatalf("retry success last_dream = %v, want %v", got, doneAt)
		}
		sp.mu.Lock()
		retriesAfterOk := sp.dreamNightlyRetries
		retryAfterOk := sp.dreamRetryAfter
		sp.mu.Unlock()
		if retriesAfterOk != 0 || !retryAfterOk.IsZero() {
			t.Fatalf("retry state should clear on success: retries=%d retryAfter=%v", retriesAfterOk, retryAfterOk)
		}
	})

	t.Run("abrupt_exit_without_journal_defers_retry_and_fast_fails_early_crash", func(t *testing.T) {
		winStart := time.Date(2026, 12, 17, 4, 0, 0, 0, time.UTC)
		yesterday := winStart.AddDate(0, 0, -1)
		sp, setNow, _, _, _ := newDreamFakeEnv(t, winStart)

		// 1) Agent worked, then disappeared (!alive) without writing any journal.
		sp.checkDream(context.Background(), map[string]liveAgent{}, false, false)
		d1 := waitDreamStarted(t, sp)
		setNow(winStart.Add(3 * time.Minute))
		sp.driveDream(context.Background(), d1, map[string]liveAgent{
			dreamName: {Pane: "w-dream-1:p1", Status: "working"},
		})
		exitAt := winStart.Add(7 * time.Minute)
		setNow(exitAt)
		sp.driveDream(context.Background(), d1, map[string]liveAgent{})

		if sp.dreaming() {
			t.Fatal("dream should finish when process exits")
		}
		if got := sp.lastDream(); !got.Equal(yesterday) {
			t.Fatalf("abrupt exit without journal must NOT mark today done: got %v, want %v", got, yesterday)
		}
		sp.mu.Lock()
		retries1 := sp.dreamNightlyRetries
		retryAfter1 := sp.dreamRetryAfter
		sp.mu.Unlock()
		if retries1 != 1 || !retryAfter1.Equal(exitAt.Add(5*time.Minute)) {
			t.Fatalf("abrupt exit should defer retry 1/2 in 5m: retries=%d retryAfter=%v", retries1, retryAfter1)
		}

		// 2) Retry #1 crashes immediately before working (!alive && !worked):
		// must exit after the short missingAt grace instead of stalling 25 minutes.
		retryStart := exitAt.Add(5*time.Minute + time.Second)
		setNow(retryStart)
		sp.checkDream(context.Background(), map[string]liveAgent{}, false, false)
		d2 := waitDreamStarted(t, sp)
		setNow(retryStart.Add(2 * time.Second))
		sp.driveDream(context.Background(), d2, map[string]liveAgent{})
		if !sp.dreaming() {
			t.Fatal("missingAt grace should tolerate a single transient empty tick")
		}
		crashAt := retryStart.Add(20 * time.Second)
		setNow(crashAt)
		sp.driveDream(context.Background(), d2, map[string]liveAgent{})
		if sp.dreaming() {
			t.Fatal("dream crashed before working should fail promptly after missingAt grace")
		}
		sp.mu.Lock()
		retries2 := sp.dreamNightlyRetries
		retryAfter2 := sp.dreamRetryAfter
		sp.mu.Unlock()
		if retries2 != 2 || !retryAfter2.Equal(crashAt.Add(15*time.Minute)) {
			t.Fatalf("second incomplete attempt should defer retry 2/2 in 15m: retries=%d retryAfter=%v", retries2, retryAfter2)
		}
	})

	t.Run("exceeding_max_retries_stops_without_loop_and_records_failure", func(t *testing.T) {
		winStart := time.Date(2026, 12, 17, 4, 0, 0, 0, time.UTC)
		sp, setNow, setScreen, dreamStarts, _ := newDreamFakeEnv(t, winStart)
		setScreen("Error: exceeded retry limit, last status: 429 Too Many Requests\n❯ \n")

		cur := winStart
		// Run initial attempt + 2 bounded retries = 3 total attempts, all failing on 429 without journal.
		for attempt := 0; attempt < 3; attempt++ {
			setNow(cur)
			sp.checkDream(context.Background(), map[string]liveAgent{}, false, false)
			d := waitDreamStarted(t, sp)
			cur = cur.Add(2 * time.Minute)
			setNow(cur)
			sp.driveDream(context.Background(), d, map[string]liveAgent{
				dreamName: {Pane: d.pane, Status: "working"},
			})
			cur = cur.Add(2 * time.Minute)
			setNow(cur)
			sp.driveDream(context.Background(), d, map[string]liveAgent{
				dreamName: {Pane: d.pane, Status: "idle"},
			})
			cur = cur.Add(8 * time.Second)
			setNow(cur)
			sp.driveDream(context.Background(), d, map[string]liveAgent{
				dreamName: {Pane: d.pane, Status: "idle"},
			})
			if attempt == 0 {
				cur = cur.Add(5*time.Minute + time.Second)
			} else if attempt == 1 {
				cur = cur.Add(15*time.Minute + time.Second)
			}
		}

		if dreamStarts.Load() != 3 {
			t.Fatalf("total dream attempts = %d, want 3 (1 initial + 2 retries)", dreamStarts.Load())
		}
		if got := readLastOutcome(sp); got != "failed" {
			t.Fatalf("last_dream_outcome after exhaustion = %q, want failed", got)
		}
		if got := sp.lastDream(); !got.Equal(cur) {
			t.Fatalf("last_dream after exhaustion = %v, want %v", got, cur)
		}
		if next := sp.nextDream(cur.Add(time.Minute)); !next.Equal(winStart.AddDate(0, 0, 1)) {
			t.Fatalf("nextDream after exhaustion = %v, want tomorrow %v", next, winStart.AddDate(0, 0, 1))
		}
		sp.mu.Lock()
		tm := sp.st.BuiltinTimers[routineDream]
		var errCount int
		for _, e := range sp.st.Entries {
			if e.Tone == "error" {
				errCount++
			}
		}
		sp.mu.Unlock()
		if errCount != 1 {
			t.Fatalf("expected exactly 1 final error entry after retry exhaustion, got %d", errCount)
		}
		if tm == nil || len(tm.Runs) == 0 || tm.Runs[len(tm.Runs)-1].Status != timerRunStatusFailed || !strings.Contains(tm.Runs[len(tm.Runs)-1].Summary, "429") {
			t.Fatalf("expected builtin:dream failed run summary mentioning 429, got %+v", tm)
		}

		// Subsequent ticks inside the 3-hour window must NOT trigger any further retries.
		for _, offset := range []time.Duration{time.Minute, 20 * time.Minute, 90 * time.Minute} {
			setNow(cur.Add(offset))
			sp.checkDream(context.Background(), map[string]liveAgent{}, false, false)
			if sp.dreaming() || dreamStarts.Load() != 3 {
				t.Fatalf("unexpected retry loop at +%s (dreaming=%v starts=%d)", offset, sp.dreaming(), dreamStarts.Load())
			}
		}
	})

	t.Run("window_boundary_and_permanent_error_stop_without_retrying", func(t *testing.T) {
		// 1) Near end of 3h window: 06:57 + 5m >= 07:00 -> stop immediately without scheduling retry.
		nearEnd := time.Date(2026, 12, 17, 6, 56, 0, 0, time.UTC)
		spWin, setNow, _, dreamStarts, _ := newDreamFakeEnv(t, nearEnd)
		spWin.checkDream(context.Background(), map[string]liveAgent{}, false, false)
		d := waitDreamStarted(t, spWin)
		setNow(nearEnd.Add(time.Minute))
		spWin.driveDream(context.Background(), d, map[string]liveAgent{
			dreamName: {Pane: d.pane, Status: "working"},
		})
		setNow(nearEnd.Add(2 * time.Minute))
		spWin.driveDream(context.Background(), d, map[string]liveAgent{})
		if got := readLastOutcome(spWin); got != "failed" {
			t.Fatalf("near-window-end failure outcome = %q, want failed", got)
		}
		if next := spWin.nextDream(nearEnd.Add(3 * time.Minute)); !next.Equal(time.Date(2026, 12, 18, 4, 0, 0, 0, time.UTC)) {
			t.Fatalf("near-window-end nextDream = %v, want tomorrow 04:00", next)
		}
		if dreamStarts.Load() != 1 {
			t.Fatalf("near-window-end starts = %d, want 1", dreamStarts.Load())
		}

		// 2) Permanent auth/API-key error: must fail immediately without burning retries.
		winStart := time.Date(2026, 12, 17, 4, 0, 0, 0, time.UTC)
		spPerm, setNowPerm, setScreenPerm, permStarts, _ := newDreamFakeEnv(t, winStart)
		setScreenPerm("401 Unauthorized: invalid api key\n❯ \n")
		spPerm.checkDream(context.Background(), map[string]liveAgent{}, false, false)
		dp := waitDreamStarted(t, spPerm)
		setNowPerm(winStart.Add(2 * time.Minute))
		spPerm.driveDream(context.Background(), dp, map[string]liveAgent{
			dreamName: {Pane: dp.pane, Status: "working"},
		})
		setNowPerm(winStart.Add(3 * time.Minute))
		spPerm.driveDream(context.Background(), dp, map[string]liveAgent{
			dreamName: {Pane: dp.pane, Status: "idle"},
		})
		setNowPerm(winStart.Add(3*time.Minute + 8*time.Second))
		spPerm.driveDream(context.Background(), dp, map[string]liveAgent{
			dreamName: {Pane: dp.pane, Status: "idle"},
		})
		if got := readLastOutcome(spPerm); got != "failed" {
			t.Fatalf("permanent auth error outcome = %q, want failed", got)
		}
		spPerm.mu.Lock()
		permRetries := spPerm.dreamNightlyRetries
		spPerm.mu.Unlock()
		if permRetries != 0 || permStarts.Load() != 1 {
			t.Fatalf("permanent auth error should not schedule retries (retries=%d starts=%d)", permRetries, permStarts.Load())
		}
	})

	t.Run("manual_dream_remains_immediate_despite_nightly_backoff_or_exhaustion", func(t *testing.T) {
		winStart := time.Date(2026, 12, 17, 4, 0, 0, 0, time.UTC)
		yesterday := winStart.AddDate(0, 0, -1)
		sp, setNow, _, dreamStarts, _ := newDreamFakeEnv(t, winStart)

		// Put nightly dream into deferred backoff (1/2 used, waiting until 04:12).
		sp.mu.Lock()
		sp.dreamRetryDay = "2026-12-17"
		sp.dreamNightlyRetries = 1
		sp.dreamRetryAfter = winStart.Add(12 * time.Minute)
		sp.mu.Unlock()

		// Manual trigger at 04:08 starts immediately even during nightly backoff.
		setNow(winStart.Add(8 * time.Minute))
		if err := sp.StartDream(context.Background(), "manual"); err != nil {
			t.Fatalf("manual StartDream during nightly backoff failed: %v", err)
		}
		dm1 := waitDreamStarted(t, sp)
		// Manual dream exits without writing a journal -> fails without locking out future manual runs
		// and without corrupting nightly retry count or advancing last_dream.
		setNow(winStart.Add(9 * time.Minute))
		sp.driveDream(context.Background(), dm1, map[string]liveAgent{
			dreamName: {Pane: dm1.pane, Status: "working"},
		})
		sp.driveDream(context.Background(), dm1, map[string]liveAgent{})

		if got := sp.lastDream(); !got.Equal(yesterday) {
			t.Fatalf("failed manual dream must not advance last_dream: got %v, want %v", got, yesterday)
		}
		sp.mu.Lock()
		keptNightlyRetries := sp.dreamNightlyRetries
		sp.mu.Unlock()
		if keptNightlyRetries != 1 {
			t.Fatalf("failed manual dream should preserve nightly retry state, got %d", keptNightlyRetries)
		}

		// Simulate nightly retries exhausted & today marked failed.
		exhaustedAt := winStart.Add(35 * time.Minute)
		sp.setLastDream(exhaustedAt)
		sp.setLastDreamOutcome("failed")

		// Manual trigger at 09:15 must still start immediately and succeed once journal is written.
		morning := time.Date(2026, 12, 17, 9, 15, 0, 0, time.UTC)
		setNow(morning)
		if err := sp.StartDream(context.Background(), "manual"); err != nil {
			t.Fatalf("manual StartDream after nightly failure exhaustion blocked: %v", err)
		}
		dm2 := waitDreamStarted(t, sp)
		setNow(morning.Add(time.Minute))
		sp.driveDream(context.Background(), dm2, map[string]liveAgent{
			dreamName: {Pane: dm2.pane, Status: "working"},
		})
		manualJournal := filepath.Join(sp.routerDir(), "dreams", journalName(dm2.at)+".md")
		if err := os.WriteFile(manualJournal, []byte("手动补跑整理完成。\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		setNow(morning.Add(2 * time.Minute))
		sp.driveDream(context.Background(), dm2, map[string]liveAgent{
			dreamName: {Pane: dm2.pane, Status: "idle"},
		})
		setNow(morning.Add(2*time.Minute + 8*time.Second))
		sp.driveDream(context.Background(), dm2, map[string]liveAgent{
			dreamName: {Pane: dm2.pane, Status: "idle"},
		})

		if dreamStarts.Load() != 2 {
			t.Fatalf("manual starts = %d, want 2", dreamStarts.Load())
		}
		if got := readLastOutcome(sp); got != "ok" {
			t.Fatalf("manual recovery last_dream_outcome = %q, want ok", got)
		}
		if got := sp.lastDream(); !got.Equal(morning.Add(2*time.Minute + 8*time.Second)) {
			t.Fatalf("manual recovery last_dream = %v, want completion time", got)
		}
	})

	t.Run("hub_restart_pending_recovery_blocks_duplicate_launch_then_recovers_once", func(t *testing.T) {
		winStart := time.Date(2026, 12, 17, 4, 0, 0, 0, time.UTC)
		recoverAt := winStart.Add(15 * time.Minute)
		var listFail atomic.Bool
		listFail.Store(true)
		var closedDreamWS atomic.Int32
		var dreamStarts atomic.Int32
		sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "workspace.list":
				if listFail.Load() {
					return nil, &HerdrError{Code: "unavailable", Message: "temporary failure"}, false
				}
				return map[string]any{
					"workspaces": []map[string]any{
						{"workspace_id": "ws-orphan-dream", "label": dreamLabel},
					},
				}, nil, false
			case "workspace.close":
				if wsID, _ := params["workspace_id"].(string); wsID == "ws-orphan-dream" {
					closedDreamWS.Add(1)
				}
				return map[string]any{}, nil, false
			case "agent.list":
				return map[string]any{"agents": []any{}}, nil, false
			case "workspace.create":
				lbl, _ := params["label"].(string)
				if lbl == dreamLabel {
					dreamStarts.Add(1)
					return map[string]any{
						"workspace": map[string]any{"workspace_id": "ws-recovered-dream"},
						"root_pane": map[string]any{"pane_id": "ws-recovered-dream:p1"},
					}, nil, false
				}
				return map[string]any{
					"workspace": map[string]any{"workspace_id": "ws-router"},
					"root_pane": map[string]any{"pane_id": "ws-router:p1"},
				}, nil, false
			default:
				return map[string]any{}, nil, false
			}
		})
		t.Cleanup(func() {
			dl := time.Now().Add(2 * time.Second)
			for time.Now().Before(dl) {
				sp.mu.Lock()
				busy := sp.routerLaunching || sp.dream != nil
				sp.mu.Unlock()
				if !busy {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			sp.waitDBMaintenance()
		})
		sp.nowFn = func() time.Time { return recoverAt }
		sp.mu.Lock()
		sp.st.Settings.DreamAt = "04:00"
		sp.activeDreamPending = true
		sp.st.Entries = append(sp.st.Entries, &Entry{
			ID: "e1", Role: "user", Thread: mainThread, Text: "chat before hub restart", At: winStart.Add(-time.Hour),
		})
		sp.mu.Unlock()
		sp.setLastDream(winStart.AddDate(0, 0, -1))
		sp.setActiveDream(winStart.Add(2*time.Minute), "nightly")

		// While workspace.list fails, activeDreamPending stays true and checkDream must NOT launch a duplicate dream.
		sp.checkDream(context.Background(), map[string]liveAgent{}, false, false)
		if sp.dreaming() || dreamStarts.Load() != 0 {
			t.Fatalf("checkDream must wait for pending active_dream cleanup (dreaming=%v starts=%d)", sp.dreaming(), dreamStarts.Load())
		}

		// Once workspace.list recovers, orphan dream workspace is closed and exactly 1 in-window retry launches.
		listFail.Store(false)
		sp.checkDream(context.Background(), map[string]liveAgent{}, false, false)
		d := waitDreamStarted(t, sp)
		if closedDreamWS.Load() == 0 || dreamStarts.Load() != 1 {
			t.Fatalf("expected orphan cleanup + 1 recovery retry (closed=%d starts=%d)", closedDreamWS.Load(), dreamStarts.Load())
		}
		if got := sp.loadDreamRecoveryRetries("2026-12-17"); got != 1 {
			t.Fatalf("dream_recovery_retry = %d, want 1", got)
		}

		// Completing the recovered run with a real journal clears dream_recovery_retry and marks today ok.
		journalPath := filepath.Join(sp.routerDir(), "dreams", journalName(d.at)+".md")
		if err := os.WriteFile(journalPath, []byte("重启后补跑成功。\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		sp.finishDream(context.Background(), d, true)
		if got := sp.loadDreamRecoveryRetries("2026-12-17"); got != 0 {
			t.Fatalf("dream_recovery_retry should clear after recovered dream succeeds, got %d", got)
		}
		if got := readLastOutcome(sp); got != "ok" {
			t.Fatalf("last_dream_outcome = %q, want ok", got)
		}
	})
}

func TestScreenLooksIdleACPProseAbovePrompt(t *testing.T) {
	t.Parallel()

	acpIdleScreens := []string{
		"排查结论如下：\n* 正在 running ...\n❯ ",
		"本轮结果：\n* 耗时 (12s)\n❯ ",
		"状态汇总：\n• build finished (4s)\n· reading logs…\n\n❯ \n",
	}
	for _, s := range acpIdleScreens {
		if screenLooksActivelyWorking(s) {
			t.Errorf("screenLooksActivelyWorking(%q) = true, want false", s)
		}
		if !screenLooksIdle(s) {
			t.Errorf("screenLooksIdle(%q) = false, want true", s)
		}
	}

	stillWorkingScreens := []string{
		"• Working (5s • esc to interrupt)\n❯ ",
		"✻ Thinking… (8s)\n❯ ",
		"• Working (5s)\n› Ask Codex to do anything",
	}
	for _, s := range stillWorkingScreens {
		if !screenLooksActivelyWorking(s) {
			t.Errorf("screenLooksActivelyWorking(%q) = false, want true", s)
		}
		if screenLooksIdle(s) {
			t.Errorf("screenLooksIdle(%q) = true, want false", s)
		}
	}
}
