package web

import "testing"

// A launch filed by sid asks the hub once for its native ID. A click on the old row follows
// the current binding. An in-flight GET is shared unless another change arrives.
func TestProjectAskLaunchBinding(t *testing.T) {
	t.Parallel()
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const src = fs.readFileSync("js/07d-projects.js", "utf8") + fs.readFileSync("js/07e-project-sessions.js", "utf8");
const h11 = fs.readFileSync("js/11a-ext-history.js", "utf8");
const cut = (from, to) => { const i = h11.indexOf(from), j = h11.indexOf(to, i); assert.ok(i >= 0 && j > i, from); return h11.slice(i, j); };
const routes = cut("  const SESSION_REF_TARGET_RE", "\n") + "\n" + cut("  // ── project sessions", "\n  function taskMatchesStatus(");

const el = () => ({ hidden: true, value: "", innerHTML: "", textContent: "", dataset: {}, addEventListener() {}, setAttribute() {}, removeAttribute() {},
  getAttribute: () => null, contains: () => false, querySelector: () => null, querySelectorAll: () => [] });
const els = new Map();
const $ = (sel) => { if (!els.has(sel)) els.set(sel, el()); return els.get(sel); };
const sCalls = [], tCalls = [], timers = [];
const api = (path) => {
  if (path === "/api/super/project-sessions?sidebar=1") return new Promise((resolve) => sCalls.push(resolve));
  if (path.startsWith("/api/transcript?")) { tCalls.push(path); return Promise.resolve({ messages: [{ kind: "assistant", text: "hello" }] }); }
  return new Promise(() => {});
};
const sidKey = (hub, sid) => (sid ? JSON.stringify([hub || "", sid]) : "");
const ctx = vm.createContext({
  $, api, URLSearchParams, AbortController, performance, routeReq: (path) => ({ url: path, hub: null }), loginSeq: 0, view: "calico", state: { ok: true, machines: [] }, location: { hash: "#/calico" }, window: {},
  setTimeout: (f) => timers.push(f), clearTimeout() {}, enhanceDirInput() {}, inlineDirPick() {}, narrow: () => false, toast() {}, patchKeyedList() {},
  esc: (s) => String(s ?? "").replace(/[&<>"']/g, (ch) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[ch]),
  tx: (k, fb, vars) => String(fb).replace(/\{(\w+)\}/g, (_, n) => (vars && n in vars ? String(vars[n]) : "")),
  document: { activeElement: null, body: {} },
  engineDisplayName: (k) => k, engineGlyph: () => "", ago: () => "now",
  sidKey, sidOf: (o) => sidKey(o?.hub, o?.sid),
  sidRoute: (o) => (o?.pane_id ? "#/p/" + o.pane_id : ""), sessionCiteRoute: (h) => h,
  projSidePaint() {}, projSideReset() {}, projSideTags() {},
});
vm.runInContext(src + "\n" + routes + "\n;globalThis.__p = { loadSessions, openProjects, projLiveSet, projEnterSession, projUI };", ctx);
const P = ctx.__p, U = P.projUI, tick = () => new Promise((r) => setImmediate(r));
const live = (...os) => P.projLiveSet(os.map((o) => ({ o, st: "work", name: "", duty: true, t: 0, sig: "" })), true);

(async () => {
  // The conversation is known before its native session ID.
  P.loadSessions(); sCalls.shift()({ sessions: [{ kind: "codex", machine: "", sid: "n1", pane_id: "w1", project: "a" }], roots: [] }); await tick();
  const pane = { is_agent: true, kind: "codex", machine: "", sid: "n1", pane_id: "w1", status: "working" };
  live(pane);
  const unbound = U.sessions[0];
  P.projEnterSession(unbound);
  assert.equal(ctx.location.hash, "#/p/w1");
  assert.equal(tCalls.length, 0);
  pane.session = "x1";
  live(pane); live(pane);
  assert.equal(timers.length, 1, "a launched row's first native ID asks the hub");
  timers.shift()();
  assert.equal(sCalls.length, 1);
  sCalls.shift()({ sessions: [{ kind: "codex", machine: "", sid: "n1", session: "x1", pane_id: "w1", project: "a" }], roots: [] }); await tick();
  live(pane); live(pane);
  assert.equal(U.sessions[0].session, "x1");
  P.projEnterSession(unbound);
  assert.equal(ctx.location.hash, "#/s/codex/x1");
  assert.deepEqual(tCalls, [], "the list never fetches a preview");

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
