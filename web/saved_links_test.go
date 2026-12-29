package web

import (
	"strings"
	"testing"
)

// 16b-notebook-links.js in node over a string-backed list: changes show at once and go out one at a time, the last
// answer settles the list, a failed change is taken back, sign-out drops answers in flight, titles are escaped, and
// the star sits over the middle of the line pointed at and saves what it was shown for.
func TestSavedLinksBehavior(t *testing.T) {
	t.Parallel()
	src, err := rawFS.ReadFile("js/16b-notebook-links.js")
	if err != nil {
		t.Fatal(err)
	}
	script := "(async () => {\n" + savedLinksStubs + string(src) + savedLinksChecks +
		"\n})().then(() => process.stdout.write(\"ok\"), (e) => { process.stdout.write(\"FAIL \" + (e && e.stack || e)); process.exitCode = 1; });\n"
	out, err := runNodeScriptOutput(t, "", script)
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), "ok") {
		t.Fatalf("saved links checks failed: %v\n%s", err, out)
	}
}

const savedLinksStubs = `
const assert = (c, m) => { if (!c) throw new Error("FAIL: " + m); };
const esc = (v) => String(v ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const tx = (k, zh, vars) => String(zh).replace(/\{(\w+)\}/g, (m, n) => (vars && vars[n] != null ? String(vars[n]) : m));
const tick = () => new Promise((r) => setImmediate(r));
const el = () => ({ textContent: "", innerHTML: "", hidden: false, style: {}, attrs: {}, offsetWidth: 26, offsetHeight: 26, on: {},
  addEventListener(t, f) { this.on[t] = f; }, setAttribute(k, v) { this.attrs[k] = v; }, removeAttribute(k) { delete this.attrs[k]; },
  focus() { document.activeElement = this; }, contains() { return false; }, matches() { return false; }, querySelectorAll: () => [] });
const listEl = el(), cntEl = el();
const $ = (s) => ({ "#np-links-list": listEl, "#np-links-cnt": cntEl })[s] || null;
let star = null;
const document = { on: {}, addEventListener(t, f) { this.on[t] = f; }, documentElement: { clientWidth: 1000 }, createElement: () => (star = el()), body: { appendChild() {} }, activeElement: null };
const calls = [], toasts = [];
const api = (path, opts) => new Promise((res, rej) => calls.push({ path, body: opts.body, res, rej }));
const toast = (msg, kind, opts) => toasts.push({ msg, kind, opts });
const PLK_TITLE_MAX = 100, PLK_ART = {}, PROJ_EDIT_SVG = "", ICON_X = "", npTabLinksBtn = null;
let npLinksMoreEl = el(), _npHasExtraLinks = false, expanded = false;
const plkSvg = () => "<svg/>", plkKind = () => "link", plkUrlBad = () => false, curLang = () => "zh", dayBounds = () => 1;
const urlLabel = (u) => u.replace(/^https?:\/\//, "").replace(/\/$/, "");
const isNotebookExpanded = () => expanded, syncSection1MorePills = () => {}, pinTimeInfo = () => ({ when: "" });
const pinGroupRows = (all, row) => all.map((x) => [x.url, row(x, false)]), jumpToPinnedMessage = () => {};
const projPatch = (box, rows) => { box.innerHTML = rows.map(([, html]) => html).join(""); };
`

const savedLinksChecks = `
const L = (n, title = n, at = 1) => ({ url: "https://" + n + ".dev/", title, at });
const urls = () => [...listEl.innerHTML.matchAll(/href="([^"]+)"/g)].map((m) => m[1].slice(8, -5)).join();

// Read once; a failed read is asked again.
loadSavedLinks(); loadSavedLinks(); await tick();
assert(calls.length === 1 && calls[0].path === "/api/super/links" && !calls[0].body, "one read");
calls.shift().rej(new Error("断网")); await tick();
assert(listEl.innerHTML.includes("断网"), "a failed read says so");
loadSavedLinks(); await tick();
calls.shift().res({ links: [L("b", "<b>x</b>", 2), L("a"), { url: "javascript:1", title: "x" }] }); await tick();
assert(urls() === "b,a" && listEl.innerHTML.includes("&lt;b&gt;x") && !listEl.innerHTML.includes("<b>") && cntEl.textContent === "2", "rows " + listEl.innerHTML);

// Two quick changes show at once and go out in turn; the first's answer doesn't bring back what the second removed.
saveLink(L("c", "c", 3)); unsaveLink("https://a.dev/"); await tick();
assert(urls() === "c,b" && calls.length === 1 && calls[0].body.title === "c", "queued " + urls() + calls.length);
calls.shift().res({ links: [L("c", "c", 3), L("b", "b", 2), L("a")] }); await tick();
assert(urls() === "c,b" && calls[0].body.remove === true, "still removed " + urls());
calls.shift().res({ links: [L("c", "c", 3), L("b", "b", 2)] }); await tick();
assert(urls() === "c,b", "settled");

// Undo puts it back as it was.
toasts.at(-1).opts.action.run(); await tick();
assert(urls() === "c,b,a" && calls[0].body.at === 1, "undone " + urls());
// The Hub refuses: taken back, with the reason.
calls.shift().rej(new Error("写不进去")); await tick();
assert(urls() === "c,b" && toasts.at(-1).kind === "attn" && toasts.at(-1).msg.includes("写不进去"), "taken back " + urls());

// More than fit: +N, and all of them once expanded.
savedLinksCall(); await tick();
calls.shift().res({ links: [L("e"), L("d"), L("c"), L("b")] }); await tick();
assert(urls() === "e,d,c" && _npHasExtraLinks && npLinksMoreEl.textContent === "+1", "compact " + urls());
expanded = true; renderNotebookLinks();
assert(urls() === "e,d,c,b", "expanded");

// The star: over the middle of the line pointed at, below a link at the top edge, inside the window.
const link = (rects, over = {}) => ({ isConnected: true, dataset: {}, href: "https://new.dev/", textContent: " 新 \n 文档 ", classList: { contains: () => false }, getClientRects: () => rects,
  closest: (s) => (s === ".msg[data-id]" ? { dataset: { id: "e12" } } : null), contains: () => false, ...over });
const line = (left, right, top) => ({ left, right, top, bottom: top + 20 });
const wrapped = link([line(600, 900, 100), line(100, 300, 126)]);
showLinkAction(wrapped, 110);
assert(star.style.left === "737px" && star.style.top === "75px" && star.attrs["aria-pressed"] === "false", "first line " + JSON.stringify(star.style));
showLinkAction(wrapped, 130);
assert(star.style.left === "187px" && star.style.top === "101px", "second line " + JSON.stringify(star.style));
showLinkAction(link([line(0, 10, 5)]), 10);
assert(star.style.left === "4px" && star.style.top === "24px", "edges " + JSON.stringify(star.style));

// It saves the link's own words and message, a bare address without its scheme, and turns into its undoing.
star.on.click(); await tick();
let c = calls.shift();
assert(c.body.url === "https://new.dev/" && c.body.title === "新 文档" && c.body.entry === "e12" && star.attrs["aria-pressed"] === "true", "saved " + JSON.stringify(c.body));
c.res({ links: [{ ...c.body }] }); await tick();
star.on.click(); await tick();
c = calls.shift();
assert(c.body.remove && star.attrs["aria-pressed"] === "false", "unsaved");
c.res({ links: [] }); await tick();
showLinkAction(link([line(0, 100, 50)], { href: "https://new.dev/50%-off%20", textContent: "https://new.dev/50%-off ", closest: () => null }), 60);
star.on.click(); await tick();
c = calls.shift();
assert(c.body.title === "new.dev/50%-off%20" && c.body.url === "https://new.dev/50%25-off%20" && c.body.entry === "", "bare " + JSON.stringify(c.body));

// Sign-out drops the answer in flight, the list and the star; the next sign-in reads again.
resetSavedLinks();
assert(star.hidden && urls() === "" && cntEl.textContent === "", "reset");
loadSavedLinks(); await tick();
c.res({ links: [L("old")] }); await tick();
assert(urls() === "", "late answer dropped " + urls());
calls.shift().res({ links: [L("mine")] }); await tick();
assert(urls() === "mine" && !calls.length, "read again " + urls());

// A late file lookup must not replace another action or steal a Tab.
let resolve, opened;
const replyOutputReview = () => new Promise(r => { resolve = r; }), porOpen = x => { opened = x; };
const file = link([line(80, 120, 55)], {
  dataset: { outputAt: "200" }, closest: s => s.includes("a.fpath[data-output-at]") ? file : null,
  matches: () => true, focus() { document.activeElement = this; },
});
const review = { x: { id: "a1" }, at: 200 };
document.on.pointerover({target:file, pointerType:"touch"});
assert(!linkShowT, "touch leaves the first tap to the link");
document.on.focusin({target:file});
document.on.keydown({target:file,key:"Tab",preventDefault(){throw Error("trapped Tab before lookup")}});
showLinkAction(wrapped, 130);
resolve(review); await tick();
assert(star.attrs["aria-label"] === "收藏链接", "cancelled pencil cannot overwrite a star");
document.on.focusin({target:file});
resolve(null); await tick();
assert(star.hidden, "no pencil for an unrecorded file");
document.on.focusin({target:file});
resolve(review); await tick();
assert(!star.hidden && star.attrs["aria-label"]==="批注" && !("aria-pressed" in star.attrs) && !opened && !calls.length, "pencil replaces the star without saving");
document.on.keydown({target:file,key:"Tab",preventDefault(){}});
assert(document.activeElement === star, "tab reaches the pencil");
star.on.click();
assert(opened === review && star.hidden && document.activeElement === file, "opens that delivery and returns focus to its link");
`
