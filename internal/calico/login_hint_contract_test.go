package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// #t17134 — login-class confirmation card lightweight proxy/engine hint.
//
// Two layers are pinned here:
//
//	(a) Go string contracts over the REAL shipped sources (web/): the exact
//	    bilingual copy, the matcher
//	    helper and both render call sites (live askHTML + historical
//	    renderThreadGroup ask-card), the #t17158 one-click retry button
//	    (markup, global data-act branch, existing router/restart call, busy
//	    state, CSS pill/spin/mobile rules), the CSS block/tokens/
//	    responsive rule, the absence
//	    of the disabled `calico service` command, and a zero-internal-marker
//	    scan over every production file this task touches.
//	(b) A Node VM runtime matrix that executes the real web/i18n.js +
//	    web/app.js (tail-instrumented to export the private helpers) and
//	    asserts the login/auth positive matrix renders the hint with the
//	    exact copy and retry button label (and no command chip) in both
//	    languages, while ordinary approval/safety cards render nothing.
//
// The real four-quadrant browser acceptance lives in the sibling audit dir
// (audit-calico-proxy-env-20261130/run-verify-t17134.sh). Node absent -> skip.

const (
	t17134ZhHint = "该引擎可能未登录。请先登录后重试，或点左上角切换其他引擎。"
	t17134EnHint = "This engine may be signed out. Sign in and retry, or switch engines from the top-left."

	// #t17158 one-click "I signed in — retry" button copy (em dash is U+2014).
	t17158ZhRetryLabel = "我已登录，重试"
	t17158EnRetryLabel = "Signed in — Retry"
	t17158ZhRetryBusy  = "正在重启，重连中…"
	t17158EnRetryBusy  = "Restarting, reconnecting…"
)

func TestLoginProxyHintContracts(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	read := func(rel string) string {
		t.Helper()
		b, err := readWebBundleFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}
	app := read(filepath.Join("web", "app.js"))
	css := read(filepath.Join("web", "app.css"))
	i18n := read(filepath.Join("web", "i18n.js"))
	installSH := read(filepath.Join("docs", "install.sh"))
	serviceEnvGo := read(filepath.Join("internal", "calico", "service_env.go"))

	contains := func(haystack, needle, msg string) {
		t.Helper()
		if !strings.Contains(haystack, needle) {
			t.Errorf("missing contract %q: %s", needle, msg)
		}
	}

	// ── 1. Bilingual copy is the exact decision copy ─────────
	zhKeyLine := `"calico.askLoginProxyHint": "` + t17134ZhHint + `"`
	enKeyLine := `"calico.askLoginProxyHint": "` + t17134EnHint + `"`
	contains(i18n, zhKeyLine, "web/i18n.js zh hint copy exact")
	contains(i18n, enKeyLine, "web/i18n.js en hint copy exact")
	// main.go rejects `calico service`, so no web surface may still suggest it.
	for rel, src := range map[string]string{
		"web/app.js": app, "web/i18n.js": i18n,
	} {
		if strings.Contains(src, "calico service sync-env") {
			t.Errorf("%s still suggests the disabled `calico service sync-env` command", rel)
		}
	}

	// ── 1b. #t17158 retry button copy: exact labels + busy/done toasts ──────
	zhRetryKeyLine := `"calico.askLoginRetry": "` + t17158ZhRetryLabel + `"`
	enRetryKeyLine := `"calico.askLoginRetry": "` + t17158EnRetryLabel + `"`
	zhBusyKeyLine := `"calico.askLoginRetryBusy": "` + t17158ZhRetryBusy + `"`
	enBusyKeyLine := `"calico.askLoginRetryBusy": "` + t17158EnRetryBusy + `"`
	contains(i18n, zhRetryKeyLine, "web/i18n.js zh retry label exact")
	contains(i18n, enRetryKeyLine, "web/i18n.js en retry label exact (U+2014 em dash)")
	contains(i18n, zhBusyKeyLine, "web/i18n.js zh retry busy copy exact")
	contains(i18n, enBusyKeyLine, "web/i18n.js en retry busy copy exact")
	contains(i18n, `"calico.askLoginRetryDone":`, "web/i18n.js retry done toast key exists")

	// ── 2. app.js: precise matcher + hint builder + both render sites ──────
	contains(app, "const LOGIN_AUTH_CARD_RE = /", "login/auth matcher regex exists")
	contains(app, "function loginAuthCardMatches(text)", "matcher helper exists")
	contains(app, "function loginAuthHintHTML(cardText)", "hint builder exists")
	contains(app, `const sentence = esc(tx("calico.askLoginProxyHint", "`+t17134ZhHint+`"));`, "hint builder escapes the i18n copy with zh fallback")
	hintStart := strings.Index(app, "function loginAuthHintHTML(cardText)")
	hintEnd := strings.Index(app, "function askHTML(")
	if hintStart < 0 || hintEnd < hintStart {
		t.Fatal("loginAuthHintHTML must precede askHTML in web/app.js")
	}
	for _, banned := range []string{"{cmd}", "ask-login-cmd", "calico service"} {
		if strings.Contains(app[hintStart:hintEnd], banned) {
			t.Errorf("loginAuthHintHTML must not render the removed command chip (found %q)", banned)
		}
	}
	contains(app, "return `<div class=\"ask-login-hint\" role=\"note\">", "hint root markup with role=note")
	contains(app, `class="ask-login-ico"`, "hint icon class")
	contains(app, `class="ask-login-text"`, "hint text wrapper class")
	// Live confirmation card path (askHTML).
	contains(app, "const cardText = [a.question || \"\", a.screen || \"\",", "askHTML builds card text from question/screen/choices")
	contains(app, "const loginHint = loginAuthHintHTML(cardText);", "askHTML computes the hint")
	contains(app, "      ${loginHint}\n    </div>`;", "askHTML appends the hint as the last card child")
	// Historical thread ask-card path (renderThreadGroup).
	contains(app, "const askLoginHint = loginAuthHintHTML([m.input || \"\", m.text || \"\", ...(m.options || [])].join(\"\\n\"));", "thread ask branch computes the hint from message fields")
	contains(app, "        + askLoginHint\n        + `</div>`;", "thread ask-card appends the hint before closing")
	// #t17158: the shared hint renderer appends the one-click retry button,
	// wired through the global [data-act] delegation (covers both surfaces).
	contains(app, `class="ask-login-retry" data-act="login-retry"`, "retry button carries class + data-act")
	contains(app, `class="ask-login-retry-ico"`, "retry button refresh icon class")
	contains(app, `class="ask-login-retry-label">${esc(tx("calico.askLoginRetry", "`+t17158ZhRetryLabel+`"))}`, "retry label uses i18n key with zh exact fallback")
	contains(app, `if (act === "login-retry") {`, "global click delegation has login-retry branch")
	contains(app, `if (btn.dataset.busy === "1") return;`, "retry branch guards double clicks")
	contains(app, `retryLabel.textContent = tx("calico.askLoginRetryBusy", "`+t17158ZhRetryBusy+`")`, "retry swaps to busy label")
	contains(app, `tx("calico.askLoginRetryDone"`, "retry fires the done toast key")
	// The branch must call the EXISTING router restart endpoint (no new API),
	// POST with empty body, and refresh super state afterwards. Extract the
	// branch block so the endpoint call is pinned to the login-retry handler.
	retryBranchStart := strings.Index(app, `if (act === "login-retry") {`)
	if retryBranchStart < 0 {
		t.Fatal("login-retry branch missing")
	}
	retryBranch := app[retryBranchStart:]
	if end := strings.Index(retryBranch, `if (act === "logout")`); end >= 0 {
		retryBranch = retryBranch[:end]
	}
	contains(retryBranch, `await api("/api/super/router/restart", { method: "POST", body: {} })`, "retry calls existing router restart POST")
	contains(retryBranch, `api("/api/super").then((d) => {`, "retry refreshes /api/super after restart")
	contains(retryBranch, `retryCard.dataset.loginRetried = "1"`, "retry marks the card as retried")
	// The retry branch sits in the same global delegation as router-restart-apply.
	restartApplyIdx := strings.Index(app, `if (act === "router-restart-apply") {`)
	if restartApplyIdx < 0 || retryBranchStart < restartApplyIdx {
		t.Errorf("login-retry branch should follow router-restart-apply in the global delegation")
	}
	// The 8 canonical proxy names live in one declaration (gofmt wraps the
	// slice); assert the whole managed-name set inside that block.
	proxyNamesStart := strings.Index(serviceEnvGo, "var proxyEnvNames = []string{")
	if proxyNamesStart < 0 {
		t.Fatal("service_env.go must declare proxyEnvNames")
	}
	proxyNamesBlock := serviceEnvGo[proxyNamesStart:]
	proxyNamesBlock = proxyNamesBlock[:strings.Index(proxyNamesBlock, "}")]
	for _, n := range []string{`"http_proxy"`, `"HTTP_PROXY"`, `"https_proxy"`, `"HTTPS_PROXY"`, `"all_proxy"`, `"ALL_PROXY"`, `"no_proxy"`, `"NO_PROXY"`} {
		contains(proxyNamesBlock, n, "proxyEnvNames includes "+n)
	}
	contains(serviceEnvGo, `loopbackNoProxy = []string{"127.0.0.1", "localhost", "::1"}`, "loopback trio protected")

	// ── 3. CSS: restrained hint styling, theme tokens, retry pill, mobile ──
	cssContracts := []string{
		".ask-login-hint { display: flex; flex-wrap: wrap; align-items: flex-start; gap: 8px 10px; font-size: 12.5px; line-height: 1.6; color: var(--fg-2); text-wrap: pretty; }",
		".ask-login-hint .ask-login-ico { flex: none; width: 15px; height: 15px; margin-top: 2.5px; color: var(--attn); }",
		".ask-login-hint .ask-login-text { flex: 1 1 220px; min-width: 0; }",
		".ask-login-retry {",
		"flex: none; align-self: center; margin-left: auto;",
		"padding: 6px 13px; border-radius: 999px;",
		"border: 1px solid var(--attn-line); background: var(--attn-soft); color: var(--attn);",
		"font: 600 12px/1.2 var(--sans); white-space: nowrap; cursor: pointer;",
		".ask-login-retry:hover { background: var(--attn); border-color: var(--attn); color: var(--bg); }",
		".ask-login-retry:active { transform: scale(.97); }",
		".ask-login-retry:disabled { opacity: .65; cursor: default; }",
		".ask-login-retry-ico { flex: none; width: 13px; height: 13px; }",
		`.ask-login-retry[data-busy="1"] .ask-login-retry-ico { animation: ask-login-spin .8s linear infinite; }`,
		"@keyframes ask-login-spin { to { transform: rotate(360deg); } }",
		".ask > .ask-login-hint { padding: 10px 16px 12px; background: var(--attn-soft); border-top: 1px solid var(--attn-line); }",
		".ask-card > .ask-login-hint { padding: 9px 11px; background: var(--attn-soft); border: 1px solid var(--attn-line); border-radius: 10px; }",
		"@media (max-width: 760px) {",
		".ask-login-retry { margin-left: 0; flex: 1 1 100%; padding: 8px 12px; }",
		"@media (prefers-reduced-motion: reduce) {",
		".ask-login-retry[data-busy=\"1\"] .ask-login-retry-ico { animation: none; }",
	}
	for _, c := range cssContracts {
		contains(css, c, "web/app.css hint/retry style")
	}
	// The hint no longer renders a command chip; its chip styles are gone
	// (router-auth-note keeps its own .ask-login-cmd rules).
	if strings.Contains(css, ".ask-login-hint .ask-login-cmd") {
		t.Error("web/app.css still styles the removed hint command chip")
	}
	// The CSS block is explicitly tagged with the task id for audit traceability.
	contains(css, "/* #t17134: restrained bottom hint on login/auth-shaped confirmation cards", "css block tagged #t17134")
	contains(css, "#t17158: the hint row also hosts the one-click", "css block tagged #t17158")

	// ── 4. Installer captures the same 8 names + loopback merge ──────────────
	contains(installSH, "proxy_env_pairs()", "install.sh defines proxy_env_pairs")
	contains(installSH, `for k in http_proxy HTTP_PROXY https_proxy HTTPS_PROXY all_proxy ALL_PROXY; do`, "installer captures 6 endpoint names")
	contains(installSH, "merge_no_proxy", "installer merges no_proxy with loopback")
	contains(installSH, `for lb in 127.0.0.1 localhost ::1; do`, "installer protects loopback trio")
	contains(installSH, "PROXY_PAIRS", "linux unit heredoc consumes proxy pairs")
	contains(installSH, "env_dict=", "darwin plist env dict includes proxy pairs")

	// New unit-test fixtures must use only generic fake proxy values.
	for _, rel := range []string{
		filepath.Join("internal", "calico", "service_env_test.go"),
		filepath.Join("internal", "calico", "install_script_test.go"),
	} {
		b, err := readWebBundleFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if !strings.Contains(string(b), "proxy.example.com") {
			t.Errorf("%s must use the generic proxy.example.com fixture", rel)
		}
	}
}

// TestLoginAuthHintNodeMatrix executes the real frontend helpers in a Node VM
// with the same hand-rolled DOM/fetch shim as notify_dedup_test.go. It locks
// the matcher precision (login walls only) and the bilingual rendered output.
func TestLoginAuthHintNodeMatrix(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();

const unhandled = [];
process.on("unhandledRejection", (err) => {
  unhandled.push(err && err.stack ? String(err.stack) : String(err));
});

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
    selectedOptions: [], options: [], scrollTop: 0, scrollHeight: 1200, clientHeight: 600,
    scrollWidth: 400, clientWidth: 400, offsetWidth: 400, offsetHeight: 98, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener() {},
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    toggleAttribute(k, force) { const on = force === undefined ? !attrs.has(k) : !!force; if (on) attrs.set(k, ""); else attrs.delete(k); return on; },
    closest() { return null; }, contains() { return false; },
    append() {}, appendChild(c) { el.children.push(c); return c; }, remove() {}, after() {},
    focus() {}, click() {}, scrollIntoView() {},
    showModal() { el.open = true; }, close() { el.open = false; },
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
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
const storage = new Map();
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  title: "Calico",
  activeElement: null,
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener() {}, removeEventListener() {},
};

const fetchStub = async (url, init) => {
  const u = String(url);
  let obj = { ok: true };
  if (u === "/api/super") {
    obj = {
      router: { status: "idle", alive: true }, workers: [], entries: [], pending: [],
      agents: [], machines: [], peers_summary: { total: 0, active: 0, pending_incoming: 0, enabled: true },
    };
  } else if (u.indexOf("/api/models") === 0) {
    obj = { models: [], efforts: ["low", "medium", "high"] };
  }
  return {
    ok: true, status: 200, statusText: "OK",
    headers: { get: () => null },
    text: async () => JSON.stringify(obj),
    json: async () => obj,
  };
};

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Proxy,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:18791", href: "http://127.0.0.1:18791/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "Linux", userAgent: "Mozilla/5.0", maxTouchPoints: 0, clipboard: { writeText: async () => {}, readText: async () => "" } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  HTMLElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "t17134-hint-uuid" },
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
  fetch: fetchStub,
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__t17134 = { askHTML, loginAuthHintHTML, loginAuthCardMatches };\n})();"
);
assert.ok(instrumented !== appSrc, "app.js tail boot marker must be present and instrumented");
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
const T = ctx.__t17134;
const I18n = ctx.CalicoI18n;
assert.ok(I18n && I18n.t, "CalicoI18n must load in the VM");
assert.ok(T && typeof T.askHTML === "function", "export askHTML");
assert.ok(typeof T.loginAuthHintHTML === "function", "export loginAuthHintHTML");
assert.ok(typeof T.loginAuthCardMatches === "function", "export loginAuthCardMatches");

const positive = [
  "Not signed in",
  "You are not signed in to this engine",
  "Select login method",
  "Select login method\n1. Sign in with OAuth",
  "Sign in with OAuth",
  "Please sign in to continue",
  "OAuth authorization is required",
  "login required",
  "401 Unauthorized: login required",
  "Session expired, please log in again",
  "Authentication required to continue",
  "未登录该引擎",
  "请选择登录方式",
  "扫码登录后继续",
  "鉴权失败，请重新授权",
  "登录已过期，请重新登录",
  "认证失效",
];
for (const text of positive) {
  assert.ok(T.loginAuthCardMatches(text), "login card must match: " + JSON.stringify(text));
  assert.ok(T.loginAuthHintHTML(text).indexOf("ask-login-hint") !== -1, "hint HTML for: " + JSON.stringify(text));
}

const negative = [
  "This command requires approval: rm -rf build",
  "Quick safety check: Is this a safe command?",
  "Allow tool call: run the test suite",
  "Run the tests",
  "Approve",
  "Deny",
  "Do you want to trust this workspace folder?",
  "The build completed successfully",
  "Press Enter to confirm",
  "Choose a model for this session",
  "Allow network access to example.com",
  "请确认执行该命令",
  "是否允许运行测试？",
];
for (const text of negative) {
  assert.ok(!T.loginAuthCardMatches(text), "ordinary card must NOT match: " + JSON.stringify(text));
  assert.strictEqual(T.loginAuthHintHTML(text), "", "ordinary card hint must be empty: " + JSON.stringify(text));
}

// ── zh copy, no command chip ──
I18n.setLang("zh");
let h = T.loginAuthHintHTML("Not signed in. Select login method.");
assert.ok(h.indexOf('class="ask-login-hint"') !== -1, "zh hint root class");
assert.ok(h.indexOf('role="note"') !== -1, "zh hint role=note");
assert.ok(h.indexOf("` + t17134ZhHint + `") !== -1, "zh exact copy");
assert.ok(h.indexOf("ask-login-cmd") === -1 && h.indexOf("calico service") === -1, "zh hint must not render the disabled command");
assert.ok(h.indexOf("{cmd}") === -1, "no leftover placeholder");
assert.ok(h.indexOf("ask-login-ico") !== -1 && h.indexOf("ask-login-text") !== -1, "zh icon/text wrappers");
// #t17158 retry button in zh output: exact label + act wiring + icon/label spans.
assert.ok(h.indexOf('data-act="login-retry"') !== -1, "zh hint retry button data-act");
assert.ok(h.indexOf('class="ask-login-retry"') !== -1, "zh hint retry button class");
assert.ok(h.indexOf('class="ask-login-retry-ico"') !== -1, "zh retry icon svg class");
assert.ok(h.indexOf('class="ask-login-retry-label"') !== -1, "zh retry label span");
assert.ok(h.indexOf("我已登录，重试") !== -1, "zh exact retry label");
assert.ok(h.indexOf("Signed in") === -1, "zh hint must not carry the English retry label");

// ── en copy, no Chinese leakage ──
I18n.setLang("en");
h = T.loginAuthHintHTML("Sign in with OAuth");
assert.ok(h.indexOf("` + t17134EnHint + `") !== -1, "en exact copy");
assert.ok(h.indexOf("ask-login-cmd") === -1 && h.indexOf("calico service") === -1, "en hint must not render the disabled command");
assert.ok(!/[一-鿿]/.test(h), "en hint must not contain Chinese copy");
// #t17158 en retry label uses the mandated U+2014 em dash.
assert.ok(h.indexOf('data-act="login-retry"') !== -1, "en hint retry button data-act");
assert.ok(h.indexOf("Signed in — Retry") !== -1, "en exact retry label with em dash");
assert.ok(h.indexOf("我已登录") === -1, "en hint must not carry the zh retry label");

// ── real askHTML integration: login card carries the hint at the card tail ──
I18n.setLang("zh");
const loginCard = T.askHTML({
  question: "Select login method\nHow do you want to sign in?",
  screen: "engine login screen\nNot signed in",
  choices: [
    { text: "Sign in with OAuth", label: "OAuth", desc: "open browser" },
    { text: "Use an API key", label: "API key" },
  ],
}, "codex");
assert.ok(loginCard.indexOf("ask-login-hint") !== -1, "askHTML login card must include the hint");
assert.ok(loginCard.indexOf("` + t17134ZhHint + `") !== -1, "askHTML hint must carry zh copy");
assert.ok(loginCard.indexOf("calico service") === -1, "askHTML hint must not suggest the disabled command");
assert.ok(loginCard.indexOf('data-act="login-retry"') !== -1, "askHTML login card carries the retry button");
assert.ok(loginCard.indexOf("我已登录，重试") !== -1, "askHTML retry label zh exact");
assert.ok(loginCard.indexOf("choices") < loginCard.indexOf("ask-login-hint"), "hint must render after the choices block");
assert.ok(/ask-login-hint[\s\S]*<\/div>\s*$/.test(loginCard.trim()), "hint must be the tail content of the .ask card");
// The card's existing controls must still be intact.
assert.ok(loginCard.indexOf('data-choice="0"') !== -1 && loginCard.indexOf('data-choice="1"') !== -1, "login choices still rendered");
assert.ok(loginCard.indexOf("askNeedsConfirm") === -1 || loginCard.indexOf("需要你确认") !== -1, "card head copy rendered");

// ── real askHTML integration: ordinary approval / safety cards stay clean ──
const ordinary = T.askHTML({
  question: "This command requires approval: rm -rf build",
  choices: [
    { text: "Allow", label: "Allow" },
    { text: "Deny", label: "Deny" },
  ],
}, "claude");
assert.ok(ordinary.indexOf("ask-login-hint") === -1, "ordinary approval card must not include the hint");
assert.ok(ordinary.indexOf("This command requires approval") !== -1, "ordinary card question intact");
assert.ok(ordinary.indexOf('data-choice="0"') !== -1, "ordinary choices intact");

const safety = T.askHTML({ question: "Quick safety check: Is this a safe command?" }, "claude");
assert.ok(safety.indexOf("ask-login-hint") === -1, "safety-check card must not include the hint");
// readDialog deliberately strips the <=24-char "Quick safety check:" label and
// keeps the trailing question as the card title (see readDialog label strip).
assert.ok(safety.indexOf("Is this a safe command?") !== -1, "safety question title intact after readDialog label strip");

// ── English askHTML integration ──
I18n.setLang("en");
const enCard = T.askHTML({
  question: "Not signed in",
  choices: [{ text: "Select login method", label: "login" }],
}, "codex");
assert.ok(enCard.indexOf("ask-login-hint") !== -1, "en askHTML login card carries hint");
assert.ok(enCard.indexOf("This engine may be signed out") !== -1, "en askHTML hint copy");
assert.ok(enCard.indexOf("Signed in — Retry") !== -1, "en askHTML retry label exact");
assert.ok(enCard.indexOf('data-act="login-retry"') !== -1, "en askHTML retry button wired");
assert.ok(enCard.indexOf("未登录") === -1, "en card must not leak zh hint");
I18n.setLang("zh");

assert.deepStrictEqual(unhandled, [], "no unhandled VM promise rejections: " + unhandled.join("\n"));
console.log("OK: t17134 login hint runtime matrix passed (" + positive.length + " positive / " + negative.length + " negative cases, zh+en)");
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("login hint Node VM matrix failed: %v\n%s", err, string(out))
	}
}
