package web

import (
	"strings"
	"testing"
)

// The first file or image waits for /app-viewer.js: what the user does meanwhile drops an image on its way, a file
// takes the last one asked for, and a wide file page that failed says so in place and tries again.
func TestLazyViewerFirstOpens(t *testing.T) {
	t.Parallel()
	src := projJSCut(t, "20-input-menus-boot.js", "  var _viewerActionSeq", "  function buildAppViewerHost(") +
		projJSCut(t, "20-input-menus-boot.js", "  function runLazyViewerAction(", "  function resolveShareCardContext(") +
		projJSCut(t, "14-files-lightbox.js", "  function openFile(", "  // Inline image token thumbnails")
	script := `
const assert = require("node:assert/strict");
const calls = [], toasts = []; let api = null, load;
const viewer = Object.fromEntries(["openFile", "openWideFile", "openLightbox"].map((n) => [n, (x) => { calls.push(n + " " + x); }]));
const mountAppViewerIfRegistered = () => api, ensureAppViewerLoaded = () => new Promise((ok, no) => { load = { ok: () => { api = viewer; ok(api); }, no }; });
const yieldLazyOpenFrame = async () => {}, cancelPendingLazyWorkerOpen = () => {};
const tx = (k, zh) => zh, esc = (s) => s, toast = (m) => toasts.push(m), lazyFailText = (e, other) => other;
const reader = { classList: { toggle: (k, on) => { reader[k] = on; } } };
const HTML_EXT = /\.html?$/i, IMG_EXT = /\.png$/i;
const body = { innerHTML: "", querySelector: () => (/<button/.test(body.innerHTML) ? { addEventListener: (t, f) => { body.click = f; } } : null) }, $ = s => s === "#v-file" ? reader : body;
` + src + `
const settle = () => new Promise((r) => setTimeout(r, 5));
(async () => {
  openLightbox("a.png"); cancelPendingLazyLightbox(); const first = load;
  openLightbox("b.png"); openFile("c.md"); first.ok(); load.ok(); await settle();
  assert.deepEqual(calls, ["openFile c.md"], "left behind by Escape or another page, and by a file");
  api = null; calls.length = 0;
  openFile("c.md"); const file = load; openLightbox("d.png"); file.ok(); load.ok(); await settle();
  assert.deepEqual(calls, ["openFile c.md", "openLightbox d.png"], "an image opens over the file before it");
  api = null; calls.length = 0;
  openWideFile("?path=x");
  assert.match(body.innerHTML, /读取中/);
  load.no(new Error("down")); await settle();
  assert.match(body.innerHTML, /预览组件加载失败，请重试.*<button/);
  assert.equal(toasts.length, 1);
  body.click(); load.ok(); await settle();
  assert.deepEqual(calls, ["openWideFile ?path=x"]);
  openWideFile("?path=x.html&machine=dev%21peer&exact=1&inline=1");
  assert.equal(reader["file-only"], true);
  assert.equal(reader["media-only"], true);
  openWideFile("?path=x.md&exact=1&inline=1");
  assert.equal(reader["file-only"], true);
  assert.equal(reader["media-only"], false);
  openWideFile("?path=y");
  assert.equal(reader["file-only"], false);
  process.stdout.write("ok");
})();
`
	if out, err := runNodeScript(t, "", script); err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("lazy viewer: %v\n%s", err, out)
	}
}

// The boot watchdog covers a page whose scripts didn't run, one that runs without i18n.js: it has next to no text, and one
// that ran and got nothing up, its connection stalled.
func TestBootWatchdogNeedsTheDictionary(t *testing.T) {
	t.Parallel()
	page, err := rawFS.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	at := strings.Index(string(page), "  var TIMEOUT_MS = 5000;")
	if at < 0 {
		t.Fatal("no watchdog")
	}
	src, _, _ := strings.Cut(string(page)[at:], "</script>")
	script := `
const assert = require("node:assert/strict");
for (const [i18n, ran, up, want] of [[true, true, true, 0], [true, false, false, 1], [false, true, true, 1], [true, true, false, 1]]) {
  let shown = 0, due = null;
  const el = (id) => ({ hasAttribute: () => !up, remove() {}, classList: { add() { shown++; } }, setAttribute() {}, querySelector: () => null });
  const window = i18n ? { CalicoI18n: {} } : {}, document = { documentElement: { dataset: { lang: "zh" } }, getElementById: el, createElement: el, body: { appendChild() {} } };
  const setTimeout = (f) => (due = f, 1), clearTimeout = () => { due = null; }, navigator = {};
  (function () {` + src + `
  if (ran) window.__calicoBootWatchdog.extend(15000);
  if (up) window.__calicoBootWatchdog.cancel();
  due?.();
  assert.equal(shown, want, "dictionary " + i18n + ", app.js ran " + ran + ", a page up " + up);
}
process.stdout.write("ok");
`
	if out, err := runNodeScript(t, "", script); err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("watchdog: %v\n%s", err, out)
	}
}
