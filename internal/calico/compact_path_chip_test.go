package calico

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompactInlinePathChipContracts(t *testing.T) {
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
const cssSrc = require(path.resolve(root, "scripts/web-bundle.cjs")).readWebAppCSS(root);

// ─── 1. CSS Single-Line Compact Path Chip Contracts ───
{
  const sectionStart = cssSrc.indexOf("/* Single-line compact file path chips:");
  assert.ok(sectionStart > 0, "web/app.css must define compact file path chips section");
  const sectionEnd = cssSrc.indexOf("/* Inline code URLs:", sectionStart);
  assert.ok(sectionEnd > sectionStart, "compact path chip CSS must stay inside inline prose links section");
  const compactCss = cssSrc.slice(sectionStart, sectionEnd);

  assert.ok(compactCss.includes("a.fpath.has-code-link") && compactCss.includes("display: inline-flex;") && compactCss.includes("max-inline-size: 100%;"), "path chip anchor must be single-line inline-flex capped at 100%");
  assert.ok(compactCss.includes(".md-table td a.fpath > code.code-link") && compactCss.includes("white-space: nowrap;") && compactCss.includes("text-overflow: ellipsis;"), "path chip must stay single-line with ellipsis even inside markdown tables");
  assert.ok(compactCss.includes(".fpath-dir") && compactCss.includes("min-inline-size: 0;") && compactCss.includes("color: var(--fg-3);"), "generic filename parent dir must use muted color and shrink cleanly");
  assert.ok(compactCss.includes(":has(.fpath-dir) .fpath-name") && compactCss.includes("flex: 0 0 auto;"), "generic filename must stay unclipped while parent dir truncates first");
  assert.ok(compactCss.includes(".msg.user a.fpath > code.code-link .fpath-dir"), "parent dir hint must adapt contrast inside user bubbles");
  assert.ok(compactCss.includes("@media (max-width: 760px)") && compactCss.includes("max-inline-size: 20ch;"), "mobile viewport must tighten parent dir max-inline-size");
}

// ─── 2. Runtime JS Rendering & Click/Preview Contracts ───
const noop = () => {};
const elementsById = new Map();
const makeEl = (id = "") => {
  const el = {
    id,
    hidden: false,
    className: "",
    textContent: "",
    title: "",
    innerHTML: "",
    dataset: {},
    style: { setProperty: noop },
    classList: {
      _s: new Set(),
      add(...xs) { xs.forEach((x) => this._s.add(x)); },
      remove(...xs) { xs.forEach((x) => this._s.delete(x)); },
      toggle(x, on) { if (on === undefined) { this._s.has(x) ? this._s.delete(x) : this._s.add(x); } else { on ? this._s.add(x) : this._s.delete(x); } },
      contains(x) { return this._s.has(x); },
    },
    setAttribute(k, v) { this[k] = v; },
    getAttribute(k) { return this[k] || ""; },
    removeAttribute(k) { delete this[k]; },
    addEventListener: noop,
    removeEventListener: noop,
    querySelector: () => makeEl(),
    querySelectorAll: () => [],
    append: noop,
    after: noop,
    closest: () => null,
    contains: () => false,
    getBoundingClientRect: () => ({ top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0 }),
    focus: noop,
    scrollIntoView: noop,
    options: [],
    selectedOptions: [],
    children: [],
  };
  if (id) elementsById.set(id, el);
  return el;
};
const fvNameEl = makeEl("fv-name");
const fvPathEl = makeEl("fv-path");
const fvBodyEl = makeEl("fv-body");
const fvEl = makeEl("file-view");
const docListeners = new Map();
const doc = {
  documentElement: makeEl(),
  body: makeEl(),
  hidden: false,
  createElement: () => makeEl(),
  getElementById: (id) => elementsById.get(id) || makeEl(id),
  querySelector: (sel) => {
    if (sel.startsWith("#")) return elementsById.get(sel.slice(1)) || makeEl(sel.slice(1));
    return makeEl();
  },
  querySelectorAll: () => [],
  addEventListener: (ev, fn) => {
    if (!docListeners.has(ev)) docListeners.set(ev, []);
    docListeners.get(ev).push(fn);
  },
  hasFocus: () => false,
};
const ctx = {
  console: { log: noop, info: noop, warn: noop, error: noop },
  document: doc,
  window: null,
  location: { hash: "", search: "", pathname: "/", origin: "http://127.0.0.1", hostname: "127.0.0.1" },
  history: { state: {}, replaceState: noop, back: noop },
  navigator: { userAgent: "NodeTest" },
  localStorage: { getItem: () => null, setItem: noop },
  matchMedia: () => ({ matches: false, addEventListener: noop }),
  MutationObserver: class { observe() {} },
  EventSource: class { addEventListener() {} close() {} },
  CSS: { escape: (s) => String(s) },
  URL,
  URLSearchParams,
  performance: { now: () => 0 },
  requestAnimationFrame: () => 0,
  setTimeout: () => 0,
  clearTimeout: noop,
  setInterval: () => 0,
  clearInterval: noop,
  addEventListener: noop,
  removeEventListener: noop,
  dispatchEvent: noop,
  Event,
  HTMLDialogElement: { prototype: {} },
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  innerWidth: 1440,
  innerHeight: 900,
  fetch: () => Promise.resolve({
    ok: true,
    status: 200,
    headers: { get: (k) => ({ "X-File-Path": "/home/alice/agent-workspace/design-calico-pals-v2-20261129/DESIGN.md", "X-File-Kind": "text", "X-File-Size": "42", "Content-Length": "42" })[k] || null },
    blob: () => Promise.resolve({ size: 42, text: () => Promise.resolve("# Design") }),
    json: () => Promise.resolve({}),
  }),
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "expected boot() tail in web/app.js");
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__cpc = { mdRender, parseUserParts, userText, compactFilePathParts, openFile };\n})();"
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
const T = ctx.__cpc;
const bt = "\x60";
const bt3 = bt.repeat(3);

// 2a) Unit checks on compactFilePathParts
assert.deepEqual(
  { ...T.compactFilePathParts("/home/alice/agent-workspace/calico/web/app.js") },
  { compact: true, dir: "", name: "app.js" },
  "long absolute distinct filename shows short filename only"
);
assert.deepEqual(
  { ...T.compactFilePathParts("/Users/alice/Downloads/q4/report.pdf") },
  { compact: true, dir: "", name: "report.pdf" },
  "report.pdf shows short filename only"
);
for (const [p, wantDir, wantName] of [
  ["/home/alice/agent-workspace/design-calico-pals-v2-20261129/DESIGN.md", "design-calico-pals-v2-20261129", "DESIGN.md"],
  ["/home/alice/agent-workspace/research-alpha-20261128/SUMMARY.md", "research-alpha-20261128", "SUMMARY.md"],
  ["/home/alice/agent-workspace/research-beta-20261128/PLAN.md", "research-beta-20261128", "PLAN.md"],
  ["/home/alice/.agents/skills/calico-release-upgrade/SKILL.md", "calico-release-upgrade", "SKILL.md"],
  ["/home/alice/projects/demo-site/docs/README.md", "docs", "README.md"],
  ["/home/alice/projects/demo-site/dist/index.html", "dist", "index.html"],
  ["/home/alice/agent-workspace/design-modal/prototype.html", "design-modal", "prototype.html"],
]) {
  assert.deepEqual(
    { ...T.compactFilePathParts(p) },
    { compact: true, dir: wantDir, name: wantName },
    "generic filename includes 1-level parent dir: " + p
  );
}
for (const shortP of ["web/app.js", "internal/calico/peer.go", "./src/App.tsx", "/tmp/demo.go", "~/repo/main.go", "~/code/app/main.go", "~/code/app/README.md"]) {
  assert.equal(T.compactFilePathParts(shortP).compact, false, "short or relative path stays verbatim: " + shortP);
}

// 2b) Assistant markdown rendering: backtick, bare, file:line, multiple SUMMARY.md, HTML/image, custom link, and fenced code
const designPath = "/home/alice/agent-workspace/design-calico-pals-v2-20261129/DESIGN.md";
const sum1Path = "/home/alice/agent-workspace/research-alpha/SUMMARY.md";
const sum2Path = "/home/alice/agent-workspace/research-beta/SUMMARY.md";
const appPath = "/data/home/alice/agent-workspace/calico/web/app.js";
const pdfPath = "/Users/alice/Documents/quarterly/report.pdf";
const htmlPath = "/home/alice/agent-workspace/design-pals/index.html";
const imgPath = "/home/alice/agent-workspace/shots/mobile-check.png";

const rendered = T.mdRender([
  "设计稿：" + bt + designPath + bt + "，对比 " + bt + sum1Path + bt + " 与 " + bt + sum2Path + bt + "。",
  "实现：" + bt + appPath + bt + " 与裸路径 " + pdfPath + "，HTML " + bt + htmlPath + bt + "，图 " + bt + imgPath + bt + "。",
  "定位：" + bt + designPath + ":42" + bt + " 与短相对路径 " + bt + "web/app.js:120" + bt + "、internal/calico/peer.go:18。",
  "自链接 [" + designPath + "](" + designPath + ") 与自定义链接 [点看方案](" + designPath + ")。",
  "",
  bt3 + "bash",
  "cat " + designPath,
  "ls " + appPath,
  bt3,
].join("\n"));

// DESIGN.md chip carries filename + muted parent + full data-path & title
assert.ok(
  rendered.includes('class="fpath has-code-link is-compact-path" href="#" data-path="' + designPath + '" title="' + designPath + '"><code class="code-link is-compact-path"><span class="fpath-name">DESIGN.md</span><span class="fpath-sep" aria-hidden="true">·</span><span class="fpath-dir">design-calico-pals-v2-20261129</span></code></a>'),
  "DESIGN.md renders compact name + muted parent chip with full data-path & title: " + rendered
);
// Multiple SUMMARY.md in same message remain distinguishable
assert.ok(rendered.includes('<span class="fpath-name">SUMMARY.md</span><span class="fpath-sep" aria-hidden="true">·</span><span class="fpath-dir">research-alpha</span>'), "first SUMMARY.md shows research-alpha parent");
assert.ok(rendered.includes('<span class="fpath-name">SUMMARY.md</span><span class="fpath-sep" aria-hidden="true">·</span><span class="fpath-dir">research-beta</span>'), "second SUMMARY.md shows research-beta parent");
// Distinct filenames show short filename only (both backtick and bare long absolute paths)
assert.ok(rendered.includes('data-path="' + appPath + '" title="' + appPath + '"><code class="code-link is-compact-path"><span class="fpath-name">app.js</span></code></a>'), "app.js shows short filename chip");
assert.ok(rendered.includes('data-path="' + pdfPath + '" title="' + pdfPath + '"><code class="code-link is-compact-path"><span class="fpath-name">report.pdf</span></code></a>'), "bare long pdf path compacts to single-line chip");
// HTML & Image paths preserve html-link / img-link classes and full path in title
assert.ok(rendered.includes('class="fpath html-link has-code-link is-compact-path"') && rendered.includes('data-path="' + htmlPath + '"') && rendered.includes('<span class="fpath-name">index.html</span><span class="fpath-sep" aria-hidden="true">·</span><span class="fpath-dir">design-pals</span>'), "HTML path keeps html-link and compacts index.html with parent");
assert.ok(rendered.includes('class="fpath img-link has-code-link is-compact-path"') && rendered.includes('data-path="' + imgPath + '"') && rendered.includes(imgPath) && rendered.includes('<span class="fpath-name">mobile-check.png</span>'), "image path keeps img-link, full path in title, and short filename");
// Long absolute file:line compacts path while keeping :42 attached to filename; short relative paths stay verbatim
assert.ok(rendered.includes('data-path="' + designPath + '"') && rendered.includes('data-line="42"') && rendered.includes('<code class="code-link is-fref is-compact-path"><span class="fref-path"><span class="fpath-name">DESIGN.md</span></span><span class="fref-line">:42</span><span class="fpath-sep" aria-hidden="true">·</span><span class="fpath-dir">design-calico-pals-v2-20261129</span></code>'), "long absolute file:line compacts while preserving line suffix");
assert.ok(rendered.includes('<code class="code-link is-fref"><span class="fref-path">web/app.js</span><span class="fref-line">:120</span></code>'), "short relative web/app.js:120 stays verbatim");
assert.ok(rendered.includes('<code class="code-link is-fref"><span class="fref-path">internal/calico/peer.go</span><span class="fref-line">:18</span></code>'), "short relative internal/calico/peer.go:18 stays verbatim");
// Custom markdown link label preserved
assert.ok(rendered.includes('data-path="' + designPath + '" title="' + designPath + '">点看方案</a>'), "custom markdown link label stays untouched");
// Fenced code block preserves raw full paths untouched (strip syntax-highlight spans)
const preMatch = rendered.match(/<pre[\s\S]*?<\/pre>/);
const prePlain = preMatch ? preMatch[0].replace(/<[^>]+>/g, "") : "";
assert.ok(preMatch && prePlain.includes(designPath) && prePlain.includes(appPath) && !preMatch[0].includes("is-compact-path") && !preMatch[0].includes("data-path="), "fenced code blocks must NEVER compact paths: " + (preMatch ? preMatch[0] : "no pre"));

// 2c) User bubble & thread userText also compact long bare paths while keeping full data-path & title
const up = T.parseUserParts("帮忙看 " + designPath + " 和 " + pdfPath + "，以及裸文件名 ROUTER.md、cli.go、peer.go:42");
assert.ok(up.textHtml.includes('data-path="' + designPath + '"') && up.textHtml.includes('<span class="fpath-name">DESIGN.md</span><span class="fpath-sep" aria-hidden="true">·</span><span class="fpath-dir">design-calico-pals-v2-20261129</span>'), "user bubble compacts long DESIGN.md path");
assert.ok(up.textHtml.includes('data-path="' + pdfPath + '"') && up.textHtml.includes('<span class="fpath-name">report.pdf</span>'), "user bubble compacts long report.pdf path");
assert.ok(up.textHtml.includes("以及裸文件名 ROUTER.md、cli.go、peer.go:42") && !up.textHtml.includes('data-path="ROUTER.md"') && !up.textHtml.includes('data-path="peer.go"'), "user bubble must not link bare filenames without slash");

// 2c-2) Bare filenames without slash must NOT become chips in chat OR MD preview (basePath), while explicit [label](target) & slash paths stay clickable
const bareSample = [
  "裸名：" + bt + "ROUTER.md" + bt + "、" + bt + "cli.go" + bt + "、" + bt + "app.js" + bt + "、" + bt + "SUMMARY.md" + bt + "、" + bt + "peer.go:42" + bt + "、" + bt + "ROUTER.md:42" + bt + "。",
  "正文裸名：ROUTER.md、cli.go、SUMMARY.md、peer.go:42。",
  "显式链接：[说明](ROUTER.md)、[下一篇](./sub/B.md)、[上篇](../A.md)、[绝对](file://" + designPath + ")。",
  "带斜杠路径：" + bt + "notes/calico-dev.md" + bt + "、" + bt + "./foo.md" + bt + "、" + bt + "../bar.md" + bt + "、" + bt + "web/app.js" + bt + "、" + bt + "~/agent-workspace/proj/REPORT.md" + bt + "、" + bt + designPath + bt + "。",
].join("\n");
const bareChat = T.mdRender(bareSample);
const barePreview = T.mdRender(bareSample, { basePath: "/home/alice/agent-workspace/docs/sub/CURRENT.md" });
for (const [mode, out] of [["chat", bareChat], ["md-preview", barePreview]]) {
  for (const name of ["ROUTER.md", "cli.go", "app.js", "SUMMARY.md", "peer.go:42", "ROUTER.md:42"]) {
    assert.ok(out.includes("<code>" + name + "</code>"), mode + " must render bare code filename as plain <code>: " + name + "\n" + out);
  }
  assert.ok(out.includes("正文裸名：ROUTER.md、cli.go、SUMMARY.md、peer.go:42。"), mode + " must leave bare prose filenames as plain text: " + out);
  assert.ok(out.includes('data-path="' + designPath + '"') && out.includes('data-path="~/agent-workspace/proj/REPORT.md"'), mode + " keeps absolute/home paths clickable: " + out);
  assert.ok(out.includes('data-path="' + designPath + '" title="' + designPath + '">绝对</a>'), mode + " keeps file:/// markdown link clickable: " + out);
}
assert.ok(barePreview.includes('data-path="/home/alice/agent-workspace/docs/sub/ROUTER.md" title="/home/alice/agent-workspace/docs/sub/ROUTER.md" data-raw-path="ROUTER.md">说明</a>'), "md-preview keeps explicit [说明](ROUTER.md) clickable: " + barePreview);
assert.ok(barePreview.includes('data-path="/home/alice/agent-workspace/docs/sub/sub/B.md"') && barePreview.includes('data-path="/home/alice/agent-workspace/docs/A.md"'), "md-preview keeps explicit ./ and ../ markdown links clickable: " + barePreview);
assert.ok(
  barePreview.includes('data-path="/home/alice/agent-workspace/docs/sub/notes/calico-dev.md"')
    && barePreview.includes('data-path="/home/alice/agent-workspace/docs/sub/foo.md"')
    && barePreview.includes('data-path="/home/alice/agent-workspace/docs/bar.md"')
    && barePreview.includes('data-path="/home/alice/agent-workspace/docs/sub/web/app.js"'),
  "md-preview keeps slash-containing relative inline paths clickable: " + barePreview
);
assert.ok(
  !barePreview.includes('data-path="/home/alice/agent-workspace/docs/sub/SUMMARY.md"')
    && !barePreview.includes('data-path="/home/alice/agent-workspace/docs/sub/cli.go"')
    && !barePreview.includes('data-path="/home/alice/agent-workspace/docs/sub/app.js"')
    && !barePreview.includes('data-path="/home/alice/agent-workspace/docs/sub/peer.go"'),
  "md-preview must never emit data-path for bare filenames: " + barePreview
);

// 2d) Clicking a compact path chip invokes openFile with full absolute path and populates #fv-path + title
let prevented = false;
const clickedLink = {
  dataset: { path: designPath },
  closest: (sel) => (sel === "a.fpath" ? clickedLink : null),
};
for (const fn of docListeners.get("click") || []) {
  fn({ target: clickedLink, button: 0, defaultPrevented: false, preventDefault() { prevented = true; } });
}
assert.ok(prevented, "clicking compact a.fpath link must be intercepted to open preview");
assert.equal(fvNameEl.textContent, "DESIGN.md", "preview header title shows filename");
assert.equal(fvPathEl.textContent, designPath, "preview header #fv-path shows full absolute path");
assert.equal(fvPathEl.title, designPath, "preview header #fv-path title preserves full absolute path");

console.log("ALL_COMPACT_PATH_CHIP_TESTS_PASSED");
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("compact path chip test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_COMPACT_PATH_CHIP_TESTS_PASSED") {
		t.Fatalf("unexpected test output:\n%s", string(out))
	}
}

func TestRouterDocPrefersFileCardsOverInlinePaths(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	routerBytes, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	routerStr := string(routerBytes)
	normalized := strings.Join(strings.Fields(routerStr), " ")
	for _, want := range []string{
		"--file PATH",
	} {
		if !strings.Contains(normalized, want) {
			t.Fatalf("ROUTER.md missing --file guidance %q:\n%s", want, routerStr)
		}
	}
	if strings.Contains(normalized, "add the full path of any file with the details") {
		t.Fatalf("ROUTER.md still contains obsolete inline full-path instruction:\n%s", routerStr)
	}
	activeMirror := routerInstructionFile(sp.st.Settings.RouterKind)
	b, err := os.ReadFile(filepath.Join(sp.routerDir(), activeMirror))
	if err != nil {
		t.Fatalf("read %s: %v", activeMirror, err)
	}
	if string(b) != routerStr {
		t.Fatalf("%s diverged from ROUTER.md", activeMirror)
	}
	for _, mirror := range routerInstructionMirrors {
		p := filepath.Join(sp.routerDir(), mirror)
		target, err := os.Readlink(p)
		if err != nil || target != "ROUTER.md" {
			t.Fatalf("mirror %s readlink = (%q, %v), want relative symlink to ROUTER.md", mirror, target, err)
		}
	}
}
