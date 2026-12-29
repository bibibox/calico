package calico

import (
	"path/filepath"
	"testing"
)

// The four automation tabs now share the Settings tablist. Verify that moving
// it between the two existing routes keeps keyboard focus and selection intact.
func TestAutomationInSettings(t *testing.T) {
	requireNode(t)
	script := `
const assert = require("assert/strict");
const fs = require("fs");
const vm = require("vm");
const html = fs.readFileSync("web/index.html", "utf8");
assert.doesNotMatch(html, /id="(?:nav-auto|rail-auto|auto-tabs)"/);
assert.match(html, /id="nav-prefs" href="#\/prefs"/);
const src = require("./scripts/web-bundle.cjs").readWebAppJS();
const events = {}, doc = {}, location = {};
const bar = {addEventListener(type, fn) { events[type] = fn; }};
const body = { parentElement: {}, before(el) {
  assert.equal(el, bar);
  bar.nextElementSibling = this;
  doc.activeElement = null;
}};
const nodes = {"#prefs-tabs":bar, "#auto-body":{...body}, "#prefs-body":{...body}};
const markup = html.match(/id="prefs-tabs"[^>]*>([\s\S]*?)<\/div>/)[1];
const buttons = [...markup.matchAll(/data-(prefs-)?tab="([^"]+)"/g)].map(([,pref,tab]) => ({
  dataset: pref ? {prefsTab:tab} : {tab},
  classList: {toggle() {}},
  setAttribute(k,v) { this[k] = v; },
  focus() { doc.activeElement = this; },
  closest() { return this; },
  click() { events.click({target:this, detail:0}); }
}));
assert.equal(buttons.length, 7);
const ctx = {view:"prefs", document:doc, location, $:s=>nodes[s], $$:s=>s==="#prefs-tabs button" ? buttons : []};
vm.runInNewContext(src.slice(src.indexOf("const prefsTabsEl ="), src.indexOf("let prefsPanelsLoadErr")),ctx);
function check(page, tab, index) {
  ctx.view = page;
  ctx.syncSettingsTabs(page, tab);
  assert.equal(bar.nextElementSibling, nodes["#"+page+"-body"]);
  assert.deepEqual(buttons.filter(b=>b.tabIndex===0), [buttons[index]]);
  assert.deepEqual(buttons.filter(b=>b["aria-selected"]==="true"), [buttons[index]]);
}
check("prefs", "appearance", 2);
buttons[2].focus();
events.keydown({key:"ArrowRight", preventDefault(){}});
assert.equal(location.hash, "#/auto?tab=memory");
check("auto", "memory", 3);
assert.equal(doc.activeElement, buttons[3]);
ctx.syncSettingsTabs("prefs", "notify"); // stale response cannot reclaim the tablist
assert.equal(bar.nextElementSibling, nodes["#auto-body"]);
events.keydown({key:"Home", preventDefault(){}});
assert.equal(location.hash, "#/prefs?tab=calico");
check("prefs", "calico", 0);
assert.equal(doc.activeElement, buttons[0]);
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("shared settings tabs: %v\n%s", err, out)
	}
}
