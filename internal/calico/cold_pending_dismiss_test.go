package calico

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestColdPendingDismissClearsTopicsLiveAndSurvivesReload(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	sp.mu.Lock()
	add := func(role, topic, text string, age time.Duration, re *Quote, opts []string, check bool) *Entry {
		e := &Entry{
			ID: sp.st.nextID("e"), Role: role, Thread: mainThread, Topic: topic,
			Text: text, At: now.Add(-age), Re: re, Options: opts, Check: check,
		}
		sp.st.Entries = append(sp.st.Entries, e)
		return e
	}

	// Seed three cold 24h..7d pending cards that will roll outside the 600-entry RAM window.
	rootA := add("user", "Digest Review", "Check daily digest notes", 98*time.Hour, nil, nil, false)
	coldOptA := add("calico", "Digest Review", "Send digest reply?", 96*time.Hour, &Quote{Entry: rootA.ID}, []string{"Send draft", "Edit first"}, false)
	// Add a newer non-pending message in Digest Review so latest_id != coldOptA.ID.
	latestA := add("calico", "Digest Review", "Follow-up summary posted", 12*time.Hour, nil, nil, false)

	rootB := add("user", "Schema Gate", "Review migration plan", 74*time.Hour, nil, nil, false)
	coldOptB := add("calico", "Schema Gate", "Apply migration now?", 72*time.Hour, &Quote{Entry: rootB.ID}, []string{"Apply", "Hold"}, false)

	rootC := add("user", "Release Notes", "Prepare release notes", 82*time.Hour, nil, nil, false)
	coldChkC := add("calico", "Release Notes", "Ready-to-paste release draft", 80*time.Hour, &Quote{Entry: rootC.ID}, nil, true)

	// Push >600 filler entries so all three cold cards roll strictly out of RAM into SQLite.
	for i := 0; i < 610; i++ {
		add("user", "", fmt.Sprintf("filler-%d", i), time.Duration(620-i)*time.Minute, nil, nil, false)
	}
	sp.changedLocked()
	sp.mu.Unlock()

	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{coldOptA.ID, coldOptB.ID, coldChkC.ID} {
		if slices.ContainsFunc(sp.st.Entries, func(e *Entry) bool { return e.ID == id }) {
			t.Fatalf("expected cold entry %s to roll outside 600-entry RAM window", id)
		}
	}

	// Pre-condition: 24h pending bar is empty, while Topics / live / stale_follow all flag the 3 cold cards.
	snap := env.srv.superState(t.Context())
	if len(snap.Pending) != 0 {
		t.Fatalf("expected empty 24h pending bar, got %+v", snap.Pending)
	}
	findTopic := func(list []SuperTopicView, name string) (SuperTopicView, bool) {
		for _, tp := range list {
			if tp.Topic == name {
				return tp, true
			}
		}
		return SuperTopicView{}, false
	}
	if tp, ok := findTopic(snap.Topics, "Digest Review"); !ok || tp.PendingKind != "opt" || !slices.Contains(tp.PendingIDs, coldOptA.ID) || tp.FocusID != coldOptA.ID {
		t.Fatalf("expected Digest Review cold opt pending before dismiss, got %+v (ok=%v)", tp, ok)
	}
	if tp, ok := findTopic(snap.Topics, "Schema Gate"); !ok || tp.PendingKind != "opt" || !slices.Contains(tp.PendingIDs, coldOptB.ID) {
		t.Fatalf("expected Schema Gate cold opt pending before dismiss, got %+v (ok=%v)", tp, ok)
	}
	if tp, ok := findTopic(snap.Topics, "Release Notes"); !ok || tp.PendingKind != "check" || !slices.Contains(tp.PendingIDs, coldChkC.ID) {
		t.Fatalf("expected Release Notes cold check pending before dismiss, got %+v (ok=%v)", tp, ok)
	}

	// 1) Dismiss coldOptA and coldChkC via DismissAll(thread, ids), and coldOptB via HTTP POST /api/super/dismiss.
	gotDismissed := sp.DismissAll(mainThread, []string{coldOptA.ID, coldChkC.ID})
	if len(gotDismissed) != 2 || !slices.Contains(gotDismissed, coldOptA.ID) || !slices.Contains(gotDismissed, coldChkC.ID) {
		t.Fatalf("DismissAll cold ids = %v, want [%s %s]", gotDismissed, coldOptA.ID, coldChkC.ID)
	}
	// Idempotency check.
	if again := sp.DismissAll(mainThread, []string{coldOptA.ID, coldChkC.ID}); len(again) != 0 {
		t.Fatalf("repeat DismissAll not idempotent: %v", again)
	}
	if rec := env.call(http.MethodPost, "/api/super/dismiss", map[string]any{"id": coldOptB.ID}); rec.Code != http.StatusOK {
		t.Fatalf("POST /api/super/dismiss coldOptB: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Cold entries should not leak in sp.entryCache after dismissal.
	sp.mu.Lock()
	for _, id := range []string{coldOptA.ID, coldOptB.ID, coldChkC.ID} {
		if _, leaked := sp.entryCache[id]; leaked {
			sp.mu.Unlock()
			t.Fatalf("dismissed cold entry %s leaked in entryCache", id)
		}
	}
	sp.mu.Unlock()

	// 2) Immediate verification WITHOUT restart:
	//    - superState Topics clears pending_kind, pending_ids, and resets focus_id to latest_id.
	//    - GET /api/super/topics?live=1 drops pending:opt / pending:check.
	//    - pendingWithin7Days / stale_follow has zero open pending cards.
	//    - GET /api/super/topics/view returns Pick.State="dismissed" with timestamp.
	snap = env.srv.superState(t.Context())
	for _, name := range []string{"Digest Review", "Schema Gate", "Release Notes"} {
		if tp, ok := findTopic(snap.Topics, name); ok {
			if tp.PendingKind != "" || len(tp.PendingIDs) != 0 {
				t.Fatalf("topic %q still pending after cold dismiss: %+v", name, tp)
			}
		}
	}
	if tp, ok := findTopic(snap.Topics, "Digest Review"); ok && tp.FocusID != latestA.ID {
		t.Fatalf("Digest Review focus_id = %q after dismiss, want latest %q", tp.FocusID, latestA.ID)
	}

	liveRes := topicTestDecode[topicLiveResult](t, env.call(http.MethodGet, topicListPath+"?live=1", nil))
	for _, it := range liveRes.Live {
		if it.Topic == "Digest Review" || it.Topic == "Schema Gate" || it.Topic == "Release Notes" {
			if it.PendingKind != "" || len(it.PendingIDs) != 0 || slices.Contains(it.Signals, "pending:opt") || slices.Contains(it.Signals, "pending:check") {
				t.Fatalf("topic ls --live still marks %q pending after cold dismiss: %+v", it.Topic, it)
			}
		}
	}
	if rem := sp.pendingWithin7Days(now); len(rem) != 0 {
		t.Fatalf("pendingWithin7Days still has dismissed cold cards: %+v", rem)
	}

	viewRec := env.call(http.MethodGet, "/api/super/topics/view?entry="+coldOptA.ID, nil)
	if viewRec.Code != http.StatusOK {
		t.Fatalf("topics/view status=%d body=%s", viewRec.Code, viewRec.Body.String())
	}
	var page topicPage
	if err := json.Unmarshal(viewRec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode topics/view: %v", err)
	}
	idxA := slices.IndexFunc(page.Entries, func(e *Entry) bool { return e != nil && e.ID == coldOptA.ID })
	if idxA < 0 || page.Entries[idxA].Pick == nil || page.Entries[idxA].Pick.State != "dismissed" || page.Entries[idxA].Pick.At.IsZero() {
		t.Fatalf("topics/view entry %s missing persisted dismissed Pick: %+v", coldOptA.ID, page.Entries)
	}

	// 3) Durable SQLite persistence + full Hub restart (even if kv.dismissed later evicts old IDs).
	for _, id := range []string{coldOptA.ID, coldOptB.ID, coldChkC.ID} {
		reloadedEntry := loadEntryByID(env.db, id)
		if reloadedEntry == nil || reloadedEntry.Pick == nil || reloadedEntry.Pick.State != "dismissed" {
			t.Fatalf("SQLite entry %s missing Pick.State=dismissed: %+v", id, reloadedEntry)
		}
	}
	reloadedState, err := loadState(env.db, env.dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	for _, id := range []string{coldOptA.ID, coldOptB.ID, coldChkC.ID} {
		if !reloadedState.Dismissed[id] {
			t.Fatalf("reloaded State.Dismissed missing %s", id)
		}
	}

	// Simulate kv.dismissed rolling past keepDismissed (1000) and booting a fresh Super on the same DB.
	reloadedState.Dismissed = map[string]bool{}
	sp2 := &Super{st: reloadedState, dir: env.dir, db: env.db, nowFn: func() time.Time { return now }}
	srv2 := &Server{sup: sp2}
	snap2 := srv2.superState(t.Context())
	for _, name := range []string{"Digest Review", "Schema Gate", "Release Notes"} {
		if tp, ok := findTopic(snap2.Topics, name); ok && (tp.PendingKind != "" || len(tp.PendingIDs) != 0) {
			t.Fatalf("restarted Super resurrected pending on %q: %+v", name, tp)
		}
	}
	live2 := sp2.listLiveTopics(t.Context(), 50)
	for _, it := range live2.Live {
		if it.PendingKind != "" || len(it.PendingIDs) != 0 {
			t.Fatalf("restarted listLiveTopics resurrected pending: %+v", it)
		}
	}
	if rem2 := sp2.pendingWithin7Days(now); len(rem2) != 0 {
		t.Fatalf("restarted pendingWithin7Days resurrected cards: %+v", rem2)
	}
}

func TestLoadStateHealsLegacyDismissedColdCardsWithoutPick(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	sp.mu.Lock()
	coldOpt := &Entry{
		ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread, Topic: "Legacy Opt",
		Text: "Legacy dismissed opt card", At: now.Add(-72 * time.Hour), Options: []string{"A", "B"},
	}
	coldChk := &Entry{
		ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread, Topic: "Legacy Check",
		Text: "Legacy dismissed check card", At: now.Add(-80 * time.Hour), Check: true,
	}
	sp.st.Entries = append(sp.st.Entries, coldOpt, coldChk)
	for i := 0; i < 610; i++ {
		sp.st.Entries = append(sp.st.Entries, &Entry{
			ID: sp.st.nextID("e"), Role: "user", Thread: mainThread,
			Text: fmt.Sprintf("pad-%d", i), At: now.Add(-time.Duration(620-i) * time.Minute),
		})
	}
	// Simulate legacy state: recorded in kv.dismissed, but entries.data.pick is still NULL.
	sp.st.Dismissed[coldOpt.ID] = true
	sp.st.Dismissed[coldChk.ID] = true
	sp.changedLocked()
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}

	// Confirm raw DB entries start with pick == nil.
	for _, id := range []string{coldOpt.ID, coldChk.ID} {
		raw := loadEntryByID(env.db, id)
		if raw == nil || raw.Pick != nil {
			t.Fatalf("expected raw legacy entry %s to start with nil Pick, got %+v", id, raw)
		}
	}

	// Restart loadState must self-heal entries.data.pick = dismissed in SQLite.
	if _, err := loadState(env.db, env.dir); err != nil {
		t.Fatalf("loadState: %v", err)
	}
	for _, id := range []string{coldOpt.ID, coldChk.ID} {
		healed := loadEntryByID(env.db, id)
		if healed == nil || healed.Pick == nil || healed.Pick.State != "dismissed" {
			t.Fatalf("loadState failed to heal legacy dismissed entry %s: %+v", id, healed)
		}
	}

	// Even if kv.dismissed later evicts both IDs, neither card resurrects on next boot.
	if _, err := env.db.Exec(`UPDATE kv SET v = '[]' WHERE k = 'dismissed'`); err != nil {
		t.Fatal(err)
	}
	reloaded, err := loadState(env.db, env.dir)
	if err != nil {
		t.Fatal(err)
	}
	sp2 := &Super{st: reloaded, dir: env.dir, db: env.db, nowFn: func() time.Time { return now }}
	srv2 := &Server{sup: sp2}
	snap2 := srv2.superState(t.Context())
	for _, tp := range snap2.Topics {
		if tp.Topic == "Legacy Opt" || tp.Topic == "Legacy Check" {
			if tp.PendingKind != "" || len(tp.PendingIDs) != 0 {
				t.Fatalf("healed legacy dismissed topic %q resurrected after kv.dismissed eviction: %+v", tp.Topic, tp)
			}
		}
	}
	if rem := sp2.pendingWithin7Days(now); len(rem) != 0 {
		t.Fatalf("healed legacy dismissed cards resurrected in pendingWithin7Days: %+v", rem)
	}
}

func TestWebCold7dPendingCardRenderingAndDismissSync(t *testing.T) {
	t.Parallel()
	requireNode(t)

	rootDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("abs root: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);

const rootDir = process.argv[1];
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");
const webThreadSrc = bundle.readWebAppThreadJS(rootDir);
const appTargets = [
  { label: "web/app.js", src: bundle.readWebAppJS(rootDir) },
];

function createHarness(label, appSrc) {
  let nowMs = 300000;
  let timerSeq = 0;
  const timers = new Map();
  const storage = new Map();
  const apiCalls = [];

  function makeClassList() {
    const set = new Set();
    return {
      add: (...cs) => { for (const c of cs) if (c) set.add(c); },
      remove: (...cs) => { for (const c of cs) set.delete(c); },
      toggle: (c, f) => {
        const on = f === undefined ? !set.has(c) : !!f;
        if (on) set.add(c); else set.delete(c);
        return on;
      },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }
  function makeEl(tag = "DIV", id = "") {
    const attrs = new Map();
    const listeners = new Map();
    if (id) attrs.set("id", id);
    return {
      nodeType: 1,
      tagName: String(tag).toUpperCase(),
      id,
      hidden: false,
      disabled: false,
      value: "",
      textContent: "",
      _innerHTML: "",
      style: { setProperty() {}, removeProperty() {} },
      dataset: {},
      classList: makeClassList(),
      children: [],
      scrollTop: 0,
      scrollHeight: 800,
      clientHeight: 600,
      clientWidth: 280,
      offsetHeight: 36,
      parentElement: null,
      get innerHTML() { return this._innerHTML; },
      set innerHTML(v) { this._innerHTML = String(v ?? ""); },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener() {},
      querySelector(sel) { return makeEl(/input|textarea/i.test(sel || "") ? "INPUT" : "DIV"); },
      querySelectorAll() { return []; },
      closest() { return null; },
      focus() {},
      blur() {},
      scrollIntoView() {},
      getBoundingClientRect: () => ({ top: 0, bottom: 36, left: 0, right: 280, width: 280, height: 36 }),
      appendChild(c) { if (c && typeof c === "object") { this.children.push(c); c.parentElement = this; } return c; },
      append(...cs) { for (const c of cs) this.appendChild(c); },
      prepend(...cs) { for (const c of cs.reverse()) if (c && typeof c === "object") { this.children.unshift(c); c.parentElement = this; } },
      insertBefore(c) { return this.appendChild(c); },
      replaceChildren(...cs) { this.children = []; this.append(...cs); },
      contains(n) { return n === this || this.children.some((c) => c === n || c.contains?.(n)); },
      remove() {},
      showModal() { this.open = true; },
      close() { this.open = false; },
    };
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!sel) return null;
    if (els.has(sel)) return els.get(sel);
    const id = sel.startsWith("#") ? sel.slice(1) : "";
    const tag = /btn|tab/i.test(sel) ? "BUTTON" : "DIV";
    const el = makeEl(tag, id);
    if (sel === "#super-thread") el.parentElement = makeEl("DIV", "v-calico");
    els.set(sel, el);
    return el;
  };
  for (const sel of [
    "#notes-pane", "#open-notes-btn", "#open-notes-dot", "#calico-threads-dot",
    "#calico-threads-list", "#np-threads-cnt", "#np-threads-more",
    "#np-tab-threads", "#np-tab-tasks", "#np-panel-threads", "#np-panel-tasks",
    "#pending-wrap", "#pending-bar", "#pending-list", "#super-thread", "#thread-drawer", "#td-body", "#td-list",
  ]) getEl(sel);

  const doc = {
    documentElement: makeEl("HTML"),
    body: makeEl("BODY"),
    hidden: false,
    hasFocus: () => true,
    createElement: (tag) => makeEl(tag),
    createDocumentFragment: () => makeEl("DIV"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {},
    removeEventListener() {},
  };

  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() {} },
    document: doc,
    window: null,
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", hostname: "127.0.0.1" },
    history: { state: {}, replaceState() {}, pushState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "NodeTest", platform: "Linux" },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    innerWidth: 1440,
    innerHeight: 900,
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    requestAnimationFrame: (fn) => { fn(nowMs); return 0; },
    cancelAnimationFrame() {},
    setTimeout: (fn, ms = 0) => { const id = ++timerSeq; timers.set(id, { fn, at: nowMs + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0,
    clearInterval() {},
    addEventListener() {},
    removeEventListener() {},
    dispatchEvent() { return true; },
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    TextEncoder, TextDecoder, AbortController,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    fetch: async (url, init = {}) => {
      const u = String(url);
      const body = init.body ? JSON.parse(init.body) : null;
      apiCalls.push({ url: u, method: init.method || "GET", body });
      if (u.includes("/api/super/dismiss")) {
        return {
          ok: true,
          status: 200,
          headers: { get: () => "application/json" },
          json: async () => ({ ok: true }),
          text: async () => '{"ok":true}',
        };
      }
      return {
        ok: false,
        status: 404,
        headers: { get: () => "application/json" },
        json: async () => ({}),
        text: async () => "{}",
      };
    },
    URL, URLSearchParams, Date, Math, Map, Set, WeakMap, Array, Object, String, Number, Boolean, RegExp, JSON, Promise, Error,
    TypeError, Uint8Array, Intl,
    performance: { now: () => nowMs },
    encodeURIComponent, decodeURIComponent,
    CSS: { escape: (s) => String(s).replace(/([^\w-])/g, "\\$1"), supports: () => true },
    HTMLDialogElement: { prototype: {} },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });

  const hook = [
    "window.__coldTest = {",
    "  setView: (v) => { view = v; },",
    "  setState: (st) => { localState = Object.assign({ agents: [], shells: [], workspaces: [], panes: [], ok: true }, st); state = mergedState(); },",
    "  setSup: (s) => { sup = normSup(s); dismissedLocal.clear(); pickedReplyOpts.clear(); pendingSays.length = 0; invalidateCalicoThreadsMenu(); },",
    "  activePending,",
    "  activeCardPendingIdSet,",
    "  entryPendingNow,",
    "  replyOptsMarkup,",
    "  isCiteTargetOpenPending,",
    "  dismissPending,",
    "  renderCalicoThreadsMenu,",
    "};",
  ].join("\n");
  const idx = appSrc.lastIndexOf("})();");
  assert.ok(idx > 0, label + ": expected IIFE closing");
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(appSrc.slice(0, idx) + hook + appSrc.slice(idx)), ctx, { filename: label });
  vm.runInContext(webThreadSrc, ctx, { filename: label + ":thread" });

  return { T: ctx.window.__coldTest, ctx, getEl, apiCalls };
}

(async () => {
  for (const tgt of appTargets) {
    const { T, ctx, getEl, apiCalls } = createHarness(tgt.label, tgt.src);
    ctx.window.CalicoI18n.setLang("zh");
    T.setView("calico");

    const now = Date.now();
    const tsHr = (h) => new Date(now - h * 3600000).toISOString();

    const coldOpt = { id: "e101", role: "calico", text: "Send digest reply?", at: tsHr(96), topic: "Daily Digest", options: ["Send draft", "Edit first"] };
    const coldChk = { id: "e102", role: "calico", text: "Verify release draft", at: tsHr(80), topic: "Release Check", check: true };
    const dismissedOpt = { id: "e103", role: "calico", text: "Old dismissed card", at: tsHr(50), topic: "Daily Digest", options: ["Yes", "No"], pick: { state: "dismissed", at: tsHr(10) } };
    const freshOpt = { id: "e201", role: "calico", text: "Ship hotfix now?", at: tsHr(1), topic: "Hotfix", options: ["Ship", "Wait"] };
    const entries = [coldOpt, coldChk, dismissedOpt, freshOpt];

    T.setState({ agents: [] });
    T.setSup({
      router: { status: "idle", alive: true },
      hasPending: true,
      pending: [{ id: "e201", at: tsHr(1), summary: "Ship hotfix now?", options: ["Ship", "Wait"], kind: "opt" }],
      entries,
      workers: [],
      topics: [
        {
          root_id: "e100", latest_id: "e103", latest_at: tsHr(50), latest_role: "calico",
          topic: "Daily Digest", title: "Daily Digest", total_count: 3, entry_ids: ["e100", "e101", "e103"],
          pending_ids: ["e101"], pending_kind: "opt", focus_id: "e101",
        },
        {
          root_id: "e102", latest_id: "e102", latest_at: tsHr(80), latest_role: "calico",
          topic: "Release Check", title: "Release Check", total_count: 2, entry_ids: ["e102"],
          pending_ids: ["e102"], pending_kind: "check", focus_id: "e102",
        },
        {
          root_id: "e201", latest_id: "e201", latest_at: tsHr(1), latest_role: "calico",
          topic: "Hotfix", title: "Hotfix", total_count: 2, entry_ids: ["e201"],
          pending_ids: ["e201"], pending_kind: "opt", focus_id: "e201",
        },
      ],
    });
    T.renderCalicoThreadsMenu();

    // 1) 24h pending bar stays strictly 24h (only e201), while activeCardPendingIdSet includes 24h..7d e101 & e102.
    assert.deepEqual(Array.from(T.activePending(), (p) => p.id), ["e201"], tgt.label + ": pending-bar stays 24h");
    const cardPend = T.activeCardPendingIdSet();
    assert.equal(cardPend.has("e101"), true, tgt.label + ": 96h topic opt card must be in activeCardPendingIdSet");
    assert.equal(cardPend.has("e102"), true, tgt.label + ": 80h topic check card must be in activeCardPendingIdSet");
    assert.equal(cardPend.has("e201"), true, tgt.label + ": fresh 1h card must be in activeCardPendingIdSet");
    assert.equal(cardPend.has("e103"), false, tgt.label + ": genuinely dismissed card must not be pending");

    // 2) Cold 96h --opt card renders clickable options + inline dismiss (NOT fake "已划掉 暂不处理" receipt!).
    assert.equal(T.entryPendingNow(entries, 0, "e101"), true, tgt.label + ": entryPendingNow must be true for 96h open topic card");
    const coldOptHtml = T.replyOptsMarkup(coldOpt, 0, entries, cardPend, { inDrawer: true });
    assert.ok(coldOptHtml.includes('data-opt="Send draft"') && coldOptHtml.includes('data-opt="Edit first"'),
      tgt.label + ": 96h open card must render real clickable option buttons, got: " + coldOptHtml);
    assert.ok(!coldOptHtml.includes("reply-receipt") && !coldOptHtml.includes("已划掉"),
      tgt.label + ": 96h open card must NEVER falsely render dismissed receipt: " + coldOptHtml);
    assert.ok(coldOptHtml.includes('data-dismiss="e101"'),
      tgt.label + ": 96h topic-only pending card must include inline dismiss trigger: " + coldOptHtml);

    // 3) Fresh <24h --opt card does NOT add an extra data-dismiss button inside .reply-opts-aux.
    const freshOptHtml = T.replyOptsMarkup(freshOpt, 3, entries, cardPend);
    assert.ok(freshOptHtml.includes('data-opt="Ship"') && !freshOptHtml.includes('data-dismiss="e201"'),
      tgt.label + ": fresh <24h card must keep clean .reply-opts-aux without duplicate dismiss trigger");

    // 4) Cold 80h --check card renders clickable mark-handled button (NOT fake done).
    const coldChkHtml = T.replyOptsMarkup(coldChk, 1, entries, cardPend, { inDrawer: true });
    assert.ok(coldChkHtml.includes('data-ack="e102"'),
      tgt.label + ": 80h open check card must render clickable data-ack button: " + coldChkHtml);

    // 5) Genuinely dismissed card renders dismissed receipt with timestamp.
    const disHtml = T.replyOptsMarkup(dismissedOpt, 2, entries, cardPend, { inDrawer: true });
    assert.ok(disHtml.includes("reply-receipt") && disHtml.includes("is-dismissed") && disHtml.includes("rr-time"),
      tgt.label + ": genuinely dismissed card renders receipt with timestamp: " + disHtml);

    // 6) Cite pill pending indicator matches 7d topic pending state.
    assert.equal(T.isCiteTargetOpenPending(coldOpt, "e101"), true, tgt.label + ": 96h open card cite pill shows pending");

    // 7) Clicking inline dismiss calls /api/super/dismiss, clears Notebook orange dot, and collapses card to dismissed receipt.
    await T.dismissPending("e101");
    assert.ok(apiCalls.some((c) => c.url.includes("/api/super/dismiss") && c.body?.id === "e101"),
      tgt.label + ": dismissPending must POST /api/super/dismiss for cold card");
    T.renderCalicoThreadsMenu();
    const nbHtml = getEl("#calico-threads-list").innerHTML;
    const digestMatch = nbHtml.match(/data-th-pick="e100"[^>]*>/);
    assert.ok(!digestMatch || !digestMatch[0].includes('data-th-pending="1"'),
      tgt.label + ": Daily Digest pending orange dot must clear immediately after dismiss: " + nbHtml);
    assert.equal(T.activeCardPendingIdSet().has("e101"), false, tgt.label + ": dismissed e101 removed from activeCardPendingIdSet");
    assert.equal(T.isCiteTargetOpenPending(coldOpt, "e101"), false, tgt.label + ": dismissed e101 cite pill clears pending");
    const afterDisHtml = T.replyOptsMarkup(coldOpt, 0, entries, T.activeCardPendingIdSet(), { inDrawer: true });
    assert.ok(afterDisHtml.includes("reply-receipt") && afterDisHtml.includes("is-dismissed") && afterDisHtml.includes("rr-time"),
      tgt.label + ": dismissed 96h card immediately collapses to timestamped dismissed receipt: " + afterDisHtml);
  }
  console.log("ALL_COLD_PENDING_DISMISS_WEB_TESTS_OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("cold 7d pending web test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "ALL_COLD_PENDING_DISMISS_WEB_TESTS_OK") {
		t.Fatalf("unexpected node test output: %s", string(out))
	}
}
