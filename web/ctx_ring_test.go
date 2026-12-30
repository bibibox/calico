package web

import (
	"os"
	"path/filepath"
	"testing"
)

// The composer's context ring: percent only with a reported window or Claude's
// own share, tokens alone otherwise, hidden without data or outside self-built sessions, and
// dropped whenever the chat stream opens, resets or closes.
func TestComposerContextRing(t *testing.T) {
	t.Parallel()
	tmpJS := filepath.Join(t.TempDir(), "app.js")
	if err := os.WriteFile(tmpJS, AppJS(), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const src = fs.readFileSync(process.argv[1], "utf8");
const html = fs.readFileSync("index.html", "utf8");
const i18n = fs.readFileSync("i18n.js", "utf8");
function extractFn(name) {
  const idx = src.indexOf("function " + name + "(");
  assert.ok(idx >= 0, "missing " + name);
  let b = 0;
  for (let i = src.indexOf("{", src.indexOf(")", idx)); i < src.length; i++) {
    if (src[i] === "{") b++;
    else if (src[i] === "}" && --b === 0) return src.slice(idx, i + 1);
  }
  throw new Error("unterminated " + name);
}

// Wiring: below the input beside the working directory in #composer, cleared on open / reset / close, redrawn by renderHead.
const composer = html.slice(html.indexOf('id="composer"'));
assert.match(composer.split("</form>")[0], /<button type="button" id="d-stop"[^]*?<\/button>\s*<button class="send" type="submit"[^]*?<\/button>\s*<\/span>\s*<\/div>\s*<\/div>\s*<div class="session-env">\s*<button [^>]*id="d-env"[^>]*><\/button>\s*<button [^>]*id="ctx-ring"/);
const openChat = extractFn("openChat");
assert.match(openChat, /leaveChatFeed\(th\);\s*clearCtxUsage\(\);/);
assert.match(openChat, /chat\.reset = \(\) => \{\s*if \(!alive\(\)\) return;\s*clearCtxUsage\(\);/);
// The feed's connection, reopened by EventSource or the feed itself, may carry none: every (re)open drops the old usage.
assert.match(openChat, /const alive = [^\n]*\n[\s\S]*?chat\.open = \(\) => \{ if \(alive\(\)\) clearCtxUsage\(\); \};/);
assert.match(openChat, /chat\.usage = \(u\) => \{\s*if \(alive\(\)\) drawCtxUsage\(u, id\);/);
assert.match(extractFn("openChatFeedES"), /es\.onopen = \(\) => \{[\s\S]*?f\.usage = null;[\s\S]*?v\.open\?\.\(\)/);
assert.match(extractFn("closeStream"), /clearCtxUsage\(\);/);
assert.match(extractFn("renderHead"), /drawCtxUsage\(\$\("#ctx-ring"\)\?\._ctx, current\);/);
for (const k of ["ctxAria", "ctxTokens", "ctxCompacted", "ctxUsedOf", "ctxUsedOnly", "ctxAwaiting", "ctxCompactedAt"]) {
  assert.equal(i18n.split('"detail.' + k + '":').length - 1, 2, k + " in zh and en");
}
// The ring opens what fills the context, read then and with each usage reported while it is open.
assert.match(composer.split("</form>")[0], /id="ctx-ring" popovertarget="d-context"[^]*<div class="session-pop" id="d-context" popover><\/div>/);
assert.match(openChat, /if \(pop\?\._ask\) \{\s*pop\._ask = null;\s*if \(isPopoverShown\(pop\)\) pop\.hidePopover\(\);/);
// It opens up and to the left, its right edge on the ring's.
assert.match(src, /anchorPopover\(pop, trigger, \{ align: pop\.id === "d-context" \? "end" : "start",/);
assert.match(src, /opts\.align === "end" \? r\.right - w : r\.left\), vw - w - margin\)/);
assert.match(openChat, /if \(alive\(\) && isPopoverShown\(\$\("#d-context"\)\)\) loadCtxParts\(\);/);

function node() {
  const attrs = {};
  return { textContent: "", setAttribute(k, v) { attrs[k] = String(v); }, getAttribute: (k) => attrs[k] };
}
const parts = { ".used": node(), ".ctx-ring-lbl": node(), ".ctx-ring-tip": node() };
const cls = new Set();
const ring = Object.assign(node(), {
  hidden: true, _ctx: null,
  classList: { toggle: (c, on) => (on ? cls.add(c) : cls.delete(c)), contains: (c) => cls.has(c) },
  querySelector: (s) => parts[s],
});
const panes = { mine: { name: "mine" }, worker: { name: "w-1" } };
const ctx = {
  view: "pane", shell: false,
  $: (s) => (s === "#ctx-ring" ? ring : null),
  find: (id) => panes[id],
  isShell: () => ctx.shell,
  isCalicoOwned: (v) => v.name === "w-1",
  tx: (k, zh, vars) => zh.replace(/\{(\w+)\}/g, (_, n) => vars[n]),
  formatCalendarTimeCompact: (ms) => "T" + ms,
};
vm.createContext(ctx);
vm.runInContext(["chpCompactTokens", "clearCtxUsage", "drawCtxUsage"].map(extractFn).join("\n") + src.match(/const ctxTokens = [^\n]*/)[0].replace("const", "\nvar"), ctx);
const lbl = () => parts[".ctx-ring-lbl"].textContent, tip = () => parts[".ctx-ring-tip"].textContent;
const arc = () => Number(parts[".used"].getAttribute("stroke-dasharray").split(" ")[0]);

// Codex: a reported window gives the ring (at the actual share) and a percent; pointed at, one line says of how much.
ctx.drawCtxUsage({ used: 42180, window: 258400 }, "mine");
assert.equal(ring.hidden, false);
assert.equal(lbl(), "16%");
assert.equal(tip(), "上下文 42.2k / 258k");
assert.equal(cls.has("no-pct"), false);
assert.ok(Math.abs(arc() - 42180 / 258400 * 100) < 1e-9, String(arc()));
assert.equal(ring.getAttribute("aria-label"), "上下文用量 16%");

// A tiny share is "<1%", never 0%, and the ring isn't empty; past the window the number says so, the ring just fills.
ctx.drawCtxUsage({ used: 33, window: 1000000 }, "mine");
assert.equal(lbl(), "<1%");
assert.equal(tip(), "上下文 33 / 1M");
assert.ok(arc() > 0 && arc() < 1, String(arc()));
ctx.drawCtxUsage({ used: 210000, window: 200000 }, "mine");
assert.equal(lbl(), "105%");
assert.equal(arc(), 100);

// Claude: no window, so tokens only, without a ring or a made-up percent.
ctx.drawCtxUsage({ used: 250015 }, "mine");
assert.equal(lbl(), "250k tokens");
assert.equal(cls.has("no-pct"), true);
assert.equal(tip(), "上下文已用 250k，上限未知");

// Claude's own report: its share is the label and the ring, its input and the model's capacity the line.
ctx.drawCtxUsage({ used: 435146, native: true, pct: 44, capacity: 1000000 }, "mine");
assert.equal(lbl(), "44%");
assert.ok(Math.abs(arc() - 44) < 1e-9, String(arc()));
assert.equal(cls.has("no-pct"), false);
assert.equal(tip(), "上下文 435k / 1M");
// A reported 0 (pct omitted) is a share, read "<1%".
ctx.drawCtxUsage({ used: 1200, native: true }, "mine");
assert.equal(lbl(), "<1%");

// After a compaction, the old figure is gone until the next report.
ctx.drawCtxUsage({ used: 0, compacted_at: 1700000000000 }, "mine");
assert.equal(ring.hidden, false);
assert.equal(lbl(), "已压缩");
assert.equal(tip(), "刚压缩，等待新的用量");
ctx.drawCtxUsage({ used: 9000, window: 258400, compacted_at: 1700000000000 }, "mine");
assert.equal(lbl(), "3%");
assert.equal(tip(), "上下文 9.0k / 258k");

// Nothing reported, a Calico-owned pane, or a shell: hidden.
ctx.drawCtxUsage({}, "mine");
assert.equal(ring.hidden, true);
ctx.drawCtxUsage({ used: 5000, window: 200000 }, "worker");
assert.equal(ring.hidden, true);
ctx.shell = true;
ctx.drawCtxUsage({ used: 5000, window: 200000 }, "mine");
assert.equal(ring.hidden, true);
ctx.shell = false;

// Reset / switch / reconnect: cleared, and renderHead's redraw keeps it hidden.
ctx.drawCtxUsage({ used: 5000, window: 200000 }, "mine");
assert.equal(ring.hidden, false);
ctx.clearCtxUsage();
assert.equal(ring.hidden, true);
ctx.drawCtxUsage(ring._ctx, "mine");
assert.equal(ring.hidden, true);

// What fills the context: every part the Hub names has words in both languages.
const order = fs.readFileSync("../internal/calico/context_parts.go", "utf8").match(/contextPartOrder = \[\]string\{([^}]*)\}/)[1].match(/\w+/g);
const named = src.slice(src.indexOf("const CTX_PARTS = "), src.indexOf("async function loadCtxParts("));
assert.ok(order.length > 5);
for (const k of ["Title", "Free", "PartRest", "ListIntro", "NoParts", "Estimated", "NoTools", ...order.map((n) => "Part." + n)]) {
  assert.equal(i18n.split('"detail.ctx' + k + '":').length - 1, 2, k + " in zh and en");
}
let focused = "";
const opened = [], pop = { at: null, querySelector: () => pop.at, querySelectorAll: (sel) => (sel === "details[open]" ? opened
  : ["files", "tools"].map((part) => ({ dataset: { part }, firstElementChild: { focus: () => { focused = part; } } }))) };
const answers = [], asked = [];
Object.assign(ctx, {
  current: "mine", $: (sel) => (sel === "#ctx-ring" ? ring : sel === "#d-context" ? pop : null),
  esc: (t) => String(t).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/"/g, "&quot;"),
  base: (f) => f.split("/").pop(), setHTML: (el, h) => { el.html = h; }, paneURL: (id, rest) => id + "/" + rest,
  api: (url) => { asked.push(url); return new Promise((ok, fail) => answers.push({ ok, fail })); },
});
vm.runInContext(named.replace("const CTX_PARTS", "var CTX_PARTS") + "async " + extractFn("loadCtxParts") + extractFn("drawCtxParts"), ctx);
const settle = () => new Promise((r) => setImmediate(r));
(async () => {
  ctx.drawCtxUsage({ used: 290000, native: true, pct: 29, capacity: 1000000, compacted_at: 1700000000000 }, "mine");
  ctx.loadCtxParts();
  assert.ok(pop.html.includes("290k / 1M") && pop.html.includes("加载中"), pop.html); // the ring's total at once
  opened.push({ dataset: { part: "tools" } });
  answers.pop().ok({ used: 290113, window: 1000000, estimated: true, no_tools: true, parts: [
    { name: "messages", tokens: 254133 },
    { name: "tools", tokens: 15081, items: [{ name: "Artifact", tokens: 6280 }, { name: "<b>", tokens: 40 }] },
    { name: "files", tokens: 2859, items: [{ name: "/home/me/AGENTS.md", tokens: 2859 }] },
    { name: "New \"part\"", tokens: 300 }] });
  await settle();
  assert.deepEqual(asked, ["mine/context"]);
  for (const want of ['<i data-part="messages" style="width:25.41%"></i>', "<span>对话及其他</span><b>254k</b><em>25.4%</em>",
    '<details data-part="tools" open><summary>', "<b>6.3k</b>", "&lt;b&gt;".replace("&gt;", ">"), '<span title="/home/me/AGENTS.md">AGENTS.md</span>',
    '<details data-part="files"><summary>', "New &quot;part&quot;", "<em>&lt;0.1%</em>", "<span>剩余</span><b>710k</b>", "<p>分项为估算值 · 工具没有记录，算在对话里 · 最近一次压缩：T1700000000000</p>"]) {
    assert.ok(pop.html.includes(want), want + " in " + pop.html);
  }
  assert.equal(focused, "");
  pop.at = { parentElement: { dataset: { part: "tools" } } }; // a refresh keeps the keyboard where it was
  ctx.drawCtxParts();
  assert.equal(focused, "tools");
  pop.at = null;
  // Once the stream reopens, what was read before may be another transcript's.
  ctx.clearCtxUsage();
  ctx.loadCtxParts();
  assert.ok(!pop.html.includes("AGENTS.md") && !pop.html.includes("290k"), pop.html);
  answers.pop().ok({ used: 9000, window: 1000000, estimated: true, parts: [{ name: "files", tokens: 1, items: [{ name: "/AGENTS.md", tokens: 1 }] }] });
  await settle();
  // A read of the chat left behind, or one a later read overtook, is dropped; what was shown stays while the next is on its way.
  ctx.loadCtxParts();
  assert.ok(pop.html.includes("AGENTS.md") && !pop.html.includes("加载中"));
  const late = answers.pop();
  ctx.current = "worker";
  ctx.loadCtxParts();
  assert.ok(!pop.html.includes("AGENTS.md"));
  late.ok({ used: 1, parts: [{ name: "messages", tokens: 1 }] });
  await settle();
  assert.ok(pop.html.includes("加载中"));
  answers.pop().ok({ used: 5000, parts: [] });
  await settle();
  assert.ok(pop.html.includes("<p>没有分项记录，只有总量</p>") && !pop.html.includes("ctx-bar"), pop.html);
  ring._ctx = { used: 0, compacted_at: 1700000000000 }; // the time of a compaction shows with no parts too
  ctx.loadCtxParts();
  answers.pop().ok({ used: 0, parts: [] });
  await settle();
  assert.ok(pop.html.includes("<p>刚压缩，等待新的用量 · 最近一次压缩：T1700000000000</p>"), pop.html);
  ctx.loadCtxParts();
  answers.pop().fail(new Error("断开了"));
  await settle();
  assert.ok(pop.html.includes("断开了"));
  console.log("ok");
})().catch((err) => { console.error(err); process.exit(1); });
`
	if out, err := runNodeScript(t, "", script, tmpJS); err != nil {
		t.Fatalf("context ring test failed: %v\n%s", err, out)
	}
}
