package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestSuperWindow60Unread180Earlier80AndTopicsCompat(t *testing.T) {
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
	now := time.Now()
	base := now.Add(-3 * time.Hour)
	addEntry := func(e *Entry) *Entry {
		e.ID = st.nextID("e")
		if e.Thread == "" {
			e.Thread = mainThread
		}
		if e.At.IsZero() {
			e.At = base.Add(time.Duration(len(st.Entries)) * 10 * time.Second)
		}
		st.Entries = append(st.Entries, e)
		return e
	}

	// Historical topics older than the 60-entry tail window:
	// 1) Open pending (--opt) topic
	pendRoot := addEntry(&Entry{Role: "user", Text: "灰度开关方案请评估", Topic: "灰度开关拍板"})
	pendCard := addEntry(&Entry{
		Role:    "calico",
		Text:    "两个灰度方案已就绪，选哪一个？",
		Topic:   "灰度开关拍板",
		Re:      &Quote{Entry: pendRoot.ID, Who: "你", Text: pendRoot.Text},
		Options: []string{"方案 A", "方案 B"},
	})

	// 2) Active worker topic whose origin entry is outside the 60-entry window
	wkRoot := addEntry(&Entry{Role: "user", Text: "帮我跑回归测试", Topic: "夜间回归测试"})
	addEntry(&Entry{Role: "calico", Text: "已派 worker 跑回归。", Topic: "夜间回归测试", Re: &Quote{Entry: wkRoot.ID, Who: "你", Text: wkRoot.Text}})
	st.Workers["wk-regress"] = &Worker{
		Name:        "wk-regress",
		Kind:        "codex",
		Thread:      mainThread,
		Status:      "working",
		Topic:       "夜间回归测试",
		OriginEntry: wkRoot.ID,
		CreatedAt:   now.Add(-2 * time.Hour),
	}

	// 3) Pinned Calico message + today's notebook artifact older than 60 entries
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 1, 0, now.Location())
	artAt := now.Add(-2 * time.Hour)
	if artAt.Before(todayStart) {
		artAt = todayStart
	}
	pinnedEnt := addEntry(&Entry{
		Role:  "calico",
		Text:  "已产出性能报告 ~/demo/perf-report.md",
		Files: []string{"~/demo/perf-report.md"},
		At:    artAt,
	})
	st.Pinned = []string{pinnedEnt.ID}

	// 4) Unread 3-msg topic wholly before the 60-entry tail
	unreadRoot := addEntry(&Entry{Role: "user", Text: "检查缓存命中率", Topic: "缓存命中率巡检"})
	unreadMid := addEntry(&Entry{Role: "calico", Text: "开始排查缓存统计。", Topic: "缓存命中率巡检", Re: &Quote{Entry: unreadRoot.ID, Who: "你", Text: unreadRoot.Text}})
	unreadLast := addEntry(&Entry{Role: "calico", Text: "命中率已恢复到 96.4%。", Topic: "缓存命中率巡检", Re: &Quote{Entry: unreadMid.ID, Who: "Calico", Text: unreadMid.Text}, At: now.Add(-45 * time.Minute)})

	// 5) Split-across-boundary topic: 3 messages before window + 1 reply inside tail 60
	splitRoot := addEntry(&Entry{Role: "user", Text: "重构分页协议", Topic: "分页协议重构"})
	splitMid1 := addEntry(&Entry{Role: "calico", Text: "方案已拆分三步。", Topic: "分页协议重构", Re: &Quote{Entry: splitRoot.ID, Who: "你", Text: splitRoot.Text}})
	splitMid2 := addEntry(&Entry{Role: "user", Text: "按第一步推进。", Topic: "分页协议重构", Re: &Quote{Entry: splitMid1.ID, Who: "Calico", Text: splitMid1.Text}})

	// Push 220 filler entries so total > 230 and all historical topics above are well before tail 60.
	for i := 0; i < 220; i++ {
		role := "user"
		if i%2 == 1 {
			role = "calico"
		}
		addEntry(&Entry{
			Role: role,
			Text: fmt.Sprintf("日常对话 #%d", i+1),
			At:   now.Add(-time.Duration(220-i) * 15 * time.Second),
		})
	}
	// Tail reply for split topic + wholly in-window topic inside the tail 60.
	splitTail := addEntry(&Entry{Role: "calico", Text: "分页第一步已合入并验证通过。", Topic: "分页协议重构", Re: &Quote{Entry: splitMid2.ID, Who: "你", Text: splitMid2.Text}, At: now.Add(-2 * time.Minute)})
	inWinRoot := addEntry(&Entry{Role: "user", Text: "今天天气如何", Topic: "纯首屏内话题", At: now.Add(-1 * time.Minute)})
	addEntry(&Entry{Role: "calico", Text: "晴，适合发版。", Topic: "纯首屏内话题", Re: &Quote{Entry: inWinRoot.ID, Who: "你", Text: inWinRoot.Text}, At: now.Add(-30 * time.Second)})

	herdr := newHerdr(filepath.Join(dir, "missing-herdr.sock"), "devbox", dir)
	herdr.local.conn.dial = func(context.Context) (net.Conn, error) { return nil, errors.New("offline") }
	srv := &Server{herdr: herdr, token: "tok", home: dir, web: fstest.MapFS{}, auths: newAuth(db, "tok")}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp
	sp.dirty = true
	sp.flush()

	totalEntries := len(st.Entries)
	lastID := st.Entries[totalEntries-1].ID
	st.LastReadEntryID = lastID

	// 1) Default superState tightens window to 60 entries with Earlier=true.
	v := srv.superState(context.Background())
	if len(v.Entries) != 60 || !v.Earlier {
		t.Fatalf("default superState entries=%d earlier=%v, want 60 / true", len(v.Entries), v.Earlier)
	}
	if v.Entries[0].ID != st.Entries[totalEntries-60].ID || v.Entries[59].ID != lastID {
		t.Fatalf("default window bounds = [%s..%s], want [%s..%s]", v.Entries[0].ID, v.Entries[59].ID, st.Entries[totalEntries-60].ID, lastID)
	}

	// 2) Pending (opt > check) remains intact despite being outside the 60-entry window,
	//    and Pinned stays cleanly separated in v.Pinned (never mixed into v.Pending).
	if len(v.Pending) != 1 || v.Pending[0].ID != pendCard.ID || v.Pending[0].Topic != "灰度开关拍板" || v.Pending[0].Kind != "opt" {
		t.Fatalf("v.Pending = %+v, want [id=%s topic=灰度开关拍板 kind=opt]", v.Pending, pendCard.ID)
	}
	if len(v.Pinned) != 1 || v.Pinned[0].ID != pinnedEnt.ID {
		t.Fatalf("v.Pinned = %+v, want [id=%s]", v.Pinned, pinnedEnt.ID)
	}

	// 3) Topics carries one projection for in-window, split and historical conversations.
	byTopic := map[string]SuperTopicView{}
	members := map[string]string{}
	for _, tp := range slices.Concat(v.Topics, v.Threads) {
		for _, id := range tp.EntryIDs {
			if root, exists := members[id]; exists {
				t.Fatalf("entry %s belongs to both %s and %s", id, root, tp.RootID)
			}
			members[id] = tp.RootID
		}
	}
	for _, tp := range v.Topics {
		byTopic[tp.Topic] = tp
	}
	if tp := byTopic["纯首屏内话题"]; tp.RootID != inWinRoot.ID || len(tp.EntryIDs) != 2 {
		t.Fatalf("missing in-window topic membership: %+v", tp)
	}
	if tp, ok := byTopic["灰度开关拍板"]; !ok || tp.RootID != pendRoot.ID || tp.PendingKind != "opt" || len(tp.PendingIDs) != 1 || tp.PendingIDs[0] != pendCard.ID {
		t.Fatalf("off-window pending topic missing/wrong in v.Topics: %+v", tp)
	}
	if tp, ok := byTopic["夜间回归测试"]; !ok || tp.RootID != wkRoot.ID || len(tp.Workers) != 1 || tp.Workers[0] != "wk-regress" {
		t.Fatalf("off-window active worker topic missing/wrong in v.Topics: %+v", tp)
	}
	if tp, ok := byTopic["缓存命中率巡检"]; !ok || tp.RootID != unreadRoot.ID || tp.LatestID != unreadLast.ID || tp.LatestRole != "calico" || tp.TotalCount != 3 {
		t.Fatalf("off-window unread topic missing/wrong in v.Topics: %+v", tp)
	}
	if tp := byTopic["分页协议重构"]; tp.RootID != splitRoot.ID || tp.LatestID != splitTail.ID || tp.TotalCount != 4 ||
		!slices.Equal(tp.EntryIDs, []string{splitRoot.ID, splitMid1.ID, splitMid2.ID, splitTail.ID}) {
		t.Fatalf("split-boundary topic missing/wrong in v.Topics: %+v", tp)
	}

	// 4) superState JSON output is strictly deterministic across repeated calls (no SSE churn).
	wantJSON, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 15; i++ {
		gotJSON, err := json.Marshal(srv.superState(context.Background()))
		if err != nil {
			t.Fatal(err)
		}
		if string(gotJSON) != string(wantJSON) {
			t.Fatalf("superState JSON non-deterministic on iteration %d", i)
		}
	}

	// 5) /api/super/notebook still surfaces today's artifacts from entries older than 60.
	nbRec := httptest.NewRecorder()
	srv.superNotebook(nbRec, httptest.NewRequest(http.MethodGet, "/api/super/notebook", nil))
	if nbRec.Code != 200 {
		t.Fatalf("superNotebook status = %d: %s", nbRec.Code, nbRec.Body.String())
	}
	var nb notebookView
	if err := json.Unmarshal(nbRec.Body.Bytes(), &nb); err != nil {
		t.Fatal(err)
	}
	foundArt := false
	for _, a := range nb.Artifacts {
		if strings.HasSuffix(a.Path, "perf-report.md") {
			foundArt = true
			break
		}
	}
	if !foundArt {
		t.Fatalf("superNotebook lost today's artifact outside 60-entry window: %+v", nb.Artifacts)
	}

	// 6) /api/super/earlier default page size is 80 (oldest-first) with more=true.
	req1 := httptest.NewRequest(http.MethodGet, "/api/super/earlier?before="+v.Entries[0].ID, nil)
	rec1 := httptest.NewRecorder()
	srv.superEarlier(rec1, req1)
	if rec1.Code != 200 {
		t.Fatalf("superEarlier page 1 status=%d: %s", rec1.Code, rec1.Body.String())
	}
	var p1 struct {
		Entries []*Entry `json:"entries"`
		More    bool     `json:"more"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &p1); err != nil {
		t.Fatal(err)
	}
	if len(p1.Entries) != 80 || !p1.More {
		t.Fatalf("superEarlier page 1 = len:%d more:%v, want 80 / true", len(p1.Entries), p1.More)
	}
	for i := 1; i < len(p1.Entries); i++ {
		if idNum(p1.Entries[i-1].ID) >= idNum(p1.Entries[i].ID) {
			t.Fatalf("superEarlier page 1 not oldest-first at %d: %s >= %s", i, p1.Entries[i-1].ID, p1.Entries[i].ID)
		}
	}

	// 7) /api/super/earlier with until=<id> jumps straight to pendRoot in one hop.
	reqUntil := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/super/earlier?before=%s&until=%s", v.Entries[0].ID, pendRoot.ID), nil)
	recUntil := httptest.NewRecorder()
	srv.superEarlier(recUntil, reqUntil)
	if recUntil.Code != 200 {
		t.Fatalf("superEarlier until status=%d: %s", recUntil.Code, recUntil.Body.String())
	}
	var pUntil struct {
		Entries []*Entry `json:"entries"`
		More    bool     `json:"more"`
	}
	if err := json.Unmarshal(recUntil.Body.Bytes(), &pUntil); err != nil {
		t.Fatal(err)
	}
	if len(pUntil.Entries) == 0 || pUntil.Entries[0].ID != pendRoot.ID || pUntil.More {
		t.Fatalf("superEarlier until = len:%d first:%v more:%v, want first=%s more=false", len(pUntil.Entries), pUntil.Entries[0].ID, pUntil.More, pendRoot.ID)
	}
}

func TestSuperEarlierAnchorWindowAndAfterPagination(t *testing.T) {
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
	herdr := newHerdr(filepath.Join(dir, "missing-herdr.sock"), "devbox", dir)
	herdr.local.conn.dial = func(context.Context) (net.Conn, error) { return nil, errors.New("offline") }
	srv := &Server{herdr: herdr, token: "tok", home: dir, web: fstest.MapFS{}, auths: newAuth(db, "tok")}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp

	type earlierResp struct {
		Entries  []*Entry `json:"entries"`
		More     bool     `json:"more"`
		HasOlder bool     `json:"has_older"`
		HasNewer bool     `json:"has_newer"`
		OldestID string   `json:"oldest_id"`
		NewestID string   `json:"newest_id"`
	}
	call := func(path string) (int, earlierResp) {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.superEarlier(rec, httptest.NewRequest(http.MethodGet, path, nil))
		var resp earlierResp
		if rec.Code == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("GET %s invalid JSON: %v\n%s", path, err, rec.Body.String())
			}
		}
		return rec.Code, resp
	}

	// 1) Empty DB & invalid parameter validation
	if code, _ := call("/api/super/earlier?anchor=bad"); code != 400 {
		t.Fatalf("invalid anchor status=%d, want 400", code)
	}
	if code, _ := call("/api/super/earlier?after=bad"); code != 400 {
		t.Fatalf("invalid after status=%d, want 400", code)
	}
	if code, _ := call("/api/super/earlier?before=bad"); code != 400 {
		t.Fatalf("invalid before status=%d, want 400", code)
	}
	if code, r := call("/api/super/earlier?anchor=e10"); code != 200 || len(r.Entries) != 0 || r.HasOlder || r.HasNewer || r.More || r.OldestID != "" || r.NewestID != "" {
		t.Fatalf("empty DB anchor = code:%d %+v", code, r)
	}
	if code, r := call("/api/super/earlier?after=e10"); code != 200 || len(r.Entries) != 0 || r.HasNewer || r.More {
		t.Fatalf("empty DB after = code:%d %+v", code, r)
	}

	// Seed 500 main entries (skipping e255 to test missing-anchor gap; e250 uses legacy thread=""),
	// plus non-main thread entries that must stay excluded.
	now := time.Now()
	base := now.Add(-6 * time.Hour)
	for i := 1; i <= 500; i++ {
		if i == 255 {
			// Insert an entry in another thread at n=255 so chat:main has a true gap at e255.
			e := &Entry{ID: fmt.Sprintf("e%d", i), Thread: "chat:other", Role: "calico", Text: "other thread", At: base.Add(time.Duration(i) * time.Second)}
			if err := upsertEntryData(db, e); err != nil {
				t.Fatal(err)
			}
			continue
		}
		th := mainThread
		if i == 250 {
			th = "" // legacy main-thread row
		}
		role := "user"
		if i%2 == 0 {
			role = "calico"
		}
		e := &Entry{ID: fmt.Sprintf("e%d", i), Thread: th, Role: role, Text: fmt.Sprintf("msg #%d", i), At: base.Add(time.Duration(i) * time.Second)}
		if err := upsertEntryData(db, e); err != nil {
			t.Fatal(err)
		}
	}
	// Add unflushed in-memory entry e501 to ensure anchor/after flush memory to SQLite.
	st.Entries = append(st.Entries, &Entry{ID: "e501", Thread: mainThread, Role: "calico", Text: "unflushed tail", At: now})
	sp.dirty = true

	// 2) Middle anchor with default win=120: 120 before + e250 + 120 after = 241 entries (skipping non-main e255)
	code, mid := call("/api/super/earlier?anchor=e250")
	if code != 200 || len(mid.Entries) != 241 || !mid.HasOlder || !mid.More || !mid.HasNewer {
		t.Fatalf("middle anchor = code:%d len:%d hasOlder:%v more:%v hasNewer:%v", code, len(mid.Entries), mid.HasOlder, mid.More, mid.HasNewer)
	}
	if mid.OldestID != "e130" || mid.NewestID != "e371" || mid.Entries[0].ID != "e130" || mid.Entries[len(mid.Entries)-1].ID != "e371" {
		t.Fatalf("middle anchor bounds = [%s..%s], want [e130..e371]", mid.OldestID, mid.NewestID)
	}
	found250 := false
	for i, e := range mid.Entries {
		if e.ID == "e255" {
			t.Fatalf("non-main entry e255 leaked into chat:main anchor window")
		}
		if e.ID == "e250" {
			found250 = true
		}
		if i > 0 && idNum(mid.Entries[i-1].ID) >= idNum(e.ID) {
			t.Fatalf("middle anchor not oldest-first at %d: %s >= %s", i, mid.Entries[i-1].ID, e.ID)
		}
	}
	if !found250 {
		t.Fatalf("legacy empty-thread anchor e250 missing from window")
	}

	// 3) Clamping excessive win=9999 -> maxWin=200 (200 before + anchor + 200 after = 401 max)
	code, clamped := call("/api/super/earlier?anchor=e250&win=9999")
	if code != 200 || len(clamped.Entries) != 401 || !clamped.HasOlder || !clamped.HasNewer {
		t.Fatalf("clamped anchor = code:%d len:%d hasOlder:%v hasNewer:%v, want 401/true/true", code, len(clamped.Entries), clamped.HasOlder, clamped.HasNewer)
	}

	// 4) Near-start boundary: anchor=e5&win=20 -> e1..e25 (25 entries), has_older=false, has_newer=true
	code, nearStart := call("/api/super/earlier?anchor=e5&win=20")
	if code != 200 || len(nearStart.Entries) != 25 || nearStart.HasOlder || nearStart.More || !nearStart.HasNewer || nearStart.OldestID != "e1" || nearStart.NewestID != "e25" {
		t.Fatalf("near-start anchor = code:%d len:%d old:%v new:%v [%s..%s]", code, len(nearStart.Entries), nearStart.HasOlder, nearStart.HasNewer, nearStart.OldestID, nearStart.NewestID)
	}

	// 5) Near-end boundary (includes unflushed e501): anchor=e495&win=20 -> e475..e501 (27 entries), has_older=true, has_newer=false
	code, nearEnd := call("/api/super/earlier?anchor=e495&win=20")
	if code != 200 || len(nearEnd.Entries) != 27 || !nearEnd.HasOlder || nearEnd.HasNewer || nearEnd.OldestID != "e475" || nearEnd.NewestID != "e501" {
		t.Fatalf("near-end anchor = code:%d len:%d old:%v new:%v [%s..%s]", code, len(nearEnd.Entries), nearEnd.HasOlder, nearEnd.HasNewer, nearEnd.OldestID, nearEnd.NewestID)
	}

	// 6) Missing-anchor gap (e255 not in chat:main): win=10 returns 10 older (e245..e254) + 10 newer (e256..e265) = 20 entries
	code, gap := call("/api/super/earlier?anchor=e255&win=10")
	if code != 200 || len(gap.Entries) != 20 || !gap.HasOlder || !gap.HasNewer || gap.OldestID != "e245" || gap.NewestID != "e265" {
		t.Fatalf("gap anchor = code:%d len:%d old:%v new:%v [%s..%s]", code, len(gap.Entries), gap.HasOlder, gap.HasNewer, gap.OldestID, gap.NewestID)
	}

	// 7) Anchor past max (e9999&win=10): returns last 10 entries (e492..e501), has_older=true, has_newer=false
	code, pastMax := call("/api/super/earlier?anchor=e9999&win=10")
	if code != 200 || len(pastMax.Entries) != 10 || !pastMax.HasOlder || pastMax.HasNewer || pastMax.OldestID != "e492" || pastMax.NewestID != "e501" {
		t.Fatalf("past-max anchor = code:%d len:%d old:%v new:%v [%s..%s]", code, len(pastMax.Entries), pastMax.HasOlder, pastMax.HasNewer, pastMax.OldestID, pastMax.NewestID)
	}

	// 8) Forward pagination: after=e371&limit=80 -> e372..e451 (80, has_newer=true), then e452..e501 (50, has_newer=false), then empty
	code, a1 := call("/api/super/earlier?after=e371&limit=80")
	if code != 200 || len(a1.Entries) != 80 || !a1.More || !a1.HasNewer || a1.OldestID != "e372" || a1.NewestID != "e451" {
		t.Fatalf("after page 1 = code:%d len:%d more:%v new:%v [%s..%s]", code, len(a1.Entries), a1.More, a1.HasNewer, a1.OldestID, a1.NewestID)
	}
	code, a2 := call("/api/super/earlier?after=e451&limit=80")
	if code != 200 || len(a2.Entries) != 50 || a2.More || a2.HasNewer || a2.OldestID != "e452" || a2.NewestID != "e501" {
		t.Fatalf("after page 2 = code:%d len:%d more:%v new:%v [%s..%s]", code, len(a2.Entries), a2.More, a2.HasNewer, a2.OldestID, a2.NewestID)
	}
	code, a3 := call("/api/super/earlier?after=e501&limit=80")
	if code != 200 || len(a3.Entries) != 0 || a3.More || a3.HasNewer || a3.OldestID != "" || a3.NewestID != "" {
		t.Fatalf("after past end = code:%d %+v", code, a3)
	}
	code, aClamp := call("/api/super/earlier?after=e1&limit=9999")
	if code != 200 || len(aClamp.Entries) != 200 || !aClamp.HasNewer || aClamp.OldestID != "e2" || aClamp.NewestID != "e201" {
		t.Fatalf("after clamped = code:%d len:%d new:%v [%s..%s]", code, len(aClamp.Entries), aClamp.HasNewer, aClamp.OldestID, aClamp.NewestID)
	}

	// 9) Backward-compatible before + custom limit & until
	code, bLim := call("/api/super/earlier?before=e300&limit=50")
	if code != 200 || len(bLim.Entries) != 50 || !bLim.More || !bLim.HasOlder || bLim.NewestID != "e299" {
		t.Fatalf("before limit=50 = code:%d len:%d more:%v old:%v [%s..%s]", code, len(bLim.Entries), bLim.More, bLim.HasOlder, bLim.OldestID, bLim.NewestID)
	}
	code, bUntil := call("/api/super/earlier?before=e100&until=e40")
	if code != 200 || bUntil.OldestID != "e4" || bUntil.NewestID != "e99" || !bUntil.More {
		t.Fatalf("before+until = code:%d len:%d more:%v [%s..%s]", code, len(bUntil.Entries), bUntil.More, bUntil.OldestID, bUntil.NewestID)
	}
}

func TestChatWindowBottomAutoTrimAndTopicsCompatJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	rootDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	script := `
const assert = require("node:assert/strict");
const path = require("node:path");
const vm = require("node:vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);
const bundle = require(path.resolve(process.argv[1], "scripts/web-bundle.cjs"));

const rootDir = process.argv[1];
const i18nSrc = require("node:fs").readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");
const webThreadSrc = bundle.readWebAppThreadJS(rootDir);

function createHarness(label, appSrc, opts = {}) {
  const withScrollend = opts.withScrollend !== false;
  let nowMs = 50000;
  let timerSeq = 1;
  const timers = new Map();
  let rafSeq = 1;
  const rafs = [];
  const earlierCalls = [];
  const dbEntries = opts.dbEntries || [];
  const rowHeight = 100;

  function makeClassList() {
    const set = new Set();
    return {
      add: (...cs) => cs.forEach((c) => c && set.add(c)),
      remove: (...cs) => cs.forEach((c) => set.delete(c)),
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }

  class MiniNode {
    constructor(tag = "DIV", id = "") {
      this.nodeType = 1;
      this.tagName = String(tag).toUpperCase();
      this.id = id;
      this.className = "";
      this.classList = makeClassList();
      this.dataset = {};
      this.attrs = new Map();
      this.listeners = new Map();
      this.children = [];
      Object.defineProperties(this, {
        parentNode: { value: null, writable: true, enumerable: false, configurable: true },
        parentElement: { value: null, writable: true, enumerable: false, configurable: true },
        [Symbol.for("nodejs.util.inspect.custom")]: { value: () => "<MiniNode " + (this.tagName || "") + (this.id ? "#" + this.id : "") + ">", enumerable: false, configurable: true },
      });
      this.hidden = false;
      this.disabled = false;
      this.open = false;
      this.value = "";
      this.title = "";
      this._text = "";
      this._html = "";
      this.style = { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" };
      this.clientHeight = 700;
      this.clientWidth = 900;
      this.offsetWidth = 900;
      this.offsetHeight = rowHeight;
      this.offsetParent = {};
      this.isConnected = true;
      this._scrollTop = 0;
      this._scrollHeight = 700;
      this._qs = {};
      if (id) this.attrs.set("id", id);
    }
    get firstChild() { return this.children[0] || null; }
    get firstElementChild() { return this.children[0] || null; }
    get childElementCount() { return this.children.length; }
    get textContent() { return this._text; }
    set textContent(v) { this._text = String(v ?? ""); }
    get innerHTML() { return this._html; }
    set innerHTML(v) {
      this._html = String(v ?? "");
      if (this._onHtml) this._onHtml(this._html);
    }
    get scrollHeight() { return this._scrollHeight; }
    set scrollHeight(v) { this._scrollHeight = v; }
    get scrollTop() { return this._scrollTop; }
    set scrollTop(v) {
      const maxTop = Math.max(0, this.scrollHeight - this.clientHeight);
      this._scrollTop = Math.max(0, Math.min(maxTop, Number(v) || 0));
    }
    setAttribute(k, v) { this.attrs.set(k, String(v)); if (k === "id") this.id = String(v); }
    getAttribute(k) { return this.attrs.has(k) ? this.attrs.get(k) : null; }
    removeAttribute(k) { this.attrs.delete(k); }
    hasAttribute(k) { return this.attrs.has(k); }
    addEventListener(t, fn) { if (!this.listeners.has(t)) this.listeners.set(t, []); this.listeners.get(t).push(fn); }
    removeEventListener(t, fn) { const l = this.listeners.get(t); if (l) { const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); } }
    dispatch(t, ev = {}) {
      const e = { type: t, target: this, currentTarget: this, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
      for (const fn of [...(this.listeners.get(t) || [])]) fn(e);
      return e;
    }
    appendChild(c) {
      if (!c) return c;
      if (c.nodeType === 11) {
        const items = c.children.splice(0, c.children.length);
        for (const it of items) this.appendChild(it);
        return c;
      }
      if (c.parentNode) c.parentNode.removeChild(c);
      c.parentNode = this; c.parentElement = this;
      this.children.push(c);
      if (this._onChildrenChange) this._onChildrenChange();
      return c;
    }
    append(...cs) { for (const c of cs) this.appendChild(c); }
    insertBefore(c, ref) {
      if (!c) return c;
      if (c.nodeType === 11) {
        const items = c.children.splice(0, c.children.length);
        for (const it of items) this.insertBefore(it, ref);
        return c;
      }
      if (c.parentNode) c.parentNode.removeChild(c);
      c.parentNode = this; c.parentElement = this;
      const idx = ref ? this.children.indexOf(ref) : -1;
      if (idx >= 0) this.children.splice(idx, 0, c); else this.children.push(c);
      if (this._onChildrenChange) this._onChildrenChange();
      return c;
    }
    removeChild(c) {
      const idx = this.children.indexOf(c);
      if (idx >= 0) { this.children.splice(idx, 1); c.parentNode = null; c.parentElement = null; }
      if (this._onChildrenChange) this._onChildrenChange();
      return c;
    }
    replaceChild(n, o) {
      const idx = this.children.indexOf(o);
      if (idx >= 0) {
        o.parentNode = null; o.parentElement = null;
        n.parentNode = this; n.parentElement = this;
        this.children[idx] = n;
        if (this._onChildrenChange) this._onChildrenChange();
      }
      return o;
    }
    replaceChildren(...cs) {
      for (const c of this.children) { c.parentNode = null; c.parentElement = null; }
      this.children = [];
      for (const c of cs) this.appendChild(c);
    }
    remove() { if (this.parentNode) this.parentNode.removeChild(this); }
    focus() {}
    blur() {}
    closest() { return null; }
    contains(n) { return n === this || this.children.some((c) => c === n || c.contains?.(n)); }
    scrollTo(o) { if (o && typeof o.top === "number") this.scrollTop = o.top; return Promise.resolve(); }
    getBoundingClientRect() {
      const h = this.id.endsWith(":parent") ? this.clientHeight : this.offsetHeight;
      let top = 0;
      if (this.parentNode && this.parentNode.id === "super-thread") {
        const idx = this.parentNode.children.indexOf(this);
        const sc = this.parentNode.parentElement;
        if (idx >= 0 && sc) top = idx * rowHeight - sc.scrollTop;
      }
      return { top, left: 0, right: this.clientWidth, bottom: top + h, width: this.clientWidth, height: h };
    }
    querySelector(sel) {
      if (sel === "dialog[open]" || sel === "#unread-sep" || sel.includes(".is-pending")) return null;
      const idM = /data-id="([^"]+)"/.exec(sel);
      if (idM) {
        const want = idM[1].replace(/\\/g, "");
        return this.children.find((c) => c.dataset?.id === want) || null;
      }
      if (!this._qs[sel]) this._qs[sel] = new MiniNode("DIV");
      return this._qs[sel];
    }
    querySelectorAll(sel) {
      if (sel.includes(".msg[data-id]")) return this.children.filter((c) => c.dataset?.id);
      return [];
    }
  }

  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : "";
      const el = new MiniNode(sel.includes("input") ? "TEXTAREA" : "DIV", id);
      el.parentElement = new MiniNode("DIV", sel + ":parent");
      el.parentNode = el.parentElement;
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
  for (const [fSel, iSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(fSel);
    f._qs["textarea"] = getEl(iSel);
    f._qs[".send"] = new MiniNode("BUTTON");
    f._qs[".files"] = new MiniNode("DIV");
    f._qs[".attach"] = new MiniNode("BUTTON");
    f._qs['input[type="file"]'] = new MiniNode("INPUT");
  }
  getEl("#thread-drawer").hidden = true;
  getEl("#thread-scrim").hidden = true;
  getEl("#file-view").hidden = true;
  getEl("#worker-drawer").hidden = true;
  getEl("#notes-pane").classList.add("is-hidden");

  const threadBox = getEl("#super-thread");
  const scroller = threadBox.parentElement;
  scroller.clientHeight = 700;
  scroller.clientWidth = 900;
  // Recompute scroller.scrollHeight dynamically from rendered DOM rows (each 100px) so
  // trimming top DOM nodes shrinks scrollHeight accurately just like a real browser!
  threadBox._onChildrenChange = () => {
    const prevSH = scroller._scrollHeight;
    const nextSH = Math.max(scroller.clientHeight, threadBox.children.length * rowHeight);
    scroller._scrollHeight = nextSH;
    if (scroller._scrollTop > Math.max(0, nextSH - scroller.clientHeight)) {
      scroller._scrollTop = Math.max(0, nextSH - scroller.clientHeight);
    }
    void prevSH;
  };
  threadBox._onHtml = (html) => {
    const matches = [...String(html).matchAll(/data-id="([^"]+)"/g)];
    threadBox.children = matches.map((m) => {
      const n = new MiniNode("DIV");
      n.dataset.id = m[1];
      n.parentNode = threadBox; n.parentElement = threadBox;
      return n;
    });
    threadBox._onChildrenChange();
  };

  const storage = opts.storage || new Map();
  const doc = {
    hidden: false,
    activeElement: null,
    documentElement: new MiniNode("HTML"),
    body: new MiniNode("BODY"),
    head: new MiniNode("HEAD"),
    querySelector: (s) => {
      if (s === "dialog[open]") return null;
      if (String(s).includes('data-id="')) return threadBox.querySelector(s);
      return getEl(s);
    },
    querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement(tag) {
      if (String(tag).toLowerCase() === "template") {
        const frag = new MiniNode("#fragment");
        frag.nodeType = 11;
        let html = "";
        return {
          get innerHTML() { return html; },
          set innerHTML(v) {
            html = String(v ?? "");
            frag.children = [];
            const re = /<\/?([a-zA-Z][a-zA-Z0-9-]*)(\s[^>]*)?>/g;
            const voidTags = new Set(["IMG", "BR", "HR", "INPUT", "META", "LINK", "PATH", "CIRCLE", "RECT", "LINE"]);
            let depth = 0, start = -1, m;
            while ((m = re.exec(html))) {
              const full = m[0], tname = m[1].toUpperCase(), closing = full.startsWith("</"), selfClose = full.endsWith("/>") || voidTags.has(tname);
              if (!closing) {
                if (depth === 0) start = m.index;
                if (!selfClose) depth++;
                else if (depth === 0) {
                  const chunk = html.slice(start, re.lastIndex);
                  const node = new MiniNode(tname);
                  node._html = chunk;
                  const idM = /data-id="([^"]+)"/.exec(chunk);
                  if (idM) node.dataset.id = idM[1];
                  frag.children.push(node);
                  start = -1;
                }
              } else {
                depth = Math.max(0, depth - 1);
                if (depth === 0 && start >= 0) {
                  const chunk = html.slice(start, re.lastIndex);
                  const node = new MiniNode(tname);
                  node._html = chunk;
                  const idM = /data-id="([^"]+)"/.exec(chunk);
                  if (idM) node.dataset.id = idM[1];
                  frag.children.push(node);
                  start = -1;
                }
              }
            }
          },
          get content() { return frag; },
        };
      }
      return new MiniNode(tag);
    },
    createTextNode: (t) => ({ nodeType: 3, textContent: String(t ?? "") }),
    createDocumentFragment: () => { const f = new MiniNode("#fragment"); f.nodeType = 11; return f; },
    addEventListener() {},
    removeEventListener() {},
  };

  const sandbox = {
    console, Math, Number, String, Boolean, Array, Object, Map, Set, WeakMap, WeakSet, RegExp, Error, Promise, JSON, URLSearchParams,
    Date: class FakeDate extends Date {
      constructor(...args) { super(...(args.length ? args : [nowMs])); }
      static now() { return nowMs; }
    },
    performance: { now: () => nowMs },
    setTimeout(fn, ms = 0) { const id = timerSeq++; timers.set(id, { fn, at: nowMs + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout(id) { timers.delete(id); },
    setInterval() { return 0; },
    clearInterval() {},
    requestAnimationFrame(fn) { const id = rafSeq++; rafs.push({ id, fn, canceled: false }); return id; },
    cancelAnimationFrame(id) { for (const r of rafs) if (r.id === id) r.canceled = true; },
    encodeURIComponent, decodeURIComponent, btoa, atob, AbortController, Event,
    CSS: { escape: (s) => String(s).replace(/([^a-zA-Z0-9_-])/g, "\\$1"), supports: () => false },
    Element: MiniNode,
    HTMLDialogElement: { prototype: {} },
    EventSource: class { constructor() {} addEventListener() {} close() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    ResizeObserver: class { observe() {} disconnect() {} },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    crypto: { randomUUID: () => "uuid-trim-test" },
    navigator: { platform: "MacIntel", userAgent: "Chrome", clipboard: null },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    location: { href: "http://127.0.0.1:7788/#/calico", origin: "http://127.0.0.1:7788", hash: "#/calico", search: "", pathname: "/", hostname: "127.0.0.1" },
    history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {}, back() {} },
    innerWidth: 1440,
    innerHeight: 900,
    visualViewport: { height: 900, width: 1440, offsetTop: 0, addEventListener() {}, removeEventListener() {} },
    document: doc,
    matchMedia: (q) => ({ matches: /prefers-reduced-motion:\s*reduce/.test(q), addEventListener() {} }),
    addEventListener() {},
    removeEventListener() {},
    dispatchEvent() {},
    fetch: async (url) => {
      const u = String(url);
      if (u === "/api/super/topics/view?entry=e52") {
        earlierCalls.push(u);
        const payload = { topic: { root_id: "e50", latest_id: "e52", topic: "拍板老话题", total_count: 2,
          entry_ids: ["e50", "e52"], parent_ids: { e52: "e50" } }, entries: [dbEntries[49], dbEntries[51]] };
        return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => JSON.stringify(payload), json: async () => payload };
      }
      if (u.startsWith("/api/super/earlier")) {
        earlierCalls.push(u);
        const sp = new URLSearchParams(u.split("?")[1] || "");
        const anchor = Number((sp.get("anchor") || "").replace(/^e/, "")) || 0;
        const after = Number((sp.get("after") || "").replace(/^e/, "")) || 0;
        const before = Number((sp.get("before") || "").replace(/^e/, "")) || 0;
        const until = Number((sp.get("until") || "").replace(/^e/, "")) || 0;
        let payload;
        if (anchor > 0) {
          const win = Math.min(200, Math.max(1, Number(sp.get("win")) || 120));
          const olderAll = dbEntries.filter((e) => Number(e.id.slice(1)) < anchor);
          const newerAll = dbEntries.filter((e) => Number(e.id.slice(1)) >= anchor);
          const hasOlder = olderAll.length > win;
          const oSlice = hasOlder ? olderAll.slice(olderAll.length - win) : olderAll;
          const hasAnchor = newerAll.length > 0 && Number(newerAll[0].id.slice(1)) === anchor;
          const wantNewer = hasAnchor ? win + 1 : win;
          const hasNewer = newerAll.length > wantNewer;
          const nSlice = hasNewer ? newerAll.slice(0, wantNewer) : newerAll;
          const slice = [...oSlice, ...nSlice];
          payload = { entries: slice, more: hasOlder, has_older: hasOlder, has_newer: hasNewer, oldest_id: slice[0]?.id || "", newest_id: slice[slice.length - 1]?.id || "" };
        } else if (after > 0) {
          const lim = Math.min(200, Math.max(1, Number(sp.get("limit")) || 80));
          const pool = dbEntries.filter((e) => Number(e.id.slice(1)) > after);
          const hasNewer = pool.length > lim;
          const slice = hasNewer ? pool.slice(0, lim) : pool;
          payload = { entries: slice, more: hasNewer, has_newer: hasNewer, oldest_id: slice[0]?.id || "", newest_id: slice[slice.length - 1]?.id || "" };
        } else {
          let slice;
          let more = false;
          if (until > 0 && until < before) {
            const start = Math.max(1, until - 36);
            slice = dbEntries.filter((e) => { const n = Number(e.id.slice(1)); return n >= start && n < before; });
            more = start > 1;
          } else {
            const lim = Math.min(200, Math.max(1, Number(sp.get("limit")) || 80));
            const pool = dbEntries.filter((e) => Number(e.id.slice(1)) < before);
            more = pool.length > lim;
            slice = more ? pool.slice(pool.length - lim) : pool;
          }
          payload = { entries: slice, more, has_older: more, oldest_id: slice[0]?.id || "", newest_id: slice[slice.length - 1]?.id || "" };
        }
        return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => JSON.stringify(payload), json: async () => payload };
      }
      if (u.startsWith("/api/chat/read") || u.startsWith("/api/super/dismiss")) {
        return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => '{"ok":true}', json: async () => ({ ok: true }) };
      }
      if (u.startsWith("/api/session")) {
        return { ok: false, status: 401, headers: { get: () => "application/json" }, text: async () => '{"ok":false}', json: async () => ({ ok: false }) };
      }
      const empty = { ok: true, router: { status: "idle" }, entries: [], workers: [], pending: [], pinned: [], agents: [], shells: [], machines: [], hubs: [] };
      return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => JSON.stringify(empty), json: async () => empty };
    },
  };
  if (withScrollend) sandbox.onscrollend = null;
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;

  const ctx = vm.createContext(sandbox);
  vm.runInContext(i18nSrc, ctx);
  const hook = [
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    setSup: (s, o) => { sup = normSup(s, o); },",
    "    setState: (s) => { state = { ok: true, agents: [], shells: [], ...s }; },",
    "    renderSuper: (o) => renderSuper(o),",
    "    loadOlder: (...a) => loadOlder(...a),",
    "    loadNewer: (...a) => loadNewer(...a),",
    "    jumpToEntry: (...a) => jumpToEntry(...a),",
    "    maybeTrimOlderAtBottom: (s) => maybeTrimOlderAtBottom(s),",
    "    openThreadDrawer: (...a) => openThreadDrawer(...a),",
    "    closeThreadDrawer: (...a) => closeThreadDrawer(...a),",
    "    dismissPending: (id) => dismissPending(id),",
    "    setActiveJump: (v) => { activeJump = v; },",
    "    setOlder: (arr, more) => { anchorWin = null; older = arr; olderMore = more; invalidateEntryCaches(); },",
    "    getOlderLen: () => older.length,",
    "    getOlderMore: () => olderMore,",
    "    isAnchorWin: () => !!anchorWin,",
    "    getAnchorWinRange: () => anchorWin ? [anchorWin.entries[0]?.id || '', anchorWin.entries[anchorWin.entries.length - 1]?.id || ''] : null,",
    "    canLoadOlder: () => canLoadOlder(),",
    "    canLoadNewer: () => canLoadNewer(),",
    "    getChatLen: () => chatEntries().length,",
    "    getChatIds: () => chatEntries().map((e) => e.id),",
    "    getLatestPersistedId: () => latestPersistedEntryId(),",
    "    getTdCacheLen: () => tdEntries.length, mergeTdEntries,",
    "    getActiveThreadRoot: () => activeThreadRoot,",
    "    getTdRootFetchTriedSize: () => tdRootFetchTried.size,",
    "    addTdRootFetchTried: (id) => tdRootFetchTried.add(id),",
    "    syncNotebookVisibility: (o) => syncNotebookVisibility(o),",
    "    renderCalicoThreadsMenu: () => renderCalicoThreadsMenu(),",
    "  };",
  ].join("\n");
  const marker = "  boot();\n})();";
  assert.ok(appSrc.includes(marker), label + ": boot marker present");
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(appSrc.replace(marker, hook + "\n" + marker)), ctx);
  vm.runInContext(webThreadSrc, ctx, { filename: label + ":thread" });

  const flushRAF = (rounds = 6) => {
    for (let r = 0; r < rounds; r++) {
      const batch = rafs.splice(0, rafs.length);
      if (!batch.length) break;
      for (const item of batch) if (!item.canceled) item.fn(nowMs);
    }
  };
  const advance = async (ms) => {
    const target = nowMs + ms;
    for (let guard = 0; guard < 100; guard++) {
      let nextId = null, nextAt = Infinity;
      for (const [id, t] of timers.entries()) {
        if (t.at <= target && t.at < nextAt) { nextAt = t.at; nextId = id; }
      }
      if (nextId === null) break;
      const t = timers.get(nextId);
      timers.delete(nextId);
      nowMs = Math.max(nowMs, t.at);
      t.fn();
      for (let k = 0; k < 8; k++) await Promise.resolve();
      flushRAF();
    }
    nowMs = target;
    for (let k = 0; k < 8; k++) await Promise.resolve();
    flushRAF();
  };

  return { T: ctx.__T, ctx, doc, getEl, scroller, threadBox, storage, earlierCalls, advance, flushRAF };
}

async function runSuite(label, appSrc) {
  const baseMs = 50000 - 3 * 3600000;
  const atSec = (s) => new Date(baseMs + s * 1000).toISOString();
  const dbEntries = [];
  for (let i = 1; i <= 300; i++) {
    if (i === 50) dbEntries.push({ id: "e50", role: "user", text: "灰度拍板起点", at: atSec(50), topic: "拍板老话题" });
    else if (i === 52) dbEntries.push({ id: "e52", role: "calico", text: "选方案 A 还是 B？", at: atSec(52), re: { entry: "e50" }, topic: "拍板老话题", options: ["方案 A", "方案 B"] });
    else if (i === 80) dbEntries.push({ id: "e80", role: "user", text: "检查缓存", at: atSec(80), topic: "缓存未读话题" });
    else if (i === 81) dbEntries.push({ id: "e81", role: "calico", text: "正在查", at: atSec(81), re: { entry: "e80" }, topic: "缓存未读话题" });
    else if (i === 82) dbEntries.push({ id: "e82", role: "calico", text: "缓存已恢复 96%", at: new Date(50000 - 30 * 60000).toISOString(), re: { entry: "e81" }, topic: "缓存未读话题" });
    else if (i === 90) dbEntries.push({ id: "e90", role: "user", text: "跨窗口起点", at: atSec(90), topic: "跨窗口话题" });
    else if (i === 91) dbEntries.push({ id: "e91", role: "calico", text: "跨窗口进展", at: atSec(91), re: { entry: "e90" }, topic: "跨窗口话题" });
    else if (i === 92) dbEntries.push({ id: "e92", role: "user", text: "继续推进", at: atSec(92), re: { entry: "e91" }, topic: "跨窗口话题" });
    else if (i === 295) dbEntries.push({ id: "e295", role: "calico", text: "跨窗口新结论", at: new Date(50000 - 10 * 60000).toISOString(), re: { entry: "e92", who: "你", text: "继续推进" }, topic: "跨窗口话题" });
    else dbEntries.push({ id: "e" + i, role: i % 2 === 0 ? "calico" : "user", text: "消息 #" + i, at: atSec(i) });
  }
  const tail60 = dbEntries.slice(240); // e241..e300
  const srvTopics = [
    { root_id: "e50", latest_id: "e52", latest_at: dbEntries[51].at, latest_role: "calico", topic: "拍板老话题", title: "拍板老话题", preview: "选方案 A 还是 B？", total_count: 2,
      entry_ids: ["e50", "e52"], parent_ids: { e52: "e50" }, reply_count: 1, focus_id: "e52", pending_ids: ["e52"], pending_kind: "opt" },
    { root_id: "e80", latest_id: "e82", latest_at: dbEntries[81].at, latest_role: "calico", topic: "缓存未读话题", title: "缓存未读话题", preview: "缓存已恢复 96%", total_count: 3,
      entry_ids: ["e80", "e81", "e82"], parent_ids: { e81: "e80", e82: "e81" }, reply_count: 2, unread: true },
    { root_id: "e90", latest_id: "e295", latest_at: dbEntries[294].at, latest_role: "calico", topic: "跨窗口话题", title: "跨窗口话题", preview: "跨窗口新结论", total_count: 4,
      entry_ids: ["e90", "e91", "e92", "e295"], parent_ids: { e91: "e90", e92: "e91", e295: "e92" }, reply_count: 3 },
  ];
  const srvPending = [{ id: "e52", at: dbEntries[51].at, summary: "选方案 A 还是 B？", topic: "拍板老话题", options: ["方案 A", "方案 B"] }];

  // ── 1) Click ↓ (#super-jump Stage 2) trims >250 older DOM, restores olderMore=true, 0px jump, seamless re-load ──
  const H = createHarness(label, appSrc, { dbEntries, withScrollend: true });
  H.doc.hidden = true; // hold passive bottom auto-read while verifying off-window unread projection
  H.T.setView("calico");
  H.ctx.window.CalicoI18n.setLang("zh");
  H.T.setState({ agents: [] });
  H.T.setSup({ router: { status: "idle", alive: true }, entries: tail60, earlier: true, workers: [], pending: srvPending, pinned: [], topics: srvTopics, last_read_entry_id: "e79" }, { skipSpill: true });
  H.T.syncNotebookVisibility({ immediate: true });
  H.T.renderSuper({ force: true });
  H.flushRAF();

  // Verify initial 60-entry window preserves pending bar topic, notebook topics, yellow/gray dots!
  assert.ok(H.getEl("#pending-bar").innerHTML.includes("拍板老话题"), label + ": #pending-bar displays topic from PendingItem.Topic when entry is outside 60-entry window");
  const thHtml = H.getEl("#calico-threads-list").innerHTML;
  assert.ok(thHtml.includes('data-th-pick="e50"') && thHtml.includes('data-th-pending="1"'), label + ": off-window pending topic appears in 小本本 话题");
  assert.ok(thHtml.includes('data-th-pick="e80"') && thHtml.includes('data-th-unread="1"'), label + ": off-window unread topic appears in 小本本 话题 with unread dot");
  const splitRows = (thHtml.match(/<button[^>]*data-th-pick="e90"[^>]*>/g) || []);
  assert.equal(splitRows.length, 1, label + ": split-boundary topic renders once at the server's root");
  assert.ok(!thHtml.includes('data-th-pick="e92"') && !splitRows[0].includes("data-th-stub"), label + ": the loaded fragment does not create a second topic or demote the row to a stub");
  assert.equal(H.getEl("#open-notes-dot").hidden, false, label + ": collapsed notebook dot lit for off-window pending");
  assert.equal(H.getEl("#open-notes-dot").classList.contains("is-unread-only"), false, label + ": pending dot stays yellow (not is-unread-only)");

  // Dismiss off-window pending -> dot switches smoothly to gray is-unread-only (because e80 is still unread)!
  await H.T.dismissPending("e52");
  H.flushRAF();
  assert.equal(H.getEl("#open-notes-dot").hidden, false, label + ": dot remains lit for off-window unread e80");
  assert.equal(H.getEl("#open-notes-dot").classList.contains("is-unread-only"), true, label + ": dot shifts to is-unread-only once pending dismissed");
  H.doc.hidden = false;
  H.T.setSup({ router: { status: "idle", alive: true }, entries: tail60, earlier: true, workers: [], pending: [], pinned: [], topics: srvTopics.map((t) => ({ ...t, unread: false })), last_read_entry_id: "e300" }, { skipSpill: true });
  H.T.renderSuper({ force: true });
  H.flushRAF();

  // Load 3 pages of 80 (total = 300 > 250, reaching e1 so olderMore becomes false!)
  H.scroller.scrollTop = 200;
  await H.T.loadOlder(true); // e161..e240 (80)
  await H.T.loadOlder(true); // e81..e160 (80)
  await H.T.loadOlder(true); // e1..e80 (80, more=false)
  assert.equal(H.T.getOlderLen(), 240, label + ": 3 pages of 80 accumulated 240 older entries");
  assert.equal(H.T.getChatLen(), 300, label + ": total entries = 300");
  assert.equal(H.T.getOlderMore(), false, label + ": reached beginning -> olderMore=false");
  assert.equal(H.T.canLoadOlder(), false, label + ": canLoadOlder=false at very top");
  H.T.addTdRootFetchTried("e80");

  // Guard: while scrolled up (not at bottom), maybeTrimOlderAtBottom MUST NOT trim!
  H.scroller.scrollTop = 500;
  assert.equal(H.T.maybeTrimOlderAtBottom(H.scroller), false, label + ": must NOT trim while scrolled up");
  assert.equal(H.T.getOlderLen(), 240);

  // Guard: while activeJump is set, even at bottom MUST NOT trim!
  H.scroller.scrollTop = H.scroller.scrollHeight - H.scroller.clientHeight;
  H.T.setActiveJump({ seq: 99, phase: "settling" });
  assert.equal(H.T.maybeTrimOlderAtBottom(H.scroller), false, label + ": must NOT trim during activeJump");
  H.T.setActiveJump(null);

  // Guard: while activeThreadRoot is open, even at bottom MUST NOT trim!
  H.T.openThreadDrawer("e80", "e82", "e82", { immediate: true });
  assert.equal(H.T.getActiveThreadRoot(), "e80", label + ": thread drawer opened");
  assert.equal(H.T.maybeTrimOlderAtBottom(H.scroller), false, label + ": must NOT trim while thread drawer open");
  H.T.closeThreadDrawer({ immediate: true });

  // Now scroll up and click ↓ (#super-jump Stage 2) -> lands at bottom & auto-trims >250!
  H.scroller.scrollTop = 500;
  H.getEl("#super-jump").dispatch("click");
  await H.advance(200);
  assert.equal(H.T.getOlderLen(), 0, label + ": clicking ↓ auto-trimmed older entries to 0");
  assert.equal(H.T.getChatLen(), 60, label + ": DOM slimmed back to 60 tail entries");
  assert.equal(H.T.getOlderMore(), true, label + ": olderMore restored to true after trim");
  assert.equal(H.T.canLoadOlder(), true, label + ": canLoadOlder() is true again after trim");
  assert.equal(H.T.getTdRootFetchTriedSize(), 0, label + ": tdRootFetchTried cleared after trim");
  assert.equal(H.scroller.scrollHeight - H.scroller.scrollTop - H.scroller.clientHeight, 0, label + ": stays glued to exact bottom (0px jump)");

  // Scrolling up again seamlessly reloads earlier page of 80!
  H.earlierCalls.length = 0;
  await H.advance(600);
  H.scroller.scrollTop = 200;
  H.scroller.dispatch("scroll");
  H.flushRAF();
  await H.advance(50);
  assert.equal(H.earlierCalls.length, 1, label + ": scrolling up after trim seamlessly prefetches earlier page");
  assert.ok(H.earlierCalls[0].includes("before=e241"), label + ": prefetch requests before=e241, got " + H.earlierCalls[0]);
  assert.equal(H.T.getOlderLen(), 80, label + ": re-fetched 80 older entries seamlessly");

  // Guard: total <= 250 (e.g. 190 older + 60 tail = 250) MUST NOT trim at bottom!
  H.T.setOlder(dbEntries.slice(50, 240), true); // 190 + 60 = 250
  H.T.renderSuper({ force: true, scrollBottom: true });
  H.flushRAF();
  await H.advance(2500);
  assert.equal(H.T.getOlderLen(), 190, label + ": exactly 250 entries (<= 250) must NOT trim");

  // ── 2) Resting at bottom (scrollend) at dist=18px (<= AT_BOTTOM_PX) trims with 0px visual jump! ──
  H.T.setOlder(dbEntries.slice(40, 240), false); // 200 + 60 = 260 > 250
  H.T.renderSuper({ force: true });
  H.flushRAF();
  await H.advance(2500);
  const targetDist = 18;
  H.scroller.scrollTop = H.scroller.scrollHeight - H.scroller.clientHeight - targetDist;
  H.scroller.dispatch("scroll");
  H.flushRAF();
  H.scroller.dispatch("scrollend");
  await H.advance(450);
  assert.equal(H.T.getOlderLen(), 0, label + ": scrollend at bottom trimmed 260 -> 60");
  assert.equal(H.T.getOlderMore(), true, label + ": scrollend trim restored olderMore=true");
  const distAfter = H.scroller.scrollHeight - H.scroller.scrollTop - H.scroller.clientHeight;
  assert.equal(distAfter, targetDist, label + ": dist from bottom preserved at exact 18px (0px visual jump), got " + distAfter);

  // ── 3) Clicking off-window topic in 小本本 after trim loads topic messages into tdEntries (0 pollution in main older[])! ──
  H.earlierCalls.length = 0;
  H.T.openThreadDrawer("e50", "e52", "e52", { immediate: true });
  await H.advance(100);
  assert.ok(H.earlierCalls.some((u) => u === "/api/super/topics/view?entry=e52"), label + ": opening trimmed off-window topic loads by focus entry");
  assert.equal(H.earlierCalls.length, 1, label + ": openThreadDrawer avoids redundant gap fetches for covered targets");
  assert.equal(H.T.getOlderLen(), 0, label + ": openThreadDrawer must NOT pollute global older[]");
  assert.equal(H.T.getChatLen(), 60, label + ": main feed stays at 60 tail entries when opening off-window topic drawer");
  assert.equal(H.T.getActiveThreadRoot(), "e50", label + ": off-window topic drawer opened after bounded fetch");
  H.T.closeThreadDrawer({ immediate: true });

  const longTopic = Array.from({ length: 520 }, (_, i) => ({ id: "e" + (1000 + i) }));
  H.T.mergeTdEntries(longTopic);
  assert.equal(H.T.getTdCacheLen(), 520, label + ": the current conversation fits in the drawer cache");
  H.T.mergeTdEntries(dbEntries.slice(49, 52));
  assert.equal(H.T.getTdCacheLen(), 480, label + ": the drawer trims older batches when opening another conversation");
  assert.equal(H.T.getChatLen(), 60, label + ": the drawer cache is separate from the chat window");

  // ── 4) Upward wheel cancels pending bottom settle trim timer ──
  H.scroller.scrollTop = 400;
  H.T.setOlder(dbEntries.slice(40, 240), false); // 200 + 60 = 260 > 250
  H.T.renderSuper({ force: true });
  H.flushRAF();
  await H.advance(500);
  assert.equal(H.T.getOlderLen(), 200, label + ": scrolled-up state retains all 200 older entries");
  H.scroller.scrollTop = H.scroller.scrollHeight - H.scroller.clientHeight;
  H.scroller.dispatch("scrollend");
  await H.advance(120); // mid-settle (< 320ms)
  H.scroller.dispatch("wheel", { deltaY: -120 });
  H.scroller.scrollTop = H.scroller.scrollHeight - H.scroller.clientHeight - 300;
  await H.advance(500);
  assert.equal(H.T.getOlderLen(), 200, label + ": upward wheel cancels pending bottom trim timer");

  // ── 5) Fallback without onscrollend (older Safari) trims via debounced scroll settle ──
  const HNoSE = createHarness(label + " (no-scrollend)", appSrc, { dbEntries, withScrollend: false });
  HNoSE.T.setView("calico");
  HNoSE.T.setState({ agents: [] });
  HNoSE.T.setSup({ router: { status: "idle", alive: true }, entries: tail60, earlier: true, workers: [], pending: [], pinned: [], last_read_entry_id: "e300" }, { skipSpill: true });
  HNoSE.T.renderSuper({ force: true });
  HNoSE.flushRAF();
  await HNoSE.advance(2500);
  // Scroll up, accumulate 200 older entries (total 260 > 250), then scroll back down to bottom.
  HNoSE.scroller.scrollTop = 400;
  HNoSE.scroller.dispatch("scroll");
  HNoSE.flushRAF();
  HNoSE.T.setOlder(dbEntries.slice(40, 240), false);
  HNoSE.T.renderSuper({ force: true });
  HNoSE.flushRAF();
  await HNoSE.advance(200);
  HNoSE.scroller.scrollTop = HNoSE.scroller.scrollHeight - HNoSE.scroller.clientHeight;
  HNoSE.scroller.dispatch("scroll");
  HNoSE.flushRAF();
  await HNoSE.advance(550);
  assert.equal(HNoSE.T.getOlderLen(), 0, label + ": no-scrollend fallback trimmed 260 -> 60 after settle");
  assert.equal(HNoSE.T.getOlderMore(), true, label + ": no-scrollend fallback restored olderMore=true");

  // ── 6) Long-stay at bottom: SSE sliding window spills into older -> crosses 250 -> auto-trims! ──
  HNoSE.T.setOlder(dbEntries.slice(50, 240), true); // 190 + 60 = 250
  HNoSE.T.renderSuper({ force: true, scrollBottom: true });
  HNoSE.flushRAF();
  await HNoSE.advance(800);
  assert.equal(HNoSE.T.getOlderLen(), 190, label + ": stays at 190 when total is exactly 250");
  // New SSE entry e301 slides e241 off the front of tail 60 -> normSup spills e241 into older (191 + 60 = 251 > 250)!
  const nextTail60 = [...tail60.slice(1), { id: "e301", role: "calico", text: "最新回复 #301", at: new Date(60000).toISOString() }];
  HNoSE.T.setSup({ router: { status: "idle", alive: true }, entries: nextTail60, earlier: true, workers: [], pending: [], pinned: [], last_read_entry_id: "e301" });
  assert.equal(HNoSE.T.getOlderLen(), 191, label + ": normSup spilled e241 into older (191 + 60 = 251)");
  HNoSE.T.renderSuper();
  HNoSE.flushRAF();
  await HNoSE.advance(750);
  assert.equal(HNoSE.T.getOlderLen(), 0, label + ": long-stay SSE crossing 250 auto-trimmed older back to 0");
  assert.equal(HNoSE.T.getChatLen(), 60, label + ": long-stay DOM remains bounded at 60 entries");
  assert.equal(HNoSE.T.getOlderMore(), true, label + ": long-stay trim keeps olderMore=true");

  // ── 7) Large-history (1200 msgs) far jump -> Anchor Window (241 DOM), bidirectional sliding window (<=360 cap), 0px anchor jump, tail re-attach & #super-jump restore ──
  const bigDb = [];
  for (let i = 1; i <= 1200; i++) {
    bigDb.push({ id: "e" + i, role: i % 2 === 0 ? "calico" : "user", text: "远历史消息 #" + i, at: atSec(i) });
  }
  const bigTail = bigDb.slice(1140); // e1141..e1200 (60)
  const HB = createHarness(label + " (anchor-win)", appSrc, { dbEntries: bigDb, withScrollend: true });
  HB.T.setView("calico");
  HB.T.setState({ agents: [] });
  HB.T.setSup({ router: { status: "idle", alive: true }, entries: bigTail, earlier: true, workers: [], pending: [], pinned: [], last_read_entry_id: "e1196" }, { skipSpill: true });
  HB.T.renderSuper({ force: true, scrollBottom: true });
  HB.flushRAF();
  await HB.advance(500);
  assert.equal(HB.T.getChatLen(), 60, label + ": big-history starts at 60 tail entries");

  // 7a) Far jump to e400 -> single ?anchor=e400&win=120 fetch, 241 DOM nodes (not 800!), centered within +-2px, live unread badge intact
  HB.earlierCalls.length = 0;
  await HB.T.jumpToEntry("e400");
  HB.flushRAF();
  await HB.advance(400);
  assert.equal(HB.earlierCalls.length, 1, label + ": far jump issues exactly 1 anchor window request");
  assert.ok(HB.earlierCalls[0].includes("anchor=e400") && HB.earlierCalls[0].includes("win=120"), label + ": far jump uses anchor=e400&win=120, got " + HB.earlierCalls[0]);
  assert.equal(HB.T.isAnchorWin(), true, label + ": enters detached anchor-window mode");
  assert.equal(HB.T.getChatLen(), 241, label + ": anchor window mounts ~241 entries (e280..e520)");
  assert.equal(HB.threadBox.querySelectorAll('.msg[data-id], .event[data-id]').length, 241, label + ": DOM message node count bounded at 241");
  assert.equal(HB.T.getOlderLen(), 0, label + ": global older[] stays 0 in anchor-window");
  assert.equal(HB.T.canLoadOlder(), true, label + ": anchor-window canLoadOlder=true");
  assert.equal(HB.T.canLoadNewer(), true, label + ": anchor-window canLoadNewer=true");
  assert.equal(HB.T.getAnchorWinRange().join(".."), "e280..e520", label + ": anchor window bounds [e280..e520]");
  assert.equal(HB.T.getLatestPersistedId(), "e1200", label + ": latestPersistedEntryId tracks live tail e1200 while detached");
  assert.equal(HB.getEl("#super-jump").hidden, false, label + ": #super-jump stays visible in anchor-window");
  assert.equal(HB.getEl("#super-jump").classList.contains("has-unread"), true, label + ": #super-jump preserves live unread indicator in anchor-window");
  const e400Node = HB.threadBox.querySelector('.msg[data-id="e400"]');
  assert.ok(e400Node, label + ": target e400 mounted in DOM");
  const e400Rect = e400Node.getBoundingClientRect();
  const scRect = HB.scroller.getBoundingClientRect();
  const centerErr = Math.abs((e400Rect.top + e400Rect.height / 2) - (scRect.top + scRect.height / 2));
  assert.ok(centerErr <= 2, label + ": far jump target e400 centered within +-2px, got " + centerErr);

  // 7b) SSE update while in anchor-window must NOT yank scrollTop or spill into older[]
  const stBeforeSSE = HB.scroller.scrollTop;
  const e1201 = { id: "e1201", role: "calico", text: "实时新消息 #1201", at: new Date(70000).toISOString() };
  bigDb.push(e1201);
  HB.T.setSup({ router: { status: "idle", alive: true }, entries: [...bigTail.slice(1), e1201], earlier: true, workers: [], pending: [], pinned: [], last_read_entry_id: "e1196" });
  HB.T.renderSuper();
  HB.flushRAF();
  assert.equal(HB.scroller.scrollTop, stBeforeSSE, label + ": SSE update in anchor-window causes 0px scroll drift");
  assert.equal(HB.T.getOlderLen(), 0, label + ": SSE update in anchor-window must NOT spill into older[]");
  assert.equal(HB.T.getChatLen(), 241, label + ": anchor-window DOM unchanged on live SSE tick");

  // 7c) Bidirectional sliding window: scroll up twice (241 -> 321 -> trimmed 320), scroll down once (320 -> trimmed 320), 0px anchor drift!
  HB.scroller.scrollTop = 200; // e282 sits at viewport top (top=0)
  const anchorUp1Before = HB.threadBox.querySelector('.msg[data-id="e282"]').getBoundingClientRect().top;
  await HB.T.loadOlder(true); // prepend e200..e279 -> 321 entries
  assert.equal(HB.T.getChatLen(), 321, label + ": first upward page in anchor-window reaches 321");
  const anchorUp1After = HB.threadBox.querySelector('.msg[data-id="e282"]').getBoundingClientRect().top;
  assert.equal(anchorUp1After, anchorUp1Before, label + ": upward prepend in anchor-window preserves 0px anchor drift");

  HB.scroller.scrollTop = 200; // e202 at viewport top
  const anchorUp2Before = HB.threadBox.querySelector('.msg[data-id="e202"]').getBoundingClientRect().top;
  await HB.T.loadOlder(true); // prepend e120..e199 -> 401 > 360 -> trims bottom to 320 (e120..e439)
  assert.equal(HB.T.getChatLen(), 320, label + ": second upward page enforces bounded sliding window (320 <= 360)");
  assert.equal(HB.T.getAnchorWinRange().join(".."), "e120..e439", label + ": upward slide trims newer bottom to [e120..e439]");
  assert.equal(HB.T.canLoadNewer(), true, label + ": trimmed bottom keeps hasNewer=true");
  const anchorUp2After = HB.threadBox.querySelector('.msg[data-id="e202"]').getBoundingClientRect().top;
  assert.equal(anchorUp2After, anchorUp2Before, label + ": upward slide with bottom trim preserves 0px anchor drift");

  // Now scroll near bottom of anchor-window -> loadNewer appends 80 and trims top to 320 with 0px anchor drift!
  HB.scroller.scrollTop = HB.scroller.scrollHeight - HB.scroller.clientHeight - 200; // near bottom, e431 visible
  const anchorDownBefore = HB.threadBox.querySelector('.msg[data-id="e431"]').getBoundingClientRect().top;
  HB.earlierCalls.length = 0;
  await HB.T.loadNewer(true); // after=e439&limit=80 -> e440..e519 -> 400 > 360 -> trims top to 320 (e200..e519)
  assert.ok(HB.earlierCalls[0].includes("after=e439") && HB.earlierCalls[0].includes("limit=80"), label + ": loadNewer calls after=e439&limit=80");
  assert.equal(HB.T.getChatLen(), 320, label + ": downward slide enforces bounded sliding window (320 <= 360)");
  assert.equal(HB.T.getAnchorWinRange().join(".."), "e200..e519", label + ": downward slide trims older top to [e200..e519]");
  assert.equal(HB.T.canLoadOlder(), true, label + ": trimmed top restores hasOlder=true");
  const anchorDownAfter = HB.threadBox.querySelector('.msg[data-id="e431"]').getBoundingClientRect().top;
  assert.equal(anchorDownAfter, anchorDownBefore, label + ": downward slide with top trim preserves exact 0px anchor drift");

  // 7d) Jumping forward from hasOlder=false window (e20 -> e600) and jumping back into live tail (e1180 -> 0 network fetches!)
  await HB.T.jumpToEntry("e20");
  HB.flushRAF();
  await HB.advance(300);
  assert.equal(HB.T.isAnchorWin(), true, label + ": e20 enters anchor-window");
  assert.equal(HB.T.canLoadOlder(), false, label + ": e20 window reaches start (hasOlder=false)");
  assert.equal(HB.T.canLoadNewer(), true, label + ": e20 window hasNewer=true");
  HB.earlierCalls.length = 0;
  await HB.T.jumpToEntry("e600");
  HB.flushRAF();
  await HB.advance(300);
  assert.ok(HB.earlierCalls.length === 1 && HB.earlierCalls[0].includes("anchor=e600"), label + ": forward jump from hasOlder=false fetches anchor=e600");
  HB.earlierCalls.length = 0;
  await HB.T.jumpToEntry("e1180");
  HB.flushRAF();
  await HB.advance(300);
  assert.equal(HB.earlierCalls.length, 0, label + ": jumping to live-tail entry exits anchor-window with 0 network fetches");
  assert.equal(HB.T.isAnchorWin(), false, label + ": live-tail jump exits anchor-window");
  assert.equal(HB.T.getChatLen(), 60, label + ": live-tail jump restores 60-entry tail");

  // 7e) Scrolling down all the way to live tail seamlessly re-attaches & auto-trims at bottom!
  await HB.T.jumpToEntry("e960"); // window e840..e1080 (detached from live tail e1142..e1201)
  HB.flushRAF();
  await HB.advance(300);
  assert.equal(HB.T.isAnchorWin(), true, label + ": e960 starts detached in anchor-window");
  HB.scroller.scrollTop = HB.scroller.scrollHeight - HB.scroller.clientHeight - 100;
  await HB.T.loadNewer(true); // after=e1080 -> e1081..e1160 -> overlaps live tail e1142..e1201 -> seamless re-attach!
  assert.equal(HB.T.isAnchorWin(), false, label + ": loadNewer overlapping live tail seamlessly re-attaches");
  assert.ok(HB.T.getChatLen() > 250 && HB.T.getChatLen() <= 360, label + ": re-attached window stays bounded <= 360, got " + HB.T.getChatLen());
  // Now rest at exact bottom -> existing auto-trim slims back to 60 tail entries (even if scrollend fired before 1.4s flash expired)!
  HB.scroller.scrollTop = HB.scroller.scrollHeight - HB.scroller.clientHeight;
  HB.scroller.dispatch("scroll");
  HB.flushRAF();
  HB.scroller.dispatch("scrollend");
  await HB.advance(1500);
  assert.equal(HB.T.getChatLen(), 60, label + ": resting at bottom after re-attach auto-trims back to 60 tail entries");
  assert.equal(HB.T.getOlderLen(), 0, label + ": older cleared after re-attach bottom trim");
  assert.equal(HB.T.canLoadOlder(), true, label + ": canLoadOlder stays true after re-attach bottom trim");

  // 7f) Clicking #super-jump inside anchor-window immediately restores 60-entry tail, live SSE, and upward prefetch!
  await HB.T.jumpToEntry("e300");
  HB.flushRAF();
  await HB.advance(300);
  assert.equal(HB.T.isAnchorWin(), true, label + ": e300 detached before #super-jump click");
  HB.getEl("#super-jump").dispatch("click");
  await HB.advance(250);
  assert.equal(HB.T.isAnchorWin(), false, label + ": #super-jump exits anchor-window immediately");
  assert.equal(HB.T.getChatLen(), 60, label + ": #super-jump restores exact 60-entry live tail");
  assert.equal(HB.T.getOlderLen(), 0, label + ": #super-jump resets older to 0");
  assert.equal(HB.T.canLoadOlder(), true, label + ": #super-jump restores canLoadOlder=true");
  assert.equal(HB.scroller.scrollHeight - HB.scroller.scrollTop - HB.scroller.clientHeight, 0, label + ": #super-jump lands at exact bottom");
  assert.equal(HB.getEl("#super-jump").hidden, true, label + ": #super-jump hides after returning to live bottom");
  // Verify live SSE resumes normally & upward scroll fetches before=e1143
  const e1202 = { id: "e1202", role: "calico", text: "恢复实时流 #1202", at: new Date(80000).toISOString() };
  bigDb.push(e1202);
  HB.T.setSup({ router: { status: "idle", alive: true }, entries: [...bigTail.slice(2), e1201, e1202], earlier: true, workers: [], pending: [], pinned: [], last_read_entry_id: "e1202" });
  HB.T.renderSuper();
  HB.flushRAF();
  assert.ok(HB.T.getChatIds().includes("e1202"), label + ": live SSE appends e1202 cleanly after #super-jump restore");
  HB.earlierCalls.length = 0;
  await HB.advance(600);
  HB.scroller.scrollTop = 200;
  HB.scroller.dispatch("scroll");
  HB.flushRAF();
  await HB.advance(50);
  assert.ok(HB.earlierCalls.length === 1 && HB.earlierCalls[0].includes("before=e1143"), label + ": upward scroll after restore prefetches before=e1143");
}

// ── 8) CSS no-collapse bounded-window & is-layout-parked sync contract ──
const fs = require("node:fs");
{
  const name = "web/app.css", css = bundle.readWebAppCSS(rootDir);
  assert.ok(
    css.includes("#super-thread > .say, #super-thread > .mine, #super-thread > .event { contain: layout style; }"),
    name + ": #super-thread rows must retain contain: layout style without paint clipping",
  );
  assert.ok(
    !/#super-thread[^{]*\{[^}]*content-visibility:\s*auto/s.test(css) && !css.includes("contain-intrinsic-size: auto none auto 7rem"),
    name + ": bounded #super-thread sliding window must NOT apply content-visibility: auto (prevents intrinsic-size collapse jitter on search/history jumps)",
  );
  assert.ok(
    css.includes("@supports (content-visibility: hidden)") && css.includes("#super-thread > .is-layout-parked") && css.includes("content-visibility: hidden;"),
    name + ": drawer-glide #super-thread > .is-layout-parked (content-visibility: hidden) must be preserved",
  );
}

(async () => {
  {
    const tgt = { label: "web/app.js", src: bundle.readWebAppJS(rootDir) };
    await runSuite(tgt.label, tgt.src);
  }
  console.log("OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("chat window trim & topics compat JS test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "OK") {
		t.Fatalf("unexpected node output: %s", string(out))
	}
}
