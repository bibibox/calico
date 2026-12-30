package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestChatReadCursorPersistenceAndAPI(t *testing.T) {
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
	if st.LastReadEntryID != "" {
		t.Fatalf("fresh DB LastReadEntryID = %q, want empty", st.LastReadEntryID)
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

	// Unauthenticated POST /api/chat/read is rejected.
	if rec := call("POST", "/api/chat/read", "", map[string]any{"entry_id": "e10"}); rec.Code != 401 {
		t.Fatalf("unauth POST /api/chat/read = %d, want 401", rec.Code)
	}

	// Initially both /api/state and /api/super omit last_read_entry_id (empty).
	for _, ep := range []string{"/api/state", "/api/super"} {
		rec := call("GET", ep, "test-tok", nil)
		if rec.Code != 200 {
			t.Fatalf("GET %s = %d: %s", ep, rec.Code, rec.Body.String())
		}
		var m map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("GET %s invalid JSON: %v", ep, err)
		}
		if v, ok := m["last_read_entry_id"]; ok && v != "" {
			t.Fatalf("initial GET %s last_read_entry_id = %v, want omitted/empty", ep, v)
		}
	}

	// Invalid entry IDs return 400.
	for _, bad := range []map[string]any{
		{},
		{"entry_id": ""},
		{"entry_id": "e0"},
		{"entry_id": "t12"},
		{"entry_id": "abc"},
		{"entry_id": "e-5"},
		{"entry_id": "e12x"},
	} {
		if rec := call("POST", "/api/chat/read", "test-tok", bad); rec.Code != 400 {
			t.Fatalf("POST /api/chat/read %v = %d, want 400", bad, rec.Code)
		}
	}

	// Subscribe to SSE wakeup to confirm MarkRead notifies only on forward change.
	ch, unsub := sp.subscribe()
	defer unsub()

	// Advance cursor via entry_id.
	rec := call("POST", "/api/chat/read", "test-tok", map[string]any{"entry_id": "e12"})
	if rec.Code != 200 {
		t.Fatalf("POST /api/chat/read e12 = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK              bool   `json:"ok"`
		LastReadEntryID string `json:"last_read_entry_id"`
		Changed         bool   `json:"changed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || !out.Changed || out.LastReadEntryID != "e12" {
		t.Fatalf("advance e12 = %+v, want ok=true changed=true id=e12", out)
	}
	select {
	case <-ch:
	default:
		t.Fatal("MarkRead did not wake SSE subscribers on advance")
	}

	// Monotonic: posting older or equal entry_id must not regress or spuriously notify.
	for _, stale := range []string{"e5", "e12"} {
		rec = call("POST", "/api/chat/read", "test-tok", map[string]any{"entry_id": stale})
		if rec.Code != 200 {
			t.Fatalf("POST /api/chat/read %s = %d", stale, rec.Code)
		}
		out = struct {
			OK              bool   `json:"ok"`
			LastReadEntryID string `json:"last_read_entry_id"`
			Changed         bool   `json:"changed"`
		}{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if !out.OK || out.Changed || out.LastReadEntryID != "e12" {
			t.Fatalf("stale %s response = %+v, want changed=false id=e12", stale, out)
		}
		select {
		case <-ch:
			t.Fatalf("stale %s should not wake subscribers", stale)
		default:
		}
	}

	// Paired browser device can also advance using last_read_entry_id alias.
	code, _ := srv.auths.newCode("browser")
	_, browserTok, err := srv.auths.redeem(code, "browser", "Phone · Safari", "iOS")
	if err != nil {
		t.Fatal(err)
	}
	rec = call("POST", "/api/chat/read", browserTok, map[string]any{"last_read_entry_id": "e42"})
	if rec.Code != 200 {
		t.Fatalf("browser POST /api/chat/read = %d: %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if !out.OK || !out.Changed || out.LastReadEntryID != "e42" {
		t.Fatalf("browser advance e42 = %+v, want changed=true id=e42", out)
	}

	// Both /api/state and /api/super now expose last_read_entry_id == "e42".
	for _, ep := range []string{"/api/state", "/api/super"} {
		rec := call("GET", ep, "test-tok", nil)
		if rec.Code != 200 {
			t.Fatalf("GET %s = %d", ep, rec.Code)
		}
		var m map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		if got, _ := m["last_read_entry_id"].(string); got != "e42" {
			t.Fatalf("GET %s last_read_entry_id = %q, want e42", ep, got)
		}
	}

	// Persisted straight to SQLite without calling sp.flush(): reload immediately sees e42.
	reloaded, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.LastReadEntryID != "e42" {
		t.Fatalf("reloaded LastReadEntryID = %q, want e42", reloaded.LastReadEntryID)
	}

	// Full saveState round-trip also preserves LastReadEntryID.
	reloaded.LastReadEntryID = "e99"
	if err := saveState(db, reloaded, nil); err != nil {
		t.Fatal(err)
	}
	reloaded2, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded2.LastReadEntryID != "e99" {
		t.Fatalf("saveState round-trip LastReadEntryID = %q, want e99", reloaded2.LastReadEntryID)
	}
}

// Reading conversation B ahead of an earlier unread A keeps A unread, also
// after a Hub restart; reading A then moves the cursor over both.
func TestMarkTopicReadKeepsEarlierUnread(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp, ctx, now := env.sp, context.Background(), time.Now()
	add := func(role, topic, re string) {
		e := &Entry{ID: sp.st.nextID("e"), Thread: mainThread, Role: role, Topic: topic, Text: role + " " + topic, At: now}
		if re != "" {
			e.Re = &Quote{Entry: re}
		}
		sp.st.Entries = append(sp.st.Entries, e)
	}
	add("user", "A", "")     // e1, read
	add("calico", "A", "e1") // e2, A's unread reply
	add("user", "B", "")     // e3
	add("calico", "B", "e3") // e4, B's unread reply
	add("calico", "", "")    // e5, a lone message
	sp.dirty = true
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sp.MarkRead(ctx, chatReadReport{EntryID: "e1"}); err != nil {
		t.Fatal(err)
	}

	read := func(id string, advance bool, cursor string, ahead ...string) {
		t.Helper()
		got, changed, err := sp.MarkRead(ctx, chatReadReport{EntryID: id, Topic: true, Advance: advance})
		if err != nil || !changed || got.LastReadEntryID != cursor || !slices.Equal(got.ReadEntryIDs, ahead) {
			t.Fatalf("read %s (advance %v) = %+v, %v, %v; want %s, read %v", id, advance, got, changed, err, cursor, ahead)
		}
	}
	unread := func(id string) bool {
		t.Helper()
		var got struct {
			Topic SuperTopicView `json:"topic"`
		}
		rec := env.call("GET", "/api/super/topics/view?entry="+id, nil)
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
			t.Fatalf("topic view %s = %d: %s", id, rec.Code, rec.Body.String())
		}
		return got.Topic.Unread
	}
	// reload restarts the Hub on what SQLite kept and returns the dots of A and B.
	reload := func(cursor string, ahead ...string) (a, b bool) {
		t.Helper()
		st, err := loadState(env.db, env.dir)
		if err != nil {
			t.Fatal(err)
		}
		if st.LastReadEntryID != cursor || !slices.Equal(st.readAhead, ahead) {
			t.Fatalf("reloaded cursor %s, read %v; want %s, read %v", st.LastReadEntryID, st.readAhead, cursor, ahead)
		}
		sp.mu.Lock()
		sp.st = st
		sp.mu.Unlock()
		return unread("e2"), unread("e4")
	}

	read("e4", true, "e1", "e4") // B is read, but the cursor must not pass A
	if a, b := reload("e1", "e4"); !a || b {
		t.Fatalf("after restart A unread %v, B unread %v; want true, false", a, b)
	}
	read("e2", false, "e1", "e2", "e4")      // a passive read clears A without moving the cursor
	read("e5", true, "e1", "e2", "e4", "e5") // so does reading a lone message
	read("e2", true, "e5")                   // reading A carries the cursor over B and e5
	if a, b := reload("e5"); a || b {
		t.Fatalf("after reading A, A unread %v, B unread %v; want both read", a, b)
	}
}

func TestSuperStateExpandsWindowForOlderLastReadEntryID(t *testing.T) {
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
	base := time.Now().Add(-10 * time.Hour)
	for i := 1; i <= 600; i++ {
		st.Entries = append(st.Entries, &Entry{
			ID:     fmt.Sprintf("e%d", i),
			Role:   "calico",
			Thread: mainThread,
			Text:   fmt.Sprintf("entry %d", i),
			At:     base.Add(time.Duration(i) * time.Minute),
		})
	}

	herdr := newHerdr(filepath.Join(dir, "missing-herdr.sock"), "devbox", dir)
	herdr.local.conn.dial = func(context.Context) (net.Conn, error) { return nil, errors.New("offline") }
	srv := &Server{herdr: herdr, token: "tok", home: dir, web: fstest.MapFS{}, auths: newAuth(db, "tok")}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp

	// 1) LastReadEntryID inside tail 60 -> default 60 entries.
	st.LastReadEntryID = "e550"
	v1 := srv.superState(context.Background())
	if len(v1.Entries) != 60 || v1.Entries[0].ID != "e541" || !v1.Earlier {
		t.Fatalf("within-60 window = len:%d first:%s earlier:%v, want len:60 first:e541 earlier:true",
			len(v1.Entries), v1.Entries[0].ID, v1.Earlier)
	}

	// 2) LastReadEntryID earlier than tail 60 (e480) -> expands back to e470..e600 (131 entries, <= 180).
	st.LastReadEntryID = "e480"
	v2 := srv.superState(context.Background())
	if len(v2.Entries) != 131 || v2.Entries[0].ID != "e470" || v2.Entries[len(v2.Entries)-1].ID != "e600" || !v2.Earlier {
		t.Fatalf("expanded window = len:%d first:%s last:%s earlier:%v, want len:131 first:e470 last:e600 earlier:true",
			len(v2.Entries), v2.Entries[0].ID, v2.Entries[len(v2.Entries)-1].ID, v2.Earlier)
	}

	// 3) LastReadEntryID older than 180 cap (e20) -> capped at 180 entries (e421..e600).
	st.LastReadEntryID = "e20"
	v3 := srv.superState(context.Background())
	if len(v3.Entries) != 180 || v3.Entries[0].ID != "e421" || v3.Entries[len(v3.Entries)-1].ID != "e600" || !v3.Earlier {
		t.Fatalf("capped window = len:%d first:%s last:%s earlier:%v, want len:180 first:e421 last:e600 earlier:true",
			len(v3.Entries), v3.Entries[0].ID, v3.Entries[len(v3.Entries)-1].ID, v3.Earlier)
	}
}

func TestUnreadAnchorAndJumpPillJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const webBundle = require(path.resolve(process.argv[1], "scripts/web-bundle.cjs"));
const appSrc = webBundle.readWebAppJS(process.argv[1]);
const cssSrc = webBundle.readWebAppCSS(process.argv[1]);
const i18nSrc = fs.readFileSync(path.resolve(process.argv[1], "web/i18n.js"), "utf8");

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

function makeEl(id = "") {
  const listeners = new Map();
  const attrs = new Map();
  const el = {
    id,
    tagName: "DIV",
    value: "",
    textContent: "",
    innerHTML: "",
    hidden: false,
    disabled: false,
    checked: false,
    className: "",
    style: { setProperty() {}, removeProperty() {} },
    dataset: {},
    classList: makeClassList(),
    children: [],
    scrollTop: 0,
    scrollHeight: 200,
    clientHeight: 200,
    offsetWidth: 400,
    offsetParent: {},
    isConnected: true,
    _qs: {},
    _qsa: {},
    _rect: { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 },
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const list = listeners.get(type);
      if (!list) return;
      const idx = list.indexOf(fn);
      if (idx >= 0) list.splice(idx, 1);
    },
    dispatch(type, ev = {}) {
      const e = {
        type,
        target: el,
        currentTarget: el,
        defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() {},
        composedPath: () => [el],
        ...ev,
      };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    requestSubmit() { this.dispatch("submit", {}); },
    querySelector(sel) {
      if (typeof el._querySelector === "function") {
        const custom = el._querySelector(sel);
        if (custom !== undefined) return custom;
      }
      if (el._qs[sel]) return el._qs[sel];
      const child = makeEl(id + ":" + sel);
      el._qs[sel] = child;
      return child;
    },
    querySelectorAll(sel) {
      if (typeof el._querySelectorAll === "function") return el._querySelectorAll(sel);
      return el._qsa[sel] || [];
    },
    animate() { return { cancel() {} }; }, appendChild(c) { return c; }, insertBefore(c) { return this.appendChild(c); },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; },
    contains() { return false; },
    append() {},
    remove() {},
    after() {},
    focus() {},
    click() {},
    scrollIntoView() {},
    scrollTo(opts) {
      if (typeof el._onScrollTo === "function") return el._onScrollTo(opts);
      const top = typeof opts === "object" ? opts.top : opts;
      const maxTop = Math.max(0, el.scrollHeight - el.clientHeight);
      el.scrollTop = Math.max(0, Math.min(maxTop, top));
      return Promise.resolve();
    },
    getBoundingClientRect() {
      if (typeof el._getRect === "function") return el._getRect();
      return el._rect;
    },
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
getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
getEl("#super-jump")._qs["#super-jump-badge"] = getEl("#super-jump-badge");
getEl("#super-jump-badge").hidden = true;
getEl("#super-jump").hidden = true;
getEl("#thread-drawer").hidden = true;
getEl("#thread-scrim").hidden = true;
getEl("#file-view").hidden = true;

// Wire dynamic layout model for #super-thread and its scroller.
const threadBox = getEl("#super-thread");
const scroller = threadBox.parentElement;
scroller.clientHeight = 600;
scroller.scrollHeight = 600;
scroller.scrollTop = 0;
scroller._getRect = () => ({ top: 0, bottom: scroller.clientHeight, left: 0, right: 800, width: 800, height: scroller.clientHeight });

let layoutNodes = []; // [{ id, isSep, y, h }]
let simOptHeights = false;
function rebuildLayout(rowHeight = 140) {
  const html = threadBox.innerHTML || "";
  layoutNodes = [];
  const tokenRe = /(<div class="unread-sep" id="unread-sep"[^>]*>)|data-id="(e\d+)"/g;
  let m, y = 32;
  const matches = [];
  while ((m = tokenRe.exec(html)) !== null) {
    matches.push({ idx: m.index, isSep: !!m[1], id: m[2] || "__sep__" });
  }
  for (let i = 0; i < matches.length; i++) {
    const cur = matches[i];
    if (cur.isSep) {
      layoutNodes.push({ id: "__sep__", isSep: true, y, h: 24 });
      y += 40;
    } else {
      let h = rowHeight;
      if (simOptHeights) {
        const end = i + 1 < matches.length ? matches[i + 1].idx : html.length;
        const slice = html.slice(cur.idx, end);
        if (slice.includes('class="reply-opt"')) h += 48;
        else if (slice.includes("reply-picked")) h += 28;
      }
      layoutNodes.push({ id: cur.id, isSep: false, y, h });
      y += h + 28;
    }
  }
  scroller.scrollHeight = Math.max(scroller.clientHeight, y + 24);
}
const wrapLayoutNode = (n) => {
  const el = makeEl(n.id);
  el.dataset = n.isSep ? {} : { id: n.id };
  el._getRect = () => ({ top: n.y - scroller.scrollTop, bottom: n.y + n.h - scroller.scrollTop, left: 0, right: 700, width: 700, height: n.h });
  el.closest = () => el;
  return el;
};
threadBox._querySelector = (sel) => {
  if (sel === "#unread-sep") {
    const n = layoutNodes.find((x) => x.isSep);
    return n ? wrapLayoutNode(n) : null;
  }
  const m = /data-id="([^"]+)"/.exec(sel);
  if (m) {
    const id = m[1].replace(/\\/g, "");
    const n = layoutNodes.find((x) => !x.isSep && x.id === id);
    return n ? wrapLayoutNode(n) : null;
  }
  return undefined;
};
threadBox._querySelectorAll = (sel) => {
  if (sel.includes(".msg[data-id]")) {
    return layoutNodes.filter((x) => !x.isSep).map(wrapLayoutNode);
  }
  return [];
};
let curRowHeight = 140;
let innerHTMLVal = "";
Object.defineProperty(threadBox, "innerHTML", {
  get: () => innerHTMLVal,
  set: (v) => { innerHTMLVal = String(v || ""); rebuildLayout(curRowHeight); },
});

const storage = new Map();
const docListeners = new Map();
const winListeners = new Map();
const fetchCalls = [];
let docHidden = false;
let appBadge = -1;
let serverLastRead = "";
let saySeq = 500;
let sayFail = false;
let uuidSeq = 0;
let earlierAnchorResp = null;

class FakeES {
  constructor(url) { this.url = url; this.readyState = 1; this.ls = {}; }
  addEventListener(t, fn) { (this.ls[t] ||= []).push(fn); }
  close() { this.readyState = 2; }
}

const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  activeElement: null,
  get hidden() { return docHidden; },
  hasFocus: () => !docHidden,
  createElement: (tag) => makeEl(tag),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => {
    if (sel === "dialog[open]") return null;
    if (typeof sel === "string" && sel.includes('data-id="')) {
      return threadBox._querySelector(sel) || null;
    }
    return getEl(sel);
  },
  querySelectorAll: () => [],
  addEventListener(type, fn) {
    if (!docListeners.has(type)) docListeners.set(type, []);
    docListeners.get(type).push(fn);
  },
  dispatchDoc(type, ev = {}) {
    for (const fn of [...(docListeners.get(type) || [])]) fn({ type, target: makeEl("doc"), ...ev });
  },
};

const okJSON = (data) => ({
  ok: true, status: 200, statusText: "OK",
  headers: { get: () => null },
  json: async () => data,
  text: async () => JSON.stringify(data),
});

const resizeObservers = [];
let nowMs = Date.now();
const RealDate = Date;
class FakeDate extends RealDate {
  constructor(...args) {
    if (args.length === 0) super(nowMs);
    else super(...args);
  }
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

const ctx = vm.createContext({
  console, setTimeout: fakeSetTimeout, clearTimeout: fakeClearTimeout, setInterval: () => 0, clearInterval() {}, URL, URLSearchParams,
  Blob, Uint8Array, TextEncoder, atob, AbortController, Event,
  Map, Set, Date: FakeDate, Math, JSON, RegExp, Array, Object, Promise, Error, Number, String, Boolean,
  MutationObserver: class { observe() {} disconnect() {} },
  ResizeObserver: class {
    constructor(cb) { this.cb = cb; this.active = true; resizeObservers.push(this); }
    observe() {}
    disconnect() { this.active = false; }
    fire() { if (this.active) this.cb([]); }
  },
  HTMLDialogElement: { prototype: {} },
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  crypto: { randomUUID: () => "cr-uuid-" + (++uuidSeq) },
  navigator: { userAgent: "Mac Chrome", platform: "MacIntel", setAppBadge: (n) => { appBadge = n; }, clearAppBadge: () => { appBadge = 0; } },
  location: { href: "http://127.0.0.1:7788/#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", hash: "#/calico", hostname: "127.0.0.1" },
  history: {
    state: { calicoIdx: 0 },
    replaceState(s, _t, url) { this.state = s; if (typeof url === "string" && url.startsWith("#")) ctx.location.hash = url; },
    pushState(s, _t, url) { this.state = s; if (typeof url === "string" && url.startsWith("#")) ctx.location.hash = url; },
    back() {},
  },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  document: doc,
  EventSource: FakeES,
  CSS: { escape: (s) => String(s), supports: () => true },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  requestAnimationFrame: (fn) => { fn(); return 1; },
  cancelAnimationFrame: () => {},
  performance: { now: () => nowMs },
  innerWidth: 1440,
  innerHeight: 900,
  addEventListener(type, fn) {
    if (!winListeners.has(type)) winListeners.set(type, []);
    winListeners.get(type).push(fn);
  },
  removeEventListener() {},
  dispatchEvent() {},
  fetch: async (url, init = {}) => {
    const u = String(url);
    fetchCalls.push({ url: u, method: init.method || "GET", body: init.body, keepalive: !!init.keepalive });
    if (u === "/api/session") return okJSON({ ok: true });
    if (u === "/api/super") return okJSON({ router: { status: "idle" }, entries: [], workers: [], pending: [], pinned: [], last_read_entry_id: serverLastRead });
    // This Hub's versioned state: its revision moves with its content (here the read cursor, which only advances).
    if (u === "/api/state") return okJSON({ ok: true, stream: "st-a", revision: 1 + (parseInt(String(serverLastRead).replace(/^e/, ""), 10) || 0), agents: [], shells: [], machines: [{ id: "", name: "hub", local: true, online: true }], last_read_entry_id: serverLastRead });
    if (u === "/api/chat/read") {
      const p = JSON.parse(init.body || "{}");
      // Topic/skip-read reports are recorded by the Hub without advancing the main cursor.
      if (p.topic) return okJSON({ ok: true, last_read_entry_id: serverLastRead, changed: true });
      const id = p.entry_id || p.last_read_entry_id || "";
      const n = parseInt(id.replace(/^e/, ""), 10) || 0;
      const curN = parseInt(serverLastRead.replace(/^e/, ""), 10) || 0;
      if (n > curN) serverLastRead = id;
      return okJSON({ ok: true, last_read_entry_id: serverLastRead, changed: n > curN });
    }
    if (u === "/api/super/say") {
      if (sayFail) {
        return {
          ok: false, status: 500, statusText: "Server Error",
          headers: { get: () => null },
          json: async () => ({ error: "发送失败" }),
          text: async () => JSON.stringify({ error: "发送失败" }),
        };
      }
      const p = JSON.parse(init.body || "{}");
      const seq = ++saySeq;
      if (p.pick && p.re) {
        return okJSON({ entry: p.re, trigger: "t" + seq, picked: true });
      }
      const id = "e" + seq;
      return okJSON({ entry: id, trigger: "t" + seq });
    }
    if (u.startsWith("/api/super/earlier")) {
      if (typeof earlierAnchorResp === "function") return okJSON(earlierAnchorResp(u));
      if (earlierAnchorResp) return okJSON(earlierAnchorResp);
      return okJSON({ entries: [], has_older: false, has_newer: false });
    }
    if (u.startsWith("/api/super/settings")) return okJSON({ settings: { router_kind: "claude", worker_kind: "claude" } });
    if (u.startsWith("/api/models")) return okJSON({ models: [], efforts: [] });
    if (u === "/api/hubs") return okJSON({ hubs: [] });
    if (u === "/api/version") return okJSON({ version: "v0.2.69", latest: "v0.2.69" });
    if (u === "/api/external" || u === "/api/history") return okJSON({ sessions: [] });
    return okJSON({ ok: true });
  },
});
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "expected boot marker in web/app.js");
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { getSup: () => sup, setSup: (s) => { sup = normSup(s); }, setLocalState, applyLiveSuper, setView: (v) => { view = v; }, setBooted: (b) => { booted = !!b; }, route, renderSide, renderSuper, renderPendingBar, dismissPending, setPendingOpen: (v) => { pendingOpen = !!v; renderPendingBar(); }, activePending, sendSuper, setReply, openToday, computeUnreadInfo, commitChatRead, updateSuperJump, maybeScheduleReadAtBottom, maybeAdvanceReadByScroll, hasReachedSkippedUnreadAnchor, canTrimOlderAtBottom, flushPendingChatRead, openThreadDrawer, closeThreadDrawer, setOlder: (arr) => { older = arr || []; invalidateEntryCaches(); }, setAnchorWin: (w) => { anchorWin = w || null; invalidateEntryCaches(); }, getAnchorWin: () => anchorWin, clearProgScroll: () => { programmaticScrollUntil = 0; }, getActiveCalicoRestore: () => activeCalicoRestore, getReadState: () => ({ readCursorId, serverReadCursorId, sessionUnreadMarkerId, skippedUnreadReturn, unreadAnchorApplied, pendingUnreadAnchorOnVisible }), resetReadState: (srv = '', loc = '') => { older = []; anchorWin = null; sup = { router: { status: 'idle' }, entries: [], workers: [], pending: [], pinned: [] }; pendingSays.length = 0; dismissedLocal.clear(); pickedReplyOpts.clear(); setReply(null); readCursorId = ''; serverReadCursorId = srv; sessionUnreadMarkerId = ''; skippedUnreadReturn = null; unreadAnchorApplied = false; pendingUnreadAnchorOnVisible = false; activeCalicoRestore = null; scrollByRoute.clear(); scrollByIdx.clear(); cancelInitialAnchor(); clearScrollReadTimer(); cancelPendingChatRead(); invalidateEntryCaches(); if (loc) localStorage.setItem('calico.chatReadEntryId', JSON.stringify(loc)); else localStorage.removeItem('calico.chatReadEntryId'); } };\n})();"
);
vm.runInContext(instrumented, ctx);

const mkEntry = (n, role, text, extra = {}) => ({
  id: "e" + n,
  role,
  thread: "chat:main",
  text,
  at: new Date(Date.now() - (50 - n) * 60000).toISOString(),
  ...extra,
});

(async () => {
  const T = ctx.__test;
  T.setBooted(true);
  T.setView("calico");

  // 1) First-time enablement (no cursor): sticks to bottom, NO unread divider, seeds cursor.
  fetchCalls.length = 0;
  serverLastRead = "";
  T.resetReadState("", "");
  const tenEntries = [];
  for (let i = 1; i <= 10; i++) tenEntries.push(mkEntry(i, i % 2 ? "user" : "calico", "msg " + i));
  T.setSup({ router: { status: "idle" }, entries: tenEntries, workers: [], pending: [], pinned: [] });
  T.renderSuper({ force: true, unreadAnchor: true });
  assert.ok(!threadBox.innerHTML.includes('id="unread-sep"'), "first-time open must not show unread divider");
  assert.equal(scroller.scrollTop, scroller.scrollHeight, "first-time open must stick to bottom");
  assert.equal(getEl("#super-jump").hidden, true, "jump pill hidden at bottom");
  await wait(520);
  assert.equal(serverLastRead, "e10", "first-time bottom visit must persist cursor e10");

  // 2) Substantive unread filtering + many unread (off-screen above bottom): anchors to divider with ~14px pad + shows pill.
  fetchCalls.length = 0;
  serverLastRead = "e4";
  T.resetReadState("", "");
  const manyEntries = [
    mkEntry(1, "user", "old u1"),
    mkEntry(2, "calico", "old c2"),
    mkEntry(3, "user", "old u3"),
    mkEntry(4, "calico", "last read c4"),
    mkEntry(5, "user", "own message after read"),
    mkEntry(6, "event", "派出 w1（codex）", { tone: "spawn", ref: "w1" }),
    mkEntry(7, "calico", "first unread calico reply"),
    mkEntry(8, "calico", "second unread calico reply"),
    mkEntry(9, "calico", "third unread calico reply"),
    mkEntry(10, "calico", "fourth unread calico reply"),
    mkEntry(11, "calico", "fifth unread calico reply"),
    mkEntry(12, "event", "w1 启动失败", { tone: "error", ref: "w1", counts_as_unread: true }),
  ];
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
  const info = T.computeUnreadInfo();
  assert.equal(info.firstUnreadId, "e7", "first substantive unread must skip user & spawn event");
  assert.equal(info.count, 6, "substantive unread count must include 5 calico + 1 error event");

  T.renderSuper({ force: true, unreadAnchor: true });
  assert.ok(threadBox.innerHTML.includes('id="unread-sep" data-first-unread="e7"'), "unread divider must sit above e7");
  const sepNode = layoutNodes.find((x) => x.isSep);
  assert.ok(sepNode, "layout must include unread-sep");
  const sepVisualTop = sepNode.y - scroller.scrollTop;
  assert.ok(sepVisualTop >= 12 && sepVisualTop <= 16, "divider top breathing room must be 12-16px, got " + sepVisualTop);
  assert.equal(getEl("#super-jump").hidden, false, "jump button must appear when anchored above bottom");
  // Already anchored at #unread-sep: Stage 2 pure circular button (no piled text), preserves exact count in aria-label.
  assert.equal(getEl("#super-jump").dataset.stage, "latest", "anchored at unread-sep switches to stage 2 (latest)");
  assert.equal(getEl("#super-jump").classList.contains("stage-unread"), false, "stage 2 omits stage-unread pill class");
  assert.equal(getEl("#super-jump-badge").hidden, true, "stage 2 keeps pure circular button without badge text");
  assert.equal(getEl("#super-jump").getAttribute("aria-label"), "跳到最新，余 6 条未读", "stage 2 aria-label preserves exact unread count");
  assert.equal(getEl("#super-jump").title, "跳到最新，余 6 条未读", "stage 2 title preserves exact unread count");
  assert.equal(getEl("#super-jump").classList.contains("has-unread"), true, "jump button must carry has-unread class");
  // Scrolled above #unread-sep: Stage 1 compact unread pill ("↓ 6 未读").
  const anchoredTop2 = scroller.scrollTop;
  scroller.scrollTop = 0;
  T.updateSuperJump();
  assert.equal(getEl("#super-jump").dataset.stage, "unread-start", "above unread-sep switches to stage 1 (unread-start)");
  assert.equal(getEl("#super-jump").classList.contains("stage-unread"), true, "stage 1 adds stage-unread pill class");
  assert.equal(getEl("#super-jump-badge").hidden, false, "stage 1 shows compact unread pill text");
  assert.equal(getEl("#super-jump-badge").textContent, "6 未读", "stage 1 shows compact 6 未读");
  assert.equal(getEl("#super-jump").getAttribute("aria-label"), "跳到未读开头，6 条未读", "stage 1 aria-label describes unread jump");
  // Stage 1 click glides back to #unread-sep without clearing unread, then flips to Stage 2.
  getEl("#super-jump").dispatch("click");
  await wait(30);
  assert.equal(serverLastRead, "e4", "stage 1 click must NOT prematurely advance server cursor");
  assert.ok(Math.abs(sepNode.y - scroller.scrollTop - 14) <= 2, "stage 1 click lands at #unread-sep (~14px pad)");
  assert.equal(getEl("#super-jump").dataset.stage, "latest", "after stage 1 lands, button switches to stage 2");
  scroller.scrollTop = anchoredTop2;
  T.updateSuperJump();
  await wait(520);
  assert.equal(fetchCalls.filter((c) => c.url === "/api/chat/read").length, 0, "must not advance cursor while stopped above bottom");

  // 3) In-place topic filter 0px scroll anchor preservation while stopped at unread anchor.
  const scrollBeforeDrawer = scroller.scrollTop;
  T.openThreadDrawer("e7", "e7", "e7");
  T.closeThreadDrawer({ immediate: true });
  assert.equal(scroller.scrollTop, scrollBeforeDrawer, "leaving a topic must restore the main chat's place");
  const drawerReads = fetchCalls.filter((c) => c.url === "/api/chat/read").map((c) => JSON.parse(c.body || "{}"));
  assert.equal(drawerReads.filter((p) => !p.topic).length, 0, "opening a topic must not advance the main read cursor");
  assert.equal(drawerReads.length, 1, "opening single non-topic e7 must report exactly one topic skip-read");
  assert.equal(drawerReads[0].entry_id, "e7", "drawer skip-read reports e7");
  assert.equal(drawerReads[0].topic, true, "drawer skip-read is topic:true, not a main cursor write");
  assert.equal(drawerReads[0].advance, true, "opening e7 drawer reports advance:true topic read");
  assert.equal(serverLastRead, "e4", "drawer topic skip-read keeps main read cursor at e4");

  // 4) Clicking jump button (Stage 2) scrolls to bottom and immediately advances server + local cursor.
  getEl("#super-jump").dispatch("click");
  await wait(30);
  assert.equal(serverLastRead, "e12", "clicking stage 2 jump button must immediately POST /api/chat/read to e12");
  assert.equal(JSON.parse(storage.get("calico.chatReadEntryId")), "e12", "localStorage cursor updated to e12");
  assert.equal(scroller.scrollTop, scroller.scrollHeight, "clicking stage 2 jump button must land at bottom");
  assert.equal(getEl("#super-jump").hidden, true, "jump button must hide at bottom");
  assert.equal(getEl("#super-jump-badge").hidden, true, "jump badge must hide after read");
  assert.equal(getEl("#super-jump-badge").textContent, "", "jump badge must clear after read");
  assert.equal(getEl("#super-jump").getAttribute("aria-label"), "跳到最新", "jump aria-label resets after read");

  // 4b) Scrolled up with 0 unread: pure circular icon button without badge text.
  scroller.scrollTop = 0;
  T.updateSuperJump();
  assert.equal(getEl("#super-jump").hidden, false, "jump button appears when scrolled up with 0 unread");
  assert.equal(getEl("#super-jump-badge").hidden, true, "badge stays hidden when 0 unread");
  assert.equal(getEl("#super-jump-badge").textContent, "", "no text rendered when 0 unread");
  assert.equal(getEl("#super-jump").classList.contains("has-unread"), false, "has-unread cleared when 0 unread");
  assert.equal(getEl("#super-jump").getAttribute("aria-label"), "跳到最新", "aria-label is 跳到最新 when 0 unread");
  scroller.scrollTop = scroller.scrollHeight;
  T.updateSuperJump();

  // 5) Simulated reload after reading: lands at bottom, NO unread divider, NO jump button.
  serverLastRead = "e12";
  T.resetReadState("", "");
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e12" });
  T.renderSuper({ force: true, unreadAnchor: true });
  assert.ok(!threadBox.innerHTML.includes('id="unread-sep"'), "reloading after read must not show unread divider");
  assert.equal(scroller.scrollTop, scroller.scrollHeight, "reloading after read must stick to bottom");
  assert.equal(getEl("#super-jump").hidden, true, "reloading after read keeps jump button hidden");

  // 6a) Single unread (0–1 threshold): silent zero-presence bottom stick without #unread-sep.
  fetchCalls.length = 0;
  serverLastRead = "e11";
  curRowHeight = 90;
  T.resetReadState("", "");
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e11" });
  T.renderSuper({ force: true, unreadAnchor: true });
  assert.ok(!threadBox.innerHTML.includes('id="unread-sep"'), "single unread stays silent without #unread-sep");
  assert.equal(scroller.scrollTop, scroller.scrollHeight, "single unread sticks directly to bottom");

  // 6a') Single unread longer than the screen: starts at its first line, still without a divider, and is read once
  //      scrolled to its end.
  serverLastRead = "e11";
  curRowHeight = 900;
  T.resetReadState("", "");
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e11" });
  T.renderSuper({ force: true, unreadAnchor: true });
  const longTop = () => layoutNodes.find((n) => n.id === "e12").y - 14;
  assert.ok(!threadBox.innerHTML.includes('id="unread-sep"'), "a long single unread gets no divider either");
  assert.equal(scroller.scrollTop, longTop(), "a long single unread starts at its first line");
  await wait(3000);
  assert.equal(serverLastRead, "e11", "its end not seen: still unread");
  T.clearProgScroll();
  scroller.scrollTop = scroller.scrollHeight - scroller.clientHeight;
  T.maybeAdvanceReadByScroll(scroller);
  await wait(520);
  assert.equal(serverLastRead, "e12", "scrolled to its end: read");

  // 6a'') The same message come while the tab was hidden: the chat starts at it once the tab is back.
  T.resetReadState("", "");
  serverLastRead = "e11";
  T.setSup({ router: { status: "idle" }, entries: manyEntries.slice(0, 11), workers: [], pending: [], pinned: [], last_read_entry_id: "e11" });
  T.renderSuper({ force: true, unreadAnchor: true });
  await wait(3000);
  docHidden = true;
  doc.dispatchDoc("visibilitychange");
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e11" });
  T.renderSuper();
  await wait(520);
  assert.equal(serverLastRead, "e11", "come while hidden: unread");
  docHidden = false;
  doc.dispatchDoc("visibilitychange");
  await wait(50);
  assert.equal(scroller.scrollTop, longTop(), "back in front: starts at what came meanwhile");
  doc.dispatchDoc("pointerdown"); // I am at it again: what follows is read as shown

  // 6b) Few unread (>= 2, fits at bottom): anti-annoyance boundary keeps bottom + subtle divider + debounced read.
  fetchCalls.length = 0;
  serverLastRead = "e10";
  curRowHeight = 90;
  T.resetReadState("", "");
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e10" });
  T.renderSuper({ force: true, unreadAnchor: true });
  assert.ok(threadBox.innerHTML.includes('id="unread-sep" data-first-unread="e11"'), "short >=2 unread still renders subtle divider");
  assert.equal(scroller.scrollTop, scroller.scrollHeight, "short unread visible at bottom must NOT pull viewport upward");
  await wait(520);
  assert.equal(serverLastRead, "e12", "short unread visible at bottom must advance read cursor after debounce");

  // 7) Background tab guard: hidden tab receiving new message at bottom must NOT advance read cursor.
  fetchCalls.length = 0;
  docHidden = true;
  const withE13 = [...manyEntries, mkEntry(13, "calico", "arrived while tab hidden")];
  T.setSup({ router: { status: "idle" }, entries: withE13, workers: [], pending: [], pinned: [], last_read_entry_id: "e12" });
  T.renderSuper();
  await wait(520);
  assert.equal(serverLastRead, "e12", "hidden tab must not auto-advance read cursor");
  docHidden = false;

  // 8) Sending a normal message while scrolled above unread preserves unread divider & cursor and surfaces unread-return pill;
  //    sending when already at bottom clears divider and advances cursor to the new entry.
  curRowHeight = 140;
  serverLastRead = "e4";
  T.resetReadState("", "");
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
  T.renderSuper({ force: true, unreadAnchor: true });
  assert.ok(threadBox.innerHTML.includes('id="unread-sep"'));
  await T.sendSuper("收到，继续", null, false);
  assert.equal(scroller.scrollTop, scroller.scrollHeight, "sending message while off-bottom still scrolls to bottom to confirm send");
  assert.ok(threadBox.innerHTML.includes('id="unread-sep"'), "off-bottom send with unread keeps unread divider intact");
  assert.equal(serverLastRead, "e4", "off-bottom send with unread must NOT clear skipped unread cursor");
  assert.equal(T.getReadState().readCursorId, "e4", "client read cursor stays at e4");
  assert.equal(getEl("#super-jump").hidden, false, "unread-return pill appears after skipping unreads");
  assert.equal(getEl("#super-jump").dataset.stage, "unread-return", "jump pill enters unread-return stage");
  assert.equal(getEl("#super-jump").classList.contains("stage-unread"), true, "unread-return reuses stage-unread pill style");
  assert.equal(getEl("#super-jump").classList.contains("stage-unread-up"), true, "unread-return rotates arrow upward");
  assert.equal(getEl("#super-jump-badge").textContent, "回到未读（6 条）", "unread-return pill shows count");
  assert.ok(getEl("#super-jump-badge").innerHTML.includes('<span class="sj-n">6</span>'), "unread-return wraps count in .sj-n for odometer roll");
  assert.equal(getEl("#super-jump").getAttribute("aria-label"), "回到未读（6 条）", "unread-return aria-label preserves exact count");
  assert.equal(getEl("#super-jump").title, "回到未读（6 条）", "unread-return title preserves exact count");
  // At bottom with no skipped unreads: sending advances cursor normally and clears divider.
  serverLastRead = "e12";
  T.resetReadState("", "");
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e12" });
  T.renderSuper({ force: true, unreadAnchor: true });
  await T.sendSuper("底部正常发一条", null, false);
  assert.ok(!threadBox.innerHTML.includes('id="unread-sep"'), "at-bottom send keeps unread divider absent");
  assert.equal(serverLastRead, "e" + saySeq, "at-bottom send advances server cursor to new entry");
  assert.equal(T.getReadState().skippedUnreadReturn, null, "at-bottom send without unread does not arm unread-return");
  assert.equal(getEl("#super-jump").hidden, true, "at-bottom send keeps jump pill hidden");

  // 9) Stale localStorage cursor higher than hub sequence is ignored cleanly.
  serverLastRead = "";
  T.resetReadState("", "e9999");
  T.setSup({ router: { status: "idle" }, entries: tenEntries, workers: [], pending: [], pinned: [] });
  T.renderSuper({ force: true, unreadAnchor: true });
  assert.ok(!threadBox.innerHTML.includes('id="unread-sep"'), "stale localStorage cursor must be discarded");
  assert.equal(scroller.scrollTop, scroller.scrollHeight, "stale cursor reset sticks to bottom");

  // 10) Unread > 99 caps Stage 1 badge display at 99+ 未读 while preserving exact count in aria-label/title.
  const hugeEntries = [mkEntry(1, "calico", "read baseline")];
  for (let i = 2; i <= 106; i++) hugeEntries.push(mkEntry(i, "calico", "unread " + i));
  serverLastRead = "e1";
  T.resetReadState("", "");
  T.setSup({ router: { status: "idle" }, entries: hugeEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e1" });
  T.renderSuper({ force: true, unreadAnchor: true });
  assert.equal(getEl("#super-jump").hidden, false, "jump button shown for 105 unread");
  assert.equal(getEl("#super-jump").getAttribute("aria-label"), "跳到最新，余 105 条未读", "stage 2 aria-label preserves exact 105 unread count");
  scroller.scrollTop = 0;
  T.updateSuperJump();
  assert.equal(getEl("#super-jump-badge").hidden, false, "stage 1 badge shown for 105 unread when scrolled above divider");
  assert.equal(getEl("#super-jump-badge").textContent, "99+ 未读", "stage 1 badge caps at 99+ 未读");
  assert.equal(getEl("#super-jump").getAttribute("aria-label"), "跳到未读开头，105 条未读", "stage 1 aria-label preserves exact 105 unread count");
  assert.equal(getEl("#super-jump").title, "跳到未读开头，105 条未读", "stage 1 title preserves exact 105 unread count");

  // 11) The unread count is part of the way into the main chat on every view; the bubble and the rail's button hold
  // only what needs an answer.
  const np = getEl("#nav-pending"), bubble = getEl("#gp-button");
  const index = fs.readFileSync(path.resolve(process.argv[1], "web/index.html"), "utf8");
  assert.match(index, /<a [^>]*id="nav-calico" href="#\/calico"(?:(?!<\/a>)[^])*<span id="nav-pending"/);
  serverLastRead = "e4";
  T.resetReadState("", "");
  T.setView("calico");
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
  T.renderSide();
  assert.equal(np.hidden, false, "unread remains accessible on main chat");
  assert.equal(bubble.hidden, true, "unread alone never shows a confirmation bubble");
  // The tab title and the installed app's badge count the main chat's unread with its to-do queue on every view, the
  // main chat open included; a row read in its conversation (out of order) no longer counts there.
  const titleBadge = () => [doc.title, appBadge];
  assert.deepEqual(titleBadge(), ["(6) Calico", 6], "the open main chat still counts its unread");
  T.getSup().read_entry_ids = ["e8"];
  T.renderSide();
  assert.deepEqual([...titleBadge(), np.textContent], ["(5) Calico", 5, "5"], "a row read out of order drops");
  T.getSup().read_entry_ids = undefined;

  // On non-main view (auto / pane / prefs / null mobile list) with 0 pending & 6 unread: neutral subtle unread pill.
  for (const otherView of ["auto", "pane", "prefs", null]) {
    T.setView(otherView);
    T.renderSide();
    assert.equal(np.hidden, false, "sidebar unread pill must show on view=" + String(otherView));
    assert.equal(np.classList.contains("attn"), false, "sidebar unread pill must not carry .attn class");
    assert.equal(np.textContent, "6", "sidebar unread pill shows exact unread count");
    assert.equal(np.title, "6 条未读", "sidebar unread pill title describes unread count");
    assert.equal(np.getAttribute("aria-label"), "6 条未读", "sidebar unread pill aria-label describes unread count");
  }

  // Unread > 99 on non-main view caps at 99+ while preserving exact count in title/aria-label.
  T.setView("auto");
  serverLastRead = "e1";
  T.resetReadState("", "");
  T.setSup({ router: { status: "idle" }, entries: hugeEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e1" });
  T.renderSide();
  assert.equal(np.hidden, false, "sidebar unread pill shown for 105 unread");
  assert.equal(np.textContent, "99+", "sidebar unread pill caps at 99+");
  assert.equal(np.title, "105 条未读", "sidebar unread title preserves exact 105 count");

  // A confirmation and a regular unread entry appear independently.
  T.setView("auto");
  serverLastRead = "e4";
  T.resetReadState("", "");
  const checkEntries = [
    mkEntry(1, "user", "hi"),
    mkEntry(2, "calico", "请去控制台手动续签证书", { check: true }),
    mkEntry(3, "calico", "另一条普通汇报"),
  ];
  T.setSup({
    router: { status: "idle" },
    entries: checkEntries,
    workers: [],
    pending: [{ id: "e2", at: checkEntries[1].at, summary: "请去控制台手动续签证书", check: true }],
    pinned: [],
    last_read_entry_id: "e1",
  });
  T.renderSide();
  assert.equal(bubble.hidden, false, "confirmation bubble shown");
  assert.equal(getEl("#gp-summary").textContent, "有一项等你确认");
  assert.equal(np.hidden, false, "ordinary unread still shown");
  assert.equal(np.textContent, "1", "pending e2 excluded from unread count");
  assert.equal(np.title, "1 条未读");
  assert.equal(getEl("#rail-calico").getAttribute("aria-description"), "1 条未读", "the collapsed rail's dot in words");
  assert.equal(getEl("#gp-rail").getAttribute("aria-label"), "待处理 · 1 项确认");
  assert.equal(getEl("#gp-badge").textContent, "1", "the collapsed rail counts what needs an answer");
  assert.deepEqual(titleBadge(), ["(2) Calico", 2], "e2, unread and pending, counts once; e3 with it");
  T.commitChatRead("e3", { immediate: true });
  assert.deepEqual(titleBadge(), ["(1) Calico", 1], "a read moves it at once; e2, seen but not settled, stays");

  // Cross-device read cursor update from server (e.g. Feishu reply) clears non-main sidebar unread pill.
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e12" });
  T.renderSide();
  assert.equal(np.hidden, true, "advancing server last_read_entry_id clears sidebar unread pill");
  assert.equal(getEl("#rail-calico").getAttribute("aria-description"), "");
  assert.deepEqual(titleBadge(), ["Calico", 0], "nothing left: plain title, badge cleared");
  doc.title = "a.md · Calico";
  T.setView("file");
  T.renderSide();
  assert.equal(doc.title, "a.md · Calico", "the file reader keeps its own title");

  // 12) P0 Web copy unification (已处理 / 待处理 / 标为已处理) + pure --check survives unquoted user send.
  T.setView("calico");
  serverLastRead = "e1";
  T.resetReadState("", "");
  const p0Entries = [
    mkEntry(1, "user", "巡检一下"),
    mkEntry(2, "calico", "测试环境证书将于明天到期，请在控制台续签", { check: true }),
  ];
  T.setSup({
    router: { status: "idle" },
    entries: p0Entries,
    workers: [],
    pending: [{ id: "e2", at: p0Entries[1].at, summary: "测试环境证书将于明天到期，请在控制台续签", check: true }],
    pinned: [],
    last_read_entry_id: "e1",
  });
  T.renderSuper({ force: true });
  // #t16866: the UNCLICKED --check card is an action: hollow box glyph +
  // explicit「标为已处理」label in .reply-ack, and it must NOT carry the
  // completed-check glyph or the done copy inside the button.
  const p0ThreadHtml = threadBox.innerHTML;
  assert.ok(p0ThreadHtml.includes('data-ack="e2"'), "pending check button keeps data-ack hook");
  assert.ok(p0ThreadHtml.includes('class="reply-ack"'), "pending check button uses .reply-ack");
  assert.ok(p0ThreadHtml.includes('class="reply-ack-box"') && p0ThreadHtml.includes('<circle cx="12" cy="12" r="8"/>'), "pending check button uses hollow circle icon");
  assert.ok(p0ThreadHtml.includes("标为已处理"), "pending check button reads 标为已处理");
  assert.ok(!p0ThreadHtml.includes("reply-ack-done"), "unclicked card must not render the settled receipt");
  assert.ok(!p0ThreadHtml.includes("M5 12.5l4.5 4.5L19 7.5"), "unclicked card must not use the completed check glyph");
  assert.ok(!p0ThreadHtml.includes("已处理</button>"), "pending button must not use the done label");
  assert.ok(!p0ThreadHtml.includes("已看</button>"), "check button must not read 已看");
  const pendingBarHtml = getEl("#pending-bar").innerHTML;
  assert.ok(pendingBarHtml.includes(">待处理<"), "pending bar must read 待处理");
  assert.ok(!pendingBarHtml.includes("待你确认"), "pending bar must not read 待你确认");
  // Single-item collapsed bar now exposes the same hollow-check one-click done.
  assert.ok(pendingBarHtml.includes('class="pending-done" data-dismiss="e2"'), "single bar uses .pending-done data-dismiss");
  assert.ok(pendingBarHtml.includes('<circle cx="12" cy="12" r="8"/>'), "single bar done button uses hollow circle icon");
  assert.ok(pendingBarHtml.includes('title="标为已处理"') && pendingBarHtml.includes('aria-label="标为已处理"'), "pending done control must use 标为已处理 title/aria");
  assert.ok(!pendingBarHtml.includes('class="pending-x" data-dismiss'), "dismiss control no longer uses the X button class");

  // Unquoted user send must NOT optimistically clear pure --check item.
  await T.sendSuper("顺便问下构建状态", null, false);
  assert.equal(T.activePending().length, 1, "pure --check must stay active after unquoted sendSuper");
  assert.equal(T.activePending()[0].id, "e2", "e2 remains pending after unquoted sendSuper");

  // Legacy hub fallback (without sup.pending array) also keeps pure --check across unquoted user message.
  const legacyEntries = [
    mkEntry(1, "calico", "请去审批后台点一下通过", { check: true }),
    mkEntry(2, "user", "顺便跑下测试"),
  ];
  T.resetReadState("", "");
  T.setSup({ router: { status: "idle" }, entries: legacyEntries, workers: [], pinned: [] });
  T.renderSuper({ force: true });
  const legacyHtml = threadBox.innerHTML;
  assert.ok(legacyHtml.includes('data-ack="e1"') && legacyHtml.includes("标为已处理") && legacyHtml.includes('class="reply-ack-box"') && legacyHtml.includes('<circle cx="12" cy="12" r="8"/>'), "legacy fallback keeps pure --check actionable with hollow circle icon + 标为已处理");
  assert.ok(!legacyHtml.includes("已处理</button>"), "legacy fallback must not render the old done-label button");

  // 12b) #t16866 end-to-end state sync: expanded bar rows each carry a light
  //      one-click done control; dismissing one posts the unchanged
  //      /api/super/dismiss contract, removes the row in place, flips the
  //      message to the quiet settled receipt and decrements the count;
  //      dismissing all hides the bar at zero.
  fetchCalls.length = 0;
  const uxEntries = [
    mkEntry(1, "user", "今天三件事都点一下"),
    mkEntry(2, "calico", "续签证书", { check: true }),
    mkEntry(3, "calico", "审批后台通过", { check: true }),
    mkEntry(4, "calico", "重启构建机", { check: true }),
  ];
  T.resetReadState("", "");
  T.setSup({
    router: { status: "idle" },
    entries: uxEntries,
    workers: [],
    pending: [
      { id: "e2", at: uxEntries[1].at, summary: "续签证书", check: true },
      { id: "e3", at: uxEntries[2].at, summary: "审批后台通过", check: true },
      { id: "e4", at: uxEntries[3].at, summary: "重启构建机", check: true },
    ],
    pinned: [],
    last_read_entry_id: "e1",
  });
  T.renderSuper({ force: true });
  let uxBar = getEl("#pending-bar").innerHTML;
  assert.ok(uxBar.includes('data-toggle-pending'), "multi-item bar offers expand toggle");
  assert.ok(uxBar.includes('class="pending-count">3<'), "collapsed bar count reads 3");
  assert.equal(getEl("#pending-list").hidden, true, "pending list starts collapsed");
  T.setPendingOpen(true);
  let uxList = getEl("#pending-list").innerHTML;
  for (const uxId of ["e2", "e3", "e4"]) {
    assert.ok(uxList.indexOf('class="pending-done" data-dismiss="' + uxId + '"') !== -1, "row " + uxId + " has pending-done dismiss");
    assert.ok(uxList.indexOf('aria-label="标为已处理"') !== -1, "row " + uxId + " done control labelled");
  }
  assert.equal((uxList.match(/data-dismiss="/g) || []).length, 3, "exactly 3 row dismiss buttons");
  assert.ok(uxList.includes('<circle cx="12" cy="12" r="8"/>'), "row done buttons use hollow circle icon");
  await T.dismissPending("e2");
  await wait(0);
  const dismissCalls = fetchCalls.filter((c) => c.url === "/api/super/dismiss");
  assert.equal(dismissCalls.length, 1, "one dismiss POST per click");
  assert.equal(dismissCalls[0].method, "POST", "dismiss uses POST");
  assert.equal(dismissCalls[0].body, JSON.stringify({ id: "e2" }), "dismiss body stays {id:e2} protocol");
  assert.equal(T.activePending().length, 2, "pending count drops to 2 after one dismiss");
  assert.ok(!T.activePending().some((p) => p.id === "e2"), "e2 leaves active pending");
  T.renderSuper({ force: true });
  const uxThread = threadBox.innerHTML;
  assert.ok(uxThread.includes("reply-ack-done"), "dismissed message renders quiet settled receipt");
  const e2At = uxThread.indexOf('data-entry="e2"');
  const e2Slice = uxThread.slice(e2At, e2At + 700);
  assert.ok(e2Slice.includes("reply-ack-done-ico") && e2Slice.includes("已处理"), "e2 settled marker is check + 已处理");
  assert.ok(!e2Slice.includes('data-ack="e2"'), "e2 pending action button removed after dismiss");
  assert.ok(uxThread.includes('data-ack="e3"') && uxThread.includes('data-ack="e4"'), "e3/e4 still show pending action buttons");
  uxList = getEl("#pending-list").innerHTML;
  assert.equal((uxList.match(/data-dismiss="/g) || []).length, 2, "expanded list re-renders with 2 rows");
  assert.ok(!uxList.includes('data-dismiss="e2"'), "e2 row removed in place without navigation");
  uxBar = getEl("#pending-bar").innerHTML;
  assert.ok(uxBar.includes('class="pending-count">2<'), "bar count syncs to 2");
  await T.dismissPending("e3");
  await T.dismissPending("e4");
  await wait(0);
  T.renderSuper({ force: true });
  assert.equal(T.activePending().length, 0, "all dismissed → active pending zero");
  assert.equal(getEl("#pending-wrap").hidden, true, "pending wrap hidden at zero");
  assert.equal(getEl("#pending-list").hidden, true, "pending list hidden at zero");
  assert.ok((threadBox.innerHTML.match(/reply-ack-done/g) || []).length >= 3, "all three check messages show settled receipts");

  // 13) #t8536 Reload scroll-anchor stability against async image expansion & short-unread fitsAtBottom rule.
  // 13a) Reload with NO unread: async image loads expand scrollHeight by +1800px -> stays glued to bottom!
  curRowHeight = 140;
  serverLastRead = "e12";
  T.resetReadState("", "");
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e12" });
  T.renderSuper({ force: true, unreadAnchor: true });
  assert.equal(scroller.scrollTop, scroller.scrollHeight, "initial reload with no unread lands at bottom");
  const initialBottomH = scroller.scrollHeight;
  scroller.scrollHeight = initialBottomH + 900;
  threadBox.dispatch("load", { target: { tagName: "IMG" } });
  assert.equal(scroller.scrollTop, initialBottomH + 900, "img load keeps viewport glued to bottom during initial settle");
  scroller.scrollHeight = initialBottomH + 1800;
  for (const ro of resizeObservers) ro.fire();
  assert.equal(scroller.scrollTop, initialBottomH + 1800, "ResizeObserver keeps viewport glued to bottom during initial settle");

  // 13b) Reload WITH off-screen unread: images ABOVE #unread-sep expand by +1200px -> #unread-sep stays locked at UNREAD_TOP_PAD (14px)!
  curRowHeight = 140;
  serverLastRead = "e4";
  T.resetReadState("", "");
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
  T.renderSuper({ force: true, unreadAnchor: true });
  const sepBeforeGrow = layoutNodes.find((x) => x.isSep);
  assert.ok(sepBeforeGrow);
  assert.equal(sepBeforeGrow.y - scroller.scrollTop, 14, "initial unread divider locked at 14px");
  for (const n of layoutNodes) {
    if (n.y >= sepBeforeGrow.y) n.y += 1200;
  }
  scroller.scrollHeight += 1200;
  threadBox.dispatch("load", { target: { tagName: "IMG" } });
  assert.equal(sepBeforeGrow.y - scroller.scrollTop, 14, "after images above expand +1200px, #unread-sep stays locked at 14px");

  // 13c) User manual scroll (wheel / touchstart / pointerdown / ArrowUp) IMMEDIATELY releases lock (never fights user).
  const userScrolledTo = 180;
  scroller.dispatch("wheel", { deltaY: -80 });
  scroller.scrollTop = userScrolledTo;
  for (const n of layoutNodes) {
    if (n.y >= sepBeforeGrow.y) n.y += 400;
  }
  scroller.scrollHeight += 400;
  threadBox.dispatch("load", { target: { tagName: "IMG" } });
  for (const ro of resizeObservers) ro.fire();
  assert.equal(scroller.scrollTop, userScrolledTo, "manual wheel immediately releases initial anchor lock so later img loads never hijack scroll");

  // 13d) Short-unread boundary (sepTop - UNREAD_TOP_PAD >= maxTop): 3 short unread messages totaling ~380px (< 600px viewport)
  // MUST evaluate fitsAtBottom = true and stick cleanly to bottom instead of stopping mid-air!
  curRowHeight = 90;
  serverLastRead = "e9";
  T.resetReadState("", "");
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e9" });
  T.renderSuper({ force: true, unreadAnchor: true });
  const shortSep = layoutNodes.find((x) => x.isSep);
  assert.ok(shortSep, "3-msg short unread still renders divider");
  const shortMaxTop = Math.max(0, scroller.scrollHeight - scroller.clientHeight);
  assert.ok(shortSep.y - 14 >= shortMaxTop, "precondition: #unread-sep sits inside bottom-scrolled viewport");
  assert.equal(scroller.scrollTop, scroller.scrollHeight, "short unread fitting in viewport sticks cleanly to bottom");

  // 14) #t8739 Clicking --opt option while unread / scrolled above bottom MUST NOT jump to bottom or mark lower unreads as read.
  // Drain any pending async /api/chat/read microtasks from earlier synchronous subtests before resetting state.
  await wait(20);
  assert.ok(cssSrc.includes(".reply-receipt") && cssSrc.includes(".rr-lbl"), "CSS must style inline collapsible .reply-receipt feedback");
  const makeOptClickTarget = (entryId, optText) => {
    const grp = makeEl("opt-grp-" + entryId);
    grp.dataset.entry = entryId;
    const btn = makeEl("opt-btn-" + entryId);
    btn.dataset.opt = optText;
    grp._qsa = { button: [btn] };
    btn.closest = (sel) => (sel.includes(".reply-opt[data-opt]") ? btn : sel === ".reply-opts[data-entry]" ? grp : null);
    return { btn, grp };
  };

  // 14a) Unread below viewport: clicking --opt on e7 keeps 0px scroll drift, keeps unread cursor/divider/jump badge, shows inline 已选择 feedback,
  // and subsequent SSE delivery + new Calico reply ticks badge 6 -> 7 with 0px drift.
  simOptHeights = true;
  curRowHeight = 140;
  fetchCalls.length = 0;
  serverLastRead = "e4";
  T.resetReadState("", "");
  const optUnreadEntries = manyEntries.map((x) => (
    x.id === "e7" ? { ...x, options: ["按方案 A 推进", "先观望"] } : x
  ));
  T.setSup({
    router: { status: "idle", alive: true },
    entries: optUnreadEntries,
    workers: [],
    pending: [{ id: "e7", at: optUnreadEntries[6].at, summary: "first unread calico reply", options: ["按方案 A 推进", "先观望"] }],
    pinned: [],
    last_read_entry_id: "e4",
  });
  T.renderSuper({ force: true, unreadAnchor: true });
  const scrollBeforeOpt = scroller.scrollTop;
  const distBeforeOpt = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
  assert.ok(distBeforeOpt > 200, "precondition: substantial unread stream sits below viewport, dist=" + distBeforeOpt);
  assert.ok(threadBox.innerHTML.includes('data-opt="按方案 A 推进"'), "e7 renders clickable option buttons");

  const click14a = makeOptClickTarget("e7", "按方案 A 推进");
  threadBox.dispatch("click", { target: click14a.btn });
  await wait(40);

  const sayCalls14a = fetchCalls.filter((c) => c.url === "/api/super/say");
  assert.equal(sayCalls14a.length, 1, "option click posts /api/super/say once");
  assert.equal(JSON.parse(sayCalls14a[0].body).text, "按方案 A 推进");
  assert.equal(JSON.parse(sayCalls14a[0].body).re, "e7");
  assert.equal(JSON.parse(sayCalls14a[0].body).pick, true, "pure option click sends pick=true");
  assert.equal(scroller.scrollTop, scrollBeforeOpt, "clicking --opt with unreads below must keep 0px scroll drift");
  const optReads14a = fetchCalls.filter((c) => c.url === "/api/chat/read").map((c) => JSON.parse(c.body || "{}"));
  assert.equal(optReads14a.filter((p) => !p.topic).length, 0, "clicking --opt above bottom must NOT POST main-cursor /api/chat/read");
  assert.equal(optReads14a.filter((p) => p.topic && p.advance !== false).length, 0, "clicking --opt above bottom may only report topic:true,advance:false");
  assert.equal(serverLastRead, "e4", "server read cursor stays at e4");
  assert.equal(T.getReadState().readCursorId, "e4", "client read cursor stays at e4");
  assert.ok(threadBox.innerHTML.includes('id="unread-sep" data-first-unread="e7"'), "unread divider stays intact above e7");
  assert.equal(getEl("#super-jump").hidden, false, "jump pill stays visible after off-bottom opt click");
  assert.equal(getEl("#super-jump").getAttribute("aria-label"), "跳到最新，余 6 条未读", "unread count remains 6 until user reads lower messages");
  assert.ok(threadBox.innerHTML.includes('class="reply-receipt') && threadBox.innerHTML.includes("已选：") && threadBox.innerHTML.includes("按方案 A 推进"), "e7 shows settled inline receipt");
  assert.ok(!threadBox.innerHTML.includes('data-opt="按方案 A 推进"'), "e7 option buttons collapse after selection");

  // SSE delivers persisted e7.pick + new Calico follow-up below viewport (no user bubble): still 0px scroll drift and unread ticks 6 -> 7.
  const calicoFollowId = "e" + (++saySeq);
  const afterSseEntries = [
    ...optUnreadEntries.map((x) => (x.id === "e7" ? { ...x, pick: { state: "picked", text: "按方案 A 推进", at: new Date().toISOString() } } : x)),
    mkEntry(parseInt(calicoFollowId.slice(1), 10), "calico", "收到，已按方案 A 启动处理。", { re: { entry: "e7", who: "你选择了", text: "「按方案 A 推进」" } }),
  ];
  T.setSup({
    router: { status: "idle", alive: true },
    entries: afterSseEntries,
    workers: [],
    pending: [],
    pinned: [],
    last_read_entry_id: "e4",
  });
  T.renderSuper();
  await wait(30);
  assert.equal(scroller.scrollTop, scrollBeforeOpt, "SSE echo + Calico follow-up keep 0px scroll drift");
  assert.equal(serverLastRead, "e4", "SSE echo does not advance read cursor");
  assert.equal(getEl("#super-jump").getAttribute("aria-label"), "跳到最新，余 7 条未读", "new Calico reply increments unread count 6 -> 7");
  assert.ok(threadBox.innerHTML.includes("reply-receipt") && threadBox.innerHTML.includes("按方案 A 推进"), "inline receipt persists cleanly after SSE");

  // Clicking jump button afterwards scrolls to bottom and advances read cursor to the latest reply.
  getEl("#super-jump").dispatch("click");
  await wait(30);
  assert.equal(scroller.scrollTop, scroller.scrollHeight, "jump pill still takes user to bottom on demand");
  assert.equal(serverLastRead, calicoFollowId, "jump pill advances read cursor to latest message");

  // 14b) Scrolled up in history with 0 unread (long stream below viewport): clicking --opt keeps 0px drift and does not jump to bottom.
  fetchCalls.length = 0;
  serverLastRead = "e12";
  T.resetReadState("", "");
  T.setSup({
    router: { status: "idle", alive: true },
    entries: optUnreadEntries,
    workers: [],
    pending: [{ id: "e7", at: optUnreadEntries[6].at, summary: "first unread calico reply", options: ["按方案 A 推进", "先观望"] }],
    pinned: [],
    last_read_entry_id: "e12",
  });
  T.renderSuper({ force: true, unreadAnchor: true });
  const e7Node14b = layoutNodes.find((x) => x.id === "e7");
  assert.ok(e7Node14b);
  scroller.scrollTop = Math.max(0, e7Node14b.y - 80);
  const scroll14b = scroller.scrollTop;
  assert.ok(scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight > 200, "precondition: scrolled up far above bottom");
  const click14b = makeOptClickTarget("e7", "先观望");
  threadBox.dispatch("click", { target: click14b.btn });
  await wait(40);
  assert.equal(scroller.scrollTop, scroll14b, "0-unread scrolled-up history opt click keeps 0px drift");
  const optReads14b = fetchCalls.filter((c) => c.url === "/api/chat/read").map((c) => JSON.parse(c.body || "{}"));
  assert.equal(optReads14b.filter((p) => !p.topic).length, 0, "0-unread scrolled-up opt click does not advance read cursor");
  assert.equal(optReads14b.filter((p) => p.topic && p.advance !== false).length, 0, "0-unread scrolled-up opt click may only report topic:true,advance:false");
  assert.ok(threadBox.innerHTML.includes("先观望") && threadBox.innerHTML.includes("reply-receipt"), "0-unread scrolled-up opt click shows inline receipt");

  // 14c) Partially above-top clicked message (e7.top < -4) anchors to e7 itself (0px drift even as e7 height shrinks by 20px!).
  fetchCalls.length = 0;
  serverLastRead = "e4";
  T.resetReadState("", "");
  T.setSup({
    router: { status: "idle", alive: true },
    entries: optUnreadEntries,
    workers: [],
    pending: [{ id: "e7", at: optUnreadEntries[6].at, summary: "first unread calico reply", options: ["按方案 A 推进", "先观望"] }],
    pinned: [],
    last_read_entry_id: "e4",
  });
  T.renderSuper({ force: true, unreadAnchor: true });
  const e7Node14c = layoutNodes.find((x) => x.id === "e7");
  assert.ok(e7Node14c);
  // Scroll so e7's top is 40px ABOVE viewport top while its bottom/options are visible inside viewport.
  scroller.scrollTop = e7Node14c.y + 40;
  const scroll14c = scroller.scrollTop;
  const click14c = makeOptClickTarget("e7", "按方案 A 推进");
  threadBox.dispatch("click", { target: click14c.btn });
  await wait(40);
  assert.equal(scroller.scrollTop, scroll14c, "partially above-top clicked option message keeps exact 0px scrollTop drift despite height collapse");

  // 14d) /api/super/say failure rolls back .reply-picked, restores clickable buttons, and keeps 0px scroll drift.
  fetchCalls.length = 0;
  sayFail = true;
  serverLastRead = "e4";
  T.resetReadState("", "");
  T.setSup({
    router: { status: "idle", alive: true },
    entries: optUnreadEntries,
    workers: [],
    pending: [{ id: "e7", at: optUnreadEntries[6].at, summary: "first unread calico reply", options: ["按方案 A 推进", "先观望"] }],
    pinned: [],
    last_read_entry_id: "e4",
  });
  T.renderSuper({ force: true, unreadAnchor: true });
  const scroll14d = scroller.scrollTop;
  const click14d = makeOptClickTarget("e7", "按方案 A 推进");
  threadBox.dispatch("click", { target: click14d.btn });
  await wait(40);
  sayFail = false;
  assert.equal(scroller.scrollTop, scroll14d, "failed off-bottom opt click keeps 0px scroll drift");
  assert.ok(threadBox.innerHTML.includes('data-opt="按方案 A 推进"'), "failed opt click restores clickable buttons");
  assert.ok(!threadBox.innerHTML.includes("reply-receipt"), "failed opt click clears inline receipt");

  // 14e) Already at bottom (atBottom): clicking --opt sticks naturally to bottom, advances read cursor to e12, and collapses to silent .reply-receipt (no user bubble).
  fetchCalls.length = 0;
  serverLastRead = "e11";
  T.resetReadState("", "");
  const botOptEntries = manyEntries.map((x) => (
    x.id === "e12" ? mkEntry(12, "calico", "要立刻发布吗？", { options: ["立刻发布", "稍后再发"] }) : x
  ));
  T.setSup({
    router: { status: "idle", alive: true },
    entries: botOptEntries,
    workers: [],
    pending: [{ id: "e12", at: botOptEntries[11].at, summary: "要立刻发布吗？", options: ["立刻发布", "稍后再发"] }],
    pinned: [],
    last_read_entry_id: "e11",
  });
  T.renderSuper({ force: true, unreadAnchor: true });
  scroller.scrollTop = scroller.scrollHeight - scroller.clientHeight;
  const click14e = makeOptClickTarget("e12", "立刻发布");
  threadBox.dispatch("click", { target: click14e.btn });
  await wait(40);
  assert.equal(scroller.scrollTop, scroller.scrollHeight, "at-bottom opt click sticks smoothly to bottom");
  assert.equal(serverLastRead, "e12", "at-bottom silent opt click advances read cursor to the decision entry e12");
  assert.ok(threadBox.innerHTML.includes("reply-receipt") && threadBox.innerHTML.includes("立刻发布"), "at-bottom opt click collapses to silent receipt without adding a user bubble");

  // 14f) Inside in-place topic filter while main chat has unreads below: card collapses in-place to .reply-receipt,
  // unread cursor stays untouched, and exiting topic filter restores main chat scroll position.
  fetchCalls.length = 0;
  serverLastRead = "e4";
  T.resetReadState("", "");
  T.setSup({
    router: { status: "idle", alive: true },
    entries: optUnreadEntries,
    workers: [],
    pending: [{ id: "e7", at: optUnreadEntries[6].at, summary: "first unread calico reply", options: ["按方案 A 推进", "先观望"] }],
    pinned: [],
    last_read_entry_id: "e4",
  });
  T.renderSuper({ force: true, unreadAnchor: true });
  const mainScrollBeforeDrawerOpt = scroller.scrollTop;
  T.openThreadDrawer("e7", "e7", "e7");
  const click14f = makeOptClickTarget("e7", "按方案 A 推进");
  threadBox.dispatch("click", { target: click14f.btn });
  await wait(40);
  assert.equal(serverLastRead, "e4", "clicking --opt inside topic filter does not advance main unread cursor");
  assert.ok(threadBox.innerHTML.includes("reply-receipt") && threadBox.innerHTML.includes("按方案 A 推进"), "topic filter collapses card in-place into receipt");
  T.closeThreadDrawer({ immediate: true });
  assert.equal(scroller.scrollTop, mainScrollBeforeDrawerOpt, "exiting topic filter restores main stream scroll position");

  // 14g) Direct non-in-place scrollBottom send while off-bottom with unread scrolls to bottom, preserves unread cursor, and surfaces unread-return pill.
  fetchCalls.length = 0;
  serverLastRead = "e4";
  T.resetReadState("", "");
  T.setSup({
    router: { status: "idle", alive: true },
    entries: optUnreadEntries,
    workers: [],
    pending: [],
    pinned: [],
    last_read_entry_id: "e4",
  });
  T.renderSuper({ force: true, unreadAnchor: true });
  await T.sendSuper("我补充一句自定义意见", { entry: "e7", who: "Calico", text: "first unread calico reply" }, true);
  assert.equal(scroller.scrollTop, scroller.scrollHeight, "scrollBottom send with quote still scrolls to bottom");
  assert.equal(serverLastRead, "e4", "scrollBottom send while off-bottom with unread preserves skipped unread cursor");
  assert.equal(getEl("#super-jump").dataset.stage, "unread-return", "scrollBottom send over unread arms unread-return pill");
  simOptHeights = false;

  // 15) P0-1 & P2-1: Leaving #/calico clears activeCalicoRestore; returning via forward click
  // with cross-device cursor advance + new unreads ignores stale scrollByRoute and anchors to new unread.
  curRowHeight = 140;
  fetchCalls.length = 0;
  serverLastRead = "e4";
  T.resetReadState("", "");
  T.setView("calico");
  ctx.location.hash = "#/calico";
  ctx.history.state = { calicoIdx: 1 };
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
  T.renderSuper({ force: true, unreadAnchor: true });
  assert.ok(T.getActiveCalicoRestore()?.unreadSep, "precondition: activeCalicoRestore armed on unread anchor");
  // Leave #/calico to #/auto
  T.clearProgScroll();
  ctx.location.hash = "#/auto";
  ctx.history.state = null;
  T.route();
  assert.equal(T.getActiveCalicoRestore(), null, "leaving #/calico must clear activeCalicoRestore");
  // Server advances read cursor cross-device to e12 and pushes new unreads e13..e20.
  const newerBatch = [...manyEntries];
  for (let i = 13; i <= 20; i++) newerBatch.push(mkEntry(i, "calico", "fresh unread " + i));
  serverLastRead = "e12";
  T.setSup({ router: { status: "idle" }, entries: newerBatch, workers: [], pending: [], pinned: [], last_read_entry_id: "e12" });
  // Forward click back to #/calico (history.state = null)
  ctx.location.hash = "#/calico";
  ctx.history.state = null;
  T.route();
  assert.ok(threadBox.innerHTML.includes('id="unread-sep" data-first-unread="e13"'), "returning to #/calico must move divider to new first unread e13");
  const sep15 = layoutNodes.find((x) => x.isSep);
  assert.ok(sep15 && sep15.y - scroller.scrollTop >= 12 && sep15.y - scroller.scrollTop <= 16, "divider e13 anchored at 14px, got " + (sep15 ? sep15.y - scroller.scrollTop : "none"));

  // 16) P0-1 single-device: scrolled up in history -> leave #/calico -> new unreads -> forward click #/calico lands on new unread.
  T.clearProgScroll();
  serverLastRead = "e20";
  T.resetReadState("", "");
  T.setView("calico");
  ctx.location.hash = "#/calico";
  ctx.history.state = { calicoIdx: 3 };
  T.setSup({ router: { status: "idle" }, entries: newerBatch, workers: [], pending: [], pinned: [], last_read_entry_id: "e20" });
  T.renderSuper({ force: true, unreadAnchor: true });
  // Scroll up slightly to e10 then leave to #/auto
  const e10Node16 = layoutNodes.find((x) => x.id === "e10");
  scroller.scrollTop = e10Node16.y;
  T.clearProgScroll();
  ctx.location.hash = "#/auto";
  ctx.history.state = null;
  T.route();
  const batch16 = [...newerBatch];
  for (let i = 21; i <= 28; i++) batch16.push(mkEntry(i, "calico", "brand new unread " + i));
  T.setSup({ router: { status: "idle" }, entries: batch16, workers: [], pending: [], pinned: [], last_read_entry_id: "e20" });
  ctx.location.hash = "#/calico";
  ctx.history.state = null;
  T.route();
  assert.ok(threadBox.innerHTML.includes('id="unread-sep" data-first-unread="e21"'), "forward click with new unreads must jump to e21 instead of old e10 snapshot");
  const sep16 = layoutNodes.find((x) => x.isSep);
  assert.ok(sep16 && sep16.y - scroller.scrollTop >= 12 && sep16.y - scroller.scrollTop <= 16, "e21 anchored at ~14px");

  // 17) P0-3: Background tab receives >1 screen SSE unreads -> must NOT scroll to bottom or auto-mark read on foreground!
  fetchCalls.length = 0;
  serverLastRead = "e20";
  T.resetReadState("", "");
  T.setView("calico");
  T.setSup({ router: { status: "idle" }, entries: newerBatch, workers: [], pending: [], pinned: [], last_read_entry_id: "e20" });
  T.renderSuper({ force: true, unreadAnchor: true });
  const bottomBeforeHide = scroller.scrollTop;
  docHidden = true;
  T.setSup({ router: { status: "idle" }, entries: batch16, workers: [], pending: [], pinned: [], last_read_entry_id: "e20" });
  T.renderSuper();
  assert.ok(scroller.scrollTop < scroller.scrollHeight - scroller.clientHeight, "hidden tab must NOT jump to bottom over new unreads");
  assert.equal(scroller.scrollTop, bottomBeforeHide, "hidden tab keeps scrollTop steady before foreground");
  assert.equal(T.getReadState().pendingUnreadAnchorOnVisible, true, "hidden tab arms pendingUnreadAnchorOnVisible");
  // Foreground tab -> visibilitychange must anchor at #unread-sep (e21) and NOT mark read.
  docHidden = false;
  doc.dispatchDoc("visibilitychange");
  await wait(520);
  const sep17 = layoutNodes.find((x) => x.isSep);
  assert.ok(sep17 && sep17.y - scroller.scrollTop >= 12 && sep17.y - scroller.scrollTop <= 16, "returning to foreground anchors #unread-sep at 14px");
  assert.equal(serverLastRead, "e20", "returning to foreground with >1 screen unreads must NOT silently mark all read");
  assert.equal(getEl("#super-jump").getAttribute("aria-label"), "跳到最新，余 8 条未读", "jump aria-label reflects 8 unreads");

  // 18) P0-2: (a) A message sent in a topic leaves the main chat's cursor;
  // (b) Scrolling unread messages past top of viewport (bottom <= top + 24) advances read cursor to highest scrolled-past unread.
  fetchCalls.length = 0;
  serverLastRead = "e10";
  T.resetReadState("", "");
  T.setView("calico");
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e10" });
  T.renderSuper({ force: true, unreadAnchor: true });
  scroller.scrollTop = scroller.scrollHeight - scroller.clientHeight;
  T.openThreadDrawer("e11", "e11", "e11");
  getEl("#super-input").value = "话题内回复一条";
  getEl("#super-composer").dispatch("submit");
  await wait(40);
  assert.equal(serverLastRead, "e10", "a message sent in a topic says nothing of what was read in the main chat");
  T.closeThreadDrawer({ immediate: true });

  // 18b) Scroll-past watermark advance while reading long unread batch (stopped above bottom).
  fetchCalls.length = 0;
  serverLastRead = "e4";
  T.resetReadState("", "");
  T.setView("calico");
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
  T.renderSuper({ force: true, unreadAnchor: true });
  // Simulate user manually scrolling down past e7 and e8, stopping at e9 (still well above bottom).
  scroller.dispatch("wheel", { deltaY: 300 });
  T.clearProgScroll();
  const e9Node18 = layoutNodes.find((x) => x.id === "e9");
  scroller.scrollTop = e9Node18.y;
  T.maybeAdvanceReadByScroll();
  await wait(520);
  assert.equal(serverLastRead, "e8", "scrolling past e7 & e8 must advance server read cursor to e8");
  assert.equal(getEl("#super-jump").getAttribute("aria-label"), "跳到最新，余 4 条未读", "remaining unread drops 6 -> 4 (e9..e12)");

  // 19) P1-1: Clicking #super-jump then scrolling up + new SSE unreads migrates sessionUnreadMarkerId forward.
  fetchCalls.length = 0;
  serverLastRead = "e4";
  T.resetReadState("", "");
  T.setView("calico");
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
  T.renderSuper({ force: true, unreadAnchor: true });
  assert.ok(threadBox.innerHTML.includes('data-first-unread="e7"'));
  getEl("#super-jump").dispatch("click");
  await wait(30);
  assert.equal(serverLastRead, "e12");
  // User scrolls up slightly and new unreads e13..e15 arrive via SSE.
  scroller.scrollTop = Math.max(0, scroller.scrollHeight - scroller.clientHeight - 300);
  const batch19 = [...manyEntries, mkEntry(13, "calico", "round2-1"), mkEntry(14, "calico", "round2-2"), mkEntry(15, "calico", "round2-3")];
  T.setSup({ router: { status: "idle" }, entries: batch19, workers: [], pending: [], pinned: [], last_read_entry_id: "e12" });
  T.renderSuper();
  assert.ok(threadBox.innerHTML.includes('data-first-unread="e13"'), "sessionUnreadMarkerId must advance to e13 instead of staying stuck on old e7");

  // 20) P1-2: Delayed image load expanding unread region from fitsAtBottom=true to fitsAtBottom=false
  // inside the 2.5s window must flip back to #unread-sep (14px) and NOT mark read.
  fetchCalls.length = 0;
  curRowHeight = 90;
  serverLastRead = "e10";
  T.resetReadState("", "");
  T.setView("calico");
  T.setSup({ router: { status: "idle" }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e10" });
  T.renderSuper({ force: true, unreadAnchor: true });
  const sep20 = layoutNodes.find((x) => x.isSep);
  assert.ok(sep20, "divider rendered for e11..e12");
  assert.equal(scroller.scrollTop, scroller.scrollHeight, "before images load, e11..e12 fit at bottom");
  // Simulate delayed images in e11 & e12 expanding total height below #unread-sep by +500px (now > 600px viewport!).
  for (const n of layoutNodes) {
    if (!n.isSep && (n.id === "e11" || n.id === "e12")) {
      n.h += 260;
      if (n.id === "e12") n.y += 260;
    }
  }
  scroller.scrollHeight += 520;
  threadBox.dispatch("load", { target: { tagName: "IMG" } });
  await wait(520);
  assert.equal(sep20.y - scroller.scrollTop, 14, "after images expand unread region >1 screen, viewport must flip back to #unread-sep at 14px");
  assert.equal(serverLastRead, "e10", "flipped unread region must cancel pending deferred read and keep serverLastRead at e10");
  assert.equal(T.getReadState().readCursorId, "e10", "readCursorId must remain e10 after flip");

  // 21) Wave 1 & voice IME: 80ms post-IME Enter guard prevents premature submit on confirming Enter.
  fetchCalls.length = 0;
  const superIn = getEl("#super-input");
  const superForm = getEl("#super-composer");
  let superSubmits = 0;
  superForm.addEventListener("submit", () => { superSubmits++; });
  superIn.value = "你好世界";
  // 21a) Confirming Enter arriving 5ms after compositionend is swallowed (preventDefault + no submit).
  superIn.dispatch("compositionstart", { timeStamp: 900 });
  superIn.dispatch("compositionend", { timeStamp: 1000 });
  const evPostIme = superIn.dispatch("keydown", { key: "Enter", shiftKey: false, isComposing: false, keyCode: 13, timeStamp: 1005 });
  assert.equal(evPostIme.defaultPrevented, true, "Safari post-IME Enter within 80ms must call preventDefault()");
  assert.equal(superSubmits, 0, "Safari post-IME Enter within 80ms must NOT submit form");
  // 21b) Safari inverted timestamp (keydown timeStamp slightly earlier than compositionend, delta -4ms) is also swallowed.
  const evInverted = superIn.dispatch("keydown", { key: "Enter", shiftKey: false, isComposing: false, keyCode: 13, timeStamp: 996 });
  assert.equal(evInverted.defaultPrevented, true, "Safari inverted timestamp within 80ms must call preventDefault()");
  assert.equal(superSubmits, 0, "Safari inverted timestamp within 80ms must NOT submit form");
  // 21c) Active IME composition (isComposing=true) is ignored without preventDefault().
  const evActive = superIn.dispatch("keydown", { key: "Enter", shiftKey: false, isComposing: true, keyCode: 229, timeStamp: 1080 });
  assert.equal(evActive.defaultPrevented, false, "active IME Enter must not preventDefault()");
  assert.equal(superSubmits, 0, "active IME Enter must NOT submit");
  // 21d) Real Enter >=80ms after compositionend submits normally.
  const evReal = superIn.dispatch("keydown", { key: "Enter", shiftKey: false, isComposing: false, keyCode: 13, timeStamp: 1090 });
  assert.equal(evReal.defaultPrevented, true, "normal Enter prevents newline");
  assert.equal(superSubmits, 1, "normal Enter >=80ms after compositionend submits form");
  await wait(40);

  // 22) Unread-send-return zero-race state machine & full regression matrix.
  // 22a) CSS and i18n contracts.
  assert.ok(cssSrc.includes(".super-jump.stage-unread-up svg { transform: rotate(180deg); }"), "web CSS must rotate arrow 180deg for .stage-unread-up");
  assert.ok(i18nSrc.includes('"calico.jumpBackUnread": "回到未读（{n} 条）"'), "web/i18n.js zh must define calico.jumpBackUnread");
  assert.ok(i18nSrc.includes('"calico.jumpBackUnread": "Back to unread ({n})"'), "web/i18n.js en must define calico.jumpBackUnread");

  // 22b) Off-bottom normal send via #super-composer (suppresses bindComposer commitRead:true), preserves exact mid-unread anchor e9, blocks older trim.
  curRowHeight = 140;
  fetchCalls.length = 0;
  serverLastRead = "e4";
  T.resetReadState("", "");
  T.setView("calico");
  T.setSup({ router: { status: "idle", alive: true }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
  T.renderSuper({ force: true, unreadAnchor: true });
  const e9Node22 = layoutNodes.find((x) => x.id === "e9");
  assert.ok(e9Node22, "e9 layout node must exist");
  // Position viewport in mid-unread zone with e9 partially scrolled (-12px offset).
  scroller.scrollTop = e9Node22.y + 12;
  T.clearProgScroll();
  getEl("#super-input").value = "先帮我跑下编译";
  getEl("#super-composer").requestSubmit();
  await wait(40);
  assert.equal(scroller.scrollTop, scroller.scrollHeight, "composer normal send scrolls to bottom to confirm delivery");
  assert.equal(serverLastRead, "e4", "composer normal send suppresses bindComposer commitRead and preserves unread cursor");
  assert.equal(fetchCalls.filter((c) => c.url === "/api/chat/read").length, 0, "no /api/chat/read POST while skipped unreads preserved");
  const st22b = T.getReadState();
  assert.ok(st22b.skippedUnreadReturn, "skippedUnreadReturn must be armed");
  assert.equal(st22b.skippedUnreadReturn.anchorId, "e9", "captures exact mid-unread anchor e9");
  assert.equal(st22b.skippedUnreadReturn.anchorOffset, -12, "captures exact -12px anchor offset");
  assert.equal(st22b.skippedUnreadReturn.unreadFirstId, "e7", "records unreadFirstId e7");
  assert.equal(st22b.skippedUnreadReturn.returning, false, "returning starts false");
  assert.equal(getEl("#super-jump").hidden, false);
  assert.equal(getEl("#super-jump").dataset.stage, "unread-return");
  assert.equal(getEl("#super-jump").classList.contains("stage-unread-up"), true);
  assert.equal(getEl("#super-jump-badge").textContent, "回到未读（6 条）");
  // Older trim at bottom is blocked while skippedUnreadReturn is active.
  T.setOlder([mkEntry(1, "user", "old")]);
  assert.equal(T.canTrimOlderAtBottom(scroller), false, "canTrimOlderAtBottom must refuse trimming while skippedUnreadReturn is active");
  T.setOlder([]);

  // 22c) Staying at bottom + visibilitychange + new SSE reply + 2nd consecutive normal send NEVER clear or overwrite anchor.
  await wait(600);
  docHidden = true;
  doc.dispatchDoc("visibilitychange");
  docHidden = false;
  doc.dispatchDoc("visibilitychange");
  T.maybeScheduleReadAtBottom();
  await wait(520);
  assert.equal(serverLastRead, "e4", "dwelling & foregrounding at bottom must NOT mark skipped unreads read");
  const sent1Id = "e" + saySeq;
  const sseReplyId = "e" + (++saySeq);
  const entries22c = [
    ...manyEntries,
    mkEntry(parseInt(sent1Id.slice(1), 10), "user", "先帮我跑下编译"),
    mkEntry(parseInt(sseReplyId.slice(1), 10), "calico", "好的，已经在跑编译了。"),
  ];
  T.setSup({ router: { status: "idle", alive: true }, entries: entries22c, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
  T.renderSuper();
  await wait(520);
  assert.equal(serverLastRead, "e4", "new SSE reply at bottom must NOT clear skipped unreads");
  assert.equal(getEl("#super-jump").dataset.stage, "unread-return", "unread-return stays active across SSE arrival");
  assert.equal(getEl("#super-jump-badge").textContent, "回到未读（7 条）", "new SSE reply increments unread-return count 6 -> 7");
  // 2nd consecutive normal send while already at bottom preserves original e9 anchor without overwriting.
  getEl("#super-input").value = "顺便把单测也跑了";
  getEl("#super-composer").requestSubmit();
  await wait(520);
  assert.equal(serverLastRead, "e4", "2nd consecutive bottom send must NOT mark skipped unreads read");
  assert.equal(T.getReadState().skippedUnreadReturn?.anchorId, "e9", "2nd send preserves original anchor e9");
  assert.equal(T.getReadState().skippedUnreadReturn?.anchorOffset, -12, "2nd send preserves original offset -12");
  assert.equal(getEl("#super-jump").dataset.stage, "unread-return", "unread-return stays active after 2nd send");

  // 22d) Halfway scroll-up with tiny downward wobble must NOT advance read cursor or clear skippedUnreadReturn.
  const e11Node22 = layoutNodes.find((x) => x.id === "e11");
  assert.ok(e11Node22);
  T.clearProgScroll();
  scroller.scrollTop = e11Node22.y;
  scroller.dispatch("scroll");
  // Small downward wobble (+20px) halfway up while e9 is still far above viewport top.
  scroller.scrollTop = e11Node22.y + 20;
  scroller.dispatch("scroll");
  T.maybeAdvanceReadByScroll();
  await wait(520);
  assert.equal(serverLastRead, "e4", "downward wobble halfway up must NOT advance read cursor");
  assert.equal(T.getReadState().readCursorId, "e4", "client cursor remains e4 during halfway wobble");
  assert.equal(T.getReadState().skippedUnreadReturn?.anchorId, "e9", "halfway scroll keeps skippedUnreadReturn intact");
  assert.equal(getEl("#super-jump").dataset.stage, "unread-return", "pill stays in unread-return while halfway up");

  // 22e) Click unread-return: mid-flight wheel interruption recovers returning=false (no deadlock); next click lands cleanly at e9 without marking read.
  scroller.scrollTop = scroller.scrollHeight - scroller.clientHeight;
  T.updateSuperJump();
  let finishPausedScroll = null;
  scroller._onScrollTo = () => {
    // Move halfway up (still well below e9) and pause promise until user interrupts.
    scroller.scrollTop = e11Node22.y;
    return new Promise((resolve) => { finishPausedScroll = resolve; });
  };
  getEl("#super-jump").dispatch("click");
  await flushMicrotasks();
  assert.equal(T.getReadState().skippedUnreadReturn?.returning, true, "click sets returning lock while smooth scroll is in flight");
  // User interrupts mid-flight via wheel before reaching e9.
  scroller.dispatch("wheel", { deltaY: -40 });
  if (finishPausedScroll) finishPausedScroll();
  scroller._onScrollTo = null;
  await wait(30);
  assert.ok(T.getReadState().skippedUnreadReturn, "mid-flight interrupt before anchor keeps skippedUnreadReturn alive");
  assert.equal(T.getReadState().skippedUnreadReturn.returning, false, "mid-flight interrupt resets returning=false (no deadlock)");
  assert.equal(getEl("#super-jump").dataset.stage, "unread-return", "pill recovers to unread-return after mid-flight interrupt");
  assert.equal(serverLastRead, "e4", "mid-flight interrupt must NOT advance read cursor");
  // Second click finishes cleanly and lands at exact captured reading position (e9 at -12px offset).
  getEl("#super-jump").dispatch("click");
  await wait(30);
  const e9NodeAfter = layoutNodes.find((x) => x.id === "e9");
  assert.ok(Math.abs(scroller.scrollTop - (e9NodeAfter.y + 12)) <= 2, "click returns to exact captured e9 reading position");
  assert.equal(T.getReadState().skippedUnreadReturn, null, "landing clears skippedUnreadReturn");
  assert.equal(serverLastRead, "e4", "returning to unread anchor must NOT mark unreads read");
  assert.equal(getEl("#super-jump").classList.contains("stage-unread-up"), false, "upward arrow class clears after landing");
  assert.equal(getEl("#super-jump").dataset.stage, "latest", "after landing at e9, button flips back to stage 2 (latest)");

  // 22f) Scrolled ABOVE #unread-sep (at e2 < e7) falls back to e7; manual scroll back up clears pill on same frame; scrolling to bottom clears unreads normally.
  fetchCalls.length = 0;
  serverLastRead = "e4";
  T.resetReadState("", "");
  T.setSup({ router: { status: "idle", alive: true }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
  T.renderSuper({ force: true, unreadAnchor: true });
  scroller.scrollTop = 0; // reading e1/e2 above #unread-sep
  T.clearProgScroll();
  await T.sendSuper("从更早历史发一条", null, false);
  const st22f = T.getReadState();
  assert.equal(st22f.skippedUnreadReturn?.anchorId, "e7", "above-unread send falls back to firstUnreadId e7");
  assert.equal(st22f.skippedUnreadReturn?.anchorOffset, 14, "above-unread fallback uses UNREAD_TOP_PAD (14px)");
  assert.equal(getEl("#super-jump").dataset.stage, "unread-return");
  // Manually scroll back up to e7 -> clears skippedUnreadReturn on that same rAF and hides unread-return pill.
  T.clearProgScroll();
  const e7Node22f = layoutNodes.find((x) => x.id === "e7");
  scroller.scrollTop = e7Node22f.y - 14;
  scroller.dispatch("scroll");
  assert.equal(T.getReadState().skippedUnreadReturn, null, "manually scrolling back to e7 clears skippedUnreadReturn immediately");
  assert.equal(getEl("#super-jump").classList.contains("stage-unread-up"), false, "unread-return pill clears immediately on arrival");
  assert.equal(serverLastRead, "e4", "manually scrolling up to e7 keeps unreads unread");
  // Now user reads all the way down to bottom -> normal read advancement clears all unreads!
  T.clearProgScroll();
  scroller.scrollTop = scroller.scrollHeight - scroller.clientHeight;
  scroller.dispatch("scroll");
  await wait(800);
  assert.equal(serverLastRead, "e" + saySeq, "reaching bottom after clearing skippedUnreadReturn advances read cursor normally");
  assert.equal(getEl("#super-jump").hidden, true, "jump button hides at bottom once all read");

  // 22f2) Sent from Today, the chat at its end underneath: what came meanwhile was not seen, so it stays unread, one jump away.
  fetchCalls.length = 0;
  serverLastRead = "e4";
  T.resetReadState("", "");
  T.setSup({ router: { status: "idle", alive: true }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
  T.renderSuper({ force: true, scrollBottom: true });
  T.openToday();
  assert.equal(ctx.location.hash, "#/calico?view=today");
  T.clearProgScroll();
  await T.sendSuper("从今日页发一条", null, false);
  assert.equal(ctx.location.hash, "#/calico", "the main chat is where it shows");
  assert.equal(T.getReadState().skippedUnreadReturn?.unreadFirstId, "e7", "the unread are marked for the way back");
  assert.equal(serverLastRead, "e4", "and not reported read");

  // 22g) Single-screen short unread fallback: scrolled far up to e1 with short unread fitting at bottom -> releases skippedUnreadReturn immediately after scrollBottom.
  curRowHeight = 90;
  fetchCalls.length = 0;
  serverLastRead = "e11";
  T.resetReadState("", "");
  T.setSup({ router: { status: "idle", alive: true }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e11" });
  T.renderSuper({ force: true, unreadAnchor: true });
  scroller.scrollTop = 0; // off-bottom at e1 while e12 is a single short unread fitting at bottom
  T.clearProgScroll();
  await T.sendSuper("单屏短未读发一条", null, false);
  assert.equal(T.getReadState().skippedUnreadReturn, null, "single-screen short unread visible in bottom viewport releases skippedUnreadReturn");
  assert.equal(getEl("#super-jump").hidden, true, "single-screen short unread does NOT show unread-return pill");
  await wait(520);
  assert.equal(serverLastRead, "e12", "short unread visible at bottom advances read cursor after debounce");
  curRowHeight = 140;

  // 22h) Unread > 99 in unread-return pill caps display at 99+ while preserving exact count in aria-label/title.
  serverLastRead = "e1";
  T.resetReadState("", "");
  T.setSup({ router: { status: "idle", alive: true }, entries: hugeEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e1" });
  T.renderSuper({ force: true, unreadAnchor: true });
  await T.sendSuper("大量未读发一条", null, false);
  assert.equal(getEl("#super-jump").dataset.stage, "unread-return");
  assert.equal(getEl("#super-jump-badge").textContent, "回到未读（99+ 条）", "unread-return pill caps badge at 99+");
  assert.ok(getEl("#super-jump-badge").innerHTML.includes('<span class="sj-n">99+</span>'), "99+ rendered inside .sj-n");
  assert.equal(getEl("#super-jump").getAttribute("aria-label"), "回到未读（105 条）", "aria-label preserves exact 105 count");
  assert.equal(getEl("#super-jump").title, "回到未读（105 条）", "title preserves exact 105 count");

  // 22i) Far-history anchorWin fallback: send while viewing far-history unread e20 in anchorWin -> exits to tail, keeps unread-return; click jumps back via jumpToEntry (/api/super/earlier).
  fetchCalls.length = 0;
  serverLastRead = "e4";
  T.resetReadState("", "");
  const tailEntries22i = [];
  for (let i = 200; i <= 210; i++) tailEntries22i.push(mkEntry(i, "calico", "tail unread " + i));
  const farEntries22i = [];
  for (let i = 15; i <= 30; i++) farEntries22i.push(mkEntry(i, "calico", "far unread " + i));
  T.setSup({ router: { status: "idle", alive: true }, entries: tailEntries22i, earlier: true, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
  T.setAnchorWin({ entries: farEntries22i, hasOlder: true, hasNewer: true, anchorId: "e20" });
  T.renderSuper({ force: true });
  const e20Node = layoutNodes.find((x) => x.id === "e20");
  assert.ok(e20Node, "e20 rendered in anchorWin");
  scroller.scrollTop = e20Node.y;
  T.clearProgScroll();
  earlierAnchorResp = (u) => {
    assert.ok(u.includes("anchor=e20"), "jumpToEntry fetches far-history anchor e20, got " + u);
    return { entries: farEntries22i, has_older: true, has_newer: true };
  };
  await T.sendSuper("在远历史发一条", null, false);
  assert.equal(T.getAnchorWin(), null, "send exits anchorWin to live tail");
  assert.equal(serverLastRead, "e4", "send from anchorWin preserves unread cursor e4");
  assert.equal(T.getReadState().skippedUnreadReturn?.anchorId, "e20", "preserves far-history unread anchor e20");
  assert.equal(T.getReadState().skippedUnreadReturn?.fromAnchorWin, true, "marks fromAnchorWin=true");
  assert.equal(getEl("#super-jump").dataset.stage, "unread-return");
  // Click unread-return pill -> e20 not in tail DOM -> falls back to jumpToEntry("e20") and reloads anchorWin!
  getEl("#super-jump").dispatch("click");
  await wait(80);
  earlierAnchorResp = null;
  assert.equal(T.getReadState().skippedUnreadReturn, null, "anchorWin fallback clears skippedUnreadReturn");
  assert.ok(T.getAnchorWin() && T.getAnchorWin().anchorId === "e20", "jumpToEntry restored far-history anchorWin around e20");
  assert.ok(fetchCalls.some((c) => c.url.includes("/api/super/earlier?anchor=e20")), "fetched /api/super/earlier for e20");
  assert.equal(serverLastRead, "e4", "returning via jumpToEntry must NOT mark unreads read");

  // 22j) Cross-device read self-heal (partial read clamping + full read clear) & leaving #/calico clears state.
  fetchCalls.length = 0;
  serverLastRead = "e4";
  T.resetReadState("", "");
  T.setView("calico");
  ctx.location.hash = "#/calico";
  ctx.history.state = { calicoIdx: 10 };
  T.setSup({ router: { status: "idle", alive: true }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
  T.renderSuper({ force: true, unreadAnchor: true });
  await T.sendSuper("跨端测试1", null, false);
  assert.equal(T.getReadState().skippedUnreadReturn?.anchorId, "e7");
  // Partial cross-device read advances server cursor e4 -> e7 (leaving e8..e12 = 5 unreads > 1 screen).
  serverLastRead = "e7";
  T.setLocalState({ ok: true, agents: [], shells: [], machines: [], last_read_entry_id: "e7" });
  T.updateSuperJump();
  assert.equal(getEl("#super-jump").dataset.stage, "unread-return", "partial cross-device read keeps unread-return for remaining 5 unreads");
  assert.equal(getEl("#super-jump-badge").textContent, "回到未读（5 条）", "count updates 6 -> 5");
  // Clicking unread-return must clamp target from stale e7 forward to current firstUnreadId e8!
  getEl("#super-jump").dispatch("click");
  await wait(30);
  const e8Node22j = layoutNodes.find((x) => x.id === "e8");
  assert.ok(Math.abs(e8Node22j.y - scroller.scrollTop - 14) <= 2, "click clamps target forward to current firstUnreadId e8 instead of already-read e7");
  assert.equal(T.getReadState().skippedUnreadReturn, null);
  // Full cross-device read self-heals skippedUnreadReturn to null and hides pill.
  serverLastRead = "e4";
  T.resetReadState("", "");
  T.setSup({ router: { status: "idle", alive: true }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
  T.renderSuper({ force: true, unreadAnchor: true });
  await T.sendSuper("跨端测试2", null, false);
  assert.ok(T.getReadState().skippedUnreadReturn);
  serverLastRead = "e12";
  T.setLocalState({ ok: true, agents: [], shells: [], machines: [], last_read_entry_id: "e12" });
  T.updateSuperJump();
  assert.equal(T.getReadState().skippedUnreadReturn, null, "full cross-device read self-heals skippedUnreadReturn to null");
  assert.equal(getEl("#super-jump").hidden, true, "full cross-device read hides unread-return pill");
  // Leaving #/calico via route() clears skippedUnreadReturn.
  serverLastRead = "e4";
  T.resetReadState("", "");
  T.setView("calico");
  ctx.location.hash = "#/calico";
  ctx.history.state = { calicoIdx: 11 };
  T.setSup({ router: { status: "idle", alive: true }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
  T.renderSuper({ force: true, unreadAnchor: true });
  await T.sendSuper("切页测试", null, false);
  assert.ok(T.getReadState().skippedUnreadReturn, "precondition: armed before leaving #/calico");
  T.clearProgScroll();
  ctx.location.hash = "#/auto";
  ctx.history.state = null;
  T.route();
  assert.equal(T.getReadState().skippedUnreadReturn, null, "leaving #/calico clears skippedUnreadReturn");

  // 22k) --opt & --re in-place settling zero regression while off-bottom with unread.
  fetchCalls.length = 0;
  serverLastRead = "e4";
  T.resetReadState("", "");
  T.setView("calico");
  ctx.location.hash = "#/calico";
  T.setSup({
    router: { status: "idle", alive: true },
    entries: optUnreadEntries,
    workers: [],
    pending: [{ id: "e7", at: optUnreadEntries[6].at, summary: "first unread calico reply", options: ["按方案 A 推进", "先观望"] }],
    pinned: [],
    last_read_entry_id: "e4",
  });
  T.renderSuper({ force: true, unreadAnchor: true });
  const scroll22k = scroller.scrollTop;
  // --opt click while off-bottom settles in-place with 0px drift and does NOT arm unread-return.
  const click22k = makeOptClickTarget("e7", "按方案 A 推进");
  threadBox.dispatch("click", { target: click22k.btn });
  await wait(40);
  const optCall22k = fetchCalls.find((c) => c.url === "/api/super/say" && JSON.parse(c.body).pick === true);
  assert.ok(optCall22k, "--opt while off-bottom still sends pick: true");
  assert.equal(scroller.scrollTop, scroll22k, "--opt keeps 0px scroll drift");
  assert.equal(T.getReadState().skippedUnreadReturn, null, "--opt in-place does NOT trigger unread-return");
  assert.equal(serverLastRead, "e4", "--opt in-place preserves unread cursor");
  // --re quoted reply via #super-composer settles in-place with 0px drift and does NOT arm unread-return.
  fetchCalls.length = 0;
  T.setReply(optUnreadEntries[7], { mode: "quote", focus: false });
  getEl("#super-input").value = "按这个方向细节我补充一下";
  getEl("#super-composer").requestSubmit();
  await wait(40);
  const reCall22k = fetchCalls.find((c) => c.url === "/api/super/say");
  assert.ok(reCall22k && JSON.parse(reCall22k.body).in_place === true, "--re while off-bottom still sends in_place: true");
  assert.equal(scroller.scrollTop, scroll22k, "--re keeps 0px scroll drift");
  assert.equal(T.getReadState().skippedUnreadReturn, null, "--re in-place does NOT trigger unread-return");
  assert.equal(serverLastRead, "e4", "--re in-place preserves unread cursor");

  console.log("OK: all unread anchor & chat read JS regression checks passed");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("node unread anchor test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: all unread anchor & chat read JS regression checks passed") {
		t.Fatalf("unexpected node output:\n%s", string(out))
	}
}
