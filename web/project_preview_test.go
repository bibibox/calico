package web

import (
	"strings"
	"testing"
)

// The project session preview block of 11a-ext-history.js, run in node against a stubbed page:
// opening is read-only (transcript GETs by kind + session + machine, never a cwd), a late transcript
// never lands on another session, an owner change posts once, tells the list, can be undone,
// and keeps the old value on failure or after sign-out, and the drawer and clicks follow the row as
// listed now (its log kept, read once more only when it first has its native ID).
func TestProjectPreviewBehavior(t *testing.T) {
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
	block := cut("// ── a log's read, shared", "\n  function taskMatchesStatus(")
	script := "(async () => {\n" + projPreviewStubs + re + "\n" + block + "\n" + projPreviewChecks +
		"\n})().then(() => process.stdout.write(\"ok\"), (e) => { process.stdout.write(\"FAIL \" + (e && e.stack || e)); process.exitCode = 1; });\n"
	out, err := runNodeScriptOutput(t, "", script)
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), "ok") {
		t.Fatalf("project preview checks failed: %v\n%s", err, out)
	}

	// 02's route hands the sidebar's drawer the hash it was asked for, before any rewrite (an @-link to the shown session).
	routing, err := rawFS.ReadFile("js/02-sidebar-routing.js")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(routing), "function route() {")
	body, _, closed := strings.Cut(rest, "\n  }\n")
	if !ok || !closed {
		t.Fatal("02-sidebar-routing.js: function route() or its end not found")
	}
	pre, rewrites := body, false
	for _, w := range []string{"sessionCiteRoute(h)", "replaceHash(h)"} {
		if b, _, ok := strings.Cut(pre, w); ok {
			pre, rewrites = b, true
		}
	}
	if !rewrites {
		t.Fatal("02-sidebar-routing.js: route() no longer rewrites the hash; update this check")
	}
	if !strings.Contains(pre, "projCloseSidePreview(location.hash)") {
		t.Fatal("02-sidebar-routing.js: route() no longer passes its entry hash to projCloseSidePreview before rewriting it")
	}

	html, err := rawFS.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<dialog class="proj-preview" id="proj-preview"`, `id="proj-owner-menu" popover="auto" data-i18n-aria="projects.ownerMenuAria"`, `id="proj-undo" popover="manual"`} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("index.html is missing %s", want)
		}
	}
}

// Stand-ins for the page and for the helpers 00/07d/07e provide in the shared scope.
const projPreviewStubs = `
const assert = (c, m) => { if (!c) throw new Error("FAIL: " + m); };
const esc = (v) => String(v ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const tx = (k, zh, vars) => String(zh).replace(/\{(\w+)\}/g, (m, n) => (vars && vars[n] != null ? String(vars[n]) : m));
const setTimeout = () => 1, clearTimeout = () => {};
const location = { hash: "#/projects/p1" }, window = { innerWidth: 1200, innerHeight: 800 }, document = { activeElement: null };
const tick = () => new Promise((r) => setImmediate(r));
const defer = () => { const d = {}; d.p = new Promise((a, b) => { d.res = a; d.rej = b; }); return d; };
function fakeEl() {
  const on = {};
  return { innerHTML: "", open: false, pop: false, style: {}, dataset: {},
    addEventListener(t, f) { on[t] = f; }, fire(t, ev) { if (on[t]) on[t](ev); },
    show() { this.open = true; }, close() { this.open = false; },
    matches(q) { return q === ":popover-open" && this.pop; },
    showPopover() { this.pop = true; }, hidePopover() { this.pop = false; this.fire("beforetoggle", { newState: "closed" }); },
    querySelector: () => null, querySelectorAll: () => [], contains: () => false };
}
const els = { "#proj-preview": fakeEl(), "#proj-owner-menu": fakeEl(), "#proj-undo": fakeEl() };
const $ = (sel) => els[sel] || null;
const projUI = { list: [{ id: "p1", name: "Alpha" }, { id: "p2", name: "<b>Beta</b>" }], sessions: null, archived: [], gen: 0 };
const projSessKey = (x) => [String(x?.kind || "").toLowerCase(), x?.machine || "", x?.session || (x?.sid ? "sid:" + x.sid : "")].join("\n");
// 07e's projRowOf: the listed row as it is now, by its conversation first, else its native session.
const projRowOf = (x) => (projUI.sessions || []).find((y) => (x?.sid && y.sid === x.sid) || (x?.session && projSessKey(y) === projSessKey(x))) || null;
const projMachines = () => [{ id: "", name: "", online: true }];
const projMachineOf = (ms, id) => ms.find((x) => x.id === id) || { id, name: id, online: false };
const projWhere = (x) => (!x.id ? "local" : x.online ? "online" : "offline");
const projBranch = (w) => (w?.branch && w.branch !== "HEAD" ? w.branch : "detached");
const PROJ_BRANCH_SVG = "<svg></svg>";
const projStatusLabel = (st) => "st:" + st;
const engineDisplayName = (k) => String(k || "");
const projTitle = (x) => x?.title || "新会话";
const ago = () => "now";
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
const routeReq = (path) => ({ url: path, hub: null }), loginSeq = 0; // 00's, this Hub's
function projSessionChanged(x, project, manual) {
  changed.push([x.session, project, manual]);
  const y = (projUI.sessions || []).find((z) => projSessKey(z) === projSessKey(x));
  if (y) { y.project = project; y.manual = manual; }
}
// 07e's sidebar hook: notes the session the drawer shows at each call (null once closed).
const sideSync = [];
function projSideSync() { sideSync.push(projPv.s ? projPv.s.session : null); }
// 11a's #/s/ resolver (outside the block): where the reference is now.
const cites = [];
function sessionCiteRoute(h) { cites.push(h); return "#/p/7"; }
// 11a's sidRoute (outside the block): where a conversation shows now, by its sid alone.
const sidPages = { n1: "#/p/w%201", n2: "#/p/w2" };
function sidRoute(o) { return sidPages[o?.sid] || ""; }
`

const projPreviewChecks = `
const dlg = els["#proj-preview"], menu = els["#proj-owner-menu"], undoBar = els["#proj-undo"];

// Read-only preview.
const s1 = { kind: "codex", machine: "", session: "a1", title: "<img src=x onerror=alert(1)>", cwd: "~/x", status: "work", project: "p1", automatic: "p1" };
const s2 = { kind: "claude", machine: "m1", session: "b2", title: "Two", cwd: "~/y" };
const d1 = defer(), d2 = defer();
reply = (path) => (path.includes("session=a1") ? d1.p : d2.p);
projOpenSession(s1, [s1, s2]);
assert(dlg.open && dlg.innerHTML.includes("&lt;img src=x") && !dlg.innerHTML.includes("<img src=x"), "drawer opens with the title escaped");
assert(dlg.innerHTML.includes("st:work") && dlg.innerHTML.includes("Alpha"), "status and project shown");
assert(dlg.innerHTML.includes('href="#/s/codex/a1"'), "links to the original session");
assert(sideSync.join("|") === "a1", "previewing the first session tells the sidebar");
projOpenSession(s2, [s1, s2]);
assert(sideSync.join("|") === "a1|b2", "switching to another session tells the sidebar");
assert(dlg.innerHTML.includes('<button disabled type="button" class="icon-btn" data-pv="next"'), "no next past the last row");
assert(calls.length === 2 && calls.every((c) => c.path.startsWith("/api/transcript?") && !c.path.includes("cwd") && c.body === undefined && c.local), "only transcript GETs on this Hub, never a cwd");
assert(calls[1].path.includes("machine=m1"), "the session's computer is asked");
d2.res({ messages: [{ kind: "user", text: "hi <script>" }, { kind: "tool", text: "ls" }, { kind: "assistant", text: "S2 reply" }] });
await tick();
assert(calls[0].signal.aborted && !calls[1].signal.aborted, "the session stepped away from lets its read go");
d1.res({ messages: [{ kind: "assistant", text: "S1 late" }] });
await tick();
assert(projPv.log.k === projSessKey(s2) && projPv.log.html.includes("S2 reply") && !projPv.log.html.includes("S1 late"), "a late answer for the previous session is dropped");
assert(projPv.log.html.includes("hi &lt;script&gt;") && !projPv.log.html.includes("<p>ls</p>"), "messages escaped, tool lines left out");
reply = () => Promise.reject(new Error("boom <x>"));
projOpenSession(s1, [s1, s2]);
await tick();
assert(projPv.log.html.includes("boom &lt;x&gt;") && projPv.log.html.includes('data-pv="retry"'), "a failed load says so and offers retry");
projCloseSession();
assert(!dlg.open && projPv.s === null && dlg.innerHTML === "", "close clears the drawer");
assert(sideSync.join("|") === "a1|b2|a1|", "closing tells the sidebar once, with no session");
reply = () => new Promise(() => {});
projOpenSession(s2, [s1, s2]);
projCloseSession();
await tick();
assert(calls.at(-1).signal.aborted && projPv.log === null, "closing lets a read on its way go");
reply = () => Promise.reject(Object.assign(new Error("这台电脑上找不到这个会话的记录了"), { status: 404 }));
const s4 = { kind: "claude", machine: "", session: "d4", pane_id: "w1-2" };
projOpenSession(s4, [s4]);
await tick();
assert(projPv.log.html.includes("这个会话还没有可显示的消息") && !projPv.log.html.includes("is-err") && projPv.log.html.includes('data-pv="retry"'), "a live project pane with no transcript yet reads as empty and keeps retry");
projOpenSession(s1, [s1, s2]);
await tick();
assert(projPv.log.html.includes("找不到这个会话的记录了") && projPv.log.html.includes("is-err") && projPv.log.html.includes('data-pv="retry"'), "a 404 for any other session still says so");
projCloseSession();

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
reply = () => Promise.resolve({ messages: [] });
projOpenSession(s3, [s3]);
assert(dlg.innerHTML.includes("Alpha") && dlg.innerHTML.includes("手动调整"), "a manual owner says where automatic would land");
dlg.fire("click", { target: { closest: () => ({ dataset: { pv: "close" } }) } });
assert(!dlg.open && undoBar.pop && projPv.undo, "the drawer's own close keeps the undo");
await tick();
calls.length = 0;
d = defer();
reply = () => d.p;
const u = projUndo();
d.res({ ok: true });
await u;
assert(calls.length === 1 && JSON.stringify(calls[0].body).endsWith('"project":null}'), "undo restores automatic (project null)");
assert(changed.at(-1).join() === "c3,p1,false" && !s3.manual && !projPv.undo, "undo lands once");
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
projCloseSession();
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

// A row's own session (the drawer's link, and a row's click): where its conversation (sid) shows until it has its native
// ID, never by the pane it started in, else its exact #/s/ reference; a click resolves that first and opens it in place,
// never the drawer.
assert(projSessHref({ kind: "claude", sid: "n1", pane_id: "w9" }) === "#/p/w%201" && projSessHref({ kind: "Codex", machine: "m1", sid: "a", session: "a1", pane_id: "w1" }) === "#/s/codex/a1@m1", "its conversation until the ID, then the reference");
assert(projSessHref({ kind: "claude", sid: "gone", pane_id: "w1" }) === "" && projSessHref({ kind: "codex", session: "bad id" }) === "" && projSessHref({}) === "", "nothing without a valid way there, its old pane neither");
projOpenSession({ kind: "claude", sid: "n1" }, []);
assert(dlg.innerHTML.includes('href="#/p/w%201">打开会话</a>'), "a new session's drawer opens it where its conversation shows");
projCloseSession();
projEnterSession({ kind: "Claude", machine: "", session: "c9" });
assert(cites.join() === "#/s/claude/c9" && location.hash === "#/p/7" && !dlg.open && projPv.s === null, "a click opens where the reference resolves, in place");
projEnterSession({ kind: "claude", sid: "n2" });
assert(location.hash === "#/p/w2" && cites.length === 1, "a new session where its conversation shows");
location.hash = "#/projects/p1";

// From the sidebar (07f), over any page: still read-only, its steps stay the sidebar's; it stays over the route it
// opened on and closes on any other (02) or on 07f's call, keeping an undo offered there, which works off the
// projects page. The projects page's own drawer is left to that page, and its changes still offer no undo elsewhere.
const s5 = { kind: "codex", machine: "", session: "e5", project: "p1", automatic: "p1", manual: false };
const s6 = { kind: "codex", machine: "", session: "f6", project: "p1", automatic: "p1", manual: false };
projUI.sessions = [s5, s6];
reply = () => Promise.resolve({ messages: [] });
calls.length = 0;
location.hash = "#/calico";
projOpenSession(s5, [s5, s6], true);
assert(dlg.open && projPv.side && projPv.hash === "#/calico", "opens over another page");
dlg.fire("click", { target: { closest: () => ({ dataset: { pv: "next" } }) } });
assert(projPv.s.session === "f6" && projPv.side && calls.every((c) => c.path.startsWith("/api/transcript?") && c.body === undefined), "a step stays the sidebar's, only transcript GETs");
projCloseSidePreview("#/calico");
assert(dlg.open && projPv.s.session === "f6", "the route it opened over keeps it");
let dd = defer();
reply = () => dd.p;
projChooseOwner(projPv.s, { ...btn });
menu.fire("click", { target: { closest: () => ({ dataset: { own: "p2" } }) } });
dd.res({ ok: true });
await tick();
assert(s6.project === "p2" && s6.manual && undoBar.pop && undoBar.innerHTML.includes("data-undo") && projPv.undo?.side, "an undo offered off the projects page");
projCloseSidePreview("#/p/9");
assert(!dlg.open && projPv.s === null && !projPv.side && undoBar.pop && projPv.undo, "another route closes it, the undo stays");
dd = defer();
reply = () => dd.p;
const u2 = projUndo();
dd.res({ ok: true });
await u2;
assert(s6.project === "p1" && !s6.manual && undoBar.innerHTML.includes("已撤销") && !projPv.undo, "undone off the projects page");
projUndoHide();
reply = () => Promise.resolve({ messages: [] });
projOpenSession(s5, [s5], true);
projCloseSidePreview();
assert(!dlg.open && projPv.s === null, "07f's call closes the sidebar's");
location.hash = "#/projects/p1";
projOpenSession(s5, [s5, s6]);
projCloseSidePreview();
projCloseSidePreview("#/calico");
assert(dlg.open && !projPv.side, "the projects page's own drawer is not the sidebar's to close");
dd = defer();
reply = () => dd.p;
const w2 = projSetOwner(s5, "p2");
location.hash = "#/calico";
dd.res({ ok: true });
assert(await w2 === true && s5.project === "p2" && !undoBar.pop, "a change from the projects page left meanwhile offers no undo elsewhere");
projCloseSession();
// Opening the session already shown changes no route: the sidebar's drawer closes itself; a link elsewhere is left
// to the route, a new-tab click keeps it.
location.hash = "#/p/7";
reply = () => Promise.resolve({ messages: [] });
projOpenSession(s5, [s5], true);
const link = (href, extra) => ({ ...extra, target: { closest: (q) => (q === "a[href]" ? { getAttribute: () => href } : null) } });
dlg.fire("click", link("#/p/8"));
dlg.fire("click", link("#/p/7", { metaKey: true }));
assert(dlg.open, "kept for the route or a new tab");
dlg.fire("click", link("#/p/7"));
assert(!dlg.open && projPv.s === null, "the session shown here: closed");
location.hash = "#/projects/p1";

// The drawer follows its row as the list has it now (07e: a load, a live status or title): only a change it shows
// repaints, its log kept, nothing asked again; a row only now with its native ID reads its log once. Opening, a step
// and a click take the row as listed now too.
const g7 = { kind: "codex", machine: "", sid: "g", session: "g7", title: "Old title", status: "work", project: "p1" };
projUI.sessions = [g7];
reply = () => Promise.resolve({ messages: [{ kind: "assistant", text: "kept log" }] });
calls.length = 0;
projOpenSession({ ...g7 }, [{ ...g7 }]);
await tick();
assert(projPv.s === g7 && projPv.rows[0] === g7 && calls.length === 1, "opens the row as listed now");
const paints0 = sideSync.length;
projUI.sessions = [{ ...g7 }];
projPvFollow();
assert(sideSync.length === paints0 && projPv.s === projUI.sessions[0] && calls.length === 1, "the same facts on a new row: nothing repaints, nothing asked");
projUI.sessions = [{ ...g7, title: "New title", status: "done" }];
projPvFollow();
assert(sideSync.length === paints0 + 1 && dlg.innerHTML.includes("New title") && dlg.innerHTML.includes("st:done") && dlg.innerHTML.includes("kept log") && calls.length === 1,
  "its row's new title and status: repainted, its log kept, nothing asked");
const n7 = { kind: "codex", machine: "", sid: "n7", title: "Brand new", project: "p1" };
projUI.sessions = [n7];
projOpenSession(n7, [n7]);
assert(calls.length === 1 && dlg.innerHTML.includes("刚刚创建，还没有消息"), "no native ID yet: no transcript");
projUI.sessions = [{ ...n7, session: "h7" }];
projPvFollow();
await tick();
assert(projPv.s.session === "h7" && calls.length === 2 && calls[1].path.includes("session=h7") && projPv.log.html.includes("kept log"), "its native ID now: its log read once");
projEnterSession(n7);
assert(location.hash === "#/p/7" && cites.at(-1) === "#/s/codex/h7", "a click on the row as it was opens the session it is now");
projCloseSession();
location.hash = "#/projects/p1";
`
