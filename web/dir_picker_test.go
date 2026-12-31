package web

import (
	"strings"
	"testing"
)

// The directory picker (00), without its page: what it lists, what each key and click picks, and what becomes of the
// field. The renderer is left out; the answers are a hub's, given in order.
func TestDirPicker(t *testing.T) {
	t.Parallel()
	script := `
const assert = require("node:assert/strict"), vm = require("vm"), fs = require("fs");
const core = fs.readFileSync("js/00-core-api-pickers.js", "utf8");
const cut = (from, to) => { const i = core.indexOf(from), j = core.indexOf(to, i); assert.ok(i >= 0 && j > i, from); return core.slice(i, j); };
class El {
  constructor() { this.value = ""; this.on = {}; this.attrs = {}; this.heard = []; this.kids = []; this.hidden = false; this.disabled = false; this.dataset = {}; this.parentNode = { insertBefore() {} }; }
  addEventListener(k, f) { (this.on[k] ||= []).push(f); }
  dispatchEvent(e) { this.heard.push(e.type + ":" + this.value); for (const f of this.on[e.type] || []) f(e); }
  setAttribute(k, v) { this.attrs[k] = v; }
  removeAttribute(k) { delete this.attrs[k]; }
  getBoundingClientRect() { return { width: 300 }; }
  append(...x) { this.kids.push(...x); }
  closest() { return null; }
  focus() { c.document.activeElement = this; }
  blur() {}
}
const classes = new Set(), pop = Object.assign(new El(), { classList: { contains: (x) => classes.has(x), toggle: (x, v) => (v ? classes.add(x) : classes.delete(x)), remove: (x) => classes.delete(x) }, contains: () => false });
const parts = { "#dp-find": new El(), "#dp-use": new El() }, asked = [];
const HOME = "/home/me";
const c = vm.createContext({
  Event, setTimeout, clearTimeout, URLSearchParams, console, state: { machines: [{ id: "", home: HOME }, { id: "far" }], agents: [{ cwd: HOME + "/.calico/router" }], shells: [] },
  document: { createElement: () => new El(), activeElement: null, documentElement: { clientWidth: 1200 } }, store: { get: () => [], set() {} },
  tx: (k, zh, v) => zh.replace(/\{(\w+)\}/g, (_, n) => v[n]), $: (sel) => parts[sel], narrow: () => c.phone, phone: false, closePick() {}, trackOverlayDuringDialogAnim() {}, cancelOverlayAnimTrack() {},
  syncOverlayLayer() {}, initManualPopover() {}, clearPopoverAnchorStyles() {}, anchorVisibleInViewport: () => true, anchorPopover() {}, dirPop: pop, dirBack: {}, DIR_FOLDER_SVG: "", DIR_REPO_SVG: "", DIR_CHEV_SVG: "",
  api: (url) => new Promise((resolve, reject) => asked.push({ q: Object.fromEntries(new URLSearchParams(url.split("?")[1])), resolve, reject })),
});
c.document.body = new El();
vm.runInContext(cut("  const tilde = ", "\n") + "\n" + cut("  const dirRecentKey", "  function renderDirPop()") + cut("  // What the footer picks", '  dirPop.addEventListener("mousedown"') + cut("  function enhanceDirInput(", "  let toastPriorFocus")
  // What the page would show of it: the footer's button, and the sheet or form it is in.
  + "function renderDirPop() { const at = dirCommitPath(dirCtx), use = $('#dp-use'); positionDirPop(); use.hidden = !at; use.disabled = dirTooWide(dirCtx, at); use.dataset.dpCommit = at; }"
  + "globalThis.rows = () => dirRows(dirCtx); globalThis.ctx = () => dirCtx;", c);
const tick = () => new Promise((r) => setTimeout(r, 0)), wait = () => new Promise((r) => setTimeout(r, 200));
const find = parts["#dp-find"];
const type = (box, v) => { box.value = v; box.dispatchEvent(new Event("input")); };
const key = (box, k) => { const e = { key: k, stopped: false, preventDefault() { e.stopped = true; }, stopPropagation() {} }; for (const f of box.on.keydown) f(e); return e.stopped; };
const paths = () => Array.from(c.rows(), (r) => r.path), hi = () => c.rows()[c.ctx().hi]?.path;
const answer = async (r) => { asked.at(-1).resolve({ home: HOME, exists: true, dirs: [], ...r }); await tick(); };
const REPOS = { recent: [{ path: HOME, display: "~", label: "主目录" }], repos: [
  { path: HOME + "/src/app" }, { path: HOME + "/src/godel", worktrees: [HOME + "/src/godel-fix", HOME + "/wt/other"] }, { path: HOME + "/old/godel" } ] };
find.addEventListener("input", c.dirTyped); find.addEventListener("keydown", c.dirKeydown); // as the picker wires its own box

(async () => {
  assert.equal(c.tildeForMachine(HOME + "/app", ""), "~/app");
  assert.equal(c.tildeForMachine("/home/meow/app", ""), "/home/meow/app", "a home's name is no prefix of another's");
  assert.equal(c.tildeForMachine("/Users/x/app", "far"), "~/app", "a home not known yet: the old guess");

  // In a form: the repositories, latest first; the linked ones folded away, their worktrees under them.
  const got = [], taken = (m, ps) => (ps.includes(HOME + "/src/godel-fix") ? "已属于 Godel" : ps.includes(HOME + "/plain/used") ? "已属于 X" : "");
  const pick = c.inlineDirPick(new El(), new El(), { taken, onPick: (...a) => got.push(a), local: true });
  pick.open();
  assert.deepEqual(asked.at(-1).q, { path: "~", repos: "1" });
  await answer(REPOS);
  assert.deepEqual(paths(), ["~/src/app", "~/old/godel"]);
  assert.equal(c.ctx().folded, 1);
  assert.equal(key(find, "Enter"), true, "Enter never submits the form from the search box");
  assert.equal(got.length, 0);
  type(find, "GODEL");
  assert.deepEqual(paths(), ["~/old/godel", "~/src/godel"], "one that can be picked comes first");
  assert.equal(hi(), "~/old/godel");
  assert.equal(c.rows()[1].from, "~/src · 2 个 worktree");
  key(find, "ArrowDown");
  assert.equal(hi(), "~/old/godel", "the keys pass over a linked one");
  type(find, "other");
  assert.deepEqual([paths(), hi(), c.rows()[0].from], [["~/wt/other"], undefined, "~/wt · godel 的 worktree"], "a worktree is found by its own name, linked with its repository");
  type(find, "app");
  key(find, "Enter");
  assert.deepEqual([got.pop(), c.ctx()], [["~/src/app", ""], null]);

  // Enter pressed before the repositories are here waits for them.
  pick.open(); type(find, "app"); key(find, "Enter");
  assert.equal(got.length, 0);
  await answer(REPOS);
  assert.deepEqual(got.pop(), ["~/src/app", ""]);

  // A path typed: Enter pressed before its answer waits for it. Only what is there can be picked.
  pick.open(); await answer(REPOS);
  type(find, "~/src/app"); key(find, "Enter");
  assert.equal(got.length, 0);
  await wait();
  assert.equal(asked.at(-1).q.path, "~/src/app");
  await answer({ browse_display: "~/src/app", dirs: ["docs"] });
  assert.deepEqual(got.pop(), ["~/src/app", ""]);
  pick.open(); await answer(REPOS);
  type(find, "~/no"); await wait(); await answer({ exists: false, browse_display: "~", dirs: ["notes"], prefix: "no" });
  assert.deepEqual([paths(), hi(), parts["#dp-use"].hidden, pick.pending()], [["~/notes"], "~/notes", true, true]);
  key(find, "Tab");
  assert.equal(find.value, "~/notes/");
  type(find, "~/plain/used"); await wait(); await answer({ browse_display: "~/plain/used", dirs: ["sub"] });
  assert.equal(hi(), undefined, "a linked folder typed in full is not swapped for one inside it");
  // A whole home or disk is nothing to link.
  for (const wide of ["~", "~/", "/"]) {
    type(find, wide); await wait(); await answer({ browse_display: wide === "/" ? "/" : "~", dirs: ["src"] });
    key(find, "Enter");
    assert.deepEqual([hi(), got.length, !!c.ctx()], [undefined, 0, true], wide);
  }
  // An answer to what is no longer typed is dropped.
  type(find, "~/slow"); await wait();
  const slow = asked.at(-1);
  type(find, "app");
  slow.resolve({ home: HOME, exists: true, browse_display: "~/slow", dirs: ["x"] }); await tick();
  assert.deepEqual(paths(), ["~/src/app"]);

  // Browsing: a click only marks one, Enter takes it, the arrows walk; it starts from home however often one was picked.
  c.browseDirs("~"); await answer({ browse_display: "~", dirs: ["plain", "src"] });
  assert.equal(find.value, "");
  key(find, "ArrowDown"); key(find, "ArrowDown"); key(find, "ArrowRight");
  assert.equal(asked.at(-1).q.path, "~/src");
  await answer({ browse_display: "~/src", parent_display: "~", dirs: ["app"] });
  assert.equal(parts["#dp-use"].dataset.dpCommit, "~/src", "the folder itself, with none marked");
  key(find, "ArrowLeft");
  assert.equal(asked.at(-1).q.path, "~");
  await answer({ browse_display: "~", dirs: ["plain", "src"] });
  key(find, "ArrowDown"); key(find, "ArrowRight"); key(find, "ArrowDown"); // marked in the list on its way out
  await answer({ browse_display: "~/plain", dirs: ["a", "b"] });
  assert.equal(hi(), undefined, "a mark never moves to another folder");
  key(find, "Enter");
  assert.deepEqual(got.pop(), ["~/plain", ""]);
  pick.open();
  assert.equal(pick.input.value, "", "a form starts over");

  // Escape undoes a search first; then it is the form's, or closes the picker.
  await answer(REPOS);
  const esc = () => { const e = { stopped: false, preventDefault() { e.stopped = true; }, stopPropagation() {} }; c.dirEscape(e); return e.stopped; };
  type(find, "app");
  assert.deepEqual([esc(), find.value, !!c.ctx()], [true, "", true]);
  c.ctx().opts.stay = () => true;
  assert.deepEqual([esc(), !!c.ctx()], [false, true]);
  c.ctx().opts.stay = () => false;
  assert.deepEqual([esc(), c.ctx()], [true, null]);

  // An older computer lists no repositories: its folders. One offline takes a full path as typed.
  pick.open(); await answer({ recent: [] });
  assert.deepEqual([c.ctx().mode, asked.at(-1).q], ["browse", { path: "~" }]);
  pick.close();
  pick.open(); await answer({ offline: true, exists: false });
  assert.equal(c.ctx().mode, "repos");
  type(find, "/w/site"); await wait(); await answer({ offline: true, exists: false, browse_display: "/w/site" });
  key(find, "Enter");
  assert.deepEqual(got.pop(), ["/w/site", ""]);

  // A mark or a folder walked into is as undecided as something typed; Escape drops it, on a computer without
  // repositories too.
  pick.open(); await answer({ recent: [] }); await answer({ browse_display: "~", dirs: ["plain"] });
  assert.equal(pick.pending(), false);
  key(find, "ArrowDown");
  assert.deepEqual([pick.pending(), esc(), asked.at(-1).q.path], [true, true, "~"]);
  await answer({ browse_display: "~", dirs: ["plain"] });
  assert.equal(pick.pending(), false);
  c.browseDirs("~/plain"); await answer({ browse_display: "~/plain", dirs: [] });
  assert.equal(pick.pending(), true);
  pick.close();

  // Below a field: its own suggestions and recent folders come first, never Calico's own. One searches in the picker,
  // so the field, which a form may save at any moment, holds nothing but folders.
  for (const phone of [false, true]) {
    c.phone = phone; asked.length = 0; c.document.activeElement = null;
    const field = new El(); field.value = "~/was";
    const ctrl = c.enhanceDirInput(field, { shortcuts: () => [{ path: HOME + "/src/godel-fix", display: "~/src/godel-fix", label: "Godel" }] });
    field.on.click[0](); await answer(REPOS);
    assert.equal(c.document.activeElement === find, !phone, "no keyboard over a phone's sheet until one searches");
    assert.deepEqual(paths(), ["~/src/godel-fix", "~", "~/src/app", "~/src/godel", "~/old/godel"]);
    type(find, "~godel");
    assert.equal(c.ctx().mode, "repos", "no path begins like that");
    type(find, "app");
    assert.equal(hi(), "~/src/app");
    c.closeDirPick(true);
    assert.deepEqual([field.value, field.heard, c.ctx(), find.value], ["~/was", [], null, ""]);
    c.openDirPick(field); await answer(REPOS);
    type(find, "app"); key(find, "Enter");
    assert.deepEqual([field.value, field.heard], ["~/src/app", ["input:~/src/app", "change:~/src/app"]]);
    if (!phone) assert.equal(c.document.activeElement, field, "the focus is back in the field");
    // A path may name a folder to be made, and is no other one of like name.
    c.openDirPick(field); await answer(REPOS);
    type(find, "~/new"); key(find, "Enter"); await wait();
    assert.equal(field.value, "~/src/app", "not before it is known");
    await answer({ exists: false, browse_display: "~", dirs: ["news"] });
    assert.equal(field.value, "~/new");
    // Enter while a folder browsed to is still on its way waits for that one.
    c.openDirPick(field); await answer(REPOS);
    c.browseDirs("~/src"); await answer({ browse_display: "~/src", dirs: ["app"] });
    c.browseDirs("~/src/app"); key(find, "Enter");
    assert.ok(c.ctx());
    await answer({ browse_display: "~/src/app", dirs: [] });
    assert.equal(field.value, "~/src/app");
    // Its computer changed while open: that one's folders. Written in by hand, the field is right and the picker goes.
    c.openDirPick(field); await answer(REPOS); type(find, "god");
    ctrl.refresh();
    assert.deepEqual([find.value, asked.at(-1).q.repos], ["", "1"]);
    type(field, "");
    assert.deepEqual([field.value, c.ctx()], ["", null]);
  }
  process.stdout.write("ok");
})().catch((e) => { process.stdout.write("FAIL " + (e && e.stack || e)); process.exitCode = 1; });
`
	out, err := runNodeScriptOutput(t, "", script)
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("directory picker: %v\n%s", err, out)
	}
}
