package web

import (
	"strings"
	"testing"
)

// Owner menu, undo, archiving and direct navigation use the latest project row.
func TestProjectSessionActions(t *testing.T) {
	t.Parallel()
	raw, err := rawFS.ReadFile("js/11a-ext-history.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	cut := func(from, to string) string {
		t.Helper()
		i := strings.Index(src, from)
		if i < 0 {
			t.Fatalf("11a-ext-history.js: %q not found", from)
		}
		j := strings.Index(src[i:], to)
		if j < 0 {
			t.Fatalf("11a-ext-history.js: %q not found after %q", to, from)
		}
		return src[i : i+j]
	}
	re := cut("const SESSION_REF_TARGET_RE", "\n")
	block := cut("// ── project sessions", "\n  function taskMatchesStatus(")
	script := "(async () => {\n" + projSessionStubs + re + "\n" + block + "\n" + projSessionChecks +
		"\n})().then(() => process.stdout.write(\"ok\"), (e) => { process.stdout.write(\"FAIL \" + (e && e.stack || e)); process.exitCode = 1; });\n"
	out, err := runNodeScriptOutput(t, "", script)
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), "ok") {
		t.Fatalf("project session actions failed: %v\n%s", err, out)
	}

	html, err := rawFS.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(html), `id="proj-preview"`) {
		t.Fatal("obsolete project session preview dialog")
	}
	for _, want := range []string{`id="proj-owner-menu" popover="auto" data-i18n-aria="projects.ownerMenuAria"`, `id="proj-undo" popover="manual"`} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("index.html is missing %s", want)
		}
	}
}

// Stand-ins for the page and for the helpers 00/07d/07e provide in the shared scope.
const projSessionStubs = `
const assert = (c, m) => { if (!c) throw new Error("FAIL: " + m); };
const esc = (v) => String(v ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const tx = (k, zh, vars) => String(zh).replace(/\{(\w+)\}/g, (m, n) => (vars && vars[n] != null ? String(vars[n]) : m));
const setTimeout = () => 1, clearTimeout = () => {};
const location = { hash: "#/projects/p1" }, window = { innerWidth: 1200, innerHeight: 800 }, document = { activeElement: null };
const tick = () => new Promise((r) => setImmediate(r));
const defer = () => { const d = {}; d.p = new Promise((a, b) => { d.res = a; d.rej = b; }); return d; };
function fakeEl() {
  const on = {};
  return { innerHTML: "", pop: false, style: {}, dataset: {},
    addEventListener(t, f) { on[t] = f; }, fire(t, ev) { if (on[t]) on[t](ev); },
    matches(q) { return q === ":popover-open" && this.pop; },
    showPopover() { this.pop = true; }, hidePopover() { this.pop = false; this.fire("beforetoggle", { newState: "closed" }); },
    querySelector: () => null, querySelectorAll: () => [], contains: () => false };
}
const els = { "#proj-owner-menu": fakeEl(), "#proj-undo": fakeEl() };
const $ = (sel) => els[sel] || null;
const projUI = { list: [{ id: "p1", name: "Alpha" }, { id: "p2", name: "<b>Beta</b>" }], sessions: null, archived: [], gen: 0 };
const projSessKey = (x) => [String(x?.kind || "").toLowerCase(), x?.machine || "", x?.session || (x?.sid ? "sid:" + x.sid : "")].join("\n");
// 07e's projRowOf: the listed row as it is now, by its conversation first, else its native session.
const projRowOf = (x) => (projUI.sessions || []).find((y) => (x?.sid && y.sid === x.sid) || (x?.session && projSessKey(y) === projSessKey(x))) || null;
const projTitle = (x) => x?.title || "新会话";
const toasts = [], calls = [], changed = [];
const toast = (msg, tone, opts) => toasts.push([msg, tone, opts]);
// What archiving asks of 01 / 20 / 07e and of 11a's list loads: the panes, their close, and each list read anew.
const state = { agents: [] }, closes = [], relists = [];
const normTranscriptKind = (k) => (k === "antigravity" ? "agy" : String(k || "").toLowerCase());
const closeLiveSession = (o) => { closes.push(o); return true; };
const refreshLocalList = (f) => relists.push(f);
const projSessionArchived = (x) => relists.push(x.session);
let reply = () => Promise.resolve({});
const api = (path, opts = {}) => { calls.push({ path, body: opts.body, local: opts.local, signal: opts.signal }); return reply(path, opts.body); };
const projApi = (path, body) => api(path, { body, local: true }); // 07d's
function projSessionChanged(x, project, manual) {
  changed.push([x.session, project, manual]);
  const y = (projUI.sessions || []).find((z) => projSessKey(z) === projSessKey(x));
  if (y) { y.project = project; y.manual = manual; }
}
// 11a's #/s/ resolver (outside the block): where the reference is now.
const cites = [];
function sessionCiteRoute(h) { cites.push(h); return "#/p/7"; }
// 11a's sidRoute (outside the block): where a conversation shows now, by its sid alone.
const sidPages = { n1: "#/p/w%201", n2: "#/p/w2" };
function sidRoute(o) { return sidPages[o?.sid] || ""; }
`

const projSessionChecks = `
const menu = els["#proj-owner-menu"], undoBar = els["#proj-undo"];
// Owner menu and writes.
const s3 = { kind: "codex", machine: "", session: "c3", project: "p1", automatic: "p1", manual: false };
projUI.sessions = [s3];
calls.length = 0;
const btn = { isConnected: true, setAttribute() {}, getBoundingClientRect: () => ({ top: 100, bottom: 120, right: 300 }) };
projChooseOwner(s3, btn);
assert(menu.pop && menu.innerHTML.includes("&lt;b&gt;Beta&lt;/b&gt;") && !menu.innerHTML.includes("<b>Beta"), "menu lists projects escaped");
assert(menu.innerHTML.includes('role="menu"') && menu.innerHTML.includes('role="menuitemradio"'), "menu content carries the menu and menuitemradio roles");
assert(menu.innerHTML.includes('aria-checked="true" data-own-auto><span>') && menu.innerHTML.includes("<small>Alpha</small>"), "automatic is current and names where it lands");
let d = defer();
reply = () => d.p;
menu.fire("click", { target: { closest: () => ({ dataset: { own: "p2" } }) } });
assert(!menu.pop, "choosing closes the menu");
assert(await projSetOwner(s3, "") === false && calls.length === 1, "one write per session at a time");
assert(calls[0].path === "/api/super/project-sessions" && JSON.stringify(calls[0].body) === '{"kind":"codex","machine":"","session":"c3","project":"p2"}', "POST names the session and project");
d.res({ ok: true });
await tick();
assert(changed.length === 1 && changed[0].join() === "c3,p2,true" && s3.project === "p2" && s3.manual, "success updates the list");
assert(undoBar.pop && undoBar.innerHTML.includes("data-undo") && undoBar.innerHTML.includes("&lt;b&gt;Beta"), "undo offered, name escaped");
calls.length = 0;
d = defer();
reply = () => d.p;
const u = projUndo();
d.res({ ok: true });
await u;
assert(calls.length === 1 && JSON.stringify(calls[0].body).endsWith('"project":null}'), "undo restores automatic (project null)");
assert(changed.at(-1).join() === "c3,p1,false" && !s3.manual && !projOwner.undo, "undo lands once");
const n = changed.length;
toasts.length = 0;
reply = () => Promise.reject(new Error("nope"));
assert(await projSetOwner(s3, "") === false && changed.length === n && s3.project === "p1" && !s3.manual, "a failed write keeps the old value");
assert(toasts.length === 1 && toasts[0][1] === "attn", "a failed write is said");
d = defer();
reply = () => d.p;
const w = projSetOwner(s3, "p2");
projUI.gen++;
d.res({ ok: true });
assert(await w === false && changed.length === n, "an answer after sign-out is dropped");
projCloseSessionMenus();
assert(!menu.pop && !undoBar.pop, "close clears menu and undo");

// Archive, first in the menu: one POST, the lists read anew and an undo that restores it; an archived one only comes
// back; one in a pane is closed too, one at work anywhere else is not archived.
const s7 = { kind: "agy", machine: "", session: "g7", title: "Seven", project: "p1", automatic: "p1", status: "read" };
const archivePick = async (x) => { projChooseOwner(x, { ...btn }); menu.fire("click", { target: { closest: () => ({ dataset: { archive: "" } }) } }); await tick(); };
projUI.sessions = [s7];
calls.length = toasts.length = 0;
reply = () => Promise.resolve({ ok: true });
await archivePick(s7);
assert(menu.innerHTML.startsWith('<div role="menu"><button type="button" role="menuitem" data-archive><span>归档会话</span></button><hr') && !menu.pop, "archive leads the menu");
assert(calls.length === 1 && calls[0].path === "/api/super/session-archive" && calls[0].local && JSON.stringify(calls[0].body) === '{"kind":"agy","machine":"","session":"g7","archived":true}', "one POST on this Hub");
assert(relists.splice(0).join() === "g7,ext,hist" && toasts[0][0] === "已归档「Seven」" && toasts[0][2].action.label === "撤销", "lists read anew, an undo offered");
await toasts[0][2].action.run();
assert(calls.length === 2 && calls[1].body.archived === false && toasts[1][0] === "已取消归档「Seven」" && !toasts[1][2], "the undo restores it");
projUI.sessions = [];
await archivePick({ ...s7, archived: true });
assert(calls.length === 3 && calls[2].body.archived === false && menu.innerHTML.includes("取消归档") && !menu.innerHTML.includes("data-own"), "an archived one only comes back");
relists.length = toasts.length = 0;
reply = () => Promise.reject(new Error("nope"));
await archivePick(s7);
assert(!relists.length && toasts.length === 1 && toasts[0][1] === "attn", "a failed one changes nothing and is said");
projChooseOwner({ ...s7, status: "work" }, { ...btn });
assert(menu.innerHTML.includes("data-archive disabled") && menu.innerHTML.includes("正在别处运行"), "one at work elsewhere waits");
state.agents = [{ pane_id: "w1:p1", kind: "antigravity", session: "g7" }];
calls.length = 0;
await archivePick({ ...s7, status: "work" });
assert(!calls.length && closes.length === 1 && closes[0].pane === state.agents[0] && closes[0].archive === true, "one in a pane is closed too");
state.agents = [];
location.hash = "#/projects/p1";


// Resolve a conversation by sid until its native session is known.
assert(projSessHref({ kind: "claude", sid: "n1", pane_id: "w9" }) === "#/p/w%201" && projSessHref({ kind: "Codex", machine: "m1", sid: "a", session: "a1", pane_id: "w1" }) === "#/s/codex/a1@m1", "its conversation until the ID, then the reference");
assert(projSessHref({ kind: "claude", sid: "gone", pane_id: "w1" }) === "" && projSessHref({ kind: "codex", session: "bad id" }) === "" && projSessHref({}) === "", "nothing without a valid way there, its old pane neither");
projEnterSession({ kind: "Claude", machine: "", session: "c9" });
assert(cites.join() === "#/s/claude/c9" && location.hash === "#/p/7", "a click opens where the reference resolves, in place");
projEnterSession({ kind: "claude", sid: "n2" });
assert(location.hash === "#/p/w2" && cites.length === 1, "a new session where its conversation shows");
location.hash = "#/projects/p1";


// Sidebar actions can be undone even when the projects page isn't open.
const s5 = { kind: "codex", machine: "", session: "e5", project: "p1", automatic: "p1", manual: false };
const s6 = { kind: "codex", machine: "", session: "f6", project: "p1", automatic: "p1", manual: false };
projUI.sessions = [s5, s6];
calls.length = 0;
location.hash = "#/calico";
let dd = defer();
reply = () => dd.p;
const opener = { ...btn, dataset: { psA: "c" }, closest: (sel) => opener.isConnected && sel.includes("#proj-side-tree") ? {} : null };
projChooseOwner(s6, opener);
opener.isConnected = false; // A live update replaced the row under the open menu.
menu.fire("click", { target: { closest: () => ({ dataset: { own: "p2" } }) } });
dd.res({ ok: true });
await tick();
assert(s6.project === "p2" && s6.manual && undoBar.pop && undoBar.innerHTML.includes("data-undo") && projOwner.undo?.side, "an undo offered off the projects page");
dd = defer();
reply = () => dd.p;
const u2 = projUndo();
dd.res({ ok: true });
await u2;
assert(s6.project === "p1" && !s6.manual && undoBar.innerHTML.includes("已撤销") && !projOwner.undo, "undone off the projects page");
projUndoHide();
location.hash = "#/projects/p1";
dd = defer();
reply = () => dd.p;
const w2 = projSetOwner(s5, "p2");
location.hash = "#/calico";
dd.res({ ok: true });
assert(await w2 === true && s5.project === "p2" && !undoBar.pop, "a change from the projects page left meanwhile offers no undo elsewhere");
projCloseSessionMenus();

projUI.sessions = [{ ...s5, session: "bound", sid: "n1" }];
projEnterSession({ kind: "codex", sid: "n1" });
assert(cites.at(-1) === "#/s/codex/bound", "a stale row opens its latest binding");
`
