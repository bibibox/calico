package web

import (
	"strings"
	"testing"
)

// projJSCut reads js/<file> from one declaration up to the next one kept out ("" to its end).
func projJSCut(t *testing.T, file, from, until string) string {
	t.Helper()
	b, err := rawFS.ReadFile("js/" + file)
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, from)
	if i < 0 {
		t.Fatalf("%s: %q not found", file, from)
	}
	if until == "" {
		return src[i:]
	}
	j := strings.Index(src[i:], until)
	if j < 0 {
		t.Fatalf("%s: %q not found after %q", file, until, from)
	}
	return src[i : i+j]
}

// projKeyedJS: 01's patchKeyedList as the project lists run it (mode 0, no motion) with what it calls (the motion
// stop, the sidebar's in-place row patch it tries first) and 05b's template parsing.
func projKeyedJS(t *testing.T) string {
	return projJSCut(t, "01-auth-state-notify.js", "  function gmStop(", "  function gmFlip(") +
		projJSCut(t, "01-auth-state-notify.js", "  // Keyed in-place list patcher", "") +
		projJSCut(t, "05b-calico-chat-render.js", "  let _superPatchTpl = null;", "  const PIN_EYEBROW_FALLBACK_MS")
}

// projMiniDOM: a small DOM over the modules' own HTML, enough for patchKeyedList, focus and the lists' selectors.
// Elements are parsed from it and written back as they came (attribute order and quoting, void and self-closed tags);
// dom.muts counts writes; a removed node takes focus with it, as a browser's does; dom.root() makes a connected box.
const projMiniDOM = `
const dom = (() => {
  const D = { muts: 0, reads: 0, onfocus: null }, VOID = new Set(["input", "img", "br", "hr"]);
  const enc = (v) => String(v).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  const dec = (v) => v.replace(/&(amp|lt|gt|quot|#39);/g, (m, n) => ({ amp: "&", lt: "<", gt: ">", quot: '"', "#39": "'" }[n]));
  const data = (k) => "data-" + String(k).replace(/[A-Z]/g, (c) => "-" + c.toLowerCase());
  class Text {
    constructor(raw) { this.raw = raw; this.parentNode = null; }
    set nodeValue(v) { D.muts++; this.raw = enc(v); }
  }
  const ser = (n) => (n instanceof Text ? n.raw : "<" + n.tag + [...n.attrs].map(([k, v]) => " " + k + (v === null ? "" : '="' + v + '"')).join("")
    + (n.sc ? "/>" : ">" + (VOID.has(n.tag) ? "" : n.nodes.map(ser).join("") + "</" + n.tag + ">")));
  const PART = /([a-zA-Z][\w-]*)|#([\w-]+)|\.([\w-]+)|\[([\w-]+)(?:="([^"]*)")?\]/y;
  const compile = (sel) => sel.split(",").map((alt) => alt.trim().split(/\s+/).map((c) => {
    const p = { tag: "", id: "", cls: [], attrs: [] };
    for (let i = 0; i < c.length; i = PART.lastIndex) {
      PART.lastIndex = i;
      const m = PART.exec(c);
      if (!m) throw new Error("selector " + sel);
      if (m[1]) p.tag = m[1].toUpperCase(); else if (m[2]) p.id = m[2]; else if (m[3]) p.cls.push(m[3]); else p.attrs.push([m[4], m[5]]);
    }
    return p;
  }));
  const one = (n, p) => (!p.tag || n.tagName === p.tag) && (!p.id || n.id === p.id) && p.cls.every((c) => (" " + n.className + " ").includes(" " + c + " "))
    && p.attrs.every(([k, v]) => (v === undefined ? n.hasAttribute(k) : n.getAttribute(k) === v));
  const hit = (n, chain) => {
    if (!one(n, chain[chain.length - 1])) return false;
    let i = chain.length - 2;
    for (let p = n.parentNode; i >= 0 && p instanceof El; p = p.parentNode) if (one(p, chain[i])) i--;
    return i < 0;
  };
  class El {
    constructor(tag) { this.tag = tag; this.attrs = new Map(); this.nodes = []; this.parentNode = null; this.scrollTop = 0; this.style = {}; this.ls = {}; }
    get tagName() { return this.tag.toUpperCase(); }
    get children() { return this.nodes.filter((n) => n instanceof El); }
    get firstChild() { return this.nodes[0] || null; }
    get firstElementChild() { return this.children[0] || null; }
    remove() { this.parentNode?.removeChild(this); }
    get nextElementSibling() { const s = this.parentNode ? this.parentNode.children : []; return s[s.indexOf(this) + 1] || null; }
    get isConnected() { let n = this; while (n.parentNode) n = n.parentNode; return !!n.root; }
    get id() { return this.getAttribute("id") || ""; }
    get className() { return this.getAttribute("class") || ""; }
    set className(v) { this.setAttribute("class", v); }
    get dataset() { return new Proxy({}, { get: (_, k) => this.getAttribute(data(k)) ?? undefined, set: (_, k, v) => (this.setAttribute(data(k), v), true), has: (_, k) => this.hasAttribute(data(k)) }); }
    get classList() {
      const list = () => this.className.split(/\s+/).filter(Boolean), set = (l) => this.setAttribute("class", l.join(" "));
      return { contains: (c) => list().includes(c), add: (c) => list().includes(c) || set([...list(), c]), remove: (c) => list().includes(c) && set(list().filter((x) => x !== c)),
        toggle(c, f = !this.contains(c)) { if (f) this.add(c); else this.remove(c); return f; } };
    }
    getAttribute(k) { const v = this.attrs.get(k); return v === undefined ? null : v === null ? "" : dec(v); }
    hasAttribute(k) { return this.attrs.has(k); }
    setAttribute(k, v) { D.muts++; this.attrs.set(k, enc(v)); }
    removeAttribute(k) { if (this.attrs.delete(k)) D.muts++; }
    get value() { return this._v ?? this.getAttribute("value") ?? ""; }
    set value(v) { this._v = String(v); }
    setSelectionRange(a, b) { this.selectionStart = a; this.selectionEnd = b; }
    focus() { D.document.activeElement = this; D.onfocus?.(this); }
    getBoundingClientRect() { D.reads++; return { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0 }; }
    addEventListener(t, f) { (this.ls[t] ||= []).push(f); }
    fire(t, ev) { for (const f of this.ls[t] || []) f(ev); }
    contains(n) { for (; n; n = n.parentNode) if (n === this) return true; return false; }
    matches(sel) { return compile(sel).some((c) => hit(this, c)); }
    closest(sel) { const cs = compile(sel); for (let n = this; n instanceof El; n = n.parentNode) if (cs.some((c) => hit(n, c))) return n; return null; }
    querySelectorAll(sel) {
      const cs = compile(sel), out = [];
      const walk = (e) => { for (const n of e.nodes) if (n instanceof El) { if (cs.some((c) => hit(n, c))) out.push(n); walk(n); } };
      walk(this);
      return out;
    }
    querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
    get innerHTML() { return this.nodes.map(ser).join(""); }
    set innerHTML(h) { D.muts++; this.drop(); parse(String(h), this); }
    get textContent() { return this.nodes.map((n) => (n instanceof El ? n.textContent : dec(n.raw))).join(""); }
    set textContent(v) { D.muts++; this.drop(); if (String(v)) this.put(new Text(enc(v))); }
    drop() { const ns = this.nodes; this.nodes = []; ns.forEach((n) => this.lose(n)); }
    lose(n) { n.parentNode = null; if (n instanceof El && n.contains(D.document.activeElement)) D.document.activeElement = D.document.body; }
    put(n, ref = null) {
      if (n.parentNode) n.parentNode.removeChild(n);
      const i = ref ? this.nodes.indexOf(ref) : -1;
      this.nodes.splice(i < 0 ? this.nodes.length : i, 0, n);
      n.parentNode = this;
      return n;
    }
    appendChild(n) { D.muts++; return this.put(n); }
    insertBefore(n, ref) { D.muts++; return this.put(n, ref); }
    removeChild(n) { const i = this.nodes.indexOf(n); if (i >= 0) { this.nodes.splice(i, 1); D.muts++; } this.lose(n); return n; }
    replaceChild(n, old) {
      D.muts++;
      if (n.parentNode) n.parentNode.removeChild(n);
      this.nodes[this.nodes.indexOf(old)] = n;
      n.parentNode = this;
      this.lose(old);
      return old;
    }
    replaceWith(n) { this.parentNode.replaceChild(n, this); }
    cloneNode() { return D.el(ser(this)); }
  }
  const TAG = /<([a-zA-Z][\w-]*)/y, ATTR = /\s+([^\s=\/>]+)(?:="([^"]*)")?/y, END = /\s*(\/?)>/y;
  function parse(h, into) {
    const stack = [into];
    for (let i = 0; i < h.length;) {
      const lt = h.indexOf("<", i), top = stack[stack.length - 1];
      if (lt !== i) { top.put(new Text(h.slice(i, lt < 0 ? h.length : lt))); if (lt < 0) break; }
      if (h[lt + 1] === "/") {
        const gt = h.indexOf(">", lt), tag = h.slice(lt + 2, gt).trim(), at = stack.findLastIndex((n, k) => k && n.tag === tag);
        if (at < 1) throw new Error("stray </" + tag + "> in " + h);
        stack.length = at;
        i = gt + 1;
        continue;
      }
      TAG.lastIndex = lt;
      const m = TAG.exec(h);
      if (!m) throw new Error("bad tag at " + lt + " in " + h);
      const el = new El(m[1]);
      let j = TAG.lastIndex, a;
      while ((ATTR.lastIndex = j, a = ATTR.exec(h))) { el.attrs.set(a[1], a[2] ?? null); j = ATTR.lastIndex; }
      END.lastIndex = j;
      const e = END.exec(h);
      if (!e) throw new Error("bad tag end at " + j + " in " + h);
      el.sc = !!e[1];
      top.put(el);
      if (!el.sc && !VOID.has(el.tag)) stack.push(el);
      i = END.lastIndex;
    }
  }
  const frag = () => new El("#fragment");
  D.document = { activeElement: null, body: new El("body"), hidden: false,
    createElement: (t) => (t === "template" ? { content: frag(), set innerHTML(h) { this.content = frag(); parse(String(h), this.content); } } : new El(t)) };
  D.root = (tag = "div") => Object.assign(new El(tag), { root: true });
  D.el = (html) => { const f = frag(); parse(html, f); return f.firstElementChild; };
  return D;
})();
`

// Exercise the real keyed DOM, ordering and scope controls against a changing session store.
func TestProjectSidebarBehavior(t *testing.T) {
	t.Parallel()
	if !strings.Contains(strings.Join(AppJSFiles, ","), "js/07d-projects.js,js/07e-project-sessions.js,js/11-chat-feed.js,js/11a-ext-history.js,js/07h-project-shared.js,js/07f-project-sidebar.js,js/07g-project-launch.js") {
		t.Fatal("load order must be 07d,07e,11,11a,07h,07f,07g: 07h uses 07e's projKindName/projScope/projSessKey, and must run before 07f boots")
	}
	raw, err := rawFS.ReadFile("js/07f-project-sidebar.js")
	if err != nil {
		t.Fatal(err)
	}
	// 07d's projPatch; 11a's order of the duty split's native rows (compareLiveSession with its times) and, as they
	// are, what it asks of 04 (the worker a pane runs), 11a (transcriptKindOf) and 18 (normTranscriptKind).
	slices := projJSCut(t, "01-auth-state-notify.js", "  function gmIn(", "  function gmStop(") +
		projJSCut(t, "01-auth-state-notify.js", "  function gmFlip(", "  for (const root of [") +
		projJSCut(t, "07e-project-sessions.js", "  const PROJ_DOT =", "  const PROJ_BACK_SVG =") +
		projJSCut(t, "07d-projects.js", "  const projPatch = ", "\n") + "\n" +
		projJSCut(t, "11a-ext-history.js", "  const LIVE_KEY_COLLATOR", "  function renderExt(") +
		projJSCut(t, "04-calico-chat.js", "  var _allKnownWorkersCache = null;", "  const _goalTaskCache") +
		projJSCut(t, "18a-worker-drawer-stub.js", "  function normTranscriptKind(", "  // An outside session's listing") +
		projJSCut(t, "11a-ext-history.js", "  function transcriptKindOf(", "  const transcriptKey = ")
	script := "(async () => {\n" + projMiniDOM + projSideStubs + projKeyedJS(t) + slices + string(raw) + "\n" + projSideChecks +
		"\n})().then(() => process.stdout.write(\"ok\"), (e) => { process.stdout.write(\"FAIL \" + (e && e.stack || e)); process.exitCode = 1; });\n"
	out, err := runNodeScriptOutput(t, "", script)
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), "ok") {
		t.Fatalf("project sidebar checks failed: %v\n%s", err, out)
	}
}

// Stand-ins for the page and for the helpers 00/02/07a/07d/07e/07g/07h/11a provide in the shared scope.
const projSideStubs = `
const assert = (c, m) => { if (!c) throw new Error("FAIL: " + m); };
const esc = (v) => String(v ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const tx = (k, zh, vars) => String(zh).replace(/\{(\w+)\}/g, (m, n) => (vars && vars[n] != null ? String(vars[n]) : m));
const sleep = () => new Promise((r) => setTimeout(r, 5));
const mem = {};
let motion = false;
const gmLive = () => motion;
const store = { get: (k, d) => (k in mem ? JSON.parse(mem[k]) : d), set: (k, v) => { mem[k] = JSON.stringify(v); } };
let view = "calico", focused = null;
const location = { hash: "#/calico" }, document = dom.document, innerWidth = 1200, innerHeight = 800;
dom.onfocus = (el) => { focused = el.dataset; };
const PROJ_CHAT_SVG = "<svg>H</svg>", PROJ_FOLDER_SVG = "<svg>F</svg>", PROJ_INBOX_SVG = "<svg>I</svg>", PROJ_CHEV_SVG = "<svg>C</svg>", PROJ_BACK_SVG = "<svg>B</svg>", PROJ_SEARCH_SVG = "<svg>S</svg>";
const projIco = (p) => '<span class="proj-ico proj-c' + (p.n - 1) % 6 + '">' + PROJ_FOLDER_SVG + "</span>";
const isIMEComposing = (e) => !!e.isComposing;
const PROJ_FILTER_SVG = "<svg>Y</svg>", PROJ_MORE_SVG = "<svg>M</svg>", INT_ICONS = { plus: "<svg>P</svg>" };
const projUI = { list: null, err: "", sessions: null, archived: [], sErr: "", at: "", gen: 0 };
const projSessKey = (s) => [String(s?.kind || "").toLowerCase(), s?.machine || "", s?.session || (s?.sid ? "sid:" + s.sid : "")].join("\n");
// 01: a conversation by its Hub and sid.
const sidOf = (o) => (o?.sid ? JSON.stringify([o.hub || "", o.sid]) : "");
const projStatusLabel = (st) => "st:" + st;
const projTitle = (s) => s?.title || "新会话";
const engineGlyph = (k) => "<g>" + k + "</g>";
// 07e's search text (over 07d's computers).
const projMachines = () => [];
const projHay = (s) => [projTitle(s), s.kind, s.cwd, s.branch].join("\n").toLowerCase();
// Where this tab is (01/11a): the pane shown and its agent, or the outside / ended / #/s/ session shown.
let current = null, extCur = null, ext = [], hist = [];
const agents = {}, state = { ok: true };
// 11a's split of the status sidebar's lists, the tree's input (fed by the checks): on duty each session's native row,
// off duty when it last worked, ready once both lists landed. What its order asks besides: 04's workers (sup) and the
// router's name, the plugins (11a); the ended ones by conversation (11a); 00's times; and 11a's moon.
let projDuty = { on: new Map(), off: new Map(), ready: false };
const ROUTER = "calico", sup = { workers: [] }, pluginCatalogByMachine = new Map();
const getHistIndex = () => ({ bySid: new Map(hist.filter((h) => h.sid).map((h) => [sidOf(h), h])) });
const toValidTs = (t) => { if (t == null || t === "" || t === false) return 0; const ms = typeof t === "number" ? t : Date.parse(String(t)); return Number.isFinite(ms) && ms > 0 ? ms : 0; };
const fullTime = (t) => "F" + t;
const p2 = (n) => String(n).padStart(2, "0");
const formatHHMM24 = (t) => p2(new Date(t).getHours()) + ":" + p2(new Date(t).getMinutes());
const formatSubtleDayLabel = (t, o) => {
  const n = new Date(), d0 = new Date(n.getFullYear(), n.getMonth(), n.getDate()).getTime(), y0 = new Date(n.getFullYear(), n.getMonth(), n.getDate() - 1).getTime();
  return t >= d0 ? (o?.hideToday ? "" : "今天") : t >= y0 ? "昨天" : p2(new Date(t).getMonth() + 1) + "-" + p2(new Date(t).getDate());
};
const DUTY_MOON = "<svg>moon</svg>";
const find = (id) => agents[id];
const sessionRefOf = (id) => { const m = /^s:([^/]+)\/([^@]+)(?:@(.+))?$/.exec(id); return m && { kind: m[1], session: m[2], machine: m[3] || "" }; };
// From 11a, which loads before 07f: opening a session, and a native row's countdown to 下班喵 with its button.
const entered = [];
const projEnterSession = (s) => entered.push(s);
const dutyOf = (o) => o.clock || null;
const dutyButtonHTML = (d, name) => '<button class="duty" data-duty-pane="' + d.pane + '" aria-label="' + esc(name) + '"></button>';
// 02's nav highlight, as it lands on the 项目 entry (n: every draw ends here).
const nav = { on: null, n: 0 };
const syncNavAct = (el, on) => { if (el === nav) { nav.on = on; nav.n++; } };
// The V3 directory renderer shares the scope: 07f must not redeclare it.
function projSideHTML(p) { return p; }
// What the tree asks of 07d / 07e (lists), 07g (new session), 07h (tabs) and 11a (session actions).
const calls = { enter: 0, launch: [], tab: [], edit: [], del: [], owner: [] };
const projSideEnter = () => calls.enter++;
const projLaunchOpen = (from, at) => calls.launch.push([from, at]);
let homeReady = true, homeRequests = 0;
const loadProjectHome = () => { homeRequests++; };
const projectHomeReady = () => homeReady, canPrefetchScripts = () => false;
const paTab = (t) => calls.tab.push(t);
const openProjectModal = (id) => calls.edit.push(id);
const deleteProject = (id) => calls.del.push(id);
const projChooseOwner = (s, b) => calls.owner.push([s.session, b.dataset.ps]);
const tree = dom.root(), head = dom.root();
const ICON_TOPIC_PIN = "<svg>pin</svg>", effectiveAgentLastError = () => "";
const PROJ_LIVE_ST = {};
const projRowOf = (o) => projUI.sessions?.find(s => projSessKey(s) === projSessKey(o));
// A control by its action and target, a session's row in the tree; a box's children, and which of them are the nodes
// they were.
const btn = (psA, ps) => tree.querySelectorAll("[data-ps-a]").find((x) => x.dataset.psA === psA && x.dataset.ps === ps);
const kidNode = (s) => btn("k", projSessKey(s));
const rowNode = (id) => tree.querySelectorAll(".ps-main").find((a) => a.getAttribute("href") === "#/projects/" + id)?.parentNode;
const kids = (el) => (el ? el.children : []);
const kept = (before, after) => after.map((n) => before.includes(n));
// The … / filter popover: light dismiss and picks close it through beforetoggle, as the browser does.
const menu = { open: false, innerHTML: "", on: {}, style: {}, attrs: {}, offsetWidth: 200, offsetHeight: 150,
  addEventListener(t, f) { this.on[t] = f; }, setAttribute(k, v) { this.attrs[k] = v; }, removeAttribute(k) { delete this.attrs[k]; },
  set textContent(v) { this.innerHTML = v; }, matches: () => menu.open,
  showPopover() { menu.open = true; }, hidePopover() { menu.open = false; menu.on.beforetoggle({ newState: "closed" }); },
  contains: (a) => !!a?.inMenu, querySelector: () => ({ focus() { document.activeElement = { inMenu: true }; } }) };
const box = { scrollTop: 0, cls: new Set(), classList: { toggle: (c, f) => (f ? box.cls.add(c) : box.cls.delete(c)) } };
const body = { scrollTop: 0 };
const shellGroup = { hidden: false };
const els = { "#shell-group": shellGroup, "#proj-side-tree": tree, "#proj-side-head": head, ".side-scroll": box, "#projects-body": body, "#nav-projects": nav, "#proj-side-menu": menu };
const $ = (s) => els[s] || null;
const ev = (dataset) => ({ prevented: false, preventDefault() { this.prevented = true; }, target: { closest: () => ({ dataset }) } });
const clickTree = (psA, ps) => { const e = ev({ psA, ps }); tree.fire("click", e); return e; };
const search = (q) => { const el = head.querySelector("input"); el.value = q; head.fire("input", { target: el }); };
// A … or filter button opening the menu (the one shown, else one of a row not shown now), a pick in it, and its items
// ("*" checked).
const openMenu = (psA, ps) => {
  const b = btn(psA, ps) || dom.el('<button type="button" data-ps-a="' + psA + '" data-ps="' + esc(ps) + '"></button>');
  tree.fire("click", { target: b, preventDefault() {} });
  return b;
};
const pick = (psm) => menu.on.click({ target: { closest: () => ({ dataset: { psm } }) } });
const items = () => [...menu.innerHTML.matchAll(/(?:aria-checked="(\w+)" )?data-psm="(\w*)"><span>([^<]*)</g)].map((m) => (m[1] === "true" ? "*" : "") + m[2] + ":" + m[3]).join();
// A session row's opening tag, the ones highlighted, and a project row up to its name link's end.
const kidTag = (s) => tree.innerHTML.match(new RegExp('<button type="button" class="ps-kid[^"]*" data-ps-a="k" data-ps="' + esc(projSessKey(s)) + '"[^>]*>'))?.[0] || "";
const currents = () => tree.innerHTML.match(/class="ps-(?:row|kid)[^"]*is-current/g) || [];
const rowOf = (id) => tree.innerHTML.match(new RegExp('<div class="ps-row[^"]*"><a class="ps-main" href="#/projects/' + id + '"[\\s\\S]*?</a>'))?.[0] || "";
`

const projSideChecks = `
const sentinel = {};
assert(projSideHTML(sentinel) === sentinel, "07f must not redeclare projSideHTML");

projSidePaint();
assert(projSide.grouped && !calls.enter && tree.innerHTML.includes("ps-note") && head.innerHTML.includes("全部项目"),"starts grouped with a single project chooser");
const mk = (n, project, x) => ({ kind: "Codex", machine: "", sid: "sid-" + n, session: "s" + n, title: "T" + n, status: "work", project, ...x });
// Local routes keep their global pin until the index arrives. A linked Hub cannot claim it.
const local = { ...mk(9, "p1"), id: "h9" };
for (const phase of ["waiting", "retrying"]) {
  const html = projSideEntry({ ...local, phase }, false, null, true, false)[1];
  assert(html.includes('class="dot ' + phase + '"') && html.includes('title="st:' + phase + '"'), "pinned session keeps the live phase");
}
state.session_pins = [["codex", "", "s9"]];
const sources = (visibleHist) => projSideSyncSource({ visibleHist, visibleAgents: [], visibleExt: [] });
sources([local, { ...local, id: "other", hub: "peer" }]);
assert(head.innerHTML.includes("#/h/h9") && !head.innerHTML.includes("#/h/other") && projSide.counts.off === 1, "only the local route is pinned");
assert(projSideGroups({ q:"nothing", f:"work" }).pins[0].sideHref === "#/h/h9", "loading pins survive the query");
projUI.sessions = [local];
projSidePaint();
assert(head.innerHTML.includes("加班喵 <small>1</small>") && !head.innerHTML.includes("#/h/h9") && projSide.counts.off === 1, "index replaces the provisional pin");
state.session_pins = [];
sources([]);
projUI.list = [{ id: "p1", n: 1, name: "<b>Alpha</b>" }, { id: "p2", n: 2, name: "Beta" }];
projUI.sessions = [mk(1, "p1", { title: "<img src=x onerror=1>", status: "bogus" }), mk(2, "p1", { status: "done" }), mk(3, "p1", { title: "", status: "read" }), mk(4, "p1", { status: "error" }), mk(5, "p1"), mk(6, "p1"), mk(7, ""),
  mk(8, "", { kind: "claude", session: "", pane_id: "w10" })];
const S = projUI.sessions;
// The status sidebar's split (11a, projDuty): on duty this Hub's panes, shuffled (s4 started last but was sent to before
// s5 started; s3 counting down), the one just started by its conversation (sid), and outside ones (X); off duty when
// each last worked (O, by session key K). Times are today's. Each change reaches the tree as 11a's draw.
const mins = (m) => { const n = new Date(); return new Date(n.getFullYear(), n.getMonth(), n.getDate(), 0, m).toISOString(); };
const P = (n, x) => ({ is_agent: true, kind: "Codex", machine: "", session: "s" + n, pane_id: "w" + n, ...x });
const K = (n) => "codex\n\ns" + n;
let A = [P(3, { sent_at: mins(40), clock: { pane: "w3" } }), P(1, { sent_at: mins(60) }), P(5, { created_at: mins(20) }), P(4, { sent_at: mins(30), created_at: mins(70) }), P(2, { sent_at: mins(80) }),
  P(6, { created_at: mins(10) }), P(7, { created_at: mins(5) }), { is_agent: true, kind: "claude", machine: "", sid: "sid-8", pane_id: "w10", created_at: mins(1) }], X = [], O = [];
const lists = (ready = true) => { projDuty = { on: new Map([...A, ...X].map((o) => [projSessKey(o), o])), off: new Map(O), ready }; projSideDraw(); };
const order = () => [...tree.innerHTML.matchAll(/data-ps-a="k" data-ps="codex\n\n(s\d+)"/g)].map((m) => m[1]).join();
projSidePaint();
assert(order() === "s5,s6,s7" && tree.innerHTML.includes("下班喵 4"), "only active sessions before duty data lands");
lists(false);
assert(!tree.innerHTML.includes("ps-offt") && tree.innerHTML.includes('data-duty-pane="w3"'), "never guess off duty while waiting for external rows");
lists();
let h = tree.innerHTML;
assert(order() === "s2,s1,s3,s4,s5,s6,s7", "each project's live rows use last send then start");
assert(h.includes('&lt;b&gt;Alpha&lt;/b&gt;') && !h.includes("<img src=x") && h.includes("&lt;img src=x") && h.includes("新会话"), "titles escaped, untitled session fallback");
assert(h.includes('data-duty-pane="w3"') && h.includes("上次发送 · F" + Date.parse(mins(40))) && kidTag(S[1]).includes("is-unread"), "clock, send tip and unread");
assert(!btn("pin",projSessKey(S[7])) && !btn("c",projSessKey(S[7])), "unbound session has no native actions");
const n1 = kidNode(S[0]), n3 = kidNode(S[2]), r1 = rowNode("p1");
const before = dom.muts;
projSidePaint();
assert(before === dom.muts && n3 === kidNode(S[2]), "identical repaint writes nothing");
S[1].status = "work"; projSidePaint();
assert(kidNode(S[1]).innerHTML.includes("<calico-purr>") && !projDotHTML("work").includes("calico-purr"), "only the sidebar uses the waveform for a running project session");
assert(kidNode(S[0]) === n1 && rowNode("p1") === r1 && !kidTag(S[1]).includes("is-unread"), "status patches only its row");
const anchor = btn("c", K(1)), titleBefore = S[0].title;
anchor.focus();
anchor.setAttribute("aria-expanded", "true");
S[0].title = "<new> & " + "猫".repeat(80);
projSidePaint();
assert(kidNode(S[0]) === n1 && n1.querySelector(".ps-name").textContent === projSideCut(S[0].title), "renaming retains the row and clips only the text");
assert(document.activeElement === anchor && anchor.getAttribute("aria-expanded") === "true" &&
  [anchor, btn("pin", K(1))].every(b => b.getAttribute("aria-label") === b.getAttribute("title") + " · " + S[0].title), "menu anchor and both accessible names follow a rename");
anchor.setAttribute("aria-expanded", "false");
S[0].title = titleBefore; projSidePaint();
const statusBefore = S[0].status;
motion = true;
const reads = dom.reads;
kidNode(S[1]).querySelector("calico-purr").inViewport = true;
S[1].status = "done"; projSidePaint();
const finished = kidNode(S[1]), wave = finished.querySelector("calico-purr");
assert(wave?.getAttribute("aria-hidden") === "true" && finished.querySelector(".unread-done.ps-finished"), "only the old waveform folds into the new unread mark");
wave.onanimationend();
projSidePaint();
assert(kidNode(S[1]) === finished && !finished.querySelector("calico-purr"), "a second live frame does not restart the transition");
S[1].status = "read"; projSidePaint();
assert(kidNode(S[1]).closest(".ps-read") && kidNode(S[1]).querySelector(".read-done"), "reading an unread session relaxes its title and keeps the read ring");
S[1].status = "error"; projSidePaint();
assert(!kidNode(S[1]).closest(".ps-read") && !kidNode(S[1]).querySelector(".ps-finished"), "errors never get the completed treatment");
S[1].status = "work"; projSidePaint();
kidNode(S[1]).querySelector("calico-purr").inViewport = false;
S[1].status = "done"; projSidePaint();
assert(!kidNode(S[1]).querySelector("calico-purr") && !kidNode(S[1]).querySelector(".ps-finished"), "a hidden wave never restarts to signal completion");
assert(dom.reads === reads, "live status transitions perform no geometry reads");
motion = false;
A[0].sent_at = mins(99); lists();
assert(order().startsWith("s3,s2,s1") && kidNode(S[0]) === n1, "reorder keeps neighboring rows");
A[0].sent_at = mins(40); lists();
btn("t","p1").focus();
clickTree("t","p1");
assert(!kidNode(S[1]) && rowOf("p1").includes('class="dot error"') && document.activeElement === btn("t","p1"), "collapsed group signals worst hidden status and keeps focus");
assert(JSON.parse(mem.projSideOpen).join() === "inbox", "persist open groups");
clickTree("t","p1");
clickTree("t","p2");
assert(tree.innerHTML.includes("暂无会话"), "empty project can expand");
clickTree("t","p2");

S[6].project = "new-in-another-tab"; projSidePaint();
assert(kidNode(S[6]) && projSide.counts.on === 8, "a stale directory must not hide new sessions");
S[6].project = ""; projSidePaint();
const posts = [];
const projApi = async (url, body) => {
  posts.push([url, body]);
  return {session_pins:body.pinned ? [["codex","",body.session],...projSide.pins] : projSide.pins.filter(k=>k[2]!==body.session)};
};
await projSidePin(K(3),btn("pin",K(3)));
assert(posts[0][0] === "/api/super/session-pin" && posts[0][1].pinned && posts[0][1].session === "s3", "pin uses native identity");
const pinned = () => [...head.innerHTML.matchAll(/data-ps-a="k" data-ps="codex\n\n(s\d+)"/g)].map(m=>m[1]).join();
assert(pinned()==="s3" && !kidNode(S[2]) && head.innerHTML.includes("加班喵 <small>1</small>") && !head.innerHTML.includes("data-duty-pane") && head.innerHTML.includes("read-done"), "one pin, idle ring, no clock");
await projSidePin(K(7),btn("pin",K(7)));
assert(pinned()==="s7,s3" && !kidNode(S[6]), "latest pin first across projects");
assert(head.innerHTML.indexOf("ps-pins") < head.innerHTML.indexOf("local-top"), "pins above the project controls");
assert(projSide.counts.done === 1 && projSide.counts.on === 6 && projSide.counts[""] === 6, "counters exclude pins");
clickTree("s","done");
assert(order()==="s2" && pinned()==="s7,s3" && !rowOf("p2") && projSide.counts.on===6, "quick filter leaves totals intact");
clickTree("s","done");
assert(pinned()==="s7,s3", "same button clears filter");
const unpin = head.querySelectorAll('[data-ps-a="pin"]').find(b=>b.dataset.ps===K(3));
await projSidePin(K(3),unpin);
assert(pinned()==="s7" && tree.innerHTML.includes('data-duty-pane="w3"') && !posts.at(-1)[1].pinned, "unpin restores live countdown");

// A pin and its removal carry the row across: the real one waits unseen in its slot until the copy lands.
// Rows stack 33px apart in page order; a copy is caught at 500px.
const El = Object.getPrototypeOf(tree), still = El.getBoundingClientRect;
const at = (top, height = 33) => ({ top, bottom: top + height, height, left: 0, width: 200 });
El.getBoundingClientRect = function () {
  const y = [head, tree].flatMap((b) => b.querySelectorAll(".ps-ot, .entry, .local-top, .ps-quick, .ps-row")).filter((e) => !e.closest(".ps-flight")).indexOf(this);
  return this.closest(".ps-flight") ? at(500) : y < 0 ? at(0, 9999) : at(33 * y);
};
El.animate = function (frames) { const a = { el: this, frames, currentTime: 0, cancel() { a.off = true; } }; return a; };
const edge = { rect: box.getBoundingClientRect, clips: [] };
box.getBoundingClientRect = () => at(0, 9999);
box.animate = (frames) => { edge.clips.push(frames); return { cancel() {} }; };
box.closest = () => null;
globalThis.getComputedStyle = () => ({ paddingLeft: "8px", lineHeight: "18px" });
globalThis.resyncLocalState = () => {};
const copies = () => head.querySelectorAll(".ps-flight"), flight = () => projSide.flights.get(K(1));
const unpinBtn = (k = K(1)) => head.querySelectorAll('[data-ps-a="pin"]').find((b) => b.dataset.ps === k);
const topOf = (b) => b.closest(".entry").getBoundingClientRect().top, rise = (y) => "translate(0px, " + y + "px)";
motion = true;
const start = topOf(btn("pin", K(1)));
await projSidePin(K(1), btn("pin", K(1)));
const up = flight();
assert(copies().length === 1 && up.row === unpinBtn().closest(".entry") && up.hide.el === up.row, "the pinned row stays unseen under its copy");
assert(up.fly.frames[0].transform === rise(start - topOf(unpinBtn())) && start > topOf(unpinBtn()), "the copy leaves from the row's old place");
assert(!copies()[0].querySelector("[data-ps-a]") && !copies()[0].querySelector("[data-ps]"), "a copy never answers for its row");
assert(head.querySelector(".local-top").style.transition.includes("300ms") && edge.clips.at(-1)[0].marginTop === "-33px", "the rows below ease down with the list's top edge");
up.fly.currentTime = 120;
S[0].title += "!"; S[0].status = "error"; projSidePaint();
assert(flight() === up && up.row === unpinBtn().closest(".entry") && up.hide.el === up.row && up.hide.currentTime === 120, "a live frame keeps the replaced row unseen for the rest of the flight");
await projSidePin(K(1), unpinBtn());
assert(up.hide.off && copies().length === 1 && flight().row === kidNode(S[0]).closest(".entry"), "unpinning midway turns the one copy back to the list");
assert(flight().fly.frames[0].transform === rise(500 - topOf(btn("pin", K(1)))), "and from where the copy was");
flight().fly.onfinish();
assert(!copies().length && !projSide.flights.size, "landing leaves nothing behind");
const late = projSidePin(K(1), btn("pin", K(1)));
projSide.pins = [...projSide.pins];
await late;
assert(!flight() && projSide.pinGo.has(K(1)), "another list published meanwhile leaves the pin to a later frame");
projSide.pins = [["codex", "", "s1"], ...projSide.pins]; projSidePaint();
assert(flight().hide, "which still carries its row across");
flight().fly.onfinish();
clickTree("t", "p1");
await projSidePin(K(1), unpinBtn());
const fade = flight();
assert(!kidNode(S[0]) && !fade.hide && copies()[0].style.cssText.includes("opacity:0"), "a folded project takes the copy in without opening");
await projSidePin(K(7), unpinBtn(K(7)));
assert(flight() === fade, "a copy fading out isn't shown again by another pin");
await projSidePin(K(7), btn("pin", K(7)));
for (const f of [...projSide.flights.values()]) f.fly.onfinish();
motion = false;
clickTree("t", "p1");
S[0].title = titleBefore; S[0].status = statusBefore; lists();
assert(pinned() === "s7" && !projSide.pinGo.size && !copies().length, "the flights leave the pins as they were");
El.getBoundingClientRect = still;
if (edge.rect) box.getBoundingClientRect = edge.rect; else delete box.getBoundingClientRect;

openMenu("f","");
assert(menu.innerHTML.includes("按项目分组") && menu.innerHTML.includes("已归档") && items().includes("off:下班"), "one menu for all statuses and grouping");
pick("group");
assert(!tree.querySelector(".ps-main") && mem.projSideMode === '"status"' && pinned()==="s7", "flat list with same pins");
openMenu("projects","");pick("scope:p1");
assert(pinned()==="s7" && head.innerHTML.includes("Alpha") && !rowOf("p1"), "scope keeps independent pins in flat mode");
clickTree("b","");
openMenu("f","");pick("group");
assert(mem.projSideMode === '"project"' && rowNode("p1"), "project grouping restored");
openMenu("new","");pick("scope:inbox");
clickTree("n","p2");
assert(calls.launch.map(x=>x.join("|")).join()==="|inbox,|p2", "launch targets");
openMenu("projects","");pick("create");
assert(calls.edit.length===1 && calls.edit.pop()===undefined, "project creation");
openMenu("o","p2");pick("delete");
assert(calls.del.join()==="p2", "delete targets selected project");

box.scrollTop = 40;
assert(clickTree("m","p1").prevented && location.hash === "#/calico" && view === "calico", "project name only scopes sidebar");
assert(order() === "s2,s1,s3,s4,s5,s6" && pinned()==="s7" && box.scrollTop===0, "scoped list retains global pins");
assert(head.querySelector(".local-top").innerHTML.includes("会话"), "session heading groups the tools");
clickTree("search","p1");
assert(head.querySelector(".ps-quick").innerHTML.includes('data-ps-a="b"'), "project switch stays next to the status counts while searching");
search("t");
const q = head.querySelector("input");
q.focus();
search("t5 Codex");
assert(order()==="s5" && q===head.querySelector("input") && document.activeElement===q, "IME-safe multiword search");
assert(!tree.innerHTML.includes("mini-eye") && !head.innerHTML.includes("mini-eye"), "no session preview buttons");
let hit = false;
kidNode(S[4]).click = () => { hit = true; };
head.fire("keydown", { target:q, key:"Enter", preventDefault() {} });
assert(hit && !entered.length, "Enter targets the first result below the pins");
openMenu("c", K(5));
assert(calls.owner.at(-1).join("|")==="s5|"+K(5),"session menu target");
clickTree("k",K(5));
assert(entered.at(-1)===S[4], "opens a session in place");
box.scrollTop=17;
clickTree("b","p1");
assert(box.scrollTop===40 && !head.querySelector("input"), "back restores tree scroll and query");
clickTree("m","p1");
assert(box.scrollTop===17 && head.querySelector("input").value==="t5 Codex", "scope remembers query and scroll");
clickTree("clear","p1");
clickTree("b","p1");
// The terminals: once there are any, under the whole list alone, whoever draws.
assert(shellGroup.hidden, "no terminal, no group");
state.shells = [{}];
const terms = () => { const drawn = !shellGroup.hidden; projSideShells(); assert(drawn === !shellGroup.hidden, "a draw and a new state agree"); return drawn; };
projSideDraw();
assert(terms(), "the first terminal shows the group");
clickTree("m","p1");
assert(!terms(), "not in a project");
clickTree("b","p1");
assert(terms(), "back in the whole list");
clickTree("search",""); search("t");
assert(!terms(), "not while searching");
clickTree("clear","");
assert(terms(), "the search cleared");
clickTree("s","work");
assert(!terms(), "not under a filter");
clickTree("s","");
assert(terms(), "the filter off");
delete state.shells;

A = A.filter(a=>a.session!=="s1" && a.session!=="s4");
O = [[K(1),Date.parse(mins(10))],[K(4),Date.parse(mins(35))]];
lists();
assert(!kidNode(S[0]) && !kidNode(S[3]) && tree.innerHTML.includes("下班喵 2"), "one collapsed off-duty group per project");
clickTree("d","p1");
assert(order().endsWith("s4,s1"), "off-duty newest first");
clickTree("d","p1");
view = "ext"; extCur="h:h4";hist=[{id:"h4",kind:"codex",session:"s4",sid:"sid-4"}];
projSideFollow();
assert(!kidNode(S[3]), "opening a history route does not expand the group");
clickTree("d","p1");
assert(kidTag(S[3]).includes("is-current") && currents().length===1, "opened history follows its route");
clickTree("d","p1");
view="pane"; current="w2"; agents.w2={kind:"codex",sid:"sid-2"};
projSideFollow();
assert(!kidNode(S[3]) && kidTag(S[1]).includes("is-current") && currents().length===1,"pane follows sid");
agents.w2 = {...S[1], hub:"peer"}; location.hash="#/p/peer";
projSideFollow();
assert(!currents().length, "a linked hub never highlights the local session with the same id");
view="ext"; extCur="s:codex/s2@studio";
projSideFollow();
assert(!currents().length, "the same native id on another machine stays separate");
extCur="s:codex/s2";
projSideFollow();
assert(kidTag(S[1]).includes("is-current") && currents().length===1, "read-only reference highlights its native row");
motion = true;
const marker = kidNode(S[1]).querySelector(".ps-selection");
marker.getBoundingClientRect = () => ({ top: 0, left: 0, height: 33 });
marker.style.setProperty = (key, value) => { marker.style[key] = value; };
const far = { top: 170, left: 0, height: 33 };
projSideSelect(far, marker, K(2));
assert(marker.classList.contains("ps-deepen"), "a distant click starts at the target's hover tint");
projSideSelect(far, marker, K(1));
assert(marker.classList.contains("ps-fade"), "a different hovered row cannot tint a distant jump");
projSideSelect({ ...far, top: 165 }, marker, K(2));
assert(marker.classList.contains("ps-slide") && marker.style["--ps-y"] === "165px", "even a hovered target slides within five rows");
motion = false;
view="calico";location.hash="#/calico";projSideFollow();
openMenu("f","");pick("off");
assert(order()==="s4,s1" && pinned()==="s7" && !tree.innerHTML.includes("ps-offt"),"filter shows off duty directly");
await projSidePin(K(4),btn("pin",K(4)));
assert(order()==="s1" && pinned()==="s4,s7", "pin takes history out of off-duty results");
openMenu("f","");pick("on");
assert(pinned()==="s4,s7" && entered.length===1,"pin history without opening or sending");
projUI.archived=[mk(11,"p1",{archived:true,status:"read"})];
openMenu("f","");pick("archived");
assert(order()==="s11" && pinned()==="s4,s7" && !btn("pin",K(11)) && btn("c",K(11)), "archived only with restore action");
openMenu("f","");pick("confirm");
clickTree("search","");
search("   ");
assert(tree.querySelector(".ps-note") && !tree.querySelector("calico-cat"), "a filter alone keeps the plain note");
openMenu("f","");pick("");
search("beta");
assert(!order() && pinned()==="s4,s7" && tree.innerHTML.includes("没有匹配"), "empty search result");
const cat = tree.querySelector('calico-cat[pose="search"]');
search("beta 2");
assert(cat && tree.querySelector("calico-cat") === cat, "typing another unmatched term keeps the same cat");
search("alpha");
assert(!tree.querySelector("calico-cat"), "matching sessions replace the search cat");
assert(pinned()==="s4,s7" && !rowOf("inbox") && order().includes("s1"), "search matches project name and includes history");
clickTree("clear","");

// Activity: the open page's tab at once; another page's once its route painted it (a tick later).
view = "projects"; projUI.at = "p1"; location.hash = "#/projects/p1"; body.scrollTop = 80;
openMenu("o", "p1"); pick("activity");
assert(calls.tab.join() === "activity" && body.scrollTop === 0 && location.hash === "#/projects/p1", "this page: its tab, from the top");
openMenu("o", "p2"); pick("activity");
assert(location.hash === "#/projects/p2" && calls.tab.length === 1, "another page: its route first");
projUI.at = "p2"; body.scrollTop = 25;
homeReady = false;
projSidePaint(); await sleep();
assert(calls.tab.length === 1 && projSide.pend?.at === "p2", "wait for the project's lazy script");
openMenu("o", "p2"); pick("activity");
assert(homeRequests === 1 && calls.tab.length === 1, "on the same route Activity retries even without prefetch");
homeReady = true;
projSidePaint();
assert(calls.tab.length === 1, "not inside the route's paint");
await sleep();
assert(calls.tab.join() === "activity,activity" && body.scrollTop === 0, "then its tab, from the top");
openMenu("o", "p1"); pick("activity");
location.hash = "#/calico"; view = "calico";
projSidePaint();
location.hash = "#/projects/p1"; view = "projects"; projUI.at = "p1";
projSidePaint(); await sleep();
assert(calls.tab.length === 2, "one overtaken by another navigation is dropped");
openMenu("o", "p2"); pick("settings");
assert(calls.edit.join() === "p2", "settings: the project's dialog");
openMenu("o","p1");pick("page");
assert(location.hash==="#/projects/p1","explicit page link");
view="calico"; location.hash="#/calico";
clickTree("m","p2");
projUI.list.pop(); projSidePaint();
assert(projSide.scope===null && rowOf("p1") && head.innerHTML.includes("全部项目"), "deleted project returns to all projects");
projSide.open = null; // Fresh preferences, without a previously expanded project.
projUI.sessions=Array.from({length:126}, (_,i)=>mk(i+100, "p1", {status:"read"}));
lists(false);
const pre = projSideKids("", {on:projUI.sessions, off:[mk(99, "")], x:new Map()}, true, false, s=>s===projUI.sessions[90]);
assert(pre.visible.size===61 && pre.visible.has(projUI.sessions[90]) && pre.rows.some(([,h])=>h.includes("展开其余 65 个")), "collapsed history never hides live pagination or the selected session");
assert(!tree.querySelector(".ps-kid") && tree.innerHTML.includes("下班喵 126"), "no flash of history before the live snapshot");
lists();
assert(!tree.querySelector(".ps-kid") && tree.innerHTML.includes("下班喵 126"), "history-only project stays collapsed");
clickTree("t","p1");
lists();
assert(!tree.innerHTML.includes("下班喵 126"), "an explicitly closed project stays closed");
clickTree("t","p1");
motion = true;
box.clientHeight = 800;
box.getBoundingClientRect = () => ({ top: -1, bottom: 799 }); // All mock rows sit at y=0.
clickTree("d","p1");
assert(tree.querySelectorAll(".ps-kid").length===60 && tree.innerHTML.includes("展开其余 66 个"), "expanding history shows only the first page");
assert(tree.querySelectorAll(".ps-fill").length===8, "only eight newly inserted rows may fade in");
clickTree("e","p1");
assert(tree.querySelectorAll(".ps-kid").length===126 && !btn("e","p1"), "the full history is reachable");
assert(!tree.querySelector(".ps-fill"), "show all cancels pending fades and starts none");
const scan = dom.reads;
projSideState().q="no results"; projSideRefilter();
assert(dom.reads-scan <= PROJ_SIDE_PAGE, "search never snapshots more than one page of history");
projSideState().q="";
motion = false;
projUI.sessions=null; projUI.sErr="boom <x>"; projSidePaint();
assert(tree.innerHTML.includes("boom &lt;x&gt;"),"escaped load error");
clickTree("r","");assert(calls.enter===1,"retry");
openMenu("f","");projSideReset();
assert(!tree.innerHTML && !head.innerHTML && !menu.open && !menu.innerHTML && !projSide.pins.length && !projSide.scoped.size && !projSide.off.size && mem.projSideMode, "sign-out clears account data and preserves preferences");
`
