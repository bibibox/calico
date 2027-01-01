package calico

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/andybalholm/brotli"
	"github.com/bibibox/calico/web"
)

type countedStaticFS struct {
	fs.FS
	opens atomic.Int32
}

func (f *countedStaticFS) Open(name string) (fs.File, error) {
	f.opens.Add(1)
	return f.FS.Open(name)
}

func TestStaticLazyConcurrentLoad(t *testing.T) {
	t.Parallel()
	files := fstest.MapFS{
		"app.css":    {Data: bytes.Repeat([]byte("div{color:red}"), 500)},
		"index.html": {Data: bytes.Repeat([]byte("<p>Calico</p>"), 50)},
	}
	for _, name := range []string{"app.js", "i18n.js", "cache.js"} {
		files[name] = &fstest.MapFile{Data: bytes.Repeat([]byte("window.x=1;"), 50)}
	}
	assets := &countedStaticFS{FS: files}
	srv := &Server{web: assets}
	h := srv.static()
	if assets.opens.Load() != 0 {
		t.Fatal("registering routes read the web bundle")
	}
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	var requests sync.WaitGroup
	for range 8 {
		requests.Go(func() {
			w := get("/app.css")
			if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "gzip" {
				t.Errorf("app.css: %d %v", w.Code, w.Header())
			}
		})
	}
	requests.Wait()
	if n := assets.opens.Load(); n != 1 {
		t.Fatalf("opened app.css %d times, want once", n)
	}
	srv.warmStatic()
	if n := assets.opens.Load(); int(n) != len(files) {
		t.Fatalf("warmup opened %d files, want only the five first-screen assets once each", n)
	}
	for name := range files {
		if w := get("/" + name); w.Code != http.StatusOK {
			t.Fatalf("warmed %s: %d", name, w.Code)
		}
	}
	if n := assets.opens.Load(); int(n) != len(files) {
		t.Fatal("the handler reloaded an asset after warmup")
	}
	if get("/missing.css").Code != http.StatusNotFound {
		t.Fatal("missing asset should return 404")
	}
	files["missing.css"] = files["app.css"]
	if get("/missing.css").Code != http.StatusOK {
		t.Fatal("cached a failed read")
	}
}

func TestStaticGzipNegotiationAndBudget(t *testing.T) {
	t.Parallel()
	srv := &Server{token: "test-tok", home: t.TempDir(), web: web.FS}
	h := srv.Routes()

	// All the page itself asks for: whatever is added to it counts.
	page := httptest.NewRecorder()
	h.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/", nil))
	firstScreenPaths := []string{"/"}
	for _, m := range regexp.MustCompile(`<(?:link|script|img)\b[^>]*? (?:href|src)="(/[^"?]+)[^>]*>`).FindAllStringSubmatch(page.Body.String(), -1) {
		later := strings.Contains(m[0], `loading="lazy"`) || strings.Contains(m[0], `rel="apple-touch-icon"`)
		if !later && !slices.Contains(firstScreenPaths, m[1]) {
			firstScreenPaths = append(firstScreenPaths, m[1])
		}
	}
	for _, want := range []string{"/app.css", "/app.js", "/i18n.js", "/cache.js", "/icon.svg", "/manifest.webmanifest"} {
		if !slices.Contains(firstScreenPaths, want) {
			t.Fatalf("%s is not among what the page asks for: %v", want, firstScreenPaths)
		}
	}
	var totalGzBytes, totalBrBytes int
	var appBrTag string
	totalRawBytes := 0

	for _, reqPath := range firstScreenPaths {
		fsPath := strings.TrimPrefix(reqPath, "/")
		if fsPath == "" {
			fsPath = "index.html"
		}
		orig, err := web.ReadServed(web.FS, fsPath)
		if err != nil {
			t.Fatalf("read web.FS %s: %v", fsPath, err)
		}
		totalRawBytes += len(orig)

		// Browsers advertising both encodings should receive the smaller Brotli bundle.
		reqBr := httptest.NewRequest(http.MethodGet, reqPath, nil)
		reqBr.Header.Set("Accept-Encoding", "gzip, deflate, br")
		recBr := httptest.NewRecorder()
		h.ServeHTTP(recBr, reqBr)
		totalBrBytes += recBr.Body.Len()
		if reqPath == "/app.js" {
			appBrTag = recBr.Header().Get("ETag")
		}
		if recBr.Code != http.StatusOK || recBr.Header().Get("Content-Encoding") != "br" {
			t.Fatalf("GET %s (br): %d %v", reqPath, recBr.Code, recBr.Header())
		}
		if decoded, err := io.ReadAll(brotli.NewReader(recBr.Body)); err != nil || !bytes.Equal(decoded, orig) {
			t.Fatalf("GET %s Brotli round trip: %v, %d bytes", reqPath, err, len(decoded))
		}

		// 1) Gzip request
		recGz := httptest.NewRecorder()
		reqGz := httptest.NewRequest(http.MethodGet, reqPath, nil)
		reqGz.Header.Set("Accept-Encoding", "br;q=0.8, gzip;q=0.9, deflate")
		h.ServeHTTP(recGz, reqGz)
		if recGz.Code != http.StatusOK {
			t.Fatalf("GET %s (gzip) status = %d, want 200", reqPath, recGz.Code)
		}
		if got := recGz.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("GET %s (gzip) Content-Encoding = %q, want gzip", reqPath, got)
		}
		if vary := recGz.Header().Get("Vary"); !strings.Contains(vary, "Accept-Encoding") {
			t.Fatalf("GET %s (gzip) Vary = %q, want Accept-Encoding", reqPath, vary)
		}
		gzTag := recGz.Header().Get("ETag")
		if gzTag == "" || !strings.HasSuffix(gzTag, `-gz"`) {
			t.Fatalf("GET %s (gzip) ETag = %q, want -gz suffix", reqPath, gzTag)
		}
		gzBody := recGz.Body.Bytes()
		totalGzBytes += len(gzBody)
		if len(gzBody) >= len(orig) {
			t.Fatalf("GET %s gzip size (%d) not smaller than raw (%d)", reqPath, len(gzBody), len(orig))
		}
		zr, err := gzip.NewReader(bytes.NewReader(gzBody))
		if err != nil {
			t.Fatalf("GET %s invalid gzip payload: %v", reqPath, err)
		}
		decoded, err := io.ReadAll(zr)
		_ = zr.Close()
		if err != nil {
			t.Fatalf("GET %s gunzip read failed: %v", reqPath, err)
		}
		if !bytes.Equal(decoded, orig) {
			t.Fatalf("GET %s gunzipped bytes mismatch original", reqPath)
		}

		// 2) Uncompressed request (explicit gzip;q=0)
		recRaw := httptest.NewRecorder()
		reqRaw := httptest.NewRequest(http.MethodGet, reqPath, nil)
		reqRaw.Header.Set("Accept-Encoding", "gzip;q=0, identity")
		h.ServeHTTP(recRaw, reqRaw)
		if recRaw.Code != http.StatusOK {
			t.Fatalf("GET %s (raw) status = %d, want 200", reqPath, recRaw.Code)
		}
		if got := recRaw.Header().Get("Content-Encoding"); got != "" {
			t.Fatalf("GET %s (raw) unexpected Content-Encoding = %q", reqPath, got)
		}
		if vary := recRaw.Header().Get("Vary"); !strings.Contains(vary, "Accept-Encoding") {
			t.Fatalf("GET %s (raw) missing Vary: Accept-Encoding", reqPath)
		}
		rawTag := recRaw.Header().Get("ETag")
		if rawTag == "" || rawTag == gzTag {
			t.Fatalf("GET %s raw ETag %q must differ from gzip ETag %q", reqPath, rawTag, gzTag)
		}
		if !bytes.Equal(recRaw.Body.Bytes(), orig) {
			t.Fatalf("GET %s raw body mismatch", reqPath)
		}

		// 3) Conditional 304 matches representation-specific ETag only
		rec304 := httptest.NewRecorder()
		req304 := httptest.NewRequest(http.MethodGet, reqPath, nil)
		req304.Header.Set("Accept-Encoding", "gzip")
		req304.Header.Set("If-None-Match", gzTag)
		h.ServeHTTP(rec304, req304)
		if rec304.Code != http.StatusNotModified {
			t.Fatalf("GET %s with matching gzip ETag status = %d, want 304", reqPath, rec304.Code)
		}

		recMismatch := httptest.NewRecorder()
		reqMismatch := httptest.NewRequest(http.MethodGet, reqPath, nil)
		reqMismatch.Header.Set("Accept-Encoding", "gzip")
		reqMismatch.Header.Set("If-None-Match", rawTag)
		h.ServeHTTP(recMismatch, reqMismatch)
		if recMismatch.Code != http.StatusOK {
			t.Fatalf("GET %s with raw ETag on gzip request status = %d, want 200", reqPath, recMismatch.Code)
		}
	}

	// What a phone on a slow network waits for before it sees anything. Over it, load the new part once the page is up
	// (loadLazyScriptBundle, loadLazyStyle) rather than raise this.
	const maxBudgetBytes = 955 * 1024
	if totalBrBytes > 845*1024 {
		t.Fatalf("first-screen Brotli transfer = %d bytes, exceeds 845 KiB budget", totalBrBytes)
	}
	if totalGzBytes > maxBudgetBytes {
		t.Fatalf("first-screen gzipped transfer = %d bytes (%.1f KB), exceeds %d KB budget", totalGzBytes, float64(totalGzBytes)/1024, maxBudgetBytes/1024)
	}
	t.Logf("first-screen transfer: raw=%.1f KiB, gzip=%.1f KiB, br=%.1f KiB",
		float64(totalRawBytes)/1024, float64(totalGzBytes)/1024, float64(totalBrBytes)/1024)

	// 4) HEAD request returns Content-Encoding + Content-Length with empty body
	recHead := httptest.NewRecorder()
	reqHead := httptest.NewRequest(http.MethodHead, "/app.js", nil)
	reqHead.Header.Set("Accept-Encoding", "gzip")
	h.ServeHTTP(recHead, reqHead)
	if recHead.Code != http.StatusOK || recHead.Header().Get("Content-Encoding") != "gzip" || recHead.Body.Len() != 0 {
		t.Fatalf("HEAD /app.js gzip failed: code=%d ce=%q bodyLen=%d", recHead.Code, recHead.Header().Get("Content-Encoding"), recHead.Body.Len())
	}

	// 5) Range requests fall back to raw FileServer (206 Partial Content, uncompressed)
	recRange := httptest.NewRecorder()
	reqRange := httptest.NewRequest(http.MethodGet, "/app.js", nil)
	reqRange.Header.Set("Accept-Encoding", "gzip")
	reqRange.Header.Set("Range", "bytes=0-31")
	h.ServeHTTP(recRange, reqRange)
	if recRange.Code != http.StatusPartialContent || recRange.Header().Get("Content-Encoding") != "" || recRange.Body.Len() != 32 {
		t.Fatalf("Range GET /app.js failed: code=%d ce=%q len=%d", recRange.Code, recRange.Header().Get("Content-Encoding"), recRange.Body.Len())
	}

	// A byte range of the compressed representation cannot be resumed on the raw one.
	reqRange.Header.Set("If-Range", appBrTag)
	reqRange.Header.Set("Accept-Encoding", "gzip, br")
	full := httptest.NewRecorder()
	h.ServeHTTP(full, reqRange)
	if full.Code != http.StatusOK || full.Header().Get("Content-Encoding") != "" || full.Body.Len() <= 32 {
		t.Fatalf("If-Range mismatch returned %d, %d bytes", full.Code, full.Body.Len())
	}

	// 6) Non-compressible binary assets are never gzipped; KaTeX fonts get immutable cache
	recFont := httptest.NewRecorder()
	reqFont := httptest.NewRequest(http.MethodGet, "/vendor/katex/fonts/KaTeX_Main-Regular.woff2", nil)
	reqFont.Header.Set("Accept-Encoding", "gzip")
	h.ServeHTTP(recFont, reqFont)
	if recFont.Code != http.StatusOK || recFont.Header().Get("Content-Encoding") != "" {
		t.Fatalf("woff2 should not be gzipped: code=%d ce=%q", recFont.Code, recFont.Header().Get("Content-Encoding"))
	}
	if cc := recFont.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("woff2 Cache-Control = %q, want immutable", cc)
	}
}

func TestStaticBrotli(t *testing.T) {
	t.Parallel()
	data := bytes.Repeat([]byte("div{color:red}"), 500)
	h := (&Server{web: fstest.MapFS{"app.css": {Data: data}}}).static()
	request := func(method, accept, tag, span string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/app.css?v="+web.AssetContentHash(data), nil)
		r.Header.Set("Accept-Encoding", accept)
		r.Header.Set("If-None-Match", tag)
		r.Header.Set("Range", span)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	br := request("GET", "br, gzip;q=0.9, deflate", "", "")
	tag := br.Header().Get("ETag")
	length := strconv.Itoa(br.Body.Len())
	if br.Code != 200 || br.Header().Get("Content-Encoding") != "br" || br.Header().Get("Content-Length") != length {
		t.Fatalf("Brotli GET: %d %v", br.Code, br.Header())
	}
	body, err := io.ReadAll(brotli.NewReader(br.Body))
	if err != nil || !bytes.Equal(body, data) || !strings.HasSuffix(tag, `-br"`) {
		t.Fatalf("Brotli round trip: %v, %d bytes, ETag=%q", err, len(body), tag)
	}
	for _, tc := range []struct {
		method, accept, match, span string
		status                      int
		encoding                    string
	}{
		{"HEAD", "gzip, br", "", "", 200, "br"},
		{"GET", "BR", tag, "", 304, ""},
		{"GET", "br;q=0, gzip", tag, "", 200, "gzip"},
		{"GET", "gzip;q=0, br;q=0", tag, "", 200, ""},
		{"GET", "gzip;q=0.5, br; Q=0.8, identity", "", "", 200, ""},
		{"GET", "*;q=0.5, br;q=0", "", "", 200, "gzip"},
		{"GET", "br, gzip", tag, "bytes=0-31", 206, ""},
		{"GET", "*;q=0", "", "", 406, ""},
	} {
		w := request(tc.method, tc.accept, tc.match, tc.span)
		if w.Code != tc.status || w.Header().Get("Content-Encoding") != tc.encoding || !strings.Contains(w.Header().Get("Vary"), "Accept-Encoding") {
			t.Errorf("%+v: got %d %v", tc, w.Code, w.Header())
		}
		if tc.method == "HEAD" || tc.status == 304 {
			if w.Body.Len() != 0 || w.Header().Get("ETag") != tag || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
				t.Errorf("%+v: got %d bytes and %v", tc, w.Body.Len(), w.Header())
			}
		}
		if tc.method == "HEAD" && w.Header().Get("Content-Length") != length {
			t.Errorf("HEAD length differs from GET: %v", w.Header())
		}
		if tc.status == 206 && !bytes.Equal(w.Body.Bytes(), data[:32]) {
			t.Error("range is not of the original bytes")
		}
	}
}

func TestChatRenderPerfAndP0Contracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const root = process.argv[1];
const htmlSrc = fs.readFileSync(path.join(root, "web/index.html"), "utf8");
const cssSrc = require(path.resolve(root, "scripts/web-bundle.cjs")).readWebAppCSS(root);
const appSrc = require(path.resolve(root, "scripts/web-bundle.cjs")).readWebInlinedAppJS(root);
const katexLib = require(path.join(root, "web/vendor/katex/katex.min.js"));

// ─── 1. Static HTML / CSS contracts ───
assert.ok(!htmlSrc.includes("/vendor/xterm"), "web/index.html must lazy-load xterm (0 first-screen tags)");
assert.ok(!htmlSrc.includes("/vendor/katex"), "web/index.html must lazy-load katex (0 first-screen tags)");
assert.ok(!/#super-thread\s*>\s*\*\s*\{[^}]*content-visibility:\s*auto/.test(cssSrc), "never apply content-visibility: auto to #super-thread direct rows");
assert.ok(!/\.code-tail\[hidden="until-found"\][^{]*\{[^}]*(?:display:\s*none|visibility:\s*hidden)/.test(cssSrc), "never apply display:none or visibility:hidden to [hidden=until-found]");
assert.ok(!cssSrc.includes(".md-code-head") && !cssSrc.includes(".md-table-bar"), "persistent gray top bars must be removed from code blocks and tables");
assert.ok(cssSrc.includes(".md-float-acts") && !/\.md-float-acts\s*\{[^}]*backdrop-filter:/.test(cssSrc), "floating micro-action pill must exist without backdrop-filter blur");

// ─── 2. Runtime VM Harness ───
function createHarness({ withKatex = false, mobile = false } = {}) {
  const noop = () => {};
  const headAdded = [];
  const docListeners = new Map();
  const ioInstances = [];
  const moInstances = [];
  const revokedUrls = [];
  let blobSeq = 0;

  function makeClassList(initial = "") {
    const set = new Set(initial.split(/\s+/).filter(Boolean));
    return {
      add: (...cs) => cs.forEach((c) => c && set.add(c)),
      remove: (...cs) => cs.forEach((c) => set.delete(c)),
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }
  function makeEl(tag = "DIV") {
    const attrs = new Map();
    const listeners = new Map();
    const el = {
      nodeType: 1,
      tagName: tag.toUpperCase(),
      hidden: false,
      open: false,
      className: "",
      dataset: {},
      textContent: "",
      innerHTML: "",
      scrollLeft: 0,
      scrollWidth: 400,
      clientWidth: 400,
      offsetWidth: 100,
      isConnected: true,
      parentNode: null,
      parentElement: null,
      children: [],
      get childElementCount() { return this.children.length; },
      style: { setProperty: noop, removeProperty: noop, getPropertyValue: () => "" },
      classList: makeClassList(),
      setAttribute(k, v) { attrs.set(k, String(v)); if (k === "src") el.src = String(v); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); if (k === "src") delete el.src; },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener: noop,
      dispatch(t, ev = {}) { for (const fn of listeners.get(t) || []) fn({ target: el, ...ev }); },
      querySelector: () => makeEl("DIV"),
      querySelectorAll: () => [],
      appendChild(c) { c.parentNode = el; c.parentElement = el; el.children.push(c); return c; },
      replaceChild(n, o) { const i = el.children.indexOf(o); if (i >= 0) el.children[i] = n; n.parentNode = el; n.parentElement = el; return o; },
      replaceWith(n) { if (el.parentNode) el.parentNode.replaceChild(n, el); },
      append: noop,
      after: noop,
      closest: () => null,
      contains: () => false,
      getBoundingClientRect: () => ({ top: 2000, bottom: 2100, left: 0, right: 100, width: 100, height: 100 }),
      focus: noop,
      scrollIntoView: noop,
      options: [],
      selectedOptions: [],
    };
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const head = makeEl("HEAD");
  const origAppend = head.appendChild.bind(head);
  head.appendChild = (node) => {
    headAdded.push(node);
    return origAppend(node);
  };

  const doc = {
    head,
    documentElement: makeEl("HTML"),
    body: makeEl("BODY"),
    hidden: false,
    createElement: (tag) => makeEl(tag),
    getElementById: () => makeEl("DIV"),
    querySelector: (sel) => {
      if (sel.startsWith('link[data-lazy-css="')) {
        const key = sel.slice('link[data-lazy-css="'.length, -2);
        return headAdded.find((n) => n.tagName === "LINK" && n.dataset.lazyCss === key) || null;
      }
      if (sel.startsWith('script[data-lazy-js="')) {
        const key = sel.slice('script[data-lazy-js="'.length, -2);
        return headAdded.find((n) => n.tagName === "SCRIPT" && n.dataset.lazyJs === key) || null;
      }
      return makeEl("DIV");
    },
    querySelectorAll: () => [],
    addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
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
    matchMedia: (q) => ({ matches: mobile && q.includes("760px"), addEventListener: noop }),
    MutationObserver: class { constructor(cb) { this.cb = cb; moInstances.push(this); } observe() {} disconnect() {} },
    IntersectionObserver: class {
      constructor(cb, opts) { this.cb = cb; this.opts = opts; this.targets = new Set(); ioInstances.push(this); }
      observe(t) { this.targets.add(t); }
      unobserve(t) { this.targets.delete(t); }
      disconnect() { this.targets.clear(); }
    },
    EventSource: class { addEventListener() {} close() {} },
    CSS: { escape: (s) => String(s) },
    URL: Object.assign(URL, {
      createObjectURL: () => "blob:test/" + (++blobSeq),
      revokeObjectURL: (u) => revokedUrls.push(u),
    }),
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
    HTMLElement: { prototype: { onbeforematch: null } },
    HTMLDialogElement: { prototype: {} },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    fetch: () => Promise.reject(new Error("no network")),
    innerWidth: mobile ? 390 : 1440,
    innerHeight: mobile ? 844 : 900,
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  if (withKatex) ctx.katex = katexLib;

  const marker = "  boot();\n})();";
  assert.ok(appSrc.includes(marker), "expected boot() tail in web/app.js");
  const expose = [
    "  globalThis.__test = {",
    "    md, mdRender, renderCalicoBody, imagesIn, plainLine,",
    "    mdCache, mdCacheMathKeys, sup, state,",
    "    ensureXterm, ensureKaTeX, hydratePendingMath,",
    "    thumbs, evictThumbsLRU, observeThumbs, observeThumbImg,",
    "    richUiState, setRichUiState, getRichBlockKey, setCodeBlockExpanded,",
    "    extractCodeBlockText, collectGallery, quoteCopyText, unesc,",
    "  };",
    "})();",
  ].join("\n");
  vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
  return { T: ctx.__test, ctx, headAdded, ioInstances, moInstances, revokedUrls, makeEl };
}

// ─── 3. Lazy-loading: 0 requests for plain text; singleton on demand ───
(async () => {
  const { T, ctx, headAdded, ioInstances, moInstances, revokedUrls, makeEl } = createHarness({ withKatex: false });
  assert.equal(moInstances.length, 1, "only select MutationObserver should be registered on document.body");

  // Plain text triggers 0 xterm / katex injections
  const plainHtml = T.md("这是一段普通纯文本消息，包含 **粗体** 和 *斜体*。");
  assert.ok(plainHtml.includes("<em>斜体</em>"), "italic renders in plain text");
  assert.equal(
    headAdded.filter((n) => n.tagName === "SCRIPT" || n.tagName === "LINK").length,
    0,
    "plain text must trigger 0 lazy script/css injections",
  );

  // Pending math triggers ensureKaTeX singleton once and updates mdCache on load
  const mathSrc = "行内公式 $E = mc^2$";
  const pendingHtml = T.md(mathSrc);
  assert.ok(pendingHtml.includes("md-math-pending") && pendingHtml.includes("md-math-fallback"), "math without KaTeX emits pending fallback");
  assert.ok(T.mdCacheMathKeys.has(mathSrc), "pending math key tracked in mdCacheMathKeys");

  const mathNode = makeEl("SPAN");
  mathNode.dataset.tex = "E = mc^2";
  mathNode.dataset.display = "0";
  const parentWrap = makeEl("P");
  parentWrap.appendChild(mathNode);
  const rootBox = makeEl("DIV");
  rootBox.querySelectorAll = (sel) => (sel.includes("md-math-pending") ? [mathNode] : []);

  T.hydratePendingMath(rootBox);
  T.hydratePendingMath(rootBox); // second call reuses singleton
  const katexCss = headAdded.filter((n) => n.tagName === "LINK" && n.href === "/vendor/katex/katex.min.css");
  const katexJs = headAdded.filter((n) => n.tagName === "SCRIPT" && n.src === "/vendor/katex/katex.min.js");
  assert.equal(katexCss.length, 1, "katex.min.css injected exactly once");
  assert.equal(katexJs.length, 1, "katex.min.js injected exactly once");

  // Simulate katex script load
  ctx.katex = katexLib;
  katexJs[0].onload();
  await Promise.resolve();
  await Promise.resolve();
  assert.equal(T.mdCacheMathKeys.size, 0, "mdCacheMathKeys cleared after KaTeX hydration");
  assert.ok(T.mdCache.get(mathSrc).includes("katex"), "mdCache entry updated in place with rendered KaTeX HTML");

  // ensureXterm singleton check
  const p1 = T.ensureXterm();
  const p2 = T.ensureXterm();
  assert.equal(p1, p2, "ensureXterm returns singleton promise");
  const xtermJs = headAdded.filter((n) => n.tagName === "SCRIPT" && n.src === "/vendor/xterm.js");
  assert.equal(xtermJs.length, 1, "xterm.js injected exactly once");
  ctx.Terminal = function MockTerminal() {};
  xtermJs[0].onload();
  assert.equal(await p1, ctx.Terminal, "ensureXterm resolves to window.Terminal");

  // ─── 5. Thumb IntersectionObserver(400px) + LRU eviction (120 desktop / 60 mobile) ───
  const thumbBtnEl = makeEl("BUTTON");
  thumbBtnEl.classList.add("thumb");
  thumbBtnEl.dataset.img = "/tmp/lazy-shot.png";
  const thumbImgEl = makeEl("IMG");
  thumbBtnEl.appendChild(thumbImgEl);
  T.observeThumbImg(thumbImgEl);
  assert.equal(ioInstances.length >= 1, true, "IntersectionObserver created for lazy thumb");
  assert.equal(ioInstances[0].opts.rootMargin, "400px 0px", "IntersectionObserver uses 400px rootMargin");
  assert.equal(ioInstances[0].targets.has(thumbBtnEl), true, "unloaded thumb observes visible .thumb button container (not display:none img) with IO");

  // Verify IO callback resolves inner <img> cleanly when observed button intersects
  thumbBtnEl.querySelector = (sel) => (sel === "img" ? thumbImgEl : null);

  for (let i = 0; i < 130; i++) {
    T.thumbs.set("/tmp/pic-" + i + ".png", "blob:test/pic-" + i);
  }
  T.evictThumbsLRU();
  assert.equal(T.thumbs.size, 120, "desktop thumbs LRU caps at 120");
  assert.equal(revokedUrls.length, 10, "oldest 10 offscreen ObjectURLs revoked");
  assert.ok(!T.thumbs.has("/tmp/pic-0.png") && T.thumbs.has("/tmp/pic-129.png"), "LRU evicted oldest entries and kept newest");

  const mob = createHarness({ mobile: true });
  for (let i = 0; i < 75; i++) {
    mob.T.thumbs.set("/tmp/m-" + i + ".png", "blob:test/m-" + i);
  }
  mob.T.evictThumbsLRU();
  assert.equal(mob.T.thumbs.size, 60, "mobile thumbs LRU caps at 60");
  assert.equal(mob.revokedUrls.length, 15, "mobile LRU revoked 15 oldest offscreen URLs");

  // ─── 6. P0-1: Code Block 2.1 (outside top-right micro-slot, 0 overlap, >18 fold to 14 + until-found, Diff) ───
  const shortCode = T.mdRender("\x60\x60\x60go main.go\npackage main\nfunc main() {}\n\x60\x60\x60");
  assert.ok(shortCode.includes('class="md-code has-tag"') && !shortCode.includes("md-code-head"), "short code renders headerless card without persistent gray bar");
  assert.ok(shortCode.includes('class="md-code-bar"') && shortCode.includes('<span class="md-code-lang">Go</span>') && shortCode.includes('class="md-code-sep"'), "outside top-right language label rendered in micro-slot");
  assert.ok(shortCode.includes('class="md-code-surface"') && shortCode.includes('data-copy-code') && !shortCode.includes('class="md-code-tag"'), "frameless copy button parked outside code surface without legacy inner corner overlay");
  assert.ok(!shortCode.includes("data-code-fold"), "short block <=18 lines is not collapsed");
  const plainCode = T.mdRender("\x60\x60\x60\nplain output\n\x60\x60\x60");
  assert.ok(plainCode.includes('class="md-code-bar"') && !plainCode.includes('class="md-code-lang"') && !plainCode.includes('class="md-code-sep"') && plainCode.includes('data-copy-code'), "unlabeled code omits lang/sep while keeping outside top-right copy button (0 overlap)");

  const longLines = ["/* multi-line comment"];
  for (let i = 2; i <= 21; i++) longLines.push("line " + i);
  longLines.push("end comment */");
  const longCode = T.mdRender("\x60\x60\x60js\n" + longLines.join("\n") + "\n\x60\x60\x60");
  assert.ok(longCode.includes('class="md-code has-tag is-collapsed"'), ">18-line code block collapsed by default");
  assert.ok(longCode.includes('data-total-lines="22"') && longCode.includes('data-head-lines="14"'), "tracks 22 total / 14 head lines");
  assert.ok(longCode.includes('class="code-tail" hidden="until-found"'), "collapsed tail uses hidden=until-found");
  assert.ok(longCode.includes("展开剩余 8 行"), "fold button shows remaining 8 lines");
  // Verify balanced <span> tags inside head and tail across multi-line comment split
  const headMatch = longCode.match(/<span class="code-head-part">([\s\S]*?)<\/span><span class="code-tail"/);
  assert.ok(headMatch, "head/tail split markup present");
  const headOpens = (headMatch[1].match(/<span\b/g) || []).length;
  const headCloses = (headMatch[1].match(/<\/span>/g) || []).length;
  assert.equal(headOpens, headCloses, "highlighted span tags stay balanced in head part");

  const diffMd = [
    "\x60\x60\x60diff internal/calico/server.go",
    "@@ -10,3 +10,5 @@ func static() {",
    " context line",
    "-old line 1",
    "+new line 1",
    "+new line 2",
    "+new line 3",
    "\x60\x60\x60",
  ].join("\n");
  const diffHtml = T.mdRender(diffMd);
  assert.ok(diffHtml.includes("md-code is-diff") && !diffHtml.includes("md-code-head"), "diff block gets is-diff class without top bar");
  assert.ok(diffHtml.includes('class="md-code-bar"') && diffHtml.includes('<span class="add">+3</span><span class="del">−1</span>'), "diff outside top-right micro-slot displays +3 −1 stats");
  assert.ok(diffHtml.includes("diff-line is-hunk") && diffHtml.includes("diff-line is-add") && diffHtml.includes("diff-line is-del"), "diff lines get full-row semantics");

  // ─── 7. P0-2: Adaptive Multi-Image Gallery (1/2/3/4/5-6/6+ & merge with imagesIn) ───
  const g1 = T.mdRender("![one](/tmp/1.png)");
  assert.ok(g1.includes('class="md-gallery is-1" data-count="1"'), "1 image -> is-1");
  const g2 = T.mdRender("![a](/tmp/1.png)\n![b](/tmp/2.png)");
  assert.ok(g2.includes('class="md-gallery is-2" data-count="2"'), "2 consecutive images -> is-2");
  const g4 = T.mdRender("![a](/tmp/1.png)\n\n![b](/tmp/2.png)\n![c](/tmp/3.png)\n![d](/tmp/4.png)");
  assert.ok(g4.includes('class="md-gallery is-4" data-count="4"'), "4 images across blank line merge into is-4");
  const g7 = T.mdRender([1,2,3,4,5,6,7].map((i) => "![s" + i + "](https://example.com/" + i + ".png)").join("\n"));
  assert.ok(g7.includes('class="md-gallery is-many" data-count="7"'), "7 images -> is-many");
  assert.equal((g7.match(/class="gal-tile /g) || []).length, 6, "6+ gallery renders 6 visible tiles");
  assert.ok(g7.includes('<span class="gal-more" aria-hidden="true">+1</span>'), "6th tile shows +1 overflow count");
  assert.equal((g7.match(/class="gal-hidden-item"/g) || []).length, 1, "7th image preserved as hidden gallery item for lightbox");

  // Merge Markdown images + trailing prose path images into ONE deduplicated .md-gallery
  const merged = T.renderCalicoBody("请看对比 /tmp/a.png 和 /tmp/b.png\n\n![图2](/tmp/b.png)\n![图3](/tmp/c.png)");
  assert.equal((merged.match(/class="md-gallery /g) || []).length, 1, "Markdown images and trailing path images merge into single gallery");
  assert.ok(merged.includes('class="md-gallery is-3" data-count="3"'), "merged gallery deduplicates /tmp/b.png -> 3 images");

  // ─── 8. P0-3: Enhanced Markdown Table (headerless + hover floating TSV/MD pill) ───
  const tblHtml = T.mdRender([
    "| 指标 | 现状 | 优化后 | 降幅 |",
    "| --- | --- | --- | --- |",
    "| 首屏传输 | 2,092.5 KB | 369.7 KB | -82.3% |",
    "| 长列表 | 142ms | 13.7s | +5.5% |",
  ].join("\n"));
  assert.ok(tblHtml.includes('class="md-table-card is-last-num" data-table-card data-cols="4"') && !tblHtml.includes("md-table-bar") && !tblHtml.includes("md-table-meta"), "table card tags column count and omits persistent top bar and dimension strip");
  const tbl3Html = T.mdRender("| 任务 | 负责 Agent | 当前阶段 |\n| --- | --- | --- |\n| 核心索引 | \x60worker-a\x60 | 收尾中 |");
  assert.ok(tbl3Html.includes('class="md-table-card" data-table-card data-cols="3"'), "3-col table emits data-cols=3 for mobile wrap layout");
  assert.ok(tblHtml.includes('class="md-float-acts md-table-acts"') && tblHtml.includes('data-copy-table="tsv"') && tblHtml.includes('data-copy-table="md"'), "table card renders floating TSV and MD copy buttons");
  assert.ok(tblHtml.includes('class="md-table" tabindex="0" role="region"'), "table keeps accessible .md-table scroll region");
  assert.ok(tblHtml.includes('<th scope="col"') && tblHtml.includes('<th scope="row"'), "table uses semantic col and row headers for sticky first column");
  assert.ok(tblHtml.includes('class="is-num"'), "numeric/percentage/duration cells auto-tagged with is-num");

  // ─── 9. P0-4: GFM Semantics & Strict <details> XSS Protection ───
  const gfmInline = T.mdRender("保留 foo_bar_baz 与 __init__ 与 ~/a_b_c/d_e.go，渲染 *斜体*、_下划线斜体_、***粗斜*** 和 ~~删除线~~。");
  assert.ok(gfmInline.includes("foo_bar_baz") && !gfmInline.includes("foo<em>bar</em>baz"), "foo_bar_baz must NOT be turned into italic");
  assert.ok(gfmInline.includes("__init__") && gfmInline.includes("<em>斜体</em>") && gfmInline.includes("<em>下划线斜体</em>") && gfmInline.includes("<strong><em>粗斜</em></strong>") && gfmInline.includes("<del>删除线</del>"), "italic, bold-italic, and strikethrough render cleanly");

  // Merged adjacent blockquotes
  const mq = T.mdRender("> 第一行引用\n> 第二行引用\n>\n> 第二段引用");
  assert.equal((mq.match(/<blockquote\b/g) || []).length, 1, "adjacent > lines merge into one blockquote");
  assert.ok(mq.includes("<p>第一行引用<br>第二行引用</p><p>第二段引用</p>"), "blockquote groups paragraphs cleanly");

  // Quote copy: per-quote button + escaped source; payload is only the quote body as clean plain text
  const quotePayload = (h) => T.quoteCopyText(T.unesc(h.match(/<blockquote data-quote-src="([^"]*)"><button [^>]*data-copy-quote/)[1]));
  const qHtml = T.mdRender(["前文", "> 看了下，同步几个点：", "> 1) 第一点", "> 2) 第二点", ">", "> 今晚还是明天？", "后文"].join("\n"));
  assert.ok(qHtml.startsWith("<p>前文</p><blockquote ") && qHtml.endsWith("</blockquote><p>后文</p>"), "quote still renders between surrounding paragraphs");
  assert.equal(quotePayload(qHtml), "看了下，同步几个点：\n1) 第一点\n2) 第二点\n\n今晚还是明天？", "quote copy keeps lines, blank line and numbering without > prefix, label or surrounding prose");
  const qSpecial = T.mdRender("> 他说 \"x<y\" & 'z' **重点** [文档](https://example.com/a?b=1&c=2) \x60a|b\x60\n> <img src=x onerror=alert(1)>");
  assert.ok(!/data-quote-src="[^"]*[<>]/.test(qSpecial) && !qSpecial.includes("<img"), "quote source attribute stays escaped (no attribute breakout or injected tags)");
  assert.equal(quotePayload(qSpecial), "他说 \"x<y\" & 'z' 重点 文档 (https://example.com/a?b=1&c=2) a|b\n<img src=x onerror=alert(1)>", "quote copy decodes special chars and reuses chat plain-text inline cleanup");
  assert.equal(quotePayload(T.mdRender("> ===")), "===", "quote copy falls back to raw body when plain-text cleanup empties it");
  assert.equal(T.mdRender(">").includes("data-copy-quote"), false, "empty quote gets no copy button");
  assert.equal((T.mdRender("> 外层\n> > 内层").match(/data-copy-quote/g) || []).length, 2, "nested quotes each keep their own copy button");
  assert.equal(T.mdRender("> [!WARNING] 注意\n> 正文").includes("data-copy-quote"), false, "callouts keep their own rendering without quote copy");

  // 5-tier Callouts (case-insensitive, optional custom title, full inner Markdown & XSS safety)
  for (const [tag, cls, lbl] of [
    ["NOTE", "is-note", "说明"],
    ["TIP", "is-tip", "提示"],
    ["IMPORTANT", "is-important", "重要"],
    ["WARNING", "is-warn", "注意"],
    ["CAUTION", "is-caution", "风险"],
  ]) {
    const co = T.mdRender("> [!" + tag + "] 标题\n> 正文内容");
    assert.ok(co.includes('class="md-callout ' + cls + '"') && co.includes('data-callout="' + tag.toLowerCase() + '"') && co.includes(lbl + " · 标题") && co.includes("正文内容"), "callout " + tag + " renders properly");
    const coLow = T.mdRender("> [!" + tag.toLowerCase() + "]\n> 默认标题正文");
    assert.ok(coLow.includes('class="md-callout ' + cls + '"') && coLow.includes("<span>" + lbl + "</span>") && coLow.includes("默认标题正文"), "lowercase callout " + tag.toLowerCase() + " uses default label");
  }
  const richCallout = T.mdRender([
    "> [!Warning] 风险提醒",
    "> 上线前请逐项确认：",
    "> - **备份配置**（\x60config.yaml\x60）",
    "> - 查看 [发布文档](https://example.com/release)",
    "> 1. 先灰度 10%",
    "> 2. 观察错误率",
    "> - [x] 预演通过",
  ].join("\n"));
  assert.ok(richCallout.includes('class="md-callout is-warn"') && richCallout.includes("注意 · 风险提醒"), "mixed-case callout renders custom title");
  assert.ok(richCallout.includes("<ul><li><strong>备份配置</strong>（<code>config.yaml</code>）</li>"), "callout renders nested unordered list, bold, and inline code");
  assert.ok(richCallout.includes('<a href="https://example.com/release" target="_blank" rel="noopener noreferrer">发布文档</a>'), "callout renders Markdown links safely");
  assert.ok(richCallout.includes("<ol><li>先灰度 10%</li><li>观察错误率</li></ol>"), "callout renders ordered list");
  assert.ok(richCallout.includes('class="md-task-list"') && richCallout.includes("预演通过"), "callout renders task list");

  const xssCallout = T.mdRender("> [!IMPORTANT] <img src=x onerror=alert(1)>关键\n> <script>alert(2)</script> [bad](javascript:alert(3))");
  assert.ok(
    xssCallout.includes('class="md-callout is-important"') &&
    !/<script\b/i.test(xssCallout) &&
    !/<img\b/i.test(xssCallout) &&
    !/<[^>]*\bon(?:click|toggle|mouseover|error|load)\s*=/i.test(xssCallout) &&
    !/<a\b[^>]*href\s*=\s*["']javascript:/i.test(xssCallout),
    "callout strictly neutralizes XSS in title and body: " + xssCallout
  );

  // Read-only Task List
  const tasks = T.mdRender("- [x] 已完成项\n- [ ] 待处理项");
  assert.ok(tasks.includes('class="md-task-list"') && tasks.includes('class="md-task-item is-done"') && tasks.includes('class="md-task-item"'), "task list renders done and todo items");
  assert.ok(!tasks.includes("<input"), "task list is read-only without fake interactive checkboxes");

  // Safe whitelist <details>/<summary> with inner Markdown, open attr, same-line <summary>, & zero headings in summary
  const safeDet = T.mdRender([
    "<details>",
    "<summary>### 查看详细日志</summary>",
    "",
    "- [x] 核对项 1",
    "",
    "\x60\x60\x60sh",
    "echo ok",
    "\x60\x60\x60",
    "</details>",
  ].join("\n"));
  assert.ok(safeDet.includes('<details class="md-fold"><summary>查看详细日志</summary>'), "whitelisted details renders with stripped heading prefix in summary");
  assert.ok(!/<summary>[^<]*<h[1-6]/i.test(safeDet), "summary never contains heading elements");
  assert.ok(safeDet.includes('class="md-task-list"') && safeDet.includes('class="md-code has-tag"'), "inner Markdown renders inside details body");

  const openSameLineDet = T.mdRender([
    "<details open><summary>查看 **变更明细**（\x60v0.3.14\x60）</summary>",
    "- 新增 5 级 Callout",
    "- 支持 \x60<details open>\x60 默认展开",
    "</details>",
  ].join("\n"));
  assert.ok(openSameLineDet.includes('<details class="md-fold" open><summary>查看 <strong>变更明细</strong>（<code>v0.3.14</code>）</summary>'), "same-line <details open><summary>...</summary> parses cleanly with inline markdown");
  assert.ok(openSameLineDet.includes("<ul><li>新增 5 级 Callout</li>"), "inner list renders inside same-line details");

  // XSS payloads in <details>/<summary> and body MUST be completely neutralized
  const xssPayloads = [
    '<details onclick="alert(1)" ontoggle="alert(2)"><summary onmouseover="alert(3)">x</summary><script>alert(4)</script></details>',
    '<details>\n<summary onclick="alert(1)">Title</summary>\n<img src=x onerror="alert(2)">\n</details>',
    '<details>\n<summary>Safe</summary>\n<script>alert(1)</script><img src=x onerror=alert(2)><svg onload=alert(3)><a href="javascript:alert(4)">bad</a>\n</details>',
    '<details open onclick="alert(1)"><summary>Evil</summary>\nbody\n</details>',
    '<details><summary onclick="alert(1)">EvilSameLine</summary>\nbody\n</details>',
    '<details><summary><img src=x onerror=alert(1)>标题</summary>\n<iframe src="javascript:alert(2)"></iframe>\n</details>',
  ];
  const xssOuts = xssPayloads.map((payload) => T.mdRender(payload));
  assert.ok(!xssOuts[0].includes("<details"), "XSS: details tag with extra attributes must NOT open real <details>: " + xssOuts[0]);
  assert.ok(!xssOuts[1].includes("<summary onclick"), "XSS: summary tag with attributes must stay escaped: " + xssOuts[1]);
  assert.ok(xssOuts[2].includes('<details class="md-fold"><summary>Safe</summary>'), "whitelisted details renders safe shell while escaping inner HTML");
  assert.ok(!xssOuts[3].includes("<details"), "XSS: <details open onclick=...> must NOT open real <details>: " + xssOuts[3]);
  assert.ok(!xssOuts[4].includes("<details"), "XSS: <details><summary onclick=...> same-line must NOT open real <details>: " + xssOuts[4]);
  for (const out of xssOuts) {
    assert.ok(!/<script\b/i.test(out), "XSS: no <script> tag allowed: " + out);
    assert.ok(!/<img\b/i.test(out), "XSS: no raw <img> tag allowed: " + out);
    assert.ok(!/<iframe\b/i.test(out), "XSS: no raw <iframe> tag allowed: " + out);
    assert.ok(!/<svg\b[^>]*onload/i.test(out), "XSS: no <svg onload> allowed: " + out);
    assert.ok(!/<[^>]*\bon(?:click|toggle|mouseover|error|load)\s*=/i.test(out), "XSS: no inline event handler attribute in any HTML tag: " + out);
    assert.ok(!/<a\b[^>]*href\s*=\s*["']javascript:/i.test(out), "XSS: no javascript: href allowed: " + out);
  }

  // Transient UI state store check
  T.setRichUiState("e42|code|0", true);
  T.setRichUiState("e42|details|0", true);
  T.setRichUiState("e42|table|0", 128);
  assert.equal(T.richUiState.get("e42|code|0"), true);
  assert.equal(T.richUiState.get("e42|details|0"), true);
  assert.equal(T.richUiState.get("e42|table|0"), 128);

  console.log("ALL_CHAT_RENDER_PERF_TESTS_PASSED");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("node chat render perf test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_CHAT_RENDER_PERF_TESTS_PASSED") {
		t.Fatalf("unexpected node test output:\n%s", string(out))
	}
}
