package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMarkdownNestedListsAndCodeBlockSpacing verifies that:
//  1. 2-space, 3-space, 4-space, and tab-indented unordered/ordered lists parse
//     into true nested <ul>/<ol> trees instead of flattening to level 1.
//  2. Fenced code blocks indented inside (or tightly attached to) list items
//     stay bound inside their owning <li> without breaking the parent list stack,
//     while standalone top-level fences after a blank line remain outside lists.
//  3. Code block micro-bars (.md-code-bar) live inside .md-code-surface with
//     tight spacing relative to preceding prose and list items.
//  4. Streaming splitSafeMarkdownStream, plain-text copy, task lists, callouts,
//     tables, metrics, and steps stay regression-free.
func TestMarkdownNestedListsAndCodeBlockSpacing(t *testing.T) {
	t.Parallel()

	appJS := string(AppJS())
	appCSS := string(AppCSS())

	// 1. Static CSS contracts across web bundles.
	for _, pair := range []struct {
		name string
		src  string
	}{
		{"web/app.css", appCSS},
	} {
		if !strings.Contains(pair.src, ".msg.assistant ol:not([class]) {\n  --ol-start: 0;\n  counter-reset: cm-ol var(--ol-start, 0);\n}") {
			t.Fatalf("%s must reset --ol-start: 0 on nested ordered lists", pair.name)
		}
		if !strings.Contains(pair.src, ".msg.assistant :is(ul, ol):not([class]) :is(ul, ol):not([class]) > li {") {
			t.Fatalf("%s missing compact nested list item rhythm", pair.name)
		}
		if !strings.Contains(pair.src, ".msg.assistant > :is(p, ul, ol) + .md-code {\n  margin-top: -.45em;\n}") {
			t.Fatalf("%s missing tight top spacing for code blocks following prose or lists", pair.name)
		}
		if !strings.Contains(pair.src, ":is(.msg, .td-text, .mem-body, .fv-md, .rv-md) li > .md-code {\n  margin: 5px 0 8px;\n}") {
			t.Fatalf("%s missing tight list-item code block margins", pair.name)
		}
		if strings.Contains(pair.src, ".md-code:has(") {
			t.Fatalf("%s must not introduce forbidden .md-code:has() selector", pair.name)
		}
		if strings.Contains(pair.src, ".md-code-head") {
			t.Fatalf("%s must not reintroduce legacy .md-code-head bar", pair.name)
		}
		if !strings.Contains(pair.src, ".msg.assistant li > p {\n  margin: .34em 0;\n}") {
			t.Fatalf("%s missing compact list continuation paragraph spacing", pair.name)
		}
		if !strings.Contains(pair.src, ":is(.msg, .td-text, .mem-body, .fv-md, .rv-md) li > blockquote,") {
			t.Fatalf("%s missing compact nested blockquote/callout/details list spacing", pair.name)
		}
		if !strings.Contains(pair.src, ".msg code {\n  font-family: var(--mono);\n  font-size: .85em;\n  line-height: inherit;") ||
			!strings.Contains(pair.src, "padding: .04em .3em;") {
			t.Fatalf("%s missing restrained multi-line inline code typography rules", pair.name)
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
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");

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
const { splitSafeMarkdownStream, markdownToChatPlainText } = appCtx.__t;
// Calico blockquotes add a copy button (data-quote-src + .md-quote-copy); list/quote structure is compared without it.
const mdRender = (src, opts) => appCtx.__t.mdRender(src, opts)
  .replace(/<blockquote data-quote-src="[^"]*">/g, "<blockquote>")
  .replace(/<button type="button" class="mini-btn md-quote-copy"[\s\S]*?<\/button>/g, "");

const bt3 = "\x60\x60\x60";

// ─── 2. 2-space, 4-space, tab-indented, and mixed nested lists ───
{
  const md2 = [
    "- **Local paths:**",
    "  - Clean export:",
    "  - Reference export:",
    "- **Summary:**",
    "  - Done",
  ].join("\n");
  assert.equal(
    mdRender(md2),
    "<ul><li><strong>Local paths:</strong><ul><li>Clean export:</li><li>Reference export:</li></ul></li><li><strong>Summary:</strong><ul><li>Done</li></ul></li></ul>",
    "2-space nested unordered list must preserve parent-child <ul> hierarchy"
  );

  const md4 = [
    "- Level 1A",
    "    - Level 2A",
    "        - Level 3A",
    "    - Level 2B",
    "- Level 1B",
  ].join("\n");
  assert.equal(
    mdRender(md4),
    "<ul><li>Level 1A<ul><li>Level 2A<ul><li>Level 3A</li></ul></li><li>Level 2B</li></ul></li><li>Level 1B</li></ul>",
    "4-space 3-level nested unordered list must nest cleanly"
  );

  const mdTab = "- Root\n\t- Child\n\t\t- Leaf";
  assert.equal(
    mdRender(mdTab),
    "<ul><li>Root<ul><li>Child<ul><li>Leaf</li></ul></li></ul></li></ul>",
    "tab-indented list must nest cleanly"
  );

  const mdMixed = [
    "1. Prepare release",
    "   - Run unit tests",
    "   - Build artifacts",
    "     1. Verify light theme",
    "     2. Verify dark theme",
    "2. Tag version",
  ].join("\n");
  assert.equal(
    mdRender(mdMixed),
    "<ol><li>Prepare release<ul><li>Run unit tests</li><li>Build artifacts<ol><li>Verify light theme</li><li>Verify dark theme</li></ol></li></ul></li><li>Tag version</li></ol>",
    "mixed ol -> ul -> ol hierarchy must stay intact"
  );

  const mdStart = [
    "3. Outer third",
    "   1. Inner first",
    "   2. Inner second",
    "4. Outer fourth",
  ].join("\n");
  assert.equal(
    mdRender(mdStart),
    '<ol start="3" style="--ol-start:2"><li>Outer third<ol><li>Inner first</li><li>Inner second</li></ol></li><li>Outer fourth</li></ol>',
    "nested ol inside non-1 start ol must not receive start attribute"
  );

  // Accidental 1-space indent stays sibling at level 0
  const mdOneSpace = "- Alpha\n - Beta";
  assert.equal(
    mdRender(mdOneSpace),
    "<ul><li>Alpha</li><li>Beta</li></ul>",
    "1-space accidental indent stays sibling instead of falsely nesting"
  );

  // Continuation line inside list item stays in <li> without breaking list
  const mdCont = [
    "- First item",
    "  continued detail",
    "  - Child item",
  ].join("\n");
  assert.equal(
    mdRender(mdCont),
    "<ul><li>First item<br>continued detail<ul><li>Child item</li></ul></li></ul>",
    "indented continuation line must remain inside <li>"
  );
}

// ─── 3. Fenced code blocks inside / adjacent to nested lists ───
{
  // 3a) 4-space indented code fences under 2-space nested list items
  const md4Fence = [
    "- **Local paths:**",
    "  - Clean export:",
    "    " + bt3 + "text",
    "    /var/data/exports/sample_clean.csv",
    "    " + bt3,
    "  - Reference export (with labels):",
    "    " + bt3 + "text",
    "    /var/data/exports/sample_ref.csv",
    "    " + bt3,
  ].join("\n");
  const html4 = mdRender(md4Fence);
  assert.equal((html4.match(/<ul>/g) || []).length, 2, "must emit exactly outer <ul> + one nested <ul>: " + html4);
  assert.equal((html4.match(/class="md-code has-tag"/g) || []).length, 2, "must render both 4-space indented code blocks: " + html4);
  assert.ok(html4.includes("<li>Clean export:<div class=\"md-code has-tag\""), "first code block must attach inside first child <li>: " + html4);
  assert.ok(html4.includes("<li>Reference export (with labels):<div class=\"md-code has-tag\""), "second code block must attach inside second child <li>: " + html4);
  assert.ok(html4.includes("<code>/var/data/exports/sample_clean.csv</code>"), "4-space body indent must be stripped from code content: " + html4);

  // 3b) 2-space indented code fences aligned with nested bullets (with blank lines)
  const md2Loose = [
    "- **Local paths:**",
    "",
    "  - Clean export:",
    "",
    "  " + bt3 + "text",
    "  /var/data/exports/sample_clean.csv",
    "  " + bt3,
    "",
    "  - Reference export:",
    "",
    "  " + bt3 + "text",
    "  /var/data/exports/sample_ref.csv",
    "  " + bt3,
  ].join("\n");
  const html2 = mdRender(md2Loose);
  assert.equal((html2.match(/<ul>/g) || []).length, 2, "loose nested list with 2-space fences must stay one nested <ul>: " + html2);
  assert.ok(html2.includes("<li>Clean export:<div class=\"md-code has-tag\""), "first loose code block attaches to child <li>: " + html2);
  assert.ok(html2.includes("<li>Reference export:<div class=\"md-code has-tag\""), "second loose code block attaches to child <li>: " + html2);

  // 3c) 0-space fences directly placed between nested list items stay symmetrically attached
  const mdZeroFence = [
    "- **Local paths:**",
    "  - Clean export:",
    bt3 + "text",
    "/var/data/exports/sample_clean.csv",
    bt3,
    "  - Reference export:",
    bt3 + "text",
    "/var/data/exports/sample_ref.csv",
    bt3,
    "",
    "Follow-up paragraph.",
  ].join("\n");
  const htmlZero = mdRender(mdZeroFence);
  assert.equal((htmlZero.match(/<ul>/g) || []).length, 2, "0-space fences between nested items must not break nested <ul>: " + htmlZero);
  assert.ok(htmlZero.includes("<li>Clean export:<div class=\"md-code has-tag\""), "first 0-space fence attaches to child <li>: " + htmlZero);
  assert.ok(htmlZero.includes("<li>Reference export:<div class=\"md-code has-tag\""), "second 0-space fence attaches symmetrically: " + htmlZero);
  assert.ok(htmlZero.endsWith("</ul></li></ul><p>Follow-up paragraph.</p>"), "paragraph after blank line exits list cleanly: " + htmlZero);

  // 3d) Standalone top-level fence after blank line remains outside list
  const mdStandalone = [
    "- Summary:",
    "  - Item A",
    "  - Item B",
    "",
    bt3 + "go",
    "package main",
    bt3,
  ].join("\n");
  const htmlStandalone = mdRender(mdStandalone);
  assert.ok(htmlStandalone.includes("</ul></li></ul><div class=\"md-code has-tag\""), "standalone code block after blank line must stay outside list: " + htmlStandalone);

  // 3e) Ordered list with indented code blocks keeps single <ol>
  const mdOlCode = [
    "1. Install deps:",
    "   " + bt3 + "sh",
    "   go mod download",
    "   " + bt3,
    "2. Run tests:",
    "   " + bt3 + "sh",
    "   go test ./...",
    "   " + bt3,
  ].join("\n");
  const htmlOlCode = mdRender(mdOlCode);
  assert.equal((htmlOlCode.match(/<ol>/g) || []).length, 1, "ordered list with indented code blocks must stay single <ol>: " + htmlOlCode);
  assert.equal((htmlOlCode.match(/class="md-code has-tag"/g) || []).length, 2, "both code blocks rendered inside <ol> items: " + htmlOlCode);

  // 3f) Indented 4-space fence inside 0-indent outer markdown fence must NOT close outer fence early
  const mdNestedFence = [
    bt3 + "markdown",
    "- Item",
    "    " + bt3 + "text",
    "    hello",
    "    " + bt3,
    bt3,
  ].join("\n");
  const htmlNestedFence = mdRender(mdNestedFence);
  assert.equal((htmlNestedFence.match(/data-code-block/g) || []).length, 1, "outer 0-indent fence must not close on 4-space inner fence: " + htmlNestedFence);
  assert.ok(htmlNestedFence.includes("hello"), "inner fence content preserved inside outer block: " + htmlNestedFence);

  // 3g) Standalone top-level 4-space indented fence (not inside any list) must NOT open a fenced block (CommonMark §4.5)
  const standaloneIndent4 = mdRender("    " + bt3 + "text\n    literal\n    " + bt3);
  assert.ok(!standaloneIndent4.includes("data-code-block"), "standalone 4-space fence outside list must not open a code block: " + standaloneIndent4);
}

// ─── 4. Integrated .md-code-bar inside .md-code-surface ───
{
  const codeHtml = mdRender(bt3 + "text\n/path/to/file.csv\n" + bt3);
  const surfIdx = codeHtml.indexOf('<div class="md-code-surface">');
  const barIdx = codeHtml.indexOf('<div class="md-code-bar">');
  const bodyIdx = codeHtml.indexOf('<div class="md-code-body">');
  assert.ok(surfIdx > 0 && barIdx > surfIdx && bodyIdx > barIdx, "md-code-bar must live inside md-code-surface directly above md-code-body: " + codeHtml);

  const longLines = Array.from({ length: 22 }, (_, i) => "line " + (i + 1)).join("\n");
  const longHtml = mdRender(bt3 + "js\n" + longLines + "\n" + bt3);
  const lSurf = longHtml.indexOf('<div class="md-code-surface">');
  const lBar = longHtml.indexOf('<div class="md-code-bar">');
  const lBody = longHtml.indexOf('<div class="md-code-body">');
  const lFold = longHtml.indexOf('class="md-code-fold-btn"');
  assert.ok(lSurf > 0 && lBar > lSurf && lBody > lBar && lFold > lBody, "foldable code block keeps bar, body, and fold button unified inside md-code-surface: " + longHtml);
}

// ─── 5. Non-regression: task lists, callouts, tables, metrics, steps, streaming, plain text ───
{
  // Nested task list inside regular list
  const mdNestedTask = [
    "- Checklist:",
    "  - [x] Unit tests passed",
    "  - [ ] Screenshots reviewed",
  ].join("\n");
  const htmlNestedTask = mdRender(mdNestedTask);
  assert.ok(htmlNestedTask.includes('<ul><li>Checklist:<ul class="md-task-list">'), "nested task list embeds inside parent <li>: " + htmlNestedTask);

  // Pure task list preserves data-depth
  const mdPureTask = "- [x] Top\n  - [ ] Sub\n    - [x] Deep";
  const htmlPureTask = mdRender(mdPureTask);
  assert.ok(htmlPureTask.startsWith('<ul class="md-task-list">') && htmlPureTask.includes('data-depth="1"') && htmlPureTask.includes('data-depth="2"'), "pure task list keeps flat md-task-list with data-depth: " + htmlPureTask);

  // Callout with nested list
  const mdCallout = [
    "> [!NOTE] Details",
    "> - Outer",
    ">   - Inner",
  ].join("\n");
  const htmlCallout = mdRender(mdCallout);
  assert.ok(htmlCallout.includes('class="md-callout is-note"') && htmlCallout.includes("<ul><li>Outer<ul><li>Inner</li></ul></li></ul>"), "callout supports nested lists: " + htmlCallout);

  // Streaming splitSafeMarkdownStream respects 4-space indented open/closed fences and loose nested lists
  const openIndented = "- Paths:\n  - Clean:\n    " + bt3 + "text\n    /tmp/a.csv";
  const openSplit = splitSafeMarkdownStream(openIndented);
  assert.ok(openSplit.openFence && openSplit.openFence.indent === 4, "stream detects 4-space open fence: " + JSON.stringify(openSplit));

  const closedIndented = openIndented + "\n    " + bt3 + "\n\nNext paragraph.";
  const closedSplit = splitSafeMarkdownStream(closedIndented);
  assert.equal(closedSplit.openFence, null, "stream closes 4-space fence cleanly");
  assert.ok(closedSplit.splitAt > 0 && closedSplit.activeTail.trim() === "Next paragraph.", "stream splits safely after closed nested list");

  const looseNested = "- Parent\n\n  - Child\n\n    " + bt3 + "text\n    val\n    " + bt3;
  const looseSplit = splitSafeMarkdownStream(looseNested);
  assert.equal(looseSplit.splitAt, 0, "stream must not split across blank lines before indented child items or fences");

  // Plain-text copy strips 4-space indented fences and preserves nested list indentation
  const plain = markdownToChatPlainText([
    "- **Local paths:**",
    "  - Clean export:",
    "    " + bt3 + "text",
    "    /var/data/sample_clean.csv",
    "    " + bt3,
  ].join("\n"));
  assert.ok(plain.includes("• Local paths:\n  • Clean export:\n/var/data/sample_clean.csv"), "plain text preserves nested list indent and strips 4-space fence: " + plain);
}

// ─── 6. CommonMark list continuations: exact repro, multi-paragraph, quotes, hard breaks, rich blocks ───
{
  const bt = "\x60";

  // 6a) Exact anonymized repro: nested list item with 4-space indented inline-code continuations
  const mdRepro = [
    "- **Comparison** (total " + bt + "4,606 / 4,608 B" + bt + ", " + bt + "-2 B" + bt + "; see " + bt + "instructions.md" + bt + "):",
    "  - **Before**: " + bt + "Delegate coding, builds, repo dives and long research to workers. Discuss, review and verify live facts directly." + bt,
    "  - **After**:",
    "    " + bt + "Single-thread coordinator & accountable interface: own discussion, decisions, router/memory/, light read-only grounding & verify deliverables; keep main fast." + bt,
    "    " + bt + "Workers own execution loops (project edits/builds/dives/research/scripts/multi-step checks, however small); pass goal/constraints/pointers; let workers plan steps." + bt,
  ].join("\n");
  const htmlRepro = mdRender(mdRepro);
  assert.equal((htmlRepro.match(/<ul>/g) || []).length, 2, "repro must keep exact 2-level nested <ul>: " + htmlRepro);
  assert.ok(!htmlRepro.includes("<p>"), "repro continuation lines must not drop out into top-level <p>: " + htmlRepro);
  assert.ok(
    htmlRepro.includes(
      "<li><strong>After</strong>:<br><code>Single-thread coordinator &amp; accountable interface: own discussion, decisions, router/memory/, light read-only grounding &amp; verify deliverables; keep main fast.</code><br><code>Workers own execution loops (project edits/builds/dives/research/scripts/multi-step checks, however small); pass goal/constraints/pointers; let workers plan steps.</code></li>"
    ),
    "After item must retain both 4-space indented inline code lines inside the same <li>: " + htmlRepro
  );
  assert.equal(splitSafeMarkdownStream(mdRepro).splitAt, 0, "repro stays unsplit during streaming");

  // 6b) Multi-paragraph indented continuations separated by blank lines (plus sibling after + streaming safety)
  const mdMultiPara = [
    "- **Comparison** (total " + bt + "4,606 / 4,608 B" + bt + "):",
    "  - **Before**: " + bt + "Old summary." + bt,
    "  - **After**:",
    "",
    "    " + bt + "First indented continuation paragraph." + bt,
    "",
    "    " + bt + "Second indented continuation paragraph." + bt,
    "  - **Notes**: Still in inner list.",
  ].join("\n");
  const htmlMultiPara = mdRender(mdMultiPara);
  assert.equal((htmlMultiPara.match(/<ul>/g) || []).length, 2, "multi-paragraph list continuation stays inside single nested <ul>: " + htmlMultiPara);
  assert.ok(
    htmlMultiPara.includes("<li><p><strong>After</strong>:</p><p><code>First indented continuation paragraph.</code></p><p><code>Second indented continuation paragraph.</code></p></li><li><strong>Notes</strong>: Still in inner list.</li>"),
    "blank-line separated indented paragraphs stay inside owning <li> before next sibling: " + htmlMultiPara
  );
  assert.equal(splitSafeMarkdownStream(mdMultiPara).splitAt, 0, "streaming must not split across blank lines before indented continuations");
  assert.equal(splitSafeMarkdownStream("- **After**:\n\n").splitAt, 0, "streaming waits on trailing blank line inside list before freezing");
  const multiParaExited = splitSafeMarkdownStream(mdMultiPara + "\n\nTop-level outro.");
  assert.ok(multiParaExited.splitAt > 0 && multiParaExited.activeTail.trim() === "Top-level outro.", "streaming freezes list cleanly once top-level paragraph follows");

  // 6c) Nested blockquotes & callouts inside list items vs 0-indent top-level blockquote exit
  const mdQuoteCont = [
    "- **Comparison**:",
    "  - **After**:",
    "    > " + bt + "Quoted line one." + bt,
    "    >",
    "    > " + bt + "Quoted line two." + bt,
    "  - **Rationale**:",
    "    > [!NOTE] Goal",
    "    > Keep main responsive.",
    "",
    "> Top-level quote outside list.",
  ].join("\n");
  const htmlQuoteCont = mdRender(mdQuoteCont);
  assert.equal((htmlQuoteCont.match(/<ul>/g) || []).length, 2, "indented quote & callout must not break nested <ul>: " + htmlQuoteCont);
  assert.ok(
    htmlQuoteCont.includes("<li><strong>After</strong>:<blockquote><p><code>Quoted line one.</code></p><p><code>Quoted line two.</code></p></blockquote></li>"),
    "4-space indented blockquote renders inside nested <li>: " + htmlQuoteCont
  );
  assert.ok(
    htmlQuoteCont.includes('<li><strong>Rationale</strong>:<div class="md-callout is-note"') && htmlQuoteCont.includes("Keep main responsive."),
    "4-space indented callout renders inside nested <li>: " + htmlQuoteCont
  );
  assert.ok(
    htmlQuoteCont.endsWith("</ul></li></ul><blockquote><p>Top-level quote outside list.</p></blockquote>"),
    "0-indent blockquote after blank line stays outside list: " + htmlQuoteCont
  );

  // 2-space indented blockquote inside level-0 list item stays in <li>
  const htmlLvl0Quote = mdRender("- **Note**:\n  > Quoted under level 0\n- **Next**: ok");
  assert.equal(
    htmlLvl0Quote,
    "<ul><li><strong>Note</strong>:<blockquote><p>Quoted under level 0</p></blockquote></li><li><strong>Next</strong>: ok</li></ul>",
    "2-space blockquote under level-0 list item must not flush <ul>"
  );

  // 6d) Hard line breaks (backslash & two trailing spaces), lazy 3-space tight continuation, and parent pop
  const htmlHard = mdRender("- **After**:\\\n  " + bt + "line 1" + bt + "  \n  " + bt + "line 2" + bt);
  assert.equal(
    htmlHard,
    "<ul><li><strong>After</strong>:<br><code>line 1</code><br><code>line 2</code></li></ul>",
    "backslash and two-space hard breaks inside list continuations strip trailing marker cleanly"
  );
  assert.equal(
    mdRender("- path\\\\\n  next"),
    "<ul><li>path\\<br>next</li></ul>",
    "escaped double backslash before newline remains a literal backslash"
  );
  assert.equal(
    mdRender("- **Outer**:\n  - **Inner**:\n   " + bt + "tight 3 spaces" + bt),
    "<ul><li><strong>Outer</strong>:<ul><li><strong>Inner</strong>:<br><code>tight 3 spaces</code></li></ul></li></ul>",
    "tight 3-space continuation under 2-space bullet stays in inner <li>"
  );
  assert.equal(
    mdRender("- **Outer**:\n  - **Before**: a\n  - **After**: b\n  Summary for outer item."),
    "<ul><li><strong>Outer</strong>:<ul><li><strong>Before</strong>: a</li><li><strong>After</strong>: b</li></ul><p>Summary for outer item.</p></li></ul>",
    "2-space continuation after nested sublist pops back into parent <li> in source order"
  );

  // 6e) Continuation paragraph after fenced code block preserves order + rich blocks inside list items
  const mdAfterCode = [
    "- **Step 1**:",
    "  " + bt3 + "sh",
    "  echo ok",
    "  " + bt3,
    "  Follow-up line 1",
    "  Follow-up line 2",
  ].join("\n");
  const htmlAfterCode = mdRender(mdAfterCode);
  assert.ok(
    htmlAfterCode.indexOf("data-code-block") < htmlAfterCode.indexOf("<p>Follow-up line 1<br>Follow-up line 2</p></li></ul>"),
    "continuation paragraph after fenced code block stays after the code block inside the same <li>: " + htmlAfterCode
  );

  const mdRichInList = [
    "- **Rich items**:",
    "  - Metrics:",
    "    " + bt3 + "metrics",
    "    Latency | 12ms | -3ms",
    "    " + bt3,
    "  - Steps:",
    "    " + bt3 + "steps",
    "    [x] Parse continuations",
    "    [~] Verify screenshots",
    "    " + bt3,
    "  - Card:",
    "    " + bt3 + "html-card Summary",
    "    <div>OK</div>",
    "    " + bt3,
    "  - Details:",
    "    <details><summary>More</summary>",
    "    - Inner detail",
    "    </details>",
    "  - Cite:",
    "    See [Design note](#e42) for context.",
  ].join("\n");
  const htmlRichInList = mdRender(mdRichInList);
  assert.equal((htmlRichInList.match(/<ul>/g) || []).length, 3, "outer + inner + details inner <ul> all intact: " + htmlRichInList);
  assert.ok(htmlRichInList.includes('<li>Metrics:<div class="md-metrics"'), "metrics block stays inside child <li>");
  assert.ok(htmlRichInList.includes('<li>Steps:<ol class="md-steps"'), "steps block stays inside child <li>");
  assert.ok(htmlRichInList.includes('<li>Card:<section class="rv-card rv-html-card'), "html-card stays inside child <li>");
  assert.ok(htmlRichInList.includes('<li>Details:<details class="md-fold"><summary>More</summary><div class="md-fold-body"><ul><li>Inner detail</li></ul></div></details></li>'), "indented details stays inside child <li>");
  assert.ok(htmlRichInList.includes('<li>Cite:<br>See <a class="cite-pill" href="#e42"'), "cite pill renders cleanly inside list continuation");
}

console.log("ALL_MD_NESTED_LIST_CODEGAP_OK");
`

	if out, err := runNodeScript(t, filepath.Join(".."), script, appJSPath); err != nil {
		t.Fatalf("markdown nested list & code gap regression test failed: %v\n%s", err, string(out))
	}
}
