package web

import "testing"

// The main chat's turn nav, run from its own source against a stub page: a cold boot before the
// first layout, the real (notebook-shifted) gutter, in-place messages, reply pairing, filling and
// paging one page at a time with a bounded stretch.
func TestMainChatTurnNav(t *testing.T) {
	t.Parallel()
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
let finished = false;
process.on("exit", () => { if (!finished) { console.error("async checks never finished"); process.exitCode = 1; } });

function el(q = {}) {
  const classes = new Set(), on = {};
  return {
    hidden: false, style: {}, dataset: {}, attrs: {}, children: [], textContent: "", q, on, classes,
    classList: { toggle: (c, f) => ((f ?? !classes.has(c)) ? classes.add(c) : classes.delete(c)), contains: (c) => classes.has(c) },
    setAttribute(k, v) { this.attrs[k] = v; },
    addEventListener(type, fn) { on[type] = fn; },
    getBoundingClientRect: () => ({ top: 0, bottom: 0, left: 0, width: 800 }),
    contains: () => true, focus() {},
  };
}
const qEl = el(), aEl = el(), pin = el(), excerpt = el(), nav = el(), col = el(), track = el();
const card = el({ ".tn-q": qEl, ".tn-a": aEl, ".tn-pin": pin, ".tn-excerpt": excerpt });
Object.defineProperty(track, "innerHTML", { set(h) { track.children = Array.from({ length: h.split("<i").length - 1 }, () => el()); } });
const sc = Object.assign(el(), { clientHeight: 170, scrollHeight: 170, scrollTop: 0, offsetTop: 0 }); // room for 5 ticks
let shift = 0;
const box = Object.assign(el(), { parentElement: sc, getBoundingClientRect: () => ({ left: shift }) });
const dom = { "#turn-nav": nav, "#tn-track": track, "#tn-card": card, "#super-thread": box, "#v-calico": col, "#turn-nav .tn-pin": pin };

let entries = [], older = false, layout = null, answer = null;
const calls = [], jumps = [], pinned = [], win = {};
const ctx = {
  $: (s, root) => (root ? root.q[s] : dom[s]),
  view: "calico", activeThreadRoot: null, sup: { chat_revision: 1 }, console, setTimeout, clearTimeout,
  document: { hidden: false, elementsFromPoint: () => [] },
  performance: { now: () => 0 },
  getComputedStyle: () => ({ paddingLeft: "143px" }),
  ResizeObserver: class { constructor(fn) { layout = fn; } observe() {} },
  MutationObserver: class { observe() {} },
  addEventListener: (type, fn) => { win[type] = fn; }, requestAnimationFrame: (fn) => setTimeout(fn, 0),
  narrow: () => false, tx: (k, d) => d, ICON_BOOKMARK: "",
  entryIdNum: (id) => Number(String(id || "").slice(1)) || 0,
  isHiddenSuperEntry: (e) => !!e.hidden, isPendingChatDelete: () => false,
  chatEntries: () => entries, canLoadOlder: () => older, canLoadNewer: () => false, activePinned: () => [],
  extractCalicoAnchorEl: () => null,
  formatUserTimelineSnippet: (e) => e.text, cleanThreadLines: (s) => [s], firstCleanThreadLine: (s) => s,
  jumpToEntry: (id, opts) => jumps.push([id, { ...opts }]),
  togglePin: (id, force, e) => pinned.push([id, e.id]),
  api: (url) => { calls.push(url); return new Promise((r) => { answer = r; }); },
};
vm.createContext(ctx);
vm.runInContext(fs.readFileSync("js/06b-turn-nav.js", "utf8"), ctx);
const T = vm.runInContext("turnNav", ctx), KEEP = vm.runInContext("TURN_NAV_KEEP", ctx);
const user = (n, more) => ({ id: "e" + n, role: "user", text: "q" + n, ...more });
const said = (n, more) => ({ id: "e" + n, role: "calico", text: "a" + n, ...more });
const users = (from, n) => Array.from({ length: n }, (_, i) => user(from + i));
const ids = () => Array.from(T.users, (i) => T.k.recs[i].id);
const hover = (k) => track.on.pointermove({ pointerType: "mouse", clientY: k * 12 + 6, movementX: 0 });
const wheelToTop = () => nav.on.wheel({ deltaY: -32000, deltaMode: 0, clientY: 6, preventDefault() {} });
const flush = () => new Promise((r) => setImmediate(r));

// Cold boot: renderSuper syncs before the first layout has measured any room.
entries = [user(1), said(2), user(3, { hidden: true, in_place: true, re: { entry: "e2" } }), { id: "e4", role: "event" }, user(5)];
ctx.syncTurnNav();
assert.equal(nav.hidden, true);
assert.deepEqual(ids(), ["e1", "e3", "e5"], "an in-place reply is one of my messages");

// The notebook slid the column so only the 20px minimum gutter is left: compact ticks.
shift = -123; layout();
assert.deepEqual([nav.hidden, nav.classes.has("is-compact"), track.children.length], [false, true, 3]);
shift = -103; layout();
assert.deepEqual([nav.classes.has("is-compact"), nav.classes.has("is-snug")], [false, true], "40px still fits the full ticks");
shift = 0; layout();
assert.equal(nav.classes.has("is-compact"), false, "a roomy gutter gets the full ticks");
ctx.narrow = () => true; layout();
assert.equal(nav.hidden, true, "desktop only");
ctx.narrow = () => false; layout();

// An in-place reply jumps like search does; its bookmark stays on its own id.
hover(1);
assert.equal(qEl.textContent, "q3");
pin.on.click();
assert.deepEqual(pinned, [["e3", "e3"]]);
excerpt.on.click();
assert.deepEqual(jumps.pop(), ["e3", { sourceId: "e3", targetId: "e2", recordReturn: true }]);
assert.equal(card.hidden, true);

// Pairing: a reply naming my message wins wherever it sits; an unbound one only inside my turn.
const replyOf = (list, id) => {
  const { recs } = ctx.turnNavRecords(list);
  return ctx.turnNavReply(recs, recs.findIndex((r) => r.id === id))?.id ?? null;
};
assert.equal(replyOf([user(1), user(2), said(3, { re: { entry: "e1" } }), said(4)], "e1"), "e3", "found past my next message");
assert.equal(replyOf([user(1), user(2), said(3, { re: { entry: "e1" } }), said(4)], "e2"), "e4");
assert.equal(replyOf([user(1), said(2), said(3, { turn_origin: "e1" })], "e1"), "e3", "bound beats an earlier unbound reply");
assert.equal(replyOf([user(1), said(2, { re: { worker: "w-1" } }), said(3, { turn_origin: "e9" })], "e1"), null, "bound elsewhere is not mine");
assert.equal(replyOf([user(1), user(2), said(3)], "e1"), null, "an unbound reply after my next message is not mine");
assert.equal(replyOf([user(1, { silent_ack: true }), said(2)], "e1"), null);

// Merge: the newer source is authoritative over its range; outside parts survive only when they meet.
const span = (list, more) => ({ ...ctx.turnNavRecords(list), hasOlder: false, hasNewer: false, ...more });
const base = span([user(10), said(11), user(15), user(18), user(20)], { hasOlder: true });
const merged = ctx.turnNavMerge(base, span([user(16), user(20), user(22), { id: "e30", role: "event" }]));
assert.deepEqual(Array.from(merged.recs, (r) => r.id), ["e10", "e11", "e15", "e16", "e20", "e22"]);
assert.deepEqual([merged.firstN, merged.lastN, merged.hasOlder], [10, 30, true]);
assert.equal(ctx.turnNavMerge(base, span([user(40)])).firstN, 40, "a disjoint window replaces the stretch");

(async () => {
  // Short of ticks with older history: fill one page at a time, never under the pointer.
  entries = [user(100), said(101), user(110)]; older = true;
  ctx.syncTurnNav();
  ctx.syncTurnNav();
  assert.deepEqual(calls, ["/api/super/earlier?before=e100&limit=120"]);
  hover(1);
  answer({ entries: [user(60), { id: "e70", role: "event" }, user(80), said(81, { turn_origin: "e80" })], has_older: true });
  await flush();
  assert.deepEqual(ids(), ["e60", "e80", "e100", "e110"]);
  assert.deepEqual([track.children.length, qEl.textContent], [2, "q110"], "ticks under an open card hold still");
  assert.equal(calls.at(-1), "/api/super/earlier?before=e60&limit=120", "still short: the next page");
  excerpt.on.click();
  assert.equal(jumps.pop()[0], "e110", "the click lands on the previewed message");
  assert.equal(track.children.length, 4, "ticks catch up once the card closes");
  answer({ entries: [], has_older: false });
  await flush();
  assert.deepEqual([T.k.hasOlder, calls.length], [false, 2], "history ran out: filling stops");

  // A revision reset drops the answer in flight; filling carries on from the new stretch.
  entries = [user(300)];
  older = true;
  ctx.syncTurnNav();
  ctx.sup.chat_revision = 2;
  entries = [user(500)];
  ctx.syncTurnNav();
  answer({ entries: [user(290)], has_older: true });
  await flush();
  assert.deepEqual(ids(), ["e500"]);
  assert.equal(calls.at(-1), "/api/super/earlier?before=e500&limit=120");

  // Paging back stays bounded and the window keeps its message; closing returns to the main view's range.
  entries = users(5000, 10);
  ctx.syncTurnNav();
  answer({ entries: [], has_older: true });
  await flush();
  for (let p = 1; p <= 5; p++) {
    wheelToTop();
    const first = T.k.firstN, shown = T.k.recs[T.users[T.start + T.slot]].id;
    assert.equal(calls.at(-1), "/api/super/earlier?before=e" + first + "&limit=120");
    answer({ entries: users(first - 120, 120), has_older: true });
    await flush();
    assert.equal(T.k.recs[T.users[T.start + T.slot]].id, shown, "page " + p + " keeps the window");
  }
  assert.ok(T.k.recs.length <= KEEP && T.k.hasNewer && T.k.lastN < 5000, "far end dropped");
  ctx.turnNavHide();
  assert.deepEqual(ids(), entries.map((e) => e.id));
  assert.equal(T.users[T.start + T.count - 1], T.users.at(-1), "back on the reading position");

  // A served history: rounds of my message, replies and events, entry numbers 1..N.
  let hist = [], served = calls.length;
  const chat = (rounds, replies, events) => Array.from({ length: rounds * (1 + replies + events) }, (_, i) => {
    const j = i % (1 + replies + events);
    return j === 0 ? user(i + 1) : j <= replies ? said(i + 1) : { id: "e" + (i + 1), role: "event" };
  });
  const drain = async () => { // answers until nothing more is asked, or plainly a runaway
    for (let i = 0; served < calls.length && i < 30; i++) {
      const [, dir, n] = calls[served++].match(/(before|after)=e(\d+)/);
      const page = dir === "before" ? hist.slice(Math.max(0, n - 121), n - 1) : hist.slice(n, +n + 120);
      answer({ entries: page, has_older: page[0] !== hist[0], has_newer: page.at(-1) !== hist.at(-1) });
      await flush();
    }
  };
  const notch = (dy, k = 15) => nav.on.wheel({ deltaY: dy, deltaMode: 0, clientY: k * 12 + 6, preventDefault() {} });

  // The reported chat: 95 rounds of my message, nine replies and a hidden event; 60 entries loaded, room
  // for 31 ticks. One wheel notch each way fetches one page and the page landing asks for nothing more,
  // though it leaves the window near both edges; the preview stays on its message.
  hist = chat(95, 9, 1);
  ctx.sup.chat_revision = 3; sc.clientHeight = 482;
  entries = hist.slice(-60);
  let sent = calls.length;
  ctx.syncTurnNav(); layout();
  await drain();
  assert.deepEqual([calls.length - sent, T.count], [3, 31], "filled in three pages");
  for (const dy of [-128, 128]) {
    sent = calls.length;
    notch(dy);
    const shown = qEl.textContent;
    await drain();
    assert.deepEqual([calls.length - sent, qEl.textContent], [1, shown], "one page for a notch of " + dy);
  }
  assert.equal(T.k.recs.length, KEEP, "the far end dropped each way");

  // My messages sparse among replies and events: filling gives up after a few pages, yet the wheel pages
  // on past a full stretch still short of ticks, the far end dropping but never the message on screen.
  hist = chat(40, 119, 80);
  ctx.sup.chat_revision = 4;
  entries = hist.slice(-60);
  sent = calls.length;
  ctx.syncTurnNav();
  await drain();
  assert.deepEqual([calls.length - sent, T.users.length], [4, 2], "filling stops short");
  for (let p = 1; p <= 4; p++) {
    sent = calls.length;
    notch(-128, 0);
    const shown = qEl.textContent;
    await drain();
    assert.deepEqual([calls.length - sent, qEl.textContent], [1, shown], "page " + p);
  }
  assert.ok(T.users.length < T.cap && T.k.recs.length === KEEP && T.k.hasNewer, "paged past a full stretch");

  // Leaving closes the card: a switch still aimed at the card drops, a refresh meanwhile keeps the close; only
  // coming back or acting cancels it, and the window losing focus closes it at once.
  ctx.sup.chat_revision = 5; older = false;
  entries = users(9000, 8);
  sent = calls.length;
  ctx.syncTurnNav();
  const wait = (ms) => new Promise((r) => setTimeout(r, ms));
  const leave = () => nav.on.pointerleave({ pointerType: "mouse" });
  const aim = (k) => track.on.pointermove({ pointerType: "mouse", clientY: k * 12 + 6, movementX: 4 });
  card.getBoundingClientRect = () => ({ top: 0, bottom: 96 });
  hover(3); aim(1); leave();
  await wait(200);
  assert.equal(card.hidden, true, "a switch aimed at the card does not hold it open past leaving");
  hover(3); aim(1); card.on.pointerenter();
  await wait(150);
  assert.deepEqual([card.hidden, qEl.textContent], [false, "q9003"], "the pointer reached the card: no switch");
  leave();
  entries = [...entries, said(9008)];
  ctx.syncTurnNav();
  assert.deepEqual([card.hidden, qEl.textContent], [false, "q9003"], "refreshed in place");
  await wait(200);
  assert.equal(card.hidden, true, "a refresh does not cancel the close");
  hover(2); leave(); nav.on.pointerenter();
  await wait(200);
  assert.equal(card.hidden, false, "coming back keeps it");
  leave(); track.on.keydown({ key: "ArrowUp", preventDefault() {} });
  await wait(200);
  assert.deepEqual([card.hidden, qEl.textContent], [false, "q9001"], "a key press keeps it");
  win.blur();
  assert.equal(card.hidden, true, "the window losing focus closes it");
  assert.equal(calls.length, sent, "nothing fetched");

  // A topic shown in place of the chat has ticks of its own, for what is loaded of it; the chat's come back after.
  older = true;
  ctx.activeThreadRoot = "e9001";
  ctx.syncTurnNav({ list: [user(9001), said(9002), user(9005)], hasOlder: true, hasNewer: true });
  await flush();
  assert.deepEqual(ids(), ["e9001", "e9005"], "the topic's messages alone");
  sc.scrollTop = 0; layout();
  assert.equal(T.cur, -1, "its end is not the newest while later messages are missing");
  assert.equal(calls.length, sent, "the chat's history is not paged for it");
  ctx.syncTurnNav({ list: [user(8990), user(9001), said(9002), user(9005), user(9010)], hasNewer: false });
  layout();
  assert.deepEqual([ids(), T.cur], [["e8990", "e9001", "e9005", "e9010"], 3], "it grows as the topic pages");
  ctx.activeThreadRoot = null; older = false;
  ctx.syncTurnNav();
  assert.equal(ids()[0], "e9000", "the chat's again");
  finished = true;
})().catch((err) => { console.error(err); process.exit(1); });
`
	if out, err := runNodeScript(t, ".", script); err != nil {
		t.Fatalf("turn nav check failed: %v\n%s", err, out)
	}
}
