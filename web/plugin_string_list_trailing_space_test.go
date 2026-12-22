package web

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginStringListPreserveTrailingSpaceFrontend(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..")
	script := `
const vm = require("vm");
const assert = require("node:assert/strict");
const path = require("path");
const { readWebAppJS, readWebAppPanelsJS, readWebAppCSS } = require(path.resolve("scripts/web-bundle.cjs"));
const appSrc = readWebAppJS(process.cwd());
const panelsSrc = readWebAppPanelsJS(process.cwd());
const cssSrc = readWebAppCSS(process.cwd());

assert.ok(
  cssSrc.includes(".plg-chip-item.has-preserve-space span { white-space: pre; }"),
  "web/app.css must preserve visual trailing spaces on preserve_trailing_space string_list chips"
);

function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => {
      const on = f === undefined ? !set.has(c) : !!f;
      if (on) set.add(c);
      else set.delete(c);
      return on;
    },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}

function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map();
  const attrs = new Map();
  const styles = new Map();
  const el = {
    id,
    tagName,
    value: "",
    textContent: "",
    innerHTML: "",
    hidden: false,
    disabled: false,
    checked: false,
    open: false,
    className: "",
    title: "",
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {},
    classList: makeClassList(),
    children: [],
    scrollTop: 0,
    _qs: {},
    _qsa: {},
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const l = listeners.get(type);
      if (!l) return;
      const i = l.indexOf(fn);
      if (i >= 0) l.splice(i, 1);
    },
    dispatch(type, ev = {}) {
      const e = {
        type,
        target: el,
        currentTarget: el,
        defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() {},
        ...ev,
      };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      if (typeof el["on" + type] === "function") el["on" + type](e);
      return e;
    },
    querySelector(sel) {
      if (el._qs[sel]) return el._qs[sel];
      const c = makeEl(id + ":" + sel);
      el._qs[sel] = c;
      return c;
    },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    toggleAttribute(k, f) { const on = f === undefined ? !attrs.has(k) : !!f; if (on) attrs.set(k, ""); else attrs.delete(k); return on; },
    matches() { return false; },
    animate() { return { cancel() {}, onfinish: null, oncancel: null }; },
    getAnimations() { return []; },
    closest() { return null; },
    contains() { return false; },
    append() {}, remove() {}, after() {},
    focus() {}, select() {}, click() {}, scrollIntoView() {},
    showModal() { el.open = true; },
    close() { el.open = false; el.dispatch("close"); },
    getBoundingClientRect() { return { top: 100, bottom: 700, left: 200, right: 800, width: 600, height: 600 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) {
    Object.defineProperty(el, _k, { value: null, writable: true, enumerable: false, configurable: true });
  }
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
for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
  const f = getEl(formSel);
  f._qs["textarea"] = getEl(inputSel);
  f._qs[".send"] = makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}
getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
getEl("#launch")._qs[".sheet-body"] = getEl("#launch-body");

const schemaFixture = [
  { key: "triggers", label: "Triggers", type: "string_list", preserve_trailing_space: true, required: true, default: ["收到 "] },
  { key: "prefixes", label: "Prefixes", type: "string_list", default: ["/c"] },
];
let serverValues = {
  triggers: ["收到 "],
  prefixes: ["/c"],
};
let lastPostedBody = null;

const storage = new Map();
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  activeElement: null,
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener() {}, removeEventListener() {},
};

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", userAgent: "Mozilla/5.0", maxTouchPoints: 0, clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: { closedBy: "any" } },
  HTMLElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "plg-trailing-space-uuid" },
  performance: { now: () => 1000 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  CalicoI18n: { t: (k, vars, zh) => zh || k, getLang: () => "zh", lang: () => "zh", locale: () => "zh-CN", onChange: () => {}, setLang: () => {} },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async (url, init = {}) => {
    const u = String(url);
    if (u.includes("/plugins/demo/config")) {
      if (init.method === "POST" || init.body) {
        lastPostedBody = JSON.parse(init.body);
        serverValues = JSON.parse(JSON.stringify(lastPostedBody.values));
        return {
          ok: true,
          status: 200,
          text: async () => JSON.stringify({
            ok: true,
            schema: schemaFixture,
            values: serverValues,
            secret_set: {},
            config_path: "~/.calico/plugins/demo/config.json",
          }),
        };
      }
      return {
        ok: true,
        status: 200,
        text: async () => JSON.stringify({
          schema: schemaFixture,
          values: serverValues,
          secret_set: {},
          config_path: "~/.calico/plugins/demo/config.json",
        }),
      };
    }
    if (u.includes("/api/super/plugins")) {
      return {
        ok: true,
        status: 200,
        text: async () => JSON.stringify({ plugins: [], errors: [], summary: { total: 0 } }),
      };
    }
    return { ok: true, status: 200, text: async () => JSON.stringify({ ok: true }) };
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "expected boot() marker in web/app.js");
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { setPluginsPayload: (v) => { pluginsPayload = v; }, openPluginModal, getDraft: () => intModalDraft, normalizePluginStringListItem, normalizePluginStringListValue, validatePluginField };\n})();"
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
vm.runInNewContext(panelsSrc, ctx, { filename: "web/app-panels.js" });
const T = ctx.__test;

(async () => {
  // 1) Pure helper tests: preserve_trailing_space=true vs false, arrays & multiline strings.
  assert.equal(T.normalizePluginStringListItem("  收到 ", true), "收到 ");
  assert.equal(T.normalizePluginStringListItem("收到  ", true), "收到  ");
  assert.equal(T.normalizePluginStringListItem("   ", true), "");
  assert.equal(T.normalizePluginStringListItem("\t  ", true), "");
  assert.equal(T.normalizePluginStringListItem("收到 \t", true), "收到 ");
  assert.equal(T.normalizePluginStringListItem("  收到 ", false), "收到");

  const plain = (v) => JSON.parse(JSON.stringify(v));

  assert.deepEqual(
    plain(T.normalizePluginStringListValue(["  收到 ", "收到", "收到 ", "   ", "/ask  "], true)),
    ["收到 ", "收到", "/ask  "]
  );
  assert.deepEqual(
    plain(T.normalizePluginStringListValue("  收到 \r\n   \r\n/calico \n收到\n收到 ", true)),
    ["收到 ", "/calico ", "收到"]
  );
  assert.deepEqual(
    plain(T.normalizePluginStringListValue("  收到 \n   \n/calico , /calico ", false)),
    ["收到", "/calico"]
  );

  // 2) Required validation ignores whitespace-only items and accepts trailing-space items.
  assert.notEqual(
    T.validatePluginField(schemaFixture[0], { val: { triggers: ["   ", "\t"] } }),
    "",
    "whitespace-only items must fail required validation"
  );
  assert.equal(
    T.validatePluginField(schemaFixture[0], { val: { triggers: ["收到 "] } }),
    "",
    "trailing-space item must pass required validation"
  );

  // 3) Full plugin config modal render + chip add + submit round-trip.
  T.setPluginsPayload({
    plugins: [{
      id: "demo",
      name: "Demo",
      kind: "service",
      version: "1.0.0",
      state: "stopped",
      capabilities: { start: true, stop: true, config: true },
      config_schema: schemaFixture,
    }],
  });

  T.openPluginModal("demo", "config");
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));

  const bodyEl = getEl("#int-modal-body");
  assert.ok(
    bodyEl.innerHTML.includes('<span class="plg-chip-item has-preserve-space" data-preserve-trailing-space="true"><span>收到 </span>'),
    "preserve_trailing_space=true chip must render exact trailing space with has-preserve-space class"
  );
  assert.ok(
    bodyEl.innerHTML.includes('<span class="plg-chip-item"><span>/c</span>'),
    "default string_list chip must keep unchanged class and rendering"
  );

  const formEl = getEl("#plg-config-form");
  const triggerInput = makeEl("trigger-in", "INPUT");
  const prefixInput = makeEl("prefix-in", "INPUT");
  formEl._qs['[data-plg-chip-in="triggers"]'] = triggerInput;
  formEl._qs['[data-plg-chip-in="prefixes"]'] = prefixInput;

  const clickAdd = (key) => {
    const btn = makeEl("btn-add-" + key, "BUTTON");
    btn.dataset.plgChipAdd = key;
    btn.closest = () => btn;
    formEl.onclick({ target: btn });
  };

  // Add "  ok " via Add button -> leading stripped, trailing preserved ("ok ").
  triggerInput.value = "  ok ";
  clickAdd("triggers");
  // Add "go  " via Enter key -> consecutive trailing spaces preserved ("go  ").
  triggerInput.value = "go  ";
  triggerInput.dataset.plgChipIn = "triggers";
  formEl.onkeydown({ target: triggerInput, key: "Enter", isComposing: false, keyCode: 13, preventDefault() {} });
  // Add "收到" -> must NOT collide with existing "收到 ".
  triggerInput.value = "收到";
  clickAdd("triggers");
  // Add duplicate "  收到 " -> deduped cleanly.
  triggerInput.value = "  收到 ";
  clickAdd("triggers");
  // Add pure spaces -> ignored.
  triggerInput.value = "   ";
  clickAdd("triggers");

  // Default field (preserve_trailing_space unset) -> must still trim both ends.
  prefixInput.value = "  /calico  ";
  clickAdd("prefixes");

  assert.deepEqual(plain(T.getDraft().val.triggers), ["收到 ", "ok ", "go  ", "收到"]);
  assert.deepEqual(plain(T.getDraft().val.prefixes), ["/c", "/calico"]);

  // Submit form and assert POST payload + returned round-trip values preserve trailing spaces.
  await formEl.onsubmit({ preventDefault() {} });
  assert.deepEqual(plain(lastPostedBody.values.triggers), ["收到 ", "ok ", "go  ", "收到"]);
  assert.deepEqual(plain(lastPostedBody.values.prefixes), ["/c", "/calico"]);
  assert.deepEqual(plain(T.getDraft().val.triggers), ["收到 ", "ok ", "go  ", "收到"]);
  assert.ok(
    bodyEl.innerHTML.includes("<span>ok </span>") && bodyEl.innerHTML.includes("<span>go  </span>") && bodyEl.innerHTML.includes("<span>收到 </span>"),
    "re-rendered modal after save must keep trailing spaces verbatim"
  );

  // Removing one chip does not alter remaining chips' trailing spaces.
  const rmBtn = makeEl("btn-rm-triggers", "BUTTON");
  rmBtn.dataset.plgChipRm = "triggers";
  rmBtn.dataset.plgChipIdx = "2"; // remove "go  "
  rmBtn.closest = () => rmBtn;
  formEl.onclick({ target: rmBtn });
  assert.deepEqual(plain(T.getDraft().val.triggers), ["收到 ", "ok ", "收到"]);

  console.log("OK: all plugin string_list trailing-space frontend tests passed");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, root, script)
	if err != nil {
		t.Fatalf("plugin string_list trailing-space frontend test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: all plugin string_list trailing-space frontend tests passed") {
		t.Fatalf("unexpected test output:\n%s", string(out))
	}
}
