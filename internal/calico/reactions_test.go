package calico

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func TestEntryReactionsPersistenceDedupSwitchAndSilentAckCoexistence(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "herd.db")

	// 1) Simulate a legacy SQLite DB created BEFORE Entry.Reactions existed,
	//    including a persisted silent_ack=true user message.
	legacy, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(`
		CREATE TABLE entries (id TEXT PRIMARY KEY, n INTEGER NOT NULL, at INTEGER NOT NULL, thread TEXT NOT NULL, data TEXT NOT NULL);
		CREATE INDEX entries_thread ON entries(thread, n);
	`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	seedEntries := []*Entry{
		{ID: "e1", Role: "user", Thread: mainThread, Text: "顺手查下定时任务有没有漏同步", At: now.Add(-10 * time.Minute)},
		{ID: "e2", Role: "user", Thread: mainThread, Text: "明早十点设计评审会记一下", SilentAck: true, At: now.Add(-9 * time.Minute)},
		{ID: "e3", Role: "event", Thread: mainThread, Tone: "done", Text: "worker 完成", At: now.Add(-8 * time.Minute)},
		{ID: "e4", Role: "calico", Thread: mainThread, Text: "已同步完成。", At: now.Add(-7 * time.Minute)},
		{ID: "e5", Role: "user", Thread: mainThread, Text: "方案够克制，拍板就按这个走", At: now.Add(-6 * time.Minute)},
	}
	for _, e := range seedEntries {
		b, _ := json.Marshal(e)
		if _, err := legacy.Exec(`INSERT INTO entries(id,n,at,thread,data) VALUES(?,?,?,?,?)`,
			e.ID, idNum(e.ID), e.At.Unix(), e.Thread, string(b)); err != nil {
			t.Fatal(err)
		}
	}
	// Seed a legacy persisted "noted" reaction row to verify lossless read-side degradation to "ack".
	legacyNotedJSON := `{"id":"e6","role":"user","thread":"chat:main","text":"历史已记下消息","at":"` + now.Add(-5*time.Minute).Format(time.RFC3339) + `","silent_ack":true,"reactions":[{"kind":"noted","by":"calico","note":"旧数据备注"}]}`
	if _, err := legacy.Exec(`INSERT INTO entries(id,n,at,thread,data) VALUES(?,?,?,?,?)`,
		"e6", 6, now.Add(-5*time.Minute).Unix(), mainThread, legacyNotedJSON); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	// 2) Reopen through openDB: lossless load of legacy rows with zero reactions,
	//    preserved SilentAck, and graceful legacy "noted" -> "ack" degradation.
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB after legacy schema: %v", err)
	}
	defer db.Close()

	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Entries) != 6 {
		t.Fatalf("loaded %d entries, want 6", len(st.Entries))
	}
	if !st.Entries[1].SilentAck || len(st.Entries[1].Reactions) != 0 {
		t.Fatalf("legacy e2 = (silent_ack=%v, reactions=%+v), want (true, empty)", st.Entries[1].SilentAck, st.Entries[1].Reactions)
	}
	if !st.Entries[5].SilentAck || len(st.Entries[5].Reactions) != 1 ||
		st.Entries[5].Reactions[0].Kind != ReactionAck || st.Entries[5].Reactions[0].By != ReactionByCalico ||
		st.Entries[5].Reactions[0].Note != "旧数据备注" {
		t.Fatalf("legacy noted e6 = (silent_ack=%v, reactions=%+v), want (true, [ack/calico/旧数据备注])", st.Entries[5].SilentAck, st.Entries[5].Reactions)
	}
	if loadedE6 := loadEntryByID(db, "e6"); loadedE6 == nil || len(loadedE6.Reactions) != 1 || loadedE6.Reactions[0].Kind != ReactionAck {
		t.Fatalf("loadEntryByID(e6) legacy noted degradation failed: %+v", loadedE6)
	}

	herdr := newHerdr(filepath.Join(dir, "missing-herdr.sock"), "devbox", dir)
	herdr.local.conn.dial = func(context.Context) (net.Conn, error) { return nil, errors.New("offline") }
	srv := &Server{
		herdr: herdr,
		token: "test-tok",
		home:  dir,
		web:   fstest.MapFS{},
		auths: newAuth(db, "test-tok"),
	}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp
	// Add a trigger referencing e1 so `--re #t1` / `t1` resolution is exercised end-to-end.
	sp.mu.Lock()
	trigE1 := sp.ingestLocked("chat", mainThread, "you", seedEntries[0].Text, "", "", "e1")
	trigE1.Status = "delivered"
	sp.mu.Unlock()

	handler := srv.Routes()
	call := func(method, path, tok string, body any) *httptest.ResponseRecorder {
		var rd *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rd)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 3) Auth & validation guards (reject unauth, emojis, unknown kinds, events, missing IDs).
	if rec := call("POST", "/api/super/react", "", map[string]any{"entry_id": "e1", "kind": "watching"}); rec.Code != 401 {
		t.Fatalf("unauth POST /api/super/react = %d, want 401", rec.Code)
	}
	for _, bad := range []map[string]any{
		{},
		{"entry_id": "", "kind": "watching"},
		{"entry_id": "e0", "kind": "watching"},
		{"entry_id": "e1", "kind": "👍"},
		{"entry_id": "e1", "kind": "🔥"},
		{"entry_id": "e1", "kind": "noted"},
		{"entry_id": "e1", "kind": "forwarded"},
		{"entry_id": "e1", "kind": "unknown"},
		{"entry_id": "e1", "kind": "watching", "by": "bot"},
		{"entry_id": "e3", "kind": "watching"}, // role=event
	} {
		if rec := call("POST", "/api/super/react", "test-tok", bad); rec.Code != 400 {
			t.Fatalf("POST /api/super/react %v = %d (%s), want 400", bad, rec.Code, rec.Body.String())
		}
	}
	for _, missing := range []map[string]any{
		{"entry_id": "e999", "kind": "watching"},
		{"re": "#t999", "kind": "watching"},
	} {
		if rec := call("POST", "/api/super/react", "test-tok", missing); rec.Code != 404 {
			t.Fatalf("missing POST /api/super/react %v = %d (%s), want 404", missing, rec.Code, rec.Body.String())
		}
	}

	// Dreaming guard blocks Calico reactions (409) but allows human reactions.
	sp.mu.Lock()
	sp.dream = &dreamRun{}
	sp.mu.Unlock()
	if rec := call("POST", "/api/super/react", "test-tok", map[string]any{"entry_id": "e1", "kind": "watching"}); rec.Code != 409 {
		t.Fatalf("dreaming calico react = %d, want 409", rec.Code)
	}
	sp.mu.Lock()
	sp.dream = nil
	sp.mu.Unlock()

	type reactResp struct {
		OK        bool            `json:"ok"`
		EntryID   string          `json:"entry_id"`
		Reactions []EntryReaction `json:"reactions"`
		SilentAck bool            `json:"silent_ack"`
		Changed   bool            `json:"changed"`
	}
	decodeResp := func(rec *httptest.ResponseRecorder) reactResp {
		t.Helper()
		var out reactResp
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode reactResp: %v (body=%s)", err, rec.Body.String())
		}
		return out
	}

	ch, unsub := sp.subscribe()
	defer unsub()
	drainSSE := func() bool {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}

	// 4) Trigger --re resolution, persistence, SSE wakeup, zero new floor/trigger.
	trigCountBefore := len(st.Triggers)
	entryCountBefore := len(st.Entries)
	genBefore := sp.sseGeneration()
	rec := call("POST", "/api/super/react", "test-tok", map[string]any{
		"re":   "#" + trigE1.ID,
		"kind": "eyes", // alias -> watching
		"note": "正在排查\n已转给 Worker",
	})
	if rec.Code != 200 {
		t.Fatalf("react via trigger = %d: %s", rec.Code, rec.Body.String())
	}
	out := decodeResp(rec)
	if !out.OK || out.EntryID != "e1" || !out.Changed || len(out.Reactions) != 1 ||
		out.Reactions[0].Kind != ReactionWatching || out.Reactions[0].By != ReactionByCalico ||
		out.Reactions[0].Note != "正在排查 已转给 Worker" {
		t.Fatalf("unexpected react via trigger resp: %+v", out)
	}
	if !drainSSE() || sp.sseGeneration() <= genBefore {
		t.Fatalf("ReactEntry must wake SSE and bump sseGen")
	}
	if len(sp.st.Triggers) != trigCountBefore || len(sp.st.Entries) != entryCountBefore {
		t.Fatalf("ReactEntry must create zero triggers and zero new entries")
	}

	// 5) Dedup: identical reaction + note is a no-op with changed=false and zero SSE wake.
	rec = call("POST", "/api/super/react", "test-tok", map[string]any{
		"entry_id": "e1",
		"kind":     "watching",
		"note":     "正在排查 已转给 Worker",
	})
	if rec.Code != 200 {
		t.Fatalf("dedup react = %d: %s", rec.Code, rec.Body.String())
	}
	out = decodeResp(rec)
	if !out.OK || out.Changed || len(out.Reactions) != 1 {
		t.Fatalf("duplicate reaction should be a no-op, got %+v", out)
	}
	if drainSSE() {
		t.Fatalf("duplicate reaction must not spuriously wake SSE")
	}

	// Updating note on same kind mutates in place (still len=1, changed=true).
	longNote := strings.Repeat("查", maxReactionNoteRunes+15)
	rec = call("POST", "/api/super/react", "test-tok", map[string]any{
		"entry_id": "e1",
		"kind":     "watching",
		"note":     longNote,
	})
	out = decodeResp(rec)
	if !out.Changed || len(out.Reactions) != 1 || len([]rune(out.Reactions[0].Note)) != maxReactionNoteRunes {
		t.Fatalf("note update + rune clipping failed: %+v", out)
	}
	_ = drainSSE()

	// 6) Switch (watching -> approved -> ack) & Toggle (same kind removes; empty adds; different kind switches).
	rec = call("POST", "/api/super/react", "test-tok", map[string]any{
		"entry_id": "e1",
		"kind":     "approved",
		"note":     "方案通过",
	})
	out = decodeResp(rec)
	if !out.Changed || len(out.Reactions) != 1 || out.Reactions[0].Kind != ReactionApproved {
		t.Fatalf("switch watching->approved failed: %+v", out)
	}
	_ = drainSSE()

	// Toggle same kind -> removes reaction.
	rec = call("POST", "/api/super/react", "test-tok", map[string]any{
		"entry_id": "e1",
		"kind":     "approved",
		"toggle":   true,
	})
	out = decodeResp(rec)
	if !out.Changed || len(out.Reactions) != 0 {
		t.Fatalf("toggle off approved failed: %+v", out)
	}
	_ = drainSSE()

	// Toggle on empty -> adds approved; toggle different kind -> switches to watching.
	rec = call("POST", "/api/super/react", "test-tok", map[string]any{
		"entry_id": "e1",
		"kind":     "sparkle", // alias -> approved
		"note":     "通过",
		"toggle":   true,
	})
	out = decodeResp(rec)
	if !out.Changed || len(out.Reactions) != 1 || out.Reactions[0].Kind != ReactionApproved {
		t.Fatalf("toggle on approved failed: %+v", out)
	}
	_ = drainSSE()

	rec = call("POST", "/api/super/react", "test-tok", map[string]any{
		"entry_id": "e1",
		"kind":     "watching",
		"note":     "继续盯进展",
		"toggle":   true,
	})
	out = decodeResp(rec)
	if !out.Changed || len(out.Reactions) != 1 || out.Reactions[0].Kind != ReactionWatching {
		t.Fatalf("toggle switch approved->watching failed: %+v", out)
	}
	_ = drainSSE()

	// Multi-actor coexistence: "you" + "calico" sorted deterministically (calico first, you second).
	rec = call("POST", "/api/super/react", "test-tok", map[string]any{
		"entry_id": "e1",
		"kind":     "approved",
		"by":       "you",
	})
	out = decodeResp(rec)
	if !out.Changed || len(out.Reactions) != 2 || out.Reactions[0].By != ReactionByCalico || out.Reactions[1].By != ReactionByYou {
		t.Fatalf("multi-actor coexistence failed: %+v", out)
	}
	_ = drainSSE()

	// Verify persistence across loadEntryByID, full loadState reload, and /api/super/earlier!
	loadedE1 := loadEntryByID(db, "e1")
	if loadedE1 == nil || len(loadedE1.Reactions) != 2 || loadedE1.Reactions[0].Kind != ReactionWatching || loadedE1.Reactions[1].Kind != ReactionApproved {
		t.Fatalf("loadEntryByID(e1) reactions = %+v, want [watching/calico, approved/you]", loadedE1)
	}
	reloadedState, err := loadState(db, dir)
	if err != nil {
		t.Fatalf("loadState after react: %v", err)
	}
	var reloadedE1 *Entry
	for _, e := range reloadedState.Entries {
		if e != nil && e.ID == "e1" {
			reloadedE1 = e
			break
		}
	}
	if reloadedE1 == nil || len(reloadedE1.Reactions) != 2 || reloadedE1.Reactions[0].Note != "继续盯进展" {
		t.Fatalf("reloadedState e1 reactions = %+v", reloadedE1)
	}
	earlRec := call("GET", "/api/super/earlier?before=e4&limit=10", "test-tok", nil)
	if earlRec.Code != 200 || !strings.Contains(earlRec.Body.String(), `"kind":"watching"`) {
		t.Fatalf("GET /api/super/earlier did not include persisted reaction: %d %s", earlRec.Code, earlRec.Body.String())
	}

	// 7) Coexistence with SilentAck on e2 (which started with SilentAck=true, Reactions=nil):
	//    7a) Setting explicit "watching" keeps SilentAck=true so AskReply still works.
	rec = call("POST", "/api/super/react", "test-tok", map[string]any{
		"entry_id": "e2",
		"kind":     "watching",
		"note":     "在盯 · 明早 09:45 提醒",
	})
	out = decodeResp(rec)
	if !out.Changed || !out.SilentAck || len(out.Reactions) != 1 || out.Reactions[0].Kind != ReactionWatching {
		t.Fatalf("e2 silent_ack + explicit watching failed: %+v", out)
	}
	_ = drainSSE()

	//    7b) Removing only "watching" keeps SilentAck=true (falls back to default paw).
	rec = call("POST", "/api/super/react", "test-tok", map[string]any{
		"entry_id": "e2",
		"kind":     "watching",
		"off":      true,
	})
	out = decodeResp(rec)
	if !out.Changed || !out.SilentAck || len(out.Reactions) != 0 {
		t.Fatalf("removing watching on silent_ack entry should keep silent_ack=true: %+v", out)
	}
	_ = drainSSE()

	//    7c) Toggling implicit default "ack" paw OFF on a silent_ack-only entry clears SilentAck=false (no ghost paw).
	rec = call("POST", "/api/super/react", "test-tok", map[string]any{
		"entry_id": "e2",
		"kind":     "ack",
		"toggle":   true,
	})
	out = decodeResp(rec)
	if !out.Changed || out.SilentAck || len(out.Reactions) != 0 {
		t.Fatalf("toggling implicit ack off must clear silent_ack: %+v", out)
	}
	_ = drainSSE()

	//    7c2) Toggling off degraded legacy "noted" (now "ack") on e6 removes both reaction and silent_ack.
	rec = call("POST", "/api/super/react", "test-tok", map[string]any{
		"entry_id": "e6",
		"kind":     "ack",
		"toggle":   true,
	})
	out = decodeResp(rec)
	if !out.Changed || out.SilentAck || len(out.Reactions) != 0 {
		t.Fatalf("toggling off degraded legacy noted->ack on e6 failed: %+v", out)
	}
	_ = drainSSE()

	//    7d) Restore silent_ack + explicit watching on e2, then verify AskReplyEntry clears SilentAck while keeping explicit reaction.
	sp.mu.Lock()
	for _, e := range sp.st.Entries {
		if e != nil && e.ID == "e2" {
			e.SilentAck = true
		}
	}
	sp.mu.Unlock()
	rec = call("POST", "/api/super/react", "test-tok", map[string]any{
		"entry_id": "e2",
		"kind":     "watching",
		"note":     "核对日程中",
	})
	out = decodeResp(rec)
	if !out.SilentAck || len(out.Reactions) != 1 || out.Reactions[0].Kind != ReactionWatching {
		t.Fatalf("re-stamp e2 failed: %+v", out)
	}
	if _, _, _, err := sp.AskReplyEntry("e2"); err != nil {
		t.Fatalf("AskReplyEntry on silent_ack+reaction entry failed: %v", err)
	}
	sp.mu.Lock()
	e2AfterAsk := sp.findEntryLocked("e2")
	sp.mu.Unlock()
	if e2AfterAsk.SilentAck || len(e2AfterAsk.Reactions) != 1 || e2AfterAsk.Reactions[0].Kind != ReactionWatching {
		t.Fatalf("after AskReplyEntry, e2 = (silent_ack=%v, reactions=%+v), want (false, [watching])", e2AfterAsk.SilentAck, e2AfterAsk.Reactions)
	}

	// 8) Router silent settle preserves explicit reaction stamped during the turn AND marks SilentAck=true.
	srv2, sp2, _, _ := newRouterAckTestEnv(t, "claude", "idle", "❯ \n", true)
	base := time.Now().Add(-10 * time.Second)
	sp2.mu.Lock()
	eTurn := sp2.addEntryLocked("user", mainThread, "方案定了，直接推进", "", "")
	eTurn.At = base
	tTurn := sp2.ingestLocked("chat", mainThread, "you", eTurn.Text, "", "", eTurn.ID)
	tTurn.At = base
	tTurn.Status = "delivered"
	sp2.routerAskedAt = base.Add(2 * time.Second)
	sp2.routerAskedChat = true
	sp2.routerTurnTriggers = []string{tTurn.ID}
	sp2.routerTurnDeliverAfter = map[string]int64{tTurn.ID: idNum(eTurn.ID)}
	sp2.routerPendingAck = nil
	sp2.mu.Unlock()

	if _, err := sp2.ReactEntry(ReactEntryOpts{Target: tTurn.ID, Kind: ReactionApproved, Note: "拍板收到 · 按此收尾"}); err != nil {
		t.Fatalf("ReactEntry during turn: %v", err)
	}
	sp2.routerSettled(context.Background(), "r1:p1")
	liveIdle := map[string]liveAgent{
		routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle"},
	}
	v2 := srv2.superStateWithLive(liveIdle)
	if v2.Router.SilentAck == nil || len(v2.Router.SilentAck.Entries) != 1 || v2.Router.SilentAck.Entries[0] != eTurn.ID {
		t.Fatalf("Router.SilentAck after reacted silent turn = %+v, want [%s]", v2.Router.SilentAck, eTurn.ID)
	}
	sp2.mu.Lock()
	curTurnEntry := sp2.findEntryLocked(eTurn.ID)
	sp2.mu.Unlock()
	if !curTurnEntry.SilentAck || len(curTurnEntry.Reactions) != 1 || curTurnEntry.Reactions[0].Kind != ReactionApproved {
		t.Fatalf("settled entry = (silent_ack=%v, reactions=%+v), want (true, [approved])", curTurnEntry.SilentAck, curTurnEntry.Reactions)
	}

	// Explicit --re reply clears SilentAck while preserving explicit reaction.
	sp2.ReplyWithTopic(mainThread, "收尾完成了，预发包已就绪。", eTurn.ID, nil, false, nil, SourceMeta{}, false, "")
	sp2.mu.Lock()
	afterReplyEntry := sp2.findEntryLocked(eTurn.ID)
	sp2.mu.Unlock()
	if afterReplyEntry.SilentAck || len(afterReplyEntry.Reactions) != 1 || afterReplyEntry.Reactions[0].Kind != ReactionApproved {
		t.Fatalf("after explicit reply = (silent_ack=%v, reactions=%+v), want (false, [approved])", afterReplyEntry.SilentAck, afterReplyEntry.Reactions)
	}
}

func TestParseReactCLI(t *testing.T) {
	t.Parallel()

	body, err := parseReact([]string{"--re", "t12", "watching", "正在排查", "·", "已转给", "Worker"})
	if err != nil {
		t.Fatalf("parseReact --re: %v", err)
	}
	if body["re"] != "t12" || body["kind"] != ReactionWatching || body["note"] != "正在排查 · 已转给 Worker" || body["by"] != ReactionByCalico {
		t.Fatalf("unexpected parseReact body: %+v", body)
	}

	body, err = parseReact([]string{"e45", "paw", "--note", "已接手", "--toggle"})
	if err != nil {
		t.Fatalf("parseReact positional + alias: %v", err)
	}
	if body["re"] != "e45" || body["kind"] != ReactionAck || body["note"] != "已接手" || body["toggle"] != true {
		t.Fatalf("unexpected parseReact positional body: %+v", body)
	}

	body, err = parseReact([]string{"--re", "e45", "--off"})
	if err != nil {
		t.Fatalf("parseReact --off: %v", err)
	}
	if body["re"] != "e45" || body["off"] != true || body["kind"] != nil {
		t.Fatalf("unexpected parseReact --off body: %+v", body)
	}

	for _, bad := range [][]string{
		{},
		{"watching"},
		{"--re", "e45"},
		{"--re", "e45", "noted"},
		{"--re", "e45", "👍"},
		{"--re", "e45", "watching", "--by", "invalid"},
	} {
		if _, err := parseReact(bad); err == nil {
			t.Fatalf("parseReact(%v) expected error, got nil", bad)
		}
	}
}

func TestReactEntryRaceFreeWithSuperStateMarshal(t *testing.T) {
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
	st.Entries = append(st.Entries, &Entry{
		ID:     "e1",
		Role:   "user",
		Thread: mainThread,
		Text:   "并发轻表态压力测试",
		At:     time.Now().UTC(),
	})
	herdr := newHerdr(filepath.Join(dir, "missing-herdr.sock"), "devbox", dir)
	herdr.local.conn.dial = func(context.Context) (net.Conn, error) { return nil, errors.New("offline") }
	srv := &Server{
		herdr: herdr,
		token: "tok",
		home:  dir,
		web:   fstest.MapFS{},
		auths: newAuth(db, "tok"),
	}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp

	kindsList := []string{ReactionAck, ReactionWatching, ReactionApproved}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 60; i++ {
			k := kindsList[i%len(kindsList)]
			_, _ = sp.ReactEntry(ReactEntryOpts{
				Target: "e1",
				Kind:   k,
				Note:   "note-" + k,
				Toggle: i%5 == 0,
			})
		}
	}()
	go func() {
		defer wg.Done()
		live := map[string]liveAgent{}
		for i := 0; i < 60; i++ {
			v := srv.superStateWithLive(live)
			if _, err := json.Marshal(&v); err != nil {
				t.Errorf("marshal superView: %v", err)
				return
			}
		}
	}()
	wg.Wait()
}

func TestWebUnifiedReactionSlotAndSchemeBSVGs(t *testing.T) {
	t.Parallel()
	requireNode(t)

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const bundle = require("./scripts/web-bundle.cjs");
const appSrc = bundle.readWebAppJS();
const threadSrc = bundle.readWebAppThreadJS();
const cssSrc = bundle.readWebAppCSS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const cacheSrc = fs.readFileSync("web/cache.js", "utf8");

// ─── 1. Static SVG, Zero-Emoji, 3-Kind Contract & GPU-Opacity-Only ───
assert.equal(i18nSrc.includes('"calico.react.noted'), false, "i18n must not expose removed calico.react.noted* keys");

{
  const label = "web/app.js", js = appSrc;
  const m = js.match(/const REACTION_SVG = \{([\s\S]*?)\n  \};/);
  assert.ok(m, label + " must define REACTION_SVG");
  const body = m[1];
  for (const k of ["ack: ICON_SILENT_PAW", "watching:", "approved:"]) {
    assert.ok(body.includes(k), label + " REACTION_SVG missing " + k);
  }
  assert.equal(body.includes("noted:"), false, label + " REACTION_SVG must strictly expose 3 kinds (no noted)");
  // Strictly zero OS native emoji characters inside REACTION_SVG.
  assert.equal(/[\u{1F300}-\u{1FAFF}\u{2600}-\u{27BF}]/u.test(body), false, label + " REACTION_SVG must contain zero OS emojis");
  // 14px optical clarity contracts:
  // - watching: crisp 1-path open alert Border Calico ears + 2 filled eye dots (stroke-width >= 1.6)
  // - approved: crisp 1-path hand-drawn checkmark (stroke-width >= 1.8)
  const watchM = body.match(/watching:\s*\x60([^\x60]+)\x60/);
  assert.ok(watchM && (watchM[1].match(/<path\b/g) || []).length === 1 && (watchM[1].match(/<circle\b/g) || []).length === 2, label + " watching SVG must be crisp 1-path erect ears + 2 eye dots");
  assert.ok(watchM[1].includes('stroke="currentColor"') && watchM[1].includes('stroke-width="1.65"'), label + " watching SVG must adapt via currentColor with crisp 1.65 stroke");
  const appM = body.match(/approved:\s*\x60([^\x60]+)\x60/);
  assert.ok(appM && (appM[1].match(/<path\b/g) || []).length === 1 && (appM[1].match(/<circle\b/g) || []).length === 0, label + " approved SVG must be crisp 1-path hand-drawn checkmark");
  assert.ok(appM[1].includes('stroke="currentColor"') && appM[1].includes('stroke-width="1.85"'), label + " approved SVG must adapt via currentColor with bold 1.85 stroke");
}

{
  const label = "web/app.css", css = cssSrc;
  assert.ok(css.includes("--thread-gap: 28px;"), label + " must keep thread spacing locked at 28px");
  const reactSlotIdx = css.indexOf(".silent-ack-slot.is-corner-paw.has-reaction {");
  assert.ok(reactSlotIdx >= 0, label + " must define .silent-ack-slot.is-corner-paw.has-reaction");
  const reactSlotBlk = css.slice(reactSlotIdx, css.indexOf("}", reactSlotIdx) + 1);
  assert.ok(reactSlotBlk.includes("top: calc(100% + 7px);") && reactSlotBlk.includes("height: 14px;"), label + " 14px reaction slot must align to exact 14px centerline");
  assert.ok(!reactSlotBlk.includes("border:") && !reactSlotBlk.includes("background:") && !reactSlotBlk.includes("box-shadow:"), label + " reaction stamp must remain frameless bare stamp");
  assert.ok(!reactSlotBlk.includes("transform") && !reactSlotBlk.includes("translateY"), label + " reaction slot must use zero transform/vertical slide");

  const svgIdx = css.indexOf(".silent-ack-slot:is(.is-corner-paw, .is-td-inline) .silent-ack .react-svg {");
  assert.ok(svgIdx >= 0, label + " must define .react-svg size/stroke rule");
  const svgBlk = css.slice(svgIdx, css.indexOf("}", svgIdx) + 1);
  assert.ok(svgBlk.includes("width: 14px;") && svgBlk.includes("height: 14px;") && svgBlk.includes("stroke: currentColor;") && !svgBlk.includes("transform"), label + " .react-svg must be 14px monochrome currentColor with zero transform");

  assert.ok(css.includes("-webkit-appearance: none;") && css.includes("-webkit-tap-highlight-color: transparent;"), label + " must apply WebKit/Safari first-class button reset");
  assert.ok(css.includes(".silent-ack-slot.is-corner-paw.has-multi-reaction:not([data-closing])) > .msg-acts {\n  padding-right: 54px;"), label + " multi-reaction slot must yield 54px right padding for .msg-acts");
  assert.ok(css.includes(".silent-ack-slot.is-corner-paw:not([data-closing])) > .msg-acts::after {\n  content: \"\";\n  width: 1px;\n  height: 10px;"), label + " hover action bar must render subtle 1px x 10px vertical divider separating actions from reaction stamp");
  assert.ok(css.includes(".silent-ack .react-svg { color: CanvasText; stroke: CanvasText; opacity: 1; }"), label + " forced-colors must keep .react-svg stroke and fill dots visible in CanvasText");

  // Inline-left light-surface 1px-bordered tooltip (zero vertical collision, click-through pointer-events: none, all 6 coats + light/dark).
  const popIdx = css.indexOf(".silent-ack-slot:is(.is-corner-paw, .is-td-inline) .mine-ack-pop,\n.silent-ack-slot.is-receipt-react .mine-ack-pop {");
  assert.ok(popIdx >= 0, label + " must style unified inline .mine-ack-pop across corner, drawer, and receipt slots");
  const popBlk = css.slice(popIdx, css.indexOf("}", popIdx) + 1);
  assert.ok(
    popBlk.includes("top: 50%;") && popBlk.includes("right: calc(100% + 6px);") && popBlk.includes("transform: translateY(-50%);"),
    label + " .mine-ack-pop must expand inline on the same row vertically centered to the left of the stamp",
  );
  assert.ok(
    popBlk.includes("border: 1px solid var(--line-2);") && popBlk.includes("background: var(--pin-list-bg, var(--bg));") && popBlk.includes("color: var(--fg);") && popBlk.includes("box-shadow: none;"),
    label + " .mine-ack-pop must use opaque light paper surface with 1px fine border, ink text, and zero heavy shadow",
  );
  assert.ok(
    popBlk.includes("white-space: nowrap;") && popBlk.includes("pointer-events: none;"),
    label + " .mine-ack-pop must stay single-line and click-through (pointer-events: none)",
  );
  assert.ok(
    css.includes(":root[data-theme=\"dark\"] .silent-ack-slot:is(.is-corner-paw, .is-td-inline) .mine-ack-pop,\n:root[data-theme=\"dark\"] .silent-ack-slot.is-receipt-react .mine-ack-pop {\n  background: var(--bg-3);\n  border-color: var(--line-2);\n  color: var(--fg);\n  box-shadow: none;"),
    label + " dark mode .mine-ack-pop must use elevated graphite surface var(--bg-3) + 1px var(--line-2) border + var(--fg) text",
  );
  assert.ok(
    css.includes(".silent-ack-slot.is-td-inline .mine-ack-pop,\n.silent-ack-slot.is-receipt-react .mine-ack-pop {\n  left: calc(100% + 6px);\n  right: auto;"),
    label + " left-aligned inline/receipt slots must symmetrically expand inline to the right",
  );
  assert.ok(
    css.includes(".silent-ack-slot:is(.is-corner-paw, .is-td-inline, .is-receipt-react):not(.is-dismissed-hover) > button.silent-ack:hover ~ .mine-ack-pop {"),
    label + " tooltip hover trigger must bind strictly to button.silent-ack itself (not row or action bar)",
  );
  const hoverIdx = css.indexOf(".silent-ack-slot:is(.is-corner-paw, .is-td-inline, .is-receipt-react):not(.is-dismissed-hover) > button.silent-ack:hover ~ .mine-ack-pop {");
  const hoverBlk = css.slice(hoverIdx, css.indexOf("}", hoverIdx) + 1);
  assert.ok(!hoverBlk.includes("pointer-events: auto"), label + " hover state must keep .mine-ack-pop pointer-events: none for click-through");
  assert.ok(!css.includes(".mine-ack-pop.is-pop-above"), label + " inline-row tooltip must not rely on obsolete downward/upward pop-above flipping");
  assert.ok(css.includes(".silent-ack-slot.is-receipt-react {"), label + " must style .silent-ack-slot.is-receipt-react beside receipt capsules");
  assert.ok(css.includes(".inplace-receipt-row {"), label + " must style .inplace-receipt-row flex wrapper for reacted in-place receipts");
  assert.ok(css.includes("#v-calico .mine > .mine-reply-row {"), label + " must style .mine-reply-row flex wrapper for jump-to-reply + reaction coexistence");
  assert.ok(
    css.includes(".mine > :is(.inplace-receipts, .mine-reply-row) .silent-ack-slot.is-receipt-react .mine-ack-pop {\n  left: auto;\n  right: calc(100% + 6px);"),
    label + " right-aligned .mine-reply-row reactions must expand .mine-ack-pop inline-left",
  );
  assert.ok(
    css.includes("#v-calico .mine > .mine-reply-row:has(> .silent-ack-slot.is-receipt-react:not(.is-dismissed-hover) > button.silent-ack:hover ~ .mine-ack-pop:not(.is-align-left)) > .mine-reply-jump")
      && css.includes("#v-calico .mine:has(> .mine-reply-row > .silent-ack-slot.is-receipt-react:not(.is-dismissed-hover) > button.silent-ack:hover) > .msg-acts")
      && css.includes("#v-calico .mine > .mine-reply-row:has(> .silent-ack-slot.is-receipt-react.is-revealed > .mine-ack-pop:not(.is-align-left)) > .mine-reply-jump {\n  pointer-events: none;"),
    label + " .mine-reply-row reaction hover/reveal must cross-fade overlapped .mine-reply-jump and .msg-acts cleanly without accidental tap-through jumps",
  );
  assert.ok(css.includes(".silent-ack-slot:is(.is-corner-paw, .is-td-inline).has-reaction .silent-ack.is-react-approved,\n.silent-ack-slot.is-receipt-react.has-reaction .silent-ack.is-react-approved {\n  color: var(--ok-muted);"), label + " approved reaction must use distinct semantic accent color");
}

// ─── 2. Behavioral Node VM Regression Suite ───
function createEnv() {
  let fakeNow = 30000;
  let timerSeq = 1;
  const timers = new Map();
  const docListeners = new Map();

  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }
  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
      add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
      remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
      contains: (c) => set.has(c),
      [Symbol.iterator]: () => set.values(),
      toString: () => [...set].join(" "),
    };
  }
  function parseHtmlInto(parent, html) {
    parent.children = [];
    parent._textOnly = "";
    const src = String(html || "");
    const tokRe = /(<\/?[a-zA-Z][a-zA-Z0-9-]*(?:[^>"']|"[^"]*"|'[^']*')*\/?>)|([^<]+)/g;
    const stack = [parent];
    let m;
    while ((m = tokRe.exec(src))) {
      if (m[2] !== undefined) {
        const cur = stack[stack.length - 1];
        if (cur && cur.children.length === 0) cur._textOnly = (cur._textOnly || "") + m[2];
        continue;
      }
      const full = m[1];
      const hm = full.match(/^<(\/?)([a-zA-Z][a-zA-Z0-9-]*)([\s\S]*?)(\/?)>$/);
      if (!hm) continue;
      const isClose = hm[1] === "/";
      const tag = hm[2].toUpperCase();
      const attrStr = hm[3] || "";
      const isSelfClose = hm[4] === "/" || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH" || tag === "ELLIPSE" || tag === "CIRCLE";
      if (isClose) {
        if (stack.length > 1) stack.pop();
        continue;
      }
      const node = makeEl("", tag);
      const attrRe = /([a-zA-Z0-9:-]+)(?:="([^"]*)")?/g;
      let am;
      while ((am = attrRe.exec(attrStr))) {
        node.setAttribute(am[1], am[2] !== undefined ? decodeAttr(am[2]) : "");
      }
      stack[stack.length - 1].appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }
  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim();
      if (!part) continue;
      if (part.includes(">")) {
        const parts = part.split(">").map((s) => s.trim()).filter(Boolean);
        if (parts.length === 2) {
          if (matchesSimple(node, parts[1]) && node.parentElement && matchesSimple(node.parentElement, parts[0])) return true;
          continue;
        }
      }
      if (part.includes(" ")) {
        const tokens = part.split(/\s+/).filter(Boolean);
        if (!matchesSimple(node, tokens[tokens.length - 1])) continue;
        let cur = node.parentElement, ti = tokens.length - 2;
        while (cur && ti >= 0) { if (matchesSimple(cur, tokens[ti])) ti--; cur = cur.parentElement; }
        if (ti < 0) return true;
        continue;
      }
      let ok = true, rest = part.replace(/:hover\b/g, "");
      const attrs = [];
      rest = rest.replace(/\[([^\]]+)\]/g, (_, inner) => { attrs.push(inner); return ""; });
      const idM = rest.match(/#([a-zA-Z0-9_-]+)/);
      if (idM) { if (node.id !== idM[1]) ok = false; rest = rest.replace(idM[0], ""); }
      const clss = rest.match(/\.[a-zA-Z0-9_-]+/g) || [];
      for (const cm of clss) { if (!node.classList?.contains(cm.slice(1))) ok = false; rest = rest.replace(cm, ""); }
      if (rest && rest !== "*" && node.tagName !== rest.toUpperCase()) ok = false;
      for (const am of attrs) {
        const eq = am.indexOf("=");
        if (eq >= 0) {
          const k = am.slice(0, eq).trim();
          const v = am.slice(eq + 1).trim().replace(/^["']|["']$/g, "");
          if (node.getAttribute(k) !== v) ok = false;
        } else if (!node.hasAttribute(am.trim())) ok = false;
      }
      if (ok) return true;
    }
    return false;
  }
  function walk(root, pred) {
    for (const ch of root.children || []) {
      if (pred(ch)) return ch;
      const hit = walk(ch, pred);
      if (hit) return hit;
    }
    return null;
  }
  function collect(root, pred, out = []) {
    for (const ch of root.children || []) {
      if (pred(ch)) out.push(ch);
      collect(ch, pred, out);
    }
    return out;
  }
  function makeEl(id = "", tagName = "DIV") {
    const attrs = new Map(), styles = new Map();
    const el = {
      id, tagName, nodeType: 1, _className: "", _textOnly: "",
      value: "", hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "",
      dataset: {}, children: [], parentElement: null, parentNode: null,
      scrollTop: 0, clientHeight: 760, scrollWidth: 600, clientWidth: 600, offsetWidth: 600,
      style: {
        transform: "", opacity: "", transition: "", overflowAnchor: "", willChange: "", width: "", height: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get childNodes() { return el.children; },
      get offsetHeight() { return 40; },
      get scrollHeight() { return Math.max(el.clientHeight, (el.children.length || 1) * 80); },
      get isConnected() { return true; },
      get firstElementChild() { return el.children[0] || null; },
      get firstChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get nextElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const idx = p.children.indexOf(el);
        return idx >= 0 ? (p.children[idx + 1] || null) : null;
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get textContent() {
        if (el.children.length) return el.children.map((c) => c.textContent).join("");
        return el._textOnly || "";
      },
      set textContent(v) { el.children = []; el._textOnly = String(v ?? ""); },
      get innerHTML() {
        if (el.children.length) return el.children.map((c) => c.outerHTML).join("");
        return el._textOnly || "";
      },
      set innerHTML(v) { parseHtmlInto(el, v); },
      get outerHTML() {
        const escA = (s) => String(s || "").replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
        const tag = el.tagName.toLowerCase();
        const parts = [];
        if (el.id) parts.push('id="' + escA(el.id) + '"');
        if (el._className) parts.push('class="' + escA(el._className) + '"');
        for (const [k, v] of attrs.entries()) {
          if (k === "id" || k === "class") continue;
          parts.push(k + '="' + escA(v) + '"');
        }
        return (parts.length ? "<" + tag + " " + parts.join(" ") + ">" : "<" + tag + ">") + el.innerHTML + "</" + tag + ">";
      },
      get content() {
        if (el.tagName === "TEMPLATE") return { children: el.children, childNodes: el.children, get firstElementChild() { return el.children[0] || null; } };
        return el._metaContent || "";
      },
      set content(v) { el._metaContent = String(v ?? ""); },
      setAttribute(k, v) {
        const val = String(v ?? "");
        attrs.set(k, val);
        if (k === "id") el.id = val;
        else if (k === "class") el.classList._setFromString(val);
        else if (k === "title") el.title = val;
        else if (k === "hidden") el.hidden = true;
        else if (k === "disabled") el.disabled = true;
        else if (k.startsWith("data-")) {
          const prop = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[prop] = val;
        }
      },
      getAttribute(k) {
        if (k === "class") return el._className;
        if (k === "title") return el.title || attrs.get("title") || null;
        if (k.startsWith("data-")) {
          const prop = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (prop in el.dataset) return String(el.dataset[prop]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) { return k === "hidden" ? !!el.hidden : (k === "disabled" ? !!el.disabled : attrs.has(k)); },
      removeAttribute(k) {
        attrs.delete(k);
        if (k === "hidden") el.hidden = false;
        if (k === "disabled") el.disabled = false;
        if (k.startsWith("data-")) {
          const prop = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          delete el.dataset[prop];
        }
      },
      appendChild(ch) {
        if (!ch) return ch;
        if (ch.tagName === "FRAGMENT") {
          for (const sub of [...ch.children]) el.appendChild(sub);
          return ch;
        }
        if (ch.parentElement) ch.parentElement.removeChild(ch);
        ch.parentElement = el; ch.parentNode = el; el.children.push(ch); return ch;
      },
      insertBefore(ch, ref) {
        if (!ch) return ch;
        if (ch.tagName === "FRAGMENT") {
          for (const sub of [...ch.children]) el.insertBefore(sub, ref);
          return ch;
        }
        if (ch.parentElement) ch.parentElement.removeChild(ch);
        const idx = ref ? el.children.indexOf(ref) : -1;
        ch.parentElement = el; ch.parentNode = el;
        if (idx >= 0) el.children.splice(idx, 0, ch);
        else el.children.push(ch);
        return ch;
      },
      replaceChild(ch, old) {
        const idx = el.children.indexOf(old);
        if (idx < 0) return el.appendChild(ch);
        if (ch.parentElement) ch.parentElement.removeChild(ch);
        old.parentElement = null; old.parentNode = null;
        ch.parentElement = el; ch.parentNode = el;
        el.children[idx] = ch;
        return old;
      },
      replaceChildren(...ns) {
        for (const c of el.children) { c.parentElement = null; c.parentNode = null; }
        el.children = [];
        for (const n of ns) if (n && typeof n === "object") el.appendChild(n);
      },
      removeChild(ch) {
        const idx = el.children.indexOf(ch);
        if (idx >= 0) { el.children.splice(idx, 1); ch.parentElement = null; ch.parentNode = null; }
        return ch;
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      prepend(...ns) { for (let i = ns.length - 1; i >= 0; i--) if (ns[i] && typeof ns[i] === "object") el.insertBefore(ns[i], el.children[0] || null); },
      after() {},
      before() {},
      contains(other) { let cur = other; while (cur) { if (cur === el) return true; cur = cur.parentElement; } return false; },
      querySelector(sel) {
        if (sel.startsWith(":scope >")) {
          const subs = sel.split(",").map((p) => p.trim().replace(/^:scope\s*>\s*/, "")).filter(Boolean);
          return el.children.find((ch) => subs.some((s) => matchesSimple(ch, s))) || null;
        }
        return walk(el, (n) => matchesSimple(n, sel));
      },
      querySelectorAll(sel) {
        if (sel.startsWith(":scope >")) {
          const subs = sel.split(",").map((p) => p.trim().replace(/^:scope\s*>\s*/, "")).filter(Boolean);
          return el.children.filter((ch) => subs.some((s) => matchesSimple(ch, s)));
        }
        return collect(el, (n) => matchesSimple(n, sel));
      },
      closest(sel) {
        let cur = el;
        while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; }
        return null;
      },
      matches(sel) { return matchesSimple(el, sel); },
      addEventListener() {}, removeEventListener() {}, focus() {}, blur() {},
      getBoundingClientRect: () => ({ left: 100, right: 560, top: 100, bottom: 140, width: 460, height: 40 }),
      getAnimations: () => [],
    };
    el.classList = makeClassList(el);
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : sel;
      const tag = sel.includes("input") ? "TEXTAREA" : "DIV";
      els.set(sel, makeEl(id, tag));
    }
    return els.get(sel);
  };
  const body = makeEl("body", "BODY");
  const htmlEl = makeEl("html", "HTML");
  htmlEl.appendChild(body);
  const vCalico = getEl("#v-calico");
  const scroller = makeEl("super-scroller", "DIV");
  const superThread = getEl("#super-thread");
  const superWorking = getEl("#super-working");
  superWorking.hidden = true;
  scroller.appendChild(superThread);
  scroller.appendChild(superWorking);
  vCalico.appendChild(scroller);
  body.appendChild(vCalico);

  const threadDrawer = getEl("#thread-drawer");
  const tdBody = getEl("#td-body");
  const tdList = getEl("#td-list");
  tdBody.appendChild(tdList);
  threadDrawer.appendChild(tdBody);
  body.appendChild(threadDrawer);

  const noop = () => {};
  const ctx = {
    console, Math, Date, JSON, Object, Array, String, Number, Boolean, RegExp, Map, Set, WeakMap, WeakSet, Promise, Error, Symbol,
    parseInt, parseFloat, isNaN, isFinite, encodeURIComponent, decodeURIComponent,
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, due: fakeNow + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0, clearInterval: noop,
    requestAnimationFrame: (fn) => { fn(fakeNow); return 1; },
    cancelAnimationFrame: noop,
    queueMicrotask: (fn) => fn(),
    performance: { now: () => fakeNow },
    innerWidth: 1280, innerHeight: 860, devicePixelRatio: 2,
    visualViewport: { height: 860, width: 1280, offsetTop: 0, scale: 1, addEventListener: noop, removeEventListener: noop },
    navigator: { userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15", platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", protocol: "http:", host: "127.0.0.1:7788" },
    history: { state: {}, replaceState: noop, pushState: noop },
    localStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    sessionStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    matchMedia: () => ({ matches: false, addEventListener: noop }),
    CSS: { escape: (s) => String(s), supports: () => true },
    URL, URLSearchParams,
    Event: class { constructor(t) { this.type = t; } },
    HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    getComputedStyle: () => ({ opacity: "1", getPropertyValue: () => "" }),
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => "{}" }),
    addEventListener: noop, removeEventListener: noop, dispatchEvent: noop,
    document: {
      documentElement: htmlEl,
      head: makeEl("head", "HEAD"),
      body,
      activeElement: null, hidden: false, visibilityState: "visible",
      querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
      querySelectorAll: (sel) => collect(body, (n) => matchesSimple(n, sel)),
      getElementById: (id) => getEl("#" + id),
      createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
      createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
      addEventListener: (type, fn) => {
        if (!docListeners.has(type)) docListeners.set(type, []);
        docListeners.get(type).push(fn);
      },
      removeEventListener: noop,
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInNewContext(cacheSrc, ctx, { filename: "web/cache.js" });
  const marker = "  boot();\n})();";
  const expose = [
    "  globalThis.__rx = {",
    "    applyLiveSuper, renderSuper, openThreadDrawer, syncThreadDrawer,",
    "    setView: (v) => { view = v; },",
    "  };",
    "})();",
  ].join("\n");
  vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
  vm.runInNewContext(threadSrc, ctx, { filename: "web/app-thread.js" });

  const advance = (ms) => {
    const target = fakeNow + ms;
    while (true) {
      let nextId = null, nextItem = null;
      for (const [id, item] of timers.entries()) {
        if (item.due <= target && (!nextItem || item.due < nextItem.due)) { nextId = id; nextItem = item; }
      }
      if (!nextItem) break;
      fakeNow = nextItem.due;
      timers.delete(nextId);
      nextItem.fn();
    }
    fakeNow = target;
  };
  const emitDoc = (type, ev) => {
    for (const fn of docListeners.get(type) || []) fn(ev);
  };
  const clickEl = (target) => emitDoc("click", { target, preventDefault() {}, stopPropagation() {} });
  const keydown = (key) => emitDoc("keydown", { key, isComposing: false, keyCode: 0, preventDefault() {}, stopPropagation() {} });
  return { T: ctx.__rx, ctx, getEl, advance, clickEl, keydown, emitDoc };
}

// Case 1: Pure silent_ack renders unified slot with data-reaction="ack" & single paw + ask-reply.
{
  const E = createEnv();
  E.T.setView("calico");
  const box = E.getEl("#super-thread");
  const e1 = { id: "e1", role: "user", text: "好的不用回", silent_ack: true, at: "2026-12-07T10:00:00Z" };
  E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: [e1], workers: [], pending: [], pinned: [] });
  const slot = box.querySelector(".mine .mine-bubble-row .silent-ack-slot.is-corner-paw");
  assert.ok(slot, "pure silent_ack uses unified corner paw slot");
  assert.equal(slot.getAttribute("data-msg-state"), "silent_ack");
  assert.equal(slot.getAttribute("data-reaction"), "ack");
  assert.equal(slot.querySelectorAll("button.silent-ack").length, 1, "exactly one stamp button");
  assert.ok(slot.querySelector("svg.ack-paw"), "uses monochrome paw SVG");
  assert.equal(slot.querySelector(".ack-reveal-txt").textContent, "已记下");
  assert.ok(slot.querySelector(".ack-ask-btn"), "retains 让它回一句 action");
}

// Case 2: Explicit reaction without silent_ack + live in-place switch (watching -> approved -> cleared) + EN i18n + Escape dismiss.
{
  const E = createEnv();
  E.T.setView("calico");
  const box = E.getEl("#super-thread");
  const e1 = {
    id: "e1", role: "user", text: "顺手查下定时任务",
    reactions: [{ kind: "watching", by: "calico", note: "正在排查 · 已转给 Worker" }],
    at: "2026-12-07T10:00:00Z",
  };
  E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: [e1], workers: [], pending: [], pinned: [] });
  const mine0 = box.querySelector(".mine");
  const bubble0 = mine0.querySelector(".msg.user");
  const slot0 = mine0.querySelector(".silent-ack-slot.is-corner-paw.has-reaction");
  assert.ok(slot0, "explicit reaction mounts inside unified .silent-ack-slot.is-corner-paw.has-reaction");
  assert.equal(slot0.getAttribute("data-msg-state"), "reaction");
  assert.equal(slot0.getAttribute("data-reaction"), "watching");
  assert.equal(slot0.querySelectorAll("button.silent-ack").length, 1);
  assert.ok(slot0.querySelector("svg.react-svg"), "renders hand-drawn monochrome SVG");
  assert.equal(slot0.querySelector("svg.ack-paw"), null, "no duplicate paw SVG");
  assert.equal(slot0.querySelector(".ack-reveal-txt").textContent, "正在排查 · 已转给 Worker");
  assert.equal(slot0.querySelector(".ack-ask-btn"), null, "no ask-reply button when silent_ack is false");

  // Tap reveals popover, Escape dismisses cleanly.
  const stampBtn = slot0.querySelector("button.silent-ack");
  E.clickEl(stampBtn);
  assert.equal(stampBtn.classList.contains("is-revealed"), true);
  assert.equal(slot0.classList.contains("is-revealed"), true);
  assert.equal(stampBtn.getAttribute("aria-expanded"), "true");
  E.keydown("Escape");
  assert.equal(stampBtn.classList.contains("is-revealed"), false, "Escape dismisses revealed reaction popover");
  assert.equal(stampBtn.getAttribute("aria-expanded"), "false");

  // Live switch watching -> approved preserves exact .mine and .msg.user DOM nodes in-place!
  const e1Approved = { ...e1, reactions: [{ kind: "approved", by: "calico" }] };
  E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: [e1Approved], workers: [], pending: [], pinned: [] });
  assert.equal(box.querySelector(".mine"), mine0, ".mine preserved in-place across reaction switch");
  assert.equal(mine0.querySelector(".msg.user"), bubble0, ".msg.user preserved in-place");
  const slotApproved = mine0.querySelector(".silent-ack-slot.is-corner-paw.has-reaction");
  assert.equal(slotApproved.getAttribute("data-reaction"), "approved");
  assert.equal(slotApproved.querySelector(".ack-reveal-txt").textContent, "通过 · 赞");

  // Switch to EN -> default semantic copy updates cleanly.
  E.ctx.CalicoI18n.setLang("en");
  E.T.renderSuper({ force: true });
  assert.equal(box.querySelector(".mine .ack-reveal-txt").textContent, "Approved");
  E.ctx.CalicoI18n.setLang("zh");
  E.T.renderSuper({ force: true });
  const mineZh = box.querySelector(".mine");

  // Clear reaction -> slot fades/removes cleanly without tearing down .mine.
  const e1Cleared = { ...e1, reactions: [] };
  E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: [e1Cleared], workers: [], pending: [], pinned: [] });
  assert.equal(box.querySelector(".mine"), mineZh, ".mine preserved when reaction cleared");
  assert.equal(mineZh.querySelector(".silent-ack-slot"), null, "corner slot removed when reaction cleared");
}

// Case 3: Coexistence (silent_ack: true + explicit reaction) MUST unify into ONE single stamp (zero dual-badge overlap) + #super-working flash sync.
{
  const E = createEnv();
  E.T.setView("calico");
  const box = E.getEl("#super-thread");
  const wk = E.getEl("#super-working");

  const e1 = { id: "e1", role: "user", text: "记一下明早评审会", at: "2026-12-07T10:00:00Z" };
  E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: [e1], workers: [], pending: [], pinned: [] });
  E.T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "chat" }, entries: [e1], workers: [], pending: [], pinned: [] });
  E.advance(200);

  // Calico stamps "watching" and settles silently (silent_ack: true + reactions: [watching])!
  const e1Both = {
    ...e1,
    silent_ack: true,
    reactions: [{ kind: "watching", by: "calico", note: "在盯 · 明早 09:45 提醒" }],
  };
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle", silent_ack: { seq: 1, entries: ["e1"], at: "2026-12-07T10:00:05Z" } },
    entries: [e1Both],
    workers: [], pending: [], pinned: [],
  });

  // Bottom-left #super-working flash uses matching monochrome reaction SVG & note!
  assert.equal(wk.hidden, false, "#super-working shows brief reaction flash");
  assert.ok(wk.querySelector(".wk-wrap .react-svg"), "#super-working renders matching reaction SVG");
  assert.equal(wk.querySelector(".wk-t").textContent, "在盯 · 明早 09:45 提醒");

  // User bubble bottom-right slot MUST have strictly ONE stamp (no second silent_ack paw!) AND keep 让它回一句.
  const slot = box.querySelector(".mine .silent-ack-slot.is-corner-paw");
  assert.ok(slot && slot.classList.contains("has-reaction") && slot.classList.contains("has-ask-reply"));
  assert.equal(slot.getAttribute("data-msg-state"), "silent_ack");
  assert.equal(slot.getAttribute("data-reaction"), "watching");
  assert.equal(slot.querySelectorAll("button.silent-ack").length, 1, "coexisting silent_ack + watching MUST NOT render two badges");
  assert.equal(slot.querySelector("svg.ack-paw"), null, "explicit watching replaces implicit paw with zero overlap");
  assert.ok(slot.querySelector("svg.react-svg"), "explicit watching SVG rendered");
  assert.equal(slot.querySelector(".ack-reveal-txt").textContent, "在盯 · 明早 09:45 提醒");
  assert.ok(slot.querySelector(".ack-ask-btn"), "coexisting silent_ack preserves 让它回一句 escape hatch");

  // Legacy "noted" data renders gracefully degraded onto unified single "ack" paw!
  const e1LegacyNoted = {
    ...e1,
    silent_ack: true,
    reactions: [{ kind: "noted", by: "calico", note: "已记下 · 旧数据" }],
  };
  E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: [e1LegacyNoted], workers: [], pending: [], pinned: [] });
  const slotLegacy = box.querySelector(".mine .silent-ack-slot.is-corner-paw");
  assert.equal(slotLegacy.getAttribute("data-reaction"), "ack", "legacy noted degrades to ack on render");
  assert.equal(slotLegacy.querySelectorAll("button.silent-ack").length, 1, "legacy noted + silent_ack renders strictly ONE paw");
  assert.equal(slotLegacy.querySelectorAll("svg.ack-paw").length, 1, "legacy noted degrades onto monochrome paw SVG");
  assert.equal(slotLegacy.querySelector(".ack-reveal-txt").textContent, "已记下 · 旧数据");
  assert.ok(slotLegacy.querySelector(".ack-ask-btn"));

  // Also test silent_ack: true + explicit ack: STILL strictly ONE paw!
  const e1AckBoth = {
    ...e1,
    silent_ack: true,
    reactions: [{ kind: "ack", by: "calico", note: "收到 · 已接手推进" }],
  };
  E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: [e1AckBoth], workers: [], pending: [], pinned: [] });
  const slotAck = box.querySelector(".mine .silent-ack-slot.is-corner-paw");
  assert.equal(slotAck.querySelectorAll("button.silent-ack").length, 1, "silent_ack + explicit ack MUST NOT render two paws");
  assert.equal(slotAck.querySelectorAll("svg.ack-paw").length, 1, "single unified paw SVG");
  assert.equal(slotAck.querySelector(".ack-reveal-txt").textContent, "收到 · 已接手推进");
  assert.ok(slotAck.querySelector(".ack-ask-btn"));
}

// Case 4: Cache compaction preserves valid reactions, degrades legacy "noted" -> "ack", and drops invalid/emoji entries.
{
  const E = createEnv();
  const compact = E.ctx.__calicoCache.compactPayload({
    router: { alive: true, status: "idle" },
    entries: [{
      id: "e1", role: "user", text: "hi", silent_ack: true, at: "2026-12-07T10:00:00Z",
      reactions: [
        { kind: "👍", by: "calico" },
        { kind: "noted", by: "calico", note: "旧记下", at: "2026-12-07T10:00:02Z" },
        { kind: "watching", by: "calico", note: "dup actor ignored" },
        { kind: "approved", by: "you" },
      ],
    }],
    workers: [], pending: [], pinned: [],
  }, { ok: true, machines: [], agents: [], shells: [] });
  const saved = compact.sup.entries[0];
  assert.equal(saved.silent_ack, true);
  assert.equal(saved.reactions.length, 2, "cache keeps deduplicated valid reactions");
  assert.equal(saved.reactions[0].kind, "ack", "cache degrades legacy noted to ack");
  assert.equal(saved.reactions[0].note, "旧记下");
  assert.equal(saved.reactions[1].kind, "approved");
  assert.equal(saved.reactions[1].by, "you");
}

// Case 5: Topic drawer (.td-node) renders unified .is-td-inline.has-reaction slot and patches in-place.
{
  const E = createEnv();
  E.T.setView("calico");
  const u1 = {
    id: "e1", role: "user", text: "整理一下需求", topic: "轻表态",
    silent_ack: true,
    reactions: [{ kind: "watching", by: "calico", note: "正在排查" }],
    at: "2026-12-07T10:00:00Z",
  };
  const c1 = { id: "e2", role: "calico", text: "补充进展", topic: "轻表态", re: { entry: "e1", who: "你", text: "整理一下需求" }, at: "2026-12-07T10:01:00Z" };
  E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: [u1, c1], workers: [], pending: [], pinned: [] });
  E.T.openThreadDrawer("e1");
  const tdList = E.getEl("#td-list");
  const tdSlot = tdList.querySelector(".td-node[data-entry-id='e1'] .td-node-top .silent-ack-slot.is-td-inline.has-reaction");
  assert.ok(tdSlot, "topic drawer renders unified .is-td-inline.has-reaction slot");
  assert.equal(tdSlot.getAttribute("data-reaction"), "watching");
  assert.equal(tdSlot.querySelectorAll("button.silent-ack").length, 1, "topic drawer renders single unified stamp");
  assert.equal(tdSlot.querySelector(".ack-reveal-txt").textContent, "正在排查");
}

// Case 6: Collapsed receipts ("已选：..." decision pick, in-place custom decision reply, and "已回复：..." quoted reply) render trailing .is-receipt-react stamps with tap/Escape popover and live in-place patching.
{
  const E = createEnv();
  E.T.setView("calico");
  const box = E.getEl("#super-thread");

  const decPicked = {
    id: "d1", role: "calico", text: "是否立即执行方案 A？",
    options: ["立即执行", "稍后再说"],
    pick: { state: "picked", text: "立即执行", at: "2026-12-08T00:25:00Z" },
    reactions: [{ kind: "approved", by: "calico", note: "已拍板开干" }],
    at: "2026-12-08T00:24:00Z",
  };
  const decCustom = {
    id: "d2", role: "calico", text: "配色要哪一版？",
    options: ["墨黑", "深灰"],
    pick: { state: "custom", text: "反色高对比更稳", in_place: true, at: "2026-12-08T00:26:00Z" },
    at: "2026-12-08T00:25:30Z",
  };
  const decCustomReply = {
    id: "u_d2", role: "user", text: "反色高对比更稳",
    in_place: true,
    re: { entry: "d2", who: "Calico", text: decCustom.text },
    reactions: [{ kind: "watching", by: "calico", note: "正在按反色微浮标打磨" }],
    at: "2026-12-08T00:26:00Z",
  };
  const plainCalico = {
    id: "c1", role: "calico", text: "这是普通汇报。", at: "2026-12-08T00:26:30Z",
  };
  const inPlaceQuoted = {
    id: "u_c1", role: "user", text: "这个》",
    in_place: true,
    re: { entry: "c1", who: "Calico", text: plainCalico.text },
    reactions: [{ kind: "watching", by: "calico", note: "看到了，正在补回执胶囊表态" }],
    at: "2026-12-08T00:26:45Z",
  };
  const plainUser = {
    id: "u1", role: "user", text: "主会话里我的消息", at: "2026-12-08T00:27:00Z",
  };
  // Separating rows keep both in-place replies non-adjacent (adjacent ones read as plain bubbles).
  const sepC = { id: "c1s", role: "calico", text: "中间插一条进度。", at: "2026-12-08T00:26:40Z" };
  const sepU = { id: "c2s", role: "calico", text: "再插一条进度。", at: "2026-12-08T00:27:05Z" };
  const inPlaceOnUser = {
    id: "u_u1", role: "user", text: "顺手补一条",
    in_place: true,
    re: { entry: "u1", who: "你", text: plainUser.text },
    reactions: [{ kind: "ack", by: "calico", note: "收到补充" }],
    at: "2026-12-08T00:27:10Z",
  };

  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [decPicked, decCustom, decCustomReply, plainCalico, sepC, inPlaceQuoted, plainUser, sepU, inPlaceOnUser],
    workers: [], pending: [], pinned: [],
  });

  // 6a) Decision picked ("已选：立即执行") renders .reply-receipt-wrap.has-reaction + trailing .is-receipt-react
  const d1Msg = box.querySelector('.msg.assistant[data-id="d1"]');
  const d1Wrap = d1Msg?.querySelector(".reply-receipt-wrap.has-reaction");
  const d1Details = d1Wrap?.querySelector("details.reply-receipt");
  const d1Slot = d1Wrap?.querySelector(".silent-ack-slot.is-receipt-react.has-reaction");
  assert.ok(d1Wrap && d1Details && d1Slot, "picked decision card with reaction wraps details + trailing .is-receipt-react slot");
  assert.equal(d1Slot.getAttribute("data-reaction"), "approved");
  assert.equal(d1Slot.querySelector(".ack-reveal-txt")?.textContent, "已拍板开干");
  assert.equal(d1Details.querySelectorAll(".rr-ico").length, 1, "original green leading paw inside summary stays intact");
  assert.equal(d1Slot.querySelector("button.silent-ack")?.getAttribute("title"), null, "explicit reaction omits native title to avoid duplicate tooltip");

  // Tap reveals popover, Escape dismisses cleanly
  const d1Btn = d1Slot.querySelector("button.silent-ack");
  E.clickEl(d1Btn);
  assert.equal(d1Slot.classList.contains("is-revealed"), true, "tapping receipt reaction reveals popover");
  assert.equal(d1Btn.getAttribute("aria-expanded"), "true");
  E.keydown("Escape");
  assert.equal(d1Slot.classList.contains("is-revealed"), false, "Escape dismisses receipt reaction popover");
  assert.equal(d1Btn.getAttribute("aria-expanded"), "false");

  // 6b) Decision in-place custom reply pulls reaction from hidden user entry u_d2 onto d2 receipt capsule!
  const d2Wrap = box.querySelector('.msg.assistant[data-id="d2"] .reply-receipt-wrap.has-reaction');
  const d2Slot = d2Wrap?.querySelector(".silent-ack-slot.is-receipt-react.has-reaction");
  assert.ok(d2Slot, "in-place custom decision receipt surfaces reaction from hidden user entry");
  assert.equal(d2Slot.getAttribute("data-reaction"), "watching");
  assert.equal(d2Slot.querySelector(".ack-reveal-txt")?.textContent, "正在按反色微浮标打磨");

  // 6c) Collapsed quoted reply ("已回复：这个》") renders .inplace-receipt-row.has-reaction with sibling .is-receipt-react (ZERO nested button inside button.inplace-receipt!)
  const c1Msg = box.querySelector('.msg.assistant[data-id="c1"]');
  const c1Row = c1Msg?.querySelector(".inplace-receipts .inplace-receipt-row.has-reaction");
  const c1Btn = c1Row?.querySelector("button.inplace-receipt[data-focus-msg='u_c1']");
  const c1Slot = c1Row?.querySelector(".silent-ack-slot.is-receipt-react.has-reaction");
  assert.ok(c1Row && c1Btn && c1Slot, "reacted in-place quoted reply wraps button + sibling .is-receipt-react slot");
  assert.equal(c1Btn.querySelector("button"), null, "button.inplace-receipt must never contain nested button");
  assert.equal(c1Slot.getAttribute("data-reaction"), "watching");
  assert.equal(c1Slot.querySelector(".ack-reveal-txt")?.textContent, "看到了，正在补回执胶囊表态");

  // 6d) Collapsed quoted reply under user message (.mine) also renders .inplace-receipt-row.has-reaction
  const u1Mine = box.querySelector('.msg.user[data-id="u1"]')?.closest(".mine");
  const u1Row = u1Mine?.querySelector(".inplace-receipts .inplace-receipt-row.has-reaction");
  const u1Slot = u1Row?.querySelector(".silent-ack-slot.is-receipt-react.has-reaction");
  assert.ok(u1Row && u1Slot, "user-anchored in-place receipt renders trailing reaction");
  assert.equal(u1Slot.getAttribute("data-reaction"), "ack");
  assert.equal(u1Slot.querySelector(".ack-reveal-txt")?.textContent, "收到补充");

  // 6e) Live SSE update on d1 (approved -> watching) and u_c1 (watching -> approved) patches cleanly in-place preserving <details> and button.inplace-receipt nodes!
  d1Details.open = true;
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [
      { ...decPicked, reactions: [{ kind: "watching", by: "calico", note: "跟进中" }] },
      decCustom, decCustomReply, plainCalico, sepC,
      { ...inPlaceQuoted, reactions: [{ kind: "approved", by: "calico", note: "已搞定" }] },
      plainUser, sepU, inPlaceOnUser,
    ],
    workers: [], pending: [], pinned: [],
  });
  const d1DetailsAfter = box.querySelector('.msg.assistant[data-id="d1"] details.reply-receipt');
  assert.equal(d1DetailsAfter, d1Details, "live reaction switch on decision receipt preserves exact <details> node");
  assert.equal(d1DetailsAfter.open, true, "live reaction switch preserves <details open> state");
  assert.equal(box.querySelector('.msg.assistant[data-id="d1"] .silent-ack-slot.is-receipt-react')?.getAttribute("data-reaction"), "watching");
  assert.equal(box.querySelector('.msg.assistant[data-id="d1"] .silent-ack-slot.is-receipt-react .ack-reveal-txt')?.textContent, "跟进中");
  const c1BtnAfter = box.querySelector('.msg.assistant[data-id="c1"] button.inplace-receipt[data-focus-msg="u_c1"]');
  assert.equal(c1BtnAfter, c1Btn, "live reaction switch on in-place receipt preserves exact button.inplace-receipt node");
  assert.equal(box.querySelector('.msg.assistant[data-id="c1"] .silent-ack-slot.is-receipt-react')?.getAttribute("data-reaction"), "approved");
  assert.equal(box.querySelector('.msg.assistant[data-id="c1"] .silent-ack-slot.is-receipt-react .ack-reveal-txt')?.textContent, "已搞定");

  // 6f) Clearing reaction restores bare details.reply-receipt (with open preserved!) and bare button.inplace-receipt
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [
      { ...decPicked, reactions: [] },
      decCustom, decCustomReply, plainCalico, sepC,
      { ...inPlaceQuoted, reactions: [] },
      plainUser, sepU, inPlaceOnUser,
    ],
    workers: [], pending: [], pinned: [],
  });
  assert.equal(box.querySelector('.msg.assistant[data-id="d1"] .reply-receipt-wrap'), null, "cleared decision reaction unwraps back to bare details.reply-receipt");
  assert.equal(box.querySelector('.msg.assistant[data-id="d1"] details.reply-receipt')?.open, true, "unwrapping preserves details.open");
  assert.equal(box.querySelector('.msg.assistant[data-id="c1"] .inplace-receipt-row'), null, "cleared in-place reaction unwraps back to bare button.inplace-receipt");
  assert.ok(box.querySelector('.msg.assistant[data-id="c1"] .inplace-receipts .inplace-threadlet > button.inplace-receipt[data-focus-msg="u_c1"]'), "bare button.inplace-receipt remains intact");
}

// Case 7: Inline-left/right narrow-screen alignment (375px clamp, left receipt flip) and outside pointerdown dismissal.
{
  const E = createEnv();
  E.T.setView("calico");
  const box = E.getEl("#super-thread");
  const u1 = {
    id: "u_m1", role: "user", text: "到时候先看看",
    reactions: [{ kind: "watching", by: "calico", note: "收到，继续盯着；跑完先汇总给你看再定交付" }],
    at: "2026-12-08T00:30:00Z",
  };
  const d1 = {
    id: "d_m1", role: "calico", text: "是否继续？",
    options: ["继续", "暂停"],
    pick: { state: "picked", text: "继续", at: "2026-12-08T00:30:10Z" },
    reactions: [{ kind: "approved", by: "calico", note: "已拍板继续推进" }],
    at: "2026-12-08T00:30:05Z",
  };
  E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: [u1, d1], workers: [], pending: [], pinned: [] });

  // Simulate 375px mobile viewport
  E.ctx.window.innerWidth = 375;
  const vCalico = E.getEl("#v-calico");
  if (vCalico) vCalico.getBoundingClientRect = () => ({ left: 0, right: E.ctx.window.innerWidth, top: 0, bottom: 812, width: E.ctx.window.innerWidth, height: 812 });
  if (box.parentElement) box.parentElement.getBoundingClientRect = () => ({ left: 0, right: E.ctx.window.innerWidth, top: 0, bottom: 812, width: E.ctx.window.innerWidth, height: 812 });
  const uSlot = box.querySelector('.mine .silent-ack-slot.is-corner-paw.has-reaction');
  const uBtn = uSlot.querySelector("button.silent-ack");
  const uPop = uSlot.querySelector(".mine-ack-pop");
  uSlot.getBoundingClientRect = () => ({ left: 341, right: 355, top: 200, bottom: 214, width: 14, height: 14 });
  uPop.offsetWidth = 252;
  uPop.scrollWidth = 252;
  E.clickEl(uBtn);
  assert.equal(uSlot.classList.contains("is-revealed"), true, "mobile tap reveals inline-left tooltip");
  assert.equal(uPop.classList.contains("is-align-left"), false, "375px right-aligned bubble stays inline-left");
  assert.equal(uPop.classList.contains("is-pop-above"), false, "inline tooltip never sets is-pop-above");
  assert.equal(uPop.style.getPropertyValue("--ack-pop-max-w"), "327px", "375px mobile clamps --ack-pop-max-w to exact left clearance (327px)");

  // Outside pointerdown on blank area dismisses immediately
  const blankEl = E.getEl("#super-thread");
  E.emitDoc("pointerdown", { target: blankEl, preventDefault() {}, stopPropagation() {} });
  assert.equal(uSlot.classList.contains("is-revealed"), false, "outside pointerdown collapses revealed tooltip");
  assert.equal(uBtn.getAttribute("aria-expanded"), "false");

  // Left-aligned receipt capsule: stays inline-right when room on right, flips inline-left (.is-align-right) when pushed near right edge
  const dSlot = box.querySelector('.msg.assistant[data-id="d_m1"] .silent-ack-slot.is-receipt-react');
  const dBtn = dSlot.querySelector("button.silent-ack");
  const dPop = dSlot.querySelector(".mine-ack-pop");
  dPop.offsetWidth = 180;
  dPop.scrollWidth = 180;
  E.ctx.window.innerWidth = 1280;
  dSlot.getBoundingClientRect = () => ({ left: 420, right: 434, top: 300, bottom: 314, width: 14, height: 14 });
  E.clickEl(dBtn);
  assert.equal(dPop.classList.contains("is-align-right"), false, "left-aligned receipt expands inline-right when right side has room");
  E.clickEl(dBtn); // toggle off
  assert.equal(dSlot.classList.contains("is-revealed"), false, "second click toggles tooltip off");

  E.ctx.window.innerWidth = 375;
  dSlot.getBoundingClientRect = () => ({ left: 320, right: 334, top: 300, bottom: 314, width: 14, height: 14 });
  E.clickEl(dBtn);
  assert.equal(dPop.classList.contains("is-align-right"), true, "wide left-aligned receipt near right edge flips inline-left (.is-align-right)");
  assert.equal(dPop.style.getPropertyValue("--ack-pop-max-w"), "306px", "flipped left-aligned receipt clamps safely to available left width");
}

// Case 8: Cross-floor jump + reaction coexistence on user bubble (375px inline-left tooltip alignment, zero corner-paw overlap, tap/outside-dismiss/Escape).
{
  const E = createEnv();
  E.T.setView("calico");
  const box = E.getEl("#super-thread");
  const t0 = "2026-12-08T01:00:00Z";
  const uJumpReact = {
    id: "u_jr", role: "user", text: "先记一下这个修复点，后面给我看截图",
    reactions: [{ kind: "watching", by: "calico", note: "正在排查并拍 375px 实测截图，稍后发你验收" }],
    at: t0,
  };
  const m1 = { id: "jr_m1", role: "user", text: "插一句 1", at: t0 };
  const m2 = { id: "jr_m2", role: "calico", text: "插一句回复 2", re: { entry: "jr_m1", who: "你", text: m1.text }, at: t0 };
  const m3 = { id: "jr_m3", role: "calico", text: "进度同步 3", at: t0 };
  const cReply = { id: "c_jr", role: "calico", text: "已经修好并通过全量验收。", re: { entry: "u_jr", who: "你", text: uJumpReact.text }, at: t0 };

  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [uJumpReact, m1, m2, m3, cReply],
    workers: [], pending: [], pinned: [],
  });

  const mine = box.querySelector('.msg.user[data-id="u_jr"]')?.closest(".mine");
  assert.ok(mine, "user bubble mounted");
  assert.equal(mine.querySelector(".mine-bubble-row > .silent-ack-slot"), null, "zero absolute .is-corner-paw in .mine-bubble-row when jump+reaction coexist");
  const row = mine.querySelector(":scope > .mine-reply-row.has-reaction");
  assert.ok(row, "renders .mine-reply-row.has-reaction");
  const jump = row.querySelector(":scope > a.mine-reply-jump");
  const slot = row.querySelector(":scope > .silent-ack-slot.is-receipt-react.has-reaction");
  assert.ok(jump && slot, "jump capsule and reaction slot sit side-by-side in .mine-reply-row");
  assert.equal(jump.getAttribute("data-goto"), "c_jr");
  assert.equal(slot.getAttribute("data-reaction"), "watching");

  // 375px mobile inline-left alignment matches right-aligned user bubble (327px clearance)
  E.ctx.window.innerWidth = 375;
  const vCalico = E.getEl("#v-calico");
  if (vCalico) vCalico.getBoundingClientRect = () => ({ left: 0, right: 375, top: 0, bottom: 812, width: 375, height: 812 });
  if (box.parentElement) box.parentElement.getBoundingClientRect = () => ({ left: 0, right: 375, top: 0, bottom: 812, width: 375, height: 812 });
  const btn = slot.querySelector("button.silent-ack");
  const pop = slot.querySelector(".mine-ack-pop");
  slot.getBoundingClientRect = () => ({ left: 341, right: 355, top: 240, bottom: 254, width: 14, height: 14 });
  pop.offsetWidth = 260;
  pop.scrollWidth = 260;
  E.clickEl(btn);
  assert.equal(slot.classList.contains("is-revealed"), true, "tapping .mine-reply-row reaction reveals tooltip");
  assert.equal(pop.classList.contains("is-align-left"), false, ".mine-reply-row reaction expands inline-left on 375px mobile");
  assert.equal(pop.style.getPropertyValue("--ack-pop-max-w"), "327px", ".mine-reply-row tooltip clamps to exact 327px left clearance on 375px mobile");

  // Outside pointerdown dismisses cleanly
  E.emitDoc("pointerdown", { target: box, preventDefault() {}, stopPropagation() {} });
  assert.equal(slot.classList.contains("is-revealed"), false, "outside pointerdown collapses .mine-reply-row tooltip");
  assert.equal(btn.getAttribute("aria-expanded"), "false");

  // Re-open and dismiss with Escape
  E.clickEl(btn);
  assert.equal(slot.classList.contains("is-revealed"), true);
  E.keydown("Escape");
  assert.equal(slot.classList.contains("is-revealed"), false, "Escape collapses .mine-reply-row tooltip");
}

console.log("ALL_REACTION_VM_TESTS_OK");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("unified reaction VM test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}

func TestYouStampAndFeedbackCoexistenceAndIndependentRemoval(t *testing.T) {
	t.Parallel()
	sp, db, _ := newPendingTestEnv(t)

	sp.mu.Lock()
	e := sp.addEntryLocked("calico", mainThread, "这是一条可供表态与点赞的回复。", "", "")
	sp.mu.Unlock()
	sp.flush()

	// 1) Human stamps "approved" (by:"you"), then claps +3 -> BOTH must coexist.
	r1, err := sp.ReactEntry(ReactEntryOpts{Target: e.ID, Kind: ReactionApproved, By: ReactionByYou, Note: "拍板通过"})
	if err != nil || !r1.Changed || len(r1.Reactions) != 1 {
		t.Fatalf("initial you stamp failed: res=%+v err=%v", r1, err)
	}
	claps, changed, err := sp.ClapEntry(e.ID, 3, nil)
	if err != nil || !changed || claps != 3 {
		t.Fatalf("ClapEntry(+3) failed: claps=%d changed=%v err=%v", claps, changed, err)
	}
	loaded := loadEntryByID(db, e.ID)
	if loaded == nil || len(loaded.Reactions) != 2 ||
		loaded.Reactions[0].Kind != ReactionApproved || loaded.Reactions[0].By != ReactionByYou || loaded.Reactions[0].Note != "拍板通过" ||
		loaded.Reactions[1].Kind != ReactionClap || loaded.Reactions[1].By != ReactionByYou || loaded.Reactions[1].Count != 3 {
		t.Fatalf("you stamp + clap must coexist: %+v", loaded.Reactions)
	}

	// 2) Switching human feedback to downvote clears clap while keeping human stamp intact.
	dv, clapsAfterDV, changed, err := sp.DownvoteEntry(e.ID, newBool(true))
	if err != nil || !changed || !dv || clapsAfterDV != 0 {
		t.Fatalf("DownvoteEntry(true) failed: dv=%v claps=%d changed=%v err=%v", dv, clapsAfterDV, changed, err)
	}
	loaded = loadEntryByID(db, e.ID)
	if len(loaded.Reactions) != 2 ||
		loaded.Reactions[0].Kind != ReactionApproved || loaded.Reactions[0].By != ReactionByYou ||
		loaded.Reactions[1].Kind != ReactionDownvote || loaded.Reactions[1].By != ReactionByYou {
		t.Fatalf("downvote must preserve you stamp: %+v", loaded.Reactions)
	}

	// 3) Calico stamp + you stamp + you feedback all coexist in deterministic slot order.
	rCalico, err := sp.ReactEntry(ReactEntryOpts{Target: e.ID, Kind: ReactionWatching, By: ReactionByCalico})
	if err != nil || !rCalico.Changed || len(rCalico.Reactions) != 3 {
		t.Fatalf("3-slot coexistence failed: res=%+v err=%v", rCalico, err)
	}
	if rCalico.Reactions[0].By != ReactionByCalico || rCalico.Reactions[0].Kind != ReactionWatching ||
		rCalico.Reactions[1].By != ReactionByYou || rCalico.Reactions[1].Kind != ReactionApproved ||
		rCalico.Reactions[2].By != ReactionByYou || rCalico.Reactions[2].Kind != ReactionDownvote {
		t.Fatalf("unexpected 3-slot ordering: %+v", rCalico.Reactions)
	}

	// 4) Switching you stamp (approved -> ack) preserves calico stamp and you downvote.
	rSwitch, err := sp.ReactEntry(ReactEntryOpts{Target: e.ID, Kind: ReactionAck, By: ReactionByYou})
	if err != nil || !rSwitch.Changed || len(rSwitch.Reactions) != 3 || !rSwitch.Downvoted ||
		rSwitch.Reactions[1].Kind != ReactionAck || rSwitch.Reactions[2].Kind != ReactionDownvote {
		t.Fatalf("switching you stamp clobbered feedback: %+v err=%v", rSwitch, err)
	}

	// 5) Removing downvote leaves both stamps intact.
	dv, _, changed, err = sp.DownvoteEntry(e.ID, newBool(false))
	if err != nil || !changed || dv {
		t.Fatalf("DownvoteEntry(false) failed: dv=%v changed=%v err=%v", dv, changed, err)
	}
	loaded = loadEntryByID(db, e.ID)
	if len(loaded.Reactions) != 2 || loaded.Reactions[0].Kind != ReactionWatching || loaded.Reactions[1].Kind != ReactionAck {
		t.Fatalf("removing downvote must preserve both stamps: %+v", loaded.Reactions)
	}

	// 6) Clap again, then remove you stamp via Remove with empty Kind -> clap stays intact!
	if _, _, err := sp.ClapEntry(e.ID, 2, nil); err != nil {
		t.Fatalf("ClapEntry(+2): %v", err)
	}
	rOff, err := sp.ReactEntry(ReactEntryOpts{Target: e.ID, By: ReactionByYou, Remove: true})
	if err != nil || !rOff.Changed || rOff.Claps != 2 || len(rOff.Reactions) != 2 ||
		rOff.Reactions[0].Kind != ReactionWatching || rOff.Reactions[1].Kind != ReactionClap {
		t.Fatalf("removing you stamp with empty kind must preserve clap: res=%+v err=%v", rOff, err)
	}

	// 7) Legacy Claps field normalization alongside an existing by:"you" stamp preserves both.
	legacy := &Entry{
		ID: "e_legacy", Role: "calico", Thread: mainThread, Text: "legacy",
		Claps:     4,
		Reactions: []EntryReaction{{Kind: ReactionApproved, By: ReactionByYou}},
	}
	normalizeEntryFeedback(legacy)
	if len(legacy.Reactions) != 2 || legacy.Reactions[0].Kind != ReactionApproved || legacy.Reactions[1].Kind != ReactionClap || legacy.Reactions[1].Count != 4 {
		t.Fatalf("normalizeEntryFeedback clobbered you stamp: %+v", legacy.Reactions)
	}
}
