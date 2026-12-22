package calico

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// TestSuperIntegrationsHookBaseURL verifies that GET /api/super/integrations
// attaches the optional hook_base_url field using the hub's non-loopback
// reachable address (explicit -url / proxied non-loopback host / detected LAN
// IPv4 or IPv6), and omits it whenever only loopback addresses exist.
func TestSuperIntegrationsHookBaseURL(t *testing.T) {
	t.Parallel()

	lanIfaces := func() []lanIface {
		return []lanIface{
			{Name: "lo", Flags: net.FlagUp | net.FlagLoopback, IPs: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}},
			{Name: "eth0", Flags: net.FlagUp, IPs: []net.IP{net.ParseIP("10.1.2.3"), net.ParseIP("2001:db8::42")}},
		}
	}
	pureV6Ifaces := func() []lanIface {
		return []lanIface{
			{Name: "lo", Flags: net.FlagUp | net.FlagLoopback, IPs: []net.IP{net.ParseIP("::1")}},
			{Name: "eth0", Flags: net.FlagUp, IPs: []net.IP{net.ParseIP("2001:db8::42")}},
		}
	}
	loopbackOnlyIfaces := func() []lanIface {
		return []lanIface{
			{Name: "lo", Flags: net.FlagUp | net.FlagLoopback, IPs: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}},
		}
	}

	cases := []struct {
		name       string
		port       int
		listenIP   net.IP
		publicURLs []string
		ifaces     func() []lanIface
		reqURL     string
		wantBase   string
		wantKey    bool
	}{
		{
			name:       "explicit public url wins over loopback request and LAN",
			port:       7788,
			listenIP:   net.ParseIP("127.0.0.1"),
			publicURLs: []string{"https://calico.example.com/"},
			ifaces:     lanIfaces,
			reqURL:     "http://127.0.0.1:7788/api/super/integrations",
			wantBase:   "https://calico.example.com",
			wantKey:    true,
		},
		{
			name:     "wildcard listen returns LAN IPv4 for loopback request",
			port:     7788,
			listenIP: net.IPv6unspecified,
			ifaces:   lanIfaces,
			reqURL:   "http://127.0.0.1:17788/api/super/integrations",
			wantBase: "http://10.1.2.3:7788",
			wantKey:  true,
		},
		{
			name:     "wildcard listen preserves proxied non-loopback request host",
			port:     7788,
			listenIP: net.IPv6unspecified,
			ifaces:   lanIfaces,
			reqURL:   "http://hub.lan:7788/api/super/integrations",
			wantBase: "http://hub.lan:7788",
			wantKey:  true,
		},
		{
			name:     "pure IPv6 host returns bracketed IPv6 hook_base_url",
			port:     7788,
			listenIP: net.IPv6unspecified,
			ifaces:   pureV6Ifaces,
			reqURL:   "http://[::1]:7788/api/super/integrations",
			wantBase: "http://[2001:db8::42]:7788",
			wantKey:  true,
		},
		{
			name:     "loopback-only bind without public url omits hook_base_url",
			port:     7788,
			listenIP: net.ParseIP("127.0.0.1"),
			ifaces:   lanIfaces,
			reqURL:   "http://127.0.0.1:7788/api/super/integrations",
			wantBase: "",
			wantKey:  false,
		},
		{
			name:     "wildcard listen with only loopback interfaces omits hook_base_url",
			port:     7788,
			listenIP: net.IPv6unspecified,
			ifaces:   loopbackOnlyIfaces,
			reqURL:   "http://127.0.0.1:7788/api/super/integrations",
			wantBase: "",
			wantKey:  false,
		},
		{
			name:       "explicit loopback-only public url omits hook_base_url",
			port:       7788,
			listenIP:   net.IPv6unspecified,
			publicURLs: []string{"http://127.0.0.1:7788"},
			ifaces:     lanIfaces,
			reqURL:     "http://127.0.0.1:7788/api/super/integrations",
			wantBase:   "",
			wantKey:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			s := &Server{
				token:      "tok-hook-url",
				home:       dir,
				port:       tc.port,
				listenIP:   tc.listenIP,
				publicURLs: tc.publicURLs,
				lanIfaces:  tc.ifaces,
			}
			sp, err := newSuper(s, dir)
			if err != nil {
				t.Fatalf("newSuper: %v", err)
			}
			t.Cleanup(func() { sp.db.Close() })
			s.sup = sp

			mux := http.NewServeMux()
			s.superRoutes(mux)

			req := httptest.NewRequest(http.MethodGet, tc.reqURL, nil)
			req.Header.Set("Authorization", "Bearer "+s.token)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /api/super/integrations = %d: %s", rec.Code, rec.Body.String())
			}

			var raw map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
				t.Fatalf("unmarshal response: %v", err)
			}
			gotVal, hasKey := raw["hook_base_url"]
			if hasKey != tc.wantKey {
				t.Fatalf("hook_base_url present=%v (val=%v), want present=%v", hasKey, gotVal, tc.wantKey)
			}
			gotBase, _ := gotVal.(string)
			if gotBase != tc.wantBase {
				t.Fatalf("hook_base_url = %q, want %q", gotBase, tc.wantBase)
			}

			// ETag matches on repeat request.
			etag := rec.Header().Get("ETag")
			if etag == "" {
				t.Fatal("missing ETag header")
			}
			req2 := httptest.NewRequest(http.MethodGet, tc.reqURL, nil)
			req2.Header.Set("Authorization", "Bearer "+s.token)
			req2.Header.Set("If-None-Match", etag)
			rec2 := httptest.NewRecorder()
			mux.ServeHTTP(rec2, req2)
			if rec2.Code != http.StatusNotModified {
				t.Fatalf("repeat GET with ETag = %d, want 304", rec2.Code)
			}
		})
	}
}

// TestHookBaseURLFrontendContract locks the frontend smart origin selection for
// the local script webhook endpoint and "Copy AI prompt" action in web/app.js:
//   - loopback location.origin (127.0.0.1:17788, localhost, [::1]) prefers
//     backend hook_base_url when valid & non-loopback;
//   - non-loopback domain / LAN IP / IPv6 location.origin stays unchanged;
//   - missing, empty, invalid, or loopback hook_base_url cleanly falls back to
//     location.origin.
func TestHookBaseURLFrontendContract(t *testing.T) {
	t.Parallel()
	requireNode(t)

	root := filepath.Join("..", "..")
	webApp, err := readWebAllAppJS(filepath.Join(root, "web"))
	if err != nil {
		t.Fatalf("read web app bundle: %v", err)
	}
	for _, needle := range []string{"function isLoopbackOrigin(", "function resolveHookOrigin("} {
		if !strings.Contains(string(webApp), needle) {
			t.Fatalf("web/app.js missing %q", needle)
		}
	}

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const bundle = require("./scripts/web-bundle.cjs");
const appSrc = bundle.readWebAppJS();
const panelsSrc = bundle.readWebAppPanelsJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "app.js keeps boot tail marker");

function makeClassList() {
  const set = new Set();
  return {
    add() { for (const c of arguments) if (c) set.add(c); },
    remove() { for (const c of arguments) set.delete(c); },
    toggle(c, f) { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains(c) { return set.has(c); },
    toString() { return Array.from(set).join(" "); },
  };
}

function makeEl(id) {
  const attrs = new Map();
  const listeners = new Map();
  const el = {
    id, tagName: "DIV", value: "", textContent: "", innerHTML: "",
    hidden: false, disabled: false, checked: false, className: "", title: "",
    style: { setProperty() {}, removeProperty() {} },
    dataset: {}, classList: makeClassList(), children: [],
    isConnected: true, _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (l) listeners.set(type, l.filter((f) => f !== fn)); },
    dispatch(type, ev = {}) {
      const e = { type, target: this, currentTarget: this, preventDefault() {}, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) { if (!this._qs[sel]) this._qs[sel] = makeEl(id + ":" + sel); return this._qs[sel]; },
    querySelectorAll(sel) { return this._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; }, contains() { return false; },
    append() {}, remove() {}, after() {}, focus() {}, click() {}, scrollIntoView() {},
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 260, width: 260, height: 40 }; },
  };
  Object.defineProperties(el, {
    parentNode: { value: null, writable: true, enumerable: false, configurable: true },
    parentElement: { value: null, writable: true, enumerable: false, configurable: true },
    [Symbol.for("nodejs.util.inspect.custom")]: { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true },
  });
  return el;
}

const storage = new Map();
const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) { const el = makeEl(sel); el.parentElement = makeEl(sel + ":parent"); bySel.set(sel, el); }
  return bySel.get(sel);
}
const copiedTexts = [];
const doc = {
  documentElement: makeEl("html"), body: makeEl("body"),
  hidden: false, hasFocus() { return true; },
  createElement(tag) { return makeEl(tag); },
  getElementById(id) { return getEl("#" + id); },
  querySelector(sel) { return sel === "dialog[open]" ? null : getEl(sel); },
  querySelectorAll() { return []; },
  addEventListener() {}, removeEventListener() {},
};
const ctx = {
  console, document: doc, window: null, globalThis: null,
  location: { hash: "#/auto", search: "", pathname: "/", origin: "http://127.0.0.1:17788", href: "http://127.0.0.1:17788/#/auto" },
  history: { state: {}, replaceState() {}, pushState() {}, back() {} },
  navigator: {
    userAgent: "NodeTest", platform: "MacIntel", language: "zh-CN", languages: ["zh-CN", "zh"],
    clipboard: { writeText: async (text) => { copiedTexts.push(String(text)); } },
  },
  localStorage: {
    getItem(k) { return storage.has(k) ? storage.get(k) : null; },
    setItem(k, v) { storage.set(k, String(v)); },
    removeItem(k) { storage.delete(k); },
  },
  matchMedia() { return { matches: false, addEventListener() {}, addListener() {}, removeEventListener() {} }; },
  MutationObserver: class { observe() {} disconnect() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  CSS: { escape(s) { return String(s); }, supports() { return true; } },
  URL, URLSearchParams, Blob, Uint8Array, TextEncoder, atob, AbortController,
  crypto: { randomUUID() { return "hook-uuid-1"; } },
  performance: { now() { return 1000; } },
  requestAnimationFrame(fn) { try { fn(1000); } catch (e) {} return 0; },
  cancelAnimationFrame() {},
  setTimeout() { return 0; }, clearTimeout() {},
  setInterval() { return 0; }, clearInterval() {},
  queueMicrotask, addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  focus() {},
  Event, CustomEvent, HTMLDialogElement: { prototype: {} },
  getComputedStyle() { return { getPropertyValue() { return ""; } }; },
  getSelection() { return { isCollapsed: true, toString() { return ""; } }; },
  fetch: async () => ({ ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ ok: true }) }),
};
ctx.window = ctx;
ctx.globalThis = ctx;
vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const expose = "  globalThis.__T = { setInt: (v) => { intPayload = v; }, integrationsHTML, mountAppPanelsIfRegistered };\n})();";
vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
vm.runInNewContext(panelsSrc.replace("  return __panelsExport;\n};", "  Object.assign(globalThis.__T, { isLoopbackOrigin, resolveHookOrigin });\n  return __panelsExport;\n};"), ctx, { filename: "web/app-panels.js" });
ctx.__T.mountAppPanelsIfRegistered();
const T = ctx.__T;

async function clickCopyAI(payload) {
  T.setInt(payload);
  copiedTexts.length = 0;
  const autoBody = getEl("#auto-body");
  const btn = makeEl("copy-hook-ai");
  btn.setAttribute("data-copy-hook-ai", "");
  btn.closest = (sel) => (sel === "button" ? btn : null);
  autoBody.dispatch("click", { target: btn });
  await new Promise((r) => setImmediate(r));
  assert.equal(copiedTexts.length, 1, "expected AI prompt copied once");
  return copiedTexts[0];
}

(async () => {
  // 1) Mac local PWA proxy (127.0.0.1:17788) prefers hub hook_base_url
  ctx.location.origin = "http://127.0.0.1:17788";
  const pLan = { integrations: [], notify: {}, hook_key: "k123", hook_base_url: "http://10.1.2.3:7788" };
  const htmlLan = T.integrationsHTML(pLan, { plugins: [] });
  assert.ok(htmlLan.includes('<span id="int-local-hook-url">http://10.1.2.3:7788/hooks/ci?key=k123</span>'), "Mac proxy must show hub LAN hook URL");
  assert.ok(htmlLan.includes('data-copy="http://10.1.2.3:7788/hooks/ci?key=k123"'), "Copy button must copy hub LAN hook URL");
  assert.equal(htmlLan.includes("127.0.0.1:17788"), false, "Mac proxy URL must not leak into hook display");
  const promptLan = await clickCopyAI(pLan);
  assert.ok(promptLan.includes("POST http://10.1.2.3:7788/hooks/<source>?key=$CALICO_HOOK_KEY"), "AI prompt must use hub LAN URL");
  assert.equal(promptLan.includes("127.0.0.1:17788"), false, "AI prompt must not contain 127.0.0.1:17788");

  // 2) localhost / [::1] / 127.x loopback origins also prefer hub hook_base_url (including trailing slash & IPv6)
  for (const lo of ["http://localhost:17788", "http://[::1]:17788", "http://127.0.1.1:7788"]) {
    ctx.location.origin = lo;
    assert.equal(T.resolveHookOrigin({ hook_base_url: "https://calico.example.com/" }), "https://calico.example.com");
    assert.equal(T.resolveHookOrigin({ hook_base_url: "http://[2001:db8::42]:7788" }), "http://[2001:db8::42]:7788");
  }

  // 3) Non-loopback domain / LAN IP / IPv6 origins keep location.origin unchanged
  for (const orig of ["https://myhub.example.com", "http://192.168.1.20:7788", "http://[2001:db8::9]:7788"]) {
    ctx.location.origin = orig;
    const pNonLoop = { integrations: [], notify: {}, hook_key: "k456", hook_base_url: "http://10.1.2.3:7788" };
    const html = T.integrationsHTML(pNonLoop, { plugins: [] });
    assert.ok(html.includes('<span id="int-local-hook-url">' + orig + '/hooks/ci?key=k456</span>'), "non-loopback origin " + orig + " must stay unchanged");
    const prompt = await clickCopyAI(pNonLoop);
    assert.ok(prompt.includes("POST " + orig + "/hooks/<source>?key=$CALICO_HOOK_KEY"), "AI prompt for " + orig + " must keep location.origin");
  }

  // 4) Fallback to location.origin when hook_base_url is omitted, empty, malformed, or loopback
  ctx.location.origin = "http://127.0.0.1:17788";
  for (const bad of [undefined, "", "   ", "javascript:alert(1)", "http://127.0.0.1:7788", "http://localhost:7788", "http://[::1]:7788"]) {
    const pBad = bad === undefined
      ? { integrations: [], notify: {}, hook_key: "k789" }
      : { integrations: [], notify: {}, hook_key: "k789", hook_base_url: bad };
    const html = T.integrationsHTML(pBad, { plugins: [] });
    assert.ok(html.includes('<span id="int-local-hook-url">http://127.0.0.1:17788/hooks/ci?key=k789</span>'), "fallback failed for hook_base_url=" + String(bad));
    const prompt = await clickCopyAI(pBad);
    assert.ok(prompt.includes("POST http://127.0.0.1:17788/hooks/<source>?key=$CALICO_HOOK_KEY"), "AI prompt fallback failed for hook_base_url=" + String(bad));
  }

  console.log("hook_base_url frontend contract ok");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("node frontend contract failed: %v\n%s", err, string(out))
	}
}
