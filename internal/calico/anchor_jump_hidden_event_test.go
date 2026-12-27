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
	"testing"
	"testing/fstest"
	"time"
)

func TestHiddenWorkerEventAnchorJumpAndSearchResolution(t *testing.T) {
	t.Parallel()

	// 1. Verify hiddenOnMainTimeline parity with frontend isHiddenSuperEntry.
	hiddenCases := []*Entry{
		{ID: "h1", Role: "event", Thread: mainThread, Ref: "wk-dedup", Tone: "done", Text: "wk-dedup 回报：完成全量比对，共 94 项闭合"},
		{ID: "h2", Role: "event", Thread: mainThread, Ref: "wk-dedup", Tone: "info", Text: "wk-dedup reported: finished catalog sweep"},
		{ID: "h3", Role: "event", Thread: mainThread, Ref: "wk-dedup", Tone: "info", Text: "已自动休眠 wk-dedup"},
		{ID: "h4", Role: "event", Thread: mainThread, Ref: "", Tone: "info", Text: "Calico 换了一个新会话"},
		{ID: "h5", Role: "event", Thread: mainThread, Ref: "", Tone: "info", Text: "Calico woke up"},
		{ID: "h6", Role: "user", Thread: mainThread, InPlace: true, Re: &Quote{Entry: "e10"}, Text: "顺手确认"},
	}
	for _, e := range hiddenCases {
		if !hiddenOnMainTimeline(e) {
			t.Fatalf("hiddenOnMainTimeline(%+v) = false, want true", e)
		}
	}

	visibleCases := []*Entry{
		{ID: "v1", Role: "event", Thread: mainThread, Ref: "wk-dedup", Tone: "spawn", Text: "派出 wk-dedup（claude）：执行全量比对"},
		{ID: "v2", Role: "event", Thread: mainThread, Ref: "wk-dedup", Tone: "blocked", Text: "wk-dedup 卡在授权确认"},
		{ID: "v3", Role: "event", Thread: mainThread, Ref: routerName, Tone: "error", Text: "Calico 出错了：upstream 502"},
		{ID: "v4", Role: "event", Thread: mainThread, Ref: "peer:alice", Tone: "info", Text: "收到 alice 的消息 回报：已同步"},
		{ID: "v5", Role: "calico", Thread: mainThread, Text: "正式汇总回复"},
		{ID: "v6", Role: "user", Thread: mainThread, Text: "继续推进"},
	}
	for _, e := range visibleCases {
		if hiddenOnMainTimeline(e) {
			t.Fatalf("hiddenOnMainTimeline(%+v) = true, want false", e)
		}
	}

	// 2. Verify SQLite index usage + superEarlier anchor window resolution + searchResolveTarget.
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()

	st, err := loadState(db, dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	herdr := newHerdr(filepath.Join(dir, "missing-herdr.sock"), "devbox", dir)
	herdr.local.conn.dial = func(context.Context) (net.Conn, error) { return nil, errors.New("offline") }
	srv := &Server{herdr: herdr, token: "tok", home: dir, web: fstest.MapFS{}, auths: newAuth(db, "tok")}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp

	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	for i := 1; i <= 60; i++ {
		e := &Entry{
			ID:     fmt.Sprintf("e%d", i),
			Thread: mainThread,
			Role:   "calico",
			Text:   fmt.Sprintf("timeline message #%d", i),
			At:     base.Add(time.Duration(i) * time.Minute),
		}
		switch i {
		case 15:
			// Hidden worker report whose visible Calico reply is nearby at e17.
			e.Role = "event"
			e.Tone = "done"
			e.Ref = "wk-near"
			e.Text = "wk-near 回报：完成近距离检查"
		case 17:
			e.Role = "calico"
			e.Re = &Quote{Entry: "e15", Worker: "wk-near", Who: "wk-near", Text: "完成近距离检查"}
			e.Text = "近距离检查已完成。"
		case 20:
			// Hidden worker report whose visible Calico reply is far away at e45.
			e.Role = "event"
			e.Tone = "done"
			e.Ref = "wk-far"
			e.Topic = "目录核对"
			e.Text = "wk-far 回报：完成跨页目录核对，净缺口 6 项"
		case 45:
			e.Role = "calico"
			e.Topic = "目录核对"
			e.Re = &Quote{Entry: "e20", Worker: "wk-far", Who: "wk-far", Text: "完成跨页目录核对"}
			e.Text = "目录核对结论：净缺口 6 项。"
		case 52:
			// Unreplied hidden worker report event.
			e.Role = "event"
			e.Tone = "done"
			e.Ref = "wk-pending"
			e.Text = "wk-pending 回报：等待汇总"
		}
		if err := upsertEntryData(db, e); err != nil {
			t.Fatalf("upsert e%d: %v", i, err)
		}
	}

	type anchorResp struct {
		Entries    []*Entry `json:"entries"`
		ResolvedID string   `json:"resolved_id"`
		HasOlder   bool     `json:"has_older"`
		HasNewer   bool     `json:"has_newer"`
		OldestID   string   `json:"oldest_id"`
		NewestID   string   `json:"newest_id"`
	}
	callAnchor := func(path string) anchorResp {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.superEarlier(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != 200 {
			t.Fatalf("GET %s status = %d: %s", path, rec.Code, rec.Body.String())
		}
		var out anchorResp
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		return out
	}

	// 2a. Hidden worker report e15 whose reply e17 is already inside win=5 stays centered without extra resolved_id.
	near := callAnchor("/api/super/earlier?anchor=e15&win=5")
	if near.ResolvedID != "" {
		t.Fatalf("near window resolved_id = %q, want empty when reply e17 is already inside window", near.ResolvedID)
	}
	hasE15, hasE17 := false, false
	for _, e := range near.Entries {
		if e.ID == "e15" {
			hasE15 = true
		}
		if e.ID == "e17" {
			hasE17 = true
		}
	}
	if !hasE15 || !hasE17 {
		t.Fatalf("near window missing e15 (%v) or e17 (%v)", hasE15, hasE17)
	}

	// 2b. Hidden worker report e20 whose reply e45 is outside win=5 re-centers around e45 and emits resolved_id="e45".
	far := callAnchor("/api/super/earlier?anchor=e20&win=5")
	if far.ResolvedID != "e45" {
		t.Fatalf("far window resolved_id = %q, want e45", far.ResolvedID)
	}
	if far.OldestID != "e40" || far.NewestID != "e50" {
		t.Fatalf("far window bounds = [%s..%s], want [e40..e50]", far.OldestID, far.NewestID)
	}

	// 2c. Non-existent or deleted anchor omits target ID and sets no resolved_id so frontend rejects cleanly in 1 probe.
	missing := callAnchor("/api/super/earlier?anchor=e9999&win=5")
	if missing.ResolvedID != "" {
		t.Fatalf("missing anchor resolved_id = %q, want empty", missing.ResolvedID)
	}
	for _, e := range missing.Entries {
		if e.ID == "e9999" {
			t.Fatalf("missing anchor unexpectedly contained e9999")
		}
	}

	// 3. searchResolveTarget & hydrateEntrySearchHit map hidden report e20 -> TargetID e45, and skip unreplied e52.
	e20 := loadEntryByID(db, "e20")
	hit, ok := sp.hydrateEntrySearchHit(e20, searchScopeChat, mainThread, nil, "", 1.0, nil)
	if !ok {
		t.Fatal("hydrateEntrySearchHit(e20) = false, want true resolved to e45")
	}
	if hit.ID != "e20" || hit.TargetID != "e45" {
		t.Fatalf("hydrateEntrySearchHit(e20) = {ID:%q TargetID:%q}, want ID=e20 TargetID=e45", hit.ID, hit.TargetID)
	}
	e52 := loadEntryByID(db, "e52")
	if _, ok := sp.hydrateEntrySearchHit(e52, searchScopeChat, mainThread, nil, "", 1.0, nil); ok {
		t.Fatal("hydrateEntrySearchHit(e52) = true, want false for unreplied hidden worker report")
	}
}
