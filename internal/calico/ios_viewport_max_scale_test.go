package calico

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/bibibox/calico/web"
)

func TestIOSViewportMaxScalePrePaint(t *testing.T) {
	t.Parallel()

	const wantStaticViewport = `<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover, interactive-widget=resizes-content">`

	servedHTML, err := web.FS.ReadFile("index.html")
	if err != nil {
		t.Fatalf("web.FS.ReadFile(index.html): %v", err)
	}
	if !strings.Contains(string(servedHTML), wantStaticViewport) {
		t.Fatalf("served web.FS index.html missing expected static viewport meta tag")
	}

	requireNode(t)

	root := filepath.Join("..", "..")
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const BASE_VIEWPORT = "width=device-width, initial-scale=1, viewport-fit=cover, interactive-widget=resizes-content";
const LOCKED_VIEWPORT = BASE_VIEWPORT + ", maximum-scale=1";

const webHTML = fs.readFileSync("web/index.html", "utf8");
const servedHTML = process.argv[1];

function extractHeadAndViewportScript(label, html) {
  const headMatch = html.match(/<head>([\s\S]*?)<\/head>/);
  assert.ok(headMatch, label + ": must contain <head>...</head>");
  const head = headMatch[1];

  const vpMetaMatch = head.match(/<meta\s+name="viewport"\s+content="([^"]*)"\s*>/);
  assert.ok(vpMetaMatch, label + ": must declare static meta[name=viewport]");
  assert.equal(vpMetaMatch[1], BASE_VIEWPORT, label + ": static viewport meta must stay untouched without hardcoded maximum-scale");

  // Viewport clamping script must appear immediately after meta[name="viewport"]
  // (only whitespace or HTML comments allowed in between) and strictly before any stylesheet link.
  const immediateMatch = head.match(/<meta\s+name="viewport"\s+content="[^"]*"\s*>(?:\s*<!--[\s\S]*?-->)*\s*<script>([\s\S]*?)<\/script>/);
  assert.ok(immediateMatch, label + ": viewport inline <script> must immediately follow meta[name=viewport]");

  const vpScriptPos = head.indexOf(immediateMatch[0]) + immediateMatch[0].indexOf("<script>");
  const firstStylesheetPos = head.indexOf('<link rel="stylesheet"');
  assert.ok(firstStylesheetPos > 0 && vpScriptPos < firstStylesheetPos, label + ": viewport inline <script> must precede stylesheets (before first paint)");

  const allHeadScripts = [...head.matchAll(/<script>([\s\S]*?)<\/script>/g)].map((m) => m[1]);
  assert.ok(allHeadScripts.length >= 2, label + ": <head> should keep both viewport and theme/lang pre-paint scripts");

  return { vpScript: immediateMatch[1], allHeadScripts };
}

const webExtracted = extractHeadAndViewportScript("web/index.html", webHTML);
const servedExtracted = extractHeadAndViewportScript("web.FS/index.html", servedHTML);
assert.equal(servedExtracted.vpScript, webExtracted.vpScript, "served web.FS/index.html viewport script must match web/index.html");

function makeViewportMeta(initialContent) {
  let attrVal = initialContent;
  const meta = {
    name: "viewport",
    setCalls: 0,
    get content() {
      return attrVal == null ? "" : attrVal;
    },
    set content(v) {
      meta.setCalls++;
      attrVal = String(v);
    },
    getAttribute(k) {
      return k === "content" ? attrVal : null;
    },
    setAttribute(k, v) {
      if (k === "content") {
        meta.setCalls++;
        attrVal = String(v);
      }
    },
  };
  return meta;
}

function runViewportScript(scriptSrc, { navigator, initialContent = BASE_VIEWPORT, includeMeta = true, runs = 1 }) {
  const vp = includeMeta ? makeViewportMeta(initialContent) : null;
  const sandbox = {
    document: {
      querySelector: (sel) => (sel === 'meta[name="viewport"]' ? vp : null),
    },
  };
  if (navigator !== undefined) sandbox.navigator = navigator;
  const ctx = vm.createContext(sandbox);
  for (let i = 0; i < runs; i++) {
    vm.runInContext(scriptSrc, ctx);
  }
  return vp;
}

for (const [label, extracted] of [
  ["web/index.html", webExtracted],
  ["web.FS/index.html", servedExtracted],
]) {
  const { vpScript, allHeadScripts } = extracted;

  // 1. iPadOS (desktop UA Safari, standalone PWA desktop UA, empty-platform fallback, and classic iPad UA)
  for (const [name, nav] of [
    ["iPadOS desktop-UA Safari", {
      userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15",
      platform: "MacIntel",
      maxTouchPoints: 5,
    }],
    ["iPadOS desktop-UA standalone PWA", {
      userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko)",
      platform: "MacIntel",
      maxTouchPoints: 5,
    }],
    ["iPadOS desktop-UA empty platform fallback", {
      userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15",
      platform: "",
      maxTouchPoints: 5,
    }],
    ["iPadOS classic iPad UA", {
      userAgent: "Mozilla/5.0 (iPad; CPU OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1",
      platform: "iPad",
      maxTouchPoints: 5,
    }],
  ]) {
    const vp = runViewportScript(vpScript, { navigator: nav });
    assert.equal(vp.content, LOCKED_VIEWPORT, label + " [" + name + "]: appends maximum-scale=1 while preserving existing tokens");
    assert.equal(vp.getAttribute("content"), LOCKED_VIEWPORT, label + " [" + name + "]: reflects to content attribute");
    assert.equal(vp.setCalls, 1, label + " [" + name + "]: mutates viewport meta exactly once");
  }

  // 2. iPhone (Safari & Chrome-on-iOS WebKit)
  for (const [name, nav] of [
    ["iPhone Safari", {
      userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Mobile/15E148 Safari/604.1",
      platform: "iPhone",
      maxTouchPoints: 5,
    }],
    ["iPhone CriOS WebKit", {
      userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/134.0.6998.99 Mobile/15E148 Safari/604.1",
      platform: "iPhone",
      maxTouchPoints: 5,
    }],
  ]) {
    const vp = runViewportScript(vpScript, { navigator: nav });
    assert.equal(vp.content, LOCKED_VIEWPORT, label + " [" + name + "]: appends maximum-scale=1 while preserving existing tokens");
    assert.equal(vp.setCalls, 1, label + " [" + name + "]: mutates viewport meta exactly once");
  }

  // 3. Android (Chrome mobile & Android tablet / desktop-site UA) — must stay untouched for accessible pinch-zoom
  for (const [name, nav] of [
    ["Android Chrome phone", {
      userAgent: "Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Mobile Safari/537.36",
      platform: "Linux armv81",
      maxTouchPoints: 5,
    }],
    ["Android Chrome desktop-site UA", {
      userAgent: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36",
      platform: "Linux aarch64",
      maxTouchPoints: 5,
    }],
  ]) {
    const vp = runViewportScript(vpScript, { navigator: nav });
    assert.equal(vp.content, BASE_VIEWPORT, label + " [" + name + "]: leaves viewport content untouched");
    assert.equal(/maximum-scale/i.test(vp.content), false, label + " [" + name + "]: must not add maximum-scale");
    assert.equal(vp.setCalls, 0, label + " [" + name + "]: performs zero viewport mutations");
  }

  // 4. macOS desktop (Safari, Chrome, touchPoints=1 boundary) & Windows touchscreen desktop — must stay untouched
  for (const [name, nav] of [
    ["macOS Safari", {
      userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.3 Safari/605.1.15",
      platform: "MacIntel",
      maxTouchPoints: 0,
    }],
    ["macOS Chrome", {
      userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36",
      platform: "MacIntel",
      maxTouchPoints: 0,
    }],
    ["macOS maxTouchPoints=1 boundary", {
      userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.3 Safari/605.1.15",
      platform: "MacIntel",
      maxTouchPoints: 1,
    }],
    ["Windows touchscreen Chrome", {
      userAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36",
      platform: "Win32",
      maxTouchPoints: 10,
    }],
  ]) {
    const vp = runViewportScript(vpScript, { navigator: nav });
    assert.equal(vp.content, BASE_VIEWPORT, label + " [" + name + "]: leaves viewport content untouched");
    assert.equal(/maximum-scale/i.test(vp.content), false, label + " [" + name + "]: must not add maximum-scale");
    assert.equal(vp.setCalls, 0, label + " [" + name + "]: performs zero viewport mutations");
  }

  // 5. Idempotency & edge cases
  const iPadDesktopNav = {
    userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15",
    platform: "MacIntel",
    maxTouchPoints: 5,
  };
  {
    const vp = runViewportScript(vpScript, { navigator: iPadDesktopNav, runs: 2 });
    assert.equal(vp.content, LOCKED_VIEWPORT, label + ": re-running on iPadOS is idempotent (no duplicate maximum-scale)");
    assert.equal((vp.content.match(/maximum-scale\s*=/gi) || []).length, 1, label + ": maximum-scale appears exactly once");
    assert.equal(vp.setCalls, 1, label + ": second run performs zero writes");
  }
  for (const preExisting of [
    LOCKED_VIEWPORT,
    BASE_VIEWPORT + ", MAXIMUM-SCALE = 2.0",
    "width=device-width; initial-scale=1; maximum-scale=1",
  ]) {
    const vp = runViewportScript(vpScript, { navigator: iPadDesktopNav, initialContent: preExisting });
    assert.equal(vp.content, preExisting, label + ": preserves pre-existing maximum-scale directive (" + preExisting + ")");
    assert.equal(vp.setCalls, 0, label + ": does not rewrite when maximum-scale already exists");
  }
  {
    const vp = runViewportScript(vpScript, { navigator: iPadDesktopNav, initialContent: BASE_VIEWPORT + "," });
    assert.equal(vp.content, LOCKED_VIEWPORT, label + ": trims trailing comma cleanly");
  }
  // Missing meta or missing navigator must never throw
  assert.doesNotThrow(() => runViewportScript(vpScript, { navigator: iPadDesktopNav, includeMeta: false }));
  assert.doesNotThrow(() => runViewportScript(vpScript, { navigator: undefined }));

  // 6. Full <head> pre-paint sequence runs cleanly together without scope collision
  {
    const vp = makeViewportMeta(BASE_VIEWPORT);
    const cs = { content: "light dark" };
    const lightM = { content: "#ffffff", attrs: new Map([["media", "(prefers-color-scheme: light)"]]), setAttribute(k, v) { this.attrs.set(k, String(v)); }, removeAttribute(k) { this.attrs.delete(k); } };
    const darkM = { content: "#111113", attrs: new Map([["media", "(prefers-color-scheme: dark)"]]), setAttribute(k, v) { this.attrs.set(k, String(v)); }, removeAttribute(k) { this.attrs.delete(k); } };
    const root = { lang: "zh-CN", dataset: {} };
    const storage = new Map([["calico.theme", '"dark"'], ["calico.lang", '"en"']]);
    const ctx = vm.createContext({
      JSON,
      navigator: { ...iPadDesktopNav, language: "zh-CN", languages: ["zh-CN"] },
      localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null) },
      document: {
        documentElement: root,
        querySelector: (sel) => (sel === 'meta[name="viewport"]' ? vp : sel === 'meta[name="color-scheme"]' ? cs : null),
        querySelectorAll: (sel) => (sel === 'meta[name="theme-color"]' ? [lightM, darkM] : []),
      },
    });
    for (const sc of allHeadScripts) vm.runInContext(sc, ctx);
    assert.equal(vp.content, LOCKED_VIEWPORT, label + ": full <head> run clamps viewport on iPadOS");
    assert.equal(root.dataset.theme, "dark", label + ": full <head> run preserves theme pre-paint");
    assert.equal(cs.content, "dark", label + ": full <head> run preserves color-scheme pre-paint");
    assert.equal(root.dataset.lang, "en", label + ": full <head> run preserves lang pre-paint");
  }
}

console.log("ALL IOS VIEWPORT MAX-SCALE PRE-PAINT TESTS PASSED");
`

	out, err := runNodeTest(t, root, script, string(servedHTML))
	if err != nil {
		t.Fatalf("iOS viewport max-scale test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL IOS VIEWPORT MAX-SCALE PRE-PAINT TESTS PASSED") {
		t.Fatalf("missing completion marker:\n%s", string(out))
	}
}
