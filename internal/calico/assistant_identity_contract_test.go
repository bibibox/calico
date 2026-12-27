package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestAssistantIdentityFrontendContract pins the restrained custom-nickname /
// avatar feature (#t17083) across the embedded web app and the Go route
// wiring. Runtime/security behavior is covered by identity_test.go,
// identity_api_test.go; this test
// guards the static wiring that the isolated-Hub agent-browser verification
// exercises end to end.
func TestAssistantIdentityFrontendContract(t *testing.T) {
	t.Parallel()

	root := filepath.Join("..", "..")
	read := func(rel string) string {
		t.Helper()
		raw, err := readWebBundleFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(raw)
	}

	appBytes, err := readWebAllAppJS(filepath.Join(root, "web"))
	if err != nil {
		t.Fatalf("read web app+panels: %v", err)
	}
	app := string(appBytes)
	css := read("web/app.css")
	i18n := read("web/i18n.js")
	serverGo := read("internal/calico/server.go")
	identityGo := read("internal/calico/identity.go")

	// 1) Default mark contract. The exact legacy literal must survive in the
	//    embedded source (msg_group_sep_ui_test pins the raw literal too).
	if want := `const CALICO_DEFAULT_ICON_HTML = '<img src="/icon.svg" alt="">';`; !strings.Contains(app, want) {
		t.Fatalf("web/app.js must keep the default calico literal %q", want)
	}

	// 2) Identity API wiring, client-side crop/compress pipeline and the
	//    settings card.
	appMarkers := []string{
		`api("/api/identity")`,
		`api("/api/identity", { method: "POST", body: patch })`,
		// Strict bitmap data-URL allowlist (SVG / external URLs never match).
		`/^data:image\/(?:png|jpeg|webp);base64,[A-Za-z0-9+/]+={0,2}$/`,
		`function processAvatarFile(file)`,
		`const side = Math.min(sw, sh);`, // center-crop square
		`canvas.width = IDENTITY_AVATAR_PX`,
		`for (const q of [0.92, 0.85, 0.78, 0.7, 0.6, 0.5, 0.4])`, // WebP quality ladder <= 48KiB
		`accept="image/png,image/jpeg,image/webp"`,
		`id="prefs-identity-card"`,
		`data-identity-act="upload"`,
		`data-identity-act="restore"`,
		`data-identity-act="save-name"`,
		`id="id-name-input"`,
		`id="id-avatar-file"`,
		`id="id-name-cnt"`,
		`calico.banner.act.retrying`,
		`{ name: identityDisplayName() }`,
		`identityDisplayName()`,
		// Bitmap opt-out of the legacy dark-mode icon invert.
		`class="av-bitmap"`,
		// The sidebar chat-entry icon (#nav-calico) is an assistant surface and
		// must repaint with the custom identity; the top brand marks stay fixed.
		`$("#nav-calico .nav-ico")`,
		`navIco.innerHTML = calicoAvatarImgHTML()`,
		// Drawer replies keep the canonical quote author on the wire: the hub
		// resolves pending cards on re.who === "Calico" (superapi_chat.go).
		`who: targetMsg.role === "user" ? tx("common.you", "你") : "Calico",`,
		// Boot loaders (fire-and-forget with repaint on arrival).
		"loadIdentity();",
		// Avatar src is always HTML-escaped before injection.
		`<img src="${esc(src)}" alt=""${avatarIsRasterSrc(src) ? ' class="av-bitmap"' : ""}>`,
	}
	for _, want := range appMarkers {
		if !strings.Contains(app, want) {
			t.Errorf("web/app.js missing identity contract marker %q", want)
		}
	}

	// 3) i18n keys for the new copy exist in BOTH dictionaries (the parity
	//    test enforces key-set equality for every tx() literal; these pin the
	//    feature's own keys so a rename cannot silently drop one side).
	for _, key := range []string{
		`"identity.cardSub"`,
		`"identity.upload"`,
		`"identity.restoreDefault"`,
		`"identity.saveName"`,
		`"identity.nameLabel"`,
		`"identity.namePlaceholder"`,
		`"identity.nameHint"`,
		`"identity.avatarHint"`,
		`"identity.errBadImage"`,
		`"identity.errImageTooBig"`,
		`"identity.resetToast"`,
		`"identity.nameSavedToast"`,
		`"identity.avatarSavedToast"`,
		`"calico.banner.workingName"`,
		`"side.chatCalicoName"`,
	} {
		if n := strings.Count(i18n, key+":"); n != 2 {
			t.Errorf("web/i18n.js key %s must appear once in zh and once in en (got %d)", key, n)
		}
	}

	// 4) CSS contract: new layout classes in the embedded stylesheet (no
	//    dark-mode invert is applied to avatars; see v038 test).
	cssMarkers := []string{
		`img.av-bitmap { object-fit: cover; }`,
		`.id-card-sub {`,
		`.id-card { display: flex; align-items: flex-start; gap: 22px; padding: 16px; flex-wrap: wrap; }`,
		`.id-av-preview {`,
		`.id-name-input {`,
		`.id-char-cnt.is-over`,
		`@media (max-width: 560px)`,
	}
	for _, want := range cssMarkers {
		if !strings.Contains(css, want) {
			t.Errorf("web/app.css missing identity CSS marker %q", want)
		}
	}

	// 5) Go route + security constants wiring.
	for _, want := range []string{
		`api("GET /api/identity", s.getIdentity)`,
		`api("POST /api/identity", s.saveIdentity)`,
		`MaxAssistantNameRunes = 32`,
		`MaxAssistantAvatarBytes = 64 << 10`,
		`image/svg+xml`, // SVG must remain documented/rejected by the sniff gate
	} {
		switch {
		case strings.Contains(want, "api/identity"):
			if !strings.Contains(serverGo, want) {
				t.Errorf("Go route wiring missing %q (server.go)", want)
			}
		case strings.Contains(want, "MaxAssistant"):
			if !strings.Contains(identityGo, want) {
				t.Errorf("identity.go missing constant %q", want)
			}
		default:
			if !strings.Contains(identityGo, want) {
				t.Errorf("identity.go must keep the SVG rejection contract marker %q", want)
			}
		}
	}
}

// TestAssistantIdentitySidebarChatTitle runs the real identity helpers in
// Node + vm: the top-left chat entry (#nav-calico .name) and the collapsed
// rail (#rail-calico title / aria-label) follow the custom nickname, fall back
// to "Calico" when cleared or reset, survive zh/en switches (applyDOM resets
// data-i18n first, renderSide repaints), and never go through innerHTML.
func TestAssistantIdentitySidebarChatTitle(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("abs root: %v", err)
	}
	script := `
const assert = require("assert");
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const { readWebAppJS, readWebAppThreadJS } = require(path.join(process.cwd(), "scripts/web-bundle.cjs"));

const i18nSrc = fs.readFileSync(path.join(process.cwd(), "web/i18n.js"), "utf8");
const appSrc = readWebAppJS(process.cwd());
const threadSrc = readWebAppThreadJS(process.cwd());

function makeEl(attrs = {}) {
  const map = new Map(Object.entries(attrs));
  let html = "", htmlWrites = 0;
  return {
    textContent: "",
    title: "",
    dataset: {},
    get innerHTML() { return html; },
    set innerHTML(v) { html = String(v); htmlWrites++; },
    get innerHTMLWrites() { return htmlWrites; },
    getAttribute(k) { return map.has(k) ? map.get(k) : null; },
    setAttribute(k, v) { map.set(k, String(v)); },
  };
}

const navName = makeEl({ "data-i18n": "side.chatCalico" });
const rail = makeEl({ "data-i18n-title": "side.chatCalico", "data-i18n-aria": "side.chatCalico" });
const planTitle = makeEl();
const bySelector = {
  "#nav-calico .name": navName,
  "#nav-calico .nav-ico": makeEl(),
  ".plan-title": planTitle,
  "#rail-calico": rail,
};
const doc = {
  documentElement: { lang: "zh-CN", dataset: {} },
  body: {},
  title: "Calico",
  querySelector(sel) { return bySelector[sel] || null; },
  querySelectorAll(sel) {
    if (sel === "[data-i18n]") return [navName];
    if (sel === "[data-i18n-title]" || sel === "[data-i18n-aria]") return [rail];
    return [];
  },
};
const win = {
  document: doc,
  navigator: { language: "zh-CN" },
  localStorage: { getItem: () => null, setItem: () => {} },
  addEventListener: () => {},
};
win.window = win;
win.globalThis = win;
vm.runInNewContext(i18nSrc, win, { filename: "web/i18n.js" });
const I = win.CalicoI18n;
assert.ok(I, "CalicoI18n should be loaded");

function extractRange(src, startMarker, endMarker) {
  const s = src.indexOf(startMarker);
  const e = src.indexOf(endMarker, s);
  assert.ok(s >= 0 && e > s, "failed to locate " + startMarker + " .. " + endMarker);
  return src.slice(s, e);
}
const identityCore = extractRange(appSrc, "const CALICO_DEFAULT_ICON_HTML =", "async function processAvatarFile(");
const identityChrome = extractRange(appSrc, "function syncNavCalicoLabel()", "let _dayBoundsAt = 0");

let identity = { name: "Calico", assistant_name: "", assistant_avatar: "", default_name: "Calico", max_name_runes: 32, max_avatar_bytes: 65536 };
const appCtx = {
  window: win,
  document: doc,
  $: (sel) => bySelector[sel] || null,
  esc: (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", "\"": "&quot;", "'": "&#39;" }[c])),
  tx: (k, zh, vars) => I.t(k, vars, zh),
  api: async (url, opts) => {
    if (url === "/api/identity" && opts && opts.method === "POST") {
      const body = opts.body || {};
      if (body.reset) identity = { ...identity, name: "Calico", assistant_name: "", assistant_avatar: "" };
      else if (typeof body.assistant_name === "string") {
        const name = body.assistant_name.trim();
        identity = { ...identity, assistant_name: name, name: name || "Calico" };
      }
    }
    return { ...identity };
  },
  renderSide: () => { appCtx.syncNavCalicoLabel(); },
  renderSuper: () => {},
  renderThreadDrawer: () => {},
  renderPrefs: () => {},
};
appCtx.globalThis = appCtx;
vm.runInNewContext(identityCore + "\n" + identityChrome + "\n" +
  "globalThis.saveIdentityPatch = saveIdentityPatch;\n" +
  "globalThis.syncNavCalicoLabel = syncNavCalicoLabel;\n", appCtx, { filename: "identity-sidebar-probe.js" });
I.onChange(() => { appCtx.renderSide(); });

const expect = (label) => {
  assert.equal(navName.textContent, label);
  assert.equal(rail.title, label);
  assert.equal(rail.getAttribute("aria-label"), label);
};

(async () => {
  I.setLang("zh", { persist: false, notify: true });
  expect("和 Calico 对话");
  I.setLang("en", { persist: false, notify: true });
  expect("Chat with Calico");

  I.setLang("zh", { persist: false, notify: true });
  await appCtx.saveIdentityPatch({ assistant_name: "Nexus" });
  expect("和 Nexus 对话");
  assert.equal(planTitle.textContent, "Nexus");

  // applyDOM rewrites data-i18n with the fixed copy, then listeners repaint.
  I.setLang("en", { persist: false, notify: true });
  expect("Chat with Nexus");
  I.setLang("zh", { persist: false, notify: true });
  expect("和 Nexus 对话");
  // Re-picking the current language must not reset the copy without a repaint.
  I.setLang("zh", { persist: false, notify: true });
  expect("和 Nexus 对话");

  await appCtx.saveIdentityPatch({ assistant_name: "" });
  expect("和 Calico 对话");
  await appCtx.saveIdentityPatch({ assistant_name: "小可能" });
  expect("和 小可能 对话");
  await appCtx.saveIdentityPatch({ reset: true });
  expect("和 Calico 对话");

  const payload = '<img src=x onerror="alert(1)">';
  await appCtx.saveIdentityPatch({ assistant_name: payload });
  expect("和 " + payload + " 对话");
  assert.equal(navName.innerHTMLWrites, 0, "#nav-calico .name must never use innerHTML");
  assert.equal(rail.innerHTMLWrites, 0, "#rail-calico must never use innerHTML");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("sidebar chat title runtime test failed: %v\n%s", err, out)
	}
}

// TestAssistantNicknameI18nCopy: {assistant} copy follows the nickname in both
// languages and repaints static nodes at once; the name is inserted verbatim
// (escaped only for HTML templates); product / login / Feishu-bot copy keeps
// "Calico"; known hub event templates swap only their fixed wording.
func TestAssistantNicknameI18nCopy(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("abs root: %v", err)
	}
	script := `
const assert = require("assert");
const fs = require("fs");
const path = require("path");
const vm = require("vm");

const input = { getAttribute: (k) => (k === "data-i18n-placeholder" ? "calico.inputPlaceholder" : null), setAttribute(k, v) { this[k] = v; } };
const doc = {
  documentElement: { lang: "zh-CN", dataset: {} }, body: {}, title: "Calico",
  querySelector: () => null,
  querySelectorAll: (sel) => (sel === "[data-i18n-placeholder]" ? [input] : []),
};
const win = { document: doc, navigator: { language: "zh-CN" }, localStorage: { getItem: () => null, setItem() {} }, addEventListener() {} };
win.window = win;
win.globalThis = win;
vm.runInNewContext(fs.readFileSync(path.join(process.cwd(), "web/i18n.js"), "utf8"), win, { filename: "web/i18n.js" });
const I = win.CalicoI18n;
let repaints = 0;
I.onChange(() => { repaints++; });
I.setLang("zh", { persist: false, notify: false });

assert.equal(I.t("calico.inputPlaceholder"), "告诉 Calico 你要做什么…", "default contract");
assert.equal(I.setAssistantName("  "), false, "blank keeps the default without a repaint");
assert.equal(I.setAssistantName("小可能"), true);
assert.equal(repaints, 1, "a rename repaints like a language switch");
assert.equal(input.placeholder, "告诉 小可能 你要做什么…", "static placeholder follows immediately");
assert.equal(I.setAssistantName("小可能"), false);
assert.equal(repaints, 1);
assert.equal(I.t("calico.modelTitle", { model: " · M", effort: "" }), "小可能 自己用的模型 · M（设置 → 小可能 与派活）");
assert.equal(I.t("app.title"), "Calico");
assert.ok(I.t("calico.authNotice.titleExpired", { engine: "Codex", bin: "codex" }).startsWith("你已登录 Calico"));
assert.equal(I.t("fs.mentionOnlyTitle"), "群聊中仅响应 @Calico");
assert.equal(I.t("identity.nameHint", { max: 32 }), "留空使用默认名 Calico，最多 32 个字符");
I.setLang("en", { persist: false, notify: false });
assert.equal(I.t("calico.inputPlaceholder"), "Tell 小可能 what to work on…");
I.setLang("zh", { persist: false, notify: false });

const tricky = "<b>$&{pct}</b>";
I.setAssistantName(tricky);
const vars = { pct: 80 };
assert.equal(I.t("calico.ctxTitleAuto", vars), "用到 80% 时，" + tricky + " 会把要记住的事写进 memory/，然后换一个新会话", "no $-patterns or nested placeholders");
assert.deepEqual(vars, { pct: 80 }, "caller vars are not mutated");
assert.ok(I.t("mem.dreamingBanner").startsWith("<b>&lt;b&gt;$&amp;{pct}&lt;/b&gt; 正在做梦</b>"), "HTML templates escape the name");
assert.equal(I.t("calico.inputPlaceholder", { assistant: "X" }), "告诉 X 你要做什么…", "explicit vars win");

I.setAssistantName("小可能");
const ev = (s) => I.localizeEventText(s);
assert.equal(ev("Calico 醒了。整理记忆：Calico 记下了新约定"), "小可能 醒了。整理记忆：Calico 记下了新约定", "event params stay verbatim");
assert.equal(ev("Calico 卡住了 5 分钟没有动静，自动续跑未成功；可以在终端里看看它，或在 自动化 → 设置 里给 Calico 换一个 agent"),
  "小可能 卡住了 5 分钟没有动静，自动续跑未成功；可以在终端里看看它，或在 自动化 → 设置 里给 小可能 换一个 agent");
assert.equal(ev("Calico 启动失败：Calico CLI 没装。装上它，或在 自动化 → 设置 → Calico 自己 里换一个 agent"),
  "小可能 启动失败：Calico CLI 没装。装上它，或在 自动化 → 设置 → 小可能 自己 里换一个 agent");
assert.equal(ev("这次整理记忆没有完成，Calico 先醒过来了"), "这次整理记忆没有完成，小可能 先醒过来了");
assert.equal(ev("Calico 是个好名字"), "Calico 是个好名字", "unknown text stays verbatim");
const login = "你已登录 Calico，但底层 Codex CLI（codex）尚未登录：请在终端运行 codex login 完成登录，再点「我已登录，重试」，或在左上角切换其他引擎";
assert.equal(ev(login), login, "login copy keeps the product name");
I.setLang("en", { persist: false, notify: false });
assert.equal(ev("Calico 上次的会话意外中断，未能恢复"), "小可能's last session was cut off unexpectedly and could not be resumed");
assert.ok(ev(login).startsWith("You're signed in to Calico"));
I.setLang("zh", { persist: false, notify: false });

assert.equal(I.setAssistantName(""), true, "clearing restores the default");
assert.equal(I.t("calico.inputPlaceholder"), "告诉 Calico 你要做什么…");
assert.equal(input.placeholder, "告诉 Calico 你要做什么…");
assert.equal(ev("Calico 醒了，记忆整理好了"), "Calico 醒了，记忆整理好了");
`
	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("assistant nickname i18n test failed: %v\n%s", err, out)
	}
}

// TestAssistantIdentityThreadDrawerAndSearchLiveSync boots the full bundled
// web/app.js in Node + vm and checks that the nickname reaches the thread
// drawer (rows, branch refs, banner, quotes), topic previews, search hits,
// the composer quote draft and the delete preview; that open surfaces repaint
// on save / clear / reset and across zh/en; that it is HTML-escaped; and that
// stored and outgoing quotes keep the canonical "Calico" the hub matches.
func TestAssistantIdentityThreadDrawerAndSearchLiveSync(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("abs root: %v", err)
	}
	script := `
const assert = require("assert");
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const { readWebAppJS, readWebAppPanelsJS, readWebAppThreadJS } = require(path.join(process.cwd(), "scripts/web-bundle.cjs"));

const i18nSrc = fs.readFileSync(path.join(process.cwd(), "web/i18n.js"), "utf8");
const appSrc = readWebAppJS(process.cwd());
const panelsSrc = readWebAppPanelsJS(process.cwd());
const threadSrc = readWebAppThreadJS(process.cwd());

function makeClassList() {
  const s = new Set();
  return {
    add: (...xs) => xs.forEach((x) => s.add(x)),
    remove: (...xs) => xs.forEach((x) => s.delete(x)),
    toggle: (x, f) => { const on = f === undefined ? !s.has(x) : !!f; on ? s.add(x) : s.delete(x); return on; },
    contains: (x) => s.has(x),
  };
}

const els = new Map();
function makeEl(id = "", tag = "DIV") {
  const attrs = new Map();
  let html = "", txt = "";
  const el = {
    id, tagName: tag, localName: tag.toLowerCase(), nodeType: 1,
    hidden: false, disabled: false, open: false, checked: false, value: "", title: "", tabIndex: 0,
    scrollLeft: 0, scrollTop: 0, scrollWidth: 0, clientWidth: 0, scrollHeight: 0, clientHeight: 0,
    style: { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" },
    dataset: {}, classList: makeClassList(), children: [],
    get innerHTML() { return html; }, set innerHTML(v) { html = String(v ?? ""); },
    get textContent() { return txt; }, set textContent(v) { txt = String(v ?? ""); },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener() {}, removeEventListener() {},
    querySelector(sel) { return sel.startsWith("#") ? getEl(sel) : getEl((el.id || "el") + "::" + sel); },
    querySelectorAll: () => [],
    closest: () => null,
    contains: () => false,
    focus() {}, blur() {}, scrollIntoView() {}, setSelectionRange() {}, remove() {},
    showModal() { el.open = true; },
    close() { el.open = false; },
    append(...cs) { el.children.push(...cs); },
    prepend(...cs) { el.children.unshift(...cs); },
    appendChild(c) { el.children.push(c); return c; },
    insertBefore(c) { el.children.push(c); return c; },
    replaceChildren(...cs) { el.children = cs; },
    after() {}, before() {},
    animate: () => ({ finished: Promise.resolve(), cancel() {}, onfinish: null }),
    getBoundingClientRect: () => ({ top: 0, left: 0, right: 400, bottom: 300, width: 400, height: 300 }),
  };
  return el;
}
function getEl(sel) {
  if (!els.has(sel)) els.set(sel, makeEl(sel.startsWith("#") ? sel.slice(1) : sel));
  return els.get(sel);
}

let identity = { name: "Calico", assistant_name: "", assistant_avatar: "", default_name: "Calico", max_name_runes: 32, max_avatar_bytes: 65536 };
const deletePreview = {
  ids: ["e1", "e2"],
  items: [
    { id: "e1", role: "user", text: "Check latency" },
    { id: "e2", role: "calico", text: "Latency is healthy" },
  ],
  queued_ids: [],
};
const jsonRes = (v) => ({ ok: true, status: 200, headers: { get: () => "" }, json: async () => v, text: async () => JSON.stringify(v) });

const storage = new Map();
const ctx = vm.createContext({
  console, Math, Date, JSON, RegExp, Set, Map, Array, Object, String, Number, Boolean, Error, Promise, URL, URLSearchParams,
  encodeURIComponent, decodeURIComponent, parseInt, parseFloat, isNaN, isFinite,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
  requestAnimationFrame: (fn) => { fn(0); return 1; }, cancelAnimationFrame() {},
  queueMicrotask: (fn) => Promise.resolve().then(fn),
  performance: { now: () => 1000 },
  innerWidth: 1440, innerHeight: 900, devicePixelRatio: 2,
  visualViewport: { width: 1440, height: 900, offsetTop: 0, scale: 1, addEventListener() {}, removeEventListener() {} },
  scrollTo() {}, open() {}, getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  navigator: { platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], userAgent: "Test", clipboard: { writeText: async () => {} } },
  location: { origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", hash: "#/calico", pathname: "/", search: "" },
  history: { replaceState() {}, pushState() {} },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "", paddingLeft: "14px", paddingRight: "14px", paddingTop: "12px", paddingBottom: "12px" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async (url, opts = {}) => {
    const u = String(url || "");
    const method = String(opts.method || "GET").toUpperCase();
    const body = opts.body ? JSON.parse(opts.body) : {};
    if (u.endsWith("/api/identity")) {
      if (method === "POST") {
        if (body.reset) identity = { ...identity, name: "Calico", assistant_name: "", assistant_avatar: "" };
        else if (typeof body.assistant_name === "string") {
          const name = body.assistant_name.trim();
          identity = { ...identity, assistant_name: name, name: name || "Calico" };
        }
      }
      return jsonRes({ ...identity });
    }
    if (u.endsWith("/api/chat/delete")) return jsonRes(deletePreview);
    return jsonRes({});
  },
  EventSource: function () { this.close = () => {}; this.addEventListener = () => {}; },
  AbortController: function () { this.signal = {}; this.abort = () => {}; },
  MutationObserver: function () { this.observe = () => {}; this.disconnect = () => {}; },
  ResizeObserver: function () { this.observe = () => {}; this.disconnect = () => {}; },
  IntersectionObserver: function () { this.observe = () => {}; this.disconnect = () => {}; },
  CustomEvent: function (t, o) { this.type = t; this.detail = o?.detail; },
  Event: function (t) { this.type = t; },
  HTMLElement: function () {},
  HTMLDialogElement: function () {},
  Element: function () {},
  Node: { ELEMENT_NODE: 1, TEXT_NODE: 3 },
  CSS: { escape: (s) => String(s), supports: () => false },
  document: {
    hidden: false, visibilityState: "visible", activeElement: null,
    documentElement: {
      lang: "zh-CN", dataset: {}, classList: makeClassList(),
      style: { setProperty() {}, removeProperty() {} },
      getAttribute: () => "light", setAttribute() {}, removeAttribute() {},
    },
    body: makeEl("body", "BODY"),
    head: makeEl("head", "HEAD"),
    querySelector: (sel) => (sel === ".chat-delete" ? null : getEl(sel)),
    querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => {
      const el = makeEl("", tag.toUpperCase());
      if (tag.toLowerCase() === "dialog") {
        const turn = makeEl("del-turn", "INPUT");
        turn.checked = true;
        turn.parentElement = makeEl("del-turn-wrap", "LABEL");
        turn.nextElementSibling = makeEl("del-turn-lbl", "SPAN");
        const list = makeEl("del-list", "UL");
        const cancelBtn = makeEl("del-cancel", "BUTTON");
        const confirmBtn = makeEl("del-confirm", "BUTTON");
        el._delList = list;
        el.querySelector = (s) => {
          if (s === '[value="turn"]') return turn;
          if (s === "ul") return list;
          if (s === ".confirm") return confirmBtn;
          if (s === "footer button") return cancelBtn;
          return makeEl("", "DIV");
        };
      }
      return el;
    },
    createTextNode: (t) => ({ nodeType: 3, textContent: String(t) }),
    addEventListener() {}, removeEventListener() {},
  },
});
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const bootMarker = "  boot();\n})();";
assert.equal(appSrc.includes(bootMarker), true, "boot marker present in web/app.js");
const expose = [
  "  window.__ID_TEST = {",
  "    saveIdentityPatch, computeReplyThreads, setReply, getReplyTo: () => replyTo, renderSuper, renderCalicoThreadsMenu,",
  "    renderThreadDrawer, renderSuperQuoteHtml, buildSuperQuoteInfo, indexInPlaceCalicoReplies, confirmChatDelete, renderSide,",
  "    applyOnbComposer, title, histName, mountAppPanelsIfRegistered,",
  "    setSup: (s) => { sup = normSup(s); },",
  "    openDrawerOn: (rootId) => { activeThreadRoot = rootId; activeThreadAnchor = rootId; $('#thread-drawer').hidden = false; renderThreadDrawer(); },",
  "    openSearchWithHits: (q, hits) => {",
  "      $('#super-search-input').value = q;",
  "      searchQuery = q; searchHits = hits; searchTotal = hits.length; searchHasMore = false;",
  "      superSearchOpen = true; window.__calicoRefreshSearchResults();",
  "    },",
  "  };",
].join("\n");
vm.runInContext(appSrc.replace(bootMarker, expose + "\n})();"), ctx, { filename: "web/app.js" });
// Timer rows and event labels live in the lazy /app-panels.js chunk.
const panelsMarker = "  return __panelsExport;\n};";
assert.equal(panelsSrc.includes(panelsMarker), true, "export marker present in web/app-panels.js");
vm.runInContext(panelsSrc.replace(panelsMarker, "  Object.assign(window.__ID_TEST, { formatEventFromLabel, renderTimerRowHTML });\n" + panelsMarker), ctx, { filename: "web/app-panels.js" });
vm.runInContext(threadSrc, ctx, { filename: "web/app-thread.js" });
const T = ctx.__ID_TEST;
assert.ok(T.mountAppPanelsIfRegistered(), "app-panels.js mounts");
// renderSuper reads scroll metrics from the thread's scroller.
getEl("#super-thread").parentElement = getEl("#calico-scroll");
const I = ctx.CalicoI18n;

// A thread with an assistant reply, a branch under it, a root quote and a
// missing older root, all carrying the canonical who="Calico" the hub stores.
const now = Date.now();
const entries = [
  { id: "e1", role: "user", text: "Check cache hit rate", at: new Date(now - 120000).toISOString(), topic: "Cache audit", re: { entry: "e0", who: "Calico", text: "Previous audit note", excerpt: true } },
  { id: "e2", role: "calico", text: "Hit rate is 96.4%", at: new Date(now - 90000).toISOString(), topic: "Cache audit", re: { entry: "e1", who: "你", text: "Check cache hit rate" } },
  { id: "e3", role: "user", text: "What about p99?", at: new Date(now - 60000).toISOString(), topic: "Cache audit", re: { entry: "e2", who: "Calico", text: "Hit rate is 96.4%" } },
  { id: "e4", role: "calico", text: "p99 is 14ms", at: new Date(now - 30000).toISOString(), topic: "Cache audit", re: { entry: "e2", who: "Calico", text: "Hit rate is 96.4%" } },
  // Topic-less excerpt quote: the main chat shows its author, not a topic bar.
  { id: "e10", role: "calico", text: "Deploy finished", at: new Date(now - 20000).toISOString() },
  { id: "e11", role: "user", text: "Thanks", at: new Date(now - 10000).toISOString(), re: { entry: "e10", who: "Calico", text: "Deploy finished", excerpt: true } },
];
T.setSup({
  router: { status: "idle", alive: true },
  entries,
  topics: [{
    root_id: "e0", latest_id: "e4", latest_role: "calico", latest_at: entries[3].at,
    entry_ids: ["e1", "e2", "e3", "e4"], parent_ids: { e2: "e1", e3: "e2", e4: "e2" },
    total_count: 5, reply_count: 4, branch_count: 1,
    topic: "Cache audit", title: "Cache audit", preview: "p99 is 14ms", preview_role: "calico",
    missing_root: { id: "e0", who: "Calico", text: "Older root summary" },
    stuck: true, // the topic list shows previews for stuck topics
  }],
  threads: [], workers: [], pending: [], pinned: [],
});
const searchHits = [
  { id: "e1", role: "user", at: entries[0].at, snippet: "Check cache hit rate" },
  { id: "e2", role: "calico", at: entries[1].at, snippet: "Hit rate is 96.4%" },
  { id: "e9", role: "event", at: entries[2].at, snippet: "Worker finished" },
];

(async () => {
  I.setLang("zh", { persist: false, notify: false });
  T.renderSuper({ force: true });
  T.openDrawerOn("e0");
  T.openSearchWithHits("cache", searchHits);
  T.setReply(entries[1], { focus: false });

  const tdList = getEl("#td-list");
  const tdTargetText = getEl("#td-target-text");
  const ssList = getEl("#super-search-list");
  const reDraftWho = getEl("#re-draft").querySelector(".re-who");
  const preview = () => T.computeReplyThreads(entries).allThreads.get("e0").preview;
  const mainQuote = (name) => '<span class="re-who">' + name + '</span><span class="re-snip">“Deploy finished”</span>';
  const mainChat = getEl("#super-thread");
  const topicList = () => { T.renderCalicoThreadsMenu(); return getEl("#calico-threads-list").innerHTML; };

  assert.ok(tdList.innerHTML.includes('<span class="td-who">Calico</span>'), "drawer shows default Calico");
  assert.ok(tdList.innerHTML.includes("<b>Calico</b>Older root summary"), "missing root shows default Calico");
  assert.ok(tdList.innerHTML.includes('<span class="re-who">Calico</span>'), "root quote shows default Calico");
  assert.ok(tdTargetText.innerHTML.includes("Calico"), "drawer banner shows default Calico");
  assert.equal(preview(), "Calico：p99 is 14ms");
  assert.ok(ssList.innerHTML.includes('<span class="ss-who calico">Calico</span>'), "search hit shows default Calico");
  assert.ok(ssList.innerHTML.includes('<span class="ss-who user">你</span>'));
  assert.ok(ssList.innerHTML.includes('<span class="ss-who task">事件</span>'));
  assert.equal(reDraftWho.textContent, "Calico", "quote draft shows default Calico");
  assert.ok(mainChat.innerHTML.includes(mainQuote("Calico")), "main chat quote shows default Calico");
  assert.ok(topicList().includes("Calico：p99 is 14ms"), "topic list preview shows default Calico");

  // Save while drawer, search and quote draft are all open.
  await T.saveIdentityPatch({ assistant_name: "Nexus" });
  assert.ok(tdList.innerHTML.includes('<span class="td-who">Nexus</span>'), "open drawer repaints rows");
  assert.ok(!tdList.innerHTML.includes('<span class="td-who">Calico</span>'), "open drawer drops stale Calico rows");
  assert.ok(tdList.innerHTML.includes("Nexus「Hit rate is 96.4%」"), "branch ref follows nickname");
  assert.ok(tdList.innerHTML.includes("<b>Nexus</b>Older root summary"), "missing root follows nickname");
  assert.ok(tdList.innerHTML.includes('<span class="re-who">Nexus</span>'), "root quote follows nickname");
  assert.ok(tdTargetText.innerHTML.includes("Nexus"), "drawer banner follows nickname");
  assert.equal(preview(), "Nexus：p99 is 14ms", "topic preview cache invalidates");
  assert.ok(ssList.innerHTML.includes('<span class="ss-who calico">Nexus</span>'), "open search repaints");
  assert.ok(!ssList.innerHTML.includes('<span class="ss-who calico">Calico</span>'));
  assert.ok(ssList.innerHTML.includes('<span class="ss-who user">你</span>'));
  assert.ok(ssList.innerHTML.includes('<span class="ss-who task">事件</span>'));
  assert.equal(reDraftWho.textContent, "Nexus", "open quote draft repaints");
  assert.ok(mainChat.innerHTML.includes(mainQuote("Nexus")) && !mainChat.innerHTML.includes(mainQuote("Calico")), "main chat quote repaints");
  assert.ok(topicList().includes("Nexus：p99 is 14ms"), "topic list preview cache invalidates");
  assert.equal(T.getReplyTo().who, "Calico", "outgoing quote keeps the canonical who the hub matches");
  // A language switch runs applyDOM (fixed data-i18n copy) before renderSide.
  const navName = getEl("#nav-calico .name");
  assert.equal(navName.textContent, "和 Nexus 对话", "sidebar entry follows nickname on save");
  navName.textContent = "和 Calico 对话";
  T.renderSide();
  assert.equal(navName.textContent, "和 Nexus 对话", "renderSide restores the nickname after applyDOM");

  // Main chat quotes: canonical "Calico" maps to the nickname; an external
  // author literally named Calico and the pick label stay verbatim.
  const info = T.computeReplyThreads(entries);
  const quote = (q, k, e) => T.renderSuperQuoteHtml(T.buildSuperQuoteInfo(q, k, 0, "", null, entries, info, info, { isUserEntry: true }), e, info.byId, info, info);
  assert.ok(quote({ entry: "e2", who: "Calico", text: "Hit rate is 96.4%" }, "e3", entries[2]).includes('<span class="re-who">Nexus</span>'));
  assert.ok(quote({ who: "Calico", text: "Quoted external message" }, "e_ext", { id: "e_ext", role: "user", text: "hi" }).includes('<span class="re-who">Calico</span>'));
  assert.ok(quote({ entry: "e2", who: "你选择了", text: "「继续」" }, "e_pick", { id: "e_pick", role: "user", text: "继续" }).includes('<span class="re-who">你选择了</span>'));

  // A reply to a worker's event quotes the human's message with the worker on it: still the human's words.
  const byWorker = (q) => T.buildSuperQuoteInfo(q, "e9", 0, "", null, entries, info, info);
  assert.equal(byWorker({ entry: "e1", who: "你", worker: "wk-a", text: "Check latency" }).isWorkerQuote, false);
  assert.equal(byWorker({ who: "wk-a", worker: "wk-a", text: "done" }).isWorkerQuote, true);
  const inPlace = T.indexInPlaceCalicoReplies([
    { id: "e20", role: "calico", text: "On it.", re: { entry: "e1", who: "你", worker: "wk-a" } },
    { id: "e21", role: "calico", text: "The worker is done.", re: { entry: "e1", who: "wk-a", worker: "wk-a" } },
  ]);
  assert.deepEqual(inPlace.get("e1").all.map((r) => r.id), ["e20"], "a card keeps its Calico reply that names a worker");

  ctx.document.body.children = [];
  await T.confirmChatDelete("e2");
  const dlg = ctx.document.body.children.find((c) => c && c.tagName === "DIALOG");
  assert.ok(dlg, "confirmChatDelete mounts a dialog");
  assert.deepEqual(dlg._delList.children.map((li) => li.textContent), ["你 · Check latency", "Nexus · Latency is healthy"]);

  I.setLang("en", { persist: false, notify: false });
  ctx.window.__calicoRefreshSearchLang();
  T.renderThreadDrawer();
  assert.ok(ssList.innerHTML.includes('<span class="ss-who calico">Nexus</span>'), "en search keeps Nexus");
  assert.ok(ssList.innerHTML.includes('<span class="ss-who user">You</span>'));
  assert.ok(ssList.innerHTML.includes('<span class="ss-who task">Event</span>'));
  assert.ok(tdList.innerHTML.includes('<span class="td-who">Nexus</span>'), "en drawer keeps Nexus");
  assert.ok(tdList.innerHTML.includes('<span class="td-who">You</span>'));
  I.setLang("zh", { persist: false, notify: false });

  const payload = '<img src=x onerror="alert(1)">';
  const escaped = "&lt;img src=x onerror=&quot;alert(1)&quot;&gt;";
  await T.saveIdentityPatch({ assistant_name: payload });
  assert.ok(ssList.innerHTML.includes('<span class="ss-who calico">' + escaped + "</span>") && !ssList.innerHTML.includes(payload), "search escapes nickname");
  assert.ok(tdList.innerHTML.includes('<span class="td-who">' + escaped + "</span>") && !tdList.innerHTML.includes(payload), "drawer escapes nickname");
  assert.ok(tdTargetText.innerHTML.includes(escaped) && !tdTargetText.innerHTML.includes(payload), "banner escapes nickname");

  await T.saveIdentityPatch({ assistant_name: "" });
  assert.ok(tdList.innerHTML.includes('<span class="td-who">Calico</span>'), "clear reverts drawer");
  assert.ok(ssList.innerHTML.includes('<span class="ss-who calico">Calico</span>'), "clear reverts search");
  assert.equal(reDraftWho.textContent, "Calico", "clear reverts quote draft");
  assert.ok(mainChat.innerHTML.includes(mainQuote("Calico")), "clear reverts main chat quote");
  const superInput = getEl("#super-input");
  superInput.value = "草稿 {assistant} $&";
  await T.saveIdentityPatch({ assistant_name: "小可能" });
  assert.ok(ssList.innerHTML.includes('<span class="ss-who calico">小可能</span>'));
  // Assistant-facing labels follow the nickname; the composer draft is untouched.
  assert.equal(superInput.value, "草稿 {assistant} $&", "rename keeps the composer draft");
  superInput.dataset.onbGated = "1";
  T.applyOnbComposer("inactive");
  assert.equal(superInput.placeholder, "告诉 小可能 你要做什么…", "leaving the onboarding gate restores the nickname placeholder");
  assert.equal(T.title({ name: "calico" }), "小可能");
  assert.equal(T.histName({ name: "calico", title: "Calico · 交接前的会话（12-17 10:00）" }), "小可能 · 交接前的会话（12-17 10:00）");
  assert.equal(T.histName({ name: "calico", label: "周报会话", title: "Calico · 做梦前的会话（12-17 10:00）" }), "周报会话", "user labels stay");
  assert.equal(T.histName({ name: "claude-1", title: "Calico · 发布清单" }), "Calico · 发布清单", "worker titles stay verbatim");
  assert.equal(T.formatEventFromLabel("calico"), "小可能");
  const timerRow = T.renderTimerRowHTML({ id: "m1", spec: "daily 09:00", enabled: true, next_run: entries[0].at, owner: "calico", target: "", text: "check", runs: [] });
  assert.ok(timerRow.includes("→ 小可能") && timerRow.includes("小可能 设的"), "timer target/owner follow the nickname");
  await T.saveIdentityPatch({ reset: true });
  assert.ok(tdList.innerHTML.includes('<span class="td-who">Calico</span>'), "reset reverts drawer");
  assert.ok(ssList.innerHTML.includes('<span class="ss-who calico">Calico</span>'), "reset reverts search");
  assert.equal(preview(), "Calico：p99 is 14ms");
  assert.ok(topicList().includes("Calico：p99 is 14ms"), "reset reverts topic list preview");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("thread drawer & search live-sync runtime test failed: %v\n%s", err, out)
	}
}
