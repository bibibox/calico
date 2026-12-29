package web

import (
	"os"
	"path/filepath"
	"testing"
)

// The Hub's background flag on a personal session: a quiet mark after the sidebar row's name and a
// header tag beside the status. Status, dot and done cue stay as they were; flipping only the flag
// changes the row's signature and makes the in-place patch rebuild it.
func TestBackgroundRunMark(t *testing.T) {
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

const s = () => "";
const ctx = vm.createContext({
  ROUTER: "calico", KIND_LABEL: {}, STATUS_LABEL: { done: "已完成" }, state: { machines: [] },
  esc: (x) => String(x ?? "").replace(/[&<>"']/g, (c) => "&#" + c.charCodeAt(0) + ";"),
  tx: (k, fb) => fb,
  findWorkerForAgent: () => null, machineName: s, isWorker: () => false, autoName: () => false, isCalicoOwned: () => false,
  renderEngineModelBadge: () => ({ html: "", text: "", tip: "", engineName: "" }), resolveWorkerRunTuple: () => null,
  base: (x) => x, tilde: (x) => x, title: (v) => v.name, agentLabelOf: (v) => v.name,
  chatEntries: () => [], computeWorkerThreadMap: () => new Map(),
  effectiveAgentStatus: (v) => v.display_status, effectiveAgentLastError: s, effectiveAgentRetryCount: () => 0,
  agentTaskSummary: () => null, isRedundantWithLabel: () => false, liveCreatedMs: () => 0,
  formatCompactElapsed: s, fullTime: s, toValidTs: () => 0, formatHHMM24: s, blockedWorkerLabel: s, stopKind: s, stopKindLabel: s,
  sessRemindMode: s, remindBellHTML: s, engineGlyph: s, glyph: s, dutyOf: () => null, dutyButtonHTML: s,
});
vm.runInContext(["formatSidebarTodo", "herdStateOf", "itemSpec", "sentSig", "patchSidebarItemInPlace"].map(extractFn).join("\n") + "\n;globalThis.__t = { itemSpec, patchSidebarItemInPlace };", ctx);
const T = ctx.__t;

// A finished, unread personal session: the mark joins the name row, everything else is unchanged.
const agent = { is_agent: true, name: "mine", pane_id: "w1:p1", cwd: "/tmp", display_status: "done" };
const plain = T.itemSpec(agent), bg = T.itemSpec({ ...agent, background: true });
assert.ok(!plain.html.includes("item-bg") && !plain.patch.background);
assert.match(bg.html, /<span class="nm"[^>]*>mine<\/span><span class="item-bg" role="img" title="仍有后台任务在运行" aria-label="后台运行"><calico-purr><\/calico-purr><\/span>/);
assert.equal(bg.patch.background, true);
assert.match(bg.patch.itemCls, / has-bg /);
assert.equal(bg.patch.itemCls.replace(" has-bg", ""), plain.patch.itemCls, "only has-bg joins the card's classes");
assert.notEqual(bg.sig, plain.sig, "flipping only background repaints the row");
for (const k of ["status", "dotCls", "statusTitle", "subHtml", "cardTitle", "label"]) assert.equal(bg.patch[k], plain.patch[k], k + " unchanged");
assert.match(bg.html, /sub-done-cue/, "the done cue stays");
assert.ok(!T.itemSpec({ ...agent, is_agent: false, background: true }).html.includes("item-bg"), "shells never show it");

// The keyed patcher rebuilds a row whose mark comes or goes, before touching anything else.
const row = (hasBg) => {
  const a = { classList: { contains: (c) => c === "has-bg" && hasBg }, querySelector: () => null };
  return { classList: { contains: () => false }, querySelector: (q) => (q === "a.item" ? a : null) };
};
assert.equal(T.patchSidebarItemInPlace(row(false), bg), false);
assert.equal(T.patchSidebarItemInPlace(row(true), plain), false);

// The header: a hidden i18n tag right after the status, toggled by renderHead from the flag alone.
assert.match(html, /<span class="status" id="d-status"><\/span><span class="d-bg" id="d-bg" data-i18n="side.bgRun" data-i18n-title="side.bgRunTip" title="仍有后台任务在运行" hidden>后台运行<\/span>/);
assert.match(extractFn("renderHead"), /\$\("#d-bg"\)\.hidden = !v\.background;/);
for (const k of ["side.bgRun", "side.bgRunTip"]) assert.equal(i18n.split('"' + k + '":').length - 1, 2, k + " in zh and en");
`
	if out, err := runNodeScript(t, ".", script, tmpJS); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
