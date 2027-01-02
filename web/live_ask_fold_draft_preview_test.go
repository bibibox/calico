package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Extracts the bundle's named functions into a vm context with the stand-ins a case gives them.
const askFoldPrelude = `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const src = fs.readFileSync(process.argv[1], "utf8");
const css = process.argv[2] ? fs.readFileSync(process.argv[2], "utf8") : "";
function extractFn(name) {
  let idx = src.indexOf("function " + name + "(");
  assert.ok(idx >= 0, "missing " + name);
  if (src.slice(idx - 6, idx) === "async ") idx -= 6;
  let b = 0;
  for (let i = src.indexOf("{", src.indexOf(")", idx)); i < src.length; i++) {
    if (src[i] === "{") b++;
    else if (src[i] === "}" && --b === 0) return src.slice(idx, i + 1);
  }
  throw new Error("unterminated " + name);
}
const load = (ctx, fns) => {
  vm.createContext(ctx);
  vm.runInContext(fns.map(extractFn).join("\n") + "\n;globalThis.__t = { " + fns.join(", ") + " };", ctx);
  return ctx.__t;
};
const esc = (x) => String(x ?? "").replace(/[&<>"']/g, (c) => "&#" + c.charCodeAt(0) + ";");
const tx = (k, fb, p) => fb.replace(/\{(\w+)\}/g, (_, n) => p?.[n] ?? "");
const plain = (x) => JSON.parse(JSON.stringify(x));
`

// The live confirmation sheet (#live, #wd-live) folds on this page only: the fold sits by View terminal apart
// from Esc, sends nothing, hides the choices and draft without touching them, survives patches of the same
// showing, and opens again for another showing or dialog.
func TestLiveAskFold(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	js, cssPath := filepath.Join(dir, "app.js"), filepath.Join(dir, "app.css")
	if err := os.WriteFile(js, inlinedAppJS(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cssPath, AppCSS(), 0o600); err != nil {
		t.Fatal(err)
	}
	i18n, err := os.ReadFile("i18n.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"calico.askFold", "calico.askUnfold", "calico.askFoldTip", "calico.askUnfoldTip"} {
		if n := strings.Count(string(i18n), `"`+key+`":`); n != 2 {
			t.Errorf("i18n key %s must appear once in zh and once in en, got %d", key, n)
		}
	}
	script := askFoldPrelude + `
// 1. The head carries the question and the fold beside View terminal; Esc stays in the keys row.
const A = load({ esc, tx, showRaw: false, readDialog: (q) => ({ q, blocks: [] }), loginAuthHintHTML: () => "" }, ["askHTML", "askTicks", "askBodyHTML", "askOptsHTML", "askChoiceSaid", "askWants", "stopKindLabel"]);
const html = A.askHTML({ id: "d1", interaction: { id: "i1" }, question: "Allow edit?", screen: "Allow edit?", choices: [{ text: "1", label: "Yes" }] }, "claude");
const head = html.slice(html.indexOf('class="ask-head"'), html.indexOf('class="ask-q"'));
assert.match(head, /<span class="ask-sum">Allow edit\?<\/span>/);
assert.match(head, /data-raw>[^<]*<\/button><button type="button" class="ask-fold" data-ask-fold aria-expanded="true"[^>]*>折叠<\/button>/);
assert.doesNotMatch(html.slice(html.indexOf('class="pq-opts"')), /data-ask-fold/);
// Both live boxes fold before any answer path runs.
for (const start of ['$("#live").addEventListener("click"', 'wdLiveEl?.addEventListener("click"']) {
  const i = src.indexOf(start);
  assert.ok(i > 0, start);
  assert.match(src.slice(i, src.indexOf("answerLiveChoice", i)), /hasAttribute\("data-ask-fold"\)\) \{ toggleAskFold\(/, start);
}

// 2. Folding and patching, on a small DOM.
const doc = { activeElement: null };
function el(tag, cls = "", attrs = {}, kids = [], text = "") {
  const set = new Set(cls.split(" ").filter(Boolean));
  const e = {
    tagName: tag.toUpperCase(), attrs: { ...attrs }, children: [], parentNode: null, dataset: {}, style: {}, _t: text, innerHTML: "", value: "", scrollTop: 0,
    get className() { return [...set].join(" "); }, set className(v) { set.clear(); v.split(" ").forEach((c) => set.add(c)); }, get textContent() { return e._t + e.children.map((k) => k.textContent).join(""); },
    set textContent(v) { e._t = String(v); },
    classList: { contains: (c) => set.has(c), toggle: (c, on = !set.has(c)) => { if (on) set.add(c); else set.delete(c); return on; } },
    getAttribute: (k) => (k in e.attrs ? e.attrs[k] : null),
    setAttribute: (k, v) => { e.attrs[k] = String(v); },
    hasAttribute: (k) => k in e.attrs,
    matches: (sel) => sel.split(",").some((s) => {
      const m = /^([a-z]*)((?:\.[\w-]+)*)(?:\[([\w-]+)\])?$/.exec(s.trim());
      return !!m && (!m[1] || m[1].toUpperCase() === e.tagName) && m[2].split(".").filter(Boolean).every((c) => set.has(c)) && (!m[3] || m[3] in e.attrs);
    }),
    closest: (sel) => { for (let c = e; c; c = c.parentNode) if (c.matches(sel)) return c; return null; },
    querySelector: (sel) => { for (const k of e.children) { if (k.matches(sel)) return k; const f = k.querySelector(sel); if (f) return f; } return null; },
    contains: (n) => { for (let c = n; c; c = c.parentNode) if (c === e) return true; return false; },
    appendChild: (n) => { n.parentNode = e; e.children.push(n); return n; },
    insertBefore: (n, ref) => { n.parentNode = e; const i = e.children.indexOf(ref); if (i < 0) e.children.push(n); else e.children.splice(i, 0, n); return n; },
    replaceChild: (n, old) => { n.parentNode = e; e.children.splice(e.children.indexOf(old), 1, n); old.parentNode = null; return old; },
    remove: () => { const p = e.parentNode; if (p) { p.children.splice(p.children.indexOf(e), 1); e.parentNode = null; } },
    cloneNode: () => el(tag, [...set].join(" "), e.attrs, e.children.map((k) => k.cloneNode()), e._t),
    focus: () => { doc.activeElement = e; },
  };
  kids.forEach((k) => e.appendChild(k));
  return e;
}
const card = (id, it, q, cur = 0, ctx = "", dot = "dot blocked") => el("div", "ask", { "data-ask-id": id, "data-ask-interaction": it }, [
  el("div", "ask-head", {}, [el("span", dot), el("span", "who", {}, [], "claude"), el("span", "ask-wants", {}, [], "wants " + q), el("span", "ask-sum", {}, [], q),
    el("button", "", { "data-raw": "" }, [], "查看终端"), el("button", "ask-fold", { "data-ask-fold": "", "aria-expanded": "true" }, [], "折叠")]),
  el("div", "ask-q", {}, [el("div", "q", {}, [], q), ...(ctx ? [el("div", "ctx", {}, [el("p", "", {}, [], ctx)])] : [])]),
  el("div", "pq-opts", {}, [...["Yes", "No"].map((l, i) => { const b = el("button", "pq-opt" + (cur === i ? " is-primary" : ""), { "data-choice": String(i) }, [], l); b.innerHTML = l; return b; }),
    el("button", "pq-opt is-ghost", { "data-k": "esc" }, [], "Esc 取消")]),
  el("form", "ask-freeform", {}, [el("input", "ask-freeform-input", { placeholder: "p" }), el("button", "ask-freeform-send", {}, [], "发送")]),
]);
const sticks = [], parsed = [];
const F = load({ tx, document: doc, nearBottom: (th) => th.near, stick: (th, was) => sticks.push(was),
  parseAskFragment: (html) => { parsed.push(html); return card("d9", "", html); },
  api: () => { throw new Error("folding sends nothing"); } }, ["patchAskCardInPlace", "setAskFold", "toggleAskFold", "mountOrPatchAskBox", "syncAskStop", "stopKindLabel", "askWants"]);
const live = card("d1", "i1", "Run rm -rf build?");
const fold = live.querySelector("[data-ask-fold]");
const input = live.querySelector(".ask-freeform-input");
const choice = live.querySelector(".pq-opt");
input.value = "only build/, keep dist";
doc.activeElement = input;
const th = { near: false };
F.toggleAskFold(fold, th);
assert.ok(live.classList.contains("is-folded"));
assert.deepEqual([fold.getAttribute("aria-expanded"), fold.textContent], ["false", "展开"]);
assert.equal(doc.activeElement, fold, "focus leaves the hidden input for the toggle");
assert.deepEqual(sticks, [false], "reading older messages: the thread stays where it is");
assert.equal(choice.classList.contains("is-primary"), true, "no option picked");
// The same showing patched again (an SSE tick, a refresh): still folded, its draft, choices and scroll as they were.
live.scrollTop = 80;
F.patchAskCardInPlace(live, card("d1", "i1", "Run rm -rf build/?", 0, "", "dot blocked is-router"));
assert.equal(live.querySelector(".dot").className, "dot blocked is-router", "whom it waits for may change under it");
{ // a node's live event says none: the card follows the Hub's state; the Hub's own word stands
  const box = el("div", "", {}, [card("n1", "", "Push?")]);
  const says = (l, stop) => { F.syncAskStop(box, l, stop); return [box.querySelector(".dot").className, box.querySelector(".ask-wants").textContent]; };
  const approval = { id: "n1", question: "Push?" };
  assert.deepEqual(says({ approval }, "router"), ["dot blocked is-router", "等 Calico 处理"]);
  assert.deepEqual(says({ approval, blocked_kind: "" }, "quota"), ["dot blocked is-router", "等 Calico 处理"]);
  assert.deepEqual(says({ approval }, ""), ["dot blocked", "需要你确认"]);
}
assert.ok(live.classList.contains("is-folded"));
assert.equal(live.querySelector(".ask-freeform-input"), input);
assert.equal(input.value, "only build/, keep dist");
assert.equal(live.querySelector(".pq-opt"), choice);
assert.equal(live.scrollTop, 80);
assert.equal(live.querySelector(".ask-sum").textContent, "Run rm -rf build/?", "the folded line follows the question");
// Opened again near the bottom: the thread keeps to its bottom.
th.near = true;
F.toggleAskFold(fold, th);
assert.ok(!live.classList.contains("is-folded"));
assert.deepEqual([fold.getAttribute("aria-expanded"), fold.textContent, sticks], ["true", "折叠", [false, true]]);
// A new showing of the same dialog opens expanded, and so does another dialog.
F.toggleAskFold(fold, th);
F.patchAskCardInPlace(live, card("d1", "i2", "Run rm -rf build/?"));
assert.notEqual(live.querySelector(".pq-opt"), choice, "its buttons are its own: a press on the last one's is no click on them");
assert.ok(!live.classList.contains("is-folded"), "a new showing alike is a new request");
assert.deepEqual([fold.getAttribute("aria-expanded"), live.scrollTop], ["true", 0], "read from its top");
F.toggleAskFold(fold, th);
F.patchAskCardInPlace(live, card("d2", "i2", "Push?"));
assert.ok(!live.classList.contains("is-folded"), "another dialog");
assert.equal(live.querySelector(".ask-wants").textContent, "wants Push?", "and what it wants leave for");
live.classList.toggle("is-full", true);
F.patchAskCardInPlace(live, card("d2", "i2", "Push?", 1));
assert.ok(live.classList.contains("is-full"), "its long code stays open");
F.patchAskCardInPlace(live, card("d2", "i3", "Push?"));
assert.ok(!live.classList.contains("is-full"), "till another request");
{ // its text, scrolled in place, is read from its top for another request, and stays put for the same one
  const c = card("d3", "i1", "Go?", 0, "why");
  const text = c.querySelector(".ctx");
  text.scrollTop = 30;
  F.patchAskCardInPlace(c, card("d3", "i1", "Go?", 1, "why"));
  assert.equal(text.scrollTop, 30);
  F.patchAskCardInPlace(c, card("d3", "i2", "Go?", 0, "why not"));
  assert.deepEqual([c.querySelector(".ctx"), text.scrollTop], [text, 0]);
}
{
  // An answer ticked is another showing of its question: what is being typed stays, unless it is on its way.
  const t = card("d4", "i1", "Which?"), was = t.querySelector(".ask-freeform-input");
  const next = (it, ticks) => { const n = card("d" + it, it, "Which?"); n.setAttribute("data-ask-ticks", ticks); return n; };
  F.patchAskCardInPlace(t, next("i2", "Which? [ ] a"));
  const typed = t.querySelector(".ask-freeform-input");
  assert.notEqual(typed, was);
  typed.value = "typed";
  F.patchAskCardInPlace(t, next("i3", "Which? [ ] a"));
  assert.deepEqual([t.querySelector(".ask-freeform-input") === typed, typed.value], [true, "typed"]);
  typed.disabled = true;
  F.patchAskCardInPlace(t, next("i4", "Which? [ ] a"));
  assert.notEqual(t.querySelector(".ask-freeform-input"), typed);
}
// An older node's card names no dialog: its words and digits as they read tell one request from the next; its
// cursor moving or its spacing is the same one.
const old = card("", "", "Choose job 123?", 0, "in /srv/a");
const oldInput = old.querySelector(".ask-freeform-input");
oldInput.value = "typed";
F.setAskFold(old, true);
old.scrollTop = 50;
F.patchAskCardInPlace(old, card("", "", " Choose  job\n123? ", 1, "in  /srv/a "));
assert.ok(old.classList.contains("is-folded"), "the same question, its cursor moved");
assert.deepEqual([old.querySelector(".ask-freeform-input") === oldInput, oldInput.value, old.scrollTop], [true, "typed", 50]);
for (const [q, ctx, why] of [["Choose job 456?", "in /srv/a", "another job id"], ["Choose job456?", "in /srv/a", "its words run together"],
  ["Choose job456?", "in /srv/b", "another path"]]) {
  F.setAskFold(old, true);
  old.scrollTop = 50;
  F.patchAskCardInPlace(old, card("", "", q, 0, ctx));
  assert.deepEqual([old.classList.contains("is-folded"), old.scrollTop], [false, 0], why);
}
assert.notEqual(old.querySelector(".ask-freeform-input"), oldInput, "its draft stays with the old one");

// The box: another pane's card, even one alike, is drawn anew, never patched; a frame with no dialog takes away a
// card an answer already let go of.
const mine = card("d9", "", "Deploy?");
F.setAskFold(mine, true);
const box = { _html: "A", _askPane: "w1:p1", innerHTML: "A", firstElementChild: mine };
F.mountOrPatchAskBox(box, "Deploy now?", "w1:p1");
assert.deepEqual([parsed.length, box.innerHTML, mine.classList.contains("is-folded")], [1, "A", true], "its own pane's: patched, still folded");
F.mountOrPatchAskBox(box, "Deploy now?", "w2:p1");
assert.deepEqual([parsed.length, box.innerHTML, box._askPane], [1, "Deploy now?", "w2:p1"], "another pane's, the same html too");
box._html = "";
F.mountOrPatchAskBox(box, "", "w2:p1");
assert.equal(box.innerHTML, "");
// Every frame goes to it with its pane, one with no dialog too.
assert.match(extractFn("drawLive"), /const htmlChanged = html !== box\._html;\n\s*mountOrPatchAskBox\(box, html, current\);/);
assert.match(extractFn("drawWdLive"), /mountOrPatchAskBox\(wdLiveEl, html, wdPaneId\);/);
assert.match(extractFn("primeWdLiveForOpen"), /mountOrPatchAskBox\(wdLiveEl, html, id\);/);
assert.match(extractFn("mountWdWorkingBar"), /mountOrPatchAskBox\(wdLiveEl, ""\);/);

// 3. The sheet keeps to 65% of its chat and scrolls under its head; folded, the head line alone.
const block = (sel) => { const i = css.indexOf("\n" + sel + " {"); assert.ok(i >= 0, "missing " + sel); return css.slice(i, css.indexOf("}", i)); };
assert.match(block(".live:has(> .ask)"), /max-height: 65%/);
assert.match(block(".live > .ask"), /min-height: 0; overflow: auto/);
assert.match(block(".live > .ask > .ask-head"), /position: sticky; top: 0/);
// What it asks alone shrinks: its text has no cap of its own (one by the window's height once pushed the input row
// out of the card).
assert.match(block(".live > .ask > .ask-q"), /flex: 0 1 content; height: 126px/);
assert.match(block(".live > .ask > .ask-q > .ctx"), /flex-shrink: 99999; min-height: 18px; max-height: none/);
assert.ok(css.includes(".live > .ask.is-folded > :not(.ask-head),\n.live > .ask.is-folded > .ask-head > :is(.who, .spacer, [data-raw]) { display: none; }"));
`
	if out, err := runNodeScript(t, ".", script, js, cssPath); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

// A draft's image thumbnail, in any composer (bindFiles) or an inline reply, opens the draft's previewable
// images from their local bytes at the clicked one: no upload wait, no path, no request, the draft untouched,
// remove still its own, and a chip drawn again meanwhile gets the focus back.
func TestDraftImagePreview(t *testing.T) {
	t.Parallel()
	js := filepath.Join(t.TempDir(), "app.js")
	if err := os.WriteFile(js, inlinedAppJS(t), 0o600); err != nil {
		t.Fatal(err)
	}
	script := askFoldPrelude + `
const opened = [], closeFns = [];
const body = {};
let pageChip = null;
const lbClose = {}, elsewhere = {};
const dc = { document: { activeElement: null, body, querySelector: (s) => (s === '[data-draft-img="fi4"]' ? pageChip : null) }, esc, tx,
  openLightbox: (items, i) => opened.push([items, i]),
  lightbox: { addEventListener: (ev, fn, o) => closeFns.push([ev, fn, o]), contains: (n) => n === lbClose } };
const D = load(dc, ["draftImgButton", "openDraftImages"]);
assert.match(D.draftImgButton({ id: "fi3", name: "a.png" }, "<img>"), /^<button type="button" class="draft-img" data-draft-img="fi3" aria-label="预览 a.png"><img><\/button>$/);

// 1. The helper: previewable images only, from the clicked one, by their own bytes (no thumbnail URL, no path).
const blob = (type) => ({ type, size: 7 });
const files = [
  { id: "fi1", name: "a.png", isImage: true, thumb: "blob:a", blob: blob("image/png"), uploading: true, phase: "uploading", path: "" },
  { id: "fi2", name: "notes.pdf", isImage: false, thumb: "", blob: blob("application/pdf") },
  { id: "fi3", name: "broken.png", isImage: true, thumb: "blob:b", blob: blob("image/png"), thumbFailed: true },
  { id: "fi4", name: "c.svg", isImage: true, thumb: "blob:c", blob: blob("image/svg+xml"), path: "/up/c.svg" },
  { id: "fi5", name: "d.heic", isImage: true, thumb: "", blob: blob("image/heic") },
];
const before = JSON.stringify(files);
let redrawn = null;
const form = { isConnected: true, querySelector: (s) => (s === '[data-draft-img="fi4"]' ? redrawn : null) };
const btn = (id) => ({ dataset: { draftImg: id }, isConnected: true, closest: (s) => (s === "form" ? form : null) });
const b4 = btn("fi4");
D.openDraftImages(files, b4);
assert.deepEqual(plain(opened), [[[{ blob: blob("image/png"), title: "a.png" }, { blob: blob("image/svg+xml"), title: "c.svg" }], 1]]);
assert.ok(opened[0][0][0].blob === files[0].blob && opened[0][0][1].blob === files[3].blob, "the draft's own bytes");
assert.equal(JSON.stringify(files), before, "the draft is untouched");
D.openDraftImages(files, btn("fi3"));
assert.equal(opened.length, 1, "a broken thumbnail opens nothing");
// Closing: the button there still has the focus back from the dialog; one drawn again meanwhile (a failed send
// putting files back ahead of it moves its place, not its id) gets it here, unless it is gone or hidden.
const [ev, onClose, o] = closeFns[0];
assert.deepEqual([ev, o.once], ["close", true]);
const chip = (hidden) => ({ focused: 0, focus() { this.focused++; }, closest: (s) => (hidden && s === "[hidden]" ? {} : null) });
redrawn = chip(false);
onClose();
assert.equal(redrawn.focused, 0);
b4.isConnected = false;
dc.document.activeElement = lbClose; // Chromium: still in the closed dialog as close fires
onClose();
assert.equal(redrawn.focused, 1, "its file's own chip");
dc.document.activeElement = elsewhere;
onClose();
assert.equal(redrawn.focused, 1, "focus gone elsewhere on its own stays there");
dc.document.activeElement = body;
onClose();
assert.equal(redrawn.focused, 2, "from the body too");
redrawn = chip(true);
onClose();
assert.equal(redrawn.focused, 0, "not in a hidden form");
redrawn = null;
onClose();
form.isConnected = false;
pageChip = chip(false);
onClose();
assert.equal(pageChip.focused, 1, "its form drawn anew: the page's chip of that file");

// 2. bindFiles (pane, drawer and main composers): its chips render the button, a click previews, remove stays apart.
const listeners = {}, previews = [], revoked = [];
const box = { hidden: true, innerHTML: "", addEventListener: (ev, fn) => { listeners[ev] = fn; } };
const picker = { addEventListener() {} };
const cform = { addEventListener() {} };
const B = load({ $: (sel) => (sel === ".files" ? box : sel === 'input[type="file"]' ? picker : null), tx, esc,
  fmtSize: (n) => n + " B", IMG_SVG: "<i-img>", VIDEO_SVG: "<i-vid>", FILE_SVG: "<i-file>", VIDEO_EXT: /\.mp4$/,
  draftImgButton: D.draftImgButton, openDraftImages: (list, b) => previews.push([list, b]),
  URL: { revokeObjectURL: (u) => revoked.push(u) } }, ["bindFiles"]);
B.bindFiles(cform, () => "");
const draft = files.map((f) => ({ ...f }));
cform._showFiles(draft);
const shown = [...box.innerHTML.matchAll(/data-draft-img="(\w+)"/g)].map((m) => m[1]);
assert.deepEqual(shown, ["fi1", "fi4"], "a button on each image with a working thumbnail");
assert.match(box.innerHTML, /<button type="button" class="draft-img" data-draft-img="fi1"[^>]*><img class="fi-thumb" src="blob:a" alt="" data-fi="0"><\/button>/);
const view = { dataset: { draftImg: "fi4" } };
listeners.click({ target: { closest: (s) => (s === "[data-draft-img]" ? view : null) } });
assert.equal(previews.length, 1);
assert.ok(previews[0][0] === cform._files && previews[0][1] === view, "the chip's own draft list");
assert.deepEqual([cform._files.length, revoked], [5, []], "previewing removes nothing");
listeners.click({ target: { closest: (s) => (s === "[data-rm]" ? { dataset: { rm: "0" } } : null) } });
assert.deepEqual([cform._files.length, revoked, previews.length], [4, ["blob:a"], 1], "remove is its own");

// 3. An inline reply's strip renders the same button, and its delegated click previews that draft's images.
const inline = [files[0], files[1]];
const R = load({ esc, tx, shortFileName: (n) => n, getInlineFiles: (id) => (id === "e7" ? inline : []), draftImgButton: D.draftImgButton }, ["renderInlineFilesHtml"]);
const strip = R.renderInlineFilesHtml("e7");
assert.equal(strip.match(/data-draft-img=/g)?.length, 1);
assert.equal(strip.match(/data-inline-file-rm=/g)?.length, 2);
const inlinePreviews = [];
const Q = load({ getInlineFiles: (id) => (id === "e7" ? inline : []), openDraftImages: (list, b) => inlinePreviews.push([list, b]) }, ["handleQuickOptionClick"]);
const thumb = { closest: (s) => (s === "[data-inline-box]" ? { dataset: { inlineBox: "e7" } } : null) };
let prevented = false;
(async () => {
  const took = await Q.handleQuickOptionClick({ target: { closest: (s) => (s === "[data-draft-img]" ? thumb : null) }, preventDefault: () => { prevented = true; } });
  assert.deepEqual([took, prevented, inlinePreviews.length], [true, true, 1]);
  assert.ok(inlinePreviews[0][0] === inline && inlinePreviews[0][1] === thumb);

  // 4. A draft image stays out of the message lightbox: neither its raw-image click nor its galleries take it.
  const G = load({}, ["extractGalleryMediaEl"]);
  const img = (inDraft) => ({ tagName: "IMG", dataset: {}, classList: { contains: () => false }, matches: () => false, currentSrc: "blob:x",
    getAttribute: () => "", closest: (s) => (inDraft && s.includes("[data-draft-img]") ? {} : null) });
  assert.equal(G.extractGalleryMediaEl(img(true)), null);
  assert.equal(plain(G.extractGalleryMediaEl(img(false))).item.url, "blob:x");
  assert.ok(src.includes('rawImg.closest(".thumb, .md-img-btn, .avatar, a[href], [data-draft-img]")'));
  // Closing the preview is no click outside an open inline reply.
  assert.ok(src.includes('#super-jump.has-lock-new, #lightbox")) return;'));

  // 5. The lightbox shows a draft's bytes from a URL of its own and never opens them as a page (an SVG would run
  // there with this origin); download stays. A message's image still opens.
  const stub = () => ({ attrs: {}, style: { removeProperty() {}, setProperty() {} }, classList: { toggle() {}, remove() {}, add() {} },
    setAttribute(k, v) { this.attrs[k] = String(v); }, removeAttribute(k) { delete this.attrs[k]; } });
  const made = [];
  const lc = { lbItems: [{ blob: files[3].blob, title: "c.svg" }], lbIdx: 0, lbShown: false, lbSeq: 0, lbTempUrl: "", lbCurMeta: null, lbScale: 1, lbX: 0, lbY: 0,
    lbImg: stub(), lbStatus: stub(), lbName: stub(), lbCount: stub(), lbPrevBtn: stub(), lbNextBtn: stub(), lbOpenLink: stub(), lbDlLink: stub(),
    lbZoomBtn: stub(), lbCloseBtn: null, lbSvg: null, document: { activeElement: null }, tx, cleanImgName: (n, fb) => fb,
    releaseLbTempUrl() {}, applyLbTransform() {}, updateLbMeta() {}, URL: { createObjectURL: (b) => { made.push(b); return "blob:own" + made.length; } } };
  const S = load(lc, ["showLbSlide", "setLbReady"]);
  await S.showLbSlide(0);
  lc.lbImg.onload();
  assert.deepEqual([made.length, made[0] === files[3].blob, lc.lbTempUrl, lc.lbImg.src], [1, true, "blob:own1", "blob:own1"]);
  assert.deepEqual([lc.lbOpenLink.href, lc.lbOpenLink.attrs["aria-disabled"]], ["#", "true"], "no new tab for a draft's bytes");
  assert.deepEqual([lc.lbDlLink.href, lc.lbDlLink.attrs.download], ["blob:own1", "c.svg"]);
  Object.assign(lc, { lbItems: [{ url: "https://example.test/a.png" }], lbShown: false });
  await S.showLbSlide(0);
  lc.lbImg.onload();
  assert.equal(lc.lbOpenLink.href, "https://example.test/a.png", "a message's image still opens");
})().catch((e) => { console.error(e); process.exit(1); });
`
	if out, err := runNodeScript(t, ".", script, js); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
