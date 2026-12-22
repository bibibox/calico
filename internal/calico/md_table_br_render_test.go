package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestMarkdownTableAndSafeLineBreakContracts(t *testing.T) {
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

// ─── 1. Static CSS Contracts (web/app.css) ───
{
  const name = "web/app.css", src = cssSrc;
  // 1a) Standalone wide file reader (#/file?path=...) must reset grid-column to 1
  // so .app > .main { grid-column: 2 } from desktop/tablet sidebar layout never shifts the page right.
  const rfMatch = src.match(/body\.reading-file\s+\.main\s*\{([^}]*)\}/);
  assert.ok(rfMatch, name + " must define body.reading-file .main rule");
  assert.ok(
    /grid-column\s*:\s*1\s*!important/.test(rfMatch[1]) && /grid-row\s*:\s*1\s*!important/.test(rfMatch[1]),
    name + " body.reading-file .main must pin grid-column: 1 !important; grid-row: 1 !important"
  );

  // 1b) Legacy .rv-md .md-table high-specificity width/padding overrides must not fight .md-table-card.
  assert.ok(!src.includes(".rv-md .md-table td { max-width: 34em; }"), name + " must remove legacy .rv-md .md-table 34em override");
  assert.ok(!src.includes(".rv-md .md-table th:first-child, .rv-md .md-table td:first-child { padding-left: 14px;"), name + " must remove legacy .rv-md .md-table first-child padding/min-width override");
  assert.ok(src.includes(".rv-md .md-table-card { margin: 16px 0 22px; }"), name + " must apply clean vertical rhythm on .rv-md .md-table-card");

  // 1c) Default .md-table-card table fits 100% container width and wraps naturally;
  // only wide 7+ col tables (or 4+/5+/6+ col tables in narrower containers) switch to width: max-content.
  const baseTableMatch = src.match(/\.md-table-card\s+table\s*\{([^}]*)\}/);
  assert.ok(baseTableMatch, name + " must define base .md-table-card table rule");
  assert.ok(
    /table-layout\s*:\s*auto\s*;/.test(baseTableMatch[1]) &&
      /width\s*:\s*100%\s*;/.test(baseTableMatch[1]) &&
      !/width\s*:\s*max-content/.test(baseTableMatch[1]),
    name + " base .md-table-card table must use width: 100% instead of width: max-content"
  );

  const baseCellMatch = src.match(/\.md-table-card\s+th,\s*\.md-table-card\s+td\s*\{([^}]*)\}/);
  assert.ok(baseCellMatch, name + " must define base .md-table-card th, td rule");
  assert.ok(/overflow-wrap\s*:\s*anywhere\s*;/.test(baseCellMatch[1]), name + " base table cells must allow overflow-wrap: anywhere");

  const headCellMatch = src.match(/\.md-table-card\s+thead\s+th\s*\{([^}]*)\}/);
  assert.ok(headCellMatch, name + " must define .md-table-card thead th rule");
  assert.ok(
    /white-space\s*:\s*normal\s*;/.test(headCellMatch[1]) && !/white-space\s*:\s*nowrap/.test(headCellMatch[1]),
    name + " base .md-table-card thead th must allow wrapping instead of forcing nowrap"
  );

  // 7+ col tables globally, and 6+/5+/4+ col tables in narrower container queries & mobile
  assert.ok(
    src.includes('.md-table-card:not([data-cols="1"]):not([data-cols="2"]):not([data-cols="3"]):not([data-cols="4"]):not([data-cols="5"]):not([data-cols="6"]) table'),
    name + " 7+ column wide tables must opt into width: max-content horizontal scroll"
  );
  assert.ok(src.includes("@container (max-width: 780px)"), name + " must define 780px container threshold for 6+ col tables");
  assert.ok(src.includes("@container (max-width: 640px)"), name + " must define 640px container threshold for 5+ col tables");
  assert.ok(src.includes("@container (max-width: 520px)"), name + " must define 520px container threshold for 4+ col tables");
}

{
  const name = "web/app.js", src = appSrc;
  assert.ok(src.includes("MD_BR_RE"), name + " must define safe MD_BR_RE whitelist");
  assert.ok(src.includes("extractTableCellText"), name + " must use extractTableCellText for <br>-aware table copy");
}

// ─── 2. Runtime VM Verification of mdRender, plainLine & extractTableRows ───
function loadApp() {
  const noop = () => {};
  const stubEl = () => ({
    hidden: false,
    className: "",
    dataset: {},
    style: { setProperty: noop },
    classList: { add: noop, remove: noop, toggle: noop, contains: () => false },
    setAttribute: noop,
    getAttribute: () => "",
    addEventListener: noop,
    removeEventListener: noop,
    querySelector: () => stubEl(),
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
  });
  const doc = {
    documentElement: stubEl(),
    body: stubEl(),
    hidden: false,
    createElement: () => stubEl(),
    getElementById: () => stubEl(),
    querySelector: () => stubEl(),
    querySelectorAll: () => [],
    addEventListener: noop,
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
    fetch: () => Promise.reject(new Error("no network")),
    innerWidth: 1440,
    innerHeight: 900,
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  const marker = "  boot();\n})();";
  assert.ok(appSrc.includes(marker), "expected boot() tail in web/app.js");
  const instrumented = appSrc.replace(marker, "  globalThis.__t = { mdRender, plainLine, extractTableRows };\n})();");
  vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
  return ctx.__t;
}

const { mdRender, plainLine, extractTableRows } = loadApp();

// 2a) Table cells & headers safely render <br>, <br/>, <br />, and case variants as <br>
{
  const tableMd = [
    "| 维度 | 核心信号<br>（摘要） | 重点核查项 |",
    "| --- | --- | --- |",
    "| 背景与排期 | 第一段说明。<br>第二段说明。 | ① 第一条核查。<br>② 第二条核查。<br/>③ 第三条核查。<br />④ 大写变体。<BR><BR />⑤ 完成 |",
    "| 协作与落地 | **加粗首行**<br>**加粗次行** | 查看 https://example.com/report<br>以及 /tmp/notes.md<br>与 [多行<br/>链接](https://example.com/doc) |",
  ].join("\n");

  const html = mdRender(tableMd);
  assert.ok(html.includes('class="md-table-card" data-table-card data-cols="3"'), "3-col table card renders cleanly");
  assert.ok(html.includes("核心信号<br>（摘要）"), "table header <br> renders as line break: " + html);
  assert.ok(
    html.includes("① 第一条核查。<br>② 第二条核查。<br>③ 第三条核查。<br>④ 大写变体。<br><br>⑤ 完成"),
    "all <br>/<br/>/<br />/<BR>/<BR /> variants normalize to <br>: " + html
  );
  assert.ok(!html.includes("&lt;br"), "no literal escaped <br> should leak outside code/escapes: " + html);
  assert.ok(html.includes("<strong>加粗首行</strong><br><strong>加粗次行</strong>"), "bold around <br> renders cleanly: " + html);
  assert.ok(
    html.includes('href="https://example.com/report"') && html.includes("</a><br>以及"),
    "bare URL immediately before <br> terminates cleanly without eating <br>: " + html
  );
  assert.ok(
    html.includes('data-path="/tmp/notes.md"') && html.includes("</a><br>与"),
    "file path immediately before <br> terminates cleanly without eating <br>: " + html
  );
  assert.ok(
    html.includes('href="https://example.com/doc"') && html.includes(">多行<br>链接</a>"),
    "link label <br/> renders cleanly without leaking into href: " + html
  );
}

// 2b) Regular inline prose, lists, quotes, headings & bold spanning <br>
{
  const prose = [
    "段落首行<br>段落次行<br />段落三行",
    "",
    "- 列表项 A<br/>列表补充",
    "- **跨行<br>加粗文本**",
    "",
    "> [!NOTE] 提示<br>补充",
    "> 引用正文<br />第二行",
  ].join("\n");
  const html = mdRender(prose);
  assert.ok(html.includes("<p>段落首行<br>段落次行<br>段落三行</p>"), "paragraph <br> renders: " + html);
  assert.ok(html.includes("<li>列表项 A<br>列表补充</li>"), "list item <br/> renders: " + html);
  assert.ok(html.includes("<strong>跨行<br>加粗文本</strong>"), "bold spanning <br> renders: " + html);
  assert.ok(html.includes("提示<br>补充") && html.includes("引用正文<br>第二行"), "callout <br> renders: " + html);
}

// 2c) Code spans, fenced code blocks & backslash escapes keep literal <br>
{
  const codeAndEsc = [
    "行内代码 \x60<br>\x60 与 \x60<br />\x60 和转义 \\<br\\> 与 \\<br>。",
    "",
    "\x60\x60\x60html",
    "<div>a<br>b<br />c</div>",
    "\x60\x60\x60",
    "",
    "链接里的代码 [\x60<br>\x60](https://example.com/code)",
  ].join("\n");
  const html = mdRender(codeAndEsc);
  assert.ok(html.includes("<code>&lt;br&gt;</code>"), "inline code <br> stays literal escaped: " + html);
  assert.ok(html.includes("<code>&lt;br /&gt;</code>"), "inline code <br /> stays literal escaped: " + html);
  assert.ok(html.includes("转义 &lt;br&gt; 与 &lt;br&gt;。"), "backslash-escaped <br> stays literal: " + html);
  assert.ok(html.includes("&lt;br&gt;") && html.includes("&lt;br /&gt;"), "fenced code <br> stays escaped");
  assert.ok(!html.includes("<p>行内代码 <br>"), "inline code must never become raw <br>");
  assert.ok(html.includes('><code>&lt;br&gt;</code></a>'), "inline code <br> inside link label stays escaped: " + html);
}

// 2d) Strict XSS resistance: zero attributes on <br>, zero arbitrary HTML tags
{
  const payloads = [
    "<script>alert(1)</script>",
    "<img src=x onerror=alert(1)>",
    "<svg onload=alert(1)>",
    "<br onclick=\"alert(1)\">",
    "<br/onerror=alert(1)>",
    "<br style=\"position:fixed\">",
    "<br id=x>",
    "<br><script>alert(2)</script><br/><img src=x onerror=alert(3)>",
    "| 列1 | 列2 |\n| --- | --- |\n| <br onclick=alert(1)> | 正常<br><img src=x onerror=alert(1)><script>x</script> |",
  ];
  for (const p of payloads) {
    const html = mdRender(p);
    const contentHtml = html.includes("<table>") ? html.slice(html.indexOf("<table>")) : html;
    assert.ok(!/<script\b/i.test(html), "script tag must be escaped for payload: " + p + "\nGOT: " + html);
    assert.ok(!/<img\b/i.test(html), "img tag must be escaped for payload: " + p + "\nGOT: " + html);
    assert.ok(!/<svg\b/i.test(contentHtml), "svg tag must be escaped in content for payload: " + p + "\nGOT: " + html);
    assert.ok(!/<br\s+[^>]*>/i.test(html), "no <br> with attributes may ever be emitted: " + p + "\nGOT: " + html);
    assert.ok(!/<[^>]*\bon(?:click|error|load|mouseover)\s*=/i.test(html), "no raw event handler attribute inside HTML tags: " + p + "\nGOT: " + html);
  }
  const mixed = mdRender("正常<br><script>alert(1)</script><br />安全");
  assert.ok(mixed.includes("正常<br>&lt;script&gt;alert(1)&lt;/script&gt;<br>安全"), "safe <br> renders while adjacent <script> remains escaped: " + mixed);
}

// 2e) plainLine & extractTableRows handle <br> cleanly
{
  assert.equal(plainLine("第一点。<br>第二点。<br />第三点"), "第一点。 第二点。 第三点");
  assert.equal(plainLine("保留转义 \\<br\\> 标签"), "保留转义 <br> 标签");

  const textNode = (v) => ({ nodeType: 3, nodeValue: v });
  const brNode = () => ({ nodeType: 1, tagName: "BR", childNodes: [] });
  const strongNode = (v) => ({ nodeType: 1, tagName: "STRONG", childNodes: [textNode(v)] });
  const cellA = {
    style: { textAlign: "" },
    textContent: "A",
    querySelector: () => null,
    childNodes: [textNode("A")],
  };
  const cellB = {
    style: { textAlign: "" },
    textContent: "第一行第二行",
    querySelector: (s) => (s === "br" ? brNode() : null),
    childNodes: [textNode("第一行"), brNode(), strongNode("第二行")],
  };
  const fakeTable = {
    querySelectorAll: (s) => (s === "tr" ? [{ children: [cellA, cellB] }] : []),
  };
  const tsv = extractTableRows(fakeTable, "tsv");
  assert.equal(JSON.stringify(tsv.rows), JSON.stringify([["A", "第一行 第二行"]]), "TSV copy joins <br> with a space");
  const mdCopy = extractTableRows(fakeTable, "md");
  assert.equal(JSON.stringify(mdCopy.rows), JSON.stringify([["A", "第一行<br>第二行"]]), "Markdown copy preserves <br> inside table cells");
}

console.log("ALL_MD_TABLE_BR_TESTS_PASSED");
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("node md table & <br> test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_MD_TABLE_BR_TESTS_PASSED") {
		t.Fatalf("unexpected node test output:\n%s", string(out))
	}
}
