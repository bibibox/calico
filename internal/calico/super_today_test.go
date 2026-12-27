package calico

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// todayEnv is a Hub whose clock reads now and whose chat holds entries.
func todayEnv(t *testing.T, now time.Time, entries ...*Entry) (*Super, func(method, path string, body any) *httptest.ResponseRecorder) {
	t.Helper()
	sp, _, call := newPendingTestEnv(t)
	sp.mu.Lock()
	sp.nowFn = func() time.Time { return now }
	for _, e := range entries {
		if e.Thread == "" {
			e.Thread = mainThread
		}
		sp.st.Seq = max(sp.st.Seq, int(idNum(e.ID)))
	}
	sp.st.Entries = append(sp.st.Entries, entries...)
	sp.changedLocked()
	sp.mu.Unlock()
	return sp, call
}

func getToday(t *testing.T, call func(method, path string, body any) *httptest.ResponseRecorder, date string) todayView {
	t.Helper()
	target := "/api/super/today"
	if date != "" {
		target += "?date=" + date
	}
	rec := call(http.MethodGet, target, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", target, rec.Code, rec.Body)
	}
	var v todayView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func todayRows(rows []todayRow) map[string]todayRow {
	m := map[string]todayRow{}
	for _, r := range rows {
		m[r.Title] = r
	}
	return m
}

func needIDs(needs []PendingItem) (ids []string) {
	for _, p := range needs {
		ids = append(ids, p.ID)
	}
	return ids
}

func TestTodayOneDayOfTheMainChat(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 14, 30, 0, 0, time.Local)
	yesterday, morning := now.AddDate(0, 0, -1), now.Add(-5*time.Hour)
	sp, call := todayEnv(t, now,
		&Entry{ID: "e1", Role: "user", Topic: "迁移", Text: "先跑一遍迁移演练", At: yesterday.Add(-time.Hour)},
		&Entry{ID: "e2", Role: "calico", Topic: "迁移", Re: &Quote{Entry: "e1"}, Text: "**演练通过**，结构没有漂移。下一步切生产。", At: yesterday},
		&Entry{ID: "e3", Role: "user", Topic: "查询计划", Text: "看下慢查询", At: morning},
		&Entry{ID: "e4", Role: "calico", Topic: "查询计划", Re: &Quote{Entry: "e3"}, Text: "### 根因\n- **联合索引**把 p99 从 180ms 降到 24ms。其余见下\n```sql\nEXPLAIN SELECT 1;\n```", At: morning.Add(time.Minute)},
		&Entry{ID: "e5", Role: "calico", Topic: "查询计划", Re: &Quote{Entry: "e3"}, Text: "收到，马上看。", At: morning.Add(2 * time.Minute)},
		&Entry{ID: "e6", Role: "calico", Topic: "发布检查", Text: "报告已生成：[检查单](/srv/out/check.md)", Files: []string{"/srv/out/spec.pdf"}, At: morning.Add(3 * time.Minute)},
		&Entry{ID: "e7", Role: "calico", Topic: "清理", Text: "删掉了 14 个旧样例。", At: morning.Add(4 * time.Minute)},
		// An unnamed exchange that began yesterday, and one whose reply quotes nothing.
		&Entry{ID: "e8", Role: "user", Text: "测试偶尔失败，查一下", At: yesterday.Add(time.Minute)},
		&Entry{ID: "e9", Role: "calico", Re: &Quote{Entry: "e8"}, Text: "是竞态，已换成通道同步。", At: morning.Add(5 * time.Minute)},
		&Entry{ID: "e10", Role: "user", Text: "午饭吃什么", At: morning.Add(6 * time.Minute)},
		&Entry{ID: "e11", Role: "calico", TurnOrigin: "e10", Text: "楼下那家面馆今天有位置。", At: morning.Add(7 * time.Minute)},
		&Entry{ID: "e12", Role: "user", Text: "好的", At: morning.Add(8 * time.Minute)},
		&Entry{ID: "e13", Role: "user", Thread: "sub:other", Text: "别的线程", At: morning.Add(9 * time.Minute)},
	)
	if _, err := sp.SetTopicClosedWithSummary(t.Context(), "清理", true, "旧样例清完，CI 全绿"); err != nil {
		t.Fatal(err)
	}
	at := func(h, m int) time.Time { return time.Date(2026, 12, 25, h, m, 0, 0, time.Local) }
	sp.mu.Lock()
	sp.st.LastReadEntryID = "e4"
	sp.st.Timers = []*Timer{
		{ID: "m1", Spec: "daily 09:00", Text: "past", Enabled: true, NextRun: at(9, 0)},
		{ID: "m2", Spec: "at 2026-12-25 18:00", Text: "切 **v0.5.1** 候选版", Topic: "发布检查", Enabled: true, NextRun: at(18, 0)},
		{ID: "m3", Spec: "at 2026-12-25 16:15", Text: "喝水", Kind: timerKindReminder, Enabled: true, NextRun: at(16, 15)},
		{ID: "m4", Spec: "daily 00:00", Text: "tomorrow", Enabled: true, NextRun: at(24, 0)},
		{ID: "m5", Spec: "in 1h", Text: "off", NextRun: at(17, 0)},
		{ID: "m6", Spec: "in 1h", Text: "card", For: "e7", Enabled: true, NextRun: at(15, 30)},
	}
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	check := func(label string) {
		t.Helper()
		v := getToday(t, call, "")
		if v.Date != "2026-12-25" || !v.IsToday || v.PrevDate != "2026-12-24" || v.NextDate != "" || v.EndsAt == nil || !v.EndsAt.Equal(at(24, 0)) {
			t.Fatalf("%s: day = %+v", label, v)
		}
		recent, done := todayRows(v.Recent), todayRows(v.Done)
		if len(recent) != 3 || len(done) != 2 {
			t.Fatalf("%s: recent %+v\ndone %+v", label, v.Recent, v.Done)
		}
		plan := recent["查询计划"]
		if plan.Summary != "根因 — 联合索引把 p99 从 180ms 降到 24ms。" || plan.RootID != "e3" || plan.LatestID != "e5" || plan.Status != "unread" || plan.Time != "09:32" {
			t.Errorf("%s: plan = %+v", label, plan)
		}
		if flaky := recent["测试偶尔失败，查一下"]; flaky.RootID != "e8" || flaky.Summary != "是竞态，已换成通道同步。" {
			t.Errorf("%s: a conversation begun yesterday = %+v", label, flaky)
		}
		if lunch := recent["午饭吃什么"]; lunch.RootID != "" || lunch.LatestID != "e11" || lunch.Summary != "楼下那家面馆今天有位置。" {
			t.Errorf("%s: an unquoted reply = %+v", label, lunch)
		}
		if c := done["清理"]; !c.Closed || c.Summary != "旧样例清完，CI 全绿" {
			t.Errorf("%s: closed = %+v", label, c)
		}
		var files []string
		for _, a := range done["发布检查"].Artifacts {
			files = append(files, a.Path+"|"+a.Title)
		}
		if !slices.Equal(files, []string{"/srv/out/spec.pdf|", "/srv/out/check.md|检查单"}) || done["发布检查"].Closed {
			t.Errorf("%s: delivered = %+v", label, done["发布检查"])
		}
		if tm := v.RemainingTimers; len(tm) != 2 || tm[0].ID != "m3" || tm[0].Kind != "reminder" || tm[1].Title != "切 v0.5.1 候选版" || tm[1].Time != "18:00" {
			t.Errorf("%s: timers = %+v", label, tm)
		}
		if v.Stats.WrappedUp {
			t.Errorf("%s: wrapped up with work left", label)
		}

		y := getToday(t, call, "2026-12-24")
		if y.IsToday || y.NextDate != "2026-12-25" || y.EndsAt != nil || len(y.RemainingTimers) != 0 || len(y.Done) != 0 {
			t.Fatalf("%s: yesterday = %+v", label, y)
		}
		if old := todayRows(y.Recent)["迁移"]; old.Summary != "演练通过，结构没有漂移。" || old.Status != "active" || old.Unread {
			t.Errorf("%s: yesterday's topic = %+v", label, old)
		}
	}
	check("in memory")
	sp.mu.Lock() // as after a restart: all but the working set is in SQLite alone
	sp.st.Entries = nil
	sp.mu.Unlock()
	check("cold")

	if v := getToday(t, call, "2026-12-01"); v.Recent == nil || len(v.Recent)+len(v.Done)+len(v.Needs)+len(v.Quiet) != 0 || v.Stats.WrappedUp {
		t.Errorf("an empty day = %+v", v)
	}
	for _, bad := range []string{"2026/12/25", "2026-13-01", "2026-2-3"} {
		if rec := call(http.MethodGet, "/api/super/today?date="+bad, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("date %s = %d", bad, rec.Code)
		}
	}
	etag := call(http.MethodGet, "/api/super/today", nil).Header().Get("ETag")
	req := httptest.NewRequest(http.MethodGet, "/api/super/today", nil)
	req.Header.Set("If-None-Match", etag)
	rec := httptest.NewRecorder()
	sp.s.superToday(rec, req)
	if etag == "" || rec.Code != http.StatusNotModified {
		t.Errorf("ETag %q again = %d", etag, rec.Code)
	}
}

func TestTodayIsTheOwnersAlone(t *testing.T) {
	t.Parallel()
	sp, _ := todayEnv(t, time.Now())
	mux := http.NewServeMux()
	sp.s.superRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/super/today", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("without a token = %d", rec.Code)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/super/today", nil)
	r.Pattern = "GET /api/super/today"
	if pairedDeviceAllowed(r, &Device{Kind: "machine"}) {
		t.Error("a paired machine may read the day")
	}
}

// What waits on the human is what the pending bar (state.todo) and the
// notebook (todos, and topics' pending cards) show, with nothing else.
func TestTodayNeedsMatchPendingBarAndNotebook(t *testing.T) {
	t.Parallel()
	now := time.Now()
	const menu = "Choose a format\n› 1. Compact\n  2. Detailed\nEnter to confirm · Esc to cancel"
	srv, sp, _ := newStartupTrustWatchdogEnv(t, &stwMockHerdr{panes: []stwMockPane{
		{name: "wk-ask", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "blocked", screen: menu},
		{name: "mine", paneID: "w2:p1", wsID: "w2", kind: "claude", status: "blocked", screen: menu},
	}}, nil)
	remind := now.AddDate(0, 0, 2)
	sp.mu.Lock()
	sp.nowFn = nil
	sp.st.Workers["wk-ask"] = &Worker{Name: "wk-ask", Kind: "claude", Status: "blocked", PaneID: "w1:p1", Topic: "导出", CreatedAt: now.Add(-time.Hour)}
	sp.workerBlockedSurfaced = map[string]bool{"wk-ask": true}
	sp.st.Seq = 50
	sp.st.Entries = append(sp.st.Entries,
		&Entry{ID: "e1", Role: "calico", Thread: mainThread, Topic: "旧决定", Text: "选哪个区域？", Options: []string{"北京", "上海"}, At: now.AddDate(0, 0, -3)},
		&Entry{ID: "e2", Role: "calico", Thread: mainThread, Topic: "报销", Text: "记得交发票", Check: true, At: now.AddDate(0, 0, -4)},
		&Entry{ID: "e3", Role: "calico", Thread: mainThread, Topic: "关掉的", Text: "要不要？", Options: []string{"要", "不要"}, At: now.AddDate(0, 0, -3)},
		&Entry{ID: "e4", Role: "calico", Thread: mainThread, Topic: "上线", Text: "现在上线吗？", Options: []string{"上线", "再等等"}, At: now.Add(-3 * time.Second)},
		&Entry{ID: "e5", Role: "calico", Thread: mainThread, Topic: "体检", Text: "约下周体检", Check: true, At: now.Add(-2 * time.Second)},
		&Entry{ID: "e6", Role: "user", Thread: mainThread, Topic: "导出", Text: "导出报表", At: now.Add(-time.Second)},
	)
	sp.st.ClosedTopics = map[string]string{normalizeTopicKey("关掉的"): "e3"}
	sp.st.Timers = []*Timer{{ID: "m1", Spec: "once", Text: "体检", For: "e5", Thread: mainThread, Enabled: true, NextRun: remind}}
	sp.changedLocked()
	sp.mu.Unlock()

	v, err := srv.today(t.Context(), now, now)
	if err != nil {
		t.Fatal(err)
	}
	st := srv.state(t.Context())
	srv.withTodo(t.Context(), &st, srv.mainPending())
	bar := needIDs(st.Todo)
	if want := []string{"ask:w2:p1", "e4", "ask:w1:p1"}; !slices.Equal(bar, want) || v.Stats.OpenPendingCount != len(want) {
		t.Fatalf("the pending bar has %v, want %v; Today counts %d", bar, want, v.Stats.OpenPendingCount)
	}
	// An older decision (e1) still waits on the human, so it goes before the dialog the assistant may answer.
	if got := needIDs(v.Needs); len(got) < 4 || !slices.Equal(got[:4], []string{"ask:w2:p1", "e4", "e1", "ask:w1:p1"}) {
		t.Errorf("needs = %v", got)
	}
	bc := srv.broadcaster()
	_, stop := bc.subscribe(srv)
	defer stop()
	for end := time.Now().Add(5 * time.Second); bc.snapshot().panes == nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no state from the broadcaster")
		}
	}
	if kept := needIDs(bc.snapshot().panes.asks); !slices.Equal(kept, []string{bar[0], bar[2]}) {
		t.Errorf("the broadcaster keeps %v as the dialogs of %v", kept, bar)
	}
	rec := httptest.NewRecorder()
	srv.superSnapshot(rec, httptest.NewRequest(http.MethodGet, "/api/super", nil))
	var sup superView
	if err := json.Unmarshal(rec.Body.Bytes(), &sup); err != nil {
		t.Fatal(err)
	}
	shown := append(bar, needIDs(sup.Todos)...)
	for _, tp := range sup.Topics {
		for _, id := range tp.PendingIDs {
			if !slices.Contains(shown, id) {
				shown = append(shown, id)
			}
		}
	}
	got := needIDs(v.Needs)
	slices.Sort(got)
	slices.Sort(shown)
	if !slices.Equal(got, shown) || slices.Contains(got, "e3") || !slices.Contains(got, "e1") {
		t.Fatalf("needs %v, the page shows %v", got, shown)
	}
	for _, p := range v.Needs {
		switch p.ID {
		case "ask:w1:p1":
			if p.Topic != "导出" || p.Summary == "" || p.Ask != nil {
				t.Errorf("a worker's dialog = %+v", p)
			}
		case "e5":
			if p.RemindAt == nil || !p.RemindAt.Equal(remind) {
				t.Errorf("a to-do's reminder = %+v", p)
			}
		}
	}
	if now.Hour() == 0 && now.Minute() == 0 {
		return // the messages above may be yesterday's
	}
	for title, want := range map[string]string{"上线": "attn", "导出": "attn", "体检": "active"} { // a to-do marks no topic
		if r := todayRows(v.Recent)[title]; r.Status != want {
			t.Errorf("%s is %q, want %q", title, r.Status, want)
		}
	}
	// A timer moved into a closed topic opens it in the notebook, its old decision with it.
	sp.mu.Lock()
	sp.st.Timers = append(sp.st.Timers, &Timer{ID: "m2", Spec: "in 2h", Text: "x", Topic: "关掉的", Thread: mainThread, Enabled: true, NextRun: now.Add(48 * time.Hour)})
	sp.changedLocked()
	sp.mu.Unlock()
	if v, _ = srv.today(t.Context(), now, now); !slices.Contains(needIDs(v.Needs), "e3") {
		t.Errorf("needs miss a decision the notebook shows: %v", needIDs(v.Needs))
	}
	sp.DismissAll(mainThread, []string{"e4"})
	if v, _ = srv.today(t.Context(), now, now); slices.Contains(needIDs(v.Needs), "e4") || todayRows(v.Recent)["上线"].Status == "attn" {
		t.Errorf("a dismissed card still waits: %+v", v.Needs)
	}
}

// Worker reports, dreaming and housekeeping are not news; what the human set
// or has to look at is.
func TestTodayLeavesOutHousekeeping(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.Local)
	at := now.Add(-time.Hour)
	sp, call := todayEnv(t, now)
	sp.mu.Lock()
	sp.st.Workers["wk-a"] = &Worker{Name: "wk-a", Kind: "claude", Status: "idle", OriginEntry: "e900", CreatedAt: at}
	sp.addEventKindLocked(mainThread, "wk-a 回报：写完了", "wk-a", "done", entryKindWorkerReport)
	sp.addEventKindLocked(mainThread, "wk-a 完成了一轮", "wk-a", "done", entryKindWorkerNoise)
	sp.addEntryLocked("event", mainThread, "派出 wk-a（claude）：写测试", "wk-a", "spawn")
	sp.addMaintEventLocked("Calico 醒了，记忆整理好了", "")
	sp.addSilentEntryLocked("event", mainThread, friendlyDreamStartError(nil), "", "error")
	sp.addSilentEntryLocked("event", mainThread, "Calico 整理记忆时停在一个确认上，点这里看看", dreamName, "blocked")
	sp.addSilentEntryLocked("event", mainThread, "这次整理记忆没有完成，Calico 先醒过来了", "", "error")
	sp.postReminderLocked("整理记忆卡片")
	sp.addEntryLocked("event", mainThread, "Calico 连接模型服务超时", routerName, "error")
	for _, e := range sp.st.Entries {
		e.At = at
	}
	sp.mu.Unlock()
	v := getToday(t, call, "")
	rows := todayRows(v.Recent)
	if len(rows) != 2 || rows["提醒：整理记忆卡片"].Event != "reminder" || rows["Calico 连接模型服务超时"].Event != "error" || len(v.Done) != 0 {
		t.Fatalf("rows = %+v, done = %+v", v.Recent, v.Done)
	}
	for _, r := range rows {
		if r.RootID != "" || r.LatestID == "" || r.Status == "attn" {
			t.Errorf("a Hub row = %+v", r)
		}
	}
	if v.Stats.ActiveWorkerCount != 0 {
		t.Error("an idle worker counts as work")
	}
}

func TestTodayWorkersKeepATopicOpen(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.Local)
	sp, call := todayEnv(t, now,
		&Entry{ID: "e1", Role: "user", Topic: "构建", Text: "跑构建", At: now.Add(-2 * time.Hour)},
		&Entry{ID: "e2", Role: "calico", Topic: "构建", Text: "日志已保存到 /srv/out/build.txt", At: now.Add(-time.Hour)},
	)
	worker := func(status, lastErr string) {
		sp.mu.Lock()
		sp.st.Workers["wk-b"] = &Worker{Name: "wk-b", Kind: "claude", Status: status, LastError: lastErr, Topic: "构建", CreatedAt: now.Add(-time.Hour)}
		sp.changedLocked()
		sp.mu.Unlock()
	}
	for _, c := range []struct {
		status, err, want, kind string
		wrapped                 bool
	}{
		{"working", "", "running", "", false},
		{"error", `API Error: 429 {"error":{"type":"rate_limit_error"}}`, "attn", "rate_limit", false},
		{"idle", "", "done", "", true},
	} {
		worker(c.status, c.err)
		v := getToday(t, call, "")
		rows := append(v.Recent, v.Done...)
		if len(rows) != 1 || rows[0].Status != c.want || rows[0].ErrorKind != c.kind || v.Stats.WrappedUp != c.wrapped {
			t.Errorf("worker %s: rows %+v, stats %+v", c.status, rows, v.Stats)
		}
		// Yesterday's page says nothing of what runs now.
		if y := getToday(t, call, "2026-12-24"); y.Stats.ActiveWorkerCount != 0 {
			t.Errorf("worker %s shows on a past day", c.status)
		}
	}
}

func TestTodayClosedOnItsOwnDay(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.Local)
	sp, call := todayEnv(t, now,
		&Entry{ID: "e1", Role: "calico", Topic: "旧档", Text: "收尾了旧档。", At: now.AddDate(0, 0, -1)},
		&Entry{ID: "e2", Role: "calico", Topic: "晚关", Text: "昨天就说完了。", At: now.AddDate(0, 0, -1)},
	)
	sp.mu.Lock()
	sp.st.ClosedTopics = map[string]string{"旧档": "e1"} // from before closing times were kept
	sp.mu.Unlock()
	if _, err := sp.SetTopicClosed(t.Context(), "晚关", true); err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	sp.st.LastReadEntryID = "e1"
	sp.mu.Unlock()
	y, v := getToday(t, call, "2026-12-24"), getToday(t, call, "")
	if len(y.Done) != 1 || y.Done[0].Topic != "旧档" || len(y.Recent) != 1 || y.Recent[0].Closed || y.Recent[0].Unread {
		t.Errorf("yesterday: done %+v, recent %+v", y.Done, y.Recent)
	}
	if len(v.Done) != 1 || v.Done[0].Topic != "晚关" || v.Done[0].Time != "14:00" || !v.Stats.WrappedUp {
		t.Errorf("today: %+v", v)
	}
	// A timer moved into closed topics opens them now, not on the day they closed.
	sp.mu.Lock()
	for i, topic := range []string{"旧档", "晚关"} {
		sp.st.Timers = append(sp.st.Timers, &Timer{ID: fmt.Sprint("m", i), Spec: "in 2h", Text: "x", Topic: topic, Thread: mainThread, Enabled: true, NextRun: now.Add(time.Hour)})
	}
	sp.mu.Unlock()
	if y, v = getToday(t, call, "2026-12-24"), getToday(t, call, ""); len(y.Done) != 1 || y.Done[0].Topic != "旧档" || len(v.Done) != 0 {
		t.Errorf("with timers waiting: yesterday done %+v, today done %+v", y.Done, v.Done)
	}
	sp.mu.Lock()
	sp.st.Timers = nil
	e := sp.addEntryLocked("user", mainThread, "晚关还有一点", "", "")
	e.At, e.Topic = now, "晚关"
	sp.reviveClosedTopicForEntryLocked(e)
	sp.mu.Unlock()
	if v = getToday(t, call, ""); len(v.Done) != 0 || len(v.Recent) != 1 {
		t.Errorf("a topic spoken in again stays done: %+v", v)
	}
}

func TestTodayClosedAgainAfterMoreWasSaid(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.Local)
	sp, call := todayEnv(t, now,
		&Entry{ID: "e1", Role: "calico", Topic: "合并", Text: "先到这里。", At: now.AddDate(0, 0, -1)},
		&Entry{ID: "e2", Role: "calico", Topic: "合并", Text: "并进来的后续。", At: now},
	)
	sp.mu.Lock() // closed yesterday, then newer messages were moved in
	sp.st.ClosedTopics = map[string]string{"合并": "e1"}
	sp.st.TopicMeta = map[string]TopicMeta{"合并": {ClosedAt: now.AddDate(0, 0, -1)}}
	sp.mu.Unlock()
	if v := getToday(t, call, ""); len(v.Recent) != 1 || len(v.Done) != 0 {
		t.Errorf("before: %+v", v)
	}
	if _, err := sp.SetTopicClosed(t.Context(), "合并", true); err != nil {
		t.Fatal(err)
	}
	if v := getToday(t, call, ""); len(v.Done) != 1 || !v.Done[0].Closed {
		t.Errorf("closed again today, but recent %+v, done %+v", v.Recent, v.Done)
	}
}

func TestTodayDoneAndWrappedUp(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.Local)
	delivery := func() *Entry {
		return &Entry{ID: "e2", Role: "calico", Topic: "体检", Text: "已生成 [体检单](/srv/out/form.pdf)", At: now.Add(-time.Hour)}
	}
	check := func(at time.Time) *Entry {
		return &Entry{ID: "e1", Role: "calico", Topic: "体检", Text: "约体检", Check: true, At: at}
	}
	card := func(next time.Time) []*Timer {
		return []*Timer{{ID: "m1", Spec: "once", Text: "体检", For: "e1", Thread: mainThread, Enabled: true, NextRun: next}}
	}
	for name, c := range map[string]struct {
		entries       []*Entry
		timers        []*Timer
		done, wrapped bool
	}{
		"delivered":              {entries: []*Entry{delivery()}, done: true, wrapped: true},
		"to-do due later":        {entries: []*Entry{check(now.Add(-2 * time.Hour)), delivery()}, timers: card(now.AddDate(0, 0, 3)), done: true, wrapped: true},
		"to-do due today":        {entries: []*Entry{check(now.Add(-2 * time.Hour)), delivery()}, timers: card(now.Add(time.Hour)), done: true},
		"old to-do, no reminder": {entries: []*Entry{check(now.AddDate(0, 0, -2)), delivery()}, done: true, wrapped: true},
		"thanked":                {entries: []*Entry{delivery(), {ID: "e3", Role: "user", Topic: "体检", Text: "好的，谢谢", At: now}}, done: true, wrapped: true},
		"asked for more":         {entries: []*Entry{delivery(), {ID: "e3", Role: "user", Topic: "体检", Text: "第三节重写一下", At: now}}},
		"asked elsewhere":        {entries: []*Entry{delivery(), {ID: "e3", Role: "user", Text: "再查一下昨天的报警", At: now}}, done: true},
		"taken in silence":       {entries: []*Entry{delivery(), {ID: "e3", Role: "user", Text: "记一下这件事", SilentAck: true, At: now}}, done: true, wrapped: true},
		"two answered at once": {entries: []*Entry{delivery(), {ID: "e3", Role: "user", Text: "帮我看下昨天的报警", At: now}, {ID: "e4", Role: "user", Text: "就是夜里那条", At: now},
			{ID: "e5", Role: "calico", Text: "是磁盘满了，已清理。", At: now}}, done: true, wrapped: true},
		"answered on another topic": {entries: []*Entry{delivery(), {ID: "e3", Role: "user", Topic: "报警", Text: "看下昨天的报警", At: now},
			{ID: "e4", Role: "calico", Topic: "账单", Text: "账单已核对。", At: now}}, done: true},
		"another message answered": {entries: []*Entry{delivery(), {ID: "e3", Role: "user", Topic: "体检", Text: "第三节重写一下", At: now}, {ID: "e4", Role: "user", Text: "午饭吃什么", At: now},
			{ID: "e5", Role: "calico", TurnOrigin: "e4", Text: "楼下那家面馆有位置。", At: now}}},
		"only an engine card came": {entries: []*Entry{delivery(), {ID: "e3", Role: "user", Topic: "体检", Text: "第三节重写一下", At: now},
			{ID: "e4", Role: "calico", Tone: "quota-switch", Text: "当前模型额度已满", Options: []string{"切到 Codex"}, SwitchOptions: []RouterSwitchOption{{Kind: "codex"}}, At: now}}},
	} {
		sp, call := todayEnv(t, now, c.entries...)
		sp.mu.Lock()
		sp.st.Timers = c.timers
		sp.mu.Unlock()
		if v := getToday(t, call, ""); (len(v.Done) == 1) != c.done || v.Stats.WrappedUp != c.wrapped {
			t.Errorf("%s: recent %+v, done %+v, wrapped up %v", name, v.Recent, v.Done, v.Stats.WrappedUp)
		}
	}
}

func TestTodayRowsAlwaysHaveATitle(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.Local)
	_, call := todayEnv(t, now,
		&Entry{ID: "e1", Role: "user", Text: "```\nfoo\n```", At: now},
		&Entry{ID: "e2", Role: "calico", Text: "![](/srv/out/a.png)", At: now},
		&Entry{ID: "e3", Role: "user", Text: "附件：\n/x/y.png", At: now},
		&Entry{ID: "e4", Role: "calico", Topic: "---", Text: "已生成 [说明](/srv/out/note.md)", At: now},
	)
	v := getToday(t, call, "")
	recent, done := todayRows(v.Recent), todayRows(v.Done)
	for title, rows := range map[string]map[string]todayRow{"foo": recent, "📎": recent, "a.png": done, "---": done} {
		if _, ok := rows[title]; !ok {
			t.Errorf("no row titled %q: recent %+v, done %+v", title, v.Recent, v.Done)
		}
	}
	if recent["foo"].Summary != "" {
		t.Errorf("a title said twice: %+v", recent["foo"])
	}
}

func TestTodayQuietRuns(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 15, 0, 0, 0, time.Local)
	sp, call := todayEnv(t, now)
	run := func(at time.Time, status, summary string) TimerRun {
		return TimerRun{FiredAt: at, Status: status, Summary: summary}
	}
	early, late := now.Add(-6*time.Hour), time.Date(2026, 12, 24, 23, 55, 0, 0, time.Local)
	sp.mu.Lock()
	sp.st.Timers = []*Timer{
		{ID: "m1", Text: "好的，检查 **依赖漂移**", Runs: []TimerRun{
			run(now.Add(-time.Hour), timerRunStatusSilent, "check_cmd 静默通过（退出码 0，无输出）"),
			run(now.Add(-2*time.Hour), timerRunStatusReplied, "有漂移"),
			run(now.Add(-3*time.Hour), timerRunStatusSkipped, "called off"),
			run(late, timerRunStatusSilent, ""),
		}},
		{ID: "m2", Text: "card", For: "e2", Runs: []TimerRun{run(early, timerRunStatusSilent, "linked card closed")}},
	}
	sp.st.BuiltinTimers = map[string]*Timer{
		routineStaleFollow: {Runs: []TimerRun{run(early, timerRunStatusSkipped, "")}},
		routineDream:       {Runs: []TimerRun{run(early.Add(-time.Hour), timerRunStatusSkipped, ""), run(early, timerRunStatusFailed, "boom")}},
	}
	sp.mu.Unlock()
	said := func(date string) (out []string) {
		for _, q := range getToday(t, call, date).Quiet {
			out = append(out, q.Time+" "+q.ID+" "+q.Title+" "+q.ReasonKind)
		}
		return out
	}
	if got, want := said(""), []string{
		"14:00 m1 检查 依赖漂移 check_cmd", "09:00 builtin:stale_follow 滞留事项轻提醒 no_signals", "08:00 builtin:dream 夜间记忆整理 dream_skipped",
	}; !slices.Equal(got, want) {
		t.Errorf("quiet = %q", got)
	}
	if got := said("2026-12-24"); !slices.Equal(got, []string{"23:55 m1 检查 依赖漂移 silent_run"}) {
		t.Errorf("yesterday's quiet = %q", got)
	}
}

func TestLocalDayStartAcrossClockChanges(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		zone, date, start string
		hours             float64
	}{
		{"Asia/Shanghai", "2026-12-25", "2026-12-24T16:00:00Z", 24},
		{"America/Los_Angeles", "2026-03-08", "2026-03-08T08:00:00Z", 23},
		{"America/Los_Angeles", "2026-11-01", "2026-11-01T07:00:00Z", 25},
		{"Africa/Cairo", "2024-04-26", "2024-04-25T22:00:00Z", 23},      // no midnight: 00:00 is 01:00
		{"America/Sao_Paulo", "2018-11-04", "2018-11-04T03:00:00Z", 23}, // the same
		{"America/Havana", "2024-11-03", "2024-11-03T04:00:00Z", 25},    // two midnights
		{"Africa/Cairo", "2024-10-31", "2024-10-30T21:00:00Z", 25},      // 24:00 is 23:00 again
	} {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Skip(err)
		}
		day, _ := time.Parse(time.DateOnly, c.date)
		start, end := localDayStart(day, loc), localDayStart(day.AddDate(0, 0, 1), loc)
		if got := start.UTC().Format(time.RFC3339); got != c.start || end.Sub(start).Hours() != c.hours {
			t.Errorf("%s in %s starts %s and lasts %v, want %s and %vh", c.date, c.zone, got, end.Sub(start), c.start, c.hours)
		}
	}
	loc, _ := time.LoadLocation("Africa/Cairo")
	first := time.Date(2024, 4, 26, 1, 0, 0, 0, loc)
	_, call := todayEnv(t, time.Date(2024, 4, 26, 9, 0, 0, 0, loc),
		&Entry{ID: "e1", Role: "calico", Topic: "before", Text: "last night", At: first.Add(-time.Second)},
		&Entry{ID: "e2", Role: "calico", Topic: "after", Text: "this morning", At: first},
	)
	if v := getToday(t, call, "2024-04-26"); !v.IsToday || len(v.Recent) != 1 || v.Recent[0].Topic != "after" || v.Recent[0].Time != "01:00" {
		t.Errorf("a day without midnight = %+v", v)
	}
}

func TestTopicMetaSavedMovedAndCleared(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.Local)
	sp, call := todayEnv(t, now, &Entry{ID: "e1", Role: "calico", Topic: "Cache", Text: "Hit rate is 94%.", At: now})
	saved := func() map[string]TopicMeta {
		t.Helper()
		st, err := loadState(sp.db, sp.dir)
		if err != nil {
			t.Fatal(err)
		}
		return st.TopicMeta
	}
	post := func(path string, body map[string]any) map[string]any {
		t.Helper()
		rec := call(http.MethodPost, path, body)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST %s = %d: %s", path, rec.Code, rec.Body)
		}
		var res map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		return res
	}
	if rec := call(http.MethodPost, topicUpdatePath, map[string]any{"topic": "Cache"}); rec.Code != http.StatusBadRequest {
		t.Errorf("an update of nothing = %d", rec.Code)
	}
	post(topicUpdatePath, map[string]any{"topic": "Cache", "summary": "Warmed\n up  " + strings.Repeat("x", 300)})
	if s := getToday(t, call, "").Recent[0].Summary; !strings.HasPrefix(s, "Warmed up xx") || len([]rune(s)) != topicSummaryRunes {
		t.Errorf("summary = %q", s)
	}
	if res := post(topicClosePath, map[string]any{"topic": "cache", "summary": "Shipped"}); res["changed"] != true || res["summary"] != "Shipped" {
		t.Errorf("close = %v", res)
	}
	if res := post(topicClosePath, map[string]any{"topic": "Cache"}); res["changed"] != false || res["summary"] != "Shipped" {
		t.Errorf("close again = %v", res)
	}
	if m := saved()["cache"]; m.Summary != "Shipped" || !m.ClosedAt.Equal(now) {
		t.Errorf("saved = %+v", m)
	}
	post(topicOrganizePath, map[string]any{"from": "Cache", "to": "Edge cache"})
	if m := saved(); len(m) != 1 || m["edge cache"].Summary != "Shipped" || m["edge cache"].ClosedAt.IsZero() {
		t.Errorf("after a rename = %+v", m)
	}
	if v := getToday(t, call, ""); len(v.Done) != 1 || v.Done[0].Topic != "Edge cache" || v.Done[0].Summary != "Shipped" {
		t.Errorf("a renamed closed topic = %+v", v)
	}
	post(topicClosePath, map[string]any{"topic": "Edge cache", "closed": false})
	if m := saved()["edge cache"]; !m.ClosedAt.IsZero() || m.Summary != "Shipped" {
		t.Errorf("reopened = %+v", m)
	}
	post(topicUpdatePath, map[string]any{"topic": "Edge cache", "summary": ""})
	if m := saved(); len(m) != 0 {
		t.Errorf("cleared = %+v", m)
	}
	// A reply's goes to its topic, named or quoted; one of no topic is sent all the same, and says so.
	res := post("/api/super/reply", map[string]any{"text": "Rolled out.", "topic": "Rollout", "summary": "Live everywhere"})
	if m := saved()["rollout"]; m.Summary != "Live everywhere" || res["warning"] != nil {
		t.Errorf("reply summary = %+v, %v", m, res)
	}
	res = post("/api/super/reply", map[string]any{"text": "Watching it.", "re": res["entry"], "summary": "Watching"})
	if m := saved(); len(m) != 1 || m["rollout"].Summary != "Watching" {
		t.Errorf("quoted reply summary = %+v, %v", m, res)
	}
	if res = post("/api/super/reply", map[string]any{"text": "Good morning.", "summary": "Hello"}); res["entry"] == "" || !strings.Contains(fmt.Sprint(res["warning"]), "--summary") || len(saved()) != 1 {
		t.Errorf("reply summary without a topic = %v", res)
	}
	post(topicUpdatePath, map[string]any{"topic": "Rollout", "summary": ""})

	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			if _, err := sp.UpdateTopicSummary(fmt.Sprint("t", i), "s"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if m := saved(); len(m) != 12 {
		t.Errorf("%d of 12 summaries set at once were kept", len(m))
	}
	many := map[string]TopicMeta{}
	for i := range maxTopicMeta {
		many = withTopicMeta(many, fmt.Sprint(i), func(m *TopicMeta) { m.ClosedAt = now.Add(time.Duration(i) * time.Second) })
	}
	many = withTopicMeta(many, "new", func(m *TopicMeta) { m.setSummary("s", now.Add(time.Hour)) })
	if _, old := many["0"]; old || len(many) != maxTopicMeta {
		t.Errorf("kept %d, the oldest among them: %v", len(many), old)
	}
}

func TestTodaySigFollowsTimersAndSummaries(t *testing.T) {
	t.Parallel()
	now := time.Now()
	sp, call := todayEnv(t, now)
	sig := func() string {
		var v superView
		_ = json.Unmarshal(call(http.MethodGet, "/api/super", nil).Body.Bytes(), &v)
		return v.TodaySig
	}
	seen := []string{sig()}
	for _, change := range []func(){
		func() { sp.st.Timers = []*Timer{{ID: "m1", Text: "a", Enabled: true, NextRun: now.Add(time.Hour)}} },
		func() { sp.st.Timers[0].Text = "b" },
		func() { sp.st.Timers[0].NextRun = now.Add(2 * time.Hour) },
		func() { sp.st.Timers[0].Runs = []TimerRun{{FiredAt: now, Status: timerRunStatusSilent}} },
		func() { sp.st.TopicMeta = map[string]TopicMeta{"a": {Summary: "s"}} },
		func() { sp.st.TopicMeta = map[string]TopicMeta{"a": {Summary: "s", ClosedAt: now}} },
	} {
		sp.mu.Lock()
		change()
		sp.changedLocked()
		sp.mu.Unlock()
		if s := sig(); s == "" || slices.Contains(seen, s) {
			t.Errorf("change %d left the signature at %q", len(seen), s)
		} else {
			seen = append(seen, s)
		}
	}
	if sig() != seen[len(seen)-1] {
		t.Error("the signature moves on its own")
	}
}

func TestTodayGist(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"好的，缓存命中率已提升到 94%。":                          "缓存命中率已提升到 94%。",
		"有条新的：PR #42 已通过全部 CI 检查。":                   "PR #42 已通过全部 CI 检查。",
		"好的，刚查了一下，延迟已回落到 24ms。":                      "延迟已回落到 24ms。",
		"我来帮你把连接池泄漏修好了。":                             "把连接池泄漏修好了。",
		"收到！\n\n已补齐单测并提交。":                           "已补齐单测并提交。",
		"有条新的：\n发布检查单已更新。":                           "发布检查单已更新。",
		"结论：\n- 不用扩容":                                "结论： 不用扩容",
		"Heads up! API latency spiked. Looking now.": "API latency spiked.",
		"Got it, composite index cut p99 to 24ms.":   "composite index cut p99 to 24ms.",
		"OK, v0.5.1 tagged":                          "v0.5.1 tagged",
		"Right-click the tab to pin it.":             "Right-click the tab to pin it.",
		"Update.sh completed with zero errors.":      "Update.sh completed with zero errors.",
		"实测 p99 < 20ms，吞吐 > 1000 QPS。":               "实测 p99 < 20ms，吞吐 > 1000 QPS。",
		"见 [规格](docs/guide_(v2).md) 与 ==重点==":        "见 规格 与 重点",
		"| 指标 | 值 |\n|---|---|\n| p99 | 24ms |":      "指标 · 值",
		"```go\nfunc main() {}\n```\n编译通过。":          "编译通过。",
		"好的，马上看。":                                    "",
		"收到，我来看看":                                    "",
		"Got it, checking":                           "",
		"":                                           "",
	} {
		if got := todayGist(in, todaySummaryRunes); got != want {
			t.Errorf("todayGist(%q) = %q, want %q", in, got, want)
		}
	}
	if got := todayGist(strings.Repeat("长", 300), todaySummaryRunes); len([]rune(got)) != todaySummaryRunes {
		t.Errorf("a long line is cut to %d runes", len([]rune(got)))
	}
}

func TestTodayErrorKind(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		`API Error: 429 {"error":{"type":"rate_limit_error","message":"Rate limit reached"}}`:        "rate_limit",
		`API Error: 429 {"error":{"type":"insufficient_quota","message":"You exceeded your quota"}}`: "quota",
		`API Error: 429 {"error":{"code":"quota_exceeded","message":"Monthly plan cap hit"}}`:        "quota",
		"Error: workspace budget exhausted for this billing cycle":                                   "quota",
		"HTTP 401 Unauthorized: invalid_api_key provided":                                            "auth",
		"rpc error: code = DeadlineExceeded desc = context deadline exceeded":                        "timeout",
		"upstream 504 Gateway Timeout after 30s":                                                     "timeout",
		`Post "https://api.example.com/v1": dial tcp 10.0.0.1:443: connect: connection refused`:      "network",
		`{"error":{"code":"context_length_exceeded","message":"maximum context length exceeded"}}`:   "context_length",
		`API Error: 529 {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`: "overloaded",
		"HTTP error 502 Bad Gateway from upstream proxy":                                             "server_error",
		"FAILED_PRECONDITION: User location is not supported for the API use.":                       "region",
		"API Error: 404 model not found":                                                             "model_invalid",
		"panic: runtime error: invalid memory address":                                               "unknown",
	} {
		if got := todayErrorKind(raw); got != want {
			t.Errorf("todayErrorKind(%q) = %q, want %q", raw, got, want)
		}
	}
}
