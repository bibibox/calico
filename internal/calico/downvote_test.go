package calico

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func TestEntryDownvoteLosslessMigrationAPIAndSSE(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "herd.db")

	// 1) Simulate a legacy SQLite DB containing historical claps/downvoted columns.
	legacy, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(`
		CREATE TABLE entries (id TEXT PRIMARY KEY, n INTEGER NOT NULL, at INTEGER NOT NULL, thread TEXT NOT NULL, data TEXT NOT NULL, claps INTEGER NOT NULL DEFAULT 0, downvoted INTEGER NOT NULL DEFAULT 0);
		CREATE INDEX entries_thread ON entries(thread, n);
		CREATE INDEX entries_downvoted ON entries(downvoted) WHERE downvoted != 0;
	`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	seedEntries := []*Entry{
		{ID: "e1", Role: "user", Thread: mainThread, Text: "帮我整理今天接口变更", At: now.Add(-10 * time.Minute)},
		{ID: "e2", Role: "calico", Thread: mainThread, Text: "已按模块列出完整接口变更清单。", At: now.Add(-9 * time.Minute)},
		{ID: "e3", Role: "event", Thread: mainThread, Tone: "done", Text: "worker 完成", At: now.Add(-8 * time.Minute)},
		{ID: "e4", Role: "calico", Thread: mainThread, Text: "顺便给你补了一份详细排期。", At: now.Add(-7 * time.Minute)},
	}
	for _, e := range seedEntries {
		b, _ := json.Marshal(e)
		colDown := 0
		if e.ID == "e4" {
			colDown = 1
		}
		if _, err := legacy.Exec(`INSERT INTO entries(id,n,at,thread,data,claps,downvoted) VALUES(?,?,?,?,?,?,?)`,
			e.ID, idNum(e.ID), e.At.Unix(), e.Thread, string(b), 0, colDown); err != nil {
			t.Fatal(err)
		}
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	// 2) Reopen through openDB: lossless migration folds legacy entries.downvoted into canonical Reactions.
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB after legacy schema: %v", err)
	}
	defer db.Close()

	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Entries) != 4 {
		t.Fatalf("loaded %d entries, want 4", len(st.Entries))
	}
	if !st.Entries[3].isDownvoted() || st.Entries[3].Downvoted {
		t.Fatalf("migrated legacy e4 = (isDownvoted=%v, legacyDownvoted=%v, reactions=%+v), want (true, false, [downvote])",
			st.Entries[3].isDownvoted(), st.Entries[3].Downvoted, st.Entries[3].Reactions)
	}
	for _, e := range st.Entries[:3] {
		if e.isDownvoted() {
			t.Fatalf("legacy entry %s isDownvoted = true, want false", e.ID)
		}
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

	// Unauthenticated request rejected.
	if rec := call("POST", "/api/chat/downvote", "", map[string]any{"entry_id": "e2"}); rec.Code != 401 {
		t.Fatalf("unauth POST /api/chat/downvote = %d, want 401", rec.Code)
	}

	// Invalid IDs, user/event entries, missing entry.
	for _, bad := range []map[string]any{
		{},
		{"entry_id": ""},
		{"entry_id": "t12"},
		{"entry_id": "e0"},
		{"entry_id": "e1"}, // user message
		{"entry_id": "e3"}, // event row
	} {
		if rec := call("POST", "/api/chat/downvote", "test-tok", bad); rec.Code != 400 {
			t.Fatalf("POST /api/chat/downvote %v = %d (%s), want 400", bad, rec.Code, rec.Body.String())
		}
	}
	if rec := call("POST", "/api/chat/downvote", "test-tok", map[string]any{"entry_id": "e999"}); rec.Code != 404 {
		t.Fatalf("missing entry POST /api/chat/downvote = %d, want 404", rec.Code)
	}

	// Subscribe to SSE wakeup notifications.
	ch, unsub := sp.subscribe()
	defer unsub()

	type dvResp struct {
		OK        bool   `json:"ok"`
		EntryID   string `json:"entry_id"`
		Downvoted bool   `json:"downvoted"`
		Claps     int    `json:"claps"`
		Changed   bool   `json:"changed"`
	}

	// Toggle on (omitting downvoted => toggle false -> true).
	rec := call("POST", "/api/chat/downvote", "test-tok", map[string]any{"entry_id": "e2"})
	if rec.Code != 200 {
		t.Fatalf("toggle downvote on = %d: %s", rec.Code, rec.Body.String())
	}
	var out dvResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.EntryID != "e2" || !out.Downvoted || out.Claps != 0 || !out.Changed {
		t.Fatalf("toggle on resp = %+v, want downvoted=true changed=true", out)
	}
	select {
	case <-ch:
	default:
		t.Fatal("DownvoteEntry did not wake SSE subscribers on change")
	}

	// Idempotent explicit true => changed=false, must NOT wake SSE.
	rec = call("POST", "/api/chat/downvote", "test-tok", map[string]any{"entry_id": "e2", "downvoted": true})
	if rec.Code != 200 {
		t.Fatalf("idempotent downvote = %d: %s", rec.Code, rec.Body.String())
	}
	out = dvResp{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if !out.OK || !out.Downvoted || out.Changed {
		t.Fatalf("idempotent resp = %+v, want downvoted=true changed=false", out)
	}
	select {
	case <-ch:
		t.Fatal("no-op downvote spuriously woke SSE")
	default:
	}

	// Toggle off via paired browser token.
	code, _ := srv.auths.newCode("browser")
	_, browserTok, err := srv.auths.redeem(code, "browser", "Phone · Safari", "iOS")
	if err != nil {
		t.Fatal(err)
	}
	rec = call("POST", "/api/chat/downvote", browserTok, map[string]any{"entry_id": "e2"})
	if rec.Code != 200 {
		t.Fatalf("toggle downvote off = %d: %s", rec.Code, rec.Body.String())
	}
	out = dvResp{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if !out.OK || out.Downvoted || !out.Changed {
		t.Fatalf("toggle off resp = %+v, want downvoted=false changed=true", out)
	}
	select {
	case <-ch:
	default:
		t.Fatal("toggle off did not wake SSE")
	}

	// Silent clap/downvote compatibility: clap e4=5 -> downvote clears claps; clap again clears downvote.
	if rec := call("POST", "/api/chat/clap", "test-tok", map[string]any{"entry_id": "e4", "claps": 5}); rec.Code != 200 {
		t.Fatalf("seed claps e4 = %d: %s", rec.Code, rec.Body.String())
	}
	select {
	case <-ch:
	default:
	}
	rec = call("POST", "/api/chat/downvote", "test-tok", map[string]any{"entry_id": "e4", "downvoted": true})
	if rec.Code != 200 {
		t.Fatalf("downvote clapped e4 = %d: %s", rec.Code, rec.Body.String())
	}
	out = dvResp{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if !out.Downvoted || out.Claps != 0 || !out.Changed {
		t.Fatalf("downvote clapped e4 resp = %+v, want downvoted=true claps=0 changed=true", out)
	}
	select {
	case <-ch:
	default:
		t.Fatal("downvote on clapped entry did not wake SSE")
	}

	// Clapping a downvoted reply silently clears downvoted without error.
	rec = call("POST", "/api/chat/clap", "test-tok", map[string]any{"entry_id": "e4", "delta": 1})
	if rec.Code != 200 {
		t.Fatalf("clap downvoted e4 = %d: %s", rec.Code, rec.Body.String())
	}
	select {
	case <-ch:
	default:
	}
	if loaded := loadEntryByID(db, "e4"); loaded == nil || loaded.clapCount() != 1 || loaded.isDownvoted() {
		t.Fatalf("after clapping downvoted e4: loaded = %+v, want clapCount=1 downvoted=false", loaded)
	}

	// Set e4 back to downvoted=true via unified /api/super/react to verify GET /api/super + reload persistence.
	if rec := call("POST", "/api/super/react", "test-tok", map[string]any{"entry_id": "e4", "kind": "downvote", "by": "you"}); rec.Code != 200 {
		t.Fatalf("re-downvote e4 via /api/super/react = %d: %s", rec.Code, rec.Body.String())
	}

	// Zero-token invariant: downvoting MUST NEVER create triggers, wake router, or queue notifications.
	sp.mu.Lock()
	if len(sp.st.Triggers) != 0 {
		t.Fatalf("downvote created %d triggers, want 0", len(sp.st.Triggers))
	}
	if !sp.routerAskedAt.IsZero() {
		t.Fatalf("downvote touched routerAskedAt = %v, want zero", sp.routerAskedAt)
	}
	if len(sp.notifyBuf) != 0 {
		t.Fatalf("downvote queued %d notifications, want 0", len(sp.notifyBuf))
	}
	sp.mu.Unlock()

	// GET /api/super reflects updated downvoted state via canonical Reactions (e4=true, e2=false).
	snapRec := call("GET", "/api/super", "test-tok", nil)
	if snapRec.Code != 200 {
		t.Fatalf("GET /api/super = %d", snapRec.Code)
	}
	var snap superView
	if err := json.Unmarshal(snapRec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	dvByID := map[string]bool{}
	for _, e := range snap.Entries {
		if e.Downvoted {
			t.Fatalf("entry %s should not emit legacy Downvoted=true alongside canonical Reactions", e.ID)
		}
		dvByID[e.ID] = e.isDownvoted()
	}
	if !dvByID["e4"] || dvByID["e2"] {
		t.Fatalf("super snapshot downvoted = %+v, want e4=true e2=false", dvByID)
	}

	// Persistence across fresh loadState + direct SQLite data JSON check.
	var rawData string
	if err := db.QueryRow(`SELECT data FROM entries WHERE id='e4'`).Scan(&rawData); err != nil || !strings.Contains(rawData, `"kind":"downvote"`) || strings.Contains(rawData, `"kind":"clap"`) {
		t.Fatalf("SQLite entries.data for e4 = %q (err=%v), want canonical downvote reaction only", rawData, err)
	}
	reloaded, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	foundE4 := false
	for _, e := range reloaded.Entries {
		if e.ID == "e4" {
			foundE4 = true
			if !e.isDownvoted() || e.clapCount() != 0 {
				t.Fatalf("reloaded e4 = (downvoted=%v, claps=%d), want (true, 0)", e.isDownvoted(), e.clapCount())
			}
		}
	}
	if !foundE4 {
		t.Fatal("e4 missing after reload")
	}

	// Older historical entry (not in memory sp.st.Entries) can also be downvoted and read back via entryHistory.
	oldEntry := &Entry{ID: "e100", Role: "calico", Thread: mainThread, Text: "更早的历史回答", At: now.Add(-20 * time.Minute)}
	if err := upsertEntry(db, oldEntry); err != nil {
		t.Fatal(err)
	}
	rec = call("POST", "/api/chat/downvote", "test-tok", map[string]any{"entry_id": "e100"})
	if rec.Code != 200 {
		t.Fatalf("historical downvote e100 = %d: %s", rec.Code, rec.Body.String())
	}
	hist := entryHistory(db, mainThread, 101, 5)
	if len(hist) == 0 || hist[0].ID != "e100" || !hist[0].isDownvoted() {
		t.Fatalf("entryHistory for e100 = %+v, want e100 isDownvoted=true", hist)
	}
}

func TestDownvoteEntryRaceFreeWithSuperStateMarshal(t *testing.T) {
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
		ID: "e1", Role: "calico", Thread: mainThread, Text: "concurrent downvote target", At: time.Now(),
	})
	herdr := newHerdr(filepath.Join(dir, "missing-herdr.sock"), "devbox", dir)
	herdr.local.conn.dial = func(context.Context) (net.Conn, error) { return nil, errors.New("offline") }
	srv := &Server{herdr: herdr, token: "t", home: dir, web: fstest.MapFS{}, auths: newAuth(db, "t")}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			_, _, _, _ = sp.DownvoteEntry("e1", nil)
		}
	}()
	go func() {
		defer wg.Done()
		ctx := context.Background()
		for i := 0; i < 40; i++ {
			v := srv.superState(ctx)
			if _, err := json.Marshal(v); err != nil {
				t.Errorf("marshal superState: %v", err)
			}
		}
	}()
	wg.Wait()
}

func TestDreamInputIncludesDownvotedAndLinkedCorrections(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st := defaultState(dir)
	now := time.Now().Truncate(time.Minute)
	lastDream := now.Add(-20 * time.Minute)
	st.Entries = []*Entry{
		// Pre-lastDream downvoted reply that received a post-lastDream correction note.
		{ID: "e1", Role: "calico", Thread: mainThread, Text: "旧回复写太长了", At: now.Add(-40 * time.Minute), Downvoted: true},
		// Post-lastDream conversation.
		{ID: "e2", Role: "user", Thread: mainThread, Text: "以后先给结论再展开", At: now.Add(-15 * time.Minute), Re: &Quote{Entry: "e1", Who: "Calico", Text: "旧回复写太长了"}},
		{ID: "e3", Role: "calico", Thread: mainThread, Text: "长篇背景介绍……最后才是结论", At: now.Add(-10 * time.Minute), Downvoted: true},
		{ID: "e4", Role: "user", Thread: mainThread, Text: "别铺垫背景，三行结论够了", At: now.Add(-9 * time.Minute), Re: &Quote{Entry: "e3", Who: "Calico", Text: "长篇背景介绍……最后才是结论"}},
		{ID: "e5", Role: "calico", Thread: mainThread, Text: "收到，后续直接给三行结论。", At: now.Add(-8 * time.Minute), Claps: 2},
		{ID: "e6", Role: "calico", Thread: mainThread, Text: "另一条无纠偏回复的纯点踩回答", At: now.Add(-5 * time.Minute), Downvoted: true},
	}
	srv := &Server{home: dir, web: fstest.MapFS{}}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	sp.setLastDream(lastDream)

	if err := sp.writeDreamInput(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(sp.routerDir(), "dream", "input.md"))
	if err != nil {
		t.Fatal(err)
	}
	txt := string(b)

	// Inline tag on recent downvoted replies, absent on normal/applauded replies.
	if !strings.Contains(txt, "Calico [downvoted]: 长篇背景介绍……最后才是结论") {
		t.Fatalf("dream input missing inline [downvoted] on e3:\n%s", txt)
	}
	if !strings.Contains(txt, "Calico [downvoted]: 另一条无纠偏回复的纯点踩回答") {
		t.Fatalf("dream input missing inline [downvoted] on e6:\n%s", txt)
	}
	if strings.Contains(txt, "Calico [claps:2] [downvoted]") {
		t.Fatalf("applauded e5 should not be tagged [downvoted]:\n%s", txt)
	}

	// Dedicated downvoted summary section with linked human correction notes.
	if !strings.Contains(txt, "### Replies the human downvoted (negative feedback / correction signal)") {
		t.Fatalf("dream input missing downvoted summary section:\n%s", txt)
	}
	if !strings.Contains(txt, "human correction (") || !strings.Contains(txt, "别铺垫背景，三行结论够了") {
		t.Fatalf("dream input missing linked correction for e3:\n%s", txt)
	}
	if !strings.Contains(txt, "旧回复写太长了") || !strings.Contains(txt, "以后先给结论再展开") {
		t.Fatalf("dream input missing pre-lastDream downvoted target linked to fresh correction:\n%s", txt)
	}

	// Most recent downvoted reply (e6) should appear before older downvoted replies (e3, e1).
	secStart := strings.Index(txt, "### Replies the human downvoted")
	sec := txt[secStart:]
	idx6 := strings.Index(sec, "另一条无纠偏回复的纯点踩回答")
	idx3 := strings.Index(sec, "长篇背景介绍……最后才是结论")
	idx1 := strings.Index(sec, "旧回复写太长了")
	if idx6 < 0 || idx3 < 0 || idx1 < 0 || !(idx6 < idx3 && idx3 < idx1) {
		t.Fatalf("downvoted section not ordered newest-first (idx6=%d idx3=%d idx1=%d):\n%s", idx6, idx3, idx1, sec)
	}

	// Dream prompt mentions downvoted feedback gently without rigid constraints.
	prompt := renderDreamPrompt("2026-12-03-0400", "/usr/local/bin/calico", 10, "", false)
	for _, want := range []string{"[downvoted]", "[claps:N]"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("renderDreamPrompt missing %q", want)
		}
	}
}

func TestWebDownvoteContractsAndRuntimeJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const cacheSrc = fs.readFileSync("web/cache.js", "utf8");

// 1) Monochrome SVG contracts in web/.
{
  const name = "web/app.js", src = appSrc;
  const idx = src.indexOf("const ICON_DOWNVOTE");
  assert.ok(idx > 0, name + ": ICON_DOWNVOTE missing");
  const seg = src.slice(idx, idx + 400);
  assert.ok(seg.includes('class="dv-ico"') && seg.includes('class="dv-body"') && seg.includes('class="dv-seam"'), name + ": ICON_DOWNVOTE must use fine-line SVG");
  assert.ok(!seg.includes("👎"), name + ": ICON_DOWNVOTE must not use emoji");
  for (const fn of ["downvoteTitle", "downvoteAriaLabel", "effectiveDownvoted", "applyDownvoteBtnState", "playDownvoteFx", "handleDownvoteClick", "handleDownvoteNoteClick", "downvoteActBtn", "downvoteNoteBtn"]) {
    assert.match(src, new RegExp("function\\s+" + fn + "\\s*\\("), name + ": " + fn + " must be hoisted function declaration (zero TDZ)");
  }
  // Zero forced reflow in downvote helpers.
  const dvStart = src.indexOf("const DOWNVOTE_NOTE_TTL_MS");
  const dvEnd = src.indexOf("const AT_BOTTOM_PX = 36;");
  assert.ok(dvStart > 0 && dvEnd > dvStart, name + ": downvote block boundaries missing");
  const dvBlock = src.slice(dvStart, dvEnd);
  for (const prop of ["offsetWidth", "offsetHeight", "getBoundingClientRect", "getComputedStyle"]) {
    assert.ok(!dvBlock.includes(prop), name + ": downvote helpers must not force reflow via " + prop);
  }
}

// 2) CSS minimalist / GPU / a11y / WebKit + Firefox fallback contracts.
assert.ok(cssSrc.includes("#v-calico .say.has-downvote .msg-acts"), "downvoted state must remain persistently visible");
assert.ok(cssSrc.includes("#v-calico .say.has-downvote .msg-acts > .downvote-btn"), "downvote button stays visible while siblings stay calm");
assert.ok(cssSrc.includes("@media (hover: hover)"), "desktop hover-capable media query required for resting clap slot collapse");
assert.ok(cssSrc.includes("#v-calico .say.has-downvote:not(.has-claps) .msg-acts > .clap-btn"), "desktop resting downvoted message must collapse un-clapped clap slot");
assert.ok(cssSrc.includes("#v-calico .say.has-downvote:not(.has-claps):hover .msg-acts > .clap-btn"), "desktop hover must restore clap button smoothly");
assert.ok(cssSrc.includes("margin-inline-end: -2px;"), "collapsed clap slot must cancel flex gap so downvote aligns flush with body text");
assert.ok(cssSrc.includes("#v-calico .say.has-downvote .msg:not(.show-time) .msg-acts > .downvote-btn"), "touch @media (hover: none) keeps downvoted button visible");
assert.ok(cssSrc.includes(".msg-acts button.dv-note-btn"), "ephemeral Add note button CSS missing");
assert.ok(cssSrc.includes("transition-behavior: allow-discrete;"), "allow-discrete must be declared separately after transition");
assert.ok(cssSrc.includes(".msg-acts button.dv-note-btn:where([hidden], [data-closing])"), "exit fallback via [data-closing] required for Firefox/WebKit");
assert.ok(cssSrc.includes("@keyframes dv-pop-a"), "downvote GPU micro-motion keyframe missing");

// 3) Snapshot cache normalizes downvote feedback into canonical reactions and omits it when false.
const cacheCtx = { window: {}, localStorage: { getItem: () => null, setItem() {}, removeItem() {} }, location: { origin: "https://calico.example.com" }, TextEncoder, URL };
vm.runInNewContext(cacheSrc, cacheCtx);
const compacted = cacheCtx.window.__calicoCache.compactPayload({
  entries: [
    { id: "e1", role: "calico", at: "2026-12-03T00:00:00Z", text: "downvoted reply", downvoted: true },
    { id: "e2", role: "calico", at: "2026-12-03T00:01:00Z", text: "normal reply", downvoted: false },
    { id: "e3", role: "calico", at: "2026-12-03T00:02:00Z", text: "reacted reply", reactions: [{ kind: "downvote", by: "you" }] },
  ],
}, {});
assert.deepEqual(JSON.parse(JSON.stringify(compacted.sup.entries[0].reactions)), [{ kind: "downvote", by: "you" }]);
assert.equal("downvoted" in compacted.sup.entries[0], false);
assert.equal("reactions" in compacted.sup.entries[1], false);
assert.deepEqual(JSON.parse(JSON.stringify(compacted.sup.entries[2].reactions)), [{ kind: "downvote", by: "you" }]);

// 4) Runtime VM verification: toggle, zero router wake, draft preservation, 5.5s auto-fade, immediate hide on cancel, Add note quote+focus, clap/downvote compat.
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
let inputFocusCalls = 0;
function makeEl(id = "") {
  const listeners = new Map();
  const attrs = new Map();
  const styles = new Map();
  const el = {
    id, tagName: "DIV", value: "", textContent: "", innerHTML: "",
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "",
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 1200, clientHeight: 600, scrollWidth: 400, clientWidth: 400,
    offsetWidth: 400, offsetHeight: 98, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    toggleAttribute(k, force) { const on = force === undefined ? !attrs.has(k) : !!force; if (on) attrs.set(k, ""); else attrs.delete(k); return on; },
    closest() { return null; }, contains() { return false; },
    append() {}, appendChild(c) { el.children.push(c); return c; }, remove() {}, after() {},
    focus() { if (id === "#super-input") inputFocusCalls++; },
    click() {}, scrollIntoView() {},
    showModal() { el.open = true; }, close() { el.open = false; },
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}
const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const el = makeEl(sel);
    el.parentElement = makeEl(sel + ":parent");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
}
for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
  const f = getEl(formSel);
  f._qs["textarea"] = getEl(inputSel);
  f._qs[".send"] = formSel === "#td-composer" ? getEl("#td-send") : makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}
getEl("#re-draft").hidden = true;

const docListeners = new Map();
const dvButtons = [];
const dvNoteButtons = [];
const clapButtons = [];
const document = {
  hidden: false, visibilityState: "visible",
  documentElement: makeEl("html"),
  body: makeEl("body"),
  activeElement: null,
  hasFocus: () => true,
  querySelector: (sel) => getEl(sel),
  querySelectorAll: (sel) => {
    if (sel.includes(".downvote-btn")) return dvButtons;
    if (sel.includes(".dv-note-btn")) return dvNoteButtons;
    if (sel.includes(".clap-btn")) return clapButtons;
    return [];
  },
  getElementById: (id) => getEl("#" + id),
  createElement: (tag) => Object.assign(makeEl(tag), { tagName: tag.toUpperCase() }),
  addEventListener: (type, fn) => { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
  removeEventListener: () => {},
};
function dispatchDoc(type, ev) {
  const e = { type, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
  for (const fn of [...(docListeners.get(type) || [])]) fn(e);
  return e;
}

const fetchCalls = [];
let serverDownvoted = false;
let serverClaps = 3;
const okJSON = (data) => ({ ok: true, status: 200, headers: { get: () => "" }, json: async () => data, text: async () => JSON.stringify(data) });
let nowMs = Date.now();
const RealDate = Date;
class FakeDate extends RealDate {
  constructor(...args) { if (args.length === 0) super(nowMs); else super(...args); }
  static now() { return nowMs; }
}
let nextTimerId = 1;
const fakeTimers = new Map();
function fakeSetTimeout(fn, ms = 0, ...args) {
  const id = nextTimerId++;
  fakeTimers.set(id, { id, at: nowMs + Math.max(0, Number(ms) || 0), fn, args });
  return id;
}
function fakeClearTimeout(id) { fakeTimers.delete(id); }
async function flushMicrotasks() {
  for (let i = 0; i < 4; i++) await new Promise((r) => setImmediate(r));
}
async function wait(ms) {
  const target = nowMs + Math.max(0, Number(ms) || 0);
  await flushMicrotasks();
  while (true) {
    let earliest = null;
    for (const t of fakeTimers.values()) {
      if (t.at <= target && (!earliest || t.at < earliest.at || (t.at === earliest.at && t.id < earliest.id))) {
        earliest = t;
      }
    }
    if (!earliest) break;
    fakeTimers.delete(earliest.id);
    nowMs = earliest.at;
    if (typeof earliest.fn === "function") earliest.fn(...earliest.args);
    await flushMicrotasks();
  }
  nowMs = target;
  await flushMicrotasks();
}

const ctx = {
  window: null, document, location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico" },
  history: { state: {}, replaceState() {}, pushState() {}, back() {} },
  navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  localStorage: { _m: new Map(), getItem(k) { return this._m.has(k) ? this._m.get(k) : null; }, setItem(k, v) { this._m.set(k, String(v)); }, removeItem(k) { this._m.delete(k); } },
  CSS: { escape: (s) => String(s), supports: () => false },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, atob, AbortController,
  crypto: { randomUUID: () => "dv-test-uuid" },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  EventSource: class { addEventListener() {} close() {} },
  URL, URLSearchParams, Map, Set, WeakMap, Date: FakeDate, Math, JSON, Number, String, Boolean, Array, Object, Promise, Error, RegExp,
  setTimeout: fakeSetTimeout, clearTimeout: fakeClearTimeout, setInterval: () => 1, clearInterval: () => {}, queueMicrotask,
  requestAnimationFrame: (fn) => fakeSetTimeout(fn, 0), cancelAnimationFrame: fakeClearTimeout,
  performance: { now: () => nowMs },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener: () => {}, removeEventListener: () => {}, dispatchEvent: () => {},
  console,
  fetch: async (url, init = {}) => {
    const u = String(url);
    const body = init.body ? JSON.parse(init.body) : null;
    fetchCalls.push({ url: u, method: init.method || "GET", body });
    if (u === "/api/session") return okJSON({ ok: true });
    if (u === "/api/super/react") {
      if (body?.kind === "downvote") {
        serverDownvoted = body.remove ? false : (body.toggle ? !serverDownvoted : true);
        if (serverDownvoted) serverClaps = 0;
      } else if (body?.kind === "clap") {
        serverClaps = body.remove ? 0 : Math.max(0, Math.min(50, serverClaps + (body.delta || 1)));
        if (serverClaps > 0) serverDownvoted = false;
      }
      const reactions = serverDownvoted
        ? [{ kind: "downvote", by: "you" }]
        : (serverClaps > 0 ? [{ kind: "clap", by: "you", count: serverClaps }] : []);
      return okJSON({ ok: true, entry_id: body.entry_id, reactions, downvoted: serverDownvoted, claps: serverClaps, max: 50, changed: true });
    }
    return okJSON({ ok: true, agents: [], shells: [], machines: [], entries: [], pending: [], pinned: [], workers: [], router: { status: "idle" } });
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;
const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { setView: (v) => { view = v; }, setSup: (s) => { sup = normSup(s); }, renderSuper, effectiveDownvoted, effectiveClaps, isDownvoteNoteActive, getReplyTo: () => replyTo };\n})();"
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });

(async () => {
  const T = ctx.__test;
  const nowIso = new Date().toISOString();
  T.setView("calico");
  T.setSup({
    router: { status: "idle", kind: "claude" },
    entries: [
      { id: "e9", role: "user", thread: "chat:main", text: "帮我总结要点", at: nowIso },
      { id: "e10", role: "calico", thread: "chat:main", text: "这里是很长的背景铺垫", at: nowIso, reactions: [{ kind: "clap", by: "you", count: 3 }] },
    ],
    pending: [], pinned: [], workers: [],
  });
  T.renderSuper({ force: true });

  const threadHTML = getEl("#super-thread").innerHTML;
  assert.ok(threadHTML.includes('data-downvote="e10"'), "Calico reply renders downvote button");
  assert.ok(!threadHTML.includes('data-downvote="e9"'), "User message must NOT render downvote button");
  assert.ok(threadHTML.includes('data-dv-note="e10"') && threadHTML.includes("hidden"), "Add note button starts hidden");

  // Wire mock DOM elements for e10.
  const sayEl = makeEl("say-e10");
  sayEl.classList.add("say", "has-claps");
  const actsEl = makeEl("acts-e10");
  const clapBtn = makeEl("clap-e10");
  clapBtn.dataset = { clap: "e10", claps: "3" };
  clapBtn.classList.add("clap-btn", "on");
  const clapNum = makeEl("clap-num");
  clapNum.textContent = "3";
  clapBtn._qs[".clap-n"] = clapNum;
  clapBtn.closest = (sel) => sel === ".clap-btn[data-clap]" ? clapBtn : sel === ".say" ? sayEl : null;
  clapButtons.push(clapBtn);

  const dvBtn = makeEl("dv-e10");
  dvBtn.dataset = { downvote: "e10", downvoted: "0" };
  dvBtn.classList.add("downvote-btn");
  dvBtn.parentNode = actsEl;
  dvBtn.closest = (sel) => sel === ".downvote-btn[data-downvote]" ? dvBtn : sel === ".say" ? sayEl : null;
  const noteBtn = makeEl("dvn-e10");
  noteBtn.dataset = { dvNote: "e10" };
  noteBtn.classList.add("dv-note-btn");
  noteBtn.hidden = true;
  noteBtn.parentNode = actsEl;
  noteBtn.closest = (sel) => sel === ".dv-note-btn[data-dv-note]" ? noteBtn : sel === ".say" ? sayEl : null;
  actsEl._qs[".dv-note-btn[data-dv-note]"] = noteBtn;
  dvButtons.push(dvBtn);
  dvNoteButtons.push(noteBtn);

  // Pre-seed user draft in composer to verify downvote NEVER steals focus or overwrites draft!
  const inp = getEl("#super-input");
  inp.value = "我还没发完的草稿";
  inputFocusCalls = 0;
  fetchCalls.length = 0;

  // 1) Click downvote: toggles ON, clears claps silently, shows Add note, preserves draft & focus, sends POST /api/super/react only.
  dispatchDoc("click", { target: dvBtn });
  await wait(30);
  assert.equal(dvBtn.classList.contains("on"), true, "downvote button active");
  assert.equal(dvBtn.getAttribute("aria-pressed"), "true", "aria-pressed=true");
  assert.equal(sayEl.classList.contains("has-downvote"), true, "say gets has-downvote");
  assert.equal(sayEl.classList.contains("has-claps"), false, "claps silently cleared on downvote");
  assert.equal(clapNum.textContent, "", "clap count cleared silently");
  assert.equal(noteBtn.hidden, false, "Add note button shown immediately after downvote");
  assert.equal(inp.value, "我还没发完的草稿", "downvote must NOT overwrite existing composer draft");
  assert.equal(inputFocusCalls, 0, "downvote must NOT steal focus to composer");
  assert.equal(T.getReplyTo(), null, "downvote must NOT attach quote before clicking Add note");
  assert.equal(getEl("#re-draft").hidden, true, "#re-draft stays hidden on pure downvote");
  const dvCalls1 = fetchCalls.filter((c) => c.url === "/api/super/react");
  assert.equal(dvCalls1.length, 1, "one POST /api/super/react sent");
  assert.deepEqual(dvCalls1[0].body, { entry_id: "e10", kind: "downvote", by: "you" });
  assert.equal(fetchCalls.filter((c) => c.url === "/api/super/say").length, 0, "downvote must never call /api/super/say");

  // 2) SSE snapshot arrives mid-window: Add note stays visible.
  T.setSup({
    router: { status: "idle", kind: "claude" },
    entries: [
      { id: "e9", role: "user", thread: "chat:main", text: "帮我总结要点", at: nowIso },
      { id: "e10", role: "calico", thread: "chat:main", text: "这里是很长的背景铺垫", at: nowIso, reactions: [{ kind: "downvote", by: "you" }] },
    ],
    pending: [], pinned: [], workers: [],
  });
  T.renderSuper({ force: true });
  assert.equal(T.isDownvoteNoteActive("e10"), true, "Add note stays active across SSE snapshot");
  assert.equal(noteBtn.hidden, false, "Add note stays visible across SSE snapshot");

  // 3) After 5.5s + exit transition fallback, Add note auto-fades and hides while downvote stays active.
  await wait(5800);
  assert.equal(T.isDownvoteNoteActive("e10"), false, "Add note auto-dismissed after 5.5s");
  assert.equal(noteBtn.hidden, true, "Add note hidden after auto-fade");
  assert.equal(dvBtn.classList.contains("on"), true, "downvote remains active after Add note fades");
  assert.equal(sayEl.classList.contains("has-downvote"), true, "has-downvote remains after Add note fades");

  // 4) Toggle off -> immediately clears downvote; re-downvote -> toggle off immediately hides Add note without waiting 5.5s.
  dispatchDoc("click", { target: dvBtn });
  await wait(30);
  assert.equal(dvBtn.classList.contains("on"), false, "toggle off removes .on");
  assert.equal(dvBtn.getAttribute("aria-pressed"), "false", "aria-pressed=false on toggle off");
  assert.equal(sayEl.classList.contains("has-downvote"), false, "has-downvote removed");
  assert.equal(serverDownvoted, false, "server persisted downvote=false");

  dispatchDoc("click", { target: dvBtn });
  await wait(30);
  assert.equal(noteBtn.hidden, false, "re-downvote shows Add note");
  dispatchDoc("click", { target: dvBtn });
  await wait(30);
  assert.equal(noteBtn.hidden, true, "cancelling downvote immediately hides Add note");
  assert.equal(T.isDownvoteNoteActive("e10"), false, "cancelling clears note prompt state");

  // 5) Re-downvote and actively click Add note -> attaches quote, focuses composer, preserves draft, hides Add note, zero /api/super/say.
  dispatchDoc("click", { target: dvBtn });
  await wait(30);
  assert.equal(noteBtn.hidden, false, "Add note visible before clicking it");
  dispatchDoc("click", { target: noteBtn });
  await wait(10);
  assert.equal(noteBtn.hidden, true, "Add note hides immediately when clicked");
  assert.equal(inp.value, "我还没发完的草稿", "Add note preserves existing draft text");
  assert.equal(inputFocusCalls, 1, "Add note synchronously focuses #super-input");
  assert.equal(getEl("#re-draft").hidden, false, "Add note opens #re-draft quote bar");
  assert.equal(T.getReplyTo()?.entry, "e10", "Add note quotes e10");
  assert.equal(T.getReplyTo()?.mode, "quote", "Add note uses quote mode");
  assert.equal(fetchCalls.filter((c) => c.url === "/api/super/say").length, 0, "Add note alone must never send /api/super/say");

  // 6) Clapping a downvoted message silently clears downvote without error.
  dispatchDoc("click", { target: clapBtn });
  await wait(420);
  assert.equal(dvBtn.classList.contains("on"), false, "clapping clears downvote");
  assert.equal(sayEl.classList.contains("has-downvote"), false, "clapping clears has-downvote");
  assert.equal(serverDownvoted, false, "server cleared downvote on clap");
  assert.equal(serverClaps, 1, "server incremented claps to 1");

  console.log("OK");
})().catch((e) => { console.error(e); process.exit(1); });
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("node downvote runtime test failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "OK") {
		t.Fatalf("unexpected node output: %s", out)
	}
}
