package calico

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestWebPasteHyperlinkAndUserBubbleLinks(t *testing.T) {
	t.Parallel()
	requireNode(t)
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve test path")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const repoRoot = process.argv[1];
const webBundle = require(path.resolve(repoRoot, "scripts/web-bundle.cjs"));
const webAppSrc = webBundle.readWebAppJS(repoRoot);
const webThreadSrc = webBundle.readWebAppThreadJS(repoRoot);

function decodeHtmlEntities(s) {
  return String(s || "").replace(/&(#x[0-9a-f]+|#\d+|amp|lt|gt|quot|#39|apos|nbsp);/gi, (m, ent) => {
    const low = ent.toLowerCase();
    if (low === "amp") return "&";
    if (low === "lt") return "<";
    if (low === "gt") return ">";
    if (low === "quot") return '"';
    if (low === "#39" || low === "apos") return "'";
    if (low === "nbsp") return "\u00A0";
    if (low.startsWith("#x")) {
      const cp = parseInt(low.slice(2), 16);
      return Number.isFinite(cp) ? String.fromCodePoint(cp) : m;
    }
    if (low.startsWith("#")) {
      const cp = parseInt(low.slice(1), 10);
      return Number.isFinite(cp) ? String.fromCodePoint(cp) : m;
    }
    return m;
  });
}

// Lightweight HTML DOM parser for DOMParser.parseFromString(html, "text/html") in Node VM tests.
class MiniHtmlDOMParser {
  parseFromString(html, mimeType) {
    assert.equal(mimeType, "text/html");
    const VOID_TAGS = new Set(["IMG", "BR", "HR", "META", "LINK", "INPUT", "AREA", "BASE", "COL", "EMBED", "PARAM", "SOURCE", "TRACK", "WBR"]);
    const RAW_TAGS = new Set(["SCRIPT", "STYLE"]);
    const makeNode = (nodeType, extra = {}) => ({
      nodeType,
      parentNode: null,
      childNodes: [],
      ...extra,
      appendChild(child) {
        child.parentNode = this;
        this.childNodes.push(child);
        return child;
      },
    });
    const makeElem = (tag, attrs) => {
      const map = new Map();
      for (const [k, v] of attrs) map.set(k.toLowerCase(), v);
      return makeNode(1, {
        tagName: tag.toUpperCase(),
        localName: tag.toLowerCase(),
        getAttribute(k) {
          const low = String(k || "").toLowerCase();
          return map.has(low) ? map.get(low) : null;
        },
        hasAttribute(k) {
          return map.has(String(k || "").toLowerCase());
        },
      });
    };

    const root = makeElem("BODY", []);
    const stack = [root];
    const src = String(html || "");
    const n = src.length;
    let i = 0;

    const parseAttrs = (attrSrc) => {
      const out = [];
      const re = /([^\s"'<>\/=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>\x60]+)))?/g;
      let m;
      while ((m = re.exec(attrSrc))) {
        const val = m[2] !== undefined ? m[2] : m[3] !== undefined ? m[3] : m[4] !== undefined ? m[4] : "";
        out.push([m[1], decodeHtmlEntities(val)]);
      }
      return out;
    };

    while (i < n) {
      if (src.startsWith("<!--", i)) {
        const end = src.indexOf("-->", i + 4);
        const commentEnd = end < 0 ? n : end;
        stack[stack.length - 1].appendChild(makeNode(8, { nodeValue: src.slice(i + 4, commentEnd) }));
        i = end < 0 ? n : end + 3;
        continue;
      }
      if (src[i] === "<") {
        const closeMatch = src.slice(i).match(/^<\/([a-zA-Z][a-zA-Z0-9:-]*)\s*>/);
        if (closeMatch) {
          const closeTag = closeMatch[1].toUpperCase();
          for (let j = stack.length - 1; j > 0; j--) {
            if (stack[j].tagName === closeTag) {
              stack.length = j;
              break;
            }
          }
          i += closeMatch[0].length;
          continue;
        }
        const openMatch = src.slice(i).match(/^<([a-zA-Z][a-zA-Z0-9:-]*)((?:\s+[^<>]*?)?)\s*(\/?)>/);
        if (openMatch) {
          const tag = openMatch[1].toUpperCase();
          const attrs = parseAttrs(openMatch[2] || "");
          const selfClose = openMatch[3] === "/" || VOID_TAGS.has(tag);
          const el = makeElem(tag, attrs);
          stack[stack.length - 1].appendChild(el);
          i += openMatch[0].length;
          if (!selfClose) {
            if (RAW_TAGS.has(tag)) {
              const closeRe = new RegExp("</" + tag + "\\s*>", "i");
              const mClose = closeRe.exec(src.slice(i));
              const rawEnd = mClose ? i + mClose.index : n;
              if (rawEnd > i) el.appendChild(makeNode(3, { nodeValue: src.slice(i, rawEnd) }));
              i = mClose ? rawEnd + mClose[0].length : n;
            } else {
              stack.push(el);
            }
          }
          continue;
        }
      }
      let nextLt = src.indexOf("<", i + 1);
      if (nextLt < 0) nextLt = n;
      const textVal = decodeHtmlEntities(src.slice(i, nextLt));
      if (textVal) stack[stack.length - 1].appendChild(makeNode(3, { nodeValue: textVal }));
      i = nextLt;
    }

    const findBody = (node) => {
      for (const c of node.childNodes || []) {
        if (c.nodeType === 1 && c.tagName === "BODY") return c;
        const found = findBody(c);
        if (found) return found;
      }
      return null;
    };
    const body = findBody(root) || root;
    return { body };
  }
}

function makeClassList() {
  const s = new Set();
  return {
    add: (...xs) => xs.forEach((x) => s.add(x)),
    remove: (...xs) => xs.forEach((x) => s.delete(x)),
    toggle: (x, f) => (f === undefined ? (s.has(x) ? (s.delete(x), false) : (s.add(x), true)) : (f ? s.add(x) : s.delete(x), !!f)),
    contains: (x) => s.has(x),
  };
}

function runSuite(label, appSrc) {
  const docListeners = new Map();
  let activeEl = null;
  let execCommandHandler = null;

  function makeEl(id = "") {
    const listeners = new Map();
    const captureListeners = new Map();
    const attrs = new Map();
    const children = [];
    const el = {
      id,
      tagName: id.toUpperCase(),
      value: "",
      selectionStart: 0,
      selectionEnd: 0,
      readOnly: false,
      disabled: false,
      textContent: "",
      innerHTML: "",
      hidden: false,
      style: { setProperty() {}, removeProperty() {} },
      dataset: {},
      className: "",
      classList: makeClassList(),
      options: [],
      selectedOptions: [],
      parentElement: null,
      children,
      _qs: {},
      _qsa: {},
      _rangeCalls: [],
      _dispatchedEvents: [],
      get firstElementChild() { return children[0] || null; },
      addEventListener(type, fn, opts) {
        const isCap = typeof opts === "boolean" ? opts : !!opts?.capture;
        const m = isCap ? captureListeners : listeners;
        if (!m.has(type)) m.set(type, []);
        m.get(type).push(fn);
      },
      removeEventListener(type, fn, opts) {
        const isCap = typeof opts === "boolean" ? opts : !!opts?.capture;
        const m = isCap ? captureListeners : listeners;
        m.set(type, (m.get(type) || []).filter((x) => x !== fn));
      },
      dispatch(type, ev = {}, capture = false) {
        const event = {
          type,
          bubbles: !!ev.bubbles,
          defaultPrevented: false,
          preventDefault() { this.defaultPrevented = true; },
          stopPropagation() {},
          composedPath() { return [el]; },
          target: el,
          ...ev,
        };
        const m = capture ? captureListeners : listeners;
        for (const fn of m.get(type) || []) fn(event);
        if (!capture && event.bubbles) {
          for (const fn of docListeners.get(type) || []) fn(event);
        }
        return event;
      },
      dispatchEvent(ev) {
        el._dispatchedEvents.push(ev);
        const event = {
          type: ev.type,
          bubbles: !!ev.bubbles,
          defaultPrevented: false,
          preventDefault() { this.defaultPrevented = true; },
          stopPropagation() {},
          target: el,
        };
        for (const fn of listeners.get(ev.type) || []) fn(event);
        if (ev.bubbles) {
          for (const fn of docListeners.get(ev.type) || []) fn(event);
        }
        return !event.defaultPrevented;
      },
      setRangeText(replacement, start, end, selectMode) {
        el._rangeCalls.push({ replacement, start, end, selectMode });
        const s = typeof start === "number" ? start : el.selectionStart;
        const e = typeof end === "number" ? end : el.selectionEnd;
        const cur = String(el.value || "");
        const rep = String(replacement ?? "");
        el.value = cur.slice(0, s) + rep + cur.slice(e);
        if (selectMode === "end") {
          el.selectionStart = s + rep.length;
          el.selectionEnd = s + rep.length;
        }
      },
      setSelectionRange(s, e) {
        el.selectionStart = s;
        el.selectionEnd = e;
      },
      requestSubmit() { return el.dispatch("submit"); },
      querySelector(sel) {
        if (el._qs[sel]) return el._qs[sel];
        const child = makeEl(id + ":" + sel);
        el._qs[sel] = child;
        return child;
      },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      closest(sel) {
        if (el._closest && sel in el._closest) return el._closest[sel];
        return null;
      },
      contains(n) { return children.includes(n); },
      append(...nodes) {
        for (const n of nodes) {
          if (!n || typeof n !== "object") continue;
          n.parentElement = el;
          children.push(n);
        }
      },
      remove() {},
      after() {},
      focus() { activeEl = el; },
      click() {},
      scrollIntoView() {},
      getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
    };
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

  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    const inp = getEl(inputSel);
    f._qs["textarea"] = inp;
    f._qs[".send"] = formSel === "#td-composer" ? getEl("#td-send") : makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }

  const fetchCalls = [];
  class FakeURL extends URL {
    static createObjectURL() { return "blob:mem/1"; }
    static revokeObjectURL() {}
  }

  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false,
    get activeElement() { return activeEl; },
    set activeElement(v) { activeEl = v; },
    execCommand(cmd, showUI, value) {
      if (execCommandHandler) return execCommandHandler(cmd, showUI, value);
      return false;
    },
    createElement: (tag) => makeEl(tag),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener(type, fn) {
      if (!docListeners.has(type)) docListeners.set(type, []);
      docListeners.get(type).push(fn);
    },
    hasFocus: () => true,
  };

  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() {} },
    document: doc,
    window: null,
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1", hostname: "127.0.0.1" },
    history: { state: {}, replaceState() {}, back() {} },
    navigator: { userAgent: "NodeTest", onLine: true },
    localStorage: { getItem: () => null, setItem() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class { addEventListener() {} close() {} },
    DOMParser: MiniHtmlDOMParser,
    CSS: { escape: (s) => String(s), supports: () => false },
    URL: FakeURL,
    URLSearchParams,
    Blob,
    Uint8Array,
    TextEncoder,
    atob,
    AbortController,
    crypto: { randomUUID: () => "uuid-1" },
    performance: { now: () => 0 },
    requestAnimationFrame: () => 0,
    cancelAnimationFrame() {},
    setTimeout: () => 1,
    clearTimeout() {},
    setInterval: () => 0,
    clearInterval() {},
    addEventListener() {},
    removeEventListener() {},
    dispatchEvent() {},
    Event,
    HTMLDialogElement: { prototype: {} },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    innerWidth: 1440,
    innerHeight: 900,
    fetch: async (url, init = {}) => {
      fetchCalls.push({ url: String(url), method: init.method || "GET", body: init.body });
      return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ path: "/tmp/uploads/pasted.png", size: 64 }) };
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  const marker = "  boot();\n})();";
  assert.ok(appSrc.includes(marker), label + ": missing boot marker");
  const probe = "  globalThis.__T = { extractPastedRichLinks, insertPastedText, linkUserFiles, parseUserParts, esc, estimateUserMsgLines, shouldFoldUserMessage, renderUserMsgBubbleHtml, getInlineDraft, getInlineFiles, mountAppThreadIfRegistered };\n})();";
  vm.runInNewContext(appSrc.replace(marker, probe), ctx, { filename: label });
  vm.runInNewContext(webThreadSrc, ctx, { filename: label + ":thread" });
  ctx.__T.mountAppThreadIfRegistered();

  const T = ctx.__T;
  const PNG_B64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=";
  const PNG_BYTES = Uint8Array.from(Buffer.from(PNG_B64, "base64"));

  // 1) Rich doc card mix: 3 inline links with SVG title / IMG icon / script+style / zero-width / NBSP / internal newline / leading+trailing spaces
  {
    const html =
      '<meta charset="utf-8"><!--StartFragment-->' +
      '<p>请看这三个：' +
      '<a href="https://docs.example.com/wiki/abc?from=im&amp;tab=1"><span class="ico"><svg viewBox="0 0 16 16"><title>SVG_ICON_POLLUTION</title><path d="M0 0"/></svg></span><span>Q3 评审方案 [终版]</span></a>、' +
      '<a href="https://docs.example.com/docx/def(v2)?k=1&amp;v=2"><img src="data:image/png;base64,' + PNG_B64 + '" alt="doc"><span>&nbsp;接口设计\n规范&nbsp;</span></a> 和 ' +
      '<a href="https://docs.example.com/sheets/ghi"><style>.x{color:red}</style><script>alert(1)</script><span>\u200B数据看板\u200D\uFEFF</span></a>！</p>' +
      '<!--EndFragment-->';
    const plain = "请看这三个：Q3 评审方案 [终版]、 接口设计\n规范  和 数据看板！";
    const got = T.extractPastedRichLinks(html, plain);
    assert.equal(
      got,
      "请看这三个：[Q3 评审方案 \\[终版\\]](https://docs.example.com/wiki/abc?from=im&tab=1)、 [接口设计 规范](https://docs.example.com/docx/def(v2)?k=1&v=2) 和 [数据看板](https://docs.example.com/sheets/ghi)！",
      label + ": 3 mixed icon links preserve text, strip svg title/img/script/style/zero-width, escape brackets, keep spaces"
    );
    assert.ok(!got.includes("SVG_ICON_POLLUTION"), label + ": svg title must never leak into label");
    assert.ok(!got.includes("alert(1)"), label + ": script content must never leak into label");
    assert.ok(!got.includes("color:red"), label + ": style content must never leak into label");
  }

  // 1b) Compound emoji ZWJ preserved while lone ZWJ / ZWSP / BOM stripped
  {
    const html = '<a href="https://docs.example.com/guide">\u200B\uD83D\uDC68\u200D\uD83D\uDCBB 开发指南\u200D\uFEFF</a>';
    const got = T.extractPastedRichLinks(html, "\uD83D\uDC68\u200D\uD83D\uDCBB 开发指南");
    assert.equal(got, "[\uD83D\uDC68\u200D\uD83D\uDCBB 开发指南](https://docs.example.com/guide)", label + ": compound emoji ZWJ preserved while lone zero-width stripped");
  }

  // 2) Multi-line HTML: <br>, <p>, <div>, <li> with pretty-printed indentation and intentional blank line
  {
    const html =
      '<div>第一行 <a href="https://example.com/1">链接1</a><br>第二行 <a href="https://example.com/2">链接2</a></div>' +
      '<p>第三行 <a href="https://example.com/3">链接3</a></p>' +
      '<p><br></p>' +
      '<ul>\n  <li><a href="https://example.com/4">条目A</a></li>\n  <li><a href="https://example.com/5">条目B</a></li>\n</ul>';
    const got = T.extractPastedRichLinks(html, "第一行 链接1\n第二行 链接2\n第三行 链接3\n\n条目A\n条目B");
    assert.equal(
      got,
      "第一行 [链接1](https://example.com/1)\n第二行 [链接2](https://example.com/2)\n第三行 [链接3](https://example.com/3)\n\n[条目A](https://example.com/4)\n[条目B](https://example.com/5)",
      label + ": multi-line br/p/div/li newlines preserved cleanly without indent junk"
    );
  }

  // 3) Bracketed titles + URLs with &, spaces, balanced & unbalanced parentheses
  {
    const html =
      '<p>' +
      '<a href="https://en.wikipedia.org/wiki/Rust_(programming_language)">[Rust] Language [Guide]</a> ' +
      '<a href="https://example.com/doc?q=a b&amp;x=1)2(3">Weird URL</a> ' +
      '<a href="https://example.com/nested(a(b)c)">Nested Parens</a>' +
      '</p>';
    const got = T.extractPastedRichLinks(html, "[Rust] Language [Guide] Weird URL Nested Parens");
    assert.equal(
      got,
      "[\\[Rust\\] Language \\[Guide\\]](https://en.wikipedia.org/wiki/Rust_(programming_language)) " +
      "[Weird URL](https://example.com/doc?q=a%20b&x=1%292%283) " +
      "[Nested Parens](https://example.com/nested(a(b)c))",
      label + ": bracket escaping, balanced parens kept, whitespace & unbalanced parens percent-encoded"
    );
  }

  // 4) label === url -> bare href (no redundant [url](url)), plus trailing slash equivalence
  {
    const html =
      '<p><a href="https://docs.example.com/a">文档A</a> 和 ' +
      '<a href="https://example.com/bare">https://example.com/bare</a> 及 ' +
      '<a href="https://example.com/">https://example.com</a></p>';
    const got = T.extractPastedRichLinks(html, "文档A 和 https://example.com/bare 及 https://example.com");
    assert.equal(
      got,
      "[文档A](https://docs.example.com/a) 和 https://example.com/bare 及 https://example.com/",
      label + ": label equivalent to href outputs bare href"
    );
  }

  // 5) Plain text already contains all extracted http(s) URLs -> return null (do not intercept)
  {
    assert.equal(
      T.extractPastedRichLinks(
        '<p>See [<a href="https://docs.example.com/1?a=1&amp;b=2">Doc</a>](https://docs.example.com/1?a=1&amp;b=2)</p>',
        "See [Doc](https://docs.example.com/1?a=1&b=2)"
      ),
      null,
      label + ": copying Markdown source already containing URL must return null"
    );
    assert.equal(
      T.extractPastedRichLinks('<a href="https://example.com/">https://example.com</a>', "https://example.com"),
      null,
      label + ": bare root URL already in plain text must return null"
    );
    assert.equal(
      T.extractPastedRichLinks("", "plain paste via shift+paste"),
      null,
      label + ": plain-only paste (Cmd/Ctrl+Shift+V) returns null"
    );
    assert.equal(
      T.extractPastedRichLinks('<p>No links <b>here</b></p>', "No links here"),
      null,
      label + ": HTML without <a> returns null"
    );
    assert.equal(
      T.extractPastedRichLinks('<p>前<a href="https://example.com/empty"><img src="x.png"/></a>后 <a href="https://example.com/ws"> \u200B </a></p>', "前后 "),
      null,
      label + ": empty-text anchors must not produce junk or trigger interception"
    );
  }

  // 5b) <pre> must not rewrite <a> inside code blocks
  {
    assert.equal(
      T.extractPastedRichLinks('<pre><a href="https://example.com/code">foo</a></pre>', "foo"),
      null,
      label + ": anchor solely inside <pre> must not be rewritten"
    );
    const mixedPre = T.extractPastedRichLinks(
      '<p>See <a href="https://example.com/doc">Doc</a></p><pre>const x = <a href="https://example.com/in-pre">code</a>;</pre>',
      "See Doc\nconst x = code;"
    );
    assert.equal(
      mixedPre,
      "See [Doc](https://example.com/doc)\nconst x = code;",
      label + ": anchor outside <pre> converts while anchor inside <pre> stays plain text"
    );
  }

  // 6) XSS & disallowed protocols degrade to plain text
  {
    for (const badHref of [
      "javascript:alert(1)",
      "  java\tscript:alert(1)",
      "\u0001javascript:alert(1)",
      "data:text/html,<script>alert(1)</script>",
      "vbscript:msgbox(1)",
      "file:///etc/passwd",
      "mailto:user@example.com",
      "/relative/path",
      "./local",
      "#section-1",
      "//evil.example.com/x",
    ]) {
      assert.equal(
        T.extractPastedRichLinks('<a href="' + badHref + '">Click</a>', "Click"),
        null,
        label + ": disallowed protocol alone (" + JSON.stringify(badHref) + ") returns null"
      );
    }
    const mixedBad = T.extractPastedRichLinks(
      '<p><a href="https://example.com/safe">Safe</a> ' +
      '<a href="javascript:alert(1)">JsLink</a> ' +
      '<a href="data:text/html,hi">DataLink</a> ' +
      '<a href="vbscript:x">VbLink</a> ' +
      '<a href="file:///tmp/a">FileLink</a> ' +
      '<a href="mailto:a@b.com">MailLink</a> ' +
      '<a href="/rel">RelLink</a> ' +
      '<a href="#hash">HashLink</a></p>',
      "Safe JsLink DataLink VbLink FileLink MailLink RelLink HashLink"
    );
    assert.equal(
      mixedBad,
      "[Safe](https://example.com/safe) JsLink DataLink VbLink FileLink MailLink RelLink HashLink",
      label + ": disallowed protocols degrade cleanly to plain text alongside valid http(s) links"
    );
  }

  // 7) Selection replacement, execCommand undo-preserving path, setRangeText fallback, and readOnly/disabled guards
  const superForm = getEl("#super-composer");
  const superInput = getEl("#super-input");
  {
    // 7a) execCommand("insertText") path succeeds -> replaces selection, no setRangeText fallback
    superInput.value = "看下 OLD_TEXT 吧";
    superInput.selectionStart = 3;
    superInput.selectionEnd = 11;
    superInput.readOnly = false;
    superInput.disabled = false;
    superInput._rangeCalls.length = 0;
    superInput._dispatchedEvents.length = 0;
    activeEl = superInput;
    const execCalls = [];
    execCommandHandler = (cmd, ui, val) => {
      execCalls.push({ cmd, ui, val });
      if (cmd !== "insertText") return false;
      const cur = superInput.value;
      const s = superInput.selectionStart;
      const e = superInput.selectionEnd;
      superInput.value = cur.slice(0, s) + val + cur.slice(e);
      superInput.selectionStart = s + val.length;
      superInput.selectionEnd = s + val.length;
      return true;
    };
    const ev = superInput.dispatch("paste", {
      clipboardData: {
        items: [],
        files: [],
        getData: (t) => (t === "text/html" ? '<a href="https://docs.example.com/spec">设计文档</a>' : "设计文档"),
      },
    });
    assert.equal(ev.defaultPrevented, true, label + ": rich link paste calls preventDefault");
    assert.equal(execCalls.length, 1, label + ": uses document.execCommand(insertText) when available");
    assert.equal(execCalls[0].cmd, "insertText");
    assert.equal(superInput._rangeCalls.length, 0, label + ": skips setRangeText when execCommand succeeded");
    assert.equal(superInput.value, "看下 [设计文档](https://docs.example.com/spec) 吧", label + ": replaces selected range cleanly");

    // 7b) execCommand no-op (returns true without modifying value) -> falls back to setRangeText + bubbling input event
    superInput.value = "前缀 后缀";
    superInput.selectionStart = 3;
    superInput.selectionEnd = 3;
    superInput._rangeCalls.length = 0;
    superInput._dispatchedEvents.length = 0;
    execCommandHandler = () => true; // silent no-op like Firefox/broken execCommand
    const evFallback = superInput.dispatch("paste", {
      clipboardData: {
        items: [],
        files: [],
        getData: (t) => (t === "text/html" ? '<a href="https://docs.example.com/p2">方案二</a>' : "方案二"),
      },
    });
    assert.equal(evFallback.defaultPrevented, true, label + ": fallback path prevents default");
    assert.equal(superInput._rangeCalls.length, 1, label + ": falls back to setRangeText when execCommand did not apply");
    assert.equal(superInput._rangeCalls[0].selectMode, "end");
    assert.equal(superInput.value, "前缀 [方案二](https://docs.example.com/p2)后缀");
    assert.equal(superInput._dispatchedEvents.length, 1, label + ": dispatches synthetic input event on fallback");
    assert.equal(superInput._dispatchedEvents[0].type, "input");
    assert.equal(superInput._dispatchedEvents[0].bubbles, true);

    // 7c) readOnly and disabled guards must refuse mutation and not preventDefault
    execCommandHandler = null;
    superInput.value = "locked";
    superInput.readOnly = true;
    const evRO = superInput.dispatch("paste", {
      clipboardData: {
        items: [],
        files: [],
        getData: (t) => (t === "text/html" ? '<a href="https://docs.example.com/ro">RO</a>' : "RO"),
      },
    });
    assert.equal(evRO.defaultPrevented, false, label + ": readOnly textarea must not intercept paste");
    assert.equal(superInput.value, "locked");
    superInput.readOnly = false;
    superInput.disabled = true;
    const evDis = superInput.dispatch("paste", {
      clipboardData: {
        items: [],
        files: [],
        getData: (t) => (t === "text/html" ? '<a href="https://docs.example.com/dis">DIS</a>' : "DIS"),
      },
    });
    assert.equal(evDis.defaultPrevented, false, label + ": disabled textarea must not intercept paste");
    assert.equal(superInput.value, "locked");
    superInput.disabled = false;

    // 7d) Thread drawer composer (#td-input) also inherits bindFiles rich-link paste
    const tdInput = getEl("#td-input");
    tdInput.value = "";
    tdInput.selectionStart = 0;
    tdInput.selectionEnd = 0;
    const tdEv = tdInput.dispatch("paste", {
      clipboardData: {
        items: [],
        files: [],
        getData: (t) => (t === "text/html" ? '<a href="https://docs.example.com/td">抽屉链接</a>' : "抽屉链接"),
      },
    });
    assert.equal(tdEv.defaultPrevented, true, label + ": #td-input converts rich link paste");
    assert.equal(tdInput.value, "[抽屉链接](https://docs.example.com/td)");
  }

  // 8) Image paste priority unchanged even when wrapped in <a>
  {
    superForm._clearFiles();
    superInput.value = "keep";
    const fakePng = {
      name: "shot.png",
      type: "image/png",
      size: PNG_BYTES.byteLength,
      async arrayBuffer() { return PNG_BYTES.buffer.slice(PNG_BYTES.byteOffset, PNG_BYTES.byteOffset + PNG_BYTES.byteLength); },
    };
    const evImgFile = superInput.dispatch("paste", {
      clipboardData: {
        items: [{ kind: "file", type: "image/png", getAsFile: () => fakePng }],
        files: [fakePng],
        getData: (t) => (t === "text/html" ? '<a href="https://example.com/img">Pic</a>' : "Pic"),
      },
    });
    assert.equal(evImgFile.defaultPrevented, true);
    assert.equal(superForm._files.length, 1, label + ": file paste takes priority over HTML links");
    assert.equal(superInput.value, "keep", label + ": file paste must not inject text");
    superForm._clearFiles();

    // Data-URI image with empty plain text inside <a> -> still uploads image, does not inject text
    const evDataImg = superInput.dispatch("paste", {
      clipboardData: {
        items: [],
        files: [],
        getData: (t) => (t === "text/html" ? '<a href="https://example.com/pic"><img src="data:image/png;base64,' + PNG_B64 + '"></a>' : ""),
      },
    });
    assert.equal(evDataImg.defaultPrevented, true);
    assert.equal(superForm._files.length, 1, label + ": pure data:image HTML paste still takes priority");
    assert.equal(superInput.value, "keep");
    superForm._clearFiles();

    // Remote <img> with empty plain text wrapped in <a> -> triggers bitmap fallback, must NOT fall through to rich-link text
    let clipFallbackCalled = 0;
    ctx.isSecureContext = true;
    ctx.navigator.clipboard = {
      async read() {
        clipFallbackCalled++;
        return [];
      },
    };
    const evRemoteImg = superInput.dispatch("paste", {
      clipboardData: {
        items: [],
        files: [],
        getData: (t) => (t === "text/html" ? '<a href="https://example.com/pic"><img src="https://cdn.example.com/a.png">Caption</a>' : ""),
      },
    });
    assert.equal(evRemoteImg.defaultPrevented, true);
    assert.equal(clipFallbackCalled, 1, label + ": HTML-only <img> branch returns before rich-link paste");
    assert.equal(superInput.value, "keep", label + ": HTML-only <img> paste must not fall through into text insertion");
    delete ctx.navigator.clipboard;
  }

  // 9) Inline decision composer ([data-inline-input] in 06-calico-asks-compose.js)
  {
    const inlineBox = makeEl("form");
    const inlineSend = makeEl("button");
    inlineSend.disabled = true;
    inlineBox._qs["[data-inline-send]"] = inlineSend;
    const inlineInp = makeEl("textarea");
    inlineInp.dataset.inlineInput = "e-inline-1";
    inlineInp.value = "补充：";
    inlineInp.selectionStart = 3;
    inlineInp.selectionEnd = 3;
    inlineInp._closest = {
      "[data-inline-input]": inlineInp,
      "[data-inline-box]": inlineBox,
      "#thread-drawer": null,
    };
    execCommandHandler = null; // use fallback path to also assert bubbling input updates draft + send btn
    const evInline = {
      type: "paste",
      target: inlineInp,
      defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      clipboardData: {
        items: [],
        files: [],
        getData: (t) => (t === "text/html" ? '<a href="https://docs.example.com/inline?a=1&amp;b=2">行内文档</a>' : "行内文档"),
      },
    };
    for (const fn of docListeners.get("paste") || []) fn(evInline);
    assert.equal(evInline.defaultPrevented, true, label + ": inline input intercepts rich link paste");
    assert.equal(inlineInp.value, "补充：[行内文档](https://docs.example.com/inline?a=1&b=2)");
    assert.equal(T.getInlineDraft("e-inline-1"), "补充：[行内文档](https://docs.example.com/inline?a=1&b=2)", label + ": bubbling input event syncs inline draft");
    assert.equal(inlineSend.disabled, false, label + ": bubbling input event enables inline send button");

    // Plain URL already present in inline input -> not intercepted
    const evInlinePlain = {
      type: "paste",
      target: inlineInp,
      defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      clipboardData: {
        items: [],
        files: [],
        getData: (t) => (t === "text/html" ? '<a href="https://docs.example.com/inline">https://docs.example.com/inline</a>' : "https://docs.example.com/inline"),
      },
    };
    for (const fn of docListeners.get("paste") || []) fn(evInlinePlain);
    assert.equal(evInlinePlain.defaultPrevented, false, label + ": inline input leaves paste alone when plain already has URL");
  }

  // 10) linkUserFiles & parseUserParts rendering: Markdown links, escaped brackets, & query, parens, entity-pill, XSS safety, no double linkify
  {
    const raw =
      "请看 [Q3 评审 \\[终版\\]](https://docs.example.com/wiki/abc?a=1&b=2)、" +
      "[Rust Guide](https://en.wikipedia.org/wiki/Rust_(programming_language))、" +
      "[https://github.com/org/repo/pull/42](https://github.com/org/repo/pull/42)、" +
      "[自定义PR标题](https://github.com/org/repo/pull/42) 和裸链 https://example.com/raw";
    const parts = T.parseUserParts(raw);
    const html = parts.textHtml;

    assert.ok(
      html.includes('<a class="url" href="https://docs.example.com/wiki/abc?a=1&amp;b=2" target="_blank" rel="noopener noreferrer" title="https://docs.example.com/wiki/abc?a=1&amp;b=2">Q3 评审 [终版]</a>'),
      label + ": renders Markdown link with unescaped brackets & single-escaped query href: " + html
    );
    assert.ok(
      html.includes('<a class="url" href="https://en.wikipedia.org/wiki/Rust_(programming_language)" target="_blank" rel="noopener noreferrer" title="https://en.wikipedia.org/wiki/Rust_(programming_language)">Rust Guide</a>'),
      label + ": renders balanced-paren URL cleanly: " + html
    );
    assert.ok(
      html.includes('class="url entity-pill is-pr"') && html.includes('org/repo') && html.includes('#42'),
      label + ": label===url matching parseGitEntityUrl reuses entity-pill: " + html
    );
    assert.ok(
      html.includes('<a class="url" href="https://github.com/org/repo/pull/42" target="_blank" rel="noopener noreferrer" title="https://github.com/org/repo/pull/42">自定义PR标题</a>'),
      label + ": custom label on GitHub PR keeps custom label instead of entity-pill: " + html
    );
    assert.ok(
      html.includes('<a class="url" href="https://example.com/raw" target="_blank" rel="noopener noreferrer" title="https://example.com/raw">example.com/raw</a>'),
      label + ": bare URL in same message still linkifies: " + html
    );
    // Ensure keep() prevented URL_RE from double-wrapping inside href/title attributes
    assert.equal((html.match(/<a /g) || []).length, 5, label + ": exact 5 anchor tags with zero nested/double linkification: " + html);

    // XSS safety in linkUserFiles
    const xssHtml = T.linkUserFiles(T.esc(
      '[evil](javascript:alert(1)) [data](data:text/html,x) [<img src=x onerror=alert(1)>](https://example.com/safe?x=1&y=2) [q](https://example.com/a"onclick="alert(1))'
    ));
    assert.ok(!xssHtml.includes('href="javascript:'), label + ": javascript: must never become href: " + xssHtml);
    assert.ok(!xssHtml.includes('href="data:'), label + ": data: must never become href: " + xssHtml);
    assert.ok(
      xssHtml.includes('<a class="url" href="https://example.com/safe?x=1&amp;y=2" target="_blank" rel="noopener noreferrer" title="https://example.com/safe?x=1&amp;y=2">&lt;img src=x onerror=alert(1)&gt;</a>'),
      label + ": HTML inside label is escaped safely: " + xssHtml
    );
    assert.ok(!xssHtml.includes('onclick="alert'), label + ": quote injection cannot break out of href attribute: " + xssHtml);
  }

  // 11) User message fold threshold counts display label width, avoiding false fold on long Markdown URLs
  {
    const longTok = "a".repeat(320);
    const threeLongLinks =
      "帮我看下这三个文档：" +
      "[Q3 评审方案 \\[终版\\]](https://docs.example.com/wiki/" + longTok + "?tab=1&from=share)、" +
      "[接口设计规范](https://docs.example.com/docx/" + longTok + "?tab=2&from=share) 和 " +
      "[数据指标看板](https://docs.example.com/sheets/" + longTok + "?tab=3&from=share)";
    assert.ok(threeLongLinks.length > 1050, "sanity check: raw length exceeds USER_FOLD_MIN_CHARS=900");
    assert.equal(T.estimateUserMsgLines(threeLongLinks), 1, label + ": 3 long Markdown links on 1 line estimate as 1 line");
    assert.equal(T.shouldFoldUserMessage(threeLongLinks), false, label + ": 3 long Markdown links must NOT falsely trigger fold");
    const bubbleHtml = T.renderUserMsgBubbleHtml(T.parseUserParts(threeLongLinks), 'data-id="m1"', "m1");
    assert.ok(!bubbleHtml.includes("is-user-fold"), label + ": rendered user bubble must stay unfolded");

    // Genuinely long message (16 lines) with links still folds properly
    const longLines = Array.from({ length: 16 }, (_, i) => "Line " + (i + 1) + ": [Doc " + (i + 1) + "](https://docs.example.com/" + i + ")").join("\n");
    assert.equal(T.shouldFoldUserMessage(longLines), true, label + ": 16-line message with links still folds");
  }
}

runSuite("web/app.js", webAppSrc);
console.log("ALL_PASTE_HYPERLINK_TESTS_OK");
`

	out, err := runNodeScript(t, script, repoRoot)
	if err != nil {
		t.Fatalf("node paste hyperlink test failed: %v\n%s", err, out)
	}
}
