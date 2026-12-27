package calico

import (
	"path/filepath"
	"testing"
)

// TestDevicesComputersCardUIContracts locks in the tight Computers card layout
// on #/devices in web/:
//   - Title row carries only status dot (first-line aligned), machine name + muted
//     pencil, borderless soft-fill hub micro-badge, and right-aligned status/remove
//     (no offline timestamp or green "up to date" clutter in the title row).
//   - Installed engines render as a compact single row with CSS ::after separators
//     (eliminating dangling trailing ·), width-aware +N overflow folding with
//     in-place expand/collapse, and clean single-line display on wide desktop.
//   - Empty or default home directories (~, ~/, /home/<u>, /Users/<u>) are omitted
//     from the secondary metadata row so rows read cleanly (e.g. dev-xxx · 已是最新),
//     while non-default paths still render in monospace.
//   - Version + interactive update-check status stay calm neutral monochrome.
func TestDevicesComputersCardUIContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
(async () => {
  const fs = require("fs");
  const vm = require("vm");
  const assert = require("assert");

  const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
  const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
  const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

  // ── A. CSS & JS structural tokens in web/ ─────────────
  {
    const label = "web/app.css", css = cssSrc;
    for (const token of [
      ".dev-computers-card {",
      "container: dev-computers / inline-size;",
      ".dev-comp {",
      ".dev-comp-indicator {",
      ".dev-comp-head {",
      ".dev-hub-badge {",
      "border: 0;",
      ".dev-comp-right {",
      ".dev-comp-remove {",
      ".dev-comp-agents {",
      "flex-wrap: nowrap;",
      ".dev-comp-agents.is-expanded {",
      ".dev-agent-unit::after {",
      ".dev-agent-unit.is-folded-last::after {",
      ".dev-agent-unit.is-line-end::after {",
      ".dev-agent-name {",
      ".dev-agents-more {",
      ".dev-agents-more.is-collapse {",
      ".dev-comp-meta {",
      ".dev-meta-unit.is-line-end > .dev-meta-sep {",
      "@container dev-computers (inline-size < 420px) {",
    ]) {
      assert.equal(css.includes(token), true, label + " missing CSS token: " + token);
    }
    // Latest status must stay neutral monochrome (no green var(--ok) clash with online dot).
    const latestIdx = css.indexOf(".ver-recheck.is-latest .ver-state {");
    assert.equal(latestIdx >= 0, true, label + " missing .ver-recheck.is-latest .ver-state rule");
    const latestBlk = css.slice(latestIdx, css.indexOf("}", latestIdx) + 1);
    assert.equal(latestBlk.includes("--ok"), false, label + " .ver-recheck.is-latest .ver-state must not use green --ok");
  }

  {
    const label = "web/app.js", src = appSrc;
    for (const token of [
      'class="card dev-computers-card"',
      'class="rows dev-comp-list" role="list"',
      'class="dev-hub-badge">hub</span>',
      'class="dev-comp-remove"',
      'class="dev-comp-agents"',
      'class="dev-agents-more"',
      'class="dev-comp-meta"',
      "function devHomeDisplay(home)",
      "function layoutDevAgentsRow(row)",
      "function toggleDevAgents(btn)",
      "data-dev-agents-toggle",
    ]) {
      assert.equal(src.includes(token), true, label + " missing markup/logic token: " + token);
    }
  }

  // ── B. Rendered DOM contract in real app.js (zh & en, online/offline, dirs) ──
  const storage = new Map();
  const els = new Map();
  function mkEl(tag, id) {
    const attrs = new Map();
    const classes = new Set();
    const listeners = new Map();
    let _innerHTML = "";
    let _textContent = "";
    let _hidden = false;
    const el = {
      tagName: String(tag || "DIV").toUpperCase(),
      id: id || "",
      title: "",
      dataset: {},
      style: {},
      clientWidth: 0,
      clientHeight: 600,
      scrollHeight: 600,
      scrollTop: 0,
      offsetTop: 0,
      disabled: false,
      get hidden() { return _hidden; },
      set hidden(v) { _hidden = Boolean(v); },
      get className() { return [...classes].join(" "); },
      set className(v) {
        classes.clear();
        for (const c of String(v || "").split(/\s+/).filter(Boolean)) classes.add(c);
      },
      classList: {
        add: (...cs) => cs.forEach((c) => classes.add(c)),
        remove: (...cs) => cs.forEach((c) => classes.delete(c)),
        toggle: (c, f) => { if (f === undefined) { if (classes.has(c)) classes.delete(c); else classes.add(c); } else if (f) classes.add(c); else classes.delete(c); },
        contains: (c) => classes.has(c),
      },
      get textContent() { return _textContent; },
      set textContent(v) { _textContent = String(v ?? ""); },
      get innerHTML() { return _innerHTML; },
      set innerHTML(v) { _innerHTML = String(v ?? ""); },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(type, fn) {
        if (!listeners.has(type)) listeners.set(type, []);
        listeners.get(type).push(fn);
      },
      removeEventListener() {},
      dispatch(type, ev) {
        for (const fn of listeners.get(type) || []) fn(ev);
      },
      append() {}, remove() {}, after() {}, click() {}, focus() {}, blur() {},
      contains() { return false; },
      closest() { return null; },
      getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
      querySelector(sel) {
        if (!el._qs) el._qs = {};
        if (!el._qs[sel]) el._qs[sel] = mkEl("div", "");
        return el._qs[sel];
      },
      querySelectorAll() { return []; },
    };
    Object.defineProperty(el, "parentNode", { value: null, enumerable: false, configurable: true, writable: true });
    Object.defineProperty(el, "parentElement", { value: null, enumerable: false, configurable: true, writable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + el.tagName + ">", enumerable: false, configurable: true });
    return el;
  }
  const getEl = (sel) => {
    const k = String(sel).replace(/^#/, "");
    if (!els.has(k)) {
      const e = mkEl(k === "update-all-btn" ? "button" : "div", k);
      if (k === "login" || k === "update-all-btn") e.hidden = true;
      els.set(k, e);
    }
    return els.get(k);
  };

  const i18nWin = {
    navigator: { language: "zh-CN", languages: ["zh-CN"] },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    document: { documentElement: { lang: "zh-CN", dataset: {}, setAttribute() {}, getAttribute() { return null; } }, title: "Calico", querySelectorAll: () => [], querySelector: () => null, getElementById: () => null },
    addEventListener() {}, dispatchEvent() {},
    console, Math, Date, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error,
    Intl: { DateTimeFormat: function () { return { resolvedOptions: () => ({ locale: "zh-CN" }) }; } },
  };
  i18nWin.window = i18nWin; i18nWin.globalThis = i18nWin;
  vm.runInNewContext(i18nSrc, i18nWin, { filename: "web/i18n.js" });

  // Verify bilingual i18n keys exist for engine +N / collapse controls.
  for (const k of [
    "dev.agentsMoreAria",
    "dev.agentsMoreTip",
    "dev.agentsCollapse",
    "dev.agentsCollapseAria",
    "dev.agentsListSep",
  ]) {
    assert.equal(Object.prototype.hasOwnProperty.call(i18nWin.CalicoI18n.D.zh, k), true, "missing zh i18n key: " + k);
    assert.equal(Object.prototype.hasOwnProperty.call(i18nWin.CalicoI18n.D.en, k), true, "missing en i18n key: " + k);
  }

  const nowIso = new Date().toISOString();
  const payload = {
    hub: { name: "devbox", alias: "devbox", home: "/home/u", herdr: true, version: "v0.4.3", agents: ["claude", "codex", "agy", "doubao", "pi", "omp"] },
    devices: [
      { id: "m1", kind: "machine", name: "mac", alias: "", os: "darwin/arm64", online: false, home: "/Users/u", version: "v0.4.3", agents: ["claude"], last_seen: nowIso },
      { id: "m2", kind: "machine", name: "linux-box", alias: "", os: "linux/amd64", online: true, home: "/home/u/work/calico", version: "v0.4.3", agents: ["codex"], last_seen: nowIso },
      { id: "m3", kind: "machine", name: "srv-node", alias: "", os: "linux/amd64", online: true, home: "/opt/calico/", version: "v0.4.3", agents: ["claude", "codex"], last_seen: nowIso },
      { id: "m4", kind: "machine", name: "empty-home", alias: "", os: "linux/amd64", online: true, home: "", version: "v0.4.3", agents: ["codex"], last_seen: nowIso },
    ],
    addresses: ["http://127.0.0.1:7788"],
    latest: "v0.4.3",
  };

  const doc = {
    documentElement: mkEl("html", ""), body: mkEl("body", ""), title: "Calico", visibilityState: "visible", hidden: false,
    hasFocus: () => true, activeElement: null,
    getElementById: (id) => getEl(id),
    querySelector: (s) => (s === "dialog[open]" ? null : getEl(s)),
    querySelectorAll: () => [],
    createElement: (tag) => mkEl(tag, ""),
    addEventListener() {}, removeEventListener() {},
  };
  doc.documentElement.lang = "zh-CN";
  doc.documentElement.style.setProperty = () => {};

  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error, Promise, Proxy,
    URL, URLSearchParams, encodeURIComponent, decodeURIComponent, queueMicrotask,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
    performance: { now: () => Date.now() },
    navigator: { platform: "Linux", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    isSecureContext: false, innerWidth: 390, innerHeight: 844,
    visualViewport: { height: 844, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, atob, AbortController,
    crypto: { randomUUID: () => "card-ui-uuid" },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d && d.detail; } },
    location: { origin: "http://127.0.0.1:7788", host: "127.0.0.1:7788", href: "http://127.0.0.1:7788/#/devices", search: "", protocol: "http:", hash: "#/devices", pathname: "/", reload() {} },
    history: { state: null, replaceState() {}, pushState() {}, back() {} },
    document: doc,
    CalicoI18n: i18nWin.CalicoI18n,
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "", columnGap: "5px" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async (url) => {
      const u = String(url);
      let body = {};
      if (u.startsWith("/api/devices")) body = payload;
      else if (u.startsWith("/api/version")) body = { version: "v0.4.3", latest: "v0.4.3", outdated: null, machines: [], check_status: "ok" };
      else if (u.startsWith("/api/pair/new")) body = { code: "PAIR0001", expires: new Date(Date.now() + 600000).toISOString(), kind: "browser" };
      else if (u.startsWith("/api/pair/status")) body = { code: "PAIR0001", kind: "browser", state: "active", expires: new Date(Date.now() + 600000).toISOString() };
      return { ok: true, status: 200, headers: { get: () => null }, text: async () => JSON.stringify(body), json: async () => body };
    },
  };
  ctx.window = ctx; ctx.globalThis = ctx;

  const marker = "  boot();\n})();";
  const instrumented = appSrc.replace(
    marker,
    "  globalThis.__test = { setView: (v) => { view = v; }, loadDevices, devHomeDisplay, layoutDevAgentsRow, layoutDevMetaRow, toggleDevAgents, devAgentsExpanded };\n})();"
  );
  vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });

  // ── C. devHomeDisplay unit checks (default ~ / empty hidden, non-default kept) ──
  const { devHomeDisplay, layoutDevAgentsRow, layoutDevMetaRow, toggleDevAgents } = ctx.__test;
  assert.equal(devHomeDisplay(""), "", "empty home hidden");
  assert.equal(devHomeDisplay("   "), "", "whitespace home hidden");
  assert.equal(devHomeDisplay("~"), "", "literal ~ hidden");
  assert.equal(devHomeDisplay("~/"), "", "trailing-slash ~/ hidden");
  assert.equal(devHomeDisplay("/home/alice"), "", "/home/<user> resolves to ~ and is hidden");
  assert.equal(devHomeDisplay("/home/alice/"), "", "/home/<user>/ resolves to ~ and is hidden");
  assert.equal(devHomeDisplay("/Users/alice"), "", "/Users/<user> resolves to ~ and is hidden");
  assert.equal(devHomeDisplay("/Users/alice/"), "", "/Users/<user>/ resolves to ~ and is hidden");
  assert.equal(devHomeDisplay("/home/alice/work/app"), "~/work/app", "subpath under home shown as ~/...");
  assert.equal(devHomeDisplay("/opt/calico/"), "/opt/calico", "non-home path shown without trailing slash");
  assert.equal(devHomeDisplay("/"), "/", "root path / preserved");

  ctx.__test.setView("devices");
  await ctx.__test.loadDevices();

  const html = getEl("#devices-body").innerHTML;
  const compStart = html.indexOf('<div class="card dev-computers-card">');
  const compEnd = html.indexOf("</ul></div>", compStart);
  assert.equal(compStart >= 0 && compEnd > compStart, true, "Computers card wrapper must render");
  const cardHtml = html.slice(compStart, compEnd + 11);

  // 1) No orphaned .text.mono ~ line inside Computers card.
  assert.equal(cardHtml.includes('class="text mono"'), false, "Computers card must not render orphaned .text.mono ~ row");

  // 2) Hub title row contains name + borderless hub badge + right-side Online, and NOT version/status.
  const hubHeadMatch = cardHtml.match(/<div class="dev-comp-head">([\s\S]*?)<\/div>\s*<div class="dev-comp-agents"/);
  assert.equal(Boolean(hubHeadMatch), true, "Hub row renders dev-comp-head followed by dev-comp-agents");
  const hubHead = hubHeadMatch[1];
  assert.equal(hubHead.includes('class="dev-hub-badge">hub</span>'), true, "Hub title row includes borderless hub micro-badge");
  assert.equal(hubHead.includes("data-ver-recheck"), false, "Hub version/status must live in metadata row, not title row");
  assert.equal(hubHead.includes('class="dev-comp-state is-online">在线</span>'), true, "Hub title row right side shows 在线");

  // 3) Engines render as atomic spans with NO DOM dev-meta-sep inside dev-comp-agents,
  //    plus an inline +N toggle button when >1 engine exists.
  const hubAgentsMatch = cardHtml.match(/<div class="dev-comp-agents"[^>]*>([\s\S]*?)<\/div>/);
  assert.equal(Boolean(hubAgentsMatch), true, "Hub renders dev-comp-agents container");
  assert.equal(hubAgentsMatch[1].includes('<span class="dev-agent-name">Oh My Pi</span>'), true, "Multi-word engine name rendered as atomic span");
  assert.equal(hubAgentsMatch[1].includes("dev-meta-sep"), false, "Engines row must not inject DOM dev-meta-sep nodes (eliminates dangling ·)");
  assert.equal(hubAgentsMatch[1].includes('class="dev-agents-more" data-dev-agents-toggle="hub"'), true, "Multi-engine row includes hidden +N toggle button");

  // 4) Hub metadata row omits default ~ and keeps clickable version/status cleanly.
  const hubMetaMatch = cardHtml.match(/<div class="dev-comp-meta">([\s\S]*?)<\/div>/);
  assert.equal(Boolean(hubMetaMatch), true, "Hub renders cohesive dev-comp-meta row");
  assert.equal(hubMetaMatch[1].includes('>~</span>'), false, "Hub metadata must hide default ~ directory");
  assert.equal(hubMetaMatch[1].includes('class="dev-meta-code is-path"'), false, "Hub metadata with default home must not render path span");
  assert.equal(hubMetaMatch[1].includes("data-ver-recheck"), true, "Hub metadata includes clickable version/status button");

  // 5) Offline remote machine with /Users/u omits default ~ while keeping aligned 离线 + 移除 and darwin/arm64 / v0.4.3 / 上次 ...
  assert.equal(cardHtml.includes('<li class="dev-comp is-offline">'), true, "Offline machine carries is-offline class");
  assert.equal(cardHtml.includes('<span class="dev-comp-state is-offline">离线</span><span class="dev-comp-sep" aria-hidden="true"></span><button type="button" class="dev-comp-remove" data-del-dev="m1" data-name="mac" aria-label="移除 mac">移除</button>'), true, "Offline machine places 离线 + hairline + restrained 移除 on right");
  assert.equal(cardHtml.includes("离线 · 上次"), false, "Offline title row must not cram 离线 · 上次 inline");
  assert.equal(cardHtml.includes('>~</span>'), false, "Default ~ must not appear anywhere in Computers card metadata");
  assert.equal(cardHtml.includes('>darwin/arm64</span>'), true, "Remote metadata includes platform");
  assert.equal(cardHtml.includes('<span class="dev-meta-time">上次 '), true, "Offline metadata includes last-seen time");

  // 6) Non-default directories render cleanly in metadata row; empty home stays hidden.
  assert.equal(cardHtml.includes('<span class="dev-meta-code is-path">~/work/calico</span>'), true, "Non-default subpath under home renders in metadata");
  assert.equal(cardHtml.includes('<span class="dev-meta-code is-path">/opt/calico</span>'), true, "Non-default absolute path renders in metadata");
  const emptyRowStart = cardHtml.indexOf('data-del-dev="m4"');
  assert.equal(emptyRowStart >= 0, true, "Empty-home machine renders");
  const emptyRowEnd = cardHtml.indexOf("</li>", emptyRowStart);
  const emptyRowHtml = cardHtml.slice(emptyRowStart, emptyRowEnd);
  assert.equal(emptyRowHtml.includes('class="dev-meta-code is-path"'), false, "Empty home does not render path span");
  assert.equal(emptyRowHtml.includes('class="dev-agents-more"'), false, "Single-engine machine omits +N toggle button");

  // 7) Online remote machine shows 在线 + 移除 on right.
  assert.equal(cardHtml.includes('<span class="dev-comp-state is-online">在线</span><span class="dev-comp-sep" aria-hidden="true"></span><button type="button" class="dev-comp-remove" data-del-dev="m2" data-name="linux-box" aria-label="移除 linux-box">移除</button>'), true, "Online remote machine places 在线 + restrained 移除 on right");

  // ── D. Engine single-line / width-aware +N folding & expand/collapse ─────
  function makeAgentsRowFixture(key, specs, availWidth) {
    let curAvail = availWidth;
    const row = mkEl("div", "");
    row.className = "dev-comp-agents";
    row.dataset.devAgentsKey = key;

    const units = specs.map((sp, idx) => {
      const u = mkEl("span", "");
      u.className = "dev-agent-unit";
      const nameEl = mkEl("span", "");
      nameEl.className = "dev-agent-name";
      nameEl.textContent = sp.label;
      nameEl.getBoundingClientRect = () => ({ top: 0, left: 0, right: sp.nameW, bottom: 18, width: sp.nameW, height: 18 });
      u.textContent = sp.label;
      u.querySelector = (sel) => (sel === ".dev-agent-name" ? nameEl : null);
      u.getBoundingClientRect = () => {
        const expanded = row.classList.contains("is-expanded");
        const top = expanded && sp.wrappedTop != null ? sp.wrappedTop : 0;
        const hasSep = idx < specs.length - 1 && !u.classList.contains("is-folded-last");
        const w = sp.nameW + (hasSep ? 10 : 0);
        return { top, left: 0, right: w, bottom: top + 18, width: w, height: 18 };
      };
      u.parentNode = row;
      return u;
    });

    const btn = mkEl("button", "");
    btn.className = "dev-agents-more";
    btn.dataset.devAgentsToggle = key;
    btn.hidden = true;
    btn.getBoundingClientRect = () => ({ top: 0, left: 0, right: 26, bottom: 18, width: 26, height: 18 });
    btn.closest = (sel) => (sel === ".dev-comp-agents" ? row : (sel === "button" ? btn : null));
    btn.parentNode = row;

    Object.defineProperty(row, "clientWidth", {
      get: () => curAvail,
      set: (v) => { curAvail = v; },
      configurable: true,
    });
    row.getBoundingClientRect = () => ({ top: 0, left: 0, right: curAvail, bottom: 18, width: curAvail, height: 18 });
    row.querySelectorAll = (sel) => (sel === ".dev-agent-unit" ? units : []);
    row.querySelector = (sel) => (sel === ".dev-agents-more" ? btn : null);

    return { row, units, btn, setAvail: (w) => { curAvail = w; } };
  }

  const sixEngines = [
    { label: "Claude Code", nameW: 68, wrappedTop: 0 },
    { label: "Codex", nameW: 36, wrappedTop: 0 },
    { label: "Antigravity", nameW: 62, wrappedTop: 0 },
    { label: "Doubao", nameW: 44, wrappedTop: 20 },
    { label: "Pi", nameW: 14, wrappedTop: 20 },
    { label: "Oh My Pi", nameW: 54, wrappedTop: 20 },
  ];

  // D1. Wide desktop (avail=560): all 6 engines fit on one single line, +N hidden.
  const fx = makeAgentsRowFixture("hub", sixEngines, 560);
  layoutDevAgentsRow(fx.row);
  assert.equal(fx.units.every((u) => u.hidden === false), true, "Wide desktop keeps all 6 engines visible");
  assert.equal(fx.btn.hidden, true, "Wide desktop hides +N toggle");
  assert.equal(fx.row.classList.contains("is-expanded"), false, "Wide desktop stays single-line");
  assert.equal(fx.units.some((u) => u.classList.contains("is-folded-last") || u.classList.contains("is-line-end")), false, "Wide desktop needs no fold or line-end markers");

  // D2. Narrow mobile (avail=260): fits 3 engines (78+46+62+15+26=227 <= 260; 4th would be 286 > 260) + "+3".
  fx.setAvail(260);
  layoutDevAgentsRow(fx.row);
  assert.equal(fx.units[0].hidden, false, "Engine 0 visible on 260px");
  assert.equal(fx.units[1].hidden, false, "Engine 1 visible on 260px");
  assert.equal(fx.units[2].hidden, false, "Engine 2 visible on 260px");
  assert.equal(fx.units[3].hidden, true, "Engine 3 folded on 260px");
  assert.equal(fx.units[4].hidden, true, "Engine 4 folded on 260px");
  assert.equal(fx.units[5].hidden, true, "Engine 5 folded on 260px");
  assert.equal(fx.units[2].classList.contains("is-folded-last"), true, "Last visible folded item suppresses trailing ·");
  assert.equal(fx.units[0].classList.contains("is-folded-last"), false, "Earlier visible items keep · separator");
  assert.equal(fx.units[1].classList.contains("is-folded-last"), false, "Earlier visible items keep · separator");
  assert.equal(fx.btn.hidden, false, "Narrow mobile shows +N toggle");
  assert.equal(fx.btn.textContent, "+3", "Toggle label shows exact remaining count +3");
  assert.equal(fx.btn.getAttribute("aria-expanded"), "false", "Collapsed toggle sets aria-expanded=false");
  assert.equal(fx.btn.getAttribute("aria-label"), "展开其余 3 个引擎", "Collapsed toggle sets accessible zh label");
  assert.equal(fx.btn.title.includes("Doubao") && fx.btn.title.includes("Oh My Pi"), true, "Collapsed toggle title lists hidden engines");

  // D3. Click +3 via delegated #devices-body click handler: expands in-place, hides wrapped line-1 trailing ·.
  getEl("#devices-body").dispatch("click", { target: fx.btn });
  assert.equal(fx.row.classList.contains("is-expanded"), true, "Clicking +3 expands row in-place");
  assert.equal(fx.units.every((u) => u.hidden === false), true, "Expanded row reveals all 6 engines");
  assert.equal(fx.units[2].classList.contains("is-folded-last"), false, "Expanded row clears is-folded-last");
  assert.equal(fx.units[2].classList.contains("is-line-end"), true, "Expanded row hides dangling · at end of line 1");
  assert.equal(fx.units[0].classList.contains("is-line-end"), false, "Mid-line engine keeps ·");
  assert.equal(fx.units[3].classList.contains("is-line-end"), false, "Line 2 engines keep ·");
  assert.equal(fx.btn.hidden, false, "Expanded row keeps collapse control visible");
  assert.equal(fx.btn.classList.contains("is-collapse"), true, "Expanded control carries is-collapse modifier");
  assert.equal(fx.btn.textContent, "收起", "Expanded control shows 收起");
  assert.equal(fx.btn.getAttribute("aria-expanded"), "true", "Expanded control sets aria-expanded=true");

  // D4. Click 收起 again: collapses cleanly back to single line +3.
  getEl("#devices-body").dispatch("click", { target: fx.btn });
  assert.equal(fx.row.classList.contains("is-expanded"), false, "Clicking 收起 collapses back to single line");
  assert.equal(fx.units[2].hidden, false, "Collapsed back keeps first 3 visible");
  assert.equal(fx.units[3].hidden, true, "Collapsed back hides remaining 3");
  assert.equal(fx.units[2].classList.contains("is-folded-last"), true, "Collapsed back restores is-folded-last");
  assert.equal(fx.units[2].classList.contains("is-line-end"), false, "Collapsed back clears is-line-end");
  assert.equal(fx.btn.textContent, "+3", "Collapsed back restores +3 text");
  assert.equal(fx.btn.getAttribute("aria-expanded"), "false", "Collapsed back restores aria-expanded=false");

  // D5. Widening to desktop while expanded resets to full clean single line without toggle.
  toggleDevAgents(fx.btn);
  assert.equal(fx.row.classList.contains("is-expanded"), true, "Re-expanded before resize");
  fx.setAvail(560);
  layoutDevAgentsRow(fx.row);
  assert.equal(fx.row.classList.contains("is-expanded"), false, "Widening clears expanded state when full list fits");
  assert.equal(fx.btn.hidden, true, "Widening hides toggle when full list fits");
  assert.equal(fx.units.every((u) => u.hidden === false), true, "Widening keeps all engines visible");

  // D6. Ultra-narrow viewport (avail=80): clamps first engine safely alongside +5.
  fx.setAvail(80);
  layoutDevAgentsRow(fx.row);
  assert.equal(fx.units[0].hidden, false, "Ultra-narrow still keeps first engine");
  assert.equal(fx.units[0].classList.contains("is-clamped"), true, "Ultra-narrow clamps first engine to prevent overflow");
  assert.equal(fx.units[1].hidden, true, "Ultra-narrow folds remaining 5 engines");
  assert.equal(fx.btn.textContent, "+5", "Ultra-narrow shows +5");

  // D7. Wrapped metadata row suppresses dangling separator at line wrap.
  const metaRow = mkEl("div", "");
  const m0 = mkEl("span", ""); m0.getBoundingClientRect = () => ({ top: 0, width: 140, height: 18, left: 0, right: 140, bottom: 18 });
  const m1 = mkEl("span", ""); m1.getBoundingClientRect = () => ({ top: 0, width: 80, height: 18, left: 145, right: 225, bottom: 18 });
  const m2 = mkEl("span", ""); m2.getBoundingClientRect = () => ({ top: 20, width: 90, height: 18, left: 0, right: 90, bottom: 38 });
  metaRow.querySelectorAll = (sel) => (sel === ".dev-meta-unit" ? [m0, m1, m2] : []);
  layoutDevMetaRow(metaRow);
  assert.equal(m0.classList.contains("is-line-end"), false, "Meta item 0 stays mid-line");
  assert.equal(m1.classList.contains("is-line-end"), true, "Meta item 1 suppresses trailing · at wrap");
  assert.equal(m2.classList.contains("is-line-end"), false, "Final meta item has no trailing ·");

  console.log("ALL_DEVICES_CARD_UI_CONTRACTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("devices computers card UI contract test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}

// TestDevicesOtherHubsCardUIContracts locks in the minimalist Other hubs card
// on #/devices in web/:
//   - Collapsed by default with a restrained borderless "+ 添加" button on the
//     right of the card header (matching Computers card 1px zero-shadow style).
//   - Empty state renders only a single concise description line (no multi-line
//     manual, no stray middle divider, no permanent form/heavy black button, no
//     persistent v0.2.4 footnote).
//   - Clicking "+ 添加" expands the compact form in-place with zero-truncation
//     zh/en placeholders and restrained Add/Cancel buttons; Cancel, Escape, and
//     successful submit auto-collapse back to the clean state.
//   - Populated external hubs render in the same clean row structure as the
//     Computers card (first-line anchored dot, name, right-aligned status +
//     hairline + borderless Remove, monospace URL in metadata row).
func TestDevicesOtherHubsCardUIContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
(async () => {
  const fs = require("fs");
  const vm = require("vm");
  const assert = require("assert");

  const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
  const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
  const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

  // ── A. Static CSS & JS contract tokens in web/ ────────
  {
    const label = "web/app.css", css = cssSrc;
    for (const token of [
      ".dev-hubs-card {",
      "container: dev-hubs / inline-size;",
      ".dev-hub-add-btn {",
      ".dev-hub-add-ico {",
      ".dev-hubs-empty {",
      ".dev-hub-name {",
      ".dev-hub-list:not(:empty) + .hub-add {",
      ".hub-add-link {",
      ".hub-add-name {",
      ".hub-add-acts {",
      ".dev-hub-cancel {",
      ".dev-hub-submit {",
      "@container dev-hubs (inline-size < 520px) {",
      "@container dev-hubs (inline-size < 420px) {",
    ]) {
      assert.equal(css.includes(token), true, label + " missing CSS token: " + token);
    }
    const hubAddIdx = css.indexOf(".hub-add {");
    assert.equal(hubAddIdx >= 0, true, label + " missing .hub-add rule");
    const hubAddBlk = css.slice(hubAddIdx, css.indexOf("}", hubAddIdx) + 1);
    assert.equal(hubAddBlk.includes("border-top: 0;"), true, label + " .hub-add must not draw a permanent top divider when list is empty");

    const addBtnIdx = css.indexOf(".dev-hub-add-btn {");
    const addBtnBlk = css.slice(addBtnIdx, css.indexOf("}", addBtnIdx) + 1);
    assert.equal(addBtnBlk.includes("border: 0;"), true, label + " .dev-hub-add-btn must be borderless");

    const subIdx = css.indexOf(".dev-hub-submit {");
    const subBlk = css.slice(subIdx, css.indexOf("}", subIdx) + 1);
    assert.equal(subBlk.includes("var(--accent)"), false, label + " .dev-hub-submit must stay restrained instead of solid --accent black fill");
  }

  {
    const label = "web/app.js", src = appSrc;
    for (const token of [
      'class="card dev-hubs-card"',
      "data-hub-add-toggle",
      "data-hub-add-cancel",
      'class="dev-hubs-empty"',
      'class="dev-hub-cancel"',
      'class="dev-hub-submit"',
      "function setHubAddOpen(",
    ]) {
      assert.equal(src.includes(token), true, label + " missing markup/logic token: " + token);
    }
    assert.equal(src.includes("dev.addHubVerHint"), false, label + " must not reference removed persistent dev.addHubVerHint");
  }

  // ── B. Bilingual i18n copy & zero-truncation contracts ───────────────────
  const storage = new Map();
  const i18nWin = {
    navigator: { language: "zh-CN", languages: ["zh-CN"] },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    document: { documentElement: { lang: "zh-CN", dataset: {}, setAttribute() {}, getAttribute() { return null; } }, title: "Calico", querySelectorAll: () => [], querySelector: () => null, getElementById: () => null },
    addEventListener() {}, dispatchEvent() {},
    console, Math, Date, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error,
    Intl: { DateTimeFormat: function () { return { resolvedOptions: () => ({ locale: "zh-CN" }) }; } },
  };
  i18nWin.window = i18nWin; i18nWin.globalThis = i18nWin;
  vm.runInNewContext(i18nSrc, i18nWin, { filename: "web/i18n.js" });

  const { zh, en } = i18nWin.CalicoI18n.D;
  for (const k of [
    "dev.otherHubsTitle",
    "dev.otherHubsDesc",
    "dev.addHubOpenAria",
    "dev.addHubLinkLabel",
    "dev.addHubLinkPh",
    "dev.addHubNameLabel",
    "dev.addHubNamePh",
    "dev.errOldHub",
    "dev.errCantReach",
  ]) {
    assert.equal(Object.prototype.hasOwnProperty.call(zh, k), true, "missing zh i18n key: " + k);
    assert.equal(Object.prototype.hasOwnProperty.call(en, k), true, "missing en i18n key: " + k);
  }
  assert.equal(Object.prototype.hasOwnProperty.call(zh, "dev.addHubVerHint"), false, "removed zh dev.addHubVerHint must stay deleted");
  assert.equal(Object.prototype.hasOwnProperty.call(en, "dev.addHubVerHint"), false, "removed en dev.addHubVerHint must stay deleted");
  assert.equal(zh["dev.otherHubsDesc"].length <= 28, true, "zh otherHubsDesc must stay concise single-line copy");
  assert.equal(en["dev.otherHubsDesc"].length <= 64, true, "en otherHubsDesc must stay concise single-line copy");
  assert.equal(zh["dev.addHubLinkPh"].length <= 10, true, "zh link placeholder must stay short and zero-truncation");
  assert.equal(en["dev.addHubLinkPh"].length <= 22, true, "en link placeholder must stay short and zero-truncation");
  assert.equal(zh["dev.addHubNamePh"].length <= 10, true, "zh name placeholder must stay short and zero-truncation");
  assert.equal(en["dev.addHubNamePh"].length <= 20, true, "en name placeholder must stay short and zero-truncation");
  assert.equal(zh["dev.errOldHub"].includes("v0.2.4"), true, "old-hub error message still explains v0.2.4 requirement on failure");
  assert.equal(en["dev.errOldHub"].includes("v0.2.4"), true, "en old-hub error message still explains v0.2.4 requirement on failure");

  // ── C. Runtime VM tests: collapsed default, expand, cancel, Esc, submit, list ──
  const els = new Map();
  let focusedId = "";
  let toasts = [];
  function mkEl(tag, id) {
    const attrs = new Map();
    const classes = new Set();
    const listeners = new Map();
    let _innerHTML = "";
    let _textContent = "";
    let _hidden = false;
    const el = {
      tagName: String(tag || "DIV").toUpperCase(),
      id: id || "",
      title: "",
      value: "",
      dataset: {},
      style: {},
      clientWidth: 356,
      clientHeight: 600,
      scrollHeight: 600,
      scrollTop: 0,
      offsetTop: 0,
      disabled: false,
      get hidden() { return _hidden; },
      set hidden(v) { _hidden = Boolean(v); },
      get className() { return [...classes].join(" "); },
      set className(v) {
        classes.clear();
        for (const c of String(v || "").split(/\s+/).filter(Boolean)) classes.add(c);
      },
      classList: {
        add: (...cs) => cs.forEach((c) => classes.add(c)),
        remove: (...cs) => cs.forEach((c) => classes.delete(c)),
        toggle: (c, f) => { if (f === undefined) { if (classes.has(c)) classes.delete(c); else classes.add(c); } else if (f) classes.add(c); else classes.delete(c); },
        contains: (c) => classes.has(c),
      },
      get textContent() { return _textContent; },
      set textContent(v) { _textContent = String(v ?? ""); },
      get innerHTML() { return _innerHTML; },
      set innerHTML(v) { _innerHTML = String(v ?? ""); },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(type, fn) {
        if (!listeners.has(type)) listeners.set(type, []);
        listeners.get(type).push(fn);
      },
      removeEventListener() {},
      dispatch(type, ev) {
        const res = [];
        for (const fn of listeners.get(type) || []) res.push(fn(ev));
        return Promise.all(res);
      },
      append() {}, remove() {}, after() {}, click() {},
      focus() { focusedId = el.id || el.dataset._focusTag || el.tagName; doc.activeElement = el; },
      blur() { if (doc.activeElement === el) doc.activeElement = null; },
      contains() { return false; },
      closest(sel) {
        if (sel === "button" && el.tagName === "BUTTON") return el;
        return null;
      },
      getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 356, width: 356, height: 40 }; },
      querySelector(sel) {
        if (el._qs && Object.prototype.hasOwnProperty.call(el._qs, sel)) return el._qs[sel];
        if (el._strictQS) return null;
        if (!el._qs) el._qs = {};
        el._qs[sel] = mkEl("div", "");
        return el._qs[sel];
      },
      querySelectorAll(sel) {
        if (el._qsa && Object.prototype.hasOwnProperty.call(el._qsa, sel)) return el._qsa[sel];
        return [];
      },
    };
    Object.defineProperty(el, "parentNode", { value: null, enumerable: false, configurable: true, writable: true });
    Object.defineProperty(el, "parentElement", { value: null, enumerable: false, configurable: true, writable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + el.tagName + ">", enumerable: false, configurable: true });
    return el;
  }
  const getEl = (sel) => {
    const k = String(sel).replace(/^#/, "");
    if (!els.has(k)) {
      const e = mkEl(k === "update-all-btn" ? "button" : "div", k);
      if (k === "login" || k === "update-all-btn") e.hidden = true;
      els.set(k, e);
    }
    return els.get(k);
  };

  let serverHubs = [];
  let pairResponse = { ok: true, status: 200, body: { token: "tok-home-1" } };
  const nowIso = new Date().toISOString();
  const payload = {
    hub: { name: "devbox", alias: "devbox", home: "/home/u", herdr: true, version: "v0.4.3", agents: ["claude", "codex"] },
    devices: [],
    addresses: ["http://127.0.0.1:7788"],
    latest: "v0.4.3",
  };

  const doc = {
    documentElement: mkEl("html", ""), body: mkEl("body", ""), title: "Calico", visibilityState: "visible", hidden: false,
    hasFocus: () => true, activeElement: null,
    getElementById: (id) => getEl(id),
    querySelector: (s) => (s === "dialog[open]" ? null : getEl(s)),
    querySelectorAll: () => [],
    createElement: (tag) => mkEl(tag, ""),
    addEventListener() {}, removeEventListener() {},
  };
  doc.documentElement.lang = "zh-CN";
  doc.documentElement.style.setProperty = () => {};

  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error, Promise, Proxy,
    URL, URLSearchParams, encodeURIComponent, decodeURIComponent, queueMicrotask,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
    performance: { now: () => Date.now() },
    navigator: { platform: "Linux", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    isSecureContext: false, innerWidth: 390, innerHeight: 844,
    visualViewport: { height: 844, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, atob, AbortController,
    crypto: { randomUUID: () => "other-hubs-uuid" },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d && d.detail; } },
    location: { origin: "http://127.0.0.1:7788", host: "127.0.0.1:7788", href: "http://127.0.0.1:7788/#/devices", search: "", protocol: "http:", hash: "#/devices", pathname: "/", reload() {} },
    history: { state: null, replaceState() {}, pushState() {}, back() {} },
    document: doc,
    CalicoI18n: i18nWin.CalicoI18n,
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "", columnGap: "5px" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async (url, opts) => {
      const u = String(url);
      if (u.endsWith("/api/pair")) {
        return {
          ok: pairResponse.ok,
          status: pairResponse.status,
          statusText: pairResponse.statusText || "OK",
          headers: { get: () => null },
          text: async () => JSON.stringify(pairResponse.body),
          json: async () => pairResponse.body,
        };
      }
      if (u.startsWith("/api/hubs")) {
        if (opts && opts.body) {
          const parsed = JSON.parse(opts.body);
          if (Array.isArray(parsed.hubs)) serverHubs = parsed.hubs;
        }
        return { ok: true, status: 200, headers: { get: () => null }, text: async () => JSON.stringify({ hubs: serverHubs }), json: async () => ({ hubs: serverHubs }) };
      }
      let body = {};
      if (u.startsWith("/api/devices")) body = payload;
      else if (u.startsWith("/api/version")) body = { version: "v0.4.3", latest: "v0.4.3", outdated: null, machines: [], check_status: "ok" };
      else if (u.startsWith("/api/pair/new")) body = { code: "PAIR0001", expires: new Date(Date.now() + 600000).toISOString(), kind: "browser" };
      else if (u.startsWith("/api/pair/status")) body = { code: "PAIR0001", kind: "browser", state: "active", expires: new Date(Date.now() + 600000).toISOString() };
      else if (u.includes("/api/state")) body = { machines: [], agents: [], pending: [] };
      return { ok: true, status: 200, headers: { get: () => null }, text: async () => JSON.stringify(body), json: async () => body };
    },
  };
  ctx.window = ctx; ctx.globalThis = ctx;

  // Hook toast so we can verify error/success notifications cleanly via scalars.
  const toastHook = '  const __origToast = toast; toast = (m, k) => { globalThis.__toasts.push({ msg: String(m || ""), kind: String(k || "") }); return __origToast(m, k); };\n';
  const marker = "  boot();\n})();";
  const instrumented = appSrc.replace(
    marker,
    toastHook +
    "  globalThis.__test = { setView: (v) => { view = v; }, getHubAddOpen: () => devHubAddOpen, setHubs: (list) => { hubs = list; }, setRemoteOnline: (k, online) => { remote.set(k, { online }); }, loadDevices, openDevices, setHubAddOpen };\n})();"
  );
  ctx.__toasts = toasts;
  vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });

  function extractOtherHubsCard(html) {
    const start = html.indexOf('<div class="card dev-hubs-card">');
    const nextCard = html.indexOf('<div class="card"><div class="card-h">', start + 1);
    assert.equal(start >= 0 && nextCard > start, true, "Other hubs card wrapper must render before Browsers card");
    return html.slice(start, nextCard);
  }

  // Helper to wire lightweight fake nodes inside #devices-body reflecting current DOM state.
  function bindHubCardDom(body, { hasHubs, open }) {
    const toggle = mkEl("button", "");
    toggle.dataset.hubAddToggle = "";
    toggle.dataset._focusTag = "toggle-btn";
    toggle.hidden = open;
    toggle.setAttribute("aria-expanded", open ? "true" : "false");

    const empty = hasHubs ? null : mkEl("p", "");
    if (empty) empty.hidden = open;

    const form = mkEl("form", "add-hub");
    form.hidden = !open;
    const linkEl = mkEl("input", "add-hub-link");
    const nameEl = mkEl("input", "add-hub-name");
    const cancelBtn = mkEl("button", "");
    cancelBtn.dataset.hubAddCancel = "";
    const submitBtn = mkEl("button", "");
    submitBtn.setAttribute("type", "submit");

    linkEl.closest = (sel) => (sel === "#add-hub" ? form : null);
    nameEl.closest = (sel) => (sel === "#add-hub" ? form : null);
    cancelBtn.closest = (sel) => (sel === "button" ? cancelBtn : (sel === "#add-hub" ? form : null));
    submitBtn.closest = (sel) => (sel === "button" ? submitBtn : (sel === "#add-hub" ? form : null));
    form.link = linkEl;
    form.name = nameEl;
    form.reset = () => { linkEl.value = ""; nameEl.value = ""; };
    form._strictQS = true;
    form._qs = {
      '[name="link"]': linkEl,
      '[name="name"]': nameEl,
      'button[type="submit"]': submitBtn,
      'button': submitBtn,
      '[data-hub-add-cancel]': cancelBtn,
    };
    body._strictQS = true;
    body._qs = {
      "#add-hub": form,
      "[data-hub-add-toggle]": toggle,
      ".dev-hubs-empty": empty,
    };
    body._qsa = {
      "#add-hub input": [linkEl, nameEl],
      ".dev-comp-agents": [],
      ".dev-comp-meta": [],
    };
    return { toggle, empty, form, linkEl, nameEl, cancelBtn, submitBtn };
  }

  const body = getEl("#devices-body");
  ctx.__test.setView("devices");
  await ctx.__test.loadDevices();

  // C1. Default collapsed empty state
  const emptyCardHtml = extractOtherHubsCard(body.innerHTML);
  assert.equal(ctx.__test.getHubAddOpen(), false, "Other hubs form starts collapsed by default");
  assert.equal(emptyCardHtml.includes("<span>其他 hub</span>"), true, "Header displays 其他 hub title");
  assert.equal(emptyCardHtml.includes('class="dev-hub-add-btn" data-hub-add-toggle aria-expanded="false" aria-controls="add-hub"'), true, "Header shows + 添加 toggle with aria-expanded=false");
  assert.equal(emptyCardHtml.includes('<p class="dev-hubs-empty">连接别的网络里的 Calico hub，在同一侧栏查看</p>'), true, "Empty state renders single concise description line");
  assert.equal(emptyCardHtml.includes('<ul class="rows'), false, "Empty state omits empty hub list");
  assert.equal(emptyCardHtml.includes('<form id="add-hub" class="hub-add" aria-label="添加其他 hub" hidden>'), true, "Add form is hidden by default");
  assert.equal(emptyCardHtml.includes('placeholder="粘贴配对链接"'), true, "Link input uses short zero-truncation placeholder");
  assert.equal(emptyCardHtml.includes('placeholder="备注名（可选）"'), true, "Name input uses short zero-truncation placeholder");
  assert.equal(emptyCardHtml.includes('class="dev-hub-cancel" data-hub-add-cancel>取消</button>'), true, "Form renders restrained Cancel button");
  assert.equal(emptyCardHtml.includes('type="submit" class="dev-hub-submit">添加</button>'), true, "Form renders restrained Add submit button");
  assert.equal(emptyCardHtml.includes("btn primary"), false, "Card must not render heavy primary black button");
  assert.equal(emptyCardHtml.includes("pair-hint"), false, "Card must not render legacy multi-line pair-hint blocks");
  assert.equal(emptyCardHtml.includes("v0.2.4"), false, "Card must not render persistent v0.2.4 footnote");

  // C2. Click "+ 添加" expands form in-place and focuses link input
  const dom = bindHubCardDom(body, { hasHubs: false, open: false });
  focusedId = "";
  await body.dispatch("click", { target: dom.toggle });
  assert.equal(ctx.__test.getHubAddOpen(), true, "Clicking + 添加 sets devHubAddOpen=true");
  assert.equal(dom.form.hidden, false, "Clicking + 添加 reveals #add-hub form");
  assert.equal(dom.toggle.hidden, true, "Clicking + 添加 hides header trigger while form is open");
  assert.equal(dom.toggle.getAttribute("aria-expanded"), "true", "Header trigger updates aria-expanded=true");
  assert.equal(dom.empty.hidden, true, "Expanding form hides empty-state caption to avoid clutter");
  assert.equal(focusedId, "add-hub-link", "Expanding form moves focus to pairing link input");

  // C3. Validation failure keeps form open, flags aria-invalid, and input clears it
  toasts.length = 0;
  dom.linkEl.value = "not-a-url";
  dom.nameEl.value = "家里 Mac";
  await body.dispatch("submit", { target: dom.form, preventDefault() {} });
  assert.equal(ctx.__test.getHubAddOpen(), true, "Invalid URL keeps form open");
  assert.equal(dom.form.hidden, false, "Invalid URL keeps form visible");
  assert.equal(dom.linkEl.getAttribute("aria-invalid"), "true", "Invalid URL marks link input aria-invalid=true");
  assert.equal(toasts.length >= 1 && toasts[toasts.length - 1].kind === "attn", true, "Invalid URL shows warning toast");
  await body.dispatch("input", { target: dom.linkEl });
  assert.equal(dom.linkEl.getAttribute("aria-invalid"), null, "Editing link input clears aria-invalid");

  // C4. Click "取消" collapses form, clears inputs & aria-invalid, restores empty line & focus
  dom.linkEl.setAttribute("aria-invalid", "true");
  focusedId = "";
  await body.dispatch("click", { target: dom.cancelBtn });
  assert.equal(ctx.__test.getHubAddOpen(), false, "Clicking 取消 collapses form");
  assert.equal(dom.form.hidden, true, "Clicking 取消 hides #add-hub");
  assert.equal(dom.toggle.hidden, false, "Clicking 取消 restores + 添加 button");
  assert.equal(dom.toggle.getAttribute("aria-expanded"), "false", "Clicking 取消 resets aria-expanded=false");
  assert.equal(dom.empty.hidden, false, "Clicking 取消 restores empty-state line");
  assert.equal(dom.linkEl.value, "", "Clicking 取消 resets link input");
  assert.equal(dom.nameEl.value, "", "Clicking 取消 resets name input");
  assert.equal(dom.linkEl.getAttribute("aria-invalid"), null, "Clicking 取消 clears aria-invalid");
  assert.equal(focusedId, "toggle-btn", "Clicking 取消 restores keyboard focus to + 添加");

  // C5. Escape inside form collapses & restores focus; IME composing Escape does not
  await body.dispatch("click", { target: dom.toggle });
  assert.equal(ctx.__test.getHubAddOpen(), true, "Re-expanded before Escape check");
  let escPrevented = false;
  await body.dispatch("keydown", { target: dom.linkEl, key: "Escape", isComposing: true, preventDefault() { escPrevented = true; }, stopPropagation() {} });
  assert.equal(ctx.__test.getHubAddOpen(), true, "Escape during IME composition must not collapse form");
  assert.equal(escPrevented, false, "IME Escape not intercepted");
  focusedId = "";
  await body.dispatch("keydown", { target: dom.linkEl, key: "Escape", isComposing: false, preventDefault() { escPrevented = true; }, stopPropagation() {} });
  assert.equal(ctx.__test.getHubAddOpen(), false, "Plain Escape collapses form");
  assert.equal(escPrevented, true, "Plain Escape prevented default");
  assert.equal(focusedId, "toggle-btn", "Escape restores focus to + 添加");

  // C6. Old hub (< v0.2.4) failure shows v0.2.4 hint ONLY in error toast and keeps form open
  await body.dispatch("click", { target: dom.toggle });
  toasts.length = 0;
  pairResponse = { ok: true, status: 200, body: {} };
  dom.linkEl.value = "https://old.example.com/?pair=OLD12345";
  dom.nameEl.value = "旧机器";
  await body.dispatch("submit", { target: dom.form, preventDefault() {} });
  assert.equal(ctx.__test.getHubAddOpen(), true, "Old hub failure keeps form open for correction");
  assert.equal(toasts.some((t) => t.msg.includes("v0.2.4") && t.kind === "attn"), true, "Old hub failure surfaces v0.2.4 upgrade toast");

  // C7. Successful submit adds hub, auto-collapses form, and renders clean Computers-style list
  toasts.length = 0;
  pairResponse = { ok: true, status: 200, body: { token: "tok-home-1" } };
  dom.linkEl.value = "https://home.example.com/?pair=PAIR9999";
  dom.nameEl.value = "家里 Mac";
  doc.activeElement = dom.submitBtn; // ensure activeElement inside form does not block reload
  await body.dispatch("submit", { target: dom.form, preventDefault() {} });
  assert.equal(ctx.__test.getHubAddOpen(), false, "Successful submit auto-collapses form");
  assert.equal(dom.form.hidden, true, "Successful submit hides form immediately");
  assert.equal(dom.linkEl.value, "", "Successful submit resets link input");
  assert.equal(dom.nameEl.value, "", "Successful submit resets name input");
  assert.equal(toasts.some((t) => t.msg.includes("已添加 家里 Mac")), true, "Successful submit shows added toast");

  // C8. Populated list with both online and unreachable hubs
  const populated = [
    { key: "h1", name: "家里 Mac", url: "https://home.example.com", token: "tok-home-1" },
    { key: "h2", name: "云端开发机", url: "https://cloud.example.com:7788", token: "tok-cloud-2" },
  ];
  ctx.__test.setHubs(populated);
  ctx.__test.setRemoteOnline("h1", true);
  ctx.__test.setRemoteOnline("h2", false);
  body._devSig = ""; // force fresh render with both online & offline states
  await ctx.__test.loadDevices();

  const popCardHtml = extractOtherHubsCard(body.innerHTML);
  assert.equal(popCardHtml.includes("dev-hubs-empty"), false, "Populated card hides empty-state intro");
  assert.equal(popCardHtml.includes('<ul class="rows dev-comp-list dev-hub-list" role="list">'), true, "Populated card uses Computers-style list");
  assert.equal(popCardHtml.includes('<li class="dev-comp dev-hub-row">'), true, "Online external hub renders dev-comp row");
  assert.equal(popCardHtml.includes('<span class="dev-hub-name">家里 Mac</span>'), true, "Online external hub renders clean title");
  assert.equal(popCardHtml.includes('<span class="dev-comp-state is-online">在线</span><a class="dev-hub-open" href="https://home.example.com" data-hub-switch="h1"'), true, "Online external hub renders 在线 + Open action");
  assert.equal(popCardHtml.includes('class="dev-hub-ext" href="https://home.example.com" target="_blank" rel="noopener noreferrer" data-hub-switch="h1" data-hub-newtab="1"'), true, "Online external hub renders new-tab link");
  assert.equal(popCardHtml.includes('<span class="dev-comp-sep" aria-hidden="true"></span><button type="button" class="dev-comp-remove" data-del-hub="h1" data-name="家里 Mac" aria-label="移除 家里 Mac">移除</button>'), true, "Online external hub keeps hairline + borderless 移除");
  assert.equal(popCardHtml.includes('<span class="dev-meta-code is-path">https://home.example.com</span>'), true, "External hub URL renders in monospace metadata row");
  assert.equal(popCardHtml.includes('<li class="dev-comp is-offline dev-hub-row">'), true, "Unreachable external hub carries is-offline class");
  assert.equal(popCardHtml.includes('<span class="dev-comp-state is-offline">连不上</span><a class="dev-hub-open" href="https://cloud.example.com:7788" data-hub-switch="h2"'), true, "Unreachable external hub keeps Open action alongside 连不上");
  assert.equal(popCardHtml.includes('<span class="dev-comp-sep" aria-hidden="true"></span><button type="button" class="dev-comp-remove" data-del-hub="h2" data-name="云端开发机" aria-label="移除 云端开发机">移除</button>'), true, "Unreachable external hub keeps hairline + borderless 移除");
  assert.equal(popCardHtml.includes('id="add-hub" class="hub-add" aria-label="添加其他 hub" hidden>'), true, "Populated card keeps add form collapsed until + 添加 is clicked");
  assert.equal(popCardHtml.includes('id="add-hub-mutual" class="hub-add-mutual-chk" name="mutual" type="checkbox" checked>'), true, "Add hub form includes mutual registration checkbox");

  // C9. English i18n rendering check (empty state)
  i18nWin.CalicoI18n.setLang("en");
  ctx.__test.setHubs([]);
  body._devSig = "";
  await ctx.__test.loadDevices();
  const enCardHtml = extractOtherHubsCard(body.innerHTML);
  assert.equal(enCardHtml.includes("<span>Other hubs</span>"), true, "English header displays Other hubs");
  assert.equal(enCardHtml.includes('<p class="dev-hubs-empty">Connect Calico hubs on other networks in one sidebar.</p>'), true, "English empty state displays concise single-line intro");
  assert.equal(enCardHtml.includes('placeholder="Paste pairing link"'), true, "English link placeholder stays concise");
  assert.equal(enCardHtml.includes('placeholder="Label (optional)"'), true, "English name placeholder stays concise");
  assert.equal(enCardHtml.includes('>Cancel</button>'), true, "English cancel button renders");
  assert.equal(enCardHtml.includes('>Add</button>'), true, "English add button renders");
  assert.equal(enCardHtml.includes("v0.2.4"), false, "English card omits persistent v0.2.4 footnote");

  console.log("ALL_OTHER_HUBS_CARD_UI_CONTRACTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("devices other hubs card UI contract test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
