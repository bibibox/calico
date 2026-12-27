package calico

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

// TestInPlaceOptionReplyWithAttachmentNoDupPillOrPathLeak verifies that an
// in-place custom reply to an option card carrying uploaded image/file
// attachments renders a single clean .reply-receipt (no duplicate
// .inplace-receipt and no absolute attachment path leaked in the summary or
// expanded note), while preserving plain-text, non-option, attachment-only,
// and optimistic-send behaviors.
func TestInPlaceOptionReplyWithAttachmentNoDupPillOrPathLeak(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")

	jsTest := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const root = process.argv[1];
const appSrc = require(path.resolve(root, "scripts/web-bundle.cjs")).readWebAppJS(root);
const i18nSrc = fs.readFileSync(path.join(root, "web", "i18n.js"), "utf8");

assert.ok(appSrc.includes("function receiptSummaryText("), "app.js must define shared receiptSummaryText normalizer");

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
function makeEl(id = "") {
  const attrs = new Map();
  const el = {
    id, tagName: "DIV", value: "", textContent: "", _innerHTML: "",
    hidden: false, disabled: false, checked: false, open: false,
    className: "", title: "", dataset: {}, classList: makeClassList(), children: [],
    selectedOptions: [], options: [], scrollTop: 0, scrollHeight: 200, clientHeight: 600, clientWidth: 1000,
    offsetWidth: 400, offsetHeight: 98, offsetParent: {}, isConnected: true, _qs: {},
    style: { setProperty() {}, getPropertyValue: () => "", removeProperty() {} },
    get innerHTML() { return el._innerHTML; },
    set innerHTML(v) { el._innerHTML = String(v || ""); },
    addEventListener() {}, removeEventListener() {},
    setAttribute(k, v) { attrs.set(k, String(v)); }, getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); }, hasAttribute(k) { return attrs.has(k); },
    closest() { return null; }, contains() { return false; },
    querySelector(sel) { if (!el._qs[sel]) el._qs[sel] = makeEl(id + ":" + sel); return el._qs[sel]; },
    querySelectorAll: () => [], focus() {}, blur() {}, click() {}, scrollIntoView() {}, scrollTo() {},
    append() {}, appendChild(c) { return c; }, remove() {}, after() {},
    getBoundingClientRect: () => ({ top: 0, bottom: 600, left: 0, right: 800, width: 800, height: 600 }),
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

const threadBox = getEl("#super-thread");
const storage = new Map();
const doc = {
  documentElement: makeEl("html"), body: makeEl("body"), activeElement: null, hidden: false,
  hasFocus: () => true, createElement: (t) => makeEl(t),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [], addEventListener() {}, removeEventListener() {},
};

let seq = 1;
const sandbox = {
  console, Math, Date, JSON, Set, Map, WeakMap, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(1000); return 1; }, cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "Linux", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} }, HTMLElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "dup-pill-" + (++seq) },
  performance: { now: () => 1000 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: { permission: "denied" },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }) }),
};
sandbox.window = sandbox;
sandbox.self = sandbox;
sandbox.globalThis = sandbox;

const vmCtx = vm.createContext(sandbox);
vm.runInContext(i18nSrc, vmCtx);
const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__dupTest = { setSup: (s) => { sup = normSup(s); }, setView: (v) => { view = v; }, setBooted: (b) => { booted = !!b; }, renderSuper, receiptSummaryText, setOptimisticPick: (id, v) => pickedReplyOpts.set(id, v), optimisticPick: (id) => pickedReplyOpts.get(id), pushPendingSay: (m) => pendingSays.push(m), reset: () => { older = []; pendingSays.length = 0; pickedReplyOpts.clear(); dismissedLocal.clear(); sup = { router: { status: 'idle', alive: true }, entries: [], workers: [], pending: [], pinned: [] }; } };\n})();"
);
vm.runInContext(instrumented, vmCtx, { filename: "web/app.js" });
const T = sandbox.__dupTest;
T.setView("calico");
T.setBooted(true);

const mk = (id, role, text, extra = {}) => ({
  id, role, thread: "chat:main", text,
  at: "2026-12-05T05:54:18Z",
  ...extra,
});
const countMatches = (html, re) => (html.match(re) || []).length;
// The receipt but for its thumbnails, whose data-img is the upload's path: nothing else in it shows one.
const words = (html, name) => {
  assert.ok(html.includes('data-img="/home/example/.calico/uploads/20261205/' + name + '"'), "the receipt shows " + name);
  return html.replace(/<div class="rr-media">[\s\S]*?<\/div>/g, "");
};

// 1) Settled option card + in-place user reply WITH image attachment:
//    exactly 1 .reply-receipt, clean .rr-val without /home/ or attachment path, 0 .inplace-receipt.
const imgCombined = "这是为啥\n\n附件：\n/home/example/.calico/uploads/20261205/6a2758-image.png";
T.reset();
T.setSup({
  router: { status: "idle", alive: true },
  entries: [
    mk("e142", "calico", "排查完成了，下一步怎么处理？", {
      options: ["直接修并灰度", "先记下后面一起修"],
      pick: { state: "custom", in_place: true, text: imgCombined, at: "2026-12-05T05:54:18Z" },
    }),
    mk("e150", "user", imgCombined, {
      in_place: true,
      re: { entry: "e142", role: "calico", text: "排查完成了，下一步怎么处理？" },
    }),
  ],
  workers: [],
  pending: [],
  pinned: [],
});
T.renderSuper({ force: true });
let html = threadBox.innerHTML;
assert.equal(countMatches(html, /class="reply-receipt\b/g), 1, "must render exactly 1 .reply-receipt");
assert.equal(countMatches(html, /class="inplace-receipt\b/g), 0, "must render 0 duplicate .inplace-receipt");
const rrVal = html.match(/<span class="rr-val">([^<]*)<\/span>/);
assert.ok(rrVal, ".rr-val must exist");
assert.equal(rrVal[1], "这是为啥", ".rr-val must strip attachment block cleanly");
assert.ok(!words(html, "6a2758-image.png").includes("/home/example/"), "rendered receipt must not leak local absolute path");
assert.ok(!words(html, "6a2758-image.png").includes("6a2758-image.png"), "rendered receipt must not leak attachment filename into title/note");
const rrNote = html.match(/<div class="rr-custom-note">([^<]*)<\/div>/);
assert.ok(rrNote && rrNote[1] === "这是为啥", ".rr-custom-note must also use cleaned plain text");

// 2) Attachment-only in-place option reply (empty text body) still deduplicates cleanly.
const attachOnly = "\n\n附件：\n/home/example/.calico/uploads/20261205/only.png";
T.reset();
T.setSup({
  router: { status: "idle", alive: true },
  entries: [
    mk("e200", "calico", "请确认截图", {
      options: ["继续", "暂停"],
      pick: { state: "custom", in_place: true, text: attachOnly, at: "2026-12-05T05:55:00Z" },
    }),
    mk("e201", "user", attachOnly, {
      in_place: true,
      re: { entry: "e200", role: "calico", text: "请确认截图" },
    }),
  ],
  workers: [],
  pending: [],
  pinned: [],
});
T.renderSuper({ force: true });
html = threadBox.innerHTML;
assert.equal(countMatches(html, /class="reply-receipt\b/g), 1, "attachment-only: 1 .reply-receipt");
assert.equal(countMatches(html, /class="inplace-receipt\b/g), 0, "attachment-only: 0 duplicate .inplace-receipt");
assert.ok(html.includes('<span class="rr-val">附件消息</span>'), "attachment-only title falls back to 附件消息");
assert.ok(!words(html, "only.png").includes("/home/example/"), "attachment-only must not leak path");

// 3) Plain-text in-place option reply (regression guard).
T.reset();
T.setSup({
  router: { status: "idle", alive: true },
  entries: [
    mk("e300", "calico", "确认方向", {
      options: ["方案 A", "方案 B"],
      pick: { state: "custom", in_place: true, text: "先按方案 A 做", at: "2026-12-05T05:56:00Z" },
    }),
    mk("e301", "user", "先按方案 A 做", {
      in_place: true,
      re: { entry: "e300", role: "calico", text: "确认方向" },
    }),
  ],
  workers: [],
  pending: [],
  pinned: [],
});
T.renderSuper({ force: true });
html = threadBox.innerHTML;
assert.equal(countMatches(html, /class="reply-receipt\b/g), 1, "plain text: 1 .reply-receipt");
assert.equal(countMatches(html, /class="inplace-receipt\b/g), 0, "plain text: 0 .inplace-receipt");
assert.ok(html.includes('<span class="rr-val">先按方案 A 做</span>'), "plain text title preserved");

// 4) Non-option message quoted in-place reply with image (regression guard, B2).
const nonOptImg = "补一张图给你\n\n附件：\n/home/example/.calico/uploads/20261205/b2.png";
T.reset();
T.setSup({
  router: { status: "idle", alive: true },
  entries: [
    mk("e400", "calico", "这是一条普通汇报消息"),
    // A separating row keeps the in-place reply non-adjacent (adjacent ones read as plain bubbles).
    mk("e401", "calico", "中间插了一条进度同步"),
    mk("e402", "user", nonOptImg, {
      in_place: true,
      re: { entry: "e400", role: "calico", text: "这是一条普通汇报消息" },
    }),
  ],
  workers: [],
  pending: [],
  pinned: [],
});
T.renderSuper({ force: true });
html = threadBox.innerHTML;
assert.equal(countMatches(html, /class="reply-receipt\b/g), 0, "non-option: 0 .reply-receipt");
assert.equal(countMatches(html, /class="inplace-receipt\b/g), 1, "non-option: 1 .inplace-receipt");
assert.ok(html.includes('<span class="ir-val">补一张图给你</span>'), "non-option receipt uses clean plain text");
// The compact thumbnail row keeps the upload path only as the lightbox data-img key; visible text never shows it.
assert.ok(html.includes('class="ip-media"') && html.includes('data-img="/home/example/.calico/uploads/20261205/b2.png"'), "non-option threadlet renders a compact thumbnail for the image");
const htmlNoMedia = html.replace(/<div class="ip-media">[\s\S]*?<\/div>/g, "");
assert.ok(!htmlNoMedia.includes("/home/example/"), "non-option receipt does not leak path");

// 5) Optimistic send frame (pickedReplyOpts + pendingSays before server echo):
//    still exactly 1 .reply-receipt with clean title and 0 .inplace-receipt.
T.reset();
T.setSup({
  router: { status: "idle", alive: true },
  entries: [
    mk("e500", "calico", "需要拍板", { options: ["同意", "暂缓"] }),
  ],
  workers: [],
  pending: ["e500"],
  pinned: [],
});
T.setOptimisticPick("e500", { state: "custom", inPlace: true, text: imgCombined, sending: true, at: "2026-12-05T05:57:00Z" });
T.pushPendingSay({
  id: "_p501", role: "user", thread: "chat:main", text: imgCombined,
  in_place: true, pending: true, at: "2026-12-05T05:57:00Z",
  re: { entry: "e500", role: "calico", text: "需要拍板" },
});
T.renderSuper({ force: true });
html = threadBox.innerHTML;
assert.equal(countMatches(html, /class="reply-receipt\b/g), 1, "optimistic: 1 .reply-receipt");
assert.equal(countMatches(html, /class="inplace-receipt\b/g), 0, "optimistic: 0 duplicate .inplace-receipt");
assert.ok(html.includes('<span class="rr-val">这是为啥</span>') && !words(html, "6a2758-image.png").includes("/home/example/"), "optimistic title clean");

// 6) An option picked after that answer: it stands while the hub still tells of the words, and the words show again.
const answered = mk("e600", "calico", "选哪个？", { options: ["方案 A", "方案 B"], pick: { state: "custom", in_place: true, text: imgCombined, at: "2026-12-05T05:58:00Z" } });
const reply = mk("e601", "user", imgCombined, { in_place: true, re: { entry: "e600", role: "calico", text: "选哪个？" } });
const pickedNow = (entry) => {
  T.setSup({ router: { status: "idle", alive: true }, entries: [entry, reply], workers: [], pending: [], pinned: [] });
  T.renderSuper({ force: true });
  html = threadBox.innerHTML;
  assert.equal(html.match(/<span class="rr-val">([^<]*)<\/span>/)[1], "方案 A");
  assert.equal(countMatches(html, /class="inplace-receipt\b/g), 1, "the words are not lost");
};
T.reset();
T.setOptimisticPick("e600", { state: "picked", text: "方案 A", sending: false, at: "2026-12-05T05:59:00Z" });
pickedNow(answered);
assert.ok(T.optimisticPick("e600"));
pickedNow({ ...answered, pick: { state: "picked", text: "方案 A", at: "2026-12-05T05:59:00Z" } });
assert.ok(!T.optimisticPick("e600"), "the hub's own pick takes over");
`
	out, err := runNodeTest(t, root, jsTest, ".")
	if err != nil {
		t.Fatalf("node in-place attachment receipt test failed: %v\n%s", err, string(out))
	}
}

// TestSuperSayInPlacePreservesAttachmentPathContract locks the backend storage
// contract: the raw attachment path block stays intact in Entry.Text and
// card.Pick.Text for agent consumption, while path stripping happens strictly
// in the presentation layer.
func TestSuperSayInPlacePreservesAttachmentPathContract(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)

	recOpt := call("POST", "/api/super/reply", map[string]any{
		"text":    "怎么处理？",
		"options": []string{"继续", "暂缓"},
	})
	if recOpt.Code != 200 {
		t.Fatalf("POST /api/super/reply status=%d body=%s", recOpt.Code, recOpt.Body.String())
	}
	var outOpt struct {
		Entry string `json:"entry"`
	}
	_ = json.Unmarshal(recOpt.Body.Bytes(), &outOpt)

	combined := "这是为啥\n\n附件：\n/tmp/calico-test/uploads/sample.png"
	rec := call("POST", "/api/super/say", map[string]any{
		"text":     combined,
		"re":       outOpt.Entry,
		"in_place": true,
	})
	if rec.Code != 200 {
		t.Fatalf("POST /api/super/say status=%d body=%s", rec.Code, rec.Body.String())
	}

	sp.mu.Lock()
	defer sp.mu.Unlock()
	var optEntry *Entry
	for _, e := range sp.st.Entries {
		if e.ID == outOpt.Entry {
			optEntry = e
			break
		}
	}
	if optEntry == nil || optEntry.Pick == nil || optEntry.Pick.Text != combined || !optEntry.Pick.InPlace || optEntry.Pick.State != "custom" {
		t.Fatalf("option pick must preserve raw attachment text contract, got %+v", optEntry)
	}
	last := sp.st.Entries[len(sp.st.Entries)-1]
	if last.Role != "user" || !last.InPlace || last.Text != combined {
		t.Fatalf("user entry must preserve raw attachment text contract, got %+v", last)
	}
}
