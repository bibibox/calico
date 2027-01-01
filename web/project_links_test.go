package web

import (
	"strings"
	"testing"
)

// 07j-project-links.js with the real 07d (and 07h's notes and leaving) in node over a string-backed block: one GET per page entry,
// only http(s) rows rendered, escaped, opening a new tab without opener or referrer, tones by kind, the overview's
// arrow to the resources page, add / edit / remove through one write at a time (checked drafts, failures keeping the
// draft), and another project, leaving or a reset dropping answers in flight.
func TestProjectLinksBehavior(t *testing.T) {
	t.Parallel()
	html, err := rawFS.ReadFile("index.html")
	if err != nil || !strings.Contains(string(html), `<div class="proj-body" id="projects-body"></div>
      <div class="proj-owner-menu proj-resource-menu" id="proj-resource-menu" role="menu" popover="auto">`) {
		t.Fatal("the project resource menu must survive a repaint of #projects-body")
	}
	var src strings.Builder
	src.WriteString("const __S = { get view() { return view; } };\n")
	for _, name := range []string{"js/07d-projects.js", "js/07h-project-shared.js", "js/07h-project-activity.js", "js/07j-project-links.js"} {
		b, err := rawFS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		src.Write(b)
		src.WriteString("\n")
	}
	script := "(async () => {\n" + projLinksStubs + projResourceMenuStubs + src.String() + projLinksChecks +
		"\n})().then(() => process.stdout.write(\"ok\"), (e) => { process.stdout.write(\"FAIL \" + (e && e.stack || e)); process.exitCode = 1; });\n"
	out, err := runNodeScriptOutput(t, "", script)
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), "ok") {
		t.Fatalf("project links checks failed: %v\n%s", err, out)
	}
}

// Exercise both kinds of row through the shared menu, including a repaint before choosing.
const projResourceMenuStubs = `
const isPopoverOpen = m => m.open, anchorPopover = (m, b) => { m.anchor = b; };
function resourceChoice(key, id, label) {
  const menu = { setAttribute() {}, hidePopover() { this.open = false; } };
  const trigger = { dataset: { [key + "Menu"]: id }, popoverTargetElement: menu, getAttribute() { return id; },
    closest: (s) => s.includes("[data-" + key + "-menu]") ? trigger : null };
  for (const f of body.on.click) f({ target: trigger });
  menu.open = true;
  const row = { ...trigger, isConnected: true, getBoundingClientRect: () => ({ top: 10, bottom: 50 }), focus() { this.focused = true; } };
  const query = body.querySelectorAll;
  body.getBoundingClientRect = () => ({ top: 0, bottom: 600 });
  body.querySelectorAll = () => [{ getAttribute: () => "other" }, row];
  projResourcePlace(menu);
  body.querySelectorAll = query;
  assert(menu.anchor === row && menu.open, "repaint reanchors to the same record");
  const item = [...menu.innerHTML.matchAll(/role="menuitem" value="(\d+)">([^<]+)<\/button>/g)].find((x) => x[2] === label);
  assert(item, key + " menu offers " + label);
  menu.onclick({ target: { closest: () => ({ value: item[1] }) } });
  assert(!menu.open && row.focused, "the choice dismisses its menu and focuses the current row");
}
`

const projLinksStubs = `
const PROJ_MORE_SVG = "<svg></svg>";
const assert = (c, m) => { if (!c) throw new Error("FAIL: " + m); };
const inlineDirPick = () => null;
const esc = (v) => String(v ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const tx = (k, zh, vars) => String(zh).replace(/\{(\w+)\}/g, (m, n) => (vars && vars[n] != null ? String(vars[n]) : m));
const tick = () => new Promise((r) => setImmediate(r));
let view = "projects", focused = null, okConfirm = true;
const location = { hash: "#/projects/p1" };
const document = { get activeElement() { return focused; }, body: {} };
const calls = [], toasts = [], win = {};
const api = (path, opts) => new Promise((res, rej) => calls.push({ path, opts, res, rej }));
const toast = (m) => toasts.push(m);
let asking = () => {};
const askUser = async () => { asking(); return okConfirm; };
const projPageClick = () => true;
const addEventListener = (t, f) => { (win[t] = win[t] || []).push(f); };
const field = () => ({ value: "", readOnly: false, attrs: {}, focus() { focused = this; }, setAttribute(k, v) { this.attrs[k] = v; }, removeAttribute(k) { delete this.attrs[k]; }, addEventListener(t, f) { this["on" + t] = f; } });
const els = { "#plk-name": field(), "#plk-url": field(), "#plk-form": field(), "#plk-close": field(), "#plk-cancel": field(),
  "#plk-title": { dataset: {}, textContent: "" }, "#plk-save": { disabled: false }, "#plk-error": { textContent: "" } };
const dlg = { open: false, on: {}, addEventListener(t, f) { this.on[t] = f; }, showModal() { this.open = true; }, close() { if (!this.open) return; this.open = false; this.on.close(); } };
const body = { html: "", on: {}, contains: () => false, querySelectorAll: () => [], addEventListener(t, f) { (this.on[t] = this.on[t] || []).push(f); },
  get innerHTML() { return this.html; }, set innerHTML(v) { this.html = v; },
  querySelector(s) {
    if (s !== ".plk" || !this.html.includes('<section class="plk')) return null;
    const at = () => { const i = this.html.indexOf(">", this.html.indexOf('<section class="plk')) + 1; return [i, this.html.indexOf("</section>", i)]; };
    return { contains: () => false, get innerHTML() { const [i, j] = at(); return body.html.slice(i, j); }, set innerHTML(v) { const [i, j] = at(); body.html = body.html.slice(0, i) + v + body.html.slice(j); } };
  } };
const $ = (s) => (s === "#projects-body" ? body : s === "#plk-modal" ? dlg : els[s] || null);
const click = (attr, v = "") => {
  const t = { dataset: { [attr.slice(5).replace(/-(\w)/g, (m, c) => c.toUpperCase())]: v }, closest: (s) => (s.includes("[" + attr + "]") ? t : null) };
  for (const f of body.on.click) f({ target: t });
};
`

const projLinksChecks = `
const L = (id, title, url) => ({ id, title, url }), P1 = { id: "p1" }, P2 = { id: "p2" };
const gets = () => calls.filter((c) => !c.opts?.body), posts = () => calls.filter((c) => c.opts?.body);
// Like 07h paDetail: the page's key and route are set before the block paints, so 07h's hashchange sees a real home.
const show = (p, edit) => { Object.assign(paUI, { key: p.id + "\n[]", hash: location.hash }); body.html = "<main>" + projLinksHTML(p, edit) + "</main>"; };
const block = () => body.querySelector(".plk")?.innerHTML || "";
const name = $("#plk-name"), url = $("#plk-url"), err = $("#plk-error"), submit = () => $("#plk-form").onsubmit({ preventDefault() {} });
projUI.at = "p1";

show(P1, true);
show(P1, false);
assert(gets().length === 1 && calls[0].path === "/api/super/projects/p1/links" && calls[0].opts.local === true && block().includes('role="status">正在加载…'), "one GET to this hub per entry, not per paint");
calls[0].res({ links: [
  L("a", "Repo <b>", "https://github.com/acme/app"), L("b", "Spec", "https://docs.example.com/spec"), L("c", "Board", "https://grafana.example.com/d/x"),
  L("d", "Site", "http://example.com/?a=1&b=<2>"), L("e", "Evil", "javascript:alert(1)"), { id: "f", title: 3, url: "https://f.example.com" },
] });
await tick();
let h = block();
assert(h.startsWith('<div class="sh"><h2>常用</h2><button type="button" class="icon-btn plk-more" data-pa-tab="resources" title="管理常用资料"'), "overview heading, arrow to the resources page");
assert(h.includes('<li><a class="plk-link" href="https://github.com/acme/app" target="_blank" rel="noopener noreferrer" title="Repo &lt;b&gt;\nhttps://github.com/acme/app"><span class="plk-ico is-repo">')
  && h.includes('<span class="plk-t">Repo &lt;b&gt;</span>'), "a new tab without opener or referrer, escaped");
assert(h.includes('href="http://example.com/?a=1&amp;b=&lt;2&gt;"') && h.includes("is-doc") && h.includes("is-stats") && h.includes("is-link"), "escaped address; tones by kind");
assert(!h.includes("javascript") && !h.includes("Evil") && !h.includes("f.example") && !h.includes("data-plk-"), "only well-formed http(s) rows; no edit controls on the overview");
assert(plkKind("https://code.example.org/a/b") === "repo" && plkKind("https://x.feishu.cn/docx/1") === "doc" && plkKind("https://jira.example.com/browse/X-1") === "stats" && plkKind("https://example.com/onboarding") === "link", "rough kinds");

show(P1, true);
h = block();
assert(h.includes('<button type="button" class="btn small" data-plk-add>添加链接</button></div>') && h.includes('data-plk-menu="a" popovertarget="proj-resource-menu" aria-haspopup="menu" title="更多操作" aria-label="更多操作 · Repo &lt;b&gt;"')
  && gets().length === 1, "resources page: add, edit, remove; nothing asked again");

click("data-plk-add");
assert(dlg.open && $("#plk-title").textContent === "添加链接" && name.value === "" && focused === name, "add dialog");
name.value = "  Wiki  ";
for (const bad of ["ftp://x.example.com", "https://u:p@x.example.com", "example.com", "https://"]) { url.value = bad; submit(); }
assert(!posts().length && err.textContent.startsWith("请填写 http://") && url.attrs["aria-invalid"] === "true" && focused === url, "bad addresses refused before asking");
name.value = "";
url.value = "https://wiki.example.com/x";
submit();
assert(!posts().length && err.textContent === "请填写名称" && focused === name, "a name is needed");
name.value = "  Wiki  ";
submit();
submit();
assert(posts().length === 1 && posts()[0].path === "/api/super/projects/p1/links" && posts()[0].opts.local === true && JSON.stringify(posts()[0].opts.body) === '{"title":"Wiki","url":"https://wiki.example.com/x"}'
  && name.readOnly && $("#plk-save").disabled, "one POST with the trimmed draft, locked while saving");
posts()[0].rej(new Error("bad <x>"));
await tick();
assert(dlg.open && err.textContent === "bad <x>" && name.value === "  Wiki  " && !name.readOnly && !$("#plk-save").disabled, "a failure keeps the draft and says why");
submit();
const two = [L("a", "Repo", "https://github.com/acme/app"), L("w", "Wiki", "https://wiki.example.com/x")];
posts()[1].res({ links: two });
await tick();
assert(!dlg.open && block().includes(">Wiki</span>") && !block().includes("Spec") && gets().length === 1, "the answer replaces the list in place");

resourceChoice("plk", "w", "编辑链接");
assert(dlg.open && $("#plk-title").textContent === "编辑链接" && name.value === "Wiki" && url.value === "https://wiki.example.com/x", "edit fills the draft");
name.value = "Team wiki";
submit();
assert(JSON.stringify(posts()[2].opts.body) === '{"id":"w","title":"Team wiki","url":"https://wiki.example.com/x"}', "edit sends the id");
posts()[2].res({ links: [two[0], L("w", "Team wiki", two[1].url)] });
await tick();
assert(!dlg.open && block().includes(">Team wiki</span>"), "edited");

okConfirm = false;
resourceChoice("plk", "a", "移除链接");
await tick();
okConfirm = true;
resourceChoice("plk", "a", "移除链接");
await tick();
resourceChoice("plk", "w", "移除链接");
await tick();
assert(posts().length === 4 && JSON.stringify(posts()[3].opts.body) === '{"id":"a","remove":true}', "declined removal asks nothing; one write at a time");
posts()[3].rej(new Error("down"));
await tick();
assert(toasts.at(-1) === "移除失败：down" && block().includes(">Repo</span>"), "a failed removal says so and keeps the row");
resourceChoice("plk", "a", "移除链接");
await tick();
posts()[4].res({ links: [] });
await tick();
assert(block().includes("把代码仓库、文档、看板等网址添加到这里"), "empty resources page");

// Another project: answers for the old one in flight never land; the dialog closes.
click("data-plk-add");
name.value = "X";
url.value = "https://x.example.com";
submit();
const lateWrite = posts()[5], lateRead = gets().length;
projUI.at = "p2";
location.hash = "#/projects/p2";
show(P2, false);
assert(!dlg.open && gets().length === lateRead + 1 && gets().at(-1).path === "/api/super/projects/p2/links", "switching closes the dialog and asks the other project");
lateWrite.res({ links: [L("x", "Old project", "https://x.example.com")] });
await tick();
assert(block().includes("正在加载…") && !block().includes("Old project"), "a late answer from the other project is dropped");
gets().at(-1).rej(new Error("boom <b>"));
await tick();
assert(block().includes('role="alert">常用链接读取失败：boom &lt;b&gt; <button type="button" class="btn small" data-plk-retry>重试</button>'), "a failure offers retry");
click("data-plk-retry");
assert(gets().length === lateRead + 2 && block().includes("正在加载…"), "retry asks again");

const late = gets().at(-1);
location.hash = "#/calico";
for (const f of win.hashchange) f();
late.res({ links: [L("z", "Late", "https://z.example.com")] });
await tick();
assert(plk.pid === "" && plk.links === null, "leaving drops the list and a late answer");
location.hash = "#/projects/p2";
show(P2, true);
assert(gets().length === lateRead + 3, "coming back asks again");
projLinksReset();
gets().at(-1).res({ links: [L("z", "Late", "https://z.example.com")] });
await tick();
assert(plk.links === null && plk.pid === "", "a reset (sign-out) drops answers in flight");

// A removal is of the project it was asked in, never of the one shown once it is answered.
projUI.at = "p1";
location.hash = "#/projects/p1";
show(P1, true);
gets().at(-1).res({ links: two });
await tick();
const sent = posts().length;
asking = () => { projUI.at = "p2"; location.hash = "#/projects/p2"; show(P2, true); };
resourceChoice("plk", "a", "移除链接");
await tick();
assert(posts().length === sent, "another project by then: nothing removed");
`
