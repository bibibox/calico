package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMarkdownTableSingleDashSeparators verifies that GFM single-dash table
// delimiter cells (such as `| :-: |`, `| - |`, `| -: |`, `| :- |`) render as
// proper HTML tables in mdRender, preserve table state in streaming splits,
// format cleanly in plain-text chat copy and share-card parsing, and never
// misclassify non-table pipe lines or dash-only lines as tables.
func TestMarkdownTableSingleDashSeparators(t *testing.T) {
	t.Parallel()

	appJS := string(AppJS())
	shareCardBytes, err := os.ReadFile("share-card.js")
	if err != nil {
		t.Fatalf("read web/share-card.js: %v", err)
	}

	// 1. Static contracts across web sources.
	for _, pair := range []struct {
		name string
		src  string
	}{
		{"web/app.js", appJS},
		{"web/share-card.js", string(shareCardBytes)},
	} {
		if strings.Contains(pair.src, ":?-{2,}:?") {
			t.Fatalf("%s still contains legacy :?-{2,}:? separator regex", pair.name)
		}
	}
	for _, pair := range []struct {
		name string
		src  string
	}{
		{"web/app.js", appJS},
	} {
		if !strings.Contains(pair.src, `const isSep = (row) => /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/.test(row) && row.includes("-");`) {
			t.Fatalf("%s missing GFM single-dash isSep with row.includes(\"-\") guard", pair.name)
		}
		if !strings.Contains(pair.src, `if (line.includes("|") && li + 1 < lines.length && isSep(lines[li + 1]) && lines[li + 1].includes("|")) {`) {
			t.Fatalf("%s missing lines[li + 1].includes(\"|\") guard on table detection", pair.name)
		}
		if !strings.Contains(pair.src, `const STREAM_TABLE_SEP_RE = /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/;`) {
			t.Fatalf("%s missing GFM single-dash STREAM_TABLE_SEP_RE", pair.name)
		}
	}

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	if err := os.WriteFile(appJSPath, []byte(appJS), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const shareCardSrc = fs.readFileSync(path.join(process.cwd(), "web", "share-card.js"), "utf8");

function makeStubEl() {
  const noop = () => {};
  return {
    hidden: false,
    className: "",
    dataset: {},
    style: { setProperty: noop },
    classList: { add: noop, remove: noop, toggle: noop, contains: () => false },
    setAttribute: noop,
    getAttribute: () => "",
    addEventListener: noop,
    removeEventListener: noop,
    querySelector: () => makeStubEl(),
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
}

function makeBaseCtx() {
  const noop = () => {};
  const doc = {
    documentElement: makeStubEl(),
    body: makeStubEl(),
    hidden: false,
    createElement: () => makeStubEl(),
    getElementById: () => makeStubEl(),
    querySelector: () => makeStubEl(),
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
  return ctx;
}

const appCtx = makeBaseCtx();
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "expected boot() tail in web/app.js");
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__t = { mdRender, splitSafeMarkdownStream, markdownToChatPlainText };\n})();"
);
vm.runInNewContext(instrumented, appCtx, { filename: "web/app.js" });
const { mdRender, splitSafeMarkdownStream, markdownToChatPlainText } = appCtx.__t;

const shareCtx = makeBaseCtx();
vm.runInNewContext(shareCardSrc, shareCtx, { filename: "web/share-card.js" });
const { parseMessageBlocks } = shareCtx.__calicoShareCard._test;

// ─── 2. Positive GFM single-dash table cases in mdRender ───
{
  // 2a) Mixed single-dash centered + standard triple-dash: | :-: | :-: | --- | --- |
  const md = [
    "| ID | Status | Task | Notes |",
    "| :-: | :-: | --- | --- |",
    "| 1 | OK | Build | Ready |",
    "| 2 | Pending | Verify | Queued |",
  ].join("\n");
  const html = mdRender(md);
  assert.ok(html.includes('class="md-table-card" data-table-card data-cols="4"'), "4-col mixed :-: table must render card: " + html);
  assert.ok(html.includes('<th scope="col" style="text-align:center">ID</th>'), "col 0 header centered: " + html);
  assert.ok(html.includes('<th scope="col" style="text-align:center">Status</th>'), "col 1 header centered: " + html);
  assert.ok(html.includes('<th scope="col">Task</th>'), "col 2 header default align: " + html);
  assert.ok(html.includes('<th scope="col">Notes</th>'), "col 3 header default align: " + html);
  assert.ok(html.includes('<th scope="row" style="text-align:center">1</th>'), "col 0 body centered: " + html);
  assert.ok(html.includes('<td style="text-align:center">OK</td>'), "col 1 body centered: " + html);
  assert.ok(!html.includes("| :-: |"), "delimiter row must not leak as raw text: " + html);
}

{
  // 2b) Compact no-space mixed single-dash alignments: |:---|:-:|-:|
  const md = [
    "| Left | Center | Right |",
    "|:---|:-:|-:|",
    "| alpha | beta | gamma |",
  ].join("\n");
  const html = mdRender(md);
  assert.ok(html.includes('class="md-table-card" data-table-card data-cols="3"'), "3-col |:---|:-:|-:| table must render card: " + html);
  assert.ok(html.includes('<th scope="col">Left</th>'), "left-aligned col 0 uses default align: " + html);
  assert.ok(html.includes('<th scope="col" style="text-align:center">Center</th>'), "col 1 centered: " + html);
  assert.ok(html.includes('<th scope="col" style="text-align:right">Right</th>'), "col 2 right-aligned: " + html);
  assert.ok(html.includes('<td style="text-align:center">beta</td>'), "body col 1 centered: " + html);
  assert.ok(html.includes('<td style="text-align:right">gamma</td>'), "body col 2 right-aligned: " + html);
  assert.ok(!html.includes("|:---|:-:|-:|"), "delimiter row must not leak as raw text: " + html);
}

{
  // 2c) Minimal two-column single-dash: |-|-|
  const md = [
    "| Key | Val |",
    "|-|-|",
    "| foo | bar |",
  ].join("\n");
  const html = mdRender(md);
  assert.ok(html.includes('class="md-table-card" data-table-card data-cols="2"'), "2-col |-|-| table must render card: " + html);
  assert.ok(html.includes('<th scope="col">Key</th><th scope="col">Val</th>'), "headers rendered cleanly: " + html);
  assert.ok(html.includes('<th scope="row">foo</th><td>bar</td>'), "body row rendered cleanly: " + html);
  assert.ok(!html.includes("|-|-|"), "delimiter row must not leak: " + html);
}

{
  // 2d) All four single-dash single-cell variants (| - |, | :-: |, | -: |, | :- |)
  // plus combined 4-column row and outer-pipe-omitted GFM syntax.
  for (const [sep, wantAlign] of [
    ["| - |", ""],
    ["| :- |", ""],
    ["| :-: |", "center"],
    ["| -: |", "right"],
  ]) {
    const md = "| Col |\n" + sep + "\n| item |";
    const html = mdRender(md);
    assert.ok(html.includes('data-table-card data-cols="1"'), "1-col " + sep + " must render table: " + html);
    const expectedHead = wantAlign
      ? '<th scope="col" style="text-align:' + wantAlign + '">Col</th>'
      : '<th scope="col">Col</th>';
    assert.ok(html.includes(expectedHead), "1-col " + sep + " alignment mismatch: " + html);
  }

  const noOuterPipes = [
    "Metric | Delta",
    ":-|-:",
    "Latency | fast",
  ].join("\n");
  const noOuterHtml = mdRender(noOuterPipes);
  assert.ok(noOuterHtml.includes('data-table-card data-cols="2"'), "GFM table without outer pipes must render: " + noOuterHtml);
  assert.ok(noOuterHtml.includes('<th scope="col" style="text-align:right">Delta</th>'), "right align preserved without outer pipes: " + noOuterHtml);
}

{
  // 2e) Metrics fence skips single-dash separator rows cleanly.
  const metricsMd = [
    "\x60\x60\x60metrics",
    "| Metric | Value |",
    "| - | -: |",
    "| Throughput | 1200/s |",
    "\x60\x60\x60",
  ].join("\n");
  const html = mdRender(metricsMd);
  assert.ok(html.includes('class="md-metrics"'), "metrics block renders: " + html);
  assert.ok(!html.includes("<dt class=\"md-metric-label\">-</dt>"), "single-dash separator row must not render as a metric item: " + html);
  assert.ok(html.includes("<dt class=\"md-metric-label\">Throughput</dt>"), "real metric item preserved: " + html);
}

// ─── 3. Negative anti-false-positive cases in mdRender ───
{
  const nonTableCases = [
    ["plain pipe lines without separator", "| Alpha | Beta |\n| Gamma | Delta |"],
    ["pipe row with empty cells (no dashes)", "| A | B |\n| | |\n| 1 | 2 |"],
    ["pipe row with single colons only", "| A | B |\n| : | : |\n| 1 | 2 |"],
    ["pipe row with double colons only", "| A | B |\n| :: | :: |\n| 1 | 2 |"],
    ["mixed dash and text cell", "| A | B |\n| - | text |\n| 1 | 2 |"],
    ["mixed valid cell and colon-only cell", "| A | B |\n| :-: | : |\n| 1 | 2 |"],
    ["space-split dashes inside cell", "| A | B |\n| - - | - |\n| 1 | 2 |"],
    ["colon inside dashes", "| A | B |\n| --:-- | - |\n| 1 | 2 |"],
    ["double leading colon", "| A | B |\n| ::- | - |\n| 1 | 2 |"],
    ["pipe line followed by lone dash (no pipe)", "foo | bar\n-\nbaz"],
    ["pipe line followed by hr dashes (no pipe)", "foo | bar\n---\nbaz"],
    ["pipe line followed by :-: without pipe", "foo | bar\n:-:\nbaz"],
    ["standalone separator without header", "| :-: | - |"],
  ];

  for (const [label, md] of nonTableCases) {
    const html = mdRender(md);
    assert.ok(!html.includes("md-table-card") && !html.includes("<table>"), "negative case (" + label + ") must NOT render as table; got: " + html);
  }

  // Verify pipe line + HR stays paragraph + <hr>
  const pipeThenHr = mdRender("foo | bar\n---");
  assert.equal(pipeThenHr, "<p>foo | bar</p><hr>", "pipe line followed by --- must stay paragraph + hr");
}

// ─── 4. Streaming splitSafeMarkdownStream consistency (19a-markdown-stream.js) ───
{
  for (const [label, md] of [
    ["4-col :-:", "Intro\n\n| A | B | C | D |\n| :-: | :-: | --- | --- |\n| 1 | 2 | 3 | 4 |"],
    ["3-col compact", "| L | C | R |\n|:---|:-:|-:|\n| x | y | z |"],
    ["2-col minimal", "| K | V |\n|-|-|\n| a | b |"],
    ["1-col single dash", "| One |\n| - |\n| v |"],
  ]) {
    const openRes = splitSafeMarkdownStream(md);
    assert.equal(openRes.inTable, true, "open stream table (" + label + ") must set inTable=true");
    const closedRes = splitSafeMarkdownStream(md + "\n\nAfter paragraph");
    assert.equal(closedRes.inTable, false, "closed stream table (" + label + ") must reset inTable=false");
  }

  for (const [label, md] of [
    ["plain pipes", "| A | B |\n| C | D |"],
    ["colon-only pipes", "| A | B |\n| : | : |"],
    ["pipe then lone dash", "foo | bar\n-"],
    ["pipe then hr", "foo | bar\n---"],
  ]) {
    const res = splitSafeMarkdownStream(md);
    assert.equal(res.inTable, false, "non-table stream (" + label + ") must keep inTable=false");
  }
}

// ─── 5. Chat plain-text converter (04-calico-chat.js) ───
{
  const plainMixed = markdownToChatPlainText([
    "| ID | Status | Task | Notes |",
    "| :-: | :-: | --- | --- |",
    "| 1 | OK | Build | Ready |",
  ].join("\n"));
  assert.ok(!plainMixed.includes("| :-: |"), "markdownToChatPlainText must format single-dash table instead of leaking separator: " + plainMixed);
  assert.ok(plainMixed.includes("Build") && plainMixed.includes("Ready"), "table cell content preserved: " + plainMixed);

  const plainCompact = markdownToChatPlainText("| Left | Center | Right |\n|:---|:-:|-:|\n| a | b | c |");
  assert.ok(!plainCompact.includes("|:---|"), "markdownToChatPlainText handles |:---|:-:|-:| cleanly: " + plainCompact);

  const plainMinimal = markdownToChatPlainText("| Key | Val |\n|-|-|\n| k1 | v1 |");
  assert.equal(plainMinimal, "• k1：v1", "markdownToChatPlainText formats |-|-| table cleanly");

  const plainNonTable = markdownToChatPlainText("| A | B |\n| C | D |");
  assert.equal(plainNonTable, "| A | B |\n| C | D |", "ordinary pipe lines without separator stay literal");
}

// ─── 6. Share-card parser (web/share-card.js) ───
{
  const cases = [
    [
      "| ID | Status | Task | Notes |\n| :-: | :-: | --- | --- |\n| 1 | OK | Build | Ready |",
      ["center", "center", "left", "left"],
    ],
    [
      "| Left | Center | Right |\n|:---|:-:|-:|\n| a | b | c |",
      ["left", "center", "right"],
    ],
    [
      "| Key | Val |\n|-|-|\n| foo | bar |",
      ["left", "left"],
    ],
    [
      "| Col |\n| - |\n| val |",
      ["left"],
    ],
  ];
  for (const [md, wantAligns] of cases) {
    const blocks = parseMessageBlocks({ role: "calico", text: md }, "m");
    const tbl = blocks.find((b) => b.type === "table");
    assert.ok(tbl, "share-card parseMessageBlocks must parse table for:\n" + md);
    assert.deepEqual(Array.from(tbl.aligns), wantAligns, "share-card aligns mismatch for:\n" + md);
  }

  for (const bad of [
    "| A | B |\n| C | D |",
    "| A | B |\n| : | : |",
    "| A | B |\n| | |",
    "foo | bar\n-\nbaz",
  ]) {
    const blocks = parseMessageBlocks({ role: "calico", text: bad }, "m");
    assert.equal(blocks.some((b) => b.type === "table"), false, "share-card must not parse non-table as table:\n" + bad);
  }
}

console.log("ALL_MD_TABLE_SINGLE_DASH_OK");
`

	if out, err := runNodeScript(t, filepath.Join(".."), script, appJSPath); err != nil {
		t.Fatalf("markdown table single-dash regression test failed: %v\n%s", err, string(out))
	}
}
