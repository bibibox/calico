package web

import "testing"

// 07e's projAsk with the real 07d / 07e and 11a's preview: a row its launch filed by sid whose pane only now names its
// native session asks the hub once, and the open preview then reads that session's log once; an ask still pending
// when a load began covers a change seen after it; the page's entry shares a GET in flight unless a change came since.
func TestProjectAskLaunchBinding(t *testing.T) {
	t.Parallel()
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const src = fs.readFileSync("js/07d-projects.js", "utf8") + fs.readFileSync("js/07e-project-sessions.js", "utf8");
const h11 = fs.readFileSync("js/11a-ext-history.js", "utf8");
const cut = (from, to) => { const i = h11.indexOf(from), j = h11.indexOf(to, i); assert.ok(i >= 0 && j > i, from); return h11.slice(i, j); };
const pv = cut("  const SESSION_REF_TARGET_RE", "\n") + "\n" + cut("  // ── a log's read, shared", "\n  function taskMatchesStatus(");

const el = () => ({ hidden: true, value: "", innerHTML: "", textContent: "", dataset: {}, addEventListener() {}, setAttribute() {}, removeAttribute() {},
  getAttribute: () => null, contains: () => false, querySelector: () => null, querySelectorAll: () => [] });
const els = new Map([["#proj-preview", { ...el(), open: false, show() { this.open = true; }, close() { this.open = false; } }]]);
const $ = (sel) => { if (!els.has(sel)) els.set(sel, el()); return els.get(sel); };
const sCalls = [], tCalls = [], timers = [];
const api = (path) => {
  if (path === "/api/super/project-sessions") return new Promise((resolve) => sCalls.push(resolve));
  if (path.startsWith("/api/transcript?")) { tCalls.push(path); return Promise.resolve({ messages: [{ kind: "assistant", text: "hello" }] }); }
  return new Promise(() => {});
};
const sidKey = (hub, sid) => (sid ? JSON.stringify([hub || "", sid]) : "");
const ctx = vm.createContext({
  $, api, URLSearchParams, AbortController, performance, routeReq: (path) => ({ url: path, hub: null }), loginSeq: 0, view: "calico", state: { ok: true, machines: [] }, location: { hash: "#/calico" }, window: {},
  setTimeout: (f) => timers.push(f), clearTimeout() {}, enhanceDirInput() {}, toast() {}, patchKeyedList() {},
  esc: (s) => String(s ?? "").replace(/[&<>"']/g, (ch) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[ch]),
  tx: (k, fb, vars) => String(fb).replace(/\{(\w+)\}/g, (_, n) => (vars && n in vars ? String(vars[n]) : "")),
  document: { activeElement: null, body: {} },
  engineDisplayName: (k) => k, engineGlyph: () => "", ago: () => "now",
  sidKey, sidOf: (o) => sidKey(o?.hub, o?.sid),
  sidRoute: (o) => (o?.pane_id ? "#/p/" + o.pane_id : ""), sessionCiteRoute: (h) => h,
  projSidePaint() {}, projSideReset() {}, projSideTags() {},
});
vm.runInContext(src + "\n" + pv + "\n;globalThis.__p = { loadSessions, openProjects, projLiveSet, projOpenSession, projPv, projUI };", ctx);
const P = ctx.__p, U = P.projUI, tick = () => new Promise((r) => setImmediate(r));
const live = (...os) => P.projLiveSet(os.map((o) => ({ o, st: "work", name: "", duty: true, t: 0, sig: "" })), true);

(async () => {
  // Started from a project: its row and its pane know only the conversation (sid) its launch named; previewed, no log.
  P.loadSessions(); sCalls.shift()({ sessions: [{ kind: "codex", machine: "", sid: "n1", pane_id: "w1", project: "a" }], roots: [] }); await tick();
  const pane = { is_agent: true, kind: "codex", machine: "", sid: "n1", pane_id: "w1", status: "working" };
  live(pane);
  P.projOpenSession(U.sessions[0], U.sessions);
  assert.equal(tCalls.length, 0, "no native ID yet: no transcript");
  // Its pane names its native session (no outside row first): the hub is asked once, the preview reads its log once.
  pane.session = "x1";
  live(pane); live(pane);
  assert.equal(timers.length, 1, "a launched row's first native ID asks the hub");
  timers.shift()();
  assert.equal(sCalls.length, 1);
  sCalls.shift()({ sessions: [{ kind: "codex", machine: "", sid: "n1", session: "x1", pane_id: "w1", project: "a" }], roots: [] }); await tick();
  live(pane); live(pane);
  assert.equal(P.projPv.s.session, "x1", "the preview follows its row to the native session");
  assert.deepEqual(tCalls, ["/api/transcript?kind=codex&session=x1"], "its log read once");
  assert.match(P.projPv.log.html, /hello/);

  // An ask still pending when a load began: a change seen after that still loads once more.
  const y1 = { is_agent: true, kind: "claude", machine: "", session: "y1", pane_id: "w2", status: "working" }, y2 = { ...y1, session: "y2", pane_id: "w3" };
  live(pane, y1);
  assert.equal(timers.length, 1);
  P.loadSessions();
  live(pane, y1, y2);
  assert.equal(timers.length, 1, "asks merge into the pending one");
  const n = sCalls.length;
  timers.shift()();
  assert.equal(sCalls.length, n + 1, "a change seen after the load began is asked again");

  // The page's entry shares the GET in flight; a change since it began asks anew, once.
  P.openProjects();
  assert.equal(sCalls.length, n + 1, "route entry shares the GET in flight");
  pane.status = "done"; live(pane, y1, y2);
  assert.equal(U.sDirty, true);
  P.openProjects(); P.openProjects();
  assert.equal(sCalls.length, n + 2, "a change since it began: one GET");
})().catch((err) => { console.error(err); process.exit(1); });
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("project ask on a launch's binding failed: %v\n%s", err, out)
	}
}
