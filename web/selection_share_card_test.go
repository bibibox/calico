package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSelectionShareCardEndToEnd covers the selection-to-share-card feature
// in web/:
//  1. Static HTML, CSS, and i18n contracts (zero persistent
//     buttons, single-line <=760px mobile bar, 44px non-overlapping coarse hit
//     targets, monochrome SVG line art, lazy share-card loading preserved).
//  2. Selection DOM -> Markdown extraction preserving paragraphs, inline bold /
//     italic / strike / code / links, unordered / ordered / task lists, fenced
//     code blocks (including partial <pre><code>, diff lines, backtick escaping),
//     blockquotes, callouts, tables, and stripping UI chrome.
//  3. Dual-button selection toolbar (#sel-quote-pop with roving tabindex) &
//     touch bottom bars (#sel-quote-bar, #td-sel-quote-bar) with iOS WebKit
//     pre-collapse capture, deduping, cross-message / empty-selection guards.
//  4. Share-card modal excerpt mode: default excerpt-only, with-prompt + excerpt
//     switching, disabled with-prompt on user-self or unlinked messages, lossless
//     full-message toggle, multi-select return, redaction, auto-sanitize, 6 coats
//     x light/dark Canvas PNG, and bilingual ZH/EN sync.
func TestSelectionShareCardEndToEnd(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	appCSSPath := filepath.Join(tmpDir, "app.css")
	if err := os.WriteFile(appCSSPath, AppCSS(), 0o600); err != nil {
		t.Fatalf("write app.css: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const webAppJS = fs.readFileSync(process.argv[1], "utf8");
const webAppCSS = fs.readFileSync(process.argv[2], "utf8");
const webHtml = fs.readFileSync(path.join(process.cwd(), "index.html"), "utf8");
const webI18n = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const webShareJS = fs.readFileSync(path.join(process.cwd(), "share-card.js"), "utf8");
const webShareCSS = fs.readFileSync(path.join(process.cwd(), "share-card.css"), "utf8");


// ─── 1. Static HTML / CSS / i18n contracts ───

for (const [label, html] of [["web/index.html", webHtml]]) {
  assert.equal(html.includes('id="sel-quote-pop" role="toolbar" focusgroup="toolbar wrap"'), true, label + ": desktop pop is an accessible toolbar");
  assert.equal(html.includes('id="sel-quote-btn"') && html.includes('id="sel-share-btn"'), true, label + ": desktop pop has both quote and share buttons");
  assert.equal(html.includes('class="sel-quote-sep" role="separator" aria-orientation="vertical"'), true, label + ": desktop pop separates actions with vertical hairline");
  assert.equal(html.includes('id="sel-quote-bar-btn"') && html.includes('id="sel-quote-bar-share"'), true, label + ": main touch bar has both quote and share buttons");
  assert.equal(html.includes('id="td-sel-quote-bar-btn"') && html.includes('id="td-sel-quote-bar-share"'), true, label + ": drawer touch bar has both quote and share buttons");
  assert.equal(html.includes("sqb-lbl-short"), false, label + ": no phone-only short labels (Calico has no narrow layout)");
  assert.equal(html.includes('id="share-card-modal"'), false, label + ": first screen keeps share-card modal lazy");
}

for (const [label, css] of [["web/app.css", webAppCSS]]) {
  assert.equal(css.includes(".sel-quote-bar {\n  position: absolute;") && css.includes(".sel-quote-bar .sqb-acts {"), true, label + ": touch bar keeps single-row dual action layout");
  assert.equal(css.includes(".sel-quote-bar .sqb-act { min-block-size: 36px; }") && css.includes(".sel-quote-bar .sqb-act::after { content: \"\"; position: absolute; inset: -4px -2px; }"), true, label + ": coarse touch targets reach 44px without horizontal overlap");
  assert.equal(css.includes(".sel-quote-sep {") && css.includes("border-inline-start:"), true, label + ": toolbar separator uses border for forced-colors visibility");
}

for (const k of ['"calico.selQuoteBarAria"', '"calico.selQuoteSelected"']) {
  const first = webI18n.indexOf(k);
  const second = first >= 0 ? webI18n.indexOf(k, first + 1) : -1;
  assert.equal(first >= 0 && second > first, true, "web/i18n.js defines " + k + " in both ZH and EN");
}

// ─── 2. Minimal DOM helpers (non-enumerable parent refs to stay Node v22 assert-safe) ───
function makeClassList(el) {
  const set = new Set();
  const sync = () => { el._className = [...set].join(" "); };
  return {
    add: (...cs) => { cs.forEach((c) => { if (c) set.add(c); }); sync(); },
    remove: (...cs) => { cs.forEach((c) => set.delete(c)); sync(); },
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
    contains: (c) => set.has(c),
    _reset: (s) => { set.clear(); String(s || "").split(/\s+/).filter(Boolean).forEach((c) => set.add(c)); sync(); },
    toString: () => [...set].join(" "),
  };
}

function makeText(val) {
  const t = { nodeType: 3, nodeValue: String(val), get textContent() { return this.nodeValue; } };
  Object.defineProperty(t, "parentNode", { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(t, "parentElement", { value: null, writable: true, enumerable: false, configurable: true });
  return t;
}

function makeEl(tag, opts = {}) {
  const el = {
    nodeType: tag === "#fragment" ? 11 : 1,
    tagName: tag === "#fragment" ? "" : String(tag).toUpperCase(),
    id: opts.id || "",
    _className: "",
    attrs: Object.assign({}, opts.attrs || {}),
    dataset: Object.assign({}, opts.dataset || {}),
    hidden: !!opts.hidden,
    disabled: !!opts.disabled,
    style: {},
    childNodes: [],
    get children() { return this.childNodes.filter((c) => c.nodeType === 1); },
    get firstChild() { return this.childNodes[0] || null; },
    get lastChild() { return this.childNodes[this.childNodes.length - 1] || null; },
    get textContent() { return this.childNodes.map((c) => c.textContent || "").join(""); },
    set textContent(v) { this.childNodes = []; if (v !== "" && v != null) this.appendChild(makeText(String(v))); },
    get className() { return this._className; },
    set className(v) { this.classList._reset(v); },
    appendChild(child) {
      if (!child) return child;
      this.childNodes.push(child);
      Object.defineProperty(child, "parentNode", { value: this, writable: true, enumerable: false, configurable: true });
      Object.defineProperty(child, "parentElement", { value: this.nodeType === 1 ? this : null, writable: true, enumerable: false, configurable: true });
      return child;
    },
    getAttribute(k) {
      if (k === "id") return this.id || null;
      if (k === "class") return this._className || null;
      if (k === "hidden") return this.hidden ? "" : null;
      if (Object.prototype.hasOwnProperty.call(this.attrs, k)) return String(this.attrs[k]);
      if (k.startsWith("data-")) {
        const dk = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
        if (Object.prototype.hasOwnProperty.call(this.dataset, dk)) return String(this.dataset[dk]);
      }
      return null;
    },
    setAttribute(k, v) {
      if (k === "id") this.id = String(v);
      else if (k === "class") this.classList._reset(String(v));
      else if (k === "hidden") this.hidden = true;
      else this.attrs[k] = String(v);
    },
    removeAttribute(k) {
      if (k === "hidden") this.hidden = false;
      else delete this.attrs[k];
    },
    matches(sel) {
      return String(sel || "").split(",").some((part) => matchOne(this, part.trim()));
    },
    closest(sel) {
      let cur = this;
      while (cur) {
        if (cur.nodeType === 1 && cur.matches(sel)) return cur;
        cur = cur.parentElement || null;
      }
      return null;
    },
    querySelector(sel) { return this.querySelectorAll(sel)[0] || null; },
    querySelectorAll(sel) {
      const out = [];
      const walk = (n) => {
        for (const ch of n.childNodes || []) {
          if (ch.nodeType === 1) {
            if (ch.matches(sel)) out.push(ch);
            walk(ch);
          }
        }
      };
      walk(this);
      return out;
    },
  };
  el.classList = makeClassList(el);
  if (opts.cls) el.classList._reset(opts.cls);
  Object.defineProperty(el, "parentNode", { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, "parentElement", { value: null, writable: true, enumerable: false, configurable: true });
  for (const ch of opts.children || []) {
    el.appendChild(typeof ch === "string" ? makeText(ch) : ch);
  }
  return el;
}

function matchOne(el, sel) {
  if (!el || el.nodeType !== 1 || !sel) return false;
  const parts = sel.trim().split(/\s+/);
  if (parts.length > 1) {
    if (!matchAtom(el, parts[parts.length - 1])) return false;
    let cur = el.parentElement;
    for (let i = parts.length - 2; i >= 0; i--) {
      while (cur && !matchAtom(cur, parts[i])) cur = cur.parentElement;
      if (!cur) return false;
      cur = cur.parentElement;
    }
    return true;
  }
  return matchAtom(el, parts[0]);
}

function matchAtom(el, atom) {
  let rest = atom;
  const attrs = [];
  rest = rest.replace(/\[([^\]=]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]*)))?\]/g, (_, k, v1, v2, v3) => {
    attrs.push([k.trim(), v1 !== undefined ? v1 : (v2 !== undefined ? v2 : v3)]);
    return "";
  });
  const tokens = rest.match(/^[a-zA-Z0-9_-]+|[#.][a-zA-Z0-9_-]+/g) || [];
  for (const tok of tokens) {
    if (tok[0] === "#") { if (el.id !== tok.slice(1)) return false; }
    else if (tok[0] === ".") { if (!el.classList.contains(tok.slice(1))) return false; }
    else { if (el.tagName !== tok.toUpperCase()) return false; }
  }
  for (const [k, v] of attrs) {
    if (k === "hidden") { if (!el.hidden) return false; continue; }
    const got = el.getAttribute(k);
    if (got === null) return false;
    if (v !== undefined && got !== v) return false;
  }
  return true;
}

// ─── 3. Unit-test lazy extractSelectionMarkdown in web/share-card.js ───
function loadExtractor(shareSrc) {
  const ctx = {
    window: null, globalThis: null,
    document: { documentElement: { dataset: {} }, querySelector: () => null, querySelectorAll: () => [] },
    navigator: { userAgent: "Mozilla/5.0" },
    Math, Number, String, Array, RegExp, Set, Map, Date, JSON, Promise, Uint8Array, parseInt,
  };
  ctx.window = ctx; ctx.globalThis = ctx;
  vm.runInNewContext(shareSrc, ctx);
  return ctx.__calicoShareCard._test.extractSelectionMarkdown;
}

for (const [label, src] of [["web/share-card.js", webShareJS]]) {
  const extract = loadExtractor(src);

  // 3a) Paragraphs + inline bold / italic / strike / code (with backtick) / link
  {
    const frag = makeEl("#fragment", {
      children: [
        makeEl("p", {
          children: [
            "Keep ",
            makeEl("strong", { children: ["three rules"] }),
            " and ",
            makeEl("code", { children: ["x\x60y"] }),
            " with ",
            makeEl("a", { attrs: { href: "https://example.org/docs" }, children: ["spec"] }),
            ".",
          ],
        }),
        makeEl("p", {
          children: [
            "Second ",
            makeEl("em", { children: ["calm"] }),
            " ",
            makeEl("del", { children: ["noisy"] }),
            " line.",
          ],
        }),
      ],
    });
    const out = extract({ commonAncestorContainer: makeEl("div"), cloneContents: () => frag }, "fallback");
    assert.equal(
      out,
      "Keep **three rules** and \x60\x60x\x60y\x60\x60 with [spec](https://example.org/docs).\n\nSecond *calm* ~~noisy~~ line.",
      label + ": preserves paragraphs and inline markdown formatting",
    );
  }

  // 3b) Partial selection inside <strong> and <blockquote>
  {
    const bq = makeEl("blockquote");
    const st = makeEl("strong");
    const tx = makeText("Simplicity scales better than cleverness");
    st.appendChild(tx);
    bq.appendChild(st);
    const frag = makeEl("#fragment", { children: [makeText("Simplicity scales")] });
    const out = extract({ commonAncestorContainer: tx, startContainer: tx, cloneContents: () => frag }, "Simplicity scales");
    assert.equal(out, "> **Simplicity scales**", label + ": partial selection inherits ancestor strong & blockquote");
  }

  // 3c) Partial selection inside <ol> preserves real item index (2., 3.)
  {
    const ol = makeEl("ol", { attrs: { start: "1" } });
    const li1 = makeEl("li", { children: ["One"] });
    const li2 = makeEl("li", { children: ["Two"] });
    const li3 = makeEl("li", { children: ["Three"] });
    ol.appendChild(li1); ol.appendChild(li2); ol.appendChild(li3);
    const frag = makeEl("#fragment", {
      children: [
        makeEl("li", { children: ["Two"] }),
        makeEl("li", { children: ["Three"] }),
      ],
    });
    const out = extract({ commonAncestorContainer: ol, startContainer: li2.firstChild, cloneContents: () => frag }, "Two Three");
    assert.equal(out, "2. Two\n3. Three", label + ": partial ordered list preserves 1-based numbering");
  }

  // 3d) Task list strips .md-task-box and preserves [x] / [ ]
  {
    const frag = makeEl("#fragment", {
      children: [
        makeEl("ul", {
          cls: "md-task-list",
          children: [
            makeEl("li", {
              cls: "md-task-item is-done",
              children: [
                makeEl("span", { cls: "md-task-box", children: ["✓"] }),
                makeEl("span", { cls: "md-task-text", children: ["Ship selection card"] }),
              ],
            }),
            makeEl("li", {
              cls: "md-task-item",
              children: [
                makeEl("span", { cls: "md-task-box", children: [" "] }),
                makeEl("span", { cls: "md-task-text", children: ["Verify mobile viewport"] }),
              ],
            }),
          ],
        }),
      ],
    });
    const out = extract({ commonAncestorContainer: makeEl("div"), cloneContents: () => frag }, "");
    assert.equal(out, "- [x] Ship selection card\n- [ ] Verify mobile viewport", label + ": task list converted cleanly");
  }

  // 3e) Code block strips .md-code-bar Copy button + hidden tail, preserves data-lang & escapes triple ticks
  {
    const mdCode = makeEl("div", {
      cls: "md-code",
      children: [
        makeEl("div", {
          cls: "md-code-bar",
          children: [
            makeEl("span", { cls: "md-code-lang", children: ["Go"] }),
            makeEl("button", { children: ["复制"] }),
          ],
        }),
        makeEl("div", {
          cls: "md-code-body",
          children: [
            makeEl("pre", {
              children: [
                makeEl("code", {
                  dataset: { lang: "go" },
                  children: [
                    "const fence = ",
                    makeEl("span", { children: ["\"\x60\x60\x60\"\nreturn fence"] }),
                    makeEl("span", { cls: "code-tail", hidden: true, children: ["\n// hidden tail"] }),
                  ],
                }),
              ],
            }),
          ],
        }),
        makeEl("button", { cls: "md-code-fold-btn", children: ["展开剩余 10 行"] }),
      ],
    });
    const frag = makeEl("#fragment", { children: [mdCode] });
    const out = extract({ commonAncestorContainer: makeEl("div"), cloneContents: () => frag }, "");
    assert.equal(out.includes("复制"), false, label + ": strips copy button text from code block");
    assert.equal(out.includes("hidden tail"), false, label + ": skips hidden folded tail");
    assert.equal(out.startsWith("\x60\x60\x60\x60go\n"), true, label + ": widens fence to 4 backticks when code contains triple backticks");
    assert.equal(out.includes("return fence"), true, label + ": keeps visible code body");
  }

  // 3f) Partial selection inside <pre><code data-lang="diff"> joins .diff-line spans with newlines
  {
    const pre = makeEl("pre");
    const code = makeEl("code", { dataset: { lang: "diff" } });
    const line1 = makeEl("span", { cls: "diff-line is-del", children: ["-old()"] });
    const line2 = makeEl("span", { cls: "diff-line is-add", children: ["+new()"] });
    code.appendChild(line1); code.appendChild(line2);
    pre.appendChild(code);
    const frag = makeEl("#fragment", {
      children: [
        makeEl("span", { cls: "diff-line is-del", children: ["-old()"] }),
        makeEl("span", { cls: "diff-line is-add", children: ["+new()"] }),
      ],
    });
    const out = extract({ commonAncestorContainer: code, cloneContents: () => frag }, "");
    assert.equal(out, "\x60\x60\x60diff\n-old()\n+new()\n\x60\x60\x60", label + ": partial diff code selection preserves language and line breaks");
  }

  // 3g) Callout & GFM Table (stripping table action buttons)
  {
    const frag = makeEl("#fragment", {
      children: [
        makeEl("div", {
          cls: "md-callout",
          dataset: { callout: "tip" },
          children: [
            makeEl("div", { cls: "md-callout-head", children: ["提示"] }),
            makeEl("div", { cls: "md-callout-body", children: [makeEl("p", { children: ["Highlight any sentence."] })] }),
          ],
        }),
        makeEl("div", {
          cls: "md-table-card",
          children: [
            makeEl("div", { cls: "md-table-acts", children: [makeEl("button", { children: ["复制表格"] })] }),
            makeEl("table", {
              children: [
                makeEl("thead", { children: [makeEl("tr", { children: [makeEl("th", { children: ["Mode"] }), makeEl("th", { children: ["Default"] })] })] }),
                makeEl("tbody", { children: [makeEl("tr", { children: [makeEl("td", { children: ["Selection"] }), makeEl("td", { children: ["Excerpt"] })] })] }),
              ],
            }),
          ],
        }),
      ],
    });
    const out = extract({ commonAncestorContainer: makeEl("div"), cloneContents: () => frag }, "");
    assert.equal(out.includes("> [!TIP]\n> Highlight any sentence."), true, label + ": preserves callout syntax");
    assert.equal(out.includes("| Mode | Default |\n| --- | --- |\n| Selection | Excerpt |"), true, label + ": preserves GFM pipe table without action buttons");
    assert.equal(out.includes("复制表格"), false, label + ": strips table copy chrome");
  }

  // 3h) User plain-text message preserves newlines & missing cloneContents falls back cleanly
  {
    const userMsg = makeEl("div", { cls: "msg user" });
    const txtWrap = makeEl("div", { cls: "mine-text" });
    userMsg.appendChild(txtWrap);
    const frag = makeEl("#fragment", { children: [makeText("Line 1\n\nLine 2")] });
    const out = extract({ commonAncestorContainer: txtWrap, cloneContents: () => frag }, "");
    assert.equal(out, "Line 1\n\nLine 2", label + ": preserves multi-line breaks in user messages");

    const fb = extract(null, "  First para  \r\n\r\n\r\nSecond para  ");
    assert.equal(fb, "First para\n\nSecond para", label + ": fallback normalizes newlines without crushing paragraphs");
  }
}

// ─── 4. End-to-end Dual-Button Toolbar & Touch Bar Runtime Verification ───
const extractMdFromShareCard = loadExtractor(webShareJS);
function runSelectionRuntime(label, appSrc) {
  let fakeNow = 10000;
  let timerId = 1;
  const timers = new Map();
  const docListeners = new Map();
  const winListeners = new Map();
  let touchMode = false;
  let activeSel = null;
  let activeElement = null;
  const quoteCalls = [];
  const shareCalls = [], sideCalls = [];
  let drawerOpen = false;
  let drawerReply = { target: null, excerpt: "" };

  function makeWidget(id, tag = "DIV", cls = "") {
    const w = makeEl(tag, { id, cls });
    w.listeners = new Map();
    w.offsetWidth = 180;
    w.offsetHeight = 34;
    w.focused = 0;
    w.addEventListener = (t, fn) => { if (!w.listeners.has(t)) w.listeners.set(t, []); w.listeners.get(t).push(fn); };
    w.dispatch = (t, extra = {}) => {
      const ev = Object.assign({
        type: t, target: w, defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() {},
      }, extra);
      for (const fn of (w.listeners.get(t) || []).slice()) fn(ev);
      return ev;
    };
    w.focus = () => { w.focused++; activeElement = w; };
    w.getBoundingClientRect = () => ({ top: 0, bottom: 900, left: 0, right: 1440, width: 1440, height: 900 });
    return w;
  }

  const pop = makeWidget("sel-quote-pop", "DIV", "sel-quote-pop");
  const popBtn = makeWidget("sel-quote-btn", "BUTTON", "sel-quote-btn");
  const popShareBtn = makeWidget("sel-share-btn", "BUTTON", "sel-quote-btn sel-share-btn");
  const popSideBtn = makeWidget("sel-side-btn", "BUTTON", "sel-quote-btn");
  popSideBtn.hidden = true;
  pop.appendChild(popBtn);
  pop.appendChild(popSideBtn);
  pop.appendChild(popShareBtn);

  const mainBar = makeWidget("sel-quote-bar", "DIV", "sel-quote-bar");
  const mainBarText = makeWidget("sel-quote-bar-text", "SPAN", "sqb-text");
  const mainBarBtn = makeWidget("sel-quote-bar-btn", "BUTTON", "sqb-act");
  const mainBarShareBtn = makeWidget("sel-quote-bar-share", "BUTTON", "sqb-act sqb-act-share");
  mainBar.appendChild(mainBarText);
  mainBar.appendChild(mainBarBtn);
  mainBar.appendChild(mainBarShareBtn);

  const tdBar = makeWidget("td-sel-quote-bar", "DIV", "sel-quote-bar");
  const tdBarText = makeWidget("td-sel-quote-bar-text", "SPAN", "sqb-text");
  const tdBarBtn = makeWidget("td-sel-quote-bar-btn", "BUTTON", "sqb-act");
  const tdBarShareBtn = makeWidget("td-sel-quote-bar-share", "BUTTON", "sqb-act sqb-act-share");
  tdBar.appendChild(tdBarText);
  tdBar.appendChild(tdBarBtn);
  tdBar.appendChild(tdBarShareBtn);

  const vCalico = makeWidget("v-calico", "DIV");
  const chatBg = makeWidget("chatbg", "DIV", "viewer chatbg");
  const superThread = makeWidget("super-thread", "DIV");
  chatBg.appendChild(superThread);
  vCalico.appendChild(chatBg);

  const tdDrawer = makeWidget("thread-drawer", "ASIDE");
  tdDrawer.hidden = true;
  const tdBody = makeWidget("td-body", "DIV");
  const tdList = makeWidget("td-list", "DIV");
  const tdInput = makeWidget("td-input", "TEXTAREA");
  tdBody.appendChild(tdList);
  tdDrawer.appendChild(tdBody);

  const byId = {
    "#sel-quote-pop": pop,
    "#sel-quote-btn": popBtn,
    "#sel-share-btn": popShareBtn,
    "#sel-side-btn": popSideBtn,
    "#sel-side-lbl": makeWidget("sel-side-lbl", "SPAN"),
    "#sel-quote-bar": mainBar,
    "#sel-quote-bar-text": mainBarText,
    "#sel-quote-bar-btn": mainBarBtn,
    "#sel-quote-bar-share": mainBarShareBtn,
    "#td-sel-quote-bar": tdBar,
    "#td-sel-quote-bar-text": tdBarText,
    "#td-sel-quote-bar-btn": tdBarBtn,
    "#td-sel-quote-bar-share": tdBarShareBtn,
    "#v-calico": vCalico,
    "#v-calico .viewer.chatbg": chatBg,
    "#td-body": tdBody,
    "#td-input": tdInput,
    "#app": makeWidget("app", "DIV"),
  };

  const entries = [
    { id: "e1", role: "user", at: "2026-12-19T10:00:00Z", text: "How should we keep selection sharing minimal?" },
    { id: "e2", role: "calico", at: "2026-12-19T10:01:00Z", re: { entry: "e1" }, text: "Reuse the floating bar.\n\n- Keep **formatting**\n- Avoid extra dialogs" },
  ];

  // Build realistic rendered DOM nodes for e1 and e2
  const msg1 = makeEl("div", { cls: "msg user", dataset: { id: "e1" }, children: [makeEl("div", { cls: "mine-text", children: ["How should we keep selection sharing minimal?"] })] });
  const msg2Text = makeEl("div", {
    cls: "text",
    children: [
      makeEl("p", { children: ["Reuse the ", makeEl("strong", { children: ["floating bar"] }), "."] }),
      makeEl("ul", { children: [makeEl("li", { children: ["Keep ", makeEl("strong", { children: ["formatting"] })] }), makeEl("li", { children: ["Avoid extra dialogs"] })] }),
    ],
  });
  const msg2 = makeEl("div", { cls: "msg calico", dataset: { id: "e2" }, children: [msg2Text] });
  superThread.appendChild(msg1);
  superThread.appendChild(msg2);

  const tdNode2Text = makeEl("div", { cls: "td-text", children: [makeEl("p", { children: ["Drawer ", makeEl("code", { children: ["excerpt"] })] })] });
  const tdNode2 = makeEl("div", { cls: "td-node", dataset: { entryId: "e2" }, children: [tdNode2Text] });
  tdList.appendChild(tdNode2);

  const start = appSrc.indexOf("function quoteIntoDraft(");
  const end = appSrc.indexOf("// ───────────────────────────── Inline cite input", start);
  assert.equal(start >= 0 && end > start, true, label + ": found selection module slice");

  const docObj = {
    get activeElement() { return activeElement; },
    documentElement: { clientWidth: 1440, clientHeight: 900 },
    querySelector: () => null,
    addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
    dispatch(t, extra = {}) {
      const ev = Object.assign({ type: t, target: null, preventDefault() {}, stopPropagation() {} }, extra);
      for (const fn of (docListeners.get(t) || []).slice()) fn(ev);
      return ev;
    },
  };
  const winObj = {
    innerWidth: 1440,
    innerHeight: 900,
    getSelection: () => activeSel,
    matchMedia: (q) => ({ matches: touchMode && (q.includes("coarse") || q.includes("hover: none")) }),
    addEventListener(t, fn) { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
  };

  const sandbox = {
    window: winObj,
    document: docObj,
    navigator: { maxTouchPoints: 0 },
    performance: { now: () => fakeNow },
    getComputedStyle: () => ({ direction: "ltr" }),
    requestAnimationFrame: (fn) => { fn(); return 1; },
    cancelAnimationFrame: () => {},
    setTimeout: (fn, ms) => { const id = timerId++; timers.set(id, { at: fakeNow + (ms || 0), fn }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    $: (s) => byId[s] || null,
    view: "calico",
    SIDE_PAGE: false,
    current: "w1:p1",
    find: () => ({ actions: { fork: true } }),
    actsOf: (v) => v.actions,
    tx: (k, zh) => zh,
    openSideChat: (q) => { sideCalls.push(q); },
    superSearchOpen: false,
    replyTo: null,
    openInlineDecisionId: null,
    lastInlineFocusMeta: null,
    get activeThreadRoot() { return drawerOpen ? "e1" : null; },
    activeThreadAnchor: "",
    activeWorkerKey: "",
    tdDrawer,
    get drawerReplyTarget() { return drawerReply.target; },
    set drawerReplyTarget(v) { drawerReply.target = v; },
    get drawerReplyExcerpt() { return drawerReply.excerpt; },
    set drawerReplyExcerpt(v) { drawerReply.excerpt = v; },
    isLoginVisible: () => false,
    isDesktopDrawerViewport: () => !touchMode,
    narrow: () => touchMode,
    cleanSelectionQuoteText: (s) => String(s || "").replace(/\s+/g, " ").trim(),
    formatExcerptQuotes: (s) => s ? "“" + s + "”" : "",
    findChatEntryById: (id) => entries.find((e) => e.id === id) || null,
    allKnownEntries: () => entries,
    resolveQuoteEntryTopic: () => "Selection Share",
    setReply: (entry, opts) => { quoteCalls.push({ entryId: entry.id, opts }); },
    openShareCardForEntry: (entryId, opts) => { shareCalls.push({ entryId, opts }); },
    computeReplyThreads: () => ({ byId: new Map() }),
    resolveThread: () => null,
    updateThreadTargetBanner: () => {},
    Math, Number, String, Array, RegExp, parseInt,
  };
  vm.runInNewContext(appSrc.slice(start, end) + "\ninitSelectionQuoteReply();", sandbox);

  const advance = (ms) => {
    fakeNow += ms;
    for (const [id, item] of [...timers.entries()]) {
      if (item.at <= fakeNow) { timers.delete(id); item.fn(); }
    }
  };

  function makeRange(startNode, endNode, frag, rect = { top: 240, bottom: 264, left: 300, right: 560, width: 260, height: 24 }) {
    const r = {
      commonAncestorContainer: startNode === endNode ? startNode : (startNode.parentElement || startNode),
      startContainer: startNode,
      endContainer: endNode,
      startOffset: 0,
      endOffset: 1,
      getBoundingClientRect: () => rect,
      getClientRects: () => [rect],
      cloneContents: () => frag,
      cloneRange() { return makeRange(startNode, endNode, frag, rect); },
    };
    return r;
  }

  // 4a) Desktop: selection opens #sel-quote-pop with roving tabindex + Share click preserves Markdown
  const fragRich = makeEl("#fragment", {
    children: [
      makeEl("p", { children: ["Reuse the ", makeEl("strong", { children: ["floating bar"] }), "."] }),
      makeEl("ul", { children: [makeEl("li", { children: ["Keep ", makeEl("strong", { children: ["formatting"] })] })] }),
    ],
  });
  const rDesktop = makeRange(msg2Text.firstChild, msg2Text.lastChild, fragRich);
  activeSel = {
    isCollapsed: false, rangeCount: 1,
    toString: () => "Reuse the floating bar. Keep formatting",
    getRangeAt: () => rDesktop,
    removeAllRanges() { this.isCollapsed = true; this.rangeCount = 0; },
  };
  docObj.dispatch("pointerup");
  assert.equal(pop.classList.contains("is-open"), true, label + ": desktop selection opens #sel-quote-pop");
  assert.equal(popBtn.getAttribute("tabindex"), "0", label + ": desktop toolbar first button gets roving tabindex=0");
  assert.equal(popShareBtn.getAttribute("tabindex"), "-1", label + ": desktop toolbar second button starts at tabindex=-1");

  // ArrowRight moves focus to Share button
  popBtn.focus();
  pop.dispatch("keydown", { key: "ArrowRight" });
  assert.equal(activeElement === popShareBtn, true, label + ": ArrowRight moves toolbar focus to Share button");
  assert.equal(popShareBtn.getAttribute("tabindex"), "0", label + ": focused Share button becomes roving tab stop");

  // Click Share button
  popShareBtn.dispatch("pointerdown");
  popShareBtn.dispatch("click");
  assert.equal(shareCalls.length, 1, label + ": desktop Share click invokes openShareCardForEntry once");
  assert.equal(shareCalls[0].entryId, "e2", label + ": passes exact target entryId");
  assert.equal(extractMdFromShareCard(shareCalls[0].opts.selectionSnapshot), "Reuse the **floating bar**.\n\n- Keep **formatting**", label + ": snapshot serializes to preserved Markdown");
  assert.equal(pop.classList.contains("is-open"), false, label + ": closes floating pop after Share click");
  assert.equal(quoteCalls.length, 0, label + ": Share click never triggers quote reply");

  // 4b) Boundary: cross-message selection (msg1 -> msg2) stays closed
  const rCross = makeRange(msg1.firstChild, msg2Text.firstChild, makeEl("#fragment", { children: [makeText("cross")] }));
  activeSel = {
    isCollapsed: false, rangeCount: 1,
    toString: () => "minimal? Reuse",
    getRangeAt: () => rCross,
    removeAllRanges() { this.isCollapsed = true; this.rangeCount = 0; },
  };
  docObj.dispatch("pointerup");
  assert.equal(pop.classList.contains("is-open"), false, label + ": cross-message selection never opens toolbar");

  // 4c) Boundary: 1-char / empty selection stays closed
  const rTiny = makeRange(msg2Text.firstChild, msg2Text.firstChild, makeEl("#fragment", { children: [makeText("R")] }));
  activeSel = {
    isCollapsed: false, rangeCount: 1,
    toString: () => "R",
    getRangeAt: () => rTiny,
    removeAllRanges() { this.isCollapsed = true; this.rangeCount = 0; },
  };
  docObj.dispatch("pointerup");
  assert.equal(pop.classList.contains("is-open"), false, label + ": 1-char selection stays closed");

  // 4c2) A session's page: the bar quotes into its draft (below what is there, layout kept) and offers no share card
  const draft = { value: "note", focused: 0, setSelectionRange(a, b) { this.at = [a, b]; }, focus() { this.focused++; } };
  const paneForm = makeWidget("composer", "FORM"), extForm = makeWidget("x-composer", "FORM"), extDraft = { ...draft, value: "" };
  paneForm.offsetParent = {};
  byId["#composer"] = paneForm;
  byId["#x-composer"] = extForm;
  byId["#x-input"] = extDraft;
  sandbox.paneInput = draft;
  sandbox.viewScroller = () => chatBg;
  sandbox.location = { hash: "#/p/w1:p1" };
  sandbox.insertPastedText = (el, text) => { el.value += text; };
  const thread = makeWidget("thread", "DIV");
  const reply = makeEl("div", { cls: "msg assistant", children: [makeEl("pre", { children: ["server:\n  port: 8080"] })] });
  const reply2 = makeEl("div", { cls: "msg assistant", children: ["later"] });
  thread.appendChild(reply);
  thread.appendChild(reply2);
  const rect = { top: 240, bottom: 264, left: 300, right: 560, width: 260, height: 24 };
  const pickIn = (a, b, text) => {
    const r = makeRange(a, b, null, rect);
    activeSel = { isCollapsed: false, rangeCount: 1, toString: () => text, getRangeAt: () => r, removeAllRanges() { this.isCollapsed = true; this.rangeCount = 0; } };
    docObj.dispatch("pointerup");
    return pop.classList.contains("is-open");
  };
  const code = "server: \r\n  port: 8080\n\n\n\nend\n";
  assert.equal(pickIn(reply.firstChild, reply.firstChild, code), false, label + ": no session bar outside its page");
  sandbox.view = "pane";
  assert.equal(pickIn(reply.firstChild, reply2.firstChild, code), false, label + ": no bar across two session messages");
  paneForm.offsetParent = null;
  assert.equal(pickIn(reply.firstChild, reply.firstChild, code), false, label + ": no bar where the session takes no message");
  paneForm.offsetParent = {};
  assert.equal(pickIn(reply.firstChild, reply.firstChild, code) && popShareBtn.hidden, true, label + ": a session's bar has Quote alone");
  const top = parseInt(pop.style.top, 10);
  rect.top -= 60; rect.bottom -= 60;
  docObj.dispatch("scroll");
  assert.deepEqual([pop.classList.contains("is-open"), parseInt(pop.style.top, 10)], [true, top - 60], label + ": the session's bar goes along as the page scrolls itself");
  popBtn.dispatch("pointerdown");
  popBtn.dispatch("click");
  assert.equal(draft.value, "note\n\n> server:\n>   port: 8080\n>\n> end\n\n", label + ": quoted below the draft, line by line");
  assert.deepEqual([draft.at, draft.focused, quoteCalls.length, pop.classList.contains("is-open")], [[4, 4], 1, 0, false], label + ": added at the end, ready to type");
  assert.equal(pickIn(reply.firstChild, reply.firstChild, code) && !popSideBtn.hidden, true, label + ": a session that forks can be asked beside");
  popSideBtn.dispatch("pointerdown");
  popSideBtn.dispatch("click");
  assert.deepEqual([sideCalls, draft.value.endsWith("end\n\n")], [[code], true], label + ": the side chat gets the text, the draft does not");
  const xThread = makeWidget("x-thread", "DIV"), xReply = makeEl("div", { cls: "msg assistant", children: ["outside"] });
  xThread.appendChild(xReply);
  sandbox.view = "ext";
  assert.equal(pickIn(xReply.firstChild, xReply.firstChild, "outside"), false, label + ": no bar on an outside session that takes no message");
  extForm.offsetParent = {};
  assert.equal(pickIn(xReply.firstChild, xReply.firstChild, "outside") && popSideBtn.hidden, true, label + ": an outside session has Quote, but no side chat");
  sandbox.closeSelectionBar();
  assert.equal(pop.classList.contains("is-open"), false, label + ": a page changed in place closes it");
  pickIn(xReply.firstChild, xReply.firstChild, "outside");
  popBtn.dispatch("pointerdown");
  popBtn.dispatch("click");
  assert.deepEqual([extDraft.value, draft.focused], ["> outside\n\n", 1], label + ": quoted into its own draft");
  sandbox.view = "calico";
  activeSel = { isCollapsed: false, rangeCount: 1, toString: () => "Reuse the floating bar", getRangeAt: () => rDesktop, removeAllRanges() {} };
  docObj.dispatch("pointerup");
  assert.equal(pop.classList.contains("is-open") && !popShareBtn.hidden, true, label + ": the main chat keeps Share");

  // 4d) Mobile touch: iOS WebKit selection collapse between touchstart and touchend on #sel-quote-bar-share
  touchMode = true;
  advance(600);
  const fragMobile = makeEl("#fragment", { children: [makeEl("p", { children: ["Keep ", makeEl("strong", { children: ["formatting"] })] })] });
  const rMobile = makeRange(msg2Text.firstChild, msg2Text.firstChild, fragMobile);
  activeSel = {
    isCollapsed: false, rangeCount: 1,
    toString: () => "Keep formatting",
    getRangeAt: () => rMobile,
    removeAllRanges() { this.isCollapsed = true; this.rangeCount = 0; },
  };
  docObj.dispatch("selectionchange");
  advance(120);
  assert.equal(mainBar.classList.contains("is-open"), true, label + ": touch selection opens #sel-quote-bar");
  assert.equal(mainBarBtn.getAttribute("tabindex"), "0", label + ": touch bar quote button focusable");
  assert.equal(mainBarShareBtn.getAttribute("tabindex"), "0", label + ": touch bar share button focusable");

  // Press share button; WebKit collapses selection before touchend & synthetic click
  docObj.dispatch("touchstart", { target: mainBarShareBtn });
  mainBarShareBtn.dispatch("touchstart", { target: mainBarShareBtn, touches: [{ clientX: 340, clientY: 740 }] });
  activeSel.isCollapsed = true;
  activeSel.rangeCount = 0;
  docObj.dispatch("selectionchange");
  assert.equal(mainBar.classList.contains("is-open"), true, label + ": bar stays locked during touch press");
  mainBarShareBtn.dispatch("touchend", { target: mainBarShareBtn, changedTouches: [{ clientX: 341, clientY: 740 }] });
  mainBarShareBtn.dispatch("click", { target: mainBarShareBtn });
  assert.equal(shareCalls.length, 2, label + ": mobile share triggers once (synthetic click deduped)");
  assert.equal(extractMdFromShareCard(shareCalls[1].opts.selectionSnapshot), "Keep **formatting**", label + ": mobile share keeps captured Markdown across WebKit collapse");
  assert.equal(quoteCalls.length, 0, label + ": tapping share button inside bar never leaks to bar container quote handler");

  // 4e) Thread drawer touch bar share button
  drawerOpen = true;
  tdDrawer.hidden = false;
  advance(600);
  const fragTd = makeEl("#fragment", { children: [makeEl("p", { children: ["Drawer ", makeEl("code", { children: ["excerpt"] })] })] });
  const rTd = makeRange(tdNode2Text.firstChild, tdNode2Text.firstChild, fragTd);
  activeSel = {
    isCollapsed: false, rangeCount: 1,
    toString: () => "Drawer excerpt",
    getRangeAt: () => rTd,
    removeAllRanges() { this.isCollapsed = true; this.rangeCount = 0; },
  };
  docObj.dispatch("selectionchange");
  advance(120);
  assert.equal(tdBar.classList.contains("is-open"), true, label + ": drawer selection opens #td-sel-quote-bar");
  tdBarShareBtn.dispatch("touchstart", { target: tdBarShareBtn, touches: [{ clientX: 320, clientY: 720 }] });
  tdBarShareBtn.dispatch("touchend", { target: tdBarShareBtn, changedTouches: [{ clientX: 320, clientY: 720 }] });
  tdBarShareBtn.dispatch("click", { target: tdBarShareBtn });
  assert.equal(shareCalls.length, 3, label + ": drawer share triggers once");
  assert.equal(shareCalls[2].entryId, "e2", label + ": drawer share targets drawer entry");
  assert.equal(extractMdFromShareCard(shareCalls[2].opts.selectionSnapshot), "Drawer \x60excerpt\x60", label + ": drawer share preserves inline code");
}

runSelectionRuntime("web/app.js", webAppJS);

// ─── 5. Share-card modal excerpt mode, context switching, coats & PNG pipeline ───
function runShareCardSelectionTests(label, shareSrc) {
  function makeCanvas() {
    const fills = [];
    const texts = [];
    return {
      width: 0, height: 0, _fills: fills, _texts: texts,
      getContext() {
        return {
          scale() {}, translate() {}, save() {}, restore() {}, beginPath() {}, moveTo() {}, lineTo() {},
          quadraticCurveTo() {}, bezierCurveTo() {}, arc() {}, closePath() {}, stroke() {}, fill() {}, clip() {},
          rect() {}, fillRect(x, y, w, h) { fills.push([x, y, w, h]); }, strokeRect() {}, clearRect() {},
          setLineDash() {}, drawImage() {},
          measureText(s) { return { width: Array.from(String(s || "")).length * 8 }; },
          fillText(s) { texts.push(String(s || "")); },
          set fillStyle(v) { this._fs = v; }, get fillStyle() { return this._fs; },
          set strokeStyle(v) { this._ss = v; }, get strokeStyle() { return this._ss; },
          set font(v) { this._f = v; }, get font() { return this._f; },
        };
      },
      toBlob(cb) { cb(new Blob([new Uint8Array([137, 80, 78, 71, 13, 10, 26, 10])], { type: "image/png" })); },
      toDataURL() { return "data:image/png;base64,iVBORw0KGgo="; },
    };
  }

  let lang = "zh";
  const zhDict = {}, enDict = {};
  const els = new Map();
  let lastCanvas = null;

  function makeModalNode(tag, id = "", cls = "", attrs = {}) {
    const n = makeEl(tag, { id, cls, attrs });
    n.listeners = new Map();
    n.checked = !!attrs.checked;
    n.open = false;
    n.addEventListener = (t, fn) => { if (!n.listeners.has(t)) n.listeners.set(t, []); n.listeners.get(t).push(fn); };
    n.dispatch = (t, extra = {}) => {
      const ev = Object.assign({ type: t, target: n, preventDefault() {}, stopPropagation() {} }, extra);
      for (const fn of (n.listeners.get(t) || []).slice()) fn(ev);
    };
    n.showModal = () => { n.open = true; };
    n.close = () => { n.open = false; n.dispatch("close"); };
    if (id) els.set("#" + id, n);
    return n;
  }

  // Build real modal control skeleton matching SHARE_CARD_MODAL_HTML
  const modal = makeModalNode("DIALOG", "share-card-modal", "sc-sheet");
  const titleEl = makeModalNode("H2", "sc-modal-title");
  const themePill = makeModalNode("SPAN", "sc-theme-pill");
  const closeBtn = makeModalNode("BUTTON", "sc-modal-close");
  const btnWithQ = makeModalNode("BUTTON", "", "sc-seg-btn", { "data-sc-ctx": "with-q" }); btnWithQ.dataset.scCtx = "with-q";
  const btnReply = makeModalNode("BUTTON", "", "sc-seg-btn", { "data-sc-ctx": "reply-only" }); btnReply.dataset.scCtx = "reply-only";
  const btnMulti = makeModalNode("BUTTON", "", "sc-seg-btn", { "data-sc-ctx": "multi" }); btnMulti.dataset.scCtx = "multi";
  const selStrip = makeModalNode("DIV", "sc-sel-strip", "sc-sel-strip", { hidden: true }); selStrip.hidden = true;
  const selStripTxt = makeModalNode("SPAN", "sc-sel-strip-txt", "sc-sel-strip-txt");
  const selScopeBtn = makeModalNode("BUTTON", "sc-sel-scope-toggle", "sc-link-btn");
  selStrip.appendChild(selStripTxt); selStrip.appendChild(selScopeBtn);
  const multiBox = makeModalNode("DIV", "sc-multi-box", "sc-multi-box"); multiBox.hidden = true;
  const multiHint = makeModalNode("P", "sc-multi-hint");
  const multiList = makeModalNode("DIV", "sc-multi-list");
  multiBox.appendChild(multiHint); multiBox.appendChild(multiList);
  const optEyebrow = makeModalNode("INPUT", "sc-opt-eyebrow", "", { checked: true });
  const optHideUser = makeModalNode("INPUT", "sc-opt-hide-user");
  const optSanitize = makeModalNode("INPUT", "sc-opt-sanitize");
  const optStamp = makeModalNode("INPUT", "sc-opt-stamp", "", { checked: true });
  const redactCounter = makeModalNode("SPAN", "sc-redact-counter");
  const redactReset = makeModalNode("BUTTON", "sc-redact-reset");
  const stageTip = makeModalNode("SPAN", "sc-stage-tip-text");
  const pngView = makeModalNode("DIV", "sc-png-view");
  const pngNotice = makeModalNode("P", "sc-png-notice"); pngNotice.hidden = true;
  const pngImg = makeModalNode("IMG", "sc-png-img");
  const pngMeta = makeModalNode("SPAN", "sc-png-meta");
  const liveCard = makeModalNode("ARTICLE", "sc-live-card"); liveCard.hidden = true;
  const previewToggle = makeModalNode("BUTTON", "sc-preview-toggle");
  const downloadBtn = makeModalNode("BUTTON", "sc-download-btn");
  const copyBtn = makeModalNode("BUTTON", "sc-copy-btn");
  const copyLbl = makeModalNode("SPAN", "sc-copy-btn-label");
  copyBtn.appendChild(copyLbl);
  for (const child of [titleEl, themePill, closeBtn, btnWithQ, btnReply, btnMulti, selStrip, multiBox, optEyebrow, optHideUser, optSanitize, optStamp, redactCounter, redactReset, stageTip, pngView, pngNotice, pngImg, pngMeta, liveCard, previewToggle, downloadBtn, copyBtn]) {
    modal.appendChild(child);
  }

  const rootDataset = { theme: "light", coat: "border-calico", font: "sans" };
  const doc = {
    documentElement: { dataset: rootDataset },
    body: { appendChild() {} },
    querySelector: (sel) => (sel === "#share-card-modal" ? modal : (els.get(sel) || modal.querySelector(sel))),
    querySelectorAll: (sel) => modal.querySelectorAll(sel),
    createElement(tag) {
      if (String(tag).toLowerCase() === "canvas") { lastCanvas = makeCanvas(); return lastCanvas; }
      return makeModalNode(tag);
    },
  };

  const clipboardWrites = [];
  const ctx = {
    window: null, globalThis: null, document: doc,
    navigator: { userAgent: "Mozilla/5.0", clipboard: { write(items) { clipboardWrites.push(items); return Promise.resolve(); } } },
    ClipboardItem: function ClipboardItem(map) { this.map = map; },
    isSecureContext: true,
    matchMedia: () => ({ matches: false }),
    CalicoI18n: {
      D: { zh: zhDict, en: enDict },
      getLang: () => lang,
      t: (k, vars, fb) => {
        const d = lang === "en" ? enDict : zhDict;
        const tpl = Object.prototype.hasOwnProperty.call(d, k) ? d[k] : (fb || k);
        return !vars ? tpl : tpl.replace(/\{([a-zA-Z0-9_]+)\}/g, (m, key) => (vars[key] !== undefined ? String(vars[key]) : m));
      },
      applyDOM() {},
    },
    URL: { createObjectURL: () => "blob:mock", revokeObjectURL() {} },
    Blob, Uint8Array, Math, Date, JSON, Set, Map, RegExp, Promise, setTimeout, clearTimeout,
    addEventListener() {},
  };
  ctx.window = ctx; ctx.globalThis = ctx;
  vm.runInNewContext(shareSrc, ctx, { filename: label });

  const SC = ctx.__calicoShareCard;
  const entries = [
    { id: "u1", role: "user", at: "2026-12-19T10:00:00Z", text: "Why keep selection sharing inside the existing card?" },
    { id: "a1", role: "calico", at: "2026-12-19T10:01:00Z", re: { entry: "u1" }, text: "Intro paragraph.\n\n**Key rule**: reuse one pipeline with \x60/home/alice/secret\x60.\n\n- Keep CSS lean\n- Keep exports fast\n\nClosing remarks." },
    { id: "a2", role: "calico", at: "2026-12-19T10:05:00Z", text: "Standalone announcement without a linked prompt." },
  ];
  SC.init({
    getContext: (id) => ({
      target: entries.find((e) => e.id === id),
      entries,
      thread: null,
      topic: "KISS Design",
      assistantName: "Calico",
      userLabel: "我",
    }),
    toast() {},
  });

  // 5a) Open Calico reply with structured selection -> defaults to excerpt-only ("仅摘录"), renders ONLY excerpt
  const selMd = "**Key rule**: reuse one pipeline with \x60/home/alice/secret\x60.\n\n- Keep CSS lean\n- Keep exports fast";
  assert.equal(SC.open("a1", { selectionText: selMd }), true, label + ": opens share card with selectionText");
  assert.equal(SC._test.state.contextMode, "reply-only", label + ": selection mode defaults to reply-only (excerpt only)");
  assert.equal(SC._test.state.selectionActive, true, label + ": selectionActive starts true");
  assert.equal(btnReply.textContent, "仅摘录", label + ": ZH excerpt-only button label");
  assert.equal(btnWithQ.disabled, false, label + ": linked Calico reply enables with-q button");
  assert.equal(selStrip.hidden, false, label + ": selection scope strip is visible");
  assert.equal(selScopeBtn.textContent, "切回完整消息", label + ": offers one-click switch to full message");

  let model = SC._test.buildRenderModel(SC._test.state.bundle, SC._test.state);
  assert.equal(model.isSelectionExcerpt, true, label + ": model marks selection excerpt");
  assert.equal(model.messages.length, 1, label + ": excerpt-only renders single message");
  assert.equal(model.eyebrowMeta.includes("精选摘录"), true, label + ": eyebrow meta includes restrained excerpt badge");
  const domExcerpt = SC._test.buildDomCardHtml(model);
  assert.equal(domExcerpt.includes("Key rule") && domExcerpt.includes("Keep CSS lean"), true, label + ": DOM card renders selected markdown structure");
  assert.equal(domExcerpt.includes("Intro paragraph") || domExcerpt.includes("Closing remarks"), false, label + ": unselected parts of full message excluded");

  // Auto-sanitize masks path inside selected excerpt
  optSanitize.checked = true;
  modal.dispatch("change", { target: optSanitize });
  const domSan = SC._test.buildDomCardHtml(SC._test.buildRenderModel(SC._test.state.bundle, SC._test.state));
  assert.equal(domSan.includes("/home/alice/secret"), false, label + ": auto-sanitize still masks sensitive paths in excerpt");

  // 5b) Switch to "含提问" -> renders original user prompt + selected excerpt
  modal.dispatch("click", { target: btnWithQ });
  assert.equal(SC._test.state.contextMode, "with-q", label + ": switches to with-q");
  model = SC._test.buildRenderModel(SC._test.state.bundle, SC._test.state);
  assert.equal(model.isSelectionExcerpt, true, label + ": with-q keeps selection excerpt active");
  assert.equal(model.messages.length, 2, label + ": with-q renders prompt + excerpt");
  assert.equal(model.eyebrowMeta.includes("问答 · 精选摘录"), true, label + ": eyebrow shows Q&A selection meta");
  const domWithQ = SC._test.buildDomCardHtml(model);
  assert.equal(domWithQ.includes("Why keep selection sharing") && domWithQ.includes("Keep CSS lean"), true, label + ": contains both prompt and selected excerpt");
  assert.equal(domWithQ.includes("Closing remarks"), false, label + ": still excludes unselected text in with-q");

  // 5c) Toggle to full message & restore back losslessly
  SC._test.state.redactedIds.add("sel-a1-b0");
  modal.dispatch("click", { target: selScopeBtn });
  assert.equal(SC._test.state.selectionActive, false, label + ": clicking strip switches to full message");
  assert.equal(SC._test.state.redactedIds.size, 0, label + ": clears stale excerpt redaction IDs on scope switch");
  assert.equal(btnReply.textContent, "仅回复", label + ": full-message mode restores standard Reply-only label");
  assert.equal(selScopeBtn.textContent, "恢复所选摘录", label + ": strip offers lossless restore to selection");
  const domFull = SC._test.buildDomCardHtml(SC._test.buildRenderModel(SC._test.state.bundle, SC._test.state));
  assert.equal(domFull.includes("Intro paragraph") && domFull.includes("Closing remarks"), true, label + ": full message restored completely");

  modal.dispatch("click", { target: selScopeBtn });
  assert.equal(SC._test.state.selectionActive, true, label + ": restores selection excerpt");
  assert.equal(btnReply.textContent, "仅摘录", label + ": restores excerpt-only label");

  // 5d) Multi-select uses full messages and strip returns cleanly to excerpt-only
  modal.dispatch("click", { target: btnMulti });
  assert.equal(SC._test.state.contextMode, "multi", label + ": switches to multi mode");
  model = SC._test.buildRenderModel(SC._test.state.bundle, SC._test.state);
  assert.equal(model.isSelectionExcerpt, false, label + ": multi mode uses full messages");
  modal.dispatch("click", { target: selScopeBtn });
  assert.equal(SC._test.state.contextMode === "reply-only" && SC._test.state.selectionActive, true, label + ": strip returns from multi to excerpt-only");

  // 5e) Short Calico excerpt activates Pull-Quote Monograph + Canvas PNG + Safari ClipboardItem
  assert.equal(SC.open("a1", { selectionText: "Good software removes friction quietly." }), true);
  model = SC._test.buildRenderModel(SC._test.state.bundle, SC._test.state);
  assert.equal(model.shortMode, true, label + ": short Calico selection activates pull-quote monograph");
  assert.equal(lastCanvas && lastCanvas._texts.some((t) => t.includes("精选摘录")), true, label + ": Canvas PNG renders restrained selection mark");
  assert.equal(SC.copyImage(), true, label + ": Safari synchronous ClipboardItem copy works in selection mode");
  assert.equal(clipboardWrites.length, 1, label + ": clipboard write invoked synchronously");

  // 5f) User's own message selection -> disables with-q button with user-self tooltip
  assert.equal(SC.open("u1", { selectionText: "keep selection sharing minimal" }), true);
  assert.equal(SC._test.state.contextMode, "reply-only", label + ": user-self selection stays in reply-only");
  assert.equal(btnWithQ.disabled, true, label + ": user-self selection disables with-q");
  assert.equal(btnWithQ.getAttribute("title"), "自己的消息无关联提问", label + ": user-self tooltip explains why with-q is disabled");

  // 5g) Unlinked Calico message selection -> disables with-q button
  assert.equal(SC.open("a2", { selectionText: "Standalone announcement" }), true);
  assert.equal(btnWithQ.disabled, true, label + ": unlinked Calico message disables with-q");
  assert.equal(btnWithQ.getAttribute("title"), "当前消息无关联提问", label + ": unlinked tooltip explains why with-q is disabled");

  // 5h) Bilingual EN switch updates selection UI live
  lang = "en";
  SC.onLangChange();
  assert.equal(btnReply.textContent, "Excerpt only", label + ": EN switch updates excerpt-only button");
  assert.equal(selScopeBtn.textContent, "Use full message", label + ": EN switch updates scope toggle");
  assert.equal(btnWithQ.getAttribute("title"), "No linked prompt for this message", label + ": EN switch updates disabled tooltip");

  // 5i) All 6 coats x light/dark render clean Canvas PNG in selection mode
  for (const coat of ["border-calico", "shiba", "husky", "russian-blue", "ragdoll", "black-cat"]) {
    for (const theme of ["light", "dark"]) {
      rootDataset.coat = coat;
      rootDataset.theme = theme;
      const m = SC._test.buildRenderModel(SC._test.state.bundle, SC._test.state);
      const rendered = SC._test.renderShareCanvas(m);
      assert.equal(rendered.width > 0 && rendered.height > 0, true, label + ": renders PNG for " + coat + "/" + theme);
    }
  }

  // 5j) Normal open(entryId) resets selection state & hides strip
  lang = "zh";
  assert.equal(SC.open("a1"), true, label + ": normal message open succeeds");
  assert.equal(SC._test.state.selectionActive, false, label + ": normal open resets selectionActive");
  assert.equal(SC._test.state.selectionText, "", label + ": normal open clears selectionText");
  assert.equal(selStrip.hidden, true, label + ": normal open hides selection scope strip");
  assert.equal(SC._test.state.contextMode, "with-q", label + ": normal open preserves default with-q behavior");
}

runShareCardSelectionTests("web/share-card.js", webShareJS);

console.log("ALL_SELECTION_SHARE_CARD_TESTS_OK");
`

	out, err := runNodeScript(t, "", script, appJSPath, appCSSPath)
	if err != nil {
		t.Fatalf("selection share card test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_SELECTION_SHARE_CARD_TESTS_OK") {
		t.Fatalf("missing completion marker:\n%s", string(out))
	}
}
