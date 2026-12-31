package web

import "testing"

// The sidebar's data side in node: 07d + 07e (the real modules) keep the tree and the status-row tags in
// step off the page, share the lists without duplicate requests, boot lightly by status, drop answers
// across a sign-out, leave Calico's workers out, and tag a project's own sessions only, matched by its
// conversation or kind + machine + full session; then 11a's projSideTags writes, keeps, renames, skips and
// removes the tags on fake rows; and 07e's projAsk, fed what the session store lists live, merges reloads for
// new sessions (none once a load began since), and marks a by-status change for one reload when the tree opens.
func TestProjectSideSync(t *testing.T) {
	t.Parallel()
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const src = fs.readFileSync("js/07d-projects.js", "utf8") + fs.readFileSync("js/07e-project-sessions.js", "utf8");
const h11 = fs.readFileSync("js/11a-ext-history.js", "utf8");
const a0 = h11.indexOf("  let projSideRows = "), a1 = h11.indexOf("\n  }\n", a0) + 4;
assert.ok(a0 > 0 && a1 > a0, "11a projSideTags located");

function makeEl(id) {
  const el = {
    id, value: "", hidden: undefined, open: false, textContent: "", innerHTML: "", dataset: {},
    addEventListener() {}, setAttribute() {}, removeAttribute() {}, getAttribute: () => null, focus() {},
    showModal() { el.open = true; }, close() { el.open = false; },
    contains: () => false, querySelector: () => null, querySelectorAll: () => [],
  };
  return el;
}
const els = new Map();
const $ = (sel) => { if (!els.has(sel)) els.set(sel, makeEl(sel)); return els.get(sel); };
const calls = [], sCalls = [], timers = [];
const api = (path, opts = {}) => new Promise((resolve, reject) => ((path === "/api/super/project-sessions" || path === "/api/super/project-sessions?sidebar=1") ? sCalls : calls).push({ path, opts, resolve, reject }));
const side = { paint: 0, reset: 0, tags: 0 };
let created = 0;
const sidKey = (hub, sid) => (sid ? JSON.stringify([hub || "", sid]) : "");
const ctx = vm.createContext({
  $, api, view: "calico", state: { ok: true, machines: [] }, ROUTER: "calico",
  setTimeout: (f) => timers.push(f), clearTimeout() {},
  enhanceDirInput() {}, inlineDirPick() {}, narrow: () => false,
  esc: (s) => String(s ?? "").replace(/[&<>"']/g, (ch) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[ch]),
  tx: (k, fb, vars) => String(fb).replace(/\{(\w+)\}/g, (_, n) => (vars && n in vars ? String(vars[n]) : "")),
  toast() {},
  document: { activeElement: null, body: {}, createElement: () => { created++; return { className: "", textContent: "", title: "" }; } },
  engineDisplayName: (k) => k, engineGlyph: () => "",
  sidKey, sidOf: (o) => sidKey(o?.hub, o?.sid),
  projChooseOwner() {}, projCloseSessionMenus() {},
  projSidePaint: () => side.paint++, projSideReset: () => side.reset++, projSideTags: () => side.tags++,
});
vm.runInContext(src + "\n;globalThis.__p = { loadProjects, loadSessions, projApply, projSessionChanged, projRoute, resetProjects, projSideEnter, projSideBoot, projTagOf, projLiveSet, projUI };", ctx);
const P = ctx.__p, U = P.projUI, body = $("#projects-body"), tree = $("#proj-side-tree");
const tick = () => new Promise((r) => setImmediate(r));
const last = () => calls[calls.length - 1], sLast = () => sCalls[sCalls.length - 1];
// What the session store lists live (11a projLive's facts): its native rows, as they are now.
const live = (os) => P.projLiveSet(os.map((o) => ({ o, st: "work", name: "", duty: true, t: 0, sig: "" })), true);
tree.hidden = true;

(async () => {
  // Signed in, by status: the project list once (a second boot shares it); none, so no attribution.
  P.projSideBoot(); P.projSideBoot();
  assert.equal(calls.length, 1);
  assert.equal(sCalls.length, 0);
  last().resolve({ projects: [] });
  await tick();
  assert.equal(sCalls.length, 0, "no projects: by status asks no attribution");
  assert.equal(body.innerHTML, "", "the closed page is not painted");
  assert.ok(side.paint > 0 && side.tags > 0, "the tree and tags follow the list off the page");

  // Tree entry shares the list and asks attribution once; a failure can be retried.
  P.projSideEnter(); P.projSideEnter();
  assert.equal(calls.length, 1);
  assert.equal(sCalls.length, 1, "no duplicate in-flight request");
  sLast().reject(new Error("down"));
  await tick();
  P.projSideEnter();
  assert.equal(sCalls.length, 2, "retry after a failure");
  // Calico's workers belong to no project: their rows and records stay out of every list, count and tag.
  const worker = { kind: "claude", machine: "", session: "w-1", project: "a", worker: true };
  sLast().resolve({ sessions: [{ kind: "Claude", machine: "", session: "c-1", project: "a" }, worker, { kind: "codex", machine: "studio", session: "x-2", project: "" },
    { kind: "codex", machine: "", sid: "s-9", sid_aliases: ["old-9"], pane_id: "w9", project: "a" }], roots: [], recorded: [{ ...worker, session: "w-0" }] });
  await tick();
  assert.deepEqual([U.sessions.map((s) => s.session || s.sid), U.recorded.length], [["c-1", "x-2", "s-9"], 0], "worker rows and records are dropped");
  const native = { kind: "claude", machine: "", session: "c-1", pane_id: "7" };
  assert.equal(P.projTagOf(native), "", "no projects: no tags");

  assert.equal(calls.length, 2, "an unknown project refreshes the directory once");
  last().resolve({ projects: [{ id: "a", name: "First" }] });
  await tick();
  assert.equal(P.projTagOf(native), "First", "directory refreshed without navigating");
  const synced = calls.length + sCalls.length;
  // Tags: only the session's own project, by its conversation (the sid its launch named, or one merged into it) or the
  // exact native session; renames and moves show; a move with nothing in flight asks nothing.
  const p0 = side.paint;
  P.projApply({ id: "a", name: "Alpha" });
  assert.ok(side.paint > p0);
  assert.equal(P.projTagOf(native), "Alpha");
  assert.equal(P.projTagOf({ ...native, machine: "studio" }), "", "same id on another computer");
  assert.equal(P.projTagOf({ ...native, hub: "peer" }), "", "a linked hub's row");
  assert.equal(P.projTagOf({ ...native, session: "c-12" }), "", "full session id only");
  assert.equal(P.projTagOf({ kind: "codex", machine: "studio", session: "x-2" }), "", "uncategorized: no tag");
  assert.equal(P.projTagOf(worker), "", "a worker: no tag");
  assert.deepEqual([{ sid: "s-9", pane_id: "w9" }, { sid: "old-9", session: "n-9" }, { sid: "s-9", hub: "peer" }].map((o) => P.projTagOf({ kind: "codex", machine: "", ...o })),
    ["Alpha", "Alpha", ""], "a pending row by its conversation, also under an id merged into it; never another hub's same sid");
  P.projApply({ id: "a", name: "Renamed" });
  assert.equal(P.projTagOf(native), "Renamed");
  const before = U.sessions, row0 = before[0];
  P.projSessionChanged(native, "", true);
  assert.equal(P.projTagOf(native), "", "a move out of the project drops the tag");
  assert.ok(U.sessions !== before && U.sessions[0] !== row0 && row0.project === "a" && U.sessions[0].manual === true && U.sessions[1] === before[1],
    "a move replaces its row in a new list, the hub's row untouched, the others kept");
  const p1 = side.paint;
  P.projRoute("#/projects/a");
  assert.ok(side.paint > p1 && body.innerHTML === "", "route change off the page repaints the tree only");
  P.projSideEnter();
  assert.equal(calls.length + sCalls.length, synced, "nothing missing: nothing asked");

  // Sign-out clears the tree and tags; a boot cut short by it asks nothing more.
  const r0 = side.reset;
  P.resetProjects();
  assert.equal(side.reset, r0 + 1);
  assert.equal(P.projTagOf(native), "");
  P.projSideBoot();
  const nS = sCalls.length;
  P.resetProjects();
  last().resolve({ projects: [{ id: "a", name: "A" }] });
  await tick();
  assert.equal(U.list, null, "late answer dropped");
  assert.equal(sCalls.length, nS, "no attribution after the sign-out");
  // With projects, attribution follows once; a stored tree asks both at once.
  P.projSideBoot();
  last().resolve({ projects: [{ id: "a", name: "A" }] });
  await tick();
  assert.equal(sCalls.length, nS + 1);
  P.resetProjects();
  tree.hidden = false;
  const n0 = calls.length;
  P.projSideBoot();
  assert.equal(calls.length, n0 + 1);
  assert.equal(sCalls.length, nS + 2);

  // 11a's tags on fake status rows (the real projSideTags replaces the counter).
  vm.runInContext(h11.slice(a0, a1), ctx);
  tree.hidden = true;
  P.resetProjects();
  const item = (href) => {
    const a = { tag: null, classList: { contains: (c) => c === "item" }, getAttribute: () => href };
    const nm = { after: (el) => { a.tag = el; el.remove = () => { a.tag = null; }; } };
    a.querySelector = (s) => (s === ".nm" ? nm : s === ".ps-project" ? a.tag : null);
    return a;
  };
  const box = (rows) => ({ querySelectorAll: () => rows });
  const pane = { ...native, status: "working" }, other = { ...native, machine: "studio", pane_id: "8", status: "idle" };
  const A = item("#/p/7"), B = item("#/p/8"), C = item("#/x/e1"), H = item("#/h/h1"), S = item("#/p/7");
  els.set("#live-list", box([A, B, C])); els.set("#recent-list", box([H]));
  const rows = [["#/p/7", pane], ["#/p/8", other], ["#/x/e1", { kind: "codex", machine: "studio", session: "x-2", id: "e1", hub: "peer" }], ["#/h/h1", { kind: "codex", machine: "studio", session: "x-2", id: "h1" }]];
  ctx.projSideTags(rows, false);
  live([pane, other]);
  P.loadProjects(); last().resolve({ projects: [{ id: "a", name: "<b>A</b>" }] });
  P.loadSessions(); sLast().resolve({ sessions: [{ kind: "claude", machine: "", session: "c-1", project: "a" }, { kind: "codex", machine: "studio", session: "x-2", project: "" }], roots: [] });
  await tick();
  assert.equal(A.tag?.textContent, "<b>A</b>", "name as text, never HTML");
  assert.equal(A.tag.className, "ps-project");
  assert.ok(!H.tag, "an uncategorized row stays untagged");
  assert.ok(!B.tag && !C.tag, "other computer and linked hub stay untagged");
  assert.equal(created, 1);
  live([pane, other]);
  assert.equal(timers.length, 0, "sessions listed when the list landed ask nothing");
  const keep = A.tag;
  ctx.projSideTags();
  P.projApply({ id: "a", name: "B2" });
  assert.ok(A.tag === keep && A.tag.textContent === "B2" && created === 1, "unchanged rows untouched, renames in place");
  els.set("#recent-list", box([S]));
  ctx.projSideTags(rows.slice(0, 3), true);
  assert.equal(S.tag, null, "search results get no tag");
  els.set("#recent-list", box([H]));
  ctx.projSideTags(rows, false);

  // New native sessions merge into one reload; later passes ask nothing more.
  const fresh = { kind: "claude", machine: "", session: "n-1", pane_id: "9", status: "working" };
  const nS2 = sCalls.length, now = [pane, other, fresh, { ...fresh, session: "n-2", pane_id: "10" }];
  live(now);
  live(now);
  assert.equal(timers.length, 1);
  timers.shift()();
  assert.equal(sCalls.length, nS2 + 1);
  sLast().resolve({ sessions: [{ kind: "claude", machine: "", session: "c-1", project: "a" }, { kind: "claude", machine: "", session: "n-1", project: "a" }], roots: [] });
  await tick();
  live(now);
  assert.equal(timers.length, 0);
  assert.equal(P.projTagOf(fresh), "B2");
  // One asked while a load began since: that load covers it, nothing more is asked.
  now.push({ ...fresh, session: "n-3", pane_id: "11" });
  live(now);
  assert.equal(timers.length, 1);
  P.loadSessions();
  const nS4 = sCalls.length;
  timers.shift()();
  assert.equal(sCalls.length, nS4, "a load begun since the ask covers it");
  sLast().resolve({ sessions: [{ kind: "claude", machine: "", session: "c-1", project: "a" }, { kind: "claude", machine: "", session: "n-1", project: "a" }], roots: [] });
  await tick();
  // A known session's status change reloads only while the tree is shown.
  pane.status = "done"; live(now);
  assert.equal(timers.length, 0, "by status: no reload");
  assert.equal(U.sDirty, true, "by status: marked for the tree");
  // Switching to the tree reloads that once; a repeated switch, or one with nothing changed, asks nothing.
  const nS3 = sCalls.length;
  P.projSideEnter(); P.projSideEnter();
  assert.equal(sCalls.length, nS3 + 1, "switch to the tree: one reload");
  assert.equal(U.sDirty, false, "the reload clears the mark");
  sLast().resolve({ sessions: [{ kind: "claude", machine: "", session: "c-1", project: "a" }, { kind: "claude", machine: "", session: "n-1", project: "a" }], roots: [] });
  await tick();
  P.projSideEnter();
  assert.equal(sCalls.length, nS3 + 1, "switch without a change asks nothing");
  tree.hidden = false; pane.status = "idle"; live(now);
  assert.equal(timers.length, 1, "tree shown: one reload");
  timers.shift()();
  assert.equal(sCalls.length, nS3 + 2);
  // One session on two rows with different statuses is compared once per pass: no flapping.
  tree.hidden = true;
  live([pane, { ...native, id: "c1", status: "done" }]); live([pane, { ...native, id: "c1", status: "done" }]);
  assert.equal(U.sDirty, false, "same session twice in one pass: no change seen");
  pane.status = "done"; live([pane]);
  assert.equal(U.sDirty, true);

  P.resetProjects();
  assert.ok(!A.tag && !H.tag, "signed out: tags removed");
  assert.equal(U.sDirty, false, "signed out: mark cleared");
})().catch((err) => { console.error(err); process.exit(1); });
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("project sidebar sync failed: %v\n%s", err, out)
	}
}

// Live status (11a projLive → 07e projLiveSet), from the session store's selection: project rows show what it lists
// live of this hub's personal sessions, by their conversation first (a pending row's sid, an id merged into it, one
// the page learned) else kind + machine + session, never a linked hub's or Calico's; the hub's rows are never written,
// a changed row is a new object and the rest stay; a quiet pass walks no rows; a change redraws the tree
// and the open page's list repaints only for its own rows, keeping a filter chip's focus; a GET older than the
// push keeps it; an ended row goes back to the hub's; opening a finished pane (the bare call) reads its row; a duty or
// countdown change alone redraws the tree once; 07f's split is keyed by each row's projSessKey.
func TestProjectLiveStatus(t *testing.T) {
	t.Parallel()
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const src = fs.readFileSync("js/07d-projects.js", "utf8") + fs.readFileSync("js/07e-project-sessions.js", "utf8");
const h11 = fs.readFileSync("js/11a-ext-history.js", "utf8");
const b0 = h11.indexOf("  const PROJ_LIVE_ST"), b1 = h11.indexOf("\n  }\n", h11.indexOf("function projLive(", b0)) + 4;
assert.ok(b0 > 0 && b1 > b0, "11a projLive located");

const makeEl = () => ({ hidden: undefined, innerHTML: "", dataset: {}, addEventListener() {}, setAttribute() {}, getAttribute: () => null, contains: () => false, querySelector: () => null, querySelectorAll: () => [] });
const els = new Map();
const $ = (sel) => { if (!els.has(sel)) els.set(sel, makeEl()); return els.get(sel); };
const sbody = { contains: (a) => !!a?.inBox };
const sCalls = [], seen = { draw: 0, pa: 0 }, paints = [], L = { agents: [], exts: [] };
// 01's conversation keys, with the ids a list taught the page (sid_aliases).
const sidKey = (hub, sid) => (sid ? JSON.stringify([hub || "", sid]) : ""), aliases = new Map();
const ctx = vm.createContext({
  $, view: "calico", state: { ok: true, machines: [] }, ROUTER: "calico",
  api: (path) => new Promise((resolve, reject) => ((path === "/api/super/project-sessions" || path === "/api/super/project-sessions?sidebar=1") ? sCalls : []).push({ resolve, reject })),
  setTimeout() {}, clearTimeout() {}, enhanceDirInput() {}, inlineDirPick() {}, narrow: () => false, toast() {},
  esc: (s) => String(s ?? "").replace(/[&<>"']/g, (ch) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[ch]),
  tx: (k, fb, vars) => String(fb).replace(/\{(\w+)\}/g, (_, n) => (vars && n in vars ? String(vars[n]) : "")),
  document: { activeElement: null, body: {} },
  engineDisplayName: (k) => k, engineGlyph: () => "",
  sidKey, sidOf: (o) => { const k = sidKey(o?.hub, o?.sid); return aliases.get(k) || k; },
  projSidePaint() {}, projSideReset() {}, projSideTags() {},
  projSideDraw: () => seen.draw++, paPaint: () => seen.pa++,
  isCalicoOwned: (a) => a.name === "calico", effectiveAgentStatus: (a) => a.status,
  cleanLabel: (s) => (typeof s === "string" ? s.replace(/\s+/g, " ").trim() : ""),
  buildCalicoSessionFilter: () => ({ visibleAgents: L.agents, visibleExt: L.exts }),
  // The same pass's 上班 / 下班 split for the tree (02 / 11a), with both lists landed; a countdown (dutyOf) by its clock.
  isOffDuty: (a) => a.duty === "off", extOnDuty: (e) => !!e.live, liveOrderMs: () => 0, liveStableKey: () => "", offPaneMs: () => 0, offExtMs: () => 0, _lastExtSig: "0",
  dutyOf: (o) => o.clock || null,
});
vm.runInContext(src + "\n" + h11.slice(b0, b1) + "\n;globalThis.__p = { loadSessions, projScope, projUI, duty: () => projDuty };", ctx);
// The page's list (07e's renderer) only records what it was asked to keep focused.
ctx.projSessPaint = (focus) => paints.push(focus && [...focus]);
const P = ctx.__p, U = P.projUI, tick = () => new Promise((r) => setImmediate(r));
const S = (k) => U.sessions.find((s) => s.session === k || s.pane_id === k);
// A walk over the rows (iterating, their length, any array method) throws; a row by its index reads.
const noWalk = (f) => {
  const keep = U.sessions;
  U.sessions = U.indexed = new Proxy(keep, { get(t, p) { if (p === Symbol.iterator || p === "length" || typeof t[p] === "function") throw new Error("walked the project rows"); return t[p]; } });
  try { f(); } finally { U.sessions = U.indexed = keep; }
};
const hubRows = () => [
  { kind: "claude", machine: "", session: "c-1", project: "a", status: "confirm" },
  { kind: "codex", machine: "", sid: "sid-9", pane_id: "9", project: "a", status: "work" },
  { kind: "claude", machine: "", session: "h-1", project: "a", status: "work" },
  { kind: "codex", machine: "studio", session: "x-2", project: "", status: "read" },
];
const pane = { is_agent: true, kind: "Claude", machine: "", session: "c-1", pane_id: "7", status: "blocked" };
// Started from a project: its row has no native session yet, only the conversation (sid) its launch named.
const launched = { is_agent: true, kind: "codex", machine: "", sid: "sid-9", session: "n-9", pane_id: "9", status: "done" };
const peer = { is_agent: true, hub: "peer", kind: "claude", machine: "", session: "h-1", pane_id: "3", status: "done" };
const router = { is_agent: true, name: "calico", kind: "claude", machine: "", session: "h-1", pane_id: "1", status: "blocked" };
const outside = { kind: "codex", machine: "studio", session: "x-2", id: "e1", live: true, status: "working" };
const live = (agents = [pane, launched, peer, router]) => ctx.projLive({ visibleAgents: agents, visibleExt: [outside] });

(async () => {
  P.loadSessions(); sCalls.at(-1).resolve({ sessions: hubRows(), roots: [] }); await tick();
  const hub = U.sessions;
  live();
  assert.deepEqual(["c-1", "9", "h-1", "x-2"].map((k) => S(k).status), ["confirm", "done", "work", "work"], "live rows by key or a pending row's sid; linked hub and Calico's ignored");
  assert.equal(seen.draw, 1);
  assert.ok(U.sessions !== hub && hub.map((s) => s.status).join() === "confirm,work,work,read" && Object.keys(hub[0]).join() === "kind,machine,session,project,status",
    "the hub's rows are never written");
  assert.deepEqual(U.sessions.map((s, i) => s === hub[i]), [true, false, true, false],
    "a changed row is a new object (9 work → done, x-2 read → work), the others stay (c-1 live as the hub's confirm, h-1 not live here)");
  noWalk(() => live());
  assert.equal(seen.draw, 1, "nothing changed: no walk, no repaint");

  // On project a's page, filtered to work with that chip focused: c-1 working joins the list, focus stays.
  ctx.view = "projects";
  U.at = "a"; U.sts.add("work"); U.fOpen = true;
  els.set("#proj-sbody", sbody);
  ctx.document.activeElement = { inBox: true, hasAttribute: (n) => n === "data-proj-st", getAttribute: () => "work" };
  pane.status = "working"; live();
  assert.equal(S("c-1").status, "work");
  assert.equal(seen.draw, 2);
  assert.deepEqual(paints, [["data-proj-st", "work"]], "the page's list repaints, the focused chip kept");
  assert.deepEqual(P.projScope().filter((s) => U.sts.has(s.status)).map((s) => s.session), ["c-1", "h-1"], "filtered by the live status");
  outside.live = false; live();
  assert.equal(S("x-2").status, "read", "an outside one not running now is read");
  assert.deepEqual([seen.draw, paints.length], [3, 1], "another project's row: the tree only");
  // A real project's home (no list): 07h repaints only a shown live part (overview follow-ups, activity).
  els.set("#proj-sbody", null); els.set(".pa-activity", null); els.set(".pa-follow", null);
  pane.status = "idle"; live();
  assert.equal(seen.pa, 0, "other pages don't repaint the activity");
  els.set(".pa-activity", makeEl());
  pane.status = "working"; live();
  assert.equal(seen.pa, 1, "the activity tab repaints instead");
  els.set(".pa-activity", null); els.set(".pa-follow", makeEl());
  pane.status = "blocked"; live();
  assert.equal(seen.pa, 2, "the overview's follow-ups repaint");
  outside.live = true; live();
  assert.deepEqual([seen.draw, seen.pa], [7, 2], "another project's row: the tree only");
  outside.live = false;

  // A GET older than the push keeps the live status; a row no longer live goes back to the hub's.
  ctx.view = "calico";
  pane.status = "working"; live();
  P.loadSessions(); sCalls.at(-1).resolve({ sessions: hubRows(), roots: [] }); await tick();
  assert.equal(S("c-1").status, "work", "older answer: live status kept");
  live([launched]);
  assert.equal(S("c-1").status, "confirm", "ended: the hub's status");
  // Opening the finished pane reads it (01 markPaneSeen flips done to idle, then the bare call).
  launched.status = "idle"; L.agents = [launched]; L.exts = [outside];
  ctx.projLive();
  assert.equal(S("9").status, "read");
  // Clocking out changes no status: the tree alone redraws, once, walking no project row; so does a countdown
  // starting or restarting.
  const d0 = seen.draw;
  noWalk(() => { launched.duty = "off"; ctx.projLive(); ctx.projLive(); });
  assert.equal(seen.draw, d0 + 1, "a duty change alone: one tree redraw");
  delete launched.duty;
  ctx.projLive();
  noWalk(() => { launched.clock = { since: "a", end: 1 }; ctx.projLive(); ctx.projLive(); launched.clock = { since: "b", end: 2 }; ctx.projLive(); });
  assert.equal(seen.draw, d0 + 4, "a countdown starting, then restarting: one tree redraw each");
  delete launched.clock;

  // Titles as the status sidebar has them: a launched row by its sid, a label over the topic, an outside one's own.
  pane.topic = "修登录"; launched.topic = "  自动 标题 "; outside.title = "外部会话";
  live([pane, launched]);
  assert.deepEqual(["c-1", "9", "x-2"].map((k) => S(k).title), ["修登录", "自动 标题", "外部会话"], "live titles reach the rows");
  const d1 = seen.draw, st1 = S("c-1").status;
  pane.topic = "修登录 2"; live([pane, launched]);
  assert.deepEqual([S("c-1").title, S("c-1").status, seen.draw], ["修登录 2", st1, d1 + 1], "a topic alone, status unchanged: the row and tree follow");
  launched.label = "我的命名"; live([pane, launched]);
  assert.deepEqual([S("9").title, seen.draw], ["我的命名", d1 + 2], "a label alone wins over the topic");
  noWalk(() => live([pane, launched]));
  assert.equal(seen.draw, d1 + 2, "the same titles: no walk, no repaint");
  P.loadSessions(); sCalls.at(-1).resolve({ sessions: hubRows(), roots: [] }); await tick();
  assert.deepEqual([S("c-1").title, S("9").title], ["修登录 2", "我的命名"], "a reload without them keeps the live titles");
  launched.label = launched.topic = ""; live([pane, launched]);
  assert.equal(S("9").title, "我的命名", "untitled now: no blank");
  live([]);
  assert.deepEqual([S("c-1").title, S("c-1").status], ["修登录 2", "confirm"], "gone: the last title stays, the hub's status returns");

  // By its conversation first: a pane yet to name its native session, one under an id merged into the row's (the row
  // names it) or one the page learned since; a linked hub's same sid never. 07f's split is keyed by each row's own key.
  P.loadSessions(); sCalls.at(-1).resolve({ sessions: [
    { kind: "claude", machine: "", session: "s-1", sid: "c1", project: "a", status: "read" },
    { kind: "claude", machine: "", session: "s-2", sid: "c2", sid_aliases: ["old-2"], project: "a", status: "read" },
    { kind: "claude", machine: "", session: "s-3", sid: "c3", project: "a", status: "read" },
    { kind: "claude", machine: "", session: "s-4", sid: "c4", project: "a", status: "read" },
  ], roots: [] }); await tick();
  aliases.set(sidKey("", "late-3"), sidKey("", "c3"));
  const by = (x) => ({ is_agent: true, kind: "claude", machine: "", pane_id: "p-" + x.sid, status: "working", ...x });
  live([by({ sid: "c1" }), by({ sid: "old-2" }), by({ sid: "late-3" }), by({ sid: "c4", hub: "peer" })]);
  assert.deepEqual(["s-1", "s-2", "s-3", "s-4"].map((k) => S(k).status), ["work", "work", "work", "read"], "by its conversation; never another hub's");
  for (const status of ["waiting", "retrying", "working"]) {
    const before = seen.draw;
    live([by({ sid: "c1", status }), by({ sid: "old-2" }), by({ sid: "late-3" })]);
    const s = S("s-1");
    assert.equal(s.status, "work", "phase does not change the work filter");
    assert.ok(ctx.projDotHTML(s.phase || s.status).includes('class="dot ' + status + '"'), "show the live " + status + " indicator");
    assert.equal(seen.draw, before + 1, "phase alone repaints the sidebar");
    ctx.projSessionChanged(s, "b", true);
    assert.equal(S("s-1").phase, s.phase, "manual move keeps the live phase");
    ctx.projSessionChanged(s, null);
    assert.equal(S("s-1").phase, s.phase, "restoring ownership keeps the live phase");
  }
  const D = P.duty();
  assert.ok(D.ready && ["s-1", "s-2", "s-3"].every((k) => D.on.get("claude\n\n" + k)?.pane_id) && !D.on.has("claude\n\ns-4"), "07f's split under each row's projSessKey");
})().catch((err) => { console.error(err); process.exit(1); });
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("project live status failed: %v\n%s", err, out)
	}
}
