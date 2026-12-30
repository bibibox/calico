package calico

import (
	"path/filepath"
	"testing"
)

func TestWebMarkdownPreviewNavAndRelativePaths(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const htmlSrc = fs.readFileSync("web/index.html", "utf8");
const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();

// ─── 1. Static CSS Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(src.includes(".sd-back.is-file-nav"), name + " must style .sd-back.is-file-nav");
  assert.ok(src.includes(".sd-back.is-file-nav:not([hidden]) { display: inline-flex !important; }"), name + " must show .sd-back.is-file-nav on desktop when active");
  assert.ok(src.includes(".fv-err-back"), name + " must style .fv-err-back one-click return button");
}
assert.ok(!appSrc.includes("SINGLE_FILE_EXT_RE"), "bare single-segment filename auto-linking must be removed");

// ─── 2. VM Harness ───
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
let nowMs = 1000;
function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _innerHTML = "";
  const el = {
    id, tagName, value: "", textContent: "",
    get innerHTML() { return _innerHTML; },
    set innerHTML(v) { _innerHTML = String(v); },
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "", href: "",
    style: {
      transform: "", opacity: "", transition: "", width: "",
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollLeft: 0, scrollHeight: 2000, clientHeight: 600, scrollWidth: 460, clientWidth: 460,
    offsetWidth: 460, offsetHeight: 800, offsetLeft: 0, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev = {}) {
      const e = {
        type, target: el, currentTarget: el, button: 0, defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() {},
        composedPath: () => [el],
        ...ev,
      };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k === "href") el.href = String(v); if (k === "title") el.title = String(v); if (k === "class") el.className = String(v); },
    getAttribute(k) { if (k === "href" && !attrs.has(k)) return el.href; return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; },
    contains(node) { return node === el || el.children.includes(node); },
    append() {}, appendChild(c) { c.parentNode = el; el.children.push(c); return c; },
    remove() {}, after() {},
    focus() { doc.activeElement = el; },
    blur() { if (doc.activeElement === el) doc.activeElement = doc.body; },
    click() { el.dispatch("click"); },
    scrollIntoView() {},
    showModal() { el.open = true; }, close() { el.open = false; },
    getBoundingClientRect() { return { top: 0, bottom: 800, left: 0, right: 460, width: 460, height: 800 }; },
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
for (const [formSel, inputSel] of [
  ["#super-composer", "#super-input"],
  ["#composer", "#input"],
  ["#x-composer", "#x-input"],
  ["#td-composer", "#td-input"],
  ["#wd-composer", "#wd-input"],
]) {
  const f = getEl(formSel);
  f._qs["textarea"] = getEl(inputSel);
  f._qs[".send"] = makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}
getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
for (const sel of ["#super-search", "#calico-menu", "#file-view", "#file-scrim", "#thread-drawer", "#thread-scrim", "#worker-drawer", "#worker-scrim", "#fv-return", "#td-return", "#wd-return"]) {
  getEl(sel).hidden = true;
}
getEl("#notes-pane").classList.add("is-hidden");

const fvDrawer = getEl("#file-view");
const fvBody = getEl("#fv-body");
const fvBack = getEl("#fv-return");
const fvBackLabel = getEl("#fv-return-label");
const fvClose = makeEl("#fv-close", "BUTTON");
fvClose.closest = (sel) => (sel.includes("[data-fv-close]") ? fvClose : null);
const notesPane = getEl("#notes-pane");
const npBody = getEl("#np-body");

const docListeners = new Map();
const winListeners = new Map();
const storage = new Map();
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  activeElement: null,
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag, tag.toUpperCase()),
  createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
  removeEventListener() {},
  dispatch(type, ev = {}) {
    const e = { type, target: makeEl("doc-target"), button: 0, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [], ...ev };
    for (const fn of [...(docListeners.get(type) || [])]) fn(e);
    return e;
  },
};
doc.activeElement = doc.body;

const histEntries = [{ state: null, url: "http://127.0.0.1:7788/#/calico" }];
let histIdx = 0;
function applyHistUrl(url) {
  if (typeof url !== "string" || !url) return;
  const hashIdx = url.indexOf("#");
  if (hashIdx >= 0) ctx.location.hash = url.slice(hashIdx);
  ctx.location.href = url.startsWith("http") ? url : "http://127.0.0.1:7788/" + ctx.location.hash;
}
function firePopstate() {
  for (const fn of [...(winListeners.get("popstate") || [])]) fn({ type: "popstate", state: ctx.history.state });
}

// Virtual filesystem for /api/file
const bt = String.fromCharCode(96);
const files = new Map([
  ["/tmp/docs/A.md", "# Doc A\n\nSee [Doc B](./sub/B.md) and [With Space](./my%20doc.md#sec) and [Line](sub/B.md#L10) and [Abs](file:///tmp/docs/C.md#L1-L5).\n"],
  ["/tmp/docs/sub/B.md", "# Doc B\n\nUp to [Doc C](../C.md), missing [Missing](./nope.md), chip " + bt + "../C.md" + bt + ".\n"],
  ["/tmp/docs/C.md", "# Doc C\n\nFinal destination.\n"],
  ["/tmp/docs/my doc.md", "# My Spaced Doc\n\nDecoded spaces cleanly.\n"],
  ["~/.calico/router/memory/tasks/t1.md", "# Task 1\n\nRefer to " + bt + "notes/guide.md" + bt + " or [Guide](notes/guide.md).\n"],
  ["~/.calico/router/memory/notes/guide.md", "# Memory Guide\n\nFound via ancestor fallback!\n"],
]);
const fetchedPaths = [];

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: (fn) => 1, clearTimeout() {},
  setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(nowMs); return 1; },
  cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: {
    get state() { return histEntries[histIdx].state; },
    get length() { return histEntries.length; },
    pushState(s, _, url) {
      histEntries.splice(histIdx + 1);
      histEntries.push({ state: s ? JSON.parse(JSON.stringify(s)) : null, url: url || ctx.location.href });
      histIdx = histEntries.length - 1;
      applyHistUrl(url);
    },
    replaceState(s, _, url) {
      histEntries[histIdx] = { state: s ? JSON.parse(JSON.stringify(s)) : null, url: url || histEntries[histIdx].url };
      applyHistUrl(url);
    },
    go(delta) {
      const next = histIdx + delta;
      if (next < 0 || next >= histEntries.length || next === histIdx) return;
      histIdx = next;
      applyHistUrl(histEntries[histIdx].url);
      firePopstate();
    },
    back() { ctx.history.go(-1); },
  },
  navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "md-nav-uuid" },
  performance: { now: () => nowMs },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: (q) => ({
    matches: (q.includes("max-width: 760px") && ctx.innerWidth <= 760)
      || (q.includes("max-width: 1000px") && ctx.innerWidth <= 1000)
      || (q.includes("max-width: 1180px") && ctx.innerWidth <= 1180)
      || (q.includes("min-width: 1181px") && ctx.innerWidth >= 1181),
    addEventListener() {},
  }),
  getComputedStyle: (el) => ({ getPropertyValue: (k) => el?.style?.getPropertyValue?.(k) || "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener(type, fn) { if (!winListeners.has(type)) winListeners.set(type, []); winListeners.get(type).push(fn); },
  removeEventListener() {},
  dispatchEvent(ev) { for (const fn of [...(winListeners.get(ev.type) || [])]) fn(ev); },
  fetch: async (url) => {
    const u = new URL(String(url), "http://127.0.0.1:7788");
    if (u.pathname === "/api/file") {
      const p = u.searchParams.get("path") || "";
      fetchedPaths.push(p);
      if (!files.has(p)) {
        return { ok: false, status: 404, json: async () => ({ error: "找不到这个文件" }) };
      }
      const text = files.get(p);
      return {
        ok: true, status: 200,
        headers: {
          get: (k) => {
            const lk = k.toLowerCase();
            if (lk === "content-type") return "application/octet-stream";
            if (lk === "x-file-kind") return "text";
            if (lk === "x-file-size") return String(new Blob([text]).size);
            if (lk === "x-file-path") return encodeURIComponent(p);
            return "";
          },
        },
        blob: async () => new Blob([text]),
      };
    }
    return { ok: true, status: 200, json: async () => ({ ok: true, date: "2026-11-29", tasks: [], artifacts: [], timers: [], messages: [] }) };
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { md, mdRender, parseLocalLinkTarget, normalizeLocalPath, buildFileOpenCandidates, openFile, closeFilePane, popFileNavStack, getFileNavStack: () => fileNavStack.map((x) => ({ ...x })), getReturnStack: () => drawerReturnStack.map((x) => ({ ...x })), getFvCur: () => fvCur, getNotesOpen: () => notesOpen, setSidePaneOverlay: (v) => { sidePaneOverlay = v; }, setSidePanePref: (v) => { sidePanePref = v; }, syncNotebookVisibility, route };\n})();"
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
const T = ctx.__test;

function clickFpathInsideFv(dataPath, dataRawPath = "") {
  const link = makeEl("fv-link", "A");
  link.dataset.path = dataPath;
  if (dataRawPath) link.dataset.rawPath = dataRawPath;
  link.closest = (sel) => {
    if (sel === "a.fpath") return link;
    if (sel === "#file-view") return fvDrawer;
    return null;
  };
  doc.dispatch("click", { target: link, button: 0 });
}

async function flush() {
  for (let i = 0; i < 64; i++) await Promise.resolve();
}

(async () => {
  // ─── 3. Path Parsing, Normalization & Security Tests ───
  assert.deepEqual(T.parseLocalLinkTarget("./foo.md", { allowRelative: true }), { path: "./foo.md", line: "", isAbs: false });
  assert.deepEqual(T.parseLocalLinkTarget("../bar.md#L10-L20", { allowRelative: true }), { path: "../bar.md", line: "10-L20", isAbs: false });
  assert.deepEqual(T.parseLocalLinkTarget("sub/baz.md#section-2", { allowRelative: true }), { path: "sub/baz.md", line: "", isAbs: false });
  assert.deepEqual(T.parseLocalLinkTarget("file:///abs/path/foo.md#L12"), { path: "/abs/path/foo.md", line: "12", isAbs: true });
  assert.deepEqual(T.parseLocalLinkTarget("file://localhost/abs/path/foo.md"), { path: "/abs/path/foo.md", line: "", isAbs: true });
  assert.deepEqual(T.parseLocalLinkTarget("sandbox:/tmp/out/audit.md#L12"), { path: "/tmp/out/audit.md", line: "12", isAbs: true });
  assert.deepEqual(T.parseLocalLinkTarget("./my%20doc%20%E4%B8%AD.md", { allowRelative: true }), { path: "./my doc 中.md", line: "", isAbs: false });
  assert.deepEqual(T.parseLocalLinkTarget("<./my doc (v2).md>", { allowRelative: true }), { path: "./my doc (v2).md", line: "", isAbs: false });
  assert.deepEqual(T.parseLocalLinkTarget('./foo.md "Title"', { allowRelative: true }), { path: "./foo.md", line: "", isAbs: false });

  // Rejected schemes / anchors / smuggling
  for (const bad of ["javascript:alert(1)", "mailto:a@b.com", "data:text/html,hi", "tel:12345", "#heading-1", "./a%2fb.md", "./a%00b.md", "file://evil.com/a.md", "sandbox://evil.com/a.md", "sandbox:a.md", "./dir/"]) {
    assert.equal(T.parseLocalLinkTarget(bad, { allowRelative: true }), null, "must reject unsafe or non-file target: " + bad);
  }

  // Normalization & traversal boundaries
  assert.equal(T.normalizeLocalPath("./sub/B.md", "/tmp/docs/A.md"), "/tmp/docs/sub/B.md");
  assert.equal(T.normalizeLocalPath("../C.md", "/tmp/docs/sub/B.md"), "/tmp/docs/C.md");
  assert.equal(T.normalizeLocalPath("../../C.md", "~/proj/sub/B.md"), "~/C.md");
  assert.equal(T.normalizeLocalPath("../../../etc/passwd", "~/proj/sub/B.md"), null, "must refuse escaping ~ root");
  assert.equal(T.normalizeLocalPath("../../../../etc/passwd", "/tmp/a/b.md"), null, "must refuse escaping / root");

  // Candidate fallback order
  const memCands = T.buildFileOpenCandidates("~/.calico/router/memory/tasks/notes/guide.md", {
    basePath: "~/.calico/router/memory/tasks/t1.md",
    rawRelPath: "notes/guide.md",
  });
  assert.equal(memCands[0], "~/.calico/router/memory/tasks/notes/guide.md");
  assert.equal(memCands[1], "~/.calico/router/memory/notes/guide.md", "ancestor fallback must resolve sibling memory folder");

  // Explicit ./ or ../ must NOT silently jump to ancestor/home dirs
  const strictRel = T.buildFileOpenCandidates("/tmp/docs/nope.md", {
    basePath: "/tmp/docs/A.md",
    rawRelPath: "./nope.md",
  });
  assert.deepEqual(strictRel, ["/tmp/docs/nope.md"]);

  // ─── 4. Markdown Rendering with basePath vs without basePath ───
  const renderedA = T.md(
    [
      "Links: [B](./sub/B.md), [Up](../C.md), [Line](sub/baz.md#L10-L20), [Space](./my%20doc.md#sec), [Abs](file:///abs/p.md#L5), [说明](ROUTER.md).",
      "Nested code label: [" + bt + "./sub/B.md" + bt + "](./sub/B.md) and [" + bt + "ROUTER.md" + bt + "](ROUTER.md).",
      "Chips: " + bt + "./sub/B.md" + bt + ", " + bt + "../C.md" + bt + ", " + bt + "notes/calico-dev.md" + bt + ", " + bt + "web/app.js" + bt + ", " + bt + "sub/baz.md#L10" + bt + ", " + bt + "~/agent-workspace/demo/REPORT.md" + bt + ", " + bt + "/home/alice/DESIGN.md" + bt + ".",
      "Bare code non-links: " + bt + "B.md" + bt + ", " + bt + "ROUTER.md" + bt + ", " + bt + "cli.go" + bt + ", " + bt + "app.js" + bt + ", " + bt + "SUMMARY.md" + bt + ", " + bt + "peer.go:42" + bt + ", " + bt + "ROUTER.md:42" + bt + ", " + bt + "SUMMARY.md#L10" + bt + ", " + bt + "v0.3.20" + bt + ", " + bt + "go test ./..." + bt + ".",
      "Prose rel: 详见 ./sub/B.md 与 ../C.md；裸文件名 B.md、ROUTER.md、cli.go、SUMMARY.md、peer.go:42 不做成链接。",
      "Unsafe: [XSS](javascript:alert(1)), [Escape](../../../../../../etc/passwd), [EscapeExt](../../../../../../etc/hosts.txt), [Anchor](#top).",
    ].join("\n"),
    { basePath: "/tmp/docs/A.md" }
  );
  assert.ok(renderedA.includes('data-path="/tmp/docs/sub/B.md"') && renderedA.includes('data-raw-path="./sub/B.md"'), "renders ./sub/B.md resolved against basePath: " + renderedA);
  assert.ok(renderedA.includes('data-path="/tmp/C.md"') && renderedA.includes('data-raw-path="../C.md"'), "renders ../C.md resolved against basePath: " + renderedA);
  assert.ok(renderedA.includes('data-path="/tmp/docs/notes/calico-dev.md"') && renderedA.includes('data-raw-path="notes/calico-dev.md"'), "renders slash-containing notes/calico-dev.md chip: " + renderedA);
  assert.ok(renderedA.includes('data-path="/tmp/docs/web/app.js"') && renderedA.includes('data-raw-path="web/app.js"'), "renders slash-containing web/app.js chip: " + renderedA);
  assert.ok(renderedA.includes('data-path="/tmp/docs/sub/baz.md"') && renderedA.includes('data-raw-path="sub/baz.md"') && renderedA.includes('data-line="10-L20"'), "strips #L10-L20 and records data-line: " + renderedA);
  assert.ok(renderedA.includes('data-path="~/agent-workspace/demo/REPORT.md"') && renderedA.includes('data-path="/home/alice/DESIGN.md"'), "renders ~/ and / absolute chips: " + renderedA);
  assert.ok(renderedA.includes('data-path="/tmp/docs/my doc.md"'), "decodes %20 and strips #sec: " + renderedA);
  assert.ok(renderedA.includes('data-path="/abs/p.md"') && renderedA.includes('data-line="5"'), "handles file:///abs/p.md#L5: " + renderedA);
  assert.ok(renderedA.includes('data-path="/tmp/docs/ROUTER.md" title="/tmp/docs/ROUTER.md" data-raw-path="ROUTER.md">说明</a>'), "explicit markdown link [说明](ROUTER.md) stays clickable: " + renderedA);
  assert.ok(renderedA.includes('data-path="/tmp/docs/ROUTER.md" title="/tmp/docs/ROUTER.md" data-raw-path="ROUTER.md"><code>ROUTER.md</code></a>'), "explicit markdown link with backtick label [code](ROUTER.md) stays clickable: " + renderedA);
  assert.ok(!/<a\b[^>]*><a\b/.test(renderedA), "must never nest <a> inside <a> for backtick md link label: " + renderedA);
  assert.ok(renderedA.includes('<code>./sub/B.md</code></a>'), "renders backtick md link label inside single anchor: " + renderedA);
  for (const bare of ["B.md", "ROUTER.md", "cli.go", "app.js", "SUMMARY.md", "peer.go:42", "ROUTER.md:42", "SUMMARY.md#L10"]) {
    assert.ok(renderedA.includes("<code>" + bare + "</code>"), "bare filename without slash must stay plain inline code: " + bare + "\n" + renderedA);
  }
  assert.ok(
    !renderedA.includes('data-path="/tmp/docs/B.md"')
      && !renderedA.includes('data-path="/tmp/docs/cli.go"')
      && !renderedA.includes('data-path="/tmp/docs/app.js"')
      && !renderedA.includes('data-path="/tmp/docs/SUMMARY.md"')
      && !renderedA.includes('data-path="/tmp/docs/peer.go"')
      && !renderedA.includes('data-raw-path="B.md"')
      && !renderedA.includes('data-raw-path="SUMMARY.md"')
      && !renderedA.includes('data-raw-path="peer.go"'),
    "bare filenames in prose or backticks must never become clickable chips: " + renderedA
  );
  assert.ok(renderedA.includes("裸文件名 B.md、ROUTER.md、cli.go、SUMMARY.md、peer.go:42 不做成链接"), "prose bare filenames remain plain text: " + renderedA);
  assert.ok(renderedA.includes("<code>v0.3.20</code>") && renderedA.includes("<code>go test ./...</code>"), "non-path inline code stays plain code");
  assert.ok(!renderedA.includes("javascript:alert") || !renderedA.includes('href="javascript:'), "never links javascript: scheme");
  assert.ok(!renderedA.includes('data-path="/etc/passwd"') && !renderedA.includes('data-path="/etc/hosts.txt"') && !renderedA.includes('data-raw-path="../../../../../../etc/'), "never resolves out-of-bounds traversal into link: " + renderedA);
  assert.ok(!renderedA.includes('data-path="#top"'), "never turns pure #anchor into file link");

  // mdCache isolates different basePaths for identical markdown text
  const sameSrc = "Go to [Next](./next.md)";
  const hDir1 = T.md(sameSrc, { basePath: "/dir1/A.md" });
  const hDir2 = T.md(sameSrc, { basePath: "/dir2/A.md" });
  assert.ok(hDir1.includes('data-path="/dir1/next.md"'), "cache key honors /dir1 basePath");
  assert.ok(hDir2.includes('data-path="/dir2/next.md"'), "cache key honors /dir2 basePath without stale collision");

  // Without basePath (chat), relative [foo](./foo.md) does not emit broken data-path
  const chatHtml = T.md("See [foo](./foo.md) and " + bt + "./foo.md" + bt);
  assert.ok(!chatHtml.includes('data-path="./foo.md"'), "chat without basePath does not turn bare relative md links into broken file links");
  const sandboxHtml = T.md("[报告](sandbox:/tmp/out/audit.md) · [明细](sandbox:/tmp/out/units.csv)");
  assert.ok(sandboxHtml.includes('data-path="/tmp/out/audit.md"') && sandboxHtml.includes('data-path="/tmp/out/units.csv"') && !sandboxHtml.includes("sandbox:"), "chat links sandbox: paths to local files: " + sandboxHtml);

  // ─── 5. Desktop (1440x900): A.md -> B.md -> C.md -> missing.md -> Back -> Back -> Back + scroll restoration ───
  ctx.innerWidth = 1440; ctx.innerHeight = 900;
  ctx.location.hash = "#/calico";
  T.route();
  const histDesktopStart = histIdx;

  await T.openFile("/tmp/docs/A.md");
  await flush();
  assert.equal(T.getFvCur().path, "/tmp/docs/A.md");
  assert.equal(T.getFileNavStack().length, 0);
  assert.equal(fvBack.hidden, true, "desktop root file has hidden back button");
  assert.equal(fvBack.classList.contains("is-file-nav"), false);
  assert.ok(fvBody.innerHTML.includes('data-path="/tmp/docs/sub/B.md"'), "A.md body renders resolved B.md link");

  // Scroll A.md down, then click relative ./sub/B.md inside #file-view
  fvBody.scrollTop = 260;
  clickFpathInsideFv("./sub/B.md", "./sub/B.md");
  await flush();
  assert.equal(T.getFvCur().path, "/tmp/docs/sub/B.md");
  assert.equal(T.getFileNavStack().length, 1);
  assert.equal(T.getFileNavStack()[0].path, "/tmp/docs/A.md");
  assert.equal(T.getFileNavStack()[0].scrollTop, 260);
  assert.equal(fvBack.hidden, false, "desktop shows back arrow when fileNavStack > 0");
  assert.equal(fvBack.classList.contains("is-file-nav"), true);
  assert.equal(fvBack.getAttribute("aria-label"), "返回 A.md");
  assert.equal(histIdx, histDesktopStart, "desktop file nav does not mutate browser history");

  // Scroll B.md down, then click ../C.md
  fvBody.scrollTop = 145;
  clickFpathInsideFv("../C.md", "../C.md");
  await flush();
  assert.equal(T.getFvCur().path, "/tmp/docs/C.md");
  assert.equal(T.getFileNavStack().length, 2);
  assert.equal(T.getFileNavStack()[1].path, "/tmp/docs/sub/B.md");
  assert.equal(T.getFileNavStack()[1].scrollTop, 145);
  assert.equal(fvBack.getAttribute("aria-label"), "返回 B.md");

  // Click a missing relative file ./nope.md from C.md -> friendly 404 + preserves stack + one-click back button
  fvBody.scrollTop = 88;
  clickFpathInsideFv("./nope.md", "./nope.md");
  await flush();
  assert.equal(T.getFvCur(), null);
  assert.equal(T.getFileNavStack().length, 3, "404 must preserve fileNavStack");
  assert.equal(fvBack.hidden, false, "topbar back arrow stays visible on 404");
  assert.ok(fvBody.innerHTML.includes("data-fv-nav-back") && fvBody.innerHTML.includes("返回 C.md"), "404 body provides one-click return to C.md");
  assert.ok(fvBody.innerHTML.includes("/tmp/docs/nope.md"), "404 body shows attempted resolved path");

  // Click one-click return button inside 404 body -> returns to C.md with scrollTop=88
  const errBackBtn = makeEl("err-back", "BUTTON");
  errBackBtn.closest = (sel) => (sel === "[data-fv-nav-back]" ? errBackBtn : null);
  fvDrawer.dispatch("click", { target: errBackBtn });
  await flush();
  assert.equal(T.getFvCur().path, "/tmp/docs/C.md");
  assert.equal(fvBody.scrollTop, 88, "restores C.md scrollTop after 404 return");
  assert.equal(T.getFileNavStack().length, 2);

  // Step back via topbar #fv-return: C.md -> B.md (scrollTop=145) -> A.md (scrollTop=260)
  fvBack.dispatch("click");
  await flush();
  assert.equal(T.getFvCur().path, "/tmp/docs/sub/B.md");
  assert.equal(fvBody.scrollTop, 145, "restores B.md scrollTop");
  assert.equal(T.getFileNavStack().length, 1);

  fvBack.dispatch("click");
  await flush();
  assert.equal(T.getFvCur().path, "/tmp/docs/A.md");
  assert.equal(fvBody.scrollTop, 260, "restores A.md scrollTop");
  assert.equal(T.getFileNavStack().length, 0);
  assert.equal(fvBack.hidden, true, "desktop hides back arrow once back at root file");
  assert.equal(fvBack.classList.contains("is-file-nav"), false);

  // Drill into B.md again, then close entire viewer -> clears fileNavStack cleanly
  clickFpathInsideFv("./sub/B.md", "./sub/B.md");
  await flush();
  assert.equal(T.getFileNavStack().length, 1);
  T.closeFilePane({ immediate: true });
  assert.equal(T.getFileNavStack().length, 0, "closing file viewer clears preview stack");
  assert.equal(fvBack.hidden, true);

  // ─── 6. Ancestor Workspace Fallback (tasks/t1.md -> notes/guide.md) ───
  fetchedPaths.length = 0;
  await T.openFile("~/.calico/router/memory/tasks/t1.md");
  await flush();
  assert.equal(T.getFvCur().path, "~/.calico/router/memory/tasks/t1.md");
  clickFpathInsideFv("~/.calico/router/memory/tasks/notes/guide.md", "notes/guide.md");
  await flush();
  assert.equal(T.getFvCur().path, "~/.calico/router/memory/notes/guide.md", "falls back to ancestor memory folder when dirname misses");
  assert.equal(T.getFileNavStack().length, 1);
  T.closeFilePane({ immediate: true });

  // ─── 7. Mobile (390x844): 小本本 -> 任务 .md -> B.md -> 返回 A.md -> 返回 小本本 + Browser Back ───
  ctx.innerWidth = 390; ctx.innerHeight = 844;
  ctx.location.hash = "#/calico";
  T.route();
  T.setSidePaneOverlay("notes");
  T.syncNotebookVisibility({ immediate: true });
  npBody.scrollTop = 132;
  const histMobStart = histIdx;

  // Open markdown artifact from 小本本
  const npFile = makeEl("np-t1", "BUTTON");
  npFile.dataset.npFile = "~/.calico/router/memory/tasks/t1.md";
  npFile.closest = (sel) => (sel === "[data-np-file]" ? npFile : null);
  notesPane.dispatch("click", { target: npFile, button: 0 });
  await flush();
  assert.equal(T.getFvCur().path, "~/.calico/router/memory/tasks/t1.md");
  assert.equal(T.getReturnStack().length, 1);
  assert.equal(T.getFileNavStack().length, 0);
  assert.equal(fvBack.hidden, false);
  assert.equal(fvBack.classList.contains("is-file-nav"), false, "at root file opened from notes, shows notes pill");
  assert.equal(fvBackLabel.textContent, "小本本");
  assert.equal(histIdx, histMobStart + 1);

  // Drill inside task md into notes/guide.md
  fvBody.scrollTop = 190;
  clickFpathInsideFv("~/.calico/router/memory/tasks/notes/guide.md", "notes/guide.md");
  await flush();
  assert.equal(T.getFvCur().path, "~/.calico/router/memory/notes/guide.md");
  assert.equal(T.getReturnStack().length, 1, "outer notes return stack preserved");
  assert.equal(T.getFileNavStack().length, 1, "inner file nav stack pushed");
  assert.equal(fvBack.hidden, false);
  assert.equal(fvBack.classList.contains("is-file-nav"), true, "switches to minimalist file nav arrow when inside nested md");
  assert.equal(fvBack.getAttribute("aria-label"), "返回 t1.md");
  assert.equal(histIdx, histMobStart + 2);

  // Browser Back #1 -> pops guide.md back to t1.md (scrollTop=190) and restores < 小本本
  ctx.history.back();
  await flush();
  assert.equal(T.getFvCur().path, "~/.calico/router/memory/tasks/t1.md");
  assert.equal(fvBody.scrollTop, 190);
  assert.equal(T.getFileNavStack().length, 0);
  assert.equal(T.getReturnStack().length, 1);
  assert.equal(fvBack.classList.contains("is-file-nav"), false);
  assert.equal(fvBackLabel.textContent, "小本本");
  assert.equal(histIdx, histMobStart + 1);

  // Click < 小本本 -> returns to 小本本 with scrollTop=132 and unwinds history
  fvBack.dispatch("click");
  await flush();
  assert.equal(T.getNotesOpen(), true);
  assert.equal(npBody.scrollTop, 132);
  assert.equal(T.getReturnStack().length, 0);
  assert.equal(T.getFileNavStack().length, 0);
  assert.equal(histIdx, histMobStart);

  console.log("ALL_MD_PREVIEW_NAV_TESTS_OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("markdown preview nav test failed: %v\n%s", err, out)
	}
}
