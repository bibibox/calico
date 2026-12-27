package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWebPairCodeStaleContracts pins the #t16899/#t16910 devices-page
// self-heal wiring (web/app.js + app.css + i18n.js) and the additive Go
// status/SSO contracts in hub.go / local_ui.go / node.go. It also runs the
// real app.js IIFE in a Node VM with a mocked DOM and programmable fetch to
// drive the exact stale-code scenario: first paint mints the browser code,
// the machine card generates its code, both are consumed server-side, the
// next loadDevices() polls /api/pair/status for the OLD codes and rotates
// both cards to fresh codes with the bilingual flash line (old codes gone
// from the rendered HTML), an active-code tick does not remint, the manual
// 「换一个」 delegation mints another code and re-renders, and an expired
// machine code takes the expired copy. The isolated real-binary E2E under
// audit-calico-pair-code-stale-20261130 exercises the same flow in Chrome.
func TestWebPairCodeStaleContracts(t *testing.T) {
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
  const hubGo = fs.readFileSync("internal/calico/hub.go", "utf8");
  const uiGo = fs.readFileSync("internal/calico/local_ui.go", "utf8");
  const nodeGo = fs.readFileSync("internal/calico/node.go", "utf8");
  const srvGo = fs.readFileSync("internal/calico/server.go", "utf8");

  // ─── A. app.js source contracts: status reconciliation + manual rotate ──
  for (const s of [
    'const pairFlash = { browser: "", machine: "" };',
    'const pairFlashTimer = { browser: 0, machine: 0 };',
    'const pairRecon = { browser: null, machine: null };',
    'function pairFlashSet(kind, msg)',
    'async function reconcilePairKind(kind)',
    'async function rotatePairKind(kind)',
    '/api/pair/status?code=',
    'encodeURIComponent(cur.code)',
    'if (pairing[kind]?.code !== cur.code) return pairing[kind];',
    'if (st.state === "active") return cur;',
    'tx("dev.pairAutoExpired", "配对码已过期，已自动生成新码")',
    'tx("dev.pairAutoUsed", "上一个配对码已被使用，已自动生成新码")',
    'tx("dev.pairRegenDone", "已生成新的配对码")',
    'tx("dev.pairRegen", "换一个")',
    'await Promise.all([reconcilePairKind("browser"), reconcilePairKind("machine")]);',
    'pbFlash: pairFlash.browser,',
    'pmFlash: pairFlash.machine,',
    'data-pair-status="browser" role="status" aria-live="polite"',
    'data-pair-status="machine" role="status" aria-live="polite"',
    'data-pair-regen="browser"',
    'data-pair-regen="machine"',
    'else if (b.dataset.pairRegen) {',
    'const kind = b.dataset.pairRegen === "machine" ? "machine" : "browser";',
    'await rotatePairKind(kind);',
    'M20 12a8 8 0 1 1-2.34-5.66M20 4v4h-4',
  ]) {
    assert.ok(appSrc.includes(s), "app.js missing pair-stale contract: " + s);
  }
  // Exactly two regen buttons (one per card) and exactly two refresh icons.
  assert.equal((appSrc.match(/data-pair-regen="/g) || []).length, 2,
    "must render one data-pair-regen hook per pair card");
  assert.equal((appSrc.match(/M20 12a8 8 0 1 1-2\.34-5\.66M20 4v4h-4/g) || []).length, 2,
    "both regen buttons must carry the refresh icon");
  // The 5s poll already calls loadDevices(); reconciliation lives inside it,
  // so no second timer / interval is introduced.
  assert.ok(appSrc.includes("devTimer = setInterval(() => loadDevices(), 5000);"),
    "devices poll interval must remain the single loadDevices tick");
  // The reconciliation must never throw into the render path: failures keep
  // the current code and the existing client-side expiry rotation.
  assert.match(appSrc, /async function reconcilePairKind\(kind\) \{[\s\S]*?catch \{\s*return cur;\s*\} finally \{[\s\S]*?pairRecon\[kind\] = null;/,
    "reconcile must swallow status errors and clear its in-flight dedupe");

  // ─── B. app.css contracts: inline flash + empty-state hiding ─────────────
  for (const s of [
    ".pair-status { margin: 0; font-size: 12.5px; line-height: 1.55; color: var(--ok); }",
    ".pair-status:empty { display: none; }",
    ".pair-status.is-flash { animation: pair-status-in .25s ease; }",
    ".pair-regen svg { flex: none; }",
    "@keyframes pair-status-in { from { opacity: 0; } to { opacity: 1; } }",
  ]) {
    assert.ok(cssSrc.includes(s), "app.css missing pair-status contract: " + s);
  }

  // ─── C. i18n: the four new keys are bilingual with exact approved copies
  const storage = new Map();
  const i18nDoc = {
    documentElement: { lang: "", dataset: {}, setAttribute() {}, getAttribute() { return null; } },
    title: "Calico", querySelectorAll: () => [], querySelector: () => null, getElementById: () => null,
  };
  const i18nWin = {
    navigator: { language: "zh-CN", languages: ["zh-CN"] },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    document: i18nDoc, addEventListener() {}, dispatchEvent() {},
    console, Math, Date, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error,
    Intl: { DateTimeFormat: function () { return { resolvedOptions: () => ({ locale: "zh-CN" }) }; } },
  };
  i18nWin.window = i18nWin; i18nWin.globalThis = i18nWin;
  vm.runInNewContext(i18nSrc, i18nWin, { filename: "web/i18n.js" });
  const I = i18nWin.CalicoI18n;
  const newKeys = ["dev.pairRegen", "dev.pairRegenDone", "dev.pairAutoUsed", "dev.pairAutoExpired"];
  for (const k of newKeys) {
    assert.ok(Object.prototype.hasOwnProperty.call(I.D.zh, k), "missing zh i18n key " + k);
    assert.ok(Object.prototype.hasOwnProperty.call(I.D.en, k), "missing en i18n key " + k);
  }
  assert.equal(I.D.zh["dev.pairRegen"], "换一个");
  assert.equal(I.D.zh["dev.pairRegenDone"], "已生成新的配对码");
  assert.equal(I.D.zh["dev.pairAutoUsed"], "上一个配对码已被使用，已自动生成新码");
  assert.equal(I.D.zh["dev.pairAutoExpired"], "配对码已过期，已自动生成新码");
  assert.equal(I.D.en["dev.pairRegen"], "New code");
  assert.equal(I.D.en["dev.pairRegenDone"], "A new pairing code is ready");
  assert.ok(I.D.en["dev.pairAutoUsed"].indexOf("already used") >= 0, "en used copy must say already used");
  assert.ok(I.D.en["dev.pairAutoExpired"].indexOf("expired") >= 0, "en expired copy must say expired");
  // Every dev.pair* key referenced from app.js stays parity-complete.
  const pairKeys = new Set([...appSrc.matchAll(/["'](dev\.pair[A-Za-z0-9_]+)["']/g)].map((m) => m[1]));
  assert.ok(pairKeys.size >= 13, "expected >=13 dev.pair keys, got " + pairKeys.size);
  for (const k of pairKeys) {
    assert.ok(Object.prototype.hasOwnProperty.call(I.D.zh, k), "missing zh key " + k);
    assert.ok(Object.prototype.hasOwnProperty.call(I.D.en, k), "missing en key " + k);
    const zp = [...String(I.D.zh[k]).matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort();
    const ep = [...String(I.D.en[k]).matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort();
    assert.deepEqual(zp, ep, "placeholder parity mismatch for " + k);
  }

  // ─── D. Go contracts: status endpoint + self-authenticating loopback SSO
  for (const s of [
    "type PairCodeStatus struct {",
    "State   string",
    'json:"state"',
    "func (a *Auth) pairCodeStatus(code string) PairCodeStatus",
    'out := PairCodeStatus{Code: code, State: "unknown"}',
    'case !p.usedAt.IsZero():',
    'out.State = "used"',
    'case a.nowTime().After(p.expires):',
    'out.State = "expired"',
    'mux.HandleFunc("POST /api/node/local-session", s.nodeLocalSession)',
    'api("GET /api/pair/status", s.pairStatus)',
    "func (s *Server) pairStatus(w http.ResponseWriter, r *http.Request)",
    'w.Header().Set("Cache-Control", "no-store")',
    'if code == "" || len(code) > 32 {',
    "func (s *Server) nodeLocalSession(w http.ResponseWriter, r *http.Request)",
    '_, d := s.identity(r)',
    'if d == nil || d.Kind != "machine" {',
    'writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "node identity required"})',
    "UIToken string",
    'json:"ui_token"',
    'if _, bd := s.auths.who(t); bd.isNodeLocalUI() {',
    'ID:        s.auths.uniqueID("browser", "local-ui-"+d.ID),',
    'Kind:      "browser",',
    'OS:        nodeLocalUIOS,',
    'return master || (d != nil && d.Kind == "browser")',
    'writeJSON(w, http.StatusOK, map[string]any{"token": token, "id": dev.ID, "cookie_name": s.cookieName()})',
  ]) {
    assert.ok(hubGo.includes(s), "hub.go missing pair/SSO contract: " + s);
  }
  assert.ok(!hubGo.includes("!d.isNodeLocalUI()"),
    "hub.go must not strip owner permissions from node-local-ui browser sessions");
  assert.ok(!srvGo.includes("isNodeLocalUI()"),
    "server.go must not apply machine-only downgrade branches to node-local-ui sessions");
  // The SSO route is registered UNWRAPPED (like /api/pair and /api/node/
  // connect) and self-checks the machine identity.
  assert.ok(!srvGo.includes("local-session"),
    "node local-session must be a self-authenticating hubRoutes pattern");
  for (const s of [
    "const localUICookieMaxAge = 365 * 24 * time.Hour",
    "type localUIProxy struct {",
    "func newLocalUIProxy(hub, machineTok, uiToken string, target *url.URL) *localUIProxy",
    "func (p *localUIProxy) ServeHTTP(w http.ResponseWriter, r *http.Request)",
    "if p.shouldBootstrap(r) {",
    'log.Printf("本机界面：已为 %s 完成免配对会话", r.RemoteAddr)',
    "func (p *localUIProxy) shouldBootstrap(r *http.Request) bool",
    'if r.URL.Path != "/" && r.URL.Path != "/index.html" {',
    'if !strings.Contains(r.Header.Get("Accept"), "text/html") {',
    'if c, err := r.Cookie(cn); err == nil && c.Value != "" {',
    "if !isLoopbackHost(r.Host) {",
    "/api/local-ui/restore",
    'http.SetCookie(w, &http.Cookie{',
    "HttpOnly: true,",
    "SameSite: http.SameSiteLaxMode,",
    'p.hub+"/api/node/local-session"',
    'req.Header.Set("Authorization", "Bearer "+p.machineTok)',
    "func (p *localUIProxy) exchangeUIToken(ctx context.Context) (string, error)",
    "func persistNodeUIToken(tok string)",
    "cfg.UIToken = tok",
    'os.WriteFile(nodeConfigPath(), b, 0o600)',
    "func startLocalUI(ctx context.Context, addr string, cfg nodeConfig) string",
    "newLocalUIProxy(cfg.Hub, cfg.Token, cfg.UIToken, target)",
  ]) {
    assert.ok(uiGo.includes(s), "local_ui.go missing SSO contract: " + s);
  }
  for (const s of [
    "type nodeConfig struct {",
    'json:"hub"',
    'json:"id"',
    'json:"name"',
    'json:"token"',
    'json:"ui_token,omitempty"',
    "nodeUI = startLocalUI(ctx, *ui, cfg)",
  ]) {
    assert.ok(nodeGo.includes(s), "node.go missing ui_token contract: " + s);
  }

  // ─── E. Node VM behavioral: used-code auto-rotation + manual regen ──────
  function makeClassList() {
    const set = new Set();
    return {
      add: (...cs) => cs.forEach((c) => c && set.add(c)),
      remove: (...cs) => cs.forEach((c) => set.delete(c)),
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
      contains: (c) => set.has(c),
    };
  }
  function makeEl(id) {
    const listeners = new Map();
    const attrs = new Map();
    const el = {
      id, tagName: "DIV", value: "", textContent: "", innerHTML: "", hidden: false,
      disabled: false, checked: false, className: "", title: "",
      style: { setProperty() {}, removeProperty() {} },
      dataset: {}, classList: makeClassList(), children: [],
      scrollTop: 0, scrollHeight: 200, clientHeight: 200, offsetWidth: 400,
      offsetParent: {}, isConnected: true, _qs: {}, _qsa: {},
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener() {},
      dispatch(type, ev = {}) {
        const e = { type, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {}, ...ev };
        for (const fn of [...(listeners.get(type) || [])]) fn(e);
        return e;
      },
      querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const child = makeEl(id + ":" + sel); el._qs[sel] = child; return child; },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.get(k) ?? ""; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      closest() { return null; }, contains() { return false; },
      append() {}, remove() {}, after() {}, focus() {}, click() {}, scrollIntoView() {},
      getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
    };
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

  function makeDevicesHarness(R) {
    const bySel = new Map();
    function getEl(sel) {
      if (!bySel.has(sel)) {
        const el = makeEl(sel);
        el.parentElement = makeEl(sel + ":parent");
        bySel.set(sel, el);
      }
      return bySel.get(sel);
    }
    const storage = new Map();
    const fetchLog = [];
    const doc = {
      documentElement: makeEl("html"), body: makeEl("body"), hidden: false, hasFocus: () => true,
      activeElement: null,
      createElement: (tag) => makeEl(tag),
      getElementById: (id) => getEl("#" + id),
      querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
      querySelectorAll: () => [],
      addEventListener() {}, removeEventListener() {},
    };
    const ctx = {
      console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
      setTimeout: () => 0, clearTimeout() {}, setInterval: () => 0, clearInterval() {}, queueMicrotask,
      requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
      document: doc,
      location: { hash: "#/devices", origin: "http://127.0.0.1:18788", href: "http://127.0.0.1:18788/#/devices", pathname: "/", search: "", protocol: "http:" },
      history: { state: null, pushState() {}, replaceState() {}, back() {} },
      navigator: { platform: "Linux", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
      isSecureContext: false, innerWidth: 1440, innerHeight: 900,
      visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
      CSS: { escape: (s) => String(s), supports: () => true },
      HTMLDialogElement: { prototype: {} },
      Blob, Uint8Array, TextEncoder, atob, AbortController,
      crypto: { randomUUID: () => "pair-uuid" }, performance: { now: () => 0 },
      Event: class Event { constructor(t) { this.type = t; } },
      CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d && d.detail; } },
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
      getComputedStyle: () => ({ getPropertyValue: () => "" }),
      addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
      fetch: async (url, opts) => {
        const u = String(url);
        fetchLog.push({ url: u, method: (opts && opts.method) || "GET", body: (opts && opts.body) || null });
        let payload = {};
        if (u.indexOf("/api/devices") >= 0) {
          payload = R.devices;
        } else if (u.indexOf("/api/pair/new") >= 0) {
          let kind = "browser";
          try { const b = JSON.parse((opts && opts.body) || "{}"); kind = b.kind === "machine" ? "machine" : "browser"; } catch {}
          const queue = kind === "machine" ? R.machineQueue : R.browserQueue;
          const code = queue.shift();
          if (!code) throw new Error("test code queue exhausted for " + kind);
          R.newCalls.push({ kind, code });
          R.codeKind.set(code, kind);
          payload = { code, expires: new Date(Date.now() + 600000).toISOString(), kind, addresses: R.devices.addresses };
        } else if (u.indexOf("/api/pair/status") >= 0) {
          const code = new URL(u, "http://x").searchParams.get("code") || "";
          R.statusCalls.push(code);
          payload = {
            code,
            kind: R.codeKind.get(code) || "",
            state: R.statusState[code] || "active",
            expires: new Date(Date.now() + 600000).toISOString(),
          };
        } else if (u.indexOf("/api/session") >= 0) {
          payload = { ok: true };
        }
        return { ok: true, status: 200, headers: { get: () => null }, text: async () => JSON.stringify(payload), json: async () => payload };
      },
    };
    ctx.window = ctx; ctx.globalThis = ctx;
    const marker = "  boot();\n})();";
    assert.ok(appSrc.indexOf(marker) >= 0, "expected boot() tail marker");
    const instrumented = appSrc.replace(marker,
      "  globalThis.__test = { setView: (v) => { view = v; }, loadDevices, newCode, rotatePairKind, reconcilePairKind, pairFlash, openMobileConnectSheet };\n})();");
    vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
    return { T: ctx.__test, getEl, fetchLog };
  }

  function fakeButton(dataset, id) {
    const btn = {
      tagName: "BUTTON", id: id || "", disabled: false, dataset: dataset || {},
      closest(sel) { return sel === "button" ? btn : null; },
    };
    return btn;
  }
  function clickBody(h, btn) {
    h.getEl("#devices-body").dispatch("click", { target: btn });
  }
  const bodyHtml = (h) => h.getEl("#devices-body").innerHTML;

  const R = {
    browserQueue: ["BBBBBBBB", "CCCCCCCC", "DDDDDDDD"],
    machineQueue: ["MMMMMMMM", "NNNNNNNN", "PPPPPPPP"],
    statusState: {},
    codeKind: new Map(),
    statusCalls: [],
    newCalls: [],
    devices: {
      hub: { name: "temp-hub", version: "dev-test", herdr: true, home: "/home/tester", agents: [] },
      addresses: ["http://127.0.0.1:18788"],
      devices: [],
      latest: "",
    },
  };
  const h = makeDevicesHarness(R);
  const T = h.T;
  T.setView("devices");

  // Tick 1: opening #/devices auto-mints the BROWSER code only; the machine
  // card still shows the 「生成连接命令」 button (the real openDevices flow).
  await T.loadDevices();
  let html = bodyHtml(h);
  assert.ok(html.indexOf("BBBBBBBB") >= 0, "tick1 must render the first browser code");
  assert.ok(html.indexOf('data-pair-regen="browser"') >= 0, "browser card must show 换一个");
  assert.ok(html.indexOf('data-pair-regen="machine"') < 0, "machine regen must wait for a machine code");
  assert.ok(html.indexOf('id="new-node-code"') >= 0, "machine card must offer generate-command");
  assert.equal(R.newCalls.length, 1, "only the browser code is auto-minted on first paint");
  assert.equal(R.newCalls[0].kind, "browser");

  // Generate the machine code through the REAL click delegation.
  clickBody(h, fakeButton({}, "new-node-code"));
  await sleep(100);
  html = bodyHtml(h);
  assert.ok(html.indexOf("MMMMMMMM") >= 0, "machine code must render after generate click");
  for (const cmd of ["curl -fsSL https://bibibox.github.io/calico/install.sh | sh -s --", "calico"]) {
    const copy = 'data-copy="' + cmd + ' node --hub http://127.0.0.1:18788 --code MMMMMMMM"';
    assert.ok(html.indexOf(copy) >= 0, "machine card must offer copy command: " + copy);
  }
  assert.ok(html.indexOf('data-pair-regen="machine"') >= 0, "machine card must show 换一个");
  assert.equal(R.newCalls.length, 2, "machine mint is the second pair/new call");
  assert.equal(R.newCalls[1].kind, "machine");

  // Both codes are now consumed exactly like the field bug: the machine code
  // by the calico node --pair-only step, the browser code by a second
  // redemption.
  R.statusState["BBBBBBBB"] = "used";
  R.statusState["MMMMMMMM"] = "used";
  await T.loadDevices();
  html = bodyHtml(h);
  assert.ok(R.statusCalls.indexOf("BBBBBBBB") >= 0, "reconcile must query status of the old browser code");
  assert.ok(R.statusCalls.indexOf("MMMMMMMM") >= 0, "reconcile must query status of the old machine code");
  assert.ok(html.indexOf("CCCCCCCC") >= 0, "browser card must rotate to CCCCCCCC");
  assert.ok(html.indexOf("NNNNNNNN") >= 0, "machine card must rotate to NNNNNNNN");
  assert.ok(html.indexOf("BBBBBBBB") < 0, "consumed browser code must disappear from the render");
  assert.ok(html.indexOf("MMMMMMMM") < 0, "consumed machine code must disappear from the render");
  assert.ok(html.indexOf('class="pair-status is-flash" data-pair-status="browser"') >= 0,
    "browser flash paragraph must carry is-flash + hook");
  assert.ok(html.indexOf("上一个配对码已被使用，已自动生成新码") >= 0,
    "browser used-flash Chinese copy must render");
  assert.ok(html.indexOf('class="pair-status is-flash" data-pair-status="machine"') >= 0,
    "machine flash paragraph must carry is-flash + hook");
  assert.equal((html.match(/上一个配对码已被使用，已自动生成新码/g) || []).length, 2,
    "both cards must show the used auto-rotation copy");
  assert.equal(R.newCalls.length, 4, "one rotation mint per kind (total 4 pair/new)");
  assert.deepEqual(R.newCalls.slice(2).map((c) => c.code), ["CCCCCCCC", "NNNNNNNN"],
    "rotation order must be browser then machine via Promise.all");

  // Next poll: the new codes report active → no remint, same codes stay.
  const callsBeforeActiveTick = R.newCalls.length;
  await T.loadDevices();
  assert.equal(R.newCalls.length, callsBeforeActiveTick, "active codes must not trigger a remint");
  assert.ok(R.statusCalls.indexOf("CCCCCCCC") >= 0 && R.statusCalls.indexOf("NNNNNNNN") >= 0,
    "active tick must still reconcile the current codes");
  html = bodyHtml(h);
  assert.ok(html.indexOf("CCCCCCCC") >= 0 && html.indexOf("NNNNNNNN") >= 0, "new codes remain on screen");
  assert.ok(html.indexOf("上一个配对码已被使用，已自动生成新码") >= 0, "flash line stays until its timer clears");

  // Manual 「换一个」 on the BROWSER card through the click delegation:
  // mints DDDDDDDD, swaps the flash to the regen-done copy, re-renders, and
  // re-enables the button. The machine card is untouched.
  const regenBtn = fakeButton({ pairRegen: "browser" });
  clickBody(h, regenBtn);
  await sleep(100);
  assert.equal(regenBtn.disabled, false, "regen button must be re-enabled after the click settles");
  html = bodyHtml(h);
  assert.ok(html.indexOf("DDDDDDDD") >= 0, "manual browser regen must render DDDDDDDD");
  assert.ok(html.indexOf("CCCCCCCC") < 0, "previous browser code must be gone after manual regen");
  assert.ok(html.indexOf("已生成新的配对码") >= 0, "regen-done flash must render");
  assert.ok(html.indexOf('data-pair-status="browser"') >= 0, "browser status hook remains");
  assert.ok(html.indexOf("NNNNNNNN") >= 0, "machine code must survive a browser-only regen");
  assert.ok(html.indexOf("上一个配对码已被使用，已自动生成新码") >= 0,
    "machine used-flash must survive the browser regen");
  assert.equal(R.newCalls.length, 5, "manual regen adds exactly one pair/new");
  assert.equal(R.newCalls[4].kind, "browser", "manual regen is a browser mint");
  assert.equal(R.newCalls[4].code, "DDDDDDDD");

  // Expired branch for the MACHINE card: NNNNNNNN ages past TTL → rotate to
  // PPPPPPPP with the expired copy (the used copy is terminal and differs).
  R.statusState["NNNNNNNN"] = "expired";
  await T.loadDevices();
  html = bodyHtml(h);
  assert.ok(html.indexOf("PPPPPPPP") >= 0, "expired machine code must rotate to PPPPPPPP");
  assert.ok(html.indexOf("NNNNNNNN") < 0, "expired machine code must leave the render");
  assert.ok(html.indexOf("配对码已过期，已自动生成新码") >= 0, "expired flash copy must render");
  assert.equal(R.newCalls.length, 6, "expired rotation adds one machine mint");

  // The reconciliation dedupe seam coalesces concurrent calls for the same
  // kind: two simultaneous invocations issue exactly one status request and
  // resolve to the same pairing entry; after settlement a later call polls
  // again. reconcilePairKind is itself async, so its returned promises are
  // distinct wrappers around the shared pairRecon[kind] in-flight promise.
  const beforeDedupe = R.statusCalls.length;
  const p1 = T.reconcilePairKind("browser");
  const p2 = T.reconcilePairKind("browser");
  const [r1, r2] = await Promise.all([p1, p2]);
  assert.equal(R.statusCalls.length, beforeDedupe + 1,
    "concurrent reconciles must share one status fetch");
  assert.equal(R.statusCalls[R.statusCalls.length - 1], "DDDDDDDD",
    "dedupe fetch must query the current browser code");
  assert.equal(r1 && r1.code, "DDDDDDDD", "first reconcile resolves to the current code");
  assert.equal(r2 && r2.code, "DDDDDDDD", "second reconcile resolves to the same current code");
  await sleep(20);
  await T.reconcilePairKind("browser");
  assert.equal(R.statusCalls.length, beforeDedupe + 2,
    "a post-settlement reconcile must issue a fresh status call");

  // Pairing QR: the hub renders /api/qr on the devices page and the mobile
  // connect sheet, each with its scan hint.
  html = bodyHtml(h);
  assert.ok(html.indexOf('src="/api/qr?text=') >= 0 && html.indexOf("用相机扫一下") >= 0, "devices page keeps the pairing QR and scan hint");
  const dlg = h.getEl("#mobile-connect-sheet");
  dlg.showModal = () => { dlg.open = true; };
  await T.openMobileConnectSheet();
  const sheet = h.getEl("#mc-body").innerHTML;
  assert.ok(sheet.indexOf('src="/api/qr?text=') >= 0 && sheet.indexOf("相机扫码即可") >= 0, "mobile connect sheet keeps the pairing QR and scan hint");

  console.log("pair-code-stale contract ok: source/css/i18n(13 dev.pair keys)/go-api/vm-rotation-click-expiry-dedupe/qr");
})().catch((e) => {
  console.error("PAIR_STALE_CONTRACT_FAIL:", (e && e.stack) || e);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("pair-code-stale frontend contract failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", strings.TrimSpace(string(out)))
}
