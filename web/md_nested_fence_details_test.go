package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMarkdownNestedFenceInDetails verifies that:
//  1. A ```markdown / ```md / ```mdx / ~~~markdown fence containing nested
//     typed fences (e.g. ```swift ... ```) does not prematurely close on the
//     inner closing fence, preventing </details> from being swallowed.
//  2. 4-backtick outer markdown fences ignore shorter (< fenceLen) inner
//     fences (including unclosed 3-backtick examples), while 3-backtick outer
//     markdown fences properly push/pop >= fenceLen (e.g. 4-backtick) children.
//  3. Non-markdown child fences (e.g. bash / go / swift) do not push line-start
//     fence literals inside their bodies onto the nested stack.
//  4. Non-streaming mode safely rolls back to the first skipped valid outer
//     closing line if an unclosed inner fence example causes scanning to hit
//     EOF without closing, preventing trailing prose and </details> swallowing.
//  5. splitSafeMarkdownStream stays strictly mirrored during streaming.
func TestMarkdownNestedFenceInDetails(t *testing.T) {
	t.Parallel()

	appJS := string(AppJS())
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
    appendChild: noop,
    append: noop,
    after: noop,
    closest: () => null,
    contains: () => false,
    getBoundingClientRect: () => ({ top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0 }),
    insertBefore: noop,
    remove: noop,
    focus: noop,
    scrollIntoView: noop,
    options: [],
    selectedOptions: [],
    children: [],
    blur: noop,
    click: noop,
    textContent: "",
    innerHTML: "",
  };
}

function makeBaseCtx() {
  const noop = () => {};
  const ctx = {
    console,
    Math,
    Date,
    JSON,
    RegExp,
    Error,
    Promise,
    Map,
    Set,
    WeakMap,
    WeakSet,
    Array,
    Object,
    String,
    Number,
    Boolean,
    Symbol,
    parseInt,
    parseFloat,
    isNaN,
    isFinite,
    encodeURIComponent,
    decodeURIComponent,
    encodeURI,
    decodeURI,
    escape,
    unescape,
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
    document: {
      body: makeStubEl(),
      documentElement: makeStubEl(),
      head: makeStubEl(),
      activeElement: makeStubEl(),
      hidden: false,
      visibilityState: "visible",
      getElementById: () => makeStubEl(),
      querySelector: () => makeStubEl(),
      querySelectorAll: () => [],
      createElement: () => makeStubEl(),
      createTextNode: (t) => ({ nodeValue: String(t || "") }),
      createDocumentFragment: () => makeStubEl(),
      addEventListener: noop,
      removeEventListener: noop,
    },
    location: { href: "http://127.0.0.1/", origin: "http://127.0.0.1", pathname: "/", search: "", hash: "" },
    navigator: { userAgent: "node-test", clipboard: { writeText: async () => {} } },
    history: { pushState: noop, replaceState: noop },
    localStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    sessionStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    matchMedia: () => ({ matches: false, addEventListener: noop, removeEventListener: noop, addListener: noop, removeListener: noop }),
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    CSS: { escape: (s) => String(s) },
    customElements: { define: noop, get: () => undefined },
    Intl,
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
  "  globalThis.__t = { mdRender, splitSafeMarkdownStream, stripFencedBlocks, calicoNotifySummary, firstCleanThreadLine, cleanTextForWorkerMatch, extractImagePaths };\n})();"
);
vm.runInNewContext(instrumented, appCtx, { filename: "web/app.js" });
const { mdRender, splitSafeMarkdownStream, stripFencedBlocks, calicoNotifySummary, firstCleanThreadLine, cleanTextForWorkerMatch, extractImagePaths } = appCtx.__t;

const bt3 = "\x60\x60\x60";
const bt4 = "\x60\x60\x60\x60";
const til3 = "~~~";

// 1. Exact reproducer: <details> containing markdown fence with nested swift fence
{
  const md = [
    "<details>",
    "<summary>Draft Preview</summary>",
    "",
    bt3 + "markdown",
    "# Notes",
    "",
    bt3 + "swift",
    "let greeting = \"hello\"",
    bt3,
    "",
    "After snippet",
    bt3,
    "",
    "</details>",
  ].join("\n");

  const html = mdRender(md);
  assert.ok(html.includes('<details class="md-fold"><summary>Draft Preview</summary>'), "details/summary must render cleanly: " + html);
  assert.ok(!html.includes("&lt;details&gt;"), "must not leak escaped <details>");
  assert.ok(!html.includes("&lt;summary&gt;"), "must not leak escaped <summary>");
  assert.ok(!html.includes("&lt;/details&gt;"), "must not trap </details> in code block");
  assert.ok(html.includes("let greeting"), "nested swift code must remain inside the markdown block");
  assert.ok(html.includes("After snippet"), "trailing draft content must remain inside the markdown block");
  assert.equal((html.match(/class="md-code(?:\s|")/g) || []).length, 1, "must produce exactly one code block");
}

// 2. Variants: md, mdx, uppercase MARKDOWN, tilde ~~~markdown, multiple nested blocks
{
  for (const [fence, lang] of [[bt3, "md"], [bt3, "mdx"], [bt3, "MARKDOWN"], [til3, "markdown"]]) {
    const md = [
      "<details><summary>Case " + lang + "</summary>",
      fence + lang,
      fence + "swift",
      "let a = 1",
      fence,
      fence + "json",
      "{\"ok\":true}",
      fence,
      fence,
      "</details>",
    ].join("\n");
    const html = mdRender(md);
    assert.ok(html.includes('<details class="md-fold">'), "details must render for " + lang);
    assert.ok(!html.includes("&lt;/details&gt;"), "must not leak </details> for " + lang);
    assert.equal((html.match(/class="md-code(?:\s|")/g) || []).length, 1, "single code block for " + lang);
    assert.ok(html.includes("let a = 1") && html.includes("ok"), "both nested blocks preserved for " + lang);
  }
}

// 3. Regular 4-backtick outer fence containing 3-backtick swift fence
{
  const md = [
    "<details>",
    "<summary>Four ticks</summary>",
    bt4 + "markdown",
    bt3 + "swift",
    "struct Foo {}",
    bt3,
    bt4,
    "</details>",
  ].join("\n");
  const html = mdRender(md);
  assert.ok(html.includes('<details class="md-fold">'), "4-backtick details must render");
  assert.ok(!html.includes("&lt;/details&gt;"), "4-backtick must not leak </details>");
  assert.equal((html.match(/class="md-code(?:\s|")/g) || []).length, 1, "4-backtick must produce one code block");
}

// 4. Non-streaming orphan bare fence right before </details> does not swallow </details>
{
  const md = [
    "<details>",
    "<summary>Orphan fence</summary>",
    "Some text",
    bt3,
    "</details>",
  ].join("\n");
  const html = mdRender(md);
  assert.ok(html.includes('<details class="md-fold"><summary>Orphan fence</summary>'), "orphan fence must not break details");
  assert.ok(!html.includes("&lt;/details&gt;"), "orphan fence must not swallow </details>");
}

// 5. Streaming mode: unclosed fence remains open and does NOT trigger orphan </details> guard
{
  const mdStream = [
    "<details>",
    "<summary>Streaming</summary>",
    bt3 + "swift",
    "let x = 1",
    "</details>",
  ].join("\n");
  const html = mdRender(mdStream, { streaming: true });
  assert.ok(html.includes("let x = 1"), "streaming fence content must remain intact");
  assert.ok(html.includes("&lt;/details&gt;"), "streaming unclosed typed fence must stay open");
}

// 6. Normal non-markdown fence keeps CommonMark first-close behavior
{
  const md = [
    bt3 + "python",
    "print(1)",
    bt3 + "swift",
    "print(2)",
    bt3,
    "outside text",
  ].join("\n");
  const html = mdRender(md);
  assert.equal((html.match(/class="md-code(?:\s|")/g) || []).length, 1, "python fence closes on first bare fence");
  assert.ok(html.includes("<p>outside text</p>"), "text after closing fence renders as paragraph");
}

// 7. Streaming splitSafeMarkdownStream keeps outer markdown fence open across nested swift fence
{
  const partial = [
    bt3 + "markdown",
    bt3 + "swift",
    "let y = 2",
    bt3,
    "",
    "still inside outer markdown",
  ].join("\n");
  const split = splitSafeMarkdownStream(partial);
  assert.ok(split.openFence, "outer markdown fence must still be open after inner swift close");
  assert.equal(split.splitAt, 0, "must not freeze prefix mid-markdown fence");

  const closed = partial + "\n" + bt3 + "\n\nNext paragraph";
  const splitClosed = splitSafeMarkdownStream(closed);
  assert.equal(splitClosed.openFence, null, "outer markdown fence must close on matching outer close");
  assert.ok(splitClosed.splitAt > 0, "safe split must advance after outer markdown fence closes");
}

// 8. Hard boundary ①: 4-backtick markdown fence containing an UNCLOSED 3-backtick fence
{
  const md = [
    "<details>",
    "<summary>Four-tick with unclosed three-tick</summary>",
    "",
    bt4 + "markdown",
    "To start a Swift code block, write:",
    bt3 + "swift",
    "let unclosed = true",
    bt4,
    "",
    "Trailing prose after 4-tick block.",
    "</details>",
  ].join("\n");

  for (const opts of [null, { streaming: true }]) {
    const html = mdRender(md, opts);
    assert.ok(html.includes('<details class="md-fold"><summary>Four-tick with unclosed three-tick</summary>'), "4-tick with unclosed 3-tick must render details");
    assert.ok(!html.includes("&lt;/details&gt;"), "4-tick with unclosed 3-tick must not swallow </details>");
    assert.equal((html.match(/class="md-code(?:\s|")/g) || []).length, 1, "must render single outer 4-tick code block");
    assert.ok(html.includes("<p>Trailing prose after 4-tick block.</p>"), "trailing prose must render outside 4-tick block");
  }

  const streamDoc = [
    bt4 + "markdown",
    bt3 + "swift",
    "let unclosed = true",
    bt4,
    "",
    "Next paragraph outside",
  ].join("\n");
  const split = splitSafeMarkdownStream(streamDoc);
  assert.equal(split.openFence, null, "streaming 4-tick markdown fence must close despite unclosed 3-tick child");
  assert.ok(split.splitAt > 0, "streaming splitAt must advance after 4-tick close");
}

// 9. Hard boundary ②: 3-backtick markdown fence containing a 4-backtick nested fence
{
  const md = [
    "<details>",
    "<summary>Three-tick wrapping four-tick</summary>",
    "",
    bt3 + "markdown",
    "Outer markdown intro",
    bt4 + "swift",
    "let inner = 42",
    bt3,
    "still inside 4-tick swift",
    bt4,
    "Outer markdown outro",
    bt3,
    "",
    "Outside prose after 3-tick outer.",
    "</details>",
  ].join("\n");

  const html = mdRender(md);
  assert.ok(html.includes('<details class="md-fold"><summary>Three-tick wrapping four-tick</summary>'), "3-tick wrapping 4-tick must render details");
  assert.ok(!html.includes("&lt;/details&gt;"), "3-tick wrapping 4-tick must not swallow </details>");
  assert.equal((html.match(/class="md-code(?:\s|")/g) || []).length, 1, "3-tick wrapping 4-tick must render single code block");
  assert.ok(html.includes("Outer markdown outro"), "content after 4-tick child close must stay inside outer 3-tick markdown");
  assert.ok(html.includes("<p>Outside prose after 3-tick outer.</p>"), "prose after outer 3-tick close must render as paragraph");

  const midInner3 = [
    bt3 + "markdown",
    bt4 + "swift",
    "let inner = 42",
    bt3,
  ].join("\n");
  assert.ok(splitSafeMarkdownStream(midInner3).openFence, "3-tick line inside 4-tick child must not close outer 3-tick markdown in stream");

  const midAfter4 = midInner3 + "\n" + bt4 + "\nOuter markdown outro";
  assert.ok(splitSafeMarkdownStream(midAfter4).openFence, "4-tick child close must pop child and keep outer 3-tick markdown open in stream");

  const fullStream = midAfter4 + "\n" + bt3 + "\n\nOutside prose";
  const splitDone = splitSafeMarkdownStream(fullStream);
  assert.equal(splitDone.openFence, null, "outer 3-tick close after 4-tick child must close stream fence");
  assert.ok(splitDone.splitAt > 0, "splitAt must advance after outer 3-tick close");
}

// 10. Hard boundary ③: Non-markdown child blocks (bash / go) containing line-start fence literals
{
  const md = [
    "<details>",
    "<summary>Non-md child literals</summary>",
    "",
    bt3 + "markdown",
    "Step 1 (bash heredoc with unclosed fence literal):",
    bt3 + "bash",
    "cat <<'EOF' > snippet.md",
    bt3 + "yaml",
    "key: value",
    "EOF",
    bt3,
    "",
    "Step 2 (go raw string with markdown/json fence literals):",
    bt3 + "go",
    "const sample = \x60",
    bt3 + "markdown",
    bt4 + "json",
    "{\"a\":1}",
    "\x60",
    bt3,
    "",
    "All steps documented.",
    bt3,
    "",
    "Outside summary paragraph.",
    "</details>",
  ].join("\n");

  const html = mdRender(md);
  assert.ok(html.includes('<details class="md-fold"><summary>Non-md child literals</summary>'), "bash/go fence literals must not break details");
  assert.ok(!html.includes("&lt;/details&gt;"), "bash/go fence literals must not swallow </details>");
  assert.equal((html.match(/class="md-code(?:\s|")/g) || []).length, 1, "must produce single outer markdown code block");
  assert.ok(html.includes("All steps documented."), "markdown text after bash/go blocks must stay inside outer fence");
  assert.ok(html.includes("<p>Outside summary paragraph.</p>"), "paragraph after outer close must render outside code block");

  const streamBashGo = [
    bt3 + "markdown",
    bt3 + "bash",
    "cat <<'EOF'",
    bt3 + "yaml",
    "EOF",
    bt3,
    bt3 + "go",
    bt3 + "md",
    bt3,
  ].join("\n");
  assert.ok(splitSafeMarkdownStream(streamBashGo).openFence, "stream must still be inside outer markdown right after go child closes");
  const streamBashGoClosed = streamBashGo + "\n" + bt3 + "\n\nNext block";
  const splitBG = splitSafeMarkdownStream(streamBashGoClosed);
  assert.equal(splitBG.openFence, null, "stream must close outer markdown without extra closes for bash/go literals");
  assert.ok(splitBG.splitAt > 0, "stream splitAt must advance cleanly");
}

// 11. Hard boundary ④: Non-streaming unclosed child fence example rolls back to first valid outer close
{
  for (const [label, innerOpen] of [
    ["3-tick unclosed child", bt3 + "swift"],
    ["4-tick unclosed child", bt4 + "swift"],
    ["nested md + unclosed child", bt3 + "md\n" + bt3 + "swift"],
  ]) {
    const md = [
      "<details>",
      "<summary>Fallback " + label + "</summary>",
      "",
      bt3 + "markdown",
      "Opening fence syntax example (intentionally unclosed):",
      innerOpen,
      "let demo = 1",
      bt3,
      "",
      "Trailing body outside markdown block.",
      "</details>",
      "",
      "Final paragraph after details.",
    ].join("\n");

    const html = mdRender(md);
    assert.ok(html.includes('<details class="md-fold"><summary>Fallback ' + label + "</summary>"), "details must render cleanly for " + label + ": " + html);
    assert.ok(!html.includes("&lt;/details&gt;"), "must not swallow </details> for " + label);
    assert.equal((html.match(/class="md-code(?:\s|")/g) || []).length, 1, "must produce single code block for " + label);
    assert.ok(html.includes("let demo = 1"), "example body must remain in markdown code block for " + label);
    assert.ok(html.includes("<p>Trailing body outside markdown block.</p>"), "trailing body inside details must not be swallowed for " + label);
    assert.ok(html.includes("<p>Final paragraph after details.</p>"), "paragraph after details must render normally for " + label);
  }
}

// 12. stripFencedBlocks and all 4 summary/image-scan callers share nested markdown fence stack & EOF fallback
{
  for (const [outerFence, lang] of [[bt3, "markdown"], [bt3, "mdx"], [til3, "markdown"], [bt4, "markdown"]]) {
    const innerFence = outerFence === til3 ? til3 : bt3;
    const msg = [
      outerFence + lang,
      "# Draft Spec Inside Fence",
      innerFence + "swift",
      "let mock = 1",
      innerFence,
      "Inner mock worker fake-worker and image /Users/alice/inner-mock.png must stay stripped.",
      outerFence,
      "",
      "Real summary mentioning real-worker and /Users/alice/real-shot.png",
    ].join("\n");

    const stripped = stripFencedBlocks(msg, " ");
    assert.ok(!stripped.includes("Inner mock worker"), "stripFencedBlocks must strip text after nested close for " + outerFence + lang);
    assert.ok(stripped.includes("Real summary mentioning real-worker"), "stripFencedBlocks must preserve prose after outer close for " + outerFence + lang);

    const expectedSummary = "Real summary mentioning real-worker and /Users/alice/real-shot.png";
    assert.equal(calicoNotifySummary(msg), expectedSummary, "calicoNotifySummary aligned for " + outerFence + lang);
    assert.equal(firstCleanThreadLine(msg), expectedSummary, "firstCleanThreadLine aligned for " + outerFence + lang);

    const workerText = cleanTextForWorkerMatch(msg, "calico");
    assert.ok(!workerText.includes("fake-worker"), "cleanTextForWorkerMatch must exclude fake-worker inside nested markdown fence");
    assert.ok(workerText.includes("real-worker"), "cleanTextForWorkerMatch must keep real-worker after outer markdown close");

    const imgs = [...extractImagePaths(msg)];
    assert.deepEqual(imgs, ["/Users/alice/real-shot.png"], "extractImagePaths must ignore inner-mock.png and keep real-shot.png for " + outerFence + lang);
  }

  // Non-streaming EOF fallback when nested fence example inside outer markdown fence is intentionally unclosed
  const eofFallbackMsg = [
    bt3 + "markdown",
    "Unclosed fence example:",
    bt3 + "swift",
    "let unclosed = 1",
    bt3,
    "Recovered summary with real-worker and /Users/alice/recovered.png",
  ].join("\n");
  assert.equal(calicoNotifySummary(eofFallbackMsg), "Recovered summary with real-worker and /Users/alice/recovered.png", "calicoNotifySummary rolls back on unclosed inner fence");
  assert.equal(firstCleanThreadLine(eofFallbackMsg), "Recovered summary with real-worker and /Users/alice/recovered.png", "firstCleanThreadLine rolls back on unclosed inner fence");
  assert.ok(cleanTextForWorkerMatch(eofFallbackMsg, "calico").includes("real-worker"), "cleanTextForWorkerMatch preserves trailing worker on EOF fallback");
  assert.deepEqual([...extractImagePaths(eofFallbackMsg)], ["/Users/alice/recovered.png"], "extractImagePaths preserves trailing image on EOF fallback");
}

{
  // A closing fence longer than the opening one closes it; it opens nothing.
  const html = mdRender("~~~md\nin\n~~~~\n\noutside **bold**");
  assert.ok(/outside <strong>bold<\/strong>/.test(html), "a longer ~~~~ closes ~~~md: " + html);
}

console.log("OK: nested markdown fence inside <details> verified");
`
	if out, err := runNodeScript(t, filepath.Join(".."), script, appJSPath); err != nil {
		t.Fatalf("node verification failed: %v\n%s", err, string(out))
	}
}
