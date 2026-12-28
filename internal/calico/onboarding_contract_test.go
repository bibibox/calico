package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWebOnboardingStyleAContracts pins the #t16604 Style A centered
// frameless onboarding wiring (web/app.js + app.css + i18n.js + index.html
// boot watchdog from #t16637) and the additive Go API contract in
// onboarding.go / superapi.go. It also runs the real app.js IIFE in a Node VM
// with a mocked DOM and programmable fetch to render all four phases and drive
// the launch/rescan actions, asserting the exact request bodies. The browser
// matrix in the verify harness then exercises real clicks, themes and the
// watchdog abort/reload flow.
func TestWebOnboardingStyleAContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
(async () => {
  const fs = require("fs");
  const vm = require("vm");
  const assert = require("assert");

  const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
  const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
  const htmlSrc = fs.readFileSync("web/index.html", "utf8");
  const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
  const onbGo = fs.readFileSync("internal/calico/onboarding.go", "utf8");
  const supGo = fs.readFileSync("internal/calico/superapi.go", "utf8");
  const srvGo = fs.readFileSync("internal/calico/server.go", "utf8");
  const superGo = fs.readFileSync("internal/calico/super.go", "utf8");
  const engGo = fs.readFileSync("internal/calico/engine_switch.go", "utf8");

  // ─── A. app.js module + integration contract ───────────────────────────
  for (const fn of [
    "const onb = {",
    "function onbPhase()",
    "function onbActive(historyFree)",
    "function onbHistoryFree(entries)",
    "async function loadOnboarding(force, silent)",
    "function renderOnboardingItem()",
    "function onbRenderReady(enterCls)",
    "function onbRenderPick(enterCls)",
    "function onbRenderNone(enterCls)",
    "function onbRenderFail(enterCls)",
    "function onbRetryHint(code, kind)",
    "function onbEnsureBound()",
    "async function onbThreadClick(e)",
    "function onbOpenHeadPop()",
    "async function onbLaunchEngine(kind, model, opts = {})",
    "async function onbRetryLaunch()",
    "async function onbRescan()",
    "function applyOnbComposer(phase)",
    "function onbItemSig()",
    "function onbDiagnosticText()",
  ]) {
    assert.ok(appSrc.includes(fn), "missing onboarding symbol: " + fn);
  }
  for (const hook of [
    "data-onb-open-pop", "data-onb-select", "data-onb-model", "data-onb-launch",
    "data-onb-quick-launch", "data-onb-copy-cli", "data-onb-guide-cli", "data-onb-goto-pick",
    "data-onb-rescan", "data-onb-copy-diag", "data-onb-switch-recover", "data-onb-retry",
  ]) {
    assert.ok(appSrc.includes(hook), "missing DOM hook " + hook);
  }
  // API contracts: aggregate + rescan + reused confirmed switch/restart.
  assert.ok(appSrc.includes('api("/api/super/onboarding", { timeout: 8000 })'),
    "aggregate GET must be bounded by an 8s timeout");
  assert.ok(appSrc.includes("for (let attempt = 0; attempt < 2; attempt += 1)"),
    "aggregate GET must retry exactly once before falling back");
  assert.ok(appSrc.includes('api("/api/super/onboarding/detect", { method: "POST" })'), "must POST /api/super/onboarding/detect");
  assert.ok(appSrc.includes('body: { kind: wk, model: model || "", effort: "", confirm: true }'),
    "launch must POST the confirmed engine contract with empty effort");
  assert.ok(appSrc.includes('api("/api/super/router/restart", { method: "POST", body: {} })'),
    "retry must POST /api/super/router/restart");
  // Ready pill drives the REAL header popover trigger (native popover path).
  assert.ok(appSrc.includes("const btn = chpBtnEl();") && appSrc.includes("btn.click()"),
    "ready pill must click the canonical #calico-head-btn");
  assert.ok(appSrc.includes("chpPopEl()") && appSrc.includes('pop.showPopover()'),
    "ready pill must fall back to showPopover");
  // Idea buttons keep the existing [data-idea] delegation (no competing handler).
  assert.ok(appSrc.includes('class="idea-btn" data-idea="${esc(tx(idea.promptKey, idea.promptZh))}"'),
    "ready ideas must render data-idea prompts through the existing delegation");
  // #t16826: the old full-width rows carried a trailing remote arrow SVG; the
  // new centered capsules are label-only and the arrow constant must be gone.
  assert.ok(!appSrc.includes("ONB_ARROW_SVG") && !appSrc.includes("idea-btn-arrow"),
    "ready ideas must not render the legacy trailing arrow");
  // Activation gate: real calico view, past pre-auth cache boot, history-free, not topic-filtered.
  assert.ok(appSrc.includes('const onbHistoryFreeNow = onbHistoryFree(rawEntries);'), "must compute history-free gate");
  assert.ok(appSrc.includes('const onbActiveNow = !topicFiltered && view === "calico" && !cachePreAuth && onbActive(onbHistoryFreeNow);'),
    "activation must require !topicFiltered, view=calico, !cachePreAuth and history-free");
  assert.ok(appSrc.includes("if (onbActiveNow && onb.loadState === \"\") loadOnboarding();"),
    "must lazy-load the aggregate on first active render");
  assert.ok(appSrc.includes("applyOnbComposer(onbActiveNow ? onbPhase() : \"inactive\");"),
    "every render must sync the marker-owned composer gate");
  assert.ok(appSrc.includes('onbActiveNow ? onbBodyPart() : "onb-off"'), "body key must include the onboarding fingerprint");
  assert.ok(appSrc.includes('key: "__onboarding__"') && appSrc.includes("render: renderOnboardingItem"),
    "empty chat must mount the single __onboarding__ item");
  assert.ok(appSrc.includes('} else if (isEmptyChat) {\n        items.push({\n          key: "__hello__",'),
    "legacy hello must remain the fallback for inactive/non-empty renders");
  // Stable code map drives all localized fail copies (no dynamic tx key concatenation).
  for (const code of ["not_installed", "auth", "rate", "quota", "network", "launch_failed", "unknown"]) {
    assert.ok(appSrc.includes('"' + code + '"'), "onb code map missing " + code);
  }
  // Stale-error guard for launch/retry watcher.
  assert.ok(appSrc.includes("launchErrSig") && appSrc.includes("sig !== onb.launchErrSig"),
    "launch watcher must ignore the pre-launch stale router error signature");
  // app.js gives the watchdog more time as it runs, and calls it off once a page shows.
  assert.ok(appSrc.includes('try { window.__calicoBootWatchdog?.extend?.(15000); } catch {}'),
    "app.js must extend the boot watchdog immediately on execution");
  // The details toggle event is non-bubbling in Chromium/Firefox; the
  // thread delegate must subscribe in capture phase so onb.diagOpen survives
  // the re-renders that rebuild the details element (copy-diag / launch / alt).
  assert.ok(/box\.addEventListener\("toggle", \(e\) => \{[\s\S]*?\}, true\);/.test(appSrc),
    "details toggle delegate must be registered with capture=true");

  // ─── B. index.html boot watchdog (#t16637) ───────────────────────────
  for (const needle of [
    'box.id = "boot-watchdog"', "boot-watchdog-reload", "__calicoBootWatchdog",
    "TIMEOUT_MS = 5000", 'box.setAttribute("role", "alert")',
    "页面资源加载失败", "Failed to load Calico",
    "重新加载", "Reload", "location.reload()",
    'rootVisible("app")', 'rootVisible("login")',
    ':root[data-theme="dark"] #boot-watchdog',
    ':root:not([data-theme="light"]) #boot-watchdog',
    "watchdogLang",
  ]) {
    assert.ok(htmlSrc.includes(needle), "index.html watchdog missing: " + needle);
  }
  // The watchdog block must precede the bundle script so the timer is armed
  // before /app.js is requested.
  const wdPos = htmlSrc.indexOf("__calicoBootWatchdog");
  const appJsPos = htmlSrc.indexOf('src="/app.js"');
  assert.ok(wdPos > 0 && appJsPos > wdPos, "watchdog inline block must appear before /app.js script tag");

  // ─── C. CSS contract ────────────────────────────────────────────────────
  for (const sel of [
    ".onb-shell", ".onb-shell.is-ready-shell", ".onb-surface", ".onb-mark-wrap",
    ".onb-mark-wrap.is-lg", ".onb-mark-wrap.is-muted", ".onb-head-center",
    ".onb-head-left", ".onb-title", ".onb-sub", ".onb-ready-sub",
    ".ready-status-btn", ".ready-engine-name", ".ready-switch-hint", ".onb-chev",
    ".ready-ideas", ".onb-shell .idea-btn", ".onb-shell .idea-btn:hover",
    ".onb-shell .idea-btn:focus-visible", ".onb-loading-row",
    ".btn-spin", "@keyframes onb-spin", "@keyframes onb-enter",
    ".engine-list", ".engine-row", ".engine-row.is-selected", ".engine-row-btn",
    ".radio-circle", ".engine-info", ".engine-name-line", ".engine-name",
    ".engine-cmd", ".engine-rec-pill", ".engine-sub", ".engine-state-tag",
    ".engine-models-bar", ".engine-models-label", ".model-chip",
    '.model-chip[aria-pressed="true"]',
    ".onb-foot", ".onb-foot-note", ".onb-shell .btn.sm",
    ".cli-list", ".cli-row", ".cli-left", ".cli-text", ".cli-name-row",
    ".cli-name", ".cli-bin", ".cli-status-txt", ".cli-copy-btn", ".cli-copy-btn.is-copied",
    ".cli-state-ok", ".cli-desktop-hint", ".cli-guide", ".cli-guide-btn",
    ".cli-found-banner", ".cli-found-msg",
    ".err-pill", ".tech-details", ".tech-details > summary", ".tech-pre",
    ".tech-foot", ".tech-hint", ".alt-section", ".alt-label", ".alt-grid",
    ".alt-btn", ".alt-btn.is-primary-alt", ".alt-btn-left", ".alt-btn-txt",
    ".alt-btn-name", ".alt-btn-sub", ".alt-btn-cta", ".alt-btn.is-alt-active",
    ".alt-cta-spin", ".tech-foot code.tech-cmd", ".fail-actions",
    ".composer.is-onb-gated",
  ]) {
    assert.ok(cssSrc.includes(sel), "app.css missing selector/rule: " + sel);
  }
  // Entrance motion is gated behind reduced-motion: no-preference and the
  // reduced block disables the entrance/spinner.
  const onbCssAll = cssSrc.slice(cssSrc.indexOf("#t16604 Style A"));
  assert.match(onbCssAll, /@media \(prefers-reduced-motion: no-preference\) \{[\s\S]*?\.onb-shell\.is-entering\s*\{\s*animation:\s*onb-enter\s+\.42s/,
    "onb enter animation must be motion-gated");
  assert.ok(cssSrc.includes("@media (prefers-reduced-motion: reduce) {\n  .onb-shell.is-entering { animation: none; }\n  .btn-spin { animation: none; }\n}"),
    "reduced-motion block must disable onb entrance and spinner");
  // Mobile stacking for the foot CTA and fail actions.
  assert.ok(cssSrc.includes("@media (max-width: 640px)"), "must ship a <=640px onboarding media block");
  assert.match(cssSrc, /\.onb-foot \{ flex-direction: column; align-items: stretch; \}/,
    "mobile foot must stack and stretch the primary CTA");
  // Theme tokens only (no hardcoded theme colors in the onboarding section).
  const onbCss = cssSrc.slice(cssSrc.indexOf("#t16604 Style A"));
  assert.ok(onbCss.includes("var(--danger-soft)") && onbCss.includes("var(--ok-soft)")
    && onbCss.includes("color-mix(in srgb, var(--danger) 30%"), "fail/none surfaces must use theme tokens");

  // #t16826 ready ideas: a centered wrapping flex measure of three ultra-light
  // outline capsules, replacing the old full-width divider rows + trailing arrow.
  const readyIdeasRule = onbCss.match(/\.ready-ideas\s*\{([^}]*)\}/);
  assert.ok(readyIdeasRule, "must ship the .ready-ideas container rule");
  for (const decl of [
    "margin: 24px auto 0", "max-width: 560px", "display: flex",
    "flex-wrap: wrap", "justify-content: center", "align-items: center", "gap: 9px",
  ]) {
    assert.ok(readyIdeasRule[1].includes(decl), ".ready-ideas must declare " + decl);
  }
  // Anchor on the rule body that actually carries the capsule skin (the shared
  // motion selector list also mentions .onb-shell .idea-btn).
  const ideaBtnRule = onbCss.match(/\.onb-shell \.idea-btn\s*\{([^}]*?border-radius:\s*999px;[^}]*)\}/);
  assert.ok(ideaBtnRule, "must ship the .onb-shell .idea-btn capsule rule");
  for (const decl of [
    "display: inline-flex", "justify-content: center", "min-width: 0",
    "max-width: 100%", "padding: 8px 15px", "border: 1px solid var(--line)",
    "border-radius: 999px", "background: transparent", "font-size: 13px",
    "text-align: center",
  ]) {
    assert.ok(ideaBtnRule[1].includes(decl), ".idea-btn capsule must declare " + decl);
  }
  assert.ok(onbCss.includes(".onb-shell .idea-btn:hover")
    && onbCss.includes("background: var(--bg-2)")
    && onbCss.includes("border-color: var(--line-2)"),
    "capsule hover must repaint the faint wash and brighten the border via tokens");
  assert.ok(!onbCss.includes("idea-btn-arrow"), "legacy .idea-btn-arrow rule must be removed");
  assert.ok(!/\.onb-shell \.idea-btn\s*\{[^}]*border-bottom/.test(onbCss),
    "capsules must not carry the old full-width divider border");
  assert.match(cssSrc, /@media \(max-width: 640px\) \{[\s\S]*?\.ready-ideas \{ gap: 8px; \}[\s\S]*?\.onb-shell \.idea-btn \{ padding: 7px 13px; \}/,
    "mobile media block must tighten the pill gap and padding");

  // ─── D. i18n: every onb key referenced from app.js is bilingual + parity ─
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
  const usedKeys = new Set([...appSrc.matchAll(/["'](calico\.onb\.[A-Za-z0-9_.]+)["']/g)].map((m) => m[1]));
  assert.ok(usedKeys.size >= 80, "expected ~87 referenced onb keys, got " + usedKeys.size);
  for (const k of usedKeys) {
    assert.ok(Object.prototype.hasOwnProperty.call(I.D.zh, k), "missing zh i18n key " + k);
    assert.ok(Object.prototype.hasOwnProperty.call(I.D.en, k), "missing en i18n key " + k);
    const zp = [...String(I.D.zh[k]).matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort();
    const ep = [...String(I.D.en[k]).matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort();
    assert.deepEqual(zp, ep, "placeholder parity mismatch for " + k);
  }
  // Exact approved copies (prototype / task mandate).
  assert.equal(I.D.zh["calico.onb.launch"], "用它启动 {assistant}");
  assert.equal(I.D.zh["calico.onb.failBadge.auth"], "凭据已过期");
  assert.equal(I.D.zh["calico.onb.failTitle.auth"], "{engine} 登录态已过期");
  assert.equal(I.D.zh["calico.onb.launchStarting"], "正在启动…");
  assert.equal(I.D.en["calico.onb.launchStarting"], "Starting…");
  assert.equal(I.D.zh["calico.onb.readyPrefix"], "{assistant} 已就绪");
  assert.equal(I.D.zh["calico.onb.idea1Prompt"], "帮我同时做两件事：一边看当前项目最近的改动和未解决的报错，一边查一下待办里今天最紧要的事项，两路做完合一份简短结论给我。");
  assert.equal(I.D.zh["calico.onb.idea2Prompt"], "帮我设一个 30 分钟后的提醒：到时候检查一下当前项目里还在跑的任务或未提交的改动，有需要处理的直接提醒我，没事就静默跳过。");
  assert.equal(I.D.zh["calico.onb.idea3Prompt"], "记住两条我的习惯，写进长期记忆：以后汇报先给结论再给细节；改完代码先自己跑验证，没把握的改动先问我再动手。");
  assert.equal(I.D.zh["calico.onb.composer.pick"], "选好引擎并启动后，即可在这里直接对话…");
  assert.ok(I.D.en["calico.onb.idea1Prompt"].includes("two checks in parallel"), "en idea1 prompt must match approved parallel-check intent");
  assert.ok(I.D.en["calico.onb.idea2Prompt"].includes("in 30 minutes") && !/morning brief/i.test(I.D.en["calico.onb.idea2Prompt"]), "en idea2 prompt must be an on-demand reminder that does not collide with default morning brief");
  // #t16878: the zero-CLI subtitle must point out desktop App != CLI in both
  // locales, and the desktop-probe / no-command guide copies must be pinned.
  assert.ok(I.D.zh["calico.onb.noneSub"].includes("桌面端 App")
    && I.D.zh["calico.onb.noneSub"].includes("命令行驱动 Agent")
    && I.D.zh["calico.onb.noneSub"].includes("重新检测"),
    "zh noneSub must explain desktop app vs CLI and point to rescan");
  assert.ok(/command line/i.test(I.D.en["calico.onb.noneSub"])
    && /desktop app or IDE/i.test(I.D.en["calico.onb.noneSub"])
    && /Detect again/i.test(I.D.en["calico.onb.noneSub"]),
    "en noneSub must explain CLI vs desktop app and point to detect");
  assert.equal(I.D.zh["calico.onb.desktopHint"], "检测到已装桌面端，仍需安装 CLI");
  assert.equal(I.D.en["calico.onb.desktopHint"], "Desktop app found — CLI still required");
  assert.equal(I.D.zh["calico.onb.guideBtn"], "查看安装指引");
  assert.equal(I.D.en["calico.onb.guideBtn"], "Install guide");
  assert.ok(I.D.zh["calico.onb.guideHint"].includes("{name}")
    && I.D.en["calico.onb.guideHint"].includes("{name}"),
    "guideHint must keep the {name} placeholder in both locales");

  // ─── E. Go additive API + error-code wiring ────────────────────────────
  assert.ok(onbGo.includes("type RouterErrorView struct") && onbGo.includes('json:"code"'),
    "RouterErrorView must be the stable code contract");
  assert.ok(onbGo.includes("func (s *Server) superOnboarding("), "GET handler");
  assert.ok(onbGo.includes("func (s *Server) superOnboardingDetect("), "POST detect handler");
  assert.ok(onbGo.includes("func classifyRouterErrorCode(detail string) string"), "code classifier");
  for (const code of ["not_installed", "auth", "rate", "quota", "network", "launch_failed", "unknown"]) {
    assert.ok(onbGo.includes('return "' + code + '"'), "classifier must emit " + code);
  }
  assert.ok(supGo.includes('api("GET /api/super/onboarding", s.superOnboarding)'), "route GET onboarding");
  assert.ok(supGo.includes('api("POST /api/super/onboarding/detect", s.superOnboardingDetect)'), "route POST detect");
  assert.ok(supGo.includes("Error *RouterErrorView") && supGo.includes('json:"error,omitempty"'), "routerView must embed error");
  assert.ok(supGo.includes("v.Router.Error = sp.routerErr"), "snapshot must carry sp.routerErr");
  assert.ok(srvGo.includes("onbVersionProbe func(bin, path string) string"), "Server must carry the version-probe seam");
  assert.match(superGo, /routerErr\s+\*RouterErrorView/, "Super must hold the mutable router error");
  assert.ok(engGo.includes("sp.clearRouterErrLocked()"), "engine switch must clear the router error");
  assert.ok(onbGo.includes('InstallCmd: "npm i -g @anthropic-ai/claude-code"')
    && onbGo.includes('InstallCmd: "npm i -g @openai/codex"')
    && onbGo.includes('InstallCmd: "curl -fsSL https://antigravity.google/cli/install.sh | bash"')
    && onbGo.includes('InstallCmd: "curl https://cursor.com/install -fsS | bash"'),
    "catalog install commands must be the verified official public installers");
  // #t16878: the fictional brew formula must be gone from the Go source and
  // the new desktop probe contract must exist (field + macOS-only probe + seam).
  assert.ok(!onbGo.includes("brew install antigravity-cli"),
    "fictional 'brew install antigravity-cli' command must be removed");
  assert.ok(onbGo.includes("DesktopInstalled bool") && onbGo.includes('json:"desktop_installed,omitempty"'),
    "OnbCliView must carry the optional desktop_installed JSON field");
  assert.ok(onbGo.includes("func onbDesktopAppInstalled(id, home string) bool")
    && onbGo.includes('runtime.GOOS != "darwin"')
    && onbGo.includes("/Applications/Antigravity.app")
    && onbGo.includes("/Applications/Cursor.app")
    && onbGo.includes("/Applications/ChatGPT.app")
    && onbGo.includes("/Applications/Claude.app"),
    "macOS read-only desktop bundle probe must cover all four vendors");
  assert.ok(srvGo.includes("onbDesktopProbe func(id, home string) bool"),
    "Server must carry the desktop-probe seam");

  // ─── F. Node VM behavioral smoke: four phases + actions + boundary ──────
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

  const AGY_INSTALL_CMD = "curl -fsSL https://antigravity.google/cli/install.sh | bash";
  const CLI_ROWS = {
    claude: { id: "claude", name: "Claude Code", bin: "claude", kind: "claude", router: true, recommended: true, install_cmd: "npm i -g @anthropic-ai/claude-code", installed: true, path: "/fake/claude", version: "claude 1.0" },
    codex: { id: "codex", name: "Codex", bin: "codex", kind: "codex", router: true, install_cmd: "npm i -g @openai/codex", installed: true, path: "/fake/codex", version: "codex 0.2" },
    agy: { id: "antigravity", name: "Antigravity", bin: "agy", kind: "antigravity", router: true, install_cmd: AGY_INSTALL_CMD, installed: true, path: "/fake/agy", version: "agy 1.5" },
    cursor: { id: "cursor", name: "Cursor", bin: "cursor-agent", kind: "cursor", router: true, install_cmd: "curl https://cursor.com/install -fsS | bash", installed: false },
    cursorInstalled: { id: "cursor", name: "Cursor", bin: "cursor-agent", kind: "cursor", router: true, install_cmd: "curl https://cursor.com/install -fsS | bash", installed: true, path: "/fake/cursor-agent", version: "cursor-agent 1.0" },
    claudeMissing: { id: "claude", name: "Claude Code", bin: "claude", kind: "claude", router: true, recommended: true, install_cmd: "npm i -g @anthropic-ai/claude-code", installed: false },
    codexMissing: { id: "codex", name: "Codex", bin: "codex", kind: "codex", router: true, install_cmd: "npm i -g @openai/codex", installed: false },
    agyMissing: { id: "antigravity", name: "Antigravity", bin: "agy", kind: "antigravity", router: true, install_cmd: AGY_INSTALL_CMD, installed: false },
    // #t16878: macOS probe says the desktop bundle exists but the CLI is absent.
    agyDesktopOnly: { id: "antigravity", name: "Antigravity", bin: "agy", kind: "antigravity", router: true, install_cmd: AGY_INSTALL_CMD, installed: false, desktop_installed: true },
    claudeDesktopOnly: { id: "claude", name: "Claude Code", bin: "claude", kind: "claude", router: true, recommended: true, install_cmd: "npm i -g @anthropic-ai/claude-code", installed: false, desktop_installed: true },
    // Defensive row: catalog entry with no one-line command -> guide button + panel.
    noCmd: { id: "future-cli", name: "Future CLI", bin: "future-cli", kind: "", router: false, install_cmd: "", installed: false },
  };
  const ENG = {
    claude: { kind: "claude", label: "Claude Code", bin: "/fake/claude", installed: true },
    codex: { kind: "codex", label: "Codex", bin: "/fake/codex", installed: true },
    agy: { kind: "antigravity", label: "Antigravity", bin: "/fake/agy", installed: true },
    cursor: { kind: "cursor", label: "Cursor", bin: "/fake/cursor-agent", installed: true },
  };
  const MODELS = {
    claude: { models: [{ id: "claude-sonnet-4", label: "Claude Sonnet 4.5" }], default: "claude-sonnet-4" },
    codex: { models: [{ id: "codex-model-1", label: "Codex Model One" }], default: "codex-model-1" },
    agy: { models: [{ id: "agy-model-x", label: "Antigravity 2.0" }], default: "agy-model-x" },
    cursor: { models: [{ id: "auto", label: "Auto" }, { id: "gpt-5.3-codex", label: "GPT-5.3 Codex" }], default: "auto" },
  };

  function makeHarness(routes, i18nStub) {
    const bySel = new Map();
    function getEl(sel) {
      if (!bySel.has(sel)) {
        const el = makeEl(sel);
        el.parentElement = makeEl(sel + ":parent");
        bySel.set(sel, el);
      }
      return bySel.get(sel);
    }
    for (const [formSel, inputSel] of [["#super-composer", "#super-input"]]) {
      const f = getEl(formSel);
      f._qs["textarea"] = getEl(inputSel);
      f._qs[".send"] = makeEl(formSel + " .send");
    }
    const storage = new Map();
    const copied = [];
    const fetchLog = [];
    const doc = {
      documentElement: makeEl("html"), body: makeEl("body"), hidden: false, hasFocus: () => true,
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
      location: { hash: "#/calico", origin: "http://127.0.0.1:8080", href: "http://127.0.0.1:8080/#/calico", pathname: "/", search: "" },
      history: { state: null, pushState() {}, replaceState() {}, back() {} },
      navigator: { platform: "Linux", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async (t) => { copied.push(String(t)); } } },
      isSecureContext: true, innerWidth: 1440, innerHeight: 900,
      visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
      CSS: { escape: (s) => String(s), supports: () => true },
      HTMLDialogElement: { prototype: {} },
      Blob, Uint8Array, TextEncoder, atob, AbortController,
      crypto: { randomUUID: () => "onb-uuid" }, performance: { now: () => 0 },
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
        // F5 fault injection: the first N aggregate GET attempts reject with a
        // network error so the bounded single-retry path is exercised.
        if (u.indexOf("/api/super/onboarding") >= 0 && u.indexOf("/detect") < 0
          && Number(routes.onbFailCalls || 0) > 0) {
          routes.onbFailCalls -= 1;
          throw new Error("simulated network reset");
        }
        let payload = { ok: true };
        if (u.indexOf("/api/super/onboarding/detect") >= 0) payload = routes.detect || routes.onb;
        else if (u.indexOf("/api/super/onboarding") >= 0) payload = routes.onb;
        else if (u.indexOf("/api/models") >= 0) {
          if (routes.modelsFail) throw new Error("simulated models catalog reset");
          const kind = new URL(u, "http://x").searchParams.get("kind") || "";
          if (routes.modelsEmpty) payload = { models: [], default: "" };
          else payload = MODELS[kind] || MODELS[kind === "agy" ? "agy" : kind] || { models: [], default: "" };
        } else if (u.indexOf("/api/super/router/engine") >= 0) payload = routes.engine || { ok: true, kind: "codex", mode: "model" };
        else if (u.indexOf("/api/super/router/restart") >= 0) payload = { ok: true };
        else if (u.indexOf("/api/super") >= 0) payload = routes.super || { router: { status: "asleep" }, entries: [] };
        return { ok: true, status: 200, headers: { get: () => null }, text: async () => JSON.stringify(payload), json: async () => payload };
      },
    };
    ctx.window = ctx; ctx.globalThis = ctx;
    // Optional localized CalicoI18n stub (e.g. the English dictionary) so the
    // real tx() path renders non-Chinese copies in the VM.
    if (i18nStub) ctx.CalicoI18n = i18nStub;
    const marker = "  boot();\n})();";
    assert.ok(appSrc.indexOf(marker) >= 0, "expected boot() tail marker");
    const instrumented = appSrc.replace(marker,
      "  globalThis.__test = { setView: (v) => { view = v; }, setSup: (s) => { sup = normSup(s); }, renderSuper, onb, loadOnboarding, onbLaunchEngine, onbRetryLaunch, onbRescan, onbThreadClick };\n})();");
    vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
    const T = ctx.__test;
    T.setView("calico");
    T.setSup({ router: { status: "asleep" }, entries: [] });
    T.renderSuper({ force: true });
    return { T, getEl, fetchLog, copied };
  }

  const READY_ONB = {
    clis: [CLI_ROWS.claude, CLI_ROWS.codex, CLI_ROWS.agy, CLI_ROWS.cursor],
    engines: [ENG.claude, ENG.codex, ENG.agy],
    current: "antigravity", model: "agy-model-x", scanned_at: "2026-11-30T09:00:00Z",
  };
  const PICK_ONB = {
    clis: [CLI_ROWS.claudeMissing, CLI_ROWS.codex, CLI_ROWS.agy, CLI_ROWS.cursor],
    engines: [ENG.codex, ENG.agy],
    current: "claude", model: "", scanned_at: "2026-11-30T09:00:00Z",
  };
  const NONE_ONB = {
    clis: [CLI_ROWS.claudeMissing, CLI_ROWS.codexMissing, CLI_ROWS.agyMissing, CLI_ROWS.cursor],
    engines: [], current: "antigravity", model: "", scanned_at: "2026-11-30T09:00:00Z",
  };
  const FOUND_ONB = {
    clis: [CLI_ROWS.claudeMissing, CLI_ROWS.codex, CLI_ROWS.agyMissing, CLI_ROWS.cursor],
    engines: [ENG.codex], current: "claude", model: "", scanned_at: "2026-11-30T09:00:00Z",
  };
  const FAIL_ONB = {
    clis: [CLI_ROWS.claude, CLI_ROWS.codex, CLI_ROWS.agy, CLI_ROWS.cursor],
    engines: [ENG.claude, ENG.codex, ENG.agy],
    current: "antigravity", model: "agy-model-x",
    error: { code: "auth", kind: "antigravity", detail: "401 Unauthorized: token expired", at: "2026-11-30T10:00:00Z", retries: 2 },
    scanned_at: "2026-11-30T10:01:00Z",
  };
  // #t16878: zero-CLI state where the macOS read-only probe found desktop
  // bundles (desktop_installed=true) but no CLI binaries.
  const DESKTOP_ONB = {
    clis: [CLI_ROWS.claudeDesktopOnly, CLI_ROWS.codexMissing, CLI_ROWS.agyDesktopOnly, CLI_ROWS.cursor],
    engines: [], current: "antigravity", model: "", scanned_at: "2026-11-30T11:00:00Z",
  };
  // Defensive catalog shape: one row has no one-line install command.
  const GUIDE_ONB = {
    clis: [CLI_ROWS.claudeMissing, CLI_ROWS.noCmd, CLI_ROWS.agyMissing, CLI_ROWS.cursor],
    engines: [], current: "", model: "", scanned_at: "2026-11-30T11:05:00Z",
  };
  // Minimal CalicoI18n stub driving the real tx() branch with the pinned EN dict.
  const EN_I18N_STUB = {
    getLang: () => "en",
    getPref: () => "en",
    locale: () => "en-US",
    onChange: () => () => {},
    t: (key, vars, fallback) => {
      let s = Object.prototype.hasOwnProperty.call(I.D.en, key) ? I.D.en[key]
        : (fallback !== undefined ? fallback : key);
      if (vars) for (const [k, v] of Object.entries(vars)) {
        s = String(s).split("{" + k + "}").join(String(v));
      }
      return s;
    },
  };

  // F1. Ready phase: mark, real pop trigger, exact ideas, usable composer, boundary.
  {
    const h = makeHarness({ onb: READY_ONB });
    await sleep(120);
    const html = h.getEl("#super-thread").innerHTML;
    assert.ok(html.indexOf('data-onb-phase="ready"') >= 0, "ready phase must render");
    assert.ok(html.indexOf("Calico 已就绪") >= 0, "ready prefix copy");
    assert.ok(html.indexOf("Antigravity") >= 0, "ready pill must name the current engine");
    assert.ok(html.indexOf("Antigravity 2.0") >= 0, "ready sub must name the resolved model label");
    assert.ok(html.indexOf("data-onb-open-pop") >= 0, "ready pill must carry the pop-open hook");
    assert.ok(html.indexOf('aria-controls="calico-head-pop"') >= 0, "ready pill must aria-control the real pop");
    assert.equal((html.match(/class="idea-btn"/g) || []).length, 3, "must render exactly 3 idea buttons");
    assert.ok(html.indexOf("idea-btn-arrow") < 0, "ready idea buttons must not render the trailing arrow");
    assert.ok(html.indexOf(READY_ONB ? "帮我同时做两件事" : "") >= 0, "idea1 prompt");
    assert.ok(html.indexOf("帮我设一个 30 分钟后的提醒") >= 0, "idea2 prompt");
    assert.ok(html.indexOf("记住两条我的习惯，写进长期记忆") >= 0, "idea3 prompt");
    assert.equal(h.getEl("#super-input").disabled, false, "ready composer must stay enabled");
    assert.ok(!h.getEl("#super-input").dataset.onbGated, "ready composer must not carry the gate marker");
    // System/wake/event entries do NOT count as history: onboarding stays.
    h.T.setSup({ router: { status: "asleep" }, entries: [{ id: "ev1", role: "event", text: "wake" }] });
    h.T.renderSuper({ force: true });
    assert.ok(h.getEl("#super-thread").innerHTML.indexOf('data-onb-phase="ready"') >= 0,
      "event-only entries must not hide onboarding");
    // A real user turn crosses the boundary: onboarding unmounts, legacy thread takes over.
    h.T.setSup({ router: { status: "asleep" }, entries: [{ id: "u1", role: "user", text: "hello from history" }] });
    h.T.renderSuper({ force: true });
    const histHtml = h.getEl("#super-thread").innerHTML;
    assert.ok(histHtml.indexOf("data-onb-phase") < 0, "real user history must unmount onboarding");
    assert.ok(histHtml.indexOf("hello from history") >= 0, "real entry must render in the thread");
  }

  // F1b. Catalog-degraded ready frame: when /api/models returns an empty
  // catalog or rejects (slow probe, aborted fetch, older backend), the ready
  // sub must still show a human-readable model name derived from the stable
  // aggregate model id — never the raw kebab id. Resolved catalog labels
  // still take precedence (covered by F1's "Antigravity 2.0" assertion).
  {
    const GEMINI_ONB = { ...READY_ONB, model: "gemini-4-neon-medium" };
    const hEmpty = makeHarness({ onb: GEMINI_ONB, modelsEmpty: true });
    await sleep(120);
    const emptyHtml = hEmpty.getEl("#super-thread").innerHTML;
    assert.ok(emptyHtml.indexOf('data-onb-phase="ready"') >= 0, "F1b empty-catalog ready phase");
    assert.ok(emptyHtml.indexOf("Gemini 4 Neon (Medium)") >= 0,
      "F1b empty catalog must humanize the raw model id to Gemini 4 Neon (Medium)");
    assert.ok(emptyHtml.indexOf("gemini-4-neon-medium") < 0,
      "F1b ready shell must not leak the raw kebab model id");

    const hFail = makeHarness({ onb: GEMINI_ONB, modelsFail: true });
    await sleep(120);
    const failHtml = hFail.getEl("#super-thread").innerHTML;
    assert.ok(failHtml.indexOf('data-onb-phase="ready"') >= 0, "F1b failed-catalog ready phase");
    assert.ok(failHtml.indexOf("Gemini 4 Neon (Medium)") >= 0,
      "F1b models fetch failure must still yield the humanized model label");
  }

  // F2. Pick phase: radios, model chips, gated composer, launch POST contract + launching paint.
  {
    const h = makeHarness({ onb: PICK_ONB });
    await sleep(120);
    const html = h.getEl("#super-thread").innerHTML;
    assert.ok(html.indexOf('data-onb-phase="pick"') >= 0, "pick phase must render");
    assert.ok(html.indexOf("选一个本机引擎，马上开始") >= 0, "pick title");
    assert.ok(html.indexOf('data-onb-select="codex"') >= 0 && html.indexOf('data-onb-select="antigravity"') >= 0,
      "pick must list installed engines only");
    assert.ok(html.indexOf('data-onb-select="claude"') < 0, "missing claude must not be an engine row");
    assert.ok(html.indexOf('data-onb-model="codex:codex-model-1"') >= 0, "codex model chip");
    assert.ok(html.indexOf('data-onb-launch') >= 0, "launch CTA");
    const input = h.getEl("#super-input");
    const send = h.getEl("#super-composer")._qs[".send"];
    assert.equal(input.disabled, true, "pick composer input must be gated");
    assert.equal(input.dataset.onbGated, "1", "input must carry the gate marker");
    assert.equal(send.disabled, true, "pick send button must be gated");
    assert.equal(send.dataset.onbGated, "1", "send must carry the gate marker");
    assert.equal(h.getEl("#super-composer").classList.contains("is-onb-gated"), true, "form must carry gated class");
    assert.equal(input.placeholder, "选好引擎并启动后，即可在这里直接对话…", "pick placeholder");
    // Drive the real launch action and verify the exact confirmed request.
    await h.T.onbLaunchEngine("codex", "codex-model-1", { switched: false });
    const post = h.fetchLog.filter((r) => r.url.indexOf("/api/super/router/engine") >= 0).pop();
    assert.ok(post, "launch must POST the engine switch endpoint");
    assert.equal(post.method, "POST");
    assert.deepEqual(JSON.parse(post.body), { kind: "codex", model: "codex-model-1", effort: "", confirm: true },
      "launch request body must match the header switch contract");
    const launchHtml = h.getEl("#super-thread").innerHTML;
    assert.ok(launchHtml.indexOf("正在启动 Calico，马上就能开始对话…") >= 0, "launching state must paint");
    assert.ok(launchHtml.indexOf('data-onb-launch disabled') >= 0 || launchHtml.indexOf('data-onb-launch" disabled') >= 0
      || /data-onb-launch[^>]*disabled/.test(launchHtml), "launch CTA must disable while launching");
  }

  // F3. None phase: checklist, copy commands, rescan POST; found-banner override variant.
  {
    const h = makeHarness({ onb: NONE_ONB });
    await sleep(120);
    const html = h.getEl("#super-thread").innerHTML;
    assert.ok(html.indexOf('data-onb-phase="none"') >= 0, "none phase must render");
    assert.ok(html.indexOf("未检测到可用的本机 CLI") >= 0, "none title");
    for (const id of ["claude", "codex", "antigravity", "cursor"]) {
      assert.ok(html.indexOf('data-onb-copy-cli="' + id + '"') >= 0, "missing copy hook for " + id);
    }
    // Install commands are catalog data copied through the real click branch.
    const cliById = Object.fromEntries(h.T.onb.data.clis.map((c) => [c.id, c]));
    assert.equal(cliById.claude.install_cmd, "npm i -g @anthropic-ai/claude-code", "claude catalog command");
    assert.equal(cliById.codex.install_cmd, "npm i -g @openai/codex", "codex catalog command");
    assert.equal(cliById.antigravity.install_cmd, AGY_INSTALL_CMD, "antigravity catalog command is the official curl bootstrapper");
    assert.ok(!JSON.stringify(NONE_ONB).includes("brew install antigravity-cli"), "mock payload must not carry the fictional brew command");
    assert.equal(cliById.cursor.install_cmd, "curl https://cursor.com/install -fsS | bash", "cursor catalog command");
    const fakeCopyBtn = {
      disabled: false,
      hasAttribute: (a) => a === "data-onb-copy-cli",
      getAttribute: (a) => (a === "data-onb-copy-cli" ? "claude" : null),
      closest: () => fakeCopyBtn,
    };
    await h.T.onbThreadClick({ target: fakeCopyBtn, preventDefault() {}, stopPropagation() {} });
    await sleep(30);
    assert.ok(h.copied.includes("npm i -g @anthropic-ai/claude-code"), "copy-cli click must copy the exact install command");
    assert.equal(h.T.onb.copiedCli, "claude", "copiedCli state must mark the copied row");
    assert.ok(h.getEl("#super-thread").innerHTML.indexOf("is-copied") >= 0, "copied row must repaint with is-copied");
    assert.ok(html.indexOf("data-onb-rescan") >= 0, "rescan CTA");
    assert.ok(html.indexOf("data-onb-quick-launch") < 0, "zero engines must not offer quick launch");
    assert.equal(h.getEl("#super-input").placeholder, "安装并检测到任意一个本机 CLI 后即可开始输入…", "none placeholder");
    await h.T.onbRescan();
    const det = h.fetchLog.filter((r) => r.url.indexOf("/api/super/onboarding/detect") >= 0).pop();
    assert.ok(det && det.method === "POST", "rescan must POST /api/super/onboarding/detect");
    // Found variant reached via explicit phase override (e.g. view-all from fail).
    const h2 = makeHarness({ onb: FOUND_ONB });
    await sleep(120);
    h2.T.onb.phaseOverride = "none";
    h2.T.renderSuper({ force: true });
    const foundHtml = h2.getEl("#super-thread").innerHTML;
    assert.ok(foundHtml.indexOf("cli-found-banner") >= 0, "found CLI banner must render");
    assert.ok(foundHtml.indexOf("已检测到") >= 0, "found banner copy");
    assert.ok(foundHtml.indexOf("data-onb-goto-pick") >= 0, "found banner must offer goto-pick");
    assert.ok(foundHtml.indexOf('data-onb-quick-launch="codex"') >= 0, "installed router CLI gets quick launch");
  }

  // F4. Fail phase: code badge, localized reason, diagnostics, alt switches, retry POST.
  {
    const h = makeHarness({ onb: FAIL_ONB });
    await sleep(120);
    const html = h.getEl("#super-thread").innerHTML;
    assert.ok(html.indexOf('data-onb-phase="fail"') >= 0, "fail phase must render");
    assert.ok(html.indexOf('data-onb-code="auth"') >= 0, "fail shell must carry the stable code");
    assert.ok(html.indexOf("凭据已过期") >= 0, "auth badge copy");
    assert.ok(html.indexOf("Antigravity 登录态已过期") >= 0, "auth title parameterized by engine (prototype wording)");
    assert.ok(html.indexOf("tech-details") >= 0 && html.indexOf("查看技术细节") >= 0, "collapsed diagnostics");
    assert.ok(html.indexOf("code: auth") >= 0 && html.indexOf("401 Unauthorized: token expired") >= 0,
      "diagnostic pre must include code and raw detail");
    // Verified recovery foot: the auth chip is the real Antigravity terminal
    // sign-in command ('agy', since v1.5+ rejects 'agy auth login' with exit 2).
    assert.ok(html.indexOf('<code class="tech-cmd">agy</code>') >= 0,
      "auth tech-foot chip must pin the real Antigravity re-login command");
    assert.ok(html.indexOf('data-onb-switch-recover="claude"') >= 0
      && html.indexOf('data-onb-switch-recover="codex"') >= 0, "alt engines exclude the failed one");
    assert.ok(html.indexOf('data-onb-switch-recover="antigravity"') < 0, "failed engine must not be its own alt");
    assert.ok(html.indexOf("is-primary-alt") >= 0, "first alt gets the primary-alt emphasis");
    assert.ok(html.indexOf('data-onb-retry') >= 0 && html.indexOf("重试启动 Antigravity") >= 0, "retry label names engine");
    assert.ok(html.indexOf('data-onb-goto-pick') >= 0, "view-all engines action");
    assert.equal(h.getEl("#super-input").placeholder, "切换其他已装引擎或重试启动后，即可继续对话…", "fail placeholder");
    await h.T.onbRetryLaunch();
    const restart = h.fetchLog.filter((r) => r.url.indexOf("/api/super/router/restart") >= 0).pop();
    assert.ok(restart && restart.method === "POST", "retry must POST router restart");
    // Retry action keeps the retry-specific label and must not light up an alt row.
    const retryBusy = h.getEl("#super-thread").innerHTML;
    assert.equal(h.T.onb.launchAction, "retry", "retry sets launchAction=retry");
    assert.ok(retryBusy.indexOf("正在重试启动…") >= 0, "retry busy frame keeps the retrying label");
    assert.ok(retryBusy.indexOf("is-alt-active") < 0, "retry action must not mark any alt row active");
    assert.ok(retryBusy.indexOf('data-onb-retry disabled') >= 0, "retry CTA must disable while launching");
  }

  // F4b. Alt-switch busy frame: only the clicked row shows its spinner and
  // Switching label; sibling alt rows keep the idle CTA (disabled); the retry
  // primary uses the generic Starting label for a non-retry launch action.
  {
    const h = makeHarness({ onb: FAIL_ONB });
    await sleep(120);
    await h.T.onbLaunchEngine("codex", "codex-model-1", { switched: true });
    const altPost = h.fetchLog.filter((r) => r.url.indexOf("/api/super/router/engine") >= 0).pop();
    assert.ok(altPost && altPost.method === "POST", "alt switch must POST the engine endpoint");
    assert.deepEqual(JSON.parse(altPost.body), { kind: "codex", model: "codex-model-1", effort: "", confirm: true },
      "alt switch body must match the confirmed engine contract");
    assert.equal(h.T.onb.launchAction, "alt", "alt click sets launchAction=alt");
    assert.equal(h.T.onb.launchKind, "codex");
    const busy = h.getEl("#super-thread").innerHTML;
    assert.equal((busy.match(/is-alt-active/g) || []).length, 1, "exactly the clicked alt row is active");
    assert.ok(busy.indexOf('data-onb-switch-recover="codex"') >= 0
      && busy.indexOf("alt-cta-spin") >= 0 && busy.indexOf("切换中…") >= 0,
      "clicked codex row must show spinner + Switching label");
    assert.equal((busy.match(/一键切换 →/g) || []).length, 1,
      "the non-clicked claude row keeps the idle CTA");
    assert.ok(busy.indexOf("正在启动…") >= 0, "retry primary uses generic Starting during an alt action");
    assert.ok(busy.indexOf("正在重试启动…") < 0, "alt action must not use the retry-specific label");
    assert.ok(busy.indexOf('data-onb-switch-recover="claude" disabled') >= 0
      && busy.indexOf('data-onb-switch-recover="codex"') >= 0, "all alt buttons disable while launching");
    assert.ok(busy.indexOf('data-onb-retry disabled') >= 0
      && busy.indexOf('data-onb-goto-pick disabled') >= 0, "fail actions disable while launching");
  }

  // F5. Aggregate fetch resilience: the first GET rejects (hub restart /
  // network switch), the bounded immediate retry succeeds and the ready shell
  // paints — the empty chat must never be trapped on the loading skeleton.
  {
    const h = makeHarness({ onb: READY_ONB, onbFailCalls: 1 });
    await sleep(150);
    const onbGets = h.fetchLog.filter((r) => r.url.indexOf("/api/super/onboarding") >= 0
      && r.url.indexOf("/detect") < 0);
    assert.equal(onbGets.length, 2, "aggregate GET must be attempted twice (initial + one retry)");
    assert.equal(h.T.onb.loadState, "ok", "retry success must settle loadState=ok");
    assert.ok(h.T.onb.data && Array.isArray(h.T.onb.data.clis), "onb data must be populated after retry");
    const html = h.getEl("#super-thread").innerHTML;
    assert.ok(html.indexOf('data-onb-phase="ready"') >= 0, "ready shell must paint after a recovered first failure");
    assert.ok(html.indexOf("正在检测本机引擎") < 0, "loading skeleton must be gone after recovery");
  }

  // F5b. Two consecutive aggregate failures fall back to the legacy hello
  // (onboarding unmounts) instead of spinning forever.
  {
    const h = makeHarness({ onb: READY_ONB, onbFailCalls: 2 });
    await sleep(150);
    const onbGets = h.fetchLog.filter((r) => r.url.indexOf("/api/super/onboarding") >= 0
      && r.url.indexOf("/detect") < 0);
    assert.equal(onbGets.length, 2, "two attempts max before fallback");
    assert.equal(h.T.onb.loadState, "fail", "double failure must set loadState=fail");
    const html = h.getEl("#super-thread").innerHTML;
    assert.ok(html.indexOf('data-onb-phase') < 0, "failed aggregate must unmount the onboarding shell");
  }

  // F6. #t16878 desktop-app-only rows render the inline "desktop found, CLI
  // still required" hint alongside the strengthened subtitle; a row without a
  // one-line command gets a guide toggle whose panel expands/collapses.
  {
    const h = makeHarness({ onb: DESKTOP_ONB });
    await sleep(120);
    const html = h.getEl("#super-thread").innerHTML;
    assert.ok(html.indexOf('data-onb-phase="none"') >= 0, "F6 none phase must render");
    assert.ok(html.indexOf("Calico 通过命令行驱动 Agent") >= 0
      && html.indexOf("仅装桌面端 App") >= 0
      && html.indexOf("请先安装任意一个 CLI") >= 0,
      "F6 strengthened zh noneSub must explain desktop App != CLI and point to rescan");
    assert.equal((html.match(/cli-desktop-hint/g) || []).length, 2,
      "F6 exactly the two desktop-only rows render the hint element");
    assert.ok(html.indexOf("检测到已装桌面端，仍需安装 CLI") >= 0, "F6 zh desktop hint copy");
    assert.equal((html.match(/has-desktop-hint/g) || []).length, 2,
      "F6 exactly two rows carry the has-desktop-hint class");
    assert.ok(html.indexOf('data-onb-copy-cli="antigravity"') >= 0
      && html.indexOf('data-onb-copy-cli="claude"') >= 0,
      "F6 desktop-only rows keep their verified copy-command actions");
    assert.ok(html.indexOf("data-onb-guide-cli=") < 0,
      "F6 rows that all carry commands must not render guide buttons");

    const hg = makeHarness({ onb: GUIDE_ONB });
    await sleep(120);
    const g0 = hg.getEl("#super-thread").innerHTML;
    assert.ok(g0.indexOf('data-onb-guide-cli="future-cli"') >= 0,
      "F6 no-command row must render the guide button");
    assert.ok(g0.indexOf("查看安装指引") >= 0, "F6 zh guide button label");
    assert.ok(g0.indexOf('aria-expanded="false"') >= 0, "F6 guide button starts collapsed");
    assert.ok(g0.indexOf('id="cli-guide-future-cli"') < 0, "F6 guide panel hidden before toggle");
    assert.ok(g0.indexOf('data-onb-copy-cli="antigravity"') >= 0
      && g0.indexOf('data-onb-copy-cli="cursor"') >= 0,
      "F6 command-bearing rows keep their copy buttons beside the guide row");

    const fakeGuideBtn = {
      disabled: false,
      hasAttribute: (a) => a === "data-onb-guide-cli",
      getAttribute: (a) => (a === "data-onb-guide-cli" ? "future-cli" : null),
      closest: () => fakeGuideBtn,
    };
    await hg.T.onbThreadClick({ target: fakeGuideBtn, preventDefault() {}, stopPropagation() {} });
    await sleep(30);
    const g1 = hg.getEl("#super-thread").innerHTML;
    assert.ok(g1.indexOf('id="cli-guide-future-cli"') >= 0, "F6 guide panel expands on click");
    assert.ok(g1.indexOf("暂无一键安装命令") >= 0
      && g1.indexOf("Future CLI") >= 0
      && g1.indexOf("官方网站") >= 0,
      "F6 expanded panel carries the zh guidance with the row name interpolated");
    assert.ok(g1.indexOf('data-onb-guide-cli="future-cli" aria-expanded="true"') >= 0,
      "F6 guide button must mark aria-expanded=true while open");
    // A second click on the same toggle collapses the panel.
    await hg.T.onbThreadClick({ target: fakeGuideBtn, preventDefault() {}, stopPropagation() {} });
    await sleep(30);
    const g2 = hg.getEl("#super-thread").innerHTML;
    assert.ok(g2.indexOf('id="cli-guide-future-cli"') < 0, "F6 second click must collapse the guide panel");
    assert.ok(g2.indexOf('data-onb-guide-cli="future-cli" aria-expanded="false"') >= 0,
      "F6 guide button returns to aria-expanded=false");
  }

  // F7. English locale path: the same desktop hint, strengthened subtitle and
  // guide panel render through the real tx() branch with the pinned EN dict.
  {
    const h = makeHarness({ onb: DESKTOP_ONB }, EN_I18N_STUB);
    await sleep(120);
    const html = h.getEl("#super-thread").innerHTML;
    assert.ok(html.indexOf("Desktop app found — CLI still required") >= 0, "F7 en desktop hint copy");
    assert.equal((html.match(/Desktop app found — CLI still required/g) || []).length, 2,
      "F7 both desktop-only rows carry the EN hint");
    assert.ok(/Calico drives agents from the command line/.test(html)
      && /desktop app or IDE by itself/.test(html)
      && /Detect again/.test(html),
      "F7 strengthened EN noneSub must explain CLI vs desktop app");

    const hg = makeHarness({ onb: GUIDE_ONB }, EN_I18N_STUB);
    await sleep(120);
    const g0 = hg.getEl("#super-thread").innerHTML;
    assert.ok(g0.indexOf("Install guide") >= 0, "F7 en guide button label");
    assert.ok(g0.indexOf('data-onb-guide-cli="future-cli"') >= 0, "F7 en guide hook present");
    const fakeGuideBtnEn = {
      disabled: false,
      hasAttribute: (a) => a === "data-onb-guide-cli",
      getAttribute: (a) => (a === "data-onb-guide-cli" ? "future-cli" : null),
      closest: () => fakeGuideBtnEn,
    };
    await hg.T.onbThreadClick({ target: fakeGuideBtnEn, preventDefault() {}, stopPropagation() {} });
    await sleep(30);
    const g1 = hg.getEl("#super-thread").innerHTML;
    assert.ok(g1.indexOf("has no one-line install command") >= 0
      && g1.indexOf("Future CLI") >= 0
      && g1.indexOf("official website") >= 0,
      "F7 expanded EN guide hint must interpolate the row name");
    assert.ok(g1.indexOf('data-onb-guide-cli="future-cli" aria-expanded="true"') >= 0,
      "F7 en guide button must expand");
  }

  // F8. Cursor as a router engine: pick + launch + auth-failure recovery.
  {
    const CURSOR_PICK_ONB = {
      clis: [CLI_ROWS.claudeMissing, CLI_ROWS.codexMissing, CLI_ROWS.agyMissing, CLI_ROWS.cursorInstalled],
      engines: [ENG.cursor], current: "claude", model: "", scanned_at: "2026-11-30T09:00:00Z",
    };
    const h = makeHarness({ onb: CURSOR_PICK_ONB, routerStatus: "asleep" });
    await sleep(120);
    const html = h.getEl("#super-thread").innerHTML;
    assert.ok(html.indexOf('data-onb-phase="pick"') >= 0, "F8 cursor-only machine must enter pick phase");
    assert.ok(html.indexOf('data-onb-select="cursor"') >= 0, "F8 pick phase must render cursor engine row");
    await h.T.onbLaunchEngine("cursor", "gpt-5.3-codex");
    const post = h.fetchLog.filter((r) => r.url.indexOf("/api/super/router/engine") >= 0).pop();
    assert.ok(post && post.method === "POST", "F8 cursor launch must POST /api/super/router/engine");
    assert.deepEqual(JSON.parse(post.body), { kind: "cursor", model: "gpt-5.3-codex", effort: "", confirm: true },
      "F8 cursor launch body must match confirmed engine contract");

    const CURSOR_FAIL_ONB = {
      clis: [CLI_ROWS.claude, CLI_ROWS.codexMissing, CLI_ROWS.agyMissing, CLI_ROWS.cursorInstalled],
      engines: [ENG.claude, ENG.cursor], current: "cursor", model: "auto", scanned_at: "2026-11-30T09:00:00Z",
      error: { code: "auth", kind: "cursor", detail: "401 Unauthorized: token expired", at: "2026-11-30T09:00:00Z", retries: 1 },
    };
    const hf = makeHarness({ onb: CURSOR_FAIL_ONB, routerStatus: "asleep" });
    await sleep(120);
    const fhtml = hf.getEl("#super-thread").innerHTML;
    assert.ok(fhtml.indexOf('data-onb-phase="fail"') >= 0, "F8 cursor fail phase must render");
    assert.ok(fhtml.indexOf('<code class="tech-cmd">cursor-agent login</code>') >= 0,
      "F8 cursor auth failure must show cursor-agent login hint");
  }

  console.log("onboarding Style A contract ok: symbols/hooks/css/i18n(" + usedKeys.size + " keys)/go-api/vm-phases");
})().catch((e) => {
  console.error("ONB_CONTRACT_FAIL:", (e && e.stack) || e);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("onboarding Style A contract failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", strings.TrimSpace(string(out)))
}
