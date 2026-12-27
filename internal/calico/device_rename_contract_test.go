package calico

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDeviceRenameSourceContracts pins the Go-side architecture of the
// #t16918 device rename feature: the validation helper, the two HTTP endpoints
// and their routes, the additive Alias fields on Device/Machine, the dual
// persistence stores (Auth kv "devices" for browsers; Herdr.aliases + kv
// "machine_aliases" for computers), and startup wiring and delete cleanup.
// Behavioural coverage lives in
// device_rename_test.go and the Node VM contract in
// TestWebDeviceRenameInlineContract.
func TestDeviceRenameSourceContracts(t *testing.T) {
	t.Parallel()

	root := filepath.Join("..", "..")
	read := func(rel string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}

	renameGo := read("internal/calico/device_rename.go")
	for _, want := range []string{
		"const MaxDeviceAliasRunes = 40",
		"func NormalizeDeviceAlias(raw string) (string, bool)",
		`utf8.RuneCountInString(name) > MaxDeviceAliasRunes`,
		"func (s *Server) renameDevice(w http.ResponseWriter, r *http.Request)",
		"func (s *Server) renameMachine(w http.ResponseWriter, r *http.Request)",
		`r.PathValue("id")`,
		`writeJSON(w, 400, map[string]any{"error": "alias_too_long", "max": MaxDeviceAliasRunes})`,
		`writeJSON(w, 404, map[string]any{"error": "machine not found"})`,
		`d.Kind == "machine"`,
		`s.herdr.SetMachineAlias(id, alias)`,
		`s.auths.rename(id, alias)`,
	} {
		if !strings.Contains(renameGo, want) {
			t.Errorf("device_rename.go missing contract marker %q", want)
		}
	}

	hub := read("internal/calico/hub.go")
	for _, want := range []string{
		`json:"alias,omitempty"`,
		`api("POST /api/devices/{id}/rename", s.renameDevice)`,
		`api("POST /api/machine/rename", s.renameMachine)`,
		`func (a *Auth) get(id string) *Device`,
		`func (a *Auth) rename(id, alias string) *Device`,
		`v.Alias = s.herdr.MachineAlias(d.ID)`,
		`s.herdr.MachineAlias("")`,
		`s.herdr.SetMachineAlias(d.ID, "")`,
	} {
		if !strings.Contains(hub, want) {
			t.Errorf("hub.go missing rename contract marker %q", want)
		}
	}
	// The raw hostname field must remain the identity/reporting field.
	if !strings.Contains(hub, `Name string `+"`json:\"name\"`") {
		t.Error("hub.go Device must keep the raw Name json field")
	}

	fleet := read("internal/calico/fleet.go")
	for _, want := range []string{
		`Alias string ` + "`json:\"alias,omitempty\"`",
		"aliases     map[string]string",
		"func (h *Herdr) LoadMachineAliases(m map[string]string, save func(map[string]string))",
		"func (h *Herdr) MachineAlias(id string) string",
		"func (h *Herdr) SetMachineAlias(id, alias string)",
		`out[0].Alias = h.aliases[""]`,
		`cp.Alias = h.aliases[m.ID]`,
	} {
		if !strings.Contains(fleet, want) {
			t.Errorf("fleet.go missing alias contract marker %q", want)
		}
	}

	db := read("internal/calico/db.go")
	if !strings.Contains(db, "func loadMachineAliases(db *sql.DB, h *Herdr)") ||
		!strings.Contains(db, "machine_aliases") {
		t.Error("db.go must load/persist the machine_aliases kv key")
	}
	mainGo := read("internal/calico/main.go")
	if !strings.Contains(mainGo, "loadMachineAliases(sup.db, srv.herdr)") {
		t.Error("internal/calico/main.go must wire loadMachineAliases at startup")
	}
}

// TestWebDeviceRenameInlineContract pins the frontend half of #t16918:
//   - static markers for the unified machineDisplay resolver, the delegated
//     race-safe inline editor (trigger/form/input keys, 80ms blur commit,
//     cross-row flush, delete-row guard), both endpoints, all eight bilingual
//     keys in zh+en, and the theme-aware CSS (hover pencil, 16px iOS zoom
//     guard);
//   - a Node VM drive of the real app.js rename state machine against a mock
//     /api/devices + rename routes: browser save posts the trimmed alias and
//     refreshes to the aliased trigger with toast; hub save posts
//     {id:"",alias}; whitespace clear posts alias "" with the restored toast
//     and machineName falls back to the raw hostname; blank-without-alias and
//     Esc send no request; a 500 keeps the editor mounted/enabled with an
//     attn toast and a retry succeeds.
func TestWebDeviceRenameInlineContract(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := deviceRenameContractScript
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("device rename frontend VM contracts failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", string(out))
}

const deviceRenameContractScript = `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");
process.on("unhandledRejection", () => {});

const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ── 1. Static JS contracts ──
const jsMarkers = [
  "const machineDisplay = (m) =>",
  "function devNameCellHTML(kind, id, name, alias)",
  "async function startDevRename(key)",
  "async function commitDevRename(key, save)",
  "function cancelDevRename(key)",
  'data-dev-rename-form="${esc(key)}"',
  'data-dev-rename-input="${esc(key)}"',
  'data-dev-rename="${esc(key)}"',
  "commitDevRename(key, true)",
  'if (e.key === "Escape")',
  "cancelDevRename(key);",
  "commitDevRename(key, true); }, 80",
  "/api/machine/rename",
  "/api/devices/${encodeURIComponent(id)}/rename",
  "dev.renameClearedToast",
  "dev.renameFailed",
  "renameKey: devRename.key",
  "rk.id === b.dataset.delDev",
  "await commitDevRename(devRename.key, true)",
];
{
  const name = "web/app.js", src = appSrc;
  for (const marker of jsMarkers) {
    assert.ok(src.includes(marker), name + " missing JS marker: " + marker);
  }
}

// ── 2. Bilingual keys ──
const i18nMarkers = [
  '"dev.renameNameTitle": "点击修改显示名"',
  '"dev.renameAria": "修改显示名：{name}"',
  '"dev.renameInputAria": "自定义显示名，留空恢复默认名"',
  '"dev.renamePlaceholder": "留空使用默认名：{name}"',
  '"dev.renameRawTitle": "自定义名 · 原始名称：{name}（点击修改）"',
  '"dev.renamedToast": "显示名已更新"',
  '"dev.renameClearedToast": "已恢复默认名称"',
  '"dev.renameFailed": "改名失败，请重试"',
  '"dev.renameNameTitle": "Click to rename"',
  '"dev.renameAria": "Rename display name: {name}"',
  '"dev.renameInputAria": "Custom display name; leave empty to restore the default"',
  '"dev.renamePlaceholder": "Empty uses default: {name}"',
  '"dev.renameRawTitle": "Custom name · original name: {name} (click to edit)"',
  '"dev.renamedToast": "Display name updated"',
  '"dev.renameClearedToast": "Default name restored"',
  '"dev.renameFailed": "Rename failed, please try again"',
];
{
  const name = "web/i18n.js", src = i18nSrc;
  for (const marker of i18nMarkers) {
    assert.ok(src.includes(marker), name + " missing i18n marker: " + marker);
  }
}

// ── 3. CSS contracts ──
const cssMarkers = [
  "Device inline rename (computers + phones/browsers on #/devices)",
  ".dev-name {",
  ".dev-name:focus-visible {",
  ".dev-name-text { min-width: 0; overflow-wrap: anywhere; }",
  ".dev-name.is-aliased .dev-name-text { color: var(--fg); }",
  ".dev-rename-pencil {",
  ".dev-name:hover .dev-rename-pencil,",
  ".dev-rename-form {",
  ".dev-rename-input { font-weight: 500; height: 30px; }",
  ".dev-rename-input:disabled { opacity: .6; cursor: progress; }",
  "@media (max-width: 600px), (pointer: coarse) {",
  ".dev-rename-input { font-size: 16px; height: 34px; }",
];
{
  const name = "web/app.css", src = cssSrc;
  for (const marker of cssMarkers) {
    assert.ok(src.includes(marker), name + " missing CSS marker: " + marker);
  }
}

// ── 4. Boot the real app in a VM with a minimal DOM/fetch mock ──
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
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  const el = {
    id, tagName: "DIV", value: "", textContent: "", innerHTML: "",
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "", dataset: {}, classList: makeClassList(), children: [],
    selectedOptions: [], options: [], scrollTop: 0, scrollHeight: 800, clientHeight: 600,
    scrollWidth: 400, clientWidth: 400, offsetWidth: 160, offsetHeight: 32, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, stopImmediatePropagation() {}, composedPath: () => [el], ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) {
      if (el._qs[sel]) return el._qs[sel];
      if (sel.startsWith("#")) return getEl(sel);
      const c = makeEl(id + ":" + sel);
      el._qs[sel] = c;
      return c;
    },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    toggleAttribute(k, f) { const on = f === undefined ? !attrs.has(k) : !!f; if (on) attrs.set(k, ""); else attrs.delete(k); return on; },
    matches() { return false; },
    showPopover() {}, hidePopover() {},
    closest() { return null; }, contains() { return false; },
    _focusCount: 0,
    append() {}, remove() {}, after() {},
    focus() { el._focusCount++; }, select() {}, click() {}, scrollIntoView() {},
    showModal() { el.open = true; }, close() { el.open = false; },
    getBoundingClientRect() { return { top: 200, bottom: 236, left: 20, right: 180, width: 160, height: 36 }; },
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
for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
  const f = getEl(formSel);
  f._qs["textarea"] = getEl(inputSel);
  f._qs[".send"] = makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}

const createdEls = [];
const apiCalls = [];
const nowIso = new Date().toISOString();
const mock = {
  failRename: false,
  hub: { name: "lihuanyu-host", alias: "", home: "/home/lihuanyu", herdr: true, version: "v0.3.11", agents: ["claude"] },
  devices: [
    { id: "chrome-1", kind: "browser", name: "Mac · Chrome", alias: "", current: true, os: "", created_at: nowIso, last_seen: nowIso },
    { id: "iphone-1", kind: "browser", name: "iPhone · Safari", alias: "", current: false, os: "iOS", created_at: nowIso, last_seen: nowIso },
    { id: "fail-phone", kind: "browser", name: "Fail Phone", alias: "", current: false, os: "Android", created_at: nowIso, last_seen: nowIso },
    { id: "node-1", kind: "machine", name: "build-node-1", alias: "", online: true, os: "linux", home: "/home/alex", version: "v0.3.11", agents: ["claude"], created_at: nowIso, last_seen: nowIso },
  ],
  stateMachines: [
    { id: "", name: "lihuanyu-host", alias: "", local: true, online: true, agents: ["claude"] },
    { id: "node-1", name: "build-node-1", alias: "", local: false, online: true, agents: ["claude"] },
  ],
};

const storage = new Map();
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  activeElement: null,
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => { const el = makeEl(tag); createdEls.push(el); return el; },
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
  location: { hash: "#/calico", origin: "http://127.0.0.1:18899", href: "http://127.0.0.1:18899/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "Linux", userAgent: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/120 Safari/537.36", maxTouchPoints: 0, language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {}, readText: async () => "" } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: { closedBy: "any" } },
  HTMLElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "dev-rename-test-uuid" },
  performance: { now: () => 1000 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d && d.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async (url, init = {}) => {
    const u = String(url);
    const method = (init.method || "GET").toUpperCase();
    const body = init.body ? JSON.parse(init.body) : null;
    apiCalls.push({ url: u, method, body });
    const respond = (obj, status = 200) => ({
      ok: status >= 200 && status < 300, status, statusText: status === 200 ? "OK" : "ERR",
      headers: { get: () => null },
      text: async () => JSON.stringify(obj), json: async () => obj,
    });
    if (u === "/api/devices" && method === "GET") {
      return respond({ devices: mock.devices, hub: mock.hub, addresses: ["http://127.0.0.1:18899"], latest: "" });
    }
    if (u === "/api/state" && method === "GET") {
      // This Hub's versioned state: a new revision when its content changes.
      const sig = JSON.stringify(mock.stateMachines);
      if (sig !== mock.stateSig) { mock.stateSig = sig; mock.stateRev = (mock.stateRev || 0) + 1; }
      return respond({ ok: true, stream: "st-a", revision: mock.stateRev, machines: mock.stateMachines, agents: [], shells: [] });
    }
    if (u === "/api/pair/new" && method === "POST") {
      return respond({ code: "ABCDEFGH", expires: Date.now() + 600000, kind: body && body.kind });
    }
    let m = u.match(/^\/api\/devices\/([^/]+)\/rename$/);
    if (m && method === "POST") {
      if (mock.failRename) return respond({ error: "rename boom" }, 500);
      const id = decodeURIComponent(m[1]);
      const d = mock.devices.find((x) => x.id === id);
      if (!d) return respond({ error: "not found" }, 404);
      d.alias = body.alias || "";
      return respond({ ok: true, id: d.id, kind: d.kind, alias: d.alias });
    }
    if (u === "/api/machine/rename" && method === "POST") {
      if (mock.failRename) return respond({ error: "rename boom" }, 500);
      const id = body.id || "";
      if (id === "") {
        mock.hub.alias = body.alias || "";
        mock.stateMachines[0].alias = mock.hub.alias;
        return respond({ ok: true, id: "", alias: mock.hub.alias });
      }
      const d = mock.devices.find((x) => x.id === id && x.kind === "machine");
      if (!d) return respond({ error: "machine not found" }, 404);
      d.alias = body.alias || "";
      const sm = mock.stateMachines.find((x) => x.id === id);
      if (sm) sm.alias = d.alias;
      return respond({ ok: true, id, alias: d.alias });
    }
    return respond({ ok: true });
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__devRenameTest = { startDevRename, commitDevRename, cancelDevRename, devNameCellHTML, machineDisplay, machineName, setView: (v) => { view = v; }, getRename: () => devRename };\n})();"
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
const T = ctx.__devRenameTest;
assert.ok(T, "app must export the device-rename test hooks");
T.setView("devices");

const tick = (ms = 25) => new Promise((r) => setTimeout(r, ms));
const toastRecordsSince = (mark) => createdEls.slice(mark).filter((e) => e.dataset && typeof e.dataset.msg === "string")
  .map((e) => ({ cls: e.className || "", msg: e.dataset.msg }));
const body = getEl("#devices-body");
const mountInput = (key, value) => {
  const inp = body.querySelector(".dev-rename-input");
  inp.dataset.devRenameInput = key;
  inp.value = value;
  inp.disabled = false;
  return inp;
};
// Extract the enclosing <button> markup for a rename trigger key so assertions
// about is-aliased are scoped to that row (other rows may stay aliased).
const rowButtonHTML = (key) => {
  const marker = 'data-dev-rename="' + key + '"';
  const i = body.innerHTML.indexOf(marker);
  if (i < 0) return "";
  const start = body.innerHTML.lastIndexOf("<button", i);
  const end = body.innerHTML.indexOf("</button>", i);
  return body.innerHTML.slice(start, end + "</button>".length);
};
const renameCallsSince = (mark) => apiCalls.slice(mark).filter((c) => c.method === "POST" && c.url.indexOf("/rename") >= 0);

(async () => {
  // ── Scenario A: browser inline save → POST alias, refresh, aliased trigger + toast ──
  let mark = apiCalls.length;
  let toastMark = createdEls.length;
  await T.startDevRename("device:chrome-1");
  await tick(10);
  assert.equal(T.getRename().key, "device:chrome-1", "startDevRename enters editor for the browser row");
  assert.ok(body.innerHTML.indexOf('data-dev-rename-form="device:chrome-1"') >= 0, "browser row renders the rename form");
  assert.ok(body.innerHTML.indexOf('data-dev-rename-input="device:chrome-1"') >= 0, "browser form renders the input key");
  mountInput("device:chrome-1", "我的 Chrome");
  await T.commitDevRename("device:chrome-1", true);
  await tick(30);
  const callsA = renameCallsSince(mark);
  assert.equal(callsA.length, 1, "exactly one rename POST for browser save: " + JSON.stringify(callsA));
  assert.equal(callsA[0].url, "/api/devices/chrome-1/rename");
  assert.deepEqual(callsA[0].body, { alias: "我的 Chrome" }, "browser POST body is {alias}");
  assert.equal(mock.devices[0].alias, "我的 Chrome", "mock backend persisted browser alias");
  assert.equal(T.getRename().key, "", "editor state clears after success");
  const toastsA = toastRecordsSince(toastMark);
  assert.ok(toastsA.some((t) => t.msg === "显示名已更新" && t.cls === "toast"), "success toast: " + JSON.stringify(toastsA));
  assert.ok(body.innerHTML.indexOf('data-dev-rename="device:chrome-1"') >= 0, "browser row returns to trigger");
  assert.ok(body.innerHTML.indexOf("dev-name is-aliased") >= 0, "aliased trigger carries is-aliased class");
  assert.ok(body.innerHTML.indexOf("dev-name-text\">我的 Chrome<") >= 0, "aliased label renders the custom name");
  assert.ok(body.innerHTML.indexOf('data-dev-rename-form="device:chrome-1"') < 0, "form unmounted after save");

  // ── Scenario B: hub self rename → /api/machine/rename {id:"",alias} + resolver sync ──
  mark = apiCalls.length;
  toastMark = createdEls.length;
  await T.startDevRename("hub:");
  await tick(10);
  assert.equal(T.getRename().key, "hub:", "hub editor key is kind:id with empty id");
  assert.ok(body.innerHTML.indexOf('data-dev-rename-form="hub:"') >= 0, "hub row renders form with empty-id key");
  mountInput("hub:", "寰宇的主力机");
  await T.commitDevRename("hub:", true);
  await tick(30);
  const callsB = renameCallsSince(mark);
  assert.equal(callsB.length, 1, "one hub rename POST: " + JSON.stringify(callsB));
  assert.equal(callsB[0].url, "/api/machine/rename");
  assert.deepEqual(callsB[0].body, { id: "", alias: "寰宇的主力机" }, "hub POST body carries empty id");
  assert.equal(mock.hub.alias, "寰宇的主力机");
  assert.ok(toastRecordsSince(toastMark).some((t) => t.msg === "显示名已更新"), "hub success toast");
  assert.equal(T.machineName(""), "寰宇的主力机", "machineName prefers the hub alias after /api/state sync");
  assert.ok(body.innerHTML.indexOf("dev-name-text\">寰宇的主力机<") >= 0, "hub row shows alias after refresh");

  // ── Scenario C: whitespace clear of the hub alias → alias "" + restored default ──
  mark = apiCalls.length;
  toastMark = createdEls.length;
  await T.startDevRename("hub:");
  await tick(10);
  mountInput("hub:", "   ");
  await T.commitDevRename("hub:", true);
  await tick(30);
  const callsC = renameCallsSince(mark);
  assert.equal(callsC.length, 1, "clear still issues a rename POST: " + JSON.stringify(callsC));
  assert.deepEqual(callsC[0].body, { id: "", alias: "" }, "clear posts empty alias");
  assert.equal(mock.hub.alias, "");
  assert.ok(toastRecordsSince(toastMark).some((t) => t.msg === "已恢复默认名称"), "clear toast uses restored-default copy");
  assert.equal(T.machineName(""), "lihuanyu-host", "machineName falls back to raw hostname after clear");
  assert.ok(body.innerHTML.indexOf("dev-name-text\">lihuanyu-host<") >= 0, "hub row restores raw hostname label");
  const hubBtnAfterClear = rowButtonHTML("hub:");
  assert.ok(hubBtnAfterClear.indexOf('data-dev-rename="hub:"') >= 0, "hub trigger restored after clear");
  assert.ok(hubBtnAfterClear.indexOf("dev-name is-aliased") < 0, "hub trigger loses is-aliased after clear: " + hubBtnAfterClear);

  // ── Scenario D: blank input on a row without alias → cancel, no request, no toast ──
  mark = apiCalls.length;
  toastMark = createdEls.length;
  await T.startDevRename("device:iphone-1");
  await tick(10);
  mountInput("device:iphone-1", "   ");
  await T.commitDevRename("device:iphone-1", true);
  await tick(30);
  assert.equal(renameCallsSince(mark).length, 0, "blank on unaliased row must not POST");
  assert.equal(toastRecordsSince(toastMark).length, 0, "blank-no-alias shows no toast");
  assert.equal(T.getRename().key, "", "editor closes for blank-no-alias");
  assert.ok(body.innerHTML.indexOf('data-dev-rename="device:iphone-1"') >= 0, "iphone trigger restored");

  // ── Scenario E: real delegated Escape keydown → cancel without a request ──
  mark = apiCalls.length;
  toastMark = createdEls.length;
  await T.startDevRename("machine:node-1");
  await tick(10);
  mountInput("machine:node-1", "不该保存");
  const escInput = makeEl("esc-input");
  escInput.dataset.devRenameInput = "machine:node-1";
  escInput.closest = (sel) => (sel === ".dev-rename-input" ? escInput : null);
  body.dispatch("keydown", { key: "Escape", target: escInput });
  await tick(30);
  assert.equal(renameCallsSince(mark).length, 0, "Esc must not POST a rename");
  assert.equal(toastRecordsSince(toastMark).length, 0, "Esc shows no toast");
  assert.equal(T.getRename().key, "", "Esc clears rename state");
  assert.ok(body.innerHTML.indexOf('data-dev-rename="machine:node-1"') >= 0, "node trigger restored after Esc");

  // The save=false branch of the state machine cancels identically (defensive
  // entry point used by programmatic callers).
  await T.startDevRename("machine:node-1");
  await tick(10);
  mountInput("machine:node-1", "也不该保存");
  await T.commitDevRename("machine:node-1", false);
  await tick(30);
  assert.equal(renameCallsSince(mark).length, 0, "save=false must not POST a rename");
  assert.equal(T.getRename().key, "", "save=false clears rename state");

  // ── Scenario F: 500 failure keeps the editor mounted/enabled + attn toast; retry succeeds ──
  mock.failRename = true;
  mark = apiCalls.length;
  toastMark = createdEls.length;
  await T.startDevRename("device:fail-phone");
  await tick(10);
  const failInput = mountInput("device:fail-phone", "会失败的名字");
  await T.commitDevRename("device:fail-phone", true);
  await tick(30);
  const callsF = renameCallsSince(mark);
  assert.equal(callsF.length, 1, "failed attempt posted exactly one rename: " + JSON.stringify(callsF));
  assert.equal(callsF[0].body.alias, "会失败的名字", "failed attempt posted the typed alias");
  assert.equal(T.getRename().key, "device:fail-phone", "editor stays open after failure");
  assert.equal(failInput.disabled, false, "input re-enabled in place after failure");
  const toastsF = toastRecordsSince(toastMark);
  assert.ok(toastsF.some((t) => t.cls.indexOf("attn") >= 0 && t.msg === "rename boom"), "attn error toast: " + JSON.stringify(toastsF));

  mock.failRename = false;
  failInput.value = "重试成功";
  await T.commitDevRename("device:fail-phone", true);
  await tick(30);
  assert.equal(T.getRename().key, "", "retry success clears editor");
  assert.equal(mock.devices.find((d) => d.id === "fail-phone").alias, "重试成功", "retry persisted");
  assert.ok(toastRecordsSince(toastMark).some((t) => t.msg === "显示名已更新"), "retry success toast");

  // ── Scenario G: pure resolver semantics ──
  assert.equal(T.machineDisplay({ alias: "  别名  ", name: "raw-host" }), "别名", "alias is trimmed");
  assert.equal(T.machineDisplay({ alias: "", name: "raw-host" }), "raw-host", "empty alias falls back to name");
  assert.equal(T.machineDisplay({ alias: "   ", name: "raw-host" }), "raw-host", "whitespace alias falls back to name");
  assert.equal(T.machineName("no-such-machine"), "no-such-machine", "unknown id falls back to the id itself");

  console.log("OK: t16918 device rename inline contract + VM state machine passed");
})().catch((e) => { console.error(e); process.exit(1); });
`
