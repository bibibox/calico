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
  const D = { muts: 0, onfocus: null }, VOID = new Set(["input", "img", "br", "hr"]);
  const enc = (v) => String(v).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  const dec = (v) => v.replace(/&(amp|lt|gt|quot|#39);/g, (m, n) => ({ amp: "&", lt: "<", gt: ">", quot: '"', "#39": "'" }[n]));
  const data = (k) => "data-" + String(k).replace(/[A-Z]/g, (c) => "-" + c.toLowerCase());
  class Text { constructor(raw) { this.raw = raw; this.parentNode = null; } }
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
    get firstElementChild() { return this.children[0] || null; }
    get nextElementSibling() { const s = this.parentNode ? this.parentNode.children : []; return s[s.indexOf(this) + 1] || null; }
    get isConnected() { let n = this; while (n.parentNode) n = n.parentNode; return !!n.root; }
    get id() { return this.getAttribute("id") || ""; }
    get className() { return this.getAttribute("class") || ""; }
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
    getBoundingClientRect() { return { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0 }; }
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

// 07f-project-sidebar.js in node against a stubbed page over projMiniDOM with 01's real patchKeyedList, fed 11a's duty
// split (projDuty: on duty each session's native row, off duty when it last worked, ready once both lists landed) and
// ordered by the real compareLiveSession: the by status / by project switch, the tree (list order, uncategorized last,
// the hub's order with nothing guessed off duty until the status lists land, 上班喵 first by last send else start with
// new output moving nothing and its times shown on hover, four of them + 展开其余, 下班喵 behind its own line with 查看全部
// by when each last worked, view all, counts, ＋ and …, a row's worst hidden status, escaping, the status sidebar's dots),
// expanding with focus kept, a project name only opening its page, sessions opening themselves in place, the one
// highlight following where this tab is (open session in any view, in its own group where that is folded, else the
// project page instead of the 项目 entry), "view all" listing in the sidebar (days, times, eyes, countdowns, search,
// segments and status filter, off duty's moon, each list's state and scroll, back to the tree as left), the … menu
// (view all, new session, a tab now or once its page opened, settings), and sign-out cleanup. Paints write only what
// changed: an unchanged project row, session row, list entry, header and search box keep their nodes (and focus) across
// status, order, search and filter changes; a rewritten row gives the keyboard back to the same control.
func TestProjectSidebarBehavior(t *testing.T) {
	t.Parallel()
	if !strings.Contains(strings.Join(AppJSFiles, ","), "js/07d-projects.js,js/07e-project-sessions.js,js/11-chat-feed.js,js/11a-ext-history.js,js/07h-project-activity.js,js/07f-project-sidebar.js,js/07g-project-launch.js") {
		t.Fatal("load order must be 07d,07e,11,11a,07h,07f,07g: 07h uses 07e's projKindName/projScope/projSessKey and 11a's const projPv, and must run before 07f boots")
	}
	raw, err := rawFS.ReadFile("js/07f-project-sidebar.js")
	if err != nil {
		t.Fatal(err)
	}
	// 07d's projPatch; 11a's order of the duty split's native rows (compareLiveSession with its times) and, as they
	// are, what it asks of 04 (the worker a pane runs), 11a (transcriptKindOf) and 18 (normTranscriptKind).
	slices := projJSCut(t, "07d-projects.js", "  const projPatch = ", "\n") + "\n" +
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
const store = { get: (k, d) => (k in mem ? JSON.parse(mem[k]) : d), set: (k, v) => { mem[k] = JSON.stringify(v); } };
let view = "calico", focused = null;
const location = { hash: "#/calico" }, document = dom.document, innerWidth = 1200, innerHeight = 800;
dom.onfocus = (el) => { focused = el.dataset; };
const PROJ_DOT = { work: "working", confirm: "blocked", error: "error", done: "unread-done", read: "read-done" };
const PROJ_INBOX = "inbox", PROJ_STATUSES = Object.keys(PROJ_DOT);
const projDotHTML = (st, a11y = ' aria-hidden="true"') => (PROJ_STATUSES.includes(st) ? '<span class="dot ' + PROJ_DOT[st] + '"' + a11y + '></span>' : "");
const PROJ_FOLDER_SVG = "<svg>F</svg>", PROJ_INBOX_SVG = "<svg>I</svg>", PROJ_CHEV_SVG = "<svg>C</svg>", PROJ_BACK_SVG = "<svg>B</svg>", PROJ_SEARCH_SVG = "<svg>S</svg>";
const projIco = (p) => '<span class="proj-ico proj-c' + (p.n - 1) % 6 + '">' + PROJ_FOLDER_SVG + "</span>";
const PROJ_FILTER_SVG = "<svg>Y</svg>", PROJ_MORE_SVG = "<svg>M</svg>", PROJ_EYE_SVG = "<svg>E</svg>", INT_ICONS = { plus: "<svg>P</svg>" };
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
// What the tree asks of 07d / 07e (lists), 07g (new session), 07h (tabs) and 11a (the preview).
const calls = { enter: 0, open: [], launch: [], tab: [], edit: [], del: [], owner: [], unpeek: 0 };
const projSideEnter = () => calls.enter++;
const projLaunchOpen = (from, at) => calls.launch.push([from, at]);
const paTab = (t) => calls.tab.push(t);
const openProjectModal = (id) => calls.edit.push(id);
const deleteProject = (id) => calls.del.push(id);
const projCloseSidePreview = () => calls.unpeek++;
const projChooseOwner = (s, b) => calls.owner.push([s.session, b.dataset.ps]);
function projOpenSession(s, rows, side) { calls.open.push([s.session, rows.map((x) => x.session).join(), side]); }
// The tree, a connected box; while it lists one project in full, its rows' box, count and search box as they are now.
const tree = Object.assign(dom.root(), { hidden: true });
const node = (sel) => new Proxy({}, {
  get: (_, k) => { const n = tree.querySelector(sel), v = n?.[k]; return typeof v === "function" ? v.bind(n) : v; },
  set: (_, k, v) => { tree.querySelector(sel)[k] = v; return true; },
});
const rows = node("#all-rows"), count = node(".local-top .ps-count"), input = node(".local-search input");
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
const btns = ["project", "status"].map((m) => ({ dataset: { projMode: m }, attrs: {}, setAttribute(k, v) { this.attrs[k] = v; } }));
const sw = { on: {}, addEventListener(t, f) { this.on[t] = f; }, querySelectorAll: () => btns };
const box = { scrollTop: 0, cls: new Set(), classList: { toggle: (c, f) => (f ? box.cls.add(c) : box.cls.delete(c)) } };
const body = { scrollTop: 0 };
const els = { "#proj-side-tree": tree, "#proj-side-switch": sw, ".side-scroll": box, "#projects-body": body, "#nav-projects": nav, "#proj-side-menu": menu };
const $ = (s) => els[s] || null;
const ev = (dataset) => ({ prevented: false, preventDefault() { this.prevented = true; }, target: { closest: () => ({ dataset }) } });
const clickTree = (psA, ps) => { const e = ev({ psA, ps }); tree.fire("click", e); return e; };
const clickMode = (m) => sw.on.click(ev({ projMode: m }));
const search = (q) => { const el = tree.querySelector(".local-search input"); el.value = q; tree.fire("input", { target: el }); };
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

// First visit: by status, nothing asked or painted.
assert(tree.hidden && !box.cls.has("is-by-project") && btns[1].attrs["aria-pressed"] === "true" && btns[0].attrs["aria-pressed"] === "false", "first visit is by status");
projSidePaint();
assert(calls.enter === 0 && dom.muts === 0, "no request or tree paint while by status");

// By project: loading note, one enter, its own scroll.
box.scrollTop = 30;
clickMode("project");
assert(mem.projSideMode === '"project"' && box.cls.has("is-by-project") && !tree.hidden && btns[0].attrs["aria-pressed"] === "true", "switch shows the tree and stores the mode");
assert(calls.enter === 1 && tree.innerHTML.includes("ps-note") && box.scrollTop === 0, "loading note, data asked once, separate scroll");

const mk = (n, project, x) => ({ kind: "Codex", machine: "", sid: "sid-" + n, session: "s" + n, title: "T" + n, status: "work", project, ...x });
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
assert(order() === "s1,s2,s3,s4" && rowOf("p1").includes('title="6 个会话">6<') && !tree.innerHTML.includes("ps-offt") && !tree.innerHTML.includes("正在加载"),
  "sessions in, the status lists not: the hub's order, none guessed off duty, nothing held back");
// This Hub's state lands, its outside list doesn't (its request failing): still the hub's order, countdowns and on-duty
// times from the panes known.
lists(false);
assert(order() === "s1,s2,s3,s4" && !tree.innerHTML.includes("ps-offt") && tree.innerHTML.includes('data-duty-pane="w3"'), "without the outside list: the hub's order, never a lock");
lists();
let h = tree.innerHTML;
assert(order() === "s2,s1,s3,s4", "both landed: on duty as the status sidebar orders it, last send first, else newest started; a later start never beats a send");
const dutyRow = h.match(/<div class="ps-duty">[\s\S]*?<\/button><button class="duty[\s\S]*?<\/button><\/div>/)?.[0] || "";
assert(dutyRow.includes('<span class="ps-name" title="新会话">新会话</span><time class="ps-sort" datetime="' + mins(40) + '" title="上次发送 · F' + Date.parse(mins(40)) + '">00:40</time><span class="ps-st"></span></button>'),
  "an untitled session goes by 新会话, as in the status list; its order's time (HH:mm, the full one on hover) waits before the status");
assert(kidTag(S[4]) === "" && h.includes('<button type="button" class="ps-all ps-rest" data-ps-a="e" data-ps="p1" aria-expanded="false">展开其余 2 个 <svg>C</svg></button><div class="ps-foot"><button type="button" class="ps-all" data-ps-a="a" data-ps="p1">'),
  "展开其余 on its own line, then 查看全部; no 下班喵 with none off duty");
assert(dutyRow.includes('<span class="ps-st"></span></button><button class="duty" data-duty-pane="w3" aria-label="新会话"></button></div>') && !dutyRow.includes('class="dot'),
  "one counting down leaves its status slot empty for its clock-out button");
assert(JSON.parse(mem.projSideOpen).join() === "p1", "first paint expands the first project");
assert(h.indexOf('data-ps="p1"') < h.indexOf('data-ps="p2"') && h.indexOf('data-ps="p2"') < h.indexOf('data-ps="inbox"') && h.includes("未归类"), "list order, uncategorized last");
assert((h.match(/class="ps-kid[" ]/g) || []).length === 4 && h.includes('<button type="button" class="ps-all" data-ps-a="a" data-ps="p1">查看全部 6 个 <svg>C</svg></button>') && !h.includes("ps-all\" href"),
  "four recent sessions, then view all (a button: it lists in the sidebar)");
assert(h.includes('title="6 个会话">6<') && h.includes('title="0 个会话">0<') && h.includes('title="2 个会话">2<'), "counts every session of a project");
assert(h.includes('<span class="ps-count" title="6 个会话">6</span></a><button type="button" class="square" data-ps-a="n" data-ps="p1" title="新建会话" aria-label="新建会话 · &lt;b&gt;Alpha&lt;/b&gt;"><svg>P</svg></button>'
  + '<button type="button" class="square more" data-ps-a="o" data-ps="p1" aria-haspopup="menu" aria-expanded="false" title="项目选项" aria-label="项目选项 · &lt;b&gt;Alpha&lt;/b&gt;"><svg>M</svg></button><button type="button" class="ps-toggle"')
  && h.includes('data-ps-a="n" data-ps="inbox"') && h.includes('data-ps-a="o" data-ps="inbox"'), "each row: ＋ and … after the count, before its chevron");
assert(h.includes("&lt;b&gt;Alpha&lt;/b&gt;") && !h.includes("<b>Alpha") && h.includes("&lt;img src=x") && !h.includes("<img"), "names and titles escaped");
// Statuses as the status sidebar draws them, at the end of the line; unknown ones leave the slot empty.
assert(h.includes('&lt;img src=x onerror=1&gt;</span><time class="ps-sort" datetime="' + mins(60) + '" title="上次发送 · F' + Date.parse(mins(60)) + '">01:00</time><span class="ps-st"></span></button>') && !h.includes("bogus"),
  "only known statuses get a dot");
assert(kidTag(S[1]) === '<button type="button" class="ps-kid is-unread" data-ps-a="k" data-ps="codex\n\ns2">'
  && h.includes('<span class="ps-st"><span class="dot unread-done" role="img" aria-label="st:done" title="st:done"></span></span></button>'), "done and unread: a bold title and the blue dot");
assert(h.includes('<span class="dot error" role="img" aria-label="st:error" title="st:error"></span>') && !kidTag(S[3]).includes("is-unread"), "an error: the red dot");
assert(h.includes('aria-expanded="true" aria-label="收起&lt;b&gt;Alpha&lt;/b&gt;"') && h.includes('aria-expanded="false" aria-label="展开未归类"'), "toggles say what they do");
assert(!JSON.stringify(mem).includes("T2"), "no titles stored");
// A row's own dot tells of the sessions it doesn't show: an error, else a question, else an unread finish.
assert(!rowOf("p1").includes('class="dot') && !rowOf("inbox").includes('class="dot'), "nothing hidden worth a dot (the error shows in its own row)");
const top0 = kids(tree), shown0 = kids(tree.querySelector(".ps-kids")), p1Row = rowNode("p1");
S[4].status = "done"; S[5].status = "confirm";
projSidePaint();
assert(rowOf("p1").includes('</span><span class="ps-st"><span class="dot blocked" role="img" aria-label="st:confirm" title="st:confirm"></span></span><span class="ps-count"') && !rowOf("p1").includes("unread-done"),
  "a hidden question outranks a hidden unread finish");
assert(rowNode("p1") !== p1Row && kept(top0, kids(tree)).join() === kids(tree).map((n) => n !== rowNode("p1")).join() && kept(shown0, kids(tree.querySelector(".ps-kids"))).every(Boolean),
  "only that project's row is rewritten: its group, the sessions it shows and the other projects keep their nodes");
S[4].status = S[5].status = "work";
projSidePaint();
let w = dom.muts;
projSidePaint();
assert(dom.muts === w, "an unchanged paint leaves the DOM alone");

// Expand / collapse, focus kept; all may be collapsed.
btn("t", "p2").focus();
clickTree("t", "p2");
assert(JSON.parse(mem.projSideOpen).join() === "p1,p2" && tree.innerHTML.includes("暂无会话") && focused?.psA === "t" && focused.ps === "p2" && document.activeElement === btn("t", "p2"),
  "expanding keeps focus on the toggle");
document.activeElement = null;
clickTree("t", "p1");
clickTree("t", "p2");
projSidePaint();
assert(JSON.parse(mem.projSideOpen).length === 0 && !tree.innerHTML.includes("ps-kids"), "all collapsed stays collapsed");
assert(rowOf("p1").includes('<span class="ps-st"><span class="dot error" role="img" aria-label="st:error" title="st:error"></span></span><span class="ps-count"'), "collapsed: its error shows on the row");

// Project name: its page only (expansion untouched), highlighted there in place of the 项目 entry.
let u = calls.unpeek;
let e = clickTree("m", "p1");
assert(e.prevented && location.hash === "#/projects/p1" && JSON.parse(mem.projSideOpen).length === 0 && calls.unpeek === u + 1, "a project name opens its page, nothing else (the sidebar's preview closes)");
clickTree("t", "p1");
view = "projects"; projUI.at = "p1";
projSidePaint();
assert(tree.innerHTML.includes('<div class="ps-row is-current"><a class="ps-main" href="#/projects/p1"') && currents().length === 1 && nav.on === false, "open project highlighted, only there");
projUI.at = "gone";
projSidePaint();
assert(!currents().length && nav.on === true, "a page with no row keeps the 项目 entry");
projUI.at = "p1";
projSidePaint();

// A session opens itself in place, from anywhere: no project page first, no preview.
clickTree("t", "inbox");
u = calls.unpeek;
clickTree("k", projSessKey(S[6]));
assert(entered.length === 1 && entered[0] === S[6] && location.hash === "#/projects/p1" && !calls.open.length && calls.unpeek === u + 1, "a session opens itself");

// Then its row, and only it, is highlighted wherever it opened: a pane by kind + computer + session, ...
location.hash = "#/p/w7"; view = "pane"; current = "w7"; agents.w7 = { pane_id: "w7", kind: "Codex", machine: "", session: "s7" };
projSideFollow();
assert(kidTag(S[6]) === '<button type="button" class="ps-kid is-current" data-ps-a="k" data-ps="codex\n\ns7" aria-current="page">' && currents().length === 1 && nav.on === false, "an open pane: its row only");
let w2 = dom.muts;
projSideFollow(); projSideFollow();
assert(dom.muts === w2, "the same open session repaints nothing");
// ... one just started by the conversation its launch named (sid), also once its agent has its ID and the list not yet ...
current = "w10"; agents.w10 = { pane_id: "w10", kind: "claude", machine: "", sid: "sid-8", session: "n-1" };
projSideFollow();
assert(kidTag(S[7]).includes("is-current") && currents().length === 1, "a new session by its sid");
agents.w10 = { ...agents.w10, sid: "sid-other" };
projSideFollow();
assert(!currents().length, "never by its pane: another conversation there is another session");
agents.w10 = { ...agents.w10, sid: "sid-8" };
// ... an outside one (never a linked hub's, nor the same ID on another computer) ...
view = "ext"; current = null; extCur = "e1"; ext = [{ id: "e1", kind: "codex", machine: "", session: "s2" }];
projSideFollow();
assert(kidTag(S[1]) === '<button type="button" class="ps-kid is-unread is-current" data-ps-a="k" data-ps="codex\n\ns2" aria-current="page">' && currents().length === 1, "an outside session");
ext = [{ ...ext[0], hub: "peer" }];
projSideFollow();
assert(!currents().length, "a linked hub's session is not ours");
ext = [{ ...ext[0], hub: undefined, machine: "studio" }];
projSideFollow();
assert(!currents().length, "the same ID on another computer is another session");
// ... and an ended one past the recent four: shown after them while open, with the count unchanged.
extCur = "h:h1"; hist = [{ id: "h1", kind: "codex", machine: "", session: "s6" }];
projSideFollow();
h = tree.innerHTML;
assert(kidTag(S[5]).includes("is-current") && h.indexOf(kidTag(S[3])) < h.indexOf(kidTag(S[5])) && h.indexOf(kidTag(S[5])) < h.indexOf('class="ps-all" data-ps-a="a" data-ps="p1"')
  && h.includes("查看全部 6 个") && currents().length === 1, "an ended one past the four shows after them");
extCur = "s:codex/s5";
projSideFollow();
assert(kidTag(S[4]).includes("is-current") && !kidTag(S[5]), "a read-only #/s/ view too; the earlier extra row goes");
clickTree("t", "p1");
assert(!currents().length && !kidTag(S[4]) && JSON.parse(mem.projSideOpen).join() === "inbox", "a collapsed group stays collapsed");
clickTree("t", "p1");
assert(!entered.slice(1).length && !calls.open.length, "following opens nothing");

// Back on the project page: its row, not a session's.
view = "projects"; extCur = null; location.hash = "#/projects/p1";
projSidePaint();
assert(currents().length === 1 && tree.innerHTML.includes('<div class="ps-row is-current">') && nav.on === false, "the page again");

// View all: p1's every session listed in the sidebar; the page on the right keeps its route and scroll.
const day = (dd, hh, mm) => { const n = new Date(); return new Date(n.getFullYear(), n.getMonth(), n.getDate() + dd, hh, mm); };
const d3 = day(-3, 8, 0), d3s = (d3.getFullYear() === new Date().getFullYear() ? "" : d3.getFullYear() + " 年 ") + (d3.getMonth() + 1) + " 月 " + d3.getDate() + " 日";
S[0].updated = day(0, 0, 5).toISOString(); S[1].updated = day(-1, 23, 59).toISOString(); S[2].updated = d3.toISOString(); S[3].updated = new Date(2020, 0, 2, 7, 4).toISOString();
box.scrollTop = 40; body.scrollTop = 50;
u = calls.unpeek;
btn("a", "p1").focus();
clickTree("a", "p1");
document.activeElement = null;
h = tree.innerHTML;
assert(location.hash === "#/projects/p1" && body.scrollTop === 50 && box.scrollTop === 0 && calls.unpeek === u + 1 && nav.on === true, "the page stays as it was (the 项目 entry now its highlight)");
assert(h.startsWith('<div class="local-top"><button type="button" class="square" data-ps-a="b" data-ps="p1" title="返回项目列表" aria-label="返回项目列表"><svg>B</svg></button>'
  + '<a class="scope-name" href="#/projects/p1" data-ps-a="m" data-ps="p1" title="&lt;b&gt;Alpha&lt;/b&gt;"><strong>&lt;b&gt;Alpha&lt;/b&gt;</strong></a><span class="ps-count">6</span><button type="button" class="square" data-ps-a="n" data-ps="p1"')
  && h.includes('<input type="search" data-ps-a="q" data-ps="p1" placeholder="搜索 &lt;b&gt;Alpha&lt;/b&gt; 会话"')
  && h.includes('<button type="button" class="square" data-ps-a="f" data-ps="p1" aria-haspopup="menu" aria-expanded="false" title="筛选会话" aria-label="筛选会话"><svg>Y</svg></button></div>'
    + '<div class="ps-seg" role="group" aria-label="筛选会话"><button type="button" data-ps-a="s" data-ps="" aria-pressed="true">全部</button><button type="button" data-ps-a="s" data-ps="on" aria-pressed="false">上班</button>'
    + '<button type="button" data-ps-a="s" data-ps="off" aria-pressed="false">下班</button><button type="button" data-ps-a="s" data-ps="done" aria-pressed="false">未读</button></div><div id="all-rows"')
  && !h.includes("ps-row"), "header: back, the name (its page), the count, ＋ …; then search and filter, then 全部 / 上班 / 下班 / 未读");
assert(focused?.psA === "b" && count.textContent === "6" && (rows.innerHTML.match(/<div class="entry">/g) || []).length === 6, "focus on back; all six listed and counted");
const titles = () => [...rows.innerHTML.matchAll(/<div class="rail-title">([^<]*)<\/div>/g)].map((m) => m[1]).join();
assert(titles() === ["今天", "昨天", d3s, "2020 年 1 月 2 日", "更早"].join(), "by day: today, yesterday, then dates; no time last");
assert(rows.innerHTML.includes('</span><time datetime="' + S[0].updated + '">00:05</time><span class="ps-st"></span></button>') && rows.innerHTML.includes(">23:59</time>")
  && rows.innerHTML.includes(">07:04</time>") && rows.innerHTML.includes("<time></time>"), "each row's time before its status");
assert(rows.innerHTML.includes('<button type="button" class="square mini-eye" data-ps-a="v" data-ps="codex\n\ns1" title="只读预览" aria-label="只读预览 · &lt;img src=x onerror=1&gt;"><svg>E</svg></button><button type="button" class="square more" data-ps-a="c" data-ps="codex\n\ns1" aria-haspopup="menu"'), "and its eye, then its options");
clickTree("c", "codex\n\ns2");
assert(calls.owner.length === 1 && calls.owner[0][0] === "s2", "a row's … opens its options");
assert(rows.innerHTML.includes('<span class="ps-st"></span></button><button class="duty" data-duty-pane="w3"'), "on duty and counting down: its clock-out button");
const p3 = A.shift();
lists();
assert(!rows.innerHTML.includes("data-duty-pane") && !rows.innerHTML.includes('class="dot read-done"')
  && rows.innerHTML.includes('<span class="ps-st"><span class="ps-moon" role="img" aria-label="下班 · st:read" title="下班 · st:read"><svg>moon</svg></span></span></button>'), "off duty (no list has it) and read: a moon for the ring, no countdown");
A.unshift(p3);
lists();
projSideSave(new Set(["inbox"]));
view = "ext"; extCur = "h:h1";
projSideFollow();
assert(rows.innerHTML.includes('class="ps-kid is-current" data-ps-a="k" data-ps="codex\n\ns6" aria-current="page"'), "the open session highlighted here too");
assert(JSON.parse(mem.projSideOpen).join() === "inbox,p1", "one opened from the list: its project open in the tree on back");
view = "projects"; extCur = null;
projSidePaint();
// Live changes rewrite their own rows only: the header, its search box (focus, IME) and every other row stay.
let w3 = dom.muts;
projSidePaint();
assert(dom.muts === w3, "an unchanged paint writes nothing");
const head = tree.querySelector(".local-top"), q0 = tree.querySelector(".local-search input"), ents = kids(tree.querySelector("#all-rows"));
S[4].status = "error";
q0.focus(); focused = null;
projSidePaint();
assert(tree.querySelector(".local-top") === head && tree.querySelector(".local-search input") === q0 && document.activeElement === q0 && focused === null
  && kept(ents, kids(tree.querySelector("#all-rows"))).join() === kids(tree.querySelector("#all-rows")).map((n) => !n.innerHTML.includes('data-ps="codex\n\ns5"')).join()
  && rows.innerHTML.includes('data-ps="codex\n\ns5"><span class="ps-glyph"><g>Codex</g></span><span class="ps-name" title="T5">T5</span><time></time><span class="ps-st"><span class="dot error"'),
  "a status change: its row new; the other rows, the header and the search box (keeping focus) as they were");
document.activeElement = null;
S[4].status = "work";

// Search: every word must hit the title, agent, path or branch; the rows start over from the top, those left as they were.
S[5].branch = "feat-x";
rows.scrollTop = 70;
const e6 = kids(tree.querySelector("#all-rows")).find((n) => n.innerHTML.includes('data-ps="codex\n\ns6"'));
search("codex FEAT");
assert(count.textContent === "1" && rows.innerHTML.includes('data-ps="codex\n\ns6"') && !rows.innerHTML.includes('data-ps="codex\n\ns5"') && rows.scrollTop === 0
  && tree.querySelector(".local-top") === head && tree.querySelector(".local-search input") === q0 && kids(tree.querySelector("#all-rows")).includes(e6), "search: matching rows from the top; the header, search box and row left untouched");
search("nothing");
assert(count.textContent === "0" && rows.innerHTML === '<p class="ps-note">没有匹配的会话</p>', "no match");
search("t");
assert(count.textContent === "4", "T2, T4, T5, T6 (the untitled one goes by 新会话)");

// Filter: all, working, a question, unread, an error, read (on and off duty are segments).
const fb = openMenu("f", "p1");
assert(menu.open && fb.getAttribute("aria-expanded") === "true" && menu.attrs["aria-label"] === "筛选会话" && items() === "*:全部,work:st:work,confirm:st:confirm,done:未读,error:st:error,read:st:read,archived:已归档", "the filter's choices");
pick("error");
h = tree.innerHTML;
assert(!menu.open && fb.getAttribute("aria-expanded") === "false" && count.textContent === "1" && rows.innerHTML.includes('data-ps="codex\n\ns4"') && !rows.innerHTML.includes('data-ps="codex\n\ns2"')
  && h.includes('class="square on" data-ps-a="f" data-ps="p1" aria-haspopup="menu" aria-expanded="false" title="筛选会话 · st:error"') && !h.includes('aria-pressed="true"'), "errors only; the button lit and named, no segment pressed");
assert(focused?.psA === "f" && document.activeElement === fb && tree.querySelector(".local-search .square") === fb && input.value === "t" && tree.querySelector(".local-search input") === q0,
  "focus back on the filter, the same button; the search kept");
// The eye: 11a's preview from the sidebar, over the page, stepping through the list as filtered.
u = calls.unpeek;
clickTree("v", projSessKey(S[3]));
assert(calls.open.length === 1 && calls.open[0].join("|") === "s4|s4|true" && calls.unpeek === u && location.hash === "#/projects/p1", "the eye previews from the sidebar");

// A row gone from under its own … (archived) gives the keyboard to the next row's.
search("");
openMenu("f", "p1"); pick("");
const c0 = tree.querySelectorAll("[data-ps-a]").filter((x) => x.dataset.psA === "c").map((x) => x.dataset.ps), all0 = projUI.sessions;
btn("c", c0[1]).focus();
projUI.sessions = all0.filter((s) => projSessKey(s) !== c0[1]);
projSidePaint();
assert(document.activeElement === btn("c", c0[2]), "the next row's options");
projUI.sessions = all0;
document.activeElement = null;
projSidePaint();
search("t");
openMenu("f", "p1"); pick("error");
// Archived: this project's alone, which no other choice lists; each opens and has its options.
const z = (session, project) => ({ kind: "codex", machine: "", session, title: "T " + session, project, status: "read", archived: true });
projUI.archived = [z("z1", "p1"), z("z2", "p2")];
projSidePaint();
assert(!rows.innerHTML.includes("z1"), "not among the others");
openMenu("f", "p1"); pick("archived");
assert(count.textContent === "1" && rows.innerHTML.includes('data-ps="codex\n\nz1"') && tree.innerHTML.includes('title="筛选会话 · 已归档"'), "the archived ones");
const nEnter = entered.length;
clickTree("k", "codex\n\nz1");
clickTree("c", "codex\n\nz1");
assert(entered.length === nEnter + 1 && entered.at(-1).session === "z1" && calls.owner.at(-1)[0] === "z1", "opened, and its options");
projUI.archived = [];
search("");
assert(rows.innerHTML === '<p class="ps-note">没有已归档的会话</p>', "none archived");
search("t");
openMenu("f", "p1"); pick("error");
u = calls.unpeek;

// Back: the tree where it was; again: the list as it was left.
rows.scrollTop = 120;
btn("b", "p1").focus();
clickTree("b", "p1");
document.activeElement = null;
assert(tree.innerHTML.includes('<div class="ps-row is-current"><a class="ps-main" href="#/projects/p1"') && box.scrollTop === 40 && focused?.psA === "m" && focused.ps === "p1" && calls.unpeek === u + 1 && nav.on === false,
  "back: the tree where it was, focus on the project");
clickTree("a", "p1");
assert(input.value === "t" && count.textContent === "1" && rows.scrollTop === 120 && tree.innerHTML.includes('class="square on"'), "again: search, filter and scroll as left");

// …: a project's options; uncategorized has view all and new session only, and a list of its own.
openMenu("o", "p1");
assert(items() === "all:查看全部会话,new:新建会话,activity:活动,settings:项目设置,delete:删除项目" && menu.attrs["aria-label"] === "<b>Alpha</b>", "a project's options");
menu.hidePopover();
clickTree("b", "p1");
openMenu("o", "inbox");
assert(items() === "all:查看全部会话,new:新建会话", "uncategorized: view all and new only");
pick("all");
assert(tree.innerHTML.includes('placeholder="搜索未归类会话"') && input.value === "" && count.textContent === "2" && !tree.innerHTML.includes('class="square on"') && focused?.psA === "b", "its own list, search and filter");
e = clickTree("m", "inbox");
assert(e.prevented && location.hash === "#/projects/inbox" && tree.innerHTML.includes("local-top"), "the list's name opens its page; the list stays");
// ＋ (row or header) and New session: 07g's picker for that row, uncategorized by its tree id.
u = calls.unpeek;
clickTree("n", "inbox");
openMenu("o", "p2"); pick("new");
assert(calls.launch.map((x) => x.join("|")).join() === "|inbox,|p2" && calls.unpeek === u + 2, "new session for the row's project");
openMenu("o", "p2"); pick("delete");
assert(calls.del.join() === "p2" && calls.unpeek === u + 3, "delete the row's project");
// The other mode and back: the same list where it was.
rows.scrollTop = 33;
let e0 = calls.enter;
clickMode("status");
assert(tree.hidden && box.scrollTop === 30, "by status as it was");
rows.scrollTop = 0;
clickMode("project");
assert(!tree.hidden && box.scrollTop === 0 && rows.scrollTop === 33 && tree.innerHTML.includes('placeholder="搜索未归类会话"') && calls.enter === e0 + 1, "by project: the same list, where it was");

// Activity: the open page's tab at once; another page's once its route painted it (a tick later).
view = "projects"; projUI.at = "p1"; location.hash = "#/projects/p1"; body.scrollTop = 80;
openMenu("o", "p1"); pick("activity");
assert(calls.tab.join() === "activity" && body.scrollTop === 0 && location.hash === "#/projects/p1", "this page: its tab, from the top");
openMenu("o", "p2"); pick("activity");
assert(location.hash === "#/projects/p2" && calls.tab.length === 1, "another page: its route first");
projUI.at = "p2"; body.scrollTop = 25;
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

// An empty list, then its project gone: back to the tree.
openMenu("o", "p2"); pick("all");
assert(rows.innerHTML === '<p class="ps-note">暂无会话</p>' && count.textContent === "0", "an empty project");
const list0 = projUI.list;
projUI.list = [list0[0]];
projSidePaint();
assert(!tree.innerHTML.includes("local-top") && tree.innerHTML.includes('<div class="ps-row is-current">'), "a project gone: the tree");
projUI.list = list0;
// A rename rewrites the header; the search box and the rows' box stay (their names set in place), the rows where they
// were and the search its text.
clickTree("a", "p1");
rows.scrollTop = 44;
const head1 = tree.querySelector(".local-top"), q1 = tree.querySelector(".local-search input"), box1 = tree.querySelector("#all-rows");
list0[0].name = "Gamma";
projSidePaint();
assert(tree.querySelector(".local-top") !== head1 && tree.innerHTML.includes("<strong>Gamma</strong>") && rows.scrollTop === 44 && input.value === "t"
  && tree.querySelector(".local-search input") === q1 && q1.getAttribute("placeholder") === "搜索 Gamma 会话" && tree.querySelector("#all-rows") === box1 && box1.getAttribute("aria-label") === "Gamma", "a rename");

// 上班喵 / 下班喵 as the lists change (each change reaches the tree as 11a's draw).
clickTree("b", "p1");
const was = [view, location.hash, projSide.open];
view = "calico"; extCur = null; current = null; location.hash = "#/calico";
projSideSave(new Set(["p1"]));
projSidePaint();
assert(order() === "s2,s1,s3,s4", "the tree again, on duty first");
w = dom.muts;
lists(); lists();
assert(dom.muts === w, "unchanged lists: nothing rewritten");
// A row's own output (its status, the hub's time) moves nothing, rewriting that row only; a send puts it first at once,
// the rows it passes moved, not rewritten.
const k0 = S.slice(0, 4).map(kidNode);
S[3].status = "done"; S[3].updated = new Date().toISOString();
projSidePaint();
assert(order() === "s2,s1,s3,s4" && S.slice(0, 4).map((s, i) => kidNode(s) === k0[i]).join() === "true,true,true,false", "new output keeps the order");
const k1 = S.slice(0, 3).map(kidNode);
A.find((a) => a.session === "s4").sent_at = mins(90);
lists();
assert(order() === "s4,s2,s1,s3" && S.slice(0, 3).every((s, i) => kidNode(s) === k1[i]), "a send: first at once");
// 展开其余: every one on duty (one never sent to by when it started), then 收起; the button keeps focus.
btn("e", "p1").focus();
clickTree("e", "p1");
assert(order() === "s4,s2,s1,s3,s5,s6" && tree.innerHTML.includes('data-ps-a="e" data-ps="p1" aria-expanded="true">收起 <svg>C</svg></button>') && focused?.psA === "e" && document.activeElement === btn("e", "p1")
  && tree.innerHTML.includes('title="开始 · F' + Date.parse(mins(20)) + '">00:20</time>'), "展开其余: all on duty, then 收起, focus kept");
clickTree("e", "p1");
document.activeElement = null;
assert(order() === "s4,s2,s1,s3" && tree.innerHTML.includes("展开其余 2 个"), "收起: four again");
// Off duty: a pane the Hub put off duty (s5) and an outside one stopped (s2), each by when it last worked, one ended
// (s6, its end), one no list has (s1, the hub's time); on duty an outside one on its clock (s3) and a pane (s4).
// 下班喵 (closed) counts them on one line with 查看全部; its error still dots the row.
A = [P(4, { sent_at: mins(90) })];
X = [{ id: "e3", kind: "codex", machine: "", session: "s3", duty: "on", sent_at: mins(40) }];
O = [[K(5), day(-10, 9, 0).getTime()], [K(2), day(-1, 23, 0).getTime()]];
hist = [...hist, { id: "h6", kind: "codex", machine: "", sid: "sid-6", session: "s6", ended: day(-3, 8, 0).toISOString() }];
S[0].updated = day(0, 9, 5).toISOString(); S[4].status = "error";
lists();
h = tree.innerHTML;
assert(order() === "s4,s3" && !h.includes("展开其余") && h.includes('<div class="ps-foot"><button type="button" class="ps-all ps-offt" data-ps-a="d" data-ps="p1" aria-expanded="false"><svg>moon</svg>下班喵 4 <svg>C</svg></button>'
  + '<button type="button" class="ps-all" data-ps-a="a" data-ps="p1">查看全部 6 个 <svg>C</svg></button></div></div>'), "下班喵 closed: its count beside 查看全部");
assert(rowOf("p1").includes('class="dot error"'), "a hidden 下班喵 row's error dots the project");
assert(kidTag(S[2]).length && h.includes('<time class="ps-sort" datetime="' + mins(40) + '" title="上次发送 · F' + Date.parse(mins(40)) + '">00:40</time>'), "an outside session on its clock is on duty, by its send");
clickTree("d", "p1");
h = tree.innerHTML;
const offBox = h.match(/<div class="ps-off" role="group" aria-label="下班喵">[\s\S]*?<\/div><\/div>/)?.[0] || "";
assert(order() === "s4,s3,s1,s2,s6,s5" && offBox.includes(kidTag(S[0])) && !offBox.includes(kidTag(S[2])), "下班喵 open: its rows under its line, by when each last worked");
assert(offBox.includes('<time datetime="' + S[0].updated + '" title="F' + Date.parse(S[0].updated) + '">09:05</time>') && offBox.includes(">昨天</time>")
  && offBox.includes(">" + formatSubtleDayLabel(Date.parse(day(-3, 8, 0).toISOString())) + "</time>"), "each with when it last worked: today HH:mm, 昨天, its date");
assert(!rowOf("p1").includes('class="dot'), "nothing hidden: no dot");
// The open session, off duty with 下班喵 closed, stays under its line, once.
clickTree("d", "p1");
view = "ext"; extCur = "h:h6";
projSideFollow();
h = tree.innerHTML;
assert(order() === "s4,s3,s6" && h.includes('<div class="ps-off" role="group" aria-label="下班喵"><div class="entry"><button type="button" class="ps-kid is-current" data-ps-a="k" data-ps="codex\n\ns6" aria-current="page">'), "the open one off duty: under 下班喵's line");
clickTree("d", "p1");
assert(order() === "s4,s3,s1,s2,s6,s5" && currents().length === 1, "opened: in its place, once");
clickTree("d", "p1");
// Clocking out and back in show at once.
A = [P(5, { sent_at: mins(100) })];
O = [[K(4), day(0, 10, 0).getTime()], [K(2), day(-1, 23, 0).getTime()]];
lists();
assert(order() === "s5,s3,s6" && tree.innerHTML.includes("下班喵 4 "), "off duty: under 下班喵; back on with a send: first");
// The full list's segments: one click each, the one chosen pressed (focus kept), the menu's button lit only for a status
// it lists; on or off duty as the tree has them, the eye stepping through those rows; read off duty gets the moon,
// unread and errors keep their dots.
clickTree("a", "p1");
search("");
btn("s", "on").focus();
clickTree("s", "on");
h = tree.innerHTML;
assert(count.textContent === "2" && !rows.innerHTML.includes('data-ps="codex\n\ns4"') && h.includes('data-ps-a="s" data-ps="on" aria-pressed="true">上班</button>') && h.includes('data-ps="" aria-pressed="false">全部')
  && h.includes('class="square" data-ps-a="f" data-ps="p1" aria-haspopup="menu" aria-expanded="false" title="筛选会话"') && focused?.psA === "s" && focused.ps === "on" && document.activeElement === btn("s", "on")
  && rows.innerHTML.includes('class="dot read-done"') && !rows.innerHTML.includes("ps-moon"), "上班: its rows, its segment pressed with focus kept, the menu's button unlit; read on duty keeps its ring");
document.activeElement = null;
clickTree("v", projSessKey(S[4]));
assert(calls.open.at(-1).join("|") === "s5|s3,s5|true", "the eye steps through them as listed");
S[5].status = "error";
clickTree("s", "off");
assert(count.textContent === "4" && rows.innerHTML.includes('data-ps="codex\n\ns4"') && rows.innerHTML.includes('class="dot unread-done"') && rows.innerHTML.includes('class="dot error"'), "下班: its rows; unread and errors keep their dots");
clickTree("s", "done");
assert(count.textContent === "2" && tree.innerHTML.includes('class="square on" data-ps-a="f"') && tree.innerHTML.includes('data-ps="done" aria-pressed="true">未读'), "未读: a segment and the menu's own status");
// Until both lists land again, on or off duty is not told: loading, not a guess.
clickTree("s", "off");
lists(false);
assert(rows.innerHTML.includes("正在加载") && count.textContent === "", "下班 before the lists: loading");
lists();
assert(count.textContent === "4", "then its rows");
openMenu("f", "p1"); pick("error");
search("t");
[view, location.hash] = was; extCur = null;
projSideSave(was[2]);
projSidePaint();

// Failed sessions: retry asks again, in the list and in the tree.
projUI.sessions = null; projUI.sErr = "boom <x>";
projSidePaint();
assert(rows.innerHTML.includes("boom &lt;x&gt;") && rows.innerHTML.includes('class="btn small" data-ps-a="r" data-ps="p1"') && count.textContent === "", "the list: failure and retry");
e0 = calls.enter;
clickTree("r", "p1");
clickTree("b", "p1");
assert(tree.innerHTML.includes("boom &lt;x&gt;") && tree.innerHTML.includes('class="btn small" data-ps-a="r"'), "the tree: failure and retry");
clickTree("r", "p1");
assert(calls.enter === e0 + 2, "retry calls enter");

// Each mode keeps its scroll; switching back to status asks nothing.
box.scrollTop = 90;
clickMode("status");
assert(tree.hidden && !box.cls.has("is-by-project") && box.scrollTop === 30 && mem.projSideMode === '"status"' && calls.enter === e0 + 2 && nav.on === true, "back to by status, the 项目 entry highlighted");
clickMode("project");
assert(box.scrollTop === 90 && calls.enter === e0 + 3 && nav.on === false, "by project scroll kept");

// Sign-out: tree, lists, pending tab and menu gone, prefs kept.
view = "calico"; location.hash = "#/calico";
openMenu("o", "p2"); pick("activity");
clickTree("a", "p1");
search("zz");
openMenu("f", "p1");
projSideReset();
assert(tree.innerHTML === "" && !menu.open && !menu.innerHTML && !("aria-label" in menu.attrs) && mem.projSideMode === '"project"' && JSON.parse(mem.projSideOpen).length === 2, "reset clears the tree and menu, keeps prefs");
view = "projects"; projUI.at = "p2"; location.hash = "#/projects/p2";
projSidePaint(); await sleep();
assert(calls.tab.length === 2 && !tree.innerHTML.includes("local-top"), "reset drops the pending tab and the list");
clickTree("a", "p1");
assert(input.value === "" && !tree.innerHTML.includes('class="square on"'), "and each list's search and filter");
`
