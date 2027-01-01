package calico

import (
	"bytes"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bibibox/calico/web"
)

func TestWebEmbeddedMermaidOfflineAndLazy(t *testing.T) {
	t.Parallel()

	for _, req := range []string{"vendor/mermaid/mermaid.min.js", "vendor/mermaid/LICENSE"} {
		fi, err := fs.Stat(web.FS, req)
		if err != nil {
			t.Fatalf("required Mermaid asset missing from embed.FS: %s (%v)", req, err)
		}
		if fi.Size() <= 0 {
			t.Fatalf("embedded Mermaid asset %s is empty", req)
		}
	}

	mmdBytes, err := fs.ReadFile(web.FS, "vendor/mermaid/mermaid.min.js")
	if err != nil {
		t.Fatalf("read vendor/mermaid/mermaid.min.js: %v", err)
	}
	for _, forbidden := range []string{"unpkg.com", "jsdelivr", "cdnjs", "fonts.googleapis", "chunks/mermaid"} {
		if bytes.Contains(mmdBytes, []byte(forbidden)) {
			t.Fatalf("vendor/mermaid/mermaid.min.js must be self-contained offline without %q", forbidden)
		}
	}

	// Zero initial-load cost: index.html must NOT eagerly load mermaid.min.js.
	indexBytes, err := fs.ReadFile(web.FS, "index.html")
	if err != nil {
		t.Fatalf("read web/index.html: %v", err)
	}
	if strings.Contains(string(indexBytes), "mermaid.min.js") {
		t.Fatal("web/index.html must NOT eagerly load mermaid.min.js; it must be lazy-loaded on demand")
	}
	if !strings.Contains(string(indexBytes), `id="lb-svg"`) {
		t.Fatal("web/index.html must include #lb-svg container in lightbox for Mermaid fullscreen view")
	}

	// Embedded HTTP serving check
	srv := &Server{token: "test-tok", home: t.TempDir(), web: web.FS}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/vendor/mermaid/mermaid.min.js", nil)
	srv.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /vendor/mermaid/mermaid.min.js status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("GET mermaid.min.js Content-Type = %q, want javascript", ct)
	}
}

func TestRichVisualsAndCommonMarkFences(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const root = process.argv[1];
const bundle = require(path.resolve(root, "scripts/web-bundle.cjs"));
const appSrc = bundle.readWebAppJS(root);
const cssSrc = bundle.readWebAppCSS(root);

// Static CSS contract checks
assert.ok(cssSrc.includes(".rv-mermaid") && cssSrc.includes(".rv-svg") && cssSrc.includes(".rv-html-card"), "CSS must style Mermaid, SVG, and inline HTML cards");
assert.ok(cssSrc.includes(".rv-float-acts") && cssSrc.includes(".rv-html-foot") && !cssSrc.includes(".rv-bar {") && !cssSrc.includes(".rv-html-head {"), "CSS must use frameless micro-actions instead of persistent top bars");
assert.ok(cssSrc.includes(".md-table-card > .md-float-acts {\n  position: static;") && cssSrc.includes("align-self: flex-end;\n  margin: 0 0 4px;") && cssSrc.includes(".rv-float-acts {\n  position: static;\n  z-index: 4;\n  display: inline-flex; align-items: center; gap: 4px;\n  align-self: flex-end;\n  margin: 0 0 4px;") && cssSrc.includes("background: transparent;\n  -webkit-backdrop-filter: none;"), "tables, html-card, and Mermaid/SVG must park transparent micro-actions outside the top-right edge on both desktop and touch without blocking headers/iframes/diagrams");
assert.ok(cssSrc.includes(".rv-mermaid.is-fallback") && cssSrc.includes(".rv-svg.is-fallback"), "CSS must style silent fallback for invalid Mermaid/SVG blocks");
assert.ok(cssSrc.includes(".lb-svg") && cssSrc.includes(".rv-svg-stage.is-light-canvas"), "CSS must style lightbox SVG stage and dark-mode light canvas fallback");
assert.ok(cssSrc.includes("--rv-html-max, 460px") && cssSrc.includes("--rv-html-max: 380px"), "CSS must clamp desktop/mobile HTML card heights");
assert.ok(cssSrc.includes(".say { display: grid; grid-template-columns: var(--say-av, 26px) minmax(0, 1fr); gap: var(--say-gap, 12px); align-items: start; }") && cssSrc.includes("#v-calico {\n    --say-av: 22px;\n    --say-gap: 8px;\n  }"), "mobile main chat must keep Calico avatar inline beside first line on a compact 22px + 8px rail without stacking avatar above prose");
assert.ok(cssSrc.includes(".rv-mermaid-stage svg,\n.rv-svg-stage svg {\n  display: block;\n  width: clamp(var(--rv-min-w, 0px), 100%, var(--rv-vb-w, 100%));\n  max-width: none;"), "Mermaid/SVG stages must enforce readable clamp() vector sizing without crushing wide diagrams");
assert.ok(cssSrc.includes(".rv-svg-stage { contain: layout style; }") && cssSrc.includes(".rv-card.is-scrollable .rv-svg-stage { text-align: left; }") && !/^\.rv-svg-stage\s*\{[^}]*text-align:\s*left/m.test(cssSrc) && !cssSrc.includes(".rv-svg-stage svg,\n.rv-card.is-scrollable .rv-mermaid-stage svg"), "non-scrollable .rv-svg-stage must stay centered via margin:0 auto and only left-align when .is-scrollable");
assert.ok(cssSrc.includes(".rv-svg-stage svg {\n  width: clamp(var(--rv-min-w, 0px), 100%, var(--rv-max-w, 100%));\n  max-height: min(68dvh, 560px);\n}"), "inline SVG stages must scale fluidly beyond viewBox width with portrait height cap");
assert.ok(cssSrc.includes("@property --rv-fade-l") && cssSrc.includes("@property --rv-fade-r") && cssSrc.includes("animation-timeline: scroll(self inline);") && cssSrc.includes(".rv-scroll-cue {") && cssSrc.includes(".rv-svg.can-scroll-r:not([data-rv-mode=\"source\"]) > .rv-scroll-cue"), "wide Mermaid/SVG stages must expose progressive scroll-driven edge fades plus subtle right scroll cue");
assert.ok(appSrc.includes('<span class="rv-scroll-cue" aria-hidden="true">'), "Mermaid and SVG card templates must include non-interactive .rv-scroll-cue");
assert.ok(cssSrc.includes(".md-table-card, .md-math-block,\n    .rv-card,"), "entry blur animation must skip .md-table-card and .rv-card to keep crisp edges");
// Root --calico-* semantic CSS variable aliases (15 tokens shared by inline SVG and html-card)
for (const v of ["--calico-bg:", "--calico-surface:", "--calico-surface-2:", "--calico-ink:", "--calico-fg:", "--calico-fg-2:", "--calico-muted:", "--calico-line:", "--calico-line-2:", "--calico-accent:", "--calico-ok:", "--calico-attn:", "--calico-danger:", "--calico-font:", "--calico-mono:"]) {
  assert.ok(cssSrc.includes(v), "web/app.css :root must expose " + v);
}
assert.ok(cssSrc.includes("--code-bg: #f6f6f5;") && cssSrc.includes("--code-bg: #1d1d21;") && cssSrc.includes("--code-ring: rgba(17, 17, 17, .05);") && cssSrc.includes("--code-ring: rgba(255, 255, 255, .06);"), "code surface uses warm light #f6f6f5 / deep graphite #161619 with subtle inset ring");
assert.ok(cssSrc.includes(".md-code-bar {") && cssSrc.includes(".md-code-surface {") && !cssSrc.includes(".md-code.has-tag pre") && !cssSrc.includes(".md-code::before"), "code blocks use outside top-right .md-code-bar and .md-code-surface with no legacy padding-top:25px hack or dead scroll shadows");
assert.ok(cssSrc.includes(".diff-line.is-hunk { background: var(--hl-hunk-bg); color: var(--fg-3);") && cssSrc.includes(".diff-line.is-meta { color: var(--fg-2); }") && cssSrc.includes("border-left: 2px solid transparent;"), "diff uses neutral cool grays for @@/meta headers and 2px semantic rail");
assert.ok(cssSrc.includes(".rv-svg-stage svg :is(circle, ellipse, rect, polygon, path, g)") && cssSrc.includes("transform-box: fill-box;") && cssSrc.includes(".rv-svg.is-anim-paused .rv-svg-stage svg *") && cssSrc.includes(".rv-svg.is-offscreen .rv-svg-stage svg *") && cssSrc.includes("animation-play-state: paused !important;"), "animated SVG enforces Safari transform-box: fill-box plus pause and offscreen suspension");
assert.ok(cssSrc.includes(".md-table-vp.can-scroll-l thead th:first-child"), "table sticky divider shadow must appear only when horizontally scrolled");
assert.ok(cssSrc.includes('.md-table-card:is([data-cols="1"], [data-cols="2"], [data-cols="3"]) table {\n    width: 100%; min-width: 0; table-layout: fixed;'), "mobile <=3-col tables must use 100% fixed auto-wrap layout without horizontal scroll");
assert.ok(cssSrc.includes("white-space: pre-wrap; overflow-wrap: anywhere; word-break: break-word;") && cssSrc.includes(".md-code.is-diff .diff-line.has-sig"), "code and diff blocks must soft-wrap with hanging +/- indent via static .has-sig class");
{
  const codeBlockCssIdx = cssSrc.indexOf(".md-code pre,\n.msg .md-code pre");
  const mobileCodeMediaIdx = cssSrc.indexOf("@media (max-width: 760px) {", codeBlockCssIdx);
  assert.ok(codeBlockCssIdx > 0 && mobileCodeMediaIdx > codeBlockCssIdx, "default .md-code pre rules must precede mobile @media");
  const defaultCodeCss = cssSrc.slice(codeBlockCssIdx, mobileCodeMediaIdx);
  assert.ok(defaultCodeCss.includes("overflow-x: hidden;") && defaultCodeCss.includes("white-space: pre-wrap; overflow-wrap: anywhere; word-break: break-word;"), "all viewports (desktop, tablet, mobile) must soft-wrap .md-code pre by default");
  assert.ok(defaultCodeCss.includes(".diff-line {\n") && defaultCodeCss.includes("min-width: 0;") && defaultCodeCss.includes("text-indent: -1.35em;"), "all viewports must soft-wrap diff lines with hanging +/- indent by default");
  assert.ok(cssSrc.includes(":is(.msg, .mem-body, .fv-md, .rv-md) .katex {\n  font-size: 1.18em; line-height: 1.25;") && cssSrc.includes(":is(.msg.assistant, .mem-body, .fv-md, .rv-md) .katex { color: var(--fg); }") && cssSrc.includes(".msg.user .katex { color: inherit; }") && cssSrc.includes(".md-math-block .katex { font-size: 1.24em; }") && cssSrc.includes(".katex .mfrac .frac-line { border-bottom-width: max(0.055em, 1px); }"), "KaTeX must use crisp 1.18em/1.24em optical scale, primary ink contrast, and solid fraction rules across all containers");
}
assert.ok(cssSrc.includes(".md-table-card {\n  position: relative;\n  margin: 12px 0 16px;\n  border: 0;\n  border-radius: 0;\n  background: transparent;"), "Markdown tables must be frameless and blended natively into the canvas");
assert.ok(cssSrc.includes(".md-code {\n  position: relative;\n  margin: 8px 0 12px;\n  display: flex;\n  flex-direction: column;\n  border: 0;\n  border-radius: 0;\n  background: transparent;"), "code/diff outer wrapper must stay frameless and transparent while .md-code-surface carries surface styling");
assert.ok(cssSrc.includes(".rv-card {\n  position: relative;\n  margin: 12px 0 16px;\n  border: 0;\n  border-radius: 0;\n  background: transparent;\n  box-shadow: none;"), "Mermaid/SVG containers must remain completely borderless and transparent");
assert.ok(cssSrc.includes(".md-callout {\n  --co-bar: var(--co-note);\n  --co-fg: var(--co-note);\n  margin: 10px 0 14px;\n  padding: 7px 12px 8px 13px;\n  border: 0;\n  border-left: 2px solid var(--co-bar);") && cssSrc.includes(".md-callout.is-important { --co-bar: var(--co-important); --co-fg: var(--co-important); }"), "Callouts must use frameless 2px left bar and include 5th IMPORTANT semantic tier");
assert.ok(cssSrc.includes("details.md-fold {\n  margin: 8px 0 12px;\n  border: 0;\n  border-radius: 0;\n  background: transparent;") && cssSrc.includes("details.md-fold[open] > summary::before { transform: rotate(90deg); }") && cssSrc.includes("border-left: 1px solid var(--line);") && !cssSrc.includes("details.md-fold::details-content"), "Native <details> disclosure must be frameless with pure GPU transform: rotate() chevron and hairline left guide (no reflow block-size animation)");

// Minimal DOM harness supporting elements, classes, attributes, dataset, children, querySelector, DOMParser, message & theme events
let bootFinished = false;
function makeEl(tag = "div") {
  const attrs = new Map();
  const listeners = new Map();
  const classSet = new Set();
  const el = {
    tagName: String(tag).toUpperCase(),
    localName: String(tag).toLowerCase(),
    nodeType: 1,
    hidden: false,
    _html: "",
    _text: "",
    children: [],
    parentNode: null,
    parentElement: null,
    dataset: {},
    style: {
      _props: new Map(),
      setProperty(k, v) { this._props.set(k, String(v)); },
      getPropertyValue(k) { return this._props.get(k) || ""; },
      height: "",
      minHeight: "",
      maxWidth: "",
      transform: "",
      colorScheme: "",
      cssText: "",
    },
    get className() { return [...classSet].join(" "); },
    set className(v) {
      classSet.clear();
      for (const c of String(v || "").trim().split(/\s+/).filter(Boolean)) classSet.add(c);
    },
    classList: {
      add(...cs) { for (const c of cs) if (c) classSet.add(c); },
      remove(...cs) { for (const c of cs) classSet.delete(c); },
      toggle(c, force) {
        if (force === undefined) { if (classSet.has(c)) { classSet.delete(c); return false; } classSet.add(c); return true; }
        if (force) { classSet.add(c); return true; }
        classSet.delete(c); return false;
      },
      contains(c) { return classSet.has(c); },
    },
    get isConnected() { return true; },
    get childNodes() { return this.children; },
    get childElementCount() { return this.children.length; },
    get firstChild() { return this.children[0] || null; },
    get firstElementChild() { return this.children[0] || null; },
    get lastElementChild() { return this.children[this.children.length - 1] || null; },
    get attributes() { return [...attrs.entries()].map(([name, value]) => ({ name, value })); },
    get nextElementSibling() {
      const p = this.parentNode;
      if (!p || !Array.isArray(p.children)) return null;
      const idx = p.children.indexOf(this);
      return idx >= 0 && idx + 1 < p.children.length ? p.children[idx + 1] : null;
    },
    setAttribute(k, v) {
      const val = String(v);
      attrs.set(k, val);
      if (k.startsWith("data-")) {
        const dk = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
        this.dataset[dk] = val;
      }
      if (k === "class") this.className = val;
    },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) {
      attrs.delete(k);
      if (k.startsWith("data-")) {
        const dk = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
        delete this.dataset[dk];
      }
    },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener(ev, fn) {
      if (!listeners.has(ev)) listeners.set(ev, []);
      listeners.get(ev).push(fn);
    },
    removeEventListener(ev, fn) {
      const arr = listeners.get(ev);
      if (!arr) return;
      const i = arr.indexOf(fn);
      if (i >= 0) arr.splice(i, 1);
    },
    appendChild(child) {
      if (child.tagName === "#FRAGMENT") {
        for (const c of [...child.children]) this.appendChild(c);
        child.children.length = 0;
        return child;
      }
      if (child.parentNode && child.parentNode !== this) child.parentNode.removeChild(child);
      child.parentNode = this;
      child.parentElement = this;
      this.children.push(child);
      return child;
    },
    replaceChildren(...nodes) {
      for (const c of [...this.children]) this.removeChild(c);
      for (const n of nodes) if (n && typeof n === "object") this.appendChild(n);
    },
    insertBefore(child, ref) {
      if (!ref) return this.appendChild(child);
      if (child.tagName === "#FRAGMENT") {
        for (const c of [...child.children]) this.insertBefore(c, ref);
        child.children.length = 0;
        return child;
      }
      if (child.parentNode) child.parentNode.removeChild(child);
      const idx = this.children.indexOf(ref);
      child.parentNode = this;
      child.parentElement = this;
      if (idx < 0) this.children.push(child);
      else this.children.splice(idx, 0, child);
      return child;
    },
    replaceChild(fresh, old) {
      const idx = this.children.indexOf(old);
      if (idx < 0) return old;
      if (fresh.parentNode) fresh.parentNode.removeChild(fresh);
      old.parentNode = null;
      old.parentElement = null;
      fresh.parentNode = this;
      fresh.parentElement = this;
      this.children[idx] = fresh;
      return old;
    },
    removeChild(child) {
      const idx = this.children.indexOf(child);
      if (idx >= 0) this.children.splice(idx, 1);
      child.parentNode = null;
      child.parentElement = null;
      return child;
    },
    remove() { if (this.parentNode) this.parentNode.removeChild(this); },
    append(...ns) { for (const n of ns) if (n && typeof n === "object") this.appendChild(n); },
    after() {},
    cloneNode(deep = false) {
      const cp = makeEl(this.localName || this.tagName);
      cp.namespaceURI = this.namespaceURI;
      for (const [k, v] of attrs.entries()) cp.setAttribute(k, v);
      cp._text = this._text;
      cp._html = this._html;
      if (deep) {
        for (const c of this.children) cp.appendChild(c.cloneNode(true));
      }
      return cp;
    },
    closest(sel) {
      let cur = this;
      while (cur) {
        if (matchesSimple(cur, sel)) return cur;
        cur = cur.parentElement;
      }
      return null;
    },
    contains(other) {
      let cur = other;
      while (cur) { if (cur === this) return true; cur = cur.parentNode; }
      return false;
    },
    querySelector(sel) { return this.querySelectorAll(sel)[0] || (!bootFinished ? makeEl("div") : null); },
    querySelectorAll(sel) {
      const out = [];
      const walk = (node) => {
        for (const c of node.children || []) {
          if (matchesSimple(c, sel)) out.push(c);
          walk(c);
        }
      };
      walk(this);
      return out;
    },
    getElementsByTagName(name) {
      const low = String(name || "").toLowerCase();
      const out = [];
      const walk = (node) => {
        for (const c of node.children || []) {
          if (low === "*" || c.localName === low) out.push(c);
          walk(c);
        }
      };
      walk(this);
      return out;
    },
    getElementsByTagNameNS(_ns, name) { return this.getElementsByTagName(name); },
    get outerHTML() {
      const tag = this.localName || this.tagName.toLowerCase();
      const attrStr = [...attrs.entries()].map(([k, v]) => " " + k + '="' + String(v).replace(/"/g, "&quot;") + '"').join("");
      const inner = this.children.length ? this.children.map((c) => c.outerHTML).join("") : this._text;
      return "<" + tag + attrStr + ">" + inner + "</" + tag + ">";
    },
    getBoundingClientRect: () => ({ top: 0, bottom: 100, left: 0, right: 600, width: 600, height: 100 }),
    focus() {},
    scrollIntoView() {},
    get innerHTML() { return this._html; },
    set innerHTML(v) { this._html = String(v || ""); this.children = []; },
    get textContent() { return this._text; },
    set textContent(v) { this._text = String(v || ""); },
    options: [],
    selectedOptions: [],
    contentWindow: null,
    _animPaused: false,
    pauseAnimations() { this._animPaused = true; },
    unpauseAnimations() { this._animPaused = false; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

// Lightweight namespace-aware XML parser for DOMParser("image/svg+xml") unit testing
class MiniXmlDOMParser {
  parseFromString(raw) {
    const src = String(raw || "").trim();
    const doc = makeEl("#document");
    const stack = [doc];
    const nsStack = [{ "": null }];
    const tokRe = /<!--[\s\S]*?-->|<\/([A-Za-z_][\w:.-]*)\s*>|<([A-Za-z_][\w:.-]*)((?:\s+[^<>]*?)?)\s*(\/?)>|([^<]+)/g;
    let m, pos = 0;
    while ((m = tokRe.exec(src))) {
      if (m.index !== pos) {
        const err = makeEl("parsererror");
        doc.replaceChildren(err);
        return { documentElement: err, getElementsByTagName: (n) => doc.getElementsByTagName(n), getElementsByTagNameNS: (_ns, n) => doc.getElementsByTagName(n) };
      }
      pos = tokRe.lastIndex;
      if (m[0].startsWith("<!--")) {
        const c = makeEl("#comment"); c.nodeType = 8;
        stack[stack.length - 1].appendChild(c);
        continue;
      }
      if (m[1]) {
        const closingRaw = m[1];
        const closingLocal = (closingRaw.includes(":") ? closingRaw.split(":")[1] : closingRaw).toLowerCase();
        const top = stack[stack.length - 1];
        if (!top || stack.length <= 1 || top.localName !== closingLocal) {
          const err = makeEl("parsererror");
          doc.replaceChildren(err);
          return { documentElement: err, getElementsByTagName: (n) => doc.getElementsByTagName(n), getElementsByTagNameNS: (_ns, n) => doc.getElementsByTagName(n) };
        }
        stack.pop();
        nsStack.pop();
        continue;
      }
      if (m[2]) {
        const tagName = m[2];
        const attrPart = m[3] || "";
        const selfClose = m[4] === "/";
        const nsScope = Object.assign({}, nsStack[nsStack.length - 1]);
        const parsedAttrs = [];
        for (const am of attrPart.matchAll(/([A-Za-z_][\w:.-]*)\s*=\s*(?:"([^"]*)"|'([^']*)')/g)) {
          const k = am[1], v = am[2] ?? am[3] ?? "";
          parsedAttrs.push([k, v]);
          if (k === "xmlns") nsScope[""] = v;
          else if (k.startsWith("xmlns:")) nsScope[k.slice(6)] = v;
        }
        const colonIdx = tagName.indexOf(":");
        const prefix = colonIdx > 0 ? tagName.slice(0, colonIdx) : "";
        const local = colonIdx > 0 ? tagName.slice(colonIdx + 1) : tagName;
        const el = makeEl(local);
        el.tagName = tagName;
        el.localName = local.toLowerCase();
        el.namespaceURI = nsScope[prefix] ?? null;
        for (const [k, v] of parsedAttrs) el.setAttribute(k, v);
        stack[stack.length - 1].appendChild(el);
        if (!selfClose) {
          stack.push(el);
          nsStack.push(nsScope);
        }
        continue;
      }
      if (m[5]) {
        const top = stack[stack.length - 1];
        if (top && stack.length > 1) top._text += m[5];
      }
    }
    if (stack.length !== 1 || doc.children.length !== 1) {
      const err = makeEl("parsererror");
      doc.replaceChildren(err);
      return { documentElement: err, getElementsByTagName: (n) => doc.getElementsByTagName(n), getElementsByTagNameNS: (_ns, n) => doc.getElementsByTagName(n) };
    }
    const root = doc.children[0];
    return {
      documentElement: root,
      getElementsByTagName: (n) => doc.getElementsByTagName(n),
      getElementsByTagNameNS: (_ns, n) => doc.getElementsByTagName(n),
    };
  }
}

function matchesSimple(el, selectorList) {
  if (!el || el.nodeType !== 1 || !selectorList) return false;
  for (const rawSel of String(selectorList).split(",")) {
    const sel = rawSel.trim().replace(/^:scope\s*>\s*/, "");
    if (!sel) continue;
    const parts = sel.split(/\s+/);
    const last = parts[parts.length - 1];
    if (!matchesAtom(el, last)) continue;
    if (parts.length === 1) return true;
    let p = el.parentElement;
    let ok = true;
    for (let k = parts.length - 2; k >= 0; k--) {
      while (p && !matchesAtom(p, parts[k])) p = p.parentElement;
      if (!p) { ok = false; break; }
      p = p.parentElement;
    }
    if (ok) return true;
  }
  return false;
}
function matchesAtom(el, atom) {
  let s = atom;
  const tagM = s.match(/^([a-z][a-z0-9-]*)/i);
  if (tagM) {
    if (el.tagName.toUpperCase() !== tagM[1].toUpperCase() && el.localName !== tagM[1].toLowerCase()) return false;
    s = s.slice(tagM[1].length);
  }
  for (const m of s.matchAll(/#([a-zA-Z0-9_-]+)/g)) {
    if (el.id !== m[1]) return false;
  }
  for (const m of s.matchAll(/\.([a-zA-Z0-9_-]+)/g)) {
    if (!el.classList.contains(m[1])) return false;
  }
  for (const m of s.matchAll(/\[([^=\]]+)(?:="([^"]*)")?\]/g)) {
    const k = m[1], want = m[2];
    const dk = k.startsWith("data-") ? k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase()) : "";
    const has = el.hasAttribute(k) || (dk && el.dataset[dk] !== undefined);
    if (!has) return false;
    if (want !== undefined) {
      const got = el.getAttribute(k) ?? (dk ? el.dataset[dk] : null);
      if (String(got) !== want) return false;
    }
  }
  return true;
}

const byId = new Map();
const getById = (id) => {
  if (!byId.has(id)) byId.set(id, makeEl("div"));
  return byId.get(id);
};
const winListeners = new Map();
const darkListeners = [];
let darkMatches = false;
const docEl = makeEl("html");
const headEl = makeEl("head");
const bodyEl = makeEl("body");
const doc = {
  documentElement: docEl,
  head: headEl,
  body: bodyEl,
  hidden: false,
  createElement: (t) => {
    const e = makeEl(t);
    if (String(t).toLowerCase() === "template") {
      e.content = makeEl("#FRAGMENT");
      Object.defineProperty(e, "innerHTML", {
        get() { return e._html; },
        set(v) {
          e._html = String(v || "");
          e.content.children = [];
          const root = makeEl("div");
          root._html = e._html;
          if (e._html.includes('class="say')) {
            root.className = "say";
            const msg = makeEl("div");
            msg.className = "msg assistant";
            msg._html = e._html;
            root.appendChild(msg);
          }
          e.content.children.push(root);
        },
      });
    }
    if (String(t).toLowerCase() === "iframe") {
      const posted = [];
      let srcdocVal = "";
      let srcdocWrites = 0;
      e.contentWindow = { posted, postMessage(msg, target) { posted.push({ msg, target }); } };
      Object.defineProperty(e, "srcdoc", {
        get() { return srcdocVal; },
        set(v) { srcdocVal = String(v || ""); srcdocWrites++; },
      });
      e._getSrcdocWrites = () => srcdocWrites;
    }
    return e;
  },
  importNode: (node, deep) => node.cloneNode(!!deep),
  createDocumentFragment: () => makeEl("#FRAGMENT"),
  getElementById: (id) => getById(id),
  querySelector: (sel) => {
    if (sel.startsWith("#")) return getById(sel.slice(1));
    return bodyEl.querySelector(sel) || headEl.querySelector(sel) || (!bootFinished ? makeEl("div") : null);
  },
  querySelectorAll: (sel) => bodyEl.querySelectorAll(sel),
  addEventListener() {},
  hasFocus: () => true,
};

const warnings = [];
const ctx = {
  console: { log() {}, info() {}, warn: (...a) => warnings.push(a.join(" ")), error: (...a) => warnings.push(a.join(" ")) },
  document: doc,
  DOMParser: MiniXmlDOMParser,
  window: null,
  location: { hash: "", search: "", pathname: "/", origin: "http://127.0.0.1", hostname: "127.0.0.1", href: "http://127.0.0.1/" },
  history: { state: {}, replaceState() {}, back() {} },
  navigator: { userAgent: "NodeTest" },
  localStorage: { getItem: () => null, setItem() {} },
  matchMedia: () => ({
    get matches() { return darkMatches; },
    addEventListener(ev, fn) { if (ev === "change") darkListeners.push(fn); },
  }),
  MutationObserver: class { observe() {} },
  EventSource: class { addEventListener() {} close() {} },
  CSS: { escape: (s) => String(s) },
  URL,
  URLSearchParams,
  Blob,
  performance: { now: () => 0 },
  requestAnimationFrame: (fn) => { fn(); return 0; },
  cancelAnimationFrame() {},
  setTimeout: () => 0,
  clearTimeout() {},
  setInterval: () => 0,
  clearInterval() {},
  addEventListener(ev, fn) {
    if (!winListeners.has(ev)) winListeners.set(ev, []);
    winListeners.get(ev).push(fn);
  },
  removeEventListener() {},
  dispatchEvent(ev) {
    for (const fn of winListeners.get(ev?.type) || []) fn(ev);
  },
  Event,
  HTMLDialogElement: { prototype: {} },
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  fetch: () => Promise.reject(new Error("no network")),
  innerWidth: 1440,
  innerHeight: 900,
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "expected boot() tail in web/app.js");
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__rv = { mdRender, stripFencedBlocks, parseHtmlCardInfo, renderEntryArtifacts, HTML_SANDBOX_ATTR, setRichCardMode, buildSandboxedCardSrcdoc, renderSuper, setSup: (s) => { sup = normSup(s); }, setView: (v) => { view = v; }, syncActiveFileMarks, isWrappedCodeBlock, syncCodeBlocksBatch, hydrateCodeBlocks };\n  mountAppViewerIfRegistered();\n})();"
);
const viewerSrc = bundle.readWebAppViewerJS(root,
  "  Object.assign(globalThis.__rv, { mermaidConfig, renderMermaidCard, rewriteMermaidLrToTd, extractSvgViewBoxWidth, onRichVisualViewportChange, sanitizeSvgElement, serializeSvgForExport, syncSvgAnimState, applyResponsiveSvgSizing, computeResponsiveSvgMetrics, renderSvgCard, svgSanitizedCache, mountHtmlCard, handleRichCardMessage, htmlCardFrames, mermaidSvgCache, onRichVisualThemeChange });\n");
vm.runInNewContext(viewerSrc, ctx, { filename: "web/app-viewer.js" });
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
bootFinished = true;
const R = ctx.__rv;

// 1. CommonMark §4.5 & §6.1 regression (#t13962): 4-backtick inline code spans containing triple backticks MUST NOT open fenced blocks!
{
  const bt = "\x60";
  const bt3 = bt.repeat(3);
  const bt4 = bt.repeat(4);
  const msg = [
    "收到！已派 " + bt + "feat-calico-rich-visuals" + bt + " 开发：",
    "",
    "- **离线按需 Mermaid 直渲**：" + bt4 + " " + bt3 + "mermaid " + bt4 + " 仅出现时按需加载；",
    "- **HTML 沙盒内联卡**：" + bt + "--file xxx.html" + bt + " 附件与 " + bt4 + " " + bt3 + "html-card " + bt4 + " 直接在主会话展开沙盒卡片（普通 " + bt4 + " " + bt3 + "html " + bt4 + " 保持高亮不误渲）。",
    "",
    "验完带明暗实机图报你，一起攒进 " + bt + "v0.3.12" + bt + "！",
  ].join("\n");

  const html = R.mdRender(msg);
  assert.ok(!html.includes("<pre>"), "inline 4-backtick code spans must NEVER create <pre> fenced blocks:\n" + html);
  assert.ok(!html.includes("rv-mermaid") && !html.includes("rv-html-card"), "inline literal fences must NEVER trigger Mermaid or HTML cards:\n" + html);
  assert.ok(html.includes("<code>" + bt3 + "mermaid</code>"), "4-backtick inline span renders clean triple-backtick mermaid:\n" + html);
  assert.ok(html.includes("<code>" + bt3 + "html-card</code>"), "4-backtick inline span renders clean triple-backtick html-card:\n" + html);
  assert.ok(html.includes("<code>" + bt3 + "html</code>"), "4-backtick inline span renders clean triple-backtick html:\n" + html);
  assert.ok(html.includes("验完带明暗实机图报你"), "trailing paragraph must NOT be swallowed:\n" + html);

  // Column-0 4-backtick inline span (backtick fence info string cannot contain backticks per CommonMark §4.5)
  const col0 = R.mdRender(bt4 + " " + bt3 + "mermaid " + bt4 + " 可以原生渲染图表。");
  assert.equal(col0, "<p><code>" + bt3 + "mermaid</code> 可以原生渲染图表。</p>");

  // CommonMark §6.1 inline code span space trimming
  assert.equal(R.mdRender(bt + bt + " " + bt + "foo" + bt + " " + bt + bt + " 与 " + bt + " a " + bt + " 与 " + bt + "  " + bt), "<p><code>" + bt + "foo" + bt + "</code> 与 <code>a</code> 与 <code>  </code></p>");

  // Nested 4-backtick markdown fence containing 3-backtick inner mermaid fence must NOT prematurely close or trigger Mermaid
  const nested = [
    bt4 + "markdown",
    bt3 + "mermaid",
    "graph TD",
    "  A --> B",
    bt3,
    bt4,
    "外层正文保留。",
  ].join("\n");
  const nestedHtml = R.mdRender(nested);
  assert.ok(!nestedHtml.includes("rv-mermaid"), "inner mermaid fence inside 4-backtick markdown fence must stay literal code");
  assert.ok(nestedHtml.includes("<p>外层正文保留。</p>"), "text after 4-backtick fence preserved");

  // Tilde fence ~~~mermaid works, and 4-space indented fence stays prose/not a fence
  const tildeHtml = R.mdRender("~~~mermaid\ngraph LR\n  A --> B\n~~~");
  assert.ok(tildeHtml.includes('data-rv-kind="mermaid"'), "tilde ~~~mermaid fence renders Mermaid card");

  const indent4 = R.mdRender("    " + bt3 + "mermaid\n    graph LR\n    " + bt3);
  assert.ok(!indent4.includes('data-rv-kind="mermaid"'), "4-space indented fence must not open a fenced block");

  // Closing fence with trailing text must not close the block
  const fakeClose = R.mdRender(bt3 + "js\nconst a = 1;\n" + bt3 + "not-a-close\nconst b = 2;\n" + bt3);
  assert.ok(fakeClose.includes("const b") && fakeClose.includes("not-a-close"), "trailing text after closing fence must not close fence");
}

// 2. Mermaid card markup, theme config, lazy render, source toggle & silent syntax-error fallback
async function testMermaidLifecycle() {
  const bt3 = "\x60\x60\x60";
  const mmdHtml = R.mdRender("前文\n\n" + bt3 + "mermaid\ngraph TD\n  A[提交] --> B[验收]\n" + bt3 + "\n\n后文");
  assert.ok(mmdHtml.includes('data-rv-kind="mermaid"'), "mermaid fence emits mermaid card");
  assert.ok(mmdHtml.includes('class="rv-float-acts"') && !mmdHtml.includes('class="rv-bar"'), "mermaid card uses floating micro-actions without persistent top bar");
  assert.ok(mmdHtml.includes('data-rv-toggle="source"') && mmdHtml.includes('data-rv-expand="mermaid"'), "mermaid card includes source toggle & fullscreen expand");
  assert.ok(mmdHtml.includes("<p>前文</p>") && mmdHtml.includes("<p>后文</p>"), "surrounding prose preserved");

  // Theme config security & monochrome audit
  const lightCfg = R.mermaidConfig(false);
  const darkCfg = R.mermaidConfig(true);
  assert.equal(lightCfg.securityLevel, "strict");
  assert.equal(darkCfg.securityLevel, "strict");
  assert.equal(lightCfg.suppressErrorRendering, true);
  assert.equal(darkCfg.suppressErrorRendering, true);
  assert.equal(lightCfg.startOnLoad, false);
  assert.equal(lightCfg.htmlLabels, false, "Mermaid must use native SVG text (htmlLabels=false) to prevent blurry Retina foreignObject rasterization");
  assert.equal(darkCfg.htmlLabels, false, "Dark Mermaid must use native SVG text (htmlLabels=false)");
  assert.equal(lightCfg.flowchart.htmlLabels, false, "Flowchart htmlLabels must stay false");
  assert.equal(lightCfg.flowchart.useMaxWidth, false, "Flowchart must not force useMaxWidth shrink");
  assert.equal(lightCfg.themeVariables.background, "#ffffff");
  assert.equal(lightCfg.themeVariables.clusterBkg, "#f7f7f6");
  assert.equal(lightCfg.themeVariables.primaryColor, "#ffffff");
  assert.equal(lightCfg.themeVariables.primaryBorderColor, "#cecec8");
  assert.equal(darkCfg.themeVariables.background, "#111113");
  assert.equal(darkCfg.themeVariables.clusterBkg, "#151518");
  assert.equal(darkCfg.themeVariables.primaryColor, "#1c1c21");
  assert.equal(darkCfg.themeVariables.primaryBorderColor, "#363640");
  assert.equal(lightCfg.themeVariables.fontSize, "14px", "Light Mermaid must use crisp 14px base font size");
  assert.equal(darkCfg.themeVariables.fontSize, "14px", "Dark Mermaid must use crisp 14px base font size");
  assert.ok(lightCfg.themeCSS.includes("stroke-width: 1px") && lightCfg.themeCSS.includes("rx: 8px") && lightCfg.themeCSS.includes("stroke-dasharray: 4 3") && lightCfg.themeCSS.includes(".arrowheadPath, .marker"), "Mermaid themeCSS defines hairline strokes, 8px corners, dashed subgraphs, and tuned arrowheads");
  assert.ok(lightCfg.themeCSS.includes("font-weight: 500; font-size: 14px;") && !lightCfg.themeCSS.includes("font-weight: 450") && !lightCfg.themeCSS.includes("!important") && !darkCfg.themeCSS.includes("!important"), "Mermaid themeCSS uses low-specificity :where() without !important so author classDef status nodes are preserved");

  // Responsive vector sizing floor: never crush wide Mermaid or text-bearing SVG into tiny blurry ants
  {
    const wideMmd = makeEl("svg");
    wideMmd.setAttribute("viewBox", "0 0 960 60");
    const mMetrics = R.computeResponsiveSvgMetrics(wideMmd, "mermaid");
    assert.equal(mMetrics.natW, 960);
    assert.ok(mMetrics.minW >= 890 && mMetrics.minW <= 960, "wide Mermaid enforces >=0.93 readable scale floor (>=13px effective glyphs): " + mMetrics.minW);
    R.applyResponsiveSvgSizing(wideMmd, "mermaid");
    assert.equal(wideMmd.dataset.rvNatW, "960");
    assert.equal(wideMmd.dataset.rvMinW, String(mMetrics.minW));
    assert.ok(wideMmd.style.width.startsWith("clamp(") && wideMmd.style.maxWidth === "none", "wide Mermaid uses clamp(minW, 100%, natW) without max-width:100% crush");

    const textSvgRes = R.sanitizeSvgElement('<svg viewBox="0 0 420 92"><text x="0" y="16" font-size="11" fill="currentColor">v0.5.0</text></svg>');
    const sMetrics = R.computeResponsiveSvgMetrics(textSvgRes.node, "svg");
    assert.equal(sMetrics.natW, 420);
    assert.ok(sMetrics.minW >= 395 && sMetrics.minW <= 420, "11px text SVG keeps >=10.5px readable width floor: " + sMetrics.minW);

    const iconSvgRes = R.sanitizeSvgElement('<svg viewBox="0 0 500 120"><rect width="500" height="120" fill="currentColor"/></svg>');
    const iMetrics = R.computeResponsiveSvgMetrics(iconSvgRes.node, "svg");
    assert.equal(iMetrics.natW, 500);
    assert.equal(iMetrics.minW, 0, "pure shape SVG without text scales freely down to container width");
  }

  // Mock global mermaid to test valid render, cache reuse, theme re-render, and silent syntax-error fallback
  let renderCalls = 0;
  let lastInitDark = null;
  ctx.mermaid = {
    initialize(cfg) { lastInitDark = !!cfg.themeVariables.darkMode; },
    async parse(code) { return !code.includes("BROKEN_SYNTAX"); },
    async render(id, code) {
      renderCalls++;
      return { svg: '<svg viewBox="0 0 200 80" data-theme="' + (lastInitDark ? "dark" : "light") + '"><text>' + code.slice(0, 12) + "</text></svg>" };
    },
  };

  function makeMermaidCardDom(code, hash) {
    const card = makeEl("div");
    card.className = "rv-card rv-mermaid is-pending";
    card.setAttribute("data-rv-kind", "mermaid");
    card.setAttribute("data-rv-hash", hash);
    card.setAttribute("data-rv-mode", "diagram");
    const acts = makeEl("div"); acts.className = "rv-float-acts";
    const toggleBtn = makeEl("button"); toggleBtn.className = "rv-ico"; toggleBtn.setAttribute("data-rv-toggle", "source"); toggleBtn.title = "查看源码";
    const expBtn = makeEl("button"); expBtn.className = "rv-ico"; expBtn.setAttribute("data-rv-expand", "mermaid"); expBtn.hidden = true;
    acts.appendChild(toggleBtn); acts.appendChild(expBtn);
    const stage = makeEl("div"); stage.className = "rv-stage rv-mermaid-stage";
    const pre = makeEl("pre"); pre.className = "rv-source"; pre.hidden = true;
    const codeEl = makeEl("code"); codeEl.textContent = code;
    pre.appendChild(codeEl);
    card.appendChild(acts); card.appendChild(stage); card.appendChild(pre);
    bodyEl.appendChild(card);
    return { card, acts, stage, pre, toggleBtn, expBtn };
  }

  // Valid diagram
  const okCard = makeMermaidCardDom("graph TD\nA-->B", "hash-ok-1");
  R.renderMermaidCard(okCard.card);
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(renderCalls, 1, "first render calls mermaid.render once");
  assert.ok(okCard.card.classList.contains("is-ready"), "valid diagram marks card is-ready");
  assert.equal(okCard.expBtn.hidden, false, "expand button reveals after SVG renders");
  assert.ok(okCard.stage.innerHTML.includes('data-theme="light"'), "light theme SVG rendered");

  // Re-calling with same hash/theme must skip mermaid.render (zero flicker)
  R.renderMermaidCard(okCard.card);
  await new Promise((r) => setImmediate(r));
  assert.equal(renderCalls, 1, "same hash/theme must reuse existing SVG without re-rendering");

  // Source / diagram toggle
  R.setRichCardMode(okCard.card, "source");
  assert.equal(okCard.stage.hidden, true);
  assert.equal(okCard.pre.hidden, false);
  assert.equal(okCard.toggleBtn.getAttribute("aria-pressed"), "true");
  assert.equal(okCard.toggleBtn.title, "切回图表");
  R.setRichCardMode(okCard.card, "visual");
  assert.equal(okCard.stage.hidden, false);
  assert.equal(okCard.pre.hidden, true);
  assert.equal(okCard.toggleBtn.title, "查看源码");

  // Dark theme switch auto-rerenders ready cards
  docEl.dataset.theme = "dark";
  R.onRichVisualThemeChange();
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(renderCalls, 2, "theme change re-renders ready Mermaid card");
  assert.ok(okCard.stage.innerHTML.includes('data-theme="dark"'), "dark theme SVG rendered");

  // Switching back to light hits mermaidSvgCache with ZERO extra mermaid.render call!
  docEl.dataset.theme = "light";
  R.onRichVisualThemeChange();
  assert.equal(renderCalls, 2, "switching back to cached theme must hit cache with 0 render calls");
  assert.ok(okCard.stage.innerHTML.includes('data-theme="light"'), "cached light SVG restored instantly");

  // Invalid Mermaid syntax silently degrades to plain code block with 0 console errors
  const badCard = makeMermaidCardDom("BROKEN_SYNTAX @@@", "hash-bad-1");
  R.renderMermaidCard(badCard.card);
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.ok(badCard.card.classList.contains("is-fallback"), "syntax error degrades to .is-fallback");
  assert.equal(badCard.acts.hidden, true, "fallback hides floating action pill");
  assert.equal(badCard.stage.hidden, true, "fallback hides diagram stage");
  assert.equal(badCard.pre.hidden, false, "fallback shows raw code block");
  assert.equal(warnings.length, 0, "syntax error must produce zero console warnings/errors");

  // Mobile wide flowchart LR -> TD auto-adaptation (leaves compact LR & non-LR untouched, keeps source unmodified)
  assert.equal(R.rewriteMermaidLrToTd("flowchart LR\n  A --> B"), "flowchart TD\n  A --> B");
  assert.equal(R.rewriteMermaidLrToTd("%% comment\ngraph LR\n  A --> B"), "%% comment\ngraph TD\n  A --> B");
  assert.equal(R.rewriteMermaidLrToTd("sequenceDiagram\n  A->>B: hi"), null);
  assert.equal(R.rewriteMermaidLrToTd("flowchart TD\n  A --> B"), null);
  assert.equal(R.extractSvgViewBoxWidth('<svg viewBox="0 0 880.5 52"></svg>'), 880.5);

  const prevMermaid = ctx.mermaid;
  const renderedCodes = [];
  ctx.mermaid = {
    initialize() {},
    async parse() { return true; },
    async render(_id, code) {
      renderedCodes.push(code);
      if (code.includes("WIDE_CHAIN") && /flowchart\s+LR/i.test(code)) {
        return { svg: '<svg viewBox="0 0 900 54" data-dir="LR"><text>wide-lr</text></svg>' };
      }
      if (code.includes("WIDE_CHAIN") && /flowchart\s+TD/i.test(code)) {
        return { svg: '<svg viewBox="0 0 190 320" data-dir="TD"><text>wide-td</text></svg>' };
      }
      return { svg: '<svg viewBox="0 0 310 220" data-dir="LR"><text>compact-lr</text></svg>' };
    },
  };
  ctx.innerWidth = 390;
  const wideCard = makeMermaidCardDom("flowchart LR\n  A[WIDE_CHAIN] --> B --> C", "hash-wide-lr");
  wideCard.stage.clientWidth = 356;
  R.renderMermaidCard(wideCard.card);
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.ok(wideCard.stage.innerHTML.includes('data-dir="TD"'), "mobile wide flowchart LR adapts to vertical TD: " + wideCard.stage.innerHTML);
  assert.ok(wideCard.pre.querySelector("code").textContent.startsWith("flowchart LR"), "source code view preserves original LR syntax");

  const compactCard = makeMermaidCardDom("flowchart LR\n  A[COMPACT] --> B", "hash-compact-lr");
  compactCard.stage.clientWidth = 356;
  const callsBeforeCompact = renderedCodes.length;
  R.renderMermaidCard(compactCard.card);
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(renderedCodes.length - callsBeforeCompact, 1, "compact LR diagram fitting mobile width must NOT re-render as TD");
  assert.ok(compactCard.stage.innerHTML.includes('data-dir="LR"'), "compact LR stays LR on mobile");

  // Switching back to desktop re-renders wide LR as horizontal LR cleanly (separate cache key)
  ctx.innerWidth = 1440;
  R.onRichVisualViewportChange();
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.ok(wideCard.stage.innerHTML.includes('data-dir="LR"'), "desktop viewport keeps wide flowchart LR horizontal");
  ctx.mermaid = prevMermaid;
}

// 3. Inline HTML cards: both triggers, zero false positives, strict sandbox, safe postMessage height
async function testHtmlCards() {
  // 3a) Explicit --file report.html attachment triggers frameless inline sandbox card
  const attHtml = R.renderEntryArtifacts({ id: "e-html-1", role: "calico", text: "报告已生成", files: ["~/reports/weekly.html", "~/reports/data.csv"] }, "");
  assert.ok(attHtml.includes('data-rv-kind="html-file"'), "explicit .html attachment renders inline HTML card");
  assert.ok(attHtml.includes('class="rv-float-acts"') && !attHtml.includes('class="rv-html-head"'), "HTML attachment uses floating micro-actions without top header bar");
  assert.ok(attHtml.includes('class="rv-html-foot"') && attHtml.includes('<button type="button" class="snap-head" data-open-file="~/reports/weekly.html"'), "HTML attachment includes subtle bottom drawer trigger preserving snap-head contract");
  assert.ok(!attHtml.includes("HTML · ~/reports/weekly.html"), "HTML attachment must not display raw file path noise inline");
  assert.ok(attHtml.includes("weekly.html") && attHtml.includes("在抽屉打开"), "footer shows clean filename and drawer cue");
  assert.ok(attHtml.includes('data-rv-open-win="~/reports/weekly.html"'), "floating new-window icon carries target path");
  assert.ok(attHtml.includes("data.csv"), "companion non-HTML files remain chips");

  // Prose mention ONLY (not in e.files) must NOT auto-render inline iframe card
  const proseOnly = R.renderEntryArtifacts({ id: "e-html-2", role: "calico", text: "参考 ~/tmp/mention-only.html" }, "");
  assert.ok(proseOnly.includes("snap-card") && !proseOnly.includes('data-rv-kind="html-file"'), "prose-only HTML path must NOT auto-embed inline iframe");

  // 3b) Explicit html-card and html preview vs normal html
  const bt3 = "\x60\x60\x60";
  const cardFence1 = R.mdRender(bt3 + "html-card 指标卡\n<div>KPI 99.9%</div>\n" + bt3);
  assert.ok(cardFence1.includes('data-rv-kind="html-code"') && cardFence1.includes('data-rv-title="指标卡"'), "html-card fence emits inline HTML card with accessible title");
  assert.ok(cardFence1.includes('class="rv-float-acts"') && !cardFence1.includes('class="rv-bar"'), "html-card uses floating micro-actions without persistent top bar");
  assert.ok(cardFence1.includes('data-rv-toggle="source"') && cardFence1.includes('data-rv-open-code-win="1"'), "html-card includes floating source toggle & new window icon");

  const cardFence2 = R.mdRender(bt3 + "html preview\n<p>Preview</p>\n" + bt3);
  assert.ok(cardFence2.includes('data-rv-kind="html-code"'), "html preview fence emits inline HTML card");

  const normalHtml = R.mdRender(bt3 + "html\n<div class=\"box\">plain code</div>\n" + bt3);
  assert.ok(!normalHtml.includes('data-rv-kind="html-code"') && normalHtml.includes('<pre><code data-lang="html">'), "normal html fence must stay highlighted code block");

  // 3c) Mount HTML code card and verify strict sandbox attributes & safe postMessage height validation
  assert.ok(!R.HTML_SANDBOX_ATTR.includes("allow-same-origin"), "HTML_SANDBOX_ATTR must NEVER allow-same-origin");

  const card = makeEl("section");
  card.className = "rv-card rv-html-card is-pending";
  card.setAttribute("data-rv-kind", "html-code");
  card.setAttribute("data-rv-hash", "html-hash-1");
  card.setAttribute("data-rv-title", "Demo Card");
  const stage = makeEl("div"); stage.className = "rv-html-stage"; stage.setAttribute("data-rv-stage", "");
  const pre = makeEl("pre"); pre.className = "rv-source"; pre.hidden = true;
  const code = makeEl("code"); code.textContent = "<div>Hello KPI</div>";
  pre.appendChild(code);
  card.appendChild(stage); card.appendChild(pre);
  bodyEl.appendChild(card);

  await R.mountHtmlCard(card);
  const iframe = stage.querySelector("iframe");
  assert.ok(iframe, "mountHtmlCard must create iframe inside stage");
  assert.equal(iframe.getAttribute("sandbox"), R.HTML_SANDBOX_ATTR, "iframe must use HTML_SANDBOX_ATTR");
  assert.ok(!iframe.getAttribute("sandbox").includes("allow-same-origin"), "iframe sandbox must never include allow-same-origin");
  assert.equal(iframe.getAttribute("referrerpolicy"), "no-referrer", "iframe must enforce no-referrer");
  assert.ok(iframe.getAttribute("allow").includes("focus-without-user-activation 'none'"), "iframe must block focus stealing");
  assert.ok(typeof iframe.srcdoc === "string" && iframe.srcdoc.includes("Hello KPI"), "iframe uses srcdoc with fragment wrapped cleanly");

  // Re-mounting same hash must be a no-op (no duplicate iframe)
  await R.mountHtmlCard(card);
  assert.equal(stage.children.length, 1, "re-mounting same hash must preserve existing iframe");

  const [[frameId, rec]] = [...R.htmlCardFrames.entries()];
  // Spoofed source must be rejected
  R.handleRichCardMessage({ source: {}, origin: "null", data: { type: "calico:card-height", id: frameId, token: rec.token, height: 340 } });
  assert.equal(stage.style.height, "", "spoofed event.source must be rejected");
  // Wrong token must be rejected
  R.handleRichCardMessage({ source: iframe.contentWindow, origin: "null", data: { type: "calico:card-height", id: frameId, token: "wrong-token", height: 340 } });
  assert.equal(stage.style.height, "", "wrong token must be rejected");
  // Valid bridge message updates height clamped cleanly
  R.handleRichCardMessage({ source: iframe.contentWindow, origin: "null", data: { type: "calico:card-height", id: frameId, token: rec.token, height: 340 } });
  assert.equal(stage.style.height, "342px", "valid height message updates stage height");
  // Excessive height clamped to desktop max 460px
  R.handleRichCardMessage({ source: iframe.contentWindow, origin: "null", data: { type: "calico:card-height", id: frameId, token: rec.token, height: 9999 } });
  assert.equal(stage.style.height, "460px", "desktop height must clamp at 460px");
  // Mobile viewport clamps to 380px
  ctx.innerWidth = 390;
  R.handleRichCardMessage({ source: iframe.contentWindow, origin: "null", data: { type: "calico:card-height", id: frameId, token: rec.token, height: 9999 } });
  assert.equal(stage.style.height, "380px", "mobile height must clamp at 380px");
  ctx.innerWidth = 1440;
  // 3d) HTML theme passthrough (data-theme, color-scheme, --calico-* semantic vars) & live postMessage sync without iframe rebuild
  const fullDoc = '<!doctype html><html lang="zh-CN" data-theme="light"><head><style>body{background:#fafafa}</style></head><body><h1>Report</h1></body></html>';
  const injectedDark = R.buildSandboxedCardSrcdoc(fullDoc, { frameId: "f1", token: "t1", isFragment: false, isDark: true });
  assert.ok(/<html\b[^>]*\bdata-theme="dark"/i.test(injectedDark) && !/<html\b[^>]*\bdata-theme="light"/i.test(injectedDark), "full HTML doc updates/receives data-theme=dark");
  assert.ok(injectedDark.includes('name="color-scheme" content="dark"'), "full HTML doc receives color-scheme meta");
  assert.ok(
    injectedDark.includes("--calico-bg:#111113") &&
    injectedDark.includes("--calico-surface:#151518") &&
    injectedDark.includes("--calico-ink:#ededeb") &&
    injectedDark.includes("--calico-fg:#ededeb") &&
    injectedDark.includes("--calico-muted:#858580") &&
    injectedDark.includes("--calico-line:#26262b") &&
    injectedDark.includes("--calico-accent:#dcdcd9") &&
    injectedDark.includes("--calico-font:") &&
    injectedDark.includes("--calico-mono:"),
    "srcdoc injects all standard Calico semantic theme variables (--calico-bg/surface/ink/muted/line/accent/font/mono)"
  );
  assert.ok(injectedDark.includes(":where(body){background:transparent;color:var(--calico-ink);font-family:var(--calico-font);margin:0}"), "srcdoc provides zero-specificity body fallback without overriding author card styles");
  assert.ok(injectedDark.includes("body{background:#fafafa}"), "page original styles remain intact");
  assert.ok(injectedDark.indexOf('id="calico-theme-vars"') < injectedDark.indexOf("body{background:#fafafa}"), "injected theme vars precede author styles so author styles are not overridden");

  // Bare fragment html-card carries theme, transparent seamless canvas blend, & zero extra padding
  assert.ok(iframe.srcdoc.includes('data-theme="light"') && iframe.srcdoc.includes("--calico-bg:#ffffff") && iframe.srcdoc.includes("--calico-ink:#111111") && iframe.srcdoc.includes("--calico-font:") && iframe.srcdoc.includes("--calico-mono:"), "html-card fragment carries current light theme & full Calico vars");
  assert.ok(iframe.srcdoc.includes("margin:0;padding:0;background:transparent;color:var(--calico-ink);font-family:var(--calico-font)"), "html-card fragment blends seamlessly with transparent canvas and --calico-ink/--calico-font without gray shell or padding");
  assert.equal(iframe._getSrcdocWrites(), 1, "iframe srcdoc written exactly once on mount");

  // Drawer preview (.fv-html-sandbox) also receives live theme postMessage sync
  const drawerFrame = doc.createElement("iframe");
  drawerFrame.className = "fv-html-sandbox";
  bodyEl.appendChild(drawerFrame);

  // Mobile tap inside sandbox iframe toggles .is-acts-open via validated calico:card-tap message
  ctx.innerWidth = 390;
  R.handleRichCardMessage({ source: iframe.contentWindow, origin: "null", data: { type: "calico:card-tap", id: frameId, token: rec.token } });
  assert.equal(card.classList.contains("is-acts-open"), true, "mobile card-tap reveals floating micro-actions");
  R.handleRichCardMessage({ source: iframe.contentWindow, origin: "null", data: { type: "calico:card-tap", id: frameId, token: rec.token } });
  assert.equal(card.classList.contains("is-acts-open"), false, "second mobile card-tap hides floating micro-actions");
  ctx.innerWidth = 1440;

  // Switching Calico theme pushes postMessage({ type: "calico-theme", theme }) without rebuilding iframe or rewriting srcdoc!
  docEl.dataset.theme = "dark";
  R.onRichVisualThemeChange();
  assert.equal(stage.querySelector("iframe"), iframe, "theme switch must NEVER recreate mounted iframe");
  assert.equal(iframe._getSrcdocWrites(), 1, "theme switch must NEVER rewrite iframe.srcdoc");
  assert.equal(iframe.style.colorScheme, "dark", "iframe element colorScheme updates on dark switch");
  const lastMsgDark = iframe.contentWindow.posted[iframe.contentWindow.posted.length - 1];
  assert.equal(lastMsgDark?.msg?.type, "calico-theme", "dark switch posts type=calico-theme");
  assert.equal(lastMsgDark?.msg?.theme, "dark", "dark switch posts theme=dark");
  const drawerDark = drawerFrame.contentWindow.posted[drawerFrame.contentWindow.posted.length - 1];
  assert.equal(drawerDark?.msg?.type, "calico-theme", "drawer HTML preview also receives type=calico-theme");
  assert.equal(drawerDark?.msg?.theme, "dark", "drawer HTML preview switches to dark live");
  assert.equal(drawerFrame.style.colorScheme, "dark", "drawer HTML iframe updates colorScheme on dark switch");

  docEl.dataset.theme = "light";
  R.onRichVisualThemeChange();
  const lastMsgLight = iframe.contentWindow.posted[iframe.contentWindow.posted.length - 1];
  assert.equal(lastMsgLight?.msg?.type, "calico-theme", "light switch posts type=calico-theme");
  assert.equal(lastMsgLight?.msg?.theme, "light", "light switch posts theme=light");
  assert.equal(iframe._getSrcdocWrites(), 1, "switching back to light keeps srcdoc writes at 1");
  drawerFrame.remove();
}

// 4. Safe SVG direct rendering (svg fence) + strict whitelist XSS sanitization + CSS anti-bypass + ID isolation + pure-CSS motion + export vars
async function testSvgSafeDirectRender() {
  const bt3 = "\x60\x60\x60";
  const safeSvgMd = R.mdRender(bt3 + 'svg\n<svg width="120" height="40"><rect width="120" height="40" fill="currentColor"/></svg>\n' + bt3);
  assert.ok(safeSvgMd.includes('data-rv-kind="svg"') && safeSvgMd.includes('data-rv-toggle="source"') && safeSvgMd.includes('data-rv-expand="svg"') && safeSvgMd.includes('data-rv-anim-toggle'), "svg fence emits rv-svg card with hidden motion toggle, source toggle & lightbox button");
  assert.ok(!/data-rv-anim-toggle[^>]*aria-pressed/i.test(safeSvgMd), "motion toggle button must NOT set aria-pressed alongside dynamic Pause/Play label (WCAG 2.2.2)");

  // XSS & anti-bypass vector sanitization audit
  const xssSvg = [
    '<svg width="160" height="60" onload="alert(1)" onclick="steal()">',
    '  <defs><linearGradient id="g1"><stop offset="0%" stop-color="#111"/></linearGradient><filter id="f1"><feImage href="https://evil.example/f.png"/><feGaussianBlur stdDeviation="2"/></filter></defs>',
    '  <style>@import url(https://evil.example/x.css); \\40import url(https://evil.example/esc.css); @font-face { font-family: evil; src: url(https://evil.example/f.woff); } body { display: none !important; } html { fill: red; } :root { --bg: red; } [data-theme="dark"] .a { fill: red; } .a { fill: url(#g1); stroke: u/**/rl(https://evil.example/c.png); clip-path: \\75rl(https://evil.example/h.png); mask: u\\2f\\2a c\\2a\\2frl(data:text/html,1); position: fixed; z-index: 9999; background: url(https://evil.example/t.png); animation: spin 1s linear infinite; }</style>',
    '  <script>alert("xss")</script>',
    '  <foreignObject width="100" height="50"><body xmlns="http://www.w3.org/1999/xhtml"><img src="x" onerror="alert(2)"/></body></foreignObject>',
    '  <g xmlns="http://www.w3.org/1999/xhtml"><a href="javascript:alert(9)">xhtml-g</a></g>',
    '  <x:rect xmlns:x="http://www.w3.org/1999/xhtml" width="10" height="10"/>',
    '  <iframe src="https://evil.example"></iframe>',
    '  <object data="javascript:alert(3)"></object>',
    '  <embed src="data:text/html,evil"/>',
    '  <a href="java&#x09;script:alert(4)" xlink:href="javascript:alert(5)"><rect width="40" height="20" onmouseover="alert(6)" fill="url(#g1)"/></a>',
    '  <a href="https://example.com/docs"><rect width="20" height="10"/></a>',
    '  <image href="data:image/svg+xml;base64,PHN2Zz4=" xlink:href="https://evil.example/track.png" width="10" height="10"/>',
    '  <use href="#g1" xlink:href="https://evil.example/sprite.svg#a"/>',
    '  <set attributeName="href" to="javascript:alert(7)"/>',
    '  <animate attributeName="href" to="javascript:alert(10)" dur="1s"/>',
    '  <animate attributeName="opacity" begin="accessKey(a)" from="1" to="0" dur="1s"/>',
    '  <circle cx="80" cy="30" r="18" stroke="currentColor" fill="none" onerror="alert(8)" style="position:fixed;fill:u/**/rl(https://evil.example/s)"/>',
    '</svg>',
  ].join("\n");

  const sanitized = R.sanitizeSvgElement(xssSvg);
  assert.ok(sanitized && sanitized.node, "valid svg root with dangerous children sanitizes cleanly");
  const scope = sanitized.scopeId;
  assert.ok(/^s_[0-9a-f]{8}$/.test(scope), "sanitized SVG receives s_<hash8> scope id: " + scope);
  const out = sanitized.node.outerHTML;
  assert.ok(!/<script\b/i.test(out), "must strip <script>: " + out);
  assert.ok(!/<foreignObject\b/i.test(out), "must strip <foreignObject>: " + out);
  assert.ok(!/<iframe\b/i.test(out), "must strip <iframe>: " + out);
  assert.ok(!/<object\b/i.test(out), "must strip <object>: " + out);
  assert.ok(!/<embed\b/i.test(out), "must strip <embed>: " + out);
  assert.ok(!/<image\b/i.test(out), "must strip <image>: " + out);
  assert.ok(!/<feImage\b/i.test(out), "must strip <feImage>: " + out);
  assert.ok(!/<set\b/i.test(out), "must strip SMIL <set>: " + out);
  assert.ok(!/<animate\b/i.test(out), "must strip unsafe SMIL <animate> (href / accessKey): " + out);
  assert.ok(!out.includes("xhtml-g") && !out.includes("x:rect"), "must strip non-SVG namespace nodes: " + out);
  assert.ok(!/\bon[a-z]+\s*=/i.test(out), "must strip ALL on* event attributes: " + out);
  assert.ok(!/javascript:|data:|@import|@font-face|evil\.example|position:|z-index:|body\s*\{|html\s*\{|:root|\[data-theme|animation:\s*spin/i.test(out), "must strip external URLs, comment/hex bypasses, host selectors, layout props & host keyframes: " + out);
  assert.ok(out.includes('xmlns="http://www.w3.org/2000/svg"') && out.includes('data-svg-scope="' + scope + '"'), "must stamp SVG XML namespace and data-svg-scope: " + out);
  const scopedG1 = scope + "_g1";
  assert.ok(out.includes('id="' + scopedG1 + '"') && out.includes('href="#' + scopedG1 + '"') && out.includes("url(#" + scopedG1 + ")"), "must scope internal id and all #fragment refs consistently: " + out);
  assert.ok(out.includes('[data-svg-scope="' + scope + '"] .a{fill:url(#' + scopedG1 + ')}'), "must prefix allowed CSS selector with [data-svg-scope] and keep only safe scoped declarations: " + out);
  assert.ok(out.includes('href="https://example.com/docs"') && out.includes('target="_blank"') && out.includes('rel="noopener noreferrer"'), "safe https <a> link kept with target=_blank rel=noopener noreferrer: " + out);
  assert.ok(out.includes('viewBox="0 0 160 60"') && out.includes("<circle") && out.includes("<fegaussianblur"), "must synthesize viewBox and keep safe SVG shapes/filters: " + out);
  assert.equal(sanitized.lightCanvas, false, "SVG using currentColor adapts directly without forced light paper box");
  assert.equal(sanitized.animated, false, "static SVG with blocked host-keyframe animation is NOT marked animated");

  // Dual-SVG same-ID & same-@keyframes collision isolation + pure-CSS motion + reflow-keyframe stripping
  const animSvgA = [
    '<svg viewBox="0 0 240 80">',
    '  <defs><marker id="arr" viewBox="0 0 10 10"><path d="M0 0 L10 5 L0 10 z" fill="var(--calico-ok)"/></marker></defs>',
    '  <style>',
    '    @keyframes flow { from { stroke-dashoffset: 24; width: 100px; font-size: 20px; } to { stroke-dashoffset: 0; height: 50px; } }',
    '    @media (prefers-reduced-motion: no-preference) { .line { animation: flow 2.2s linear infinite; } }',
    '  </style>',
    '  <path class="line" d="M10 40 L220 40" stroke="var(--calico-ok)" stroke-dasharray="4 8" marker-end="url(#arr)"/>',
    '</svg>',
  ].join("\n");
  const animSvgB = animSvgA.replace("L220 40", "L230 40");
  const resA = R.sanitizeSvgElement(animSvgA);
  const resB = R.sanitizeSvgElement(animSvgB);
  assert.ok(resA && resB && resA.scopeId !== resB.scopeId, "distinct SVGs get distinct scope IDs");
  assert.equal(resA.animated, true, "pure-CSS @keyframes SVG is marked animated");
  assert.equal(resA.lightCanvas, false, "--calico-* SVG skips forced light canvas");
  const outA = resA.node.outerHTML;
  const outB = resB.node.outerHTML;
  assert.ok(outA.includes('id="' + resA.scopeId + '_arr"') && outA.includes('marker-end="url(#' + resA.scopeId + '_arr)"'), "SVG A scopes marker id and url(#arr)");
  assert.ok(outB.includes('id="' + resB.scopeId + '_arr"') && !outB.includes(resA.scopeId + '_arr'), "SVG B isolates marker id from SVG A");
  assert.ok(outA.includes("@keyframes " + resA.scopeId + "_flow{") && outA.includes("animation:" + resA.scopeId + "_flow 2.2s linear infinite"), "SVG A scopes @keyframes name and animation shorthand");
  assert.ok(outA.includes("@media (prefers-reduced-motion:no-preference)") && outA.includes('[data-svg-scope="' + resA.scopeId + '"] .line'), "SVG A preserves safe reduced-motion media query with scoped selector");
  assert.ok(!/width:|height:|font-size:/.test(outA), "disallowed layout-reflow properties stripped from @keyframes: " + outA);

  // Safe SMIL subset retained & marks animated
  const smilSvg = '<svg viewBox="0 0 120 40"><path d="M0 20 L120 20" stroke="var(--calico-ink)" stroke-dasharray="6 6"><animate attributeName="stroke-dashoffset" from="12" to="0" dur="2s" repeatCount="indefinite"/></path></svg>';
  const smilRes = R.sanitizeSvgElement(smilSvg);
  assert.ok(smilRes && smilRes.animated === true && smilRes.hasSmil === true && smilRes.node.outerHTML.includes("<animate"), "safe SMIL stroke-dashoffset animate preserved and marked animated");

  // Export serializer inlines active --calico-* computed vars without duplicating style attribute
  docEl.dataset.theme = "dark";
  const exportedDark = R.serializeSvgForExport('<svg viewBox="0 0 100 40" style="width:100%"><rect fill="var(--calico-surface)" stroke="var(--calico-line-2)"/></svg>');
  assert.ok(exportedDark.includes('xmlns="http://www.w3.org/2000/svg"') && exportedDark.includes("--calico-bg:#111113") && exportedDark.includes("--calico-surface:#151518") && exportedDark.includes("width:100%"), "export inlines dark --calico-* vars into existing style attr: " + exportedDark);
  assert.equal((exportedDark.match(/\bstyle="/g) || []).length, 1, "export must not emit duplicate style attributes");
  docEl.dataset.theme = "light";
  const exportedLight = R.serializeSvgForExport('<svg viewBox="0 0 100 40"><rect fill="var(--calico-surface)"/></svg>');
  assert.ok(exportedLight.includes("--calico-bg:#ffffff") && exportedLight.includes("--calico-surface:#f7f7f6"), "export inlines light --calico-* vars: " + exportedLight);

  // Hardcoded dark-ink SVG without dark background triggers lightCanvas readability safeguard
  const darkInk = R.sanitizeSvgElement('<svg viewBox="0 0 100 40"><path d="M0 20 L100 20" stroke="#111111" fill="none"/></svg>');
  assert.ok(darkInk && darkInk.lightCanvas === true, "dark-ink-only SVG enables lightCanvas for dark-mode legibility");

  // Regression: CSS custom properties (--*) and @media (prefers-color-scheme: dark) must survive sanitization
  const varThemeSvg = [
    '<svg viewBox="0 0 240 80">',
    '  <style>',
    '    svg { --bg: var(--calico-bg, #faf9f6); --ink: var(--calico-ink, #1c212b); --lineColor_2: #333; }',
    '    @media (prefers-color-scheme: dark) { svg { --bg: #111113; --ink: #ededeb; } }',
    '    .bg { fill: var(--bg); } .lbl { fill: var(--ink); }',
    '  </style>',
    '  <rect class="bg" width="240" height="80"/>',
    '  <text class="lbl" x="12" y="40">Dark Mode</text>',
    '</svg>',
  ].join("\n");
  const varRes = R.sanitizeSvgElement(varThemeSvg);
  assert.ok(varRes && varRes.node, "var-based dark-mode SVG sanitizes cleanly");
  const varOut = varRes.node.outerHTML;
  assert.ok(varOut.includes("--bg:var(--calico-bg, #faf9f6)"), "custom --bg var with --calico-bg fallback preserved: " + varOut);
  assert.ok(varOut.includes("--ink:var(--calico-ink, #1c212b)"), "custom --ink var with --calico-ink fallback preserved: " + varOut);
  assert.ok(varOut.includes("--lineColor_2:#333"), "a custom property keeps its name as written: " + varOut);
  assert.ok(varOut.includes("@media (prefers-color-scheme:dark)") && varOut.includes("--bg:#111113") && varOut.includes("--ink:#ededeb"), "@media (prefers-color-scheme: dark) custom var overrides preserved: " + varOut);
  assert.equal(varRes.lightCanvas, false, "adaptive custom-var SVG must NOT trigger lightCanvas");

  // Regression: malicious values inside CSS custom properties must still be strictly stripped
  const evilVarSvg = [
    '<svg viewBox="0 0 120 40">',
    '  <style>',
    '    svg { --ok: #15803d; --u: url(https://evil.example/x.png); --j: javascript:alert(1); --e: expression(alert(2)); --Esc: \\5c 75rl(//evil.example/x.png); }',
    '    .box { fill: var(--ok); }',
    '  </style>',
    '  <rect class="box" width="120" height="40"/>',
    '</svg>',
  ].join("\n");
  const evilVarRes = R.sanitizeSvgElement(evilVarSvg);
  assert.ok(evilVarRes && evilVarRes.node, "evil-var SVG still sanitizes safely");
  const evilVarOut = evilVarRes.node.outerHTML;
  assert.ok(evilVarOut.includes("--ok:#15803d"), "safe custom var value preserved");
  assert.ok(!/https:|javascript:|expression\(|--u:|--j:|--e:|url\(|\\/i.test(evilVarOut), "malicious custom var values strictly stripped: " + evilVarOut);

  // Non-<svg> root & malformed XML must return null and silently fall back to plain code block
  assert.equal(R.sanitizeSvgElement("<div>not svg</div>"), null, "non-svg root rejected");
  assert.equal(R.sanitizeSvgElement("<svg><rect></svg>"), null, "malformed XML rejected");

  function makeSvgCardDom(code, hash) {
    const card = makeEl("div");
    card.className = "rv-card rv-svg is-pending";
    card.setAttribute("data-rv-kind", "svg");
    card.setAttribute("data-rv-hash", hash);
    card.setAttribute("data-rv-mode", "diagram");
    const acts = makeEl("div"); acts.className = "rv-float-acts";
    const animBtn = makeEl("button"); animBtn.className = "rv-ico"; animBtn.setAttribute("data-rv-anim-toggle", ""); animBtn.hidden = true;
    const icoPause = makeEl("svg"); icoPause.className = "ico-pause";
    const icoPlay = makeEl("svg"); icoPlay.className = "ico-play"; icoPlay.hidden = true;
    animBtn.appendChild(icoPause); animBtn.appendChild(icoPlay);
    const toggleBtn = makeEl("button"); toggleBtn.className = "rv-ico"; toggleBtn.setAttribute("data-rv-toggle", "source"); toggleBtn.title = "查看源码";
    const expBtn = makeEl("button"); expBtn.className = "rv-ico"; expBtn.setAttribute("data-rv-expand", "svg"); expBtn.hidden = true;
    acts.appendChild(animBtn); acts.appendChild(toggleBtn); acts.appendChild(expBtn);
    const stage = makeEl("div"); stage.className = "rv-stage rv-svg-stage";
    const pre = makeEl("pre"); pre.className = "rv-source"; pre.hidden = true;
    const codeEl = makeEl("code"); codeEl.textContent = code;
    pre.appendChild(codeEl);
    card.appendChild(acts); card.appendChild(stage); card.appendChild(pre);
    bodyEl.appendChild(card);
    return { card, acts, stage, pre, animBtn, icoPause, icoPlay, toggleBtn, expBtn };
  }

  // Static SVG keeps motion toggle hidden
  const okSvgCard = makeSvgCardDom('<svg viewBox="0 0 80 30"><rect width="80" height="30" fill="currentColor"/></svg>', "svg-ok-1");
  R.renderSvgCard(okSvgCard.card);
  assert.ok(okSvgCard.card.classList.contains("is-ready"), "valid svg card renders ready");
  assert.equal(okSvgCard.expBtn.hidden, false, "svg expand button enabled after render");
  assert.equal(okSvgCard.animBtn.hidden, true, "static SVG keeps motion pause button hidden");
  assert.equal(okSvgCard.card.dataset.rvAnimated, undefined, "static SVG omits data-rv-animated");
  assert.ok(okSvgCard.stage.querySelector("svg"), "sanitized svg element mounted directly via DOM node");

  // Responsive vector sizing: landscape diagram expands past 560px viewBox for wide/iPad columns while portrait diagram caps height
  const wideColSvgCard = makeSvgCardDom('<svg viewBox="0 0 560 280"><rect width="560" height="280" fill="none" stroke="currentColor"/><text x="20" y="40" font-size="14">Flow</text></svg>', "svg-wide-col");
  R.renderSvgCard(wideColSvgCard.card);
  const wideSvgEl = wideColSvgCard.stage.querySelector("svg");
  assert.equal(wideSvgEl.dataset.rvNatW, "560", "records viewBox natural width");
  assert.equal(wideSvgEl.dataset.rvMaxW, "1120", "landscape 560x280 SVG unlocks fluid width up to 1120px instead of locking at 560px");
  assert.ok(String(wideSvgEl.style.width).includes("1120px") && !String(wideSvgEl.style.width).endsWith("560px)"), "inline width must not cap 560x280 SVG at 560px: " + wideSvgEl.style.width);

  const tallSvgCard = makeSvgCardDom('<svg viewBox="0 0 320 640"><rect width="320" height="640" fill="none" stroke="currentColor"/></svg>', "svg-tall-cap");
  R.renderSvgCard(tallSvgCard.card);
  const tallSvgEl = tallSvgCard.stage.querySelector("svg");
  assert.equal(tallSvgEl.dataset.rvMaxW, "280", "portrait 320x640 SVG caps width at 280px (<=560px tall)");
  assert.equal(tallSvgEl.style.width, "min(100%, 280px)", "portrait SVG uses min(100%, 280px) so it centers cleanly without vertical sprawl");
  R.setRichCardMode(okSvgCard.card, "source");
  assert.equal(okSvgCard.stage.hidden, true);
  assert.equal(okSvgCard.pre.hidden, false);
  assert.equal(okSvgCard.toggleBtn.title, "切回图表");
  R.setRichCardMode(okSvgCard.card, "visual");
  assert.equal(okSvgCard.stage.hidden, false);
  assert.equal(okSvgCard.pre.hidden, true);

  // Animated SVG reveals pause button and toggles pause/play state cleanly
  const animSvgCard = makeSvgCardDom(animSvgA, "svg-anim-1");
  R.renderSvgCard(animSvgCard.card);
  assert.equal(animSvgCard.card.dataset.rvAnimated, "1", "animated SVG sets data-rv-animated=1");
  assert.equal(animSvgCard.animBtn.hidden, false, "animated SVG reveals motion pause micro-button");
  assert.equal(animSvgCard.animBtn.getAttribute("aria-label"), "暂停动效");
  assert.equal(animSvgCard.animBtn.getAttribute("aria-pressed"), null, "pause button must not set aria-pressed");
  animSvgCard.card.classList.add("is-anim-paused");
  R.syncSvgAnimState(animSvgCard.card);
  assert.equal(animSvgCard.animBtn.getAttribute("aria-label"), "播放动效");
  assert.equal(animSvgCard.icoPause.hidden, true);
  assert.equal(animSvgCard.icoPlay.hidden, false);
  assert.equal(animSvgCard.stage.querySelector("svg")._animPaused, true, "pausing calls svg.pauseAnimations()");
  animSvgCard.card.classList.remove("is-anim-paused");
  R.syncSvgAnimState(animSvgCard.card);
  assert.equal(animSvgCard.animBtn.getAttribute("aria-label"), "暂停动效");
  assert.equal(animSvgCard.icoPause.hidden, false);
  assert.equal(animSvgCard.icoPlay.hidden, true);
  assert.equal(animSvgCard.stage.querySelector("svg")._animPaused, false, "resuming calls svg.unpauseAnimations()");

  // Adaptive custom-var SVG card does NOT set .is-light-canvas or data-rv-light-canvas="1"
  const varThemeCard = makeSvgCardDom(varThemeSvg, "svg-var-dark-1");
  R.renderSvgCard(varThemeCard.card);
  assert.ok(varThemeCard.card.classList.contains("is-ready"), "adaptive var SVG card renders ready");
  assert.equal(varThemeCard.stage.classList.contains("is-light-canvas"), false, "adaptive var SVG stage must NOT get .is-light-canvas");
  assert.equal(varThemeCard.card.getAttribute("data-rv-light-canvas"), null, "adaptive var SVG card must NOT get data-rv-light-canvas");

  const badSvgCard = makeSvgCardDom("<div>not an svg</div>", "svg-bad-1");
  R.renderSvgCard(badSvgCard.card);
  assert.ok(badSvgCard.card.classList.contains("is-fallback"), "invalid svg silently degrades to .is-fallback");
  assert.equal(badSvgCard.acts.hidden, true);
  assert.equal(badSvgCard.stage.hidden, true);
  assert.equal(badSvgCard.pre.hidden, false);
}

// 5. Anti-flicker: SSE append reuses historical message DOM nodes untouched
async function testSseNoFlicker() {
  R.setView("calico");
  const scroller = makeEl("div");
  scroller.scrollHeight = 800;
  scroller.clientHeight = 800;
  scroller.scrollTop = 0;
  const box = getById("super-thread");
  scroller.appendChild(box);
  const now = Date.now();
  const bt3 = "\x60\x60\x60";
  const e1 = { id: "e1", role: "calico", text: bt3 + "mermaid\ngraph LR\nA-->B\n" + bt3, at: new Date(now - 60000).toISOString() };
  R.setSup({ router: { status: "idle", alive: true }, entries: [e1], workers: [] });
  R.renderSuper({ force: true });
  const firstSay = box.children.find((c) => c.classList.contains("say"));
  assert.ok(firstSay, "initial Calico message rendered");

  // Append a new SSE entry -> historical node MUST remain the exact same object reference!
  const e2 = { id: "e2", role: "calico", text: "新到达的 SSE 消息", at: new Date(now).toISOString() };
  R.setSup({ router: { status: "idle", alive: true }, entries: [e1, e2], workers: [] });
  R.renderSuper();
  const afterSay = box.children.find((c) => c._calicoKey === "e1");
  assert.strictEqual(afterSay, firstSay, "SSE append must preserve exact historical DOM node (zero Mermaid/SVG/iframe flicker)");
  assert.ok(box._calicoPatchStats.lastReused >= 1, "patchSuperThread must report reused historical nodes");
}

// 6. Default soft-wrap code blocks suppress false-positive codeRO scroll shadows on desktop & mobile
function testDefaultWrappedCodeNoFalseScrollShadows() {
  ctx.innerWidth = 1440;
  const host = makeEl("div");
  const wrapBlock = makeEl("div");
  wrapBlock.className = "md-code is-scrollable can-scroll-l can-scroll-r";
  wrapBlock.setAttribute("data-code-block", "");
  const wrapBody = makeEl("div"); wrapBody.className = "md-code-body";
  const wrapPre = makeEl("pre"); wrapPre.scrollWidth = 1200; wrapPre.clientWidth = 600; wrapPre.scrollLeft = 24;
  wrapBody.appendChild(wrapPre);
  wrapBlock.appendChild(wrapBody);
  host.appendChild(wrapBlock);

  assert.equal(R.isWrappedCodeBlock(wrapBlock), true, "default .md-code block is soft-wrapped");
  R.hydrateCodeBlocks(host);
  assert.equal(wrapBlock.classList.contains("is-scrollable"), false, "hydrateCodeBlocks clears stale is-scrollable on default soft-wrapped block");
  assert.equal(wrapBlock.classList.contains("can-scroll-l"), false, "hydrateCodeBlocks clears stale can-scroll-l on default soft-wrapped block");
  assert.equal(wrapBlock.classList.contains("can-scroll-r"), false, "hydrateCodeBlocks clears stale can-scroll-r on default soft-wrapped block");
  R.syncCodeBlocksBatch([wrapBlock]);
  assert.equal(wrapBlock.classList.contains("is-scrollable"), false, "syncCodeBlocksBatch never marks default soft-wrapped code block scrollable");
  assert.equal(wrapBlock.classList.contains("can-scroll-r"), false, "syncCodeBlocksBatch never adds right scroll shadow on soft-wrapped code block");

  const nowrapBlock = makeEl("div");
  nowrapBlock.className = "md-code is-nowrap";
  nowrapBlock.setAttribute("data-code-block", "");
  const nwBody = makeEl("div"); nwBody.className = "md-code-body";
  const nwPre = makeEl("pre"); nwPre.scrollWidth = 1200; nwPre.clientWidth = 600; nwPre.scrollLeft = 0;
  nwBody.appendChild(nwPre);
  nowrapBlock.appendChild(nwBody);
  assert.equal(R.isWrappedCodeBlock(nowrapBlock), false, "explicit .is-nowrap opts out of default soft-wrap");
  R.syncCodeBlocksBatch([nowrapBlock]);
  assert.equal(nowrapBlock.classList.contains("is-scrollable"), true, "explicit .is-nowrap still detects horizontal scroll");
  assert.equal(nowrapBlock.classList.contains("can-scroll-r"), true, "explicit .is-nowrap shows right shadow when overflowed");
}

(async () => {
  await testMermaidLifecycle();
  await testHtmlCards();
  await testSvgSafeDirectRender();
  await testSseNoFlicker();
  testDefaultWrappedCodeNoFalseScrollShadows();
  console.log("ALL_RICH_VISUALS_TESTS_PASSED");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("rich visuals JS test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_RICH_VISUALS_TESTS_PASSED") {
		t.Fatalf("unexpected test output:\n%s", string(out))
	}
}
